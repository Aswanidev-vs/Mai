//go:build windows

// The renderer-facing API of the companion. The WebSocket bridge is the
// transport used today; this interface is the seam an in-process Go core can
// use later without going through JSON. Keep it small and presentation-free:
// it describes what the core wants the character to do, not how Vulkan draws
// it.
package main

// Renderer is implemented by the companion state that the renderer owns.
type Renderer interface {
	// SetEmotion crossfades the face toward a backend emotion name.
	SetEmotion(name string, intensity float32)
	// SetPhase applies one turn-taking phase (listening, thinking, speaking,
	// interrupted, idle, wake).
	SetPhase(phase string)
	// SetLipSync drives the mouth from sentence text and its duration. When
	// PCM is available, feeding tts frames yields an audio-accurate envelope.
	SetLipSync(text string, duration float32)
	// PlayAction plays a named gesture reaction (dance, nod, wave, ...).
	PlayAction(name string, duration float32)
}

var _ Renderer = (*companionState)(nil)
