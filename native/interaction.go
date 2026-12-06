//go:build windows

// Character interaction: hitboxes derived from the humanoid skeleton, ray
// picking from the pointer position, and the events the renderer reports back
// to the Go core.
package main

import "math"

// bodyPart identifies what a pointer ray hit. Head, face and hair share the
// head capsule: every one of them means "head" for interaction purposes.
type bodyPart int

const (
	partNone bodyPart = iota
	partHead
	partTorso
	partArm
	partHand
	partLeg
	partFoot
)

func (p bodyPart) String() string {
	switch p {
	case partHead:
		return "head"
	case partTorso:
		return "torso"
	case partArm:
		return "arm"
	case partHand:
		return "hand"
	case partLeg:
		return "leg"
	case partFoot:
		return "foot"
	default:
		return "none"
	}
}

// capsule is one interaction hitbox: a segment A-B with a radius, in model
// space. Rest-pose capsules are built from the same skeleton that is rendered,
// so hitboxes cannot drift from the visible geometry.
type capsule struct {
	Part   bodyPart
	A, B   [3]float32
	Radius float32
}

// ray is a world-space pointer ray.
type ray struct {
	Origin    [3]float32
	Direction [3]float32
}

// hitCapsules returns the part the ray hits. Capsules overlap at joints
// (the neck is inside both the torso and head capsules), so among hits within
// a short distance band of the nearest one, the most specific part wins:
// a click near the head is a head pat, not a chest click.
func hitCapsules(r ray, capsules []capsule) (bodyPart, float32) {
	const band = 1.3
	var hits []struct {
		part bodyPart
		t    float32
	}
	bestT := float32(math.MaxFloat32)
	for _, c := range capsules {
		if t, ok := rayCapsule(r, c.A, c.B, c.Radius); ok {
			hits = append(hits, struct {
				part bodyPart
				t    float32
			}{c.Part, t})
			if t < bestT {
				bestT = t
			}
		}
	}
	if len(hits) == 0 {
		return partNone, 0
	}
	chosen := hits[0]
	for _, h := range hits[1:] {
		if h.t < chosen.t {
			chosen = h
		}
	}
	for _, h := range hits {
		if h.t > bestT*band {
			continue
		}
		hp, np := partPriority(h.part), partPriority(chosen.part)
		if hp > np || (hp == np && h.t < chosen.t) {
			chosen = h
		}
	}
	return chosen.part, chosen.t
}

// partPriority ranks parts by how specific their interaction is.
func partPriority(p bodyPart) int {
	switch p {
	case partHead:
		return 5
	case partHand:
		return 4
	case partArm:
		return 3
	case partTorso:
		return 2
	case partLeg:
		return 1
	default:
		return 0
	}
}

// rayCapsule intersects a ray with a capsule (a segment swept by a sphere).
// Standard closest-approach quadratic clamped to the segment.
func rayCapsule(r ray, a, b [3]float32, radius float32) (float32, bool) {
	ba := sub3(b, a)
	oa := sub3(r.Origin, a)
	baba := dot3(ba, ba)
	if baba < 1e-12 {
		// Degenerate capsule: a sphere at a.
		return raySphere(r, a, radius)
	}
	bard := dot3(ba, r.Direction)
	bao := dot3(ba, oa)
	oao := dot3(oa, oa)
	oard := dot3(oa, r.Direction)

	// Solve |oa + t*d - s*ba|^2 = radius^2 with s clamped to [0,1].
	// For the infinite cylinder part: (d - (bard/baba)*ba) direction.
	a2 := dot3(r.Direction, r.Direction) - bard*bard/baba
	a1 := 2 * (oard - bao*bard/baba)
	a0 := oao - bao*bao/baba - radius*radius

	// Closest point of the ray to segment A end (s = 0).
	if a2 < 1e-9 {
		return 0, false
	}
	disc := a1*a1 - 4*a2*a0
	if disc < 0 {
		return 0, false
	}
	sq := float32(math.Sqrt(float64(disc)))
	t1 := (-a1 - sq) / (2 * a2)
	t2 := (-a1 + sq) / (2 * a2)

	for _, t := range []float32{t1, t2} {
		if t < 0 {
			continue
		}
		// Parameter along the segment at this t, clamped to the capsule body.
		s := (bao + t*bard) / baba
		if s >= 0 && s <= 1 {
			return t, true
		}
		// Outside the body: test the end sphere.
		if s < 0 {
			if st, ok := raySphere(r, a, radius); ok {
				return st, true
			}
		} else {
			if st, ok := raySphere(r, b, radius); ok {
				return st, true
			}
		}
	}
	return 0, false
}

// raySphere intersects a ray with a sphere, returning the near hit distance.
func raySphere(r ray, center [3]float32, radius float32) (float32, bool) {
	oc := sub3(r.Origin, center)
	b := dot3(oc, r.Direction)
	c := dot3(oc, oc) - radius*radius
	h := b*b - c
	if h < 0 {
		return 0, false
	}
	sq := float32(math.Sqrt(float64(h)))
	t := -b - sq
	if t < 0 {
		t = -b + sq
	}
	if t < 0 {
		return 0, false
	}
	return t, true
}

func sub3(a, b [3]float32) [3]float32 {
	return [3]float32{a[0] - b[0], a[1] - b[1], a[2] - b[2]}
}

func add3(a, b [3]float32) [3]float32 {
	return [3]float32{a[0] + b[0], a[1] + b[1], a[2] + b[2]}
}

func scale3(a [3]float32, s float32) [3]float32 {
	return [3]float32{a[0] * s, a[1] * s, a[2] * s}
}

func dot3(a, b [3]float32) float32 {
	return a[0]*b[0] + a[1]*b[1] + a[2]*b[2]
}

func cross3(a, b [3]float32) [3]float32 {
	return [3]float32{a[1]*b[2] - a[2]*b[1], a[2]*b[0] - a[0]*b[2], a[0]*b[1] - a[1]*b[0]}
}

func normalize3(a [3]float32) [3]float32 {
	l := float32(math.Sqrt(float64(dot3(a, a))))
	if l < 1e-9 {
		return a
	}
	return scale3(a, 1/l)
}

// camera is the fixed companion camera. Ray generation uses the same
// parameters as the projection, so picking and rendering cannot disagree.
type camera struct {
	Eye, Center [3]float32
	Up          [3]float32
	FovY        float32
	Aspect      float32
}

// rayFor converts a pointer position in the window's client pixels into a
// world-space ray.
func (c camera) rayFor(px, py, width, height int32) ray {
	ndcX := 2*float32(px)/float32(width) - 1
	ndcY := 2*float32(py)/float32(height) - 1 // Vulkan NDC: +Y is down
	tanHalf := float32(math.Tan(float64(c.FovY) / 2))

	forward := normalize3(sub3(c.Center, c.Eye))
	right := normalize3(cross3(forward, c.Up))
	up := cross3(right, forward)

	// Matches perspective4: x scales by aspect, y is flipped for Vulkan's
	// y-down NDC.
	dir := add3(forward, add3(scale3(right, ndcX*c.Aspect*tanHalf), scale3(up, -ndcY*tanHalf)))
	return ray{Origin: c.Eye, Direction: normalize3(dir)}
}

// project maps a model-space point to client pixels (inverse of rayFor).
func (c camera) project(p [3]float32, width, height int32) (int32, int32) {
	proj := perspective4(c.FovY, c.Aspect, 0.01, 100)
	view := lookAt4(c.Eye, c.Center, c.Up)
	m := mul4(proj, view)
	cx := m[0]*p[0] + m[4]*p[1] + m[8]*p[2] + m[12]
	cy := m[1]*p[0] + m[5]*p[1] + m[9]*p[2] + m[13]
	cw := m[3]*p[0] + m[7]*p[1] + m[11]*p[2] + m[15]
	if cw <= 0 {
		return -1, -1
	}
	ndcX, ndcY := cx/cw, cy/cw
	return int32((ndcX + 1) / 2 * float32(width)), int32((ndcY + 1) / 2 * float32(height))
}

// lookAt4 builds a right-handed view matrix looking from eye to center.
func lookAt4(eye, center, up [3]float32) mat4 {
	f := normalize3(sub3(center, eye))
	s := normalize3(cross3(f, up))
	u := cross3(s, f)
	m := identity4()
	m[0], m[4], m[8] = s[0], s[1], s[2]
	m[1], m[5], m[9] = u[0], u[1], u[2]
	m[2], m[6], m[10] = -f[0], -f[1], -f[2]
	m[12], m[13], m[14] = -dot3(s, eye), -dot3(u, eye), dot3(f, eye)
	return m
}
