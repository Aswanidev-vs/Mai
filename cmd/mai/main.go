// Mai - Simplified Offline Voice Assistant
//
// Usage:
//
//	cd e:/Mai
//	go mod tidy
//
// go build -o mai.exe ./cmd/mai
// ./mai
package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	sherpa "github.com/k2-fsa/sherpa-onnx-go/sherpa_onnx"
	"github.com/user/mai/internal/agent"
	"github.com/user/mai/internal/cognition"
	"github.com/user/mai/internal/duplex"
	"github.com/user/mai/internal/events"
	"github.com/user/mai/internal/kittenasr"
	"github.com/user/mai/internal/llm"
	"github.com/user/mai/internal/memory"
	"github.com/user/mai/internal/observability"
	"github.com/user/mai/internal/perception"
	"github.com/user/mai/internal/personality"
	"github.com/user/mai/internal/server"
	"github.com/user/mai/internal/session"
	"github.com/user/mai/internal/tinyasr"
	"github.com/user/mai/internal/tools"
	"github.com/user/mai/internal/tools/mcp"
	pockettts "github.com/user/mai/internal/tts/pocket"
	"github.com/user/mai/pkg/interfaces"
	"github.com/user/mai/pkg/models"
	"gopkg.in/yaml.v3"
)

// bargeInEchoMaxDefault is the echo-coherence ceiling used when the config does
// not set one: a residual whose correlation with Mai's own playback is at least
// this strong is treated as her voice leaking through, not as the user.
//
// Chosen from measurement on a simulated room echo path with a fresh
// (unconverged) canceller — Mai's own leaked voice scores 0.73-0.87 while a
// normal interruption over her voice scores 0.45-0.67 — so 0.7 sits in the
// middle of that gap. See
// TestBargeIn_UncancelledEchoIsRejectedButInterruptionStillFires.
const bargeInEchoMaxDefault = 0.7

// bargeLoudThreshold is the energy gate for barge-in: the residual must clear
// both the configured threshold (cfgVal, already scaled by bargeInMargin at
// the call site) and 3x the learned room-noise floor. floor is 0 until
// learnt, in which case the configured threshold alone applies.
func bargeLoudThreshold(cfgVal, floor float64) float64 {
	return math.Max(cfgVal, floor*3)
}

// bargeArmed reports whether a barge-in candidate may accumulate sustain:
// after the AEC warmup, or earlier when the residual is clearly not her
// echo. An unconverged canceller leaks her voice at coherence ~0.85-1.0,
// so a "clearly not echo" bar at half the echo ceiling cannot false-trigger
// from her own audio, but lets an instant "stop" interrupt from frame one.
func bargeArmed(warm bool, coherence, echoMax float64) bool {
	return warm || coherence < echoMax*0.5
}

// bargeConfirmed reports whether a sustained candidate may interrupt: the
// enhancer must have judged the residual speech AND Silero must have
// produced a segment during THIS candidate (bargeVadWitness). A fan burst
// passes the enhancer's ratio test transiently but never earns a Silero
// segment, so requiring both detectors to agree at confirm time is what
// stops laptop noise from cutting Mai off. Frames still buffer on either
// signal alone, so genuine quiet speech that one detector momentarily
// misses loses no audio — it confirms once both agree.
func bargeConfirmed(denSpeech, sileroSegment bool) bool {
	return denSpeech && sileroSegment
}

// pocketMaxFrames caps Pocket's flow-matching frame loop for one synthesis
// call. Pocket samples every frame of a sentence before decoding any audio,
// and stops only when its EOS logit crosses a threshold; some ultra-short
// inputs ("Hmm.") never trip it and run to the engine default of 500 frames
// — 40 s of audio and ~20 s before the first chunk (measured), blocking the
// single serial TTS renderer for the whole reply. Natural speech runs ~1.5
// chars per 80 ms frame, so budget two frames per expected frame plus a
// fixed margin; a floor keeps a slow interjection expressible.
func pocketMaxFrames(text string) int {
	const (
		floor   = 40  // 3.2 s — enough for a drawn-out "Hmm."
		ceiling = 500 // engine default (40 s); never exceed it
	)
	n := len(strings.TrimSpace(text))
	frames := ((n*2+2)/3)*2 + 30 // ceil(n/1.5)*2 + 30
	if frames < floor {
		return floor
	}
	if frames > ceiling {
		return ceiling
	}
	return frames
}

// kittenEmotionState maps Kitten's enriched emotion/delivery/non-verbal tags
// onto Mai's emotion vocabulary as a single moderate-confidence reading. The
// ProsodyAnalyzer and text detector still decide the final emotion at
// HandleInput; this only supplies an extra voice-derived vote.
func kittenEmotionState(enr kittenasr.Enriched) personality.EmotionState {
	type valenceArousal struct {
		emotion personality.EmotionType
		valence float64
		arousal float64
	}
	classify := func(tag string) (valenceArousal, bool) {
		switch {
		case strings.Contains(tag, "excit"), strings.Contains(tag, "enthus"):
			return valenceArousal{personality.EmotionExcited, 0.85, 0.85}, true
		case strings.Contains(tag, "happy"), strings.Contains(tag, "joy"), strings.Contains(tag, "cheer"),
			strings.Contains(tag, "laugh"), strings.Contains(tag, "chuckle"), strings.Contains(tag, "amuse"):
			return valenceArousal{personality.EmotionHappy, 0.8, 0.6}, true
		case strings.Contains(tag, "frustr"), strings.Contains(tag, "anger"), strings.Contains(tag, "angry"),
			strings.Contains(tag, "annoy"), strings.Contains(tag, "groan"), strings.Contains(tag, "ugh"):
			return valenceArousal{personality.EmotionFrustrated, 0.2, 0.8}, true
		case strings.Contains(tag, "stress"), strings.Contains(tag, "anx"), strings.Contains(tag, "nervous"),
			strings.Contains(tag, "worried"), strings.Contains(tag, "gasp"):
			return valenceArousal{personality.EmotionStressed, 0.25, 0.85}, true
		case strings.Contains(tag, "sad"), strings.Contains(tag, "down"), strings.Contains(tag, "disappoint"),
			strings.Contains(tag, "sigh"), strings.Contains(tag, "sob"), strings.Contains(tag, "cry"):
			return valenceArousal{personality.EmotionSad, 0.2, 0.25}, true
		case strings.Contains(tag, "calm"), strings.Contains(tag, "relax"), strings.Contains(tag, "soft"),
			strings.Contains(tag, "gentle"):
			return valenceArousal{personality.EmotionCalm, 0.6, 0.2}, true
		}
		return valenceArousal{}, false
	}

	votes := 0
	var best valenceArousal
	for _, tag := range append(append(append([]string{}, enr.Emotions...), enr.NonVerbals...), enr.Delivery...) {
		v, ok := classify(strings.ToLower(tag))
		if !ok {
			continue
		}
		votes++
		if votes == 1 || v.arousal > best.arousal {
			best = v
		}
	}
	if votes == 0 {
		return personality.EmotionState{Type: personality.EmotionNeutral, Source: "kitten-asr"}
	}
	confidence := math.Min(0.85, 0.65+0.1*float64(votes-1))
	return personality.EmotionState{
		Type:       best.emotion,
		Confidence: confidence,
		Valence:    best.valence,
		Arousal:    best.arousal,
		Timestamp:  time.Now(),
		Source:     "kitten-asr",
	}
}

func applyKittenEnrichment(orch *agent.Orchestrator, enr kittenasr.Enriched) {
	if orch == nil {
		return
	}
	orch.IngestASREmotion(kittenEmotionState(enr))
}

func main() {
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)

	// Load .env file if present
	loadEnvFile(".env")

	var configPath string
	var testCloud bool
	var companionMode bool
	flag.StringVar(&configPath, "config", "config.yaml", "Path to configuration file")
	flag.BoolVar(&testCloud, "test-cloud", false, "Test cloud LLM provider and exit")
	flag.BoolVar(&companionMode, "companion", false, "Enable companion Web UI (overrides config)")
	flag.Parse()

	// Load config
	data, err := os.ReadFile(configPath)
	if err != nil {
		log.Fatalf("Failed to read config: %v", err)
	}
	var cfg models.Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		log.Fatalf("Failed to parse config: %v", err)
	}
	for _, warning := range models.ValidateConfigBytes(data) {
		log.Printf("[CONFIG] %s", warning)
	}

	// Resolve environment variable references in config
	resolveConfigEnv(&cfg)

	// Apply LLM sampling defaults if not configured (reduces hallucination / yapping).
	if cfg.LLM.Sampling.Temperature == 0 {
		cfg.LLM.Sampling.Temperature = 0.55
	}
	if cfg.LLM.Sampling.TopP == 0 {
		cfg.LLM.Sampling.TopP = 0.85
	}
	if cfg.LLM.Sampling.MaxTokens == 0 {
		cfg.LLM.Sampling.MaxTokens = 250
	}

	// Test cloud provider if requested
	if testCloud {
		log.Println("[TEST] Testing cloud LLM provider...")
		factory := llm.NewFactory(cfg)
		if err := factory.TestCloudProvider(); err != nil {
			log.Fatalf("[TEST] Cloud provider test FAILED: %v", err)
		}
		log.Println("[TEST] Cloud provider test PASSED")
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var isSpeaking int32 // atomic: 1=speaking, 0=idle
	var lastResponseTime = time.Now()
	var lastResponseMu sync.Mutex
	var lastDetected time.Time = time.Now().Add(-time.Hour)
	var sessionSamples []float32
	var ttsMu sync.Mutex // Mutex for thread-safe TTS

	// atomic: 1=speaking/assistant-audio-muting, 0=idle
	var ttsPlaying int32   // atomic: 1=playing TTS, 0=not
	var stopPlayback int32 // atomic: 1=stop current TTS playback (barge-in), 0=normal
	var lastMicRMS float64
	var lastMicMu sync.Mutex
	var sherpaMu sync.Mutex // Mutex for all other Sherpa-ONNX calls

	// Duplex coordinator: owns turn-taking policy (see duplex_adapter.go).
	// Declared early because the TTS player goroutine stages its
	// playback-edge observations (sentence starts, drain) into it; all
	// Observe calls happen on the audio-pipeline goroutine below, which is
	// the single-owner rule the coordinator requires.
	dupAdapt := newDuplexAdapter(cfg)
	defer dupAdapt.coord.Close()

	// The cognitive orchestrator is declared here so the audio pipeline's
	// offline ASR path can feed Kitten's enriched emotion tags into it once
	// it is constructed in the agentic block below.
	var orch *agent.Orchestrator

	// TinyASR engine (WASM runtime) for "tinyasr"/"multilingual" modes.
	var tinyasrEngine *tinyasr.Engine

	// pendingDuplexFinalize: a VAD segment ended and the legacy loop wants
	// to finalize; the semantic gate decides when (see duplex_adapter.go).
	var pendingDuplexFinalize bool

	// End of the last TTS playback, used by the post-TTS AEC window to keep
	// room reverberation from reaching ASR as false user input. Stored as
	// atomic UnixNano so the audio callback goroutine can read it without a
	// mutex.
	var lastTTSEndNano atomic.Int64
	// startupTTSActive gates capture while the short "System ready" phrase is
	// playing. It is separate from ttsPlaying because the startup goroutine
	// must never clear a flag owned by an agent/legacy reply.
	var startupTTSActive atomic.Bool
	// ttsDrainTail is held after the last rendered sample is written to the
	// device, while ttsPlaying is still set. It lets the hardware buffer
	// finish carrying the tail, so releasing the playback gate cannot expose
	// Mai's own voice to ASR.
	const ttsDrainTail = 300 * time.Millisecond

	// Post-TTS AEC window: continue echo cancellation for this long after
	// TTS finishes, so room reverberation doesn't pass through to ASR. This
	// matches the e7ec0fb working window; shortening it let the last TTS tail
	// reach the decoder as a phantom user turn.
	postTTSAECWindow := time.Duration(cfg.ASR.Pipeline.PostTTSAECMs) * time.Millisecond
	if postTTSAECWindow <= 0 {
		postTTSAECWindow = 2500 * time.Millisecond
	}

	// VAD-assisted endpoint backstop and hard turn cap. The decoder still
	// owns the normal endpoint; these only catch the case where a streaming
	// decoder keeps emitting text after the user has stopped.
	vadEndpointSilence := time.Duration(cfg.ASR.Pipeline.VADEndpointSilenceMs) * time.Millisecond
	if vadEndpointSilence <= 0 {
		vadEndpointSilence = 1600 * time.Millisecond
	}
	maxTurnDuration := time.Duration(cfg.ASR.Pipeline.MaxTurnSeconds * float64(time.Second))
	if maxTurnDuration <= 0 {
		maxTurnDuration = 12 * time.Second
	}

	// How often the standing mic-level line is repainted. It shares the
	// pipeline goroutine with the serial capture drain, so it must not write on
	// every frame — see levelPrintAt.
	const levelPrintInterval = 250 * time.Millisecond

	// Barge-in tuning (while TTS is playing). A real interruption is a loud,
	// sustained voice; a one-frame echo leak or a noise/reverb spike must not
	// cut Mai off mid-sentence. Detection only arms after the AEC warmup
	// window (so the filter has converged) and fires only when the residual
	// stays above BargeInThreshold * bargeInMargin for bargeInSustain straight.
	bargeInWarmup := time.Duration(cfg.Audio.BargeInWarmupMs) * time.Millisecond
	if bargeInWarmup <= 0 {
		bargeInWarmup = 400 * time.Millisecond
	}
	const bargeInMargin = 2.5 // x BargeInThreshold for real speech
	bargeInSustain := time.Duration(cfg.Audio.BargeInSustainMs) * time.Millisecond
	if bargeInSustain <= 0 {
		bargeInSustain = 150 * time.Millisecond
	}
	// Echo-coherence guard: the strongest normalised correlation between the
	// echo-cancelled residual and the speaker reference that still counts as
	// someone interrupting. Mai's own voice leaking through a canceller that has
	// not converged yet tracks the reference almost perfectly (~0.9) and is
	// rejected; another speaker is uncorrelated with it. >= 1 disables the check.
	// bargeInEchoMaxDefault is used when the config does not set one; see its
	// package-level declaration for how 0.7 was chosen.
	bargeInEchoMax := cfg.Audio.BargeInEchoMax
	if bargeInEchoMax <= 0 {
		bargeInEchoMax = bargeInEchoMaxDefault
	}
	var bargeLogNano atomic.Int64 // rate-limits the "why didn't it fire" diagnostics

	// Shared across main scope so greeting / TTS / browser-mic paths can reach the bus.
	var bus interfaces.EventBus
	var companionServer *server.Server
	var browserMicActive int32
	// Held at main scope so graceful shutdown can flush the async writer.
	var episodicMem *memory.EpisodicStore
	companionHasClient := func() bool { return companionServer != nil && companionServer.ClientCount() > 0 }
	var capture *audioCapture // forward-declared; assigned later

	// Every captured frame — local mic and browser mic alike — enters here and
	// nowhere else. The pipeline holds it and hands it to the one goroutine
	// that owns the AEC, the VAD, the ASR streams and the state machine; the
	// miniaudio callback and the bus subscriber both come back immediately.
	//
	// The pointer is atomic because the browser subscriber is wired by the
	// companion server *before* the pipeline exists: a browser client that
	// connects and speaks during startup would otherwise read the pointer
	// while it is being written. Frames submitted before the pipeline is
	// installed are dropped — there is nothing listening yet — but they are
	// dropped from the publisher's goroutine, never from the capture callback.
	var micPipe atomic.Pointer[audioPipeline]
	submitAudioFrame := func(samples []float32, fromBrowser bool) {
		p := micPipe.Load()
		if p == nil || len(samples) == 0 {
			return
		}
		p.push(micFrame{samples: samples, fromBrowser: fromBrowser})
	}

	// Echo cancellation for genuine barge-in: subtracts Mai's own TTS (echoed
	// through the mic) so only a real second speaker survives in the residual.
	echoCanceller := NewEchoCanceller(4096)

	// The queue depth is not a free parameter: it is latency, and the echo
	// canceller spends part of it. EchoCanceller.Process correlates a mic
	// frame against the newest L+n reference samples, so a frame that waited δ
	// in the queue is a frame whose speaker reference has already moved δ
	// samples ahead — the adaptive filter then has to model an echo path δ
	// longer than the real one. Report the observed capture period once, so
	// that budget is measured rather than assumed: nothing sets the device
	// period from config.capture_buffer_ms, so the frame length actually in use
	// is whatever the audio backend picked.
	//
	// The budget has two values, not one: the narrow one above is the budget
	// while the canceller is live, and the wide one is what the consumer gets
	// while Mai is silent (see audioIdleLagFrames).
	var reportFrameLen sync.Once
	reportFrame := func(n int) {
		reportFrameLen.Do(func() {
			lag := audioQueueDepth * n
			log.Printf("[AUDIO] Capture frame %d samples (%.0f ms); pipeline queue lag budget %d samples while playing and %d samples while idle, against a %d-tap canceller window.",
				n, float64(n)/16.0, lag, audioIdleLagFrames*n, echoCanceller.L)
			if lag >= echoCanceller.L {
				log.Printf("[AUDIO] WARNING: the queue lag budget (%d samples) reaches the echo canceller's %d-tap window. Barge-in coherence degrades once frames queue longer than the canceller can model — shorten the capture period or the queue depth.",
					lag, echoCanceller.L)
			}
		})
	}

	// Background-noise suppression: the mic is streamed through Sherpa-ONNX's
	// DPDFNet speech enhancer so stationary noise (laptop fans, HVAC, mains
	// hum) can no longer reach the wake-word spotter, the VAD or ASR as if it
	// were a user utterance. nil when disabled or the model is unavailable —
	// every call site then falls back to the raw-mic behaviour.
	denoiser := newDenoiseGate(newNoiseSuppressor(&cfg))
	defer denoiser.Close()

	var bargeStartNano atomic.Int64  // when the residual first crossed the barge-in gate (0 = idle)
	var ttsStartedNano atomic.Int64  // UnixNano when current TTS playback started
	var turnStartedNano atomic.Int64 // UnixNano when the current user turn began
	speechProsody := personality.NewProsodyAnalyzer()

	// Duplex session state. This is NOT yet the owner of isSpeaking /
	// ttsPlaying / stopPlayback — those atomics stay authoritative for this
	// wave and the migration that replaces them is later work. What the audio
	// path uses sessions for today is the one thing it can see for itself: that
	// a user is talking over Mai's audio. session.Classify labels that burst
	// (echo / noise / backchannel / barge-in) and Manager accumulates the
	// overlap lengths, which is the distribution a later wave needs in order to
	// stop treating "mm-hmm" and "wait, no" identically.
	sessions := session.NewManager()

	// waitForMicSilence blocks until the mic stays quiet (RMS < 0.0015 for 3 consecutive checks)
	// or a 500ms deadline is reached. Returns true if silence was detected, false if timed out.
	waitForMicSilence := func() bool {
		const (
			silenceRMS = 0.0015
			consecN    = 3
			checkEvery = 50 * time.Millisecond
		)
		consec := 0
		deadline := time.Now().Add(500 * time.Millisecond)
		for time.Now().Before(deadline) {
			lastMicMu.Lock()
			rms := lastMicRMS
			lastMicMu.Unlock()
			if rms < silenceRMS {
				consec++
				if consec >= consecN {
					return true
				}
			} else {
				consec = 0
			}
			time.Sleep(checkEvery)
		}
		return false
	}

	// thinkingChime plays a short tone to indicate LLM processing has started.
	playingChime := int32(0)
	playThinkingChime := func() {
		if !cfg.Audio.ThinkingChime || !atomic.CompareAndSwapInt32(&playingChime, 0, 1) {
			return
		}
		go func() {
			chime := generateThinkingChime(16000)
			_ = playAudio(ctx, chime, 16000, nil)
			atomic.StoreInt32(&playingChime, 0)
		}()
	}

	// Audio Lookback Buffer (1.5s at 16000Hz = 24000 samples)
	lookbackSize := 24000
	lookbackBuffer := make([]float32, lookbackSize)
	lookbackIdx := 0

	// Safety cap for offline ASR buffer: 30 seconds at 16kHz = 480000 samples.
	// If VAD never finalizes, this prevents unbounded memory growth.
	const offlineASRMaxSamples = 480000
	const offlineASRMaxDuration = 30 * time.Second

	// Start Ollama if needed
	if cfg.LLM.AutoStart && cfg.LLM.Provider == "ollama" {
		stopOllama := startOllama()
		defer stopOllama()
	}

	// Warm the local model in the background so its cold load (measured ~36s
	// at num_gpu=999) overlaps sherpa model init instead of landing inside
	// the first spoken turn. Failure is non-fatal: the first real turn then
	// simply pays the load it would have paid anyway.
	if cfg.LLM.Provider == "ollama" || cfg.LLM.HybridMode {
		go func() {
			if err := llm.NewFactory(cfg).WarmupLocal(ctx); err != nil {
				log.Printf("[OLLAMA] Startup warmup skipped: %v", err)
			}
		}()
	}

	log.Println("========================================")
	log.Println("  Mai - Offline AI Assistant")
	log.Println("========================================")

	// Kitten engine state + loader, defined before KWS so the primary engine
	// can preload in the background while KWS/VAD initialize: its streamed
	// INT4->fp32 dequant (~402MB -> ~3GB) is the longest single load at
	// startup, and pure-Go CPU work overlaps sherpa's C init cleanly. The
	// dual-mode fallback engine still loads synchronously at step 3.
	var kittenEngine *kittenasr.Pure
	var fallbackKitten *kittenasr.Pure

	// loadKittenEngine builds a Kitten pure-Go engine from config (used for
	// both the primary "kitten" model and the dual-mode fallback).
	loadKittenEngine := func() (*kittenasr.Pure, error) {
		weightsName := cfg.ASR.Kitten.Weights
		if weightsName == "" {
			weightsName = "quantized.safetensors"
		}
		tokDir := ""
		if cfg.ASR.Kitten.Tokenizer != "" {
			tokDir = join(cfg.ASR.Kitten.ModelDir, cfg.ASR.Kitten.Tokenizer)
		}
		// Kitten's scaffold wants a full language name; accept the short
		// codes used by the other ASR configs ("en").
		lang := cfg.ASR.Kitten.Language
		switch strings.ToLower(lang) {
		case "en":
			lang = "English"
		case "auto", "": // auto-detect
			lang = ""
		}
		return kittenasr.LoadPure(kittenasr.PureConfig{
			WeightsPath:  join(cfg.ASR.Kitten.ModelDir, weightsName),
			TokenizerDir: tokDir,
			Language:     lang,
			Accent:       cfg.ASR.Kitten.Accent,
			MaxNewTokens: cfg.ASR.Kitten.MaxNewTokens,
		})
	}

	type kittenLoadResult struct {
		eng *kittenasr.Pure
		err error
	}
	var kittenPreload chan kittenLoadResult
	if cfg.ASR.ActiveModel == "kitten" {
		kittenPreload = make(chan kittenLoadResult, 1)
		go func() {
			eng, err := loadKittenEngine()
			kittenPreload <- kittenLoadResult{eng: eng, err: err}
		}()
	}

	// 1. Initialize KWS (wake word)
	kwsConfig := sherpa.KeywordSpotterConfig{}
	kwsConfig.ModelConfig.Transducer.Encoder = join(cfg.KWS.ModelDir, cfg.KWS.Encoder)
	kwsConfig.ModelConfig.Transducer.Decoder = join(cfg.KWS.ModelDir, cfg.KWS.Decoder)
	kwsConfig.ModelConfig.Transducer.Joiner = join(cfg.KWS.ModelDir, cfg.KWS.Joiner)
	kwsConfig.ModelConfig.Tokens = join(cfg.KWS.ModelDir, cfg.KWS.Tokens)
	// One keyword registry only: registering the same phrases both here and on
	// the stream doubled the entries in sherpa's context graph. The per-keyword
	// "#" values in keywords are the thresholds; this global value is only a
	// fallback for a phrase that forgot to specify one.
	kwsConfig.KeywordsBuf = strings.ReplaceAll(cfg.KWS.Keywords, ",", "\n")
	kwsConfig.KeywordsBufSize = len(kwsConfig.KeywordsBuf)
	kwsConfig.KeywordsThreshold = 0.25
	kwsConfig.ModelConfig.NumThreads = cfg.KWS.NumThreads
	kwsConfig.ModelConfig.Provider = cfg.KWS.Provider

	spotter := sherpa.NewKeywordSpotter(&kwsConfig)
	if spotter == nil {
		log.Fatal("Failed to create keyword spotter")
	}
	defer sherpa.DeleteKeywordSpotter(spotter)

	kwsStream := sherpa.NewKeywordStream(spotter)
	if kwsStream == nil {
		log.Fatal("Failed to create keyword stream")
	}
	defer sherpa.DeleteOnlineStream(kwsStream)

	log.Println("[KWS] Wake word spotter ready")

	// 2. Initialize VAD
	vadConfig := sherpa.VadModelConfig{}
	vadConfig.SileroVad.Model = cfg.VAD.Model
	vadConfig.SileroVad.Threshold = cfg.VAD.Threshold
	vadConfig.SileroVad.MinSilenceDuration = cfg.VAD.MinSilenceDuration
	vadConfig.SileroVad.MinSpeechDuration = cfg.VAD.MinSpeechDuration
	vadConfig.SileroVad.MaxSpeechDuration = cfg.VAD.MaxSpeechDuration
	vadConfig.SileroVad.WindowSize = cfg.VAD.WindowSize
	vadConfig.SampleRate = 16000
	vadConfig.NumThreads = cfg.VAD.NumThreads
	vadConfig.Provider = cfg.VAD.Provider

	vadDetector := sherpa.NewVoiceActivityDetector(&vadConfig, 20)
	if vadDetector == nil {
		log.Fatal("Failed to create VAD")
	}
	defer sherpa.DeleteVoiceActivityDetector(vadDetector)

	vadBuffer := sherpa.NewCircularBuffer(10 * 16000)
	defer sherpa.DeleteCircularBuffer(vadBuffer)

	log.Println("[VAD] Voice activity detector ready")

	// 3. Initialize ASR (supports: qwen3, kitten, nemotron, omnilingual, transducer)
	var recognizer *sherpa.OnlineRecognizer
	var offlineRecognizer *sherpa.OfflineRecognizer
	var asrStream *sherpa.OnlineStream
	// Dual-mode fallback
	var fallbackOfflineRecognizer *sherpa.OfflineRecognizer

	switch cfg.ASR.ActiveModel {
	case "qwen3":
		offlineConfig := sherpa.OfflineRecognizerConfig{}
		offlineConfig.FeatConfig = sherpa.FeatureConfig{SampleRate: 16000, FeatureDim: 80}
		offlineConfig.ModelConfig.Qwen3ASR.ConvFrontend = join(cfg.ASR.Qwen3.ModelDir, cfg.ASR.Qwen3.ConvFrontend)
		offlineConfig.ModelConfig.Qwen3ASR.Encoder = join(cfg.ASR.Qwen3.ModelDir, cfg.ASR.Qwen3.Encoder)
		offlineConfig.ModelConfig.Qwen3ASR.Decoder = join(cfg.ASR.Qwen3.ModelDir, cfg.ASR.Qwen3.Decoder)
		offlineConfig.ModelConfig.Qwen3ASR.Tokenizer = join(cfg.ASR.Qwen3.ModelDir, cfg.ASR.Qwen3.Tokenizer)
		offlineConfig.ModelConfig.NumThreads = cfg.ASR.NumThreads
		offlineConfig.ModelConfig.Provider = cfg.ASR.Provider
		offlineConfig.DecodingMethod = cfg.ASR.Qwen3.DecodingMethod
		if offlineConfig.DecodingMethod == "" {
			offlineConfig.DecodingMethod = "greedy_search"
		}

		offlineRecognizer = sherpa.NewOfflineRecognizer(&offlineConfig)
		if offlineRecognizer == nil {
			log.Fatal("[ASR] Failed to create Qwen3 recognizer")
		}
		defer sherpa.DeleteOfflineRecognizer(offlineRecognizer)
		log.Println("[ASR] Offline Qwen3 recognizer ready")

	case "kitten", "multilingual":
		// Collect the background preload started before KWS init; the wait
		// here is only whatever dequant remains after KWS+VAD loads.
		var eng *kittenasr.Pure
		var err error
		if kittenPreload != nil {
			res := <-kittenPreload
			eng, err = res.eng, res.err
		} else {
			eng, err = loadKittenEngine()
		}
		if err != nil {
			log.Fatalf("[ASR] Failed to load Kitten recognizer: %v", err)
		}
		kittenEngine = eng
		log.Println("[ASR] Offline Kitten recognizer ready (pure-Go safetensors)")

	case "nemotron":
		asrConfig := sherpa.OnlineRecognizerConfig{}
		asrConfig.FeatConfig = sherpa.FeatureConfig{SampleRate: 16000, FeatureDim: 80}
		asrConfig.ModelConfig.Transducer.Encoder = join(cfg.ASR.Nemotron.ModelDir, cfg.ASR.Nemotron.Encoder)
		asrConfig.ModelConfig.Transducer.Decoder = join(cfg.ASR.Nemotron.ModelDir, cfg.ASR.Nemotron.Decoder)
		asrConfig.ModelConfig.Transducer.Joiner = join(cfg.ASR.Nemotron.ModelDir, cfg.ASR.Nemotron.Joiner)
		asrConfig.ModelConfig.Tokens = join(cfg.ASR.Nemotron.ModelDir, cfg.ASR.Nemotron.Tokens)
		asrConfig.ModelConfig.NumThreads = cfg.ASR.NumThreads
		asrConfig.ModelConfig.Provider = cfg.ASR.Provider
		asrConfig.DecodingMethod = cfg.ASR.Nemotron.DecodingMethod
		if asrConfig.DecodingMethod == "" {
			asrConfig.DecodingMethod = "greedy_search"
		}
		asrConfig.MaxActivePaths = cfg.ASR.Nemotron.MaxActivePaths
		asrConfig.EnableEndpoint = cfg.ASR.Nemotron.EnableEndpoint
		asrConfig.Rule1MinTrailingSilence = cfg.ASR.Nemotron.Rule1MinTrailingSilence
		asrConfig.Rule2MinTrailingSilence = cfg.ASR.Nemotron.Rule2MinTrailingSilence
		asrConfig.Rule3MinUtteranceLength = cfg.ASR.Nemotron.Rule3MinUtteranceLength

		recognizer = sherpa.NewOnlineRecognizer(&asrConfig)
		if recognizer == nil {
			log.Fatal("[ASR] Failed to create Nemotron recognizer")
		}
		defer sherpa.DeleteOnlineRecognizer(recognizer)

		asrStream = sherpa.NewOnlineStream(recognizer)
		if asrStream == nil {
			log.Fatal("[ASR] Failed to create Nemotron stream")
		}
		defer sherpa.DeleteOnlineStream(asrStream)
		if lang := cfg.ASR.Nemotron.Language; lang != "" {
			asrStream.SetOption("language", lang)
		}
		log.Println("[ASR] Streaming Nemotron recognizer ready")

	case "omnilingual":
		offlineConfig := sherpa.OfflineRecognizerConfig{}
		offlineConfig.FeatConfig = sherpa.FeatureConfig{SampleRate: 16000, FeatureDim: 80}
		offlineConfig.ModelConfig.ZipformerCtc.Model = join(cfg.ASR.Omnilingual.ModelDir, cfg.ASR.Omnilingual.Model)
		offlineConfig.ModelConfig.Tokens = join(cfg.ASR.Omnilingual.ModelDir, cfg.ASR.Omnilingual.Tokens)
		offlineConfig.ModelConfig.NumThreads = cfg.ASR.NumThreads
		offlineConfig.ModelConfig.Provider = cfg.ASR.Provider
		offlineConfig.DecodingMethod = "greedy_search"

		offlineRecognizer = sherpa.NewOfflineRecognizer(&offlineConfig)
		if offlineRecognizer == nil {
			log.Fatal("[ASR] Failed to create Omnilingual recognizer")
		}
		defer sherpa.DeleteOfflineRecognizer(offlineRecognizer)
		log.Println("[ASR] Offline Omnilingual recognizer ready (1600+ languages)")

	case "tinyasr":
		// TinyASR (WASM runtime) is loaded in the block below; no sherpa
		// recognizer is needed. Transcription runs on the offline worker.
		log.Println("[ASR] Offline TinyASR recognizer ready (wazero WASM)")

	case "transducer":
		asrConfig := sherpa.OnlineRecognizerConfig{}
		asrConfig.FeatConfig = sherpa.FeatureConfig{SampleRate: 16000, FeatureDim: 80}
		asrConfig.ModelConfig.Transducer.Encoder = join(cfg.ASR.Transducer.ModelDir, cfg.ASR.Transducer.Encoder)
		asrConfig.ModelConfig.Transducer.Decoder = join(cfg.ASR.Transducer.ModelDir, cfg.ASR.Transducer.Decoder)
		asrConfig.ModelConfig.Transducer.Joiner = join(cfg.ASR.Transducer.ModelDir, cfg.ASR.Transducer.Joiner)
		asrConfig.ModelConfig.Tokens = join(cfg.ASR.Transducer.ModelDir, cfg.ASR.Transducer.Tokens)
		asrConfig.ModelConfig.NumThreads = cfg.ASR.NumThreads
		asrConfig.ModelConfig.Provider = cfg.ASR.Provider
		asrConfig.DecodingMethod = cfg.ASR.Transducer.DecodingMethod
		if asrConfig.DecodingMethod == "" {
			asrConfig.DecodingMethod = "greedy_search"
		}
		asrConfig.MaxActivePaths = cfg.ASR.Transducer.MaxActivePaths
		asrConfig.EnableEndpoint = cfg.ASR.Transducer.EnableEndpoint
		asrConfig.Rule1MinTrailingSilence = cfg.ASR.Transducer.Rule1MinTrailingSilence
		asrConfig.Rule2MinTrailingSilence = cfg.ASR.Transducer.Rule2MinTrailingSilence
		asrConfig.Rule3MinUtteranceLength = cfg.ASR.Transducer.Rule3MinUtteranceLength

		recognizer = sherpa.NewOnlineRecognizer(&asrConfig)
		if recognizer == nil {
			log.Fatal("[ASR] Failed to create Transducer recognizer")
		}
		defer sherpa.DeleteOnlineRecognizer(recognizer)

		asrStream = sherpa.NewOnlineStream(recognizer)
		if asrStream == nil {
			log.Fatal("[ASR] Failed to create Transducer stream")
		}
		defer sherpa.DeleteOnlineStream(asrStream)
		log.Println("[ASR] Streaming Transducer recognizer ready")

	default:
		log.Fatalf("[ASR] Unknown active_model: %q (valid: qwen3, kitten, nemotron, omnilingual, transducer)", cfg.ASR.ActiveModel)
	}

	// The streaming recognizer runs on its own goroutine. This is the
	// decoupling that keeps a 560ms chunk decode from stalling the capture
	// drain; the audio pipeline only copies a frame into this queue.
	var streaming *streamingASR
	if recognizer != nil && asrStream != nil {
		depth := cfg.ASR.Pipeline.ASRQueueDepth
		if depth <= 0 {
			depth = defaultASRQueueDepth
		}
		streaming = newStreamingASR(recognizer, asrStream, depth)
		defer streaming.Stop()
		log.Printf("[ASR] Decoupled streaming decoder worker ready (queue=%d frames)", depth)
	}

	// TinyASR streaming (WASM runtime) for "tinyasr" mode. Uses TinyASR's
	// live session API for partials + end-of-turn detection instead of the
	// buffered file API. LID runs on the first ~2 s of speech, then the
	// session streams.
	var tinyasrStreaming *tinyasrStreamingASR
	if tinyasrEngine != nil && cfg.ASR.ActiveModel == "tinyasr" {
		depth := cfg.ASR.Pipeline.ASRQueueDepth
		if depth <= 0 {
			depth = defaultASRQueueDepth
		}
		tinyasrStreaming = newTinyASRStreamingASR(tinyasrEngine, depth)
		defer tinyasrStreaming.Stop()
		log.Printf("[ASR] TinyASR streaming decoder ready (queue=%d frames)", depth)
	}

	// TinyASR (offline, WASM runtime) for "tinyasr"/"multilingual" modes.
	// Loaded here so it is ready before decodeOffline runs; failures are
	// non-fatal and fall back to Kitten (English) at decode time.
	if cfg.ASR.ActiveModel == "tinyasr" || cfg.ASR.ActiveModel == "multilingual" {
		vadModel := cfg.ASR.TinyASR.VADModel
		if vadModel == "" {
			vadModel = cfg.VAD.Model
		}
		eng, err := tinyasr.New(tinyasr.Config{
			WASMPath:            join("", cfg.ASR.TinyASR.WASMPath),
			ModelDir:            cfg.ASR.TinyASR.ModelDir,
			EnglishModel:        cfg.ASR.TinyASR.EnglishModel,
			MalayalamModel:      cfg.ASR.TinyASR.MalayalamModel,
			LIDModel:            cfg.ASR.TinyASR.LIDModel,
			VADModel:            vadModel,
			Candidates:          cfg.ASR.TinyASR.Candidates,
			ConfidenceThreshold: cfg.ASR.TinyASR.ConfidenceThreshold,
			Beam:                uint32(cfg.ASR.TinyASR.Beam),
			LowCPU:              cfg.ASR.TinyASR.LowCPU,
		})
		if err != nil {
			log.Printf("[ASR] TinyASR failed to load: %v (falling back to Kitten/English)", err)
		} else {
			tinyasrEngine = eng
			defer tinyasrEngine.Close()
			log.Printf("[ASR] TinyASR ready (langs en=%v ml=%v)", func() []string {
				if eng.English != nil {
					return eng.English.Langs()
				}
				return nil
			}(), func() []string {
				if eng.Malayalam != nil {
					return eng.Malayalam.Langs()
				}
				return nil
			}())
		}
	}

	// Initialize dual-mode fallback recognizer if enabled
	if cfg.ASR.DualMode.Enabled && cfg.ASR.DualMode.FallbackModel != "" {
		switch cfg.ASR.DualMode.FallbackModel {
		case "qwen3":
			fbConfig := sherpa.OfflineRecognizerConfig{}
			fbConfig.FeatConfig = sherpa.FeatureConfig{SampleRate: 16000, FeatureDim: 80}
			fbConfig.ModelConfig.Qwen3ASR.ConvFrontend = join(cfg.ASR.Qwen3.ModelDir, cfg.ASR.Qwen3.ConvFrontend)
			fbConfig.ModelConfig.Qwen3ASR.Encoder = join(cfg.ASR.Qwen3.ModelDir, cfg.ASR.Qwen3.Encoder)
			fbConfig.ModelConfig.Qwen3ASR.Decoder = join(cfg.ASR.Qwen3.ModelDir, cfg.ASR.Qwen3.Decoder)
			fbConfig.ModelConfig.Qwen3ASR.Tokenizer = join(cfg.ASR.Qwen3.ModelDir, cfg.ASR.Qwen3.Tokenizer)
			fbConfig.ModelConfig.NumThreads = cfg.ASR.NumThreads
			fbConfig.ModelConfig.Provider = cfg.ASR.Provider
			fbConfig.DecodingMethod = "greedy_search"
			fallbackOfflineRecognizer = sherpa.NewOfflineRecognizer(&fbConfig)
		case "omnilingual":
			fbConfig := sherpa.OfflineRecognizerConfig{}
			fbConfig.FeatConfig = sherpa.FeatureConfig{SampleRate: 16000, FeatureDim: 80}
			fbConfig.ModelConfig.ZipformerCtc.Model = join(cfg.ASR.Omnilingual.ModelDir, cfg.ASR.Omnilingual.Model)
			fbConfig.ModelConfig.Tokens = join(cfg.ASR.Omnilingual.ModelDir, cfg.ASR.Omnilingual.Tokens)
			fbConfig.ModelConfig.NumThreads = cfg.ASR.NumThreads
			fbConfig.ModelConfig.Provider = cfg.ASR.Provider
			fbConfig.DecodingMethod = "greedy_search"
			fallbackOfflineRecognizer = sherpa.NewOfflineRecognizer(&fbConfig)
		case "kitten":
			eng, err := loadKittenEngine()
			if err != nil {
				log.Printf("[ASR] Dual-mode Kitten fallback failed to load: %v", err)
			} else {
				fallbackKitten = eng
				log.Println("[ASR] Dual-mode fallback ready: kitten")
			}
		}
		if fallbackOfflineRecognizer != nil {
			defer sherpa.DeleteOfflineRecognizer(fallbackOfflineRecognizer)
			log.Printf("[ASR] Dual-mode fallback ready: %s\n", cfg.ASR.DualMode.FallbackModel)
		}
	}

	_ = fallbackOfflineRecognizer // used in dual-mode audio processing below

	// decodeOffline transcribes one buffered utterance with whichever
	// offline engine is active (Kitten pure-Go, or a sherpa recognizer).
	decodeOffline := func(samples []float32) string {
		if kittenEngine != nil && cfg.ASR.ActiveModel != "multilingual" {
			if cfg.ASR.Kitten.Enrichment {
				// Phase-0 probe + side-channel: the exact tags this INT4
				// checkpoint emits on real speech are logged here; clean text
				// stays identical to StripMarkup and no markup reaches the LLM.
				raw, err := kittenEngine.TranscribeEnriched(samples)
				if err != nil {
					log.Printf("[ASR] Kitten transcribe error: %v", err)
					return ""
				}
				enr := kittenasr.ParseEnriched(raw)
				log.Printf("[KITTEN-ENRICHED] text=%q emotions=%v delivery=%v nonverbals=%v pauses=%v emphasis=%v accent=%q",
					enr.Text, enr.Emotions, enr.Delivery, enr.NonVerbals, enr.Pauses, enr.Emphasis, enr.Accent)
				applyKittenEnrichment(orch, enr)
				return enr.Text
			}
			text, err := kittenEngine.Transcribe(samples)
			if err != nil {
				log.Printf("[ASR] Kitten transcribe error: %v", err)
				return ""
			}
			return text
		}
		if cfg.ASR.ActiveModel == "multilingual" {
			// LID routes English -> Kitten (accent + enrichment), Malayalam
			// -> TinyASR. Low confidence / failure falls back to Kitten.
			if tinyasrEngine != nil {
				lang, p, ok := tinyasrEngine.LID.DetectLanguage(samples, cfg.ASR.TinyASR.Candidates)
				log.Printf("[ASR] LID -> %q (p=%.3f, ok=%v)", lang, p, ok)
				if ok && p >= float32(cfg.ASR.TinyASR.ConfidenceThreshold) &&
					(lang == "ml" || lang == "ta" || lang == "te" || lang == "kn") {
					text, err := tinyasrEngine.TranscribeLang(samples, lang)
					if err == nil && text != "" {
						return text
					}
					if err != nil {
						log.Printf("[ASR] TinyASR error: %v, falling back to Kitten", err)
					}
				}
			}
			if kittenEngine != nil {
				if cfg.ASR.Kitten.Enrichment {
					raw, err := kittenEngine.TranscribeEnriched(samples)
					if err != nil {
						log.Printf("[ASR] Kitten transcribe error: %v", err)
						return ""
					}
					enr := kittenasr.ParseEnriched(raw)
					log.Printf("[KITTEN-ENRICHED] text=%q emotions=%v delivery=%v nonverbals=%v pauses=%v emphasis=%v accent=%q",
						enr.Text, enr.Emotions, enr.Delivery, enr.NonVerbals, enr.Pauses, enr.Emphasis, enr.Accent)
					applyKittenEnrichment(orch, enr)
					return enr.Text
				}
				text, err := kittenEngine.Transcribe(samples)
				if err != nil {
					log.Printf("[ASR] Kitten transcribe error: %v", err)
					return ""
				}
				return text
			}
		}
		if cfg.ASR.ActiveModel == "tinyasr" && tinyasrEngine != nil {
			text, err := tinyasrEngine.Transcribe(samples)
			if err != nil {
				log.Printf("[ASR] TinyASR transcribe error: %v", err)
				return ""
			}
			return text
		}
		if offlineRecognizer == nil {
			return ""
		}
		offlineStream := sherpa.NewOfflineStream(offlineRecognizer)
		defer sherpa.DeleteOfflineStream(offlineStream)
		// Set language for models that support it (qwen3, omnilingual)
		var lang string
		switch cfg.ASR.ActiveModel {
		case "qwen3":
			lang = cfg.ASR.Qwen3.Language
		case "omnilingual":
			lang = cfg.ASR.Omnilingual.Language
		}
		if lang != "" && lang != "auto" {
			offlineStream.SetOption("language", lang)
		}
		offlineStream.AcceptWaveform(16000, samples)
		offlineRecognizer.Decode(offlineStream)
		result := offlineStream.GetResult()
		if result != nil {
			// Dual-mode: if the primary model tagged this utterance with a
			// fallback language, re-decode it with the Kitten fallback.
			if fallbackKitten != nil && cfg.ASR.DualMode.Enabled &&
				langInList(result.Lang, cfg.ASR.DualMode.FallbackLanguages) {
				if text, err := fallbackKitten.Transcribe(samples); err == nil && text != "" {
					log.Printf("[ASR] Dual-mode: lang %q routed to Kitten fallback", result.Lang)
					return text
				}
			}
			return result.Text
		}
		return ""
	}

	// The offline decoder runs on its own goroutine (asr_offline_worker.go):
	// the pipeline goroutine only submits a copy of the buffered utterance and
	// polls the result per frame, so a multi-second decode no longer stalls
	// frame intake. Built only when an offline engine is active. The deferred
	// Stop runs before the deferred DeleteOfflineRecognizer above frees the
	// recognizer this worker's decode func closes over.
	var offlineWorker *offlineASRWorker
	if offlineRecognizer != nil || kittenEngine != nil || tinyasrEngine != nil {
		offlineWorker = newOfflineASRWorker(decodeOffline, defaultOfflineASRQueueDepth)
		defer offlineWorker.Stop()
		log.Printf("[ASR] Decoupled offline decoder worker ready (queue=%d jobs)", defaultOfflineASRQueueDepth)
	}

	// 4. Initialize TTS
	usingCustomPocket := cfg.TTS.ActiveModel == "pocket" && cfg.TTS.Pocket.Bundle != ""
	var tts *sherpa.OfflineTts
	var pocketTTS *pockettts.Engine
	ttsSampleRate := 0

	if usingCustomPocket {
		voice := cfg.TTS.Pocket.Voice
		if cfg.TTS.VoiceCloning.Enabled && cfg.TTS.VoiceCloning.ReferenceAudio != "" {
			voice = cfg.TTS.VoiceCloning.ReferenceAudio
		}
		var err error
		pocketTTS, err = pockettts.New(pockettts.Config{
			ModelDir:        cfg.TTS.Pocket.ModelDir,
			Bundle:          cfg.TTS.Pocket.Bundle,
			Tokenizer:       cfg.TTS.Pocket.Tokenizer,
			BosBeforeVoice:  cfg.TTS.Pocket.BosBeforeVoice,
			LmFlow:          cfg.TTS.Pocket.LmFlow,
			LmMain:          cfg.TTS.Pocket.LmMain,
			Encoder:         cfg.TTS.Pocket.Encoder,
			Decoder:         cfg.TTS.Pocket.Decoder,
			TextConditioner: cfg.TTS.Pocket.TextConditioner,
			Precision:       cfg.TTS.Pocket.Precision,
			Temperature:     cfg.TTS.Pocket.Temperature,
			LSDSteps:        cfg.TTS.Pocket.LSDSteps,
			NumThreads:      cfg.TTS.NumThreads,
			Voice:           voice,
		})
		if err != nil {
			log.Fatalf("Failed to create custom Pocket TTS: %v", err)
		}
		defer pocketTTS.Close()
		ttsSampleRate = pocketTTS.SampleRate()
		log.Printf("[TTS] Custom Pocket bundle ready: %s (voice: %s)", cfg.TTS.Pocket.ModelDir, voice)
	} else {
		ttsConfig := sherpa.OfflineTtsConfig{}
		ttsConfig.Model.NumThreads = cfg.TTS.NumThreads
		ttsConfig.Model.Debug = cfg.TTS.Debug
		ttsConfig.Model.Provider = cfg.TTS.Provider

		switch cfg.TTS.ActiveModel {
		case "supertonic":
			ttsConfig.Model.Supertonic.DurationPredictor = join(cfg.TTS.Supertonic.ModelDir, cfg.TTS.Supertonic.DurationPredictor)
			ttsConfig.Model.Supertonic.TextEncoder = join(cfg.TTS.Supertonic.ModelDir, cfg.TTS.Supertonic.TextEncoder)
			ttsConfig.Model.Supertonic.VectorEstimator = join(cfg.TTS.Supertonic.ModelDir, cfg.TTS.Supertonic.VectorEstimator)
			ttsConfig.Model.Supertonic.Vocoder = join(cfg.TTS.Supertonic.ModelDir, cfg.TTS.Supertonic.Vocoder)
			ttsConfig.Model.Supertonic.TtsJson = join(cfg.TTS.Supertonic.ModelDir, cfg.TTS.Supertonic.TTSJson)
			ttsConfig.Model.Supertonic.UnicodeIndexer = join(cfg.TTS.Supertonic.ModelDir, cfg.TTS.Supertonic.UnicodeIndexer)
			ttsConfig.Model.Supertonic.VoiceStyle = join(cfg.TTS.Supertonic.ModelDir, cfg.TTS.Supertonic.VoiceStyle)
		case "kokoro":
			ttsConfig.Model.Kokoro.Model = join(cfg.TTS.Kokoro.ModelDir, cfg.TTS.Kokoro.Model)
			ttsConfig.Model.Kokoro.Voices = join(cfg.TTS.Kokoro.ModelDir, cfg.TTS.Kokoro.Voices)
			ttsConfig.Model.Kokoro.Tokens = join(cfg.TTS.Kokoro.ModelDir, cfg.TTS.Kokoro.Tokens)
			ttsConfig.Model.Kokoro.DataDir = join(cfg.TTS.Kokoro.ModelDir, cfg.TTS.Kokoro.DataDir)
			if cfg.TTS.Kokoro.Lexicon != "" {
				ttsConfig.Model.Kokoro.Lexicon = join(cfg.TTS.Kokoro.ModelDir, cfg.TTS.Kokoro.Lexicon)
			}
			ttsConfig.Model.Kokoro.Lang = cfg.TTS.Kokoro.Lang
			ttsConfig.Model.Kokoro.LengthScale = cfg.TTS.Kokoro.LengthScale
		case "pocket":
			ttsConfig.Model.Pocket.LmFlow = join(cfg.TTS.Pocket.ModelDir, cfg.TTS.Pocket.LmFlow)
			ttsConfig.Model.Pocket.LmMain = join(cfg.TTS.Pocket.ModelDir, cfg.TTS.Pocket.LmMain)
			ttsConfig.Model.Pocket.Encoder = join(cfg.TTS.Pocket.ModelDir, cfg.TTS.Pocket.Encoder)
			ttsConfig.Model.Pocket.Decoder = join(cfg.TTS.Pocket.ModelDir, cfg.TTS.Pocket.Decoder)
			ttsConfig.Model.Pocket.TextConditioner = join(cfg.TTS.Pocket.ModelDir, cfg.TTS.Pocket.TextConditioner)
			ttsConfig.Model.Pocket.VocabJson = join(cfg.TTS.Pocket.ModelDir, cfg.TTS.Pocket.VocabJson)
			ttsConfig.Model.Pocket.TokenScoresJson = join(cfg.TTS.Pocket.ModelDir, cfg.TTS.Pocket.TokenScoresJson)
			if n := cfg.TTS.Pocket.VoiceEmbeddingCacheCapacity; n > 0 {
				ttsConfig.Model.Pocket.VoiceEmbeddingCacheCapacity = n
			}
		case "zipvoice":
			ttsConfig.Model.Zipvoice.Encoder = join(cfg.TTS.ZipVoice.ModelDir, cfg.TTS.ZipVoice.Encoder)
			ttsConfig.Model.Zipvoice.Decoder = join(cfg.TTS.ZipVoice.ModelDir, cfg.TTS.ZipVoice.Decoder)
			ttsConfig.Model.Zipvoice.DataDir = join(cfg.TTS.ZipVoice.ModelDir, cfg.TTS.ZipVoice.DataDir)
			ttsConfig.Model.Zipvoice.Lexicon = join(cfg.TTS.ZipVoice.ModelDir, cfg.TTS.ZipVoice.Lexicon)
			ttsConfig.Model.Zipvoice.Tokens = join(cfg.TTS.ZipVoice.ModelDir, cfg.TTS.ZipVoice.Tokens)
			ttsConfig.Model.Zipvoice.Vocoder = cfg.TTS.ZipVoice.Vocoder
		}

		tts = sherpa.NewOfflineTts(&ttsConfig)
		if tts == nil {
			log.Fatal("Failed to create TTS")
		}
		defer sherpa.DeleteOfflineTts(tts)
		ttsSampleRate = tts.SampleRate()
	}

	// Get TTS output sample rate and create resamplers for browser (44.1k)
	// and echo reference (16k).
	log.Printf("[TTS] Engine sample rate: %d Hz", ttsSampleRate)
	if cfg.TTS.ActiveModel == "pocket" {
		mode := "buffered"
		if cfg.TTS.Pocket.Streaming {
			mode = "streaming"
		}
		log.Printf("[TTS] Pocket audio delivery: %s", mode)
	}
	ttsToBrowserResampler := newResampler(ttsSampleRate, 44100)
	ttsToEchoResampler := newResampler(ttsSampleRate, 16000)
	ttsDefaultSpeed := cfg.TTS.BaseSpeed
	if ttsDefaultSpeed == 0 {
		ttsDefaultSpeed = cfg.TTS.Supertonic.Speed
	}
	if ttsDefaultSpeed == 0 {
		ttsDefaultSpeed = 1.0
	}

	// Voice cloning: load reference audio if enabled and active Sherpa model
	// supports it. The custom Pocket runtime loads its reference WAV directly.
	//
	// The official Sherpa Pocket export ships no built-in voice, so a reference
	// WAV is mandatory: without one GetVoiceEmbedding returns null and Generate
	// produces silence. A missing/unreadable file must therefore be a loud
	// failure rather than a silent mute.
	pocketNeedsReference := cfg.TTS.ActiveModel == "pocket" && !usingCustomPocket
	referenceAudioPath := cfg.TTS.VoiceCloning.ReferenceAudio
	if cfg.TTS.VoiceCloning.Enabled && referenceAudioPath == "" && pocketNeedsReference {
		referenceAudioPath = cfg.TTS.Pocket.Voice
	}

	var refAudio []float32
	var refSampleRate int
	voiceCloneEnabled := cfg.TTS.VoiceCloning.Enabled &&
		!usingCustomPocket && (cfg.TTS.ActiveModel == "pocket" || cfg.TTS.ActiveModel == "zipvoice")
	if voiceCloneEnabled && referenceAudioPath != "" {
		wav := sherpa.ReadWaveMultiChannel(referenceAudioPath)
		if wav != nil && wav.SamplesPerChannel > 0 && wav.SampleRate > 0 {
			// Mix down to mono if stereo. ReadWaveMultiChannel returns
			// channel-major (planar) data: channel ch starts at
			// ch*SamplesPerChannel.
			if wav.ChannelCount > 1 {
				mono := make([]float32, wav.SamplesPerChannel)
				for i := 0; i < wav.SamplesPerChannel; i++ {
					sum := float32(0)
					for ch := 0; ch < wav.ChannelCount; ch++ {
						sum += wav.Samples[ch*wav.SamplesPerChannel+i]
					}
					mono[i] = sum / float32(wav.ChannelCount)
				}
				refAudio = mono
			} else {
				refAudio = make([]float32, wav.SamplesPerChannel)
				copy(refAudio, wav.Samples[:wav.SamplesPerChannel])
			}
			refSampleRate = wav.SampleRate
			channels := wav.ChannelCount
			fullLen := len(refAudio)
			if maxSeconds := cfg.TTS.VoiceCloning.MaxReferenceAudioLen; maxSeconds > 0 {
				maxSamples := int(float64(refSampleRate) * float64(maxSeconds))
				if maxSamples > 0 && len(refAudio) > maxSamples {
					refAudio = refAudio[:maxSamples]
				}
			}
			wav.Release()
			log.Printf("[TTS] Voice cloning loaded: %s (%d samples, %d Hz, %d ch)", referenceAudioPath, len(refAudio), refSampleRate, channels)
			if len(refAudio) < fullLen {
				log.Printf("[TTS] Voice cloning reference limited to %.1fs of %.1fs by voice_cloning.max_reference_audio_len — raise it for a stronger clone",
					float64(len(refAudio))/float64(refSampleRate), float64(fullLen)/float64(refSampleRate))
			}
		} else {
			sr := 0
			ns := 0
			if wav != nil {
				sr = wav.SampleRate
				ns = wav.SamplesPerChannel
				wav.Release()
			}
			if pocketNeedsReference {
				log.Fatalf("[TTS] Voice cloning reference %q could not be read (sample_rate=%d, samples=%d). "+
					"The Pocket model has no built-in voice, so it cannot synthesize without a reference WAV. "+
					"Fix voice_cloning.reference_audio (PCM16 WAV) or point pocket.voice at one.",
					referenceAudioPath, sr, ns)
			}
			log.Printf("[TTS] WARNING: Failed to load reference audio %s (sample_rate=%d, samples=%d), falling back to default voice",
				referenceAudioPath, sr, ns)
			voiceCloneEnabled = false
		}
	}
	if pocketNeedsReference && refAudio == nil {
		log.Fatalf("[TTS] Pocket requires a voice-cloning reference WAV: set tts.voice_cloning.enabled=true with " +
			"voice_cloning.reference_audio (PCM16 WAV), or point pocket.voice at one. Without it Pocket generates silence.")
	}

	// Pocket's flow-matching sampler is stochastic: every frame is seeded from
	// Gaussian noise. Left at the engine default (temperature 0.7, random seed)
	// the same sentence comes back with a different timbre and level each time,
	// which makes a cloned voice sound unstable. These knobs pin it down.
	pocketExtra := map[string]any{}
	if t := cfg.TTS.Pocket.Temperature; t > 0 {
		pocketExtra["temperature"] = t
	}
	if cfg.TTS.Pocket.Seed != nil {
		pocketExtra["seed"] = *cfg.TTS.Pocket.Seed
	}
	if len(pocketExtra) > 0 {
		if encoded, err := json.Marshal(pocketExtra); err == nil {
			log.Printf("[TTS] Pocket sampling pinned: %s", string(encoded))
		}
	}
	if cfg.TTS.ActiveModel == "pocket" && cfg.TTS.Pocket.Seed == nil {
		log.Printf("[TTS] Pocket seed not set — voice timbre and loudness will vary per sentence. " +
			"Set tts.pocket.seed (e.g. 42) for a stable clone.")
	}

	// Makeup gain: style presets attenuate ("calm" = 0.9) and Pocket ignores
	// speed entirely, so a preset can only ever make Pocket quieter. This
	// restores the level without disabling the style's expression.
	ttsOutputGain := cfg.TTS.OutputGain
	if ttsOutputGain <= 0 {
		ttsOutputGain = 1.0
	}
	if ttsOutputGain != 1.0 {
		log.Printf("[TTS] Output gain: %.2fx", ttsOutputGain)
	}

	// Pitch shifting runs on the decoded audio, so it is the one expressive
	// control that works on Pocket (whose ONNX graph ignores speed). It is off
	// unless enabled: per-sentence pitch changes trade vocal consistency for
	// expression, and a clone is recognised by its consistency.
	// The exciter is the fix for the band-limited model's dull top end: Pocket is
	// 24 kHz, so its real content stops near 12 kHz and nothing can put that
	// back. Synthesising harmonics into the air band restores the brightness
	// perceptually. 0 disables it.
	exciterCfg := defaultExciterConfig(ttsSampleRate, float64(cfg.TTS.ExciterAmount))
	if !cfg.TTS.PitchShift {
		log.Printf("[TTS] Pitch shaping off (tts.pitch_shift) — all sentences keep the style's pitch")
	}
	if exciterCfg.amount > 0 {
		log.Printf("[TTS] Brightness exciter on (amount=%.2f, presence>=%.0f Hz, air %.0f-%.0f Hz)",
			exciterCfg.amount, exciterCfg.presence, exciterCfg.bandLo, exciterCfg.bandHi)
	}
	// Loudness normalisation. Measured Pocket output is -25.3 dBFS RMS, about
	// 9 dB below normal program level, and the makeup gain only cancels the
	// style preset's 0.9 — so the engine's own deficit used to reach the speaker
	// untouched, which is what "the volume is at 100% but she sounds quiet" is.
	voiceTargetRMS := 0.0
	if cfg.TTS.NormalizeLoudness == nil || *cfg.TTS.NormalizeLoudness {
		targetDB := cfg.TTS.TargetLoudnessDBFS
		if targetDB >= 0 {
			targetDB = voiceTargetRMSDefault
		}
		voiceTargetRMS = dbfsToLinear(targetDB)
		log.Printf("[TTS] Loudness normalisation on (target %.1f dBFS, peak ceiling %.2f)",
			targetDB, limiterCeiling)
	} else {
		log.Printf("[TTS] Loudness normalisation off — the engine's raw output level reaches the speaker")
	}

	// synthesize picks the right TTS method based on active model and voice
	// cloning config. Pocket audio delivery is controlled by pocket.streaming;
	// other models continue through Sherpa's GenerationConfig API.
	synthesize := func(text string, speed float32, cb func([]float32) bool) {
		// Sherpa exposes Pocket audio through a callback. Keep that callback
		// streaming by default, but allow a config switch to collect the whole
		// utterance before playback. The stop check is still honored while the
		// model is generating so barge-in can interrupt buffered generation.
		streamAudio := cfg.TTS.ActiveModel != "pocket" || cfg.TTS.Pocket.Streaming
		deliver := cb
		var buffered []float32
		if !streamAudio {
			deliver = func(samples []float32) bool {
				if atomic.LoadInt32(&stopPlayback) != 0 {
					return false
				}
				if len(samples) > 0 {
					buffered = append(buffered, samples...)
				}
				return true
			}
		}

		if pocketTTS != nil {
			ttsMu.Lock()
			err := pocketTTS.Generate(text, speed, deliver)
			ttsMu.Unlock()
			if err != nil && !errors.Is(err, pockettts.ErrGenerationStopped) {
				log.Printf("[TTS] Custom Pocket generation failed: %v", err)
			}
		} else {
			// Build the per-request config.
			// Supertonic needs NumSteps + Extra (lang). Kokoro needs Sid + Extra (lang).
			// Pocket/ZipVoice need Speed + ReferenceAudio (+ Pocket's sampling extras).
			genCfg := &sherpa.GenerationConfig{
				Speed: speed,
				Sid:   cfg.TTS.Supertonic.Sid, // Default speaker id; kokoro overrides with its own below
			}
			if cfg.TTS.ActiveModel == "supertonic" {
				genCfg.NumSteps = cfg.TTS.Supertonic.NumSteps
				if cfg.TTS.Supertonic.Extra != "" {
					genCfg.Extra = json.RawMessage(cfg.TTS.Supertonic.Extra)
				}
			} else if cfg.TTS.ActiveModel == "kokoro" {
				genCfg.Sid = cfg.TTS.Kokoro.Sid
				// Kokoro uses Extra for language (e.g., {"lang": "en-us"})
				if cfg.TTS.Kokoro.Lang != "" {
					genCfg.Extra = json.RawMessage(fmt.Sprintf(`{"lang": "%s"}`, cfg.TTS.Kokoro.Lang))
				}
			}
			// Voice cloning reference (Pocket/ZipVoice). The reference must ride
			// on the same request as the sampling extras, otherwise a cloned
			// Pocket request would silently fall back to the engine's random
			// seed/temperature and the voice would drift sentence to sentence.
			if voiceCloneEnabled && refAudio != nil {
				genCfg.ReferenceAudio = refAudio
				genCfg.ReferenceSampleRate = refSampleRate
				genCfg.ReferenceText = cfg.TTS.VoiceCloning.ReferenceText
			}
			// Pocket's extras are Pocket-specific: zipvoice ignores unknown
			// extra keys but should not receive them at all. max_frames is
			// set per sentence from its length: without it an input that
			// never trips Pocket's EOS logit (measured: "Hmm.") runs the
			// default 500 frames = 40 s of audio, stalling the serial TTS
			// renderer for ~30 s before the first chunk.
			if cfg.TTS.ActiveModel == "pocket" {
				extra := make(map[string]any, len(pocketExtra)+1)
				for k, v := range pocketExtra {
					extra[k] = v
				}
				extra["max_frames"] = pocketMaxFrames(text)
				if encoded, err := json.Marshal(extra); err == nil {
					genCfg.Extra = encoded
				}
			}
			ttsMu.Lock()
			tts.GenerateWithConfig(text, genCfg, func(samples []float32, _ float32) bool {
				return deliver(samples)
			})
			ttsMu.Unlock()
		}

		if !streamAudio && atomic.LoadInt32(&stopPlayback) == 0 && len(buffered) > 0 {
			cb(buffered)
		}
	}

	// Realtime TTS: streamed sentences are enqueued here and played one at a
	// time by a single player goroutine, so the first audio starts as soon as
	// the first sentence is ready and playback never overlaps. The ttsItem type
	// and drainTTSBatch live in tts_batch.go.
	ttsSentCh := make(chan ttsItem, 64)
	// ttsRenderedCh carries the renderer's output to the player: sentences are
	// synthesized AHEAD of playback (prefetch) so synthesis latency overlaps
	// with the audio of the previous sentence instead of pausing between them.
	// Capped and backpressured: when full, the renderer blocks on synthesis
	// completion, bounding prefetch memory (~4 sentences of 44.1kHz audio).
	ttsRenderedCh := make(chan ttsItem, 4)
	// latestTurn is the newest turn id handed to the queue. The player reads it
	// to drop the tail of an answer the user already interrupted: those
	// superseded sentences sit AHEAD of the new turn in the FIFO queue, so
	// comparing against what is playing right now can never see them.
	var latestTurn atomic.Int64
	// ttsShutdown stops the TTS player; ttsWG tracks every goroutine that can
	// be inside sherpa's GenerateWithConfig. Both are joined during shutdown
	// BEFORE the deferred DeleteOfflineTts frees the engine — destroying it
	// mid-generation is an access violation.
	var ttsWG sync.WaitGroup
	ttsShutdown := make(chan struct{})

	log.Printf("[TTS] Synthesizer ready (%s)", cfg.TTS.ActiveModel)

	// Sentence index within the current TTS turn, for humanize jitter seeding
	// (see tts_humanize.go). speak is called sequentially per turn, so a single
	// (seq, counter) pair suffices: a new seq resets the counter, and a
	// superseded turn's counter is simply abandoned. seq==0 (turn-less
	// one-shots) keeps counting on the same pair.
	var humanizeMu sync.Mutex
	var humanizeSeq int64 = -1
	var humanizeIdx int64
	nextHumanizeIdx := func(seq int64) int64 {
		humanizeMu.Lock()
		defer humanizeMu.Unlock()
		if seq != humanizeSeq {
			humanizeSeq = seq
			humanizeIdx = 0
		}
		idx := humanizeIdx
		humanizeIdx++
		return idx
	}
	// ttsHumanize is the tts.humanize gate (nil = enabled, like the other
	// *bool switches). False = exact legacy adapter parameters per sentence.
	ttsHumanize := cfg.TTS.Humanize == nil || *cfg.TTS.Humanize
	if ttsHumanize {
		log.Printf("[TTS] Per-sentence humanize jitter on (speed ±%.1f%%, pitch ±%.1f%% when tts.pitch_shift is on)",
			humanizeSpeedSpread*100, humanizePitchSpread*100)
	}

	// speak enqueues a sentence for the renderer + streaming player below.
	// Keeping a single consumer serializes all TTS so sentences never
	// overlap, and lets barge-in drain the queue.
	speak := func(text string, speed, volume, pitch float32, seq int64) {
		if speed == 0 {
			speed = ttsDefaultSpeed
		}
		if volume == 0 {
			volume = 1.0
		}
		if ttsHumanize {
			idx := nextHumanizeIdx(seq)
			speed, pitch = applyHumanize(speed, pitch, seq, idx, true, cfg.TTS.PitchShift)
		}
		if seq > 0 {
			latestTurn.Store(seq)
		}
		ttsSentCh <- ttsItem{text: text, speed: speed, volume: volume, pitch: pitch, seq: seq}
	}

	// speakTurn says a complete, self-contained utterance: the sentence plus the
	// end-of-turn marker. Used by one-shot callers so the player finalizes the
	// transcript as soon as the sentence has been spoken instead of waiting for
	// a marker that never comes.
	speakTurn := func(text string, speed, volume, pitch float32, seq int64) {
		speak(text, speed, volume, pitch, seq)
		ttsSentCh <- ttsItem{seq: seq, final: true}
	}

	// effectivePitch is the pitch renderSentence actually applies: shaping
	// is opt-in, so most sentences run at unity (and can stream chunk-wise).
	effectivePitch := func(p float32) float32 {
		if !cfg.TTS.PitchShift || p == 0 {
			return 1.0
		}
		return p
	}

	// renderSentence synthesizes ONE sentence ahead of playback (prefetch). It
	// is called by the renderer goroutine while the previous sentence is still
	// playing, so Supertonic's ~0.6-2.2s synthesis latency overlaps with audio
	// instead of appearing as a silent gap between sentences. It returns the
	// fully coloured samples at the engine's native rate, or nil when the
	// sentence's turn was superseded while it was being synthesized.
	renderSentence := func(text string, speed, volume, pitch float32, seq int64) []float32 {
		if speed == 0 {
			speed = ttsDefaultSpeed
		}
		// Clamp volume to a sane range to avoid clipping/distortion, then
		// scale every sample so the emotion-adaptive Volume actually takes
		// effect (louder for happy/excited, softer for sad/stressed/calm).
		if volume == 0 {
			volume = 1.0
		}
		volume = float32(math.Max(0.5, math.Min(1.2, float64(volume))))
		// ttsOutputGain is the master trim. It no longer has to carry the whole
		// level: loudness normalisation below brings the utterance to a fixed
		// reference first, so the style volume is an offset from that reference
		// rather than from the engine's own (very low) output level.
		// Pitch is only honoured when enabled; otherwise every sentence keeps
		// the style's constant pitch, which is what keeps a clone recognisable.
		pitch = effectivePitch(pitch)

		// Collect the raw engine output first, then run the colour chain once
		// over the whole sentence: the pitch shifter needs the complete buffer,
		// and the exciter's filters need contiguous state.
		out := make([]float32, 0, 44100*4)
		synthesizeFixed(text, speed, volume, pitch, ttsSampleRate, synthesize, func(samples []float32) bool {
			// Abort mid-synthesis only when the turn itself was replaced
			// (barge-in answered by a new reply). Deliberately NOT keyed on
			// stopPlayback: the player clears that flag when the new turn's
			// first item arrives, and the renderer runs ahead of the player —
			// dropping on stopPlayback here could discard a fresh turn's
			// first sentence before the flag is cleared.
			if seq > 0 && seq < latestTurn.Load() {
				return false
			}
			out = append(out, samples...)
			return true
		})
		if seq > 0 && seq < latestTurn.Load() {
			return nil // superseded while synthesizing
		}
		if len(out) == 0 {
			return nil
		}
		rendered := colourVoice(out, colourConfig{
			sampleRate: ttsSampleRate,
			volume:     volume,
			pitch:      pitch,
			outputGain: ttsOutputGain,
			targetRMS:  voiceTargetRMS,
			exciter:    exciterCfg,
		})
		// Level diagnostics: without these, "quiet", "clipping" and "too quiet
		// to hear" are indistinguishable in the logs. The gain is the
		// normaliser's own verdict on this utterance: a value pinned at the
		// +12 dB cap means the engine came back quieter than normalisation can
		// rescue, and "skipped" means it found no speech at all — neither of
		// which the raw/out levels alone can tell apart.
		gainNote := "off"
		if voiceTargetRMS > 0 {
			gainNote = "skipped (no speech in engine output)"
			if gain, ok := loudnessGain(out, ttsSampleRate, voiceTargetRMS); ok {
				gainNote = fmt.Sprintf("%.2fx (%+.1f dB)", gain, 20*math.Log10(gain))
			}
		}
		log.Printf("[TTS-LEVEL] raw rms=%.4f (%.1f dBFS) peak=%.3f -> out rms=%.4f (%.1f dBFS) peak=%.3f | gain %s | %.2fs @ %d Hz",
			rmsLevel(out), levelDBFS(rmsLevel(out)), peakOf(out),
			rmsLevel(rendered), levelDBFS(rmsLevel(rendered)), peakOf(rendered),
			gainNote, float64(len(rendered))/float64(ttsSampleRate), ttsSampleRate)
		return rendered
	}

	// synthesizeStream renders one sentence chunk-wise: engine callbacks are
	// coloured incrementally (streamColour) and forwarded to chunks as they
	// are produced, so playback starts after the first ~0.5 s of audio instead
	// of after the whole sentence. Runs on the renderer goroutine; the caller
	// (renderer loop) must have already handed the player an item carrying
	// chunks+abort. Sends fail fast when abort closes (player dropped the
	// item) or the turn is superseded.
	synthesizeStream := func(text string, speed, volume float32, seq int64, chunks chan<- []float32, abort <-chan struct{}) {
		if speed == 0 {
			speed = ttsDefaultSpeed
		}
		if volume == 0 {
			volume = 1.0
		}
		volume = float32(math.Max(0.5, math.Min(1.2, float64(volume))))
		sc := newStreamColour(colourConfig{
			sampleRate: ttsSampleRate,
			volume:     volume,
			pitch:      1.0,
			outputGain: ttsOutputGain,
			targetRMS:  voiceTargetRMS,
			exciter:    exciterCfg,
		})
		send := func(c []float32) bool {
			select {
			case chunks <- c:
				return true
			case <-abort:
				return false
			case <-ttsShutdown:
				return false
			}
		}
		deliver := func(samples []float32) bool {
			if seq > 0 && seq < latestTurn.Load() {
				return false
			}
			for _, coloured := range sc.push(samples) {
				if !send(coloured) {
					return false
				}
			}
			return true
		}
		synthesizeFixed(text, speed, volume, 1.0, ttsSampleRate, synthesize, deliver)
		for _, coloured := range sc.flush() {
			send(coloured)
		}
		close(chunks)
	}

	// playRendered plays pre-rendered samples, halting immediately if a
	// barge-in sets stopPlayback mid-utterance. It reports whether the audio
	// was rendered on the local speaker (and so mirrored to the browser as a
	// muted chunk), so the player's end-of-turn chunk carries the same flag.
	playRendered := func(samples []float32) bool {
		local := cfg.Audio.TTSPlayLocalAlways || !companionHasClient()
		if len(samples) == 0 {
			return local
		}
		// Fresh interpolation history per sentence: the shared resampler
		// otherwise splices the previous sentence's tail into this onset.
		ttsToBrowserResampler.reset()
		if !local {
			ttsToEchoResampler.reset()
		}
		// 200 ms of audio at the ENGINE's rate. This was a hardcoded 8820 samples
		// (200 ms at 44.1 kHz), which is 367 ms of a 24 kHz Pocket buffer, and
		// the duration below divided by 44100 as well — so a Pocket sentence
		// reported 1.84x its real length (a 40 s utterance logged as 21.77 s).
		chunkFrames := ttsSampleRate / 5
		if chunkFrames < 1 {
			chunkFrames = 8820
		}
		log.Printf("[TTS-PLAY] Playing rendered audio (%.2fs @ %d Hz)",
			float64(len(samples))/float64(ttsSampleRate), ttsSampleRate)
		sentenceDuration := float64(len(samples)) / float64(ttsSampleRate)

		if local {
			// Always render to the local speaker so Mai is audible regardless
			// of the companion tab's autoplay state. The playback callback
			// feeds the echo reference (audio.go), so barge-in AEC still
			// cancels Mai's own voice. The same chunks are mirrored to the
			// companion muted: the tab plays them at zero gain so its
			// lip-sync clock, viseme schedule and speaking state follow the
			// exact audio the user hears instead of the mouth staying frozen.
			// The pre-rendered buffer is sliced into ~200ms pieces so the
			// browser keeps its crossfade/streaming semantics.
			_ = playAudioStreaming(ctx, 44100, &stopPlayback, func(ch chan<- []float32) {
				for len(samples) > 0 {
					if atomic.LoadInt32(&stopPlayback) != 0 {
						return
					}
					n := len(samples)
					if n > chunkFrames {
						n = chunkFrames
					}
					chunk := samples[:n]
					samples = samples[n:]
					resampled := ttsToBrowserResampler.resample(chunk)
					publishTTSAudioChunk(bus, resampled, 44100, false, true, sentenceDuration)
					ch <- resampled
				}
			})
		} else {
			// Opt-in browser-only path (tts_play_local_always: false): stream
			// chunks to the companion tab. Echo reference is fed manually
			// since the local speaker isn't used here, and publishing is
			// paced at real time so the tab's playback timeline matches.
			for len(samples) > 0 {
				if atomic.LoadInt32(&stopPlayback) != 0 {
					break
				}
				n := len(samples)
				if n > chunkFrames {
					n = chunkFrames
				}
				chunk := samples[:n]
				samples = samples[n:]
				refBuffer.Push(ttsToEchoResampler.resample(chunk))
				publishTTSAudioChunk(bus, ttsToBrowserResampler.resample(chunk), 44100, false, false, sentenceDuration)
				// Pace: this chunk represents 200ms of audio.
				select {
				case <-ctx.Done():
					return local
				case <-time.After(200 * time.Millisecond):
				}
			}
		}

		lastResponseMu.Lock()
		lastResponseTime = time.Now()
		lastResponseMu.Unlock()
		return local
	}

	// playRenderedStream plays a streaming item as its coloured chunks arrive
	// from the renderer, slicing them into ~200 ms pieces with the same
	// publish/device pacing as playRendered. The player owns abort exactly
	// once: the local generator closes it on return, the browser loop closes
	// it on exit, and drop paths in the player loop close it for items that
	// never start playing.
	playRenderedStream := func(item ttsItem) bool {
		local := cfg.Audio.TTSPlayLocalAlways || !companionHasClient()
		chunkFrames := ttsSampleRate / 5
		if chunkFrames < 1 {
			chunkFrames = 8820
		}
		ttsToBrowserResampler.reset()
		var acc []float32
		var total int64 // engine-rate samples consumed, for cumulative duration
		prosodyDone := false
		// pullPiece returns the next ~200 ms piece at the engine rate, or nil
		// once the stream is closed and drained. Single-consumer only.
		pullPiece := func() []float32 {
			for len(acc) < chunkFrames {
				c, ok := <-item.chunks
				if !ok {
					break
				}
				acc = append(acc, c...)
			}
			if len(acc) == 0 {
				return nil
			}
			n := len(acc)
			if n > chunkFrames {
				n = chunkFrames
			}
			piece := acc[:n]
			acc = append([]float32(nil), acc[n:]...)
			total += int64(n)
			return piece
		}
		noteProsody := func(resampled []float32) {
			if !prosodyDone {
				prosodyDone = true
				publishProsody(bus, speechProsody.Analyze(resampled, 44100))
			}
		}
		if local {
			_ = playAudioStreaming(ctx, 44100, &stopPlayback, func(ch chan<- []float32) {
				defer close(item.abort)
				for {
					if atomic.LoadInt32(&stopPlayback) != 0 {
						return
					}
					piece := pullPiece()
					if piece == nil {
						return
					}
					resampled := ttsToBrowserResampler.resample(piece)
					noteProsody(resampled)
					publishTTSAudioChunk(bus, resampled, 44100, false, true, float64(total)/float64(ttsSampleRate))
					ch <- resampled
				}
			})
		} else {
			ttsToEchoResampler.reset()
			for {
				if atomic.LoadInt32(&stopPlayback) != 0 {
					break
				}
				piece := pullPiece()
				if piece == nil {
					break
				}
				refBuffer.Push(ttsToEchoResampler.resample(piece))
				resampled := ttsToBrowserResampler.resample(piece)
				noteProsody(resampled)
				publishTTSAudioChunk(bus, resampled, 44100, false, false, float64(total)/float64(ttsSampleRate))
				dur := time.Duration(float64(len(piece)) / float64(ttsSampleRate) * float64(time.Second))
				select {
				case <-ctx.Done():
					close(item.abort)
					return local
				case <-time.After(dur):
				}
			}
			close(item.abort)
		}
		lastResponseMu.Lock()
		lastResponseTime = time.Now()
		lastResponseMu.Unlock()
		return local
	}

	// Renderer goroutine: prefetches synthesis. It sits between the sentence
	// queue (fed by the orchestrator) and the player, and synthesizes the next
	// sentence WHILE the player is still speaking the current one. Without it,
	// synthesis and playback were serialized in the player loop, so
	// Supertonic's ~0.6-2.2s per-sentence latency appeared as a silent pause
	// between every sentence. With it, synthesis overlaps playback and a
	// multi-sentence reply plays back-to-back as long as synthesis keeps up
	// (measured ~2.5-3x realtime on this machine).
	//
	// Pocket needs more than prefetch. Its Generate() pays a large FIXED cost
	// per call (a fresh LM state plus the EOS search loop) and only reuses
	// state within one call, so measured realtime factor collapses on short
	// input: 6 chars 1.13x, 24 chars 2.04x, 61 chars 2.23x, 100 chars 2.20x.
	// The LLM streaming handoff emits short sentences (clause flush at 60
	// chars), so one-at-a-time synthesis left Pocket barely ahead of playback
	// and sentences arrived with silent gaps. Merging the sentences already
	// waiting in the queue into a single request amortizes that fixed cost —
	// and because the drain is non-blocking it adds no latency to the first
	// sentence. Supertonic (4.58x, cheap per call) does not need this and keeps
	// its existing one-sentence-per-request behavior.
	pocketBatching := cfg.TTS.ActiveModel == "pocket" && pocketTTS == nil &&
		(cfg.TTS.Pocket.BatchSentences == nil || *cfg.TTS.Pocket.BatchSentences)
	pocketBatchMaxChars := cfg.TTS.Pocket.BatchMaxChars
	if pocketBatchMaxChars <= 0 {
		pocketBatchMaxChars = 160
	}
	if pocketBatching {
		log.Printf("[TTS] Pocket sentence batching on (max %d chars per request)", pocketBatchMaxChars)
	}
	// drainPocketBatch adapts drainTTSBatch (tts_batch.go) to this queue. See
	// tts_batch.go for why Pocket needs it and for the measured numbers.
	drainPocketBatch := func(first ttsItem) (string, *ttsItem, bool) {
		return drainTTSBatch(ttsSentCh, first, pocketBatchMaxChars, &latestTurn)
	}

	ttsWG.Add(1)
	go func() {
		defer ttsWG.Done()
		defer close(ttsRenderedCh)
		var deferred *ttsItem // item absorbed but not consumed by a batch drain
		var batchedSeq int64  // turn whose first request has already been synthesized
		queueClosed := false
		for {
			var item ttsItem
			if deferred != nil {
				item, deferred = *deferred, nil
			} else {
				if queueClosed {
					return
				}
				select {
				case <-ttsShutdown:
					return
				case it, ok := <-ttsSentCh:
					if !ok {
						return
					}
					item = it
				}
			}
			// Superseded turn: drop before wasting synthesis time.
			if item.seq > 0 && item.seq < latestTurn.Load() {
				continue
			}
			if item.final {
				// Markers pass straight through — the player's
				// end-of-turn logic is order-sensitive.
				ttsRenderedCh <- ttsItem{seq: item.seq, final: true}
				continue
			}

			text := item.text
			// The FIRST request of a turn is synthesized alone; only what is
			// already queued behind it is merged. Batching the first request too
			// is what left her silent for seconds before the first word: when the
			// whole reply is already queued (a fast model, or a canned answer) it
			// collapses into one request and nothing plays until all of it has
			// been synthesized. A lone first sentence costs nothing, because the
			// drain is non-blocking. seq == 0 has no turn concept and keeps its
			// previous behaviour.
			if pocketBatching && (item.seq == 0 || item.seq == batchedSeq) {
				merged, next, open := drainPocketBatch(item)
				text = merged
				if next != nil {
					deferred = next
				}
				if !open {
					queueClosed = true
				}
			} else if pocketBatching {
				batchedSeq = item.seq
			}

			// Unity pitch streams chunk-wise (playback starts at the first
			// coloured chunk, not after the whole sentence); any real pitch
			// shift keeps the buffered whole-sentence path below.
			if math.Abs(float64(effectivePitch(item.pitch)-1)) < pitchShiftDeadZone {
				chunks := make(chan []float32, 4)
				abort := make(chan struct{})
				ttsRenderedCh <- ttsItem{text: text, seq: item.seq, chunks: chunks, abort: abort}
				synthesizeStream(text, item.speed, item.volume, item.seq, chunks, abort)
				continue
			}

			samples := renderSentence(text, item.speed, item.volume, item.pitch, item.seq)
			if samples == nil {
				// Superseded while synthesizing.
				continue
			}
			ttsRenderedCh <- ttsItem{
				text: text, seq: item.seq, samples: samples,
			}
		}
	}()

	// Player goroutine: consumes the sentence queue sequentially. Every sentence
	// of one reply shares the orchestrator's turn id, and a turn is closed by an
	// explicit end-of-turn item — never by "the queue looks empty right now".
	// That distinction is the sync fix: an empty queue mid-reply means the LLM is
	// still writing the next sentence, not that the answer is over. When a newer
	// turn arrives we drop the superseded answer's queued tail and close its
	// transcript, while the new reply (the highest turn id) is always preserved.
	ttsWG.Add(1)
	go func() {
		defer ttsWG.Done()
		var playingSeq int64 // turn currently being spoken (0 = none)
		var turnOpen bool    // its transcript was announced and is not yet closed
		var mirrored bool    // the turn is rendered locally; the browser chunk is muted
		// closeTurn releases everything the player holds for one turn, and
		// finalizes the browser transcript and its audio stream together so the
		// text, the viseme schedule and the speaking state all end at once.
		closeTurn := func() {
			if !turnOpen {
				return
			}
			turnOpen = false
			// Keep ttsPlaying set while the device output buffer drains. A
			// classifier cannot be trusted to tell the last TTS samples from
			// the user, so the only safe handoff is to hold the gate until the
			// tail is physically gone.
			time.Sleep(ttsDrainTail)
			// Arm the post-TTS window before releasing the playback gate.
			// Otherwise a capture frame scheduled in the gap between the two
			// stores sees ttsPlaying=0 with no postTTS window and can submit
			// the speaker tail as user speech.
			lastTTSEndNano.Store(time.Now().UnixNano())
			atomic.StoreInt32(&isSpeaking, 0)
			atomic.StoreInt32(&ttsPlaying, 0)
			atomic.StoreInt32(&stopPlayback, 0)
			publishPhase(bus, "idle")
			// Nothing is playing now, so the consumer gets the idle burst
			// budget. The ASR decoder is on its own worker, so this is no
			// longer a chunk-decode window.
			micPipe.Load().SetMaxLag(audioIdleLagFrames)
			publishTTSAudioChunk(bus, nil, 44100, true, mirrored)
			publishTranscript(bus, "", true)
			if dupAdapt != nil {
				dupAdapt.stageDrain(time.Now().UnixNano())
			}
		}
		for {
			select {
			case <-ttsShutdown:
				closeTurn()
				return
			case item, ok := <-ttsRenderedCh:
				if !ok {
					closeTurn()
					return
				}
				// A newer turn was requested while this one was still queued: the
				// interrupted answer's tail is discarded instead of playing over
				// the reply that replaced it.
				if item.seq > 0 && item.seq < latestTurn.Load() {
					log.Printf("[TTS-PLAYER] Dropping superseded sentence (turn %d < %d): %.60s...",
						item.seq, latestTurn.Load(), item.text)
					if item.chunks != nil {
						close(item.abort) // unblock the renderer's synth sends
					}
					continue
				}
				if item.seq > playingSeq {
					// Done with the superseded reply: close its transcript so the
					// new answer opens its own message, and clear any barge-in
					// halt for the fresh turn.
					closeTurn()
					atomic.StoreInt32(&stopPlayback, 0)
					playingSeq = item.seq
				}
				if item.final {
					// Nothing follows for this turn. Finalize only once nothing
					// newer is queued behind the marker.
					if len(ttsSentCh) == 0 && len(ttsRenderedCh) == 0 {
						closeTurn()
					}
					continue
				}
				// A barge-in halted this turn: drop the rest of it instead of
				// resuming mid-answer (stopPlayback is only cleared when a new
				// turn starts).
				if turnOpen && atomic.LoadInt32(&stopPlayback) != 0 {
					log.Printf("[TTS-PLAYER] Turn %d halted, dropping: %.60s...", item.seq, item.text)
					if item.chunks != nil {
						close(item.abort)
					}
					continue
				}
				log.Printf("[TTS-PLAYER] Playing sentence (len=%d, turn=%d): %.80s...", len(item.text), item.seq, item.text)
				// Hold the echo guard and the speaking state for the WHOLE turn,
				// including the gap where the LLM is still producing the next
				// sentence. Releasing them per sentence let Mai's own voice reach
				// the mic in those gaps and produce phantom user turns.
				atomic.StoreInt32(&isSpeaking, 1)
				atomic.StoreInt32(&ttsPlaying, 1)
				publishPhase(bus, "speaking")
				if item.chunks == nil {
					publishProsody(bus, speechProsody.Analyze(item.samples, 44100))
				}
				if !turnOpen {
					refBuffer.Clear()
					echoCanceller.Reset()
					// The echo canceller is live from this point, so the capture
					// queue goes back to the tight budget that fits its tap
					// window. Any backlog beyond it is discarded here: those
					// frames' speaker reference is already stale.
					micPipe.Load().SetMaxLag(audioQueueDepth)
					ttsStartedNano.Store(time.Now().UnixNano())
					if start := turnStartedNano.Load(); start != 0 {
						observability.RecordStage("first_audio", time.Since(time.Unix(0, start)))
					}
					bargeStartNano.Store(0)
				}
				// Announce this sentence exactly when its audio starts, so
				// transcript, voice and the browser's viseme schedule advance
				// on the same timeline (TTS/LLM streaming sync).
				publishTranscript(bus, item.text, false)
				if dupAdapt != nil {
					dupAdapt.stageSentenceStart(item.text, time.Now().UnixNano())
				}
				turnOpen = true
				if item.chunks != nil {
					mirrored = playRenderedStream(item)
				} else {
					mirrored = playRendered(item.samples)
				}
				log.Printf("[TTS-PLAYER] Finished playing sentence, queue_depth=%d", len(ttsRenderedCh))
			}
		}
	}()
	// Test TTS on startup
	ttsWG.Add(1)
	go func() {
		defer ttsWG.Done()
		if voiceCloneEnabled {
			log.Printf("[TTS] Voice cloning active (model: %s)", cfg.TTS.ActiveModel)
		}
		sr := cfg.TTS.OutputSampleRate
		if sr == 0 {
			sr = 44100
		}
		started := false
		defer func() {
			if !started {
				return
			}
			// Capture can finish starting while this short startup phrase is
			// still playing. Keep the gate closed through the device tail,
			// then arm the post-TTS echo window.
			time.Sleep(ttsDrainTail)
			lastTTSEndNano.Store(time.Now().UnixNano())
			startupTTSActive.Store(false)
		}()
		synthesizeFixed("System ready.", ttsDefaultSpeed, 1, 1, ttsSampleRate, synthesize, func(samples []float32) bool {
			if !started {
				started = true
				startupTTSActive.Store(true)
			}
			playAudio(ctx, ttsToBrowserResampler.resample(samples), sr, nil)
			return true
		})
	}()

	// Initialize automation system
	auto := NewAutomation(cfg.Vision.Model, cfg.Vision.URL, cfg.Vision.Enabled)
	// Message automation has exactly one entry point, and it requires user
	// text:
	//
	//   voice ASR finalizeTurn / companion WS chat
	//     -> Orchestrator.HandleInput(text)
	//     -> DirectAction
	//     -> ActionExecutor.ParseAndExecute(text)
	//     -> ActionSendMsg
	//     -> Automation.PrepareMessage
	//
	// Startup, timers (proactiveMonitor/selfImprove/analyzePatterns), and
	// proactive tasks cannot call PrepareMessage: it requires an active user
	// turn. The LLM may call the whatsapp_send tool as a fallback, but only
	// while HandleInput is processing an explicit ASR/chat turn, and it still
	// only prepares a draft. The recipient and body are always taken from the
	// parsed user text; there is no default contact.
	executor := NewActionExecutor(auto)

	// 0. Initialize Agentic Architecture if enabled
	var agentBridge *perception.Bridge
	// Cancels the in-flight LLM stream when a genuine barge-in occurs.
	var interruptCurrent func()
	// The cognitive orchestrator — reached from the audio pipeline for
	// prosody ingestion, so it must live in main() scope, not the agentic block.
	if cfg.Agentic.Enabled {
		log.Println("[BOOT] Initializing Agentic Architecture...")
		bus = events.NewBus()

		// Voice-command gestures ("jump", "wave", ...) parsed by the regex
		// fast path publish companion.action on this same bus, so both the
		// native overlay and the browser character receive them.
		executor.SetCompanionActionPublisher(func(action string) {
			publishCompanionAction(bus, action)
		})

		// Route desktop automation phases to the overlay through the same bus
		// that carries companion.action and companion.dance.
		auto.SetEmitter(func(eventType string, payload map[string]interface{}) {
			bus.Publish(interfaces.Event{
				Type:    eventType,
				Source:  "automation",
				Payload: payload,
			})
		})

		// LLM (create first — memory needs it for embeddings)
		llmFactory := llm.NewFactory(cfg)
		llmProvider, err := llmFactory.CreateHybridProvider()
		if err != nil {
			log.Fatalf("[BOOT] Failed to create LLM provider: %v", err)
		}

		// Memory
		workingMem := memory.NewWorkingMemory(10)
		episodicMem, _ = memory.NewEpisodicStore("data/memory/episodic.db")
		semanticMem := memory.NewSemanticStore(llmProvider, "data/vector")
		proceduralMem, _ := memory.NewProceduralStore("data/memory")
		memManager := memory.NewMemoryManager(workingMem, episodicMem, semanticMem, proceduralMem)
		memManager.SetRAGProvider(llmProvider)

		// Tools. WhatsApp is registered as a guarded fallback; see
		// registerBuiltinTools and the message-workflow comment above.
		registry := tools.NewRegistry()
		registerBuiltinTools(registry, auto, cfg)

		// MCP — auto-discover tools from configured servers
		if cfg.MCP.Enabled {
			for _, serverURL := range cfg.MCP.Servers {
				mcpClient := mcp.NewClient(serverURL)
				mcpTools, err := mcpClient.DiscoverTools(ctx)
				if err != nil {
					log.Printf("[MCP] Failed to discover tools from %s: %v", serverURL, err)
					continue
				}
				for _, toolMeta := range mcpTools {
					adapter := mcp.NewMCPToolAdapter(toolMeta, mcpClient)
					if err := registry.Register(adapter); err != nil {
						log.Printf("[MCP] Failed to register tool %s: %v", toolMeta.Name, err)
					} else {
						log.Printf("[MCP] Registered external tool: %s", toolMeta.Name)
					}
				}
			}
		}

		// Cognition
		react := cognition.NewReActLoop(llmProvider, registry, workingMem)

		// Orchestrator
		orch = agent.NewOrchestrator(bus, memManager, llmProvider, registry, react,
			interfaces.GenerationOptions{
				Temperature: cfg.LLM.Sampling.Temperature,
				TopP:        cfg.LLM.Sampling.TopP,
				MaxTokens:   cfg.LLM.Sampling.MaxTokens,
			})
		// Pocket can begin TTS as soon as the LLM finishes a safe sentence.
		// Other models keep the existing compatibility behavior.
		llmToTTSStreaming := cfg.TTS.ActiveModel != "pocket" || cfg.TTS.Pocket.Streaming
		orch.SetTTSStreaming(llmToTTSStreaming)
		if cfg.TTS.ActiveModel == "pocket" {
			mode := "buffered"
			if llmToTTSStreaming {
				mode = "streaming"
			}
			log.Printf("[TTS] LLM-to-Pocket handoff: %s", mode)
		}

		// Deliver generated sentences into the serialized TTS queue. The
		// orchestrator decides whether this happens during LLM generation or
		// after the complete response, based on pocket.streaming.
		// The playRendered function handles routing: when a browser client
		// is connected it publishes audio chunks via the event bus (bridge
		// forwards them to the browser); when no client is connected it
		// falls back to local audio playback.  The bus subscription added
		// below covers the local-only fallback path as well.
		orch.TTSFunc = func(text string, params personality.TTSParams, seq int64, final bool) {
			if final {
				// End of this reply's sentences: the player may now finalize the
				// transcript once the queued audio has actually played.
				ttsSentCh <- ttsItem{seq: seq, final: true}
				return
			}
			log.Printf("[TTS-FUNC] Enqueuing sentence (len=%d, speed=%.2f, volume=%.2f, pitch=%.2f, turn=%d): %.80s...", len(text), params.Speed, params.Volume, params.Pitch, seq, text)
			speak(text, params.Speed, params.Volume, params.Pitch, seq)
		}
		interruptCurrent = orch.InterruptCurrent
		orch.DirectAction = executor.ParseAndExecute // Wire up the legacy highly-reliable regex parser
		// Message drafting is allowed only while HandleInput is active. These
		// hooks cover both the regex fast path and the LLM tool fallback.
		orch.UserTurnStart = auto.BeginUserTurn
		orch.UserTurnEnd = auto.EndUserTurn

		// Apply TTS voice style from system prompt
		ttsStyle := cfg.TTS.TTSVoiceStyle
		if ttsStyle == "" {
			ttsStyle = personality.ParseVoiceStyle(cfg.LLM.SystemPrompt)
		}
		if ttsStyle != "" && ttsStyle != "neutral" {
			orch.SetTTSVoiceStyle(ttsStyle)
		}
		// Baseline speech rate (warmth) — applied after style so it wins.
		orch.SetTTSBaseSpeed(cfg.TTS.BaseSpeed)
		// Verbatim chat history depth for long-conversation continuity
		// (0 = provider default 10 pairs).
		orch.SetChatHistoryTurns(cfg.LLM.ChatHistoryTurns)

		go orch.Start(ctx)

		// Bridge for Perception
		agentBridge = perception.NewBridge(bus)

		// WebSocket companion server
		if companionMode {
			cfg.Server.Enabled = true
			log.Println("[BOOT] Companion mode enabled via --companion flag")
		}
		if cfg.Server.Enabled {
			srv := server.New(server.ServerConfig{
				Enabled: cfg.Server.Enabled,
				Port:    cfg.Server.Port,
				Token:   cfg.Server.Token,
			}, bus, &isSpeaking, &ttsPlaying, func() string {
				return string(orch.GetStatus())
			})
			if err := srv.Start(); err != nil {
				log.Printf("[SERVER] Failed to start: %v", err)
			}
			companionServer = srv
			// When the browser disconnects, restore the local mic if a browser mic was active.
			srv.OnClientDisconnect = func() {
				if atomic.LoadInt32(&browserMicActive) == 1 && companionServer.ClientCount() == 0 {
					capture.Start()
				}
			}
			srv.SetOnClientGone(func() {
				if srv.OnClientDisconnect != nil {
					srv.OnClientDisconnect()
				}
			})
		}

		// Thinking chime — plays when LLM processing begins for reasoning tasks
		// (not for simple conversational responses).
		bus.Subscribe("perception.audio.transcription", func(event interfaces.Event) {
			// Transcription received - LLM will process, but don't chime yet.
			// The worker goroutine will chime when it actually starts thinking.
		})

		// Agent-level interruption (e.g. a "stop"/"cancel" command routed
		// through HandleInput): halt the sentence currently being spoken.
		// The player keeps the newest turn's audio and drops superseded ones,
		// so this never discards the user's actual reply.
		bus.Subscribe("agent.interrupt", func(event interfaces.Event) {
			atomic.StoreInt32(&stopPlayback, 1)
		})

		// Bridge for TTS — with emotion-adaptive parameters
		bus.Subscribe("action.tts.request", func(event interfaces.Event) {
			text, _ := event.Payload["text"].(string)
			speed, _ := event.Payload["speed"].(float32)
			volume, _ := event.Payload["volume"].(float32)
			pitch, _ := event.Payload["pitch"].(float32)
			seq, _ := event.Payload["seq"].(int64)
			log.Printf("[AGENT] Speaking (speed=%.2f, pitch=%.2f, turn=%d): %s", speed, pitch, seq, text)
			// One-shot utterance on the legacy bus path: include the end-of-turn
			// marker so the player finalizes the transcript as soon as it ends.
			speakTurn(text, speed, volume, pitch, seq)
			log.Printf("[FOLLOW-UP] Listening for follow-up (15s window)...")
		})

		// Browser mic audio frames → same VAD/ASR pipeline as local mic.
		//
		// The bus dispatches subscribers synchronously on the publisher's
		// goroutine, so this handler *is* the WebSocket read loop. It used to
		// run the whole front end inline, which parked the socket for as long
		// as the ASR took; now it only hands the frame to the pipeline and
		// returns, so browser audio can never stall the publisher and still
		// reaches the same single processing goroutine as the local mic —
		// one stream, one AEC, one VAD, one ASR state.
		bus.Subscribe("perception.audio.frame", func(event interfaces.Event) {
			samples, _ := event.Payload["samples"].([]float32)
			if len(samples) > 0 {
				submitAudioFrame(samples, true)
			}
		})

		// Pause/resume local system mic when browser mic is active (avoid double input).
		bus.Subscribe("companion.audio.start", func(event interfaces.Event) {
			log.Println("[MIC] Browser mic active — pausing local capture")
			atomic.StoreInt32(&browserMicActive, 1)
			capture.Stop()
		})
		bus.Subscribe("companion.audio.stop", func(event interfaces.Event) {
			atomic.StoreInt32(&browserMicActive, 0)
			if !companionHasClient() {
				log.Println("[MIC] Browser mic stopped — restoring local capture")
				capture.Start()
			}
		})
	}

	log.Println("[AUTO] Automation system ready")

	// 5. Initialize audio capture
	capture = newAudioCapture(16000, 1)
	defer capture.Close()

	log.Println("[AUDIO] Capture initialized")

	// 6. Pipeline Worker (LLM + TTS + Actions)
	type Task struct {
		Text        string
		IsReasoning bool // true if task requires actual reasoning (not just chat)
	}
	workerChan := make(chan Task, 10)
	// The legacy audio pipeline bypasses Orchestrator.HandleInput, but these
	// tasks still come from finalized ASR turns. Bracket the action parser with
	// the same user-turn guard so message drafting remains explicit-only.
	runUserAction := func(text string) (bool, string, error) {
		auto.BeginUserTurn()
		defer auto.EndUserTurn()
		return executor.ParseAndExecute(text)
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for task := range workerChan {
			log.Printf("[LLM] Thinking about: %s", task.Text)

			// Play thinking chime only for reasoning tasks (not simple chat)
			// and only if enabled in config.
			if task.IsReasoning && cfg.Audio.ThinkingChime {
				playThinkingChime()
			}

			// Try to parse and execute automation action
			executed, feedback, actionErr := runUserAction(task.Text)
			if actionErr != nil {
				log.Printf("[ACTION] Error executing action: %v", actionErr)
			}

			var response string
			var err error

			if executed {
				// Action was executed - ask LLM for natural response with context
				log.Printf("[ACTION] Executed: %s", feedback)
				prompt := fmt.Sprintf("User said: %q. I just did this: %s. Respond very briefly and naturally (1 sentence).", task.Text, feedback)
				response, err = generateOllamaResponse(ctx, cfg, prompt)
				if err != nil {
					log.Printf("[LLM] Error generating contextual response: %v", err)
					response = feedback // Fallback to simple feedback
				}
			} else {
				// No action detected - normal LLM flow
				response, err = generateOllamaResponse(ctx, cfg, task.Text)
				if err != nil {
					log.Printf("[LLM] Error: %v", err)
					atomic.StoreInt32(&isSpeaking, 0)
					continue
				}
			}

			log.Printf("[LLM] Response received. Starting TTS...")

			// Send transcript to browser companion (legacy path).
			if bus != nil && cfg.Server.Enabled && companionHasClient() {
				bus.Publish(interfaces.Event{
					Type:   "chat.response",
					Source: "main",
					Payload: map[string]interface{}{
						"text": response,
						"done": true,
					},
				})
			}

			// Streaming TTS: generate chunks and play them as they arrive.
			atomic.StoreInt32(&isSpeaking, 1) // Block ASR during TTS playback
			atomic.StoreInt32(&ttsPlaying, 1)
			publishPhase(bus, "speaking")
			refBuffer.Clear()
			echoCanceller.Reset()
			// The echo canceller is live from this point, so the capture queue
			// has to go back to the tight budget that fits its tap window.
			micPipe.Load().SetMaxLag(audioQueueDepth)
			ttsStartedNano.Store(time.Now().UnixNano())
			if start := turnStartedNano.Load(); start != 0 {
				observability.RecordStage("first_audio", time.Since(time.Unix(0, start)))
			}
			bargeStartNano.Store(0)
			atomic.StoreInt32(&stopPlayback, 0)
			playErr := playAudioStreaming(ctx, 44100, &stopPlayback, func(ch chan<- []float32) {
				synthesize(response, ttsDefaultSpeed, func(samples []float32) bool {
					ch <- ttsToBrowserResampler.resample(samples)
					return true
				})
			})
			if playErr != nil {
				log.Printf("[TTS] Play error: %v", playErr)
			}
			// Hold the playback gate through the device buffer tail. This
			// path has no player turn to do it, so do it here before releasing
			// ttsPlaying.
			time.Sleep(ttsDrainTail)
			atomic.StoreInt32(&ttsPlaying, 0)
			// Nothing is playing now, so the consumer gets the idle burst
			// budget. The ASR decoder is on its own worker, so this is no
			// longer a chunk-decode window.
			micPipe.Load().SetMaxLag(audioIdleLagFrames)

			// If barge-in was triggered, skip silence wait
			if atomic.LoadInt32(&stopPlayback) == 0 {
				waitForMicSilence()
			}

			// Arm the post-TTS window before releasing isSpeaking. A frame
			// scheduled between the two stores must still see a guarded path.
			lastTTSEndNano.Store(time.Now().UnixNano())
			if start := ttsStartedNano.Load(); start != 0 {
				observability.RecordStage("tts", time.Since(time.Unix(0, start)))
			}
			atomic.StoreInt32(&isSpeaking, 0) // Resume ASR
			publishPhase(bus, "idle")
			lastResponseMu.Lock()
			lastResponseTime = time.Now()
			lastResponseMu.Unlock()
			log.Println("[FOLLOW-UP] Listening for follow-up (15s window)...")
		}
	}()

	// 7. State machine
	type State int
	const (
		StateWakeWord State = iota
		StateListening
	)

	state := StateWakeWord
	var lastText string
	var sessionText string

	// Prosody sample buffer: the most recent user utterance (16kHz), capped at
	// ~3s to bound analysis cost. Fed to the orchestrator's prosody→emotion
	// path at segment end so Mai hears *how* the user said something.
	var prosodySamples []float32
	const prosodyMaxSamples = 16000 * 3 // 3 seconds

	// vadFedPost marks that the current frame was already fed to the VAD by
	// the post-TTS gate (feedVad), so downstream VAD feeds in the same
	// frame must not push it a second time (duplicated audio into Silero).
	var vadFedPost bool

	// resetVAD discards all VAD state for the finished turn: the queued
	// segments, the circular buffer, and the detector's own internal
	// speech/silence machine.
	//
	// Popping the queue is not enough. The detector keeps its internal state
	// machine, so a tail that was mid-"silence" when the turn ended survives and
	// the next turn inherits it — the follow-up gate (IsEmpty + RMS) would then
	// trip on leftover state and jump straight to listening before the user has
	// said anything. That is the same bug class as never resetting Silero VAD
	// at all, which is why this exists rather than a bare drain.
	resetVAD := func() {
		vadDetector.Reset()
		vadBuffer.Reset()
	}

	// Streaming ASR input gate. The recognizer is no longer fed every frame
	// of an empty room: a short pre-roll is held until VAD/energy says speech
	// started, then the whole run is submitted. Once speech stops, a bounded
	// tail of silence is still submitted so the decoder's endpoint rules can
	// fire, after which the gate closes again.
	asrGateActive := false
	asrGateSilenceFrames := 0
	asrPreRoll := make([][]float32, 0, 16)
	const (
		asrPreRollFrames = 12 // ~300ms at 25ms
		asrTailFrames    = 64 // ~1.6s at 25ms, enough for rule2
	)

	// Follow-up pre-roll: during the post-reply window the wake-word state
	// still feeds the streaming gate, but the gate's silence tail can close
	// and discard the start of a short answer before the follow-up VAD
	// segment confirms it. Keep the most recent speech-shaped audio so the
	// transition into Listening can replay the actual utterance instead of
	// requiring the user to repeat it.
	followUpPreRoll := make([][]float32, 0, 16)
	const followUpPreRollFrames = 80 // ~2s at 25ms

	var submitASRFrame func(samples []float32, speech bool)
	var submitTinyASRFrame func(samples []float32, speech bool)

	captureFollowUpFrame := func(samples []float32, speechEnergy bool) {
		if !speechEnergy {
			return
		}
		followUpPreRoll = append(followUpPreRoll, append([]float32(nil), samples...))
		if len(followUpPreRoll) > followUpPreRollFrames {
			followUpPreRoll = followUpPreRoll[len(followUpPreRoll)-followUpPreRollFrames:]
		}
	}

	replayFollowUpPreRoll := func() {
		// The submit closures are declared below; replay runs after they
		// exist because Go closures capture these variables by reference.
		for _, f := range followUpPreRoll {
			submitASRFrame(f, true)
			submitTinyASRFrame(f, true)
		}
		asrGateActive = true
		asrGateSilenceFrames = 0
	}

	lastVoiceAt := time.Now()
	lastASRTextAt := time.Now()
	turnStartedAt := time.Time{}
	var aecSamples atomic.Uint64
	var lastASRDropLog time.Time

	// Offline decode in flight on offlineWorker, owned solely by the pipeline
	// goroutine: set when a job is submitted at a VAD segment end or at the
	// oversized-buffer force-finalize, cleared when its result is consumed in
	// runListening or when resetASR abandons the turn.
	offlinePending := false
	offlineForced := false
	offlineGen := uint64(0)

	resetASR := func() {
		if streaming != nil {
			streaming.SetEndpointEnabled(false)
			streaming.Reset()
		} else if recognizer != nil && asrStream != nil {
			recognizer.Reset(asrStream)
		}
		if tinyasrStreaming != nil {
			tinyasrStreaming.Reset()
		}
		if offlineWorker != nil {
			// Bump the generation so a decode still in flight for the
			// abandoned turn is discarded by the worker and by
			// pollOfflineASR instead of finalizing the next turn.
			offlineWorker.Reset()
		}
		offlinePending = false
		offlineForced = false
		lastText = ""
		asrGateActive = false
		asrGateSilenceFrames = 0
		asrPreRoll = asrPreRoll[:0]
		followUpPreRoll = followUpPreRoll[:0]
		lastVoiceAt = time.Now()
		lastASRTextAt = time.Now()
		turnStartedAt = time.Time{}
	}

	// submitTinyASRFrame queues audio for the TinyASR streaming session.
	submitTinyASRFrame = func(samples []float32, speech bool) {
		if tinyasrStreaming == nil {
			return
		}
		if !asrGateActive {
			asrPreRoll = append(asrPreRoll, append([]float32(nil), samples...))
			if len(asrPreRoll) > asrPreRollFrames {
				asrPreRoll = asrPreRoll[len(asrPreRoll)-asrPreRollFrames:]
			}
			if !speech {
				return
			}
			for _, f := range asrPreRoll {
				tinyasrStreaming.Submit(f)
			}
			asrPreRoll = asrPreRoll[:0]
			asrGateActive = true
			asrGateSilenceFrames = 0
			return
		}
		tinyasrStreaming.Submit(samples)
	}

	// submitASRFrame queues audio for the streaming decoder. It is the only
	// place the capture path touches ASR, so the fast path is a copy plus a
	// non-blocking channel send. Offline recognizers use sessionSamples and
	// leave streaming nil, in which case this is a no-op.
	submitASRFrame = func(samples []float32, speech bool) {
		if streaming == nil {
			return
		}
		if !asrGateActive {
			asrPreRoll = append(asrPreRoll, append([]float32(nil), samples...))
			if len(asrPreRoll) > asrPreRollFrames {
				asrPreRoll = asrPreRoll[len(asrPreRoll)-asrPreRollFrames:]
			}
			if !speech {
				return
			}
			for _, f := range asrPreRoll {
				streaming.Submit(f)
			}
			asrPreRoll = asrPreRoll[:0]
			asrGateActive = true
			asrGateSilenceFrames = 0
			return
		}

		streaming.Submit(samples)
		if speech {
			asrGateSilenceFrames = 0
			return
		}
		asrGateSilenceFrames++
		if asrGateSilenceFrames > asrTailFrames {
			asrGateActive = false
			asrPreRoll = asrPreRoll[:0]
		}
	}

	// enterWakeWord returns to wake-word state with a fresh spotter stream.
	// Audio the spotter buffered before/during a turn (e.g. a "Mai" the
	// follow-up VAD path consumed without a KWS detection) must not sit
	// undecided in the stream and re-fire as a phantom wake afterwards.
	enterWakeWord := func() {
		spotter.Reset(kwsStream)
		state = StateWakeWord
	}

	// finalizeTurn is declared before its gated wrapper so the wrapper can
	// reference it (closures capture variables, not values, but Go still
	// requires the declaration to precede use).
	var finalizeTurn func()

	// finalizeTurnGated is the single entry every legacy finalize site now
	// goes through. It asks the duplex coordinator whether the turn may
	// finalize now (gate expired / gate off); when held, the text waits in
	// sessionText and the frame-top delivery runs finalizeTurn on expiry.
	// Routing every site here — instead of gating one site — is what stops
	// the offline pending-result path from bypassing the gate entirely.
	finalizeTurnGated := func() {
		if dupAdapt == nil || cfg.Audio.SemanticGateMs <= 0 {
			finalizeTurn()
			return
		}
		cmds := dupAdapt.observe(duplex.Observation{Kind: duplex.VadEnd, Text: sessionText, At: time.Now()})
		for _, cmd := range cmds {
			if cmd.Kind == duplex.FinalizeTurn {
				finalizeTurn()
				return
			}
		}
		pendingDuplexFinalize = true
	}

	// finalizeTurn routes the accumulated utterance to the agent/legacy
	// pipeline and resets all per-turn state.
	//
	// On the streaming path this is reached from the recognizer endpoint or
	// one of its bounded backstops (VAD/energy silence, hard turn cap). On the
	// offline path it is reached from the VAD segment end. The two cannot share
	// a trigger: GetResult returns the WHOLE utterance since the last Reset,
	// not a per-segment delta, so a VAD-driven finalizer on the streaming path
	// would append the full transcript once per VAD segment and end the turn on
	// Silero's 0.5s silence — duplicating the text and cutting the speaker off
	// mid-sentence.
	finalizeTurn = func() {
		// TinyASR streaming: finish the session to get final text.
		if tinyasrStreaming != nil {
			tinyasrStreaming.Finish()
			for i := 0; i < 20; i++ {
				snap := tinyasrStreaming.Snapshot()
				if snap.Endpoint {
					if snap.Text != "" {
						sessionText = snap.Text
					}
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
		}
		if !turnStartedAt.IsZero() {
			observability.RecordStage("asr", time.Since(turnStartedAt))
		}
		// One ID follows this turn through bus events, WS notifications and the
		// metrics endpoint. Typed chat input starts its own turn in the server.
		observability.StartTurn()
		turnStartedNano.Store(time.Now().UnixNano())
		// The display transcript and the routed transcript are the same text.
		// Strip the wake word that the ASR stream may have retained while KWS
		// was confirming it, then remove decoder-loop repetition before the
		// action parser or LLM sees the turn.
		finalText := strings.TrimSpace(stripWakeWordPrefix(sessionText))
		cleaned := strings.TrimSpace(dedupeRepeatedTranscript(finalText))
		// Cleanup can expose a second wake token ("Mai Mai, send ...");
		// strip once more after collapsing repeats.
		cleaned = strings.TrimSpace(stripWakeWordPrefix(cleaned))
		if cleaned != finalText {
			log.Printf("[ASR] Cleaned repeated transcript: %q -> %q", finalText, cleaned)
			finalText = cleaned
		}

		if finalText == "" {
			resetASR()
			enterWakeWord()
			sessionText = ""
			sessionSamples = nil
			prosodySamples = nil
			resetVAD()
			return
		}

		// A decoder that is still repeating itself is not a command and is
		// not useful conversation. Ask for a repeat instead of letting the LLM
		// hallucinate an intent from the loop.
		if isLikelyRepetitiveTranscript(finalText) {
			log.Printf("[ASR] Rejecting repetitive transcript: %q", finalText)
			resetASR()
			enterWakeWord()
			sessionText = ""
			sessionSamples = nil
			prosodySamples = nil
			resetVAD()
			if orch != nil {
				go orch.Speak("Sorry, I didn't catch that. Could you say it again?")
			}
			return
		}

		log.Printf("[USER] %s", finalText)
		// The authoritative transcript, superseding every interim the browser
		// is currently rendering for this turn.
		publishASRTranscript(bus, finalText, true)

		// Feed the voice-derived emotion to Mai *before* the transcription
		// event so HandleInput can merge it with the text keywords ("I'm fine"
		// said flatly vs. stressed).
		if agentBridge != nil && orch != nil && len(prosodySamples) > 0 {
			orch.IngestProsody(orch.AnalyzeProsody(prosodySamples, 16000))
		}

		// Leave listening and reset the decoder *before* handing this text to
		// the agent/legacy worker. Either consumer can start TTS immediately;
		// clearing the turn state first keeps the finished command and its
		// endpoint state from bleeding into the reply's playback window.
		enterWakeWord()
		sessionText = ""
		sessionSamples = nil
		prosodySamples = nil
		resetASR()
		resetVAD()

		if agentBridge != nil {
			log.Println("[AGENT] Routing to cognitive orchestrator...")
			go agentBridge.PublishTranscription(finalText)
		} else {
			log.Println("[PIPELINE] Routing to legacy pipeline...")
			// Heuristic: longer inputs (>15 words) are more likely to be
			// reasoning tasks vs. simple conversational turns.
			isReasoning := len(strings.Fields(finalText)) > 15
			workerChan <- Task{Text: finalText, IsReasoning: isReasoning}
		}
	}

	// pollASR publishes the decoder worker's latest partial and reports a
	// finalized endpoint. The worker owns the recognizer stream, so the audio
	// goroutine never calls Decode here. Generation checks keep a late snapshot
	// from the previous turn out of the next one.
	pollASR := func() (string, bool) {
		if streaming == nil {
			return "", false
		}
		if dropped := streaming.Dropped(); dropped > 0 && time.Since(lastASRDropLog) >= 10*time.Second {
			lastASRDropLog = time.Now()
			log.Printf("[ASR] Decoder queue pressure: %d frame(s) dropped so far; capture continued.", dropped)
		}
		snap := streaming.Snapshot()
		if snap.Generation != streaming.Generation() {
			return "", false
		}
		if snap.Text != lastText {
			lastText = snap.Text
			lastASRTextAt = time.Now()
			if snap.Text != "" {
				log.Printf("[ASR] Live: %s", snap.Text)
				publishASRTranscript(bus, snap.Text, false)
			}
		}
		if snap.Endpoint {
			return snap.Text, true
		}
		return snap.Text, false
	}

	// pollTinyASR publishes the TinyASR streaming session's latest partial
	// and reports whether an end-of-turn was detected.
	pollTinyASR := func() (string, bool) {
		if tinyasrStreaming == nil {
			return "", false
		}
		if dropped := tinyasrStreaming.Dropped(); dropped > 0 && time.Since(lastASRDropLog) >= 10*time.Second {
			lastASRDropLog = time.Now()
			log.Printf("[TinyASR] Decoder queue pressure: %d frame(s) dropped.", dropped)
		}
		snap := tinyasrStreaming.Snapshot()
		if snap.Generation != tinyasrStreaming.Generation() {
			return "", false
		}
		if snap.Text != lastText {
			lastText = snap.Text
			lastASRTextAt = time.Now()
			if snap.Text != "" {
				log.Printf("[TinyASR] Live: %s", snap.Text)
				publishASRTranscript(bus, snap.Text, false)
			}
		}
		if snap.Endpoint {
			return snap.Text, true
		}
		return snap.Text, false
	}

	// pollOfflineASR mirrors pollASR for the offline worker: it reports the
	// pending job's decoded text once the worker has finished. current is
	// false when the submitted generation has been superseded (resetASR
	// abandoned the turn mid-decode), so the caller can drop its pending
	// bookkeeping instead of waiting for a result that will be discarded.
	pollOfflineASR := func() (text string, ready, current bool) {
		if offlineWorker == nil || !offlinePending {
			return "", false, false
		}
		if offlineWorker.Generation() != offlineGen {
			return "", false, false
		}
		snap := offlineWorker.Snapshot()
		if snap.Generation != offlineGen || !snap.Ready {
			return "", false, true
		}
		return snap.Text, true, true
	}

	// Audio callback
	// runListening: the VAD + ASR + segment-end detection pipeline.
	// Shared by local mic (in listening state) and browser mic.
	runListening := func(samples []float32) {
		if atomic.LoadInt32(&ttsPlaying) != 0 {
			return
		}
		// Entering the listening path means endpoint detection is allowed.
		// This matters for the browser mic, which bypasses the local wake
		// state; the local path has already enabled it at wake detection.
		streaming.SetEndpointEnabled(true)
		if tinyasrStreaming != nil {
			tinyasrStreaming.SetEndpointEnabled(true)
		}
		// Keep the recent-audio ring current during listening too. The
		// offline fallback uses it to recover the prefix before a VAD segment
		// ends; TTS playback never reaches this branch, so the ring cannot
		// collect Mai's own voice here.
		for _, s := range samples {
			lookbackBuffer[lookbackIdx] = s
			lookbackIdx = (lookbackIdx + 1) % lookbackSize
		}
		// Accumulate the live utterance for prosody analysis (both ASR paths).
		prosodySamples = append(prosodySamples, samples...)
		if len(prosodySamples) > prosodyMaxSamples {
			prosodySamples = prosodySamples[len(prosodySamples)-prosodyMaxSamples:]
		}
		if !vadFedPost {
			vadBuffer.Push(samples)
			for vadBuffer.Size() >= cfg.VAD.WindowSize {
				head := vadBuffer.Head()
				chunk := vadBuffer.Get(head, cfg.VAD.WindowSize)
				vadBuffer.Pop(cfg.VAD.WindowSize)
				vadDetector.AcceptWaveform(chunk)
			}
		}

		vadSpeech := !vadDetector.IsEmpty()
		frameRMS := rmsOf(samples)
		now := time.Now()
		if vadSpeech || frameRMS > 0.004 {
			lastVoiceAt = now
		}

		// Duplex observations: speech onset resumes a gated turn, and its
		// audio must reach ASR in the same turn — so while a finalize is
		// gated, speech frames are NOT dropped; runListening falls through
		// and the resumed speech extends the pending turn. The legacy
		// finalize fires from frame-top delivery on gate expiry instead.
		if dupAdapt != nil && (vadSpeech || frameRMS > 0.004) {
			dupAdapt.observe(duplex.Observation{Kind: duplex.VadStart, At: now})
			pendingDuplexFinalize = false
		}

		if streaming != nil {
			// The decoder worker owns the recognizer. Feed it through the
			// VAD/energy gate, then poll the worker's latest result. The audio
			// goroutine never blocks on a chunk decode here.
			submitASRFrame(samples, vadSpeech || frameRMS > 0.004)
			text, endpoint := pollASR()
			if text != "" && turnStartedAt.IsZero() {
				turnStartedAt = now
			}

			if endpoint {
				log.Printf("\n[ASR] Endpoint detected, finalizing (text=%q)", text)
				sessionText = text
				finalizeTurn()
				return
			}

			// VAD/energy backstop: the decoder's own rule2 is normally 1.2s
			// of trailing silence, but a repeated/hallucinated path can keep
			// emitting text and hold the turn open. If the mic has been quiet
			// for the configured window and the transcript has stopped
			// changing, end it here.
			if text != "" &&
				now.Sub(lastVoiceAt) >= vadEndpointSilence &&
				now.Sub(lastASRTextAt) >= 300*time.Millisecond {
				log.Printf("\n[ASR] VAD endpoint backstop, finalizing (text=%q)", text)
				sessionText = text
				finalizeTurn()
				return
			}

			// Hard cap for a decoder loop. The recognizer's rule3 is 20s;
			// commands should not hold the floor that long.
			if text != "" && !turnStartedAt.IsZero() && now.Sub(turnStartedAt) >= maxTurnDuration {
				log.Printf("\n[ASR] Max turn duration reached, finalizing (text=%q)", text)
				sessionText = text
				finalizeTurn()
				return
			}
		} else if tinyasrStreaming != nil {
			// TinyASR streaming: push frames, publish partials, finalize on
			// end-of-turn or VAD silence.
			submitTinyASRFrame(samples, vadSpeech || frameRMS > 0.004)
			text, endpoint := pollTinyASR()
			if text != "" && turnStartedAt.IsZero() {
				turnStartedAt = now
			}
			if endpoint {
				log.Printf("\n[TinyASR] Endpoint detected, finalizing (text=%q)", text)
				sessionText = text
				finalizeTurn()
				return
			}
			if text != "" &&
				now.Sub(lastVoiceAt) >= vadEndpointSilence &&
				now.Sub(lastASRTextAt) >= 300*time.Millisecond {
				log.Printf("\n[TinyASR] VAD endpoint backstop, finalizing (text=%q)", text)
				sessionText = text
				finalizeTurn()
				return
			}
			if text != "" && !turnStartedAt.IsZero() && now.Sub(turnStartedAt) >= maxTurnDuration {
				log.Printf("\n[TinyASR] Max turn duration reached, finalizing (text=%q)", text)
				sessionText = text
				finalizeTurn()
				return
			}
		} else if offlineRecognizer != nil || kittenEngine != nil || tinyasrEngine != nil {
			// Offline decode runs on offlineWorker; this goroutine only
			// submits a copy of the buffered utterance and polls the
			// result per frame, exactly as pollASR polls the streaming
			// worker above. A multi-second decode therefore no longer
			// stalls frame intake at the two sites that used to call
			// decodeOffline inline.
			if offlinePending {
				text, ready, current := pollOfflineASR()
				switch {
				case !current:
					// resetASR bumped the generation (barge-in / TTS
					// start) while decoding: the job was abandoned.
					// Fall through and accumulate this frame fresh.
					offlinePending = false
					offlineForced = false
				case !ready:
					// Still decoding: do not accumulate into the
					// handed-off buffer (Submit copied it) and do
					// not drain VAD segments below. Queued segments
					// are discarded by finalizeTurn's resetVAD when
					// the result lands.
					return
				default:
					forced := offlineForced
					offlinePending = false
					offlineForced = false
					// Consume exactly once: bump the generation and
					// clear the snapshot so this result cannot be
					// delivered again. finalizeTurn -> resetASR
					// bumps it once more; generation is monotonic,
					// so that is harmless.
					offlineWorker.Reset()
					if forced {
						// Oversized-buffer force-finalize, preserved
						// verbatim from the old synchronous site:
						// route the raw text without finalizeTurn's
						// cleanup, then clear the turn state.
						if text != "" {
							sessionText = text
							log.Printf("[USER] %s", strings.TrimSpace(sessionText))
							if agentBridge != nil {
								go agentBridge.PublishTranscription(sessionText)
							} else {
								workerChan <- Task{Text: sessionText, IsReasoning: false}
							}
						}
						sessionSamples = nil
						sessionText = ""
						enterWakeWord()
					} else {
						sessionText = text
						if text != "" {
							finalizeTurnGated()
						} else {
							// Mirror the old synchronous empty
							// decode: no finalize, stay listening.
							// Discard queued VAD segments the drain
							// loop below would have popped (and
							// re-decoded as empty) this frame.
							resetVAD()
						}
					}
					return
				}
			}
			// Safety cap: force finalization if buffer grows too large
			if len(sessionSamples) >= offlineASRMaxSamples {
				log.Printf("[ASR] WARNING: Offline buffer exceeded %d samples (%.0fs). Forcing finalization.",
					offlineASRMaxSamples, offlineASRMaxDuration.Seconds())
				// Force a VAD end-of-segment to trigger processing
				// by adding a synthetic silence chunk won't help — instead
				// just process what we have, on the worker. State is
				// cleared when the result lands (forced-consume above);
				// it stays Listening until then so this branch keeps
				// polling per frame.
				log.Printf("[ASR] Processing oversized segment with %s...\n", cfg.ASR.ActiveModel)
				if len(sessionSamples) > 0 && offlineWorker != nil {
					offlineGen = offlineWorker.Submit(sessionSamples)
					offlinePending = true
					offlineForced = true
				} else {
					sessionText = ""
					enterWakeWord()
				}
				sessionSamples = nil
				return
			}
			sessionSamples = append(sessionSamples, samples...)
			fmt.Printf("\r[ASR] Listening... (buffered %d samples)", len(sessionSamples))
		}

		for !vadDetector.IsEmpty() {
			vadDetector.Pop()

			if asrStream != nil {
				// Streaming path: drain the queue and NOTHING else.
				//
				// The VAD is not the turn boundary here, so it must not append
				// text and must not finalize. It cannot append: GetResult
				// returns the whole utterance since the last Reset, not a
				// per-segment delta, so every VAD segment would append the
				// entire transcript again and Mai would answer the same words
				// two or three times. It must not finalize either: Silero's
				// 0.5s min_silence_duration fires inside a natural mid-sentence
				// pause, which is precisely the cut-off the endpoint rules exist
				// to avoid.
				//
				// Draining is still required — an unpopped segment keeps the
				// follow-up gate armed against stale state.
				continue
			} else if offlineRecognizer != nil || kittenEngine != nil {
				log.Printf("\n[ASR] Processing segment with %s...\n", cfg.ASR.ActiveModel)
				if offlineWorker != nil {
					// Hand the buffered utterance to the decoder worker
					// and finish this frame. The result is consumed by
					// the poll at the top of the offline branch on a
					// later frame, which is where finalizeTurn now runs
					// for this path. Remaining queued segments stay
					// queued until then and are discarded by
					// finalizeTurn's resetVAD.
					offlineGen = offlineWorker.Submit(sessionSamples)
					offlinePending = true
					offlineForced = false
					sessionSamples = nil
					log.Println("\n[VAD] End of segment detected.")
					return
				}
				sessionText = ""
				sessionSamples = nil
			}

			log.Println("\n[VAD] End of segment detected.")
			if sessionText != "" {
				// Duplex semantic gate (every finalize site routes here):
				// hold briefly, finalize on expiry; gate off = immediate.
				finalizeTurnGated()
				return
			}
		}
	}

	// levelPrintAt rate-limits the standing mic-level line. An unbuffered
	// stdout write per frame (every ~25 ms at a 16 kHz period) contends with the
	// pipeline goroutine and the timestamped stderr logs, and the stall it
	// causes lands on the one goroutine that must drain the capture queue
	// serially — showing up as sporadic dropped frames. The line is a
	// diagnostic, so 4/sec is more than enough to read a level.
	var levelPrintAt atomic.Int64

	// levelPeak is the loudest frame since the meter was last repainted.
	// Reporting the peak of the window rather than whichever single frame
	// happened to land on the repaint is what makes the readout legible: a
	// 25 ms frame's RMS swings by orders of magnitude between a syllable and
	// the pause after it, so sampling one of every ten showed noise floor,
	// then a full vowel, then noise floor again.
	var levelPeak float64

	// TTS is a hard ASR gate. No frame captured while ttsPlaying is set is
	// queued for ASR as it arrives — with one exception: frames that pass
	// every barge-in gate are retained in bargeCand and seed the next turn
	// only if the candidate confirms after the full sustain window. The
	// trigger is an energy/echo/denoiser decision and can be wrong, so
	// nothing unverified reaches the decoder; but dropping confirmed
	// interruption audio wholesale used to lose its first syllables.
	var wasTTSPlaying bool
	var bargeInFlushed bool
	// bargeVadWitness records that Silero actually produced a speech segment
	// during the current barge candidate (segments are drained into this
	// flag in the playback block). Reset when a candidate starts; read at
	// confirm time for the two-detector agreement above.
	var bargeVadWitness atomic.Bool
	// bargeCand buffers AEC-clean residual frames while a barge-in
	// candidate is active during playback (see bargeCandidateBuffer).
	// Only frames that passed every gate — warm, loud, not-echo, voiced —
	// are appended, and the buffer is discarded if the candidate dies.
	// On confirm it seeds the next listening turn, so the first syllables
	// of the interruption survive instead of being dropped with the
	// playback gate.
	bargeCand := newBargeCandidateBuffer(bargeCandidateMaxSamples)
	// bargeFloorRMS is the EMA of mic RMS learnt from non-playback frames
	// (see handleAudioFrame). Barge-in requires the residual to clear both
	// the configured threshold and 3x this floor, so a noisy room raises the
	// bar instead of false-triggering. 0 until first learnt.
	var bargeFloorRMS float64
	var bargeFloorInit bool

	// feedVad pushes one echo-cancelled frame through the VAD and reports
	// whether the detector now holds a speech segment. Used as the denoiser's
	// second opinion in the post-TTS gate; the barge-in block keeps its own
	// inline drain loop.
	feedVad := func(clean []float32) bool {
		vadBuffer.Push(clean)
		for vadBuffer.Size() >= cfg.VAD.WindowSize {
			head := vadBuffer.Head()
			chunk := vadBuffer.Get(head, cfg.VAD.WindowSize)
			vadBuffer.Pop(cfg.VAD.WindowSize)
			vadDetector.AcceptWaveform(chunk)
		}
		return !vadDetector.IsEmpty()
	}

	// beginBargeInTurn clears the abandoned ASR generation and arms the next
	// listening turn, seeding it with seed: the candidate buffer's gated
	// residual frames. No unverified TTS frame can enter ASR — every sample
	// in seed passed the warm/loud/echo/voiced gates and held for the full
	// sustain window before this runs. streaming.Submit copies each chunk,
	// so slicing seed here is safe even though the caller drops its
	// reference right after; the offline path copies into sessionSamples.
	beginBargeInTurn := func(seed []float32) {
		resetASR()
		state = StateListening
		streaming.SetEndpointEnabled(true)
		if tinyasrStreaming != nil {
			tinyasrStreaming.SetEndpointEnabled(true)
		}
		sessionText = ""
		lastVoiceAt = time.Now()
		turnStartedAt = time.Time{}
		if len(seed) > 0 {
			if streaming != nil {
				for i := 0; i < len(seed); i += 400 {
					end := i + 400
					if end > len(seed) {
						end = len(seed)
					}
					streaming.Submit(seed[i:end])
				}
			} else {
				sessionSamples = append([]float32(nil), seed...)
			}
		}
	}

	// handleAudioFrame processes one audio frame.
	// fromBrowser=true  → browser mic (skips wake word, goes straight to listening)
	// fromBrowser=false → local system mic (full state machine: wake word + follow-up + listening)
	//
	// It is the body of audioPipeline.process and runs ONLY on that pipeline's
	// one goroutine, which is what makes it safe to touch the AEC weights, the
	// speech enhancer, the VAD, both ASR streams and the local state variables
	// without a single additional lock. Do not call it from anywhere else: a
	// second caller would race all of them at once. Sources go through
	// submitAudioFrame, which only queues.
	handleAudioFrame := func(samples []float32, fromBrowser bool) {
		defer func() {
			if r := recover(); r != nil {
				log.Printf("[AUDIO] Panic recovered while processing an audio frame: %v", r)
			}
		}()
		// sherpaMu serialises this goroutine's own sherpa C calls (KWS, VAD)
		// per frame. The denoiseGate, streaming ASR and offline ASR workers
		// each own separate sherpa handles on their own goroutines and do not
		// take this lock — taking it across a decode would block every frame
		// here and defeat those workers.
		sherpaMu.Lock()
		defer sherpaMu.Unlock()
		vadFedPost = false // per-frame: post-TTS gate may set this below
		reportFrame(len(samples))

		// --- Duplex coordinator delivery (frame top, pipeline goroutine) ---
		// Deliver staged playback edges (sentence starts / drain) staged by
		// the player goroutine, and replay the frame clock so a held semantic
		// gate expires on schedule. Commands are executed below in the same
		// order the legacy loop already performs them.
		if dupAdapt != nil {
			now := time.Now()
			var frameCmds []duplex.Command
			if text, atNano, ok := dupAdapt.takeSentenceStart(); ok {
				frameCmds = append(frameCmds, dupAdapt.observe(duplex.Observation{Kind: duplex.TtsSentenceStarted, Text: text, At: time.Unix(0, atNano)})...)
			}
			if atNano, ok := dupAdapt.takeDrain(); ok {
				frameCmds = append(frameCmds, dupAdapt.observe(duplex.Observation{Kind: duplex.TtsDrained, At: time.Unix(0, atNano)})...)
			}
			if dupAdapt.coord.State() == duplex.UserTurnPending {
				frameCmds = append(frameCmds, dupAdapt.observe(duplex.Observation{Kind: duplex.AsrPartial, At: now})...)
			}
			for _, cmd := range frameCmds {
				switch cmd.Kind {
				case duplex.FinalizeTurn:
					if pendingDuplexFinalize {
						pendingDuplexFinalize = false
						finalizeTurn()
					}
				case duplex.BackchannelNod:
					publishCompanionAction(bus, "nod")
				case duplex.InterruptTurn:
					// Coordinator-initiated interrupt (lexical veto / tick-driven
					// classification). Seed the new turn with whatever gated
					// candidate audio is buffered, exactly as the legacy
					// confirm path does — the seed passed every gate.
					atomic.StoreInt32(&stopPlayback, 1)
					publishPhase(bus, "interrupted")
					if interruptCurrent != nil {
						interruptCurrent()
					}
					bargeStartNano.Store(0)
					beginBargeInTurn(bargeCand.Take())
					bargeInFlushed = true
				case duplex.RecordTruncated:
					log.Printf("[DUPLEX] Truncated turn heard=%q (recorded by legacy path)", cmd.Heard)
				}
			}
			if pendingDuplexFinalize && dupAdapt.coord.State() == duplex.Thinking {
				// Coordinator finalized the turn but the FinalizeTurn command
				// did not reach us (command-order edge). Flush the held text
				// through the legacy path now.
				pendingDuplexFinalize = false
				finalizeTurn()
			}
		}
		if startupTTSActive.Load() {
			// "System ready" shortened the startup window enough to overlap
			// capture on fast starts. Drop those frames rather than letting
			// the phrase become the first ASR turn.
			return
		}

		var sum float32
		for _, s := range samples {
			sum += s * s
		}
		rms := math.Sqrt(float64(sum / float32(len(samples))))

		// The meter must update on every frame in every state. It used to live
		// in the wake-word branch, so the line froze for a whole turn and read
		// as audio stutter.
		if rms > levelPeak {
			levelPeak = rms
		}
		if rateLimit(&levelPrintAt, levelPrintInterval) {
			fmt.Printf("\r[AUDIO] Level: %.4f  dropped: %d ", levelPeak, micPipe.Load().Dropped())
			levelPeak = 0
		}

		lastMicMu.Lock()
		lastMicRMS = rms
		lastMicMu.Unlock()

		playing := atomic.LoadInt32(&ttsPlaying) != 0
		postTTS := false
		if nano := lastTTSEndNano.Load(); nano > 0 {
			if time.Since(time.Unix(0, nano)) < postTTSAECWindow {
				postTTS = true
			} else {
				lastTTSEndNano.Store(0)
			}
		}

		// Learn the room noise floor for the adaptive barge-in threshold.
		// Only non-playback, non-post-TTS frames count, so Mai's own voice
		// never raises it; the EMA also decays toward rms when rms < floor.
		if !playing && !postTTS && rms > 0 {
			if !bargeFloorInit {
				bargeFloorRMS = rms
				bargeFloorInit = true
			} else {
				bargeFloorRMS += 0.02 * (rms - bargeFloorRMS)
			}
		}

		// Playback is a hard ASR gate. Every frame while ttsPlaying is set is
		// handled by the echo/barge-in block below and never reaches ASR by
		// default. Do not flush a residual ring when playback ends: whatever
		// the canceller failed to remove is Mai's voice, not user speech.
		if playing && !wasTTSPlaying {
			wasTTSPlaying = true
			bargeInFlushed = false
			resetASR()
			resetVAD()
		} else if !playing && wasTTSPlaying {
			wasTTSPlaying = false
			bargeInFlushed = false
			// Playback has drained. A confirmed barge-in kept adaptation
			// frozen through the drain (see the confirm site below); now
			// unfreeze so the canceller relearns normally. Also discard
			// any unconfirmed candidate audio: playback ending without a
			// confirm killed that candidate, and its samples must not
			// seed a later, unrelated barge-in.
			if echoCanceller != nil {
				echoCanceller.SetAdaptationFrozen(false)
			}
			bargeCand.Clear()
			resetVAD()
			if state == StateListening {
				streaming.SetEndpointEnabled(true)
				if tinyasrStreaming != nil {
					tinyasrStreaming.SetEndpointEnabled(true)
				}
			}
		}

		// While Mai is speaking, echo-cancel her own voice against the speaker
		// reference so it does not reach ASR. If a real (different) speaker shows
		// up in the residual, that's a genuine barge-in — stop playback and hand
		// the user's echo-free words to ASR.
		if atomic.LoadInt32(&ttsPlaying) != 0 {
			if bargeInFlushed {
				// The interruption has already been handed to ASR. Playback
				// may take a few more milliseconds to unwind; do not capture
				// or flush the same speech again.
				return
			}
			if echoCanceller != nil {
				// Adapt from the very first playback frame: during the warmup
				// window the gate below stays closed, so feeding the filter
				// early is pure training (echo only) and it converges before
				// detection arms.
				aecStart := time.Now()
				clean := echoCanceller.Process(samples)
				if aecSamples.Add(1)%64 == 0 {
					observability.RecordStage("aec", time.Since(aecStart))
				}
				crms := rmsOf(clean)
				lastMicMu.Lock()
				lastMicRMS = crms
				lastMicMu.Unlock()

				// Let the enhancer judge the residual: a fan or HVAC drone that
				// survives the echo canceller is noise, not an interruption.
				if denoiser != nil {
					denoiser.Feed(clean, true)
				}

				// VAD is the second opinion on the residual. The denoiser is
				// useful, but its 100ms worker verdict can lag or classify a
				// quiet accented syllable as stationary noise. A Silero speech
				// segment is a strong enough signal to keep the frame and to
				// let barge-in proceed.
				vadBuffer.Push(clean)
				for vadBuffer.Size() >= cfg.VAD.WindowSize {
					head := vadBuffer.Head()
					chunk := vadBuffer.Get(head, cfg.VAD.WindowSize)
					vadBuffer.Pop(cfg.VAD.WindowSize)
					vadDetector.AcceptWaveform(chunk)
				}
				// Drain every completed segment into a per-candidate witness
				// instead of leaving it queued: an unpopped segment from
				// before playback would otherwise make vadSpeech true for
				// the whole reply, confirming fan bursts on stale evidence.
				// The witness is reset per candidate (see bargeVadWitness),
				// so only segments produced DURING this candidate count.
				for !vadDetector.IsEmpty() {
					vadDetector.Front()
					vadDetector.Pop()
					bargeVadWitness.Store(true)
				}
				vadSpeech := bargeVadWitness.Load()

				warm := time.Since(time.Unix(0, ttsStartedNano.Load())) > bargeInWarmup
				loud := crms > bargeLoudThreshold(cfg.Audio.BargeInThreshold*bargeInMargin, bargeFloorRMS)
				// The coherence scan costs ~1.6M multiply-adds, so it only runs
				// once the cheap energy gate has already fired. It also runs
				// during warmup now: bargeArmed uses it to let clearly-not-echo
				// speech interrupt from the first frames of a reply.
				var coherence float64
				if loud {
					coherence = echoCanceller.EchoCoherence(clean)
				}
				// Energy alone must not cut Mai off: her own voice is loud in the
				// residual too. Two independent checks have to agree before this
				// is treated as the user speaking.
				//   * notEcho - the residual must not be a delayed copy of what
				//     Mai just played. A 4096-tap canceller needs a couple of
				//     seconds of echo to converge, so at the 400ms warmup her
				//     leaked voice used to trip this gate at warmup+sustain,
				//     every single time.
				//   * voiced - the enhancer must have analysed the residual and
				//     found speech in it, which rejects a stationary drone that
				//     clears the energy gate and carries no words.
				//
				// Voicing is a two-detector agreement at CONFIRM time, not
				// either-detector-alone: a non-stationary fan burst (spin-up
				// whine) can momentarily pass the enhancer's energy-ratio
				// test ~0.3 while Silero sees no speech, and the old OR let
				// that alone cut Mai off. The OR still BUFFERs frames (a
				// candidate starts on either signal, so no audio is lost),
				// but confirm additionally requires Silero to have produced
				// a segment during THIS candidate (bargeVadWitness, drained
				// above). Silero needs ~0.5s of speech to emit a segment, so
				// a genuine 150ms interruption confirms on its next frames
				// once Silero agrees; a fan burst never gets a segment.
				notEcho := coherence < bargeInEchoMax
				denSpeech := denoiser.HaveVerdict() && denoiser.Speech()
				voiced := denSpeech || vadSpeech
				// No frame is queued for ASR here, not even one that looks
				// voiced: the burst is only a candidate until the sustain gate
				// confirms it below. Passing frames are buffered in bargeCand
				// and seeded into the next turn only on confirm; a candidate
				// that dies discards them. That keeps the e7ec0fb guarantee
				// (Mai's own TTS out of STT) without losing the interruption's
				// first syllables.
				if !cfg.Audio.BargeInEnabled {
					return
				}
				switch {
				case !loud || !bargeArmed(warm, coherence, bargeInEchoMax):
					// Candidate died (or never started): discard any buffered
					// candidate audio and unfreeze adaptation. The same two
					// lines appear in every reset branch below.
					if dupAdapt != nil && bargeStartNano.Load() != 0 {
						// Burst ended: the coordinator may classify a short
						// burst as a backchannel nod. It never decides an
						// interrupt from duration alone — unconfirmed bursts
						// die silently instead of cutting Mai off on noise.
						cmds := dupAdapt.observe(duplex.Observation{Kind: duplex.VadEnd, Coherent: coherence, At: time.Now()})
						for _, cmd := range cmds {
							if cmd.Kind == duplex.BackchannelNod {
								publishCompanionAction(bus, "nod")
								log.Printf("[BARGE-IN] Backchannel nod (held < %dms, residual RMS=%.4f).", cfg.Audio.BackchannelMaxMs, crms)
							}
						}
					}
					bargeStartNano.Store(0)
					if !bargeInFlushed {
						bargeCand.Clear()
					}
					if echoCanceller != nil {
						// Unfreeze even after a nod: the burst ended, so any
						// later candidate re-freezes from scratch. Keeping
						// adaptation frozen past a dead candidate would
						// silently degrade echo cancellation for the rest
						// of the reply.
						echoCanceller.SetAdaptationFrozen(false)
					}
				case !notEcho:
					if dupAdapt != nil && bargeStartNano.Load() != 0 {
						dupAdapt.observe(duplex.Observation{Kind: duplex.CandidateCanceled, At: time.Now()})
					}
					bargeStartNano.Store(0)
					bargeCand.Clear()
					if echoCanceller != nil {
						echoCanceller.SetAdaptationFrozen(false)
					}
					if rateLimit(&bargeLogNano, 4*time.Second) {
						log.Printf("[BARGE-IN] Echo suppressed (residual RMS=%.4f, %.0f%% reference correlation).", crms, coherence*100)
					}
				case !voiced:
					if dupAdapt != nil && bargeStartNano.Load() != 0 {
						dupAdapt.observe(duplex.Observation{Kind: duplex.CandidateCanceled, At: time.Now()})
					}
					bargeStartNano.Store(0)
					bargeCand.Clear()
					if echoCanceller != nil {
						echoCanceller.SetAdaptationFrozen(false)
					}
					if rateLimit(&bargeLogNano, 4*time.Second) {
						log.Printf("[BARGE-IN] Stationary noise ignored in residual (RMS=%.4f).", crms)
					}
				default:
					// Buffer before the sustain check so the confirming
					// frame is part of the seed, not dropped with it.
					bargeCand.Append(clean)
					start := bargeStartNano.Load()
					if start == 0 {
						bargeVadWitness.Store(false) // fresh candidate: Silero must re-earn its vote
						bargeStartNano.Store(time.Now().UnixNano())
						// Freeze adaptation for the candidate's lifetime:
						// near-end speech must not be learned as echo.
						// Unfrozen when the candidate dies (reset branches
						// above) or, on confirm, after playback drains.
						if echoCanceller != nil {
							echoCanceller.SetAdaptationFrozen(true)
						}
						if dupAdapt != nil {
							dupAdapt.observe(duplex.Observation{Kind: duplex.SpeechBurst, Coherent: coherence, At: time.Now()})
						}
					} else if held := time.Since(time.Unix(0, start)); held >= bargeInSustain {
						// Two-detector agreement at confirm: the enhancer
						// said speech AND Silero produced a segment during
						// THIS candidate. A fan burst passes the enhancer's
						// ratio test transiently but never earns a Silero
						// segment, so it dies here instead of cutting Mai
						// off. Genuine speech confirms as soon as Silero
						// agrees (its segment appears within ~0.5s of onset);
						// the candidate audio stays buffered meanwhile, so
						// no syllables are lost to the wait.
						if !bargeConfirmed(denSpeech, bargeVadWitness.Load()) {
							if rateLimit(&bargeLogNano, 4*time.Second) {
								log.Printf("[BARGE-IN] Uncorroborated burst held (RMS=%.4f, enhancer=%v silero=%v) — waiting for agreement.", crms, denSpeech, bargeVadWitness.Load())
							}
							return
						}
						if dupAdapt != nil {
							// Legacy confirm already decided; inform the
							// coordinator so its state tracks reality.
							dupAdapt.observe(duplex.Observation{Kind: duplex.SpeechBurst, Coherent: coherence, At: time.Now()})
						}
						// The manager does not own the duplex state yet — this
						// branch only runs while ttsPlaying is set, so reporting
						// the transition from here is honest, and it is the one
						// place on the audio path that knows an overlap is
						// happening. Label the burst and close the episode:
						// observation only, the gate above has already decided,
						// so nothing below can change what Mai does.
						sessions.SetState(session.StateSpeaking)
						sessions.ObserveOverlap()
						class := session.Classify(session.Features{
							ResidualRMS:       crms,
							Coherence:         coherence,
							Speech:            voiced,
							Overlap:           held,
							AssistantSpeaking: true,
						})
						overlap := sessions.Overlap()
						log.Printf("[BARGE-IN] Real speech over TTS detected (residual RMS=%.4f, mic RMS=%.4f, echo corr=%.2f, held %v, class=%s, overlaps=%d). Stopping playback.",
							crms, rms, coherence, held, class, overlap.Count)
						sessions.SetState(session.StateIdle)
						bargeStartNano.Store(0)
						atomic.StoreInt32(&stopPlayback, 1)
						publishPhase(bus, "interrupted")
						if interruptCurrent != nil {
							interruptCurrent()
						}
						// No Reset() here: adaptation stays frozen through
						// the playback drain so the tail of the interruption
						// is not learned as echo. The playback-end toggle
						// above unfreezes once playback has drained.
						sessionSamples = nil
						// Stop the reply and seed the new turn with the
						// buffered candidate audio (Take clears the buffer,
						// so it cannot be seeded twice). The seed is
						// AEC-clean residual that passed every gate and held
						// for the full sustain window, so handing it to ASR
						// does not reopen the TTS leak the gate prevents;
						// later frames still wait for the drain
						// (bargeInFlushed below).
						beginBargeInTurn(bargeCand.Take())
						bargeInFlushed = true
						return
					}
				}
			}
			// No genuine interruption: her echo is not user input, so drop the frame.
			return
		}

		if atomic.LoadInt32(&isSpeaking) != 0 {
			return
		}

		// Post-TTS AEC: after TTS finishes, continue echo cancellation for
		// postTTSAECWindow so room reverberation doesn't reach ASR. The window
		// covers the echo tail; genuine speech above the residual/noise floor
		// passes through.
		if postTTS {
			if echoCanceller != nil {
				aecStart := time.Now()
				clean := echoCanceller.Process(samples)
				if aecSamples.Add(1)%64 == 0 {
					observability.RecordStage("aec", time.Since(aecStart))
				}
				crms := rmsOf(clean)
				if denoiser != nil {
					denoiser.Feed(clean, true)
				}
				// VAD second opinion on the residual, mirroring the barge-in
				// block: the denoiser can misjudge a quiet syllable, so its
				// non-speech verdict below only drops the frame if the VAD
				// also has no speech segment.
				vadSpeechPost := feedVad(clean)
				vadFedPost = true
				// Restore the e7ec0fb post-TTS gate: the residual itself must
				// clear the speech threshold. Letting a loud raw mic override
				// a quiet residual is exactly how TTS reverb slipped through.
				if crms < cfg.Audio.BargeInThreshold {
					return // just echo, drop it
				}
				// Reverb check: verify residual is not lingering reverberation from Mai's playback.
				if echoCanceller.EchoCoherence(clean) >= bargeInEchoMax {
					return // reverb tail of Mai's playback, drop it
				}
				// Above the threshold, but a stationary drone clears the
				// threshold while carrying no words — so the enhancer must also
				// agree that this is speech before it reaches ASR, unless the
				// VAD (second opinion) has a speech segment in the residual.
				if denoiser.HaveVerdict() && !denoiser.Speech() && !vadSpeechPost {
					return
				}
				// Residual above threshold — genuine speech, fall through.
				// Downstream VAD/ASR should see the echo-cancelled frame, not
				// the raw one that still contains Mai's reverb tail. Keep the
				// energy value in sync too: the wake/follow-up gates below use
				// it, and raw speaker audio must not open the ASR gate after
				// the residual has been judged safe.
				samples = clean
				rms = crms
			} else {
				return
			}
		}

		// The enhancer is not a frame gate. A fan may occasionally reach KWS,
		// but a quiet accented phoneme must never be deleted before ASR: the
		// old whole-frame drop here could erase the start of a command while
		// KWS was still confirming the wake word.

		if fromBrowser {
			runListening(samples)
			return
		}

		// ── Local mic: existing state machine ──
		switch state {
		case StateWakeWord:
			// Follow-up: if the user speaks within the 15s window, skip wake word.
			// lastResponseTime is written by the TTS player goroutine, so read
			// it under the same mutex to avoid a torn time.Time.
			lastResponseMu.Lock()
			inFollowUpWindow := time.Since(lastResponseTime) < 15*time.Second
			lastResponseMu.Unlock()
			if inFollowUpWindow {
				var lastChunk []float32
				if vadFedPost {
					lastChunk = samples
				} else {
					vadBuffer.Push(samples)
					for vadBuffer.Size() >= cfg.VAD.WindowSize {
						head := vadBuffer.Head()
						lastChunk = vadBuffer.Get(head, cfg.VAD.WindowSize)
						vadBuffer.Pop(cfg.VAD.WindowSize)
						vadDetector.AcceptWaveform(lastChunk)
					}
				}

				// Keep the actual follow-up utterance start. The completed
				// VAD segment is only evidence that speech happened; by the
				// time it exists, the 25ms frame and short ASR pre-roll may
				// already have been gated out or reset.
				captureFollowUpFrame(samples, rms > 0.004)

				if !vadDetector.IsEmpty() {
					// The VAD reports a segment only after speech ends, so the
					// current 25ms frame is usually silence by then. Measure the
					// segment itself, and always pop it: an unpopped segment
					// blocks every newer one.
					segment := vadDetector.Front()
					segmentRMS := rmsOf(segment.Samples)
					vadDetector.Pop()

					if segmentRMS > 0.001 {
						log.Printf("[FOLLOW-UP] Speech detected (segment level %.4f)! Skipping wake word.", segmentRMS)
						publishPhase(bus, "listening")
						// Replay the retained speech-shaped audio into the
						// active ASR paths. This preserves the first answer
						// if the user spoke before the follow-up state or
						// ASR gate opened, instead of making them repeat it.
						replayFollowUpPreRoll()
						lastVoiceAt = time.Now()
						state = StateListening
						streaming.SetEndpointEnabled(true)
						if tinyasrStreaming != nil {
							tinyasrStreaming.SetEndpointEnabled(true)
						}

						if streaming == nil && tinyasrStreaming == nil {
							// The completed VAD segment is the complete first
							// answer. Submit that exact audio now: leaving it
							// only in sessionSamples would wait for another
							// VAD segment, making the user repeat themselves.
							// Copy because Pop may release segment storage.
							utterance := append([]float32(nil), segment.Samples...)
							if offlineWorker != nil && len(utterance) > 0 {
								offlineGen = offlineWorker.Submit(utterance)
								offlinePending = true
								offlineForced = false
								sessionSamples = nil
							} else {
								preBuffer := make([]float32, lookbackSize)
								for i := 0; i < lookbackSize; i++ {
									preBuffer[i] = lookbackBuffer[(lookbackIdx+i)%lookbackSize]
								}
								sessionSamples = append(preBuffer, lastChunk...)
							}
						}
						return
					}
				}
			}

			for _, s := range samples {
				lookbackBuffer[lookbackIdx] = s
				lookbackIdx = (lookbackIdx + 1) % lookbackSize
			}

			if inFollowUpWindow {
				captureFollowUpFrame(samples, rms > 0.004)
			}

			kwsStream.AcceptWaveform(16000, samples)
			if atomic.LoadInt32(&ttsPlaying) == 0 {
				// Feed the decoder through the same VAD/energy gate used by
				// the listening state. This is what preserves the command
				// prefix: KWS confirmation is often 20-300ms late, and the
				// ASR stream must already contain those words when it fires.
				submitASRFrame(samples, rms > 0.004)
				submitTinyASRFrame(samples, rms > 0.004)
				if rms > 0.004 {
					lastVoiceAt = time.Now()
				}
				// Keep the live caption current while KWS is still confirming.
				pollASR()
				pollTinyASR()
			}

			// Dropped-frames is part of the standing status line, not just a debug
			// aid: it is the only evidence that the capture thread has never been
			// stalled by audio processing. Zero here is the duplex property holding.
			//
			// Rate-limited because this runs on the pipeline goroutine: an
			// unbuffered write per frame competes with the serial drain and shows
			// up as dropped frames.
			// Bounded per frame: after any pipeline stall the spotter backlog
			// would otherwise decode in one burst on this goroutine (and the
			// old per-decode fmt.Print("*") wrote to stdout inside the same
			// loop — unbuffered writes here compete with the serial drain).
			// Remaining backlog drains over the next frames; sherpa buffers it.
			for decodes := 0; decodes < 8 && spotter.IsReady(kwsStream); decodes++ {
				spotter.Decode(kwsStream)
				result := spotter.GetResult(kwsStream)
				if result.Keyword == "" {
					continue
				}
				// Always drain and reset a detection, even during cooldown:
				// skipping Decode here used to let audio pile up in the stream
				// and delayed the next wake after the cooldown expired.
				spotter.Reset(kwsStream)
				if time.Since(lastDetected) < time.Duration(cfg.KWS.CooldownMs)*time.Millisecond {
					continue
				}
				lastDetected = time.Now()
				log.Printf("\n[WAKE] Detected %q! Listening...", result.Keyword)
				publishPhase(bus, "listening")

				// Do not reset the ASR stream here. The keyword spotter
				// reports 20-300ms after the phrase starts, so by now the
				// decoder may already hold "Mai, send a message to ...".
				// Keeping that stream (and stripping the leading wake word
				// at finalization) is what preserves the command prefix.
				snap := streaming.Snapshot()
				liveText := strings.TrimSpace(stripWakeWordPrefix(snap.Text))
				// Only the decoder's text can tell us whether the user
				// already continued past the wake word. VAD is non-empty
				// for the wake word itself, so it must not suppress the
				// greeting when the decoder is simply a little late.
				speechInProgress := liveText != ""
				// Route greeting through the orchestrator so it shares the
				// turn-sequence space and can be truncated by an
				// interruption. If speech was already present, skip the
				// greeting entirely: it would talk over the command.
				wantGreeting := !speechInProgress && orch != nil
				if speechInProgress {
					log.Printf("[WAKE] Speech already in progress; preserving ASR prefix (%q).", snap.Text)
				}

				// Publish the listening state before the greeting
				// goroutine can start playback, so the state machine and
				// TTS agree about the turn from the first frame.
				state = StateListening
				streaming.SetEndpointEnabled(true)
				if tinyasrStreaming != nil {
					tinyasrStreaming.SetEndpointEnabled(true)
				}
				if streaming == nil && tinyasrStreaming == nil && offlineWorker != nil {
					// Offline ASR receives no pre-wake frames through the
					// streaming gate. Seed it from the lookback ring so a
					// command spoken immediately after the wake phrase is
					// transcribed without requiring a repetition.
					sessionSamples = sessionSamples[:0]
					for i := 0; i < lookbackSize; i++ {
						sessionSamples = append(sessionSamples, lookbackBuffer[(lookbackIdx+i)%lookbackSize])
					}
					prosodySamples = append(prosodySamples[:0], sessionSamples...)
				}
				turnStartedAt = time.Time{}
				// A greeting is only skipped when the decoder already heard
				// more than the wake word; keep the existing text and let
				// the turn finalizer clean it.
				if liveText != "" {
					lastVoiceAt = time.Now()
				}
				if wantGreeting {
					go orch.Speak(pickGreeting())
				}
				return
			}

		case StateListening:
			runListening(samples)
		}
	}

	micPipe.Store(newAudioPipeline(func(f micFrame) { handleAudioFrame(f.samples, f.fromBrowser) }))
	// Nothing is playing at startup, so the consumer gets the idle burst
	// budget. There is no echo to model, and ASR decoding is already on its
	// own worker, so this only absorbs VAD/KWS/denoiser jitter.
	micPipe.Load().SetMaxLag(audioIdleLagFrames)

	// The capture callback. This runs on miniaudio's device thread and must do
	// as close to nothing as possible: a bounded queue hand-off is the whole
	// job. Every millisecond spent in here is audio the microphone did not
	// capture, so there is no RMS scan, no echo cancellation, no logging and
	// no lock that anything else could hold — the pipeline's push never blocks.
	capture.onSamples = func(samples []float32) {
		submitAudioFrame(samples, false)
	}

	// Start capture
	if err := capture.Start(); err != nil {
		log.Fatalf("Failed to start capture: %v", err)
	}

	log.Println("Running. Say wake word to begin. Press Ctrl+C to exit.")

	// Wait for interrupt
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop
	log.Println("\n[SYSTEM] Shutting down immediately...")

	cancel() // Cancel the background context (stops Ollama requests, etc.)
	capture.Stop()
	// Stop the audio pipeline *before* closing workerChan, and after stopping
	// capture. The processing goroutine sends finalized turns into workerChan
	// from inside handleAudioFrame, so joining it first is what keeps a frame
	// that was already in flight from sending on a closed channel during
	// shutdown.
	if dropped := micPipe.Load().Dropped(); dropped > 0 {
		log.Printf("[AUDIO-PIPELINE] Shutting down after dropping %d frame(s) to queue pressure.", dropped)
	}
	micPipe.Load().Stop()
	close(workerChan)

	// Stop speech and join every goroutine that may be inside sherpa's
	// GenerateWithConfig BEFORE main returns — the deferred DeleteOfflineTts
	// would otherwise free the engine mid-generation (0xc0000005 crash).
	close(ttsShutdown)
	go func() {
		for range ttsSentCh {
		}
	}() // unblock any blocked senders
	atomic.StoreInt32(&stopPlayback, 1)
	ttsWG.Wait()
	if episodicMem != nil {
		if err := episodicMem.Close(); err != nil {
			log.Printf("[Memory] Episodic close: %v", err)
		}
	}

	// Wait briefly for cleanup, then force exit
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		log.Println("[SYSTEM] Graceful shutdown complete.")
	case <-time.After(2 * time.Second):
		log.Println("[SYSTEM] Shutdown timeout - forcing exit.")
	}
}

// startOllama starts the ollama serve process and returns a function to kill it.
func startOllama() func() {
	cmd := exec.Command("ollama", "serve")
	// Flash attention + quantized KV cache roughly halve KV memory, which is
	// what lets an all-layers GPU load (num_gpu=999) fit a 4GB card alongside
	// the context window. Only set values the user hasn't already chosen in
	// their own environment. NOTE: this only affects a server Mai spawns — a
	// pre-running tray/service instance keeps its launch environment.
	env := os.Environ()
	for _, kv := range []string{"OLLAMA_FLASH_ATTENTION=1", "OLLAMA_KV_CACHE_TYPE=q8_0"} {
		key := kv[:strings.IndexByte(kv, '=')]
		if os.Getenv(key) == "" {
			env = append(env, kv)
		}
	}
	cmd.Env = env
	if err := cmd.Start(); err != nil {
		log.Printf("[OLLAMA] Warning: Failed to start ollama serve: %v. Assuming it is already running.", err)
		return func() {}
	}
	log.Println("[OLLAMA] Started background server")
	return func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
			log.Println("[OLLAMA] Stopped background server")
		}
	}
}

// generateOllamaResponse sends text to Ollama and returns the generated text.
// rateLimit reports whether a diagnostic may be logged now, allowing at most one
// message per interval per stamp. Used for the barge-in "why didn't it fire"
// messages, which would otherwise repeat on every captured frame.
func rateLimit(stamp *atomic.Int64, every time.Duration) bool {
	now := time.Now().UnixNano()
	prev := stamp.Load()
	if now-prev < int64(every) {
		return false
	}
	return stamp.CompareAndSwap(prev, now)
}

func generateOllamaResponse(ctx context.Context, cfg models.Config, prompt string) (string, error) {
	client := &http.Client{}

	body := map[string]interface{}{
		"model":      cfg.LLM.Model,
		"prompt":     prompt,
		"system":     cfg.LLM.SystemPrompt,
		"stream":     false,
		"keep_alive": llm.KeepAliveValue(cfg.LLM.KeepAlive),
		"options": map[string]interface{}{
			"temperature": cfg.LLM.Sampling.Temperature,
			"top_p":       cfg.LLM.Sampling.TopP,
			"num_predict": cfg.LLM.Sampling.MaxTokens,
		},
	}
	if cfg.LLM.Sampling.MinP > 0 {
		body["options"].(map[string]interface{})["min_p"] = cfg.LLM.Sampling.MinP
	}
	if cfg.LLM.NumCtx > 0 {
		body["options"].(map[string]interface{})["num_ctx"] = cfg.LLM.NumCtx
	}
	if cfg.LLM.NumGPU > 0 {
		body["options"].(map[string]interface{})["num_gpu"] = cfg.LLM.NumGPU
	}
	if cfg.LLM.Think != nil {
		body["think"] = *cfg.LLM.Think
	}
	requestBody, _ := json.Marshal(body)

	log.Printf("[OLLAMA] Requesting response from %s...", cfg.LLM.Model)
	req, _ := http.NewRequestWithContext(ctx, "POST", cfg.LLM.URL, bytes.NewBuffer(requestBody))
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("ollama post: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("ollama error status: %d", resp.StatusCode)
	}

	respBody, _ := io.ReadAll(resp.Body)
	var result struct {
		Response string `json:"response"`
	}
	if err := json.Unmarshal(respBody, &result); err != nil {
		return "", err
	}

	return result.Response, nil
}

// langInList reports whether a recognizer language tag ("en", "en-US",
// "ml", ...) matches any entry in list (entries compared case-insensitively
// on the primary subtag).
func langInList(lang string, list []string) bool {
	lang = strings.ToLower(strings.TrimSpace(lang))
	if i := strings.IndexAny(lang, "-_"); i > 0 {
		lang = lang[:i]
	}
	for _, l := range list {
		if lang == strings.ToLower(strings.TrimSpace(l)) && lang != "" {
			return true
		}
	}
	return false
}

// join concatenates directory and filename with forward slash.
func join(dir, file string) string {
	if dir == "" {
		return file
	}
	if file == "" {
		return dir
	}
	last := dir[len(dir)-1]
	if last == '/' || last == '\\' {
		return dir + file
	}
	return dir + "/" + file
}

// loadEnvFile loads KEY=VALUE pairs from a .env file into environment variables.
func loadEnvFile(path string) {
	data, err := os.ReadFile(path)
	if err != nil {
		return // .env file is optional
	}

	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		parts := strings.SplitN(line, "=", 2)
		if len(parts) != 2 {
			continue
		}

		key := strings.TrimSpace(parts[0])
		value := strings.TrimSpace(parts[1])

		// Remove surrounding quotes
		if len(value) >= 2 && (value[0] == '"' && value[len(value)-1] == '"') || (value[0] == '\'' && value[len(value)-1] == '\'') {
			value = value[1 : len(value)-1]
		}

		os.Setenv(key, value)
		log.Printf("[ENV] Loaded: %s", key)
	}
}

// resolveConfigEnv replaces config values that match environment variable names
// with the actual env var values. This lets users put "OPENROUTER_API" in config.yaml
// and have it resolved from the .env file or system environment.
func resolveConfigEnv(cfg *models.Config) {
	cfg.LLM.APIKey = resolveEnv(cfg.LLM.APIKey)
	cfg.LLM.Cloud.APIKey = resolveEnv(cfg.LLM.Cloud.APIKey)
	cfg.LLM.URL = resolveEnv(cfg.LLM.URL)
	cfg.LLM.Cloud.URL = resolveEnv(cfg.LLM.Cloud.URL)
	cfg.Vision.APIKey = resolveEnv(cfg.Vision.APIKey)
}

func resolveEnv(val string) string {
	if val == "" {
		return val
	}
	// If the value looks like an env var name (uppercase, underscores, no spaces)
	// and the env var exists, use the env var value
	if envVal := os.Getenv(val); envVal != "" {
		return envVal
	}
	return val
}

// publishPhase tells both avatar clients which part of the turn is active.
// It is the single choreography source; the UIs must not infer it from text.
func publishPhase(bus interfaces.EventBus, phase string) {
	if bus == nil {
		return
	}
	bus.Publish(interfaces.Event{
		Type:   "companion.phase",
		Source: "main",
		Payload: map[string]interface{}{
			"phase":   phase,
			"turn_id": observability.CurrentTurnID(),
		},
	})
}

// publishCompanionAction asks both avatar clients to play a physical
// gesture (jump, wave, dance, ...). It follows the same bus pattern as
// publishPhase/publishProsody: the native bridge forwards companion.action
// to the overlay, and the server bridge forwards it to the browser, whose
// ws-client already handles it generically (character.performAction).
// Duration matches the orchestrator's existing companion.action producer.
func publishCompanionAction(bus interfaces.EventBus, action string) {
	if bus == nil || action == "" {
		return
	}
	bus.Publish(interfaces.Event{
		Type:   "companion.action",
		Source: "main",
		Payload: map[string]interface{}{
			"action":   action,
			"duration": 4.0,
		},
	})
}

// publishProsody sends measured features of the sentence about to be played,
// so the viseme schedule and head beats follow the real audio.
func publishProsody(bus interfaces.EventBus, features personality.ProsodyFeatures) {
	if bus == nil {
		return
	}
	bus.Publish(interfaces.Event{
		Type:   "companion.prosody",
		Source: "main.tts",
		Payload: map[string]interface{}{
			"pause_ratio":    features.PauseRatio,
			"pitch_variance": features.PitchVariance,
			"rms":            features.RMSEnergy,
			"turn_id":        observability.CurrentTurnID(),
		},
	})
}

// publishTranscript pushes one streamed transcript segment to the companion
// UI. The TTS player (not the orchestrator) owns this so the text advances in
// lock-step with the voice: a sentence is announced when its playback starts,
// and the turn is finalized once the queue drains.
func publishTranscript(bus interfaces.EventBus, text string, done bool) {
	if bus == nil {
		return
	}
	bus.Publish(interfaces.Event{
		Type:   "chat.response",
		Source: "main.tts",
		Payload: map[string]interface{}{
			"text": text,
			"done": done,
		},
	})
}

// publishASRTranscript forwards one live ASR result to the browser companion as
// asr.partial (final=false) or asr.final (final=true).
//
// It publishes to the bus rather than holding a *server.Bridge because the
// voice path has no bridge handle, and because the bridge already subscribes to
// this topic. Cost on the audio goroutine matters: internal/events dispatches
// subscribers synchronously on the caller's goroutine, so this is only safe
// because the handler is a single non-blocking hub broadcast.
//
// Callers must therefore publish on CHANGES, not per frame. The streaming
// recognizer only produces new text every 560ms chunk, so one publish per
// revised result is ~2/sec.
func publishASRTranscript(bus interfaces.EventBus, text string, final bool) {
	if bus == nil || text == "" {
		return
	}
	// turn_id is intentionally left unset: internal/server/protocol.go documents
	// that clients must treat a missing turn_id as "current utterance" until the
	// turn coordinator lands. Inventing an ID scheme here would only create a
	// second one for that wave to reconcile against.
	bus.Publish(interfaces.Event{
		Type:   "perception.audio.partial",
		Source: "main.asr",
		Payload: map[string]interface{}{
			"text":  text,
			"final": final,
		},
	})
}

// publishTTSAudioChunk packs a single callback chunk as raw int16 little-endian
// PCM and pushes it onto the event bus so the bridge can forward it to the
// browser in real time. The payload is raw bytes rather than base64: the
// publisher already runs on the TTS/audio thread, so the goal is to move the
// remaining per-sample work (decode) off that thread entirely. Muted marks
// audio the browser plays at zero gain: the sound comes from the local speakers
// and the tab only needs the same timeline for lip sync and the speaking state.
func publishTTSAudioChunk(bus interfaces.EventBus, samples []float32, sampleRate int, done bool, muted bool, durationSeconds ...float64) {
	if bus == nil {
		return
	}
	duration := 0.0
	if len(durationSeconds) > 0 && durationSeconds[0] > 0 {
		duration = durationSeconds[0]
	}
	var pcm []byte
	if len(samples) > 0 {
		pcm = make([]byte, len(samples)*2)
		for j, s := range samples {
			if s > 1.0 {
				s = 1.0
			} else if s < -1.0 {
				s = -1.0
			}
			s16 := int16(s * 32767.0)
			pcm[j*2] = byte(s16 & 0xFF)
			pcm[j*2+1] = byte(s16 >> 8)
		}
	}
	bus.Publish(interfaces.Event{
		Type:   "tts.audio.chunk",
		Source: "main",
		Payload: map[string]interface{}{
			"pcm":              pcm,
			"sample_rate":      sampleRate,
			"done":             done,
			"muted":            muted,
			"duration_seconds": duration,
		},
	})
}

func publishTTSAudio(bus interfaces.EventBus, samples []float32, sampleRate int, done bool) {
	if bus == nil || len(samples) == 0 {
		return
	}

	const chunkSize = 8192
	totalSamples := len(samples)

	for i := 0; i < totalSamples; i += chunkSize {
		end := i + chunkSize
		isLastChunk := false
		if end >= totalSamples {
			end = totalSamples
			isLastChunk = true
		}

		chunk := samples[i:end]
		buf := make([]byte, len(chunk)*2)
		for j, s := range chunk {
			if s > 1.0 {
				s = 1.0
			} else if s < -1.0 {
				s = -1.0
			}
			s16 := int16(s * 32767.0)
			buf[j*2] = byte(s16 & 0xFF)
			buf[j*2+1] = byte(s16 >> 8)
		}

		encoded := base64.StdEncoding.EncodeToString(buf)
		bus.Publish(interfaces.Event{
			Type:   "tts.audio.chunk",
			Source: "main",
			Payload: map[string]interface{}{
				"audio":       encoded,
				"sample_rate": sampleRate,
				"done":        done && isLastChunk,
			},
		})
	}
}
