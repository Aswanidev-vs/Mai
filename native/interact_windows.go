//go:build windows

// Interaction state machine: turns window input into character events
// (head pats, drags, double clicks) and moves the window while dragging.
package main

import (
	"fmt"
	"math"
)

const headPatDuration = 0.9 // seconds

// interactionEvent is reported to the Go core (later over the WS bridge).
type interactionEvent struct {
	Kind string
	Part string
}

type interactionState struct {
	dragging     bool
	dragStarted  bool
	startCursor  point
	lastCursor   point
	startWindow  rect
	dragVel      Vec2 // pointer speed in px/s, smoothed from move deltas
	headPatTimer float32
	headPats     int
}

// pickAt casts the pointer ray through the character hitboxes.
func (r *renderer) pickAt(px, py int32) bodyPart {
	if r.charData == nil || len(r.charData.Hitboxes) == 0 || r.extent.Width == 0 {
		return partNone
	}
	part, _ := hitCapsules(r.characterCamera().rayFor(px, py, int32(r.extent.Width), int32(r.extent.Height)), r.charData.Hitboxes)
	return part
}

// hitTestScreen is installed on the window for WM_NCHITTEST: it decides per
// position whether the window accepts the mouse event or passes it through.
func (r *renderer) hitTestScreen(screenX, screenY int32) bool {
	cx, cy, ok := r.window.screenToClient(screenX, screenY)
	if !ok {
		return false
	}
	return r.pickAt(cx, cy) != partNone
}

func (r *renderer) emit(kind string, part bodyPart) {
	if r.events == nil {
		return
	}
	select {
	case r.events <- interactionEvent{Kind: kind, Part: part.String()}:
	default: // the core is not draining; never block the render loop
	}
}

// handleInput consumes the window's input edges for one frame.
func (r *renderer) handleInput(dt float32) {
	if r.interact.headPatTimer > 0 {
		r.interact.headPatTimer = maxf(0, r.interact.headPatTimer-dt)
	}
	in := r.window.takeInput()

	if in.pressed {
		part := r.pickAt(in.pressX, in.pressY)
		if r.verbose {
			fmt.Printf("[INPUT] press (%d,%d) part=%s\n", in.pressX, in.pressY, part)
		}
		switch {
		case part == partNone:
			// Transparent area: the OS routes the click elsewhere (for the
			// layered window) or NCHITTEST already passed it through.
		case in.doubleClick && part == partHead:
			if r.interact.headPatTimer <= 0 {
				r.interact.headPats++
				r.interact.headPatTimer = headPatDuration
			}
			r.emit("double_click", part)
		case part == partHead:
			// One pat per reaction window: rapid clicks should not stack nods.
			if r.interact.headPatTimer <= 0 {
				r.interact.headPats++
				r.interact.headPatTimer = headPatDuration
				r.emit("head_patted", part)
			}
		default:
			r.startDrag()
			r.emit("drag_started", part)
		}
	}
	if in.rightPressed {
		if part := r.pickAt(in.mouseX, in.mouseY); part != partNone {
			r.emit("menu", part)
			r.showMenu()
		}
	}
	if r.interact.dragging && in.moves {
		r.moveDrag()
		if r.body != nil {
			// Keep the physics anchor under the pointer so the drop point is
			// where the user let go, not the grab point.
			wr := r.window.windowRect()
			r.body.Place(Vec2{
				X: float32(wr.Left) + float32(r.extent.Width)/2,
				Y: float32(wr.Top) + float32(r.extent.Height),
			})
		}
	}
	if in.released || in.captureLost {
		if r.interact.dragging {
			r.endDrag()
			r.emit("drag_released", partNone)
		}
	}

	// Desktop physics: drags grab the body, arrow keys walk, space jumps.
	if r.body != nil {
		if r.interact.dragging && !r.body.Grabbed {
			r.body.Grab()
		}
		if !r.interact.dragging && r.body.Grabbed {
			r.body.Release(r.interact.dragVel)
			r.interact.dragVel = Vec2{}
		}
		dir := float32(0)
		if in.left {
			dir--
		}
		if in.right {
			dir++
		}
		if in.left || in.right || in.space {
			// The user has the controls: a core-requested walk/run action
			// yields immediately and stays yielded.
			r.actionWalk.on = false
		}
		r.body.Walk(dir, false)
		if in.space && !r.spaceHeld {
			r.body.Jump()
		}
		if r.autopilot != nil && (in.left || in.right || in.space) {
			// The user has the controls; let her be for a moment.
			r.autopilot.suspend(3)
		}
		r.spaceHeld = in.space
	}
}

func (r *renderer) startDrag() {
	r.interact.dragging = true
	r.interact.startCursor, _ = cursorPos()
	r.interact.lastCursor = r.interact.startCursor
	r.interact.dragVel = Vec2{}
	r.interact.startWindow = r.window.windowRect()
	r.window.setCapture(true)
}

func (r *renderer) moveDrag() {
	cur, ok := cursorPos()
	if !ok {
		return
	}
	dx := cur.X - r.interact.startCursor.X
	dy := cur.Y - r.interact.startCursor.Y
	r.window.moveTo(r.interact.startWindow.Left+dx, r.interact.startWindow.Top+dy)
	// Per-event delta drives her carried reactions (surprise, dizzy wobble)
	// and the throw velocity she is released with.
	stepX, stepY := float32(cur.X-r.interact.lastCursor.X), float32(cur.Y-r.interact.lastCursor.Y)
	if r.companion != nil {
		r.companion.onCarried(stepX, stepY)
	}
	// Moves arrive once per rendered frame, so scale to px/s and smooth.
	const blend = 0.5
	r.interact.dragVel.X += (stepX*60 - r.interact.dragVel.X) * blend
	r.interact.dragVel.Y += (stepY*60 - r.interact.dragVel.Y) * blend
	r.interact.lastCursor = cur
}

func (r *renderer) endDrag() {
	r.interact.dragging = false
	r.window.setCapture(false)
	// Cap the release velocity so a fast flick cannot fling her off screen.
	speed := float32(math.Hypot(float64(r.interact.dragVel.X), float64(r.interact.dragVel.Y)))
	if speed > throwVelocityCap {
		k := throwVelocityCap / speed
		r.interact.dragVel.X *= k
		r.interact.dragVel.Y *= k
	}
}

// showMenu opens the right-click companion menu and applies the choice.
func (r *renderer) showMenu() {
	switch r.window.popupMenu() {
	case menuQuit:
		r.window.Running = false
		r.window.destroy()
	case menuClickThrough:
		r.window.setClickThrough(!r.window.clickThrough)
	}
}

func maxf(a, b float32) float32 {
	return float32(math.Max(float64(a), float64(b)))
}

// setLocomotion switches the base clip with a two-clip crossfade: the
// outgoing clip keeps playing (at its own clock) until the fade ends.
func (r *renderer) setLocomotion(clip *animationClip) {
	if clip == nil || r.idle.clip == clip {
		return
	}
	r.prev = r.idle
	r.idle = playbackState{clip: clip, loop: true}
	r.fadeLeft = fadeSeconds
}

// blendPoses lerps the local pose toward target by t (translation/scale lerp,
// rotation slerp).
func blendPoses(from, to []nodeTRS, t float32) {
	for i := range to {
		if i >= len(from) {
			return
		}
		to[i].Translation = [3]float32{
			from[i].Translation[0] + (to[i].Translation[0]-from[i].Translation[0])*t,
			from[i].Translation[1] + (to[i].Translation[1]-from[i].Translation[1])*t,
			from[i].Translation[2] + (to[i].Translation[2]-from[i].Translation[2])*t,
		}
		to[i].Rotation = slerp4(from[i].Rotation, to[i].Rotation, t)
		to[i].Scale = [3]float32{
			from[i].Scale[0] + (to[i].Scale[0]-from[i].Scale[0])*t,
			from[i].Scale[1] + (to[i].Scale[1]-from[i].Scale[1])*t,
			from[i].Scale[2] + (to[i].Scale[2]-from[i].Scale[2])*t,
		}
	}
}

// enablePhysics attaches a desktop-physics body anchored to the window's feet.
func (r *renderer) enablePhysics() {
	if r.window == nil {
		return
	}
	wr := r.window.windowRect()
	w := float32(r.extent.Width)
	h := float32(r.extent.Height)
	r.body = &Body{
		Width: w, Height: h, Facing: 1,
		Feet: Vec2{X: float32(wr.Left) + w/2, Y: float32(wr.Top) + h},
	}
}

// desktopSurfaces returns the platforms available this frame.
func (r *renderer) desktopSurfaces() []Surface {
	if r.tracker == nil {
		return nil
	}
	return r.tracker.surfaces()
}

// describeEvent is the log line for one interaction event.
func describeEvent(e interactionEvent) string {
	return fmt.Sprintf("event %s part=%s", e.Kind, e.Part)
}
