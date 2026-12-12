//go:build windows

// Autonomous behavior for the desktop companion. When nobody is interacting
// with her she idles, wanders along whatever she is standing on, hops onto
// reachable window tops and rests (the physics makes her sit after a while).
// Pure logic over Body and Surface so it is unit-testable without a display.
package main

// behaviorState is the autopilot's current intent.
type behaviorState uint8

const (
	bIdle behaviorState = iota
	bWalk
	bRest
)

// autopilot is a small deterministic state machine. A seeded xorshift keeps
// runs reproducible in tests while still varying at runtime.
type autopilot struct {
	rng     uint32
	state   behaviorState
	timer   float32
	targetX float32
	climb   *Surface // window top she is hopping onto, nil for a plain walk
	pause   float32  // autonomy is suspended after user input
	driving bool     // the autopilot itself set the current Walk intent
	// pendingAction is an ambient physical action rolled on arrival at a
	// destination ("wave"/"clap"/"bow"); the renderer drains it and applies
	// its own longer cooldown, so this only ever *offers* a gesture.
	pendingAction string
}

func newAutopilot(seed uint32) *autopilot {
	if seed == 0 {
		seed = 0x9e3779b9
	}
	return &autopilot{rng: seed, timer: 1.2}
}

// rand01 advances the xorshift and returns [0,1).
func (a *autopilot) rand01() float32 {
	a.rng ^= a.rng << 13
	a.rng ^= a.rng >> 17
	a.rng ^= a.rng << 5
	return float32(a.rng&0xFFFFFF) / float32(0x1000000)
}

// suspend pauses autonomy for d seconds; user input and conversation call it.
func (a *autopilot) suspend(d float32) {
	if d > a.pause {
		a.pause = d
	}
}

// Update drives the body for one frame. suspended is true while the pointer,
// the keyboard or the conversation owns her.
func (a *autopilot) Update(dt float32, b *Body, surfaces []Surface, bounds [4]float32, suspended bool) {
	if b == nil {
		return
	}
	if suspended {
		a.suspend(2.5)
		a.stop(b)
		return
	}
	if a.pause > 0 {
		a.pause -= dt
		a.stop(b)
		return
	}
	a.timer -= dt
	switch a.state {
	case bIdle:
		if a.timer <= 0 {
			a.choose(b, surfaces, bounds)
		}
	case bWalk:
		dx := a.targetX - b.Feet.X
		if a.climb != nil && b.Grounded && absf(dx) < 20 && b.Feet.Y > a.climb.Top+4 {
			// Under a reachable ledge: hop. The jump physics lands her on
			// it when she falls back through the top.
			b.Jump()
			a.climb = nil
			a.stop(b)
			break
		}
		if absf(dx) < 6 {
			a.stop(b)
			a.state = bRest
			a.timer = 3 + 3*a.rand01()
			a.climb = nil
			a.pendingAction = a.rollAmbientAction()
			break
		}
		dir := float32(1)
		if dx < 0 {
			dir = -1
		}
		b.Walk(dir, false)
		a.driving = true
	case bRest:
		if a.timer <= 0 {
			a.state = bIdle
			a.timer = 0.8 + 2*a.rand01()
		}
	}
}

// ambientActionChance is the probability that arriving somewhere earns a
// small physical gesture. Low on purpose: the renderer adds its own 12 s
// cooldown on top.
const ambientActionChance = 0.18

var ambientActions = []string{"wave", "clap", "bow"}

// rollAmbientAction picks the gesture offered on arrival, or "" for none.
func (a *autopilot) rollAmbientAction() string {
	if a.rand01() >= ambientActionChance {
		return ""
	}
	return ambientActions[int(a.rand01()*float32(len(ambientActions)))%len(ambientActions)]
}

// stop releases a Walk intent the autopilot set, without touching a Walk the
// user's arrow keys own.
func (a *autopilot) stop(b *Body) {
	if a.driving {
		b.Walk(0, false)
		a.driving = false
	}
}

// choose picks the next thing to do: sometimes hop onto a reachable window
// top, otherwise walk somewhere on the current desktop.
func (a *autopilot) choose(b *Body, surfaces []Surface, bounds [4]float32) {
	if perch := a.reachablePerch(b, surfaces); perch != nil && a.rand01() < 0.45 {
		a.climb = perch
		a.targetX = (perch.Left + perch.Right) / 2
		a.state = bWalk
		return
	}
	a.climb = nil
	lo, hi := bounds[0]+20, bounds[2]-20
	a.targetX = lo + (hi-lo)*a.rand01()
	a.state = bWalk
}

// reachablePerch returns a window top she can jump onto from where she is, or
// nil. The jump apex is about 120 px, so only nearby ledges qualify.
func (a *autopilot) reachablePerch(b *Body, surfaces []Surface) *Surface {
	for i := range surfaces {
		s := &surfaces[i]
		rise := b.Feet.Y - s.Top
		if rise > 20 && rise < 105 && s.Right-s.Left > 40 {
			return s
		}
	}
	return nil
}
