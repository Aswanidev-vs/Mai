package models

// Config holds all settings.
type Config struct {
	Audio struct {
		SampleRate            int     `yaml:"sample_rate"`
		BargeInEnabled        bool    `yaml:"barge_in_enabled"`
		BargeInThreshold      float64 `yaml:"barge_in_threshold"`
		BargeInWarmupMs       int     `yaml:"barge_in_warmup_ms"`      // AEC convergence wait before barge-in arms; <=0 = 400ms
		BargeInSustainMs      int     `yaml:"barge_in_sustain_ms"`     // Sustained speech required to trigger; <=0 = 150ms
		BargeInEchoMax        float64 `yaml:"barge_in_echo_max"`       // Max correlation with Mai's own playback that still counts as an interruption; <=0 = 0.7, >=1 disables
		SemanticGateMs        int     `yaml:"semantic_gate_ms"`        // Hold after VAD end before finalizing a turn, so mid-thought pauses don't split it; 0 = off (finalize immediately)
		SemanticGateExtendMs  int     `yaml:"semantic_gate_extend_ms"` // Extra hold when the transcript trails off (e.g. ends in "um"), so a half-thought isn't answered
		BackchannelEnabled    bool    `yaml:"backchannel_enabled"`     // Master switch: brief bursts during playback count as acknowledgments (nods), not interruptions
		BackchannelMaxMs      int     `yaml:"backchannel_max_ms"`      // Bursts shorter than this during playback are backchannels; at/above it is a real interruption
		BackchannelCooldownMs int     `yaml:"backchannel_cooldown_ms"` // Minimum interval between backchannel nods, so acknowledgments can't repeatedly reset playback
		InterruptTruncate     bool    `yaml:"interrupt_truncate"`      // Record only the spoken prefix of Mai's reply when barge-in truncates it
		ThinkingChime         bool    `yaml:"thinking_chime"`
		TTSPlayLocalAlways    bool    `yaml:"tts_play_local_always"` // Play voice on local speakers even when the companion UI is open; avoids browser autoplay-silence
	} `yaml:"audio"`
	// Denoise configures microphone background-noise suppression (Sherpa-ONNX
	// streaming DPDFNet). It stops stationary noise — laptop fans, HVAC, mains
	// hum — from reaching the wake-word spotter, VAD and ASR as speech.
	Denoise struct {
		Enabled        bool    `yaml:"enabled"`
		Model          string  `yaml:"model"`    // Streaming DPDFNet ONNX export (profile dpdfnet_16khz)
		Provider       string  `yaml:"provider"` // "cpu", "cuda", "coreml", "opencl"
		NumThreads     int     `yaml:"num_threads"`
		SpeechRatioMin float64 `yaml:"speech_ratio_min"` // Denoised/raw energy ratio below which a frame is noise, not speech
	} `yaml:"denoise"`
	KWS struct {
		Provider   string `yaml:"provider"` // "cpu", "cuda", "coreml", "opencl"
		ModelDir   string `yaml:"model_dir"`
		Encoder    string `yaml:"encoder"`
		Decoder    string `yaml:"decoder"`
		Joiner     string `yaml:"joiner"`
		Tokens     string `yaml:"tokens"`
		Keywords   string `yaml:"keywords"`
		NumThreads int    `yaml:"num_threads"`
		CooldownMs int    `yaml:"cooldown_ms"`
	} `yaml:"kws"`
	VAD struct {
		Provider           string  `yaml:"provider"` // "cpu", "cuda", "coreml", "opencl"
		Model              string  `yaml:"model"`
		WindowSize         int     `yaml:"window_size"`
		Threshold          float32 `yaml:"threshold"`
		MinSilenceDuration float32 `yaml:"min_silence_duration"`
		MinSpeechDuration  float32 `yaml:"min_speech_duration"`
		MaxSpeechDuration  float32 `yaml:"max_speech_duration"`
		NumThreads         int     `yaml:"num_threads"`
	} `yaml:"vad"`
	ASR struct {
		// ActiveModel selects which model to use: "qwen3" | "kitten" | "nemotron" | "omnilingual" | "transducer" | "tinyasr" | "multilingual"
		ActiveModel string `yaml:"active_model"`
		Provider    string `yaml:"provider"` // "cpu", "cuda", "coreml", "opencl"
		NumThreads  int    `yaml:"num_threads"`
		Debug       int    `yaml:"debug"`

		// Pipeline controls the streaming turn boundary and final transcript
		// handling. The zero values fall back to the shipped defaults in
		// cmd/mai; they are explicitly configurable so the two halves can be
		// A/B tested on a machine where CPU pressure is the limiting factor.
		Pipeline struct {
			// VADEndpointSilenceMs finalizes a streaming turn after this much
			// verified silence, even if the decoder's own trailing-blank rule
			// has not fired yet. It is a backstop, not a replacement for the
			// recognizer endpoint: the decoder still owns the normal boundary.
			VADEndpointSilenceMs int `yaml:"vad_endpoint_silence_ms"`
			// MaxTurnSeconds caps a single command turn. Without it a decoder
			// that keeps repeating the last phrase can hold a turn open until
			// the recognizer's 20s rule3.
			MaxTurnSeconds float64 `yaml:"max_turn_seconds"`
			// PostTTSAECMs is how long echo cancellation stays armed after
			// playback. Defaults to 2500ms; shorter windows let the TTS tail
			// reach the decoder and be mistaken for user speech.
			PostTTSAECMs int `yaml:"post_tts_aec_ms"`
			// ASRQueueDepth bounds the decoupled ASR worker queue in capture
			// frames. The audio callback never waits for the decoder.
			ASRQueueDepth int `yaml:"asr_queue_depth"`
		} `yaml:"pipeline"`

		// Dual-model: use a secondary offline model for unsupported languages
		DualMode struct {
			Enabled           bool     `yaml:"enabled"`
			FallbackModel     string   `yaml:"fallback_model"`     // "qwen3" | "kitten" | "omnilingual"
			FallbackLanguages []string `yaml:"fallback_languages"` // e.g. ["ml"] for Malayalam
		} `yaml:"dual_mode"`

		// Qwen3-ASR (offline, LLM-based, 30+ languages)
		Qwen3 struct {
			ModelDir       string `yaml:"model_dir"`
			ConvFrontend   string `yaml:"conv_frontend"`
			Encoder        string `yaml:"encoder"`
			Decoder        string `yaml:"decoder"`
			Tokenizer      string `yaml:"tokenizer"`
			Language       string `yaml:"language"`
			DecodingMethod string `yaml:"decoding_method"`
		} `yaml:"qwen3"`

		// Kitten-ASR small enhanced (offline, pure-Go safetensors engine;
		// KittenML INT4 quantized.safetensors + quant_meta.json, or the BF16
		// model.safetensors). Runs without sherpa-onnx/ONNX Runtime.
		Kitten struct {
			ModelDir     string `yaml:"model_dir"`
			Weights      string `yaml:"weights"`        // default "quantized.safetensors"
			Tokenizer    string `yaml:"tokenizer"`      // default: <model_dir>/tokenizer, else <model_dir>
			Language     string `yaml:"language"`       // full name ("English") forces the scaffold; "auto"/"" = detect
			Accent       string `yaml:"accent"`         // enriched [Accent='...'] tag, e.g. "indian-english"; "" = model's own
			MaxNewTokens int    `yaml:"max_new_tokens"` // default 448
			Enrichment   bool   `yaml:"enrichment"`     // parse Kitten's inline emotion/delivery/pause tags into the emotion side-channel; false = plain text only
		} `yaml:"kitten"`

		// TinyASR (offline, pure-Go via wazero WASM runtime; LID auto-detects
		// language). English via en-ru-uk.tzf; Malayalam via ta-te-kn-ml.tzf.
		TinyASR struct {
			WASMPath            string  `yaml:"wasm"`                  // prebuilt web/tinyasr.wasm
			ModelDir            string  `yaml:"model_dir"`             // directory holding .tzf / tinylid.bin / silero_vad.onnx
			EnglishModel        string  `yaml:"english_model"`         // e.g. "en-ru-uk.tzf"
			MalayalamModel      string  `yaml:"malayalam_model"`       // e.g. "ta-te-kn-ml.tzf"
			LIDModel            string  `yaml:"lid_model"`              // e.g. "tinylid.bin"
			VADModel            string  `yaml:"vad_model"`              // "" = reuse vad.model (silero_vad.onnx)
			Candidates          string  `yaml:"candidates"`            // LID candidates, e.g. "en,ml"
			ConfidenceThreshold float64 `yaml:"confidence_threshold"`  // below this, default to English
			Beam                int     `yaml:"beam"`                  // 0 = default 4
			LowCPU              bool    `yaml:"low_cpu"`
		} `yaml:"tinyasr"`

		// Nemotron 3.5 (streaming transducer, 40 languages).
		// model_dir selects the latency variant (e.g. ...-560ms-... vs ...-1120ms-...);
		// both share this same streaming-transducer path.
		Nemotron struct {
			ModelDir                string  `yaml:"model_dir"`
			Encoder                 string  `yaml:"encoder"`
			Decoder                 string  `yaml:"decoder"`
			Joiner                  string  `yaml:"joiner"`
			Tokens                  string  `yaml:"tokens"`
			Language                string  `yaml:"language"` // "en", "auto", etc.
			DecodingMethod          string  `yaml:"decoding_method"`
			MaxActivePaths          int     `yaml:"max_active_paths"`
			EnableEndpoint          int     `yaml:"enable_endpoint"`
			Rule1MinTrailingSilence float32 `yaml:"rule1_min_trailing_silence"`
			Rule2MinTrailingSilence float32 `yaml:"rule2_min_trailing_silence"`
			Rule3MinUtteranceLength float32 `yaml:"rule3_min_utterance_length"`
		} `yaml:"nemotron"`

		// Omnilingual ASR (offline CTC, 1600+ languages incl. Malayalam)
		Omnilingual struct {
			ModelDir string `yaml:"model_dir"`
			Model    string `yaml:"model"`
			Tokens   string `yaml:"tokens"`
			Language string `yaml:"language"` // "auto" or specific lang
		} `yaml:"omnilingual"`

		// Transducer (Zipformer, Conformer, etc.)
		Transducer struct {
			ModelDir                string  `yaml:"model_dir"`
			Encoder                 string  `yaml:"encoder"`
			Decoder                 string  `yaml:"decoder"`
			Joiner                  string  `yaml:"joiner"`
			Tokens                  string  `yaml:"tokens"`
			Language                string  `yaml:"language"`
			DecodingMethod          string  `yaml:"decoding_method"`
			MaxActivePaths          int     `yaml:"max_active_paths"`
			EnableEndpoint          int     `yaml:"enable_endpoint"`
			Rule1MinTrailingSilence float32 `yaml:"rule1_min_trailing_silence"`
			Rule2MinTrailingSilence float32 `yaml:"rule2_min_trailing_silence"`
			Rule3MinUtteranceLength float32 `yaml:"rule3_min_utterance_length"`
		} `yaml:"transducer"`
	} `yaml:"asr"`
	TTS struct {
		Provider         string  `yaml:"provider"` // "cpu", "cuda", "coreml", "opencl"
		ActiveModel      string  `yaml:"active_model"`
		NumThreads       int     `yaml:"num_threads"`
		Debug            int     `yaml:"debug"`
		OutputSampleRate int     `yaml:"output_sample_rate"`
		TTSVoiceStyle    string  `yaml:"voice_style"` // Optional: "calm", "warm", "energetic", "serious", "soft"
		BaseSpeed        float32 `yaml:"base_speed"`  // Baseline speech rate; lower = warmer/calmer (supertonic only honors speed)
		// OutputGain is a makeup gain applied to every synthesized sample after
		// the style/emotion volume. Style presets attenuate ("calm" = 0.9), and
		// a model that ignores speed (Pocket does) can only ever get quieter
		// from a style, so this is the knob that restores the level. <=0 = 1.0.
		OutputGain float32 `yaml:"output_gain"`
		// PitchShift enables emotion/style pitch shaping. Pocket ignores speed
		// entirely, so pitch is the only expressive lever it has; the shift is
		// applied to the decoded audio and therefore works on every model. Off
		// by default because per-sentence pitch changes trade vocal consistency
		// for expression, and consistency is what makes a clone recognisable.
		PitchShift bool `yaml:"pitch_shift"`
		// Humanize adds per-sentence micro-variation to TTS delivery: speed
		// jittered by up to ±2.5% and, only when pitch shaping is on, pitch by
		// up to ±1.5%. The jitter is seeded by (turn, sentence index), so it is
		// deterministic — replaying a turn sounds identical. It changes no
		// words and inserts no silence. nil means enabled; false restores the
		// exact legacy emotion/style parameters for every sentence.
		Humanize *bool `yaml:"humanize"`
		// ExciterAmount mixes synthesised harmonics of the voice's presence band
		// into the air band, restoring perceived brightness on a band-limited
		// model (Pocket is 24 kHz, so it has no real top end). 0 = off.
		ExciterAmount float32 `yaml:"exciter_amount"`
		// NormalizeLoudness brings every utterance's active speech to
		// TargetLoudnessDBFS. Style presets and the engine itself set only the
		// absolute sample level, and Pocket's is ~9 dB low (measured -25.3
		// dBFS), so without this the whole voice is quiet no matter how the
		// preset is tuned. nil = enabled.
		NormalizeLoudness *bool `yaml:"normalize_loudness"`
		// TargetLoudnessDBFS is the loudness normalisation target in dBFS
		// (-16 is normal program level). >=0 = -16.
		TargetLoudnessDBFS float64 `yaml:"target_loudness_dbfs"`
		Supertonic         struct {
			ModelDir          string  `yaml:"model_dir"`
			DurationPredictor string  `yaml:"duration_predictor"`
			TextEncoder       string  `yaml:"text_encoder"`
			VectorEstimator   string  `yaml:"vector_estimator"`
			Vocoder           string  `yaml:"vocoder"`
			TTSJson           string  `yaml:"tts_json"`
			UnicodeIndexer    string  `yaml:"unicode_indexer"`
			VoiceStyle        string  `yaml:"voice_style"`
			Sid               int     `yaml:"sid"`
			NumSteps          int     `yaml:"num_steps"`
			Speed             float32 `yaml:"speed"`
			Extra             string  `yaml:"extra"` // Opaque JSON passed to supertonic (e.g. '{"lang": "en"}')
		} `yaml:"supertonic"`
		Kokoro struct {
			ModelDir    string  `yaml:"model_dir"`
			Model       string  `yaml:"model"`
			Voices      string  `yaml:"voices"`
			Tokens      string  `yaml:"tokens"`
			DataDir     string  `yaml:"data_dir"`
			Lexicon     string  `yaml:"lexicon"`
			Lang        string  `yaml:"lang"`
			Sid         int     `yaml:"sid"` // Kokoro speaker/voice id (0 = af_heart, the most natural US female)
			LengthScale float32 `yaml:"length_scale"`
		} `yaml:"kokoro"`
		Pocket struct {
			ModelDir        string  `yaml:"model_dir"`
			Streaming       bool    `yaml:"streaming"` // Deliver generated audio callbacks immediately when true
			Bundle          string  `yaml:"bundle"`
			Tokenizer       string  `yaml:"tokenizer"`
			BosBeforeVoice  string  `yaml:"bos_before_voice"`
			LmFlow          string  `yaml:"lm_flow"`
			LmMain          string  `yaml:"lm_main"`
			Encoder         string  `yaml:"encoder"`
			Decoder         string  `yaml:"decoder"`
			TextConditioner string  `yaml:"text_conditioner"`
			VocabJson       string  `yaml:"vocab_json"`
			TokenScoresJson string  `yaml:"token_scores_json"`
			Precision       string  `yaml:"precision"`
			Temperature     float32 `yaml:"temperature"`
			// Seed makes the flow-matching noise deterministic. Pocket samples
			// noise every frame, so without a fixed seed the same sentence comes
			// out with a different timbre and level each time. nil keeps the
			// engine default (random).
			Seed *int `yaml:"seed"`
			// BatchSentences merges the sentences the LLM streaming handoff
			// produces into a single synthesis call. Pocket pays a large fixed
			// cost per call (fresh LM state + EOS search), so several short
			// sentences synthesized together are far faster in aggregate than
			// one at a time. nil means enabled for Pocket.
			BatchSentences *bool `yaml:"batch_sentences"`
			BatchMaxChars  int   `yaml:"batch_max_chars"` // Character budget per merged request; <=0 = 160
			// VoiceEmbeddingCacheCapacity caches the encoded reference voice so
			// the encoder runs once per reference instead of once per sentence.
			// <=0 = sherpa's own default (50).
			VoiceEmbeddingCacheCapacity int    `yaml:"voice_embedding_cache_capacity"`
			LSDSteps                    int    `yaml:"lsd_steps"`
			Voice                       string `yaml:"voice"`
		} `yaml:"pocket"`
		ZipVoice struct {
			ModelDir string `yaml:"model_dir"`
			Encoder  string `yaml:"encoder"`
			Decoder  string `yaml:"decoder"`
			DataDir  string `yaml:"data_dir"`
			Lexicon  string `yaml:"lexicon"`
			Tokens   string `yaml:"tokens"`
			Vocoder  string `yaml:"vocoder"`
		} `yaml:"zipvoice"`
		VoiceCloning struct {
			Enabled              bool    `yaml:"enabled"`
			ReferenceAudio       string  `yaml:"reference_audio"`
			ReferenceText        string  `yaml:"reference_text"`
			MaxReferenceAudioLen float32 `yaml:"max_reference_audio_len"`
		} `yaml:"voice_cloning"`
	} `yaml:"tts"`
	LLM struct {
		Provider         string `yaml:"provider"` // Default provider: "ollama", "openai", "gemini", "claude", "openrouter", "llamacpp"
		Model            string `yaml:"model"`
		URL              string `yaml:"url"`
		APIKey           string `yaml:"api_key"`
		AutoStart        bool   `yaml:"auto_start"`
		SystemPrompt     string `yaml:"system_prompt"`
		HybridMode       bool   `yaml:"hybrid_mode"`
		LocalModel       string `yaml:"local_model"`        // Model for local provider (Ollama)
		Think            *bool  `yaml:"think"`              // Ollama think mode: false disables reasoning, nil = use model default
		NumCtx           int    `yaml:"num_ctx"`            // Ollama context window; 0 = Ollama default (4096 on small GPUs)
		NumGPU           int    `yaml:"num_gpu"`            // Ollama GPU layers (-ngl); 999 = all layers, 0 = auto by VRAM heuristic
		KeepAlive        string `yaml:"keep_alive"`         // Ollama residency: "-1" = never unload, "10m"/"30m", "0" = unload after each request; "" = default 10m
		ChatHistoryTurns int    `yaml:"chat_history_turns"` // Verbatim user/assistant pairs sent to the chat API; 0 = 10

		// Sampling controls generation behavior (temperature, top_p, max_tokens).
		Sampling struct {
			Temperature float64 `yaml:"temperature"`
			TopP        float64 `yaml:"top_p"`
			MinP        float64 `yaml:"min_p"` // Ollama min_p — rejects low-probability tokens; 0 disables
			MaxTokens   int     `yaml:"max_tokens"`
		} `yaml:"sampling"`

		// Cloud provider config — used when hybrid_mode is true.
		// If Cloud.Provider is set, it overrides Provider for cloud routing.
		Cloud struct {
			Provider string `yaml:"provider"` // "openai", "gemini", "claude", "openrouter", "nvidia"
			Model    string `yaml:"model"`    // Cloud model name (e.g., "gpt-4o", "gemini-2.0-flash", "claude-sonnet-4-20250514")
			URL      string `yaml:"url"`      // API endpoint (provider-specific defaults if empty)
			APIKey   string `yaml:"api_key"`  // API key for cloud provider
		} `yaml:"cloud"`
	} `yaml:"llm"`
	Vision struct {
		Provider string `yaml:"provider"` // "ollama", "openai", "gemini"
		Enabled  bool   `yaml:"enabled"`
		Model    string `yaml:"model"`
		URL      string `yaml:"url"`
		APIKey   string `yaml:"api_key"`
	} `yaml:"vision"`
	Privacy   Privacy `yaml:"privacy"`
	SpeakerID struct {
		Enabled        bool    `yaml:"enabled"`
		ReferenceAudio string  `yaml:"reference_audio"` // WAV file to enroll as "user"
		Threshold      float64 `yaml:"threshold"`       // 0.5=lenient, 0.7=balanced, 0.85=strict
	} `yaml:"speaker_id"`
	Agentic struct {
		Enabled        bool `yaml:"enabled"`
		AllowShell     bool `yaml:"allow_shell"`      // opt-in: shell_execute is off by default
		AllowFileWrite bool `yaml:"allow_file_write"` // opt-in: file_write is off by default
	} `yaml:"agentic"`
	MCP struct {
		Enabled bool     `yaml:"enabled"`
		Servers []string `yaml:"servers"`
	} `yaml:"mcp"`
	Server struct {
		Enabled             bool   `yaml:"enabled"`
		Port                int    `yaml:"port"`
		Token               string `yaml:"token"`
		RouteAudioToBrowser bool   `yaml:"route_audio_to_browser"`
	} `yaml:"server"`
}

type Privacy struct {
	DetectionEnabled bool     `yaml:"detection_enabled"`
	SensitiveWords   []string `yaml:"sensitive_words"`
	BlockCloud       bool     `yaml:"block_cloud_on_sensitivity"`
}
