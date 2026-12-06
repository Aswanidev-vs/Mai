//go:build windows

package main

import "testing"

var behaviorBounds = [4]float32{0, 0, 1000, 800}

func floorBody() *Body {
	b := &Body{Feet: Vec2{X: 500, Y: 800}, Width: 300, Height: 450, Facing: 1, Grounded: true}
	return b
}

// advance runs the autopilot and physics for n frames.
func advance(a *autopilot, b *Body, n int, surfaces []Surface, suspended bool) {
	for i := 0; i < n; i++ {
		a.Update(1.0/60.0, b, surfaces, behaviorBounds, suspended)
		b.Step(1.0/60.0, surfaces, behaviorBounds)
	}
}

func TestAutopilotIsDeterministic(t *testing.T) {
	a1, a2 := newAutopilot(7), newAutopilot(7)
	for i := 0; i < 20; i++ {
		if a1.rand01() != a2.rand01() {
			t.Fatal("same seed produced different sequences")
		}
	}
}

func TestAutopilotSuspendedLeavesHerAlone(t *testing.T) {
	a := newAutopilot(1)
	b := floorBody()
	b.Walking = true // the user's arrow key owns this walk
	advance(a, b, 10, nil, true)
	if !b.Walking {
		t.Fatal("autopilot cleared a walk it does not own")
	}
	if a.pause <= 0 {
		t.Fatal("suspension did not start a pause")
	}
}

func TestAutopilotWalksTowardTarget(t *testing.T) {
	a := newAutopilot(2)
	b := floorBody()
	a.state = bWalk
	a.targetX = b.Feet.X + 200
	advance(a, b, 5, nil, false)
	if !b.Walking || b.Facing != 1 {
		t.Fatalf("walking=%v facing=%v, want a walk to the right", b.Walking, b.Facing)
	}
	a.targetX = b.Feet.X - 200
	advance(a, b, 1, nil, false)
	if b.Facing != -1 {
		t.Fatalf("facing = %v after reversing the target", b.Facing)
	}
}

func TestAutopilotJumpsOntoReachablePerch(t *testing.T) {
	a := newAutopilot(3)
	b := floorBody()
	perch := Surface{Left: 400, Right: 600, Top: 720, Owner: 42} // 80 px up
	surfaces := []Surface{perch}
	a.state = bWalk
	a.climb = &surfaces[0]
	a.targetX = 500                     // directly under the ledge
	advance(a, b, 240, surfaces, false) // up to 4 s
	if !b.Grounded {
		t.Fatalf("did not land: feet=(%v,%v)", b.Feet.X, b.Feet.Y)
	}
	if b.Feet.Y != perch.Top {
		t.Fatalf("feet Y = %v, want the perch top %v", b.Feet.Y, perch.Top)
	}
}

func TestAutopilotRestsAndSits(t *testing.T) {
	a := newAutopilot(4)
	b := floorBody()
	sat := false
	for i := 0; i < 600 && !sat; i++ { // 10 s
		a.Update(1.0/60.0, b, nil, behaviorBounds, false)
		b.Step(1.0/60.0, nil, behaviorBounds)
		sat = b.Sitting
	}
	if !sat {
		t.Fatal("she never sat down during a rest")
	}
}
