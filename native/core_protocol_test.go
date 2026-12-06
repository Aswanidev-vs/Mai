//go:build windows

package main

import (
	"encoding/json"
	"testing"
)

func TestTTSFrameRoundTrip(t *testing.T) {
	in := ttsFrame{
		SampleRate: 44100,
		Done:       true,
		Muted:      true,
		Duration:   2.25,
		PCM:        []byte{1, 2, 3, 4},
	}
	out, ok := decodeTTSFrame(encodeTTSFrame(in))
	if !ok {
		t.Fatal("decode rejected a frame built by encodeTTSFrame")
	}
	if out.SampleRate != in.SampleRate || out.Done != in.Done || out.Muted != in.Muted || out.Duration != in.Duration {
		t.Fatalf("decoded %+v, want %+v", out, in)
	}
	if string(out.PCM) != string(in.PCM) {
		t.Fatalf("PCM = %v, want %v", out.PCM, in.PCM)
	}
}

func TestTTSFrameFlags(t *testing.T) {
	out, ok := decodeTTSFrame(encodeTTSFrame(ttsFrame{SampleRate: 24000, Done: true}))
	if !ok || !out.Done || out.Muted {
		t.Fatalf("done-only frame = %+v ok=%v", out, ok)
	}
	out, ok = decodeTTSFrame(encodeTTSFrame(ttsFrame{SampleRate: 24000, Muted: true}))
	if !ok || out.Done || !out.Muted {
		t.Fatalf("muted-only frame = %+v ok=%v", out, ok)
	}
}

func TestTTSFrameRejectsMalformed(t *testing.T) {
	valid := encodeTTSFrame(ttsFrame{SampleRate: 24000, PCM: []byte{1, 2}})
	cases := map[string][]byte{
		"empty":        nil,
		"short header": valid[:10],
		"wrong tag":    append([]byte{0x41}, valid[1:]...),
		"odd payload":  valid[:len(valid)-1],
	}
	for name, raw := range cases {
		if _, ok := decodeTTSFrame(raw); ok {
			t.Fatalf("%s: malformed frame accepted", name)
		}
	}
}

func TestWireParamsMatchCoreJSON(t *testing.T) {
	var phase phaseParams
	if err := json.Unmarshal([]byte(`{"phase":"speaking","turn_id":"t1"}`), &phase); err != nil || phase.Phase != "speaking" {
		t.Fatalf("phase params: %+v err=%v", phase, err)
	}
	var emotion emotionParams
	if err := json.Unmarshal([]byte(`{"emotion":"happy","intensity":0.7}`), &emotion); err != nil {
		t.Fatalf("emotion params: %v", err)
	}
	if emotion.Emotion != "happy" || emotion.Intensity != 0.7 {
		t.Fatalf("emotion params = %+v", emotion)
	}
	var chat chatParams
	if err := json.Unmarshal([]byte(`{"text":"Hi there.","done":false}`), &chat); err != nil || chat.Text != "Hi there." || chat.Done {
		t.Fatalf("chat params: %+v err=%v", chat, err)
	}
	var prosody prosodyParams
	if err := json.Unmarshal([]byte(`{"pause_ratio":0.4,"pitch_variance":0.8,"rms":0.1}`), &prosody); err != nil || prosody.PitchVariance != 0.8 {
		t.Fatalf("prosody params: %+v err=%v", prosody, err)
	}
	var action actionParams
	if err := json.Unmarshal([]byte(`{"action":"dance","duration":2.5}`), &action); err != nil || action.Action != "dance" || action.Duration != 2.5 {
		t.Fatalf("action params: %+v err=%v", action, err)
	}
}

func TestDescribeTTS(t *testing.T) {
	got := describeTTS(ttsFrame{SampleRate: 24000, PCM: make([]byte, 96), Duration: 1.5, Done: true, Muted: true})
	want := "24000 Hz, 48 samples, 1.50s done muted"
	if got != want {
		t.Fatalf("describeTTS = %q, want %q", got, want)
	}
}
