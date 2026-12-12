package main

import "math"

// Per-sentence TTS micro-variation ("humanize").
//
// The emotion adapter (internal/personality.TTSAdapter) maps an emotion to one
// fixed (speed, volume, pitch) triple, so every sentence of a turn — and every
// turn in the same emotion — is synthesized at exactly the same rate. Real
// delivery drifts a little from sentence to sentence. The jitter below adds
// that drift at the speak/TTSFunc layer (once per sentence, never per word):
//
//   - speed: ±2.5% around the adapter's speed
//   - pitch: ±1.5% around the adapter's pitch, but only when pitch shaping is
//     enabled (tts.pitch_shift). With shaping off the pitch parameter is
//     discarded by effectivePitch anyway, and leaving it untouched keeps the
//     unity-pitch streaming fast path intact.
//
// The factors are seeded by (turn seq, sentence index) through a splitmix64-
// style hash, so they are deterministic: the same turn replayed produces the
// same factors, and different sentences in a turn get different ones. No words
// change and no silence is inserted — inter-sentence pacing stays with the
// existing player/prefetch machinery.
const (
	humanizeSpeedSpread = 0.025 // ±2.5%
	humanizePitchSpread = 0.015 // ±1.5%

	humanizeSpeedSalt = 0x51ed5a17c3b29d4f
	humanizePitchSalt = 0x9a3c81e64f27b50d
)

// humanizeFactor maps (seq, sentenceIdx, salt) to a multiplier in
// [1-spread, 1+spread]. Pure and deterministic.
func humanizeFactor(seq, sentenceIdx int64, salt uint64, spread float64) float64 {
	h := uint64(seq)*0x9e3779b97f4a7c15 ^ uint64(sentenceIdx)*0xc2b2ae3d27d4eb4f ^ salt*0x165667b19e3779f9
	// MurmurHash3 fmix64 finalizer (avalanche), so neighbouring
	// (seq, index) pairs decorrelate instead of stepping smoothly.
	h ^= h >> 33
	h *= 0xff51afd7ed558ccd
	h ^= h >> 33
	h *= 0xc4ceb9fe1a85ec53
	h ^= h >> 33
	// Uniform in [0, 1) from the top 53 bits.
	u := float64(h>>11) * (1.0 / 9007199254740992.0)
	return 1 + (u*2-1)*spread
}

// humanizeFactors returns the (speed, pitch) multipliers for one sentence.
func humanizeFactors(seq, sentenceIdx int64) (speedFactor, pitchFactor float64) {
	return humanizeFactor(seq, sentenceIdx, humanizeSpeedSalt, humanizeSpeedSpread),
		humanizeFactor(seq, sentenceIdx, humanizePitchSalt, humanizePitchSpread)
}

// applyHumanize jitters speed (and, when pitchShaping is on, pitch) for one
// sentence. When enabled is false the inputs are returned untouched — the
// exact legacy parameters. Results are clamped to the same sane ranges the
// TTS adapter clamps to ([0.5, 2.0]), so jitter can never push a parameter
// the adapter already validated out of bounds.
func applyHumanize(speed, pitch float32, seq, sentenceIdx int64, enabled, pitchShaping bool) (float32, float32) {
	if !enabled {
		return speed, pitch
	}
	speedFactor, pitchFactor := humanizeFactors(seq, sentenceIdx)
	if speed > 0 {
		speed = float32(math.Max(0.5, math.Min(2.0, float64(speed)*speedFactor)))
	}
	if pitchShaping && pitch > 0 {
		pitch = float32(math.Max(0.5, math.Min(2.0, float64(pitch)*pitchFactor)))
	}
	return speed, pitch
}
