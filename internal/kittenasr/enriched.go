package kittenasr

import (
	"regexp"
	"strings"
)

// Enriched is the structured reading of Kitten's enriched transcript. Text is
// exactly what StripMarkup produces, so the LLM sees the same clean words as
// before; the other fields are side-channel hints for emotion/prosody and are
// never sent as prompt text.
type Enriched struct {
	Text       string
	Emotions   []string
	Delivery   []string
	NonVerbals []string
	Pauses     []string
	Emphasis   []string
	Accent     string
}

var (
	// Matches both opening and closing tags with an optional value, e.g.
	// [happy], [/happy], [delivery=soft], [pause=0.5], [Accent='indian-english'].
	enrichedTagRe  = regexp.MustCompile(`\[/?[^\[\]=]+(=[^\]]*)?\]`)
	accentValueRe  = regexp.MustCompile(`(?i)^\[Accent\s*=\s*('[^']*'|"[^"]*"|[^\]]*)\]$`)
	emphasisSpanRe = regexp.MustCompile(`\({1,3}([^\(\)]+?)\){1,3}`)
)

var enrichedNonVerbals = map[string]bool{
	"breath": true, "chuckle": true, "cough": true, "cry": true, "gasp": true,
	"groan": true, "hmm": true, "laugh": true, "other_vocalization": true,
	"sigh": true, "sniff": true, "sob": true, "throat_clear": true,
	"ugh": true, "yawn": true,
}

// ParseEnriched splits an enriched Kitten transcript into clean text and its
// inline tags. Unknown tags are ignored for the side-channel but still removed
// from Text by StripMarkup, keeping the spoken words unchanged.
func ParseEnriched(raw string) Enriched {
	out := Enriched{Text: StripMarkup(raw)}
	seenEmotion := map[string]bool{}

	for _, tag := range enrichedTagRe.FindAllString(raw, -1) {
		inner := strings.TrimSuffix(strings.TrimPrefix(tag, "["), "]")
		inner = strings.TrimPrefix(inner, "/")
		name, value, hasValue := strings.Cut(inner, "=")
		name = strings.ToLower(strings.TrimSpace(name))
		value = strings.TrimSpace(value)

		switch {
		case accentValueRe.MatchString(tag):
			out.Accent = unquoteTag(value)
		case strings.HasPrefix(name, "pause"):
			out.Pauses = appendUnique(out.Pauses, inner)
		case !hasValue && enrichedNonVerbals[name]:
			out.NonVerbals = appendUnique(out.NonVerbals, name)
		case name == "delivery" || strings.HasPrefix(name, "delivery_"):
			out.Delivery = appendUnique(out.Delivery, inner)
		case name != "" && !hasValue:
			// Opening and closing spans carry the same name; record it once.
			if !seenEmotion[inner] {
				seenEmotion[inner] = true
				out.Emotions = append(out.Emotions, inner)
			}
		}
	}

	for _, m := range emphasisSpanRe.FindAllStringSubmatch(raw, -1) {
		if w := strings.TrimSpace(m[1]); w != "" {
			out.Emphasis = appendUnique(out.Emphasis, w)
		}
	}
	return out
}

func unquoteTag(s string) string {
	if len(s) >= 2 && (s[0] == '\'' && s[len(s)-1] == '\'' || s[0] == '"' && s[len(s)-1] == '"') {
		return s[1 : len(s)-1]
	}
	return s
}

func appendUnique(list []string, v string) []string {
	for _, existing := range list {
		if existing == v {
			return list
		}
	}
	return append(list, v)
}
