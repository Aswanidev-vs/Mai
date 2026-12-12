package main

import (
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// waitOfflineReady polls the worker snapshot until a decode result is ready.
func waitOfflineReady(t *testing.T, w *offlineASRWorker) offlineASRResult {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		snap := w.Snapshot()
		if snap.Ready {
			return snap
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for offline decode result (last snapshot: %+v)", snap)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestOfflineASRWorker_SubmitReturnsDecodedText(t *testing.T) {
	release := make(chan struct{})
	entered := make(chan struct{}, 1)
	seen := make(chan []float32, 1)
	decode := func(samples []float32) string {
		select {
		case entered <- struct{}{}:
		default:
		}
		<-release
		seen <- append([]float32(nil), samples...)
		return fmt.Sprintf("text-%d", len(samples))
	}

	w := newOfflineASRWorker(decode, 0)
	require.NotNil(t, w)
	defer w.Stop()

	in := []float32{1, 2, 3}
	gen := w.Submit(in)

	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("decode func was never entered")
	}
	in[0] = 99 // Submit must have copied: the queued job must not alias this slice
	close(release)

	snap := waitOfflineReady(t, w)
	assert.True(t, snap.Ready)
	assert.Equal(t, gen, snap.Generation)
	assert.Equal(t, "text-3", snap.Text)

	select {
	case got := <-seen:
		assert.Equal(t, []float32{1, 2, 3}, got, "decode must see the copy taken at Submit, not the caller's slice")
	default:
		t.Fatal("decode func never reported its input")
	}
}

// A job in flight and a job still queued when Reset bumps the generation must
// both be discarded: the in-flight result is dropped on completion and the
// queued job is never decoded at all.
func TestOfflineASRWorker_StaleGenerationDropped(t *testing.T) {
	release := make(chan struct{})
	entered := make(chan struct{}, 4)
	var calls atomic.Int32
	decode := func(samples []float32) string {
		n := calls.Add(1)
		entered <- struct{}{}
		if n == 1 {
			<-release // hold the first decode open across the Reset
		}
		return fmt.Sprintf("call-%d-len-%d", n, len(samples))
	}

	w := newOfflineASRWorker(decode, 0)
	require.NotNil(t, w)
	defer w.Stop()

	gen0 := w.Submit([]float32{1})
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("first decode was never entered")
	}
	// Queued behind the blocked decode, same generation. Reset must drop it
	// without ever calling decode for it.
	assert.Equal(t, gen0, w.Submit([]float32{2, 2}))

	w.Reset()
	close(release) // first decode now finishes with a stale-generation result

	gen1 := w.Submit([]float32{3, 3, 3})
	require.Equal(t, gen0+1, gen1)

	snap := waitOfflineReady(t, w)
	assert.Equal(t, gen1, snap.Generation)
	// "call-2": the queued len-2 job was skipped, and the stale len-1 result
	// was never delivered in place of the fresh decode.
	assert.Equal(t, "call-2-len-3", snap.Text)
	assert.Equal(t, int32(2), calls.Load())
}

func TestOfflineASRWorker_StopLeavesNoGoroutine(t *testing.T) {
	block := make(chan struct{})
	entered := make(chan struct{}, 1)
	decode := func(samples []float32) string {
		select {
		case entered <- struct{}{}:
		default:
		}
		<-block
		return "late"
	}

	w := newOfflineASRWorker(decode, 0)
	require.NotNil(t, w)
	w.Submit([]float32{1})
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("decode was never entered")
	}

	stopped := make(chan struct{})
	go func() {
		w.Stop()
		close(stopped)
	}()

	// Stop joins the worker goroutine, so it cannot return while a decode is
	// still in flight.
	select {
	case <-stopped:
		t.Fatal("Stop returned while the decode was still in flight")
	case <-time.After(100 * time.Millisecond):
	}
	close(block)
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("Stop did not return after the in-flight decode finished")
	}

	// Idempotent, and Submit after Stop neither blocks nor panics. The
	// package-level goleak check in TestMain verifies no goroutine survives.
	w.Stop()
	w.Submit([]float32{2})
}

func TestOfflineASRWorker_DecodePanicDeliveredAsEmpty(t *testing.T) {
	w := newOfflineASRWorker(func(samples []float32) string {
		if len(samples) == 9 {
			panic("boom")
		}
		return "fine"
	}, 0)
	require.NotNil(t, w)
	defer w.Stop()

	// The old synchronous path recovered decode panics in handleAudioFrame
	// and dropped the frame; the worker must deliver an empty result (so the
	// pipeline does not wait forever) and keep serving the next job.
	w.Submit(make([]float32, 9))
	snap := waitOfflineReady(t, w)
	assert.True(t, snap.Ready)
	assert.Empty(t, snap.Text)

	w.Reset()
	w.Submit([]float32{1, 2})
	snap = waitOfflineReady(t, w)
	assert.Equal(t, "fine", snap.Text)
}

func TestOfflineASRWorker_NilIsSafe(t *testing.T) {
	assert.Nil(t, newOfflineASRWorker(nil, 0), "a nil decode func must yield no worker")

	var w *offlineASRWorker
	assert.Zero(t, w.Submit([]float32{1}))
	assert.Zero(t, w.Generation())
	assert.False(t, w.Snapshot().Ready)
	assert.Zero(t, w.Dropped())
	w.Reset()
	w.Stop() // must not panic
}
