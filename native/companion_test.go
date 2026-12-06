//go:build windows

package main

import (
	"encoding/json"
	"testing"
)

func ev(kind, params string) bridgeEvent {
	return bridgeEvent{kind: kind, params: json.RawMessage(params)}
}

func TestEmotionTargets(t *testing.T) {
	w, blend := emotionTargets("happy", 0.5)
	if w["happy"] != 0.35 || blend != 0.4 {
		t.Fatalf("happy = %v/%v", w, blend)
	}
	w, _ = emotionTargets("unknown-emotion", 1)
	if w["neutral"] != 1 {
		t.Fatalf("unknown emotion should fall back to neutral, got %v", w)
	}
	w, _ = emotionTargets("excited", 2) // clamped
	if w["surprised"] != 0.6 || w["happy"] != 0.3 {
		t.Fatalf("excited = %v", w)
	}
}

func TestEmotionBlendCrossfadesAndRelaxes(t *testing.T) {
	e := newEmotionBlend()
	e.set("happy", 1)
	for i := 0; i < 120; i++ {
		e.update(1.0/60.0, false)
	}
	if e.current["happy"] < 0.65 {
		t.Fatalf("happy only reached %v", e.current["happy"])
	}
	// Speaking suspends the 4 s idle reset.
	e.set("happy", 1)
	for i := 0; i < 600; i++ {
		e.update(1.0/60.0, true)
	}
	if e.current["happy"] < 0.65 {
		t.Fatalf("happy decayed while speaking: %v", e.current["happy"])
	}
	// Not speaking: the emotion relaxes back to neutral.
	for i := 0; i < 600; i++ {
		e.update(1.0/60.0, false)
	}
	if e.current["happy"] > 0.02 {
		t.Fatalf("happy did not relax: %v", e.current["happy"])
	}
}

func TestStatusPose(t *testing.T) {
	if got := statusPose("thinking"); got.Yaw <= 0 {
		t.Fatalf("thinking pose = %+v", got)
	}
	if got := statusPose("nonsense"); got != (euler{}) {
		t.Fatalf("unknown phase pose = %+v", got)
	}
}

func TestCompanionPhaseAndChatDriveMouth(t *testing.T) {
	c := newCompanionState(nil)
	c.handleEvent(ev(evPhase, `{"phase":"speaking"}`))
	if !c.speaking {
		t.Fatal("phase speaking did not set the speaking flag")
	}
	c.handleEvent(ev(evChat, `{"text":"Hello there","done":false}`))
	if !c.lip.active {
		t.Fatal("chat.response did not start lip sync")
	}
	for i := 0; i < 5; i++ {
		c.update(1.0 / 60.0)
	}
	if c.viseme == "" || c.mouthOpen <= 0 {
		t.Fatalf("mouth = %q/%v, want an open shape", c.viseme, c.mouthOpen)
	}
	c.handleEvent(ev(evPhase, `{"phase":"idle"}`))
	if c.speaking || c.lip.active {
		t.Fatal("idle phase did not stop lip sync")
	}
}

func TestCompanionTTSEnvelopeIsBoundToSentence(t *testing.T) {
	c := newCompanionState(nil)
	rate, duration := 1000, 0.2
	c.addTTSChunk(ttsFrame{SampleRate: rate, Duration: duration, PCM: sinePCM(100, 0.6)})
	c.addTTSChunk(ttsFrame{SampleRate: rate, Duration: duration, PCM: sinePCM(100, 0.6)})
	if len(c.envelopes) != 1 {
		t.Fatalf("pending envelopes = %d, want 1", len(c.envelopes))
	}
	c.handleEvent(ev(evChat, `{"text":"Ah"}`))
	if len(c.envelopes) != 0 {
		t.Fatal("chat.response did not consume the envelope")
	}
	if len(c.lip.windows) != 5 {
		t.Fatalf("lip windows = %d, want 5", len(c.lip.windows))
	}
}

func TestCompanionPresenceRestoresState(t *testing.T) {
	c := newCompanionState(nil)
	c.handleEvent(ev(evPresence, `{"phase":"thinking","emotion":"sad","intensity":0.6}`))
	if c.phase != "thinking" || c.poseTarget.Yaw <= 0 {
		t.Fatalf("phase = %q pose = %+v", c.phase, c.poseTarget)
	}
	if c.emo.target["sad"] < 0.35 {
		t.Fatalf("sad target = %v", c.emo.target["sad"])
	}
}

func TestCompanionInteractionReaction(t *testing.T) {
	c := newCompanionState(nil)
	ch := make(chan interactionEvent, 1)
	ch <- interactionEvent{Kind: "head_patted", Part: "head"}
	c.drainInteractions(ch)
	if c.reaction != "nod" || c.reactionTime <= 0 {
		t.Fatalf("reaction = %q/%v", c.reaction, c.reactionTime)
	}
	if c.emo.target["happy"] <= 0 {
		t.Fatalf("head pat did not raise happy: %v", c.emo.target["happy"])
	}
}

func TestCompanionAppliesHeadPose(t *testing.T) {
	c := newCompanionState(nil)
	c.poseNow = euler{Yaw: 0.2, Pitch: -0.1}
	d := &characterData{
		Local:    []nodeTRS{{Rotation: [4]float32{0, 0, 0, 1}}},
		Humanoid: map[string]int{"head": 0},
	}
	c.apply(d)
	if d.Local[0].Rotation == [4]float32{0, 0, 0, 1} {
		t.Fatal("head pose did not change the local rotation")
	}
	// A zero pose must leave the rest rotation untouched.
	c2 := newCompanionState(nil)
	d2 := &characterData{
		Local:    []nodeTRS{{Rotation: [4]float32{0, 0, 0, 1}}},
		Humanoid: map[string]int{"head": 0},
	}
	c2.apply(d2)
	if d2.Local[0].Rotation != [4]float32{0, 0, 0, 1} {
		t.Fatalf("zero pose rotated the head: %v", d2.Local[0].Rotation)
	}
}

func TestCompanionInterruptedPhase(t *testing.T) {
	c := newCompanionState(nil)
	c.handleEvent(ev(evPhase, `{"phase":"speaking"}`))
	c.handleEvent(ev(evPhase, `{"phase":"interrupted"}`))
	if c.speaking {
		t.Fatal("interrupted should stop speaking")
	}
	if c.emo.target["surprised"] <= 0 {
		t.Fatalf("interrupted did not raise surprise: %v", c.emo.target)
	}
}
