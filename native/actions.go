//go:build windows

// Triggerable physical actions: one-shot VRMA clips (jump, wave, clap) and
// procedural full-body gestures (spin, bow, backflip) layered over the base
// locomotion/idle clip in poseCharacter. The companion state queues requests
// from companion.action events and emotion reflexes; the renderer drains the
// queue each frame and owns playback here, next to the locomotion crossfade
// it must not fight.
//
// Layering contract (see poseCharacter):
//
//	base clip (idle/walk crossfade)
//	-> action clip, blended in/out over fadeSeconds via a snapshot of the
//	   base pose, so a clip never pops against the idle pose
//	-> procedural idle layer (breathing/sway, damped while locomotion or an
//	   airborne action owns the body)
//	-> procedural action offsets (spin/bow/backflip; full turns always land
//	   back at the rest facing, i.e. angle 0 mod 2pi)
//	-> companion head/gaze/expression overlays
//
// One action plays at a time. A request made while another action is playing
// (or while walking/running, for non-jump actions) is queued — a single slot,
// latest wins — and launches as soon as the body is free. A request made
// while the physics body is airborne is dropped, unless it is jump-family
// (jump/backflip), which may compound on an arc.
package main

import (
	"math"
	"os"
	"path/filepath"
	"strings"
)

// Action durations for the procedural gestures and the backflip's compressed
// jump clip. The clip actions (jump/wave/clap) run at their authored length.
const (
	actionSpinDuration     = 0.8
	actionBowDuration      = 1.2
	actionBackflipDuration = 1.05
	actionJumpFallbackHop  = 0.7 // procedural hop when Jump.vrma is absent
	actionDanceDefault     = 8.0 // loop length when companion.dance sends none
	// autopilotActionCooldownSeconds keeps ambient (behavior.go) gestures
	// rare: she is a companion, not a performer.
	autopilotActionCooldownSeconds = 12.0
)

// normalizeActionName canonicalises a core/autopilot action name: case and
// surrounding space are ignored and the aliases the core and menu may send
// fold onto the canonical verbs.
func normalizeActionName(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "greet", "hello":
		return "wave"
	case "hop":
		return "jump"
	case "flip", "back-flip", "somersault":
		return "backflip"
	case "twirl":
		return "spin"
	case "idle", "stop":
		return "stop"
	default:
		return strings.ToLower(strings.TrimSpace(s))
	}
}

// isJumpFamilyAction reports whether an action may launch while the physics
// body is airborne or locomoting.
func isJumpFamilyAction(name string) bool {
	return name == "jump" || name == "backflip"
}

// isPhysicalAction reports whether PlayAction should queue a renderer-side
// action (as opposed to the legacy expression/head-beat reactions such as
// nod/shake, which have no clip or procedural gesture here).
func isPhysicalAction(name string) bool {
	switch normalizeActionName(name) {
	case "jump", "wave", "clap", "spin", "backflip", "bow", "dance", "walk", "run", "stop":
		return true
	}
	return false
}

// actionLibrary is the set of optional action clips loaded at startup. Any
// slot may be nil: spin/bow/backflip degrade to procedural-only, jump to a
// procedural hop, and wave/clap/dance are reported unsupported (the
// companion's expression/head beat still plays) rather than faked.
type actionLibrary struct {
	jump  *animationClip // Jump.vrma
	wave  *animationClip // Goodbye.vrma
	clap  *animationClip // Clapping.vrma
	dance *animationClip // explicitly supplied with -dance; no bundled MotionPack clip is a dance (they are poses: show/greeting/peace/shoot/spin/pose/squat)
}

// clipFor returns the clip backing a canonical action name, or nil.
func (l *actionLibrary) clipFor(name string) *animationClip {
	switch name {
	case "jump", "backflip":
		return l.jump
	case "wave":
		return l.wave
	case "clap":
		return l.clap
	case "dance":
		return l.dance
	}
	return nil
}

// resolvedActionDuration is the total envelope length of a started action.
func resolvedActionDuration(name string, requested float32, clip *animationClip) float32 {
	switch name {
	case "spin":
		if requested > 0 {
			return requested
		}
		return actionSpinDuration
	case "bow":
		if requested > 0 {
			return requested
		}
		return actionBowDuration
	case "backflip":
		return actionBackflipDuration
	case "jump":
		if clip != nil && clip.Duration > 0 {
			return clip.Duration
		}
		return actionJumpFallbackHop
	case "dance":
		if requested > 0 {
			return requested
		}
		return actionDanceDefault
	default: // wave, clap
		if clip != nil && clip.Duration > 0 {
			return clip.Duration
		}
		return 0
	}
}

// actionPlayer plays one action at a time over the base pose. It is a plain
// value on the renderer; the blend scratch slice is grown only when the
// skeleton size changes, so the per-frame path allocates nothing.
type actionPlayer struct {
	lib actionLibrary

	name     string // canonical action name, "" when idle
	clip     *animationClip
	elapsed  float32
	dur      float32
	weight   float32 // 0..1 blend envelope for the clip layer
	loop     bool    // dance: clip time wraps until dur elapses
	stopping bool    // fading out early via stop()
	fadeLeft float32

	queuedName string
	queuedDur  float32

	scratch []nodeTRS // base-pose snapshot for clip blending
}

// active reports whether an action is currently playing.
func (p *actionPlayer) active() bool { return p.name != "" }

// isAirborneFamily reports whether the playing action is jump/backflip (used
// to damp the procedural idle while it owns the body).
func (p *actionPlayer) isAirborneFamily() bool {
	return p.active() && isJumpFamilyAction(p.name)
}

// request starts an action now, or queues it (single slot, latest wins) when
// another action is playing or locomotion owns the body. It returns false
// when the action is unknown or needs a clip the library does not have —
// the caller keeps its legacy reaction in that case.
func (p *actionPlayer) request(name string, requested float32, locomotion bool) bool {
	name = normalizeActionName(name)
	clip := p.lib.clipFor(name)
	switch name {
	case "spin", "bow", "backflip":
		// Procedural gestures always run; backflip uses the jump clip as
		// its body track when one is loaded.
	case "jump":
		// Clip when present, procedural hop fallback otherwise.
	case "wave", "clap", "dance":
		if clip == nil {
			return false
		}
	default:
		return false
	}
	if p.active() || (locomotion && !isJumpFamilyAction(name)) {
		p.queuedName, p.queuedDur = name, requested
		return true
	}
	p.start(name, requested)
	return true
}

// start begins an action immediately, resolving its clip and duration.
func (p *actionPlayer) start(name string, requested float32) {
	p.clip = p.lib.clipFor(name)
	p.name = name
	p.dur = resolvedActionDuration(name, requested, p.clip)
	p.elapsed = 0
	p.loop = name == "dance"
	p.stopping = false
	p.fadeLeft = 0
	p.weight = 0
}

// stop fades a clip action out over fadeSeconds. Full-turn procedural
// gestures (spin/backflip) cannot be interrupted mid-turn without snapping
// to a wrong facing, so they always play out their turn and land upright;
// the queue is cleared either way.
func (p *actionPlayer) stop() {
	p.queuedName, p.queuedDur = "", 0
	if !p.active() || p.stopping {
		return
	}
	if p.name == "spin" || p.name == "backflip" {
		return
	}
	p.stopping = true
	p.fadeLeft = fadeSeconds
}

// clear ends the current action; the next update may launch the queue.
func (p *actionPlayer) clear() {
	*p = actionPlayer{lib: p.lib, scratch: p.scratch, queuedName: p.queuedName, queuedDur: p.queuedDur}
	p.weight = 0
}

// update advances the envelope. locomotion must be true while the walk/run
// clip owns the base layer; queued non-jump actions wait for it to clear.
func (p *actionPlayer) update(dt float32, locomotion bool) {
	if dt < 0 {
		dt = 0
	}
	if !p.active() && p.queuedName != "" && (!locomotion || isJumpFamilyAction(p.queuedName)) {
		name, requested := p.queuedName, p.queuedDur
		p.queuedName, p.queuedDur = "", 0
		p.start(name, requested)
	}
	if !p.active() {
		p.weight = 0
		return
	}
	p.elapsed += dt
	if p.stopping {
		p.fadeLeft -= dt
		if p.fadeLeft <= 0 {
			p.clear()
			return
		}
	} else if p.dur > 0 && p.elapsed >= p.dur {
		p.clear()
		return
	}
	p.weight = p.envelope()
}

// envelope is the smoothstep fade in/out over fadeSeconds at both ends (the
// fade shrinks on very short actions so in/out never overlap-past-halfway).
func (p *actionPlayer) envelope() float32 {
	if p.dur <= 0 {
		return 0
	}
	fade := float32(fadeSeconds)
	if third := p.dur / 3; third < fade {
		fade = third
	}
	if fade <= 0 {
		return 0
	}
	w := min32(smoothstep01(p.elapsed/fade), smoothstep01((p.dur-p.elapsed)/fade))
	if p.stopping {
		w = min32(w, clamp01(p.fadeLeft/fadeSeconds))
	}
	return clamp01(w)
}

// sampleTime is the clip time for the current elapsed time. Dance loops at
// native clip speed until its total duration elapses; one-shots map the
// envelope onto the clip (the identity for jump/wave/clap, whose duration
// is the clip's, and a compression for the backflip's 3.93 s jump clip
// fitted to its ~1 s arc).
func (p *actionPlayer) sampleTime() float32 {
	if p.clip == nil || p.clip.Duration <= 0 {
		return 0
	}
	if p.loop {
		return float32(math.Mod(float64(p.elapsed), float64(p.clip.Duration)))
	}
	t := p.elapsed
	if p.dur > 0 {
		t = p.elapsed / p.dur * p.clip.Duration
	}
	if t > p.clip.Duration {
		return p.clip.Duration
	}
	return t
}

// applyClip blends the action clip over the pose already in d.Local. The
// base pose is snapshotted first and blendPoses mixes toward the clip pose
// by the envelope weight, so entry and exit never pop. Scratch is reused.
func (p *actionPlayer) applyClip(d *characterData) {
	if d == nil || !p.active() || p.clip == nil || p.weight <= 0 {
		return
	}
	if len(p.scratch) != len(d.Local) {
		p.scratch = make([]nodeTRS, len(d.Local))
	}
	copy(p.scratch, d.Local)
	p.clip.applyOver(p.sampleTime(), d, false)
	blendPoses(p.scratch, d.Local, p.weight)
}

// actionProceduralFrame is one frame of procedural-action offsets (rotation
// vectors per bone group plus a hips height bob in metres).
type actionProceduralFrame struct {
	hips, spine, chest, head [3]float32
	hipsBob                  float32
}

// proceduralFrame computes this frame's offsets. stillness is the same
// locomotion damping factor the idle layer receives (1 standing, ~0.25
// walking): it scales the secondary offsets (bow depth, backflip crouch and
// bob) but never a full turn, which must complete to land upright.
func (p *actionPlayer) proceduralFrame(stillness float32) actionProceduralFrame {
	var f actionProceduralFrame
	if !p.active() || p.dur <= 0 {
		return f
	}
	u := clamp01(p.elapsed / p.dur)
	damp := 0.55 + 0.45*clamp01(stillness)
	switch p.name {
	case "spin":
		// Root yaw through a full eased turn: easeInOutCubic(1) = 1, so
		// the final 2pi offset is the identity rotation.
		f.hips[1] = 2 * math.Pi * easeInOutCubic(u)
	case "bow":
		env := eventEnvelope(u) * damp * p.weight
		f.spine[0] = 0.38 * env
		f.chest[0] = 0.16 * env
		f.head[0] = 0.24 * env
	case "backflip":
		// Backward root pitch concentrated in the airborne middle of
		// the arc; smoothstep ends at exactly one full turn (upright).
		flipU := clamp01((u - 0.12) / 0.76)
		f.hips[0] = -2 * math.Pi * smoothstep01(flipU)
		arcU := clamp01((u - 0.08) / 0.84)
		f.hipsBob = 0.11 * float32(math.Sin(float64(arcU*math.Pi))) * damp
		if u < 0.22 {
			// Crouch anticipation before takeoff (secondary: damped).
			f.hipsBob -= 0.05 * float32(math.Sin(float64(u/0.22*math.Pi))) * damp
		}
	case "jump":
		if p.clip == nil {
			// Procedural hop fallback: dip, rise, settle.
			s := float32(math.Sin(float64(u * math.Pi)))
			f.hipsBob = 0.17 * s * p.weight
			f.spine[0] = -0.07 * s * p.weight
			if u < 0.2 {
				f.hipsBob -= 0.04 * float32(math.Sin(float64(u/0.2*math.Pi))) * p.weight
			}
		}
	}
	return f
}

// applyProcedural multiplies this frame's procedural offsets onto the posed
// skeleton (after the idle layer, before companion overlays).
func (p *actionPlayer) applyProcedural(d *characterData, stillness float32) {
	if d == nil || !p.active() {
		return
	}
	f := p.proceduralFrame(stillness)
	applyBoneRotVec(d, "hips", f.hips)
	applyBoneRotVec(d, "spine", f.spine)
	applyBoneRotVec(d, "chest", f.chest)
	applyBoneRotVec(d, "head", f.head)
	if f.hipsBob != 0 {
		if node, ok := d.Humanoid["hips"]; ok && node >= 0 && node < len(d.Local) {
			d.Local[node].Translation[1] += f.hipsBob
		}
	}
}

// smoothstep01 is the classic 0..1 smoothstep with zero slope at both ends.
func smoothstep01(x float32) float32 {
	if x <= 0 {
		return 0
	}
	if x >= 1 {
		return 1
	}
	return x * x * (3 - 2*x)
}

// easeInOutCubic eases 0..1 with a cubic in/out curve.
func easeInOutCubic(u float32) float32 {
	u = clamp01(u)
	if u < 0.5 {
		return 4 * u * u * u
	}
	v := -2*u + 2
	return 1 - v*v*v/2
}

// resolveActionClipPath finds an action clip file. An explicit flag path
// wins verbatim (the loader warns when it is missing); otherwise the
// conventional repo layout is probed relative to the working directory and
// the executable, and absence is silent (the action degrades gracefully).
func resolveActionClipPath(flagPath, file string) string {
	if flagPath != "" {
		return flagPath
	}
	candidates := []string{file, filepath.Join("..", file)}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		candidates = append(candidates, filepath.Join(dir, file), filepath.Join(dir, "..", file))
	}
	for _, c := range candidates {
		if _, err := os.Stat(c); err == nil {
			return c
		}
	}
	return ""
}

// --- renderer glue ---

// requestAction is the renderer's action entry point for companion-queue and
// autopilot requests. Walk/run become a persistent locomotion intent (the
// keyboard owns Walk() every frame, so the intent is re-applied after the
// autopilot each frame until cleared); everything else goes to the player.
// Requests launched while the physics body is airborne are dropped unless
// jump-family.
func (r *renderer) requestAction(name string, duration float32) bool {
	name = normalizeActionName(name)
	switch name {
	case "walk":
		return r.startActionWalk(false)
	case "run":
		return r.startActionWalk(true)
	case "stop":
		r.actionWalk.on = false
		r.act.stop()
		return true
	}
	if r.body != nil && !r.body.Grounded && !isJumpFamilyAction(name) {
		return false
	}
	locomotion := r.body != nil && isLocomotionState(r.body.AnimationState())
	return r.act.request(name, duration, locomotion)
}

// isLocomotionState reports whether a physics animation state is walk/run.
func isLocomotionState(state string) bool {
	return state == "walk" || state == "run"
}

// startActionWalk records a walk/run intent and applies it immediately so
// this frame's pose already uses the locomotion clip.
func (r *renderer) startActionWalk(run bool) bool {
	if r.body == nil {
		return false
	}
	dir := int(r.body.Facing)
	if dir == 0 {
		dir = 1
	}
	r.actionWalk = actionWalkIntent{on: true, dir: dir, run: run}
	r.body.Walk(float32(dir), run)
	if r.autopilot != nil {
		r.autopilot.suspend(3)
	}
	return true
}

// applyActionLocomotion re-applies the walk/run intent after the autopilot,
// before physics steps. User arrow input clears the intent (see
// handleInput), so a core-requested walk never fights the keyboard.
func (r *renderer) applyActionLocomotion() {
	if r.body == nil || !r.actionWalk.on || r.body.Grabbed {
		return
	}
	r.body.Walk(float32(r.actionWalk.dir), r.actionWalk.run)
}

// drainActionRequests consumes the companion's queued physical actions and
// the autopilot's pending ambient gesture. Called at the top of
// poseCharacter so direct renderer callers (tests, offscreen) also pump it.
func (r *renderer) drainActionRequests(dt float32) {
	if dt > 0 && r.autopilotActionCooldown > 0 {
		r.autopilotActionCooldown -= dt
	}
	if r.companion != nil && len(r.companion.actionQueue) > 0 {
		queue := r.companion.actionQueue
		r.companion.actionQueue = r.companion.actionQueue[:0]
		for _, qa := range queue {
			r.requestAction(qa.name, qa.duration)
		}
	}
	if r.autopilot != nil && r.autopilot.pendingAction != "" {
		name := r.autopilot.pendingAction
		r.autopilot.pendingAction = ""
		if r.autopilotActionCooldown <= 0 && r.requestAction(name, 0) {
			r.autopilotActionCooldown = autopilotActionCooldownSeconds
		}
	}
}
