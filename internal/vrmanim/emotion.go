package vrmanim

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// EmotionSpec is one canonical emotion definition shared by both renderers:
// facial preset weights plus the head/gaze/spine offsets that sell it, and
// eyelid behaviour (BlinkSuppress: how much blink curves are scaled down
// while the emotion is active — wide-eyed shock; Squint: baseline partial
// lid closure while active — shy/skeptical). This table is the single
// source of truth: the native renderer consumes it directly, and the
// browser table in internal/server/static/js/utils.js is GENERATED from it
// (see GenerateEmotionSpecJS; drift is caught by TestEmotionSpecInSync).
//
// Pose/Gaze conventions are the browser overlay's (the values were tuned
// there): PosePitch + = face down, GazePitch + = look down, GazeYaw + =
// look toward the character's left (world +X when facing the viewer).
// Weights only ever name presets that exist on mai.vrm
// (happy/angry/sad/relaxed/surprised/aa/ih/ou/ee/oh/blink*/neutral).
type EmotionSpec struct {
	Weights       map[string]float32
	BlendSec      float32
	HoldSec       float32 // <=0 = never decays (neutral)
	PosePitch     float32
	PoseYaw       float32
	PoseRoll      float32
	GazePitch     float32
	GazeYaw       float32
	Lean          float32
	BlinkSuppress float32 // 0..1
	Squint        float32 // 0..1 baseline lid closure while active
}

// EmotionSpecs is the canonical table. Values merged from the browser map
// (tuned in simulation) and the native map; differences were drift.
var EmotionSpecs = map[string]EmotionSpec{
	"happy":         {Weights: map[string]float32{"happy": 0.7}, BlendSec: 0.4, HoldSec: 4, PosePitch: -0.06, PoseYaw: 0.02, PoseRoll: 0.05, BlinkSuppress: 0.3},
	"sad":           {Weights: map[string]float32{"sad": 0.65}, BlendSec: 0.5, HoldSec: 4.5, PosePitch: 0.07, PoseYaw: -0.02, PoseRoll: -0.03, Lean: 0.03},
	"angry":         {Weights: map[string]float32{"angry": 0.65}, BlendSec: 0.3, HoldSec: 4, PosePitch: 0.03, PoseRoll: -0.06, Lean: 0.02, Squint: 0.08},
	"surprised":     {Weights: map[string]float32{"surprised": 0.8, "aa": 0.15}, BlendSec: 0.15, HoldSec: 2.2, PosePitch: -0.08, PoseYaw: 0.03, Lean: -0.04, BlinkSuppress: 1},
	"shock":         {Weights: map[string]float32{"surprised": 0.9, "aa": 0.5}, BlendSec: 0.12, HoldSec: 1.6, PosePitch: -0.1, PoseYaw: 0.01, Lean: -0.09, BlinkSuppress: 1},
	"flabbergasted": {Weights: map[string]float32{"surprised": 0.8, "aa": 0.5}, BlendSec: 0.18, HoldSec: 2.6, PosePitch: -0.06, PoseYaw: 0.02, PoseRoll: 0.02, Lean: -0.15, GazePitch: -0.08, BlinkSuppress: 1},
	"neutral":       {Weights: map[string]float32{"neutral": 1.0}, BlendSec: 0.6, HoldSec: 0},
	"calm":          {Weights: map[string]float32{"relaxed": 0.5}, BlendSec: 0.7, HoldSec: 4.5, PosePitch: 0.01, PoseRoll: 0.01},
	"relaxed":       {Weights: map[string]float32{"relaxed": 0.6}, BlendSec: 0.5, HoldSec: 4, PosePitch: 0.04, GazePitch: 0.05},
	"think":         {Weights: map[string]float32{"surprised": 0.18}, BlendSec: 0.5, HoldSec: 4, PosePitch: -0.07, PoseYaw: 0.05, PoseRoll: 0.07, Lean: -0.02, GazeYaw: -0.18, GazePitch: -0.22},
	"stressed":      {Weights: map[string]float32{"angry": 0.5, "sad": 0.18}, BlendSec: 0.35, HoldSec: 4, PosePitch: 0.04, PoseYaw: 0.01, PoseRoll: -0.03, Lean: 0.02, Squint: 0.12},
	"excited":       {Weights: map[string]float32{"surprised": 0.5, "happy": 0.45, "aa": 0.18}, BlendSec: 0.2, HoldSec: 3.5, PosePitch: -0.05, PoseYaw: 0.02, PoseRoll: 0.04, Lean: -0.03, BlinkSuppress: 0.7},
	"frustrated":    {Weights: map[string]float32{"angry": 0.6, "sad": 0.15}, BlendSec: 0.35, HoldSec: 4, PosePitch: 0.03, PoseRoll: -0.06, Lean: 0.04, Squint: 0.10},
	"tease":         {Weights: map[string]float32{"happy": 0.4, "relaxed": 0.15}, BlendSec: 0.3, HoldSec: 3.5, PosePitch: -0.04, PoseYaw: 0.04, PoseRoll: 0.07, Lean: -0.02, GazeYaw: 0.12, GazePitch: -0.02},
	"shy":           {Weights: map[string]float32{"happy": 0.32, "relaxed": 0.12}, BlendSec: 0.35, HoldSec: 4.5, PosePitch: 0.06, PoseYaw: -0.09, PoseRoll: -0.07, Lean: 0.04, GazeYaw: -0.38, GazePitch: 0.2, Squint: 0.30},
	"touched":       {Weights: map[string]float32{"happy": 0.5, "relaxed": 0.35}, BlendSec: 0.4, HoldSec: 4, PosePitch: -0.03, PoseYaw: 0.01, PoseRoll: 0.03, Lean: -0.01},
	"skeptical":     {Weights: map[string]float32{"surprised": 0.18, "sad": 0.12}, BlendSec: 0.35, HoldSec: 4, PosePitch: -0.02, PoseYaw: 0.05, PoseRoll: -0.08, Lean: -0.01, GazeYaw: 0.14, GazePitch: -0.03, Squint: 0.18},
}

// EmotionAliases maps backend/free-form labels to canonical emotions.
var EmotionAliases = map[string]string{
	"thinking": "think", "thought": "think", "hmm": "think",
	"flustered": "shy", "blushing": "shy", "blush": "shy", "embarrassed": "shy",
	"pouting": "frustrated", "annoyed": "frustrated",
	"crying": "sad", "depression": "sad", "depressed": "sad", "gloomy": "sad",
	"joy": "happy", "joyful": "happy", "cheerful": "happy",
	"fear": "shock", "afraid": "shock", "scared": "shock", "stunned": "flabbergasted",
	"wow": "flabbergasted", "disbelief": "flabbergasted",
	"smile": "happy", "grin": "excited", "anxious": "stressed", "worried": "stressed",
	"relaxed": "calm", "peaceful": "calm", "worry": "stressed",
}

// EmotionSpecFor resolves a name (alias-aware, case-insensitive) to its
// spec, falling back to neutral for unknown names.
func EmotionSpecFor(name string) EmotionSpec {
	key := strings.ToLower(strings.TrimSpace(name))
	if s, ok := EmotionSpecs[key]; ok {
		return s
	}
	if canon, ok := EmotionAliases[key]; ok {
		return EmotionSpecs[canon]
	}
	return EmotionSpecs["neutral"]
}

// CanonicalEmotion returns the canonical emotion name for a label, or
// "neutral" when unknown/empty.
func CanonicalEmotion(name string) string {
	key := strings.ToLower(strings.TrimSpace(name))
	if _, ok := EmotionSpecs[key]; ok {
		return key
	}
	if canon, ok := EmotionAliases[key]; ok {
		return canon
	}
	return "neutral"
}

func jsNum(f float32) string {
	s := strconv.FormatFloat(float64(f), 'f', 4, 32)
	s = strings.TrimRight(s, "0")
	s = strings.TrimRight(s, ".")
	if s == "-0" || s == "" {
		return "0"
	}
	return s
}

// GenerateEmotionSpecJS renders the browser EMOTION_MAP/EMOTION_ALIASES
// block (between the GENERATED markers in utils.js) deterministically.
// Browser gaze uses world offsets {x: right+, y: up+}; converted here from
// the canonical {GazeYaw: left+, GazePitch: down+}.
func GenerateEmotionSpecJS() string {
	var b strings.Builder
	names := make([]string, 0, len(EmotionSpecs))
	for n := range EmotionSpecs {
		names = append(names, n)
	}
	sort.Strings(names)
	b.WriteString("const EMOTION_MAP = {\n")
	for _, name := range names {
		s := EmotionSpecs[name]
		wnames := make([]string, 0, len(s.Weights))
		for w := range s.Weights {
			wnames = append(wnames, w)
		}
		sort.Strings(wnames)
		parts := make([]string, len(wnames))
		for i, w := range wnames {
			parts[i] = fmt.Sprintf("{ name: '%s', value: %s }", w, jsNum(s.Weights[w]))
		}
		hold := "Infinity"
		if s.HoldSec > 0 {
			hold = jsNum(s.HoldSec)
		}
		fields := []string{
			fmt.Sprintf("expression: [%s]", strings.Join(parts, ", ")),
			"blendDuration: " + jsNum(s.BlendSec),
			"holdSec: " + hold,
			fmt.Sprintf("posture: { pitch: %s, yaw: %s, roll: %s }", jsNum(s.PosePitch), jsNum(s.PoseYaw), jsNum(s.PoseRoll)),
		}
		if s.Lean != 0 {
			fields = append(fields, "lean: "+jsNum(s.Lean))
		}
		if s.GazeYaw != 0 || s.GazePitch != 0 {
			fields = append(fields, fmt.Sprintf("gaze: { x: %s, y: %s }", jsNum(s.GazeYaw), jsNum(-s.GazePitch)))
		}
		if s.BlinkSuppress != 0 {
			fields = append(fields, "blinkSuppress: "+jsNum(s.BlinkSuppress))
		}
		if s.Squint != 0 {
			fields = append(fields, "squint: "+jsNum(s.Squint))
		}
		b.WriteString(fmt.Sprintf("    %s: { %s },\n", jsKey(name), strings.Join(fields, ", ")))
	}
	b.WriteString("};\n\nconst EMOTION_ALIASES = {\n")
	aliases := make([]string, 0, len(EmotionAliases))
	for a := range EmotionAliases {
		aliases = append(aliases, a)
	}
	sort.Strings(aliases)
	for _, a := range aliases {
		b.WriteString(fmt.Sprintf("    %s: '%s',\n", jsKey(a), EmotionAliases[a]))
	}
	b.WriteString("};")
	return b.String()
}

func jsKey(s string) string {
	// Bare identifier when legal, else quoted (keeps the common case tidy).
	for i, r := range s {
		ok := r == '_' || r == '$' || ('a' <= r && r <= 'z') || ('A' <= r && r <= 'Z') || (i > 0 && '0' <= r && r <= '9')
		if !ok {
			return strconv.Quote(s)
		}
	}
	return s
}
