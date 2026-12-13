package vrmanim

// Spring-bone physics (VRM hair/skirt/cloth): each joint's tail is simulated
// in world space with Verlet integration plus gravity, spring stiffness
// toward the rest direction, drag and collider push-out. The caller derives
// the joint's local rotation from the simulated tail position. The step
// math matches the three-vrm/UniVRM spring-bone formulation
// (stiffness blending clamped by dt, gravity scaled by dt², inertia scaled
// by 1-drag) so parameters authored for VRM spring bones behave the same
// here as in the reference implementations.

// Collider is a world-space collision shape. A zero-length Tail (center ==
// tail) is a sphere; otherwise a capsule from Center to Tail.
type Collider struct {
	Center Vec3
	Tail   Vec3
	Radius float32
}

// PushOutSphere moves p to the sphere surface when inside.
func PushOutSphere(p, center Vec3, radius float32) Vec3 {
	delta := Sub(p, center)
	dist := Length(delta)
	if dist >= radius || dist < 1e-6 {
		return p
	}
	return Add(center, Scale(delta, radius/dist))
}

// PushOutCapsule moves p outside the capsule a-b when inside.
func PushOutCapsule(p, a, b Vec3, radius float32) Vec3 {
	ab := Sub(b, a)
	ap := Sub(p, a)
	denom := Dot(ab, ab)
	if denom < 1e-12 {
		return PushOutSphere(p, a, radius)
	}
	t := Clamp01(Dot(ap, ab) / denom)
	closest := Add(a, Scale(ab, t))
	return PushOutSphere(p, closest, radius)
}

// StepJoint advances one spring joint's tail by dt (fixed-step caller
// recommended: the Verlet inertia term is per-step). cur/prev are the
// current and previous simulated tail positions in world space; rest is the
// tail's rest world position this step. Returns the next tail position.
// Colliders are world-space shapes the tail is pushed out of.
func StepJoint(cur, prev, rest, gravityDir Vec3, gravityPower, stiffness, drag, dt float32, colliders []Collider) Vec3 {
	next := Add(cur, Scale(Sub(cur, prev), 1-drag))
	next = Add(next, Scale(gravityDir, gravityPower*dt*dt))
	next = Add(next, Scale(Sub(rest, next), Clamp01(stiffness*dt)))
	for _, col := range colliders {
		radius := col.Radius
		if Length(Sub(col.Tail, col.Center)) > 1e-6 {
			next = PushOutCapsule(next, col.Center, col.Tail, radius)
		} else {
			next = PushOutSphere(next, col.Center, radius)
		}
	}
	return next
}
