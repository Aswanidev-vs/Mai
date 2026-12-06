//go:build windows

// Desktop physics for the companion: a feet-anchored body that walks, runs,
// jumps, falls and lands on horizontal surfaces (window top edges, taskbar,
// screen floor). Pure simulation - no Win32 or Vulkan types here - so it is
// fully unit-testable and renderer-independent.
package main

import "math"

// Vec2 is a 2D point/vector in screen pixels (y down).
type Vec2 struct {
	X, Y float32
}

// Surface is a horizontal platform segment.
type Surface struct {
	Left, Right float32
	Top         float32
	Owner       uintptr // HWND that owns it, 0 for the screen
}

// Covers reports whether x lies on the surface.
func (s Surface) Covers(x float32) bool {
	return x >= s.Left && x <= s.Right
}

// contains reports whether the body's feet are over the surface.
func (s Surface) contains(b *Body) bool {
	return s.Covers(b.Feet.X)
}

// Body is the character's physical state. Feet position is the anchor: the
// window is placed so its bottom-center sits at Feet.
type Body struct {
	Feet     Vec2
	Vel      Vec2
	Grounded bool
	Surface  *Surface // support while grounded

	Width, Height float32 // character size in pixels

	Facing float32 // -1 left, +1 right

	Walking  bool
	Running  bool
	Grabbed  bool
	Jumping  bool
	Sitting  bool
	LandedAt float32 // seconds since the last landing (for the land reaction)
}

// Physics tuning (pixels, seconds). Gravity and the terminal fall speed are
// scaled for a 720 px / ~1.6 m companion: a jump clears ~120 px in ~0.55 s,
// long falls accelerate to a readable cap, and airborne horizontal motion
// bleeds off instead of gliding. The reference set the user supplied assumes
// a 150-250 px character; these are the same shapes scaled to her size.
const (
	gravityPx         = 3200.0
	walkSpeedPx       = 90.0
	runSpeedPx        = 220.0
	jumpSpeedPx       = 870.0
	maxFallPx         = 1200.0
	airDragPerFrame   = 0.94 // horizontal momentum decay per 60 Hz airborne frame
	bounceRestitution = 0.15 // subtle rebound on a hard landing
	bounceMinSpeedPx  = 300.0
	throwVelocityCap  = 1400.0
	maxStepSeconds    = 1.0 / 30.0
)

// Jump launches the body upward. Only meaningful when grounded.
func (b *Body) Jump() {
	if b.Grabbed {
		return
	}
	b.Vel.Y = -jumpSpeedPx
	b.Grounded = false
	b.Surface = nil
	b.Jumping = true
	b.Sitting = false
}

// Walk sets a horizontal direction (-1, 0, +1) and speed mode.
func (b *Body) Walk(dir float32, run bool) {
	if b.Grabbed {
		return
	}
	if dir < 0 {
		b.Facing = -1
	} else if dir > 0 {
		b.Facing = 1
	}
	b.Walking = dir != 0
	b.Running = run && dir != 0
	b.Sitting = false
}

// Grab suspends physics while the pointer drags the character.
func (b *Body) Grab() {
	b.Grabbed = true
	b.Grounded = false
	b.Surface = nil
	b.Walking = false
	b.Vel = Vec2{}
}

// Place moves the anchor while grabbed, so releasing drops her from where the
// pointer left her instead of snapping back to the grab point.
func (b *Body) Place(feet Vec2) {
	b.Feet = feet
	b.Vel = Vec2{}
}

// Release drops the character: it keeps a little of the drag velocity and
// falls under gravity.
func (b *Body) Release(dragVel Vec2) {
	b.Grabbed = false
	b.Vel = dragVel
}

// Step advances the simulation. surfaces is this frame's platform list (it may
// change every frame as windows move); bounds is the virtual desktop rectangle.
func (b *Body) Step(dt float32, surfaces []Surface, bounds [4]float32) {
	if dt <= 0 {
		return
	}
	if dt > maxStepSeconds {
		dt = maxStepSeconds
	}
	if b.Grabbed {
		return
	}
	b.LandedAt += dt

	// Horizontal movement.
	speed := float32(0)
	if b.Walking {
		speed = walkSpeedPx
		if b.Running {
			speed = runSpeedPx
		}
	}
	if b.Walking {
		b.Vel.X = b.Facing * speed
	} else if b.Grounded {
		b.Vel.X = 0 // friction stops her on the spot
	} else {
		// Air drag: 0.94 per 60 Hz frame, frame-rate independent.
		b.Vel.X *= float32(math.Pow(airDragPerFrame, float64(dt*60)))
	}

	// Gravity.
	if !b.Grounded {
		b.Vel.Y += gravityPx * dt
		if b.Vel.Y > maxFallPx {
			b.Vel.Y = maxFallPx
		}
	}

	// Follow a moving support: the platform carries her. Match by owner
	// window when possible, else by proximity to her feet.
	if b.Grounded {
		var support *Surface
		for i := range surfaces {
			s := &surfaces[i]
			if !s.Covers(b.Feet.X) {
				continue
			}
			if b.Surface != nil && b.Surface.Owner != 0 && s.Owner == b.Surface.Owner {
				support = s
				break
			}
			if math.Abs(float64(s.Top-b.Feet.Y)) < 12 {
				support = s
				break
			}
		}
		if support != nil && support.Top <= bounds[3] {
			b.Feet.Y = support.Top
			b.Vel.Y = 0
			b.Surface = support
		} else if b.Feet.Y < bounds[3]-1 {
			b.Grounded = false
			b.Surface = nil
		}
	}

	prevY := b.Feet.Y
	b.Feet.X += b.Vel.X * dt
	b.Feet.Y += b.Vel.Y * dt

	// Keep inside the desktop horizontally.
	if b.Feet.X < bounds[0] {
		b.Feet.X = bounds[0]
		b.Vel.X = 0
	}
	if b.Feet.X > bounds[2] {
		b.Feet.X = bounds[2]
		b.Vel.X = 0
	}

	// Landing: crossing a surface top while falling.
	if b.Vel.Y >= 0 {
		best := float32(math.MaxFloat32)
		var landed *Surface
		for i := range surfaces {
			s := &surfaces[i]
			if !s.contains(b) {
				continue
			}
			if prevY <= s.Top+1 && b.Feet.Y >= s.Top && s.Top < best {
				best = s.Top
				landed = s
			}
		}
		if landed != nil {
			impact := b.Vel.Y
			b.Feet.Y = landed.Top
			b.Vel.Y = 0
			if !b.Grounded {
				b.LandedAt = 0
				b.Jumping = false
			}
			b.Grounded = true
			b.Surface = landed
			if impact > bounceMinSpeedPx {
				// Subtle rebound so a hard drop has weight instead of
				// stopping dead.
				b.Vel.Y = -impact * bounceRestitution
				b.Grounded = false
			}
		}
	}

	// Floor: the bottom of the desktop is always a surface.
	if b.Feet.Y >= bounds[3] {
		impact := b.Vel.Y
		b.Feet.Y = bounds[3]
		b.Vel.Y = 0
		if !b.Grounded {
			b.LandedAt = 0
			b.Jumping = false
		}
		b.Grounded = true
		b.Surface = &Surface{Left: bounds[0], Right: bounds[2], Top: bounds[3]}
		if impact > bounceMinSpeedPx {
			b.Vel.Y = -impact * bounceRestitution
			b.Grounded = false
		}
	}

	// Sitting: resting on a surface without movement for a while.
	if b.Grounded && !b.Walking {
		if b.LandedAt > 2.5 {
			b.Sitting = true
		}
	} else {
		b.Sitting = false
	}
}

// AnimationState names the locomotion animation for the current body state.
func (b *Body) AnimationState() string {
	switch {
	case b.Grabbed:
		return "carried"
	case !b.Grounded && b.Vel.Y < 0:
		return "jump"
	case !b.Grounded:
		return "fall"
	case b.Sitting:
		return "sit"
	case b.Walking:
		if b.Running {
			return "run"
		}
		return "walk"
	case b.LandedAt < 0.25:
		return "land"
	default:
		return "idle"
	}
}

// WindowTopLeft converts the feet anchor into the window position.
func (b *Body) WindowTopLeft() Vec2 {
	return Vec2{X: b.Feet.X - b.Width/2, Y: b.Feet.Y - b.Height}
}
