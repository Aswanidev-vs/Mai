package memory

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"

	"github.com/user/mai/pkg/interfaces"
)

func TestEpisodicStore_PruneOlderThan(t *testing.T) {
	defer goleak.VerifyNone(t)

	// Retention 0 disables the background pruner so the explicit cutoff below
	// is the only thing that removes rows.
	store, err := newEpisodicStore(newTempDir(t)+"/retention.db", 0)
	require.NoError(t, err)
	defer store.Close()

	oldTS := time.Now().Add(-100 * 24 * time.Hour)
	recentTS := time.Now().Add(-time.Hour)
	require.NoError(t, store.StoreEvent(interfaces.MemoryEntry{
		ID: "old", Type: "user_input", Content: "old event", Timestamp: oldTS.Unix(),
	}))
	require.NoError(t, store.StoreEvent(interfaces.MemoryEntry{
		ID: "recent", Type: "user_input", Content: "recent event", Timestamp: recentTS.Unix(),
	}))

	deleted, err := store.PruneOlderThan(time.Now().Add(-90 * 24 * time.Hour))
	require.NoError(t, err)
	assert.EqualValues(t, 1, deleted)

	events, err := store.QueryEvents("", 10)
	require.NoError(t, err)
	require.Len(t, events, 1)
	assert.Equal(t, "recent", events[0].ID)
}

func TestEpisodicStore_PruneZeroCutoffDeletesNothing(t *testing.T) {
	defer goleak.VerifyNone(t)

	store, err := newEpisodicStore(newTempDir(t)+"/nothing.db", 0)
	require.NoError(t, err)
	defer store.Close()

	require.NoError(t, store.StoreEvent(interfaces.MemoryEntry{
		ID: "recent", Content: "recent event", Timestamp: time.Now().Unix(),
	}))

	// The zero time is far in the past; every stored event is newer.
	deleted, err := store.PruneOlderThan(time.Time{})
	require.NoError(t, err)
	assert.Zero(t, deleted)

	events, err := store.QueryEvents("", 10)
	require.NoError(t, err)
	require.Len(t, events, 1)
}

func TestEpisodicStore_PruneAfterCloseReturnsError(t *testing.T) {
	defer goleak.VerifyNone(t)

	store, err := newEpisodicStore(newTempDir(t)+"/closed.db", 0)
	require.NoError(t, err)
	require.NoError(t, store.StoreEvent(interfaces.MemoryEntry{ID: "one", Content: "x"}))
	require.NoError(t, store.Close())

	deleted, err := store.PruneOlderThan(time.Now())
	require.ErrorIs(t, err, errEpisodicClosed)
	assert.Zero(t, deleted)
}

func TestEpisodicStore_CloseStopsPruneLoop(t *testing.T) {
	defer goleak.VerifyNone(t)

	// Use the real (positive) retention so the ticker goroutine is running when
	// Close is called.
	store, err := newEpisodicStore(newTempDir(t)+"/ticker.db", defaultEpisodicRetention)
	require.NoError(t, err)

	done := make(chan struct{})
	go func() {
		_ = store.Close()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not stop the background prune loop")
	}
}
