package kittenasr

import "math"

// conv2dK3S2P1 applies a 3x3 stride-2 pad-1 convolution via im2col + GEMM.
// in is [cin, h, w] channel-major; weight is [cout, cin, 3, 3]; bias [cout].
// Output is [cout, oh, ow] with oh=(h+1)/2, ow=(w+1)/2 (integer division).
// im2col keeps each weight read once per chunk instead of once per output
// position (the direct form was 50% of total CPU in profiling).
func conv2dK3S2P1(in []float32, cin, h, w int, weight, bias []float32, cout int) []float32 {
	oh := (h + 1) / 2
	ow := (w + 1) / 2
	positions := oh * ow
	colDim := cin * 9
	cols := make([]float32, positions*colDim)
	parallel(positions, func(p int) {
		oy, ox := p/ow, p%ow
		iy, ix := oy*2-1, ox*2-1
		row := cols[p*colDim : (p+1)*colDim]
		for ic := 0; ic < cin; ic++ {
			inBase := ic * h * w
			wBase := ic * 9
			for kh := 0; kh < 3; kh++ {
				yy := iy + kh
				if yy < 0 || yy >= h {
					continue
				}
				src := inBase + yy*w
				dst := wBase + kh*3
				for kw := 0; kw < 3; kw++ {
					xx := ix + kw
					if xx >= 0 && xx < w {
						row[dst+kw] = in[src+xx]
					}
				}
			}
		}
	})
	rows := make([]float32, positions*cout)
	matMulRows(weight, cols, rows, positions, cout, colDim)
	addBiasRows(rows, positions, cout, bias)
	out := make([]float32, cout*positions)
	parallel(positions, func(p int) {
		for oc := 0; oc < cout; oc++ {
			out[oc*positions+p] = rows[p*cout+oc]
		}
	})
	return out
}

// convFrontend runs the mel conv frontend: mel is [frames, 128]; returns
// tokens [nChunks*13, 896] (chunk padding included, as in the ONNX graph).
func (w *weights) convFrontend(mel [][]float32) []float32 {
	frames := len(mel)
	padLen := (convChunk - frames%convChunk) % convChunk
	nChunks := (frames + padLen) / convChunk
	tokens := make([]float32, nChunks*tokensPerChunk*audioModelDim)
	// Per chunk: conv input is [1, 128, 100] (freq, time), zero-padded frames.
	for c := 0; c < nChunks; c++ {
		in1 := make([]float32, melBins*convChunk)
		for t := 0; t < convChunk; t++ {
			src := c*convChunk + t
			if src >= frames {
				break
			}
			for f := 0; f < melBins; f++ {
				in1[f*convChunk+t] = mel[src][f]
			}
		}
		x1 := conv2dK3S2P1(in1, 1, melBins, convChunk, w.conv1W, w.conv1B, audioDownsample)
		geluSlice(x1)
		x2 := conv2dK3S2P1(x1, audioDownsample, 64, 50, w.conv2W, w.conv2B, audioDownsample)
		geluSlice(x2)
		x3 := conv2dK3S2P1(x2, audioDownsample, 32, 25, w.conv3W, w.conv3B, audioDownsample)
		geluSlice(x3)
		// x3: [480, 16, 13]; token t vector index = channel*16 + freq.
		feat := make([]float32, tokensPerChunk*480*16)
		for t := 0; t < tokensPerChunk; t++ {
			for ch := 0; ch < 480; ch++ {
				for f := 0; f < 16; f++ {
					feat[t*7680+ch*16+f] = x3[ch*208+f*13+t]
				}
			}
		}
		dst := tokens[c*tokensPerChunk*audioModelDim : (c+1)*tokensPerChunk*audioModelDim]
		matMulRows(w.convOutW, feat, dst, tokensPerChunk, audioModelDim, 7680)
	}
	return tokens
}

// sinusoidPos returns the sinusoidal position embedding for position p
// (channels 896: first half sin, second half cos; timescale 10000).
func sinusoidPos(p int, out []float32) {
	const half = audioModelDim / 2
	logInc := math.Log(10000.0) / float64(half-1)
	for i := 0; i < half; i++ {
		angle := float64(p) * math.Exp(-logInc*float64(i))
		out[i] = float32(math.Sin(angle))
		out[half+i] = float32(math.Cos(angle))
	}
}

// audioFeatures runs conv frontend + encoder and returns [realTokens, 1024].
func (w *weights) audioFeatures(mel [][]float32) []float32 {
	tokens := w.convFrontend(mel)
	frames := len(mel)
	real := featToAudioTokens(frames, convChunk)
	if real > len(tokens)/audioModelDim {
		real = len(tokens) / audioModelDim
	}
	x := tokens[:real*audioModelDim]
	// Sinusoidal positions reset every chunk (13 tokens).
	posEmb := make([]float32, audioModelDim)
	for t := 0; t < real; t++ {
		sinusoidPos(t%tokensPerChunk, posEmb)
		row := x[t*audioModelDim : (t+1)*audioModelDim]
		for i := range row {
			row[i] += posEmb[i]
		}
	}

	const headDim = audioModelDim / audioHeads // 64
	scale := float32(1.0 / math.Sqrt(headDim))
	h := make([]float32, len(x))
	q := make([]float32, len(x))
	k := make([]float32, len(x))
	v := make([]float32, len(x))
	attnOut := make([]float32, len(x))
	for li := range w.enc {
		L := &w.enc[li]
		copy(h, x)
		layerNormRows(h, real, audioModelDim, L.ln1W, L.ln1B, layerNormEps)
		matMulRows(L.qW, h, q, real, audioModelDim, audioModelDim)
		addBiasRows(q, real, audioModelDim, L.qB)
		matMulRows(L.kW, h, k, real, audioModelDim, audioModelDim)
		addBiasRows(k, real, audioModelDim, L.kB)
		matMulRows(L.vW, h, v, real, audioModelDim, audioModelDim)
		addBiasRows(v, real, audioModelDim, L.vB)

		// Windowed bidirectional attention (blocks of windowAfterCNN).
		for i := range attnOut {
			attnOut[i] = 0
		}
		scores := make([]float32, windowAfterCNN)
		for t := 0; t < real; t++ {
			blo := (t / windowAfterCNN) * windowAfterCNN
			bhi := minInt(blo+windowAfterCNN, real)
			for hd := 0; hd < audioHeads; hd++ {
				off := hd * headDim
				for s := blo; s < bhi; s++ {
					var dot float32
					qr := q[t*audioModelDim+off:]
					kr := k[s*audioModelDim+off:]
					for d := 0; d < headDim; d++ {
						dot += qr[d] * kr[d]
					}
					scores[s-blo] = dot * scale
				}
				softmaxInPlace(scores[:bhi-blo])
				orow := attnOut[t*audioModelDim+off:]
				for s := blo; s < bhi; s++ {
					wgt := scores[s-blo]
					vr := v[s*audioModelDim+off:]
					for d := 0; d < headDim; d++ {
						orow[d] += wgt * vr[d]
					}
				}
			}
		}
		proj := make([]float32, len(x))
		matMulRows(L.oW, attnOut, proj, real, audioModelDim, audioModelDim)
		addBiasRows(proj, real, audioModelDim, L.oB)
		for i := range x {
			x[i] += proj[i]
		}

		copy(h, x)
		layerNormRows(h, real, audioModelDim, L.ln2W, L.ln2B, layerNormEps)
		ff := make([]float32, real*audioFFN)
		matMulRows(L.fc1W, h, ff, real, audioFFN, audioModelDim)
		addBiasRows(ff, real, audioFFN, L.fc1B)
		geluSlice(ff)
		down := make([]float32, len(x))
		matMulRows(L.fc2W, ff, down, real, audioModelDim, audioFFN)
		addBiasRows(down, real, audioModelDim, L.fc2B)
		for i := range x {
			x[i] += down[i]
		}
	}

	layerNormRows(x, real, audioModelDim, w.lnPostW, w.lnPostB, layerNormEps)
	p1 := make([]float32, len(x))
	matMulRows(w.proj1W, x, p1, real, audioModelDim, audioModelDim)
	addBiasRows(p1, real, audioModelDim, w.proj1B)
	geluSlice(p1)
	out := make([]float32, real*audioOutDim)
	matMulRows(w.proj2W, p1, out, real, audioOutDim, audioModelDim)
	addBiasRows(out, real, audioOutDim, w.proj2B)
	return out
}
