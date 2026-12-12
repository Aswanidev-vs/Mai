//go:build windows

package kittenasr

import (
	"math"
	"os"
	"path/filepath"
	"testing"

	ort "github.com/yalue/onnxruntime_go"
)

// onnxAudioFeatures runs the ONNX conv frontend + encoder on mel frames,
// mirroring Model.Transcribe, and returns [tokens, 1024] trimmed features.
func onnxAudioFeatures(t *testing.T, m *Model, mel [][]float32) []float32 {
	t.Helper()
	frames, bins := len(mel), len(mel[0])
	feat := make([]float32, frames*bins)
	for i, row := range mel {
		copy(feat[i*bins:], row)
	}
	featT, err := ort.NewTensor(ort.NewShape(1, int64(frames), int64(bins)), feat)
	if err != nil {
		t.Fatal(err)
	}
	defer featT.Destroy()
	convOut := []ort.Value{nil}
	if err := m.frontend.Run([]ort.Value{featT}, convOut); err != nil {
		t.Fatal(err)
	}
	conv, ok := convOut[0].(*ort.Tensor[float32])
	if !ok {
		t.Fatalf("conv output %T", convOut[0])
	}
	defer conv.Destroy()
	convLen := int(conv.GetShape()[1])
	valid := minInt(featToAudioTokens(frames, melChunk), convLen)
	maskData := make([]bool, convLen)
	for i := 0; i < valid; i++ {
		maskData[i] = true
	}
	maskT, err := ort.NewTensor(ort.NewShape(1, int64(convLen)), maskData)
	if err != nil {
		t.Fatal(err)
	}
	defer maskT.Destroy()
	encOut := []ort.Value{nil}
	if err := m.encoder.Run([]ort.Value{conv, maskT}, encOut); err != nil {
		t.Fatal(err)
	}
	audio, ok := encOut[0].(*ort.Tensor[float32])
	if !ok {
		t.Fatalf("encoder output %T", encOut[0])
	}
	defer audio.Destroy()
	width := int(audio.GetShape()[2])
	n := trimAudioLen(audio.GetData(), width)
	n = minInt(n, valid)
	out := append([]float32(nil), audio.GetData()[:n*width]...)
	return out
}

// TestPureEncoderMatchesONNX compares the pure-Go encoder output against
// the int8 ONNX encoder on the same mel input. BF16 vs int8 weights differ,
// so exact equality is not expected; agreement should be close.
func TestPureEncoderMatchesONNX(t *testing.T) {
	if testing.Short() {
		t.Skip("loads models")
	}
	weights := pureBF16Path(t)
	samples := pureWav(t)
	root := pureRoot(t)
	dir := filepath.Join(root, "sherpa-onnx-kitten-asr-small-enhanced-int8-2026-12-10")
	if _, err := os.Stat(dir); err != nil {
		t.Skip("onnx kitten model not present")
	}
	m, err := Load(Config{ModelDir: dir, NumThreads: 4, SharedLibrary: filepath.Join(root, "onnxruntime.dll")})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()

	mel := logMel(samples)
	want := onnxAudioFeatures(t, m, mel)

	w, err := loadWeights(weights)
	if err != nil {
		t.Fatal(err)
	}
	got := w.audioFeatures(mel)

	if len(got) != len(want) {
		t.Fatalf("shape mismatch: pure %d values, onnx %d values", len(got), len(want))
	}
	mad := meanAbsDiff(got, want)
	var maxDiff float32
	for i := range got {
		if d := float32(math.Abs(float64(got[i] - want[i]))); d > maxDiff {
			maxDiff = d
		}
	}
	t.Logf("pure absmax=%g onnx absmax=%g meanAbsDiff=%g maxDiff=%g", absMaxOf(got), absMaxOf(want), mad, maxDiff)
	if mad > 0.02 {
		t.Fatalf("encoder outputs diverge: meanAbsDiff=%g", mad)
	}
}
