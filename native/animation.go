//go:build windows

// Animation clips and playback: VRMA rotations retargeted onto the model's
// humanoid bones, sampled with slerp and applied to the local pose.
package main

import (
	"fmt"
	"math"

	"github.com/user/mai/native/vrm"
)

const (
	pathTranslation = iota
	pathRotation
	pathScale
)

// animKey is one keyframe of a channel; only the components the path needs
// are meaningful.
type animKey struct {
	Time  float32
	Value [4]float32
}

// animChannel targets one humanoid bone.
type animChannel struct {
	Bone string
	Path int
	Keys []animKey
}

// animationClip is a retargeted VRMA clip: humanoid-bone channels only.
type animationClip struct {
	Name     string
	Channels []animChannel
	Duration float32
}

// sample returns the channel value at time t (clamped to the key range).
func (ch *animChannel) sample(t float32) [4]float32 {
	keys := ch.Keys
	if len(keys) == 0 {
		return [4]float32{}
	}
	if t <= keys[0].Time {
		return keys[0].Value
	}
	if t >= keys[len(keys)-1].Time {
		return keys[len(keys)-1].Value
	}
	// Binary search for the segment.
	lo, hi := 0, len(keys)-1
	for hi-lo > 1 {
		mid := (lo + hi) / 2
		if keys[mid].Time <= t {
			lo = mid
		} else {
			hi = mid
		}
	}
	a, b := keys[lo], keys[hi]
	span := b.Time - a.Time
	u := float32(0)
	if span > 0 {
		u = (t - a.Time) / span
	}
	if ch.Path == pathRotation {
		return slerp4(a.Value, b.Value, u)
	}
	return [4]float32{
		a.Value[0] + (b.Value[0]-a.Value[0])*u,
		a.Value[1] + (b.Value[1]-a.Value[1])*u,
		a.Value[2] + (b.Value[2]-a.Value[2])*u,
		a.Value[3] + (b.Value[3]-a.Value[3])*u,
	}
}

// apply writes the clip's pose at time t into the local transforms. Every node
// is first reset to its rest pose so clips never accumulate.
func (c *animationClip) apply(t float32, d *characterData) {
	c.applyOver(t, d, true)
}

// applyOver writes the clip's pose at time t; with reset=false it only
// overwrites the channels the clip has, layering over an already-posed
// skeleton (used for one-shot action clips over the idle loop).
func (c *animationClip) applyOver(t float32, d *characterData, reset bool) {
	if reset {
		for i := range d.Local {
			d.Local[i] = d.Nodes[i].Rest
		}
	}
	for i := range c.Channels {
		ch := &c.Channels[i]
		node, ok := d.Humanoid[ch.Bone]
		if !ok || node < 0 || node >= len(d.Local) {
			continue
		}
		v := ch.sample(t)
		switch ch.Path {
		case pathRotation:
			d.Local[node].Rotation = v
		case pathTranslation:
			// Translation keys are deltas from the source rest pose.
			rest := d.Nodes[node].Rest.Translation
			d.Local[node].Translation = [3]float32{rest[0] + v[0], rest[1] + v[1], rest[2] + v[2]}
		case pathScale:
			d.Local[node].Scale = [3]float32{v[0], v[1], v[2]}
		}
	}
}

// locomotionClip picks the base clip for the current body state. Walking is
// horizontal, so the profile clip for the direction of travel is used when it
// was loaded - playing the front walk while the window slides sideways is what
// made her look like she was skating.
func (r *renderer) locomotionClip() *animationClip {
	state := r.body.AnimationState()
	if state != "walk" && state != "run" {
		return r.idleClip
	}
	if r.body.Facing < 0 && r.walkLeftClip != nil {
		return r.walkLeftClip
	}
	if r.body.Facing > 0 && r.walkRightClip != nil {
		return r.walkRightClip
	}
	if r.walkClip != nil {
		return r.walkClip
	}
	return r.idleClip
}

// blinkState produces natural eyelid motion: randomised intervals, an
// asymmetric close/open, occasional partial and double blinks. It replaces the
// old metronomic fixed-period blink, which also stopped entirely whenever she
// smiled (a happy character simply stopped blinking).
type blinkState struct {
	rng    uint32
	wait   float32 // seconds until the next blink
	t      float32 // seconds into the current blink, 0 = idle
	close  float32
	open   float32
	depth  float32
	second bool // a double blink follows
	weight float32
}

func newBlinkState(seed uint32) *blinkState {
	if seed == 0 {
		seed = 0x9e3779b9
	}
	b := &blinkState{rng: seed}
	// A random first blink keeps two characters from blinking in lockstep.
	b.wait = 0.4 + 2.2*b.rand01()
	return b
}

// rand01 advances the xorshift and returns [0,1).
func (b *blinkState) rand01() float32 {
	b.rng ^= b.rng << 13
	b.rng ^= b.rng >> 17
	b.rng ^= b.rng << 5
	return float32(b.rng&0xFFFFFF) / float32(0x1000000)
}

// update advances the blink and returns the eyelid weight in [0,1].
func (b *blinkState) update(dt float32) float32 {
	if b.t <= 0 {
		b.wait -= dt
		if b.wait > 0 {
			b.weight = 0
			return 0
		}
		// A human blink closes fast and opens slower.
		b.close = 0.07 + 0.03*b.rand01()
		b.open = 0.12 + 0.13*b.rand01()
		b.depth = 1
		if b.rand01() < 0.25 {
			b.depth = 0.45 + 0.3*b.rand01() // partial blink
		}
		if b.rand01() < 0.18 {
			b.second = true // double blink shortly after
		}
		b.t = 1e-4
	}
	b.t += dt
	switch {
	case b.t < b.close:
		b.weight = b.depth * (b.t / b.close)
	case b.t < b.close+b.open:
		b.weight = b.depth * (1 - (b.t-b.close)/b.open)
	default:
		b.weight = 0
		b.t = 0
		if b.second {
			b.second = false
			b.wait = 0.08
		} else {
			b.wait = 2.5 + 3.5*b.rand01()
		}
	}
	return b.weight
}

// fadeSeconds is the locomotion crossfade duration.
const fadeSeconds = 0.25

// poseCharacter advances the idle and one-shot clips and rebuilds the joint
// palette for this frame. Spring bones will hook in between posing and the
// palette rebuild.
func (r *renderer) poseCharacter(dt float32) {
	d := r.charData
	// Queued physical actions (companion.action, emotion reflexes, autopilot
	// ambient gestures) launch/queue before posing so this frame's action
	// envelope is already advancing.
	r.drainActionRequests(dt)
	// Locomotion: the physics state selects the clip, crossfaded so a walk
	// does not pop into idle.
	if r.body != nil && r.charData != nil {
		r.setLocomotion(r.locomotionClip())
	}
	posed := false
	if r.idle.clip != nil {
		r.idle.advance(dt)
		posed = true
	}
	if r.fadeLeft > 0 && r.prev.clip != nil && r.idle.clip != nil {
		// True two-clip crossfade: both clips keep advancing and the outgoing
		// pose is regenerated from its clip every frame, so a mid-stride walk
		// does not freeze for the fade and overlays are never baked into it.
		r.prev.advance(dt)
		if len(r.blendFrom) != len(d.Local) {
			r.blendFrom = make([]nodeTRS, len(d.Local))
		}
		r.prev.clip.apply(r.prev.time, d)
		copy(r.blendFrom, d.Local)
		r.idle.clip.apply(r.idle.time, d)
		t := clamp01(1 - r.fadeLeft/fadeSeconds)
		blendPoses(r.blendFrom, d.Local, t*t*(3-2*t))
		r.fadeLeft -= dt
		if r.fadeLeft <= 0 {
			r.prev = playbackState{}
		}
	} else if r.idle.clip != nil {
		r.idle.clip.apply(r.idle.time, d)
	}
	if !posed {
		// No base clip posed into d.Local yet: start from rest so the
		// action layer blends over the rest pose, not a stale frame.
		for i := range d.Local {
			d.Local[i] = d.Nodes[i].Rest
		}
		posed = true
	}
	// Physical actions layer over the base clip with a fadeSeconds blend
	// in/out (actions.go). Locomotion clips own the base while walking, so
	// queued actions wait; jump-family actions may overlap a walk.
	r.act.update(dt, r.body != nil && isLocomotionState(r.body.AnimationState()))
	r.act.applyClip(d)
	// Procedural idle layer: breathing, weight shift, arm life and the
	// occasional posture/head event, multiplied onto the clip pose just
	// sampled above (idle.go). It runs before the companion overlays so
	// gaze/emotion head offsets still compose on top, and its amplitude is
	// damped while the walk clip owns the body.
	if r.idleProc == nil {
		r.idleProc = newProceduralIdle(idleProceduralFallback)
	}
	stillness := float32(1)
	thinking := false
	if r.body != nil {
		switch r.body.AnimationState() {
		case "walk", "run":
			stillness = idleWalkStillness
		case "jump", "fall", "carried":
			stillness = idleAirStillness
		case "land":
			stillness = 0.6
		}
	}
	if r.companion != nil && r.companion.phase == "thinking" {
		thinking = true
	}
	if r.autopilot != nil && r.autopilot.state == bRest {
		// Resting on her own reads like thinking: occasional glances down.
		thinking = true
	}
	if r.act.isAirborneFamily() {
		// A jump/backflip owns the body for its arc: damp the idle sway
		// the same way real airborne physics does.
		stillness = min32(stillness, idleAirStillness)
	}
	r.idleProc.apply(dt, d, stillness, thinking)
	// Procedural actions (spin/bow/backflip) multiply on top of the idle
	// layer; full turns land upright by construction (actions.go).
	r.act.applyProcedural(d, stillness)
	if r.companion != nil {
		// Emotions, lip sync and the status head beat are overlays on the
		// skeletal pose, so they resolve after the clip and before the joint
		// palette is built. Gaze eases toward the viewer first: the camera
		// sits at mid-body height, so without it she stares over the user's
		// head.
		gazePitch, gazeYaw := r.gazeTarget()
		r.companion.trackGaze(gazePitch, gazeYaw, dt)
		r.companion.apply(d)
	}
	d.updateJointMatrices()
	if len(d.SpringChains) > 0 {
		// Springs react to the posed skeleton, then the palette is rebuilt
		// from the final local rotations.
		d.updateSprings(dt)
		d.updateJointMatrices()
	}

	// Expressions: eyelid motion from the blink state machine, then the morph
	// targets. Lip sync and emotion feed the same expression state.
	if len(d.Expressions) > 0 {
		w := float32(0)
		if r.blink != nil {
			w = r.blink.update(dt)
		}
		if r.companion != nil {
			// Wide-eyed emotions (shock) suppress blink curves; shy/
			// skeptical hold a partial squint. Both are approached with the
			// emotion blend so they track its decay.
			w *= 1 - r.companion.emo.suppressCur
			if r.companion.emo.squintCur > w {
				w = r.companion.emo.squintCur
			}
		}
		d.setExpression("blink", w)
		d.blendMorphs()
	}
	if debugCharacter && r.frame < 2 {
		bad := 0
		for _, m := range d.JointMatrices {
			for _, v := range m {
				if v != v || v > 1e6 || v < -1e6 {
					bad++
					break
				}
			}
		}
		fmt.Printf("[ANIM] pose: %d joints, %d suspicious matrices", len(d.JointMatrices), bad)
		if n, ok := d.Humanoid["head"]; ok && n < len(d.Local) {
			fmt.Printf(", head rest=%v anim=%v", d.Nodes[n].Rest.Rotation, d.Local[n].Rotation)
		}
		if n, ok := d.Humanoid["hips"]; ok && n < len(d.Local) {
			fmt.Printf(", hips restT=%v animT=%v worldY=%.2f", d.Nodes[n].Rest.Translation, d.Local[n].Translation, d.Global[n][13])
		}
		fmt.Println()
	}
}

// playbackState advances one looping or one-shot clip.
type playbackState struct {
	clip   *animationClip
	time   float32
	loop   bool
	weight float32
}

// advance moves the clock forward and reports whether a one-shot clip ended.
func (p *playbackState) advance(dt float32) (finished bool) {
	if p.clip == nil {
		return false
	}
	p.time += dt
	if p.clip.Duration > 0 && p.time >= p.clip.Duration {
		if p.loop {
			p.time = float32(math.Mod(float64(p.time), float64(p.clip.Duration)))
		} else {
			p.time = p.clip.Duration
			return true
		}
	}
	return false
}

// clipsFromVRMA retargets the animations of a VRMA document onto humanoid
// bone names. Channels whose target node is not a humanoid bone are skipped,
// as are interpolation modes the sampler does not implement.
//
// Translation channels are converted to deltas from the VRMA's rest pose and
// scaled by targetHipsY/sourceHipsY, because VRMA files are not guaranteed to
// use the model's unit scale (idle_loop.vrma stores centimeters). Rotations are
// copied directly: both files are VRM humanoid skeletons with the same bone
// axes, which is the standard VRM-to-VRM retargeting assumption.
func clipsFromVRMA(doc *vrm.Document, targetHipsY float32) []animationClip {
	nodeToBone := make(map[int]string, len(doc.AnimationHumanoid))
	for bone, node := range doc.AnimationHumanoid {
		nodeToBone[node] = bone
	}
	scale := float32(1)
	if hipsNode, ok := doc.AnimationHumanoid["hips"]; ok && hipsNode >= 0 && hipsNode < len(doc.Nodes) {
		if srcY := doc.Nodes[hipsNode].Translation[1]; srcY > 1e-6 && targetHipsY > 0 {
			scale = targetHipsY / srcY
		}
	}
	var clips []animationClip
	for _, anim := range doc.Animations {
		clip := animationClip{Name: anim.Name}
		for _, ch := range anim.Channels {
			bone, ok := nodeToBone[ch.Node]
			if !ok || ch.Sampler < 0 || ch.Sampler >= len(anim.Samplers) {
				continue
			}
			path, comps := 0, 0
			switch ch.Path {
			case "rotation":
				path, comps = pathRotation, 4
			case "translation":
				path, comps = pathTranslation, 3
			case "scale":
				path, comps = pathScale, 3
			default:
				continue
			}
			s := anim.Samplers[ch.Sampler]
			// STEP and CUBICSPLINE exist in the format but no Mai asset uses
			// them; sampling them as linear would be silently wrong.
			if s.Interpolation != "" && s.Interpolation != "LINEAR" {
				if debugCharacter {
					fmt.Printf("[ANIM] skipping %s channel %s: %s interpolation\n", anim.Name, ch.Path, s.Interpolation)
				}
				continue
			}
			var restT [3]float32
			if path == pathTranslation && ch.Node >= 0 && ch.Node < len(doc.Nodes) {
				restT = doc.Nodes[ch.Node].Translation
			}
			keys := make([]animKey, 0, len(s.Input))
			for k, t := range s.Input {
				if (k+1)*comps > len(s.Output) {
					break
				}
				var v [4]float32
				copy(v[:], s.Output[k*comps:(k+1)*comps])
				if path == pathTranslation {
					for axis := 0; axis < 3; axis++ {
						v[axis] = (v[axis] - restT[axis]) * scale
					}
				}
				keys = append(keys, animKey{Time: t, Value: v})
				if t > clip.Duration {
					clip.Duration = t
				}
			}
			if len(keys) > 0 {
				clip.Channels = append(clip.Channels, animChannel{Bone: bone, Path: path, Keys: keys})
			}
		}
		if len(clip.Channels) > 0 {
			clips = append(clips, clip)
		}
	}
	return clips
}

// slerp4 interpolates unit quaternions (xyzw), falling back to lerp when the
// quaternions are nearly parallel or degenerate.
func slerp4(a, b [4]float32, u float32) [4]float32 {
	dot := a[0]*b[0] + a[1]*b[1] + a[2]*b[2] + a[3]*b[3]
	if dot < 0 {
		b = [4]float32{-b[0], -b[1], -b[2], -b[3]}
		dot = -dot
	}
	if dot > 0.9995 {
		q := [4]float32{
			a[0] + (b[0]-a[0])*u,
			a[1] + (b[1]-a[1])*u,
			a[2] + (b[2]-a[2])*u,
			a[3] + (b[3]-a[3])*u,
		}
		return normalizeQuat(q)
	}
	theta0 := float32(math.Acos(float64(dot)))
	sin0 := float32(math.Sin(float64(theta0)))
	theta := theta0 * u
	s0 := float32(math.Sin(float64(theta0-theta))) / sin0
	s1 := float32(math.Sin(float64(theta))) / sin0
	return [4]float32{
		a[0]*s0 + b[0]*s1,
		a[1]*s0 + b[1]*s1,
		a[2]*s0 + b[2]*s1,
		a[3]*s0 + b[3]*s1,
	}
}

func normalizeQuat(q [4]float32) [4]float32 {
	l := float32(math.Sqrt(float64(q[0]*q[0] + q[1]*q[1] + q[2]*q[2] + q[3]*q[3])))
	if l < 1e-9 {
		return [4]float32{0, 0, 0, 1}
	}
	return [4]float32{q[0] / l, q[1] / l, q[2] / l, q[3] / l}
}
