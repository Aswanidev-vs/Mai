package main

import (
	"math"
	"testing"

	vk "github.com/user/mai/native/third_party/vk"
)

func TestChannelSampleRotationSlerp(t *testing.T) {
	// 90 degrees around Y: identity -> (0, sin45, 0, cos45).
	half := float32(math.Sqrt2 / 2)
	ch := animChannel{
		Bone: "head", Path: pathRotation,
		Keys: []animKey{
			{Time: 0, Value: [4]float32{0, 0, 0, 1}},
			{Time: 1, Value: [4]float32{0, half, 0, half}},
		},
	}
	mid := ch.sample(0.5)
	// Halfway is 45 degrees: (0, sin22.5, 0, cos22.5).
	want := float32(math.Sin(math.Pi / 8))
	wantW := float32(math.Cos(math.Pi / 8))
	if math.Abs(float64(mid[1]-want)) > 1e-5 || math.Abs(float64(mid[3]-wantW)) > 1e-5 {
		t.Fatalf("mid slerp = %v, want y=%f w=%f", mid, want, wantW)
	}
	// Clamping outside the key range.
	if got := ch.sample(-1); got != [4]float32{0, 0, 0, 1} {
		t.Fatalf("before first key = %v", got)
	}
	if got := ch.sample(2); got != [4]float32{0, half, 0, half} {
		t.Fatalf("after last key = %v", got)
	}
}

func TestChannelSampleTranslationLerp(t *testing.T) {
	ch := animChannel{Bone: "hips", Path: pathTranslation, Keys: []animKey{
		{Time: 0, Value: [4]float32{0, 0, 0, 0}},
		{Time: 2, Value: [4]float32{1, 2, 3, 0}},
	}}
	got := ch.sample(1)
	if got != [4]float32{0.5, 1, 1.5, 0} {
		t.Fatalf("got %v", got)
	}
}

func TestClipApplyResetsToRest(t *testing.T) {
	d := &characterData{
		Nodes: []characterNode{
			{Rest: nodeTRS{Rotation: [4]float32{0, 0, 0, 1}, Scale: [3]float32{1, 1, 1}}},
			{Rest: nodeTRS{Rotation: [4]float32{0, 0, 0, 1}, Scale: [3]float32{1, 1, 1}}},
		},
		Local:    make([]nodeTRS, 2),
		Humanoid: map[string]int{"head": 1},
	}
	clip := &animationClip{
		Duration: 1,
		Channels: []animChannel{{
			Bone: "head", Path: pathRotation,
			Keys: []animKey{{Time: 0, Value: [4]float32{0, 0.5, 0, 0.5}}, {Time: 1, Value: [4]float32{0, 0.7, 0, 0.7}}},
		}},
	}
	clip.apply(0.5, d)
	first := d.Local[1].Rotation
	clip.apply(0, d)
	second := d.Local[1].Rotation
	if first == second {
		t.Fatal("applying a different time should change the pose")
	}
	// A clip with no channel for a node leaves it at rest.
	if d.Local[0] != d.Nodes[0].Rest {
		t.Fatalf("untouched node = %v, want rest %v", d.Local[0], d.Nodes[0].Rest)
	}
}

func TestPlaybackLoopAndFinish(t *testing.T) {
	p := playbackState{clip: &animationClip{Duration: 1}, loop: true}
	for i := 0; i < 150; i++ {
		if p.advance(1.0 / 60.0) {
			t.Fatal("looping clip must not finish")
		}
	}
	if p.time < 0 || p.time > 1 {
		t.Fatalf("looped time out of range: %f", p.time)
	}
	one := playbackState{clip: &animationClip{Duration: 0.5}, loop: false}
	finished := false
	for i := 0; i < 60 && !finished; i++ {
		finished = one.advance(1.0 / 60.0)
	}
	if !finished {
		t.Fatal("one-shot clip should finish")
	}
}

func TestLocomotionClipUsesDirectionOfTravel(t *testing.T) {
	front, left, right := &animationClip{}, &animationClip{}, &animationClip{}
	r := &renderer{
		body:          &Body{Walking: true, Facing: -1, Grounded: true},
		idleClip:      &animationClip{},
		walkClip:      front,
		walkLeftClip:  left,
		walkRightClip: right,
	}
	if got := r.locomotionClip(); got != left {
		t.Fatalf("walking left = %p, want the left profile %p", got, left)
	}
	r.body.Facing = 1
	if got := r.locomotionClip(); got != right {
		t.Fatalf("walking right = %p, want the right profile %p", got, right)
	}
	// Without a directional clip the front walk is the fallback.
	r.walkRightClip = nil
	if got := r.locomotionClip(); got != front {
		t.Fatalf("fallback = %p, want the front walk %p", got, front)
	}
	r.body.Walking = false
	if got := r.locomotionClip(); got != r.idleClip {
		t.Fatal("standing still should use the idle clip")
	}
}

func TestGazeTargetLooksDownAtTheCamera(t *testing.T) {
	head := identity4()
	head[13] = 1.4 // head height in metres
	r := &renderer{
		charData: &characterData{
			Humanoid:  map[string]int{"head": 0},
			Global:    []mat4{head},
			BoundsMin: [3]float32{-0.65, 0, -0.14},
			BoundsMax: [3]float32{0.65, 1.535, 0.148},
		},
		extent: vk.Extent2D{Width: 520, Height: 720},
	}
	pitch, yaw := r.gazeTarget()
	if pitch <= 0.1 {
		t.Fatalf("pitch = %v, want a positive (downward) look toward the mid-body camera", pitch)
	}
	if yaw != 0 {
		t.Fatalf("yaw = %v, want 0 for a centred head", yaw)
	}
}

func TestBlinkStateClosesAndReopens(t *testing.T) {
	b := newBlinkState(7)
	var peak float32
	blinks := 0
	prev := float32(0)
	for i := 0; i < 60*60; i++ { // one minute at 60 Hz
		w := b.update(1.0 / 60.0)
		if w > 0 && prev == 0 {
			blinks++
		}
		if w > peak {
			peak = w
		}
		prev = w
	}
	// Random 2.5-6 s intervals: roughly 10-24 blinks a minute.
	if blinks < 8 || blinks > 30 {
		t.Fatalf("%d blinks in 60 s, want ~10-24", blinks)
	}
	if peak < 0.9 {
		t.Fatalf("peak eyelid weight = %v, want a full blink somewhere", peak)
	}
}

func TestBlinkStateVariesBySeed(t *testing.T) {
	a, b := newBlinkState(1), newBlinkState(2)
	first := func(s *blinkState) int {
		for i := 0; i < 600; i++ {
			if s.update(1.0/60.0) > 0 {
				return i
			}
		}
		return -1
	}
	fa, fb := first(a), first(b)
	if fa < 0 || fb < 0 {
		t.Fatalf("no blink within 10 s: %d/%d", fa, fb)
	}
	if fa == fb {
		t.Fatalf("both seeds blinked first on frame %d", fa)
	}
}

func TestCrossfadeBlendsTowardTheNewClip(t *testing.T) {
	half := float32(math.Sqrt2 / 2)
	d := &characterData{
		Nodes:    []characterNode{{Rest: nodeTRS{Rotation: [4]float32{0, 0, 0, 1}, Scale: [3]float32{1, 1, 1}}}},
		Parents:  []int32{-1},
		Local:    make([]nodeTRS, 1),
		Global:   make([]mat4, 1),
		Humanoid: map[string]int{"head": 0},
	}
	rest := &animationClip{Name: "rest", Duration: 10}
	turn := &animationClip{Name: "turn", Duration: 10, Channels: []animChannel{{
		Bone: "head", Path: pathRotation,
		Keys: []animKey{{Time: 0, Value: [4]float32{0, half, 0, half}}, {Time: 10, Value: [4]float32{0, half, 0, half}}},
	}}}
	r := &renderer{
		charData: d,
		idle:     playbackState{clip: rest, loop: true},
		blink:    newBlinkState(1),
	}
	r.setLocomotion(turn)
	if r.prev.clip != rest {
		t.Fatal("the outgoing clip was not kept for the fade")
	}
	prevAngle := float32(0)
	for i := 0; i < 16; i++ { // 0.27 s > fadeSeconds
		r.poseCharacter(1.0 / 60.0)
		q := d.Local[0].Rotation
		angle := 2 * float32(math.Atan2(float64(q[1]), float64(q[3])))
		if i > 0 && angle < prevAngle-1e-4 {
			t.Fatalf("blend went backwards at frame %d: %v -> %v", i, prevAngle, angle)
		}
		prevAngle = angle
	}
	if math.Abs(float64(prevAngle-math.Pi/2)) > 0.02 {
		t.Fatalf("final head angle = %v, want the new clip's 90 degrees", prevAngle)
	}
	if r.fadeLeft > 0 || r.prev.clip != nil {
		t.Fatalf("fade did not finish: left=%v prev=%v", r.fadeLeft, r.prev.clip)
	}
}
