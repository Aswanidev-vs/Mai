package tinyasr

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/user/mai/internal/kittenasr"
)

func tinyasrDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join("..", "..", "tinyasr")
	if _, err := os.Stat(dir); err != nil {
		t.Skipf("tinyasr dir not present: %v", err)
	}
	return dir
}

func resolveModel(t *testing.T, dir, name string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if info, err := os.Stat(p); err == nil {
		if !info.IsDir() {
			return p
		}
		nested := filepath.Join(p, name)
		if info2, err := os.Stat(nested); err == nil && !info2.IsDir() {
			return nested
		}
	}
	t.Skipf("model not present: %s", name)
	return ""
}

func TestTinyASR_LoadAndLangs(t *testing.T) {
	dir := tinyasrDir(t)
	wasm := resolveModel(t, dir, "tinyasr.wasm")
	vad := filepath.Join("..", "..", "silero_vad.onnx")
	if _, err := os.Stat(vad); err != nil {
		t.Skipf("silero_vad.onnx not present: %v", err)
	}
	rt, err := NewRuntime(wasm)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	m, err := rt.LoadModels(resolveModel(t, dir, "ta-te-kn-ml.tzf"), vad)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Free()
	t.Logf("langs=%v", m.Langs())
	if len(m.Langs()) != 4 {
		t.Fatalf("want 4 langs, got %d: %v", len(m.Langs()), m.Langs())
	}
	if !m.hasLang("ml") {
		t.Fatalf("expected ml in langs: %v", m.Langs())
	}
}

func TestTinyASR_LIDDetectsEnglish(t *testing.T) {
	dir := tinyasrDir(t)
	wasm := resolveModel(t, dir, "tinyasr.wasm")
	vad := filepath.Join("..", "..", "silero_vad.onnx")
	if _, err := os.Stat(vad); err != nil {
		t.Skipf("silero_vad.onnx not present: %v", err)
	}
	rt, err := NewRuntime(wasm)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	lid, err := rt.LoadLID(resolveModel(t, dir, "tinylid.bin"), vad)
	if err != nil {
		t.Fatal(err)
	}
	defer lid.Free()
	samples, err := kittenasr.ReadWav(filepath.Join("..", "..", "sherpa-onnx-streaming-zipformer-en-2023-02-21", "test_wavs", "0.wav"))
	if err != nil {
		t.Skipf("english wav unavailable: %v", err)
	}
	lang, p, ok := lid.DetectLanguage(samples, "en,ml")
	if !ok {
		t.Fatal("LID returned no speech / no candidate")
	}
	t.Logf("LID en clip -> %q p=%.3f", lang, p)
	if lang != "en" {
		t.Fatalf("expected en, got %q (p=%.3f)", lang, p)
	}
}

func TestTinyASR_TranscribeEnglishClip(t *testing.T) {
	dir := tinyasrDir(t)
	wasm := resolveModel(t, dir, "tinyasr.wasm")
	vad := filepath.Join("..", "..", "silero_vad.onnx")
	if _, err := os.Stat(vad); err != nil {
		t.Skipf("silero_vad.onnx not present: %v", err)
	}
	rt, err := NewRuntime(wasm)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	m, err := rt.LoadModels(resolveModel(t, dir, "ta-te-kn-ml.tzf"), vad)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Free()
	// Use ml model to transcribe; LID would route en->en model but we only have ml model here.
	samples, err := kittenasr.ReadWav(filepath.Join("..", "..", "sherpa-onnx-streaming-zipformer-en-2023-02-21", "test_wavs", "0.wav"))
	if err != nil {
		t.Skipf("english wav unavailable: %v", err)
	}
	text, err := m.Transcribe(samples, "ml", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("ml-model on english clip: %q", text)
}
