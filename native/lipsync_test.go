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
	var quiet lipSyncer
	var loud lipSyncer
	quiet.start(text, 1, []float32{0, 0, 0, 0})
	loud.start(text, 1, []float32{1, 1, 1, 1})
	quiet.update(0.5)
	loud.update(0.5)
	_, qOpen := quiet.update(0.01)
	_, lOpen := loud.update(0.01)
	if lOpen <= qOpen {
		t.Fatalf("loud open %v <= quiet open %v", lOpen, qOpen)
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
