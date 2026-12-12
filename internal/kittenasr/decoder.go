package kittenasr

import (
	"math"
	"runtime"
	"sync"
)

// decoder is a token-at-a-time Qwen3-style LM with a KV cache.
type decoder struct {
	w       *weights
	cap     int       // max sequence length
	kc      []float32 // [layers, cap, kvHeads*headDim]
	vc      []float32 // same layout
	scratch [8][]float32
}

func newDecoder(w *weights, capLen int) *decoder {
	kvSize := textLayers * capLen * textKVHeads * textHeadDim
	d := &decoder{w: w, cap: capLen, kc: make([]float32, kvSize), vc: make([]float32, kvSize)}
	for i := range d.scratch {
		d.scratch[i] = make([]float32, 4096)
	}
	return d
}

func (d *decoder) cache(layer, pos int) (k, v []float32) {
	base := (layer*d.cap + pos) * textKVHeads * textHeadDim
	return d.kc[base : base+textKVHeads*textHeadDim], d.vc[base : base+textKVHeads*textHeadDim]
}

// applyRope applies rotary embedding to a head vector (length textHeadDim)
// at position pos, in place. cos/sin come from theta=1e6 inv_freqs.
func applyRope(x []float32, pos int) {
	const half = textHeadDim / 2
	for i := 0; i < half; i++ {
		invFreq := math.Pow(ropeTheta, -float64(i)/float64(half))
		angle := float64(pos) * invFreq
		c := float32(math.Cos(angle))
		s := float32(math.Sin(angle))
		a, b := x[i], x[i+half]
		x[i] = a*c - b*s
		x[i+half] = b*c + a*s
	}
}

// stepOffset configures one decoder token step. x is the token embedding
// (already audio-injected by the caller); it is updated in place and the
// result of step is the final-normed hidden state for lm_head.
func (d *decoder) step(x []float32, pos int) []float32 {
	w := d.w
	scale := float32(1.0 / math.Sqrt(textHeadDim))
	h := d.scratch[0][:textHidden]
	q := d.scratch[1][:textHeads*textHeadDim]
	k := d.scratch[2][:textKVHeads*textHeadDim]
	v := d.scratch[3][:textKVHeads*textHeadDim]
	attn := d.scratch[4][:textHeads*textHeadDim]
	proj := d.scratch[5][:textHidden]
	gate := d.scratch[6][:textFFN]
	up := d.scratch[7][:textFFN]
	scores := make([]float32, pos+1)

	for li := range w.dec {
		L := &w.dec[li]
		copy(h, x)
		rmsNorm(h, L.inLnW, rmsEps)
		matVec(L.qW, h, q, textHeads*textHeadDim, textHidden)
		matVec(L.kW, h, k, textKVHeads*textHeadDim, textHidden)
		matVec(L.vW, h, v, textKVHeads*textHeadDim, textHidden)
		for hd := 0; hd < textHeads; hd++ {
			rmsNorm(q[hd*textHeadDim:(hd+1)*textHeadDim], L.qNormW, rmsEps)
			applyRope(q[hd*textHeadDim:(hd+1)*textHeadDim], pos)
		}
		for hd := 0; hd < textKVHeads; hd++ {
			rmsNorm(k[hd*textHeadDim:(hd+1)*textHeadDim], L.kNormW, rmsEps)
			applyRope(k[hd*textHeadDim:(hd+1)*textHeadDim], pos)
		}
		kc, vc := d.cache(li, pos)
		copy(kc, k)
		copy(vc, v)

		for hd := 0; hd < textHeads; hd++ {
			kvh := hd / (textHeads / textKVHeads)
			qh := q[hd*textHeadDim : (hd+1)*textHeadDim]
			for t := 0; t <= pos; t++ {
				kt, _ := d.cache(li, t)
				kr := kt[kvh*textHeadDim:]
				var dot float32
				for i := 0; i < textHeadDim; i++ {
					dot += qh[i] * kr[i]
				}
				scores[t] = dot * scale
			}
			softmaxInPlace(scores)
			oh := attn[hd*textHeadDim : (hd+1)*textHeadDim]
			for i := range oh {
				oh[i] = 0
			}
			for t := 0; t <= pos; t++ {
				_, vt := d.cache(li, t)
				vr := vt[kvh*textHeadDim:]
				wgt := scores[t]
				for i := 0; i < textHeadDim; i++ {
					oh[i] += wgt * vr[i]
				}
			}
		}
		matVec(L.oW, attn, proj, textHidden, textHeads*textHeadDim)
		for i := range x {
			x[i] += proj[i]
		}

		copy(h, x)
		rmsNorm(h, L.postLnW, rmsEps)
		matVec(L.gateW, h, gate, textFFN, textHidden)
		matVec(L.upW, h, up, textFFN, textHidden)
		for i := range gate {
			gate[i] = silu(gate[i]) * up[i]
		}
		matVec(L.downW, gate, proj, textHidden, textFFN)
		for i := range x {
			x[i] += proj[i]
		}
	}
	rmsNorm(x, w.normW, rmsEps)
	return x
}

// prefill runs the whole prompt (x is [rows, textHidden] embeddings, replaced
// in place by final hidden states) and fills the KV cache at positions
// 0..rows-1. Projections are batched over all positions so each layer's
// weights are read once per prefill instead of once per token.
func (d *decoder) prefill(x []float32, rows int) {
	w := d.w
	scale := float32(1.0 / math.Sqrt(textHeadDim))
	h := make([]float32, rows*textHidden)
	q := make([]float32, rows*textHeads*textHeadDim)
	k := make([]float32, rows*textKVHeads*textHeadDim)
	v := make([]float32, rows*textKVHeads*textHeadDim)
	attn := make([]float32, rows*textHeads*textHeadDim)
	proj := make([]float32, rows*textHidden)
	gate := make([]float32, rows*textFFN)
	up := make([]float32, rows*textFFN)

	for li := range w.dec {
		L := &w.dec[li]
		copy(h, x)
		rmsNormRows(h, rows, textHidden, L.inLnW, rmsEps)
		matMulRows(L.qW, h, q, rows, textHeads*textHeadDim, textHidden)
		matMulRows(L.kW, h, k, rows, textKVHeads*textHeadDim, textHidden)
		matMulRows(L.vW, h, v, rows, textKVHeads*textHeadDim, textHidden)
		parallel(rows, func(t int) {
			for hd := 0; hd < textHeads; hd++ {
				rhs := q[(t*textHeads+hd)*textHeadDim:]
				rmsNorm(rhs[:textHeadDim], L.qNormW, rmsEps)
				applyRope(rhs[:textHeadDim], t)
			}
			for hd := 0; hd < textKVHeads; hd++ {
				rhs := k[(t*textKVHeads+hd)*textHeadDim:]
				rmsNorm(rhs[:textHeadDim], L.kNormW, rmsEps)
				applyRope(rhs[:textHeadDim], t)
			}
			kc, vc := d.cache(li, t)
			copy(kc, k[t*textKVHeads*textHeadDim:(t+1)*textKVHeads*textHeadDim])
			copy(vc, v[t*textKVHeads*textHeadDim:(t+1)*textKVHeads*textHeadDim])
		})
		parallel(rows, func(t int) {
			scores := make([]float32, t+1)
			for hd := 0; hd < textHeads; hd++ {
				kvh := hd / (textHeads / textKVHeads)
				qh := q[(t*textHeads+hd)*textHeadDim:]
				for s := 0; s <= t; s++ {
					kt, _ := d.cache(li, s)
					kr := kt[kvh*textHeadDim:]
					var dot float32
					for i := 0; i < textHeadDim; i++ {
						dot += qh[i] * kr[i]
					}
					scores[s] = dot * scale
				}
				softmaxInPlace(scores)
				oh := attn[(t*textHeads+hd)*textHeadDim:]
				for i := 0; i < textHeadDim; i++ {
					oh[i] = 0
				}
				for s := 0; s <= t; s++ {
					_, vt := d.cache(li, s)
					vr := vt[kvh*textHeadDim:]
					wgt := scores[s]
					for i := 0; i < textHeadDim; i++ {
						oh[i] += wgt * vr[i]
					}
				}
			}
		})
		matMulRows(L.oW, attn, proj, rows, textHidden, textHeads*textHeadDim)
		for i := range x {
			x[i] += proj[i]
		}

		copy(h, x)
		rmsNormRows(h, rows, textHidden, L.postLnW, rmsEps)
		matMulRows(L.gateW, h, gate, rows, textFFN, textHidden)
		matMulRows(L.upW, h, up, rows, textFFN, textHidden)
		for i := range gate {
			gate[i] = silu(gate[i]) * up[i]
		}
		matMulRows(L.downW, gate, proj, rows, textHidden, textFFN)
		for i := range x {
			x[i] += proj[i]
		}
	}
	rmsNormRows(x, rows, textHidden, w.normW, rmsEps)
}

// argmaxLogits returns argmax over vocab of embed @ x (tied lm_head).
func argmaxLogits(embed, x []float32) int {
	workers := runtime.GOMAXPROCS(0)
	if workers > 16 {
		workers = 16
	}
	bestIdx := make([]int, workers)
	bestVal := make([]float32, workers)
	var wg sync.WaitGroup
	chunk := (vocabSize + workers - 1) / workers
	for wi := 0; wi < workers; wi++ {
		lo, hi := wi*chunk, minInt((wi+1)*chunk, vocabSize)
		bestIdx[wi] = lo
		bestVal[wi] = float32(math.Inf(-1))
		if lo >= hi {
			continue
		}
		wg.Add(1)
		go func(wi, lo, hi int) {
			defer wg.Done()
			bi, bv := lo, float32(math.Inf(-1))
			for r := lo; r < hi; r++ {
				row := embed[r*textHidden : (r+1)*textHidden]
				var sum float32
				for i := 0; i < textHidden; i++ {
					sum += row[i] * x[i]
				}
				if sum > bv {
					bv, bi = sum, r
				}
			}
			bestIdx[wi], bestVal[wi] = bi, bv
		}(wi, lo, hi)
	}
	wg.Wait()
	bi := 0
	for wi := 1; wi < workers; wi++ {
		if bestVal[wi] > bestVal[bi] {
			bi = wi
		}
	}
	return bestIdx[bi]
}
