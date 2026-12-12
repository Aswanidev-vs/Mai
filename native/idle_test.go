//go:build windows

package main

import (
	"math"
	"os"
	"testing"
)

// idleTestData builds a minimal humanoid: hips->spine->chest->neck->head,
// chest->upper arms->lower arms, all rest rotations identity. The lower-arm
// rest translations define the arm bone directions (T-pose unless armDir
// overrides them), which is exactly the runtime measurement the layer
// performs — so tests exercise that path rather than a baked assumption.
func idleTestData(armDir [3]float32) *characterData {
	mk := func(t [3]float32) characterNode {
		return characterNode{Rest: nodeTRS{Translation: t, Rotation: [4]float32{0, 0, 0, 1}, Scale: [3]float32{1, 1, 1}}}
	}
	rightDir := [3]float32{-armDir[0], armDir[1], armDir[2]}
	d := &characterData{
		Nodes: []characterNode{
			mk([3]float32{0, 0.9, 0}),      // 0 hips
			mk([3]float32{0, 0.15, 0}),     // 1 spine
			mk([3]float32{0, 0.15, 0}),     // 2 chest
			mk([3]float32{0, 0.12, 0}),     // 3 neck
			mk([3]float32{0, 0.08, 0}),     // 4 head
			mk([3]float32{0.18, 0.08, 0}),  // 5 leftUpperArm
			mk(armDir),                     // 6 leftLowerArm
			mk([3]float32{-0.18, 0.08, 0}), // 7 rightUpperArm
			mk(rightDir),                   // 8 rightLowerArm
		},
		Parents: []int32{-1, 0, 1, 2, 3, 2, 5, 2, 7},
		Humanoid: map[string]int{
			"hips": 0, "spine": 1, "chest": 2, "neck": 3, "head": 4,
			"leftUpperArm": 5, "leftLowerArm": 6, "rightUpperArm": 7, "rightLowerArm": 8,
		},
	}
	d.Local = make([]nodeTRS, len(d.Nodes))
	resetIdleLocal(d)
	return d
}

func resetIdleLocal(d *characterData) {
	for i := range d.Nodes {
		d.Local[i] = d.Nodes[i].Rest
	}
}

func finiteVec(v [3]float32) bool {
	for _, x := range v {
		if math.IsNaN(float64(x)) || math.IsInf(float64(x), 0) {
			return false
		}
	}
	return true
}

func TestProceduralIdleStaysInBoundsAndMoves(t *testing.T) {
	d := idleTestData([3]float32{0.28, 0, 0})
	p := newProceduralIdle(12345)
	var spineMin, spineMax, yawMin, yawMax float32
	spineMin = math.MaxFloat32
	yawMin = math.MaxFloat32
	armMoved := false
	breathCycles := 0
	prevSpine := float32(0)
	for i := 0; i < 120*60; i++ { // two minutes standing
		resetIdleLocal(d) // poseCharacter hands the layer a freshly-posed clip skeleton
		f := p.apply(1.0/60.0, d, 1, false)
		for _, v := range [][3]float32{f.hips, f.spine, f.chest, f.neck, f.head, f.upperArm[0], f.upperArm[1], f.lowerArm[0], f.lowerArm[1]} {
			if !finiteVec(v) {
				t.Fatalf("frame %d produced non-finite offset %v", i, v)
			}
		}
		if absf(f.hips[1]) > idleWeightYawRad*1.2 || absf(f.hips[2]) > idleWeightRollRad*1.2 {
			t.Fatalf("frame %d hips sway %v exceeds weight-shift tuning", i, f.hips)
		}
		if absf(f.spine[0]) > 0.06 {
			t.Fatalf("frame %d spine pitch %v too large", i, f.spine)
		}
		if absf(f.chest[0]) > 0.045 {
			t.Fatalf("frame %d chest pitch %v too large", i, f.chest)
		}
		if absf(f.head[2]) > 0.22 || absf(f.head[1]) > 0.22 || absf(f.head[0]) > 0.22 {
			t.Fatalf("frame %d head offset %v too large", i, f.head)
		}
		// Upper-arm offsets include the measured palm twist (up to
		// idlePalmTwistMax around the arm axis, which does not swing the arm
		// direction) on top of relaxation+sway; forearms include the
		// relaxed elbow bend. Bounds are the designed caps, not the old
		// micro-sway-only limits.
		if rotVecLen(f.upperArm[0]) > idlePalmTwistMax+idleArmRelaxMaxRad+idleArmSwayRad*2+0.05 || rotVecLen(f.upperArm[1]) > idlePalmTwistMax+idleArmRelaxMaxRad+idleArmSwayRad*2+0.05 {
			t.Fatalf("frame %d upper-arm offset too large: %v / %v", i, f.upperArm, f.lowerArm)
		}
		if rotVecLen(f.lowerArm[0]) > idleForearmMaxRad+idleForearmSwayRad+0.05 || rotVecLen(f.lowerArm[1]) > idleForearmMaxRad+idleForearmSwayRad+0.05 {
			t.Fatalf("frame %d forearm offset too large: %v", i, f.lowerArm)
		}
		for si := 0; si < 2; si++ {
			for _, fv := range f.fingers[si] {
				if !finiteVec(fv) || rotVecLen(fv) > 0.30 {
					t.Fatalf("frame %d finger offset bad: %v", i, fv)
				}
			}
		}
		if i > 60 && rotVecLen(f.upperArm[0]) > 1e-4 {
			armMoved = true
		}
		if f.spine[0] < spineMin {
			spineMin = f.spine[0]
		}
		if f.spine[0] > spineMax {
			spineMax = f.spine[0]
		}
		if f.hips[1] < yawMin {
			yawMin = f.hips[1]
		}
		if f.hips[1] > yawMax {
			yawMax = f.hips[1]
		}
		if prevSpine <= 0 && f.spine[0] > 0 {
			breathCycles++
		}
		prevSpine = f.spine[0]
	}
	if spineMax-spineMin < 0.01 {
		t.Fatalf("spine pitch range %v..%v: breathing is not moving the spine", spineMin, spineMax)
	}
	if yawMax-yawMin < 0.008 {
		t.Fatalf("hips yaw range %v..%v: weight shift absent", yawMin, yawMax)
	}
	if !armMoved {
		t.Fatal("upper arms never moved from rest")
	}
	// 12-16 breaths/min over 2 min is 24-32 cycles; breath holds and the
	// occasional stretch event perturb the count, so allow a wide band.
	if breathCycles < 15 || breathCycles > 40 {
		t.Fatalf("counted %d breath cycles in 120 s, want ~24-32", breathCycles)
	}
}

func TestProceduralIdleArmRelaxationUsesMeasuredRestDir(t *testing.T) {
	// T-pose and A-pose fixtures: in both, the relaxation offset must
	// rotate the measured arm direction toward straight-down (parent space
	// is world space here since every rest rotation is identity).
	for _, tc := range []struct {
		name string
		dir  [3]float32
	}{
		{"T-pose", [3]float32{0.28, 0, 0}},
		{"A-pose", [3]float32{0.19, -0.20, 0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := idleTestData(tc.dir)
			p := newProceduralIdle(777)
			for i := 0; i < 3*60; i++ { // let the arm springs settle
				resetIdleLocal(d)
				p.apply(1.0/60.0, d, 1, false)
			}
			resetIdleLocal(d)
			p.apply(1.0/60.0, d, 1, false)
			down := [3]float32{0, -1, 0}
			for side, upper := range []int{5, 7} {
				before := normalize3(tc.dir)
				if side == 1 {
					before = normalize3([3]float32{-tc.dir[0], tc.dir[1], tc.dir[2]})
				}
				after := quatRotateVec(d.Local[upper].Rotation, before)
				if dot3(after, down) <= dot3(before, down)+1e-4 {
					t.Fatalf("side %d: arm dir %v -> %v, want rotated toward down %v", side, before, after, dot3(before, down))
				}
			}
		})
	}
}

func TestProceduralIdleDampsWhileWalking(t *testing.T) {
	run := func(still float32) (hipsPeak, spineRange float32) {
		d := idleTestData([3]float32{0.28, 0, 0})
		p := newProceduralIdle(4242)
		sMin, sMax := float32(math.MaxFloat32), -float32(math.MaxFloat32)
		for i := 0; i < 10*60; i++ {
			resetIdleLocal(d)
			f := p.apply(1.0/60.0, d, still, false)
			if i < 2*60 {
				continue // gait stillness settles over ~1 s
			}
			if a := absf(f.hips[1]); a > hipsPeak {
				hipsPeak = a
			}
			if f.spine[0] < sMin {
				sMin = f.spine[0]
			}
			if f.spine[0] > sMax {
				sMax = f.spine[0]
			}
		}
		return hipsPeak, sMax - sMin
	}
	standHips, standSpine := run(1)
	walkHips, walkSpine := run(idleWalkStillness)
	if standHips < 0.005 {
		t.Fatalf("standing hips peak %v: weight shift too small to measure damping from", standHips)
	}
	if walkHips > standHips*0.6 || walkHips > 0.006 {
		t.Fatalf("walking hips peak %v vs standing %v: sway not damped in locomotion", walkHips, standHips)
	}
	if walkSpine >= standSpine {
		t.Fatalf("walking breath range %v >= standing %v: breathing not damped in locomotion", walkSpine, standSpine)
	}
}

func TestBreathRateAndWaveBounds(t *testing.T) {
	rMin, rMax := float32(math.MaxFloat32), float32(-math.MaxFloat32)
	for tt := float32(0); tt < 500; tt += 0.1 {
		r := breathRateHz(tt)
		if r < idleBreathMinHz || r > idleBreathMaxHz {
			t.Fatalf("breathRateHz(%v) = %v outside 12-16/min", tt, r)
		}
		if r < rMin {
			rMin = r
		}
		if r > rMax {
			rMax = r
		}
		if a := breathAmpMod(tt); a < 0.55 || a > 1.1 {
			t.Fatalf("breathAmpMod(%v) = %v outside 0.55..1.1", tt, a)
		}
	}
	if rMax-rMin < 0.02 {
		t.Fatalf("breath rate stuck in %.3f..%.3f Hz: no irregularity", rMin, rMax)
	}
	for ph := float32(0); ph < 100; ph += 0.05 {
		if w := breathWave(ph); w < -1 || w > 1 {
			t.Fatalf("breathWave(%v) = %v outside [-1,1]", ph, w)
		}
	}
}

func TestProceduralIdleEventsFireAndExpire(t *testing.T) {
	if eventEnvelope(0) != 0 || eventEnvelope(1) != 0 {
		t.Fatal("event envelope must start and end at zero")
	}
	if math.Abs(float64(eventEnvelope(0.5)-1)) > 1e-6 {
		t.Fatalf("event envelope peak = %v, want 1", eventEnvelope(0.5))
	}
	for u := float32(0); u <= 1; u += 0.02 {
		if e := eventEnvelope(u); e < 0 || e > 1 {
			t.Fatalf("eventEnvelope(%v) = %v outside [0,1]", u, e)
		}
	}
	d := idleTestData([3]float32{0.28, 0, 0})
	p := newProceduralIdle(99)
	p.eventNext = 0.01 // force the first event promptly
	saw := false
	for i := 0; i < 4*60; i++ {
		resetIdleLocal(d)
		p.apply(1.0/60.0, d, 1, false)
		if p.eventKind >= 0 {
			saw = true
		}
	}
	if !saw {
		t.Fatal("no posture event fired")
	}
	if p.eventKind != idleEventNone {
		t.Fatalf("event kind %d still active after its duration", p.eventKind)
	}
}

func TestProceduralIdleThinkingLooksDownAndReturns(t *testing.T) {
	d := idleTestData([3]float32{0.28, 0, 0})
	p := newProceduralIdle(31337)
	p.thinkNext = 0.01
	peak := float32(0)
	for i := 0; i < 3*60; i++ {
		resetIdleLocal(d)
		f := p.apply(1.0/60.0, d, 1, true)
		if f.head[0] > peak {
			peak = f.head[0]
		}
	}
	if peak < 0.04 {
		t.Fatalf("thinking head pitch peaked at %v, want a clear look-down", peak)
	}
	var last proceduralFrame
	for i := 0; i < 3*60; i++ {
		resetIdleLocal(d)
		last = p.apply(1.0/60.0, d, 1, false)
	}
	if absf(last.head[0]) > 0.02 || absf(last.head[1]) > 0.02 {
		t.Fatalf("head did not return after thinking: %v", last.head)
	}
}

func TestProceduralIdleToleratesMissingBones(t *testing.T) {
	// A skeleton with only a head (as in the crossfade tests) and one with
	// no humanoid map at all must pose without panics or NaNs.
	d := &characterData{
		Nodes:    []characterNode{{Rest: nodeTRS{Rotation: [4]float32{0, 0, 0, 1}, Scale: [3]float32{1, 1, 1}}}},
		Parents:  []int32{-1},
		Local:    make([]nodeTRS, 1),
		Humanoid: map[string]int{"head": 0},
	}
	d.Local[0] = d.Nodes[0].Rest
	p := newProceduralIdle(5)
	for i := 0; i < 120; i++ {
		d.Local[0] = d.Nodes[0].Rest
		f := p.apply(1.0/60.0, d, 1, false)
		if !finiteVec(f.head) {
			t.Fatalf("non-finite head offset %v", f.head)
		}
		q := d.Local[0].Rotation
		for _, x := range q {
			if math.IsNaN(float64(x)) {
				t.Fatalf("head rotation went NaN: %v", q)
			}
		}
	}
	d2 := idleTestData([3]float32{0.28, 0, 0})
	d2.Humanoid = nil
	resetIdleLocal(d2)
	p2 := newProceduralIdle(6)
	p2.apply(1.0/60.0, d2, 1, false) // must not panic on a nil map lookup path
}

func TestProceduralIdleHotPathAllocations(t *testing.T) {
	d := idleTestData([3]float32{0.28, 0, 0})
	p := newProceduralIdle(2024)
	resetIdleLocal(d)
	p.apply(1.0/60.0, d, 1, false) // warm the lazy init
	allocs := testing.AllocsPerRun(100, func() {
		resetIdleLocal(d)
		p.apply(1.0/60.0, d, 1, false)
	})
	if allocs > 0 {
		t.Fatalf("idle.apply allocated %.0f times per call in the hot path, want 0", allocs)
	}
}

// TestProceduralIdleOnRealModel verifies the runtime arm measurement
// against mai.vrm's actual skeleton: both arms measure, the relaxation
// rotation pulls the real arm directions toward hanging-down/inward, and
// five seconds of application keeps every touched rotation finite and
// unit-length. Skipped when the asset is absent (partial checkouts).
func TestProceduralIdleOnRealModel(t *testing.T) {
	path := "../internal/server/static/assets/mai.vrm"
	if _, err := os.Stat(path); err != nil {
		t.Skip("mai.vrm asset not present")
	}
	d, err := loadCharacter(path)
	if err != nil {
		t.Fatalf("loadCharacter: %v", err)
	}
	for _, bone := range []string{"hips", "spine", "chest", "neck", "head", "leftUpperArm", "rightUpperArm", "leftLowerArm", "rightLowerArm"} {
		if _, ok := d.Humanoid[bone]; !ok {
			t.Fatalf("mai.vrm humanoid has no %q for the idle layer to drive", bone)
		}
	}
	p := newProceduralIdle(8080)
	resetIdleLocal(d)
	p.apply(1.0/60.0, d, 1, false) // forces arm measurement
	bestGain := [2]float32{-1, -1}
	for i := 0; i < 5*60; i++ {
		resetIdleLocal(d)
		p.apply(1.0/60.0, d, 1, false)
		for side := 0; side < 2; side++ {
			m := p.arms[side]
			if !m.ok {
				t.Fatalf("side %d: arm not measured on the real skeleton", side)
			}
			if i > 60 {
				before := quatRotateVec(d.Nodes[m.upper].Rest.Rotation, m.dirLocal)
				after := quatRotateVec(d.Local[m.upper].Rotation, m.dirLocal)
				if gain := dot3(after, m.desiredParent) - dot3(before, m.desiredParent); gain > bestGain[side] {
					bestGain[side] = gain
				}
			}
		}
	}
	for side := 0; side < 2; side++ {
		if bestGain[side] < 0.002 {
			t.Fatalf("side %d: real arm never rotated toward its measured hanging direction (best gain %v)", side, bestGain[side])
		}
	}
	for _, bone := range []string{"hips", "spine", "chest", "neck", "head", "leftUpperArm", "rightUpperArm", "leftLowerArm", "rightLowerArm"} {
		q := d.Local[d.Humanoid[bone]].Rotation
		n := float32(math.Sqrt(float64(q[0]*q[0] + q[1]*q[1] + q[2]*q[2] + q[3]*q[3])))
		if math.IsNaN(float64(n)) || math.Abs(float64(n-1)) > 1e-3 {
			t.Fatalf("%s rotation %v has length %v after idle application", bone, q, n)
		}
	}
}

func TestProceduralIdleSeedIsDeterministic(t *testing.T) {
	a, b := newProceduralIdle(42), newProceduralIdle(42)
	for i := 0; i < 20; i++ {
		if a.rand01() != b.rand01() {
			t.Fatal("same seed produced different idle sequences")
		}
	}
}
