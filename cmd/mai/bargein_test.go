package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// roomTaps models Mai's voice arriving back at the mic: a direct path 94ms after
// it leaves the speaker, plus three reflections. Every delay is inside the
// canceller's 4096-tap window, so a converged filter can model it.
var roomTaps = map[int]float32{1500: 0.5, 1660: 0.25, 1980: 0.12, 2700: 0.06}

// syntheticEcho convolves the reference with roomTaps over one frame starting at
// reference sample t.
func syntheticEcho(ref []float32, t, n int) []float32 {
	out := make([]float32, n)
	for k, g := range roomTaps {
		for i := 0; i < n; i++ {
			if idx := t + i - k; idx >= 0 && idx < len(ref) {
				out[i] += g * ref[idx]
			}
		}
	}
	return out
}

// bargeInGateRMS mirrors barge_in_threshold * bargeInMargin from the config.
const bargeInGateRMS = 0.008 * 2.5

// measureBargeIn runs `frames` frames of playback through a *fresh* canceller
// and returns the last frame's echo coherence, residual level and whether the
// energy gate fired. micEcho is the captured level of Mai's own voice — the
// reported false trigger had a residual of 0.0844 — and userLevel adds an
// uncorrelated speaker on top, standing in for the user talking over her (a real
// voice is uncorrelated with her playback, which is the property that matters).
func measureBargeIn(frames int, micEcho, userLevel float32) (coherence, residualRMS float64, loud bool) {
	const n, L = 1600, 4096
	span := frames * n
	ref := randomSignal(L+span+n, 21, 0.3)
	user := randomSignal(span+n, 22, userLevel)

	// Mai's voice as captured, scaled to the requested level.
	echo := make([]float32, span)
	for t0 := 0; t0 < span; t0 += n {
		copy(echo[t0:], syntheticEcho(ref, t0, n))
	}
	if r := rmsOf(echo); r > 1e-12 {
		g := float32(float64(micEcho) / r)
		for i := range echo {
			echo[i] *= g
		}
	}

	// Prime with L samples of silence so the reference window lines up exactly
	// with the echo path from the first frame on.
	refBuffer.Push(make([]float32, L))

	ec := NewEchoCanceller(L)
	for t0 := 0; t0 < span; t0 += n {
		refBuffer.Push(ref[t0 : t0+n])
		mic := make([]float32, n)
		for i := range mic {
			mic[i] = echo[t0+i] + user[t0+i]
		}
		out := ec.Process(mic)
		residualRMS = rmsOf(out)
		loud = residualRMS > bargeInGateRMS
		if loud {
			coherence = ec.EchoCoherence(out) // only once the cheap gate fires
		}
	}
	return coherence, residualRMS, loud
}

// TestBargeIn_UncancelledEchoIsRejectedButInterruptionStillFires is the
// regression test for the reported false barge-in ("I didn't say anything but
// still this triggered", residual RMS 0.0844, held 150ms).
//
// Two properties have to hold at once, and they are what the 0.7 default is
// chosen from:
//
//	Mai's own leaked voice   0.73 - 0.87  -> rejected
//	a real interruption      0.45 - 0.67  -> allowed
//
// A canceller this size needs a couple of seconds of echo to converge, so the
// loud-leak window is real: at 400ms it leaves her voice at 0.075 RMS, far above
// the 0.02 energy gate.
func TestBargeIn_UncancelledEchoIsRejectedButInterruptionStillFires(t *testing.T) {
	const herVoice = 0.0844 // the level from the report

	// 400ms of playback (the warmup window), user silent: loud but her own voice.
	coherence, residual, loud := measureBargeIn(4, herVoice, 0)
	require.True(t, loud,
		"uncancelled echo must clear the energy gate — that was the bug (residual %.4f)", residual)
	assert.GreaterOrEqual(t, coherence, bargeInEchoMaxDefault,
		"Mai's own leaked voice must be rejected as echo (residual %.4f)", residual)

	// The user interrupts at a normal level once the canceller has had a second.
	coherence, _, _ = measureBargeIn(10, herVoice, 0.06)
	assert.Less(t, coherence, bargeInEchoMaxDefault,
		"a real interruption must not be dismissed as echo")

	// After the canceller converges her voice drops below the energy gate, so
	// barge-in cannot misfire there even without the coherence guard.
	_, residual, loud = measureBargeIn(30, herVoice, 0)
	assert.False(t, loud, "a converged canceller must leave her voice below the gate (residual %.4f)", residual)
}

// TestBargeInCandidateBuffer_CapEvictionKeepsTail checks that appending past
// the cap drops the oldest samples and keeps the newest tail, in order.
func TestBargeInCandidateBuffer_CapEvictionKeepsTail(t *testing.T) {
	b := newBargeCandidateBuffer(10)
	b.Append([]float32{1, 2, 3, 4, 5, 6, 7, 8})
	b.Append([]float32{9, 10, 11, 12, 13, 14, 15, 16})
	assert.Equal(t, 10, b.Len())
	assert.Equal(t,
		[]float32{7, 8, 9, 10, 11, 12, 13, 14, 15, 16},
		b.Take(),
		"over-cap appends must evict the oldest samples and keep the newest tail")
}

// TestBargeInCandidateBuffer_SingleOversizedAppend keeps only the tail of one
// chunk larger than the cap itself.
func TestBargeInCandidateBuffer_SingleOversizedAppend(t *testing.T) {
	b := newBargeCandidateBuffer(4)
	b.Append([]float32{1, 2, 3, 4, 5, 6})
	assert.Equal(t, []float32{3, 4, 5, 6}, b.Take())
}

// TestBargeInCandidateBuffer_ClearDiscards checks the candidate-death path:
// Clear empties the buffer and a later candidate starts from nothing.
func TestBargeInCandidateBuffer_ClearDiscards(t *testing.T) {
	b := newBargeCandidateBuffer(100)
	b.Append([]float32{1, 2, 3})
	b.Clear()
	assert.Equal(t, 0, b.Len())
	assert.Empty(t, b.Take(), "a cleared candidate must seed nothing")

	b.Append([]float32{4, 5})
	assert.Equal(t, []float32{4, 5}, b.Take())
}

// TestBargeInCandidateBuffer_TakeOwnership checks confirm semantics: Take
// empties the buffer, and samples appended afterwards must not overwrite the
// slice the caller took (the seed handed to ASR stays intact).
func TestBargeInCandidateBuffer_TakeOwnership(t *testing.T) {
	b := newBargeCandidateBuffer(100)
	b.Append([]float32{1, 2, 3})
	seed := b.Take()
	assert.Equal(t, []float32{1, 2, 3}, seed)
	assert.Equal(t, 0, b.Len(), "Take must empty the buffer so audio cannot be seeded twice")

	b.Append([]float32{9, 9, 9, 9})
	assert.Equal(t, []float32{1, 2, 3}, seed, "later appends must not alias the taken seed")
	assert.Equal(t, []float32{9, 9, 9, 9}, b.Take())
}

// TestBargeInCandidateBuffer_EmptyAppendIsNoOp covers the zero-value buffer
// and empty appends, which the reset branches hit on every quiet frame.
func TestBargeInCandidateBuffer_EmptyAppendIsNoOp(t *testing.T) {
	var b bargeCandidateBuffer // zero value: default cap applies
	b.Append(nil)
	b.Append([]float32{})
	assert.Equal(t, 0, b.Len())
	assert.Empty(t, b.Take())
	b.Clear() // must not panic on an empty buffer
	assert.Equal(t, 0, b.Len())
}

// TestBargeInCandidateBuffer_DefaultCapIsTwoSeconds pins the production cap
// (32000 samples = 2s at 16kHz) the zero-value path falls back to.
func TestBargeInCandidateBuffer_DefaultCapIsTwoSeconds(t *testing.T) {
	assert.Equal(t, 32000, bargeCandidateMaxSamples)
	b := newBargeCandidateBuffer(bargeCandidateMaxSamples)
	chunk := make([]float32, 400) // one 25ms frame
	for i := 0; i < bargeCandidateMaxSamples/400+5; i++ {
		b.Append(chunk)
	}
	assert.Equal(t, bargeCandidateMaxSamples, b.Len())
}

// TestBargeInLoudThresholdAdaptiveFloor pins the adaptive gate:
// threshold = max(cfgVal, 3*floor), where cfgVal is the configured
// BargeInThreshold already scaled by the barge-in margin at the call site.
func TestBargeInLoudThresholdAdaptiveFloor(t *testing.T) {
	const cfgVal = 0.008 * 2.5 // BargeInThreshold * bargeInMargin

	cases := []struct {
		name  string
		floor float64
		want  float64
	}{
		{"floor unlearnt (0) keeps configured threshold", 0, cfgVal},
		{"low floor does not lower threshold", 0.001, cfgVal},
		{"tie at 3*floor == cfgVal", cfgVal / 3, cfgVal},
		{"high floor wins at 3x", 0.02, 0.06},
		{"very high floor scales linearly", 0.05, 0.15},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.InDelta(t, tc.want, bargeLoudThreshold(cfgVal, tc.floor), 1e-12)
		})
	}

	// Monotonic: a higher learnt floor must never lower the gate.
	prev := bargeLoudThreshold(cfgVal, 0)
	for _, floor := range []float64{0.001, 0.005, cfgVal / 3, 0.02, 0.05, 0.1} {
		got := bargeLoudThreshold(cfgVal, floor)
		assert.GreaterOrEqual(t, got, prev, "threshold must not decrease as floor rises (floor=%.4f)", floor)
		prev = got
	}
	assert.InDelta(t, 0.3, prev, 1e-12)

	// Both zero (unconfigured threshold, unlearnt floor) stays zero.
	assert.Equal(t, float64(0), bargeLoudThreshold(0, 0))
}

// TestBargeInArmed pins the warmup exception: during AEC warmup a candidate
// may only run when the residual is clearly not her echo (coherence far
// below the echo ceiling); her leaked voice scores ~0.85+, never arming.
func TestBargeInArmed(t *testing.T) {
	const echoMax = 0.7
	assert.True(t, bargeArmed(true, 0.9, echoMax), "warm always armed")
	assert.True(t, bargeArmed(true, 0.0, echoMax))
	assert.False(t, bargeArmed(false, 0.9, echoMax), "unconverged echo leak must not arm")
	assert.False(t, bargeArmed(false, 0.85, echoMax))
	assert.False(t, bargeArmed(false, echoMax*0.5, echoMax), "boundary is not clearly-not-echo")
	assert.True(t, bargeArmed(false, 0.1, echoMax), "uncorrelated speech arms during warmup")
	assert.True(t, bargeArmed(false, 0.0, echoMax))
}
