package events

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"

	"github.com/yosuang/philo/server/pkg/protocol"
)

type Publisher interface {
	Publish(sessionID string, payload any)
}

type SessionLookup func(ctx context.Context, sessionID string) (bool, error)

type Hub struct {
	mu             sync.Mutex
	closed         bool
	clients        map[*client]struct{}
	allowedOrigins map[string]struct{}
	upgrader       websocket.Upgrader
	logger         *slog.Logger
}

type client struct {
	conn *websocket.Conn
	send chan []byte

	mu         sync.Mutex
	sessionID  string
	subscribed bool
}

func NewHub(allowedOrigins []string, logger *slog.Logger) *Hub {
	allowed := make(map[string]struct{}, len(allowedOrigins))
	for _, origin := range allowedOrigins {
		origin = strings.TrimSpace(origin)
		if origin != "" && origin != "*" {
			allowed[origin] = struct{}{}
		}
	}
	if logger == nil {
		logger = slog.Default()
	}
	h := &Hub{
		clients:        map[*client]struct{}{},
		allowedOrigins: allowed,
		logger:         logger.With(slog.String("component", "events")),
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
		h.logger.WarnContext(r.Context(), "websocket.upgrade_failed", slog.String("error.message", err.Error()))
		return
	}
	conn.SetReadLimit(1 << 20)
	c := h.add(conn)
	if c == nil {
		_ = conn.Close()
		return
	}
	defer h.remove(c)

	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			return
		}
		var in protocol.SubscribeCommand
		if err := json.Unmarshal(data, &in); err != nil {
			h.enqueue(c, errorFrame(protocol.CodeInvalidJSON, "expected a JSON object"))
			continue
		}
		if in.Type != "subscribe" {
			h.enqueue(c, errorFrame(protocol.CodeInvalidRequest, "unsupported event type"))
			continue
		}
		if in.SessionID == "" {
			h.enqueue(c, errorFrame(protocol.CodeInvalidRequest, "sessionId is required"))
			continue
		}
		if _, err := uuid.Parse(in.SessionID); err != nil {
			h.enqueue(c, errorFrame(protocol.CodeInvalidID, "sessionId must be a UUID"))
			continue
		}
		lookupCtx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		ok, err := sessions(lookupCtx, in.SessionID)
		cancel()
		if err != nil {
			h.enqueue(c, errorFrame("internal", "could not load the session"))
			continue
		}
		if !ok {
			h.enqueue(c, errorFrame(protocol.CodeNotFound, "session not found"))
			continue
		}
		c.setSession(in.SessionID)
		h.enqueue(c, protocol.SubscribedFrame{Type: "subscribed", SessionID: in.SessionID})
	}
}

func (h *Hub) Publish(sessionID string, payload any) {
	body, err := json.Marshal(payload)
	if err != nil {
		h.logger.Warn("websocket.marshal_failed", slog.String("error.message", err.Error()))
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
			h.logger.Warn("websocket.event_dropped", slog.String("session.id", sessionID))
		}
	}
}

func (h *Hub) Close() error {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return nil
	}
	h.closed = true
	clients := make([]*client, 0, len(h.clients))
	for c := range h.clients {
		clients = append(clients, c)
		delete(h.clients, c)
		close(c.send)
	}
	h.mu.Unlock()
	for _, c := range clients {
		_ = c.conn.Close()
	}
	return nil
}

func (h *Hub) add(conn *websocket.Conn) *client {
	c := &client{conn: conn, send: make(chan []byte, 256)}
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return nil
	}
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
		h.logger.Warn("websocket.event_dropped")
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

func errorFrame(code, message string) protocol.ErrorFrame {
	return protocol.ErrorFrame{
		Type: "error",
		Error: protocol.ErrorBody{
			Code:    code,
			Message: message,
		},
	}
}
