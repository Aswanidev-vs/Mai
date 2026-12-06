//go:build windows

// Synthetic-input self-test for the interaction pipeline. No human is needed:
// it posts the same Win32 messages a mouse produces and asserts the resulting
// state transitions and character events.
package main

import "fmt"

func runSelfTest(w *nativeWindow, r *renderer) int {
	fails := 0
	check := func(name string, ok bool, detail string) {
		if ok {
			fmt.Printf("PASS %s\n", name)
		} else {
			fmt.Printf("FAIL %s (%s)\n", name, detail)
			fails++
		}
	}
	drain := func() []interactionEvent {
		var out []interactionEvent
		for {
			select {
			case e := <-r.events:
				out = append(out, e)
			default:
				return out
			}
		}
	}
	has := func(evs []interactionEvent, kind string) bool {
		for _, e := range evs {
			if e.Kind == kind {
				return true
			}
		}
		return false
	}
	step := func() { r.handleInput(1.0 / 60.0) }

	width, height := int32(r.extent.Width), int32(r.extent.Height)
	cam := r.characterCamera()
	capsuleCenter := func(part bodyPart) ([3]float32, bool) {
		for _, c := range r.charData.Hitboxes {
			if c.Part == part {
				return scale3(add3(c.A, c.B), 0.5), true
			}
		}
		return [3]float32{}, false
	}

	// 1. Per-pixel WM_NCHITTEST.
	head, ok := capsuleCenter(partHead)
	if !ok {
		fmt.Println("FAIL no head hitbox")
		return 1
	}
	hx, hy := cam.project(head, width, height)
	sx, sy := w.clientToScreen(hx, hy)
	res := w.sendMessage(wmNcHitTest, 0, makeLParam(sx, sy))
	check("NCHITTEST on head = HTCLIENT", res == 1, fmt.Sprintf("got %d", int64(res)))
	ex, ey := w.clientToScreen(4, 4)
	res = w.sendMessage(wmNcHitTest, 0, makeLParam(ex, ey))
	check("NCHITTEST on empty corner = HTTRANSPARENT", res == ^uintptr(0), fmt.Sprintf("got %d", int64(res)))

	// 2. Head pat.
	drain()
	w.sendMessage(wmLButtonDn, 1, makeLParam(hx, hy))
	step()
	evs := drain()
	check("head click raises head_patted", has(evs, "head_patted"), fmt.Sprintf("%v", evs))
	check("head pat starts the nod reaction", r.interact.headPatTimer > 0, "timer is 0")
	w.sendMessage(wmLButtonUp, 0, makeLParam(hx, hy))
	step()
	drain()

	// 3. Double click on the head.
	w.sendMessage(wmLButtonDblClk, 1, makeLParam(hx, hy))
	step()
	evs = drain()
	check("double click raises double_click", has(evs, "double_click"), fmt.Sprintf("%v", evs))
	w.sendMessage(wmLButtonUp, 0, makeLParam(hx, hy))
	step()
	drain()

	// 4. Grab and drag the torso.
	torso, ok := capsuleCenter(partTorso)
	if !ok {
		fmt.Println("FAIL no torso hitbox")
		return fails + 1
	}
	tx, ty := cam.project(torso, width, height)
	if r.pickAt(tx, ty) == partNone {
		fmt.Println("FAIL torso capsule is not pickable at its center")
		return fails + 1
	}
	setCursorPos(400, 400)
	w.sendMessage(wmLButtonDn, 1, makeLParam(tx, ty))
	step()
	evs = drain()
	check("body press raises drag_started", has(evs, "drag_started"), fmt.Sprintf("%v", evs))
	check("drag state active", r.interact.dragging, "not dragging")

	before := w.windowRect()
	// Move well outside the window's original bounds: capture must keep the
	// drag alive beyond the character.
	setCursorPos(600, 800)
	step()
	after := w.windowRect()
	check("drag moves the window with the cursor",
		after.Left-before.Left == 200 && after.Top-before.Top == 400,
		fmt.Sprintf("moved %d,%d", after.Left-before.Left, after.Top-before.Top))

	w.sendMessage(wmLButtonUp, 0, makeLParam(tx, ty))
	step()
	evs = drain()
	check("release raises drag_released", has(evs, "drag_released"), fmt.Sprintf("%v", evs))
	check("drag state cleared", !r.interact.dragging, "still dragging")

	// 5. Lost capture ends a drag instead of leaving it stuck.
	setCursorPos(400, 400)
	w.sendMessage(wmLButtonDn, 1, makeLParam(tx, ty))
	step()
	w.sendMessage(wmCaptureChanged, 0, 0)
	step()
	check("capture loss ends the drag", !r.interact.dragging, "still dragging")
	w.sendMessage(wmLButtonUp, 0, makeLParam(tx, ty))
	step()
	drain()

	// 6. Desktop physics (only when -physics is on).
	if r.body != nil {
		stepFrame := func() {
			r.handleInput(1.0 / 60.0)
			r.body.Step(1.0/60.0, nil, virtualScreenBounds())
			r.poseCharacter(1.0 / 60.0)
		}
		startX := r.body.Feet.X
		w.sendMessage(wmKeyDown, vkRight, 0)
		for i := 0; i < 30; i++ {
			stepFrame()
		}
		check("arrow key walks right", r.body.Feet.X > startX+5, fmt.Sprintf("%f -> %f", startX, r.body.Feet.X))
		check("walking state", r.body.AnimationState() == "walk", r.body.AnimationState())
		check("walk clip selected with a crossfade", r.idle.clip == r.walkClip && r.fadeLeft > 0,
			fmt.Sprintf("clip match=%v fade=%f", r.idle.clip == r.walkClip, r.fadeLeft))
		w.sendMessage(wmKeyUp, vkRight, 0)
		stepFrame()

		w.sendMessage(wmKeyDown, vkSpace, 0)
		stepFrame()
		check("space jumps", !r.body.Grounded && r.body.Vel.Y < 0, fmt.Sprintf("grounded=%v vy=%f", r.body.Grounded, r.body.Vel.Y))
		check("jump state", r.body.AnimationState() == "jump", r.body.AnimationState())
		w.sendMessage(wmKeyUp, vkSpace, 0)
		stepFrame()
	}

	if fails == 0 {
		fmt.Println("SELFTEST PASS")
	} else {
		fmt.Printf("SELFTEST FAIL: %d check(s)\n", fails)
	}
	return fails
}
