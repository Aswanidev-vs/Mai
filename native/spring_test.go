package main

import (
	"math"
	"testing"
)

// makeSpringTestData builds a horizontal 2-joint chain along +X: node0 (root)
// -> node1 at (0.2,0,0) -> node2 at (0.3,0,0), so gravity bends it downward.
func makeSpringTestData(gravityPower float32, withCollider bool) *characterData {
	d := &characterData{
		Nodes: []characterNode{
			{Children: []int{1}, Rest: nodeTRS{Rotation: [4]float32{0, 0, 0, 1}, Scale: [3]float32{1, 1, 1}}},
			{Children: []int{2}, Rest: nodeTRS{Translation: [3]float32{0.2, 0, 0}, Rotation: [4]float32{0, 0, 0, 1}, Scale: [3]float32{1, 1, 1}}},
			{Rest: nodeTRS{Translation: [3]float32{0.1, 0, 0}, Rotation: [4]float32{0, 0, 0, 1}, Scale: [3]float32{1, 1, 1}}},
		},
		Parents: []int32{-1, 0, 1},
	}
	d.Local = make([]nodeTRS, len(d.Nodes))
	for i := range d.Nodes {
		d.Local[i] = d.Nodes[i].Rest
	}
	d.Global = make([]mat4, len(d.Nodes))
	d.updateJointMatrices()

	chain := springChain{Name: "test", Joints: []springJoint{{
		Node: 1, TailNode: 2,
		RestTail: [3]float32{0.3, 0, 0}, RestTailLocal: [3]float32{0.3, 0, 0},
		Cur: [3]float32{0.3, 0, 0}, Prev: [3]float32{0.3, 0, 0},
		Stiffness: 0, GravityPower: gravityPower, DragForce: 0.4,
		HitRadius: 0.01, GravityDir: [3]float32{0, -1, 0},
	}}}
	if withCollider {
		chain.Joints[0].Groups = []int{0}
		// Collider on the static root, offset to the tail's rest position, so
		// it cannot chase the simulated tail.
		d.SpringColliders = [][]springCollider{{{
			Node: 0, Radius: 0.2, Offset: [3]float32{0.3, 0, 0},
		}}}
	}
	d.SpringChains = []springChain{chain}
	return d
}

func TestSpringGravityPullsTailDown(t *testing.T) {
	d := makeSpringTestData(9.8, false)
	for i := 0; i < 120; i++ {
		d.updateSprings(1.0 / 60.0)
	}
	j := d.SpringChains[0].Joints[0]
	if j.Cur[1] >= -0.01 {
		t.Fatalf("tail did not sag: cur=%v rest=%v", j.Cur, j.RestTail)
	}
	if d.Local[1].Rotation == ([4]float32{0, 0, 0, 1}) {
		t.Fatal("joint rotation was not changed by the simulation")
	}
}

func TestSpringColliderPushesTailOut(t *testing.T) {
	d := makeSpringTestData(9.8, true)
	for i := 0; i < 120; i++ {
		d.updateSprings(1.0 / 60.0)
	}
	col := d.SpringColliders[0][0]
	center := transformPoint(d.Global[col.Node], [4]float32{col.Offset[0], col.Offset[1], col.Offset[2], 1})
	j := d.SpringChains[0].Joints[0]
	dist := len3(sub3(j.Cur, center))
	if dist < col.Radius+j.HitRadius-1e-3 {
		t.Fatalf("tail inside collider: dist=%f need >= %f", dist, col.Radius+j.HitRadius)
	}
}

func TestSpringZeroGravityKeepsRest(t *testing.T) {
	d := makeSpringTestData(0, false)
	// With no gravity and no stiffness the tail keeps its inertia-free
	// position: the first step must not move it.
	d.updateSprings(1.0 / 60.0)
	if got := d.SpringChains[0].Joints[0].Cur; got != ([3]float32{0.3, 0, 0}) {
		t.Fatalf("tail moved without forces: %v", got)
	}
}

func TestQuatFromToRotatesVector(t *testing.T) {
	cases := [][2][3]float32{
		{{0, 1, 0}, {0, 0, 1}},
		{{1, 0, 0}, {0, 1, 0}},
		{{0, 1, 0}, {0, -1, 0}}, // 180 degrees
	}
	for _, c := range cases {
		q := quatFromTo(c[0], c[1])
		m := quaternion4(q)
		got := [3]float32{
			m[0]*c[0][0] + m[4]*c[0][1] + m[8]*c[0][2],
			m[1]*c[0][0] + m[5]*c[0][1] + m[9]*c[0][2],
			m[2]*c[0][0] + m[6]*c[0][1] + m[10]*c[0][2],
		}
		for k := 0; k < 3; k++ {
			if math.Abs(float64(got[k]-c[1][k])) > 1e-5 {
				t.Fatalf("%v -> %v: got %v", c[0], c[1], got)
			}
		}
	}
}

func TestSpringsAreFrameRateIndependent(t *testing.T) {
	// The same wall-clock time must produce the same tail at 60 and 144 Hz:
	// the fixed-step accumulator, not the frame rate, drives the sim.
	run := func(hz float32) [3]float32 {
		d := makeSpringTestData(9.8, false)
		frames := int(2 * hz) // two seconds
		for i := 0; i < frames; i++ {
			d.updateSprings(1 / hz)
		}
		return d.SpringChains[0].Joints[0].Cur
	}
	a, b := run(60), run(144)
	for i := 0; i < 3; i++ {
		if diff := float32(math.Abs(float64(a[i] - b[i]))); diff > 0.01 {
			t.Fatalf("60 Hz tail %v differs from 144 Hz tail %v", a, b)
		}
	}
}

func TestHeadSpringSettlesWithSlightOvershoot(t *testing.T) {
	now, vel := float32(0), float32(0)
	peak := float32(0)
	for i := 0; i < 240; i++ { // 4 s at 60 Hz
		now, vel = springHead(now, vel, 0.3, 1.0/60.0)
		if now > peak {
			peak = now
		}
	}
	if math.Abs(float64(now-0.3)) > 0.005 {
		t.Fatalf("head spring settled at %v, want 0.3", now)
	}
	if peak <= 0.3 || peak > 0.3*1.15 {
		t.Fatalf("peak %v, want a small overshoot above 0.3", peak)
	}
}
