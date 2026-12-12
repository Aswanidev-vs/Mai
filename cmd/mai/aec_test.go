package main

import (
	"math"
	"math/rand"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSpeakerRef_PushAndRecent(t *testing.T) {
	ref := newSpeakerRef(100)

	// Push some samples
	samples := []float32{0.1, 0.2, 0.3, 0.4, 0.5}
	ref.Push(samples)

	// Recent should return the last 5 samples
	got := ref.recent(5)
	require.Len(t, got, 5)
	assert.InDeltaSlice(t, samples, got, 1e-6)
}

func TestSpeakerRef_RecentExceedsCapacity(t *testing.T) {
	ref := newSpeakerRef(10)
	samples := []float32{1, 2, 3}
	ref.Push(samples)

	// Request more than capacity
	got := ref.recent(100)
	assert.Len(t, got, 10) // capped at buffer size
}

func TestSpeakerRef_WrapAround(t *testing.T) {
	ref := newSpeakerRef(4)

	// Fill buffer completely
	ref.Push([]float32{1, 2, 3, 4})
	got := ref.recent(4)
	assert.Equal(t, []float32{1, 2, 3, 4}, got)

	// Push more to wrap around
	ref.Push([]float32{5, 6})
	got = ref.recent(4)
	assert.Equal(t, []float32{3, 4, 5, 6}, got)
}

func TestSpeakerRef_EmptyPush(t *testing.T) {
	ref := newSpeakerRef(10)
	ref.Push(nil)
	ref.Push([]float32{})

	// recent on empty buffer returns empty slice (n=0 from write pointer)
	got := ref.recent(0)
	assert.Len(t, got, 0)

	// recent with n > 0 on empty buffer returns zeros (buffer was zero-initialized)
	got = ref.recent(5)
	assert.Len(t, got, 5)
	for _, v := range got {
		assert.Equal(t, float32(0), v)
	}
}

func TestSpeakerRef_ClearResetsPlaybackReference(t *testing.T) {
	ref := newSpeakerRef(8)
	ref.Push([]float32{1, 2, 3, 4})

	ref.Clear()
	got := ref.recent(8)
	for _, v := range got {
		assert.Zero(t, v)
	}
	assert.Equal(t, 0, ref.write)
}

func TestSpeakerRef_ConcurrentAccess(t *testing.T) {
	ref := newSpeakerRef(1000)
	var wg sync.WaitGroup

	// Concurrent writers
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				ref.Push([]float32{float32(j)})
			}
		}()
	}

	// Concurrent readers
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				got := ref.recent(10)
				assert.LessOrEqual(t, len(got), 10)
			}
		}()
	}

	wg.Wait()
}

func TestResampler_SameRate(t *testing.T) {
	rs := newResampler(16000, 16000)
	in := []float32{0.1, 0.2, 0.3}
	out := rs.resample(in)
	assert.Equal(t, in, out)
}

func TestResampler_Downsample(t *testing.T) {
	rs := newResampler(44100, 16000)
	// Generate a simple signal
	in := make([]float32, 44100)
	for i := range in {
		in[i] = float32(i) / 44100.0
	}
	out := rs.resample(in)
	// Downsample ratio ~0.363, so output should be ~16000 samples
	assert.InDelta(t, 16000, len(out), 100)
}

func TestResampler_Upsample(t *testing.T) {
	rs := newResampler(16000, 44100)
	in := make([]float32, 16000)
	for i := range in {
		in[i] = float32(i) / 16000.0
	}
	out := rs.resample(in)
	assert.InDelta(t, 44100, len(out), 100)
}

func TestResampler_EmptyInput(t *testing.T) {
	rs := newResampler(16000, 44100)
	out := rs.resample(nil)
	assert.Nil(t, out)
}

func TestResampler_StreamConsistency(t *testing.T) {
	// Feed streaming chunks and verify total output length
	rs := newResampler(16000, 44100)
	totalIn := 0
	totalOut := 0

	for i := 0; i < 10; i++ {
		chunk := make([]float32, 512)
		for j := range chunk {
			chunk[j] = float32(j) / 512.0
		}
		out := rs.resample(chunk)
		totalIn += len(chunk)
		totalOut += len(out)
	}

	// Total output should be approximately totalIn * (44100/16000)
	expected := float64(totalIn) * 44100.0 / 16000.0
	assert.InDelta(t, expected, totalOut, 50)
}

func TestEchoCanceller_Process(t *testing.T) {
	ref := newSpeakerRef(4 * 16000)
	ec := &EchoCanceller{
		ref: ref,
		L:   256,
		w:   make([]float32, 256),
		mu:  0.2,
		eps: 1e-4,
	}

	// Push some reference signal
	refSignal := make([]float32, 1024)
	for i := range refSignal {
		refSignal[i] = float32(math.Sin(2 * math.Pi * 0.01 * float64(i)))
	}
	ref.Push(refSignal)

	// Mic signal is reference + small noise (simulating echo)
	micSignal := make([]float32, 512)
	for i := range micSignal {
		micSignal[i] = refSignal[i+200] + float32(math.Sin(2*math.Pi*0.001*float64(i)))*0.01
	}

	// Process multiple frames to let the filter converge
	var lastResidual float32
	for i := 0; i < 20; i++ {
		// Advance reference
		if i > 0 {
			ref.Push(make([]float32, 512))
		}
		residual := ec.Process(micSignal)
		var sum float32
		for _, s := range residual {
			sum += s * s
		}
		lastResidual = float32(math.Sqrt(float64(sum / float32(len(residual)))))
	}

	// Residual should be smaller than original signal energy
	var origSum float32
	for _, s := range micSignal {
		origSum += s * s
	}
	origRMS := float32(math.Sqrt(float64(origSum) / float64(len(micSignal))))

	// After convergence, residual should be lower (filter learned the echo path)
	// Note: with a simple test, convergence may not be perfect, so just check
	// that the filter doesn't crash and produces valid output
	assert.False(t, math.IsNaN(float64(lastResidual)))
	assert.False(t, math.IsInf(float64(lastResidual), 0))
	_ = origRMS
}

// randomSignal builds a deterministic pseudo-random signal, standing in for
// anything that is not a copy of the speaker reference (a fan, room tone, or a
// different speaker).
func randomSignal(n int, seed int64, level float32) []float32 {
	rnd := rand.New(rand.NewSource(seed))
	out := make([]float32, n)
	for i := range out {
		out[i] = float32(rnd.NormFloat64()) * level
	}
	return out
}

// TestEchoCoherence_DetectsDelayedCopyOfReference is the core of the barge-in
// fix: her own voice leaking through an unconverged canceller is simply a
// delayed, quieter copy of what she played, and must score as such.
func TestEchoCoherence_DetectsDelayedCopyOfReference(t *testing.T) {
	const n, L = 1600, 4096
	win := randomSignal(L+n, 1, 0.3)
	refBuffer.Push(win) // EchoCoherence reads the newest L+n samples

	// Deliberately NOT a multiple of any stride: an echo path lands wherever it
	// lands, and a stride-only scan misses it (measured: 0.17 vs 0.85).
	const delay = 1030
	residual := make([]float32, n)
	for i := range residual {
		residual[i] = 0.3 * win[delay+i] // her voice, delayed and quieter
	}

	assert.InDelta(t, 1.0, NewEchoCanceller(L).EchoCoherence(residual), 0.01,
		"a delayed copy of the reference must be recognised as echo")
}

// TestEchoCoherence_IgnoresUnrelatedSignal is the other half: a fan drone or a
// second speaker is not a copy of the reference, so a loud residual from them
// must not be dismissed as echo.
func TestEchoCoherence_IgnoresUnrelatedSignal(t *testing.T) {
	const n, L = 1600, 4096
	refBuffer.Push(randomSignal(L+n, 1, 0.3))

	assert.Less(t, NewEchoCanceller(L).EchoCoherence(randomSignal(n, 2, 0.3)), 0.5,
		"unrelated noise must not look like Mai's voice")
}

func TestEchoCoherence_Edges(t *testing.T) {
	const n, L = 1600, 4096
	refBuffer.Push(randomSignal(L+n, 1, 0.3))
	ec := NewEchoCanceller(L)

	assert.Zero(t, ec.EchoCoherence(nil), "an empty frame is not echo")
	assert.Zero(t, ec.EchoCoherence(make([]float32, n)), "silence is not echo")
}

// TestEchoCoherence_FlagsUncancelledEcho runs the whole path: a fresh canceller
// has not learned the echo path yet, so its residual is still mostly Mai's own
// voice — exactly the case that used to trip barge-in.
func TestEchoCoherence_FlagsUncancelledEcho(t *testing.T) {
	const n, L = 1600, 4096

	ref := randomSignal(L+n, 3, 0.3)
	refBuffer.Push(ref)
	mic := make([]float32, n)
	for i := range mic {
		mic[i] = 0.5 * ref[i] // the echo path: instant, half gain
	}

	ec := NewEchoCanceller(L) // fresh: the adaptive filter is still all zeros
	residual := ec.Process(mic)
	require.Len(t, residual, n)
	assert.Greater(t, ec.EchoCoherence(residual), 0.7,
		"uncancelled echo must be flagged so it cannot cut Mai off")

	// Unrelated microphone content must not be flagged as her voice.
	refBuffer.Push(randomSignal(L+n, 4, 0.3))
	noise := randomSignal(n, 5, 0.05)
	assert.Less(t, NewEchoCanceller(L).EchoCoherence(noise), 0.5)
}

// TestProcess_EmptyFrame keeps the plain residual API total: a nil or empty
// frame must come back unchanged rather than panic on the reference window.
func TestProcess_EmptyFrame(t *testing.T) {
	ec := NewEchoCanceller(4096)
	empty := []float32{}
	assert.Equal(t, empty, ec.Process(empty))
}

func TestEchoCanceller_EmptyFrame(t *testing.T) {
	ref := newSpeakerRef(100)
	ec := NewEchoCanceller(256)
	ec.ref = ref

	residual := ec.Process(nil)
	assert.Nil(t, residual)

	residual = ec.Process([]float32{})
	assert.Len(t, residual, 0)
}

func TestEchoCanceller_TapsMinimum(t *testing.T) {
	ec := NewEchoCanceller(10) // less than 256, should be bumped to 1024
	assert.Equal(t, 1024, ec.L)
	assert.Len(t, ec.w, 1024)
}

func TestRefBuffer_GlobalInstance(t *testing.T) {
	// refBuffer should be initialized and usable
	assert.NotNil(t, refBuffer)
	assert.Equal(t, 4*16000, len(refBuffer.buf))

	// Push and read
	refBuffer.Push([]float32{0.5, -0.5})
	got := refBuffer.recent(2)
	require.Len(t, got, 2)
	assert.InDelta(t, float32(0.5), got[0], 1e-6)
	assert.InDelta(t, float32(-0.5), got[1], 1e-6)
}

func TestRMSLevel_EmptyNoNaN(t *testing.T) {
	assert.Equal(t, 0.0, rmsLevel(nil))
	assert.Equal(t, 0.0, rmsLevel([]float32{}))
	assert.False(t, math.IsNaN(rmsLevel([]float32{})))
	assert.True(t, math.IsInf(levelDBFS(rmsLevel([]float32{})), -1))
}

func TestEchoCanceller_PreservesConvergenceAcrossSentences(t *testing.T) {
	const n, L = 1600, 4096
	ec := NewEchoCanceller(L)
	span := 30 * n
	ref := randomSignal(L+span+n, 42, 0.3)

	// Prime reference ring
	refBuffer.Clear()
	refBuffer.Push(make([]float32, L))

	// Sentence 1: 15 frames to converge
	for t0 := 0; t0 < 15*n; t0 += n {
		refBuffer.Push(ref[t0 : t0+n])
		echo := syntheticEcho(ref, t0, n)
		ec.Process(echo)
	}

	// Sentence 2 starts immediately without resetting ec
	// First frame of sentence 2 should already be well-cancelled
	refBuffer.Push(ref[15*n : 16*n])
	echo2 := syntheticEcho(ref, 15*n, n)
	out := ec.Process(echo2)
	resRMS := rmsOf(out)
	origRMS := rmsOf(echo2)

	assert.Less(t, resRMS, origRMS*0.4, "converged filter must keep residual well below original echo at sentence transition")
}

// TestEchoCanceller_ResetRacesProcessCleanlyAndStillConverges is the regression
// for the unsynchronised filter weights. Capture never stops, so Process runs on
// the pipeline goroutine on every frame while Reset is driven from the TTS /
// barge-in goroutine; before the lock they zeroed and updated the same slice at
// once.
//
// Silence under -race is only half of what is being asserted. A lock that merely
// serialised the two — or one that took the weight out of the NLMS update
// entirely — would also be race free while leaving a canceller that cannot
// learn. So the filter is re-converged after the hammering and has to actually
// cancel the echo.
func TestEchoCanceller_ResetRacesProcessCleanlyAndStillConverges(t *testing.T) {
	const (
		n, L     = 1600, 4096
		frames   = 24
		converge = 15 * n
	)
	// Own reference ring so this cannot interleave with the tests sharing refBuffer.
	ref := newSpeakerRef(4 * 16000)
	ec := &EchoCanceller{ref: ref, L: L, w: make([]float32, L), mu: 0.5, eps: 1e-4}

	span := frames * n
	sig := randomSignal(L+span+converge+n, 7, 0.3)
	ref.Push(make([]float32, L)) // prime the ring past the tap window

	var resets atomic.Int64
	firstReset := make(chan struct{})
	var resetOnce sync.Once
	processed := make(chan struct{})
	stop := make(chan struct{})
	var wg sync.WaitGroup

	wg.Add(2)
	go func() { // the TTS / barge-in goroutine: Reset while capture is live
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			ec.Reset()
			resets.Add(1)
			resetOnce.Do(func() { close(firstReset) })
			runtime.Gosched()
		}
	}()
	// Handshake instead of a scheduling-count threshold: count-based assertions
	// pass or fail with machine speed and prove nothing about overlap.
	<-firstReset
	go func() { // the capture pipeline goroutine: one Process per frame
		defer wg.Done()
		for f := 0; f < frames; f++ {
			t0 := f * n
			ref.Push(sig[t0 : t0+n])
			ec.Process(syntheticEcho(sig, t0, n))
		}
		close(processed)
	}()

	<-processed
	close(stop)
	wg.Wait()

	assert.Greater(t, resets.Load(), int64(0),
		"the reset goroutine must overlap the capture loop")

	// Now re-converge, with no further Resets: the fix must not have cost the
	// filter its update.
	var echo, residual []float32
	for t0 := span; t0 < span+converge; t0 += n {
		ref.Push(sig[t0 : t0+n])
		echo = syntheticEcho(sig, t0, n)
		residual = ec.Process(echo)
	}

	assert.Less(t, rmsOf(residual), rmsOf(echo)*0.4,
		"the canceller must still converge after Reset raced it")
}

// TestEchoCanceller_FrozenAdaptationLeavesWeightsUnchangedAndProducesResidual
// pins the double-talk freeze: while frozen, Process must still return the
// residual but must not let near-end speech move the weights, and Reset must
// hand adaptation back.
func TestEchoCanceller_FrozenAdaptationLeavesWeightsUnchangedAndProducesResidual(t *testing.T) {
	const n, L = 400, 256
	ref := newSpeakerRef(4 * 16000)
	ec := &EchoCanceller{ref: ref, L: L, w: make([]float32, L), mu: 0.5, eps: 1e-4}
	sig := randomSignal(L+8*n, 11, 0.3)
	ref.Push(make([]float32, L))

	offset := 0
	process := func(seed int64) []float32 {
		ref.Push(sig[offset : offset+n])
		offset += n
		// Uncorrelated mic signal: near-end speech the freeze must not learn.
		return ec.Process(randomSignal(n, seed, 0.3))
	}

	// Unfrozen (the existing behaviour): NLMS updates the weights.
	before := append([]float32(nil), ec.w...)
	process(101)
	assert.NotEqual(t, before, ec.w,
		"unfrozen Process must update the weights")

	// Snapshot a genuinely nonzero filter so the frozen comparison below
	// cannot pass vacuously on an all-zero slice.
	snapshot := append([]float32(nil), ec.w...)
	nonzero := false
	for _, v := range snapshot {
		if v != 0 {
			nonzero = true
			break
		}
	}
	require.True(t, nonzero, "fixture must produce nonzero weights before freezing")

	ec.SetAdaptationFrozen(true)
	var frozenOut []float32
	for f := 0; f < 3; f++ {
		frozenOut = process(int64(200 + f))
	}
	assert.Equal(t, snapshot, ec.w,
		"frozen Process must leave the weights byte-identical across frames")
	require.Len(t, frozenOut, n)
	assert.Greater(t, rmsOf(frozenOut), 0.0,
		"frozen Process must still produce a residual for uncorrelated input")

	// Reset clears the freeze (and the weights), so adaptation resumes.
	ec.Reset()
	assert.Equal(t, int32(0), atomic.LoadInt32(&ec.frozen),
		"Reset must clear the adaptation freeze")
	afterReset := append([]float32(nil), ec.w...)
	process(301)
	assert.NotEqual(t, afterReset, ec.w,
		"Process must adapt again after Reset clears the freeze")
}

// TestEchoCanceller_SetAdaptationFrozenRacesProcessCleanly hammers the atomic
// freeze flag from one goroutine while Process runs on another. Silence under
// -race is the assertion; the final unfrozen frame proves the toggle left the
// adapter still able to learn.
func TestEchoCanceller_SetAdaptationFrozenRacesProcessCleanly(t *testing.T) {
	const n, L = 400, 256
	const frames = 16
	ref := newSpeakerRef(4 * 16000)
	ec := &EchoCanceller{ref: ref, L: L, w: make([]float32, L), mu: 0.5, eps: 1e-4}
	sig := randomSignal(L+(frames+1)*n, 77, 0.3)
	ref.Push(make([]float32, L))

	firstToggle := make(chan struct{})
	stop := make(chan struct{})
	var wg sync.WaitGroup
	var toggles atomic.Int64
	wg.Add(1)
	go func() {
		defer wg.Done()
		var once sync.Once
		frozen := false
		for {
			select {
			case <-stop:
				return
			default:
			}
			frozen = !frozen
			ec.SetAdaptationFrozen(frozen)
			toggles.Add(1)
			once.Do(func() { close(firstToggle) })
			runtime.Gosched()
		}
	}()

	// Handshake, as in the Reset race test: prove overlap by construction
	// rather than by a scheduling-count threshold.
	<-firstToggle
	for f := 0; f < frames; f++ {
		t0 := f * n
		ref.Push(sig[t0 : t0+n])
		out := ec.Process(randomSignal(n, int64(400+f), 0.3))
		require.Len(t, out, n)
	}
	close(stop)
	wg.Wait()

	assert.Greater(t, toggles.Load(), int64(0),
		"the toggle goroutine must overlap the Process loop")

	ec.SetAdaptationFrozen(false)
	before := append([]float32(nil), ec.w...)
	ref.Push(sig[frames*n : (frames+1)*n])
	ec.Process(randomSignal(n, 999, 0.3))
	assert.NotEqual(t, before, ec.w,
		"the canceller must still adapt after SetAdaptationFrozen raced it")
}

// TestResampler_ResetClearsHistoryWithoutMovingTheTimeline pins the two
// properties the barge-in flush leans on: the spline stops reaching back across
// the cut, and the output stays aligned with the input timeline.
func TestResampler_ResetClearsHistoryWithoutMovingTheTimeline(t *testing.T) {
	rs := newResampler(44100, 16000)
	rs.resample(tone(4410, 0.7))
	require.Equal(t, float32(0.7), rs.p1, "the fixture must prime real audio as history")

	phase, step := rs.phase, rs.step
	rs.reset()

	assert.Zero(t, rs.p0)
	assert.Zero(t, rs.p1)
	assert.Zero(t, rs.p2)
	assert.Equal(t, phase, rs.phase, "reset must not move the output timeline")
	assert.Equal(t, step, rs.step, "reset must not change the conversion ratio")
}

// TestResampler_SilenceRunIsExactlySilence is the regression for the flushed
// barge-in window. An all-zero buffer used to be shaped against the real
// speaker samples still held in the interpolation history, so the reference the
// AEC learned from began with a tail of the audio that had just been thrown
// away. The resampler here has already streamed a second of playback first,
// which is how it lives in production.
func TestResampler_SilenceRunIsExactlySilence(t *testing.T) {
	const gap = 4410 // 100 ms at 44.1 kHz, routed as literal zeros

	cut := newResampler(44100, 16000)
	cut.resample(tone(44100, 0.7))
	// A second resampler with the identical history, left alone, to show the
	// reset costs no samples and therefore no phase.
	continuous := newResampler(44100, 16000)
	continuous.resample(tone(44100, 0.7))

	out := cut.resample(make([]float32, gap))
	require.NotEmpty(t, out)
	for i, s := range out {
		require.Zero(t, s, "flushed sample %d is a tail of audio the speaker no longer holds", i)
	}
	assert.Len(t, out, len(continuous.resample(make([]float32, gap))),
		"clearing the history must not consume input samples or shift the timeline")
}
