package kittenasr

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func pureRoot(t *testing.T) string { return filepath.Join("..", "..") }

func pureWav(t *testing.T) []float32 {
	t.Helper()
	wav := filepath.Join(pureRoot(t), "sherpa-onnx-streaming-zipformer-en-2023-02-21", "test_wavs", "0.wav")
	samples, err := readWav(wav)
	if err != nil {
		t.Skipf("english test wav unavailable: %v", err)
	}
	return samples
}

func pureBF16Path(t *testing.T) string {
	t.Helper()
	p := filepath.Join(pureRoot(t), "kitten-asr-small-enhanced", "model.safetensors")
	if _, err := os.Stat(p); err != nil {
		t.Skip("kitten bf16 safetensors weights not downloaded")
	}
	return p
}

// pureTestWeights prefers KittenML's packed INT4 build (the exact shipped
// checkpoint) and falls back to the BF16 weights. The tokenizer files live
// in the ONNX export directory in this repo layout.
func pureTestWeights(t *testing.T) (weightsPath, tokDir string) {
	t.Helper()
	tokDir = filepath.Join(pureRoot(t), "sherpa-onnx-kitten-asr-small-enhanced-int8-2026-12-10", "tokenizer")
	int4 := filepath.Join(pureRoot(t), "kittenasr", "quantized.safetensors")
	if _, err := os.Stat(int4); err == nil {
		return int4, tokDir
	}
	return pureBF16Path(t), tokDir
}

// TestPureTranscribesEnglish runs the pure-Go safetensors engine on a known
// English clip (no reference transcript: the headline case).
func TestPureTranscribesEnglish(t *testing.T) {
	if testing.Short() {
		t.Skip("loads a 1.5 GB checkpoint")
	}
	weights, tokDir := pureTestWeights(t)
	samples := pureWav(t)
	eng, err := LoadPure(PureConfig{WeightsPath: weights, TokenizerDir: tokDir, Debug: true})
	if err != nil {
		t.Fatalf("LoadPure: %v", err)
	}
	enriched, err := eng.TranscribeEnriched(samples)
	if err != nil {
		t.Fatalf("TranscribeEnriched: %v", err)
	}
	plain := StripMarkup(enriched)
	t.Logf("enriched: %q", enriched)
	t.Logf("plain: %q", plain)
	if !strings.Contains(strings.ToLower(enriched), "nightfall") {
		t.Fatalf("enriched transcript missing %q: %q", "nightfall", enriched)
	}
	if !strings.Contains(strings.ToLower(plain), "nightfall") {
		t.Fatalf("plain transcript missing %q: %q", "nightfall", plain)
	}
	if strings.Contains(plain, "[") || strings.Contains(plain, "]") {
		t.Fatalf("plain transcript still has markup: %q", plain)
	}
}

func absMaxOf(x []float32) float32 { return absMax(x) }

func meanAbsDiff(a, b []float32) float64 {
	if len(a) != len(b) {
		return math.Inf(1)
	}
	var sum float64
	for i := range a {
		sum += math.Abs(float64(a[i] - b[i]))
	}
	return sum / float64(len(a))
}
