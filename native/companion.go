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
)

// emotionSpec is one backend emotion's expression recipe, mirrored from the
// browser overlay's EMOTION_MAP so the native companion and the web UI agree.
type emotionSpec struct {
	weights map[string]float32
	blend   float32
}

var emotionSpecs = map[string]emotionSpec{
	"happy":      {map[string]float32{"happy": 0.7}, 0.4},
	"sad":        {map[string]float32{"sad": 0.65}, 0.5},
	"angry":      {map[string]float32{"angry": 0.65}, 0.3},
	"surprised":  {map[string]float32{"surprised": 0.75, "aa": 0.12}, 0.15},
	"neutral":    {map[string]float32{"neutral": 1.0}, 0.6},
	"relaxed":    {map[string]float32{"relaxed": 0.6}, 0.5},
	"calm":       {map[string]float32{"neutral": 1.0}, 0.7},
	"stressed":   {map[string]float32{"angry": 0.5}, 0.35},
	"excited":    {map[string]float32{"surprised": 0.6, "happy": 0.3, "aa": 0.12}, 0.2},
	"frustrated": {map[string]float32{"angry": 0.55, "sad": 0.12}, 0.35},
	"tease":      {map[string]float32{"happy": 0.38}, 0.3},
	"shy":        {map[string]float32{"happy": 0.25}, 0.35},
	"touched":    {map[string]float32{"happy": 0.45, "relaxed": 0.2}, 0.4},
	"skeptical":  {map[string]float32{"surprised": 0.2}, 0.3},
	"think":      {map[string]float32{"neutral": 0.85}, 0.5},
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
	spec, ok := emotionSpecs[name]
	if !ok {
		spec = emotionSpecs["neutral"]
	}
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
// relaxes back to neutral a few seconds later, like the browser overlay.
type emotionBlend struct {
	current map[string]float32
	target  map[string]float32
	rate    float32 // 1/blend seconds
	hold    float32 // seconds until neutral
	named   bool    // an emotion other than neutral is active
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
	e.hold = 4
	e.named = name != "neutral" && name != "calm"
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

func newCompanionState(b *bridge) *companionState {
	return &companionState{
		bridge:    b,
		phase:     "idle",
		emo:       newEmotionBlend(),
		logEvents: false,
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
func (c *companionState) SetEmotion(name string, intensity float32) {
	if name == "" {
		return
	}
	if intensity <= 0 {
		intensity = 1
	}
	c.emo.set(name, intensity)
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

// PlayAction reacts to companion.action / companion.dance. There are no action
// VRMA clips in the asset set, so the reaction is an expression + head beat
// rather than a fake full-body motion.
func (c *companionState) PlayAction(action string, duration float32) {
	if duration <= 0 {
		duration = 1.2
	}
	switch action {
	case "dance":
		c.emo.set("excited", 0.8)
	case "nod":
		c.emo.set("happy", 0.45)
	case "shake":
		c.emo.set("skeptical", 0.6)
	case "wave", "greet":
		c.emo.set("happy", 0.55)
	default:
		c.emo.set("touched", 0.5)
	}
	c.reaction = "beat"
	c.reactionTime = duration
	c.reactionDuration = duration
	c.actionUntil = duration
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
	// Mouth shapes: keep any vowel contribution the emotion already set, then
	// let lip sync raise the active one.
	for _, v := range mouthVowels {
		base := c.emo.current[v]
		if v == c.viseme && c.mouthOpen > base {
			base = c.mouthOpen
		}
		d.setExpression(v, base)
	}

	// Head pose: status beat + the current reaction.
	offset := c.poseNow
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
