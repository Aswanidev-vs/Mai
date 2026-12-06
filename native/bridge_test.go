//go:build windows

package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestBridgeSpeaksTheCompanionProtocol(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	tokenSeen := make(chan string, 1)
	clientMessage := make(chan string, 1)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tokenSeen <- r.URL.Query().Get("token")
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		text := func(s string) {
			conn.WriteMessage(websocket.TextMessage, []byte(s))
		}
		text(`{"method":"status.changed","params":{"status":"thinking"}}`)
		text(`{"method":"companion.presence","params":{"phase":"listening","emotion":"calm","intensity":0.4}}`)
		text(`{"method":"companion.phase","params":{"phase":"speaking","turn_id":"t1"}}`)
		text(`{"method":"companion.prosody","params":{"pause_ratio":0.3,"pitch_variance":0.7}}`)
		text(`{"method":"emotion.mai","params":{"emotion":"happy","intensity":0.7}}`)
		text(`{"method":"chat.response","params":{"text":"Hello there.","done":false}}`)
		text(`{"method":"companion.action","params":{"action":"dance","duration":2.5}}`)
		conn.WriteMessage(websocket.BinaryMessage, encodeTTSFrame(ttsFrame{
			SampleRate: 1000, Duration: 0.2, PCM: sinePCM(40, 0.5),
		}))
		conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		if _, data, err := conn.ReadMessage(); err == nil {
			clientMessage <- string(data)
		}
	}))
	defer srv.Close()

	b := newBridge("ws"+strings.TrimPrefix(srv.URL, "http")+"/ws", "secret")
	b.start()
	defer b.close()

	select {
	case tok := <-tokenSeen:
		if tok != "secret" {
			t.Fatalf("token = %q, want secret", tok)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("server never received a connection")
	}

	want := map[string]bool{
		evConnected: false, evStatus: false, evPresence: false, evPhase: false,
		evProsody: false, evEmotion: false, evChat: false, evAction: false, evTTS: false,
	}
	var tts *ttsFrame
	deadline := time.After(5 * time.Second)
	for len(want) > 0 {
		select {
		case e := <-b.events:
			if _, ok := want[e.kind]; !ok {
				t.Fatalf("unexpected event kind %q", e.kind)
			}
			delete(want, e.kind)
			if e.kind == evTTS {
				tts = e.tts
			}
		case <-deadline:
			t.Fatalf("timed out waiting for events, missing %v", want)
		}
	}
	if tts == nil || tts.SampleRate != 1000 || tts.Duration != 0.2 || len(tts.PCM) != 80 {
		t.Fatalf("decoded TTS = %+v", tts)
	}

	b.send("companion.interaction", map[string]any{"kind": "head_patted", "part": "head"})
	select {
	case raw := <-clientMessage:
		if !strings.Contains(raw, `"method":"companion.interaction"`) ||
			!strings.Contains(raw, `"kind":"head_patted"`) {
			t.Fatalf("client message = %s", raw)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("bridge never sent the interaction to the hub")
	}
}

func TestBridgeReconnectsAfterServerGoesAway(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	connects := make(chan struct{}, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		connects <- struct{}{}
		conn.Close()
	}))
	defer srv.Close()

	b := newBridge("ws"+strings.TrimPrefix(srv.URL, "http")+"/ws", "")
	b.start()
	defer b.close()

	for i := 0; i < 2; i++ {
		select {
		case <-connects:
		case <-time.After(8 * time.Second):
			t.Fatalf("connection %d did not happen (reconnect failed)", i+1)
		}
	}
}
