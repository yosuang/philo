package telemetry

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"
)

func TestLoggerRedactsSecretsAndInjectsContext(t *testing.T) {
	var buf bytes.Buffer
	logger, err := NewLogger(LoggerOptions{
		Writer: &buf,
		Level:  "debug",
		Format: "json",
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx := WithTraceInfo(context.Background(), TraceInfo{
		TraceID:   "trace-abc",
		SpanID:    "span-123",
		RequestID: "req-999",
	})
	ctx = WithActorInfo(ctx, ActorInfo{OwnerID: "owner-1", ActorID: "actor-1"})

	logger.InfoContext(ctx, "test.event",
		slog.String("authorization", "Bearer super-secret"),
		slog.String("api_key", "sk-live-secret"),
		slog.String("dsn_err", "dial postgres://philo:pw12345@127.0.0.1:5432/philo failed"),
		slog.String("safe", "visible"),
	)

	var decoded map[string]any
	if err := json.Unmarshal(buf.Bytes(), &decoded); err != nil {
		t.Fatalf("unmarshal log: %v (%s)", err, buf.String())
	}
	if decoded["trace_id"] != "trace-abc" || decoded["request_id"] != "req-999" || decoded["owner.id"] != "owner-1" {
		t.Fatalf("missing context fields: %#v", decoded)
	}
	if decoded["authorization"] != redactedPlaceholder || decoded["api_key"] != redactedPlaceholder {
		t.Fatalf("sensitive fields not redacted: %#v", decoded)
	}
	if strings.Contains(buf.String(), "pw12345") || strings.Contains(buf.String(), "super-secret") {
		t.Fatalf("secret leaked in log output: %s", buf.String())
	}
	if decoded["safe"] != "visible" {
		t.Fatalf("safe field corrupted: %#v", decoded)
	}
}

func TestRedactErrorStripsCredentials(t *testing.T) {
	dsn := "postgres://philo:super-secret-pw@127.0.0.1:5432/philo"
	raw := errors.New("dial failed for super-secret-pw on " + dsn)
	got := RedactError(raw, dsn)
	if strings.Contains(got, "super-secret-pw") {
		t.Fatalf("RedactError leaked password: %q", got)
	}
}

func TestParseLogLevelRejectsUnknown(t *testing.T) {
	if _, err := ParseLogLevel("verbose"); err == nil {
		t.Fatal("expected error for unsupported log level")
	}
}
