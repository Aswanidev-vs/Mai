package tinyasr

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
)

// Config configures a TinyASR engine.
type Config struct {
	WASMPath           string  // prebuilt web/tinyasr.wasm (required)
	ModelDir           string  // directory holding model files
	EnglishModel       string  // e.g. "en-ru-uk.tzf" (optional -> no English ASR)
	MalayalamModel     string  // e.g. "ta-te-kn-ml.tzf" (optional -> no Malayalam ASR)
	LIDModel           string  // e.g. "tinylid.bin"
	VADModel           string  // silero_vad.onnx path; "" = ModelDir/silero_vad.onnx
	Candidates         string  // LID candidates, e.g. "en,ml"
	ConfidenceThreshold float64
	Beam               uint32
	LowCPU             bool
}

// Models wraps one loaded TinyASR recognizer model.
type Models struct {
	rt   *Runtime
	ptr  uint32
	langs []string
}

func (m *Models) Langs() []string { return m.langs }
// HasLang reports whether code is one of the model's languages.
func (m *Models) HasLang(code string) bool {
	for _, l := range m.langs {
		if strings.EqualFold(l, code) {
			return true
		}
	}
	return false
}
func (m *Models) Free() {
	if m == nil || m.rt == nil {
		return
	}
	m.rt.call("tinyasr_free", uint64(m.ptr))
}

// LoadModels loads one recognizer model from disk (uncompressed .tzf + VAD).
func (rt *Runtime) LoadModels(asrPath, vadPath string) (*Models, error) {
	asrBytes, err := os.ReadFile(asrPath)
	if err != nil {
		return nil, fmt.Errorf("tinyasr: read asr model %s: %w", asrPath, err)
	}
	vadBytes, err := os.ReadFile(vadPath)
	if err != nil {
		return nil, fmt.Errorf("tinyasr: read vad model %s: %w", vadPath, err)
	}
	asrPtr, _ := rt.alloc(len(asrBytes))
	if err := rt.writeBytes(asrPtr, asrBytes); err != nil {
		return nil, err
	}
	vadPtr, _ := rt.alloc(len(vadBytes))
	if err := rt.writeBytes(vadPtr, vadBytes); err != nil {
		rt.dealloc(asrPtr, len(asrBytes))
		return nil, err
	}
	errPtr, _ := rt.alloc(512)
	res, err := rt.call("tinyasr_load", uint64(asrPtr), uint64(len(asrBytes)), uint64(vadPtr), uint64(len(vadBytes)), uint64(errPtr), 512)
	if err != nil {
		rt.dealloc(asrPtr, len(asrBytes)); rt.dealloc(vadPtr, len(vadBytes)); rt.dealloc(errPtr, 512)
		return nil, err
	}
	mptr := uint32(res[0])
	if mptr == 0 {
		msg := rt.readCString(errPtr)
		rt.dealloc(asrPtr, len(asrBytes)); rt.dealloc(vadPtr, len(vadBytes)); rt.dealloc(errPtr, 512)
		return nil, fmt.Errorf("tinyasr_load: %s", msg)
	}
	count := rt.callU32("tinyasr_lang_count", uint64(mptr))
	langs := make([]string, 0, count)
	for i := uint32(0); i < count; i++ {
		lp := rt.callPtr("tinyasr_lang", uint64(mptr), uint64(i))
		langs = append(langs, rt.readCString(lp))
	}
	rt.dealloc(asrPtr, len(asrBytes))
	rt.dealloc(vadPtr, len(vadBytes))
	rt.dealloc(errPtr, 512)
	return &Models{rt: rt, ptr: mptr, langs: langs}, nil
}

// LID wraps a tinylid model.
type LID struct {
	rt  *Runtime
	ptr uint32
}

func (rt *Runtime) LoadLID(lidPath, vadPath string) (*LID, error) {
	lidBytes, err := os.ReadFile(lidPath)
	if err != nil {
		return nil, fmt.Errorf("tinyasr: read lid model %s: %w", lidPath, err)
	}
	vadBytes, err := os.ReadFile(vadPath)
	if err != nil {
		return nil, fmt.Errorf("tinyasr: read vad model %s: %w", vadPath, err)
	}
	lidPtr, _ := rt.alloc(len(lidBytes))
	if err := rt.writeBytes(lidPtr, lidBytes); err != nil {
		rt.dealloc(lidPtr, len(lidBytes))
		return nil, err
	}
	res, err := rt.call("tinylid_load", uint64(lidPtr), uint64(len(lidBytes)))
	if err != nil {
		rt.dealloc(lidPtr, len(lidBytes))
		return nil, err
	}
	lptr := uint32(res[0])
	if lptr == 0 {
		rt.dealloc(lidPtr, len(lidBytes))
		return nil, fmt.Errorf("tinylid_load: invalid model")
	}
	rt.dealloc(lidPtr, len(lidBytes))
	vadPtr, _ := rt.alloc(len(vadBytes))
	if err := rt.writeBytes(vadPtr, vadBytes); err != nil {
		rt.mod.ExportedFunction("tinylid_free").Call(rt.ctx, uint64(lptr))
		rt.dealloc(vadPtr, len(vadBytes))
		return nil, err
	}
	if rc := rt.callI32("tinylid_set_vad", uint64(lptr), uint64(vadPtr), uint64(len(vadBytes))); rc != 0 {
		rt.mod.ExportedFunction("tinylid_free").Call(rt.ctx, uint64(lptr))
		rt.dealloc(vadPtr, len(vadBytes))
		return nil, fmt.Errorf("tinylid_set_vad: invalid Silero VAD (rc=%d)", rc)
	}
	rt.dealloc(vadPtr, len(vadBytes))
	return &LID{rt: rt, ptr: lptr}, nil
}

func (l *LID) Free() {
	if l == nil || l.rt == nil {
		return
	}
	l.rt.mod.ExportedFunction("tinylid_free").Call(l.rt.ctx, uint64(l.ptr))
}

// DetectLanguage runs LID on the (16 kHz) audio and returns the chosen
// candidate code plus its probability among the candidates. ok=false means
// "no speech" or "no known candidate".
func (l *LID) DetectLanguage(audio []float32, candidates string) (string, float32, bool) {
	if l == nil || len(audio) == 0 {
		return "", 0, false
	}
	// Filter to speech via Silero first; LID is trained on speech only.
	outPtr, _ := l.rt.alloc(len(audio) * 4)
	defer l.rt.dealloc(outPtr, len(audio)*4)
	audioPtr, _ := l.rt.alloc(len(audio) * 4)
	defer l.rt.dealloc(audioPtr, len(audio)*4)
	l.rt.writeFloat32s(audioPtr, audio)
	speechN := l.rt.callI64("tinylid_speech", uint64(l.ptr), uint64(audioPtr), uint64(len(audio)), uint64(outPtr))
	if speechN < 0 {
		return "", 0, false
	}
	if speechN == 0 {
		return "", 0, false
	}
	candBytes := append([]byte(candidates), 0)
	candPtr, _ := l.rt.alloc(len(candBytes))
	defer l.rt.dealloc(candPtr, len(candBytes))
	l.rt.writeBytes(candPtr, candBytes)
	langPtr, _ := l.rt.alloc(32)
	defer l.rt.dealloc(langPtr, 32)
	pPtr, _ := l.rt.alloc(4)
	defer l.rt.dealloc(pPtr, 4)
	ret := l.rt.callI32("tinylid_detect", uint64(l.ptr), uint64(outPtr), uint64(speechN), uint64(candPtr), uint64(langPtr), 32, uint64(pPtr))
	if ret != 1 {
		return "", 0, false
	}
	lang := l.rt.readCString(langPtr)
	pb, _ := l.rt.mod.Memory().Read(pPtr, 4)
	p := math.Float32frombits(binary.LittleEndian.Uint32(pb))
	return lang, p, true
}

func (r *Runtime) callI64(name string, args ...uint64) int64 {
	res, err := r.call(name, args...)
	if err != nil || len(res) == 0 {
		return -1
	}
	return int64(res[0])
}

// Engine wraps LID + one or more recognizer models into a single ASR engine
// that auto-detects the language per utterance.
type Engine struct {
	rt       *Runtime
	LID      *LID
	English  *Models // en-ru-uk (or nil)
	Malayalam *Models // ta-te-kn-ml (or nil)
	Cfg      Config
}

func New(cfg Config) (*Engine, error) {
	rt, err := NewRuntime(cfg.WASMPath)
	if err != nil {
		return nil, err
	}
	vadPath := cfg.VADModel
	if vadPath == "" {
		vadPath = filepath.Join(cfg.ModelDir, "silero_vad.onnx")
	}
	vadPath = resolvePath(vadPath)
	if _, err := os.Stat(vadPath); err != nil {
		rt.Close()
		return nil, fmt.Errorf("tinyasr: vad model not found: %s", vadPath)
	}
	lidPath := resolvePath(filepath.Join(cfg.ModelDir, cfg.LIDModel))
	lid, err := rt.LoadLID(lidPath, vadPath)
	if err != nil {
		rt.Close()
		return nil, err
	}
	eng := &Engine{rt: rt, LID: lid, Cfg: cfg}
	if cfg.EnglishModel != "" {
		p := resolvePath(filepath.Join(cfg.ModelDir, cfg.EnglishModel))
		m, err := rt.LoadModels(p, vadPath)
		if err != nil {
			lid.Free(); rt.Close()
			return nil, fmt.Errorf("tinyasr: english model: %w", err)
		}
		eng.English = m
	}
	if cfg.MalayalamModel != "" {
		p := resolvePath(filepath.Join(cfg.ModelDir, cfg.MalayalamModel))
		m, err := rt.LoadModels(p, vadPath)
		if err != nil {
			if eng.English != nil { eng.English.Free() }
			lid.Free(); rt.Close()
			return nil, fmt.Errorf("tinyasr: malayalam model: %w", err)
		}
		eng.Malayalam = m
	}
	if eng.English == nil && eng.Malayalam == nil {
		lid.Free(); rt.Close()
		return nil, fmt.Errorf("tinyasr: no ASR model loaded")
	}
	return eng, nil
}

func (e *Engine) Close() {
	if e == nil {
		return
	}
	if e.English != nil { e.English.Free() }
	if e.Malayalam != nil { e.Malayalam.Free() }
	if e.LID != nil { e.LID.Free() }
	if e.rt != nil { e.rt.Close() }
}

// resolvePath handles both flat and one-level-nested (unzip) layouts.
func resolvePath(p string) string {
	if _, err := os.Stat(p); err == nil {
		return p
	}
	base := filepath.Base(p)
	nested := filepath.Join(filepath.Dir(p), base, base)
	if _, err := os.Stat(nested); err == nil {
		return nested
	}
	return p
}

// Transcribe auto-detects language via LID and transcribes with the matching
// model. Falls back to the English model when LID is uncertain or fails.
func (e *Engine) Transcribe(samples []float32) (string, error) {
	if e == nil {
		return "", fmt.Errorf("tinyasr: nil engine")
	}
	lang, p, ok := e.LID.DetectLanguage(samples, e.Cfg.Candidates)
	if !ok || p < float32(e.Cfg.ConfidenceThreshold) {
		// Uncertain or no speech: default to English model if available.
		if e.English != nil {
			return e.TranscribeLang(samples, "en")
		}
		if e.Malayalam != nil {
			return e.TranscribeLang(samples, "ml")
		}
		return "", fmt.Errorf("tinyasr: no model available")
	}
	// Map detected code to a model.
	model := e.English
	code := "en"
	if lang == "ml" || lang == "ta" || lang == "te" || lang == "kn" {
		if e.Malayalam != nil {
			model = e.Malayalam
			code = lang
		} else if e.English != nil {
			code = "en"
		}
	} else {
		if e.English != nil {
			model = e.English
			code = "en"
		} else if e.Malayalam != nil {
			model = e.Malayalam
			code = lang
		}
	}
	if model == nil {
		return "", fmt.Errorf("tinyasr: no model for %s", lang)
	}
	if !model.HasLang(code) {
		// Fall back to the model's first language.
		if len(model.langs) > 0 {
			code = model.langs[0]
		}
	}
	text, err := model.Transcribe(samples, code, e.Cfg.Beam, e.Cfg.LowCPU)
	if err != nil {
		return "", err
	}
	// Log LID result for tuning.
	_ = p
	return text, nil
}

// TranscribeLang transcribes with an explicit language code (must be one of
// the model's langs).
func (m *Models) Transcribe(samples []float32, lang string, beam uint32, lowCPU bool) (string, error) {
	if m == nil || m.rt == nil {
		return "", fmt.Errorf("tinyasr: nil model")
	}
	if beam == 0 {
		beam = 4 // default per header
	}
	langPtr := m.rt.allocString(lang)
	defer m.rt.dealloc(langPtr, len(lang)+1)
	errPtr, _ := m.rt.alloc(512)
	defer m.rt.dealloc(errPtr, 512)
	res, err := m.rt.call("tinyasr_file_new", uint64(m.ptr), uint64(langPtr), uint64(beam), uint64(errPtr), 512)
	if err != nil {
		return "", err
	}
	fptr := uint32(res[0])
	if fptr == 0 {
		return "", fmt.Errorf("tinyasr_file_new: %s", m.rt.readCString(errPtr))
	}
	defer m.rt.call("tinyasr_file_free", uint64(fptr))
	audioPtr, _ := m.rt.alloc(len(samples) * 4)
	defer m.rt.dealloc(audioPtr, len(samples)*4)
	m.rt.writeFloat32s(audioPtr, samples)
	m.rt.call("tinyasr_file_push", uint64(fptr), uint64(audioPtr), uint64(len(samples)))
	m.rt.call("tinyasr_file_finish", uint64(fptr))
	var texts []string
	for {
		res, err := m.rt.call("tinyasr_file_next", uint64(fptr))
		if err != nil {
			return "", err
		}
		ptr := uint32(res[0])
		if ptr == 0 {
			break
		}
		jsonStr := m.rt.readCString(ptr)
		var pieces []struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal([]byte(jsonStr), &pieces); err != nil {
			return "", fmt.Errorf("tinyasr: parse file_next: %w", err)
		}
		for _, pc := range pieces {
			if t := strings.TrimSpace(pc.Text); t != "" {
				texts = append(texts, t)
			}
		}
	}
	return strings.Join(texts, " "), nil
}

// allocString allocates a NUL-terminated string in WASM memory.
func (r *Runtime) allocString(s string) uint32 {
	ptr, _ := r.alloc(len(s) + 1)
	r.writeString(ptr, s)
	return ptr
}

// TranscribeLang is a convenience matching the Engine signature.
func (e *Engine) TranscribeLang(samples []float32, lang string) (string, error) {
	if e == nil {
		return "", fmt.Errorf("tinyasr: nil engine")
	}
	var m *Models
	if lang == "ml" || lang == "ta" || lang == "te" || lang == "kn" {
		m = e.Malayalam
	} else {
		m = e.English
	}
	if m == nil {
		// Fall back to whichever model exists.
		if e.English != nil {
			m = e.English
			lang = "en"
		} else if e.Malayalam != nil {
			m = e.Malayalam
			if !m.HasLang(lang) && len(m.langs) > 0 {
				lang = m.langs[0]
			}
		} else {
			return "", fmt.Errorf("tinyasr: no model")
		}
	}
	if !m.HasLang(lang) && len(m.langs) > 0 {
		lang = m.langs[0]
	}
	return m.Transcribe(samples, lang, e.Cfg.Beam, e.Cfg.LowCPU)
}
