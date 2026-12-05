package session

import (
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestConcurrentManagerUse hammers every entry point from many goroutines at
// once. Its only assertion is that it finishes; the value is under -race, where
// it fails loudly if any hot-path read escapes an atomic.
func TestConcurrentManagerUse(t *testing.T) {
	m := NewManager()

	const goroutines = 8
	const iterations = 300

	var wg sync.WaitGroup

	for g := 0; g < goroutines; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				switch (g + i) % 6 {
				case 0:
					m.SetState(StateListening)
				case 1:
					m.SetState(StateSpeaking)
					m.ObserveOverlap()
				case 2:
					m.Overlap()
					m.State()
				case 3:
					m.SetState(StateBoth)
				case 4:
					m.SetState(StateCancelling)
					m.SetState(StateIdle)
				case 5:
					m.SetState(StateFailed)
				}
			}
		}(g)
	}

	wg.Wait()
	assert.Contains(t, []State{StateIdle, StateListening, StateSpeaking, StateBoth, StateCancelling, StateFailed}, m.State())
}

// A zero-value Manager must not report a state the WebSocket bridge would
// render as garbage.
func TestZeroManagerDefaultsToIdle(t *testing.T) {
	var zero Manager
	require.Equal(t, StateIdle, zero.State())
	require.False(t, zero.ObserveOverlap(), "there is no assistant audio to overlap with")
}

func TestSetStateAcceptsLegalPaths(t *testing.T) {
	paths := [][]State{
		{StateIdle, StateListening},
		{StateIdle, StateListening, StateSpeaking, StateBoth, StateCancelling, StateIdle},
		// The assistant loses the floor when the user talks over her.
		{StateIdle, StateListening, StateSpeaking, StateBoth, StateListening},
		{StateIdle, StateFailed, StateIdle},
	}

	for _, path := range paths {
		m := NewManager()
		for _, s := range path {
			require.NoErrorf(t, m.SetState(s), "%s -> %s", path, s)
			require.Equal(t, s, m.State())
		}
	}
}

func TestSetStateRejectsIllegalTransitions(t *testing.T) {
	tests := []struct {
		name string
		path []State
		to   State
	}{
		{"idle cannot start speaking with no turn", []State{StateIdle}, StateSpeaking},
		{"idle has no audio to overlap with", []State{StateIdle}, StateBoth},
		{"idle cannot start cancelling", []State{StateIdle}, StateCancelling},
		{"a cancelled turn cannot resume speaking", []State{StateIdle, StateListening, StateSpeaking, StateCancelling}, StateSpeaking},
		{"a cancelled turn cannot resume listening", []State{StateIdle, StateListening, StateSpeaking, StateCancelling}, StateListening},
		{"a cancelled turn cannot jump back to both", []State{StateIdle, StateListening, StateSpeaking, StateCancelling}, StateBoth},
		{"a failed turn cannot resume speaking", []State{StateIdle, StateFailed}, StateSpeaking},
		{"a failed turn cannot resume listening", []State{StateIdle, StateFailed}, StateListening},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := NewManager()
			for _, s := range tc.path {
				require.NoError(t, m.SetState(s), "test path must be legal")
			}
			before := m.State()

			err := m.SetState(tc.to)

			require.Error(t, err)
			require.ErrorIs(t, err, ErrIllegalTransition)
			// Rejected, not applied: a stale goroutine must not be able to
			// put the machine back into speaking.
			assert.Equal(t, before, m.State())
		})
	}
}

func TestSetStateAllowsIdempotentRestate(t *testing.T) {
	m := NewManager()

	// Two goroutines learn about the same transition independently; neither
	// should see an error for reporting it.
	require.NoError(t, m.SetState(StateListening))
	require.NoError(t, m.SetState(StateListening))
	require.NoError(t, m.SetState(StateSpeaking))
	require.NoError(t, m.SetState(StateSpeaking))
	require.Equal(t, StateSpeaking, m.State())
}

func TestObserveOverlapRecordsEpisodes(t *testing.T) {
	m := NewManager()

	require.False(t, m.ObserveOverlap(), "idle has no assistant audio")
	require.NoError(t, m.SetState(StateListening))
	require.False(t, m.ObserveOverlap(), "listening is not overlapping")

	require.NoError(t, m.SetState(StateSpeaking))
	before := time.Now()
	require.True(t, m.ObserveOverlap())
	assert.Equal(t, StateBoth, m.State())
	require.False(t, m.ObserveOverlap(), "already inside the overlap")

	time.Sleep(20 * time.Millisecond)
	require.NoError(t, m.SetState(StateSpeaking))

	stats := m.Overlap()
	assert.EqualValues(t, 1, stats.Count)
	assert.GreaterOrEqual(t, stats.Total, 20*time.Millisecond)
	assert.GreaterOrEqual(t, stats.Longest, 20*time.Millisecond)
	assert.False(t, stats.FirstAt.Before(before))
	assert.False(t, stats.LastAt.Before(stats.FirstAt))
}

// TestClassify locks in the distinctions barge-in currently cannot make. Every
// row is an observation the live path can actually produce: the levels come from
// the measured room (residual 0.0844 was a reported false trigger) and the
// coherence figures from the measured echo-path gap.
func TestClassify(t *testing.T) {
	tests := []struct {
		name string
		in   Features
		want AudioClass
	}{
		{
			// Mai's leaked voice after warmup, at the residual level that was
			// actually reported cuting her off.
			name: "echo tail during playback is her own voice",
			in:   Features{ResidualRMS: 0.0844, Coherence: 0.81, Speech: true, Overlap: 300 * time.Millisecond, AssistantSpeaking: true},
			want: ClassEcho,
		},
		{
			name: "echo exactly at the ceiling is still echo",
			in:   Features{ResidualRMS: 0.05, Coherence: EchoCoherenceMax, Speech: true, AssistantSpeaking: true},
			want: ClassEcho,
		},
		{
			name: "echo wins even when the frame is quiet",
			in:   Features{ResidualRMS: 0.002, Coherence: 0.95, Speech: true, AssistantSpeaking: true},
			want: ClassEcho,
		},
		{
			// A fan or HVAC drone: clears every energy gate, carries no words.
			name: "laptop fan over playback is noise",
			in:   Features{ResidualRMS: 0.06, Coherence: 0.12, Speech: false, Overlap: 200 * time.Millisecond, AssistantSpeaking: true},
			want: ClassNoise,
		},
		{
			name: "loud and unvoiced is still noise",
			in:   Features{ResidualRMS: 0.9, Coherence: 0.2, Speech: false, AssistantSpeaking: true},
			want: ClassNoise,
		},
		{
			name: "silence is noise",
			in:   Features{ResidualRMS: 0.0007, Coherence: 0, Speech: false, Overlap: 0},
			want: ClassNoise,
		},
		{
			name: "quiet speech is below the gate",
			in:   Features{ResidualRMS: ResidualGateRMS / 2, Speech: true, AssistantSpeaking: true},
			want: ClassNoise,
		},
		{
			name: "mm-hmm over her sentence is backchannel",
			in:   Features{ResidualRMS: 0.031, Coherence: 0.38, Speech: true, Overlap: 240 * time.Millisecond, AssistantSpeaking: true},
			want: ClassBackchannel,
		},
		{
			name: "backchannel exactly at the ceiling is still backchannel",
			in:   Features{ResidualRMS: 0.031, Coherence: 0.38, Speech: true, Overlap: BackchannelMaxOverlap, AssistantSpeaking: true},
			want: ClassBackchannel,
		},
		{
			name: "past the ceiling the user is carrying content",
			in:   Features{ResidualRMS: 0.031, Coherence: 0.38, Speech: true, Overlap: BackchannelMaxOverlap + time.Millisecond, AssistantSpeaking: true},
			want: ClassBargeIn,
		},
		{
			name: "a skipped coherence scan cannot read as echo",
			in:   Features{ResidualRMS: 0.031, Coherence: 0, Speech: true, Overlap: 240 * time.Millisecond, AssistantSpeaking: true},
			want: ClassBackchannel,
		},
		{
			name: "wait no over her sentence is barge-in",
			in:   Features{ResidualRMS: 0.045, Coherence: 0.41, Speech: true, Overlap: 700 * time.Millisecond, AssistantSpeaking: true},
			want: ClassBargeIn,
		},
		{
			// Overlap is zero whenever the assistant is silent — ObserveOverlap
			// only ever records a speaking→both transition — so ordinary speech
			// with Mai quiet can never read as an interruption.
			name: "the user talking with Mai silent interrupts nothing",
			in:   Features{ResidualRMS: 0.05, Coherence: 0, Speech: true, Overlap: 0},
			want: ClassBackchannel,
		},
		{
			name: "no assistant audio means coherence is never echo",
			in:   Features{ResidualRMS: 0.05, Coherence: 0.9, Speech: false, Overlap: 0},
			want: ClassNoise,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, Classify(tc.in))
		})
	}
}

func TestClassifyIsDeterministic(t *testing.T) {
	f := Features{ResidualRMS: 0.031, Coherence: 0.38, Speech: true, Overlap: 240 * time.Millisecond, AssistantSpeaking: true}
	first := Classify(f)
	for i := 0; i < 100; i++ {
		require.Equal(t, first, Classify(f))
	}
}
