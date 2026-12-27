package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/yosuang/philo/server/internal/auth"
	"github.com/yosuang/philo/server/internal/config"
	"github.com/yosuang/philo/server/internal/domain"
	"github.com/yosuang/philo/server/internal/events"
	"github.com/yosuang/philo/server/internal/hands"
	"github.com/yosuang/philo/server/internal/llm"
	"github.com/yosuang/philo/server/internal/memory"
	"github.com/yosuang/philo/server/internal/policy"
	"github.com/yosuang/philo/server/internal/runtime"
	"github.com/yosuang/philo/server/internal/server"
	"github.com/yosuang/philo/server/internal/store"
	"github.com/yosuang/philo/server/internal/vault"
)

const (
	tokenTenantA = "tok-tenant-a"
	tokenTenantB = "tok-tenant-b"
)

type apiHarness struct {
	baseURL string
	wsURL   string
	st      store.Store
	rt      *runtime.Runtime
	client  *http.Client
	workDir string
}

func newAPIHarness(t *testing.T, opts server.Options, rtCfg runtime.Config) *apiHarness {
	t.Helper()
	v, err := vault.New(bytes.Repeat([]byte{0x22}, vault.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	tmpDir := t.TempDir()
	st, err := store.Open(context.Background(), config.DatabaseConfig{
		Driver:      config.DriverSQLite,
		DSN:         filepath.Join(tmpDir, "api.db"),
		AutoMigrate: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	secrets := runtime.NewSecretBox(st, v)
	wsHub := events.NewHub(opts.AllowedOrigins, nil)
	llmClient := llm.NewClient(nil, secrets.Get)
	resolver := runtime.ResolveRoleBinding(st)
	router := llm.NewRoleRouter(llmClient, resolver)
	emb, rer, sum := runtime.NewMemoryAdapters(router, resolver)
	memEngine := memory.NewEngine(st, emb, rer, sum)
	handsReg := hands.NewDefaultRegistry()

	workDir := filepath.Join(tmpDir, "workspaces")
	if rtCfg.WorkspaceBaseDir == "" {
		rtCfg.WorkspaceBaseDir = workDir
	}
	if rtCfg.LeaseTTL == 0 {
		rtCfg.LeaseTTL = 2 * time.Second
	}
	if rtCfg.InboxPollInterval == 0 {
		rtCfg.InboxPollInterval = 40 * time.Millisecond
	}
	if rtCfg.TimerPollInterval == 0 {
		rtCfg.TimerPollInterval = 40 * time.Millisecond
	}

	rt := runtime.New(runtime.Dependencies{
		Store:      st,
		LLMClient:  llmClient,
		RoleRouter: router,
		Hands:      handsReg,
		Gate:       policy.NewGate(nil),
		Memory:     memEngine,
		Hub:        wsHub,
	}, rtCfg)

	ctx, cancel := context.WithCancel(context.Background())
	rt.Start(ctx)

	authn := auth.New([]auth.Credential{
		{Token: tokenTenantA, ActorID: "actor-a", OwnerID: "owner-a"},
		{Token: tokenTenantB, ActorID: "actor-b", OwnerID: "owner-b"},
	})

	svc := runtime.NewService(runtime.ServiceDependencies{
		Store:      st,
		Secrets:    secrets,
		LLMClient:  llmClient,
		RoleRouter: router,
		Hands:      handsReg,
		Memory:     memEngine,
		Hub:        wsHub,
		Runtime:    rt,
	})

	apiSrv := server.New(server.Dependencies{
		Service:     svc,
		StoreDriver: config.DriverSQLite,
		Auth:        authn,
		Hub:         wsHub,
	}, opts)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	httpSrv := &http.Server{
		Handler:           apiSrv,
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		_ = httpSrv.Serve(ln)
	}()

	t.Cleanup(func() {
		_ = httpSrv.Shutdown(context.Background())
		cancel()
		rt.Wait()
		_ = st.Close()
	})

	addr := ln.Addr().String()
	return &apiHarness{
		baseURL: "http://" + addr,
		wsURL:   "ws://" + addr + "/v1/events",
		st:      st,
		rt:      rt,
		client:  &http.Client{Timeout: 5 * time.Second},
		workDir: rtCfg.WorkspaceBaseDir,
	}
}

func (h *apiHarness) doJSON(t *testing.T, method, path, token string, headers map[string]string, body any) (*http.Response, []byte) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		switch v := body.(type) {
		case string:
			reader = strings.NewReader(v)
		case []byte:
			reader = bytes.NewReader(v)
		default:
			raw, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			reader = bytes.NewReader(raw)
		}
	}
	req, err := http.NewRequest(method, h.baseURL+path, reader)
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := h.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	rawBody, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	assertSecurityHeaders(t, resp.Header)
	return resp, rawBody
}

func (h *apiHarness) dialWS(t *testing.T, token string, origin string) (*websocket.Conn, *http.Response, error) {
	t.Helper()
	hdr := http.Header{}
	if token != "" {
		hdr.Set("Authorization", "Bearer "+token)
	}
	if origin != "" {
		hdr.Set("Origin", origin)
	}
	return websocket.DefaultDialer.Dial(h.wsURL, hdr)
}

func assertSecurityHeaders(t *testing.T, hdr http.Header) {
	t.Helper()
	if got := hdr.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q, want nosniff", got)
	}
	if got := hdr.Get("X-Frame-Options"); got != "DENY" {
		t.Fatalf("X-Frame-Options = %q, want DENY", got)
	}
	if got := hdr.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
	if got := hdr.Get("Content-Security-Policy"); !strings.Contains(got, "frame-ancestors 'none'") {
		t.Fatalf("Content-Security-Policy = %q", got)
	}
	if got := hdr.Get("Permissions-Policy"); !strings.Contains(got, "camera=()") {
		t.Fatalf("Permissions-Policy = %q", got)
	}
}

func streamChatText(w http.ResponseWriter, model string, chunks ...string) {
	w.Header().Set("Content-Type", "text/event-stream")
	flusher, _ := w.(http.Flusher)
	for _, piece := range chunks {
		raw, _ := json.Marshal(map[string]any{
			"model": model,
			"choices": []map[string]any{
				{"index": 0, "delta": map[string]any{"content": piece}},
			},
		})
		_, _ = fmt.Fprintf(w, "data: %s\n\n", raw)
		if flusher != nil {
			flusher.Flush()
		}
	}
	doneRaw, _ := json.Marshal(map[string]any{
		"model": model,
		"choices": []map[string]any{
			{"index": 0, "finish_reason": "stop", "delta": map[string]any{}},
		},
	})
	_, _ = fmt.Fprintf(w, "data: %s\n\n", doneRaw)
	_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	if flusher != nil {
		flusher.Flush()
	}
}

func streamChatTools(w http.ResponseWriter, model string, calls []domain.ToolCallPart) {
	w.Header().Set("Content-Type", "text/event-stream")
	flusher, _ := w.(http.Flusher)
	wireCalls := make([]map[string]any, len(calls))
	for i, c := range calls {
		wireCalls[i] = map[string]any{
			"index": i,
			"id":    c.CallID,
			"type":  "function",
			"function": map[string]any{
				"name":      c.Name,
				"arguments": c.ArgumentsJSON,
			},
		}
	}
	raw, _ := json.Marshal(map[string]any{
		"model": model,
		"choices": []map[string]any{
			{"index": 0, "delta": map[string]any{"tool_calls": wireCalls}},
		},
	})
	_, _ = fmt.Fprintf(w, "data: %s\n\n", raw)
	doneRaw, _ := json.Marshal(map[string]any{
		"model": model,
		"choices": []map[string]any{
			{"index": 0, "finish_reason": "tool_calls", "delta": map[string]any{}},
		},
	})
	_, _ = fmt.Fprintf(w, "data: %s\n\n", doneRaw)
	_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	if flusher != nil {
		flusher.Flush()
	}
}

func TestSecurityMiddlewareCORSQueryCredsBodyLimitAndRateLimit(t *testing.T) {
	h := newAPIHarness(t, server.Options{
		AllowedOrigins:  []string{"http://localhost:5173"},
		MaxBodyBytes:    1024,
		RateLimitPerSec: 1,
		RateLimitBurst:  5,
	}, runtime.Config{})

	resp, _ := h.doJSON(t, http.MethodGet, "/v1/agents?token=tok-tenant-a", tokenTenantA, nil, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("query token status = %d, want 400", resp.StatusCode)
	}
	resp, _ = h.doJSON(t, http.MethodGet, "/v1/health?api_key=leak", "", nil, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("query api_key status = %d, want 400", resp.StatusCode)
	}

	resp, _ = h.doJSON(t, http.MethodTrace, "/v1/agents", tokenTenantA, nil, nil)
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("TRACE status = %d, want 405", resp.StatusCode)
	}

	resp, _ = h.doJSON(t, http.MethodOptions, "/v1/agents", "", map[string]string{
		"Origin": "http://localhost:5173",
	}, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("allowed CORS preflight status = %d, want 204", resp.StatusCode)
	}
	if got := resp.Header.Get("Access-Control-Allow-Origin"); got != "http://localhost:5173" {
		t.Fatalf("Access-Control-Allow-Origin = %q", got)
	}

	resp, _ = h.doJSON(t, http.MethodOptions, "/v1/agents", "", map[string]string{
		"Origin": "https://evil.example",
	}, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("disallowed CORS preflight status = %d, want 403", resp.StatusCode)
	}

	bigPayload := `{"name":"Big","instructions":"` + strings.Repeat("x", 2048) + `"}`
	resp, _ = h.doJSON(t, http.MethodPost, "/v1/agents", tokenTenantA, nil, bigPayload)
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body status = %d, want 413", resp.StatusCode)
	}

	hit429 := false
	for range 12 {
		r, _ := h.doJSON(t, http.MethodGet, "/v1/agents", tokenTenantA, nil, nil)
		if r.StatusCode == http.StatusTooManyRequests {
			hit429 = true
			break
		}
	}
	if !hit429 {
		t.Fatal("expected 429 rate_limited when exceeding burst")
	}
}

func TestCrossTenantIsolationHTTPAndWebSocket(t *testing.T) {
	h := newAPIHarness(t, server.Options{}, runtime.Config{})

	if conn, wsResp, err := h.dialWS(t, "", ""); err == nil {
		_ = conn.Close()
		t.Fatal("expected unauthenticated WebSocket dial to fail")
	} else if wsResp != nil && wsResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated WS status = %d, want 401", wsResp.StatusCode)
	}

	resp, _ := h.doJSON(t, http.MethodPut, "/v1/secrets/openai-key", tokenTenantA, nil, map[string]string{"value": "sk-secret-a"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT secret status = %d", resp.StatusCode)
	}
	resp, _ = h.doJSON(t, http.MethodDelete, "/v1/secrets/openai-key", tokenTenantB, nil, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("cross-tenant DELETE secret status = %d, want 404", resp.StatusCode)
	}

	resp, body := h.doJSON(t, http.MethodPost, "/v1/agents", tokenTenantA, nil, map[string]any{
		"name":         "TenantA-Agent",
		"instructions": "Keep secrets safe.",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST agent status = %d body=%s", resp.StatusCode, string(body))
	}
	var agentA domain.Agent
	if err := json.Unmarshal(body, &agentA); err != nil {
		t.Fatal(err)
	}

	resp, body = h.doJSON(t, http.MethodPost, "/v1/agents/"+string(agentA.ID)+"/conversation", tokenTenantA, nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("open conversation status = %d", resp.StatusCode)
	}
	var sessA domain.Session
	if err := json.Unmarshal(body, &sessA); err != nil {
		t.Fatal(err)
	}

	for _, crossPath := range []string{
		"/v1/agents/" + string(agentA.ID),
		"/v1/agents/" + string(agentA.ID) + "/conversation",
		"/v1/agents/" + string(agentA.ID) + "/memories",
		"/v1/sessions/" + string(sessA.ID),
		"/v1/sessions/" + string(sessA.ID) + "/messages",
		"/v1/sessions/" + string(sessA.ID) + "/snapshot",
		"/v1/sessions/" + string(sessA.ID) + "/events",
		"/v1/sessions/" + string(sessA.ID) + "/approvals",
		"/v1/sessions/" + string(sessA.ID) + "/hand-tasks",
		"/v1/sessions/" + string(sessA.ID) + "/timers",
	} {
		r, _ := h.doJSON(t, http.MethodGet, crossPath, tokenTenantB, nil, nil)
		if r.StatusCode != http.StatusNotFound {
			t.Fatalf("cross-tenant GET %s status = %d, want 404", crossPath, r.StatusCode)
		}
	}

	connB, _, err := h.dialWS(t, tokenTenantB, "")
	if err != nil {
		t.Fatalf("tenant B dial WS: %v", err)
	}
	defer connB.Close()

	if err := connB.WriteJSON(map[string]string{
		"type":      "subscribe",
		"sessionId": string(sessA.ID),
	}); err != nil {
		t.Fatal(err)
	}
	_ = connB.SetReadDeadline(time.Now().Add(2 * time.Second))
	var wsFrame map[string]any
	if err := connB.ReadJSON(&wsFrame); err != nil {
		t.Fatal(err)
	}
	if wsFrame["type"] != "error" {
		t.Fatalf("expected error subscribing to tenant A session, got %+v", wsFrame)
	}
}

func TestFullLifecycleIdempotencyDeferredApprovalMemoriesAndCursorCatchup(t *testing.T) {
	extWeb := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("Untrusted external document payload."))
	}))
	defer extWeb.Close()

	var llmStep atomic.Int32
	mockUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"gpt-5.4","display_name":"GPT 5.4","owned_by":"openai","context_window":200000,"max_output_tokens":8192,"supports_tools":true}]}`))
			return
		}
		n := llmStep.Add(1)
		switch n {
		case 1:
			streamChatTools(w, "gpt-5.4", []domain.ToolCallPart{
				{
					CallID:        "call-web",
					Name:          "web_fetch",
					ArgumentsJSON: fmt.Sprintf(`{"url":%q}`, extWeb.URL),
				},
				{
					CallID:        "call-host",
					Name:          "host_action",
					ArgumentsJSON: `{"summary":"Draft marker","command":"printf draft > status.txt"}`,
				},
			})
		case 2:
			streamChatText(w, "gpt-5.4", "Ingested web doc; ", "host action is awaiting approval.")
		case 3:
			streamChatText(w, "gpt-5.4", "Immediate second reply while approval card is still pending.")
		case 4:
			streamChatText(w, "gpt-5.4", "Replaced approval command executed cleanly.")
		case 5:
			streamChatText(w, "gpt-5.4", "Offline turn completed while WebSocket was disconnected.")
		default:
			streamChatText(w, "gpt-5.4", `{"workingProfile":"# Profile\nUpdated","semanticFacts":"# Facts\nVerified","episodicEntry":"- Completed cycle","summaryMarkdown":"Compacted prefix","activeFacts":["verified"]}`)
		}
	}))
	defer mockUpstream.Close()

	h := newAPIHarness(t, server.Options{}, runtime.Config{
		AllowPrivateWebFetch: true,
	})

	resp, body := h.doJSON(t, http.MethodGet, "/v1/hands", tokenTenantA, nil, nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), hands.DriverSandboxLocalOS) {
		t.Fatalf("GET /v1/hands = %d %s", resp.StatusCode, string(body))
	}

	resp, _ = h.doJSON(t, http.MethodPut, "/v1/secrets/up-key", tokenTenantA, nil, map[string]string{"value": "sk-test-123"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT secret status = %d", resp.StatusCode)
	}

	resp, body = h.doJSON(t, http.MethodPost, "/v1/model-endpoints", tokenTenantA, nil, map[string]any{
		"id":             "ep-http-denied",
		"label":          "Loopback HTTP without flag",
		"dialect":        domain.DialectOpenAIResponses,
		"baseUrl":        mockUpstream.URL + "/v1",
		"apiKeySecretId": "up-key",
		"allowPlainHttp": false,
	})
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), "allowPlainHttp") {
		t.Fatalf("POST plain HTTP without allowPlainHttp = %d %s", resp.StatusCode, string(body))
	}

	resp, body = h.doJSON(t, http.MethodPost, "/v1/model-endpoints", tokenTenantA, nil, map[string]any{
		"id":             "ep-main",
		"label":          "Loopback Upstream",
		"dialect":        domain.DialectOpenAIChat,
		"baseUrl":        mockUpstream.URL + "/v1",
		"apiKeySecretId": "up-key",
		"allowPlainHttp": true,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST endpoint = %d %s", resp.StatusCode, string(body))
	}

	resp, body = h.doJSON(t, http.MethodGet, "/v1/model-endpoints/ep-main/models", tokenTenantA, nil, nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"displayName":"GPT 5.4"`) {
		t.Fatalf("GET models = %d %s", resp.StatusCode, string(body))
	}

	resp, _ = h.doJSON(t, http.MethodPut, "/v1/role-bindings/brain.primary", tokenTenantA, nil, map[string]string{
		"endpointId": "ep-main",
		"modelId":    "gpt-5.4",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT role-binding = %d", resp.StatusCode)
	}

	resp, body = h.doJSON(t, http.MethodPost, "/v1/agents", tokenTenantA, nil, map[string]any{
		"name":          "Philo",
		"instructions":  "Be direct.",
		"sandboxDriver": hands.DriverSandboxLocalOS,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST agent = %d %s", resp.StatusCode, string(body))
	}
	var ag domain.Agent
	_ = json.Unmarshal(body, &ag)

	resp, body = h.doJSON(t, http.MethodPatch, "/v1/agents/"+string(ag.ID), tokenTenantA, nil, map[string]any{
		"instructions": "Be concise and direct.",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH agent = %d %s", resp.StatusCode, string(body))
	}

	resp, _ = h.doJSON(t, http.MethodPut, "/v1/agents/"+string(ag.ID)+"/memories", tokenTenantA, nil, map[string]string{
		"path":    "/memories/semantic/arch.md",
		"layer":   "semantic",
		"content": "# Architecture\n\nPhilo uses SQLite WAL and FTS5 for local storage.",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT memory = %d", resp.StatusCode)
	}
	resp, body = h.doJSON(t, http.MethodPost, "/v1/agents/"+string(ag.ID)+"/memories/search", tokenTenantA, nil, map[string]any{
		"query": "SQLite WAL",
		"limit": 5,
	})
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "/memories/semantic/arch.md") {
		t.Fatalf("POST memories/search = %d %s", resp.StatusCode, string(body))
	}

	resp, body = h.doJSON(t, http.MethodPost, "/v1/agents/"+string(ag.ID)+"/conversation", tokenTenantA, nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST conversation = %d %s", resp.StatusCode, string(body))
	}
	var sess domain.Session
	_ = json.Unmarshal(body, &sess)

	wsConn, _, err := h.dialWS(t, tokenTenantA, "")
	if err != nil {
		t.Fatalf("dial WS: %v", err)
	}
	defer wsConn.Close()
	if err := wsConn.WriteJSON(map[string]string{"type": "subscribe", "sessionId": string(sess.ID)}); err != nil {
		t.Fatal(err)
	}
	var subAck map[string]any
	_ = wsConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if err := wsConn.ReadJSON(&subAck); err != nil || subAck["type"] != "subscribed" {
		t.Fatalf("subscribe ack = %+v err=%v", subAck, err)
	}

	resp, body = h.doJSON(t, http.MethodPost, "/v1/sessions/"+string(sess.ID)+"/messages", tokenTenantA, map[string]string{
		"Idempotency-Key": "idem-turn-1",
	}, map[string]any{"content": "Fetch doc and run action."})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST message 1 = %d %s", resp.StatusCode, string(body))
	}
	var post1 struct {
		TurnID   string         `json:"turnId"`
		Replayed bool           `json:"replayed"`
		Cursor   int64          `json:"cursor"`
		Message  domain.Message `json:"message"`
	}
	_ = json.Unmarshal(body, &post1)
	if post1.Replayed || post1.TurnID == "" {
		t.Fatalf("unexpected post1: %+v", post1)
	}

	resp, replayBody := h.doJSON(t, http.MethodPost, "/v1/sessions/"+string(sess.ID)+"/messages", tokenTenantA, map[string]string{
		"Idempotency-Key": "idem-turn-1",
	}, map[string]any{"content": "Fetch doc and run action."})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("replay status = %d", resp.StatusCode)
	}
	var replay1 struct {
		TurnID   string         `json:"turnId"`
		Replayed bool           `json:"replayed"`
		Message  domain.Message `json:"message"`
	}
	_ = json.Unmarshal(replayBody, &replay1)
	if !replay1.Replayed || replay1.TurnID != post1.TurnID || replay1.Message.ID != post1.Message.ID {
		t.Fatalf("replay mismatch: %+v vs %+v", replay1, post1)
	}

	resp, conflictBody := h.doJSON(t, http.MethodPost, "/v1/sessions/"+string(sess.ID)+"/messages", tokenTenantA, map[string]string{
		"Idempotency-Key": "idem-turn-1",
	}, map[string]any{"content": "Mutated payload"})
	if resp.StatusCode != http.StatusConflict || !strings.Contains(string(conflictBody), "idempotency_conflict") {
		t.Fatalf("conflict status = %d body=%s", resp.StatusCode, string(conflictBody))
	}

	var approvalID string
	sawDelta := false
	sawTurn1Complete := false
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && (!sawTurn1Complete || approvalID == "") {
		_ = wsConn.SetReadDeadline(time.Now().Add(2 * time.Second))
		var ev map[string]any
		if err := wsConn.ReadJSON(&ev); err != nil {
			t.Fatalf("ws read turn 1: %v", err)
		}
		switch ev["type"] {
		case "message.delta":
			sawDelta = true
		case "approval.requested":
			if apMap, ok := ev["approval"].(map[string]any); ok {
				approvalID, _ = apMap["id"].(string)
			}
		case "message.completed":
			if msgMap, ok := ev["message"].(map[string]any); ok && msgMap["role"] == "assistant" {
				rawMsg, _ := json.Marshal(msgMap)
				if strings.Contains(string(rawMsg), "awaiting approval") {
					sawTurn1Complete = true
				}
			}
		}
	}
	if !sawDelta || !sawTurn1Complete || approvalID == "" {
		t.Fatalf("turn 1 incomplete: sawDelta=%v sawTurn1Complete=%v approvalID=%q", sawDelta, sawTurn1Complete, approvalID)
	}

	resp, replaceBody := h.doJSON(t, http.MethodPost, "/v1/approvals/"+approvalID+"/replace", tokenTenantA, nil, map[string]any{
		"actionSummary": "Final marker",
		"argumentsJson": map[string]string{
			"summary": "Final marker",
			"command": "printf final-approved > status.txt",
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST replace approval = %d %s", resp.StatusCode, string(replaceBody))
	}
	var replaceRes struct {
		Invalidated domain.Approval `json:"invalidated"`
		Replacement domain.Approval `json:"replacement"`
	}
	_ = json.Unmarshal(replaceBody, &replaceRes)
	if replaceRes.Invalidated.Status != domain.ApprovalInvalidated || replaceRes.Replacement.Status != domain.ApprovalPending {
		t.Fatalf("unexpected replaceRes: %+v", replaceRes)
	}

	resp, body = h.doJSON(t, http.MethodPost, "/v1/sessions/"+string(sess.ID)+"/messages", tokenTenantA, map[string]string{
		"Idempotency-Key": "idem-turn-2",
	}, map[string]any{"content": "Can we keep chatting before I approve?"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST message 2 = %d %s", resp.StatusCode, string(body))
	}

	sawTurn2Complete := false
	for time.Now().Before(time.Now().Add(5*time.Second)) && !sawTurn2Complete {
		_ = wsConn.SetReadDeadline(time.Now().Add(2 * time.Second))
		var ev map[string]any
		if err := wsConn.ReadJSON(&ev); err != nil {
			t.Fatalf("ws read turn 2: %v", err)
		}
		if ev["type"] == "message.completed" {
			rawEv, _ := json.Marshal(ev)
			if strings.Contains(string(rawEv), "still pending") {
				sawTurn2Complete = true
			}
		}
	}

	resp, decBody := h.doJSON(t, http.MethodPost, "/v1/approvals/"+string(replaceRes.Replacement.ID)+"/decision", tokenTenantA, nil, map[string]string{
		"decision": "approve",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST approval decision = %d %s", resp.StatusCode, string(decBody))
	}

	var lastCursor int64
	sawApprovalCompletion := false
	for time.Now().Before(time.Now().Add(5*time.Second)) && !sawApprovalCompletion {
		_ = wsConn.SetReadDeadline(time.Now().Add(2 * time.Second))
		var ev map[string]any
		if err := wsConn.ReadJSON(&ev); err != nil {
			t.Fatalf("ws read approval turn: %v", err)
		}
		if c, ok := ev["cursor"].(float64); ok && int64(c) > lastCursor {
			lastCursor = int64(c)
		}
		if ev["type"] == "message.completed" {
			rawEv, _ := json.Marshal(ev)
			if strings.Contains(string(rawEv), "executed cleanly") {
				sawApprovalCompletion = true
			}
		}
	}

	_ = wsConn.Close()

	resp, body = h.doJSON(t, http.MethodPost, "/v1/sessions/"+string(sess.ID)+"/messages", tokenTenantA, map[string]string{
		"Idempotency-Key": "idem-turn-offline",
	}, map[string]any{"content": "Run while disconnected."})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST offline message = %d %s", resp.StatusCode, string(body))
	}

	var caughtUp bool
	for range 50 {
		r, b := h.doJSON(t, http.MethodGet, fmt.Sprintf("/v1/sessions/%s/events?after=%d", sess.ID, lastCursor), tokenTenantA, nil, nil)
		if r.StatusCode != http.StatusOK {
			t.Fatalf("GET events status = %d", r.StatusCode)
		}
		if strings.Contains(string(b), "Offline turn completed") {
			caughtUp = true
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !caughtUp {
		t.Fatal("failed to catch up offline turn via GET /v1/sessions/{id}/events?after=")
	}

	resp, bizBody := h.doJSON(t, http.MethodGet, fmt.Sprintf("/v1/sessions/%s/business-events?after=%d", sess.ID, lastCursor), tokenTenantA, nil, nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(bizBody), "Offline turn completed") {
		t.Fatalf("GET business-events alias = %d %s", resp.StatusCode, string(bizBody))
	}

	sessCur, err := h.st.GetSession(context.Background(), "owner-a", sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.st.PruneBusinessEventsBefore(context.Background(), "owner-a", sess.ID, sessCur.HighWater); err != nil {
		t.Fatal(err)
	}

	resp, expiredBody := h.doJSON(t, http.MethodGet, fmt.Sprintf("/v1/sessions/%s/events?after=1", sess.ID), tokenTenantA, nil, nil)
	if resp.StatusCode != http.StatusGone {
		t.Fatalf("expired cursor status = %d, want 410 body=%s", resp.StatusCode, string(expiredBody))
	}
	var expiredPayload struct {
		Code     string         `json:"code"`
		Snapshot map[string]any `json:"snapshot"`
	}
	if err := json.Unmarshal(expiredBody, &expiredPayload); err != nil {
		t.Fatal(err)
	}
	if expiredPayload.Code != "cursor_expired" || expiredPayload.Snapshot["messages"] == nil {
		t.Fatalf("unexpected expiredPayload: %+v", expiredPayload)
	}

	resp, timerBody := h.doJSON(t, http.MethodPost, "/v1/sessions/"+string(sess.ID)+"/timers", tokenTenantA, nil, map[string]any{
		"name":         "future-check",
		"delaySeconds": 3600,
		"prompt":       "Check status",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST timer = %d %s", resp.StatusCode, string(timerBody))
	}
	var createdTimer domain.Timer
	_ = json.Unmarshal(timerBody, &createdTimer)
	resp, _ = h.doJSON(t, http.MethodDelete, "/v1/timers/"+string(createdTimer.ID), tokenTenantA, nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE timer = %d", resp.StatusCode)
	}

	resp, consBody := h.doJSON(t, http.MethodPost, "/v1/agents/"+string(ag.ID)+"/memories/consolidate", tokenTenantA, nil, map[string]any{
		"sessionId": string(sess.ID),
		"day":       "2026-12-08",
	})
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(consBody), `"spanHash"`) {
		t.Fatalf("POST consolidate = %d %s", resp.StatusCode, string(consBody))
	}

	resp, compactBody := h.doJSON(t, http.MethodPost, "/v1/sessions/"+string(sess.ID)+"/compact", tokenTenantA, nil, map[string]any{
		"keepRecentTurns": 1,
	})
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(compactBody), `"compacted":true`) {
		t.Fatalf("POST compact = %d %s", resp.StatusCode, string(compactBody))
	}
}

func TestCancelInFlightStreamingSession(t *testing.T) {
	startedStream := make(chan struct{})
	slowUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		raw, _ := json.Marshal(map[string]any{
			"model": "gpt-slow",
			"choices": []map[string]any{
				{"index": 0, "delta": map[string]any{"content": "partial-before-cancel"}},
			},
		})
		_, _ = fmt.Fprintf(w, "data: %s\n\n", raw)
		if flusher != nil {
			flusher.Flush()
		}
		select {
		case <-startedStream:
		default:
			close(startedStream)
		}
		<-r.Context().Done()
	}))
	defer slowUpstream.Close()

	h := newAPIHarness(t, server.Options{}, runtime.Config{})
	resp, _ := h.doJSON(t, http.MethodPost, "/v1/model-endpoints", tokenTenantA, nil, map[string]any{
		"id":             "ep-slow",
		"label":          "Slow Upstream",
		"dialect":        domain.DialectOpenAIChat,
		"baseUrl":        slowUpstream.URL + "/v1",
		"allowPlainHttp": true,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST endpoint = %d", resp.StatusCode)
	}
	resp, _ = h.doJSON(t, http.MethodPut, "/v1/role-bindings/brain.primary", tokenTenantA, nil, map[string]string{
		"endpointId": "ep-slow",
		"modelId":    "gpt-slow",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT role-binding = %d", resp.StatusCode)
	}
	resp, agBody := h.doJSON(t, http.MethodPost, "/v1/agents", tokenTenantA, nil, map[string]any{"name": "CancelAgent"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST agent = %d", resp.StatusCode)
	}
	var ag domain.Agent
	_ = json.Unmarshal(agBody, &ag)

	resp, sessBody := h.doJSON(t, http.MethodPost, "/v1/agents/"+string(ag.ID)+"/conversation", tokenTenantA, nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST conversation = %d", resp.StatusCode)
	}
	var sess domain.Session
	_ = json.Unmarshal(sessBody, &sess)

	wsConn, _, err := h.dialWS(t, tokenTenantA, "")
	if err != nil {
		t.Fatal(err)
	}
	defer wsConn.Close()
	if err := wsConn.WriteJSON(map[string]string{"type": "subscribe", "sessionId": string(sess.ID)}); err != nil {
		t.Fatal(err)
	}
	var ack map[string]any
	_ = wsConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_ = wsConn.ReadJSON(&ack)

	resp, _ = h.doJSON(t, http.MethodPost, "/v1/sessions/"+string(sess.ID)+"/messages", tokenTenantA, map[string]string{
		"Idempotency-Key": "cancel-1",
	}, map[string]any{"content": "Stream slowly"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST message = %d", resp.StatusCode)
	}

	select {
	case <-startedStream:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for slow stream to start")
	}

	resp, cancelBody := h.doJSON(t, http.MethodPost, "/v1/sessions/"+string(sess.ID)+"/cancel", tokenTenantA, nil, nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(cancelBody), `"canceled":true`) {
		t.Fatalf("POST cancel = %d %s", resp.StatusCode, string(cancelBody))
	}

	sawCanceled := false
	for time.Now().Before(time.Now().Add(3*time.Second)) && !sawCanceled {
		_ = wsConn.SetReadDeadline(time.Now().Add(2 * time.Second))
		var ev map[string]any
		if err := wsConn.ReadJSON(&ev); err != nil {
			t.Fatalf("ws read cancel: %v", err)
		}
		if ev["type"] == "message.canceled" {
			sawCanceled = true
		}
	}
	if !sawCanceled {
		t.Fatal("expected message.canceled frame after POST /cancel")
	}
}

func TestLiveFirstDeltaLatency(t *testing.T) {
	mockUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		streamChatText(w, "gpt-fast", "delta-1", " delta-2")
	}))
	defer mockUpstream.Close()

	h := newAPIHarness(t, server.Options{
		RateLimitPerSec: 1000,
		RateLimitBurst:  2000,
	}, runtime.Config{})

	resp, _ := h.doJSON(t, http.MethodPost, "/v1/model-endpoints", tokenTenantA, nil, map[string]any{
		"id":             "ep-fast",
		"label":          "Fast Loopback",
		"dialect":        domain.DialectOpenAIChat,
		"baseUrl":        mockUpstream.URL + "/v1",
		"allowPlainHttp": true,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST endpoint = %d", resp.StatusCode)
	}
	resp, _ = h.doJSON(t, http.MethodPut, "/v1/role-bindings/brain.primary", tokenTenantA, nil, map[string]string{
		"endpointId": "ep-fast",
		"modelId":    "gpt-fast",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT role-binding = %d", resp.StatusCode)
	}
	resp, agBody := h.doJSON(t, http.MethodPost, "/v1/agents", tokenTenantA, nil, map[string]any{
		"name": "SpeedAgent",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST agent = %d", resp.StatusCode)
	}
	var ag domain.Agent
	_ = json.Unmarshal(agBody, &ag)

	wsConn, _, err := h.dialWS(t, tokenTenantA, "")
	if err != nil {
		t.Fatal(err)
	}
	defer wsConn.Close()

	runSingleTurn := func(iterIdx int) time.Duration {
		sResp, sBody := h.doJSON(t, http.MethodPost, "/v1/agents/"+string(ag.ID)+"/sessions", tokenTenantA, nil, nil)
		if sResp.StatusCode != http.StatusCreated {
			t.Fatalf("iter %d create session status = %d", iterIdx, sResp.StatusCode)
		}
		var sess domain.Session
		if err := json.Unmarshal(sBody, &sess); err != nil {
			t.Fatal(err)
		}

		if err := wsConn.WriteJSON(map[string]string{
			"type":      "subscribe",
			"sessionId": string(sess.ID),
		}); err != nil {
			t.Fatal(err)
		}
		_ = wsConn.SetReadDeadline(time.Now().Add(2 * time.Second))
		var ack map[string]any
		if err := wsConn.ReadJSON(&ack); err != nil || ack["type"] != "subscribed" {
			t.Fatalf("iter %d subscribe ack = %+v err=%v", iterIdx, ack, err)
		}

		reqBody := []byte(`{"content":"ping"}`)
		req, err := http.NewRequest(http.MethodPost, h.baseURL+"/v1/sessions/"+string(sess.ID)+"/messages", bytes.NewReader(reqBody))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+tokenTenantA)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", fmt.Sprintf("lat-%d", iterIdx))

		postRes, err := h.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, postRes.Body)
		_ = postRes.Body.Close()
		receiptAt := time.Now()
		if postRes.StatusCode != http.StatusOK {
			t.Fatalf("iter %d POST status = %d", iterIdx, postRes.StatusCode)
		}

		var firstDelta time.Duration
		gotDelta := false
		gotCompleted := false
		for !gotCompleted {
			_ = wsConn.SetReadDeadline(time.Now().Add(3 * time.Second))
			var frame map[string]any
			if err := wsConn.ReadJSON(&frame); err != nil {
				t.Fatalf("iter %d ws read: %v", iterIdx, err)
			}
			switch frame["type"] {
			case "message.delta":
				if !gotDelta {
					firstDelta = time.Since(receiptAt)
					td, _ := frame["textDelta"].(string)
					if td == "" {
						t.Fatalf("iter %d empty textDelta in frame %+v", iterIdx, frame)
					}
					gotDelta = true
				}
			case "message.completed":
				if msg, ok := frame["message"].(map[string]any); ok && msg["role"] == "assistant" {
					gotCompleted = true
				}
			case "message.error":
				t.Fatalf("iter %d unexpected message.error: %+v", iterIdx, frame)
			}
		}
		if !gotDelta {
			t.Fatalf("iter %d completed without receiving message.delta", iterIdx)
		}
		return firstDelta
	}

	for warmup := -2; warmup < 0; warmup++ {
		_ = runSingleTurn(warmup)
	}

	const runs = 25
	samples := make([]time.Duration, runs)
	for i := range runs {
		samples[i] = runSingleTurn(i)
	}
	slices.Sort(samples)
	median := samples[runs/2]
	p95 := samples[(runs*95)/100]
	t.Logf("first-delta latency across %d runs: min=%v median=%v p95=%v max=%v", runs, samples[0], median, p95, samples[runs-1])

	if median >= 8*time.Millisecond {
		t.Fatalf("median first-delta latency = %v, want < 8ms (samples=%v)", median, samples)
	}
}
