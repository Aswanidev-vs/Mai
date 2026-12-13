package vrmanim

// Lipsync schedule/envelope primitives shared by the native renderer (and
// available to any future renderer): text → normalized mouth timeline, and
// PCM → coarse RMS energy envelope. Ported from native/lipsync.go, which
// keeps only the renderer-coupled lipSyncer state machine on top.

import (
	"math"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Segment is one normalized (0..1) slice of a sentence's mouth timeline.
type Segment struct {
	T0, T1 float32
	Viseme string  // "" means a pause/consonant with no vowel shape
	Open   float32 // 0..1 openness before the audio envelope is applied
}

const (
	sentencePauseScale = 1.0
	sentenceOpenScale  = 1.0
)

// VowelRunes maps Latin vowel runes to VRM mouth expressions, including the
// accented forms.
var VowelRunes = map[rune]string{
	'a': "aa", 'e': "ee", 'i': "ih", 'o': "oh", 'u': "ou",
	'à': "aa", 'á': "aa", 'â': "aa", 'ã': "aa", 'ä': "aa", 'æ': "aa", 'å': "aa",
	'è': "ee", 'é': "ee", 'ê': "ee", 'ë': "ee",
	'ì': "ih", 'í': "ih", 'î': "ih", 'ï': "ih",
	'ò': "oh", 'ó': "oh", 'ô': "oh", 'õ': "oh", 'ö': "oh",
	'ù': "ou", 'ú': "ou", 'û': "ou", 'ü': "ou",
}

func jitterAt(i int, v float32) float32 {
	h := uint32(i+1) * 2654435761
	f := float32(h%1000)/500 - 1 // -1..1
	return v * (1 + 0.1*f)
}

func isCJK(r rune) bool {
	return (r >= 0x4E00 && r <= 0x9FFF) ||
		(r >= 0x3400 && r <= 0x4DBF) ||
		(r >= 0xF900 && r <= 0xFAFF)
}

func isSentenceEnd(r rune) bool {
	return strings.ContainsRune(".!?。！？", r)
}

func isClauseEnd(r rune) bool {
	return strings.ContainsRune(",;:—、；：", r)
}

// BuildSchedule converts sentence text into a normalized mouth timeline.
func BuildSchedule(text string) []Segment {
	if text == "" {
		return nil
	}
	type unit struct {
		viseme string
		weight float32
		open   float32
	}
	var units []unit
	prevSpace := false
	idx := 0
	for len(text) > 0 {
		r, size := utf8.DecodeRuneInString(text)
		text = text[size:]
		raw := r
		ch := unicode.ToLower(r)

		if unicode.IsSpace(ch) {
			if !prevSpace {
				units = append(units, unit{weight: jitterAt(idx, 0.4*sentencePauseScale)})
				idx++
			}
			prevSpace = true
			continue
		}
		prevSpace = false

		switch {
		case isSentenceEnd(raw):
			// Collapse an ellipsis into one breath point.
			if raw == '.' {
				for strings.HasPrefix(text, ".") {
					text = text[1:]
				}
			}
			units = append(units, unit{weight: jitterAt(idx, 1.8*sentencePauseScale)})
			idx++
		case isClauseEnd(raw):
			units = append(units, unit{weight: jitterAt(idx, 0.9*sentencePauseScale)})
			idx++
		case VowelRunes[ch] != "":
			stressed := raw != ch // uppercase letters carry the stress
			weight := float32(1.5)
			if stressed {
				weight = 2.0
			}
			units = append(units, unit{viseme: VowelRunes[ch], weight: jitterAt(idx, weight), open: 1})
			idx++
		case isCJK(raw):
			units = append(units, unit{viseme: "aa", weight: jitterAt(idx, 1.4), open: 1})
			idx++
		case unicode.IsDigit(raw):
			units = append(units, unit{viseme: "oh", weight: jitterAt(idx, 1.2), open: 0.8})
			idx++
		default:
			units = append(units, unit{weight: jitterAt(idx, 0.9), open: 0.15})
			idx++
		}
	}
	if len(units) == 0 {
		return nil
	}
	var total float32
	for _, u := range units {
		total += u.weight
	}
	if total <= 0 {
		return nil
	}
	segs := make([]Segment, 0, len(units))
	var cursor float32
	for _, u := range units {
		dur := u.weight / total
		t1 := cursor + dur
		if t1 > 1 {
			t1 = 1
		}
		segs = append(segs, Segment{
			T0: cursor, T1: t1, Viseme: u.viseme,
			Open: float32(math.Min(1, float64(u.open*sentenceOpenScale))),
		})
		cursor = t1
	}
	segs[len(segs)-1].T1 = 1
	return segs
}

// VisemeAt returns the segment active at normalized phase [0..1].
func VisemeAt(segs []Segment, phase float32) *Segment {
	if len(segs) == 0 {
		return nil
	}
	if phase < 0 {
		phase = 0
	} else if phase > 1 {
		phase = 1
	}
	for i := range segs {
		if phase >= segs[i].T0 && phase < segs[i].T1 {
			return &segs[i]
		}
	}
	return &segs[len(segs)-1]
}

// EstimateDuration is the fallback for a sentence whose PCM has not been
// synthesized yet: roughly one character per 75 ms, bounded.
func EstimateDuration(text string) float32 {
	n := float32(utf8.RuneCountInString(text))
	d := n * 0.075
	if d < 0.5 {
		d = 0.5
	}
	if d > 6.0 {
		d = 6.0
	}
	return d
}

// EnvelopeWindowSeconds is the RMS envelope window size (40 ms).
const EnvelopeWindowSeconds = 0.04

// EnvelopeSeconds is the duration one window slice actually spans. Every
// consumer indexes windows by playback time, so the only self-consistent
// total duration for an envelope is len(windows)*windowSeconds.
func EnvelopeSeconds(windows []float32) float32 {
	return float32(len(windows)) / 25.0
}

// PCMEnergyWindows reduces s16 PCM to 40 ms RMS windows scaled into 0..1
// (speech RMS is typically 0.03..0.25; ×4 maps it onto the range). A trailing
// partial window is dropped.
func PCMEnergyWindows(pcm []byte, rate int) []float32 {
	if rate <= 0 || len(pcm) < 2 {
		return nil
	}
	capN := int(float64(rate) * EnvelopeWindowSeconds)
	if capN < 1 {
		capN = 1
	}
	var out []float32
	var sum float64
	n := 0
	for i := 0; i+1 < len(pcm); i += 2 {
		s := int16(uint16(pcm[i]) | uint16(pcm[i+1])<<8)
		v := float64(s) / 32768.0
		sum += v * v
		n++
		if n >= capN {
			out = append(out, Clamp01(float32(math.Sqrt(sum/float64(n)))*4.0))
			sum, n = 0, 0
		}
	}
	return out
}
