package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/labstack/echo/v5/middleware"

	"github.com/yosuang/philo/server/internal/auth"
	"github.com/yosuang/philo/server/internal/domain"
	"github.com/yosuang/philo/server/internal/events"
	"github.com/yosuang/philo/server/internal/runtime"
	"github.com/yosuang/philo/server/internal/telemetry"
	"github.com/yosuang/philo/server/pkg/protocol"
)

const DefaultMaxBodyBytes = 4 << 20

type principalContextKey struct{}

var _ ServerInterface = (*Server)(nil)

type Dependencies struct {
	Service     *runtime.Service
	StoreDriver string
	Auth        auth.Authenticator
	Hub         *events.Hub
	Draining    *atomic.Bool
	Logger      *slog.Logger
}

type Options struct {
	AllowedOrigins  []string
	MaxBodyBytes    int64
	RateLimitPerSec float64
	RateLimitBurst  int
}

type Server struct {
	echo           *echo.Echo
	service        *runtime.Service
	storeDriver    string
	authn          auth.Authenticator
	hub            *events.Hub
	draining       *atomic.Bool
	logger         *slog.Logger
	allowedOrigins map[string]struct{}
	maxBodyBytes   int64
	limiter        *RateLimiter
}

func New(deps Dependencies, opts Options) *Server {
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
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}

	e := echo.New()
	e.Logger = logger

	s := &Server{
		echo:           e,
		service:        deps.Service,
		storeDriver:    deps.StoreDriver,
		authn:          deps.Auth,
		hub:            deps.Hub,
		draining:       deps.Draining,
		logger:         logger,
		allowedOrigins: allowed,
		maxBodyBytes:   maxBody,
		limiter:        NewRateLimiter(opts.RateLimitPerSec, opts.RateLimitBurst),
	}

	e.HTTPErrorHandler = s.httpErrorHandler
	e.Use(middleware.RequestID())
	e.Use(s.telemetryWideEventMiddleware)
	e.Use(middleware.Recover())
	e.Use(s.securityAndAccessMiddleware)

	e.GET("/livez", s.handleLivez)
	e.GET("/readyz", s.handleReadyz)
	e.GET("/openapi.yaml", s.handleOpenAPISpec)

	RegisterHandlers(e, s)

	return s
}

func (s *Server) Handler() http.Handler {
	return s.echo
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.echo.ServeHTTP(w, r)
}

func (s *Server) httpErrorHandler(c *echo.Context, err error) {
	if c.Response().Header().Get("X-Content-Type-Options") == "" {
		setSecurityHeaders(c.Response())
	}
	if resp, uErr := echo.UnwrapResponse(c.Response()); uErr == nil && resp.Committed {
		return
	}
	var sc echo.HTTPStatusCoder
	if errors.As(err, &sc) {
		switch sc.StatusCode() {
		case http.StatusNotFound:
			_ = writeError(c, http.StatusNotFound, protocol.CodeNotFound, "route not found")
			return
		case http.StatusMethodNotAllowed:
			_ = writeError(c, http.StatusMethodNotAllowed, protocol.CodeMethodNotAllowed, "method not allowed")
			return
		case http.StatusRequestEntityTooLarge:
			_ = writeError(c, http.StatusRequestEntityTooLarge, protocol.CodePayloadTooLarge, "request body exceeds size limit")
			return
		}
	}
	_ = writeError(c, http.StatusInternalServerError, protocol.CodeInternalError, "internal server error")
}

func (s *Server) securityAndAccessMiddleware(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c *echo.Context) error {
		w := c.Response()
		r := c.Request()
		setSecurityHeaders(w)

		origin := strings.TrimSpace(r.Header.Get("Origin"))
		if origin != "" || len(s.allowedOrigins) > 0 {
			w.Header().Add("Vary", "Origin")
		}
		if origin != "" {
			if _, ok := s.allowedOrigins[origin]; !ok {
				return writeError(c, http.StatusForbidden, protocol.CodeForbiddenOrigin, "origin is not allowed")
			}
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, Idempotency-Key")
			w.Header().Set("Access-Control-Max-Age", "600")
		}

		if r.Method == http.MethodOptions {
			return c.NoContent(http.StatusNoContent)
		}

		if hasCredentialQueryParam(r.URL.RawQuery) {
			return writeError(c, http.StatusBadRequest, protocol.CodeInvalidRequest, "credentials must not be passed in query parameters")
		}

		if isPublicRoute(r.URL.Path) {
			if r.Method != http.MethodGet {
				w.Header().Set("Allow", http.MethodGet)
				return writeError(c, http.StatusMethodNotAllowed, protocol.CodeMethodNotAllowed, "method not allowed")
			}
			if !s.limiter.Allow("ip:"+clientIP(r), time.Now()) {
				w.Header().Set("Retry-After", "1")
				return writeError(c, http.StatusTooManyRequests, protocol.CodeRateLimited, "rate limit exceeded")
			}
			return next(c)
		}

		if !isAllowedMethod(r.Method) {
			return writeError(c, http.StatusMethodNotAllowed, protocol.CodeMethodNotAllowed, "method not allowed")
		}

		principal, err := s.authn.Authenticate(r.Header.Get("Authorization"))
		if err != nil {
			if !s.limiter.Allow("unauth:"+clientIP(r), time.Now()) {
				w.Header().Set("Retry-After", "1")
				return writeError(c, http.StatusTooManyRequests, protocol.CodeRateLimited, "rate limit exceeded")
			}
			w.Header().Set("WWW-Authenticate", "Bearer")
			return writeError(c, http.StatusUnauthorized, protocol.CodeUnauthorized, "authentication required")
		}

		rateKey := "actor:" + string(principal.OwnerID) + ":" + string(principal.ActorID)
		if !s.limiter.Allow(rateKey, time.Now()) {
			w.Header().Set("Retry-After", "1")
			return writeError(c, http.StatusTooManyRequests, protocol.CodeRateLimited, "rate limit exceeded")
		}

		if r.Body != nil && r.URL.Path != "/v1/events" {
			r.Body = http.MaxBytesReader(w, r.Body, s.maxBodyBytes)
		}

		ctx := context.WithValue(r.Context(), principalContextKey{}, principal)
		ctx = telemetry.WithActorInfo(ctx, telemetry.ActorInfo{
			OwnerID: string(principal.OwnerID),
			ActorID: string(principal.ActorID),
		})
		c.SetRequest(r.WithContext(ctx))
		return next(c)
	}
}

func isPublicRoute(path string) bool {
	return path == "/v1/health" || path == "/livez" || path == "/readyz" || path == "/openapi.yaml"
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

func decodeJSONBody(c *echo.Context, dst any) (bool, error) {
	r := c.Request()
	if r.Body == nil {
		return false, writeError(c, http.StatusBadRequest, protocol.CodeInvalidJSON, "request body is required")
	}
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return false, writeError(c, http.StatusRequestEntityTooLarge, protocol.CodePayloadTooLarge, "request body exceeds size limit")
		}
		return false, writeError(c, http.StatusBadRequest, protocol.CodeInvalidJSON, "invalid JSON request body")
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return false, writeError(c, http.StatusBadRequest, protocol.CodeInvalidJSON, "unexpected trailing JSON tokens")
	}
	return true, nil
}

func decodeOptionalJSONBody(c *echo.Context, dst any) (bool, error) {
	r := c.Request()
	if r.Body == nil {
		return true, nil
	}
	data, err := io.ReadAll(r.Body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return false, writeError(c, http.StatusRequestEntityTooLarge, protocol.CodePayloadTooLarge, "request body exceeds size limit")
		}
		return false, writeError(c, http.StatusBadRequest, protocol.CodeInvalidJSON, "failed to read request body")
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return true, nil
	}
	dec := json.NewDecoder(strings.NewReader(string(data)))
	if err := dec.Decode(dst); err != nil {
		return false, writeError(c, http.StatusBadRequest, protocol.CodeInvalidJSON, "invalid JSON request body")
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return false, writeError(c, http.StatusBadRequest, protocol.CodeInvalidJSON, "unexpected trailing JSON tokens")
	}
	return true, nil
}

func writeError(c *echo.Context, status int, code, message string) error {
	return c.JSON(status, protocol.NewErrorResponse(code, message))
}

func writeDomainError(c *echo.Context, err error) error {
	if wide := telemetry.RequestWideEventFromContext(c.Request().Context()); wide != nil {
		wide.RecordError("handler", err)
	}
	switch {
	case errors.Is(err, domain.ErrNotFound):
		return writeError(c, http.StatusNotFound, protocol.CodeNotFound, "resource not found")
	case errors.Is(err, domain.ErrForbidden):
		return writeError(c, http.StatusForbidden, protocol.CodeForbidden, "operation forbidden")
	case errors.Is(err, domain.ErrIdempotencyConflict):
		return writeError(c, http.StatusConflict, protocol.CodeIdempotencyConflict, "idempotency key reused with different payload")
	case errors.Is(err, domain.ErrInvalidTransition):
		return writeError(c, http.StatusConflict, protocol.CodeInvalidTransition, "invalid state transition")
	case errors.Is(err, domain.ErrLeaseHeld):
		return writeError(c, http.StatusConflict, protocol.CodeLeaseHeld, "session lease is currently held")
	case errors.Is(err, domain.ErrConflict):
		return writeError(c, http.StatusConflict, protocol.CodeConflict, "resource conflict")
	case errors.Is(err, domain.ErrInvalidInput):
		return writeError(c, http.StatusBadRequest, protocol.CodeInvalidRequest, safeInvalidInputMessage(err))
	case errors.Is(err, runtime.ErrUpstreamError):
		return writeError(c, http.StatusBadGateway, "upstream_error", "failed to discover models from endpoint")
	case errors.Is(err, runtime.ErrServiceUnavailable):
		return writeError(c, http.StatusServiceUnavailable, protocol.CodeUnavailable, safeUnavailableMessage(err))
	default:
		return writeError(c, http.StatusInternalServerError, protocol.CodeInternalError, "internal server error")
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

func safeUnavailableMessage(err error) string {
	if err == nil {
		return "service unavailable"
	}
	msg := strings.TrimPrefix(err.Error(), fmt.Sprintf("%s: ", runtime.ErrServiceUnavailable.Error()))
	if strings.TrimSpace(msg) == "" {
		return "service unavailable"
	}
	return msg
}
