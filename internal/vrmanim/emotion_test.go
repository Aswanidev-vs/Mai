package vrmanim

import (
	"os"
	"strings"
	"testing"
)

// TestEmotionSpecInSync fails when the generated browser table in
// utils.js drifts from the Go source of truth. Regenerate with:
//
//	go run ./cmd/emotiongen
func TestEmotionSpecInSync(t *testing.T) {
	data, err := os.ReadFile("../../internal/server/static/js/utils.js")
	if err != nil {
		t.Skipf("utils.js not found: %v", err)
	}
	src := string(data)
	const begin = "// === BEGIN GENERATED EMOTION_SPEC"
	const end = "// === END GENERATED EMOTION_SPEC ==="
	bi := strings.Index(src, begin)
	ei := strings.Index(src, end)
	if bi < 0 || ei < 0 {
		t.Fatal("GENERATED markers missing in utils.js")
	}
	block := src[bi+strings.Index(src[bi:], "\n")+1 : ei]
	block = strings.TrimSpace(block)
	want := strings.TrimSpace(GenerateEmotionSpecJS())
	if block != want {
		t.Fatalf("utils.js emotion spec is stale; run `go run ./cmd/emotiongen`\ngot:\n%s\nwant:\n%s", block, want)
	}
}

func TestEmotionSpecWeightsValid(t *testing.T) {
	known := map[string]bool{
		"happy": true, "angry": true, "sad": true, "relaxed": true,
		"surprised": true, "aa": true, "ih": true, "ou": true, "ee": true,
		"oh": true, "blink": true, "blinkLeft": true, "blinkRight": true,
		"neutral": true,
	}
	for name, s := range EmotionSpecs {
		for w, v := range s.Weights {
			if !known[w] {
				t.Errorf("emotion %s names unknown preset %q (mai.vrm has no such preset)", name, w)
			}
			if v < 0 || v > 1 {
				t.Errorf("emotion %s weight %s=%v out of [0,1]", name, w, v)
			}
		}
		if s.BlinkSuppress < 0 || s.BlinkSuppress > 1 || s.Squint < 0 || s.Squint > 1 {
			t.Errorf("emotion %s blinkSuppress/squint out of [0,1]", name)
		}
	}
	for alias, canon := range EmotionAliases {
		if _, ok := EmotionSpecs[canon]; !ok {
			t.Errorf("alias %q points at unknown emotion %q", alias, canon)
		}
	}
	if got := CanonicalEmotion("Blushing"); got != "shy" {
		t.Errorf("CanonicalEmotion(Blushing) = %q, want shy", got)
	}
	if got := CanonicalEmotion("nonsense"); got != "neutral" {
		t.Errorf("CanonicalEmotion(nonsense) = %q, want neutral", got)
	}
}
