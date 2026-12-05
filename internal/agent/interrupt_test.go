package agent

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// With the state unset the manager silently accepts everything, which is what
// made it inert: a HIGH interrupt arriving mid-answer must actually fire the
// cancel callback.
func TestRequestInterrupt_HighWhileSpeakingFiresCallback(t *testing.T) {
	im := NewInterruptManager()
	var got string
	im.SetCallbacks(func(msg string) { got = msg }, nil)
	im.SetState(true, false)

	accepted := im.RequestInterrupt(InterruptRequest{Level: InterruptHigh, Source: "user", Message: "stop"})

	assert.True(t, accepted)
	assert.Equal(t, "stop", got)
	assert.True(t, im.CanInterrupt(InterruptHigh))
}

func TestRequestInterrupt_QueuesWhenBusyAndNotUrgent(t *testing.T) {
	im := NewInterruptManager()
	fired := false
	im.SetCallbacks(func(string) { fired = true }, nil)
	im.SetState(true, true)

	accepted := im.RequestInterrupt(InterruptRequest{Level: InterruptNormal, Source: "user", Message: "mm-hmm"})

	assert.False(t, accepted)
	assert.False(t, fired)
	assert.Equal(t, 1, im.GetQueueSize())
}

func TestInterruptManager_SetStateAndState(t *testing.T) {
	im := NewInterruptManager()

	im.SetSpeaking(true)
	speaking, processing := im.State()
	assert.True(t, speaking)
	assert.False(t, processing)

	im.SetProcessing(true)
	im.SetSpeaking(false)
	speaking, processing = im.State()
	assert.False(t, speaking)
	assert.True(t, processing)

	im.SetState(false, false)
	speaking, processing = im.State()
	assert.False(t, speaking)
	assert.False(t, processing)
}

// Callbacks used to run while the manager held its lock, and onInterrupt
// reaches Speak() -> ttsTurnID -> SetSpeaking: re-entering the same mutex.
// The callback must now be invoked with the lock released.
func TestRequestInterrupt_CallbackMayReenterManager(t *testing.T) {
	im := NewInterruptManager()
	im.SetCallbacks(func(msg string) { im.SetState(false, false) }, nil)
	im.SetState(true, false)

	done := make(chan bool, 1)
	go func() {
		done <- im.RequestInterrupt(InterruptRequest{Level: InterruptHigh, Source: "user", Message: "stop"})
	}()

	select {
	case accepted := <-done:
		assert.True(t, accepted)
	case <-time.After(2 * time.Second):
		t.Fatal("RequestInterrupt deadlocked with a re-entrant callback")
	}
	speaking, _ := im.State()
	assert.False(t, speaking)
}

// The orchestrator must feed the manager its own turn activity; without this
// the flags stay false and every decision takes the permissive idle branch.
func TestOrchestrator_PublishesSpeakingState(t *testing.T) {
	o := &Orchestrator{interrupts: NewInterruptManager()}

	o.ttsTurnID()
	speaking, processing := o.interrupts.State()
	assert.True(t, speaking, "a spoken turn must mark the agent as speaking")
	assert.False(t, processing)

	o.endTTSTurn()
	speaking, _ = o.interrupts.State()
	assert.False(t, speaking, "closing the turn must mark the agent as silent")

	// endTTSTurn is idempotent: a second call must not resurrect state.
	o.endTTSTurn()
	speaking, _ = o.interrupts.State()
	assert.False(t, speaking)
}

// A finishing turn must not clear the cancel of the turn that replaced it.
func TestOrchestrator_TurnCancelGeneration(t *testing.T) {
	o := &Orchestrator{}
	ctxA, cancelA := context.WithCancel(context.Background())
	defer cancelA()
	genA := o.setTurnCancel(cancelA)

	ctxB, cancelB := context.WithCancel(context.Background())
	defer cancelB()
	genB := o.setTurnCancel(cancelB)

	o.clearTurnCancel(genA)
	o.InterruptCurrent()
	assert.NoError(t, ctxA.Err(), "the superseded turn must not be cancelled again")
	assert.Error(t, ctxB.Err(), "the current turn must still be cancellable")

	o.clearTurnCancel(genB)
	ctxC, cancelC := context.WithCancel(context.Background())
	defer cancelC()
	o.InterruptCurrent()
	assert.NoError(t, ctxC.Err(), "a cleared turn must not hold a stale cancel")
}

func TestClassifyInterruptLevels(t *testing.T) {
	assert.Equal(t, InterruptCritical, ClassifyInterrupt("this is an emergency"))
	assert.Equal(t, InterruptHigh, ClassifyInterrupt("cancel that"))
	assert.Equal(t, InterruptNormal, ClassifyInterrupt("what's the weather"))
}

// The interrupt manager state must survive concurrent pipeline pushes.
func TestInterruptManager_ConcurrentStateUpdates(t *testing.T) {
	im := NewInterruptManager()
	done := make(chan struct{})

	for i := 0; i < 4; i++ {
		go func(i int) {
			defer func() { done <- struct{}{} }()
			for j := 0; j < 200; j++ {
				im.SetSpeaking(i%2 == 0)
				im.SetProcessing(j%2 == 0)
				_, _ = im.State()
				im.RequestInterrupt(InterruptRequest{Level: InterruptNormal, Source: "test"})
				im.ClearQueue()
			}
		}(i)
	}

	for i := 0; i < 4; i++ {
		<-done
	}
	require.Equal(t, 0, im.GetQueueSize())
}
