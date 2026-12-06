package server

import (
	"log"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"github.com/user/mai/pkg/interfaces"
)

const (
	writeWait      = 10 * time.Second
	pongWait       = 60 * time.Second
	pingPeriod     = (pongWait * 9) / 10
	maxMessageSize = 256 * 1024 // 256 KB — large enough for TTS audio chunks
)

// Reliable frames (binary TTS chunks) must never be silently discarded: losing
// one desyncs the browser's audio timeline and viseme schedule for the rest of
// the utterance. The two waits below bound how long a producer or the hub loop
// may be held up before we give up and reset the affected clients so they
// reconnect and resync from the presence snapshot. Both are vars so tests can
// shorten them.
var (
	// reliableClientSendWait bounds a single client's queue accept in fanout.
	reliableClientSendWait = 2 * time.Second
	// hubReliableEnqueueWait bounds a reliable publisher waiting on the hub queue.
	hubReliableEnqueueWait = 2 * time.Second
)

// outboundMessage keeps text and binary frames on one ordered queue. Lip sync
// depends on chat.response arriving before the PCM it describes, so every
// message for every client still flows through the single hub loop and each
// client's send channel. The hub loop is the only ordering point.
type outboundMessage struct {
	data   []byte
	binary bool
	// reliable marks a frame that must not be shed under backpressure. It may
	// still be lost if the client is evicted, but that path also resets the
	// client (and therefore its audio timeline) instead of desyncing it.
	reliable bool
	// done marks the end of a reliable stream (a TTS utterance). Accepted done
	// frames clear the per-client backlog accounting so the next utterance
	// starts clean; the queued frames themselves are left untouched.
	done bool
}

// Client represents a single WebSocket connection.
type Client struct {
	hub  *Hub
	conn *websocket.Conn
	send chan outboundMessage
	id   string

	// sendMu guards send/closed so a client can be evicted from any goroutine
	// without a send-on-closed-channel panic. Lock order: h.mu (if held) before
	// c.sendMu; callers never hold c.sendMu while taking h.mu.
	sendMu sync.Mutex
	closed bool

	// reliableBacklog counts reliable frames accepted on this client since the
	// last done frame. It is only a diagnostic counter: done resets it, which
	// lets the next utterance start clean without touching the ordered queue.
	reliableBacklog atomic.Int64
	// dropped counts droppable notifications shed for this client.
	dropped atomic.Int64
}

// enqueue offers a droppable message without blocking. It reports false if the
// client is gone or its queue is full.
func (c *Client) enqueue(msg outboundMessage) bool {
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	if c.closed {
		return false
	}
	select {
	case c.send <- msg:
		return true
	default:
		return false
	}
}

// enqueueReliable offers a reliable message, waiting up to wait for the client
// to make room. It reports false if the client is gone or could not accept the
// frame in time; the caller must then evict the client.
func (c *Client) enqueueReliable(msg outboundMessage, wait time.Duration) bool {
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	if c.closed {
		return false
	}
	// Fast path: the queue usually has room.
	select {
	case c.send <- msg:
		return true
	default:
	}

	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case c.send <- msg:
		return true
	case <-timer.C:
		return false
	}
}

// closeSend closes the outbound queue exactly once. It is safe to call with or
// without h.mu held; callers should prefer to release h.mu first so a sender
// that is briefly holding sendMu cannot stall the hub map.
func (c *Client) closeSend() {
	c.sendMu.Lock()
	if !c.closed {
		c.closed = true
		close(c.send)
	}
	c.sendMu.Unlock()
}

// Hub manages all connected WebSocket clients.
type Hub struct {
	clients       map[*Client]bool
	broadcast     chan outboundMessage
	register      chan *Client
	unregister    chan *Client
	mu            sync.RWMutex
	eventBus      interfaces.EventBus
	getStatusFunc func() string
	onClientGone  func() // called after a client fully disconnects

	presenceMu sync.RWMutex
	presence   PresenceParams
}

// SetPresence records the shared avatar state so a browser or overlay that
// reconnects resumes the same moment instead of snapping back to neutral.
func (h *Hub) SetPresence(p PresenceParams) {
	h.presenceMu.Lock()
	h.presence = p
	h.presenceMu.Unlock()
}

func (h *Hub) Presence() PresenceParams {
	h.presenceMu.RLock()
	defer h.presenceMu.RUnlock()
	return h.presence
}

func NewHub() *Hub {
	return &Hub{
		clients:    make(map[*Client]bool),
		broadcast:  make(chan outboundMessage, 512),
		register:   make(chan *Client),
		unregister: make(chan *Client),
	}
}

func (h *Hub) Run() {
	for {
		select {
		case client := <-h.register:
			h.mu.Lock()
			h.clients[client] = true
			total := len(h.clients)
			h.mu.Unlock()
			log.Printf("[WS] Client connected: %s (total: %d)", client.id, total)

		case client := <-h.unregister:
			h.mu.Lock()
			_, present := h.clients[client]
			if present {
				delete(h.clients, client)
			}
			total := len(h.clients)
			h.mu.Unlock()
			if !present {
				continue
			}
			client.closeSend()
			log.Printf("[WS] Client disconnected: %s (total: %d)", client.id, total)
			if h.onClientGone != nil {
				h.onClientGone()
			}

		case message := <-h.broadcast:
			h.fanout(message)
		}
	}
}

// fanout shares one message with every client from the hub loop.
//
// Droppable messages use a non-blocking send: the next transcript/status
// supersedes the shed one and a full queue must never evict a client. Reliable
// binary frames wait up to reliableClientSendWait per client; if a client still
// cannot accept the frame it is evicted so it reconnects and resyncs rather
// than playing a gapped audio timeline. h.mu is not held while waiting.
func (h *Hub) fanout(message outboundMessage) {
	h.mu.RLock()
	targets := make([]*Client, 0, len(h.clients))
	for client := range h.clients {
		targets = append(targets, client)
	}
	h.mu.RUnlock()

	var stale []*Client
	for _, client := range targets {
		if message.reliable {
			if !client.enqueueReliable(message, reliableClientSendWait) {
				stale = append(stale, client)
				continue
			}
			client.reliableBacklog.Add(1)
			if message.done {
				// Accepted end-of-utterance: clear lag accounting only. The
				// ordered queue keeps every accepted frame, so the last PCM
				// chunk still precedes this done marker.
				client.reliableBacklog.Store(0)
			}
			continue
		}

		if !client.enqueue(message) {
			client.dropped.Add(1)
			broadcastDrops.Add(1)
			reportBroadcastDrops()
		}
	}

	if len(stale) == 0 {
		return
	}

	h.mu.Lock()
	evicted := make([]*Client, 0, len(stale))
	for _, client := range stale {
		if _, ok := h.clients[client]; ok {
			delete(h.clients, client)
			evicted = append(evicted, client)
		}
	}
	h.mu.Unlock()

	for _, client := range evicted {
		client.closeSend()
		log.Printf("[WS] Evicting slow client %s: reliable frame not accepted within %v (backlog=%d, dropped=%d)",
			client.id, reliableClientSendWait, client.reliableBacklog.Load(), client.dropped.Load())
	}
	if len(evicted) > 0 && h.onClientGone != nil {
		h.onClientGone()
	}
}

// broadcastDrops counts droppable notifications shed since the last report, and
// broadcastLastReport is the UnixNano of that report. Drops are only worth
// saying out loud when they are sustained — the publishers that matter here
// (interim ASR transcripts) run at roughly ten per second, so a log line per
// drop would cost more than the drops themselves.
var (
	broadcastDrops       atomic.Int64
	broadcastLastReport  atomic.Int64
	broadcastReportEvery = 30 * time.Second
)

// reportBroadcastDrops logs the accumulated drop count at most once per
// broadcastReportEvery. It is called only on the drop path, which is already
// the slow path, so it stays lock-free.
func reportBroadcastDrops() {
	now := time.Now().UnixNano()
	last := broadcastLastReport.Load()
	if now-last < int64(broadcastReportEvery) || !broadcastLastReport.CompareAndSwap(last, now) {
		return
	}
	if n := broadcastDrops.Swap(0); n > 0 {
		log.Printf("[WS] Shed %d droppable notification(s) in the last %v", n, broadcastReportEvery)
	}
}

// BroadcastToAll sends a droppable notification to every connected client.
//
// The send is deliberately non-blocking. The event bus dispatches subscribers
// on the *publisher's* goroutine, so a blocking send here would stall whatever
// produced the notification — for interim ASR transcripts that is the audio
// pipeline, where a stall drops microphone frames. Shedding is always
// preferable to that: the next notification supersedes it.
func (h *Hub) BroadcastToAll(data []byte) {
	select {
	case h.broadcast <- outboundMessage{data: data}:
	default:
		broadcastDrops.Add(1)
		reportBroadcastDrops()
	}
}

// BroadcastBinary fans a reliable raw binary frame out to every connected
// client. Unlike text notifications it is never silently shed.
func (h *Hub) BroadcastBinary(frame []byte) {
	h.publishReliable(outboundMessage{data: frame, binary: true, reliable: true})
}

// BroadcastTTSChunk is BroadcastBinary plus the end-of-utterance marker. done
// lets each client reset its backlog accounting once the frame is accepted.
func (h *Hub) BroadcastTTSChunk(frame []byte, done bool) {
	h.publishReliable(outboundMessage{data: frame, binary: true, reliable: true, done: done})
}

// publishReliable puts a reliable frame on the ordered hub queue. The fast path
// is non-blocking; the slow path waits a bounded time for the hub loop to drain.
// If even that fails the hub loop is stalled (a stuck client can hold it for up
// to reliableClientSendWait per slow client), so reset every client and let
// them reconnect with the presence snapshot. That is an explicit, logged
// recovery: losing one frame is acceptable only if the affected audio timelines
// are reset too. It never blocks the TTS producer indefinitely.
func (h *Hub) publishReliable(msg outboundMessage) {
	select {
	case h.broadcast <- msg:
		return
	default:
	}

	timer := time.NewTimer(hubReliableEnqueueWait)
	defer timer.Stop()
	select {
	case h.broadcast <- msg:
	case <-timer.C:
		log.Printf("[WS] Hub broadcast queue stalled for %v on a reliable frame; resetting clients to resync audio",
			hubReliableEnqueueWait)
		h.resetAllClients()
	}
}

// resetAllClients disconnects every registered client. They will reconnect and
// receive the presence snapshot, giving them a clean audio timeline instead of
// one with an invisible gap.
func (h *Hub) resetAllClients() {
	h.mu.Lock()
	evicted := make([]*Client, 0, len(h.clients))
	for client := range h.clients {
		delete(h.clients, client)
		evicted = append(evicted, client)
	}
	h.mu.Unlock()

	for _, client := range evicted {
		client.closeSend()
		log.Printf("[WS] Reset client %s after hub queue stall (backlog=%d, dropped=%d)",
			client.id, client.reliableBacklog.Load(), client.dropped.Load())
	}
	if len(evicted) > 0 && h.onClientGone != nil {
		h.onClientGone()
	}
}

// SendToClient sends a droppable message to a specific client.
func (h *Hub) SendToClient(client *Client, data []byte) {
	if client == nil {
		return
	}
	if !client.enqueue(outboundMessage{data: data}) {
		client.dropped.Add(1)
		log.Printf("[WS] Send buffer full for client %s, dropping message", client.id)
	}
}

// ClientCount returns the number of connected clients.
func (h *Hub) ClientCount() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.clients)
}

// readPump pumps messages from the WebSocket connection to the hub.
func (c *Client) readPump() {
	defer func() {
		c.hub.unregister <- c
		c.conn.Close()
	}()

	c.conn.SetReadLimit(maxMessageSize)
	c.conn.SetReadDeadline(time.Now().Add(pongWait))
	c.conn.SetPongHandler(func(string) error {
		c.conn.SetReadDeadline(time.Now().Add(pongWait))
		return nil
	})

	for {
		messageType, message, err := c.conn.ReadMessage()
		if err != nil {
			if websocket.IsUnexpectedCloseError(err, websocket.CloseGoingAway, websocket.CloseNormalClosure) {
				log.Printf("[WS] Read error from %s: %v", c.id, err)
			}
			break
		}
		// Text frames stay JSON-RPC; binary frames carry microphone PCM.
		if messageType == websocket.BinaryMessage {
			c.hub.HandleBinaryMessage(c, message)
			continue
		}
		c.hub.HandleMessage(c, message)
	}
}

// writePump pumps messages from the hub to the WebSocket connection.
func (c *Client) writePump() {
	ticker := time.NewTicker(pingPeriod)
	defer func() {
		ticker.Stop()
		c.conn.Close()
	}()

	for {
		select {
		case message, ok := <-c.send:
			c.conn.SetWriteDeadline(time.Now().Add(writeWait))
			if !ok {
				c.conn.WriteMessage(websocket.CloseMessage, []byte{})
				return
			}
			messageType := websocket.TextMessage
			if message.binary {
				messageType = websocket.BinaryMessage
			}
			if err := c.conn.WriteMessage(messageType, message.data); err != nil {
				log.Printf("[WS] Write error to %s (len=%d, binary=%v): %v", c.id, len(message.data), message.binary, err)
				return
			}

		case <-ticker.C:
			c.conn.SetWriteDeadline(time.Now().Add(writeWait))
			if err := c.conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				log.Printf("[WS] Ping error to %s: %v", c.id, err)
				return
			}
		}
	}
}
