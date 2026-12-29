package tinyasr

import (
	"encoding/json"
	"fmt"
	"strings"
)

// SessionEvent is one event from a streaming session push/finish.
type SessionEvent struct {
	Type   string `json:"type"` // "commit", "partial", "eou", "replace"
	Words  []struct {
		Text  string  `json:"text"`
		Start float64 `json:"start"`
		End   float64 `json:"end"`
		Join  bool    `json:"join"`
	} `json:"words"`
	Open []struct {
		Text  string  `json:"text"`
		Start float64 `json:"start"`
		End   float64 `json:"end"`
		Join  bool    `json:"join"`
	} `json:"open"`
	Tail []struct {
		Text  string  `json:"text"`
		Start float64 `json:"start"`
		End   float64 `json:"end"`
		Join  bool    `json:"join"`
	} `json:"tail"`
	At float64 `json:"at"`
	P  float64 `json:"p"`
}

// Session wraps a live tinyasr_session.
type Session struct {
	rt   *Runtime
	ptr  uint32
	lang string
}

// NewSession creates a live session for the given language code.
func (m *Models) NewSession(lang string, beam uint32, lowCPU bool) (*Session, error) {
	if m == nil || m.rt == nil {
		return nil, fmt.Errorf("tinyasr: nil model")
	}
	if beam == 0 {
		beam = 4
	}
	langPtr := m.rt.allocString(lang)
	defer m.rt.dealloc(langPtr, len(lang)+1)
	errPtr, _ := m.rt.alloc(512)
	defer m.rt.dealloc(errPtr, 512)
	// Get clock function pointer.
	clockRes, err := m.rt.call("tinyasr_clock")
	if err != nil {
		return nil, fmt.Errorf("tinyasr: tinyasr_clock: %w", err)
	}
	clockPtr := clockRes[0]
	lowCPUInt := 0
	if lowCPU {
		lowCPUInt = 1
	}
	res, err := m.rt.call("tinyasr_session_new", uint64(m.ptr), uint64(langPtr), clockPtr, uint64(beam), uint64(lowCPUInt), uint64(errPtr), 512)
	if err != nil {
		return nil, err
	}
	sptr := uint32(res[0])
	if sptr == 0 {
		return nil, fmt.Errorf("tinyasr_session_new: %s", m.rt.readCString(errPtr))
	}
	return &Session{rt: m.rt, ptr: sptr, lang: lang}, nil
}

// Push feeds n samples (16 kHz mono float) and returns parsed events.
func (s *Session) Push(samples []float32) ([]SessionEvent, error) {
	if s == nil || s.rt == nil {
		return nil, fmt.Errorf("tinyasr: nil session")
	}
	if len(samples) == 0 {
		return nil, nil
	}
	audioPtr, _ := s.rt.alloc(len(samples) * 4)
	defer s.rt.dealloc(audioPtr, len(samples)*4)
	s.rt.writeFloat32s(audioPtr, samples)
	res, err := s.rt.call("tinyasr_session_push", uint64(s.ptr), uint64(audioPtr), uint64(len(samples)))
	if err != nil {
		return nil, err
	}
	ptr := uint32(res[0])
	if ptr == 0 {
		return nil, nil
	}
	jsonStr := s.rt.readCString(ptr)
	var events []SessionEvent
	if err := json.Unmarshal([]byte(jsonStr), &events); err != nil {
		return nil, fmt.Errorf("tinyasr: parse session_push: %w (raw: %s)", err, jsonStr)
	}
	return events, nil
}

// Finish signals end-of-audio and returns final events.
func (s *Session) Finish() ([]SessionEvent, error) {
	if s == nil || s.rt == nil {
		return nil, fmt.Errorf("tinyasr: nil session")
	}
	res, err := s.rt.call("tinyasr_session_finish", uint64(s.ptr))
	if err != nil {
		return nil, err
	}
	ptr := uint32(res[0])
	if ptr == 0 {
		return nil, nil
	}
	jsonStr := s.rt.readCString(ptr)
	var events []SessionEvent
	if err := json.Unmarshal([]byte(jsonStr), &events); err != nil {
		return nil, fmt.Errorf("tinyasr: parse session_finish: %w (raw: %s)", err, jsonStr)
	}
	return events, nil
}

// Lang returns the session's language code.
func (s *Session) Lang() string {
	if s == nil {
		return ""
	}
	ptr := s.rt.callPtr("tinyasr_session_lang", uint64(s.ptr))
	return s.rt.readCString(ptr)
}

// Free releases the session.
func (s *Session) Free() {
	if s == nil || s.rt == nil {
		return
	}
	s.rt.call("tinyasr_session_free", uint64(s.ptr))
	s.ptr = 0
}

// TextFromEvents extracts committed + open text from a list of events.
func TextFromEvents(events []SessionEvent) string {
	var parts []string
	for _, e := range events {
		switch e.Type {
		case "commit":
			for _, w := range e.Words {
				parts = append(parts, w.Text)
			}
		case "partial":
			// open words are the current hypothesis; tail are words
			// not yet final. Prefer open for live display.
			for _, w := range e.Open {
				parts = append(parts, w.Text)
			}
		case "replace":
			// tinypar: replaces all committed words with paragraphs.
			parts = parts[:0]
			for _, w := range e.Words {
				parts = append(parts, w.Text)
			}
		}
	}
	return joinWords(parts)
}

// HasEOU returns true if any event indicates end-of-turn with p above threshold.
func HasEOU(events []SessionEvent, threshold float64) (float64, bool) {
	for _, e := range events {
		if e.Type == "eou" {
			if e.P >= threshold {
				return e.P, true
			}
		}
	}
	return 0, false
}

func joinWords(words []string) string {
	return strings.TrimSpace(strings.Join(words, " "))
}
