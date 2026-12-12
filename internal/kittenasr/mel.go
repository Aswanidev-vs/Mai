// Package kittenasr runs the Kitten-ASR ONNX export directly: a Whisper-style
// 128-bin log-mel frontend, a conv frontend, an audio encoder and a Qwen-style
// causal decoder with a caller-managed KV cache. sherpa-onnx does not support
// this model family yet, so the graphs are driven through onnxruntime here.
package kittenasr

import "math"

// Mel frontend constants, matching the model config's audio encoder
// (num_mel_bins = 128) and the standard Whisper feature extractor.
const (
	sampleRate = 16000
	nFFT       = 400
	hopLength  = 160
	nMels      = 128
)

// melFilters builds the librosa-style (Slaney) mel filterbank: nMels
// triangles over nFFT/2+1 frequency bins, normalized by 2/(upper-lower).
func melFilters() [][]float32 {
	bins := nFFT/2 + 1
	freqs := make([]float32, bins)
	for i := range freqs {
		freqs[i] = float32(i) * float32(sampleRate) / float32(nFFT)
	}
	edge := melFrequencies(nMels + 2)
	out := make([][]float32, nMels)
	for m := 0; m < nMels; m++ {
		lower, center, upper := edge[m], edge[m+1], edge[m+2]
		row := make([]float32, bins)
		enorm := float32(2) / (upper - lower)
		for i, f := range freqs {
			lo := (f - lower) / (center - lower)
			hi := (upper - f) / (upper - center)
			v := min32f(lo, hi)
			if v < 0 || f < lower || f > upper {
				v = 0
			}
			row[i] = v * enorm
		}
		out[m] = row
	}
	return out
}

// melFrequencies returns n frequencies from 0 Hz to the Nyquist rate, evenly
// spaced on the Slaney mel scale.
func melFrequencies(n int) []float32 {
	out := make([]float32, n)
	hi := hzToMel(float32(sampleRate) / 2)
	for i := range out {
		out[i] = melToHz(hi * float32(i) / float32(n-1))
	}
	return out
}

// hzToMel is librosa's Slaney scale: linear below 1 kHz, logarithmic above.
func hzToMel(f float32) float32 {
	const fSp = 200.0 / 3.0
	const minLogHz = 1000.0
	minLogMel := float32(minLogHz / fSp)
	logStep := float32(math.Log(6.4) / 27.0)
	if f >= minLogHz {
		return minLogMel + float32(math.Log(float64(f)/minLogHz))/logStep
	}
	return f / fSp
}

func melToHz(m float32) float32 {
	const fSp = 200.0 / 3.0
	const minLogHz = 1000.0
	minLogMel := float32(minLogHz / fSp)
	logStep := float32(math.Log(6.4) / 27.0)
	if m >= minLogMel {
		return float32(minLogHz * math.Exp(float64(logStep*(m-minLogMel))))
	}
	return m * fSp
}

// logMel computes the normalized 128-bin log-mel spectrogram of mono 16 kHz
// audio, in the [frames][mels] layout the conv frontend expects.
func logMel(samples []float32) [][]float32 {
	if len(samples) == 0 {
		return nil
	}
	// Center the STFT with reflect padding, like torch.stft(center=True):
	// left pad is samples[half..1] descending, right pad resumes at
	// samples[N-2] descending.
	padded := make([]float32, len(samples)+2*(nFFT/2))
	copy(padded[nFFT/2:], samples)
	for i := 0; i < nFFT/2; i++ {
		padded[i] = samples[minInt(nFFT/2-i, len(samples)-1)]
	}
	for i := 0; i < nFFT/2; i++ {
		padded[nFFT/2+len(samples)+i] = samples[maxInt(0, len(samples)-2-i)]
	}
	frames := 1 + (len(padded)-nFFT)/hopLength
	if frames <= 1 {
		return nil
	}
	frames-- // Whisper drops the final frame
	window := make([]float32, nFFT)
	for i := range window {
		window[i] = 0.5 - 0.5*float32(math.Cos(2*math.Pi*float64(i)/float64(nFFT)))
	}
	cosTab := make([][]float32, nFFT/2+1)
	sinTab := make([][]float32, nFFT/2+1)
	for k := range cosTab {
		cosTab[k] = make([]float32, nFFT)
		sinTab[k] = make([]float32, nFFT)
		for n := 0; n < nFFT; n++ {
			a := 2 * math.Pi * float64(k*n) / float64(nFFT)
			cosTab[k][n] = float32(math.Cos(a))
			sinTab[k][n] = float32(math.Sin(a))
		}
	}
	filters := melFilters()
	out := make([][]float32, frames)
	power := make([]float32, nFFT/2+1)
	for f := 0; f < frames; f++ {
		off := f * hopLength
		for k := 0; k <= nFFT/2; k++ {
			var re, im float32
			ct, st := cosTab[k], sinTab[k]
			for n := 0; n < nFFT; n++ {
				v := padded[off+n] * window[n]
				re += v * ct[n]
				im -= v * st[n]
			}
			power[k] = re*re + im*im
		}
		row := make([]float32, nMels)
		for m := 0; m < nMels; m++ {
			var sum float32
			for k, w := range filters[m] {
				sum += w * power[k]
			}
			row[m] = sum
		}
		out[f] = row
	}
	// Whisper normalization: log10 floor, clamp to 8 decades below the peak,
	// then map to roughly [-1, 1] around 0.
	var peak float32
	for f := range out {
		for m := range out[f] {
			if out[f][m] < 1e-10 {
				out[f][m] = 1e-10
			}
			out[f][m] = float32(math.Log10(float64(out[f][m])))
			if out[f][m] > peak {
				peak = out[f][m]
			}
		}
	}
	floor := peak - 8
	for f := range out {
		for m := range out[f] {
			v := out[f][m]
			if v < floor {
				v = floor
			}
			out[f][m] = (v + 4) / 4
		}
	}
	return out
}

func min32f(a, b float32) float32 {
	if a < b {
		return a
	}
	return b
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
