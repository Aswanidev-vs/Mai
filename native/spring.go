//go:build windows

// Spring bone simulation (VRM hair/skirt physics). Each joint's tail is
// simulated in world space with Verlet integration plus gravity, spring
// stiffness toward the rest direction, drag and collider push-out. The joint's
// local rotation is then derived so its tail points at the simulated position.
package main

import "math"

// springCollider is a world-space collision shape attached to a node.
type springCollider struct {
	Node   int
	Radius float32
	Offset [3]float32
	Tail   [3]float32 // non-zero length = capsule
}

// springJoint is one simulated joint of a chain.
type springJoint struct {
	Node          int
	TailNode      int // node whose position is the tail, -1 = virtual tail
	RestTail      [3]float32
	RestTailLocal [3]float32 // rest tail in the parent joint's space
	Cur, Prev     [3]float32
	Stiffness     float32
	GravityPower  float32
	DragForce     float32
	HitRadius     float32
	GravityDir    [3]float32
	Groups        []int
}

// springChain is one spring bone (a hair strand, a skirt flap, ...).
type springChain struct {
	Name   string
	Joints []springJoint
}

// initSprings builds simulation state from the rest pose. Must run after the
// skeleton globals exist.
func (d *characterData) initSprings(bones []springBoneDef, colliderGroups [][]springCollider) {
	if len(bones) == 0 {
		return
	}
	d.SpringColliders = colliderGroups
	for _, bone := range bones {
		chain := springChain{Name: bone.Name}
		for i, j := range bone.Joints {
			tailNode := -1
			if i+1 < len(bone.Joints) {
				tailNode = bone.Joints[i+1].Node
			}
			sj := springJoint{
				Node: j.Node, TailNode: tailNode,
				Stiffness: j.Stiffness, GravityPower: j.GravityPower,
				DragForce: j.DragForce, HitRadius: j.HitRadius,
				GravityDir: j.GravityDir, Groups: bone.ColliderGroups,
			}
			if sj.GravityDir == ([3]float32{}) {
				sj.GravityDir = [3]float32{0, -1, 0}
			}
			if j.Node >= 0 && j.Node < len(d.Global) {
				jointPos := positionOf(d.Global[j.Node])
				if tailNode >= 0 {
					sj.RestTail = positionOf(d.Global[tailNode])
				} else {
					// Virtual tail: extend along the last segment direction.
					dir := [3]float32{0, 0.02, 0}
					if i > 0 {
						prev := positionOf(d.Global[bone.Joints[i-1].Node])
						dir = normalize3(sub3(jointPos, prev))
						segLen := len3(sub3(jointPos, prev))
						dir = scale3(dir, -segLen)
					}
					sj.RestTail = add3(jointPos, dir)
				}
				parent := int32(-1)
				if j.Node < len(d.Parents) {
					parent = d.Parents[j.Node]
				}
				parentRest := identity4()
				if parent >= 0 {
					parentRest = d.Global[parent]
				}
				sj.RestTailLocal = inverseTransformPoint(parentRest, sj.RestTail)
			}
			sj.Cur = sj.RestTail
			sj.Prev = sj.RestTail
			chain.Joints = append(chain.Joints, sj)
		}
		if len(chain.Joints) > 0 {
			d.SpringChains = append(d.SpringChains, chain)
		}
	}
}

// springSubstep is the fixed simulation step. The Verlet inertia term is per
// step, so running the sim at a fixed rate from an accumulator keeps hair
// behaviour identical at any frame rate (and unchanged from its 60 Hz tuning).
const springSubstep = 1.0 / 60.0

// updateSprings advances the simulation by dt and writes the resulting local
// rotations. The caller rebuilds the palette afterwards.
func (d *characterData) updateSprings(dt float32) {
	if len(d.SpringChains) == 0 {
		return
	}
	if dt <= 0 {
		dt = springSubstep
	}
	if dt > 0.05 {
		dt = 0.05
	}
	d.springAccum += dt
	for d.springAccum >= springSubstep {
		d.stepSprings(springSubstep)
		d.springAccum -= springSubstep
	}
}

// stepSprings is one fixed-step pass of every chain.
func (d *characterData) stepSprings(dt float32) {
	for ci := range d.SpringChains {
		chain := &d.SpringChains[ci]
		for ji := range chain.Joints {
			j := &chain.Joints[ji]
			if j.Node < 0 || j.Node >= len(d.Global) {
				continue
			}
			jointWorld := d.Global[j.Node]
			jointPos := positionOf(jointWorld)
			parent := int32(-1)
			if j.Node < len(d.Parents) {
				parent = d.Parents[j.Node]
			}
			parentWorld := identity4()
			if parent >= 0 {
				parentWorld = d.Global[parent]
			}

			curTail := j.Cur
			if j.TailNode >= 0 && j.TailNode < len(d.Global) {
				curTail = positionOf(d.Global[j.TailNode])
			}
			restTail := transformPoint(parentWorld, [4]float32{j.RestTailLocal[0], j.RestTailLocal[1], j.RestTailLocal[2], 1})

			// Verlet integration with inertia (drag), gravity and stiffness.
			next := add3(curTail, scale3(sub3(curTail, j.Prev), 1-j.DragForce))
			next = add3(next, scale3(j.GravityDir, j.GravityPower*dt*dt))
			next = add3(next, scale3(sub3(restTail, next), clamp01(j.Stiffness*dt)))

			// Colliders push the tail out of the shapes.
			for _, g := range j.Groups {
				if g < 0 || g >= len(d.SpringColliders) {
					continue
				}
				for _, col := range d.SpringColliders[g] {
					if col.Node < 0 || col.Node >= len(d.Global) {
						continue
					}
					colWorld := d.Global[col.Node]
					center := transformPoint(colWorld, [4]float32{col.Offset[0], col.Offset[1], col.Offset[2], 1})
					radius := col.Radius + j.HitRadius
					if len3(col.Tail) > 1e-6 {
						tail := transformPoint(colWorld, [4]float32{col.Tail[0], col.Tail[1], col.Tail[2], 1})
						next = pushOutCapsule(next, center, tail, radius)
					} else {
						next = pushOutSphere(next, center, radius)
					}
				}
			}

			// Rotate the joint so its tail points at the simulated position.
			currentDir := normalize3(sub3(curTail, jointPos))
			desiredDir := normalize3(sub3(next, jointPos))
			if dot3(currentDir, currentDir) > 0.5 && dot3(desiredDir, desiredDir) > 0.5 {
				qLocal := quatFromTo(
					inverseRotate(parentWorld, currentDir),
					inverseRotate(parentWorld, desiredDir),
				)
				d.Local[j.Node].Rotation = quatMul(qLocal, d.Local[j.Node].Rotation)
			}

			j.Prev = curTail
			j.Cur = next

			// Children must see the new rotation before the next joint runs.
			d.updateSubtree(j.Node)
		}
	}
}

// pushOutSphere moves p to the sphere surface when inside.
func pushOutSphere(p, center [3]float32, radius float32) [3]float32 {
	delta := sub3(p, center)
	dist := len3(delta)
	if dist >= radius || dist < 1e-6 {
		return p
	}
	return add3(center, scale3(delta, radius/dist))
}

// pushOutCapsule moves p outside the capsule a-b when inside.
func pushOutCapsule(p, a, b [3]float32, radius float32) [3]float32 {
	ab := sub3(b, a)
	ap := sub3(p, a)
	denom := dot3(ab, ab)
	if denom < 1e-12 {
		return pushOutSphere(p, a, radius)
	}
	t := clamp01(dot3(ap, ab) / denom)
	closest := add3(a, scale3(ab, t))
	return pushOutSphere(p, closest, radius)
}

// updateSubtree recomputes the world matrices below idx after a local change.
func (d *characterData) updateSubtree(idx int) {
	if idx < 0 || idx >= len(d.Nodes) {
		return
	}
	var walk func(i int, parent mat4)
	walk = func(i int, parent mat4) {
		l := d.Local[i]
		local := mul4(translation4(l.Translation[0], l.Translation[1], l.Translation[2]),
			mul4(quaternion4(l.Rotation), scale4(l.Scale[0], l.Scale[1], l.Scale[2])))
		g := mul4(parent, local)
		d.Global[i] = g
		for _, child := range d.Nodes[i].Children {
			walk(child, g)
		}
	}
	parent := identity4()
	if p := d.Parents[idx]; p >= 0 {
		parent = d.Global[p]
	}
	walk(idx, parent)
}

// transformPoint applies a 4x4 matrix to a point.
func transformPoint(m mat4, p [4]float32) [3]float32 {
	return [3]float32{
		m[0]*p[0] + m[4]*p[1] + m[8]*p[2] + m[12]*p[3],
		m[1]*p[0] + m[5]*p[1] + m[9]*p[2] + m[13]*p[3],
		m[2]*p[0] + m[6]*p[1] + m[10]*p[2] + m[14]*p[3],
	}
}

// inverseTransformPoint maps a world point into m's space.
func inverseTransformPoint(m mat4, p [3]float32) [3]float32 {
	// Rotation is orthonormal after scale normalization; translation inverted.
	x := normalize3([3]float32{m[0], m[1], m[2]})
	y := normalize3([3]float32{m[4], m[5], m[6]})
	z := normalize3([3]float32{m[8], m[9], m[10]})
	t := [3]float32{m[12], m[13], m[14]}
	q := sub3(p, t)
	return [3]float32{dot3(x, q), dot3(y, q), dot3(z, q)}
}

// inverseRotate applies the inverse of m's rotation to a direction.
func inverseRotate(m mat4, v [3]float32) [3]float32 {
	x := normalize3([3]float32{m[0], m[1], m[2]})
	y := normalize3([3]float32{m[4], m[5], m[6]})
	z := normalize3([3]float32{m[8], m[9], m[10]})
	return [3]float32{dot3(x, v), dot3(y, v), dot3(z, v)}
}

// quatFromTo returns the rotation taking unit vector a to unit vector b.
func quatFromTo(a, b [3]float32) [4]float32 {
	d := dot3(a, b)
	if d > 0.9999 {
		return [4]float32{0, 0, 0, 1}
	}
	if d < -0.9999 {
		axis := cross3(a, [3]float32{1, 0, 0})
		if dot3(axis, axis) < 1e-6 {
			axis = cross3(a, [3]float32{0, 0, 1})
		}
		axis = normalize3(axis)
		return [4]float32{axis[0], axis[1], axis[2], 0}
	}
	axis := cross3(a, b)
	s := float32(math.Sqrt(float64(2 * (1 + d))))
	inv := 1 / s
	return [4]float32{axis[0] * inv, axis[1] * inv, axis[2] * inv, s * 0.5}
}

// quatMul composes rotations: qMul(p, q) applies q then p.
func quatMul(p, q [4]float32) [4]float32 {
	return [4]float32{
		p[3]*q[0] + p[0]*q[3] + p[1]*q[2] - p[2]*q[1],
		p[3]*q[1] - p[0]*q[2] + p[1]*q[3] + p[2]*q[0],
		p[3]*q[2] + p[0]*q[1] - p[1]*q[0] + p[2]*q[3],
		p[3]*q[3] - p[0]*q[0] - p[1]*q[1] - p[2]*q[2],
	}
}

func positionOf(m mat4) [3]float32 {
	return [3]float32{m[12], m[13], m[14]}
}

func len3(a [3]float32) float32 {
	return float32(math.Sqrt(float64(dot3(a, a))))
}

func clamp01(v float32) float32 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}
