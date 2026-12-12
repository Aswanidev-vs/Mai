//go:build windows

package main

import (
	"math"
	"os"
	"testing"

	"github.com/user/mai/native/vrm"
)

// fakeTurnClip is a constant-rotation clip about Y for blending tests.
func fakeTurnClip(name string, dur, angle float32) *animationClip {
	q := quatY(angle)
	return &animationClip{Name: name, Duration: dur, Channels: []animChannel{{
		Bone: "head", Path: pathRotation,
		Keys: []animKey{{Time: 0, Value: q}, {Time: dur, Value: q}},
	}}}
}

// actionTestData is a two-node skeleton: hips root with a head child.
func actionTestData() *characterData {
	mk := func(t [3]float32) characterNode {
		return characterNode{Rest: nodeTRS{Translation: t, Rotation: [4]float32{0, 0, 0, 1}, Scale: [3]float32{1, 1, 1}}}
	}
	d := &characterData{
		Nodes:    []characterNode{mk([3]float32{0, 0.9, 0}), mk([3]float32{0, 0.5, 0})},
		Parents:  []int32{-1, 0},
		Global:   make([]mat4, 2),
		Humanoid: map[string]int{"hips": 0, "head": 1},
	}
	d.Nodes[0].Children = []int{1}
	d.Local = make([]nodeTRS, len(d.Nodes))
	resetIdleLocal(d)
	return d
}

// actionTestRenderer is a minimal poseable renderer: rest idle clip, grounded
// idle body, no companion (tests add one when they need queue draining).
func actionTestRenderer(lib actionLibrary, body *Body) *renderer {
	rest := &animationClip{Name: "rest", Duration: 10}
	r := &renderer{
		charData: actionTestData(),
		idleClip: rest,
		idle:     playbackState{clip: rest, loop: true},
		blink:    newBlinkState(1),
		body:     body,
		idleProc: newProceduralIdle(99),
		frame:    0,
	}
	r.act.lib = lib
	return r
}

func groundedBody() *Body {
	return &Body{Feet: Vec2{X: 500, Y: 800}, Width: 300, Height: 450, Facing: 1, Grounded: true, LandedAt: 100}
}

// stepPlayer advances the player until inactive or maxFrames elapse.
func stepPlayer(p *actionPlayer, locomotion bool, maxFrames int) {
	for i := 0; i < maxFrames && p.active(); i++ {
		p.update(1.0/60.0, locomotion)
	}
}

func TestSpinLifecycleLandsUpright(t *testing.T) {
	p := &actionPlayer{}
	if !p.request("spin", 0, false) {
		t.Fatal("spin request rejected")
	}
	if p.dur != actionSpinDuration {
		t.Fatalf("spin duration = %v, want %v", p.dur, actionSpinDuration)
	}
	var peakYaw, peakWeight float32
	var lastYaw float32
	for i := 0; i < 120 && p.active(); i++ {
		p.update(1.0/60.0, false)
		if !p.active() {
			break
		}
		f := p.proceduralFrame(1)
		lastYaw = f.hips[1]
		if f.hips[1] > peakYaw {
			peakYaw = f.hips[1]
		}
		if p.weight > peakWeight {
			peakWeight = p.weight
		}
	}
	if p.active() {
		t.Fatal("spin never finished")
	}
	// Ease-in-out reaches ~2pi late in the turn, then the action ends.
	if peakYaw < 5.8 {
		t.Fatalf("spin yaw peaked at %v rad, want a near-full turn", peakYaw)
	}
	if peakWeight < 0.99 {
		t.Fatalf("spin weight peaked at %v, want the full envelope mid-action", peakWeight)
	}
	// The last applied frame is a hair short of 2pi; a full turn is the
	// identity rotation, which is exactly the upright landing.
	q := quatFromRotVec([3]float32{0, 2 * math.Pi, 0})
	fwd := quatRotateVec(q, [3]float32{0, 0, 1})
	if absf(fwd[2]-1) > 1e-3 || absf(fwd[0]) > 1e-3 || absf(fwd[1]) > 1e-3 {
		t.Fatalf("full-turn quat rotates forward to %v, want (0,0,1)", fwd)
	}
	if f := p.proceduralFrame(1); f != (actionProceduralFrame{}) {
		t.Fatalf("finished spin still applied offsets %v", f)
	}
	_ = lastYaw
}

func TestBackflipLifecycleLandsUpright(t *testing.T) {
	p := &actionPlayer{lib: actionLibrary{jump: fakeTurnClip("jump", 3.93, 0.2)}}
	if !p.request("backflip", 0, false) {
		t.Fatal("backflip request rejected")
	}
	if p.clip == nil {
		t.Fatal("backflip should borrow the jump clip")
	}
	if p.dur != actionBackflipDuration {
		t.Fatalf("backflip duration = %v, want %v", p.dur, actionBackflipDuration)
	}
	var minPitch, midSample float32
	minPitch = math.MaxFloat32
	midSet := false
	for i := 0; i < 180 && p.active(); i++ {
		p.update(1.0/60.0, false)
		if !p.active() {
			break
		}
		if pitch := p.proceduralFrame(1).hips[0]; pitch < minPitch {
			minPitch = pitch
		}
		if !midSet && p.elapsed >= p.dur/2 {
			midSample = p.sampleTime()
			midSet = true
		}
	}
	if p.active() {
		t.Fatal("backflip never finished")
	}
	if minPitch > -5.8 {
		t.Fatalf("backflip pitch only reached %v rad, want nearly a full backward turn", minPitch)
	}
	// The 3.93 s jump clip is compressed onto the flip arc: halfway through
	// the action the clip is halfway through too.
	if want := float32(3.93 / 2); absf(midSample-want) > 0.15 {
		t.Fatalf("mid-flip clip sample = %v, want ~%v", midSample, want)
	}
	// stop() cannot interrupt a turn: it always lands upright.
	p2 := &actionPlayer{lib: actionLibrary{jump: fakeTurnClip("jump", 3.93, 0.2)}}
	if !p2.request("backflip", 0, false) {
		t.Fatal("second backflip rejected")
	}
	for i := 0; i < 20; i++ {
		p2.update(1.0/60.0, false)
	}
	p2.stop()
	min2 := float32(0)
	for i := 0; i < 180 && p2.active(); i++ {
		p2.update(1.0/60.0, false)
		if !p2.active() {
			break
		}
		if v := p2.proceduralFrame(1).hips[0]; v < min2 {
			min2 = v
		}
	}
	if p2.active() || min2 > -5.8 {
		t.Fatalf("stopped backflip: active=%v minPitch=%v, want a completed turn", p2.active(), min2)
	}

	q := quatFromRotVec([3]float32{-2 * math.Pi, 0, 0})
	up := quatRotateVec(q, [3]float32{0, 1, 0})
	if absf(up[1]-1) > 1e-3 || absf(up[0]) > 1e-3 || absf(up[2]) > 1e-3 {
		t.Fatalf("full backflip quat rotates up to %v, want (0,1,0)", up)
	}
}

func TestBowLifecycleAndStillnessDamping(t *testing.T) {
	peak := func(stillness float32) float32 {
		p := &actionPlayer{}
		if !p.request("bow", 0, false) {
			t.Fatal("bow request rejected")
		}
		var peak float32
		for i := 0; i < 180 && p.active(); i++ {
			p.update(1.0/60.0, false)
			if !p.active() {
				break
			}
			if v := p.proceduralFrame(stillness).spine[0]; v > peak {
				peak = v
			}
		}
		if p.active() {
			t.Fatal("bow never finished")
		}
		return peak
	}
	standPeak := peak(1)
	walkPeak := peak(idleWalkStillness)
	if standPeak < 0.3 {
		t.Fatalf("standing bow spine pitch peaked at %v, want a clear bow", standPeak)
	}
	if walkPeak >= standPeak*0.85 {
		t.Fatalf("walking bow %v not damped below standing %v", walkPeak, standPeak)
	}
}

func TestClipActionBlendsInOutWithoutPop(t *testing.T) {
	lib := actionLibrary{clap: fakeTurnClip("clap", 1.2, math.Pi/2)}
	r := actionTestRenderer(lib, groundedBody())
	if !r.requestAction("clap", 0) {
		t.Fatal("clap request rejected")
	}
	headAngle := func() float32 {
		q := r.charData.Local[1].Rotation
		return 2 * float32(math.Atan2(float64(q[1]), float64(q[3])))
	}
	var peak, maxStep float32
	prev := headAngle()
	for i := 0; i < 240; i++ {
		r.poseCharacter(1.0 / 60.0)
		a := headAngle()
		if step := absf(a - prev); step > maxStep {
			maxStep = step
		}
		prev = a
		if a > peak {
			peak = a
		}
		if !r.act.active() && i > 10 {
			break
		}
	}
	if r.act.active() {
		t.Fatal("clap never finished")
	}
	if peak < 1.35 { // ~90 degrees is 1.57 rad
		t.Fatalf("clap head angle peaked at %v rad, want the clip's ~1.57", peak)
	}
	if maxStep > 0.45 {
		t.Fatalf("head angle stepped %v rad in one frame: blend popped", maxStep)
	}
	if rest := headAngle(); absf(rest) > 0.05 {
		t.Fatalf("head angle after clap = %v, want back at rest", rest)
	}
}

func TestActionQueueReplacesAndWaitsForLocomotion(t *testing.T) {
	lib := actionLibrary{
		wave: fakeTurnClip("wave", 1, 0.5),
		clap: fakeTurnClip("clap", 1, 0.5),
		jump: fakeTurnClip("jump", 1, 0.5),
	}
	p := &actionPlayer{lib: lib}
	// While locomoting, non-jump actions queue instead of fighting the walk.
	if !p.request("wave", 0, true) || p.active() {
		t.Fatalf("wave during locomotion: active=%v queued=%q", p.active(), p.queuedName)
	}
	// A newer request replaces the queued one.
	if !p.request("clap", 0, true) {
		t.Fatal("clap queue rejected")
	}
	if p.queuedName != "clap" {
		t.Fatalf("queued = %q, want clap (latest wins)", p.queuedName)
	}
	p.update(1.0/60.0, true)
	if p.active() {
		t.Fatal("queued clap started during locomotion")
	}
	p.update(1.0/60.0, false)
	if !p.active() || p.name != "clap" {
		t.Fatalf("after locomotion: active=%v name=%q, want clap", p.active(), p.name)
	}
	// While clap plays, spin queues; jump (jump-family) queues behind it but
	// may launch into locomotion once the player frees.
	if !p.request("spin", 0, false) {
		t.Fatal("spin queue rejected")
	}
	for i := 0; i < 300 && p.name != "spin"; i++ {
		p.update(1.0/60.0, false)
	}
	if !p.active() || p.name != "spin" {
		t.Fatalf("queued spin did not start: active=%v name=%q", p.active(), p.name)
	}
	if !p.request("jump", 0, true) {
		t.Fatal("jump queue rejected")
	}
	// Finish spin while "walking": the jump-family queue launches anyway.
	for i := 0; i < 300 && p.name != "jump"; i++ {
		p.update(1.0/60.0, true)
	}
	if !p.active() || p.name != "jump" {
		t.Fatalf("jump-family queue did not launch into locomotion: %q", p.name)
	}
}

func TestAirborneRequestsDropUnlessJumpFamily(t *testing.T) {
	lib := actionLibrary{wave: fakeTurnClip("wave", 1, 0.5), jump: fakeTurnClip("jump", 1, 0.5)}
	body := groundedBody()
	body.Grounded = false
	r := actionTestRenderer(lib, body)
	if r.requestAction("wave", 0) {
		t.Fatal("wave launched mid-airborne")
	}
	if r.requestAction("bow", 0) {
		t.Fatal("bow launched mid-airborne")
	}
	if !r.requestAction("jump", 0) {
		t.Fatal("jump-family action dropped mid-airborne")
	}
	// Carried counts as airborne for the drop rule.
	r2 := actionTestRenderer(lib, &Body{Grounded: false, Grabbed: true, LandedAt: 100})
	if r2.requestAction("clap", 0) {
		t.Fatal("clap launched while carried")
	}
	if !r2.requestAction("backflip", 0) {
		t.Fatal("backflip dropped while carried")
	}
}

func TestMissingClipsDegradeGracefully(t *testing.T) {
	p := &actionPlayer{} // empty library: nothing loaded
	for _, name := range []string{"wave", "clap", "dance"} {
		if p.request(name, 0, false) {
			t.Fatalf("%s started without its clip", name)
		}
		if p.active() {
			t.Fatalf("%s became active without its clip", name)
		}
	}
	// Jump falls back to a procedural hop and lands clean.
	if !p.request("jump", 0, false) {
		t.Fatal("jump fallback hop rejected")
	}
	var peakBob float32
	for i := 0; i < 180 && p.active(); i++ {
		p.update(1.0/60.0, false)
		if !p.active() {
			break
		}
		f := p.proceduralFrame(1)
		if !finiteVec(f.hips) || !finiteVec(f.spine) || math.IsNaN(float64(f.hipsBob)) {
			t.Fatalf("fallback hop produced non-finite frame %v", f)
		}
		if f.hipsBob > peakBob {
			peakBob = f.hipsBob
		}
	}
	if p.active() || peakBob < 0.05 {
		t.Fatalf("fallback hop: active=%v peakBob=%v, want a finished hop", p.active(), peakBob)
	}
	// Through the renderer: a queued wave with no clip is drained and
	// dropped without disturbing the pose.
	r := actionTestRenderer(actionLibrary{}, groundedBody())
	r.companion = newCompanionState(nil)
	r.companion.PlayAction("wave", 0)
	for i := 0; i < 30; i++ {
		r.poseCharacter(1.0 / 60.0)
	}
	if r.act.active() {
		t.Fatal("wave became active without a clip")
	}
	q := r.charData.Local[1].Rotation
	n := float32(math.Sqrt(float64(q[0]*q[0] + q[1]*q[1] + q[2]*q[2] + q[3]*q[3])))
	if math.IsNaN(float64(n)) || absf(n-1) > 1e-3 {
		t.Fatalf("head rotation %v has length %v after dropped wave", q, n)
	}
}

func TestDanceLoopsAtNativeSpeedAndStops(t *testing.T) {
	p := &actionPlayer{lib: actionLibrary{dance: fakeTurnClip("dance", 1.0, 0.5)}}
	if !p.request("dance", 2.5, false) {
		t.Fatal("dance request rejected")
	}
	if !p.loop || p.dur != 2.5 {
		t.Fatalf("dance loop=%v dur=%v, want loop over 2.5s", p.loop, p.dur)
	}
	for i := 0; i < 90; i++ { // 1.5 s: clip has wrapped once at native speed
		p.update(1.0/60.0, false)
	}
	if !p.active() {
		t.Fatal("dance ended before its loop duration")
	}
	if st := p.sampleTime(); absf(st-0.5) > 0.05 {
		t.Fatalf("dance sample at 1.5 s = %v, want ~0.5 (wrapped)", st)
	}
	stepPlayer(p, false, 120)
	if p.active() {
		t.Fatal("dance never ended at its duration")
	}
	// stop() fades a looping clip out instead of cutting.
	if !p.request("dance", 8, false) {
		t.Fatal("second dance rejected")
	}
	for i := 0; i < 30; i++ {
		p.update(1.0/60.0, false)
	}
	p.stop()
	steps := 0
	for p.active() && steps < 60 {
		p.update(1.0/60.0, false)
		steps++
	}
	if p.active() {
		t.Fatal("stop() did not end the dance")
	}
	if steps > 30 {
		t.Fatalf("stop fade took %d frames, want <= ~0.25 s", steps)
	}
}

func TestWalkRunActionsDriveLocomotion(t *testing.T) {
	walk := fakeTurnClip("walk", 1, 0.1)
	rest := &animationClip{Name: "rest", Duration: 10}
	body := groundedBody()
	r := actionTestRenderer(actionLibrary{}, body)
	r.walkClip = walk
	r.idleClip = rest
	if !r.requestAction("walk", 0) {
		t.Fatal("walk action rejected")
	}
	if !body.Walking || body.AnimationState() != "walk" {
		t.Fatalf("after walk action: walking=%v state=%q", body.Walking, body.AnimationState())
	}
	if r.locomotionClip() != walk {
		t.Fatal("locomotionClip did not pick the walk clip under the walk action")
	}
	// handleInput rewrites Walk() from keys every frame; the intent must
	// re-assert itself (applyActionLocomotion runs after it in draw()).
	body.Walk(0, false)
	r.applyActionLocomotion()
	if !body.Walking {
		t.Fatal("walk intent did not re-apply after a Walk(0)")
	}
	if !r.requestAction("run", 0) || !body.Running || body.AnimationState() != "run" {
		t.Fatalf("run action: running=%v state=%q", body.Running, body.AnimationState())
	}
	if !r.requestAction("stop", 0) || r.actionWalk.on {
		t.Fatal("stop did not clear the walk/run intent")
	}
	body.Walk(0, false)
	r.applyActionLocomotion()
	if body.Walking {
		t.Fatal("cleared intent re-applied a walk")
	}
	// Without a physics body, walk/run are unsupported (not errors).
	r2 := actionTestRenderer(actionLibrary{}, nil)
	if r2.requestAction("walk", 0) || r2.requestAction("run", 0) {
		t.Fatal("walk/run accepted without a body")
	}
}

func TestRendererDrainsCompanionAndAutopilotActions(t *testing.T) {
	lib := actionLibrary{clap: fakeTurnClip("clap", 1, 0.5)}
	r := actionTestRenderer(lib, groundedBody())
	r.companion = newCompanionState(nil)
	r.companion.PlayAction("clap", 0)
	r.poseCharacter(1.0 / 60.0)
	if !r.act.active() || r.act.name != "clap" {
		t.Fatalf("companion clap not launched: active=%v name=%q", r.act.active(), r.act.name)
	}
	if len(r.companion.actionQueue) != 0 {
		t.Fatal("companion queue not drained")
	}
	// Autopilot ambient gestures are offered, drained, and cooldown-gated.
	r.act.clear()
	r.autopilot = newAutopilot(3)
	r.autopilot.pendingAction = "bow"
	r.poseCharacter(1.0 / 60.0)
	if !r.act.active() || r.act.name != "bow" {
		t.Fatalf("autopilot bow not launched: %q", r.act.name)
	}
	if r.autopilotActionCooldown <= 0 {
		t.Fatal("autopilot action did not start its cooldown")
	}
	r.autopilot.pendingAction = "spin"
	r.poseCharacter(1.0 / 60.0)
	if r.autopilot.pendingAction != "" {
		t.Fatal("cooldown-gated autopilot action was not consumed")
	}
	if r.act.name != "bow" {
		t.Fatalf("gated spin displaced the bow: %q", r.act.name)
	}
}

func TestAutopilotAmbientRollIsOccasional(t *testing.T) {
	a := newAutopilot(7)
	allowed := map[string]bool{"wave": true, "clap": true, "bow": true}
	count := 0
	for i := 0; i < 400; i++ {
		got := a.rollAmbientAction()
		if got == "" {
			continue
		}
		if !allowed[got] {
			t.Fatalf("ambient action %q not in the allowed set", got)
		}
		count++
	}
	// p=0.18 over 400 rolls: expect ~72. Bounds are +/-5 sigma-ish; the
	// point is "sometimes, not constantly".
	if count < 20 || count > 200 {
		t.Fatalf("ambient actions fired %d/400 times, want occasional", count)
	}
}

// TestActionClipsLoadFromRepoAssets verifies the bundled action clips load
// through the same retargeting path main.go uses, and that discovery finds
// them from the native/ directory. Skipped on partial checkouts.
func TestActionClipsLoadFromRepoAssets(t *testing.T) {
	modelPath := "../internal/server/static/assets/mai.vrm"
	if _, err := os.Stat(modelPath); err != nil {
		t.Skip("mai.vrm asset not present")
	}
	char, err := loadCharacter(modelPath)
	if err != nil {
		t.Fatalf("loadCharacter: %v", err)
	}
	for _, tc := range []struct{ file, label string }{
		{"Jump.vrma", "jump"},
		{"Goodbye.vrma", "wave"},
		{"Clapping.vrma", "clap"},
	} {
		path := "../vrma/" + tc.file
		if _, err := os.Stat(path); err != nil {
			t.Skipf("action clip %s not present", path)
		}
		if got := resolveActionClipPath("", "vrma/"+tc.file); got == "" {
			t.Fatalf("discovery did not find %s from native/", tc.file)
		}
		doc, err := vrm.Load(path)
		if err != nil {
			t.Fatalf("%s: %v", tc.file, err)
		}
		clips := clipsFromVRMA(doc, char.hipsHeight())
		if len(clips) == 0 {
			t.Fatalf("%s: no retargetable clips", tc.file)
		}
		if len(clips[0].Channels) < 10 {
			t.Fatalf("%s: only %d channels retargeted, want a full-body action", tc.file, len(clips[0].Channels))
		}
		if clips[0].Duration < 3.5 || clips[0].Duration > 4.5 {
			t.Fatalf("%s duration = %.2fs, want the probed ~3.93s", tc.file, clips[0].Duration)
		}
		// The clip applies over the real skeleton without NaNs.
		d := char
		for i := range d.Local {
			d.Local[i] = d.Nodes[i].Rest
		}
		clips[0].applyOver(clips[0].Duration/2, d, false)
		for node, trs := range d.Local {
			for _, v := range trs.Rotation {
				if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
					t.Fatalf("%s: node %d rotation %v after apply", tc.file, node, trs.Rotation)
				}
			}
		}
	}
}

func TestActionPlayerHotPathAllocations(t *testing.T) {
	d := idleTestData([3]float32{0.28, 0, 0})
	p := &actionPlayer{lib: actionLibrary{clap: fakeTurnClip("clap", 2, 0.5)}}
	if !p.request("clap", 0, false) {
		t.Fatal("clap request rejected")
	}
	// Warm: grows the blend scratch to the skeleton size.
	for i := 0; i < 5; i++ {
		resetIdleLocal(d)
		p.update(1.0/60.0, false)
		p.applyClip(d)
	}
	allocs := testing.AllocsPerRun(50, func() {
		resetIdleLocal(d)
		p.update(1.0/60.0, false)
		p.applyClip(d)
		p.applyProcedural(d, 1)
	})
	if allocs > 0 {
		t.Fatalf("action hot path allocated %.0f times per call, want 0", allocs)
	}
}
