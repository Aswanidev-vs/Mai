package server

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// registerTestClient puts a client in the hub map without starting Run(), so
// fanout can be exercised in isolation (writePump would need a real conn).
func registerTestClient(hub *Hub, client *Client) {
	hub.mu.Lock()
	hub.clients[client] = true
	hub.mu.Unlock()
}

func isRegistered(hub *Hub, client *Client) bool {
	hub.mu.RLock()
	defer hub.mu.RUnlock()
	return hub.clients[client]
}

func withReliableClientSendWait(t *testing.T, wait time.Duration) {
	t.Helper()
	old := reliableClientSendWait
	reliableClientSendWait = wait
	t.Cleanup(func() { reliableClientSendWait = old })
}

func TestFanoutEvictsClientThatCannotAcceptReliableFrame(t *testing.T) {
	withReliableClientSendWait(t, 20*time.Millisecond)

	hub := NewHub()
	client := &Client{hub: hub, send: make(chan outboundMessage, 1), id: "slow"}
	registerTestClient(hub, client)
	// Fill the queue and never drain it: this client cannot keep up.
	client.send <- outboundMessage{data: []byte("occupied")}

	done := make(chan struct{})
	go func() {
		hub.fanout(outboundMessage{data: []byte{frameTagTTSChunk}, binary: true, reliable: true})
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("fanout blocked indefinitely on a slow client")
	}

	// The frame is never "dropped and forgotten": the client is evicted so it
	// reconnects and resyncs instead of playing a gapped timeline.
	assert.False(t, isRegistered(hub, client), "slow client should be evicted")
	_ = <-client.send // the pre-existing item
	_, open := <-client.send
	assert.False(t, open, "evicted client's send channel should be closed")
}

func TestFanoutDeliversReliableFrameWhenQueueHasRoom(t *testing.T) {
	withReliableClientSendWait(t, time.Second)

	hub := NewHub()
	client := &Client{hub: hub, send: make(chan outboundMessage, 4), id: "ok"}
	registerTestClient(hub, client)

	frame := []byte{frameTagTTSChunk, 0x01, 0x02}
	hub.fanout(outboundMessage{data: frame, binary: true, reliable: true})

	assert.True(t, isRegistered(hub, client), "a healthy client must not be evicted")
	select {
	case got := <-client.send:
		assert.True(t, got.binary)
		assert.Equal(t, frame, got.data)
	case <-time.After(time.Second):
		t.Fatal("reliable frame was not delivered")
	}
}

func TestFanoutShedsDroppableWithoutEvicting(t *testing.T) {
	hub := NewHub()
	client := &Client{hub: hub, send: make(chan outboundMessage, 1), id: "busy"}
	registerTestClient(hub, client)
	client.send <- outboundMessage{data: []byte("keep")}

	hub.fanout(outboundMessage{data: []byte("interim transcript")})

	assert.True(t, isRegistered(hub, client), "droppable overflow must not evict")
	assert.Equal(t, int64(1), client.dropped.Load(), "shed notification should be counted")
	select {
	case got := <-client.send:
		assert.Equal(t, []byte("keep"), got.data, "queued message must be untouched")
	case <-time.After(time.Second):
		t.Fatal("existing message disappeared")
	}
}

func TestFanoutDoneResetsBacklogWithoutDroppingQueuedFrames(t *testing.T) {
	hub := NewHub()
	client := &Client{hub: hub, send: make(chan outboundMessage, 8), id: "ok"}
	registerTestClient(hub, client)

	hub.fanout(outboundMessage{data: []byte{1}, binary: true, reliable: true})
	hub.fanout(outboundMessage{data: []byte{2}, binary: true, reliable: true})
	require.Equal(t, int64(2), client.reliableBacklog.Load())

	hub.fanout(outboundMessage{data: []byte{3}, binary: true, reliable: true, done: true})
	assert.Equal(t, int64(0), client.reliableBacklog.Load(),
		"done should clear lag accounting for the next utterance")

	// Resetting the counter must not reset the ordered queue.
	for i := byte(1); i <= 3; i++ {
		select {
		case got := <-client.send:
			require.Len(t, got.data, 1)
			assert.Equal(t, i, got.data[0], "frames must stay in order")
		case <-time.After(time.Second):
			t.Fatalf("frame %d missing from queue", i)
		}
	}
}
