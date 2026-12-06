//go:build windows

// Viseme scheduling and speech envelope extraction for the native companion.
//
// The Go core publishes chat.response exactly when a sentence's audio starts
// playing and sends the sentence's PCM earlier (synthesis is prefetched). The
// renderer therefore cannot lip-sync from packet arrival time. Instead it:
//
//   - buffers each sentence's PCM into a coarse energy envelope, cutting the
//     envelope when the accumulated sample count reaches the sentence duration
//     the core reports on every chunk;
//   - starts the envelope when chat.response marks the sentence as playing;
//   - derives mouth shapes from the sentence text (the same vowel mapping the
//     browser overlay uses), and multiplies the openness by the envelope so a
//     silent pause closes the mouth.
//
// Everything here is pure Go with no Win32 calls so the timing logic is
// unit-testable without a display.
package main

import (
	"math"
	"strings"
	"unicode"
	"unicode/utf8"
)

// mouthVowels are the VRM mouth expressions the scheduler drives.
var mouthVowels = []string{"aa", "ih", "ou", "ee", "oh"}

// visemeSegment is one normalized (0..1) slice of a sentence's mouth timeline.
type visemeSegment struct {
	T0, T1 float32
	Viseme string  // "" means a pause/consonant with no vowel shape
	Open   float32 // 0..1 openness before the audio envelope is applied
}

const (
	sentencePauseScale = 1.0
	sentenceOpenScale  = 1.0
)

// visemeVowels maps Latin vowel runes to VRM mouth expressions, including the
// accented forms the browser overlay already handles.
var visemeVowels = map[rune]string{
	'a': "aa", 'e': "ee", 'i': "ih", 'o': "oh", 'u': "ou",
	'à': "aa", 'á': "aa", 'â': "aa", 'ã': "aa", 'ä': "aa", 'æ': "aa", 'å': "aa",
	'è': "ee", 'é': "ee", 'ê': "ee", 'ë': "ee",
	'ì': "ih", 'í': "ih", 'î': "ih", 'ï': "ih",
	'ò': "oh", 'ó': "oh", 'ô': "oh", 'õ': "oh", 'ö': "oh",
	'ù': "ou", 'ú': "ou", 'û': "ou", 'ü': "ou",
}

// jitterAt is a deterministic ±10% rhythm variation. The browser uses
// Math.random here; a hash keeps the native timeline reproducible (and tests
// stable) while still avoiding every sentence having identical pacing.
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

// buildVisemeSchedule converts sentence text into a normalized mouth timeline.
// It is a direct port of the browser's buildVisemeSchedule, minus prosody (the
// native path applies the measured prosody separately through the envelope).
func buildVisemeSchedule(text string) []visemeSegment {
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
		case visemeVowels[ch] != "":
			stressed := raw != ch // uppercase letters carry the stress
			weight := float32(1.5)
			if stressed {
				weight = 2.0
			}
			units = append(units, unit{viseme: visemeVowels[ch], weight: jitterAt(idx, weight), open: 1})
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
	segs := make([]visemeSegment, 0, len(units))
	var cursor float32
	for _, u := range units {
		dur := u.weight / total
		t1 := cursor + dur
		if t1 > 1 {
			t1 = 1
		}
		segs = append(segs, visemeSegment{
			T0: cursor, T1: t1, Viseme: u.viseme,
			Open: float32(math.Min(1, float64(u.open*sentenceOpenScale))),
		})
		cursor = t1
	}
	segs[len(segs)-1].T1 = 1
	return segs
}

// visemeAt returns the segment active at normalized phase [0..1].
func visemeAt(segs []visemeSegment, phase float32) *visemeSegment {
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

// estimateSpeechDuration is the fallback for a sentence whose PCM has not been
// synthesized yet: roughly one character per 75 ms, bounded to a plausible
// sentence length. It only runs when the core is slower than real time.
func estimateSpeechDuration(text string) float32 {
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

const envelopeWindowSeconds = 0.04

// lipEnvelope is one sentence's energy windows, in playback order.
type lipEnvelope struct {
	Duration float32
	Windows  []float32
}

// envelopeBuilder accumulates PCM into fixed 40 ms RMS windows for one
// sentence. The sentence boundary is detected from the reported duration: every
// chunk of a sentence repeats `duration_seconds`, and the accumulated sample
// count reaches duration*rate at the end of the sentence.
type envelopeBuilder struct {
	rate      int
	duration  float32
	expected  int
	total     int
	windowSum float64
	windowN   int
	windowCap int
	windows   []float32
}

func (b *envelopeBuilder) reset(rate int, duration float32) {
	b.rate = rate
	b.duration = duration
	b.expected = int(float64(duration)*float64(rate) + 0.5)
	b.total = 0
	b.windowSum, b.windowN = 0, 0
	b.windowCap = int(float64(rate) * envelopeWindowSeconds)
	if b.windowCap < 1 {
		b.windowCap = 1
	}
	b.windows = b.windows[:0]
}

func (b *envelopeBuilder) active() bool { return b.duration > 0 }

// add appends one chunk. It returns true when the sentence's expected sample
// count has been reached (the envelope is complete).
func (b *envelopeBuilder) add(pcm []byte, rate int, duration float32) bool {
	if len(pcm) >= 2 {
		for i := 0; i+1 < len(pcm); i += 2 {
			s := int16(uint16(pcm[i]) | uint16(pcm[i+1])<<8)
			v := float64(s) / 32768.0
			b.windowSum += v * v
			b.windowN++
			b.total++
			if b.windowN >= b.windowCap {
				b.flushWindow()
			}
		}
	}
	if b.expected <= 0 {
		return true
	}
	// Accept a slightly short final chunk (resampling / rounding).
	return b.total >= b.expected-int(rate/20)
}

func (b *envelopeBuilder) flushWindow() {
	rms := float32(0)
	if b.windowN > 0 {
		rms = float32(math.Sqrt(b.windowSum / float64(b.windowN)))
	}
	// Speech RMS is typically 0.03..0.25; scale it into 0..1.
	b.windows = append(b.windows, clamp01(rms*4.0))
	b.windowSum, b.windowN = 0, 0
}

// envelope finishes the partial window and returns the collected data.
func (b *envelopeBuilder) envelope() lipEnvelope {
	if b.windowN > 0 {
		b.flushWindow()
	}
	e := lipEnvelope{Duration: b.duration, Windows: append([]float32(nil), b.windows...)}
	b.duration = 0
	b.windows = b.windows[:0]
	return e
}

// lipSyncer turns the current sentence into mouth shapes. It is advanced once
// per render frame.
type lipSyncer struct {
	segs     []visemeSegment
	duration float32
	elapsed  float32
	active   bool
	windows  []float32
	energy   float32

	// The core publishes chat.response when a sentence starts and the PCM
	// while it plays, so the first sentence usually has no measured envelope
	// at start. awaitingEnergy marks that state; liveEnergy records that the
	// envelope is being appended chunk by chunk rather than prefetched.
	awaitingEnergy bool
	liveEnergy     bool
}

// start begins lip-sync for a sentence. env may be nil when the PCM has not
// arrived yet.
func (l *lipSyncer) start(text string, duration float32, env []float32) {
	if duration <= 0 {
		duration = estimateSpeechDuration(text)
	}
	l.segs = buildVisemeSchedule(text)
	if len(l.segs) == 0 {
		l.stop()
		return
	}
	l.duration = duration
	l.elapsed = 0
	l.windows = env
	l.energy = 0.72 // neutral starting energy for envelopes that are missing
	l.active = true
	l.awaitingEnergy = len(env) == 0
	l.liveEnergy = false
}

func (l *lipSyncer) stop() {
	l.active = false
	l.elapsed = 0
	l.segs = nil
	l.windows = nil
	l.energy = 0
	l.awaitingEnergy = false
	l.liveEnergy = false
}

// appendLive folds PCM that arrived while the sentence is already playing into
// its envelope. It returns false when the sentence was started from a
// prefetched envelope (so the chunk belongs to the next sentence) or when no
// lip-sync is active.
func (l *lipSyncer) appendLive(duration float32, windows []float32) bool {
	if !l.active {
		return false
	}
	if !l.liveEnergy && !l.awaitingEnergy {
		return false
	}
	if l.awaitingEnergy {
		// The first chunk carries the sentence's real duration, which is more
		// accurate than the text estimate used before the audio arrived.
		if duration > 0 {
			l.duration = duration
		}
		l.awaitingEnergy = false
		l.liveEnergy = true
	}
	if len(windows) > 0 {
		l.windows = append(l.windows, windows...)
	}
	return true
}

// pcmEnergyWindows converts int16 little-endian PCM into 40 ms RMS windows on
// the same scale as envelopeBuilder. A trailing partial window is dropped;
// live TTS chunks are whole multiples of the window, and dropping keeps the
// windows aligned with playback time.
func pcmEnergyWindows(pcm []byte, rate int) []float32 {
	if rate <= 0 || len(pcm) < 2 {
		return nil
	}
	cap := int(float64(rate) * envelopeWindowSeconds)
	if cap < 1 {
		cap = 1
	}
	var out []float32
	var sum float64
	n := 0
	for i := 0; i+1 < len(pcm); i += 2 {
		s := int16(uint16(pcm[i]) | uint16(pcm[i+1])<<8)
		v := float64(s) / 32768.0
		sum += v * v
		n++
		if n >= cap {
			out = append(out, clamp01(float32(math.Sqrt(sum/float64(n)))*4.0))
			sum, n = 0, 0
		}
	}
	return out
}

// update advances the timeline and returns the mouth expression and openness.
func (l *lipSyncer) update(dt float32) (string, float32) {
	if !l.active || l.duration <= 0 {
		return "", 0
	}
	l.elapsed += dt
	if l.elapsed >= l.duration {
		l.stop()
		return "", 0
	}
	phase := l.elapsed / l.duration
	seg := visemeAt(l.segs, phase)
	if seg == nil {
		return "", 0
	}
	target := l.energy
	if len(l.windows) > 0 {
		// Index by playback time, not by the number of windows received so
		// far: live chunks extend the slice while the sentence is already
		// playing, so a fraction of the total would lag behind the voice.
		idx := int(l.elapsed / envelopeWindowSeconds)
		if idx >= len(l.windows) {
			idx = len(l.windows) - 1
		}
		if idx < 0 {
			idx = 0
		}
		target = l.windows[idx]
	}
	// Fast attack, slower release: mouths open quickly and close gently.
	rate := float32(0.06)
	if target > l.energy {
		rate = 0.03
	}
	k := float32(1 - math.Exp(-float64(dt)/float64(rate)))
	l.energy += (target - l.energy) * k
	open := seg.Open * (0.3 + 0.7*l.energy)
	if open <= 0.01 {
		return "", 0
	}
	if seg.Viseme == "" {
		// A consonant or pause with audible energy still parts the lips a
		// little; use the neutral vowel so the mouth is not rigid.
		return "aa", open * 0.5
	}
	return seg.Viseme, open
}
