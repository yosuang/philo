package hub

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
)

type SessionLookup func(ctx context.Context, sessionID string) (bool, error)

type Hub struct {
	mu             sync.Mutex
	clients        map[*client]struct{}
	allowedOrigins map[string]struct{}
	upgrader       websocket.Upgrader
}

type client struct {
	conn *websocket.Conn
	send chan []byte

	mu         sync.Mutex
	sessionID  string
	subscribed bool
}

func New(allowedOrigins []string) *Hub {
	allowed := make(map[string]struct{}, len(allowedOrigins))
	for _, origin := range allowedOrigins {
		origin = strings.TrimSpace(origin)
		if origin != "" {
			allowed[origin] = struct{}{}
		}
	}
	h := &Hub{
		clients:        map[*client]struct{}{},
		allowedOrigins: allowed,
	}
	h.upgrader = websocket.Upgrader{
		CheckOrigin: h.checkOrigin,
	}
	return h
}

func (h *Hub) checkOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	_, ok := h.allowedOrigins[origin]
	return ok
}

func (h *Hub) Handle(w http.ResponseWriter, r *http.Request, sessions SessionLookup) {
	conn, err := h.upgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Printf("websocket upgrade: %v", err)
		return
	}
	conn.SetReadLimit(1 << 20)
	c := h.add(conn)
	defer h.remove(c)

	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			return
		}
		var in struct {
			Type      string `json:"type"`
			SessionID string `json:"sessionId"`
		}
		if err := json.Unmarshal(data, &in); err != nil {
			h.enqueue(c, errorEvent("invalid_json", "expected a JSON object"))
			continue
		}
		if in.Type != "subscribe" {
			h.enqueue(c, errorEvent("invalid_request", "unsupported event type"))
			continue
		}
		if in.SessionID == "" {
			h.enqueue(c, errorEvent("invalid_request", "sessionId is required"))
			continue
		}
		if _, err := uuid.Parse(in.SessionID); err != nil {
			h.enqueue(c, errorEvent("invalid_id", "sessionId must be a UUID"))
			continue
		}
		lookupCtx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		ok, err := sessions(lookupCtx, in.SessionID)
		cancel()
		if err != nil {
			h.enqueue(c, errorEvent("internal", "could not load the session"))
			continue
		}
		if !ok {
			h.enqueue(c, errorEvent("not_found", "session not found"))
			continue
		}
		c.setSession(in.SessionID)
		h.enqueue(c, map[string]string{"type": "subscribed", "sessionId": in.SessionID})
	}
}

func (h *Hub) Publish(sessionID string, payload any) {
	body, err := json.Marshal(payload)
	if err != nil {
		log.Printf("websocket marshal: %v", err)
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for c := range h.clients {
		if !c.wants(sessionID) {
			continue
		}
		select {
		case c.send <- body:
		default:
			log.Printf("dropping websocket event for session %s", sessionID)
		}
	}
}

func (h *Hub) add(conn *websocket.Conn) *client {
	c := &client{conn: conn, send: make(chan []byte, 256)}
	h.mu.Lock()
	h.clients[c] = struct{}{}
	h.mu.Unlock()
	go c.writePump(h)
	return c
}

func (h *Hub) remove(c *client) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.clients[c]; !ok {
		return
	}
	delete(h.clients, c)
	close(c.send)
}

func (h *Hub) enqueue(c *client, payload any) {
	body, err := json.Marshal(payload)
	if err != nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.clients[c]; !ok {
		return
	}
	select {
	case c.send <- body:
	default:
		log.Printf("dropping websocket event")
	}
}

func (c *client) setSession(id string) {
	c.mu.Lock()
	c.sessionID = id
	c.subscribed = true
	c.mu.Unlock()
}

func (c *client) wants(sessionID string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.subscribed && c.sessionID == sessionID
}

func (c *client) writePump(h *Hub) {
	defer c.conn.Close()
	for msg := range c.send {
		_ = c.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
		if err := c.conn.WriteMessage(websocket.TextMessage, msg); err != nil {
			h.remove(c)
			return
		}
	}
}

func errorEvent(code, message string) map[string]any {
	return map[string]any{
		"type": "error",
		"error": map[string]string{
			"code":    code,
			"message": message,
		},
	}
}
