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
// checkpoint) and falls back to the BF16 weights. Tokenizer files
// (vocab.json/merges.txt/added_tokens.json) live in kittenasr/ alongside
// the INT4 weights.
func pureTestWeights(t *testing.T) (weightsPath, tokDir string) {
	t.Helper()
	tokDir = filepath.Join(pureRoot(t), "kittenasr")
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
	eng, err := LoadPure(PureConfig{WeightsPath: weights, TokenizerDir: tokDir, Debug: true, Accent: "indian-english"})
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
	if !strings.Contains(enriched, "[Accent='indian-english']") {
		t.Fatalf("enriched transcript missing indian accent tag: %q", enriched)
	}
	if !strings.Contains(strings.ToLower(plain), "nightfall") {
		t.Fatalf("plain transcript missing %q: %q", "nightfall", plain)
	}
	if strings.Contains(plain, "[") || strings.Contains(plain, "]") {
		t.Fatalf("plain transcript still has markup: %q", plain)
	}
}

// TestSplitLongAudioQuietPoint: loud audio with a silence gap at 29-31 s
// must split inside the gap, with every chunk <= 30 s.
func TestSplitLongAudioQuietPoint(t *testing.T) {
	samples := make([]float32, 35*16000)
	for i := range samples {
		if i >= 29*16000 && i < 31*16000 {
			continue // silence gap
		}
		samples[i] = 0.5
	}
	chunks := splitLongAudio(samples)
	if len(chunks) != 2 {
		t.Fatalf("got %d chunks, want 2", len(chunks))
	}
	total := 0
	for _, c := range chunks {
		if len(c) > 480000 {
			t.Fatalf("chunk too long: %d samples", len(c))
		}
		total += len(c)
	}
	if total != len(samples) {
		t.Fatalf("chunks cover %d samples, want %d", total, len(samples))
	}
	splitAt := len(chunks[0])
	if splitAt < 29*16000 || splitAt > 31*16000 {
		t.Fatalf("split at %d (%.2fs), want inside 29-31s gap", splitAt, float64(splitAt)/16000)
	}
}

// TestApplyAccent: sets/replaces/appends the enriched accent tag.
func TestApplyAccent(t *testing.T) {
	cases := []struct{ in, accent, want string }{
		{"hello world. [Accent='american-english']", "indian-english", "hello world. [Accent='indian-english']"},
		{"hello world.", "indian-english", "hello world. [Accent='indian-english']"},
		{"hello [Accent=\"british-english\"]", "indian-english", "hello [Accent='indian-english']"},
		{"hello [Accent='american-english']", "", "hello [Accent='american-english']"},
	}
	for _, c := range cases {
		if got := applyAccent(c.in, c.accent); got != c.want {
			t.Errorf("applyAccent(%q,%q) = %q, want %q", c.in, c.accent, got, c.want)
		}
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
