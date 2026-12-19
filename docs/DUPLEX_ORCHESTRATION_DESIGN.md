# Duplex Orchestration Design — Mai

> **Status:** design only. No code in this document is implemented yet.
> **Goal:** behavioral full-duplex over Mai's existing cascaded pipeline
> (KWS → VAD → ASR → LLM → TTS), by adding one orchestration layer that owns
> turn-taking state. Builds on — and supersedes the implementation sections of —
> `FULL_DUPLEX_GUIDE.md` (Phases 1–5 there are folded into this design;
> Phase 6 native duplex remains out of scope).

## 1. Problem statement

Mai's pipeline already runs both audio directions concurrently: the mic stays
open during TTS playback, AEC filters her own voice out of the mic, and a
barge-in gate stops playback and cancels the in-flight LLM turn. What is
missing is a **single owner of turn state**. Today that state is scattered
across `cmd/mai/main.go` (capture loop, buffers, flags), `internal/agent/loop.go`
(turn lifecycle, history), and the player — which makes the remaining duplex
behaviors (semantic turn gating, backchannels, exact truncation) hard to add
without touching the capture fast path.

This design introduces a `Duplex` coordinator that:

1. Owns the conversation state machine (who is "speaking" from the system's
   point of view, and which transitions are legal).
2. Receives *observations* (AEC-filtered speech bursts, VAD segment boundaries,
   ASR partials/finals, TTS sentence starts) and emits *commands* (barge-in,
   backchannel-nod, hold-turn, finalize-turn, truncate-history).
3. Keeps the audio fast path free of policy: capture only copies samples and
   forwards observations.

## 2. What already exists (verified against branch `v1`)

| Piece | Location | State |
|---|---|---|
| Mic open during playback | `cmd/mai/main.go` capture loop | ✅ |
| NLMS AEC + echo-coherence guard | `cmd/mai/aec.go` | ✅ |
| Barge-in detection (warmup, sustain, adaptive threshold, candidate buffering) | `cmd/mai/main.go`, `cmd/mai/bargein.go` | ✅ |
| Cancel in-flight LLM turn | `Orchestrator.InterruptCurrent()` (`internal/agent/loop.go:1558`) | ✅ |
| Truncated-turn history recording | `recordTruncatedTurn` (`loop.go:839`), wired at `loop.go:1063` | ✅ |
| Streaming TTS per sentence | `publishTTS` (`loop.go:1655`) | ✅ |
| Pocket Mimi decoder streaming | `internal/tts/pocket/engine.go` `runDecoder` | ✅ |
| Semantic turn gating | — | ❌ Phase 3 of guide |
| Backchannel branch | — | ❌ Phase 4 of guide |

## 3. Architecture

```
                        ┌──────────────────────────────────────────────┐
  mic ──► AEC ──► RMS ──│  OBSERVATIONS                                │
  (16kHz)   gate        │   • SpeechBurst{residual, coherent}          │
                        │   • VadSegmentStart / VadSegmentEnd          │
  VAD ◄── aec output    │   • AsrPartial{text} / AsrFinal{text}        │
                        │   • TtsSentenceStarted{text}                 │
                        └──────────────────┬───────────────────────────┘
                                           ▼
                        ┌──────────────────────────────────────────────┐
                        │  DUPLEX COORDINATOR (new, policy only)       │
                        │  • TurnState machine (below)                 │
                        │  • Semantic gate timer                       │
                        │  • Backchannel classifier (duration-based)   │
                        │  • Spoken-prefix tracker                     │
                        └──────────────────┬───────────────────────────┘
                                           ▼ COMMANDS
              ┌────────────────┬──────────────────┬─────────────────────┐
              ▼                ▼                  ▼                     ▼
        InterruptCurrent   player stop     recordTruncatedTurn   backchannel
        (LLM stream abort) (stopPlayback)  (history = heard only)  event (nod)
```

**Placement options:**

- **Option A (recommended):** `internal/duplex/` — pure policy package, no
  I/O, driven by observations, unit-testable without audio hardware. `main.go`
  becomes a thin adapter: capture loop sends observations, acts on commands.
- **Option B:** inside `internal/agent/` next to the orchestrator. Fewer
  packages, but couples turn policy to LLM/tool machinery and makes the
  audio-side logic harder to test in isolation.

## 4. State machine

States (system POV):

| State | Meaning | Entered from |
|---|---|---|
| `Idle` | Nothing playing, no active user segment | startup, after turn completes |
| `Listening` | User segment open (VAD active), accumulating | `VadSegmentStart` in `Idle` |
| `UserTurnPending` | VAD ended; semantic gate timer running | `VadSegmentEnd` in `Listening` |
| `Thinking` | Turn finalized, LLM generating | gate expiry / confident end |
| `Speaking` | TTS playing at least one sentence | first playable chunk |
| `BarageCandidate` | Residual burst over playback, unconfirmed | burst ≥ threshold while `Speaking` |
| `Backchannel` | Burst classified as acknowledgment (nod, keep talking) | candidate held < `backchannel_max_ms` |
| `Interrupted` | Real barge-in confirmed | sustained confirmed speech, or lexical veto |

Key transitions:

- `Listening --VadSegmentEnd--> UserTurnPending` (start gate timer)
- `UserTurnPending --speech resumes--> Listening` (same turn continues)
- `UserTurnPending --timer expiry + no continuation marker--> Thinking`
- `UserTurnPending --timer expiry + continuation marker--> Listening`
  (extended gate, ×2, then re-evaluate)
- `Speaking --residual burst--> BarageCandidate`
- `BarageCandidate --burst ends < backchannel_max_ms--> Backchannel`
  (publish nod event, drop burst audio, return to `Speaking`)
- `BarageCandidate --burst ends ≥ backchannel_max_ms (unconfirmed)--> Speaking`
  (dropped: duration alone never interrupts — a laptop fan burst can outlast
  the window without carrying speech)
- `BarageCandidate --sustained speech confirmed--> Interrupted`
  (legacy gates: loud + not echo + two-detector speech agreement
  (`bargeConfirmed`: enhancer AND a Silero segment earned during this
  candidate) held for `barge_in_sustain_ms`; stop player,
  `InterruptCurrent()`, record truncated turn)
- `BarageCandidate --legacy gates reject burst (echo / noise)--> Speaking`
  (`CandidateCanceled`, silent — no nod, no interrupt)
- `Speaking --playback drained--> Idle`
- `Interrupted --user segment ends + gate expiry--> Thinking` (next turn)

Lexical veto (from ASR partials, Phase-3 helper): partials containing
`stop|wait|cancel|hold on` promote `BarageCandidate → Interrupted` immediately,
regardless of duration. Partials ending in continuation markers
(`and|but|so|uh|um|…`) extend the semantic gate.

## 5. Interfaces (sketch — not implemented)

```go
// internal/duplex — observations in, commands out. No I/O, no goroutines
// beyond a timer the coordinator owns and cancels deterministically.

type Observation struct {
    Kind     Kind            // SpeechBurst | VadStart | VadEnd | AsrPartial | AsrFinal | TtsSentenceStarted | TtsDrained
    Text     string          // for Asr*/TtsSentenceStarted
    Coherent float64         // echo-coherence for SpeechBurst (reuse aec.go metric)
    At       time.Time
}

type Command struct {
    Kind Kind            // InterruptTurn | StopPlayback | RecordTruncated | BackchannelNod | FinalizeTurn | HoldTurn
    Heard string         // spoken prefix, for RecordTruncated
}

type Coordinator struct { /* state, timers, spoken-prefix buffer */ }

func (c *Coordinator) Observe(o Observation) []Command
func (c *Coordinator) Close() // cancels timers; must be called on shutdown (leak-safe by construction)
```

Rules:

- `Observe` is called from the capture goroutine's *consumer* side, never from
  the audio callback itself.
- All timers are owned and cancelled by `Close()`; every timer callback only
  enqueues an observation — no direct calls into `main.go` state.
- The spoken-prefix tracker appends on `TtsSentenceStarted` (over-truncate on
  uncertainty, per guide Phase 2) and emits it on `InterruptTurn`.

## 6. Config additions (proposed, under `audio:`)

| Key | Default | Purpose |
|---|---|---|
| `semantic_gate_ms` | `300` (0 = off → current behavior) | Hold after VAD end before finalizing |
| `semantic_gate_extend_ms` | `600` | Extra hold when transcript ends with continuation marker |
| `backchannel_enabled` | `true` | Master switch for the backchannel branch |
| `backchannel_max_ms` | `450` | Bursts shorter than this are nods, not interruptions |
| `backchannel_cooldown_ms` | `2000` | Min interval between nods; never twice in a row |
| `interrupt_truncate` | `true` | Record only the spoken prefix on barge-in |

Existing `barge_in_*` keys stay unchanged; the coordinator consumes them via
the adapter, it does not redefine them.

## 7. Pocket codec reuse — scoped honestly

- **Output side (already leveraged):** TTS audio flows LLM text → Pocket
  flow-LM latents → `decoder.onnx` (Mimi decoder, latent-domain) → 24 kHz
  frames. The coordinator does not touch this; `publishTTS` already tags
  chunks and the player already drops stale `turnSeq`s.
- **Input side (optional, deferred):** `encoder.onnx` (continuous latents,
  voice-conditioning) is *not* a token encoder and there is no discrete-code
  interface in the bundle. Using it for turn classification is possible but
  Silero VAD features are the better input for gating; encoder reuse is
  explicitly **out of scope** for v1 of this design. Revisit only if a
  learned gate is ever wanted.

## 8. Migration plan (phased, each step independently shippable)

1. **Extract** the coordinator with behavior identical to today: barge-in
   via duration threshold, immediate finalize on VAD end, existing truncation.
   Adapter wires `main.go` observations/commands. No behavior change —
   covered by existing tests.
2. **Semantic gate:** add `UserTurnPending` hold + continuation heuristics.
   Config-gated (`semantic_gate_ms: 0` = today's behavior).
3. **Backchannel:** add the nod branch + UI event. Config-gated.
4. **(Optional, later)** learned gate or Pocket-encoder features, behind the
   same observation interface.

Step 1 is a refactor with a strict equivalence requirement: same commands,
same timing, existing `audio_test.go` / barge-in tests must pass unchanged.

## 9. Testing

| Test | Asserts |
|---|---|
| `TestCoordinator_BargeInCompletes` | Sustained burst in `Speaking` → `InterruptTurn` + `StopPlayback` + `RecordTruncated(heard-prefix)` |
| `TestCoordinator_BackchannelNod` | 300 ms burst → `BackchannelNod` only; no stop, no ASR feed |
| `TestCoordinator_SemanticGateHolds` | VAD end + "…um" tail → `HoldTurn`; resumed speech stays one turn |
| `TestCoordinator_SemanticGateFinalizes` | VAD end, no continuation → `FinalizeTurn` after gate |
| `TestCoordinator_LexicalVeto` | Partial "wait—" during candidate → immediate `InterruptTurn` |
| `TestCoordinator_TruncationIsSpokenPrefix` | History records only sentences started before interrupt |
| `TestCoordinator_CloseCancelsTimers` | No goroutine/timer survives `Close()` (goleak-clean) |

Live validation (speaker + mic), per phase: interrupt mid-sentence, no ghost
continuation, trailing-"um" handling, backchannel nod, music false-positive
soak. Commands:

```powershell
go test ./internal/duplex/ ./cmd/mai/ ./internal/agent/ -run 'Duplex|Barge|Backchannel|Semantic|Truncat' -v
```

## 10. Non-goals

- Native duplex speech model (Moshi/LFM3 class) — Phase 6 of the guide;
  blocked on a sub-2B open model with a Go/ONNX path.
- Token-domain codec work (Kyutai Mimi safetensors / Liquid-Codec) — no
  consumer exists in the cascaded stack.
- Changes to ASR (Kitten), LLM (Qwen3.5), or TTS (Pocket) internals.

## 11. Risks & open questions

- **Capture-path latency:** coordinator calls must stay allocation-light;
  `Observe` is on the audio consumer path. Mitigation: value structs, no
  mutex held across commands, timers only in `UserTurnPending`.
- **Browser parity:** companion playback must emit the same
  `TtsSentenceStarted`/drain observations (guide Phase 5). Open: does the
  browser path report sentence starts today, or only chunk boundaries?
- **Gate tuning:** `semantic_gate_ms` interacts with LLM first-token latency;
  defaults are starting points for live tuning, not guarantees.
- **Backchannel false-negatives:** a short urgent "stop!" can be nodded at
  under duration-only rules; lexical veto mitigates after ASR partial lands.
  Accepted trade-off, documented in config comments when implemented.
