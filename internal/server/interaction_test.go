package server

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/user/mai/internal/events"
	"github.com/user/mai/pkg/interfaces"
)

// TestHandleInteractionPublishesBusEvent covers the renderer → core direction:
// a native companion reporting a head pat must reach subscribers as a
// companion.interaction event.
func TestHandleInteractionPublishesBusEvent(t *testing.T) {
	bus := events.NewBus()
	got := make(chan interfaces.Event, 1)
	bus.Subscribe(MethodInteraction, func(e interfaces.Event) { got <- e })

	hub := NewHub()
	hub.eventBus = bus
	hub.HandleMessage(&Client{id: "test"}, []byte(`{"method":"companion.interaction","params":{"kind":"head_patted","part":"head"}}`))

	select {
	case e := <-got:
		require.Equal(t, MethodInteraction, e.Type)
		require.Equal(t, "head_patted", e.Payload["kind"])
		require.Equal(t, "head", e.Payload["part"])
	case <-time.After(time.Second):
		t.Fatal("companion.interaction was not published to the bus")
	}
}
