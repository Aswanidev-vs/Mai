package main

import (
	"log"
	"sync"
	"sync/atomic"
)

// offlineASRResult is the latest completed offline decode. Ready distinguishes
// "a decode finished (possibly with empty text)" from "no decode has finished
// for this generation yet", which the pipeline needs because an empty
// transcript still finalizes/clears state exactly as the old synchronous
// decodeOffline call did. Generation is the job generation the result belongs
// to; a result from an older generation is stale and dropped.
type offlineASRResult struct {
	Generation uint64
	Text       string
	Ready      bool
}

// defaultOfflineASRQueueDepth bounds queued offline jobs. The pipeline submits
// at most one utterance at a time and waits for its result before submitting
// another, so this only absorbs a submit racing a Reset; a deeper queue would
// just spend seconds decoding audio nobody is listening for any more.
const defaultOfflineASRQueueDepth = 2

// offlineASRJob is one buffered utterance on its way to the decoder worker.
// The samples are copied by Submit: the pipeline's sessionSamples slice is
// cleared/reused for the next utterance as soon as the job is handed off,
// while the worker may still be decoding behind it.
type offlineASRJob struct {
	generation uint64
	samples    []float32
}

// offlineASRWorker owns offline decoding on exactly one goroutine.
//
// The old path called decodeOffline synchronously on the audio pipeline
// goroutine at the VAD segment end and at the oversized-buffer force-finalize,
// while holding sherpaMu. An offline decode takes seconds, so frame intake
// stalled for the whole decode. Here the pipeline only copies the buffered
// utterance into a bounded queue and polls the latest result per frame,
// mirroring streamingASR: bounded queue with drop-oldest, generation bump on
// Reset, atomic snapshot, and a Stop that joins the goroutine.
//
// The decode func runs only on this worker, so the sherpa offline recognizer
// (and the per-decode streams decodeOffline creates on it) is touched from
// exactly one goroutine at a time. It deliberately does NOT take sherpaMu:
// holding it across a multi-second decode would block handleAudioFrame's
// per-frame sherpaMu lock and reintroduce the stall this worker removes. The
// streamingASR and denoiseGate workers likewise run their own sherpa handles
// without sherpaMu. Kitten (pure Go) branches inside decodeOffline and is
// unaffected either way.
type offlineASRWorker struct {
	decode func([]float32) string

	in     chan offlineASRJob
	stop   chan struct{}
	closed atomic.Bool
	wg     sync.WaitGroup

	generation atomic.Uint64
	snapshot   atomic.Value // offlineASRResult
	dropped    atomic.Uint64
}

func newOfflineASRWorker(decode func([]float32) string, queueDepth int) *offlineASRWorker {
	if decode == nil {
		return nil
	}
	if queueDepth <= 0 {
		queueDepth = defaultOfflineASRQueueDepth
	}
	w := &offlineASRWorker{
		decode: decode,
		in:     make(chan offlineASRJob, queueDepth),
		stop:   make(chan struct{}),
	}
	w.snapshot.Store(offlineASRResult{})
	w.wg.Add(1)
	go w.run()
	return w
}

// Submit hands one buffered utterance to the decoder and returns the
// generation it was stamped with. It never blocks the audio path. If the
// worker is behind, the oldest queued job is discarded: decoding a stale
// utterance is wasted seconds. A nil worker (no offline engine configured)
// drops the job and returns 0.
func (w *offlineASRWorker) Submit(samples []float32) uint64 {
	if w == nil {
		return 0
	}
	if w.closed.Load() {
		return w.generation.Load()
	}
	job := offlineASRJob{
		generation: w.generation.Load(),
		samples:    append([]float32(nil), samples...),
	}
	for attempt := 0; attempt < 2; attempt++ {
		select {
		case w.in <- job:
			return job.generation
		default:
		}
		select {
		case <-w.in:
			w.dropped.Add(1)
		default:
		}
	}
	// The queue changed under us twice; count the job rather than spin on
	// the audio path.
	w.dropped.Add(1)
	return job.generation
}

// Reset starts a new generation. Jobs still queued for the previous turn are
// dropped without decoding, the snapshot is cleared, and a decode already in
// flight has its result discarded when it finishes. Submit after Reset stamps
// jobs with the new generation.
func (w *offlineASRWorker) Reset() {
	if w == nil {
		return
	}
	gen := w.generation.Add(1)
	// Drop jobs queued for the previous utterance. The worker still uses the
	// generation check for a job it has already taken; this just keeps the
	// next turn from waiting behind a stale backlog.
	for {
		select {
		case <-w.in:
		default:
			w.snapshot.Store(offlineASRResult{Generation: gen})
			return
		}
	}
}

func (w *offlineASRWorker) Snapshot() offlineASRResult {
	if w == nil {
		return offlineASRResult{}
	}
	s, _ := w.snapshot.Load().(offlineASRResult)
	return s
}

func (w *offlineASRWorker) Generation() uint64 {
	if w == nil {
		return 0
	}
	return w.generation.Load()
}

func (w *offlineASRWorker) Dropped() uint64 {
	if w == nil {
		return 0
	}
	return w.dropped.Load()
}

// Stop closes the worker and joins its goroutine. It waits for a decode
// already in flight to return, but does not start queued jobs afterwards.
// Safe to call more than once and on a nil worker.
func (w *offlineASRWorker) Stop() {
	if w == nil {
		return
	}
	if w.closed.CompareAndSwap(false, true) {
		close(w.stop)
	}
	w.wg.Wait()
}

func (w *offlineASRWorker) run() {
	defer w.wg.Done()
	for {
		// Prefer stopping over taking another job when both are ready, so
		// Stop does not wait behind a queue of stale decodes.
		select {
		case <-w.stop:
			return
		default:
		}
		select {
		case <-w.stop:
			return
		case job := <-w.in:
			if job.generation != w.generation.Load() {
				continue // queued before a Reset: never decoded
			}
			text := w.decodeSafely(job.samples)
			if job.generation != w.generation.Load() {
				continue // Reset landed mid-decode: result is stale
			}
			select {
			case <-w.stop:
				return
			default:
			}
			w.snapshot.Store(offlineASRResult{
				Generation: job.generation,
				Text:       text,
				Ready:      true,
			})
		}
	}
}

// decodeSafely preserves the old synchronous path's liveness guarantee: a
// panic inside decodeOffline used to be recovered by handleAudioFrame and
// dropped the frame. On this goroutine an unrecovered panic would kill the
// process, and a result must still be delivered or the pipeline would wait
// for a generation that never completes — so a panic becomes an empty
// transcript and the worker keeps serving the next job.
func (w *offlineASRWorker) decodeSafely(samples []float32) (text string) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("[ASR] Offline decode panic recovered: %v", r)
			text = ""
		}
	}()
	return w.decode(samples)
}
