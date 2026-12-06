//go:build windows

// WebSocket client for the companion hub. The renderer is just another client
// of the existing Go server: it receives the same notifications the browser
// overlay does and publishes the character interactions it observes. Reconnect
// is automatic with bounded exponential backoff.
package main

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// Event kinds after decoding a hub notification.
const (
	evConnected = "connected"
	evStatus    = "status"
	evPhase     = "phase"
	evPresence  = "presence"
	evEmotion   = "emotion"
	evChat      = "chat"
	evAction    = "action"
	evTTS       = "tts"
	evProsody   = "prosody"
)

// bridgeEvent is one decoded hub message waiting for the render thread.
type bridgeEvent struct {
	kind   string
	params json.RawMessage
	tts    *ttsFrame
}

// bridge owns the companion WebSocket connection.
type bridge struct {
	url   string
	token string

	events chan bridgeEvent
	out    chan []byte
	done   chan struct{}

	closeOnce sync.Once
	mu        sync.Mutex
	conn      *websocket.Conn
}

func newBridge(rawURL, token string) *bridge {
	return &bridge{
		url:    rawURL,
		token:  token,
		events: make(chan bridgeEvent, 256),
		out:    make(chan []byte, 64),
		done:   make(chan struct{}),
	}
}

// start runs the connect/reconnect loop in the background.
func (b *bridge) start() {
	go b.run()
}

// close stops the client and closes any live connection.
func (b *bridge) close() {
	if b == nil {
		return
	}
	b.closeOnce.Do(func() {
		close(b.done)
		b.mu.Lock()
		if b.conn != nil {
			b.conn.Close()
		}
		b.mu.Unlock()
	})
}

func (b *bridge) closed() bool {
	select {
	case <-b.done:
		return true
	default:
		return false
	}
}

func (b *bridge) run() {
	backoff := time.Second
	for !b.closed() {
		connected, err := b.connectOnce()
		if b.closed() {
			return
		}
		if connected {
			backoff = time.Second
		}
		if err != nil {
			fmt.Printf("[WS] %v\n", err)
		}
		select {
		case <-time.After(backoff):
		case <-b.done:
			return
		}
		if backoff < 30*time.Second {
			backoff *= 2
			if backoff > 30*time.Second {
				backoff = 30 * time.Second
			}
		}
	}
}

// connectOnce dials the hub and pumps until the connection fails. The returned
// bool reports whether a connection was established (so backoff can reset).
func (b *bridge) connectOnce() (bool, error) {
	u := b.url
	if b.token != "" {
		sep := "?"
		if strings.Contains(u, "?") {
			sep = "&"
		}
		u += sep + "token=" + url.QueryEscape(b.token)
	}
	dialer := websocket.Dialer{HandshakeTimeout: 5 * time.Second}
	conn, resp, err := dialer.Dial(u, nil)
	if err != nil {
		if resp != nil {
			return false, fmt.Errorf("connect %s: %v (HTTP %s)", b.url, err, resp.Status)
		}
		return false, fmt.Errorf("connect %s: %v", b.url, err)
	}
	b.mu.Lock()
	b.conn = conn
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		if b.conn == conn {
			b.conn = nil
		}
		b.mu.Unlock()
		conn.Close()
	}()

	fmt.Printf("[WS] connected to %s\n", b.url)
	b.pushEvent(bridgeEvent{kind: evConnected})

	writerDone := make(chan struct{})
	stop := make(chan struct{})
	go func() {
		defer close(writerDone)
		b.writeLoop(conn, stop)
	}()
	err = b.readLoop(conn)
	close(stop)
	conn.Close()
	<-writerDone
	if err == nil {
		err = fmt.Errorf("connection to %s closed", b.url)
	}
	return true, err
}

func (b *bridge) writeLoop(conn *websocket.Conn, stop <-chan struct{}) {
	for {
		select {
		case <-b.done:
			return
		case <-stop:
			return
		case data := <-b.out:
			conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if err := conn.WriteMessage(websocket.TextMessage, data); err != nil {
				conn.Close()
				return
			}
		}
	}
}

func (b *bridge) readLoop(conn *websocket.Conn) error {
	for {
		typ, data, err := conn.ReadMessage()
		if err != nil {
			return err
		}
		if typ == websocket.BinaryMessage {
			if frame, ok := decodeTTSFrame(data); ok {
				b.pushEvent(bridgeEvent{kind: evTTS, tts: &frame})
			}
			continue
		}
		var msg coreMessage
		if json.Unmarshal(data, &msg) != nil || msg.Method == "" {
			continue
		}
		ev := bridgeEvent{params: msg.Params}
		switch msg.Method {
		case "status.changed":
			ev.kind = evStatus
		case "companion.phase":
			ev.kind = evPhase
		case "companion.presence":
			ev.kind = evPresence
		case "emotion.mai", "emotion.detected":
			ev.kind = evEmotion
		case "chat.response":
			ev.kind = evChat
		case "companion.action", "companion.dance":
			ev.kind = evAction
		case "companion.prosody":
			ev.kind = evProsody
		default:
			continue
		}
		b.pushEvent(ev)
	}
}

// pushEvent never blocks the socket reader; the renderer drains every frame.
func (b *bridge) pushEvent(ev bridgeEvent) {
	select {
	case b.events <- ev:
	default:
	}
}

// send publishes a character interaction. Connection failures are silent: the
// interaction already happened locally and is not worth queueing forever.
func (b *bridge) send(method string, params any) {
	if b == nil || b.closed() {
		return
	}
	data, err := json.Marshal(map[string]any{"method": method, "params": params})
	if err != nil {
		return
	}
	select {
	case b.out <- data:
	default:
	}
}
