package duplex

import (
	"testing"
	"time"
)

var testEpoch = time.Unix(1_700_000_000, 0)

func at(ms int) time.Time { return testEpoch.Add(time.Duration(ms) * time.Millisecond) }

func obs(kind Kind, ms int) Observation { return Observation{Kind: kind, At: at(ms)} }

func obsText(kind Kind, ms int, text string) Observation {
	return Observation{Kind: kind, Text: text, At: at(ms)}
}

func testConfig() Config {
	return Config{
		BargeSustainMs:        150,
		SemanticGateMs:        300,
		SemanticGateExtendMs:  600,
		BackchannelEnabled:    true,
		BackchannelMaxMs:      450,
		BackchannelCooldownMs: 2000,
		InterruptTruncate:     true,
	}
}

// wantKinds asserts the exact command kinds, in order. With no want it
// asserts the observation produced no commands.
func wantKinds(t *testing.T, got []Command, want ...Kind) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("commands = %v, want %v", kindsOf(got), want)
	}
	for i, w := range want {
		if got[i].Kind != w {
			t.Fatalf("commands = %v, want %v (first mismatch at %d)", kindsOf(got), want, i)
		}
	}
}

func kindsOf(cmds []Command) []Kind {
	out := make([]Kind, len(cmds))
	for i, c := range cmds {
		out[i] = c.Kind
	}
	return out
}

func wantState(t *testing.T, c *Coordinator, want TurnState) {
	t.Helper()
	if got := c.State(); got != want {
		t.Fatalf("state = %v, want %v", got, want)
	}
}

func wantHeard(t *testing.T, cmds []Command, want string) {
	t.Helper()
	for _, cmd := range cmds {
		if cmd.Kind == RecordTruncated {
			if cmd.Heard != want {
				t.Fatalf("RecordTruncated.Heard = %q, want %q", cmd.Heard, want)
			}
			return
		}
	}
	t.Fatalf("no RecordTruncated in %v", kindsOf(cmds))
}

// speakingCoordinator returns a coordinator mid-answer: two sentences
// started, playback ongoing.
func speakingCoordinator(t *testing.T) *Coordinator {
	t.Helper()
	c := NewCoordinator(testConfig())
	wantKinds(t, c.Observe(obsText(TtsSentenceStarted, 0, "First sentence.")))
	wantKinds(t, c.Observe(obsText(TtsSentenceStarted, 100, "Second sentence.")))
	wantState(t, c, Speaking)
	return c
}

func TestCoordinator_BargeInCompletes(t *testing.T) {
	c := speakingCoordinator(t)

	wantKinds(t, c.Observe(obs(SpeechBurst, 200)))
	wantState(t, c, BargeCandidate)

	// 149ms held: still a candidate, nothing emitted yet. Interrupt
	// latency is bounded by the sustain threshold (150ms), NOT by the
	// 450ms backchannel classifier — a sentence being spoken over
	// playback must stop her at sustain, never wait out classification.
	wantKinds(t, c.Observe(obs(SpeechBurst, 349)))
	wantState(t, c, BargeCandidate)

	// At the sustain threshold the still-arriving burst interrupts, and
	// only the sentences started so far are recorded as heard.
	got := c.Observe(obs(SpeechBurst, 350))
	wantKinds(t, got, InterruptTurn, StopPlayback, RecordTruncated)
	wantHeard(t, got, "First sentence. Second sentence.")
	wantState(t, c, Interrupted)
}

func TestCoordinator_BackchannelNod(t *testing.T) {
	c := speakingCoordinator(t)

	wantKinds(t, c.Observe(obs(SpeechBurst, 200)))
	wantState(t, c, BargeCandidate)

	// 300ms burst that ENDED: a nod only — no stop, no interrupt commands.
	// (A burst still arriving at 150ms of sustain would have interrupted;
	// classification applies to bursts that ended, by their held duration.)
	got := c.Observe(obs(VadEnd, 500))
	wantKinds(t, got, BackchannelNod)
	wantState(t, c, Backchannel)

	// Playback continues into the next sentence.
	wantKinds(t, c.Observe(obsText(TtsSentenceStarted, 600, "Third sentence.")))
	wantState(t, c, Speaking)

	// A sustained burst after the nod still interrupts normally, at sustain.
	wantKinds(t, c.Observe(obs(SpeechBurst, 700)))
	got = c.Observe(obs(SpeechBurst, 850))
	wantKinds(t, got, InterruptTurn, StopPlayback, RecordTruncated)
	wantHeard(t, got, "First sentence. Second sentence. Third sentence.")
	wantState(t, c, Interrupted)
}

func TestCoordinator_SemanticGateHolds(t *testing.T) {
	c := NewCoordinator(testConfig())

	wantKinds(t, c.Observe(obs(VadStart, 0)))
	wantState(t, c, Listening)
	wantKinds(t, c.Observe(obsText(AsrPartial, 100, "remind me to")))
	wantKinds(t, c.Observe(obsText(AsrPartial, 200, "remind me to um")))

	// VAD end with an "um" tail: hold, do not finalize.
	wantKinds(t, c.Observe(obs(VadEnd, 300)), HoldTurn)
	wantState(t, c, UserTurnPending)

	// Speech resumes inside the gate: same turn continues in Listening.
	// No FinalizeTurn appears anywhere in this sequence.
	wantKinds(t, c.Observe(obs(VadStart, 500)))
	wantState(t, c, Listening)
}

// Regression: the offline ASR path sends only VadEnd with the final text.
// It must open the semantic gate even when no VadStart was observed (the
// coordinator can still be Idle while the worker is decoding).
func TestCoordinator_VadEndFromIdleOpensGate(t *testing.T) {
	c := NewCoordinator(testConfig())

	wantKinds(t, c.Observe(obsText(VadEnd, 200, "What do you think about yourself?")), HoldTurn)
	wantState(t, c, UserTurnPending)

	wantKinds(t, c.Observe(obsText(AsrPartial, 499, "")))
	wantState(t, c, UserTurnPending)

	wantKinds(t, c.Observe(obsText(AsrPartial, 500, "")), FinalizeTurn)
	wantState(t, c, Thinking)
}

func TestCoordinator_SemanticGateFinalizes(t *testing.T) {
	c := NewCoordinator(testConfig())

	wantKinds(t, c.Observe(obs(VadStart, 0)))
	wantKinds(t, c.Observe(obsText(AsrFinal, 100, "remind me at five")))

	// VAD end opens the gate; nothing finalizes until it expires. Expiry
	// surfaces on the next observation (here empty partials acting as the
	// adapter's clock ticks), per the timestamp-driven design.
	wantKinds(t, c.Observe(obs(VadEnd, 200)), HoldTurn)
	wantState(t, c, UserTurnPending)

	wantKinds(t, c.Observe(obsText(AsrPartial, 499, "")))
	wantState(t, c, UserTurnPending)

	wantKinds(t, c.Observe(obsText(AsrPartial, 500, "")), FinalizeTurn)
	wantState(t, c, Thinking)

	t.Run("gate disabled finalizes immediately", func(t *testing.T) {
		cfg := testConfig()
		cfg.SemanticGateMs = 0
		c := NewCoordinator(cfg)
		wantKinds(t, c.Observe(obs(VadStart, 0)))
		wantKinds(t, c.Observe(obsText(AsrFinal, 100, "remind me at five")))
		wantKinds(t, c.Observe(obs(VadEnd, 200)), FinalizeTurn)
		wantState(t, c, Thinking)
	})
}

func TestCoordinator_SemanticGateExtend(t *testing.T) {
	t.Run("extends once then finalizes", func(t *testing.T) {
		c := NewCoordinator(testConfig())

		wantKinds(t, c.Observe(obs(VadStart, 0)))
		wantKinds(t, c.Observe(obsText(AsrFinal, 100, "I was thinking um")))
		wantKinds(t, c.Observe(obs(VadEnd, 200)), HoldTurn) // deadline 500
		wantState(t, c, UserTurnPending)

		// At the deadline the "um" tail buys the 600ms extension (to 1100).
		wantKinds(t, c.Observe(obsText(AsrPartial, 500, "")), HoldTurn)
		wantState(t, c, UserTurnPending)

		wantKinds(t, c.Observe(obsText(AsrPartial, 1099, "")))
		wantState(t, c, UserTurnPending)

		// Extension already spent: the extended deadline finalizes even
		// though the transcript still ends in a marker.
		wantKinds(t, c.Observe(obsText(AsrPartial, 1100, "")), FinalizeTurn)
		wantState(t, c, Thinking)
	})

	t.Run("resumed speech during extension stays one turn", func(t *testing.T) {
		c := NewCoordinator(testConfig())

		wantKinds(t, c.Observe(obs(VadStart, 0)))
		wantKinds(t, c.Observe(obsText(AsrFinal, 100, "I was thinking um")))
		wantKinds(t, c.Observe(obs(VadEnd, 200)), HoldTurn)
		wantKinds(t, c.Observe(obsText(AsrPartial, 500, "")), HoldTurn) // extended to 1100

		wantKinds(t, c.Observe(obs(VadStart, 800)))
		wantState(t, c, Listening)
	})
}

// Regression: a resumed turn's NEXT pending episode judges continuation by
// its latest hypothesis ("…buy milk um" — the tail the streaming decoder
// currently holds), not by the pre-resume fragment. Partials replace, so
// storage stays bounded by one utterance while the tail stays current.
func TestCoordinator_TranscriptTailSurvivesResume(t *testing.T) {
	c := NewCoordinator(testConfig())

	wantKinds(t, c.Observe(obs(VadStart, 0)))
	wantKinds(t, c.Observe(obsText(AsrFinal, 100, "remind me to")))

	// Pre-resume hypothesis ends WITHOUT a marker: if it leaked through
	// resume, the next gate would finalize instead of extending.
	wantKinds(t, c.Observe(obs(VadEnd, 200)), HoldTurn)
	wantKinds(t, c.Observe(obs(VadStart, 350))) // resume inside gate
	wantState(t, c, Listening)
	wantKinds(t, c.Observe(obsText(AsrFinal, 400, "remind me to buy milk um")))
	wantKinds(t, c.Observe(obs(VadEnd, 500)), HoldTurn) // deadline 800

	// Latest hypothesis ends with "um": the gate extends once.
	wantKinds(t, c.Observe(obsText(AsrPartial, 800, "")), HoldTurn)
	wantState(t, c, UserTurnPending)
}

// A held user turn survives an unrelated playback drain during the gate:
// the gate is the user's, not playback's. Clearing on drain would strand
// the adapter's pending finalize with no expiry path.
func TestCoordinator_GateSurvivesDrain(t *testing.T) {
	c := NewCoordinator(testConfig())
	wantKinds(t, c.Observe(obs(VadStart, 0)))
	wantKinds(t, c.Observe(obsText(AsrFinal, 100, "tell me a story")))
	wantKinds(t, c.Observe(obs(VadEnd, 200)), HoldTurn)

	wantKinds(t, c.Observe(obs(TtsDrained, 300)))
	wantState(t, c, UserTurnPending)

	wantKinds(t, c.Observe(obsText(AsrPartial, 500, "")), FinalizeTurn)
	wantState(t, c, Thinking)
}

// Ended bursts only classify acknowledgments: below max nods; at/above max
// is dropped as an unconfirmed noise burst. An interruption is never
// decided by the duration of a burst that died — only sustained speech
// (BargeInCompletes) or a lexical stop word may interrupt.
func TestCoordinator_EndedBurstStrata(t *testing.T) {
	// 449ms ended burst: nod.
	c := speakingCoordinator(t)
	wantKinds(t, c.Observe(obs(SpeechBurst, 200)))
	wantKinds(t, c.Observe(obs(VadEnd, 649)), BackchannelNod)

	// 450ms ended burst: dropped silently, playback continues.
	c2 := speakingCoordinator(t)
	wantKinds(t, c2.Observe(obs(SpeechBurst, 200)))
	wantKinds(t, c2.Observe(obs(VadEnd, 650)))
	wantState(t, c2, Speaking)
}

// A queued ASR partial or empty clock tick while a candidate is open must
// not interrupt on elapsed time: only the adapter's legacy gates decide
// whether a burst is speech. Regression for the tick-driven false
// interrupts seen as "[DUPLEX] Truncated turn" on fan noise.
func TestCoordinator_PartialTickNeverInterruptsByDuration(t *testing.T) {
	c := speakingCoordinator(t)
	wantKinds(t, c.Observe(obs(SpeechBurst, 200)))
	wantState(t, c, BargeCandidate)

	// Way past sustain, empty tick and non-veto partial: no commands.
	wantKinds(t, c.Observe(obsText(AsrPartial, 500, "")))
	wantKinds(t, c.Observe(obsText(AsrPartial, 600, "yeah so")))
	wantState(t, c, BargeCandidate)

	// Explicit cancellation (legacy gates rejected the burst) quietly
	// returns to Speaking without a nod or interrupt.
	wantKinds(t, c.Observe(obs(CandidateCanceled, 700)))
	wantState(t, c, Speaking)
}

func TestCoordinator_LexicalVeto(t *testing.T) {
	for _, partial := range []string{"wait—", "stop", "please cancel that", "hold on", "Hold on a moment"} {
		t.Run(partial, func(t *testing.T) {
			c := speakingCoordinator(t)
			wantKinds(t, c.Observe(obs(SpeechBurst, 200)))
			wantState(t, c, BargeCandidate)

			// 100ms in — well under the sustain threshold — yet the stop
			// word interrupts immediately.
			got := c.Observe(obsText(AsrPartial, 300, partial))
			wantKinds(t, got, InterruptTurn, StopPlayback, RecordTruncated)
			wantHeard(t, got, "First sentence. Second sentence.")
			wantState(t, c, Interrupted)
		})
	}

	t.Run("non-veto partial leaves the candidate open", func(t *testing.T) {
		c := speakingCoordinator(t)
		wantKinds(t, c.Observe(obs(SpeechBurst, 200)))
		wantKinds(t, c.Observe(obsText(AsrPartial, 300, "yeah so")))
		wantState(t, c, BargeCandidate)
	})
}

func TestCoordinator_TruncationIsSpokenPrefix(t *testing.T) {
	c := NewCoordinator(testConfig())
	wantKinds(t, c.Observe(obsText(TtsSentenceStarted, 0, "Alpha.")))
	wantKinds(t, c.Observe(obsText(TtsSentenceStarted, 100, "Beta delta.")))
	// A third sentence exists in the reply but was never started, so it
	// must not appear in the recorded prefix.
	wantKinds(t, c.Observe(obs(SpeechBurst, 200)))
	got := c.Observe(obs(SpeechBurst, 650))
	wantKinds(t, got, InterruptTurn, StopPlayback, RecordTruncated)
	wantHeard(t, got, "Alpha. Beta delta.")

	// The prefix resets after emission: the next turn's truncation records
	// only its own started sentences.
	wantKinds(t, c.Observe(obsText(TtsSentenceStarted, 700, "Gamma.")))
	wantState(t, c, Speaking)
	wantKinds(t, c.Observe(obs(SpeechBurst, 800)))
	got = c.Observe(obs(SpeechBurst, 1250))
	wantKinds(t, got, InterruptTurn, StopPlayback, RecordTruncated)
	wantHeard(t, got, "Gamma.")

	t.Run("truncate disabled emits no record", func(t *testing.T) {
		cfg := testConfig()
		cfg.InterruptTruncate = false
		c := NewCoordinator(cfg)
		wantKinds(t, c.Observe(obsText(TtsSentenceStarted, 0, "Alpha.")))
		wantKinds(t, c.Observe(obs(SpeechBurst, 100)))
		got := c.Observe(obs(SpeechBurst, 550))
		wantKinds(t, got, InterruptTurn, StopPlayback)
		wantState(t, c, Interrupted)
	})
}

func TestCoordinator_BackchannelCooldown(t *testing.T) {
	c := speakingCoordinator(t)

	// First 300ms burst nods at t=400.
	wantKinds(t, c.Observe(obs(SpeechBurst, 100)))
	wantKinds(t, c.Observe(obs(VadEnd, 400)), BackchannelNod)
	wantState(t, c, Backchannel)

	// Second burst inside the 2000ms cooldown, same sentence: dropped
	// silently, back to Speaking with no commands.
	wantKinds(t, c.Observe(obs(SpeechBurst, 500)))
	wantKinds(t, c.Observe(obs(VadEnd, 800)))
	wantState(t, c, Speaking)

	// After the cooldown has passed but still within the same sentence a
	// nod is still suppressed: never twice in a row.
	wantKinds(t, c.Observe(obs(SpeechBurst, 2500)))
	wantKinds(t, c.Observe(obs(VadEnd, 2800)))
	wantState(t, c, Speaking)

	// A new sentence is intervening progress, so the next short burst
	// (cooldown long past) nods again.
	wantKinds(t, c.Observe(obsText(TtsSentenceStarted, 2900, "Next sentence.")))
	wantKinds(t, c.Observe(obs(SpeechBurst, 3000)))
	wantKinds(t, c.Observe(obs(VadEnd, 3300)), BackchannelNod)
	wantState(t, c, Backchannel)
}

func TestCoordinator_CloseCancelsTimers(t *testing.T) {
	c := speakingCoordinator(t)
	wantKinds(t, c.Observe(obs(SpeechBurst, 200)))
	wantState(t, c, BargeCandidate)

	c.Close()
	c.Close() // idempotent: a second Close must not panic

	// Inert after Close: no observation produces commands or state changes.
	wantKinds(t, c.Observe(obs(SpeechBurst, 1000)))
	wantState(t, c, Idle)
}
