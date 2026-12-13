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

	"github.com/user/mai/internal/vrmanim"
)

// mouthVowels are the VRM mouth expressions the scheduler drives.
var mouthVowels = []string{"aa", "ih", "ou", "ee", "oh"}

// visemeSegment is the shared vrmanim schedule segment (see
// internal/vrmanim/lipsync.go for the builder/envelope implementation).
type visemeSegment = vrmanim.Segment

// buildVisemeSchedule converts sentence text into a normalized mouth timeline.
func buildVisemeSchedule(text string) []visemeSegment {
	return vrmanim.BuildSchedule(text)
}

// visemeAt returns the segment active at normalized phase [0..1].
func visemeAt(segs []visemeSegment, phase float32) *visemeSegment {
	return vrmanim.VisemeAt(segs, phase)
}

// estimateSpeechDuration is the fallback for a sentence whose PCM has not been
// synthesized yet: roughly one character per 75 ms, bounded to a plausible
// sentence length. It only runs when the core is slower than real time.
func estimateSpeechDuration(text string) float32 {
	return vrmanim.EstimateDuration(text)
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

// envelopeSeconds is the duration one window slice actually spans. Every
// consumer indexes windows by playback time, so the only self-consistent
// total duration for an envelope is len(windows)*windowSeconds — using the
// core-reported duration instead let the schedule phase (elapsed/duration)
// and the window index (elapsed/windowSeconds) disagree whenever the two
// differed by rounding, a short final chunk, or a flushed partial window.
func envelopeSeconds(windows []float32) float32 {
	return vrmanim.EnvelopeSeconds(windows)
}

// envelope finishes the partial window and returns the collected data. The
// returned Duration is the window-count duration (see envelopeSeconds),
// not the reported sentence duration the builder was opened with; the
// builder itself is then fully reset so nothing leaks into the next
// sentence if envelope() is reached without an intervening reset().
func (b *envelopeBuilder) envelope() lipEnvelope {
	if b.windowN > 0 {
		b.flushWindow()
	}
	e := lipEnvelope{Duration: envelopeSeconds(b.windows), Windows: append([]float32(nil), b.windows...)}
	b.rate, b.duration, b.expected, b.total = 0, 0, 0, 0
	b.windowSum, b.windowN, b.windowCap = 0, 0, 0
	b.windows = b.windows[:0]
	return e
}

// Mouth smoothing time constants. Attack ~30 ms: lips open essentially
// with the sound. Release ~120 ms: lips close gently and do not chatter
// between 40 ms envelope windows. These are the taus of the exponential
// follower in update, so "settled" means ~3 tau.
const (
	lipAttackSeconds  = 0.030
	lipReleaseSeconds = 0.120
	// lipFallbackEnergy is the assumed loudness only when no measured
	// envelope exists at all (text-only path, or before the first live
	// chunk). Once real windows are present the envelope alone drives
	// openness — there is intentionally no floor under it.
	lipFallbackEnergy = 0.72
)

// lipSyncer turns the current sentence into mouth shapes. It is advanced once
// per render frame.
type lipSyncer struct {
	segs     []visemeSegment
	duration float32 // authoritative utterance total; see start/appendLive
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

	// Partial-window carry for pcmWindows: RMS accumulation across chunk
	// boundaries so window slots never drift against playback time when a
	// chunk is not a whole number of 40 ms windows.
	pendingSum  float64
	pendingN    int
	pendingRate int
}

// reset clears every field, including duration and the PCM carry. (The old
// stop left duration set, so a stopped syncer still reported the previous
// sentence's length.)
func (l *lipSyncer) reset() {
	l.segs = nil
	l.duration = 0
	l.elapsed = 0
	l.active = false
	l.windows = nil
	l.energy = 0
	l.awaitingEnergy = false
	l.liveEnergy = false
	l.pendingSum = 0
	l.pendingN = 0
	l.pendingRate = 0
}

// start begins lip-sync for a sentence. env may be nil when the PCM has not
// arrived yet. When env is present it is the whole utterance, and its
// window count — not the caller's duration figure — sets the total: the
// schedule (normalized 0..1) is then stretched over exactly the audio the
// envelope will index, so the last viseme ends when the last window does.
func (l *lipSyncer) start(text string, duration float32, env []float32) {
	l.reset()
	l.segs = buildVisemeSchedule(text)
	if len(l.segs) == 0 {
		return
	}
	l.active = true
	if len(env) > 0 {
		l.windows = append([]float32(nil), env...)
		l.duration = envelopeSeconds(l.windows)
		l.energy = l.windows[0]
	} else {
		if duration <= 0 {
			duration = estimateSpeechDuration(text)
		}
		l.duration = duration
		l.energy = lipFallbackEnergy
	}
	l.awaitingEnergy = len(env) == 0
}

// stop ends lip-sync for the current sentence and closes the mouth: every
// field is cleared, so a following start cannot inherit duration, windows,
// energy, or a half-accumulated PCM window from this sentence.
func (l *lipSyncer) stop() {
	l.reset()
}

// acceptsLive reports whether a PCM chunk belongs to the sentence currently
// playing (started without an envelope, or already receiving live chunks).
// Callers check this before converting PCM so a prefetched sentence's
// chunks are collected for the next sentence instead of being folded into
// this one's window carry.
func (l *lipSyncer) acceptsLive() bool {
	return l.active && (l.liveEnergy || l.awaitingEnergy)
}

// appendLive folds PCM that arrived while the sentence is already playing into
// its envelope. It returns false when the sentence was started from a
// prefetched envelope (so the chunk belongs to the next sentence) or when no
// lip-sync is active.
func (l *lipSyncer) appendLive(duration float32, windows []float32) bool {
	if !l.acceptsLive() {
		return false
	}
	if l.awaitingEnergy {
		// The first chunk carries the sentence's real duration, which is
		// more accurate than the text estimate used before the audio
		// arrived. Preserve the fraction already played under the estimate
		// instead of keeping elapsed and jumping the schedule phase when
		// duration changes underneath it.
		if duration > 0 {
			if l.duration > 0 {
				l.elapsed = l.elapsed / l.duration * duration
			}
			l.duration = duration
		}
		l.awaitingEnergy = false
		l.liveEnergy = true
	}
	if len(windows) > 0 {
		l.windows = append(l.windows, windows...)
	}
	// Once the received windows span the reported total, they are the
	// authoritative total (see start): trim any overshoot from a flushed
	// final partial window and align duration to the window count.
	if l.duration > 0 {
		expected := int(float64(l.duration)/envelopeWindowSeconds + 0.5)
		if expected > 0 && len(l.windows) >= expected {
			l.windows = l.windows[:expected]
			l.duration = envelopeSeconds(l.windows)
		}
	}
	return true
}

// pcmWindows converts int16 little-endian PCM into 40 ms RMS windows on the
// same scale as envelopeBuilder, carrying a trailing partial window into
// the next chunk. Live TTS chunks are not guaranteed to be whole multiples
// of the window (e.g. 1024 samples at 22.05 kHz), and dropping the
// remainder per chunk — as the stateless converter did — made the windows
// drift ever further behind playback time over a long sentence.
func (l *lipSyncer) pcmWindows(pcm []byte, rate int) []float32 {
	if rate <= 0 || len(pcm) < 2 {
		return nil
	}
	if l.pendingRate != 0 && rate != l.pendingRate && l.pendingN > 0 {
		l.flushPending()
	}
	l.pendingRate = rate
	capN := int(float64(rate) * envelopeWindowSeconds)
	if capN < 1 {
		capN = 1
	}
	var out []float32
	for i := 0; i+1 < len(pcm); i += 2 {
		s := int16(uint16(pcm[i]) | uint16(pcm[i+1])<<8)
		v := float64(s) / 32768.0
		l.pendingSum += v * v
		l.pendingN++
		if l.pendingN >= capN {
			out = append(out, clamp01(float32(math.Sqrt(l.pendingSum/float64(l.pendingN)))*4.0))
			l.pendingSum, l.pendingN = 0, 0
		}
	}
	return out
}

// flushPending appends any half-accumulated window to the live envelope as
// the final slot, so a sentence whose last chunk ends mid-window still
// ends with a window for its tail instead of losing it.
func (l *lipSyncer) flushPending() {
	if l.pendingN <= 0 {
		return
	}
	l.windows = append(l.windows, clamp01(float32(math.Sqrt(l.pendingSum/float64(l.pendingN)))*4.0))
	l.pendingSum, l.pendingN = 0, 0
}

// finishLive flushes the partial window at end of sentence. Callers invoke
// it before stop() on the terminating chunk.
func (l *lipSyncer) finishLive() {
	if l.liveEnergy {
		l.flushPending()
		if l.duration > 0 {
			expected := int(float64(l.duration)/envelopeWindowSeconds + 0.5)
			if expected > 0 && len(l.windows) > expected {
				l.windows = l.windows[:expected]
			}
			if len(l.windows) > 0 {
				l.duration = envelopeSeconds(l.windows)
			}
		}
	}
}

// pcmEnergyWindows converts int16 little-endian PCM into 40 ms RMS windows
// on the same scale as envelopeBuilder, statelessly. A trailing partial
// window is dropped, so the live path uses lipSyncer.pcmWindows (which
// carries the remainder across chunks) instead; this remains for one-shot
// conversions where alignment across chunks does not matter.
func pcmEnergyWindows(pcm []byte, rate int) []float32 {
	return vrmanim.PCMEnergyWindows(pcm, rate)
}

// update advances the timeline and returns the mouth expression and openness.
//
// Division of labour: the envelope window at the consumed-audio position
// drives HOW OPEN the mouth is (through the attack/release follower), and
// the viseme segment at the same position only selects WHICH shape. There
// is no openness floor: silence in the envelope closes even an 'aa'.
func (l *lipSyncer) update(dt float32) (string, float32) {
	if !l.active || l.duration <= 0 {
		return "", 0
	}
	if dt < 0 {
		dt = 0
	}
	l.elapsed += dt
	// Anchor to consumed audio. A complete (prefetched) envelope has
	// duration == len(windows)*windowSeconds by construction, so elapsed
	// and the window index already agree. A live envelope may lag the
	// render clock (chunk gaps, device buffering): never let the schedule
	// run past the audio actually received — stall elapsed at the received
	// frontier instead of racing to the end of the sentence on wall-clock
	// time, and let the energy target fall to silence for the missing slot
	// rather than clamping to (and holding) the last loud window.
	if l.liveEnergy && len(l.windows) > 0 {
		if consumed := envelopeSeconds(l.windows); l.elapsed > consumed {
			l.elapsed = consumed
		}
	}
	if l.elapsed >= l.duration {
		l.stop()
		return "", 0
	}
	// Phase from the consumed window position. For a complete envelope
	// this is (windowIndex + fraction)/len(windows), identical to
	// elapsed/duration precisely because start aligned the two; writing it
	// via the index keeps the schedule glued to the envelope even if a
	// caller handed start a mismatched duration.
	phase := l.elapsed / l.duration
	if len(l.windows) > 0 && !l.liveEnergy {
		phase = l.elapsed / envelopeSeconds(l.windows)
	}
	seg := visemeAt(l.segs, phase)
	if seg == nil {
		return "", 0
	}
	target := l.energy
	if len(l.windows) > 0 {
		// Index by playback time, not by the number of windows received so
		// far: live chunks extend the slice while the sentence is already
		// playing, so a fraction of the total would lag behind the voice.
		// Interpolate across the window boundary so loudness does not step
		// every 40 ms underneath the smoothing follower.
		pos := l.elapsed / envelopeWindowSeconds
		idx := int(pos)
		if idx >= len(l.windows) {
			// Starved (live) or past the final slot: no measured audio for
			// this slot, so target silence and let the release follower
			// close the mouth instead of holding the last window open.
			target = 0
		} else if idx < 0 {
			target = l.windows[0]
		} else {
			target = l.windows[idx]
			if frac := pos - float32(idx); frac > 0 && idx+1 < len(l.windows) {
				target += (l.windows[idx+1] - target) * frac
			}
		}
	}
	// Fast attack (~30 ms), slower release (~120 ms): mouths open quickly
	// and close gently. The follower tau switches on direction, per frame.
	tau := lipReleaseSeconds
	if target > l.energy {
		tau = lipAttackSeconds
	}
	k := float32(1 - math.Exp(-float64(dt)/float64(tau)))
	l.energy += (target - l.energy) * k
	if l.energy < 0 {
		l.energy = 0
	} else if l.energy > 1 {
		l.energy = 1
	}
	open := seg.Open * l.energy
	if open <= 0.01 {
		return "", 0
	}
	if seg.Viseme == "" {
		// A consonant with audible energy still parts the lips a little;
		// use the neutral vowel so the mouth is not rigid. Pauses have
		// seg.Open == 0 and already returned closed above.
		return "aa", open * 0.5
	}
	return seg.Viseme, open
}
