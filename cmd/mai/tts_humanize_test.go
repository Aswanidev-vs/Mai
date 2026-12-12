package main

import (
	"math"
	"testing"
)

func TestHumanizeFactorBounds(t *testing.T) {
	for seq := int64(-5); seq < 500; seq++ {
		for idx := int64(0); idx < 40; idx++ {
			speedFactor, pitchFactor := humanizeFactors(seq, idx)

			if speedFactor < 1-humanizeSpeedSpread || speedFactor > 1+humanizeSpeedSpread {
				t.Fatalf("speed factor seq=%d idx=%d: %v outside ±%.3f", seq, idx, speedFactor, humanizeSpeedSpread)
			}
			if pitchFactor < 1-humanizePitchSpread || pitchFactor > 1+humanizePitchSpread {
				t.Fatalf("pitch factor seq=%d idx=%d: %v outside ±%.3f", seq, idx, pitchFactor, humanizePitchSpread)
			}
		}
	}
}

func TestHumanizeDeterministic(t *testing.T) {
	for _, tc := range []struct{ seq, idx int64 }{
		{0, 0}, {1, 0}, {42, 7}, {-3, 2}, {9999, 123},
	} {
		s1, p1 := humanizeFactors(tc.seq, tc.idx)
		for i := 0; i < 10; i++ {
			s2, p2 := humanizeFactors(tc.seq, tc.idx)
			if s2 != s1 || p2 != p1 {
				t.Fatalf("seq=%d idx=%d: call %d gave (%v, %v), want (%v, %v) — jitter must be deterministic",
					tc.seq, tc.idx, i, s2, p2, s1, p1)
			}
		}
	}
}

// TestHumanizeVariesBySentenceAndTurn guards the point of the feature: factors
// must actually move from sentence to sentence (and turn to turn), not sit at
// one constant offset.
func TestHumanizeVariesBySentenceAndTurn(t *testing.T) {
	seenSpeed := make(map[float64]bool)
	for idx := int64(0); idx < 50; idx++ {
		s, _ := humanizeFactors(7, idx)
		seenSpeed[s] = true
	}
	if len(seenSpeed) < 40 {
		t.Fatalf("speed factor took only %d distinct values over 50 sentences of one turn, want near-all distinct", len(seenSpeed))
	}

	seenByTurn := make(map[float64]bool)
	for seq := int64(0); seq < 50; seq++ {
		s, _ := humanizeFactors(seq, 0)
		seenByTurn[s] = true
	}
	if len(seenByTurn) < 40 {
		t.Fatalf("speed factor took only %d distinct values over 50 turns at sentence 0, want near-all distinct", len(seenByTurn))
	}

	// Speed and pitch use different salts, so they must not move in lockstep.
	locked := true
	for idx := int64(0); idx < 20; idx++ {
		s, p := humanizeFactors(3, idx)
		if math.Abs((s-1)/humanizeSpeedSpread-(p-1)/humanizePitchSpread) > 1e-9 {
			locked = false
			break
		}
	}
	if locked {
		t.Fatal("speed and pitch jitter move in lockstep; they should be decorrelated")
	}
}

func TestApplyHumanizeDisabledIsExactLegacy(t *testing.T) {
	speed, pitch := applyHumanize(1.15, 1.05, 42, 3, false, true)
	if speed != 1.15 || pitch != 1.05 {
		t.Fatalf("disabled humanize = (speed=%v, pitch=%v), want exact (1.15, 1.05)", speed, pitch)
	}
}

func TestApplyHumanizePitchGate(t *testing.T) {
	// Pitch shaping off: pitch passes through untouched even while speed jitters.
	speed, pitch := applyHumanize(1.0, 1.05, 42, 3, true, false)
	if pitch != 1.05 {
		t.Fatalf("pitch = %v with pitch shaping off, want exact 1.05", pitch)
	}
	if speed < 0.975 || speed > 1.025 {
		t.Fatalf("speed = %v, want within ±2.5%% of 1.0", speed)
	}

	// Pitch shaping on: pitch jitters within ±1.5%.
	_, pitch = applyHumanize(1.0, 1.0, 42, 3, true, true)
	if pitch < 0.985 || pitch > 1.015 {
		t.Fatalf("pitch = %v, want within ±1.5%% of 1.0", pitch)
	}
}

func TestApplyHumanizeBoundsAndClamp(t *testing.T) {
	for seq := int64(0); seq < 200; seq++ {
		speed, pitch := applyHumanize(1.9, 1.9, seq, 0, true, true)
		if speed < 0.5 || speed > 2.0 || pitch < 0.5 || pitch > 2.0 {
			t.Fatalf("seq=%d: (speed=%v, pitch=%v) escaped the [0.5, 2.0] clamp", seq, speed, pitch)
		}
		if float64(speed) < 1.9*(1-humanizeSpeedSpread)-1e-6 || float64(speed) > 1.9*(1+humanizeSpeedSpread)+1e-6 {
			t.Fatalf("seq=%d: speed %v outside ±2.5%% of 1.9", seq, speed)
		}
	}

	// Non-positive inputs are left alone (callers default speed/pitch first).
	speed, pitch := applyHumanize(0, 0, 1, 1, true, true)
	if speed != 0 || pitch != 0 {
		t.Fatalf("zero inputs became (%v, %v), want left alone", speed, pitch)
	}
}
