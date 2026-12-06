package main

import (
	"math"
	"testing"
)

var testBounds = [4]float32{0, 0, 1000, 800}

func testBody(y float32) *Body {
	return &Body{Feet: Vec2{X: 500, Y: y}, Width: 300, Height: 450, Facing: 1}
}

func stepN(b *Body, n int, surfaces []Surface) {
	for i := 0; i < n; i++ {
		b.Step(1.0/60.0, surfaces, testBounds)
	}
}

func TestFallLandsOnSurface(t *testing.T) {
	b := testBody(100)
	surfaces := []Surface{{Left: 0, Right: 1000, Top: 500}}
	stepN(b, 120, surfaces)
	if !b.Grounded {
		t.Fatal("expected to land")
	}
	if b.Feet.Y != 500 {
		t.Fatalf("feet Y = %f, want exactly the surface top 500", b.Feet.Y)
	}
	if b.Surface == nil || b.Surface.Top != 500 {
		t.Fatal("support surface not recorded")
	}
}

func TestFallsThroughGapBetweenSurfaces(t *testing.T) {
	b := testBody(100)
	// Two windows with a gap around x=500.
	surfaces := []Surface{
		{Left: 0, Right: 450, Top: 400},
		{Left: 550, Right: 1000, Top: 400},
	}
	stepN(b, 180, surfaces)
	if b.Grounded && b.Feet.Y < 799 {
		t.Fatalf("landed at %f inside the gap; expected the floor", b.Feet.Y)
	}
	if b.Feet.Y != 800 {
		t.Fatalf("feet Y = %f, want the floor 800", b.Feet.Y)
	}
}

func TestJumpRisesAndLands(t *testing.T) {
	b := testBody(800)
	b.Grounded = true
	stepN(b, 5, nil)
	startY := b.Feet.Y
	b.Jump()
	if b.Grounded {
		t.Fatal("jump should leave the ground")
	}
	minY := startY
	for i := 0; i < 180; i++ {
		b.Step(1.0/60.0, nil, testBounds)
		if b.Feet.Y < minY {
			minY = b.Feet.Y
		}
	}
	if startY-minY < 50 {
		t.Fatalf("jump too small: rose %f", startY-minY)
	}
	if !b.Grounded || b.Feet.Y != 800 {
		t.Fatalf("did not land back: grounded=%v y=%f", b.Grounded, b.Feet.Y)
	}
	if b.Jumping {
		t.Fatal("jumping flag should clear on landing")
	}
}

func TestWalkMovesAndStaysInBounds(t *testing.T) {
	b := testBody(800)
	b.Grounded = true
	b.Walk(1, false)
	stepN(b, 30, nil)
	if b.Feet.X <= 500 {
		t.Fatalf("walking right did not move: %f", b.Feet.X)
	}
	if b.Facing != 1 {
		t.Fatal("facing should be right")
	}

	// Walk left for long enough to hit the left desktop edge.
	b.Walk(-1, false)
	stepN(b, 600, nil)
	if b.Feet.X != testBounds[0] {
		t.Fatalf("feet X = %f, want clamped to %f", b.Feet.X, testBounds[0])
	}

	// Stopping on the ground stops movement.
	b.Walk(0, false)
	stepN(b, 2, nil)
	if b.Vel.X != 0 {
		t.Fatalf("velocity should stop on ground, got %f", b.Vel.X)
	}
}

func TestFollowsMovingSurface(t *testing.T) {
	b := testBody(100)
	surfaces := []Surface{{Left: 0, Right: 1000, Top: 500}}
	stepN(b, 120, surfaces)
	if !b.Grounded {
		t.Fatal("expected to land first")
	}
	// The window moves up by 50.
	surfaces[0].Top = 450
	surfaces[0].Owner = 42
	b.Surface.Owner = 42
	stepN(b, 2, surfaces)
	if !b.Grounded || b.Surface.Top != 450 {
		t.Fatalf("did not follow the moved surface: grounded=%v top=%v", b.Grounded, b.Surface)
	}

	// The window disappears: she falls to the floor.
	stepN(b, 180, nil)
	if b.Feet.Y != 800 {
		t.Fatalf("feet Y = %f, want floor after losing support", b.Feet.Y)
	}
}

func TestGrabSuspendsPhysics(t *testing.T) {
	b := testBody(100)
	b.Grab()
	y := b.Feet.Y
	stepN(b, 30, nil)
	if b.Feet.Y != y {
		t.Fatalf("grabbed body moved: %f -> %f", y, b.Feet.Y)
	}
	b.Release(Vec2{X: 10, Y: 0})
	stepN(b, 180, nil)
	if !b.Grounded || b.Feet.Y != 800 {
		t.Fatalf("released body did not fall: grounded=%v y=%f", b.Grounded, b.Feet.Y)
	}
}

func TestAnimationStateMapping(t *testing.T) {
	b := testBody(800)
	b.Grounded = true
	if s := b.AnimationState(); s != "land" && s != "idle" {
		t.Fatalf("idle/land expected, got %s", s)
	}
	b.Walk(1, false)
	if s := b.AnimationState(); s != "walk" {
		t.Fatalf("walk expected, got %s", s)
	}
	b.Walk(1, true)
	if s := b.AnimationState(); s != "run" {
		t.Fatalf("run expected, got %s", s)
	}
	b.Jump()
	if s := b.AnimationState(); s != "jump" {
		t.Fatalf("jump expected, got %s", s)
	}
	b.Vel.Y = 100
	if s := b.AnimationState(); s != "fall" {
		t.Fatalf("fall expected, got %s", s)
	}
	b.Grab()
	if s := b.AnimationState(); s != "carried" {
		t.Fatalf("carried expected, got %s", s)
	}
}

func TestWindowTopLeftAnchorsFeet(t *testing.T) {
	b := testBody(800)
	b.Feet.X = 400
	tl := b.WindowTopLeft()
	if tl.X != 400-150 || tl.Y != 800-450 {
		t.Fatalf("got %v", tl)
	}
	if math.Abs(float64(tl.Y+b.Height-b.Feet.Y)) > 1e-6 {
		t.Fatal("window bottom must equal feet Y")
	}
}

func TestSittingOnAWindowEdge(t *testing.T) {
	b := testBody(100)
	surfaces := []Surface{{Left: 0, Right: 1000, Top: 500, Owner: 7}}
	stepN(b, 60, surfaces) // fall and land
	if !b.Grounded || b.Feet.Y != 500 {
		t.Fatalf("expected to land on the window edge, feet=%f grounded=%v", b.Feet.Y, b.Grounded)
	}
	if s := b.AnimationState(); s != "land" && s != "idle" {
		t.Fatalf("state %q right after landing", s)
	}
	stepN(b, 180, surfaces) // rest for 3 seconds
	if !b.Sitting {
		t.Fatal("expected to sit after resting on the edge")
	}
	if s := b.AnimationState(); s != "sit" {
		t.Fatalf("sit expected, got %s", s)
	}
	b.Walk(1, false)
	if b.Sitting {
		t.Fatal("walking should stand her up")
	}
	if s := b.AnimationState(); s != "walk" {
		t.Fatalf("walk expected, got %s", s)
	}
}

func TestFallSpeedIsCappedAndNatural(t *testing.T) {
	b := testBody(0)
	bounds := [4]float32{0, 0, 1000, 100000}
	var v float32
	for i := 0; i < 240; i++ { // 4 s of falling
		b.Step(1.0/60.0, nil, bounds)
		v = b.Vel.Y
	}
	if v != maxFallPx {
		t.Fatalf("terminal fall speed = %f, want %f", v, maxFallPx)
	}
	// The cap has to be reached by acceleration, not by a clamp that kills
	// the first frames: after one 60 Hz frame gravity alone is well below it.
	start := testBody(0)
	start.Step(1.0/60.0, nil, bounds)
	if start.Vel.Y <= 0 || start.Vel.Y >= maxFallPx {
		t.Fatalf("first frame fall speed = %f, want 0 < v < %f", start.Vel.Y, maxFallPx)
	}
}

func TestHardLandingBouncesSubtly(t *testing.T) {
	b := testBody(799)
	b.Vel.Y = 1000
	b.Grounded = false
	b.Step(1.0/60.0, nil, testBounds) // cross the floor at 800
	if b.Grounded {
		t.Fatal("a hard landing should rebound instead of stopping dead")
	}
	if b.Vel.Y >= 0 || b.Vel.Y > -bounceMinSpeedPx*0.5 {
		t.Fatalf("rebound velocity = %v, want a small upward bounce", b.Vel.Y)
	}
	// The rebound decays and she settles on the floor.
	for i := 0; i < 120; i++ {
		b.Step(1.0/60.0, nil, testBounds)
	}
	if !b.Grounded || b.Feet.Y != testBounds[3] {
		t.Fatalf("did not settle: grounded=%v feet=%v", b.Grounded, b.Feet.Y)
	}
}

func TestAirDragBleedsHorizontalMomentum(t *testing.T) {
	b := testBody(100)
	b.Vel = Vec2{X: 500, Y: 0}
	b.Grounded = false
	b.Step(1.0/60.0, nil, testBounds)
	want := float32(500) * airDragPerFrame
	if diff := b.Vel.X - want; diff > 1 || diff < -1 {
		t.Fatalf("horizontal velocity after one airborne frame = %v, want ~%v", b.Vel.X, want)
	}
}
