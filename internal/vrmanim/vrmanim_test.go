package vrmanim

import (
	"math"
	"testing"
)

func approxVec(t *testing.T, got, want Vec3, tol float32) {
	t.Helper()
	for i := range 3 {
		if math.Abs(float64(got[i]-want[i])) > float64(tol) {
			t.Fatalf("got %v want %v (tol %v)", got, want, tol)
		}
	}
}

func TestQuatMathRoundTrip(t *testing.T) {
	q := FromRotVec(Vec3{0.3, -0.2, 0.1})
	v := ToRotVec(q)
	approxVec(t, v, Vec3{0.3, -0.2, 0.1}, 1e-5)

	// RotateVec inverts the FromTo rotation direction.
	a := Normalize(Vec3{1, 0, 0})
	b := Normalize(Vec3{0, 1, 0})
	approxVec(t, RotateVec(FromTo(a, b), a), b, 1e-6)

	// Mul applies right operand first.
	q1 := FromRotVec(Vec3{0, 0, 1.0})
	q2 := FromRotVec(Vec3{1.0, 0, 0})
	vv := RotateVec(Mul(q1, q2), Vec3{0, 1, 0})
	approxVec(t, vv, RotateVec(q1, RotateVec(q2, Vec3{0, 1, 0})), 1e-6)
}

func TestSlerpEndpoints(t *testing.T) {
	a := FromRotVec(Vec3{0, 0, 0})
	b := FromRotVec(Vec3{0, 1.2, 0})
	approxVec(t, ToRotVec(Slerp(a, b, 0)), ToRotVec(a), 1e-5)
	approxVec(t, ToRotVec(Slerp(a, b, 1)), ToRotVec(b), 1e-5)
	mid := ToRotVec(Slerp(a, b, 0.5))
	if math.Abs(float64(mid[1]-0.6)) > 1e-4 {
		t.Fatalf("midpoint yaw = %v, want ~0.6", mid[1])
	}
}

func TestStepJointGravityAndStiffness(t *testing.T) {
	down := Vec3{0, -1, 0}
	// No stiffness/drag: pure Verlet inertia + gravity dt².
	got := StepJoint(Vec3{0, 0, 0}, Vec3{0, 0, 0}, Vec3{0, 0, 0}, down, 10, 0, 0, 0.1, nil)
	approxVec(t, got, Vec3{0, -0.1, 0}, 1e-6)

	// Full stiffness pulls straight to rest in one step.
	got = StepJoint(Vec3{1, 0, 0}, Vec3{1, 0, 0}, Vec3{0, 0, 0}, Vec3{}, 0, 10, 0, 0.1, nil)
	approxVec(t, got, Vec3{0, 0, 0}, 1e-6)

	// Colliders push out to the surface.
	got = StepJoint(Vec3{0.1, 0, 0}, Vec3{0.1, 0, 0}, Vec3{0.1, 0, 0}, Vec3{}, 0, 0, 0, 0.01,
		[]Collider{{Center: Vec3{0, 0, 0}, Radius: 0.5}})
	if Length(got) < 0.49 {
		t.Fatalf("joint inside collider: %v", got)
	}
}

func TestPushOutCapsule(t *testing.T) {
	got := PushOutCapsule(Vec3{0, 0.1, 0}, Vec3{-1, 0, 0}, Vec3{1, 0, 0}, 0.25)
	if Length(got) < 0.24 {
		t.Fatalf("capsule pushout too small: %v", got)
	}
	outside := PushOutCapsule(Vec3{0, 1, 0}, Vec3{-1, 0, 0}, Vec3{1, 0, 0}, 0.25)
	approxVec(t, outside, Vec3{0, 1, 0}, 1e-6)
}

func TestFABRIK(t *testing.T) {
	chain := []Vec3{{0, 0, 0}, {0, -1, 0}, {0, -2, 0}, {0, -3, 0}}
	// Reachable target.
	got := SolveFABRIK(chain, Vec3{1, -2, 0}, 20, 1e-4)
	if d := Length(Sub(got[3], Vec3{1, -2, 0})); d > 1e-3 {
		t.Fatalf("end effector missed target by %v: %v", d, got[3])
	}
	approxVec(t, got[0], chain[0], 1e-6) // root pinned
	for i := 1; i < len(got); i++ {
		if l := Length(Sub(got[i], got[i-1])); math.Abs(float64(l-1)) > 1e-4 {
			t.Fatalf("segment %d length %v, want 1", i, l)
		}
	}
	// Unreachable: straight toward target at full extension.
	got = SolveFABRIK(chain, Vec3{10, 0, 0}, 20, 1e-4)
	if d := Length(Sub(got[3], Vec3{3, 0, 0})); d > 1e-3 {
		t.Fatalf("unreachable stretch wrong: %v", got[3])
	}
	// Input untouched.
	approxVec(t, chain[3], Vec3{0, -3, 0}, 0)
	if SolveFABRIK(nil, Vec3{}, 5, 0) != nil {
		t.Fatal("nil chain must return nil")
	}
}

func TestBuildScheduleNormalized(t *testing.T) {
	segs := BuildSchedule("Hello there, Mai!")
	if len(segs) == 0 {
		t.Fatal("empty schedule")
	}
	if segs[0].T0 != 0 || segs[len(segs)-1].T1 != 1 {
		t.Fatalf("schedule not normalized: %v..%v", segs[0].T0, segs[len(segs)-1].T1)
	}
	for i := 1; i < len(segs); i++ {
		if segs[i].T0 != segs[i-1].T1 {
			t.Fatalf("gap/overlap at %d: %v -> %v", i, segs[i-1].T1, segs[i].T0)
		}
	}
	foundAA := false
	for _, s := range segs {
		if s.Viseme == "aa" {
			foundAA = true
		}
	}
	if !foundAA {
		t.Fatal("expected an aa segment for 'a' in Mai")
	}
	if BuildSchedule("") != nil {
		t.Fatal("empty text must give nil schedule")
	}
	if got := VisemeAt(segs, 2); got == nil || got.T1 != 1 {
		t.Fatalf("VisemeAt clamps to last: %v", got)
	}
}

func TestPCMEnergyWindowsAndEnvelopeSeconds(t *testing.T) {
	// Constant amplitude 0.25 sine-ish PCM: rms*4 clamps at 1.
	pcm := make([]byte, 16000*2) // 1 s at 16 kHz
	for i := 0; i < len(pcm); i += 2 {
		v := int16(8192) // 0.25 amplitude
		pcm[i] = byte(v)
		pcm[i+1] = byte(v >> 8)
	}
	ws := PCMEnergyWindows(pcm, 16000)
	if len(ws) != 25 {
		t.Fatalf("windows = %d, want 25 (40ms)", len(ws))
	}
	for i, w := range ws {
		if math.Abs(float64(w-1.0)) > 1e-6 {
			t.Fatalf("window %d = %v, want 1.0 (0.25*4 clamped)", i, w)
		}
	}
	if d := EnvelopeSeconds(ws); d != 1.0 {
		t.Fatalf("envelope seconds = %v, want 1", d)
	}
	if PCMEnergyWindows(nil, 16000) != nil || PCMEnergyWindows(pcm, 0) != nil {
		t.Fatal("degenerate inputs must give nil")
	}
}
