package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yosuang/philo/server/internal/config"
	"github.com/yosuang/philo/server/internal/store/sqlite"
	"github.com/yosuang/philo/server/internal/vault"
)

func TestHealthEndpointAndSecurityHeaders(t *testing.T) {
	v, err := vault.New(bytes.Repeat([]byte{0x11}, vault.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "philo.db"), v)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{
		Handler:           newHandler(st, config.DriverSQLite),
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		_ = srv.Serve(ln)
	}()
	t.Cleanup(func() {
		_ = srv.Shutdown(context.Background())
	})

	baseURL := "http://" + ln.Addr().String()
	client := &http.Client{Timeout: 5 * time.Second}

	resp, err := client.Get(baseURL + "/v1/health")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/health status = %d, want 200", resp.StatusCode)
	}
	assertSecurityHeaders(t, resp.Header)

	var health struct {
		Status string `json:"status"`
		Driver string `json:"driver"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&health); err != nil {
		t.Fatal(err)
	}
	if health.Status != "ok" || health.Driver != config.DriverSQLite {
		t.Fatalf("unexpected health payload: %+v", health)
	}

	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodTrace} {
		req, rErr := http.NewRequest(method, baseURL+"/v1/health", nil)
		if rErr != nil {
			t.Fatal(rErr)
		}
		mResp, mErr := client.Do(req)
		if mErr != nil {
			t.Fatal(mErr)
		}
		_ = mResp.Body.Close()
		if mResp.StatusCode != http.StatusMethodNotAllowed {
			t.Fatalf("%s /v1/health status = %d, want 405", method, mResp.StatusCode)
		}
		if got := mResp.Header.Get("Allow"); got != http.MethodGet {
			t.Fatalf("%s Allow = %q, want GET", method, got)
		}
		assertSecurityHeaders(t, mResp.Header)
	}

	notFoundResp, err := client.Get(baseURL + "/v1/missing")
	if err != nil {
		t.Fatal(err)
	}
	_ = notFoundResp.Body.Close()
	if notFoundResp.StatusCode != http.StatusNotFound {
		t.Fatalf("GET /v1/missing status = %d, want 404", notFoundResp.StatusCode)
	}
	assertSecurityHeaders(t, notFoundResp.Header)
}

func TestRedactErrStripsCredentials(t *testing.T) {
	dsn := "postgres://philo:super-secret-pw@127.0.0.1:5432/philo"
	raw := errors.New("dial failed for super-secret-pw on " + dsn)
	got := redactErr(raw, dsn)
	if strings.Contains(got, "super-secret-pw") {
		t.Fatalf("redactErr leaked password: %q", got)
	}
}

func assertSecurityHeaders(t *testing.T, h http.Header) {
	t.Helper()
	want := map[string]string{
		"X-Content-Type-Options": "nosniff",
		"X-Frame-Options":        "DENY",
		"Cache-Control":          "no-store",
	}
	for k, v := range want {
		if got := h.Get(k); got != v {
			t.Fatalf("header %s = %q, want %q", k, got, v)
		}
	}
	if h.Get("Content-Security-Policy") == "" {
		t.Fatal("missing Content-Security-Policy header")
	}
}
