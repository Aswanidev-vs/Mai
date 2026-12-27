package main

import (
	"testing"

	"github.com/user/mai/internal/kittenasr"
	"github.com/user/mai/internal/personality"
)

func TestKittenEmotionState(t *testing.T) {
	cases := []struct {
		name string
		enr  kittenasr.Enriched
		want personality.EmotionType
		conf float64
	}{
		{"no tags", kittenasr.Enriched{}, personality.EmotionNeutral, 0},
		{"unknown tags", kittenasr.Enriched{Emotions: []string{"unknown"}}, personality.EmotionNeutral, 0},
		{"happy", kittenasr.Enriched{Emotions: []string{"happy"}}, personality.EmotionHappy, 0.65},
		{"happy plus laugh", kittenasr.Enriched{Emotions: []string{"happy"}, NonVerbals: []string{"laugh"}}, personality.EmotionHappy, 0.75},
		{"soft delivery", kittenasr.Enriched{Delivery: []string{"delivery=soft"}}, personality.EmotionCalm, 0.65},
		{"sigh", kittenasr.Enriched{NonVerbals: []string{"sigh"}}, personality.EmotionSad, 0.65},
		{"frustrated", kittenasr.Enriched{Emotions: []string{"frustrated"}}, personality.EmotionFrustrated, 0.65},
		{"many tags capped", kittenasr.Enriched{Emotions: []string{"happy", "excited"}, NonVerbals: []string{"laugh", "chuckle"}}, personality.EmotionExcited, 0.85},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := kittenEmotionState(tc.enr)
			if got.Type != tc.want {
				t.Fatalf("Type = %q, want %q", got.Type, tc.want)
			}
			if got.Confidence != tc.conf {
				t.Fatalf("Confidence = %.2f, want %.2f", got.Confidence, tc.conf)
			}
			if got.Source != "kitten-asr" {
				t.Fatalf("Source = %q, want kitten-asr", got.Source)
			}
		})
	}
}
