package personality

import (
	"math"
	"strings"
)

// Companion action keys the renderers understand (shared contract: the
// optional "action" string on emotion payloads, and the "action" payload of
// companion.action events). Keep this list in sync with the renderers; the
// emotion mapping below deliberately uses only a conservative subset.
const (
	CompanionActionJump     = "jump"
	CompanionActionSpin     = "spin"
	CompanionActionBackflip = "backflip"
	CompanionActionWave     = "wave"
	CompanionActionClap     = "clap"
	CompanionActionWalk     = "walk"
	CompanionActionRun      = "run"
	CompanionActionBow      = "bow"
	CompanionActionDance    = "dance"
)

// Intensity thresholds for emotion-driven gestures. They are intentionally
// high: an emotion-driven action should be an occasional punctuation mark on
// a strong feeling, never a reflex on every happy sentence. Renderer-side
// cooldowns provide a second guard.
const (
	// ExcitedClapThreshold is the confidence at or above which an excited
	// emotion earns a clap.
	ExcitedClapThreshold = 0.65
	// HappyWaveThreshold is the confidence at or above which a happy emotion
	// earns a wave.
	HappyWaveThreshold = 0.80
)

// IsCompanionAction reports whether action is one of the shared-contract
// companion action keys.
func IsCompanionAction(action string) bool {
	switch strings.ToLower(strings.TrimSpace(action)) {
	case CompanionActionJump, CompanionActionSpin, CompanionActionBackflip,
		CompanionActionWave, CompanionActionClap, CompanionActionWalk,
		CompanionActionRun, CompanionActionBow, CompanionActionDance:
		return true
	default:
		return false
	}
}

// ActionForEmotion maps an emotion (and its intensity/confidence) to a
// companion action key, or "" for expression-only. It is pure and
// deterministic: same inputs, same output, no state.
//
// The mapping is deliberately tiny and conservative:
//   - excited at high intensity -> "clap"
//   - happy at high intensity   -> "wave"
//
// Everything else is expression-only. In particular:
//   - surprised/shock -> no action: there is no step-back key in the shared
//     enum, and a jump on every surprise would read as a startle reflex;
//     renderer-side handling owns any step-back reaction.
//   - shy/touched -> no action: those read best as a face change, not a
//     gesture.
//   - sad, stressed, frustrated, calm, neutral -> no action.
//
// Emotion labels outside the detector's own set (e.g. renderer strings like
// "surprised") are accepted and mapped the same way.
func ActionForEmotion(emotion EmotionType, intensity float64) string {
	if math.IsNaN(intensity) {
		return ""
	}
	switch EmotionType(strings.ToLower(strings.TrimSpace(string(emotion)))) {
	case EmotionExcited:
		if intensity >= ExcitedClapThreshold {
			return CompanionActionClap
		}
	case EmotionHappy:
		if intensity >= HappyWaveThreshold {
			return CompanionActionWave
		}
	}
	return ""
}

// ActionForEmotionState maps a full emotion state (its type and confidence)
// to a companion action key. See ActionForEmotion.
func ActionForEmotionState(state EmotionState) string {
	return ActionForEmotion(state.Type, state.Confidence)
}
