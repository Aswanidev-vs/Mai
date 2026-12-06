//go:build windows

// Wire protocol shared with the Go core's companion hub: JSON-RPC style
// notifications plus the binary TTS frame format. This is a deliberately small
// local copy so the renderer module does not depend on the AI/ONNX stack.
package main

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
)

const (
	frameTagTTS   = 0x54
	ttsHeaderSize = 14
	ttsFlagDone   = 0x01
	ttsFlagMuted  = 0x02
)

// coreMessage is one server -> client notification.
type coreMessage struct {
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
}

// emotionParams mirrors server.EmotionDetectedParams.
type emotionParams struct {
	Emotion   string  `json:"emotion"`
	Intensity float64 `json:"intensity"`
}

// phaseParams mirrors server.PhaseParams.
type phaseParams struct {
	Phase  string `json:"phase"`
	TurnID string `json:"turn_id,omitempty"`
}

// statusParams mirrors server.StatusChangedParams.
type statusParams struct {
	Status string `json:"status"`
}

// chatParams is one streamed chat.response sentence.
type chatParams struct {
	Text string `json:"text"`
	Done bool   `json:"done"`
}

// actionParams mirrors server.ActionParams.
type actionParams struct {
	Action   string  `json:"action"`
	Duration float64 `json:"duration,omitempty"`
}

// presenceParams mirrors server.PresenceParams.
type presenceParams struct {
	Phase     string  `json:"phase"`
	Emotion   string  `json:"emotion,omitempty"`
	Intensity float64 `json:"intensity,omitempty"`
}

// prosodyParams mirrors server.ProsodyParams: measured speech features for the
// sentence about to play, broadcast just before its chat.response.
type prosodyParams struct {
	PauseRatio    float64 `json:"pause_ratio"`
	PitchVariance float64 `json:"pitch_variance"`
	RMS           float64 `json:"rms"`
}

// interactionParams is what the renderer sends back when the user touches the
// character. The core publishes it as a companion.interaction bus event.
type interactionParams struct {
	Kind string `json:"kind"`
	Part string `json:"part"`
}

// ttsFrame is one decoded binary TTS chunk.
type ttsFrame struct {
	SampleRate int
	Done       bool
	Muted      bool
	Duration   float64 // complete sentence duration, seconds
	PCM        []byte  // int16 little-endian mono
}

// decodeTTSFrame validates and decodes a binary TTS frame.
func decodeTTSFrame(raw []byte) (ttsFrame, bool) {
	if len(raw) < ttsHeaderSize || raw[0] != frameTagTTS {
		return ttsFrame{}, false
	}
	payload := raw[ttsHeaderSize:]
	if len(payload)%2 != 0 {
		return ttsFrame{}, false
	}
	flags := raw[5]
	return ttsFrame{
		SampleRate: int(binary.LittleEndian.Uint32(raw[1:5])),
		Done:       flags&ttsFlagDone != 0,
		Muted:      flags&ttsFlagMuted != 0,
		Duration:   math.Float64frombits(binary.LittleEndian.Uint64(raw[6:14])),
		PCM:        payload,
	}, true
}

// encodeTTSFrame builds a frame in the same format (used by tests and tools).
func encodeTTSFrame(f ttsFrame) []byte {
	frame := make([]byte, ttsHeaderSize+len(f.PCM))
	frame[0] = frameTagTTS
	binary.LittleEndian.PutUint32(frame[1:5], uint32(f.SampleRate))
	if f.Done {
		frame[5] |= ttsFlagDone
	}
	if f.Muted {
		frame[5] |= ttsFlagMuted
	}
	binary.LittleEndian.PutUint64(frame[6:14], math.Float64bits(f.Duration))
	copy(frame[ttsHeaderSize:], f.PCM)
	return frame
}

// describeTTS is the log line for one chunk.
func describeTTS(f ttsFrame) string {
	return fmt.Sprintf("%d Hz, %d samples, %.2fs%s%s",
		f.SampleRate, len(f.PCM)/2, f.Duration,
		boolSuffix(f.Done, " done"), boolSuffix(f.Muted, " muted"))
}

func boolSuffix(b bool, s string) string {
	if b {
		return s
	}
	return ""
}
