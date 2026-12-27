package main

import (
	"sync/atomic"
	"time"

	"github.com/user/mai/internal/duplex"
	"github.com/user/mai/pkg/models"
)

// duplexAdapter owns the turn-taking coordinator and the loop state it
// drives. All fields are touched only from the audio-pipeline goroutine
// (handleAudioFrame, runListening, finalizeTurn) — same single-owner rule
// as the capture loop itself — except the playback-edge timestamps, which
// are atomics read/written by both the pipeline and player goroutines.
//
// Why an adapter at all, instead of coordinator calls inline in main.go:
// the legacy loop already computes every gate (loud/warm/notEcho/voiced,
// VAD segments, endpoint backstop) and executes the consequences
// (stopPlayback, InterruptCurrent, beginBargeInTurn). The coordinator is
// policy over those facts. This file is the one place that translates
// legacy facts into observations and commands back into legacy actions, so
// main.go's loop gains policy without gaining a second state machine.
type duplexAdapter struct {
	coord *duplex.Coordinator

	// tickAt is the clock for gate expiry, fed by the pipeline goroutine.
	// The coordinator timestamps expiry, so a held turn finalizes only when
	// the adapter feeds it a later observation; frames arrive every ~25ms
	// while capturing, far finer than any gate duration.
	tickAt func() time.Time
}

// newDuplexAdapter builds the coordinator from config. Barge sustain comes
// from the existing barge_in_sustain_ms (256ms legacy default was 150ms;
// the config value is authoritative when set).
func newDuplexAdapter(cfg models.Config) *duplexAdapter {
	sustain := cfg.Audio.BargeInSustainMs
	if sustain <= 0 {
		sustain = duplex.DefaultBargeSustainMs
	}
	coord := duplex.NewCoordinator(duplex.Config{
		BargeSustainMs:        sustain,
		SemanticGateMs:        cfg.Audio.SemanticGateMs,
		SemanticGateExtendMs:  cfg.Audio.SemanticGateExtendMs,
		BackchannelEnabled:    cfg.Audio.BackchannelEnabled,
		BackchannelMaxMs:      cfg.Audio.BackchannelMaxMs,
		BackchannelCooldownMs: cfg.Audio.BackchannelCooldownMs,
		InterruptTruncate:     cfg.Audio.InterruptTruncate,
	})
	return &duplexAdapter{coord: coord, tickAt: time.Now}
}

// observe feeds one observation and replays anything gated on the frame
// clock. Returns the commands to execute, in order.
func (a *duplexAdapter) observe(o duplex.Observation) []duplex.Command {
	if a == nil || a.coord == nil {
		return nil
	}
	cmds := a.coord.Observe(o)
	// Replay the frame clock so a held semantic gate expires on schedule
	// even when no speech/ASR event arrives. Empty partials are the tick
	// kind: they never overwrite the transcript the gate judges.
	//
	// Deliberately only in UserTurnPending. A barge candidate is timed by
	// the legacy gate (loud/notEcho/voiced + two-detector confirmation);
	// ticking it here used to hand the coordinator an AsrPartial that its
	// sustain check turned into InterruptTurn — cutting Mai off on a noise
	// burst that the legacy gates had already rejected.
	if a.tickAt != nil && a.coord.State() == duplex.UserTurnPending {
		cmds = append(cmds, a.coord.Observe(duplex.Observation{Kind: duplex.AsrPartial, At: a.tickAt()})...)
	}
	return cmds
}

// ---- playback-edge observation staging ----

// lockedSentenceStart records a TTS sentence start for the adapter. The
// legacy player announces sentences via publishTranscript from its own
// goroutine; the coordinator is pipeline-owned, so the start is staged in
// an atomic slot and delivered on the next pipeline frame.
func (a *duplexAdapter) stageSentenceStart(text string, atNano int64) {
	if a == nil {
		return
	}
	sentenceStartText.Store(text)
	sentenceStartNano.Store(atNano)
	sentenceStartPending.Store(true)
}

// takeSentenceStart returns a staged sentence start, if any, clearing it.
func (a *duplexAdapter) takeSentenceStart() (string, int64, bool) {
	if a == nil || !sentenceStartPending.Load() {
		return "", 0, false
	}
	text, _ := sentenceStartText.Load().(string)
	at := sentenceStartNano.Load()
	sentenceStartPending.Store(false)
	return text, at, true
}

// stageDrain records playback drained for the adapter (see above).
func (a *duplexAdapter) stageDrain(atNano int64) {
	if a == nil {
		return
	}
	drainNano.Store(atNano)
	drainPending.Store(true)
}

func (a *duplexAdapter) takeDrain() (int64, bool) {
	if a == nil || !drainPending.Load() {
		return 0, false
	}
	at := drainNano.Load()
	drainPending.Store(false)
	return at, true
}

// Process-local staged edges. Exactly one sentence/drain can be staged at
// a time; the pipeline consumes them within a frame, and a second stage
// before consumption overwrites — acceptable because sentence texts only
// feed the over-truncate prefix tracker (over-truncation is the safe side).
var (
	sentenceStartText    atomic.Value // string
	sentenceStartNano    atomic.Int64
	sentenceStartPending atomic.Bool
	drainNano            atomic.Int64
	drainPending         atomic.Bool
)
