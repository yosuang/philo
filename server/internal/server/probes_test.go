package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/yosuang/philo/server/internal/auth"
	"github.com/yosuang/philo/server/internal/config"
	"github.com/yosuang/philo/server/internal/events"
	"github.com/yosuang/philo/server/internal/runtime"
	"github.com/yosuang/philo/server/internal/server"
	"github.com/yosuang/philo/server/internal/store"
	"github.com/yosuang/philo/server/internal/vault"
)

func TestProbesAndOpenAPISpec(t *testing.T) {
	v, err := vault.New(bytes.Repeat([]byte{0x33}, vault.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(context.Background(), config.DatabaseConfig{
		Driver:      config.DriverSQLite,
		DSN:         filepath.Join(t.TempDir(), "probes.db"),
		AutoMigrate: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	var draining atomic.Bool
	svc := runtime.NewService(runtime.ServiceDependencies{
		Store:   st,
		Secrets: runtime.NewSecretBox(st, v),
		Hub:     events.NewHub(nil, nil),
	})
	srv := server.New(server.Dependencies{
		Service:     svc,
		StoreDriver: config.DriverSQLite,
		Auth:        auth.New(nil),
		Draining:    &draining,
	}, server.Options{})

	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/livez", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /livez = %d, want 200", rec.Code)
	}

	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /readyz = %d, want 200", rec.Code)
	}

	draining.Store(true)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("GET /readyz while draining = %d, want 503", rec.Code)
	}
	var readyBody map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &readyBody); err != nil || readyBody["status"] != "draining" {
		t.Fatalf("unexpected draining body: %s", rec.Body.String())
	}

	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/openapi.yaml", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "openapi: 3.0.3") {
		t.Fatalf("GET /openapi.yaml = %d body=%q", rec.Code, rec.Body.String())
	}
}
