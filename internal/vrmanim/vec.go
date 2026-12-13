// Package vrmanim is Mai's renderer-agnostic VRM humanoid animation math:
// vector/quaternion primitives, spring-bone physics, FABRIK, clip blending
// helpers and the lipsync schedule/envelope. It was extracted from the
// native Vulkan renderer's inline implementations (native/spring.go,
// native/idle.go, native/animation.go, native/lipsync.go) so both the
// native renderer and future tooling share one tested implementation
// instead of drifting copies. No rendering, windowing or OS dependencies.
//
// Conventions (matching the native renderer and three.js glTF): vectors are
// [3]float32, quaternions are [4]float32 xyzw, and Mul(p, q) applies q first
// and then p (Hamilton product), i.e. Mul(p,q) == p ∘ q.
package vrmanim

import "math"

// Vec3 is a 3D vector / point.
type Vec3 = [3]float32

// Quat is a quaternion in xyzw order.
type Quat = [4]float32

func Add(a, b Vec3) Vec3 { return Vec3{a[0] + b[0], a[1] + b[1], a[2] + b[2]} }
func Sub(a, b Vec3) Vec3 { return Vec3{a[0] - b[0], a[1] - b[1], a[2] - b[2]} }
func Scale(a Vec3, s float32) Vec3 {
	return Vec3{a[0] * s, a[1] * s, a[2] * s}
}
func Dot(a, b Vec3) float32 { return a[0]*b[0] + a[1]*b[1] + a[2]*b[2] }
func Cross(a, b Vec3) Vec3 {
	return Vec3{a[1]*b[2] - a[2]*b[1], a[2]*b[0] - a[0]*b[2], a[0]*b[1] - a[1]*b[0]}
}
func Length(a Vec3) float32 { return float32(math.Sqrt(float64(Dot(a, a)))) }
func Normalize(a Vec3) Vec3 {
	l := Length(a)
	if l < 1e-12 {
		return Vec3{}
	}
	return Scale(a, 1/l)
}

// NormalizeOr returns Normalize(v), or fallback when v is near zero.
func NormalizeOr(v, fallback Vec3) Vec3 {
	if Dot(v, v) < 1e-9 {
		return fallback
	}
	return Normalize(v)
}

func Clamp01(v float32) float32 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

// Mul composes rotations: Mul(p, q) applies q first, then p.
func Mul(p, q Quat) Quat {
	return Quat{
		p[3]*q[0] + p[0]*q[3] + p[1]*q[2] - p[2]*q[1],
		p[3]*q[1] - p[0]*q[2] + p[1]*q[3] + p[2]*q[0],
		p[3]*q[2] + p[0]*q[1] - p[1]*q[0] + p[2]*q[3],
		p[3]*q[3] - p[0]*q[0] - p[1]*q[1] - p[2]*q[2],
	}
}

func NormalizeQuat(q Quat) Quat {
	l := float32(math.Sqrt(float64(q[0]*q[0] + q[1]*q[1] + q[2]*q[2] + q[3]*q[3])))
	if l < 1e-9 {
		return Quat{0, 0, 0, 1}
	}
	return Quat{q[0] / l, q[1] / l, q[2] / l, q[3] / l}
}

func QuatInverseNorm(q Quat) Quat {
	q = NormalizeQuat(q)
	return Quat{-q[0], -q[1], -q[2], q[3]}
}

// RotateVec applies q to v (q is normalized inside).
func RotateVec(q Quat, v Vec3) Vec3 {
	q = NormalizeQuat(q)
	tv := Vec3{2 * (q[1]*v[2] - q[2]*v[1]), 2 * (q[2]*v[0] - q[0]*v[2]), 2 * (q[0]*v[1] - q[1]*v[0])}
	c := Cross(Vec3{q[0], q[1], q[2]}, tv)
	return Vec3{
		v[0] + q[3]*tv[0] + c[0],
		v[1] + q[3]*tv[1] + c[1],
		v[2] + q[3]*tv[2] + c[2],
	}
}

// FromTo returns the rotation taking unit vector a to unit vector b.
func FromTo(a, b Vec3) Quat {
	d := Dot(a, b)
	if d > 0.9999 {
		return Quat{0, 0, 0, 1}
	}
	if d < -0.9999 {
		axis := Cross(a, Vec3{1, 0, 0})
		if Dot(axis, axis) < 1e-6 {
			axis = Cross(a, Vec3{0, 0, 1})
		}
		axis = Normalize(axis)
		return Quat{axis[0], axis[1], axis[2], 0}
	}
	axis := Cross(a, b)
	s := float32(math.Sqrt(float64(2 * (1 + d))))
	inv := 1 / s
	return Quat{axis[0] * inv, axis[1] * inv, axis[2] * inv, s * 0.5}
}

// FromRotVec converts a rotation vector (axis × angle, radians) to a quat.
func FromRotVec(v Vec3) Quat {
	theta := Length(v)
	if theta < 1e-8 {
		return NormalizeQuat(Quat{v[0] * 0.5, v[1] * 0.5, v[2] * 0.5, 1})
	}
	s := float32(math.Sin(float64(theta/2))) / theta
	return Quat{v[0] * s, v[1] * s, v[2] * s, float32(math.Cos(float64(theta / 2)))}
}

// ToRotVec converts a quat to its rotation vector (principal value).
func ToRotVec(q Quat) Vec3 {
	q = NormalizeQuat(q)
	if q[3] < 0 {
		q = Quat{-q[0], -q[1], -q[2], -q[3]}
	}
	w := q[3]
	if w > 1 {
		w = 1
	}
	s := float32(math.Sqrt(float64(1 - w*w)))
	if s < 1e-6 {
		return Vec3{2 * q[0], 2 * q[1], 2 * q[2]}
	}
	theta := 2 * float32(math.Acos(float64(w)))
	scale := theta / s
	return Vec3{q[0] * scale, q[1] * scale, q[2] * scale}
}

// RotVecFromTo returns the rotation vector taking direction a to b.
func RotVecFromTo(a, b Vec3) Vec3 {
	return ToRotVec(FromTo(Normalize(a), Normalize(b)))
}

func RotVecLen(v Vec3) float32 { return Length(v) }

// ClampRotVec caps a rotation vector's length at maxLen.
func ClampRotVec(v Vec3, maxLen float32) Vec3 {
	l := RotVecLen(v)
	if l > maxLen && l > 1e-9 {
		return Scale(v, maxLen/l)
	}
	return v
}

// Slerp interpolates unit quaternions (xyzw), falling back to normalized
// lerp when nearly parallel or degenerate.
func Slerp(a, b Quat, u float32) Quat {
	dot := a[0]*b[0] + a[1]*b[1] + a[2]*b[2] + a[3]*b[3]
	if dot < 0 {
		b = Quat{-b[0], -b[1], -b[2], -b[3]}
		dot = -dot
	}
	if dot > 0.9995 {
		q := Quat{
			a[0] + (b[0]-a[0])*u,
			a[1] + (b[1]-a[1])*u,
			a[2] + (b[2]-a[2])*u,
			a[3] + (b[3]-a[3])*u,
		}
		return NormalizeQuat(q)
	}
	theta0 := float32(math.Acos(float64(dot)))
	sin0 := float32(math.Sin(float64(theta0)))
	theta := theta0 * u
	s0 := float32(math.Sin(float64(theta0-theta))) / sin0
	s1 := float32(math.Sin(float64(theta))) / sin0
	return Quat{
		a[0]*s0 + b[0]*s1,
		a[1]*s0 + b[1]*s1,
		a[2]*s0 + b[2]*s1,
		a[3]*s0 + b[3]*s1,
	}
}
