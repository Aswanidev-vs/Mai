// Package session gives the voice pipeline one owner for the duplex state
// machine and the overlap measurements that feed barge-in classification.
//
// Manager tracks whose audio is in the air and records how long the user and
// assistant talk over each other. Classify is pure: it labels one observation
// of the microphone as echo, noise, backchannel or barge-in without touching
// manager state, so it can be table-driven in a test and replayed against
// recorded audio.
//
// Concurrency shape: every hot-path read is a plain atomic load and the single
// mutex guards only state-transition validation and the overlap counters — a
// handful of field assignments with no I/O and no allocation inside. Nothing
// here sends on a channel or waits on another subsystem, because the miniaudio
// capture callback runs inside this package's callers' budget.
package session

import (
	"log"
	"sync"
	"sync/atomic"
	"time"
)

// Manager owns the duplex state machine and the assistant-audio overlap
// counters. All methods are safe for concurrent use from the audio callback,
// the WebSocket goroutine, the LLM-stream goroutine and the TTS player
// goroutines simultaneously.
type Manager struct {
	state atomic.Value // State

	mu      sync.Mutex
	overlap overlap
}

// NewManager returns a Manager in StateIdle.
func NewManager() *Manager {
	m := &Manager{}
	m.state.Store(StateIdle)
	return m
}

// State returns the machine's current position. Lock-free: this replaces the
// isSpeaking load on the audio path.
func (m *Manager) State() State {
	s, ok := m.state.Load().(State)
	if !ok {
		return StateIdle
	}
	return s
}

// SetState moves the machine, rejecting illegal transitions with an error and a
// log line. It never panics: a rejected transition is a race between two
// goroutines reporting the same moment, and the loser of that race is normal
// operation, not a programming error.
func (m *Manager) SetState(s State) error {
	m.mu.Lock()
	err := m.setStateLocked(s)
	m.mu.Unlock()

	if err != nil {
		// Outside the lock: logging can block on stderr, and the audio
		// callback is one of the callers that may end up here.
		log.Printf("[SESSION] %v", err)
	}
	return err
}

func (m *Manager) setStateLocked(s State) error {
	from := m.State()
	if !legalTransition(from, s) {
		return transitionError(from, s)
	}
	if from == s {
		return nil
	}

	// start and finish are only ever called from setStateLocked, which always
	// starts an episode on the way into StateBoth — so an episode in progress is
	// exactly a machine sitting in StateBoth, and finish never sees an empty one.
	now := time.Now()
	if from == StateBoth {
		m.overlap.finish(now)
	}
	if s == StateBoth {
		m.overlap.start(now)
	}

	m.state.Store(s)
	return nil
}

// ObserveOverlap records that the user started talking over the assistant, which
// enters StateBoth, and reports whether a new overlap episode actually began.
//
// It is data collection, not a decision: today every burst that clears the
// barge-in gate is treated as a full interruption, so "mm-hmm" and "wait, no"
// cancel the assistant identically. Wave 3 needs the distribution of overlap
// lengths to tell them apart, and it cannot be reconstructed afterwards.
//
// Only speaking→both counts. A user talking while Mai is silent is ordinary
// turn-taking, not overlap, and while idle there is no assistant audio for an
// overlap to be measured against.
func (m *Manager) ObserveOverlap() bool {
	if m.State() != StateSpeaking {
		return false
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.State() != StateSpeaking {
		return false
	}
	return m.setStateLocked(StateBoth) == nil
}

// OverlapStats summarises the overlap episodes observed so far. Total and
// Longest only include episodes that have finished: an overlap still in progress
// is not counted until the machine leaves StateBoth.
type OverlapStats struct {
	Count   uint64
	Total   time.Duration
	Longest time.Duration
	FirstAt time.Time
	LastAt  time.Time
}

// Overlap returns a snapshot of the overlap counters. Takes the lock, so it
// belongs on a metrics or reporting path rather than the audio callback.
func (m *Manager) Overlap() OverlapStats {
	m.mu.Lock()
	defer m.mu.Unlock()
	return OverlapStats{
		Count:   m.overlap.count,
		Total:   m.overlap.total,
		Longest: m.overlap.longest,
		FirstAt: m.overlap.firstAt,
		LastAt:  m.overlap.lastAt,
	}
}

type overlap struct {
	count     uint64
	total     time.Duration
	longest   time.Duration
	firstAt   time.Time
	lastAt    time.Time
	startedAt time.Time // zero unless an episode is in progress
}

func (o *overlap) start(now time.Time) {
	o.count++
	if o.firstAt.IsZero() {
		o.firstAt = now
	}
	o.lastAt = now
	o.startedAt = now
}

func (o *overlap) finish(now time.Time) {
	d := now.Sub(o.startedAt)
	o.startedAt = time.Time{}
	o.total += d
	if d > o.longest {
		o.longest = d
	}
}
