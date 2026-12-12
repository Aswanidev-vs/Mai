//go:build windows

package main

import (
	"math"
	"testing"
)

func TestVisemeScheduleCoversTimeline(t *testing.T) {
	segs := buildVisemeSchedule("Hello, you are usually happy inside!")
	if len(segs) == 0 {
		t.Fatal("no segments")
	}
	if segs[0].T0 != 0 {
		t.Fatalf("first segment starts at %v, want 0", segs[0].T0)
	}
	if got := segs[len(segs)-1].T1; got != 1 {
		t.Fatalf("last segment ends at %v, want 1", got)
	}
	for i, s := range segs {
		if s.T1 < s.T0 {
			t.Fatalf("segment %d has T1 %v < T0 %v", i, s.T1, s.T0)
		}
		if i > 0 && s.T0 != segs[i-1].T1 {
			t.Fatalf("segment %d starts at %v, previous ended at %v", i, s.T0, segs[i-1].T1)
		}
	}
	// The schedule must contain mouth shapes, not only pauses.
	vowels := map[string]bool{}
	for _, s := range segs {
		if s.Viseme != "" {
			vowels[s.Viseme] = true
		}
	}
	for _, want := range []string{"aa", "ee", "ih", "oh", "ou"} {
		if !vowels[want] {
			t.Fatalf("expected a %q segment in %q", want, "Hello, you are usually happy inside!")
		}
	}
}

func TestVisemeAtClampsAndSelects(t *testing.T) {
	segs := []visemeSegment{{T0: 0, T1: 0.5, Viseme: "aa"}, {T0: 0.5, T1: 1, Viseme: "oh"}}
	if got := visemeAt(segs, -1); got == nil || got.Viseme != "aa" {
		t.Fatalf("phase -1 = %+v", got)
	}
	if got := visemeAt(segs, 0.75); got == nil || got.Viseme != "oh" {
		t.Fatalf("phase .75 = %+v", got)
	}
	if got := visemeAt(segs, 2); got == nil || got.Viseme != "oh" {
		t.Fatalf("phase 2 = %+v", got)
	}
	if visemeAt(nil, 0.5) != nil {
		t.Fatal("empty schedule should return nil")
	}
}

func sinePCM(n int, amp float64) []byte {
	pcm := make([]byte, n*2)
	for i := 0; i < n; i++ {
		v := int16(math.Sin(float64(i)/8) * amp * 32767)
		pcm[i*2] = byte(uint16(v) & 0xFF)
		pcm[i*2+1] = byte(uint16(v) >> 8)
	}
	return pcm
}

func TestEnvelopeBuilderCollectsWindows(t *testing.T) {
	var b envelopeBuilder
	b.reset(1000, 0.2) // 200 samples, 40-sample windows
	if got := b.expected; got != 200 {
		t.Fatalf("expected samples = %d, want 200", got)
	}
	done := b.add(sinePCM(100, 0.5), 1000, 0.2)
	if done {
		t.Fatal("envelope completed halfway through the sentence")
	}
	done = b.add(sinePCM(100, 0.5), 1000, 0.2)
	if !done {
		t.Fatal("envelope did not complete at the expected sample count")
	}
	env := b.envelope()
	if env.Duration != 0.2 {
		t.Fatalf("duration = %v", env.Duration)
	}
	if len(env.Windows) != 5 {
		t.Fatalf("windows = %d, want 5", len(env.Windows))
	}
	for i, w := range env.Windows {
		if w < 0.3 || w > 1 {
			t.Fatalf("window %d = %v, want a loud 0.3..1", i, w)
		}
	}
	if b.active() {
		t.Fatal("builder should be idle after envelope()")
	}
}

func TestEnvelopeBuilderSilenceIsQuiet(t *testing.T) {
	var b envelopeBuilder
	b.reset(1000, 0.08)
	b.add(make([]byte, 80*2), 1000, 0.08)
	env := b.envelope()
	if len(env.Windows) != 2 {
		t.Fatalf("windows = %d, want 2", len(env.Windows))
	}
	for _, w := range env.Windows {
		if w != 0 {
			t.Fatalf("silent window = %v, want 0", w)
		}
	}
}

func TestLipSyncerPlaysAndStops(t *testing.T) {
	var l lipSyncer
	l.start("Ah", 0.2, nil)
	viseme, open := l.update(0.05)
	if viseme == "" || open <= 0 {
		t.Fatalf("first frame = %q/%v, want an open mouth", viseme, open)
	}
	// Advance past the duration: the mouth must close and the state stop.
	for i := 0; i < 10; i++ {
		l.update(0.05)
	}
	if l.active {
		t.Fatal("lip sync stayed active past the sentence duration")
	}
	if v, o := l.update(0.05); v != "" || o != 0 {
		t.Fatalf("after stop = %q/%v", v, o)
	}
}

func TestLipSyncerUsesEnvelopeEnergy(t *testing.T) {
	// A quiet sentence must open the mouth less than a loud one at the same
	// viseme.
	text := "aaa"
	// 25 windows span exactly the stated 1 s (see envelopeSeconds), so the
	// fixture is the aligned case start() contracts for.
	mk := func(v float32) []float32 {
		w := make([]float32, 25)
		for i := range w {
			w[i] = v
		}
		return w
	}
	var quiet lipSyncer
	var loud lipSyncer
	quiet.start(text, 1, mk(0))
	loud.start(text, 1, mk(1))
	quiet.update(0.5)
	loud.update(0.5)
	_, qOpen := quiet.update(0.01)
	_, lOpen := loud.update(0.01)
	if lOpen <= qOpen {
		t.Fatalf("loud open %v <= quiet open %v", lOpen, qOpen)
	}
}

func flatWindows(n int, v float32) []float32 {
	w := make([]float32, n)
	for i := range w {
		w[i] = v
	}
	return w
}

func TestEnvelopeDurationMatchesWindowCount(t *testing.T) {
	// 310 samples at 1 kHz with a reported 0.31 s: 7 full 40-sample
	// windows plus a flushed 30-sample partial = 8 slots. The envelope's
	// duration must be the slot count (0.32), not the reported 0.31, so
	// schedule phase and window index cannot disagree.
	var b envelopeBuilder
	b.reset(1000, 0.31)
	b.add(sinePCM(310, 0.5), 1000, 0.31)
	env := b.envelope()
	if len(env.Windows) != 8 {
		t.Fatalf("windows = %d, want 8", len(env.Windows))
	}
	if env.Duration != envelopeSeconds(env.Windows) || env.Duration != 0.32 {
		t.Fatalf("duration = %v, want the window-count 0.32", env.Duration)
	}
	// Builder fully reset: a second envelope cannot inherit the first.
	b.reset(1000, 0.08)
	b.add(make([]byte, 80*2), 1000, 0.08)
	env2 := b.envelope()
	if len(env2.Windows) != 2 || env2.Duration != 0.08 {
		t.Fatalf("second envelope = %d windows / %v s", len(env2.Windows), env2.Duration)
	}
}

func TestLipSyncerStartAlignsDurationToEnvelope(t *testing.T) {
	var l lipSyncer
	// Caller duration (5 s) disagrees with the 25-window envelope (1 s):
	// the envelope wins, so the schedule ends with the audio.
	l.start("Hello there, this is a sentence.", 5, flatWindows(25, 0.8))
	if l.duration != 1.0 {
		t.Fatalf("duration = %v, want envelope-aligned 1.0", l.duration)
	}
	// Near the end the mouth still follows the last windows (not closed
	// early by the bogus 5 s), and past 1 s it stops closed.
	for i := 0; i < 70; i++ {
		l.update(1.0 / 60.0)
	}
	if l.active {
		t.Fatal("syncer still active past the envelope duration")
	}
	if v, o := l.update(1.0 / 60.0); v != "" || o != 0 {
		t.Fatalf("after end = %q/%v, want closed", v, o)
	}
}

func TestLipSyncerSilenceClosesEvenAA(t *testing.T) {
	// Openness is envelope-driven with no floor: a silent envelope under
	// an 'aa' schedule must keep the mouth closed.
	var l lipSyncer
	l.start("aaa", 1, flatWindows(25, 0))
	for i := 0; i < 30; i++ {
		if v, o := l.update(1.0 / 60.0); v != "" || o != 0 {
			t.Fatalf("frame %d silent = %q/%v, want closed", i, v, o)
		}
	}
}

func TestLipSyncerAttackReleaseFollower(t *testing.T) {
	if lipAttackSeconds < 0.02 || lipAttackSeconds > 0.045 {
		t.Fatalf("attack tau = %v, want ~30 ms", lipAttackSeconds)
	}
	if lipReleaseSeconds < 0.09 || lipReleaseSeconds > 0.16 {
		t.Fatalf("release tau = %v, want ~120 ms", lipReleaseSeconds)
	}
	// Attack: from silence, one 30 ms step toward loud reaches 1-exp(-1).
	var l lipSyncer
	l.start("aaa", 1, flatWindows(25, 1))
	l.energy = 0
	l.update(0.03)
	if l.energy < 0.55 || l.energy > 0.72 {
		t.Fatalf("energy after 30 ms attack = %v, want ~0.63", l.energy)
	}
	// Release: from loud, one 120 ms step toward silence falls to exp(-1),
	// much slower than the attack rose.
	l.windows = flatWindows(25, 0)
	l.energy = 1
	l.update(0.12)
	if l.energy < 0.28 || l.energy > 0.47 {
		t.Fatalf("energy after 120 ms release = %v, want ~0.37", l.energy)
	}
}

func TestAppendLivePreservesPlayFraction(t *testing.T) {
	var l lipSyncer
	l.start("Hello there", 0, nil) // text estimate
	est := l.duration
	for i := 0; i < 24; i++ {
		l.update(1.0 / 60.0) // ~0.4 s under the estimate
	}
	if l.elapsed <= 0 {
		t.Fatal("no elapsed before live chunk")
	}
	frac := l.elapsed / est
	if !l.appendLive(2.0, flatWindows(5, 0.9)) {
		t.Fatal("live chunk rejected while awaiting energy")
	}
	if l.duration != 2.0 {
		t.Fatalf("duration = %v, want measured 2.0", l.duration)
	}
	if got := l.elapsed / l.duration; math.Abs(float64(got-frac)) > 0.02 {
		t.Fatalf("phase jumped on duration correction: %v -> %v", frac, got)
	}
	// Completing the envelope (50 windows = 2 s) aligns the total.
	l.appendLive(2.0, flatWindows(45, 0.9))
	if len(l.windows) != 50 || l.duration != 2.0 {
		t.Fatalf("completed live envelope = %d windows / %v s, want 50 / 2.0", len(l.windows), l.duration)
	}
}

func TestLiveStarvationStallsAtConsumedAudio(t *testing.T) {
	// Only 5 windows (0.2 s) of a 1 s sentence have arrived. A large frame
	// dt must not race the schedule to 0.5 s on wall-clock time, and the
	// missing slot must target silence instead of holding window 4 open.
	var l lipSyncer
	l.start("Hello there, general", 1, nil)
	l.appendLive(1.0, flatWindows(5, 1))
	l.update(0.5)
	if l.elapsed > 0.2+1e-6 {
		t.Fatalf("elapsed = %v, want stalled at consumed 0.2", l.elapsed)
	}
	if l.energy > 0.45 {
		t.Fatalf("energy = %v while starved, want released toward silence", l.energy)
	}
}

func TestPCMWindowsCarryAcrossChunks(t *testing.T) {
	// 30-sample chunks at 1 kHz against 40-sample windows: the stateless
	// converter dropped 30 samples per chunk; the carrying one must emit
	// exactly one window per 40 samples of PCM across chunk boundaries.
	var l lipSyncer
	l.start("aaa", 1, nil)
	if got := l.pcmWindows(sinePCM(30, 0.6), 1000); len(got) != 0 {
		t.Fatalf("first partial chunk emitted %d windows, want 0", len(got))
	}
	if got := l.pcmWindows(sinePCM(30, 0.6), 1000); len(got) != 1 {
		t.Fatalf("second chunk emitted %d windows, want 1 (60 samples in)", len(got))
	}
	if got := l.pcmWindows(sinePCM(20, 0.6), 1000); len(got) != 1 {
		t.Fatalf("third chunk emitted %d windows, want 1 (80 samples in)", len(got))
	}
	// A sentence restart drops the carry: no window leaks across start().
	l.start("aaa", 1, nil)
	if l.pendingN != 0 {
		t.Fatalf("pending carry survived start: %d samples", l.pendingN)
	}
}

func TestLipSyncerStopResetsFully(t *testing.T) {
	var l lipSyncer
	l.start("Hello there", 1, flatWindows(25, 0.9))
	l.update(0.2)
	l.pcmWindows(sinePCM(64, 0.5), 1000) // leave a partial carry behind
	l.stop()
	if l.active || l.duration != 0 || l.elapsed != 0 || l.energy != 0 ||
		len(l.windows) != 0 || len(l.segs) != 0 || l.pendingN != 0 ||
		l.awaitingEnergy || l.liveEnergy {
		t.Fatalf("state after stop = %+v", l)
	}
	if v, o := l.update(0.1); v != "" || o != 0 {
		t.Fatalf("stopped syncer = %q/%v, want closed", v, o)
	}
}

func TestEstimateSpeechDurationBounds(t *testing.T) {
	if got := estimateSpeechDuration(""); got < 0.5 {
		t.Fatalf("empty text duration = %v", got)
	}
	if got := estimateSpeechDuration("hi"); got < 0.5 {
		t.Fatalf("short text duration = %v", got)
	}
	long := ""
	for i := 0; i < 500; i++ {
		long += "a"
	}
	if got := estimateSpeechDuration(long); got > 6 {
		t.Fatalf("long text duration = %v", got)
	}
}
