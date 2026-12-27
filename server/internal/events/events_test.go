package events

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"

	"github.com/yosuang/philo/server/pkg/protocol"
)

func TestWithTypeFlattensPayload(t *testing.T) {
	got, err := protocol.WithType("approval.requested", map[string]any{
		"id":     "a",
		"status": "pending",
	})
	if err != nil {
		t.Fatal(err)
	}
	if got["type"] != "approval.requested" || got["id"] != "a" || got["status"] != "pending" {
		t.Fatalf("%#v", got)
	}
}

func TestHubOriginPolicySubscribeAndClose(t *testing.T) {
	sessionID := uuid.NewString()
	h := NewHub([]string{"https://app.philo.local"}, nil)
	defer h.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.Handle(w, r, func(_ context.Context, id string) (bool, error) {
			return id == sessionID, nil
		})
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")

	dialWithOrigin := func(origin string) (*websocket.Conn, *http.Response, error) {
		hdr := http.Header{}
		if origin != "" {
			hdr.Set("Origin", origin)
		}
		return websocket.DefaultDialer.Dial(wsURL, hdr)
	}

	if conn, resp, err := dialWithOrigin("https://evil.example"); err == nil {
		conn.Close()
		t.Fatal("untrusted origin was accepted")
	} else if resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for untrusted origin, got resp=%v err=%v", resp, err)
	}

	connEmpty, _, err := dialWithOrigin("")
	if err != nil {
		t.Fatalf("empty origin rejected: %v", err)
	}
	defer connEmpty.Close()

	connAllowed, _, err := dialWithOrigin("https://app.philo.local")
	if err != nil {
		t.Fatalf("allowed origin rejected: %v", err)
	}
	defer connAllowed.Close()

	if err := connAllowed.WriteJSON(map[string]string{"type": "subscribe", "sessionId": sessionID}); err != nil {
		t.Fatal(err)
	}
	var ack map[string]string
	if err := connAllowed.ReadJSON(&ack); err != nil {
		t.Fatal(err)
	}
	if ack["type"] != "subscribed" || ack["sessionId"] != sessionID {
		t.Fatalf("unexpected ack: %#v", ack)
	}

	h.Publish(sessionID, map[string]string{"type": "ping", "sessionId": sessionID})
	var evt map[string]string
	if err := connAllowed.ReadJSON(&evt); err != nil {
		t.Fatal(err)
	}
	if evt["type"] != "ping" {
		t.Fatalf("unexpected event: %#v", evt)
	}
}
