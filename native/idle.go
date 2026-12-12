//go:build windows

// Procedural idle layer: the small additive body life that keeps a posed
// clip from reading as a statue between events. It is applied in
// poseCharacter AFTER clip sampling (and clip crossfade / one-shot actions)
// as small-angle quaternion offsets multiplied onto the clip's bone
// rotations, so the authored motion still reads. Everything is either a
// summed-sine signal or a second-order spring/low-pass chasing one — there
// is no per-frame random jitter anywhere.
//
// Amplitudes are tuned to be felt, not seen: at a ~1 m hips-to-chest lever
// arm 0.01 rad is about a centimetre of sway, and every offset here is at
// or below that scale except the rare posture events.
package main

import "math"

// Procedural idle amplitudes. Each constant names its perceptual job so the
// numbers can be tuned against look, not against a probe.
const (
	// Breathing: a resting adult breathes ~12-16 times a minute. The rate
	// wanders inside that band (see breathRateHz) instead of sitting on one
	// frequency, which is the single most obvious "looped sine" tell.
	idleBreathMinHz     = 12.0 / 60.0
	idleBreathMaxHz     = 16.0 / 60.0
	idleBreathSpineRad  = 0.016 // ~0.9 deg of spine pitch: visible in silhouette, far below clip motion
	idleBreathChestRad  = 0.011 // chest adds a little more so the breath travels up the torso
	idleBreathNeckRad   = 0.005 // neck counters half the chest pitch so the gaze stays level
	idleShoulderRiseRad = 0.014 // shoulders lift with the inhale, coupled to the arm springs
	// Occasional breath holds (a pause mid-sentence, a held breath) keep the
	// rhythm from being perfectly periodic.
	idleBreathHoldMinEvery = 16.0
	idleBreathHoldMaxEvery = 30.0
	idleBreathHoldMinDur   = 0.7
	idleBreathHoldMaxDur   = 1.5
	idleBreathHoldGain     = 0.22 // amplitude left during a hold: phase pauses, body settles

	// Weight shift: two incommensurate sine pairs (periods 8-14 s) so the
	// sway never repeats on a short cycle. 0.010-0.012 rad at the hips is
	// ~1 cm at the chest/shoulder line — enough to break the statue, small
	// enough that the feet (children of the hips) do not visibly slide.
	idleWeightYawRad  = 0.010
	idleWeightRollRad = 0.012
	idleSpineCounter  = 0.45 // fraction of the hips sway the spine counter-rotates
	idleChestCounter  = 0.65 // chest counter-rotates a little more, keeping shoulders level-ish

	// Arm life. The relaxation offset is a capped fraction of the measured
	// angle between the arm's current direction and "hanging down, slightly
	// inward", computed from the model's own rest pose at init (see
	// measureArms); the cap means an authored raised-arm clip is shaded by
	// at most ~9 degrees, never overridden. Palm twist (rotating the palm
	// from facing forward to facing the thigh), elbow bend and finger curl
	// are likewise measured from rest geometry — they are what actually
	// separates a hanging human arm from a mannequin's.
	idleArmRelaxFrac   = 0.35
	idleArmRelaxMaxRad = 0.16
	idleArmSwayRad     = 0.030 // lagged micro-sway around the relaxation target, phase differs per side
	idleForearmMaxRad  = 0.30  // total forearm offset cap, including elbow bend below
	idleForearmSwayRad = 0.020 // forearm sway is smaller and later than the upper arm's
	idlePalmTwistFrac  = 0.85  // fraction of the measured palm-inward angle actually applied
	idlePalmTwistMax   = 1.25  // rad cap on palm twist (full inward is ~90 deg)
	idleElbowBendL     = 0.20  // relaxed elbow bend, left
	idleElbowBendR     = 0.27  // right (dominant side bends a touch more: breaks mirror symmetry)
	idleFingerCurlProx = 0.17  // relaxed finger curl is distributed along the finger
	idleFingerCurlMid  = 0.21
	idleFingerCurlDist = 0.17
	idleThumbCurl      = 0.13

	// Second-order lags for the arms: stiffness/damping chosen so the arms
	// trail chest and breath motion by a few hundred milliseconds instead
	// of tracking it rigidly. Forearms lag more (looser), like real flesh.
	idleArmSpringK     = 14.0
	idleArmSpringZeta  = 0.75
	idleForeSpringK    = 9.0
	idleForeSpringZeta = 0.70

	// Posture events: a shoulder roll, a spine stretch or a head tilt every
	// 15-40 s, eased in and out over 1-2 s (sin^2 envelope has zero slope at
	// both ends, so nothing pops). First event comes sooner so a short
	// viewing session still shows one.
	idleEventMinSec   = 15.0
	idleEventMaxSec   = 40.0
	idleEventFirstMin = 6.0
	idleEventFirstMax = 14.0
	idleEventMinDur   = 1.0
	idleEventMaxDur   = 2.0
	idleStretchRad    = 0.035 // spine extension during a stretch
	idleHeadTiltRoll  = 0.075 // head-tilt event roll (~4 deg)
	idleHeadTiltYaw   = 0.045
	idleShoulderRoll  = 0.07 // shoulder-roll event rotation about the forward axis

	// Thinking / resting aversion: while the companion phase is "thinking"
	// (or the autopilot is resting) she periodically looks down and aside
	// for a couple of seconds, through the same head spring as everything
	// else. The companion's own status pose still owns the baseline.
	idleThinkLookDownRad = 0.13
	idleThinkLookSideRad = 0.10
	idleThinkMinEvery    = 9.0
	idleThinkMaxEvery    = 16.0
	idleThinkMinDur      = 1.2
	idleThinkMaxDur      = 2.5

	// Locomotion dampening: while walking, sway and posture events mostly
	// switch off (the walk clip owns the body), breathing continues at
	// reduced amplitude, and the arms keep only part of their sway so the
	// clip's arm swing is not fought.
	idleWalkStillness      = 0.25 // stillness target while walking/running
	idleAirStillness       = 0.45 // jump/fall/carried: sway off, breath and arm lag stay
	idleProceduralMaxDt    = 0.05 // springs integrate at most this per call (substepped inside springStep)
	idleArmSidePhase       = 2.1  // phase offset (rad) between left and right arm sway: sides never mirror exactly
	idleBreathPhaseSpeed   = 0.31
	idleProceduralFallback = 0x51ab3d9e // seed for a lazily-created layer (tests / zero-value renderer)
)

// Procedural posture-event kinds.
const (
	idleEventNone = iota - 1
	idleEventShoulderRoll
	idleEventStretch
	idleEventHeadTilt
)

// proceduralFrame is one frame of rotation-vector offsets (x = pitch,
// y = yaw, z = roll, radians) per bone group, before application.
type proceduralFrame struct {
	hips, spine, chest, neck, head [3]float32
	upperArm, lowerArm             [2][3]float32 // [0] = left, [1] = right
	fingers                        [2][15][3]float32
}

var idleArmBoneNames = [2][2]string{
	{"leftUpperArm", "leftLowerArm"},
	{"rightUpperArm", "rightLowerArm"},
}

// armMeasure is everything the layer needs about one arm, measured from the
// model's own rest pose at init so no T-pose/A-pose assumption is baked in:
// the direction the upper arm points in its own bone space, and the world
// down/inward/forward directions expressed in the upper arm's parent space
// (where the offset rotation is applied).
// fingerMeasure is one finger bone's measured curl axis (in its parent
// space, from rest geometry) and relaxed-curl amount for this frame.
type fingerMeasure struct {
	bone  int
	axis  [3]float32
	amt   float32
	phase float32
}

type armMeasure struct {
	upper, fore   int
	side          float32 // +1 = model's left (+X world at rest), -1 = right
	dirLocal      [3]float32
	desiredParent [3]float32 // hanging-down direction tilted slightly inward, parent space
	forwardParent [3]float32
	forwardFore   [3]float32 // forward axis in the forearm's parent (upper arm) space
	palmTwist     float32    // signed angle around the arm axis turning the palm inward (parent space)
	bendAxis      [3]float32 // elbow flexion axis in upper-arm space
	bendAmt       float32
	fingers       [15]fingerMeasure
	fingerCount   int
	ok            bool
}

// proceduralIdle is the stateful idle layer. The zero value is usable (it
// lazy-initialises on first use); newProceduralIdle seeds it properly.
type proceduralIdle struct {
	rng         uint32
	initialized bool
	timersSet   bool // constructor (or first lazy use) has scheduled the event timers
	nodeCount   int
	arms        [2]armMeasure

	t     float32 // own clock, seconds
	still float32 // smoothed stillness: 1 = standing, ~0.25 = walking

	breathPhase    float32
	breathGain     float32
	breathHoldNext float32
	breathHoldLeft float32

	armPos, armVel   [2][3]float32
	forePos, foreVel [2][3]float32
	headPos, headVel [3]float32

	eventKind int
	eventSign float32
	eventLeft float32
	eventDur  float32
	eventNext float32
	thinkLeft float32
	thinkDur  float32
	thinkNext float32
}

func newProceduralIdle(seed uint32) *proceduralIdle {
	if seed == 0 {
		seed = idleProceduralFallback
	}
	p := &proceduralIdle{rng: seed, still: 1, breathGain: 1, eventKind: idleEventNone}
	p.scheduleTimers()
	return p
}

// rand01 advances the xorshift and returns [0,1), same generator as the
// blink state and autopilot so behaviour stays reproducible per seed.
func (p *proceduralIdle) rand01() float32 {
	if p.rng == 0 {
		p.rng = idleProceduralFallback
	}
	p.rng ^= p.rng << 13
	p.rng ^= p.rng >> 17
	p.rng ^= p.rng << 5
	return float32(p.rng&0xFFFFFF) / float32(0x1000000)
}

func (p *proceduralIdle) scheduleTimers() {
	p.eventNext = idleEventFirstMin + (idleEventFirstMax-idleEventFirstMin)*p.rand01()
	p.breathHoldNext = idleBreathHoldMinEvery + (idleBreathHoldMaxEvery-idleBreathHoldMinEvery)*p.rand01()
	p.thinkNext = idleThinkMinEvery + (idleThinkMaxEvery-idleThinkMinEvery)*p.rand01()
	p.eventKind = idleEventNone
	p.timersSet = true
}

// breathRateHz is the instantaneous breathing rate at layer time t: a sum
// of slow sines clamped to the 12-16/min band, so the period drifts
// between roughly 3.8 s and 5 s and never locks to a metronome.
func breathRateHz(t float32) float32 {
	r := 0.23 + 0.028*float32(math.Sin(float64(t*0.21+1.3))) + 0.014*float32(math.Sin(float64(t*0.047+0.5)))
	if r < idleBreathMinHz {
		return idleBreathMinHz
	}
	if r > idleBreathMaxHz {
		return idleBreathMaxHz
	}
	return r
}

// breathAmpMod is the slow amplitude wander (a deep breath, a shallow
// spell) applied on top of the breath wave.
func breathAmpMod(t float32) float32 {
	a := 0.82 + 0.22*float32(math.Sin(float64(t*idleBreathPhaseSpeed))) + 0.12*float32(math.Sin(float64(t*0.083+2.0)))
	if a < 0.55 {
		return 0.55
	}
	if a > 1.1 {
		return 1.1
	}
	return a
}

// breathWave shapes the raw phase into a breath: mostly sinusoidal with a
// second harmonic so inhale and exhale are not mirror images. Output is
// clamped to [-1, 1].
func breathWave(phase float32) float32 {
	w := (float32(math.Sin(float64(phase))) + 0.35*float32(math.Sin(float64(2*phase+0.6)))) / 1.35
	if w > 1 {
		return 1
	}
	if w < -1 {
		return -1
	}
	return w
}

// eventEnvelope eases a 0..1 event phase in and out with sin^2: zero slope
// at both ends, peak in the middle.
func eventEnvelope(u float32) float32 {
	if u <= 0 || u >= 1 {
		return 0
	}
	s := float32(math.Sin(float64(u * math.Pi)))
	return s * s
}

// springStep advances one second-order spring (semi-implicit Euler,
// substepped to 60 Hz so a hitch cannot destabilise it) and returns the new
// value and velocity. springHead is this with its tuned constants.
func springStep(now, vel, target, dt, k, zeta float32) (float32, float32) {
	if dt <= 0 {
		return now, vel
	}
	steps := 1
	if dt > 1.0/60.0 {
		steps = int(math.Ceil(float64(dt * 60)))
		if steps > 16 {
			steps = 16
		}
	}
	h := dt / float32(steps)
	damping := 2 * float32(math.Sqrt(float64(k))) * zeta
	for i := 0; i < steps; i++ {
		acc := (target-now)*k - vel*damping
		vel += acc * h
		now += vel * h
	}
	return now, vel
}

// --- small rotation-vector / quaternion helpers (no allocation) ---

func quatFromRotVec(v [3]float32) [4]float32 {
	theta := float32(math.Sqrt(float64(dot3(v, v))))
	if theta < 1e-8 {
		return normalizeQuat([4]float32{v[0] * 0.5, v[1] * 0.5, v[2] * 0.5, 1})
	}
	s := float32(math.Sin(float64(theta/2))) / theta
	return [4]float32{v[0] * s, v[1] * s, v[2] * s, float32(math.Cos(float64(theta / 2)))}
}

func rotVecFromQuat(q [4]float32) [3]float32 {
	q = normalizeQuat(q)
	if q[3] < 0 {
		q = [4]float32{-q[0], -q[1], -q[2], -q[3]}
	}
	w := q[3]
	if w > 1 {
		w = 1
	}
	s := float32(math.Sqrt(float64(1 - w*w)))
	if s < 1e-6 {
		return [3]float32{2 * q[0], 2 * q[1], 2 * q[2]}
	}
	theta := 2 * float32(math.Acos(float64(w)))
	scale := theta / s
	return [3]float32{q[0] * scale, q[1] * scale, q[2] * scale}
}

func rotVecFromTo(a, b [3]float32) [3]float32 {
	return rotVecFromQuat(quatFromTo(normalize3(a), normalize3(b)))
}

func quatRotateVec(q [4]float32, v [3]float32) [3]float32 {
	q = normalizeQuat(q)
	tv := [3]float32{2 * (q[1]*v[2] - q[2]*v[1]), 2 * (q[2]*v[0] - q[0]*v[2]), 2 * (q[0]*v[1] - q[1]*v[0])}
	c := cross3([3]float32{q[0], q[1], q[2]}, tv)
	return [3]float32{
		v[0] + q[3]*tv[0] + c[0],
		v[1] + q[3]*tv[1] + c[1],
		v[2] + q[3]*tv[2] + c[2],
	}
}

func quatInverseNorm(q [4]float32) [4]float32 {
	q = normalizeQuat(q)
	return [4]float32{-q[0], -q[1], -q[2], q[3]}
}

func rotVecLen(v [3]float32) float32 {
	return float32(math.Sqrt(float64(dot3(v, v))))
}

func clampRotVec(v [3]float32, maxLen float32) [3]float32 {
	l := rotVecLen(v)
	if l > maxLen && l > 1e-9 {
		return scale3(v, maxLen/l)
	}
	return v
}

func normalizeOr(v [3]float32, fallback [3]float32) [3]float32 {
	if dot3(v, v) < 1e-9 {
		return fallback
	}
	return normalize3(v)
}

// restWorldOf returns a node's rest-pose world position and orientation by
// walking its parent chain. Used once at init to measure the arms; models
// are unit-scale here (scale is ignored, as in the look-at helpers).
func restWorldOf(d *characterData, node int) ([3]float32, [4]float32) {
	var chain [256]int
	n := 0
	cur := node
	for cur >= 0 && cur < len(d.Nodes) && n < len(chain) {
		chain[n] = cur
		n++
		if cur < len(d.Parents) {
			cur = int(d.Parents[cur])
		} else {
			break
		}
	}
	pos := [3]float32{}
	q := [4]float32{0, 0, 0, 1}
	for i := n - 1; i >= 0; i-- {
		rest := d.Nodes[chain[i]].Rest
		pos = add3(pos, quatRotateVec(q, rest.Translation))
		q = normalizeQuat(mulQuat(q, rest.Rotation))
	}
	return pos, q
}

// measureArms derives each arm's rest geometry from the model itself. The
// upper arm's bone direction is the lower arm's rest translation (where the
// elbow sits in upper-arm space); down/forward/inward are world axes
// expressed in the upper arm's parent space via the rest world chain. No
// assumption about T-pose vs A-pose is made anywhere.
func (p *proceduralIdle) measureArms(d *characterData) {
	for side := 0; side < 2; side++ {
		var m armMeasure
		m.fore = -1
		upperName, foreName := idleArmBoneNames[side][0], idleArmBoneNames[side][1]
		upper, okU := d.Humanoid[upperName]
		fore, okF := d.Humanoid[foreName]
		if !okU || upper < 0 || upper >= len(d.Nodes) {
			p.arms[side] = m
			continue
		}
		m.upper = upper
		if okF && fore >= 0 && fore < len(d.Nodes) {
			m.fore = fore
		}
		// Bone direction in upper-arm space.
		if m.fore >= 0 {
			t := d.Nodes[m.fore].Rest.Translation
			if dot3(t, t) > 1e-12 {
				m.dirLocal = normalize3(t)
			}
		}
		if dot3(m.dirLocal, m.dirLocal) < 1e-12 {
			m.dirLocal = [3]float32{0, -1, 0}
		}
		parent := -1
		if upper < len(d.Parents) {
			parent = int(d.Parents[upper])
		}
		parentPos, parentQ := [3]float32{}, [4]float32{0, 0, 0, 1}
		if parent >= 0 && parent < len(d.Nodes) {
			parentPos, parentQ = restWorldOf(d, parent)
		}
		upperPos, upperQ := restWorldOf(d, upper)
		invParent := quatInverseNorm(parentQ)
		downParent := normalizeOr(quatRotateVec(invParent, [3]float32{0, -1, 0}), [3]float32{0, -1, 0})
		m.forwardParent = normalizeOr(quatRotateVec(invParent, [3]float32{0, 0, 1}), [3]float32{0, 0, 1})
		// Side: which way the shoulder sits from the torso at rest. Fall
		// back to the rest arm direction's world X if the shoulder offset
		// is degenerate (upper arm at the parent origin).
		m.side = 1
		off := sub3(upperPos, parentPos)
		if off[0] < -1e-6 {
			m.side = -1
		} else if off[0] <= 1e-6 {
			if quatRotateVec(upperQ, m.dirLocal)[0] < 0 {
				m.side = -1
			}
		}
		inwardParent := normalizeOr(quatRotateVec(invParent, [3]float32{-m.side, 0, 0}), [3]float32{-m.side, 0, 0})
		m.desiredParent = normalizeOr(add3(downParent, scale3(inwardParent, 0.35)), downParent)
		m.forwardFore = normalizeOr(quatRotateVec(quatInverseNorm(upperQ), [3]float32{0, 0, 1}), [3]float32{0, 0, 1})
		m.bendAxis = normalizeOr(cross3(m.dirLocal, m.forwardFore), [3]float32{1, 0, 0})
		if side == 0 {
			m.bendAmt = idleElbowBendL
		} else {
			m.bendAmt = idleElbowBendR
		}
		m.measurePalmAndFingers(d, side, invParent, inwardParent, parentQ)
		m.ok = true
		p.arms[side] = m
	}
}

// measurePalmAndFingers derives, from rest geometry only: the signed twist
// around the arm axis that turns the palm from forward-facing to facing the
// thigh, and per-finger curl axes (each rotating the fingertip toward the
// palm). Palm normal is approximated as cross(fingerDir, thumbDir), flipped
// to face model-forward when needed; every missing bone just skips its part.
func (m *armMeasure) measurePalmAndFingers(d *characterData, side int, invParent [4]float32, inwardParent [3]float32, parentQ [4]float32) {
	prefix := "left"
	if side == 1 {
		prefix = "right"
	}
	handIdx, okH := d.Humanoid[prefix+"Hand"]
	midIdx, okM := d.Humanoid[prefix+"MiddleProximal"]
	thumbIdx, okT := d.Humanoid[prefix+"ThumbMetacarpal"]
	if !okT {
		thumbIdx, okT = d.Humanoid[prefix+"ThumbProximal"]
	}
	if !okH || !okM || !okT {
		return
	}
	handPos, _ := restWorldOf(d, handIdx)
	midPos, _ := restWorldOf(d, midIdx)
	thumbPos, _ := restWorldOf(d, thumbIdx)
	fDir := normalizeOr(sub3(midPos, handPos), [3]float32{0, -1, 0})
	tDir := normalizeOr(sub3(thumbPos, handPos), [3]float32{sideSignX(side), 0, 0})
	palmN := normalizeOr(cross3(fDir, tDir), [3]float32{0, 0, 1})
	fwdWorld := quatRotateVec(parentQ, m.forwardParent)
	if dot3(palmN, fwdWorld) < 0 {
		palmN = scale3(palmN, -1)
	}
	// Signed twist in parent (upper-arm) space.
	palmNParent := normalizeOr(quatRotateVec(invParent, palmN), palmN)
	axis := normalizeOr(m.desiredParent, [3]float32{0, -1, 0})
	ang := float32(math.Atan2(float64(dot3(cross3(palmNParent, inwardParent), axis)), float64(dot3(palmNParent, inwardParent))))
	if ang > idlePalmTwistMax {
		ang = idlePalmTwistMax
	} else if ang < -idlePalmTwistMax {
		ang = -idlePalmTwistMax
	}
	m.palmTwist = ang * idlePalmTwistFrac

	// Finger curl axes, one per finger bone, measured in each bone's
	// parent space so the offset can be premultiplied like the arm offsets.
	type fingerSpec struct {
		name string
		next string
		amt  float32
	}
	specs := []fingerSpec{
		{prefix + "ThumbMetacarpal", prefix + "ThumbProximal", idleThumbCurl * 0.7},
		{prefix + "ThumbProximal", prefix + "ThumbDistal", idleThumbCurl},
		{prefix + "ThumbDistal", "", idleThumbCurl * 0.8},
	}
	for fi, fname := range []string{"Index", "Middle", "Ring", "Little"} {
		specs = append(specs,
			fingerSpec{prefix + fname + "Proximal", prefix + fname + "Intermediate", idleFingerCurlProx},
			fingerSpec{prefix + fname + "Intermediate", prefix + fname + "Distal", idleFingerCurlMid},
			fingerSpec{prefix + fname + "Distal", "", idleFingerCurlDist})
		_ = fi
	}
	for _, sp := range specs {
		bone, ok := d.Humanoid[sp.name]
		if !ok || bone < 0 || bone >= len(d.Nodes) || bone >= len(d.Parents) {
			continue
		}
		parent := int(d.Parents[bone])
		if parent < 0 || parent >= len(d.Nodes) {
			continue
		}
		bonePos, _ := restWorldOf(d, bone)
		parentPos, parentQ := restWorldOf(d, parent)
		dirWorld := sub3(bonePos, parentPos)
		if sp.next != "" {
			if nextIdx, okN := d.Humanoid[sp.next]; okN && nextIdx >= 0 && nextIdx < len(d.Nodes) {
				nextPos, _ := restWorldOf(d, nextIdx)
				dirWorld = sub3(nextPos, bonePos)
			}
		}
		if dot3(dirWorld, dirWorld) < 1e-12 {
			continue
		}
		invPQ := quatInverseNorm(parentQ)
		dirParent := normalizeOr(quatRotateVec(invPQ, dirWorld), [3]float32{0, -1, 0})
		palmParent := quatRotateVec(invPQ, palmN)
		axis := normalizeOr(cross3(dirParent, scale3(palmParent, -1)), [3]float32{1, 0, 0})
		if m.fingerCount >= len(m.fingers) {
			break
		}
		m.fingers[m.fingerCount] = fingerMeasure{
			bone:  bone,
			axis:  axis,
			amt:   sp.amt,
			phase: float32(m.fingerCount)*0.7 + float32(side)*1.3,
		}
		m.fingerCount++
	}
}

func sideSignX(side int) float32 {
	if side == 0 {
		return 1
	}
	return -1
}

func (p *proceduralIdle) ensureInit(d *characterData) {
	if p.initialized && p.nodeCount == len(d.Nodes) {
		return
	}
	if !p.initialized {
		if p.rng == 0 {
			p.rng = idleProceduralFallback
		}
		if p.still == 0 {
			p.still = 1
		}
		if p.breathGain == 0 {
			p.breathGain = 1
		}
		if p.eventKind == 0 {
			p.eventKind = idleEventNone
		}
		if !p.timersSet {
			p.scheduleTimers()
		}
	}
	p.measureArms(d)
	p.nodeCount = len(d.Nodes)
	p.initialized = true
}

// apply advances the layer by dt, computes this frame's offsets from the
// clip pose currently in d.Local, multiplies them onto the bones, and
// returns the frame (for tests). stillness is 1 when standing/idle and
// ~idleWalkStillness while walking. It must be called after clip sampling
// each frame with a freshly-posed skeleton, like every other overlay.
func (p *proceduralIdle) apply(dt float32, d *characterData, stillness float32, thinking bool) proceduralFrame {
	var frame proceduralFrame
	if d == nil || len(d.Local) == 0 {
		return frame
	}
	if dt < 0 {
		dt = 0
	}
	if dt > idleProceduralMaxDt {
		dt = idleProceduralMaxDt
	}
	p.ensureInit(d)
	p.t += dt
	if stillness < 0 {
		stillness = 0
	}
	if stillness > 1 {
		stillness = 1
	}
	if dt > 0 {
		k := 1 - float32(math.Exp(-float64(dt/0.45)))
		p.still += (stillness - p.still) * k
	}
	still := p.still
	breathScale := 0.6 + 0.4*still
	swayScale := still
	armScale := 0.45 + 0.55*still

	// --- breathing (phase pauses during a hold; gain settles) ---
	gainTarget := float32(1)
	if p.breathHoldLeft > 0 {
		p.breathHoldLeft -= dt
		gainTarget = idleBreathHoldGain
	} else {
		p.breathPhase += 2 * math.Pi * breathRateHz(p.t) * dt
		p.breathHoldNext -= dt
		if p.breathHoldNext <= 0 && dt > 0 {
			p.breathHoldLeft = idleBreathHoldMinDur + (idleBreathHoldMaxDur-idleBreathHoldMinDur)*p.rand01()
			p.breathHoldNext = idleBreathHoldMinEvery + (idleBreathHoldMaxEvery-idleBreathHoldMinEvery)*p.rand01()
			gainTarget = idleBreathHoldGain
		}
	}
	if dt > 0 {
		kg := 1 - float32(math.Exp(-float64(dt/0.35)))
		p.breathGain += (gainTarget - p.breathGain) * kg
	}
	breathVal := breathWave(p.breathPhase) * breathAmpMod(p.t) * p.breathGain
	// Inhale extends the spine slightly (negative pitch = lean back, the
	// companion convention where positive pitch looks/folds down).
	breathPitch := -breathVal * idleBreathSpineRad * breathScale
	breathChest := -breathVal * idleBreathChestRad * breathScale

	// --- weight shift: hips sway, spine/chest counter-rotate ---
	yawW := 0.65*float32(math.Sin(float64(p.t*2*math.Pi/11.3+0.7))) + 0.35*float32(math.Sin(float64(p.t*2*math.Pi/8.7+2.0)))
	rollW := 0.65*float32(math.Sin(float64(p.t*2*math.Pi/13.1+1.9))) + 0.35*float32(math.Sin(float64(p.t*2*math.Pi/9.3+0.4)))
	hipsYaw := yawW * idleWeightYawRad * swayScale
	hipsRoll := rollW * idleWeightRollRad * swayScale
	frame.hips = [3]float32{breathVal * 0.004 * breathScale, hipsYaw, hipsRoll}
	frame.spine = [3]float32{breathPitch, -idleSpineCounter * hipsYaw, -idleSpineCounter * hipsRoll}
	frame.chest = [3]float32{breathChest, -idleChestCounter * hipsYaw, -idleChestCounter * hipsRoll}
	frame.neck = [3]float32{breathVal * idleBreathNeckRad * breathScale, 0, 0}

	// --- posture events (15-40 s, eased, suppressed while walking) ---
	var shoulderRollAmt, shoulderRiseExtra float32
	headTarget := [3]float32{}
	if p.eventKind >= 0 && p.eventLeft > 0 {
		p.eventLeft -= dt
		if p.eventLeft <= 0 {
			p.eventKind = idleEventNone
			p.eventNext = idleEventMinSec + (idleEventMaxSec-idleEventMinSec)*p.rand01()
		} else {
			env := eventEnvelope(1 - p.eventLeft/p.eventDur)
			switch p.eventKind {
			case idleEventShoulderRoll:
				shoulderRollAmt = p.eventSign * env
			case idleEventStretch:
				frame.spine[0] += -idleStretchRad * env * swayScale
				frame.chest[0] += -idleStretchRad * 0.6 * env * swayScale
				frame.neck[0] += idleStretchRad * 0.35 * env
				shoulderRiseExtra = 0.05 * env
				headTarget[0] += 0.012 * env
			case idleEventHeadTilt:
				headTarget[1] += p.eventSign * idleHeadTiltYaw * env
				headTarget[2] += p.eventSign * idleHeadTiltRoll * env
			}
		}
	} else if still > 0.5 && dt > 0 {
		p.eventNext -= dt
		if p.eventNext <= 0 {
			p.eventKind = int(p.rand01() * 3) // 0,1,2 -> shoulder roll / stretch / tilt
			if p.eventSign = 1; p.rand01() < 0.5 {
				p.eventSign = -1
			}
			p.eventDur = idleEventMinDur + (idleEventMaxDur-idleEventMinDur)*p.rand01()
			p.eventLeft = p.eventDur
		}
	}

	// --- thinking / resting aversion, through the head spring below ---
	if thinking {
		if p.thinkLeft > 0 {
			p.thinkLeft -= dt
		} else {
			p.thinkNext -= dt
			if p.thinkNext <= 0 && dt > 0 {
				p.thinkDur = idleThinkMinDur + (idleThinkMaxDur-idleThinkMinDur)*p.rand01()
				p.thinkLeft = p.thinkDur
				p.thinkNext = idleThinkMinEvery + (idleThinkMaxEvery-idleThinkMinEvery)*p.rand01()
			}
		}
		if p.thinkLeft > 0 && p.thinkDur > 0 {
			env := eventEnvelope(1 - p.thinkLeft/p.thinkDur)
			headTarget[0] += idleThinkLookDownRad * env
			headTarget[1] += -idleThinkLookSideRad * env
		}
	} else {
		p.thinkLeft = 0
	}
	for i := 0; i < 3; i++ {
		p.headPos[i], p.headVel[i] = springHead(p.headPos[i], p.headVel[i], headTarget[i], dt)
	}
	frame.head = p.headPos

	// --- arms: measured relaxation + lagged sway + breath-coupled rise ---
	shoulderRise := breathVal*idleShoulderRiseRad*breathScale + shoulderRiseExtra
	for side := 0; side < 2; side++ {
		m := p.arms[side]
		phase := float32(side) * idleArmSidePhase
		target := [3]float32{float32(math.Sin(float64(p.t*0.9+phase*1.7))) * 0.006 * armScale, 0, float32(math.Sin(float64(p.t*1.9+phase))) * 0.004 * armScale}
		if m.ok {
			curDir := quatRotateVec(d.Local[m.upper].Rotation, m.dirLocal)
			relax := rotVecFromTo(curDir, m.desiredParent)
			relax = clampRotVec(scale3(relax, idleArmRelaxFrac), idleArmRelaxMaxRad)
			swayAngle := (float32(math.Sin(float64(p.t*1.9+phase)))*0.7 + float32(math.Sin(float64(p.breathPhase+phase*1.3)))*0.5) * idleArmSwayRad * armScale
			target = add3(target, relax)
			target = add3(target, scale3(m.forwardParent, swayAngle))
			target = add3(target, scale3(m.forwardParent, m.side*(shoulderRise*0.8+shoulderRollAmt*idleShoulderRoll)*armScale))
			// Palm orientation: twist around the arm's own axis from the
			// model's forward-facing rest palm toward the thigh.
			target = add3(target, scale3(curDir, m.palmTwist*armScale))
		}
		for axis := 0; axis < 3; axis++ {
			p.armPos[side][axis], p.armVel[side][axis] = springStep(p.armPos[side][axis], p.armVel[side][axis], target[axis], dt, idleArmSpringK, idleArmSpringZeta)
		}
		frame.upperArm[side] = p.armPos[side]

		// Forearm: follow-through of the upper arm (expressed in upper-arm
		// space) plus its own later, smaller sway. Slower spring than the
		// upper arm so the elbow trails.
		ftarget := [3]float32{0, 0, float32(math.Sin(float64(p.t*1.6+phase+0.9))) * idleForearmSwayRad * armScale}
		if m.ok && m.fore >= 0 {
			follow := quatRotateVec(quatInverseNorm(d.Local[m.upper].Rotation), frame.upperArm[side])
			ftarget = add3(ftarget, scale3(follow, 0.45))
			ftarget = add3(ftarget, scale3(m.forwardFore, breathVal*0.004*armScale))
			// Relaxed elbow bend: forearm settles slightly forward instead
			// of locking perfectly straight along the upper arm.
			ftarget = add3(ftarget, scale3(m.bendAxis, m.bendAmt*armScale))
		}
		ftarget = clampRotVec(ftarget, idleForearmMaxRad+idleForearmSwayRad)
		for axis := 0; axis < 3; axis++ {
			p.forePos[side][axis], p.foreVel[side][axis] = springStep(p.forePos[side][axis], p.foreVel[side][axis], ftarget[axis], dt, idleForeSpringK, idleForeSpringZeta)
		}
		frame.lowerArm[side] = p.forePos[side]

		// Relaxed finger curl: static bend per bone with a breath-coupled
		// micro variation so the hands never look frozen either.
		if m.ok {
			for i := 0; i < m.fingerCount; i++ {
				fm := m.fingers[i]
				amt := fm.amt * armScale * (1 + 0.10*float32(math.Sin(float64(p.t*0.8+fm.phase))))
				frame.fingers[side][i] = scale3(fm.axis, amt)
			}
		}
	}

	applyProceduralFrame(d, frame)
	for side := 0; side < 2; side++ {
		for i := 0; i < p.arms[side].fingerCount; i++ {
			applyBoneRotVecIdx(d, p.arms[side].fingers[i].bone, frame.fingers[side][i])
		}
	}
	return frame
}

// applyProceduralFrame multiplies the frame's rotation-vector offsets onto
// the clip rotations currently in d.Local. Bones the model does not have
// are skipped; zero offsets are skipped so a still frame costs nothing.
func applyProceduralFrame(d *characterData, f proceduralFrame) {
	applyBoneRotVec(d, "hips", f.hips)
	applyBoneRotVec(d, "spine", f.spine)
	applyBoneRotVec(d, "chest", f.chest)
	applyBoneRotVec(d, "neck", f.neck)
	applyBoneRotVec(d, "head", f.head)
	applyBoneRotVec(d, idleArmBoneNames[0][0], f.upperArm[0])
	applyBoneRotVec(d, idleArmBoneNames[1][0], f.upperArm[1])
	applyBoneRotVec(d, idleArmBoneNames[0][1], f.lowerArm[0])
	applyBoneRotVec(d, idleArmBoneNames[1][1], f.lowerArm[1])
}

func applyBoneRotVec(d *characterData, bone string, v [3]float32) {
	if dot3(v, v) < 1e-12 {
		return
	}
	node, ok := d.Humanoid[bone]
	if !ok || node < 0 || node >= len(d.Local) {
		return
	}
	q := quatFromRotVec(v)
	d.Local[node].Rotation = normalizeQuat(mulQuat(q, d.Local[node].Rotation))
}

// applyBoneRotVecIdx is applyBoneRotVec for an already-resolved node index
// (finger bones, measured once at init).
func applyBoneRotVecIdx(d *characterData, node int, v [3]float32) {
	if dot3(v, v) < 1e-12 || node < 0 || node >= len(d.Local) {
		return
	}
	q := quatFromRotVec(v)
	d.Local[node].Rotation = normalizeQuat(mulQuat(q, d.Local[node].Rotation))
}
