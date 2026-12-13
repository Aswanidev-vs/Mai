//go:build windows

package main

import (
	"encoding/json"
	"math"
	"testing"
)

func ev(kind, params string) bridgeEvent {
	return bridgeEvent{kind: kind, params: json.RawMessage(params)}
}

func TestEmotionTargets(t *testing.T) {
	w, blend := emotionTargets("happy", 0.5)
	if w["happy"] != 0.35 || blend != 0.4 {
		t.Fatalf("happy = %v/%v", w, blend)
	}
	w, _ = emotionTargets("unknown-emotion", 1)
	if w["neutral"] != 1 {
		t.Fatalf("unknown emotion should fall back to neutral, got %v", w)
	}
	w, _ = emotionTargets("excited", 2) // clamped
	if w["surprised"] != 0.5 || w["happy"] != 0.45 {
		t.Fatalf("excited = %v", w)
	}
}

func TestEmotionBlendCrossfadesAndRelaxes(t *testing.T) {
	e := newEmotionBlend()
	e.set("happy", 1)
	for i := 0; i < 120; i++ {
		e.update(1.0/60.0, false)
	}
	if e.current["happy"] < 0.65 {
		t.Fatalf("happy only reached %v", e.current["happy"])
	}
	// Speaking suspends the 4 s idle reset.
	e.set("happy", 1)
	for i := 0; i < 600; i++ {
		e.update(1.0/60.0, true)
	}
	if e.current["happy"] < 0.65 {
		t.Fatalf("happy decayed while speaking: %v", e.current["happy"])
	}
	// Not speaking: the emotion relaxes back to neutral.
	for i := 0; i < 600; i++ {
		e.update(1.0/60.0, false)
	}
	if e.current["happy"] > 0.02 {
		t.Fatalf("happy did not relax: %v", e.current["happy"])
	}
}

func TestStatusPose(t *testing.T) {
	if got := statusPose("thinking"); got.Yaw <= 0 {
		t.Fatalf("thinking pose = %+v", got)
	}
	if got := statusPose("nonsense"); got != (euler{}) {
		t.Fatalf("unknown phase pose = %+v", got)
	}
}

func TestCompanionPhaseAndChatDriveMouth(t *testing.T) {
	c := newCompanionState(nil)
	c.handleEvent(ev(evPhase, `{"phase":"speaking"}`))
	if !c.speaking {
		t.Fatal("phase speaking did not set the speaking flag")
	}
	c.handleEvent(ev(evChat, `{"text":"Hello there","done":false}`))
	if !c.lip.active {
		t.Fatal("chat.response did not start lip sync")
	}
	for i := 0; i < 5; i++ {
		c.update(1.0 / 60.0)
	}
	if c.viseme == "" || c.mouthOpen <= 0 {
		t.Fatalf("mouth = %q/%v, want an open shape", c.viseme, c.mouthOpen)
	}
	c.handleEvent(ev(evPhase, `{"phase":"idle"}`))
	if c.speaking || c.lip.active {
		t.Fatal("idle phase did not stop lip sync")
	}
}

func TestCompanionTTSEnvelopeIsBoundToSentence(t *testing.T) {
	c := newCompanionState(nil)
	rate, duration := 1000, 0.2
	c.addTTSChunk(ttsFrame{SampleRate: rate, Duration: duration, PCM: sinePCM(100, 0.6)})
	c.addTTSChunk(ttsFrame{SampleRate: rate, Duration: duration, PCM: sinePCM(100, 0.6)})
	if len(c.envelopes) != 1 {
		t.Fatalf("pending envelopes = %d, want 1", len(c.envelopes))
	}
	c.handleEvent(ev(evChat, `{"text":"Ah"}`))
	if len(c.envelopes) != 0 {
		t.Fatal("chat.response did not consume the envelope")
	}
	if len(c.lip.windows) != 5 {
		t.Fatalf("lip windows = %d, want 5", len(c.lip.windows))
	}
}

func TestCompanionLegacyCompletionDoesNotStartLip(t *testing.T) {
	c := newCompanionState(nil)
	// The core publishes the full reply once with done=true before streaming.
	c.handleEvent(ev(evChat, `{"text":"The whole reply.","done":true}`))
	if c.lip.active {
		t.Fatal("done=true transcript completion started lip sync")
	}
	c.handleEvent(ev(evPhase, `{"phase":"speaking"}`))
	c.handleEvent(ev(evChat, `{"text":"A real sentence.","done":false}`))
	if !c.lip.active {
		t.Fatal("done=false sentence did not start lip sync")
	}
	c.handleEvent(ev(evChat, `{"text":"","done":true}`))
	if c.lip.active {
		t.Fatal("empty done=true did not close the mouth")
	}
}

func TestCompanionLiveTTSFeedsPlayingSentence(t *testing.T) {
	c := newCompanionState(nil)
	c.handleEvent(ev(evPhase, `{"phase":"speaking"}`))
	// The core sends chat.response first, then PCM while the sentence plays.
	c.handleEvent(ev(evChat, `{"text":"Hello there","done":false}`))
	if !c.lip.active {
		t.Fatal("chat.response did not start lip sync")
	}
	for i := 0; i < 5; i++ {
		c.addTTSChunk(ttsFrame{SampleRate: 1000, Duration: 1.0, PCM: sinePCM(200, 0.6)})
	}
	if c.env.active() {
		t.Fatal("live PCM was filed as a pending envelope instead of feeding the playing sentence")
	}
	if c.lip.duration != 1.0 {
		t.Fatalf("lip duration = %v, want the measured 1.0s", c.lip.duration)
	}
	if len(c.lip.windows) != 25 {
		t.Fatalf("live windows = %d, want 25", len(c.lip.windows))
	}
	opened := false
	for i := 0; i < 60; i++ {
		c.update(1.0 / 60.0)
		if c.viseme != "" && c.mouthOpen > 0 {
			opened = true
		}
	}
	if !opened {
		t.Fatal("mouth never opened on live-measured speech")
	}
}

func TestCompanionLiveEnvelopeResetsPerSentence(t *testing.T) {
	c := newCompanionState(nil)
	c.handleEvent(ev(evPhase, `{"phase":"speaking"}`))
	c.handleEvent(ev(evChat, `{"text":"Ah","done":false}`))
	for i := 0; i < 5; i++ {
		c.addTTSChunk(ttsFrame{SampleRate: 1000, Duration: 1.0, PCM: make([]byte, 400)})
	}
	for _, w := range c.lip.windows {
		if w != 0 {
			t.Fatalf("silent sentence window = %v", w)
		}
	}
	c.handleEvent(ev(evPhase, `{"phase":"idle"}`))
	c.addTTSChunk(ttsFrame{Done: true})

	c.handleEvent(ev(evPhase, `{"phase":"speaking"}`))
	c.handleEvent(ev(evChat, `{"text":"Ah","done":false}`))
	for i := 0; i < 5; i++ {
		c.addTTSChunk(ttsFrame{SampleRate: 1000, Duration: 1.0, PCM: sinePCM(200, 0.6)})
	}
	if len(c.lip.windows) != 25 {
		t.Fatalf("second sentence windows = %d, want 25 (no leak from the first)", len(c.lip.windows))
	}
	for _, w := range c.lip.windows {
		if w < 0.3 {
			t.Fatalf("second sentence window = %v, contaminated by the silent sentence", w)
		}
	}
}

func TestCompanionPresenceRestoresState(t *testing.T) {
	c := newCompanionState(nil)
	c.handleEvent(ev(evPresence, `{"phase":"thinking","emotion":"sad","intensity":0.6}`))
	if c.phase != "thinking" || c.poseTarget.Yaw <= 0 {
		t.Fatalf("phase = %q pose = %+v", c.phase, c.poseTarget)
	}
	if c.emo.target["sad"] < 0.35 {
		t.Fatalf("sad target = %v", c.emo.target["sad"])
	}
}

func TestCompanionInteractionReaction(t *testing.T) {
	c := newCompanionState(nil)
	ch := make(chan interactionEvent, 1)
	ch <- interactionEvent{Kind: "head_patted", Part: "head"}
	c.drainInteractions(ch)
	if c.reaction != "nod" || c.reactionTime <= 0 {
		t.Fatalf("reaction = %q/%v", c.reaction, c.reactionTime)
	}
	if c.emo.target["happy"] <= 0 {
		t.Fatalf("head pat did not raise happy: %v", c.emo.target["happy"])
	}
}

func TestCompanionAppliesHeadPose(t *testing.T) {
	c := newCompanionState(nil)
	c.poseNow = euler{Yaw: 0.2, Pitch: -0.1}
	d := &characterData{
		Local:    []nodeTRS{{Rotation: [4]float32{0, 0, 0, 1}}},
		Humanoid: map[string]int{"head": 0},
	}
	c.apply(d)
	if d.Local[0].Rotation == [4]float32{0, 0, 0, 1} {
		t.Fatal("head pose did not change the local rotation")
	}
	// A zero pose must leave the rest rotation untouched.
	c2 := newCompanionState(nil)
	d2 := &characterData{
		Local:    []nodeTRS{{Rotation: [4]float32{0, 0, 0, 1}}},
		Humanoid: map[string]int{"head": 0},
	}
	c2.apply(d2)
	if d2.Local[0].Rotation != [4]float32{0, 0, 0, 1} {
		t.Fatalf("zero pose rotated the head: %v", d2.Local[0].Rotation)
	}
}

func TestCompanionInterruptedPhase(t *testing.T) {
	c := newCompanionState(nil)
	c.handleEvent(ev(evPhase, `{"phase":"speaking"}`))
	c.handleEvent(ev(evPhase, `{"phase":"interrupted"}`))
	if c.speaking {
		t.Fatal("interrupted should stop speaking")
	}
	if c.emo.target["surprised"] <= 0 {
		t.Fatalf("interrupted did not raise surprise: %v", c.emo.target)
	}
}

func TestCompanionCarryReactions(t *testing.T) {
	c := newCompanionState(nil)
	if c.carried {
		t.Fatal("carried before any movement")
	}
	c.onCarried(-12, 0)
	if !c.carried {
		t.Fatal("picking her up did not set the carried state")
	}
	if c.emo.target["surprised"] <= 0 {
		t.Fatalf("surprised = %v after pickup", c.emo.target["surprised"])
	}
	if c.dizzy <= 0 {
		t.Fatal("a fast sideways swing should make her dizzy")
	}
	// A slow nudge must not add dizziness.
	before := c.dizzy
	c.onCarried(0, 1)
	if c.dizzy != before {
		t.Fatalf("slow movement changed dizzy %v -> %v", before, c.dizzy)
	}
	// Lifting her startles her more than the initial pickup.
	before = c.emo.target["surprised"]
	c.onCarried(0, -8)
	if c.emo.target["surprised"] <= before {
		t.Fatalf("surprised after a lift = %v, want more than %v", c.emo.target["surprised"], before)
	}
	c.onDropped()
	if c.carried {
		t.Fatal("still carried after the drop")
	}
	if c.emo.target["relaxed"] <= 0 {
		t.Fatal("the drop did not relax her")
	}
	dizzy := c.dizzy
	for i := 0; i < 120; i++ {
		c.update(1.0 / 60.0)
	}
	if c.dizzy >= dizzy || c.dizzy > 0.2 {
		t.Fatalf("dizzy did not decay: %v -> %v", dizzy, c.dizzy)
	}
}

func TestCompanionDizzyWobblesHead(t *testing.T) {
	c := newCompanionState(nil)
	c.dizzy = 1
	c.wobblePhase = math.Pi / 2 // sin = 1: maximum roll
	d := &characterData{
		Local:    []nodeTRS{{Rotation: [4]float32{0, 0, 0, 1}}},
		Humanoid: map[string]int{"head": 0},
	}
	c.apply(d)
	if d.Local[0].Rotation == [4]float32{0, 0, 0, 1} {
		t.Fatal("dizzy wobble did not tilt the head")
	}
}

func TestCompanionGazeEasesAndClamps(t *testing.T) {
	c := newCompanionState(nil)
	// A huge request is clamped to the look-at limit, then eased in.
	c.trackGaze(10, -10, 1.0/60.0)
	if c.gazePitch > 0.6+1e-6 || c.gazePitch <= 0 {
		t.Fatalf("gaze pitch = %v, want (0, 0.6]", c.gazePitch)
	}
	if c.gazeYaw < -0.6-1e-6 || c.gazeYaw >= 0 {
		t.Fatalf("gaze yaw = %v, want [-0.6, 0)", c.gazeYaw)
	}
	first := c.gazePitch
	c.trackGaze(0.6, 0, 1.0/60.0)
	if c.gazePitch <= first {
		t.Fatal("gaze did not ease toward the target")
	}
	for i := 0; i < 300; i++ {
		c.trackGaze(0.6, 0, 1.0/60.0)
	}
	if math.Abs(float64(c.gazePitch-0.6)) > 0.01 || math.Abs(float64(c.gazeYaw)) > 0.01 {
		t.Fatalf("gaze did not converge: pitch=%v yaw=%v", c.gazePitch, c.gazeYaw)
	}
}

func TestTrackGazeSaccadeSpringSettlesFast(t *testing.T) {
	c := newCompanionState(nil)
	// A large shift must arrive quickly (most of the way within ~0.5 s),
	// settle inside the look-at limit, and stay there.
	c.trackGaze(0.6, -0.6, 1.0/60.0)
	for i := 0; i < 30; i++ {
		c.trackGaze(0.6, -0.6, 1.0/60.0)
		if c.gazePitch > 0.6 || c.gazeYaw < -0.6 {
			t.Fatalf("gaze overshot the look-at limit: %v/%v", c.gazePitch, c.gazeYaw)
		}
	}
	if c.gazePitch < 0.55 || c.gazeYaw > -0.55 {
		t.Fatalf("gaze = %v/%v after 0.5 s, want a fast saccade arrival near 0.6/-0.6", c.gazePitch, c.gazeYaw)
	}
	for i := 0; i < 120; i++ {
		c.trackGaze(0.6, -0.6, 1.0/60.0)
	}
	if math.Abs(float64(c.gazePitch-0.6)) > 0.005 || math.Abs(float64(c.gazeYaw+0.6)) > 0.005 {
		t.Fatalf("gaze did not settle: %v/%v", c.gazePitch, c.gazeYaw)
	}
	// A hitch (large dt) must not destabilise the spring.
	c.trackGaze(0, 0, 0.25)
	if math.IsNaN(float64(c.gazePitch)) || math.IsInf(float64(c.gazePitch), 0) {
		t.Fatalf("gaze blew up on a large dt: %v", c.gazePitch)
	}
}

func TestTrackGazeThinkingAversion(t *testing.T) {
	c := newCompanionState(nil)
	c.SetPhase("thinking")
	c.aversionDue = 0.01 // fire on the next frame
	peakPitch, peakYaw := float32(0), float32(0)
	for i := 0; i < 120; i++ { // 2 s of thinking with a level target
		c.trackGaze(0, 0, 1.0/60.0)
		if c.gazePitch > peakPitch {
			peakPitch = c.gazePitch
		}
		if c.gazeYaw < peakYaw {
			peakYaw = c.gazeYaw
		}
	}
	// The aversion looks down and aside: pitch rises, yaw goes negative,
	// both through the spring so neither is a snap (peak is bounded).
	if peakPitch < 0.05 {
		t.Fatalf("thinking gaze pitch peaked at %v, want a look-down aversion", peakPitch)
	}
	if peakYaw > -0.02 {
		t.Fatalf("thinking gaze yaw peaked at %v, want a side aversion", peakYaw)
	}
	// Once the phase leaves thinking the gaze returns through the spring.
	c.SetPhase("idle")
	for i := 0; i < 180; i++ {
		c.trackGaze(0, 0, 1.0/60.0)
	}
	if math.Abs(float64(c.gazePitch)) > 0.01 || math.Abs(float64(c.gazeYaw)) > 0.01 {
		t.Fatalf("gaze did not return after thinking: %v/%v", c.gazePitch, c.gazeYaw)
	}
}

func TestPositivePitchLooksDown(t *testing.T) {
	// The gaze sign convention: a positive pitch must rotate the face's
	// forward (+Z) vector downward, which is what gazeTarget asks for when the
	// camera is below the head.
	x, w := quatX(0.36)[0], quatX(0.36)[3]
	// Rotate +Z by the quaternion: v' = v + w*t + q x t, t = 2*(q x v).
	ty, tz := -2*x, float32(0) // 2 * (q.xyz x (0,0,1))
	fy := ty*w + x*tz
	if x < 0 || fy >= 0 {
		t.Fatalf("forward after +pitch = (%.3f, %.3f), want x>0 and a downward y", x, fy)
	}
}

func TestCompanionEyeGazeIsClampedAndDistributed(t *testing.T) {
	c := newCompanionState(nil)
	c.gazePitch = 0.30 // beyond the eye limit
	c.gazeYaw = 0.05
	eyeYaw, eyePitch := c.eyeGaze()
	if eyePitch != 0.175 || eyeYaw != 0.05 {
		t.Fatalf("eye gaze = %v/%v, want clamped pitch 0.175 and full yaw 0.05", eyePitch, eyeYaw)
	}
	id := [4]float32{0, 0, 0, 1}
	d := &characterData{
		Local:    []nodeTRS{{Rotation: id}, {Rotation: id}, {Rotation: id}, {Rotation: id}},
		Humanoid: map[string]int{"head": 0, "leftEye": 1, "rightEye": 2, "neck": 3},
	}
	c.apply(d)
	wantEye := mulQuat(quatY(0.05), quatX(0.175))
	for _, eye := range []int{1, 2} {
		if got := d.Local[eye].Rotation; got != wantEye {
			t.Fatalf("eye %d rotation = %v, want %v", eye, got, wantEye)
		}
	}
	restPitch := float32(0.30 - 0.175)
	wantHead := quatX(restPitch * 0.65)
	for i := range wantHead {
		if diff := d.Local[0].Rotation[i] - wantHead[i]; diff > 1e-6 || diff < -1e-6 {
			t.Fatalf("head rotation = %v, want %v", d.Local[0].Rotation, wantHead)
		}
	}
	wantNeck := quatX(restPitch * 0.35)
	for i := range wantNeck {
		if diff := d.Local[3].Rotation[i] - wantNeck[i]; diff > 1e-6 || diff < -1e-6 {
			t.Fatalf("neck rotation = %v, want %v", d.Local[3].Rotation, wantNeck)
		}
	}
}

func TestEmotionCombosUseOnlyRealPresets(t *testing.T) {
	// mai.vrm presets are happy/angry/sad/relaxed/surprised/aa/ih/ou/ee/oh/
	// blink*/neutral only — no emitted weight may name blush/think/lookUp.
	real := map[string]bool{
		"happy": true, "angry": true, "sad": true, "relaxed": true,
		"surprised": true, "aa": true, "ih": true, "ou": true, "ee": true,
		"oh": true, "neutral": true,
	}
	for name, spec := range emotionSpecs {
		for expr := range spec.weights {
			if !real[expr] {
				t.Fatalf("emotion %q emits %q, which mai.vrm has no preset for", name, expr)
			}
		}
	}
	// Shock: surprised spike + aa jaw drop; intensity scales both.
	w, _ := emotionTargets("shock", 1)
	if absf(w["surprised"]-0.9) > 1e-6 || absf(w["aa"]-0.5) > 1e-6 {
		t.Fatalf("shock = %v", w)
	}
	w, _ = emotionTargets("shock", 0.5)
	if absf(w["aa"]-0.25) > 1e-6 {
		t.Fatalf("shock at 0.5 intensity = %v, want aa scaled to 0.25", w)
	}
	// Flabbergasted: bigger jaw drop than shock.
	w, _ = emotionTargets("flabbergasted", 1)
	if absf(w["aa"]-0.5) > 1e-6 || absf(w["surprised"]-0.8) > 1e-6 {
		t.Fatalf("flabbergasted = %v", w)
	}
	// Shy: happy ~0.32 (no blush), down/aside gaze, head tilt.
	w, _ = emotionTargets("shy", 1)
	if absf(w["happy"]-0.32) > 1e-6 {
		t.Fatalf("shy weights = %v, want happy 0.32 and no blush", w)
	}
	pose, gaze, _ := emotionPoseTargets("shy", 1)
	if gaze.Pitch <= 0.15 || gaze.Yaw >= -0.2 {
		t.Fatalf("shy gaze = %+v, want down (+pitch) and aside (-yaw) aversion", gaze)
	}
	if pose.Roll >= -0.03 || pose.Pitch <= 0.03 {
		t.Fatalf("shy pose = %+v, want a down head tilt with roll", pose)
	}
	// Intensity scales the offsets too.
	_, gazeHalf, _ := emotionPoseTargets("shy", 0.5)
	if absf(gazeHalf.Pitch-gaze.Pitch/2) > 1e-6 {
		t.Fatalf("shy gaze at half intensity = %v, want %v", gazeHalf.Pitch, gaze.Pitch/2)
	}
	// Thinking looks up; flabbergasted recoils (negative lean).
	_, thinkGaze, _ := emotionPoseTargets("thinking", 1)
	if thinkGaze.Pitch >= -0.1 {
		t.Fatalf("thinking gaze pitch = %v, want negative (look up)", thinkGaze.Pitch)
	}
	if _, _, lean := emotionPoseTargets("flabbergasted", 1); lean >= -0.04 {
		t.Fatalf("flabbergasted lean = %v, want a backward recoil", lean)
	}
	if _, _, lean := emotionPoseTargets("frustrated", 1); lean <= 0.03 {
		t.Fatalf("frustrated lean = %v, want a forward fold", lean)
	}
}

func TestEmotionPoseAndGazeDecayToNeutral(t *testing.T) {
	e := newEmotionBlend()
	e.set("flabbergasted", 1)
	for i := 0; i < 60; i++ { // 1 s: blend has arrived
		e.update(1.0/60.0, false)
	}
	if e.current["aa"] < 0.3 || e.leanCur >= -0.03 || e.gazeCur.Pitch >= -0.02 {
		t.Fatalf("flabbergasted not established: aa=%v lean=%v gaze=%+v",
			e.current["aa"], e.leanCur, e.gazeCur)
	}
	// Past the 2.5 s hold plus the 0.8 s decay, everything is neutral again.
	for i := 0; i < 60*4; i++ {
		e.update(1.0/60.0, false)
	}
	if e.current["aa"] > 0.02 || e.current["surprised"] > 0.02 {
		t.Fatalf("weights did not decay: aa=%v surprised=%v", e.current["aa"], e.current["surprised"])
	}
	if absf(e.leanCur) > 0.005 || absf(e.poseCur.Pitch) > 0.005 || absf(e.gazeCur.Pitch) > 0.005 {
		t.Fatalf("pose/gaze/lean did not decay: pose=%+v gaze=%+v lean=%v",
			e.poseCur, e.gazeCur, e.leanCur)
	}
	// Shock decays faster than flabbergasted (short hold by design).
	e.set("shock", 1)
	for i := 0; i < 130; i++ { // ~2.2 s total
		e.update(1.0/60.0, false)
	}
	if e.current["aa"] > 0.05 {
		t.Fatalf("shock aa = %v after 2.2 s, want the spike decayed", e.current["aa"])
	}
}

func TestEmotionGazeOffsetsDriveSaccade(t *testing.T) {
	// Shy: the gaze target gains a down/aside aversion through trackGaze.
	c := newCompanionState(nil)
	c.SetEmotion("shy", 1)
	for i := 0; i < 120; i++ {
		c.emo.update(1.0/60.0, false)
	}
	for i := 0; i < 180; i++ {
		c.trackGaze(0, 0, 1.0/60.0)
	}
	if c.gazePitch < 0.08 || c.gazeYaw > -0.1 {
		t.Fatalf("shy gaze = pitch %v yaw %v, want down/aside", c.gazePitch, c.gazeYaw)
	}
	// Thinking: baseline gaze looks up (phase is idle, so the periodic
	// thinking down-aversion is not what moves this).
	c2 := newCompanionState(nil)
	c2.SetEmotion("thinking", 1)
	for i := 0; i < 180; i++ {
		c2.emo.update(1.0/60.0, false)
		c2.trackGaze(0, 0, 1.0/60.0)
	}
	if c2.gazePitch > -0.05 {
		t.Fatalf("thinking gaze pitch = %v, want a look-up offset", c2.gazePitch)
	}
}

func TestLipSyncIsLastWriterForMouth(t *testing.T) {
	c := newCompanionState(nil)
	c.emo.set("flabbergasted", 1)
	for i := 0; i < 120; i++ {
		c.emo.update(1.0/60.0, false)
	}
	if c.emo.current["aa"] < 0.4 {
		t.Fatalf("setup: emotion aa = %v, want the jaw drop established", c.emo.current["aa"])
	}
	d := &characterData{
		Local:       []nodeTRS{{Rotation: [4]float32{0, 0, 0, 1}}},
		Humanoid:    map[string]int{"head": 0},
		ExprWeights: map[string]float32{},
	}
	c.lip.active = true
	c.viseme, c.mouthOpen = "aa", 0.2
	c.apply(d)
	if got := d.ExprWeights["aa"]; absf(got-0.2) > 1e-6 {
		t.Fatalf("speaking aa = %v, want lip-sync's 0.2 to override the emotion's %v", got, c.emo.current["aa"])
	}
	c.viseme, c.mouthOpen = "ih", 0.8
	c.apply(d)
	if d.ExprWeights["aa"] != 0 || absf(d.ExprWeights["ih"]-0.8) > 1e-6 {
		t.Fatalf("speaking ih: aa=%v ih=%v, want lip-sync shapes only", d.ExprWeights["aa"], d.ExprWeights["ih"])
	}
	// Sentence over: the emotion's jaw drop stands again.
	c.lip.active = false
	c.viseme, c.mouthOpen = "", 0
	c.apply(d)
	if d.ExprWeights["aa"] < 0.4 {
		t.Fatalf("idle aa = %v, want the emotion's jaw drop back", d.ExprWeights["aa"])
	}
}

func TestPlayActionQueuesPhysicalActions(t *testing.T) {
	c := newCompanionState(nil)
	c.PlayAction("jump", 0)
	if len(c.actionQueue) != 1 || c.actionQueue[0].name != "jump" {
		t.Fatalf("jump queue = %v", c.actionQueue)
	}
	if c.reaction != "" {
		t.Fatalf("physical jump set the legacy head beat %q", c.reaction)
	}
	// Aliases and case fold: greet is the wave clip.
	c.PlayAction("Greet", 0)
	if got := c.actionQueue[len(c.actionQueue)-1].name; got != "wave" {
		t.Fatalf("Greet queued %q, want wave", got)
	}
	// Dance carries its requested loop duration.
	c.PlayAction("dance", 2.5)
	last := c.actionQueue[len(c.actionQueue)-1]
	if last.name != "dance" || absf(last.duration-2.5) > 1e-6 {
		t.Fatalf("dance queue = %+v", last)
	}
	// Legacy gestures stay head-beat only, no physical queue entry.
	before := len(c.actionQueue)
	c.PlayAction("nod", 0)
	if len(c.actionQueue) != before || c.reaction != "beat" {
		t.Fatalf("nod: queue grew to %d, reaction=%q", len(c.actionQueue), c.reaction)
	}
	// Bridge shape: {"action":"spin"} reaches the same queue via evAction.
	c2 := newCompanionState(nil)
	c2.handleEvent(ev(evAction, `{"action":"spin"}`))
	if len(c2.actionQueue) != 1 || c2.actionQueue[0].name != "spin" {
		t.Fatalf("evAction spin queue = %v", c2.actionQueue)
	}
}

func TestEmotionReflexesAreOccasionalAndCooldownGated(t *testing.T) {
	c := newCompanionState(nil)
	fired := false
	for i := 0; i < 200 && !fired; i++ {
		c.reflexCooldown = 0
		before := c.reflexCount
		c.SetEmotion("excited", 1)
		fired = c.reflexCount > before
	}
	if !fired {
		t.Fatal("excited never reflexed a clap in 200 tries (p=0.4)")
	}
	found := false
	for _, qa := range c.actionQueue {
		if qa.name == "clap" {
			found = true
		}
	}
	if !found {
		t.Fatalf("excited reflex queued %v, want a clap", c.actionQueue)
	}
	// Cooldown: an immediate second strong emotion cannot fire again.
	count := c.reflexCount
	c.SetEmotion("excited", 1)
	c.SetEmotion("surprised", 1)
	if c.reflexCount != count {
		t.Fatal("reflex fired during its cooldown")
	}
	// Speaking suspends reflexes entirely.
	c.speaking = true
	c.reflexCooldown = 0
	for i := 0; i < 20; i++ {
		c.SetEmotion("excited", 1)
	}
	if c.reflexCount != count {
		t.Fatal("reflex fired while speaking")
	}
	// Surprise -> small hop.
	c.speaking = false
	hopped := false
	for i := 0; i < 300 && !hopped; i++ {
		c.reflexCooldown = 0
		before := c.reflexCount
		c.SetEmotion("surprised", 0.9)
		if c.reflexCount > before {
			hopped = c.actionQueue[len(c.actionQueue)-1].name == "jump"
		}
	}
	if !hopped {
		t.Fatal("surprise never reflexed a small hop in 300 tries (p=0.3)")
	}
}
