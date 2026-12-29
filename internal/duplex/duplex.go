// Package duplex owns turn-taking policy for Mai's cascaded pipeline:
// observations in, commands out, no I/O. The audio side (capture, AEC echo
// gating, VAD, ASR/TTS wiring) stays in the adapter; this package only
// decides which turn-state transition an observation causes, so the policy
// is unit-testable without audio hardware.
//
// There are deliberately no timers or goroutines here. Gate and candidate
// durations are evaluated from Observation timestamps when the next
// observation arrives, which makes Observe a deterministic function of
// (state, observation, config) and leak-free by construction. The trade-off
// is that expiry only surfaces on the next observation, so the adapter must
// keep feeding observations (audio frames, partials, polls) while a gate or
// candidate is open.
package duplex

import (
	"strings"
	"time"
)

// Kind identifies an Observation or a Command. The design sketch uses a
// single Kind type for both directions; ObservationKind and CommandKind are
// aliases so call sites can say which direction they mean without a second
// enum to translate between.
type Kind int

// ObservationKind is the Kind of an incoming Observation.
type ObservationKind = Kind

// CommandKind is the Kind of an outgoing Command.
type CommandKind = Kind

const (
	// Observation kinds.
	SpeechBurst        Kind = iota // residual speech over playback (or any speech onset)
	VadStart                       // VAD segment start
	VadEnd                         // VAD segment end
	AsrPartial                     // streaming ASR hypothesis
	AsrFinal                       // finalized ASR text for a segment
	TtsSentenceStarted             // a TTS sentence became playable
	TtsDrained                     // playback finished
	CandidateCanceled              // legacy gates killed a barge candidate (echo/noise)

	// Command kinds.
	InterruptTurn   // abort the in-flight LLM turn
	StopPlayback    // stop TTS playback now
	RecordTruncated // record only the spoken prefix (Command.Heard)
	BackchannelNod  // acknowledge a backchannel burst; keep playing
	FinalizeTurn    // user turn is complete; hand it to the LLM
	HoldTurn        // user turn is held open by the semantic gate
)

// String returns the constant name, for logs and test failures.
func (k Kind) String() string {
	switch k {
	case SpeechBurst:
		return "SpeechBurst"
	case VadStart:
		return "VadStart"
	case VadEnd:
		return "VadEnd"
	case AsrPartial:
		return "AsrPartial"
	case AsrFinal:
		return "AsrFinal"
	case TtsSentenceStarted:
		return "TtsSentenceStarted"
	case TtsDrained:
		return "TtsDrained"
	case CandidateCanceled:
		return "CandidateCanceled"
	case InterruptTurn:
		return "InterruptTurn"
	case StopPlayback:
		return "StopPlayback"
	case RecordTruncated:
		return "RecordTruncated"
	case BackchannelNod:
		return "BackchannelNod"
	case FinalizeTurn:
		return "FinalizeTurn"
	case HoldTurn:
		return "HoldTurn"
	default:
		return "Unknown"
	}
}

// TurnState is the coordinator's view of who owns the floor.
type TurnState int

const (
	Idle TurnState = iota
	Listening
	UserTurnPending // VAD ended; semantic gate timer running
	Thinking        // turn finalized, LLM generating
	Speaking        // TTS playing
	BargeCandidate  // burst over playback, unconfirmed
	Backchannel     // burst classified as acknowledgement; playback continues
	Interrupted     // barge-in confirmed; stopped until the interrupting segment ends
)

// String returns the constant name, for logs and test failures.
func (s TurnState) String() string {
	switch s {
	case Idle:
		return "Idle"
	case Listening:
		return "Listening"
	case UserTurnPending:
		return "UserTurnPending"
	case Thinking:
		return "Thinking"
	case Speaking:
		return "Speaking"
	case BargeCandidate:
		return "BargeCandidate"
	case Backchannel:
		return "Backchannel"
	case Interrupted:
		return "Interrupted"
	default:
		return "Unknown"
	}
}

// Observation is one input event for the coordinator. At is the event time
// on the adapter's clock; all durations are derived from it.
type Observation struct {
	Kind Kind
	Text string // AsrPartial/AsrFinal transcript, or TtsSentenceStarted sentence text

	// Coherent is the echo-coherence of a SpeechBurst (see cmd/mai/aec.go).
	// The adapter owns echo gating and only forwards bursts that passed it;
	// the coordinator carries the value for logging/future policy and does
	// not re-judge it, because it has no config for a coherence threshold.
	Coherent float64

	At time.Time
}

// Command is one output decision. The adapter executes commands in order.
type Command struct {
	Kind Kind

	// Heard is the spoken prefix for RecordTruncated: the sentences TTS had
	// started before the interrupt.
	Heard string
}

// Design §6 defaults, for the config layer to supply. The coordinator treats
// a zero SemanticGateMs literally (gate off), so a zero Config is not the
// same as these defaults.
const (
	DefaultSemanticGateMs        = 300
	DefaultSemanticGateExtendMs  = 600
	DefaultBargeSustainMs        = 150
	DefaultBackchannelMaxMs      = 450
	DefaultBackchannelCooldownMs = 2000
)

// Config is the coordinator's policy knobs. Durations are milliseconds,
// matching the audio config keys they will be wired from.
type Config struct {
	// SemanticGateMs holds a finished user turn this long after VAD end
	// before FinalizeTurn, so a mid-thought pause does not split the turn.
	// 0 disables the gate: VAD end finalizes immediately, as before.
	SemanticGateMs int

	// SemanticGateExtendMs is the extra hold granted once when the pending
	// transcript ends with a continuation marker. <= 0 falls back to
	// SemanticGateMs, i.e. the total hold doubles (guide Phase 3).
	SemanticGateExtendMs int

	// BackchannelEnabled is the master switch for the nod branch. When
	// false, short candidate bursts are dropped silently instead of nodding.
	BackchannelEnabled bool

	// BargeSustainMs is how long residual speech must hold before it counts
	// as a real interruption. It is deliberately separate from
	// BackchannelMaxMs: sustain bounds interrupt latency (a user saying a
	// full sentence never waits for the backchannel classifier), while
	// BackchannelMaxMs only classifies bursts that already ended. <= 0
	// falls back to DefaultBargeSustainMs.
	BargeSustainMs int

	// BackchannelMaxMs splits candidate bursts that ended by duration: held
	// shorter than this is a backchannel (a nod), at/above is dropped as an
	// unconfirmed noise burst — never an interruption. Interruptions are
	// confirmed by sustained speech (BargeSustainMs) or a lexical stop word;
	// duration alone must not cut Mai off, because a laptop fan burst can
	// outlast this window without carrying speech. <= 0 falls back to
	// DefaultBackchannelMaxMs.
	BackchannelMaxMs int

	// BackchannelCooldownMs is the minimum interval between nods.
	// <= 0 disables the time cooldown (the never-twice-in-a-row rule below
	// still applies).
	BackchannelCooldownMs int

	// InterruptTruncate records only the spoken prefix on barge-in. When
	// false, no RecordTruncated is emitted and the adapter records the
	// assistant turn itself.
	InterruptTruncate bool
}

// Coordinator is the turn-taking state machine. It is not safe for
// concurrent use; the adapter's consumer goroutine owns it, as §5 requires
// (never call Observe from the audio callback).
type Coordinator struct {
	cfg    Config
	state  TurnState
	closed bool

	// lastTranscript is the latest user ASR text seen while a user segment
	// is open. The gate's continuation check reads it at expiry because ASR
	// finals routinely lag the VAD-end observation that opens the gate.
	// Partials are prefixes of one utterance, so they replace rather than
	// append — appending per frame would grow this without bound during a
	// long listening stretch and judge the gate on a stale tail.
	lastTranscript string

	gateDeadline time.Time
	gateExtended bool // extension already spent on this pending episode

	candidateStart time.Time

	// spoken holds the sentences TTS started on the current assistant turn.
	// Appending at sentence start (rather than at actual playback) is the
	// over-truncate-on-uncertainty rule from §5: after an interrupt we may
	// record a sentence the user barely heard, but never claim they heard
	// words that were never started.
	spoken []string

	lastNodAt        time.Time
	nodSinceSentence bool // a nod was emitted with no new sentence since
}

// NewCoordinator returns a coordinator in Idle with the given policy.
func NewCoordinator(cfg Config) *Coordinator {
	return &Coordinator{cfg: cfg, state: Idle}
}

// State reports the current turn state, for the adapter and tests.
func (c *Coordinator) State() TurnState { return c.state }

// Close releases all coordinator state. There are no timers or goroutines
// to cancel in v1 — expiry is timestamp-driven — so Close only makes the
// coordinator inert; it exists so callers can defer it unconditionally and
// a future timer-based revision keeps the same lifecycle. Idempotent.
func (c *Coordinator) Close() {
	c.closed = true
	c.state = Idle
	c.clearGate()
	c.candidateStart = time.Time{}
	c.spoken = nil
}

// Observe folds one observation into the state machine and returns the
// commands it causes (nil when none). It is a pure function of the current
// state, the observation, and the config.
func (c *Coordinator) Observe(o Observation) []Command {
	if c.closed {
		return nil
	}

	// Refresh the transcript before gate expiry runs, so an ASR final that
	// lands at/after the deadline gets to decide continuation with its own
	// text. Partials are prefixes of the same utterance: replacing keeps
	// storage bounded by one utterance and the tail current. Resume keeps
	// the prior text for the same reason (see onSpeech). Empty partials
	// never touch it: expiry still needs a trigger observation, and an
	// empty one must not erase the turn being gated.
	if (o.Kind == AsrPartial || o.Kind == AsrFinal) && strings.TrimSpace(o.Text) != "" {
		switch c.state {
		case Listening, UserTurnPending, BargeCandidate, Interrupted:
			c.lastTranscript = o.Text
		}
	}

	cmds := c.expireGate(o)

	switch o.Kind {
	case VadStart, SpeechBurst:
		cmds = append(cmds, c.onSpeech(o)...)
	case VadEnd:
		cmds = append(cmds, c.onVadEnd(o)...)
	case AsrPartial:
		if c.state == BargeCandidate && hasInterruptWord(o.Text) {
			// A stop-word partial promotes the candidate immediately,
			// however short the burst: duration would nod at a shouted
			// "stop!", and the partial is the only signal that fast.
			// Duration alone is NOT checked here: partials (and empty
			// clock ticks) must never bypass the adapter's speech
			// confirmation and turn a noise burst into an interrupt.
			cmds = append(cmds, c.interruptTurn()...)
		}
	case AsrFinal:
		if c.state == BargeCandidate {
			if hasInterruptWord(o.Text) {
				cmds = append(cmds, c.interruptTurn()...)
			} else {
				cmds = append(cmds, c.classifyCandidateEnd(o.At)...)
			}
		}
	case TtsSentenceStarted:
		if text := strings.TrimSpace(o.Text); text != "" {
			c.spoken = append(c.spoken, text)
		}
		// A new sentence is Mai making progress, which is what makes a
		// later nod not "twice in a row". The time cooldown still applies
		// on top of this.
		c.nodSinceSentence = false
		switch c.state {
		case Thinking, Idle, Backchannel, Interrupted:
			c.state = Speaking
		}
	case CandidateCanceled:
		// The legacy gates killed a barge candidate (echo correlation or
		// stationary noise): it never became speech, so quietly return to
		// Speaking with no nod and no interrupt. Without this the
		// coordinator stayed in BargeCandidate after a dead candidate.
		switch c.state {
		case BargeCandidate, Backchannel:
			c.candidateStart = time.Time{}
			c.state = Speaking
		}
	case TtsDrained:
		// A held user turn survives playback drain: it is waiting on ITS
		// gate, not on playback. Clearing it here would strand the adapter's
		// pending finalize with no expiry path (the frame-top tick only
		// runs while gated, and the gate would be gone).
		switch c.state {
		case Speaking, Backchannel, BargeCandidate, Interrupted:
			c.state = Idle
			c.spoken = nil
			c.candidateStart = time.Time{}
			c.lastTranscript = ""
			c.nodSinceSentence = false
			c.clearGate()
		case UserTurnPending:
			c.candidateStart = time.Time{}
		}
	}

	return cmds
}

// onSpeech handles VadStart and SpeechBurst, which are both "user speech
// onset" from the coordinator's point of view: outside playback they open
// or resume a listening segment, over playback they open (or sustain) a
// barge candidate. The adapter may send either, both, or repeated bursts
// per frame; the transitions below are safe under all three.
func (c *Coordinator) onSpeech(o Observation) []Command {
	switch c.state {
	case Idle:
		c.lastTranscript = "" // a fresh segment must not inherit the last turn's tail
		c.state = Listening
	case Thinking, Interrupted:
		c.lastTranscript = ""
		c.state = Listening
	case UserTurnPending:
		// Speech resumed inside the gate (including an extended one):
		// same turn continues, the gate is discarded. The transcript is
		// kept and extended by what follows — clearing it here would make
		// the next pending episode judge continuation from the resumed
		// fragment alone, missing a trailing marker at the true end.
		c.clearGate()
		c.state = Listening
	case Speaking, Backchannel:
		c.state = BargeCandidate
		c.candidateStart = o.At
	case BargeCandidate:
		if c.heldFor(o.At) >= c.bargeSustain() {
			// No burst-end observation may ever come (the adapter may
			// only stream bursts), so the sustain check also lives here:
			// a burst still arriving at/after the threshold is real.
			// Sustain, not the backchannel classifier, bounds this
			// latency — a full sentence being spoken over playback must
			// stop her at 150ms, not wait out a 450ms classification.
			return c.interruptTurn()
		}
	case Listening:
	}
	return nil
}

func (c *Coordinator) onVadEnd(o Observation) []Command {
	switch c.state {
	case Idle, Listening, Interrupted:
		// Idle is included for the offline ASR path: its worker may decode
		// while coordinator speech observations are suppressed, so the
		// VadEnd carrying final text can arrive before any VadStart.
		// Interrupted included because the interrupting segment ending is
		// what opens the gate for the next turn (§4).
		return c.enterPending(o.At)
	case BargeCandidate:
		return c.classifyCandidateEnd(o.At)
	case Backchannel:
		c.state = Speaking // the nodding burst ended; playback continues
	}
	return nil
}

// classifyCandidateEnd resolves a burst that ended: short ones are
// backchannels (when enabled and permitted), longer ended bursts are dropped.
// An interruption is never decided here: only sustained speech (onSpeech at
// BargeSustainMs) or a lexical stop word may cut Mai off. Duration alone
// would let a fan burst that outlasted BackchannelMaxMs stop a reply even
// though the speech confirmation never happened.
func (c *Coordinator) classifyCandidateEnd(at time.Time) []Command {
	held := c.heldFor(at)
	c.candidateStart = time.Time{}
	if held < c.backchannelMax() && c.cfg.BackchannelEnabled && c.nodEligible(at) {
		// Stay observable as Backchannel (a Speaking sub-state) until the
		// next sentence, burst, or drain moves the machine on; returning
		// straight to Speaking would make the state unreachable.
		c.state = Backchannel
		c.lastNodAt = at
		c.nodSinceSentence = true
		return []Command{{Kind: BackchannelNod}}
	}
	// Disabled, cooling down, already nodded this sentence, or simply too
	// long to be an acknowledgment: the burst is dropped, never fed onward,
	// and playback continues.
	c.state = Speaking
	return nil
}

func (c *Coordinator) nodEligible(at time.Time) bool {
	if c.nodSinceSentence {
		return false
	}
	if cd := c.cooldown(); cd > 0 && !at.IsZero() && !c.lastNodAt.IsZero() && at.Sub(c.lastNodAt) < cd {
		return false
	}
	return true
}

// interruptTurn stops playback, aborts the LLM turn, and (when configured)
// records only the spoken prefix. It is the one place the prefix is emitted,
// and it is cleared here so a later turn can never re-record it.
func (c *Coordinator) interruptTurn() []Command {
	heard := strings.Join(c.spoken, " ")
	c.spoken = nil
	c.candidateStart = time.Time{}
	c.clearGate()
	c.nodSinceSentence = false
	c.state = Interrupted

	cmds := []Command{{Kind: InterruptTurn}, {Kind: StopPlayback}}
	if c.cfg.InterruptTruncate {
		cmds = append(cmds, Command{Kind: RecordTruncated, Heard: heard})
	}
	return cmds
}

// enterPending opens the semantic gate after a user segment ends, or
// finalizes immediately when the gate is configured off.
func (c *Coordinator) enterPending(at time.Time) []Command {
	if c.gateDuration() <= 0 {
		return c.finalizeTurn()
	}
	c.state = UserTurnPending
	c.gateDeadline = at.Add(c.gateDuration())
	c.gateExtended = false
	return []Command{{Kind: HoldTurn}}
}

// expireGate is the gate "timer": when an observation arrives at/after the
// deadline, the pending turn either extends once (continuation marker, and
// the observation still falls inside the extended hold) or finalizes. The
// deadline check uses >= so an observation exactly at the deadline counts
// as expired. Returns nil when no gate is running or none has elapsed.
func (c *Coordinator) expireGate(o Observation) []Command {
	if c.state != UserTurnPending || c.gateDeadline.IsZero() || o.At.IsZero() || o.At.Before(c.gateDeadline) {
		return nil
	}
	if !c.gateExtended && endsWithContinuation(c.lastTranscript) {
		if extended := c.gateDeadline.Add(c.extendDuration()); o.At.Before(extended) {
			// Extension is spent once per pending episode: re-arming on
			// every marker would let a trailing "um…" hold the turn
			// open indefinitely.
			c.gateExtended = true
			c.gateDeadline = extended
			return []Command{{Kind: HoldTurn}}
		}
	}
	return c.finalizeTurn()
}

func (c *Coordinator) finalizeTurn() []Command {
	c.clearGate()
	c.spoken = nil
	c.lastTranscript = ""
	c.nodSinceSentence = false
	c.state = Thinking
	return []Command{{Kind: FinalizeTurn}}
}

func (c *Coordinator) clearGate() {
	c.gateDeadline = time.Time{}
	c.gateExtended = false
}

func (c *Coordinator) heldFor(at time.Time) time.Duration {
	if c.candidateStart.IsZero() || at.IsZero() {
		return 0
	}
	if held := at.Sub(c.candidateStart); held > 0 {
		return held
	}
	return 0
}

func (c *Coordinator) gateDuration() time.Duration {
	if c.cfg.SemanticGateMs <= 0 {
		return 0
	}
	return time.Duration(c.cfg.SemanticGateMs) * time.Millisecond
}

func (c *Coordinator) extendDuration() time.Duration {
	if c.cfg.SemanticGateExtendMs > 0 {
		return time.Duration(c.cfg.SemanticGateExtendMs) * time.Millisecond
	}
	return c.gateDuration()
}

func (c *Coordinator) bargeSustain() time.Duration {
	if c.cfg.BargeSustainMs > 0 {
		return time.Duration(c.cfg.BargeSustainMs) * time.Millisecond
	}
	return DefaultBargeSustainMs * time.Millisecond
}

func (c *Coordinator) backchannelMax() time.Duration {
	if c.cfg.BackchannelMaxMs > 0 {
		return time.Duration(c.cfg.BackchannelMaxMs) * time.Millisecond
	}
	return DefaultBackchannelMaxMs * time.Millisecond
}

func (c *Coordinator) cooldown() time.Duration {
	if c.cfg.BackchannelCooldownMs <= 0 {
		return 0
	}
	return time.Duration(c.cfg.BackchannelCooldownMs) * time.Millisecond
}

// hasInterruptWord reports whether an ASR partial carries a stop word. It
// matches whole words (case-insensitive) rather than substrings, because a
// partial is short and "awaiting" must not read as "wait". "hold on" is the
// one multi-word entry, matching two consecutive tokens.
func hasInterruptWord(text string) bool {
	words := wordTokens(text)
	for i, w := range words {
		switch w {
		case "stop", "wait", "cancel":
			return true
		}
		if w == "hold" && i+1 < len(words) && words[i+1] == "on" {
			return true
		}
	}
	return false
}

// endsWithContinuation reports whether a transcript trails off as if more
// speech is coming: a continuation word, or comma/ellipsis prosody. This is
// a lexical proxy only; it deliberately makes no claim about intonation.
func endsWithContinuation(text string) bool {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return false
	}
	if strings.HasSuffix(trimmed, ",") || strings.HasSuffix(trimmed, "…") || strings.HasSuffix(trimmed, "...") {
		return true
	}
	words := wordTokens(trimmed)
	if len(words) == 0 {
		return false
	}
	switch words[len(words)-1] {
	case "and", "but", "so", "uh", "um", "er", "ah":
		return true
	}
	return false
}

// wordTokens lowercases s and splits it into letter-only tokens, so
// punctuation attached to ASR output ("wait—", "stop!") cannot hide a word.
func wordTokens(s string) []string {
	var out []string
	var b strings.Builder
	flush := func() {
		if b.Len() > 0 {
			out = append(out, b.String())
			b.Reset()
		}
	}
	for _, r := range strings.ToLower(s) {
		if r >= 'a' && r <= 'z' {
			b.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	return out
}
