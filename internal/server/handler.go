package server

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"log"

	"github.com/user/mai/internal/observability"
	"github.com/user/mai/pkg/interfaces"
)

// HandleMessage processes an incoming WS message and routes it.
func (h *Hub) HandleMessage(client *Client, raw []byte) {
	var msg WSMessage
	if err := json.Unmarshal(raw, &msg); err != nil {
		h.sendError(client, "", -32700, "Parse error")
		return
	}

	switch msg.Method {
	case MethodChatInput:
		h.handleChatInput(client, msg)
	case MethodStateRequest:
		h.handleStateRequest(client, msg)
	case MethodConfigUpdate:
		h.handleConfigUpdate(client, msg)
	case MethodAudioInput:
		h.handleAudioInput(client, msg)
	case MethodAudioInputStart:
		if h.eventBus != nil {
			h.eventBus.Publish(interfaces.Event{Type: "companion.audio.start", Source: "ws-server", Payload: map[string]interface{}{"client": client.id}})
		}
	case MethodAudioInputStop:
		if h.eventBus != nil {
			h.eventBus.Publish(interfaces.Event{Type: "companion.audio.stop", Source: "ws-server", Payload: map[string]interface{}{"client": client.id}})
		}
	case MethodInteraction:
		h.handleInteraction(client, msg)
	default:
		if msg.Method != "" {
			h.sendError(client, msg.ID, -32601, "Method not found: "+msg.Method)
		}
	}
}

func (h *Hub) handleChatInput(client *Client, msg WSMessage) {
	var params ChatInputParams
	if err := json.Unmarshal(msg.Params, &params); err != nil {
		h.sendError(client, msg.ID, -32602, "Invalid params")
		return
	}
	if params.Text == "" {
		h.sendError(client, msg.ID, -32602, "Empty text")
		return
	}

	log.Printf("[WS] Chat input from %s: %s", client.id, params.Text)

	// Publish to event bus — the orchestrator will pick it up
	event := interfaces.Event{
		Type:   "ws.chat.input",
		Source: "ws-server",
		TurnID: observability.StartTurn(),
		Payload: map[string]interface{}{
			"text":   params.Text,
			"client": client.id,
		},
	}
	if h.eventBus != nil {
		h.eventBus.Publish(event)
	}

	// Send ack
	if msg.ID != "" {
		h.sendResult(client, msg.ID, json.RawMessage(`{"ok":true}`))
	}
}

func (h *Hub) handleStateRequest(client *Client, msg WSMessage) {
	status := "idle"
	if h.getStatusFunc != nil {
		status = h.getStatusFunc()
	}
	result, _ := json.Marshal(StatusChangedParams{Status: status})
	h.sendResult(client, msg.ID, result)
}

// handleInteraction publishes a character touch event so the orchestrator (or
// a future memory hook) can react to it. The renderer already animated the
// local reaction; this is the core's copy of what happened.
func (h *Hub) handleInteraction(client *Client, msg WSMessage) {
	var params InteractionParams
	if err := json.Unmarshal(msg.Params, &params); err != nil {
		h.sendError(client, msg.ID, -32602, "Invalid params")
		return
	}
	if params.Kind == "" {
		h.sendError(client, msg.ID, -32602, "Empty kind")
		return
	}
	if h.eventBus != nil {
		h.eventBus.Publish(interfaces.Event{
			Type:   MethodInteraction,
			Source: "ws-server",
			Payload: map[string]interface{}{
				"kind":   params.Kind,
				"part":   params.Part,
				"client": client.id,
			},
		})
	}
	log.Printf("[WS] Interaction from %s: kind=%s part=%s", client.id, params.Kind, params.Part)
	if msg.ID != "" {
		h.sendResult(client, msg.ID, json.RawMessage(`{"ok":true}`))
	}
}

func (h *Hub) handleConfigUpdate(client *Client, msg WSMessage) {
	var params ConfigUpdateParams
	if err := json.Unmarshal(msg.Params, &params); err != nil {
		h.sendError(client, msg.ID, -32602, "Invalid params")
		return
	}

	log.Printf("[WS] Config update from %s: %s = %v", client.id, params.Key, params.Value)

	// Publish config change event
	event := interfaces.Event{
		Type:   "ws.config.update",
		Source: "ws-server",
		Payload: map[string]interface{}{
			"key":   params.Key,
			"value": params.Value,
		},
	}
	if h.eventBus != nil {
		h.eventBus.Publish(event)
	}

	if msg.ID != "" {
		h.sendResult(client, msg.ID, json.RawMessage(`{"ok":true}`))
	}
}

func (h *Hub) sendResult(client *Client, id string, result json.RawMessage) {
	msg := WSMessage{ID: id, Result: result}
	data, _ := json.Marshal(msg)
	h.SendToClient(client, data)
}

// HandleBinaryMessage handles binary frames. Microphone frames use the raw PCM
// layout documented in protocol.go; every other binary frame is ignored.
func (h *Hub) HandleBinaryMessage(client *Client, raw []byte) {
	if h.eventBus == nil {
		return
	}
	sampleRate, pcm, ok := parseAudioInputFrame(raw)
	if !ok {
		return
	}
	h.publishAudioFrame(client, sampleRate, pcm16LEToFloat32(pcm))
}

func (h *Hub) handleAudioInput(client *Client, msg WSMessage) {
	var params AudioInputParams
	if err := json.Unmarshal(msg.Params, &params); err != nil {
		return
	}
	if params.Audio == "" || h.eventBus == nil {
		return
	}

	raw, err := base64.StdEncoding.DecodeString(params.Audio)
	if err != nil || len(raw) == 0 || len(raw)%2 != 0 {
		return
	}
	h.publishAudioFrame(client, params.SampleRate, pcm16LEToFloat32(raw))
}

// pcm16LEToFloat32 keeps the normalization used by the local microphone path.
func pcm16LEToFloat32(raw []byte) []float32 {
	samples := make([]float32, len(raw)/2)
	for i := 0; i < len(samples); i++ {
		s16 := int16(binary.LittleEndian.Uint16(raw[i*2 : i*2+2]))
		samples[i] = float32(s16) / 32768.0
	}
	return samples
}

func (h *Hub) publishAudioFrame(client *Client, sampleRate int, samples []float32) {
	if len(samples) == 0 {
		return
	}
	h.eventBus.Publish(interfaces.Event{
		Type:   "perception.audio.frame",
		Source: "ws-server",
		Payload: map[string]interface{}{
			"samples":     samples,
			"sample_rate": sampleRate,
			"client":      client.id,
		},
	})
}

func (h *Hub) sendError(client *Client, id string, code int, message string) {
	msg := WSMessage{
		ID:    id,
		Error: &WSError{Code: code, Message: message},
	}
	data, _ := json.Marshal(msg)
	h.SendToClient(client, data)
}

// BroadcastNotification sends a server notification to all clients. An optional
// turn ID correlates the notification with the bus event that produced it.
func (h *Hub) BroadcastNotification(method string, params interface{}, turnID ...string) {
	data, _ := json.Marshal(params)
	msg := WSMessage{Method: method, Params: data}
	if len(turnID) > 0 {
		msg.TurnID = turnID[0]
	}
	raw, _ := json.Marshal(msg)
	h.BroadcastToAll(raw)
}
