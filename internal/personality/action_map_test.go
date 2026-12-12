package personality

import (
	"math"
	"testing"
)

func TestActionForEmotion(t *testing.T) {
	tests := []struct {
		name      string
		emotion   EmotionType
		intensity float64
		want      string
	}{
		{name: "excited strong claps", emotion: EmotionExcited, intensity: 0.9, want: "clap"},
		{name: "excited at threshold claps", emotion: EmotionExcited, intensity: ExcitedClapThreshold, want: "clap"},
		{name: "excited below threshold expression only", emotion: EmotionExcited, intensity: 0.64, want: ""},
		{name: "excited mild expression only", emotion: EmotionExcited, intensity: 0.4, want: ""},
		{name: "happy strong waves", emotion: EmotionHappy, intensity: 0.95, want: "wave"},
		{name: "happy at threshold waves", emotion: EmotionHappy, intensity: HappyWaveThreshold, want: "wave"},
		{name: "happy below threshold expression only", emotion: EmotionHappy, intensity: 0.79, want: ""},
		{name: "happy mild expression only", emotion: EmotionHappy, intensity: 0.5, want: ""},

		{name: "neutral never acts", emotion: EmotionNeutral, intensity: 1.0, want: ""},
		{name: "sad never acts", emotion: EmotionSad, intensity: 1.0, want: ""},
		{name: "stressed never acts", emotion: EmotionStressed, intensity: 1.0, want: ""},
		{name: "frustrated never acts", emotion: EmotionFrustrated, intensity: 1.0, want: ""},
		{name: "calm never acts", emotion: EmotionCalm, intensity: 1.0, want: ""},

		// Labels the detector does not produce but renderers may carry. All are
		// expression-only by design (see ActionForEmotion).
		{name: "surprised expression only", emotion: EmotionType("surprised"), intensity: 1.0, want: ""},
		{name: "shock expression only", emotion: EmotionType("shock"), intensity: 1.0, want: ""},
		{name: "shy expression only", emotion: EmotionType("shy"), intensity: 1.0, want: ""},
		{name: "touched expression only", emotion: EmotionType("touched"), intensity: 1.0, want: ""},
		{name: "unknown expression only", emotion: EmotionType("sleepy"), intensity: 1.0, want: ""},
		{name: "empty expression only", emotion: EmotionType(""), intensity: 1.0, want: ""},

		{name: "label case is normalised", emotion: EmotionType("EXCITED"), intensity: 0.9, want: "clap"},
		{name: "label whitespace is normalised", emotion: EmotionType(" happy "), intensity: 0.9, want: "wave"},

		{name: "nan intensity never acts", emotion: EmotionExcited, intensity: math.NaN(), want: ""},
		{name: "negative intensity never acts", emotion: EmotionExcited, intensity: -1, want: ""},
		{name: "zero intensity never acts", emotion: EmotionHappy, intensity: 0, want: ""},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := ActionForEmotion(tc.emotion, tc.intensity); got != tc.want {
				t.Fatalf("ActionForEmotion(%q, %v) = %q, want %q", tc.emotion, tc.intensity, got, tc.want)
			}
		})
	}
}

func TestActionForEmotionState(t *testing.T) {
	state := EmotionState{Type: EmotionExcited, Confidence: 0.9}
	if got := ActionForEmotionState(state); got != "clap" {
		t.Fatalf("ActionForEmotionState(excited 0.9) = %q, want clap", got)
	}

	state = EmotionState{Type: EmotionHappy, Confidence: 0.5}
	if got := ActionForEmotionState(state); got != "" {
		t.Fatalf("ActionForEmotionState(happy 0.5) = %q, want expression only", got)
	}
}

func TestIsCompanionAction(t *testing.T) {
	for _, action := range []string{
		"jump", "spin", "backflip", "wave", "clap", "walk", "run", "bow", "dance",
		"Jump", " wave ",
	} {
		if !IsCompanionAction(action) {
			t.Fatalf("IsCompanionAction(%q) = false, want true", action)
		}
	}
	for _, action := range []string{"", "flip", "twirl", "fly", "crying", "smile"} {
		if IsCompanionAction(action) {
			t.Fatalf("IsCompanionAction(%q) = true, want false", action)
		}
	}
}

// TestActionForEmotionDeterministic pins the pure-function contract: repeated
// calls with the same inputs always agree (no time- or state-based "occasionally").
func TestActionForEmotionDeterministic(t *testing.T) {
	first := ActionForEmotion(EmotionHappy, 0.9)
	for i := 0; i < 100; i++ {
		if got := ActionForEmotion(EmotionHappy, 0.9); got != first {
			t.Fatalf("call %d: ActionForEmotion(happy, 0.9) = %q, want %q (deterministic)", i, got, first)
		}
	}
}
