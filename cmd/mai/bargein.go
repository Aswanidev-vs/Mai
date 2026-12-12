package main

// bargeCandidateMaxSamples caps the barge-in candidate buffer at 2s of
// 16 kHz audio. A candidate normally confirms within bargeInSustain
// (150ms by default), so the buffer only approaches the cap if the gates
// keep passing without ever confirming.
const bargeCandidateMaxSamples = 32000

// bargeCandidateBuffer accumulates AEC-clean residual frames while a
// barge-in candidate is active during TTS playback. Those frames have
// already passed every barge-in gate (warm, loud, not-echo, voiced); if
// the candidate then confirms, the buffer seeds the next listening turn
// so the first syllables of the interruption are not lost. Until it
// confirms, nothing in the buffer reaches ASR — a candidate that dies
// (any gate failing) is simply cleared.
//
// The buffer is bounded: appending past the cap drops the oldest samples
// from the front and keeps the newest tail, so memory stays fixed while
// the most recent speech is preserved.
//
// A bargeCandidateBuffer is used only from the audio pipeline goroutine
// (the same goroutine that runs handleAudioFrame), so it needs no lock.
type bargeCandidateBuffer struct {
	buf []float32
	max int // <= 0 means bargeCandidateMaxSamples
}

func newBargeCandidateBuffer(max int) *bargeCandidateBuffer {
	return &bargeCandidateBuffer{max: max}
}

func (b *bargeCandidateBuffer) limit() int {
	if b.max > 0 {
		return b.max
	}
	return bargeCandidateMaxSamples
}

// Append adds samples to the tail of the buffer, evicting the oldest
// samples if the buffer grows past its cap.
func (b *bargeCandidateBuffer) Append(samples []float32) {
	if len(samples) == 0 {
		return
	}
	b.buf = append(b.buf, samples...)
	if max := b.limit(); len(b.buf) > max {
		copy(b.buf, b.buf[len(b.buf)-max:])
		b.buf = b.buf[:max]
	}
}

// Clear discards all buffered samples. The backing array is retained so
// the next candidate reuses it instead of reallocating.
func (b *bargeCandidateBuffer) Clear() {
	b.buf = b.buf[:0]
}

// Take hands ownership of the buffered samples to the caller and resets
// the buffer to empty. Later appends allocate a fresh backing array, so
// they can never overwrite the slice Take returned.
func (b *bargeCandidateBuffer) Take() []float32 {
	out := b.buf
	b.buf = nil
	return out
}

// Len reports how many samples are currently buffered.
func (b *bargeCandidateBuffer) Len() int { return len(b.buf) }
