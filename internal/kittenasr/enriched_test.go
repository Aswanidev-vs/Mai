package kittenasr

import (
	"reflect"
	"strings"
	"testing"
)

func TestParseEnriched(t *testing.T) {
	raw := "[happy] Hey ((really)), [pause=0.4] I [laugh] said so! [/happy] [delivery=soft] [Accent='indian-english']"
	got := ParseEnriched(raw)
	wantText := StripMarkup(raw)
	if got.Text != wantText {
		t.Fatalf("Text = %q, want StripMarkup = %q", got.Text, wantText)
	}
	if !reflect.DeepEqual(got.Emotions, []string{"happy"}) {
		t.Fatalf("Emotions = %v, want [happy]", got.Emotions)
	}
	if !reflect.DeepEqual(got.Delivery, []string{"delivery=soft"}) {
		t.Fatalf("Delivery = %v, want [delivery=soft]", got.Delivery)
	}
	if !reflect.DeepEqual(got.NonVerbals, []string{"laugh"}) {
		t.Fatalf("NonVerbals = %v, want [laugh]", got.NonVerbals)
	}
	if !reflect.DeepEqual(got.Pauses, []string{"pause=0.4"}) {
		t.Fatalf("Pauses = %v, want [pause=0.4]", got.Pauses)
	}
	if !reflect.DeepEqual(got.Emphasis, []string{"really"}) {
		t.Fatalf("Emphasis = %v, want [really]", got.Emphasis)
	}
	if got.Accent != "indian-english" {
		t.Fatalf("Accent = %q, want indian-english", got.Accent)
	}
}

func TestParseEnriched_EdgeCases(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{"empty", "", ""},
		{"plain", "Hello, world.", "Hello, world."},
		{"unclosed tag", "[happy I said hello", "[happy I said hello"},
		{"unknown tag", "[unknown] hello [/unknown]", "hello"},
		{"accent double quotes", `hi [Accent="british-english"]`, "hi"},
		{"unicode", "[sad] എന്താണ് സംഭവിച്ചത്? ((അതെ))", "എന്താണ് സംഭവിച്ചത്? അതെ"},
		{"nested emphasis", "((((very)))) good", "very good"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ParseEnriched(tc.raw)
			if got.Text != tc.want {
				t.Fatalf("Text = %q, want %q", got.Text, tc.want)
			}
			if got.Text != StripMarkup(tc.raw) {
				t.Fatalf("Text diverged from StripMarkup: %q vs %q", got.Text, StripMarkup(tc.raw))
			}
		})
	}

	// A large malformed input must terminate cleanly with bounded work.
	huge := strings.Repeat("[bad", 5000) + "ok"
	if got := ParseEnriched(huge); got.Text != StripMarkup(huge) || !strings.HasSuffix(got.Text, "ok") {
		t.Fatalf("huge malformed input: Text diverged from StripMarkup or lost ok")
	}
}
