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
	startWindow  rect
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
		switch {
		case part == partNone:
			// Transparent area: the OS routes the click elsewhere (for the
			// layered window) or NCHITTEST already passed it through.
		case in.doubleClick && part == partHead:
			r.interact.headPats++
			r.interact.headPatTimer = headPatDuration
			r.emit("double_click", part)
		case part == partHead:
			r.interact.headPats++
			r.interact.headPatTimer = headPatDuration
			r.emit("head_patted", part)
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
	}
	if in.released || in.captureLost {
		if r.interact.dragging {
			r.endDrag()
			r.emit("drag_released", partNone)
		}
	}
}

func (r *renderer) startDrag() {
	r.interact.dragging = true
	r.interact.startCursor, _ = cursorPos()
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
}

func (r *renderer) endDrag() {
	r.interact.dragging = false
	r.window.setCapture(false)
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

// describeEvent is the log line for one interaction event.
func describeEvent(e interactionEvent) string {
	return fmt.Sprintf("event %s part=%s", e.Kind, e.Part)
}
