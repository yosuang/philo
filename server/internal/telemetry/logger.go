package telemetry

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"strings"
	"sync"
)

const redactedPlaceholder = "[REDACTED]"

type LoggerOptions struct {
	Writer io.Writer
	Level  string
	Format string
}

type TraceInfo struct {
	TraceID   string
	SpanID    string
	RequestID string
}

type ActorInfo struct {
	OwnerID string
	ActorID string
}

type SessionInfo struct {
	SessionID string
	RunID     string
}

type traceCtxKey struct{}
type actorCtxKey struct{}
type sessionCtxKey struct{}
type wideEventCtxKey struct{}

type RequestWideEvent struct {
	mu             sync.Mutex
	attrs          []slog.Attr
	markedCanceled bool
	errOp          string
	recordedErr    error
}

func WithRequestWideEvent(ctx context.Context) (context.Context, *RequestWideEvent) {
	ev := &RequestWideEvent{}
	return context.WithValue(ctx, wideEventCtxKey{}, ev), ev
}

func RequestWideEventFromContext(ctx context.Context) *RequestWideEvent {
	if ctx == nil {
		return nil
	}
	ev, _ := ctx.Value(wideEventCtxKey{}).(*RequestWideEvent)
	return ev
}

func (e *RequestWideEvent) AddAttrs(attrs ...slog.Attr) {
	if e == nil || len(attrs) == 0 {
		return
	}
	e.mu.Lock()
	e.attrs = append(e.attrs, attrs...)
	e.mu.Unlock()
}

func (e *RequestWideEvent) RecordError(op string, err error) {
	if e == nil {
		return
	}
	e.mu.Lock()
	e.errOp = op
	e.recordedErr = err
	e.mu.Unlock()
}

func (e *RequestWideEvent) MarkCanceled() {
	if e == nil {
		return
	}
	e.mu.Lock()
	e.markedCanceled = true
	e.mu.Unlock()
}

func (e *RequestWideEvent) Snapshot() ([]slog.Attr, bool, string, error) {
	if e == nil {
		return nil, false, "", nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	copied := append([]slog.Attr(nil), e.attrs...)
	return copied, e.markedCanceled, e.errOp, e.recordedErr
}

func WithTraceInfo(ctx context.Context, info TraceInfo) context.Context {
	return context.WithValue(ctx, traceCtxKey{}, info)
}

func TraceInfoFromContext(ctx context.Context) TraceInfo {
	if ctx == nil {
		return TraceInfo{}
	}
	info, _ := ctx.Value(traceCtxKey{}).(TraceInfo)
	return info
}

func TraceIDFromContext(ctx context.Context) string {
	return TraceInfoFromContext(ctx).TraceID
}

func WithActorInfo(ctx context.Context, info ActorInfo) context.Context {
	return context.WithValue(ctx, actorCtxKey{}, info)
}

func WithSessionInfo(ctx context.Context, info SessionInfo) context.Context {
	return context.WithValue(ctx, sessionCtxKey{}, info)
}

func NewTraceID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func NewSpanID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func ParseLogLevel(raw string) (slog.Level, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "info":
		return slog.LevelInfo, nil
	case "debug":
		return slog.LevelDebug, nil
	case "warn", "warning":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	default:
		return slog.LevelInfo, fmt.Errorf("unsupported log level %q (want debug, info, warn, or error)", raw)
	}
}

func ResolveLogFormat(raw string, out io.Writer) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "text":
		return "text"
	case "auto":
		if isTerminalWriter(out) {
			return "text"
		}
		return "json"
	default:
		return "json"
	}
}

func isTerminalWriter(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok || f == nil {
		return false
	}
	st, err := f.Stat()
	if err != nil {
		return false
	}
	return (st.Mode() & os.ModeCharDevice) != 0
}

func NewLogger(opts LoggerOptions) (*slog.Logger, error) {
	out := opts.Writer
	if out == nil {
		out = os.Stdout
	}
	lvl, err := ParseLogLevel(opts.Level)
	if err != nil {
		return nil, err
	}
	handlerOpts := &slog.HandlerOptions{Level: lvl}
	var base slog.Handler
	if ResolveLogFormat(opts.Format, out) == "text" {
		base = slog.NewTextHandler(out, handlerOpts)
	} else {
		base = slog.NewJSONHandler(out, handlerOpts)
	}
	return slog.New(&contextHandler{next: &redactingHandler{next: base}}), nil
}

func RedactError(err error, sensitiveValues ...string) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	for _, raw := range sensitiveValues {
		if raw == "" {
			continue
		}
		msg = strings.ReplaceAll(msg, raw, redactedPlaceholder)
		if parsed, pErr := url.Parse(raw); pErr == nil && parsed.User != nil {
			if pw, ok := parsed.User.Password(); ok && pw != "" {
				msg = strings.ReplaceAll(msg, pw, redactedPlaceholder)
			}
		}
	}
	msg = redactEmbeddedURLs(msg)
	lower := strings.ToLower(msg)
	if strings.Contains(lower, "password") || strings.Contains(lower, "secret") || strings.Contains(lower, "vault") {
		return "operation failed (details redacted)"
	}
	return msg
}

type contextHandler struct {
	next slog.Handler
}

func (h *contextHandler) Enabled(ctx context.Context, lvl slog.Level) bool {
	return h.next.Enabled(ctx, lvl)
}

func (h *contextHandler) Handle(ctx context.Context, r slog.Record) error {
	if ctx != nil {
		if t := TraceInfoFromContext(ctx); t.TraceID != "" || t.SpanID != "" || t.RequestID != "" {
			if t.TraceID != "" {
				r.AddAttrs(slog.String("trace_id", t.TraceID))
			}
			if t.SpanID != "" {
				r.AddAttrs(slog.String("span_id", t.SpanID))
			}
			if t.RequestID != "" {
				r.AddAttrs(slog.String("request_id", t.RequestID))
			}
		}
		if a, ok := ctx.Value(actorCtxKey{}).(ActorInfo); ok {
			if a.OwnerID != "" {
				r.AddAttrs(slog.String("owner.id", a.OwnerID))
			}
			if a.ActorID != "" {
				r.AddAttrs(slog.String("actor.id", a.ActorID))
			}
		}
		if s, ok := ctx.Value(sessionCtxKey{}).(SessionInfo); ok {
			if s.SessionID != "" {
				r.AddAttrs(slog.String("session.id", s.SessionID))
			}
			if s.RunID != "" {
				r.AddAttrs(slog.String("run.id", s.RunID))
			}
		}
	}
	return h.next.Handle(ctx, r)
}

func (h *contextHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &contextHandler{next: h.next.WithAttrs(attrs)}
}

func (h *contextHandler) WithGroup(name string) slog.Handler {
	return &contextHandler{next: h.next.WithGroup(name)}
}

type redactingHandler struct {
	next slog.Handler
}

func (h *redactingHandler) Enabled(ctx context.Context, lvl slog.Level) bool {
	return h.next.Enabled(ctx, lvl)
}

func (h *redactingHandler) Handle(ctx context.Context, r slog.Record) error {
	clean := slog.NewRecord(r.Time, r.Level, r.Message, r.PC)
	r.Attrs(func(a slog.Attr) bool {
		clean.AddAttrs(redactAttr(a))
		return true
	})
	return h.next.Handle(ctx, clean)
}

func (h *redactingHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	redacted := make([]slog.Attr, len(attrs))
	for i, a := range attrs {
		redacted[i] = redactAttr(a)
	}
	return &redactingHandler{next: h.next.WithAttrs(redacted)}
}

func (h *redactingHandler) WithGroup(name string) slog.Handler {
	return &redactingHandler{next: h.next.WithGroup(name)}
}

func redactAttr(a slog.Attr) slog.Attr {
	if isSensitiveKey(a.Key) {
		return slog.String(a.Key, redactedPlaceholder)
	}
	switch a.Value.Kind() {
	case slog.KindString:
		return slog.String(a.Key, redactEmbeddedURLs(a.Value.String()))
	case slog.KindGroup:
		group := a.Value.Group()
		out := make([]slog.Attr, len(group))
		for i, ga := range group {
			out[i] = redactAttr(ga)
		}
		return slog.Attr{Key: a.Key, Value: slog.GroupValue(out...)}
	default:
		return a
	}
}

func isSensitiveKey(key string) bool {
	k := strings.ToLower(strings.TrimSpace(key))
	for _, token := range []string{
		"password", "passwd", "secret", "token", "authorization",
		"api_key", "apikey", "vault_key", "credentials", "cookie",
	} {
		if strings.Contains(k, token) {
			return true
		}
	}
	return false
}

func redactEmbeddedURLs(s string) string {
	if !strings.Contains(s, "://") || !strings.Contains(s, "@") {
		return s
	}
	fields := strings.Fields(s)
	changed := false
	for i, f := range fields {
		trimmed := strings.Trim(f, `"'(),;`)
		if !strings.Contains(trimmed, "://") || !strings.Contains(trimmed, "@") {
			continue
		}
		parsed, err := url.Parse(trimmed)
		if err != nil || parsed.User == nil {
			continue
		}
		if _, hasPass := parsed.User.Password(); !hasPass {
			continue
		}
		parsed.User = url.UserPassword(parsed.User.Username(), redactedPlaceholder)
		fields[i] = strings.Replace(f, trimmed, parsed.String(), 1)
		changed = true
	}
	if !changed {
		return s
	}
	return strings.Join(fields, " ")
}
