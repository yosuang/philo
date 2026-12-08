package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/yosuang/philo/server/internal/auth"
	"github.com/yosuang/philo/server/internal/domain"
	"github.com/yosuang/philo/server/internal/hands"
	"github.com/yosuang/philo/server/internal/hub"
	"github.com/yosuang/philo/server/internal/llm"
	"github.com/yosuang/philo/server/internal/memory"
	"github.com/yosuang/philo/server/internal/runtime"
	"github.com/yosuang/philo/server/internal/store"
)

const DefaultMaxBodyBytes = 4 << 20

type principalContextKey struct{}

type Dependencies struct {
	Store       store.Store
	StoreDriver string
	Auth        auth.Authenticator
	Hub         *hub.Hub
	LLMClient   *llm.Client
	RoleRouter  *llm.RoleRouter
	Hands       *hands.Registry
	Memory      *memory.Engine
	Runtime     *runtime.Runtime
}

type Options struct {
	AllowedOrigins  []string
	MaxBodyBytes    int64
	RateLimitPerSec float64
	RateLimitBurst  int
}

type Server struct {
	store          store.Store
	storeDriver    string
	authn          auth.Authenticator
	hub            *hub.Hub
	llmClient      *llm.Client
	router         *llm.RoleRouter
	hands          *hands.Registry
	memory         *memory.Engine
	runtime        *runtime.Runtime
	allowedOrigins map[string]struct{}
	maxBodyBytes   int64
	limiter        *RateLimiter
	mux            *http.ServeMux
}

func NewServer(deps Dependencies, opts Options) *Server {
	allowed := make(map[string]struct{}, len(opts.AllowedOrigins))
	for _, raw := range opts.AllowedOrigins {
		origin := strings.TrimSpace(raw)
		if origin != "" && origin != "*" {
			allowed[origin] = struct{}{}
		}
	}
	maxBody := opts.MaxBodyBytes
	if maxBody <= 0 {
		maxBody = DefaultMaxBodyBytes
	}
	handsReg := deps.Hands
	if handsReg == nil {
		handsReg = hands.NewDefaultRegistry()
	}

	s := &Server{
		store:          deps.Store,
		storeDriver:    deps.StoreDriver,
		authn:          deps.Auth,
		hub:            deps.Hub,
		llmClient:      deps.LLMClient,
		router:         deps.RoleRouter,
		hands:          handsReg,
		memory:         deps.Memory,
		runtime:        deps.Runtime,
		allowedOrigins: allowed,
		maxBodyBytes:   maxBody,
		limiter:        NewRateLimiter(opts.RateLimitPerSec, opts.RateLimitBurst),
		mux:            http.NewServeMux(),
	}
	s.registerRoutes()
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	setSecurityHeaders(w)

	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin != "" || len(s.allowedOrigins) > 0 {
		w.Header().Add("Vary", "Origin")
	}
	if origin != "" {
		if _, ok := s.allowedOrigins[origin]; !ok {
			writeError(w, http.StatusForbidden, "forbidden_origin", "origin is not allowed")
			return
		}
		w.Header().Set("Access-Control-Allow-Origin", origin)
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, Idempotency-Key")
		w.Header().Set("Access-Control-Max-Age", "600")
	}

	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	if hasCredentialQueryParam(r.URL.RawQuery) {
		writeError(w, http.StatusBadRequest, "invalid_request", "credentials must not be passed in query parameters")
		return
	}

	if r.URL.Path == "/v1/health" {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
			return
		}
		if !s.limiter.Allow("ip:"+clientIP(r), time.Now()) {
			w.Header().Set("Retry-After", "1")
			writeError(w, http.StatusTooManyRequests, "rate_limited", "rate limit exceeded")
			return
		}
		s.handleHealth(w, r)
		return
	}

	if !isAllowedMethod(r.Method) {
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
		return
	}

	principal, err := s.authn.Authenticate(r.Header.Get("Authorization"))
	if err != nil {
		if !s.limiter.Allow("unauth:"+clientIP(r), time.Now()) {
			w.Header().Set("Retry-After", "1")
			writeError(w, http.StatusTooManyRequests, "rate_limited", "rate limit exceeded")
			return
		}
		w.Header().Set("WWW-Authenticate", "Bearer")
		writeError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}

	rateKey := "actor:" + string(principal.OwnerID) + ":" + string(principal.ActorID)
	if !s.limiter.Allow(rateKey, time.Now()) {
		w.Header().Set("Retry-After", "1")
		writeError(w, http.StatusTooManyRequests, "rate_limited", "rate limit exceeded")
		return
	}

	if r.Body != nil && r.URL.Path != "/v1/events" {
		r.Body = http.MaxBytesReader(w, r.Body, s.maxBodyBytes)
	}

	ctx := context.WithValue(r.Context(), principalContextKey{}, principal)
	s.mux.ServeHTTP(w, r.WithContext(ctx))
}

func (s *Server) registerRoutes() {
	s.mux.HandleFunc("PUT /v1/secrets/{id}", s.handlePutSecret)
	s.mux.HandleFunc("DELETE /v1/secrets/{id}", s.handleDeleteSecret)

	s.mux.HandleFunc("GET /v1/model-endpoints", s.handleListModelEndpoints)
	s.mux.HandleFunc("POST /v1/model-endpoints", s.handleCreateModelEndpoint)
	s.mux.HandleFunc("PUT /v1/model-endpoints/{id}", s.handlePutModelEndpoint)
	s.mux.HandleFunc("DELETE /v1/model-endpoints/{id}", s.handleDeleteModelEndpoint)
	s.mux.HandleFunc("GET /v1/model-endpoints/{id}/models", s.handleListEndpointModels)

	s.mux.HandleFunc("GET /v1/role-bindings", s.handleGetRoleBindings)
	s.mux.HandleFunc("PUT /v1/role-bindings/{role}", s.handlePutRoleBinding)

	s.mux.HandleFunc("GET /v1/hands", s.handleGetHands)

	s.mux.HandleFunc("GET /v1/agents", s.handleListAgents)
	s.mux.HandleFunc("POST /v1/agents", s.handleCreateAgent)
	s.mux.HandleFunc("GET /v1/agents/{id}", s.handleGetAgent)
	s.mux.HandleFunc("PATCH /v1/agents/{id}", s.handlePatchAgent)

	s.mux.HandleFunc("POST /v1/agents/{id}/conversation", s.handleOpenDefaultConversation)
	s.mux.HandleFunc("GET /v1/agents/{id}/conversation", s.handleOpenDefaultConversation)
	s.mux.HandleFunc("POST /v1/agents/{id}/sessions", s.handleCreateSession)

	s.mux.HandleFunc("GET /v1/sessions/{id}", s.handleGetSession)
	s.mux.HandleFunc("POST /v1/sessions/{id}/messages", s.handlePostMessage)
	s.mux.HandleFunc("GET /v1/sessions/{id}/messages", s.handleListMessages)
	s.mux.HandleFunc("GET /v1/sessions/{id}/snapshot", s.handleGetSessionSnapshot)
	s.mux.HandleFunc("GET /v1/sessions/{id}/events", s.handleListSessionEvents)
	s.mux.HandleFunc("GET /v1/sessions/{id}/business-events", s.handleListSessionEvents)
	s.mux.HandleFunc("POST /v1/sessions/{id}/cancel", s.handleCancelSession)
	s.mux.HandleFunc("POST /v1/sessions/{id}/compact", s.handleCompactSession)

	s.mux.HandleFunc("GET /v1/sessions/{id}/approvals", s.handleListSessionApprovals)
	s.mux.HandleFunc("POST /v1/approvals/{id}/decision", s.handleDecideApproval)
	s.mux.HandleFunc("POST /v1/approvals/{id}/replace", s.handleReplaceApproval)

	s.mux.HandleFunc("GET /v1/sessions/{id}/hand-tasks", s.handleListSessionHandTasks)

	s.mux.HandleFunc("GET /v1/sessions/{id}/timers", s.handleListSessionTimers)
	s.mux.HandleFunc("POST /v1/sessions/{id}/timers", s.handleCreateSessionTimer)
	s.mux.HandleFunc("DELETE /v1/timers/{id}", s.handleDeleteTimer)

	s.mux.HandleFunc("GET /v1/agents/{id}/memories", s.handleGetAgentMemories)
	s.mux.HandleFunc("PUT /v1/agents/{id}/memories", s.handlePutAgentMemory)
	s.mux.HandleFunc("DELETE /v1/agents/{id}/memories", s.handleDeleteAgentMemory)
	s.mux.HandleFunc("POST /v1/agents/{id}/memories/search", s.handleSearchAgentMemories)
	s.mux.HandleFunc("POST /v1/agents/{id}/memories/consolidate", s.handleConsolidateAgentMemories)

	s.mux.HandleFunc("GET /v1/events", s.handleWebSocketEvents)

	s.mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "not_found", "route not found")
	})
}

func principalFromContext(ctx context.Context) auth.Principal {
	p, _ := ctx.Value(principalContextKey{}).(auth.Principal)
	return p
}

func setSecurityHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
	h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
}

func isAllowedMethod(m string) bool {
	switch m {
	case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions:
		return true
	default:
		return false
	}
}

func hasCredentialQueryParam(rawQuery string) bool {
	if rawQuery == "" {
		return false
	}
	for _, pair := range strings.Split(rawQuery, "&") {
		if pair == "" {
			continue
		}
		key := pair
		if eq := strings.IndexByte(pair, '='); eq >= 0 {
			key = pair[:eq]
		}
		switch strings.ToLower(strings.TrimSpace(key)) {
		case "token", "access_token", "api_key", "apikey", "authorization", "secret", "bearer":
			return true
		}
	}
	return false
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil && host != "" {
		return host
	}
	if r.RemoteAddr != "" {
		return r.RemoteAddr
	}
	return "unknown"
}

func decodeJSONBody(w http.ResponseWriter, r *http.Request, dst any) bool {
	if r.Body == nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "request body is required")
		return false
	}
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "payload_too_large", "request body exceeds size limit")
			return false
		}
		writeError(w, http.StatusBadRequest, "invalid_json", "invalid JSON request body")
		return false
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "invalid_json", "unexpected trailing JSON tokens")
		return false
	}
	return true
}

func decodeOptionalJSONBody(w http.ResponseWriter, r *http.Request, dst any) bool {
	if r.Body == nil {
		return true
	}
	data, err := io.ReadAll(r.Body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "payload_too_large", "request body exceeds size limit")
			return false
		}
		writeError(w, http.StatusBadRequest, "invalid_json", "failed to read request body")
		return false
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return true
	}
	dec := json.NewDecoder(strings.NewReader(string(data)))
	if err := dec.Decode(dst); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "invalid JSON request body")
		return false
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "invalid_json", "unexpected trailing JSON tokens")
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]any{
		"error": map[string]string{
			"code":    code,
			"message": message,
		},
	})
}

func writeDomainError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, domain.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "resource not found")
	case errors.Is(err, domain.ErrForbidden):
		writeError(w, http.StatusForbidden, "forbidden", "operation forbidden")
	case errors.Is(err, domain.ErrIdempotencyConflict):
		writeError(w, http.StatusConflict, "idempotency_conflict", "idempotency key reused with different payload")
	case errors.Is(err, domain.ErrInvalidTransition):
		writeError(w, http.StatusConflict, "invalid_transition", "invalid state transition")
	case errors.Is(err, domain.ErrLeaseHeld):
		writeError(w, http.StatusConflict, "lease_held", "session lease is currently held")
	case errors.Is(err, domain.ErrConflict):
		writeError(w, http.StatusConflict, "conflict", "resource conflict")
	case errors.Is(err, domain.ErrInvalidInput):
		writeError(w, http.StatusBadRequest, "invalid_request", safeInvalidInputMessage(err))
	default:
		writeError(w, http.StatusInternalServerError, "internal_error", "internal server error")
	}
}

func safeInvalidInputMessage(err error) string {
	if err == nil {
		return "invalid input"
	}
	msg := err.Error()
	msg = strings.TrimPrefix(msg, fmt.Sprintf("%s: ", domain.ErrInvalidInput.Error()))
	lower := strings.ToLower(msg)
	for _, kw := range []string{"sql", "sqlite", "postgres", "pgx", "password", "secret", "vault", "syntax"} {
		if strings.Contains(lower, kw) {
			return "invalid request parameters"
		}
	}
	if strings.TrimSpace(msg) == "" {
		return "invalid request parameters"
	}
	return msg
}
