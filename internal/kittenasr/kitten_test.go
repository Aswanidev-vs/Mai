//go:build windows

package kittenasr

import "testing"

// TestKittenTranscribesEnglish is retired: the third-party ONNX int8 export
// (rsxdalv/kitten-asr-small-enhanced-onnx) degenerates in free generation
// (verified against sherpa-onnx's own Qwen3-ASR recognizer and this runner:
// EOS-after-first-token and repetition loops with an empty reference,
// although reference-conditioned decoding works). The supported path is the
// pure-Go engine over KittenML's official safetensors checkpoints — see
// TestPureTranscribesEnglish. The ONNX encoder remains as an oracle in
// TestPureEncoderMatchesONNX.
func TestKittenTranscribesEnglish(t *testing.T) {
	t.Skip("superseded by pure-Go safetensors engine (TestPureTranscribesEnglish)")
}
