# Mai - JARVIS-Class Autonomous AI Assistant

[![Go Version](https://img.shields.io/badge/go-1.25-blue)](https://golang.org)
[![License](https://img.shields.io/badge/license-MIT-green)](LICENSE.md)

> **Acknowledgment:** This project is heavily powered by the incredible [sherpa-onnx](https://github.com/k2-fsa/sherpa-onnx) speech processing toolkit.

**Mai** is a fully offline, **JARVIS-class autonomous agentic assistant** built in Go with a real-time 3D companion web UI. Unlike standard voice assistants that simply respond to queries, Mai is designed to perceive, reason, and act independently across your system — all while maintaining 100% local privacy and presenting a living, breathing 3D character companion.

> *"Not something you command, but something that understands, remembers, and acts quietly alongside you."*

---

## What Makes Mai Unique

| Feature | Mai | Typical Cloud Assistants |
|---------|-----|-------------------------|
| **Privacy** | 100% offline — your voice never leaves your machine | Audio sent to remote servers for processing |
| **Latency** | Sub-second response pipeline with local inference | Network-dependent, often 1-3s+ |
| **Cost** | Zero ongoing fees — run on your existing hardware | Subscription models or API metering |
| **Customizability** | Swap LLMs, TTS voices, and wake words freely | Locked to vendor's ecosystem |
| **Voice Cloning** | Built-in zero-shot cloning with 3-10s samples | Not available or requires expensive services |
| **Emotional Intelligence** | Prosody-aware STT + emotion-adaptive TTS | No emotional awareness |
| **Proactive Intelligence** | Pattern learning, anticipatory actions, idle reminders | Purely reactive |
| **User Modeling** | Learns preferences, habits, frequent apps, topics | Generic interactions |
| **Function Calling** | Structured JSON tool invocation from LLM | Raw text parsing only |
| **3D Companion** | Real-time VRM character with alive-ness system | Static text UI |
| **Open Source** | Fully open — modify, audit, and extend | Black-box proprietary systems |

---

## Companion Mode (Web UI)

Mai includes a browser-based companion interface with a real-time 3D character, voice interaction, and streaming responses.

### Features
- **VRM 3D Character** — Real-time rendered with Three.js + @pixiv/three-vrm
- **Alive-ness System** — CPT eye saccades, spring-damper head physics, auto-blink, mouse tracking, breathing, idle behaviors, micro-expressions, spontaneous smiling
- **Streaming TTS with Lip-Sync** — Audio chunks streamed to browser with word-level viseme scheduling and winner+runner mouth blending
- **Voice Input (Mic)** — Browser Web Audio API captures speech → PCM 16kHz → WebSocket → Sherpa-ONNX VAD/ASR pipeline
- **WebGPU/WebGL Rendering** — Automatic backend selection with fallback
- **PixiJS 2D Background** — Cozy warm-toned background with floating dust particles
- **Motion3 Animation** — VRoid .motion3.json parameter animations for idle movement
- **Emotion Display** — Real-time emotion badge showing current character state
- **WebSocket Real-time** — Bi-directional communication for instant responses

### Quick Start (Companion Mode)

```bash
# 1. Build with companion support
go build -o mai.exe ./cmd/mai

# 2. Run with companion flag
./mai.exe --companion

# 3. Open browser
# Navigate to http://localhost:8080
```

### Architecture

```
Browser (Three.js + Web Audio) ←→ WebSocket ←→ Go Server
    ↓                                      ↓
VRM Character Renderer              LLM / TTS / ASR
Motion3 Animations                  Sherpa-ONNX Pipeline
Live Lip-Sync                       Emotion Detection
Voice Input (Mic)                   Streaming Audio Chunks
```

### Voice Interaction Flow

```
1. User clicks mic → Web Audio API captures PCM 16kHz
2. PCM chunks sent via WebSocket (audio.input frames)
3. Server: Sherpa-ONNX VAD detects speech segments
4. Server: ASR transcribes speech → text
5. Server: LLM generates response → streaming text tokens
6. Server: TTS synthesizes audio → streaming chunks
7. Browser: Receives audio chunks → sequential playback
8. Browser: Viseme schedule drives mouth animation
9. Browser: RMS energy drives real-time mouth amplitude
```

---

## Desktop Overlay (Windows)

Mai can present the companion as a transparent, always-on-top desktop overlay instead of a browser tab. `transparent.exe` embeds the companion page at `http://localhost:8080/virtual/` in a borderless WebView2 window, so the VRM avatar floats over other applications. The overlay is Windows-only and requires the WebView2 runtime; the page is served by the companion server, so that server must be running.

### Overlay Behavior

- **Transparent, always-on-top window** — a layered Win32 tool window with no border or taskbar button, 320×480 logical pixels by default near the bottom-right of the screen. The WebView2 background is made fully transparent with `ICoreWebView2Controller2::put_DefaultBackgroundColor`; the Three.js canvas renders with per-pixel alpha, giving smooth transparency against the desktop instead of a color key.
- **Native host-side dragging** — pointer-down sends `beginDrag` to the Go host, which captures the cursor and moves the window directly from `WM_MOUSEMOVE`. Dragging does not round-trip every movement through the page, so the avatar tracks the pointer without a per-move round-trip.
- **Click-through toggle** — `Ctrl+Alt+C` toggles `WS_EX_TRANSPARENT`, letting mouse clicks pass through the overlay to the application underneath.
- **Perch and quit** — `Ctrl+Alt+P` (or double-clicking the avatar) places Mai on the bottom edge of the foreground window. `Ctrl+Alt+Q` quits the overlay; the companion server keeps running.

> These shortcuts are page-level handlers in `transparent/web/js/virtual.js`. The native host does not register system-wide hotkeys, so they require the WebView2 to receive keyboard focus.

### Directional Walking

Walking is host-driven: `walkTo`, `walkToForeground`, and `walkToTaskbar` animate the overlay window and emit `walkStart` with the movement delta. The page selects one of five imported VRMA clips from that delta, loops it while the window moves, and returns to idle on `walkEnd`.

| Movement on screen | Clip |
|--------------------|------|
| Mostly vertical, stationary, or away from the camera | `walk-front` |
| Diagonal up/down-left | `walk-three-quarter-left` |
| Mostly horizontal left | `walk-left-profile` |
| Diagonal up/down-right | `walk-three-quarter-right` |
| Mostly horizontal right | `walk-right-profile` |

There is no back-facing clip. When Mai walks straight away from the camera (mostly upward on screen), the forward/front clip is used. The selector treats movement as a profile when the horizontal component is at least 1.5× the vertical, as front when the vertical is at least 1.5× the horizontal, and as three-quarter otherwise. If a walk clip fails to load, the overlay falls back to its procedural walk cycle.

### WhatsApp Message Workflow

WhatsApp automation is a prepare/confirm workflow. It starts only from an explicit user request in the voice pipeline (ASR) or the companion chat box. The recipient and message come from that request; there is no hardcoded contact and no startup task, timer, or automatic send. If the contact or message is missing, Mai asks for it before opening WhatsApp.

The deterministic action parser is the primary path. The LLM also has a `whatsapp_send` fallback tool for phrasings the parser does not recognize. That tool is callable only while `HandleInput` is processing an explicit ASR/chat turn; startup, timers, and proactive tasks cannot invoke it. It prepares a draft and still requires confirmation.

1. If WhatsApp Desktop is not running, Mai opens it through the taskbar/search choreography (`Win+S`, type `WhatsApp`, Enter) and falls back to the Start Menu AppID. It does not use WhatsApp Web.
2. Mai walks the overlay to the taskbar while launching, then to the WhatsApp window once it is in the foreground.
3. Mai focuses WhatsApp, presses `Ctrl+F`, clears the previous search, types the contact name, and presses Enter.
4. Mai verifies that a chat composer appeared. If WhatsApp cannot be opened, or the contact/chat cannot be found, the overlay plays the `not_found` (sad) expression and Mai does not send anything.
5. Mai clicks the composer, clears any existing draft, and types the requested message.
6. Mai waits for confirmation. **The draft is prepared, not sent, until the user confirms.**
7. On confirmation, Mai re-checks that WhatsApp and the chat are still open, returns the caret to the composer, and only then presses Enter.

| Intent | Confirmation commands |
|--------|-----------------------|
| Send | `yes`, `ok`, `send it`, `confirm` |
| Cancel | `no`, `cancel`, `stop`, `don't send` |

Other close variants such as `send`, `go ahead`, `nope`, and `never mind` are also accepted. Cancelling clears the pending state but leaves the typed draft in the composer so it can be edited or sent manually. The `whatsapp_send` adapter is registered as a guarded fallback: `Automation.PrepareMessage` rejects calls outside an active user turn, and only `ConfirmSend` presses Enter after an explicit confirmation. The recipient is always taken from the user's request.

### Build, Run, and Stop

`make companion-virtual` builds `mai.exe` and `transparent.exe`, starts the companion server on port 8080, waits for `/api/health`, and launches the overlay at `http://localhost:8080/virtual/`. `make companion` starts the companion server/web UI without the overlay (`make companion-open` also opens the browser). This assumes `agentic.enabled: true` in `config.yaml`, because the companion server is started from the agentic initialization path.

```bash
# Build both binaries, start the server, and launch the overlay
make companion-virtual

# Stop only the overlay; the companion server keeps running
make stop-overlay

# Stop the overlay first, then the companion server
make stop
```

`make stop` depends on `make stop-overlay` on purpose. Killing the server first would leave the overlay open on WebView2's connection-refused page; stopping the overlay first avoids that. `make stop-overlay` terminates the overlay host (`transparent.exe`) or the native renderer (`native.exe`), whichever is running.

To run the pieces manually:

```bash
go build -o mai.exe ./cmd/mai
go build -o transparent.exe ./transparent
./mai.exe --companion
./transparent.exe --url http://localhost:8080/virtual/
```

### Native Vulkan Companion (opt-in)

A second presentation path replaces WebView2 and Three.js with a native Go + Vulkan renderer (`native/`, a separate module). It renders the VRM offscreen and composites it through `UpdateLayeredWindow`, so the character is a real per-pixel transparent Win32 window: the head and body are hittable, empty pixels are click-through, and dragging is handled in-process. It connects to the same companion WebSocket as the browser overlay, so the AI/ASR/TTS core is unchanged.

`make companion-native` builds `native.exe`, starts the companion server, and launches the native renderer against it. The WebView2 overlay remains the default during migration; the native path becomes the default only after the full live acceptance run passes.

```bash
# Native renderer driven by the companion server
make companion-native

# Hybrid laptops where the discrete GPU cannot present to the panel
make companion-native NATIVE_GPU=0

# Extra renderer flags, e.g. start at a different size
make companion-native NATIVE_FLAGS="-w 400 -h 560"
```

The renderer can also run offline without the server (`native.exe -overlay -physics -windows -vrm ... -vrma ...`); interactions still animate locally, they just are not reported to the core.

---

## Operating Modes

Mai operates in three modes, selected through configuration and runtime flags:

| Mode | Behavior | Use Case |
|------|----------|----------|
| **Legacy Mode** | Classic wake word → ASR → regex/LLM → TTS pipeline | Fast, simple commands with minimal overhead |
| **Agentic Mode** | Full cognitive loop with memory, ReAct tool use, and proactivity | Complex multi-step tasks, autonomous monitoring |
| **Companion Mode** | Web-based 3D character with voice interaction | Real-time conversational companion |

The desktop overlay described above is a presentation mode for Companion Mode, not a separate operating mode.

In **Agentic Mode**, Mai features:
- **Unified Prompt Engine**: Single prompt template with JARVIS personality — consistent across all task types
- **Natural Language ReAct**: Natural-language reasoning with structured JSON steps; up to 3 iterations per request
- **Multi-stage Routing**: Greeting fast path → skill routing → regex fast path → task-type routing → ReAct fallback
- **Emotion-Aware Pipeline**: Prosody analysis from audio → emotion detection → adapted TTS speed/pitch/volume
- **Proactive Intelligence**: Pattern learning (time-of-day, frequency), anticipatory suggestions, idle reminders
- **User Modeling**: Learns preferences, tracks habits, extracts topics, persists to `data/user_profile.json`
- **Interrupt Hierarchy**: 4-level priority system (critical > high > normal > low) with queue management
- **Hierarchical Memory**: Working (ring buffer) + Episodic (SQLite) + Semantic (vector search with lazy loading) + Procedural (skill patterns) + RAG pipeline
- **GPU Offloading**: Configurable CPU/CUDA/CoreML/OpenCL for KWS, VAD, ASR, TTS

Enable Agentic Mode in `config.yaml`:
```yaml
agentic:
  enabled: true
```

---

## Quick Start

```bash
# 1. Copy configuration template
cp config.example.yaml config.yaml

# 2. Start Ollama (if not already running)
ollama serve

# 3. Build the assistant
go build -o mai.exe ./cmd/mai

# 4. Run it
./mai.exe

# Optional: run with companion web UI
./mai.exe --companion

# Optional: specify a custom config file
# ./mai.exe -config my-config.yaml
```

Say **"Mai"**, **"Hey Mai"** to wake the assistant. Speak your request naturally.

---

## Features

### Core Pipeline (Legacy Mode)

| Feature | Status | Description |
|---------|--------|-------------|
| **Wake Word Detection** | ✅ Ready | Continuous listening for "Mai", "Hey Mai" using Zipformer KWS |
| **Voice Activity Detection** | ✅ Ready | Silero VAD automatically segments your speech |
| **Streaming ASR** | ✅ Ready | Real-time speech-to-text with NeMo CTC, Zipformer, or Qwen3 models |
| **Local LLM Integration** | ✅ Ready | Ollama backend with auto-start support; multi-provider capable |
| **Multi-Model TTS** | ✅ Ready | Switch between Supertonic, Pocket, and ZipVoice synthesizers |
| **Follow-Up Queries** | ✅ Ready | 15-second conversation window without repeating the wake word |
| **Interruptible Playback** | ✅ Ready | Speak during TTS to interrupt and redirect |
| **Structured Action Parser** | ✅ Ready | High-reliability regex parser (Fast Path) + LLM-based action fallback |
| **System Automation** | ✅ Ready | UI automation via RobotGo (WhatsApp, Telegram, YouTube, App Control) |
| **YAML Configuration** | ✅ Ready | Single config file controls all speech and LLM components |
| **Audio I/O** | ✅ Ready | Cross-platform microphone capture and speaker playback via miniaudio |
| **GPU Offloading** | ✅ Ready | CUDA/CoreML/OpenCL support for KWS, VAD, ASR, TTS |

### Companion UI Features

| Feature | Status | Description |
|---------|--------|-------------|
| **VRM 3D Character** | ✅ Ready | Real-time rendered with Three.js + @pixiv/three-vrm |
| **Streaming TTS Lip-Sync** | ✅ Ready | Word-level viseme scheduling + real-time RMS amplitude |
| **Voice Input (Mic)** | ✅ Ready | Web Audio API → PCM 16kHz → WebSocket → Sherpa-ONNX ASR |
| **Eye Saccades (CPT)** | ✅ Ready | Probability-weighted natural eye movement (800-4400ms intervals) |
| **Spring-Damper Head** | ✅ Ready | Stiffness=120, Damping=16 physics for mouse-tracking head movement |
| **Auto-Blink** | ✅ Ready | State machine: idle→closing(75ms)→opening(150-300ms), 3-8s delay |
| **Mouse Eye Tracking** | ✅ Ready | Raycast screen→3D plane projection for gaze following |
| **Breathing Animation** | ✅ Ready | Multi-layered sine waves (0.75Hz base rate) |
| **Idle Behaviors** | ✅ Ready | Stretch, glance, adjust, breatheDeep, headNod, shoulderShrug |
| **Micro-Expressions** | ✅ Ready | Subtle expression flickers every 3-8 seconds |
| **Spontaneous Smiling** | ✅ Ready | 15% chance every 8-20 seconds, sine curve fade |
| **Emotion Postures** | ✅ Ready | Head tilt varies by emotion (happy/sad/surprised/think) |
| **Motion3 Animations** | ✅ Ready | VRoid .motion3.json parameter animation playback (8 clips) |
| **WebGPU Rendering** | ✅ Ready | Automatic WebGPU→WebGL fallback |
| **PixiJS Background** | ✅ Ready | Cozy warm-toned 2D background with floating dust particles |
| **Emotion Display** | ✅ Ready | Real-time emotion badge showing current character state |
| **Voice Activity Gate** | ✅ Ready | Lip-sync pauses during silence, smooth release on speech end |

### Agentic Layer — Reasoning & Cognition

| Feature | Status | Description |
|---------|--------|-------------|
| **Unified Prompt Engine** | ✅ Ready | Single prompt template with JARVIS personality — consistent across all task types |
| **Natural Language ReAct** | ✅ Ready | Natural-language reasoning with structured JSON steps; up to 3 iterations per request |
| **Multi-stage Routing** | ✅ Ready | Greeting fast path → skill routing → regex fast path → task-type routing → ReAct fallback |
| **Fact Verifier** | ⚠️ Available | Claim and tool-result verification helpers exist, but are not wired into the active ReAct loop |

### Agentic Layer — Memory & Knowledge

| Feature | Status | Description |
|---------|--------|-------------|
| **Working Memory** | ✅ Ready | Lock-free ring buffer with O(1) add/get operations |
| **Episodic Memory** | ✅ Ready | SQLite-backed conversation and event history |
| **Semantic Memory** | ✅ Ready | Lazy-loaded vector store with JSONL append-only persistence and approximate search for large sets |
| **Procedural Memory** | ✅ Ready | Skill and tool usage pattern storage with success/failure tracking |
| **RAG Pipeline** | ✅ Ready | Semantic + episodic retrieval → LLM answer generation with confidence scoring |
| **Session Continuity** | ✅ Ready | Non-blocking session restore on startup |

### Agentic Layer — Emotional Intelligence

| Feature | Status | Description |
|---------|--------|-------------|
| **Text Emotion Detection** | ✅ Ready | Keyword-based emotion scoring (happy, sad, stressed, excited, frustrated, calm) |
| **Prosody Analyzer** | ✅ Ready | Audio feature extraction: RMS energy, zero-crossing rate, spectral centroid, pitch, volume variance, pause ratio |
| **Emotion-Aware TTS** | ✅ Ready | Adapts speed, pitch, volume, emphasis, and pause scale per detected emotion |
| **Response Adaptation** | ✅ Ready | Shortens responses for stressed users, prefixes empathy for frustrated users |
| **Character Emotion Display** | ✅ Ready | Real-time VRM expression changes based on detected emotion |

### Agentic Layer — Proactive Intelligence

| Feature | Status | Description |
|---------|--------|-------------|
| **Pattern Learning** | ✅ Ready | Tracks time-of-day and frequency patterns in user actions |
| **Predictive Actions** | ✅ Ready | Suggests actions based on learned patterns and current context |
| **Idle Reminders** | ✅ Ready | Notifies user of pending goals after 15+ minutes of silence |
| **Performance Monitoring** | ✅ Ready | Tracks action success rate, warns if below 50% |
| **Self-Improvement Loop** | ✅ Ready | Analyzes strategy performance every 10 minutes, adjusts approach |

### Agentic Layer — User Modeling

| Feature | Status | Description |
|---------|--------|-------------|
| **User Profile** | ✅ Ready | Persists name, preferences, frequent apps, topics to `data/user_profile.json` |
| **Preference Learning** | ✅ Ready | Extracts and remembers user preferences from conversations |
| **Habit Tracking** | ✅ Ready | Records interaction patterns by time of day and action type |
| **Topic Extraction** | ✅ Ready | Identifies user interests (music, coding, work, food, etc.) from conversation |
| **Context Injection** | ✅ Ready | User profile context injected into prompts for personalized responses |

### Agentic Layer — Infrastructure

| Feature | Status | Description |
|---------|--------|-------------|
| **Event Bus** | ✅ Ready | Snapshot-based pub/sub with zero-allocation dispatch (~18ns/publish) |
| **Tool Registry** | ✅ Ready | Dynamic tool discovery with categories, semantic search, runtime registration |
| **Interrupt Hierarchy** | ✅ Ready | 4-level priority system (critical > high > normal > low) with queue management |
| **Multi-Provider LLM** | ✅ Ready | Ollama, OpenAI, Gemini, Claude, OpenRouter, NVIDIA + Hybrid mode |
| **Privacy Guard** | ✅ Ready | Sensitive data detection for hybrid cloud/local routing |
| **Perception Bridge** | ✅ Ready | Audio transcription and vision event publishing |
| **Meta-Cognition** | ✅ Ready | Performance tracking, strategy analysis, and self-improvement |
| **MCP Client** | Optional | Auto-discovers tools from configured MCP servers when `mcp.enabled: true` |
| **Companion Skills** | ✅ Ready | Skill routing via `data/skills.json` (trigger phrases → skill execution) |

---

## GPU Offloading

Mai supports GPU acceleration for speech processing components. Configure in `config.yaml`:

```yaml
kws:
  provider: "cuda"   # "cpu" | "cuda" (NVIDIA) | "coreml" (macOS) | "opencl"

vad:
  provider: "cuda"

asr:
  provider: "cuda"

tts:
  provider: "cuda"
```

**Requirements:**
- NVIDIA GPU with CUDA support for `"cuda"`
- sherpa-onnx built with the corresponding backend

**Performance impact:**
- ASR: 2-5x faster transcription
- TTS: 3-10x faster synthesis
- VAD/KWS: Marginal improvement (already fast on CPU)

---

## Performance

### Benchmark Results (AMD Ryzen 5 5600H)

| Component | Latency | Allocs | Notes |
|-----------|---------|--------|-------|
| Event bus publish | **18 ns** | 0 | Zero allocation |
| Event bus (10 handlers) | **128 ns** | 0 | Zero allocation |
| Echo detection | **310 ns** | 2 | Stack-allocated set |
| Working memory add | **13 ns** | 0 | Ring buffer |
| Working memory get | **8 ns** | 0 | Direct index |
| Task classification | **434 ns** | 2 | String matching |
| Prompt construction | **1.3 μs** | 10 | String builder |
| Cosine similarity (8-d) | **12 ns** | 0 | Math only |
| Cosine similarity (384-d) | **323 ns** | 0 | Math only |
| Semantic search (100 vectors) | **1.9 μs** | 9 | Brute force |
| Semantic search (1000 vectors) | **18 μs** | 22 | Approximate search |

### End-to-End Latency Breakdown

```
User stops speaking
    ↓
ASR transcription:     50-500ms  (ONNX — hardware-bound)
    ↓
Echo detection:        310ns     (stack-allocated)
Emotion detection:     ~200ns    (keyword match)
Task classification:   434ns     (string match)
Memory storage:        13ns      (ring buffer)
Prompt construction:   1.3μs     (string builder)
    ↓
LLM inference:         500ms+    (Ollama — network + model)
```

**Total Go pipeline overhead (excluding ML): ~2.3μs**

---

## Emotion-Adaptive Pipeline

Mai detects user emotion from both text and audio prosody, then adapts its voice, responses, and character expression:

```
User speaks → Audio samples → Prosody Analyzer → Emotion Detection
                                     ↓
Text transcript → Text Emotion Detection → Combined Emotion State
                                     ↓
                    ┌────────────────┼────────────────┐
                    ↓                ↓                ↓
            Prompt Engine      TTS Adapter      Character
         (tone directives)  (speed/pitch/vol)  (VRM expression)
```

**TTS Adaptation by Emotion:**

| Emotion | Speed | Pitch | Volume | Pauses | Character Expression |
|---------|-------|-------|--------|--------|---------------------|
| **Stressed** | -15% | -5% | -10% | +30% | Head droop, furrowed brows |
| **Frustrated** | -10% | -2% | -5% | +20% | Head tilt, tight mouth |
| **Sad** | -20% | -8% | -15% | +50% | Head droop, sad eyes |
| **Excited** | +15% | +5% | +10% | -20% | Head lift, wide eyes, smile |
| **Happy** | +5% | +3% | +5% | -10% | Head tilt right, smile, squint |
| **Calm** | -5% | -2% | -5% | +10% | Neutral posture, relaxed |

---

## Character Alive-ness System

The VRM character uses AIRI-inspired techniques to feel alive:

### Eye Movement (CPT-Distributed Saccades)
- Probability-weighted intervals: 7.5% at 800ms, 11% at 1200ms, ... up to 4400ms
- Feels natural — short saccades more frequent than long ones
- Mouse tracking via screen→3D plane raycasting

### Auto-Blink (State Machine)
- Three phases: idle → closing (75ms ease-out) → opening (150-300ms ease-in)
- 3-8 second delay between blinks
- Skips when eyes already near-closed (threshold 0.15)
- Double-blink chance: 22%

### Spring-Damper Head Physics
- Stiffness=120, Damping=16, Mass=1 (matching AIRI)
- Semi-implicit Euler integration with snap-to-target
- Applied to yaw/pitch/roll for mouse tracking

### Lip Sync (Winner+Runner Blending)
- Top 2 visemes blended (not winner-take-all)
- Mouth-integrated emotions (happy→aa, angry→ee, etc.)
- Smoothstep release (200ms crossfade) when speech ends

### Breathing & Idle
- Multi-layered sine waves at 0.75Hz base rate
- Idle behaviors: stretch, glance, adjust, breatheDeep, headNod, shoulderShrug
- Micro-expressions: subtle flickers every 3-8 seconds
- Spontaneous smiling: 15% chance every 8-20 seconds

---

## Interrupt Hierarchy

Mai uses a priority-based interrupt system to handle concurrent requests:

| Level | Examples | Behavior |
|-------|----------|----------|
| **CRITICAL** | "emergency", "help me", "danger" | Always interrupts — stops current task immediately |
| **HIGH** | "important", "asap", "stop", "cancel" | Interrupts speaking or processing |
| **NORMAL** | Regular requests | Queued if currently busy |
| **LOW** | Background tasks | Processed only when idle |

---

## Prerequisites

| Requirement | Version | Notes |
|-------------|---------|-------|
| Go | 1.25+ | [Download](https://golang.org/dl/) |
| Ollama | Latest | [Download](https://ollama.com) — for LLM backend |
| ONNX Runtime | Bundled | Included via `sherpa-onnx-go` |
| Node.js | 18+ | For local npm packages (three, @pixiv/three-vrm) |

### Optional
- **NVIDIA GPU** — For CUDA acceleration of ASR/TTS
- **llama.cpp** — Alternative LLM backend if you prefer it over Ollama
- **OpenAI / Gemini / Claude API keys** — For hybrid cloud mode (optional)
- **Git LFS** — If cloning models from Hugging Face

---

## Setup Instructions

### 1. Clone the Repository

```bash
git clone <repository-url>
cd mai
```

### 2. Install Frontend Dependencies

```bash
npm install three @pixiv/three-vrm @pixiv/three-vrm-animation
```

### 3. Verify Models

All required ONNX models are included in the repository:

| Component | Model | Path |
|-----------|-------|------|
| Wake Word | Zipformer Gigaspeech 3.3M | `sherpa-onnx-kws-zipformer-gigaspeech-3.3M-2024-01-01/` |
| VAD | Silero VAD | `silero_vad.onnx` |
| ASR | NeMo Streaming Fast Conformer | `sherpa-onnx-nemo-streaming-fast-conformer-ctc-en-480ms/` |
| ASR | Qwen3 Offline ASR | `sherpa-onnx-qwen3-asr-0.6B-int8-2026-03-25/` |
| TTS | Supertonic | `sherpa-onnx-supertonic-3-tts-int8-2026-05-11/` |
| TTS | Pocket | `sherpa-onnx-pocket-tts-2026-01-26/` |
| TTS | ZipVoice | `sherpa-onnx-zipvoice-distill-int8-zh-en-emilia/` |

> **Note**: If models are missing, download them from the [sherpa-onnx releases page](https://github.com/k2-fsa/sherpa-onnx/releases).

### 4. Configure

```bash
cp config.example.yaml config.yaml
```

Edit `config.yaml` to match your preferences. Key sections:
- `audio`: Sample rate and buffer settings
- `kws`: Wake word sensitivity, cooldown, and GPU provider
- `vad`: Speech detection thresholds and GPU provider
- `asr`: Model type (`nemo`, `zipformer`, `qwen3`), decoding method, and GPU provider
- `tts`: Active voice model, speed, and GPU provider
- `llm`: Provider, model name, and system prompt
- `agentic`: Enable/disable agentic mode
- `server`: Companion web UI settings (port, token)
- `privacy`: Sensitive word detection for hybrid mode

### 5. Prepare LLM

Pull a recommended model via Ollama:

```bash
# Current default / recommended starting point
ollama pull qwen3.5:4b
```

### 6. Build & Run

```bash
go mod tidy
go build -o mai.exe ./cmd/mai

# Run in legacy mode (wake word)
./mai.exe

# Run with companion web UI
./mai.exe --companion

# Optional: use a custom config file
# ./mai.exe -config my-config.yaml
```

---

## Usage

### Wake Words
- **"Mai"** — Primary wake word
- **"Hey Mai"** — Alternative phrase

### Companion Mode
- Open `http://localhost:8080` in your browser
- Click the mic button to speak
- Type messages in the chat panel
- Watch Mai's character react to your words

### Example Interactions

```text
You: "Mai, what's the weather like?"
Mai: "I don't have internet access by default, but I can help you with offline tasks."

You: "Open Chrome"
Mai: "Alright."

You: "Tell me a joke"
Mai: "Why did the Go programmer go broke? Because he used up all his cache!"

You: "Play lo-fi beats on YouTube"
Mai: "Playing lo-fi beats on YouTube."  [emotion-adaptive TTS: warm, relaxed]

You: "I'm feeling stressed about the deadline"
Mai: "I understand. Let me help you prioritize. What's the most urgent task?"  [slower, calmer TTS]
```

### Companion Skills
Mai can route certain utterances to a **Companion Skill** before normal command/function/conversation routing.

- Skills are defined in: `data/skills.json`
- A skill matches when the user text **contains** one of the skill's `triggers` (case-insensitive substring).
- When matched, Mai executes the skill using the existing ReAct pipeline.

### Follow-Up Mode
After Mai responds, you have **15 seconds** to ask a follow-up without saying the wake word again.

### Keyboard Controls
- `Ctrl+C` — Graceful shutdown

---

## LLM Providers

Mai supports multiple LLM backends through a unified interface:

| Provider | Type | Setup |
|----------|------|-------|
| **Ollama** | Local (default) | `ollama serve` running locally |
| **llama.cpp** | Local | Point `url` to your local server |
| **OpenAI** | Cloud | Set `api_key` and `url` |
| **Gemini** | Cloud | Set `api_key` |
| **Claude** | Cloud | Set `api_key` |
| **OpenRouter** | Cloud | Set `api_key` (200+ models) |
| **NVIDIA NIM** | Cloud | Set `api_key` |

### Hybrid Mode

Enable intelligent routing between local and cloud models:

```yaml
llm:
  provider: "ollama"
  model: "qwen3.5:4b"
  local_model: "qwen3.5:4b"
  url: "http://localhost:11434/api/generate"
  hybrid_mode: true

  cloud:
    provider: "openrouter"
    model: "openai/gpt-oss:free"
    url: "https://openrouter.ai/api/v1"
    api_key: "${OPENROUTER_API_KEY}"

privacy:
  detection_enabled: true
  sensitive_words:
    - "password"
    - "secret"
    - "credit card"
```

---

## Tool Registry

Mai's agentic mode includes a universal tool registry with category-based discovery and semantic search. Built-in tools:

| Tool | Category | Description | Example |
|------|----------|-------------|---------|
| `shell_execute` | system | Run shell commands | `"List files in current directory"` |
| `open_application` | system | Launch apps by name | `"Open Chrome"` |
| `web_search` | web | Open browser search | `"Search for Go programming"` |
| `deep_search` | web | Snippet-only web search results | `"Research quantum computing"` |
| `web_research` | web | Search + fetch + condense into a cited Markdown dossier | `"Research who is Mai Sakurajima"` |
| `youtube_play` | media | Play YouTube videos | `"Play Perfect on YouTube"` |
| `get_system_time` | query | Get current time/date | `"What time is it?"` |
| `file_write` | file | Write to files | `"Save this note to todo.txt"` |
| `ui_automation` | automation | UI control (click, type) | `"Press Ctrl+F"` |
| `whatsapp_send` | communication | Prepare a WhatsApp draft (explicit user turn only; confirmation required) | `"Message Priya on WhatsApp saying I'll be late"` |

`whatsapp_send` is a guarded fallback, not an autonomous sender. The regex action parser handles common message requests first; if it misses a phrasing, the LLM may call the tool during an explicit ASR/chat turn. `Automation.PrepareMessage` rejects calls outside that turn, and the workflow always waits for confirmation before pressing Enter. See [WhatsApp Message Workflow](#whatsapp-message-workflow).

**`web_research`** is Mai's deep-research tool — free, no API keys. It runs a web search, then fetches and reads the top result pages via [retrieval-go](https://github.com/free-llms-foundation/retrieval-go) (DuckDuckGo + readability extraction), condenses the most query-relevant passages, and returns a Markdown dossier with sources numbered `[1]…[n]` and their URLs. It over-fetches (~2× the requested `num_sources`) so blocked pages (robots/403/rate-limit) don't shrink the result, and notes how many pages were unreadable. The dossier is capped to fit Mai's `num_ctx` context window — bump `num_ctx` (and the tool's cap) for richer research. Cite sources as `[n]` in text replies; in spoken replies, attribute naturally without bracket markers (see the system-prompt citation block).

---

## Memory System

Mai implements a hierarchical memory architecture with optimized loading:

| Layer | Storage | Purpose | Optimization |
|-------|---------|---------|--------------|
| **Working Memory** | In-memory ring buffer | Short-term conversational context | Lock-free O(1) operations |
| **Episodic Memory** | SQLite (`data/memory/episodic.db`) | Conversation and event history | Indexed queries |
| **Semantic Memory** | JSON/JSONL vector store | Long-term facts with cosine similarity | Lazy loading + approximate search |
| **Procedural Memory** | JSON (`data/memory/procedural.json`) | Skills and tool usage patterns | In-memory map |
| **RAG Pipeline** | Semantic + Episodic → LLM | Retrieve-augmented generation | Context filtering |
| **User Profile** | JSON (`data/user_profile.json`) | Preferences, habits, frequent apps, topics | Persisted |

### Semantic Memory Optimizations
- **Lazy loading**: Vectors loaded on first query, not at startup
- **JSONL append-only**: `AddFact()` appends one line (O(1)) instead of rewriting entire JSON (O(n))
- **Approximate search**: For >500 vectors, samples 300 + refines neighbors instead of brute-force over all
- **Non-blocking session restore**: Startup not blocked by memory loading

---

## Technology Stack

- **Language**: Go 1.25+ (concurrency-first architecture)
- **Frontend**: Three.js, @pixiv/three-vrm, PixiJS, Web Audio API
- **Inference**: ONNX Runtime (CPU/CUDA/CoreML/OpenCL for speech/VAD/ASR)
- **Automation**: RobotGo (Cross-platform UI control)
- **Audio**: Malgo (C-bindings for miniaudio)
- **LLM Backends**: Ollama (default), llama.cpp, OpenAI, Gemini, Claude, OpenRouter, NVIDIA
- **Memory**: SQLite (episodic), JSON/JSONL vectors (semantic), JSON files (procedural, user profile)
- **Models**: NeMo CTC, Silero VAD, Supertonic TTS, Qwen/Gemma LLMs
- **Rendering**: WebGPU → WebGL fallback, PixiJS 2D background
- **Testing**: testify (assert/require), goleak (goroutine leak detection)

---

## Configuration Reference

### Companion Server
```yaml
server:
  enabled: true
  port: 8080
  token: ""           # Optional auth token
```

### Audio Settings
```yaml
audio:
  sample_rate: 16000
  capture_buffer_ms: 100
  playback_device: ""
  barge_in_enabled: true
  barge_in_threshold: 0.008
  barge_in_warmup_ms: 400
  barge_in_sustain_ms: 150
  barge_in_echo_max: 0.7
  thinking_chime: true
  tts_play_local_always: true
```

### GPU Provider
```yaml
kws:
  provider: "cpu"  # "cpu" | "cuda" | "coreml" | "opencl"
  num_threads: 2

vad:
  provider: "cpu"
  num_threads: 2

asr:
  provider: "cpu"
  num_threads: 2

tts:
  provider: "cpu"
  num_threads: 2
```

### TTS
```yaml
tts:
  active_model: "pocket"
  voice_style: "calm"
  base_speed: 1.0
  num_threads: 6
  output_sample_rate: 44100
  output_gain: 1.11
  normalize_loudness: true
  target_loudness_dbfs: -18.0
  pitch_shift: false
  exciter_amount: 0.0
  supertonic:
    model_dir: "./sherpa-onnx-supertonic-3-tts-int8-2026-05-11"
    speed: 1.25
  pocket:
    model_dir: "./sherpa-onnx-pocket-tts-2026-01-26"
    streaming: true
    temperature: 0.6
    seed: 42
    batch_sentences: true
    batch_max_chars: 160
  zipvoice:
    model_dir: "./sherpa-onnx-zipvoice-distill-int8-zh-en-emilia"
    vocoder: "./vocos_24khz.onnx"
    num_steps: 4
    speed: 1.0
  voice_cloning:
    enabled: true
    reference_audio: "./mai-san-pcm.wav"
    reference_text: ""
    max_reference_audio_len: 30.0
```

### LLM
```yaml
llm:
  provider: "ollama"              # "ollama" | "openai" | "gemini" | "claude" | "openrouter" | "nvidia"
  model: "qwen3.5:4b"
  url: "http://localhost:11434/api/generate"
  auto_start: true
  local_model: "qwen3.5:4b"       # model used when hybrid mode routes to the local backend
  hybrid_mode: false
  think: true
  num_ctx: 131072
  chat_history_turns: 20
  # cloud:
  #   provider: "openrouter"
  #   model: "openai/gpt-oss:free"
  #   url: "https://openrouter.ai/api/v1"
  #   api_key: "${OPENROUTER_API_KEY}"
  sampling:
    temperature: 0.55
    top_p: 0.85
    max_tokens: 400
```

> Hybrid mode routes non-sensitive prompts to the configured cloud provider and sensitive prompts to the local provider. The local provider is always `ollama`.

### Privacy
```yaml
privacy:
  detection_enabled: true
  sensitive_words:
    - "password"
    - "secret"
    - "credit card"
  block_cloud_on_sensitivity: true
```

### MCP
```yaml
mcp:
  enabled: false
  servers: []
```

---

## Development

### Project Structure

```
cmd/mai/
├── main.go          # Entry point, pipeline orchestration, companion server
├── audio.go         # Audio capture (malgo), playback, streaming TTS
├── automation.go    # UI automation via RobotGo
├── actions.go       # Regex-based action parser
├── message_workflow.go # WhatsApp prepare/confirm workflow
├── tool_registry.go # LLM tool registration; WhatsApp guarded fallback
└── vision.go        # Vision processing via Ollama

transparent/
├── main.go          # Windows overlay host (WebView2 transparency, dragging, walking)
└── web/             # Overlay page, directional walk selection

internal/
├── agent/           # Orchestrator, user model, proactive engine, interrupt manager
├── cognition/       # Unified prompt engine, ReAct loop (natural language reasoning)
├── personality/     # Emotion detector, prosody analyzer, TTS adapter
├── llm/             # Multi-provider LLM clients and factory
├── memory/          # Working (ring buffer), episodic (SQLite), semantic (lazy JSONL), procedural
├── perception/      # Audio and vision bridges
├── tools/           # Tool registry with categories and adapters
├── server/          # WebSocket hub, HTTP server, static file serving
├── events/          # Snapshot-based pub/sub event bus
└── observability/   # Metrics, logging, health checks
pkg/
├── interfaces/      # Core Go interfaces
└── models/          # Configuration structs (with GPU provider fields)
internal/server/static/
├── js/
│   ├── character.js     # VRM 3D character renderer with alive-ness system
│   ├── motion3-loader.js # Motion3.json animation parser
│   ├── app.js           # Main app orchestration
│   ├── audio.js         # AudioPlayer with streaming clock
│   ├── chat.js          # Chat UI
│   ├── ws-client.js     # WebSocket client with auto-reconnect
│   ├── settings.js      # Settings panel
│   └── utils.js         # Viseme scheduler, energy gate, helpers
├── css/             # Character, chat, main, settings styles
├── assets/          # VRM model, motion files, character layers
└── index.html       # Companion web UI
```

---

## Roadmap

| Phase | Feature | Status | Notes |
|-------|---------|--------|-------|
| 1 | Project Foundation | ✅ Complete | Go module, config system, audio I/O |
| 2 | Wake Word Detection | ✅ Complete | Zipformer KWS with cooldown |
| 3 | VAD Integration | ✅ Complete | Silero VAD with circular buffer |
| 4 | Streaming ASR | ✅ Complete | NeMo CTC + Zipformer + Qwen3 |
| 5 | TTS Integration | ✅ Complete | Supertonic / Pocket / ZipVoice |
| 6 | Voice Pipeline | ✅ Complete | State machine, follow-up, interruptible |
| 7 | LLM Integration | ✅ Complete | Multi-provider: Ollama, OpenAI, Gemini, Claude, OpenRouter, NVIDIA |
| 8 | Automation | ✅ Complete | WhatsApp, Telegram, YouTube, App control |
| 9 | Memory System | ✅ Complete | Working + Episodic + Semantic + Procedural + RAG |
| 10 | Emotion Engine | ✅ Complete | Text + prosody detection, adaptive TTS |
| 11 | Dynamic Prompts | ✅ Complete | Unified prompt engine with JARVIS personality |
| 12 | ReAct Tool Loop | ✅ Complete | Structured tool invocation via ReAct |
| 13 | ReAct Reasoning | ✅ Complete | Natural-language reasoning with structured JSON steps |
| 14 | User Modeling | ✅ Complete | Preferences, habits, topics |
| 15 | Proactive Intel | ✅ Complete | Pattern learning, idle reminders |
| 16 | Companion UI | ✅ Complete | VRM character, streaming TTS, mic input, alive-ness |
| 17 | Motion3 System | ✅ Complete | VRoid parameter animation playback |
| 18 | Cognitive Optimization | ✅ Complete | Multi-stage routing, unified prompts, lazy memory |
| 19 | Performance Tuning | ✅ Complete | Zero-alloc event bus, ring buffer, approximate search |
| 20 | GPU Offloading | ✅ Complete | CUDA/CoreML/OpenCL for KWS, VAD, ASR, TTS |
| 21 | Native Integrations | 🔜 Planned | Discord/Telegram bots, plugin architecture |
| 22 | Observability | 🔜 Planned | OpenTelemetry traces + metrics |

---

## Troubleshooting

### Companion UI not loading
- Ensure `--companion` flag is passed
- Check `server.port` in config (default: 8080)
- Verify `node_modules` exists (`npm install`)

### VRM character not rendering
- Check browser console for import errors
- Ensure `three` and `@pixiv/three-vrm` are installed locally
- Try refreshing with cache clear (Ctrl+Shift+R)

### Mic not working
- Grant microphone permission in browser
- Check WebSocket connection in DevTools Network tab
- Ensure `audio.input` messages are being sent

### "Failed to create keyword spotter"
- Verify model paths in `config.yaml` match actual directories

### No audio output
- Check `audio.playback_device` in config
- Verify Windows audio output is not muted

### Ollama connection refused
- Ensure Ollama is running: `ollama serve`
- Check `llm.url` matches Ollama's actual port

### GPU not activating
- Verify `provider: "cuda"` in config.yaml (not hardcoded "cpu")
- Ensure NVIDIA drivers and CUDA toolkit are installed
- Check sherpa-onnx was built with CUDA support

---

## Contributing

We welcome contributions! Please see [`CONTRIBUTING.md`](CONTRIBUTING.md) for guidelines.

## License

This project is licensed under the MIT License — see [`LICENSE.md`](LICENSE.md) for details.

---

## Acknowledgments

- [sherpa-onnx](https://github.com/k2-fsa/sherpa-onnx) — Next-gen speech processing toolkit
- [k2-fsa/sherpa-onnx-go](https://github.com/k2-fsa/sherpa-onnx-go) — Go bindings for sherpa-onnx
- [gen2brain/malgo](https://github.com/gen2brain/malgo) — Go bindings for miniaudio
- [Ollama](https://ollama.com) — Local LLM serving
- [Supertone](https://supertone.ai) — Supertonic TTS model
- [Three.js](https://threejs.org) — 3D rendering
- [@pixiv/three-vrm](https://github.com/pixiv/three-vrm) — VRM model loading and animation
- [PixiJS](https://pixijs.com) — 2D rendering for background
- [AIRI](https://airi.moeru.ai/) — Alive-ness system inspiration (CPT saccades, spring physics, lip sync)
- [testify](https://github.com/stretchr/testify) — Testing assertions and requirements
- [goleak](https://go.uber.org/goleak) — Goroutine leak detection
