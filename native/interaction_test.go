package main

import (
	"math"
	"testing"
)

func TestRayCapsuleHitsBody(t *testing.T) {
	// Capsule along +Y, radius 0.2. A ray down -Z through its middle hits the
	// front surface at z = 0.2, i.e. t = 1.8 from z = 2.
	r := ray{Origin: [3]float32{0, 0.5, 2}, Direction: [3]float32{0, 0, -1}}
	got, ok := rayCapsule(r, [3]float32{0, 0, 0}, [3]float32{0, 1, 0}, 0.2)
	if !ok {
		t.Fatal("expected a hit")
	}
	if math.Abs(float64(got)-1.8) > 1e-4 {
		t.Fatalf("expected t=1.8, got %f", got)
	}
}

func TestRayCapsuleHitsEndSphere(t *testing.T) {
	// Ray aimed at the top cap: y = 1.1, 0.1 above the segment end.
	r := ray{Origin: [3]float32{0, 1.1, 2}, Direction: [3]float32{0, 0, -1}}
	_, ok := rayCapsule(r, [3]float32{0, 0, 0}, [3]float32{0, 1, 0}, 0.2)
	if !ok {
		t.Fatal("expected the end sphere to be hit")
	}
}

func TestRayCapsuleMisses(t *testing.T) {
	r := ray{Origin: [3]float32{0.5, 0.5, 2}, Direction: [3]float32{0, 0, -1}}
	if _, ok := rayCapsule(r, [3]float32{0, 0, 0}, [3]float32{0, 1, 0}, 0.2); ok {
		t.Fatal("expected a miss")
	}
	// Behind the ray origin.
	r = ray{Origin: [3]float32{0, 0.5, -2}, Direction: [3]float32{0, 0, -1}}
	if _, ok := rayCapsule(r, [3]float32{0, 0, 0}, [3]float32{0, 1, 0}, 0.2); ok {
		t.Fatal("expected a miss behind the origin")
	}
}

func TestHitPriorityPrefersHead(t *testing.T) {
	capsules := []capsule{
		{Part: partTorso, A: [3]float32{0, 0, 0}, B: [3]float32{0, 1, 0}, Radius: 0.5},
		{Part: partHead, A: [3]float32{0, 1, 0}, B: [3]float32{0, 1.5, 0}, Radius: 0.3},
	}
	// The torso is hit nearer (t ~ 1.54) but the head is within the band and
	// more specific, so a click near the neck is a head pat.
	r := ray{Origin: [3]float32{0, 1.2, 2}, Direction: [3]float32{0, 0, -1}}
	part, _ := hitCapsules(r, capsules)
	if part != partHead {
		t.Fatalf("expected head, got %s", part)
	}

	// A ray clearly at the torso returns the torso.
	r = ray{Origin: [3]float32{0, 0.4, 2}, Direction: [3]float32{0, 0, -1}}
	part, _ = hitCapsules(r, capsules)
	if part != partTorso {
		t.Fatalf("expected torso, got %s", part)
	}
}

func TestCameraRayMatchesProjection(t *testing.T) {
	cam := camera{
		Eye:    [3]float32{0.2, 0.7, 2.5},
		Center: [3]float32{0, 0.7, 0},
		Up:     [3]float32{0, 1, 0},
		FovY:   float32(math.Pi) / 3,
		Aspect: 0.75,
	}
	const w, h = 360, 480
	for _, p := range [][3]float32{{0, 0.7, 0}, {0.3, 1.3, -0.1}, {-0.2, 0.2, 0.05}} {
		px, py := cam.project(p, w, h)
		r := cam.rayFor(px, py, w, h)
		// The point must lie on the ray: (p - origin) parallel to direction.
		d := sub3(p, r.Origin)
		dot := dot3(normalize3(d), r.Direction)
		if dot < 0.999 {
			t.Fatalf("point %v not on the ray for pixel (%d,%d): dot=%f", p, px, py, dot)
		}
	}
}
