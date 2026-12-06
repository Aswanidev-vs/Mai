package main

import (
	"math"
	"testing"
)

func TestChannelSampleRotationSlerp(t *testing.T) {
	// 90 degrees around Y: identity -> (0, sin45, 0, cos45).
	half := float32(math.Sqrt2 / 2)
	ch := animChannel{
		Bone: "head", Path: pathRotation,
		Keys: []animKey{
			{Time: 0, Value: [4]float32{0, 0, 0, 1}},
			{Time: 1, Value: [4]float32{0, half, 0, half}},
		},
	}
	mid := ch.sample(0.5)
	// Halfway is 45 degrees: (0, sin22.5, 0, cos22.5).
	want := float32(math.Sin(math.Pi / 8))
	wantW := float32(math.Cos(math.Pi / 8))
	if math.Abs(float64(mid[1]-want)) > 1e-5 || math.Abs(float64(mid[3]-wantW)) > 1e-5 {
		t.Fatalf("mid slerp = %v, want y=%f w=%f", mid, want, wantW)
	}
	// Clamping outside the key range.
	if got := ch.sample(-1); got != [4]float32{0, 0, 0, 1} {
		t.Fatalf("before first key = %v", got)
	}
	if got := ch.sample(2); got != [4]float32{0, half, 0, half} {
		t.Fatalf("after last key = %v", got)
	}
}

func TestChannelSampleTranslationLerp(t *testing.T) {
	ch := animChannel{Bone: "hips", Path: pathTranslation, Keys: []animKey{
		{Time: 0, Value: [4]float32{0, 0, 0, 0}},
		{Time: 2, Value: [4]float32{1, 2, 3, 0}},
	}}
	got := ch.sample(1)
	if got != [4]float32{0.5, 1, 1.5, 0} {
		t.Fatalf("got %v", got)
	}
}

func TestClipApplyResetsToRest(t *testing.T) {
	d := &characterData{
		Nodes: []characterNode{
			{Rest: nodeTRS{Rotation: [4]float32{0, 0, 0, 1}, Scale: [3]float32{1, 1, 1}}},
			{Rest: nodeTRS{Rotation: [4]float32{0, 0, 0, 1}, Scale: [3]float32{1, 1, 1}}},
		},
		Local:    make([]nodeTRS, 2),
		Humanoid: map[string]int{"head": 1},
	}
	clip := &animationClip{
		Duration: 1,
		Channels: []animChannel{{
			Bone: "head", Path: pathRotation,
			Keys: []animKey{{Time: 0, Value: [4]float32{0, 0.5, 0, 0.5}}, {Time: 1, Value: [4]float32{0, 0.7, 0, 0.7}}},
		}},
	}
	clip.apply(0.5, d)
	first := d.Local[1].Rotation
	clip.apply(0, d)
	second := d.Local[1].Rotation
	if first == second {
		t.Fatal("applying a different time should change the pose")
	}
	// A clip with no channel for a node leaves it at rest.
	if d.Local[0] != d.Nodes[0].Rest {
		t.Fatalf("untouched node = %v, want rest %v", d.Local[0], d.Nodes[0].Rest)
	}
}

func TestPlaybackLoopAndFinish(t *testing.T) {
	p := playbackState{clip: &animationClip{Duration: 1}, loop: true}
	for i := 0; i < 150; i++ {
		if p.advance(1.0 / 60.0) {
			t.Fatal("looping clip must not finish")
		}
	}
	if p.time < 0 || p.time > 1 {
		t.Fatalf("looped time out of range: %f", p.time)
	}
	one := playbackState{clip: &animationClip{Duration: 0.5}, loop: false}
	finished := false
	for i := 0; i < 60 && !finished; i++ {
		finished = one.advance(1.0 / 60.0)
	}
	if !finished {
		t.Fatal("one-shot clip should finish")
	}
}
