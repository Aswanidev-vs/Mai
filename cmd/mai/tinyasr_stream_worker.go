package main

import (
	"log"
	"math"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/user/mai/internal/tinyasr"
)

type tinyasrFrame struct {
	generation uint64
	samples    []float32
}

type tinyasrSnapshot struct {
	Generation uint64
	Text       string
	Endpoint   bool
}

type tinyasrStreamingASR struct {
	engine *tinyasr.Engine
	lid    *tinyasr.LID

	in       chan tinyasrFrame
	finishCh chan struct{}
	stop     chan struct{}
	resetCh  chan struct{}
	wg       sync.WaitGroup

	generation      atomic.Uint64
	endpointEnabled atomic.Bool
	snapshot        atomic.Value
	dropped         atomic.Uint64

	minLIDFrames int
}

func newTinyASRStreamingASR(engine *tinyasr.Engine, queueDepth int) *tinyasrStreamingASR {
	if engine == nil {
		return nil
	}
	if queueDepth <= 0 {
		queueDepth = defaultASRQueueDepth
	}
	a := &tinyasrStreamingASR{
		engine:       engine,
		lid:          engine.LID,
		in:           make(chan tinyasrFrame, queueDepth),
		finishCh:     make(chan struct{}, 1),
		stop:         make(chan struct{}),
		resetCh:      make(chan struct{}, 1),
		minLIDFrames: 20,
	}
	a.snapshot.Store(tinyasrSnapshot{})
	a.wg.Add(1)
	go a.run()
	return a
}

func (a *tinyasrStreamingASR) Submit(samples []float32) {
	if a == nil || len(samples) == 0 {
		return
	}
	f := tinyasrFrame{generation: a.generation.Load(), samples: append([]float32(nil), samples...)}
	for attempt := 0; attempt < 2; attempt++ {
		select {
		case a.in <- f:
			return
		default:
		}
		select {
		case <-a.in:
			a.dropped.Add(1)
		default:
		}
	}
	a.dropped.Add(1)
}

func (a *tinyasrStreamingASR) Reset() {
	if a == nil {
		return
	}
	a.generation.Add(1)
	select {
	case a.resetCh <- struct{}{}:
	default:
	}
	for {
		select {
		case <-a.in:
		default:
			a.snapshot.Store(tinyasrSnapshot{Generation: a.generation.Load()})
			return
		}
	}
}

func (a *tinyasrStreamingASR) Finish() {
	if a == nil {
		return
	}
	select {
	case a.finishCh <- struct{}{}:
	default:
	}
}

func (a *tinyasrStreamingASR) SetEndpointEnabled(v bool) {
	if a != nil {
		a.endpointEnabled.Store(v)
	}
}

func (a *tinyasrStreamingASR) Generation() uint64 {
	if a == nil {
		return 0
	}
	return a.generation.Load()
}

func (a *tinyasrStreamingASR) Snapshot() tinyasrSnapshot {
	if a == nil {
		return tinyasrSnapshot{}
	}
	v := a.snapshot.Load()
	if v == nil {
		return tinyasrSnapshot{}
	}
	return v.(tinyasrSnapshot)
}

func (a *tinyasrStreamingASR) Dropped() uint64 {
	if a == nil {
		return 0
	}
	return a.dropped.Load()
}

func (a *tinyasrStreamingASR) Stop() {
	if a == nil {
		return
	}
	close(a.stop)
	a.wg.Wait()
}

func (a *tinyasrStreamingASR) run() {
	defer a.wg.Done()

	var buf [][]float32
	var bufLen int
	var session *tinyasr.Session
	var committed []string
	var openText string

	frameRMS := func(samples []float32) float64 {
		if len(samples) == 0 {
			return 0
		}
		var sum float64
		for _, s := range samples {
			sum += float64(s) * float64(s)
		}
		return math.Sqrt(sum / float64(len(samples)))
	}

	// pushFrames defined before createSession because createSession calls it.
	pushFrames := func(sess *tinyasr.Session, samples []float32, committed *[]string, openText *string, a *tinyasrStreamingASR) {
		if len(samples) == 0 {
			return
		}
		evs, err := sess.Push(samples)
		if err != nil {
			log.Printf("[TinyASR] push error: %v", err)
			return
		}
		for _, e := range evs {
			switch e.Type {
			case "commit":
				for _, w := range e.Words {
					*committed = append(*committed, w.Text)
				}
			case "partial":
				*openText = ""
				for _, w := range e.Open {
					*openText += " " + w.Text
				}
				*openText = strings.TrimSpace(*openText)
			case "replace":
				*committed = (*committed)[:0]
				for _, w := range e.Words {
					*committed = append(*committed, w.Text)
				}
			}
		}
		text := strings.TrimSpace(strings.Join(*committed, " "))
		if *openText != "" {
			if text != "" {
				text += " " + *openText
			} else {
				text = *openText
			}
		}
		if text != "" {
			a.snapshot.Store(tinyasrSnapshot{Generation: a.generation.Load(), Text: text, Endpoint: false})
		}
		if p, ok := tinyasr.HasEOU(evs, 0.5); ok {
			log.Printf("[TinyASR] EOU p=%.3f", p)
			fullText := strings.TrimSpace(strings.Join(*committed, " "))
			if *openText != "" {
				if fullText != "" {
					fullText += " " + *openText
				} else {
					fullText = *openText
				}
			}
			a.snapshot.Store(tinyasrSnapshot{Generation: a.generation.Load(), Text: fullText, Endpoint: true})
		}
	}

	createSession := func() bool {
		if session != nil {
			return true
		}
		if bufLen < a.minLIDFrames*160 {
			return false
		}
		var all []float32
		for _, b := range buf {
			all = append(all, b...)
		}
		detected, p, ok := a.lid.DetectLanguage(all, "en,ml")
		if !ok || p < 0.5 {
			detected = "en"
		}
		lang := "en"
		if detected == "ml" || detected == "ta" || detected == "te" || detected == "kn" {
			lang = detected
		}
		var model *tinyasr.Models
		if lang == "en" || lang == "ru" || lang == "uk" {
			model = a.engine.English
		} else {
			model = a.engine.Malayalam
		}
		if model == nil {
			if a.engine.English != nil {
				model = a.engine.English
				lang = "en"
			} else if a.engine.Malayalam != nil {
				model = a.engine.Malayalam
				if !model.HasLang(lang) && len(model.Langs()) > 0 {
					lang = model.Langs()[0]
				}
			}
		}
		if model == nil {
			log.Printf("[TinyASR] no model available")
			buf = buf[:0]
			bufLen = 0
			return false
		}
		if !model.HasLang(lang) && len(model.Langs()) > 0 {
			lang = model.Langs()[0]
		}
		sess, err := model.NewSession(lang, 0, a.engine.Cfg.LowCPU)
		if err != nil {
			log.Printf("[TinyASR] session create error: %v", err)
			buf = buf[:0]
			bufLen = 0
			return false
		}
		session = sess
		log.Printf("[TinyASR] session created: lang=%s", lang)
		// Replay buffered audio.
		var all2 []float32
		for _, b := range buf {
			all2 = append(all2, b...)
		}
		buf = buf[:0]
		bufLen = 0
		pushFrames(session, all2, &committed, &openText, a)
		return true
	}

	finishSession := func() {
		if session == nil {
			createSession()
		}
		if session != nil {
			evs, _ := session.Finish()
			text := tinyasr.TextFromEvents(evs)
			if text == "" {
				text = strings.TrimSpace(strings.Join(committed, " "))
				if openText != "" {
					if text != "" {
						text += " " + openText
					} else {
						text = openText
					}
				}
			}
			if text != "" {
				a.snapshot.Store(tinyasrSnapshot{Generation: a.generation.Load(), Text: text, Endpoint: true})
			}
			session.Free()
			session = nil
		}
		buf = buf[:0]
		bufLen = 0
	}

	for {
		select {
		case <-a.stop:
			finishSession()
			return
		case <-a.resetCh:
			if session != nil {
				session.Free()
				session = nil
			}
			buf = buf[:0]
			bufLen = 0
			committed = committed[:0]
			openText = ""
			a.snapshot.Store(tinyasrSnapshot{Generation: a.generation.Load()})
			continue
		case <-a.finishCh:
			finishSession()
			continue
		case f, ok := <-a.in:
			if !ok {
				return
			}
			if f.generation != a.generation.Load() {
				continue
			}
			buf = append(buf, f.samples)
			bufLen += len(f.samples)

			if session == nil {
				rms := frameRMS(f.samples)
				// Run LID when we have enough speech and this frame is
				// silence (speech ended) or we've buffered 4x the threshold.
				if bufLen >= a.minLIDFrames*160 && (rms < 0.004 || bufLen >= a.minLIDFrames*160*4) {
					if createSession() {
						// createSession already replayed buf; push this frame too.
						pushFrames(session, f.samples, &committed, &openText, a)
					}
				}
				continue
			}
			pushFrames(session, f.samples, &committed, &openText, a)
		}
	}
}