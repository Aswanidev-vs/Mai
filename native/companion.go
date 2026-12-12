//go:build windows

// Companion state: everything the Go core drives on the character that is not
// skeletal animation — emotions, lip sync, turn-taking head poses, and the
// interactions the character reports back. The renderer owns one
// companionState; it is a plain struct so it can be tested without Vulkan.
package main

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
)

// emotionSpec is one backend emotion's expression recipe, mirrored from the
// browser overlay's EMOTION_MAP so the native companion and the web UI agree.
// Beyond the morph weights it carries the head/gaze/spine offsets that sell
// the emotion when the model has no preset for it: mai.vrm's presets are
// ONLY happy, angry, sad, relaxed, surprised, aa/ih/ou/ee/oh,
// blink/blinkLeft/blinkRight and neutral — there is no blush, think or
// lookUp preset (the browser map references those names; they silently do
// nothing there), so shy/thinking/skeptical are built here from the presets
// that exist plus gaze aversion, head tilt and lean offsets.
type emotionSpec struct {
	weights map[string]float32
	blend   float32 // crossfade seconds (rate = 1/blend)
	hold    float32 // seconds before relaxing to neutral (0 = default 4)
	pose    euler   // head offset added in apply (pitch + = down/fold)
	gaze    euler   // gaze-target offset added in trackGaze (pitch + = down)
	lean    float32 // spine+chest pitch (+ folds forward, - recoils back)
}

var emotionSpecs = map[string]emotionSpec{
	"happy":      {weights: map[string]float32{"happy": 0.7}, blend: 0.4, pose: euler{Pitch: 0.02, Roll: 0.03}},
	"sad":        {weights: map[string]float32{"sad": 0.65}, blend: 0.5, pose: euler{Pitch: 0.12, Roll: 0.03}, gaze: euler{Pitch: 0.10}, lean: 0.04},
	"angry":      {weights: map[string]float32{"angry": 0.65}, blend: 0.3, pose: euler{Pitch: 0.05, Yaw: 0.03}, gaze: euler{Pitch: -0.03}, lean: 0.04},
	"surprised":  {weights: map[string]float32{"surprised": 0.75, "aa": 0.12}, blend: 0.15, hold: 2.5, pose: euler{Pitch: -0.05}},
	"neutral":    {weights: map[string]float32{"neutral": 1.0}, blend: 0.6},
	"relaxed":    {weights: map[string]float32{"relaxed": 0.6}, blend: 0.5, pose: euler{Pitch: 0.04}, gaze: euler{Pitch: 0.05}},
	"calm":       {weights: map[string]float32{"neutral": 1.0}, blend: 0.7},
	"stressed":   {weights: map[string]float32{"angry": 0.5}, blend: 0.35, pose: euler{Pitch: 0.08}, gaze: euler{Pitch: 0.10}, lean: 0.05},
	"excited":    {weights: map[string]float32{"surprised": 0.6, "happy": 0.3, "aa": 0.12}, blend: 0.2, hold: 3, pose: euler{Pitch: -0.04, Roll: 0.04}, gaze: euler{Pitch: -0.05}},
	"frustrated": {weights: map[string]float32{"angry": 0.55, "sad": 0.12}, blend: 0.35, pose: euler{Pitch: 0.12, Yaw: -0.06}, gaze: euler{Pitch: 0.06}, lean: 0.06},
	"tease":      {weights: map[string]float32{"happy": 0.38}, blend: 0.3, pose: euler{Pitch: -0.03, Yaw: -0.06, Roll: 0.09}, gaze: euler{Yaw: 0.12}},
	// Shy: the browser map's blush:0.5 targets a preset mai.vrm does not
	// have, so shy is happy~0.3 plus a down/aside gaze aversion and a head
	// tilt instead — no blush weight is emitted.
	"shy":       {weights: map[string]float32{"happy": 0.3}, blend: 0.35, hold: 6, pose: euler{Pitch: 0.14, Yaw: -0.16, Roll: 0.10}, gaze: euler{Pitch: 0.20, Yaw: -0.26}, lean: 0.03},
	"touched":   {weights: map[string]float32{"happy": 0.45, "relaxed": 0.2}, blend: 0.4, hold: 5, pose: euler{Pitch: 0.10, Roll: 0.06}, gaze: euler{Pitch: 0.08}, lean: 0.03},
	"skeptical": {weights: map[string]float32{"surprised": 0.2}, blend: 0.3, pose: euler{Pitch: -0.03, Yaw: 0.08, Roll: -0.07}, gaze: euler{Pitch: -0.05, Yaw: -0.16}},
	// Shock is a spike: fast in, big jaw drop, gone in ~1.4 s.
	"shock": {weights: map[string]float32{"surprised": 0.9, "aa": 0.35}, blend: 0.12, hold: 1.4, pose: euler{Pitch: -0.06}, lean: -0.03},
	// Flabbergasted holds the jaw drop with a visible recoil/lean-back.
	"flabbergasted": {weights: map[string]float32{"surprised": 0.8, "aa": 0.5}, blend: 0.18, hold: 2.5, pose: euler{Pitch: -0.12, Yaw: 0.05}, gaze: euler{Pitch: -0.08}, lean: -0.07},
	// Thinking looks UP (the browser's missing lookUp preset); the periodic
	// down-aversion layered in trackGaze still fires on top of this.
	"think":    {weights: map[string]float32{"neutral": 0.85}, blend: 0.5, pose: euler{Pitch: -0.10, Roll: 0.04}, gaze: euler{Pitch: -0.18, Yaw: 0.10}},
	"thinking": {weights: map[string]float32{"neutral": 0.85}, blend: 0.5, pose: euler{Pitch: -0.10, Roll: 0.04}, gaze: euler{Pitch: -0.18, Yaw: 0.10}},
}

// defaultEmotionHold is how long an emotion stays before relaxing to neutral
// when its spec does not say otherwise.
const defaultEmotionHold = 4.0

// emotionSpecFor resolves a backend emotion name (case-insensitive) to its
// spec, falling back to neutral for unknown names.
func emotionSpecFor(name string) emotionSpec {
	if spec, ok := emotionSpecs[strings.ToLower(strings.TrimSpace(name))]; ok {
		return spec
	}
	return emotionSpecs["neutral"]
}

// emotionPoseTargets returns the intensity-scaled head pose, gaze offset and
// spine lean for an emotion.
func emotionPoseTargets(name string, intensity float32) (pose, gaze euler, lean float32) {
	spec := emotionSpecFor(name)
	if intensity < 0 {
		intensity = 0
	}
	if intensity > 1 {
		intensity = 1
	}
	scale := func(e euler) euler {
		return euler{Pitch: e.Pitch * intensity, Yaw: e.Yaw * intensity, Roll: e.Roll * intensity}
	}
	return scale(spec.pose), scale(spec.gaze), spec.lean * intensity
}

// emotionExpressionNames is every expression any emotion can drive, so the
// blend always has a slot to drive back to zero.
var emotionExpressionNames = func() []string {
	seen := map[string]bool{}
	var names []string
	for _, spec := range emotionSpecs {
		for name := range spec.weights {
			if !seen[name] {
				seen[name] = true
				names = append(names, name)
			}
		}
	}
	return names
}()

func emotionTargets(name string, intensity float32) (map[string]float32, float32) {
	spec := emotionSpecFor(name)
	if intensity < 0 {
		intensity = 0
	}
	if intensity > 1 {
		intensity = 1
	}
	weights := make(map[string]float32, len(spec.weights))
	for expr, w := range spec.weights {
		weights[expr] = w * intensity
	}
	return weights, spec.blend
}

// euler is a small head-tilt offset in radians.
type euler struct{ Pitch, Yaw, Roll float32 }

// statusPoses is the browser overlay's STATUS_MAP, applied to the head.
var statusPoses = map[string]euler{
	"idle":      {},
	"thinking":  {Pitch: -0.12, Yaw: 0.16, Roll: 0.05},
	"speaking":  {Pitch: 0.04},
	"listening": {Pitch: -0.05},
	"error":     {Pitch: 0.1},
}

func statusPose(phase string) euler {
	if p, ok := statusPoses[phase]; ok {
		return p
	}
	return euler{}
}

// emotionBlend crossfades expression weights toward the latest emotion and
// relaxes back to neutral a few seconds later, like the browser overlay. The
// head pose, gaze offset and spine lean crossfade with the same rate and
// decay together, so a shy glance-away or a flabbergasted recoil settles
// back to neutral instead of snapping.
type emotionBlend struct {
	current map[string]float32
	target  map[string]float32
	rate    float32 // 1/blend seconds
	hold    float32 // seconds until neutral
	named   bool    // an emotion other than neutral is active

	poseCur, poseTgt euler
	gazeCur, gazeTgt euler
	leanCur, leanTgt float32
}

func newEmotionBlend() *emotionBlend {
	e := &emotionBlend{
		current: make(map[string]float32, len(emotionExpressionNames)),
		target:  make(map[string]float32, len(emotionExpressionNames)),
		rate:    1,
	}
	for _, name := range emotionExpressionNames {
		e.current[name] = 0
		e.target[name] = 0
	}
	return e
}

// set starts a crossfade to the named emotion. A blend of zero keeps the
// current rate.
func (e *emotionBlend) set(name string, intensity float32) {
	weights, blend := emotionTargets(name, intensity)
	for _, expr := range emotionExpressionNames {
		e.target[expr] = 0
	}
	for expr, w := range weights {
		e.target[expr] = w
	}
	if blend > 0 {
		e.rate = 1 / blend
	}
	e.hold = emotionSpecFor(name).hold
	if e.hold <= 0 {
		e.hold = defaultEmotionHold
	}
	e.poseTgt, e.gazeTgt, e.leanTgt = emotionPoseTargets(name, intensity)
	lowered := strings.ToLower(strings.TrimSpace(name))
	e.named = lowered != "neutral" && lowered != "calm"
}

// update advances the crossfade. Speaking suspends the idle reset so an
// emotion that arrived with the reply stays on her face while she talks.
func (e *emotionBlend) update(dt float32, speaking bool) {
	if !speaking && e.named {
		e.hold -= dt
		if e.hold <= 0 {
			for _, expr := range emotionExpressionNames {
				e.target[expr] = 0
			}
			e.poseTgt = euler{}
			e.gazeTgt = euler{}
			e.leanTgt = 0
			e.rate = 1 / 0.8
			e.named = false
		}
	}
	step := e.rate * dt
	if step > 1 {
		step = 1
	}
	for _, expr := range emotionExpressionNames {
		cur, want := e.current[expr], e.target[expr]
		if cur < want {
			cur = min32(want, cur+step)
		} else if cur > want {
			cur = max32(want, cur-step)
		}
		e.current[expr] = cur
	}
	e.poseCur = approachEuler(e.poseCur, e.poseTgt, step)
	e.gazeCur = approachEuler(e.gazeCur, e.gazeTgt, step)
	e.leanCur = approachScalar(e.leanCur, e.leanTgt, step)
}

// approachScalar moves cur toward want by at most step (signed).
func approachScalar(cur, want, step float32) float32 {
	if cur < want {
		return min32(want, cur+step)
	}
	if cur > want {
		return max32(want, cur-step)
	}
	return cur
}

// approachEuler moves each component toward its target by at most step.
func approachEuler(cur, want euler, step float32) euler {
	return euler{
		Pitch: approachScalar(cur.Pitch, want.Pitch, step),
		Yaw:   approachScalar(cur.Yaw, want.Yaw, step),
		Roll:  approachScalar(cur.Roll, want.Roll, step),
	}
}

func min32(a, b float32) float32 {
	if a < b {
		return a
	}
	return b
}

func max32(a, b float32) float32 {
	if a > b {
		return a
	}
	return b
}

// companionState is the renderer's view of the Go core.
type companionState struct {
	bridge *bridge

	phase    string
	speaking bool
	prosody  lipProsody

	emo *emotionBlend

	lip       lipSyncer
	env       envelopeBuilder
	envelopes []lipEnvelope
	viseme    string
	mouthOpen float32
	// lastVisemeLog suppresses repeat lines; the acceptance run uses the
	// transitions to prove the mouth follows live speech.
	lastVisemeLog string

	poseNow, poseTarget euler
	poseVel             euler
	microPhase          float32
	reaction            string
	reactionTime        float32
	reactionDuration    float32
	actionUntil         float32
	actionName          string

	// Physical actions (jump/wave/clap/spin/...) requested by
	// companion.action or by the emotion reflexes below. The renderer
	// drains this queue every frame (actions.go); requesting is event-rate,
	// so the slice never grows in the pose hot path.
	actionQueue []queuedAction
	// Emotion reflexes: a congruent physical action sometimes follows a
	// strong emotion (surprise -> small hop, excited -> clap), gated by a
	// cooldown so she is not performing constantly.
	reflexRng      uint32
	reflexCooldown float32
	reflexCount    int // diagnostics/tests: reflex actions queued so far

	// Being carried: the pointer's motion drives a dizzy wobble and an
	// expression that fades back to normal after she is put down.
	carried     bool
	swing       float32 // smoothed pointer speed while carried, 0..1
	dizzy       float32 // 0..1, decays after the drop
	wobblePhase float32

	// Gaze toward the viewer, driven through a saccade spring and clamped
	// like a look-at rig. While "thinking" a brief look-down/side aversion
	// is layered onto the target every so often (see trackGaze).
	gazePitch   float32
	gazeYaw     float32
	gazeVelP    float32
	gazeVelY    float32
	gazeRng     uint32
	aversionAt  float32 // seconds left in the current aversion, 0 = none
	aversionDue float32 // seconds until the next aversion while thinking

	// diagnostics
	lastEvent string
	logEvents bool
}

// lipProsody is the measured speech shape of the sentence about to play.
type lipProsody struct {
	PauseRatio    float32
	PitchVariance float32
}

const (
	maxPendingEnvelopes = 8
)

// queuedAction is one physical-action request waiting for the renderer.
type queuedAction struct {
	name     string
	duration float32
}

func newCompanionState(b *bridge) *companionState {
	return &companionState{
		bridge:    b,
		phase:     "idle",
		emo:       newEmotionBlend(),
		logEvents: false,
		// Fixed seed: the reflex sequence is reproducible in tests; the
		// emotion timings that consume it differ every run in production.
		reflexRng: 0x51ab3d9e,
	}
}

// update advances every non-skeletal clock and drains the bridge. It is called
// once per frame before posing.
func (c *companionState) update(dt float32) {
	if c.bridge != nil {
	drain:
		for {
			select {
			case ev := <-c.bridge.events:
				c.handleEvent(ev)
			default:
				break drain
			}
		}
	}
	c.emo.update(dt, c.speaking)
	c.viseme, c.mouthOpen = c.lip.update(dt)

	// Carry wobble: swings while held, then settles after the drop.
	if c.carried {
		c.wobblePhase += dt * (5 + 12*c.swing)
	} else {
		c.dizzy *= float32(math.Exp(-2.5 * float64(dt)))
		c.swing *= float32(math.Exp(-4 * float64(dt)))
		c.wobblePhase += dt * 3
		if c.dizzy < 0.01 {
			c.dizzy = 0
		}
	}
	if c.logEvents && c.viseme != c.lastVisemeLog {
		shape := c.viseme
		if shape == "" {
			shape = "closed"
		}
		fmt.Printf("[LIP] viseme=%s open=%.2f energy=%.2f windows=%d\n",
			shape, c.mouthOpen, c.lip.energy, len(c.lip.windows))
		c.lastVisemeLog = c.viseme
	}

	// Head pose is a spring-damper, not a plain exponential ease: it settles
	// with a slight overshoot and lag like a neck instead of gliding
	// mechanically. A running reaction layers on top in apply.
	c.poseNow.Pitch, c.poseVel.Pitch = springHead(c.poseNow.Pitch, c.poseVel.Pitch, c.poseTarget.Pitch, dt)
	c.poseNow.Yaw, c.poseVel.Yaw = springHead(c.poseNow.Yaw, c.poseVel.Yaw, c.poseTarget.Yaw, dt)
	c.poseNow.Roll, c.poseVel.Roll = springHead(c.poseNow.Roll, c.poseVel.Roll, c.poseTarget.Roll, dt)
	c.microPhase += dt
	if c.reactionTime > 0 {
		c.reactionTime = max32(0, c.reactionTime-dt)
	}
	if c.actionUntil > 0 {
		c.actionUntil = max32(0, c.actionUntil-dt)
	}
	if c.reflexCooldown > 0 {
		c.reflexCooldown = max32(0, c.reflexCooldown-dt)
	}
}

// springHead advances one critically-ish damped spring step and returns the
// new value and velocity. The slight underdamping gives a small overshoot.
// The integration itself lives in springStep (idle.go) so every spring in
// the character shares one substepped integrator.
func springHead(now, vel, target, dt float32) (float32, float32) {
	return springStep(now, vel, target, dt, 90.0, 0.85)
}

// handleEvent applies one decoded hub notification.
func (c *companionState) handleEvent(ev bridgeEvent) {
	c.lastEvent = ev.kind
	if c.logEvents {
		if ev.kind == evTTS && ev.tts != nil {
			fmt.Printf("[CORE] %s %s\n", ev.kind, describeTTS(*ev.tts))
		} else {
			fmt.Printf("[CORE] %s %s\n", ev.kind, string(ev.params))
		}
	}
	switch ev.kind {
	case evConnected:
		c.phase = "idle"
		c.speaking = false
		c.emo.set("neutral", 1)
		c.poseTarget = statusPose("idle")

	case evPhase:
		var p phaseParams
		if json.Unmarshal(ev.params, &p) != nil {
			return
		}
		c.SetPhase(p.Phase)

	case evPresence:
		var p presenceParams
		if json.Unmarshal(ev.params, &p) != nil {
			return
		}
		if p.Phase != "" {
			c.SetPhase(p.Phase)
		}
		if p.Emotion != "" {
			intensity := float32(p.Intensity)
			if intensity <= 0 {
				intensity = 1
			}
			c.SetEmotion(p.Emotion, intensity)
		}

	case evEmotion:
		var p emotionParams
		if json.Unmarshal(ev.params, &p) != nil || p.Emotion == "" {
			return
		}
		intensity := float32(p.Intensity)
		if intensity <= 0 {
			intensity = 1
		}
		c.SetEmotion(p.Emotion, intensity)

	case evProsody:
		var p prosodyParams
		if json.Unmarshal(ev.params, &p) != nil {
			return
		}
		c.prosody = lipProsody{
			PauseRatio:    float32(p.PauseRatio),
			PitchVariance: float32(p.PitchVariance),
		}

	case evChat:
		var p chatParams
		if json.Unmarshal(ev.params, &p) != nil {
			return
		}
		// The core also publishes the whole reply with done=true before the
		// streaming TTS path starts (legacy transcript path). That is not a
		// sentence playback marker: starting lip-sync on it animates the mouth
		// while she is still idle and then restarts when the real sentence
		// arrives. A sentence starts only on done=false; an empty done=true
		// closes the turn.
		if p.Done {
			if p.Text == "" {
				c.lip.stop()
				c.viseme, c.mouthOpen = "", 0
			}
			return
		}
		if p.Text == "" {
			return
		}
		// chat.response arrives exactly when the sentence's audio starts, so
		// bind the next prefetched envelope to it.
		env := c.takeEnvelope()
		dur := float32(0)
		var windows []float32
		if env != nil {
			dur = env.Duration
			windows = env.Windows
		}
		c.lip.start(p.Text, dur, windows)
		c.viseme, c.mouthOpen = "", 0
		c.lastVisemeLog = "\x00" // force the first shape of this sentence to log
		if c.logEvents {
			fmt.Printf("[LIP] start %q dur=%.2fs windows=%d\n", p.Text, c.lip.duration, len(c.lip.windows))
		}

	case evTTS:
		if ev.tts == nil {
			return
		}
		c.addTTSChunk(*ev.tts)

	case evAction:
		var p actionParams
		if json.Unmarshal(ev.params, &p) != nil || p.Action == "" {
			return
		}
		c.PlayAction(p.Action, float32(p.Duration))
	}
}

// SetEmotion crossfades the expression toward the named backend emotion.
// Strong emotions occasionally trigger a congruent physical reflex (a small
// hop for surprise, a clap for excitement) — see maybeEmotionAction. Internal
// reactions (carry, landing, pats) call emo.set directly and never reflex.
func (c *companionState) SetEmotion(name string, intensity float32) {
	if name == "" {
		return
	}
	if intensity <= 0 {
		intensity = 1
	}
	c.emo.set(name, intensity)
	c.maybeEmotionAction(name, intensity)
}

// emotionReflexCooldownSeconds is the minimum gap between reflex actions.
const emotionReflexCooldownSeconds = 6.0

// maybeEmotionAction queues a congruent physical action for some strong
// emotions. Probabilities are deliberately low and the cooldown is long:
// she reacts, she does not perform. Shy needs no body action — its
// look-away is already in the expression's gaze offset.
func (c *companionState) maybeEmotionAction(name string, intensity float32) {
	if c.speaking || c.reflexCooldown > 0 {
		return
	}
	var act string
	var prob float32
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "surprised", "shock":
		if intensity < 0.5 {
			return
		}
		act, prob = "jump", 0.30
	case "flabbergasted":
		if intensity < 0.6 {
			return
		}
		act, prob = "jump", 0.35
	case "excited":
		act, prob = "clap", 0.40
	case "happy":
		if intensity < 0.6 {
			return
		}
		act, prob = "clap", 0.15
	default:
		return
	}
	if c.reflexRand01() >= prob {
		return
	}
	c.queuePhysicalAction(act, 0)
	c.reflexCooldown = emotionReflexCooldownSeconds
	c.reflexCount++
}

// reflexRand01 advances the reflex xorshift and returns [0,1).
func (c *companionState) reflexRand01() float32 {
	if c.reflexRng == 0 {
		c.reflexRng = 0x51ab3d9e
	}
	c.reflexRng ^= c.reflexRng << 13
	c.reflexRng ^= c.reflexRng >> 17
	c.reflexRng ^= c.reflexRng << 5
	return float32(c.reflexRng&0xFFFFFF) / float32(0x1000000)
}

// queuePhysicalAction appends one renderer action request.
func (c *companionState) queuePhysicalAction(name string, duration float32) {
	c.actionQueue = append(c.actionQueue, queuedAction{name: normalizeActionName(name), duration: duration})
}

// SetPhase applies one turn-taking phase. "wake" is the browser overlay's
// alias for "listening"; an interruption reads as surprise.
func (c *companionState) SetPhase(phase string) {
	if phase == "" {
		return
	}
	if phase == "wake" {
		phase = "listening"
	}
	c.phase = phase
	c.speaking = phase == "speaking"
	if phase == "interrupted" {
		c.emo.set("surprised", 0.55)
		c.poseTarget = statusPose("error")
		c.lip.stop()
		return
	}
	c.poseTarget = statusPose(phase)
	if !c.speaking {
		c.lip.stop()
	}
}

// SetLipSync starts mouth animation for a sentence. Callers that have PCM
// should feed tts frames instead so the audio envelope is used.
func (c *companionState) SetLipSync(text string, duration float32) {
	c.lip.start(text, duration, nil)
}

// addTTSChunk folds a binary chunk into the current sentence's envelope.
func (c *companionState) addTTSChunk(f ttsFrame) {
	if f.Duration > 0 {
		live := false
		if c.lip.acceptsLive() {
			// chat.response is published when the sentence starts and the PCM
			// is published while it plays, so the common case is a chunk that
			// belongs to the sentence already on screen. Measured loudness is
			// folded in as it arrives instead of being filed away for the next
			// sentence. Conversion goes through the syncer's carrying
			// converter so a chunk that is not a whole number of 40 ms
			// windows does not drift the envelope behind playback.
			first := c.lip.awaitingEnergy
			live = c.lip.appendLive(float32(f.Duration), c.lip.pcmWindows(f.PCM, f.SampleRate))
			if live && first && c.logEvents {
				fmt.Printf("[LIP] measured sentence dur=%.2fs windows=%d\n", f.Duration, len(c.lip.windows))
			}
		}
		if !live {
			// No sentence is playing (or it already had a prefetched
			// envelope): collect this PCM for the next chat.response.
			c.collectEnvelope(f)
		}
	}
	if f.Done {
		// End of the turn: flush the live envelope's partial tail window,
		// then stop the mouth even if the sentence clock runs long.
		c.lip.finishLive()
		c.lip.stop()
		c.viseme, c.mouthOpen = "", 0
	}
}

// collectEnvelope accumulates a prefetched sentence into a pending envelope.
func (c *companionState) collectEnvelope(f ttsFrame) {
	// A different duration means a new sentence was synthesized while the
	// previous one's envelope is still open.
	if c.env.active() && absf(c.env.duration-float32(f.Duration)) > 0.02 {
		c.finishEnvelope()
	}
	if !c.env.active() {
		c.env.reset(f.SampleRate, float32(f.Duration))
	}
	if c.env.add(f.PCM, f.SampleRate, float32(f.Duration)) {
		c.finishEnvelope()
	}
}

func absf(v float32) float32 {
	if v < 0 {
		return -v
	}
	return v
}

func (c *companionState) finishEnvelope() {
	if !c.env.active() {
		return
	}
	e := c.env.envelope()
	if len(e.Windows) == 0 {
		return
	}
	c.envelopes = append(c.envelopes, e)
	if len(c.envelopes) > maxPendingEnvelopes {
		c.envelopes = c.envelopes[len(c.envelopes)-maxPendingEnvelopes:]
	}
}

func (c *companionState) takeEnvelope() *lipEnvelope {
	if len(c.envelopes) == 0 {
		return nil
	}
	e := c.envelopes[0]
	c.envelopes = c.envelopes[1:]
	return &e
}

// PlayAction reacts to companion.action / companion.dance. Physical actions
// (jump, wave, clap, spin, backflip, bow, dance, walk, run, stop) are queued
// for the renderer's action player (actions.go), which resolves them to a
// VRMA clip or a procedural gesture and degrades gracefully when a clip is
// absent. The expression beat below always plays, so a missing clip still
// reads as a reaction. Legacy gesture names without a physical form (nod,
// shake) keep the head-beat reaction only.
func (c *companionState) PlayAction(action string, duration float32) {
	name := normalizeActionName(action)
	switch name {
	case "dance":
		c.emo.set("excited", 0.8)
	case "jump":
		c.emo.set("surprised", 0.55)
	case "backflip", "spin":
		c.emo.set("excited", 0.75)
	case "bow":
		c.emo.set("touched", 0.5)
	case "clap":
		c.emo.set("happy", 0.6)
	case "wave":
		c.emo.set("happy", 0.55)
	case "run":
		c.emo.set("excited", 0.5)
	case "walk":
		c.emo.set("happy", 0.35)
	case "stop":
		// No expression change: stopping is a transport command.
	case "nod":
		c.emo.set("happy", 0.45)
	case "shake":
		c.emo.set("skeptical", 0.6)
	default:
		c.emo.set("touched", 0.5)
	}
	beat := duration
	if beat <= 0 {
		beat = 1.2
	}
	if isPhysicalAction(name) {
		c.queuePhysicalAction(name, duration)
		// A clip/procedural action owns the body; the legacy head "beat"
		// would fight it, so only the expression carries the reaction.
		c.reaction = ""
		c.reactionTime, c.reactionDuration = 0, 0
	} else {
		c.reaction = "beat"
		c.reactionTime = beat
		c.reactionDuration = beat
	}
	c.actionUntil = beat
	c.actionName = action
}

// onCarried feeds one pointer delta while she is carried. She is surprised
// when picked up, gets dizzy from fast swings (more from sideways motion than
// from a slow lift), and the wobble fades after she is set down.
func (c *companionState) onCarried(dx, dy float32) {
	if !c.carried {
		c.carried = true
		c.emo.set("surprised", 0.7)
	}
	speed := float32(math.Hypot(float64(dx), float64(dy)))
	if speed < 2 {
		return
	}
	c.swing = min32(1, 0.7*c.swing+0.3*speed/18)
	// A lift is startling; a hard swing is what makes her dizzy.
	if dy < -5 {
		c.emo.set("surprised", 0.85)
		c.dizzy = max32(c.dizzy, min32(1, speed/22))
	} else if speed > 10 {
		c.emo.set("surprised", 0.55)
		c.dizzy = max32(c.dizzy, min32(1, speed/14))
	}
}

// onDropped ends the carried state; the wobble decays in update.
func (c *companionState) onDropped() {
	if !c.carried {
		return
	}
	c.carried = false
	c.swing = 0
	c.emo.set("relaxed", 0.5)
}

// Gaze saccade spring: stiffness 64 (omega 8 rad/s — most of a large gaze
// shift lands in ~200 ms) at zeta 0.92, so a saccade arrives fast and
// settles with at most a whisper of overshoot instead of the old constant-
// rate exponential glide, which read as a slow pan at every distance.
const (
	gazeSpringK    = 64.0
	gazeSpringZeta = 0.92
	// Thinking aversion: every ~10-18 s of "thinking" she looks down and
	// aside for 1.4-2.2 s. The offsets are added to the target here and
	// still pass through the spring and the look-at clamp, so the aversion
	// is a smooth glance away and back, never a snap.
	gazeAversionDownRad = 0.16
	gazeAversionSideRad = 0.12
)

// trackGaze eases the head toward the viewer. pitch is positive looking down
// and yaw positive toward +X, both clamped to lookAtLimit like the reference
// look-at rig, so an extreme head pose never snaps the neck. The target is
// chased with a second-order spring (fast move, damped settle) rather than
// a plain exponential.
func (c *companionState) trackGaze(pitch, yaw, dt float32) {
	const lookAtLimit = 0.6 // ~35 degrees
	if dt < 0 {
		dt = 0
	}
	// Emotion gaze offset (shy looks down/aside, thinking looks up): it is
	// part of the target, so it still passes through the spring and clamp.
	pitch += c.emo.gazeCur.Pitch
	yaw += c.emo.gazeCur.Yaw
	// Thinking aversion timers run only while thinking; outside it the
	// aversion simply expires through the spring.
	if c.phase == "thinking" && dt > 0 {
		if c.aversionAt > 0 {
			c.aversionAt -= dt
			if c.aversionAt > 0 {
				pitch += gazeAversionDownRad
				yaw -= gazeAversionSideRad
			}
		} else {
			c.aversionDue -= dt
			if c.aversionDue <= 0 {
				if c.gazeRng == 0 {
					c.gazeRng = 0x27d4eb2f
				}
				c.gazeRng ^= c.gazeRng << 13
				c.gazeRng ^= c.gazeRng >> 17
				c.gazeRng ^= c.gazeRng << 5
				r := float32(c.gazeRng&0xFFFFFF) / float32(0x1000000)
				c.aversionAt = 1.4 + 0.8*r
				c.aversionDue = 10 + 8*r
				pitch += gazeAversionDownRad
				yaw -= gazeAversionSideRad
			}
		}
	}
	pitch = max32(-lookAtLimit, min32(lookAtLimit, pitch))
	yaw = max32(-lookAtLimit, min32(lookAtLimit, yaw))
	c.gazePitch, c.gazeVelP = springStep(c.gazePitch, c.gazeVelP, pitch, dt, gazeSpringK, gazeSpringZeta)
	c.gazeYaw, c.gazeVelY = springStep(c.gazeYaw, c.gazeVelY, yaw, dt, gazeSpringK, gazeSpringZeta)
	// Zeta 0.92 overshoots by <1%, but the look-at limit is a hard rig
	// limit: keep the settled value inside it even mid-overshoot.
	c.gazePitch = max32(-lookAtLimit, min32(lookAtLimit, c.gazePitch))
	c.gazeYaw = max32(-lookAtLimit, min32(lookAtLimit, c.gazeYaw))
}

// onLanded reacts to a hard landing with a startled face and a short nod.
func (c *companionState) onLanded(impact float32) {
	strength := min32(1, impact/1200)
	c.emo.set("surprised", 0.35+0.35*strength)
	c.reaction = "nod"
	c.reactionTime, c.reactionDuration = 0.35, 0.35
}

// react applies a local reaction to an interaction with the character. The
// event is also forwarded to the core so the AI can acknowledge being petted.
func (c *companionState) react(kind string) {
	switch kind {
	case "head_patted":
		c.emo.set("touched", 0.7)
		c.reaction = "nod"
		c.reactionTime, c.reactionDuration = 0.9, 0.9
	case "double_click":
		c.emo.set("surprised", 0.6)
		c.reaction = "blink"
		c.reactionTime, c.reactionDuration = 0.45, 0.45
	case "drag_started":
		c.emo.set("surprised", 0.45)
	case "drag_released":
		c.onDropped()
		c.emo.set("relaxed", 0.4)
	}
}

// drainInteractions forwards pending interaction events to the core and plays
// the local reaction. The core may be absent (offline run); the character still
// reacts.
func (c *companionState) drainInteractions(events <-chan interactionEvent) {
	if events == nil {
		return
	}
	for {
		select {
		case ev := <-events:
			c.react(ev.Kind)
			if c.logEvents {
				fmt.Printf("[CORE] interaction %s part=%s\n", ev.Kind, ev.Part)
			}
			if c.bridge != nil {
				c.bridge.send("companion.interaction", map[string]any{
					"kind": ev.Kind,
					"part": ev.Part,
				})
			}
		default:
			return
		}
	}
}

// apply writes the current expression and head pose into the character.
func (c *companionState) apply(d *characterData) {
	if d == nil {
		return
	}
	for name, w := range c.emo.current {
		d.setExpression(name, w)
	}
	// Mouth shapes: lip sync is the LAST writer while a sentence is playing.
	// An active viseme takes its measured openness even when that is smaller
	// than the emotion's aa (a shocked jaw drop must close to speak), and
	// non-active vowels go to zero so a pause closes the mouth. When no
	// sentence is active the emotion's vowels stand (shock/flabbergasted).
	for _, v := range mouthVowels {
		w := c.emo.current[v]
		if c.lip.active {
			w = 0
			if v == c.viseme {
				w = c.mouthOpen
			}
		} else if v == c.viseme && c.mouthOpen > w {
			w = c.mouthOpen
		}
		d.setExpression(v, w)
	}

	// Head pose: status beat + emotion pose + the current reaction.
	offset := c.poseNow
	offset.Pitch += c.emo.poseCur.Pitch
	offset.Yaw += c.emo.poseCur.Yaw
	offset.Roll += c.emo.poseCur.Roll
	// Emotion spine lean (recoil for shock, fold for sad/stressed), split
	// between spine and chest like the breath does.
	if c.emo.leanCur != 0 {
		if node, ok := d.Humanoid["spine"]; ok && node >= 0 && node < len(d.Local) {
			q := quatX(c.emo.leanCur * 0.6)
			d.Local[node].Rotation = mulQuat(q, d.Local[node].Rotation)
		}
		if node, ok := d.Humanoid["chest"]; ok && node >= 0 && node < len(d.Local) {
			q := quatX(c.emo.leanCur * 0.4)
			d.Local[node].Rotation = mulQuat(q, d.Local[node].Rotation)
		}
	}
	// Gaze is distributed like a real look-at: the eyes lead with up to the
	// VRM's look-at range, then the neck and head take the remainder. The eye
	// part is applied to the eye bones below (they are head children).
	eyeYaw, eyePitch := c.eyeGaze()
	restYaw, restPitch := c.gazeYaw-eyeYaw, c.gazePitch-eyePitch
	offset.Pitch += restPitch * 0.65
	offset.Yaw += restYaw * 0.65
	if neck, ok := d.Humanoid["neck"]; ok && neck >= 0 && neck < len(d.Local) {
		q := mulQuat(quatY(restYaw*0.35), quatX(restPitch*0.35))
		d.Local[neck].Rotation = mulQuat(q, d.Local[neck].Rotation)
	}
	// Breathing and idle drift: without it the head is perfectly still
	// between events, which reads as a statue.
	offset.Pitch += float32(math.Sin(float64(c.microPhase*1.4))) * 0.010
	offset.Yaw += float32(math.Sin(float64(c.microPhase*0.6))) * 0.008
	if c.dizzy > 0.02 {
		// Dizzy wobble: a decaying roll/yaw circle layered over the pose.
		amp := 0.10 * c.dizzy
		offset.Roll += float32(math.Sin(float64(c.wobblePhase))) * amp
		offset.Yaw += float32(math.Cos(float64(c.wobblePhase*0.7))) * amp * 0.6
	}
	if c.reactionTime > 0 && c.reactionDuration > 0 {
		u := 1 - c.reactionTime/c.reactionDuration // 0..1
		env := float32(math.Sin(float64(u * math.Pi)))
		switch c.reaction {
		case "nod":
			offset.Pitch += 0.20 * env
		case "blink":
			offset.Roll += 0.08 * env
		case "beat":
			offset.Yaw += 0.14 * float32(math.Sin(float64(u*math.Pi*4))) * env
			offset.Pitch += 0.06 * env
		}
	}
	if offset.Pitch != 0 || offset.Yaw != 0 || offset.Roll != 0 {
		if node, ok := d.Humanoid["head"]; ok && node >= 0 && node < len(d.Local) {
			q := mulQuat(quatY(offset.Yaw), mulQuat(quatX(offset.Pitch), quatZ(offset.Roll)))
			d.Local[node].Rotation = mulQuat(q, d.Local[node].Rotation)
		}
	}
	if eyeYaw != 0 || eyePitch != 0 {
		q := mulQuat(quatY(eyeYaw), quatX(eyePitch))
		for _, name := range []string{"leftEye", "rightEye"} {
			if node, ok := d.Humanoid[name]; ok && node >= 0 && node < len(d.Local) {
				d.Local[node].Rotation = mulQuat(q, d.Local[node].Rotation)
			}
		}
	}
}

// eyeGaze is the part of the gaze the eyeballs take, clamped to the VRM
// look-at range (about 12 degrees horizontal, 10 vertical); the neck and head
// take the rest.
func (c *companionState) eyeGaze() (yaw, pitch float32) {
	const yawLimit, pitchLimit = 0.21, 0.175
	yaw = max32(-yawLimit, min32(yawLimit, c.gazeYaw))
	pitch = max32(-pitchLimit, min32(pitchLimit, c.gazePitch))
	return yaw, pitch
}

// quaternion helpers, (x, y, z, w) order matching the rest of the renderer.
func quatX(a float32) [4]float32 {
	return [4]float32{float32(math.Sin(float64(a / 2))), 0, 0, float32(math.Cos(float64(a / 2)))}
}
func quatY(a float32) [4]float32 {
	return [4]float32{0, float32(math.Sin(float64(a / 2))), 0, float32(math.Cos(float64(a / 2)))}
}
func quatZ(a float32) [4]float32 {
	return [4]float32{0, 0, float32(math.Sin(float64(a / 2))), float32(math.Cos(float64(a / 2)))}
}

// mulQuat returns a*b (Hamilton product).
func mulQuat(a, b [4]float32) [4]float32 {
	ax, ay, az, aw := a[0], a[1], a[2], a[3]
	bx, by, bz, bw := b[0], b[1], b[2], b[3]
	return [4]float32{
		aw*bx + ax*bw + ay*bz - az*by,
		aw*by - ax*bz + ay*bw + az*bx,
		aw*bz + ax*by - ay*bx + az*bw,
		aw*bw - ax*bx - ay*by - az*bz,
	}
}

// describeCompanion is the debug line printed while the core drives a change.
func describeCompanion(c *companionState) string {
	return fmt.Sprintf("phase=%s speaking=%v last=%s mouth=%s/%.2f head=(%.2f,%.2f,%.2f)",
		c.phase, c.speaking, c.lastEvent, c.viseme, c.mouthOpen,
		c.poseNow.Pitch, c.poseNow.Yaw, c.poseNow.Roll)
}
