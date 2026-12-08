package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/yosuang/philo/server/internal/config"
	"github.com/yosuang/philo/server/internal/store"
	"github.com/yosuang/philo/server/internal/store/postgres"
	"github.com/yosuang/philo/server/internal/store/sqlite"
	"github.com/yosuang/philo/server/internal/vault"
)

func main() {
	log.SetFlags(log.LstdFlags | log.LUTC)

	cfg, err := config.FromEnv()
	if err != nil {
		log.Fatalf("config: %v", err)
	}
	if cfg.EphemeralVaultKey {
		log.Printf("warning: running with ephemeral in-memory vault key; encrypted secrets will not persist across restarts")
	}

	v, err := vault.New(cfg.VaultKey)
	if err != nil {
		log.Fatalf("vault: %v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	st, err := openStore(ctx, cfg, v)
	if err != nil {
		log.Fatalf("store: %s", redactErr(err, cfg.DatabaseURL))
	}
	defer func() {
		if cErr := st.Close(); cErr != nil {
			log.Printf("store close: %s", redactErr(cErr, cfg.DatabaseURL))
		}
	}()

	if err := st.Migrate(ctx); err != nil {
		log.Fatalf("migrate: %s", redactErr(err, cfg.DatabaseURL))
	}

	srv := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           newHandler(st, cfg.StoreDriver),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}

	errCh := make(chan error, 1)
	go func() {
		log.Printf("philo server listening addr=%s driver=%s", cfg.HTTPAddr, cfg.StoreDriver)
		if lErr := srv.ListenAndServe(); lErr != nil && !errors.Is(lErr, http.ErrServerClosed) {
			errCh <- lErr
			return
		}
		errCh <- nil
	}()

	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if sErr := srv.Shutdown(shutdownCtx); sErr != nil {
			log.Printf("http shutdown: %v", sErr)
		}
		if lErr := <-errCh; lErr != nil {
			log.Fatalf("listen: %v", lErr)
		}
	case lErr := <-errCh:
		if lErr != nil {
			log.Fatalf("listen: %v", lErr)
		}
	}
}

func openStore(ctx context.Context, cfg config.Config, v *vault.Vault) (store.Store, error) {
	switch cfg.StoreDriver {
	case config.DriverSQLite:
		return sqlite.Open(cfg.DatabaseURL, v)
	case config.DriverPostgres:
		var lastErr error
		for attempt := 1; attempt <= 30; attempt++ {
			st, err := postgres.Open(ctx, cfg.DatabaseURL, v)
			if err == nil {
				pingCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
				err = st.Ping(pingCtx)
				cancel()
				if err == nil {
					return st, nil
				}
				_ = st.Close()
			}
			lastErr = err
			log.Printf("postgres not ready (attempt %d): %s", attempt, redactErr(err, cfg.DatabaseURL))
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(time.Second):
			}
		}
		return nil, lastErr
	default:
		return nil, errors.New("unsupported store driver")
	}
}

func newHandler(st store.Store, driver string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/health", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{
				"error": map[string]string{
					"code":    "method_not_allowed",
					"message": "method not allowed",
				},
			})
			return
		}
		pingCtx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		err := st.Ping(pingCtx)
		cancel()
		if err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{
				"status": "unavailable",
				"driver": driver,
			})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{
			"status": "ok",
			"driver": driver,
		})
	})

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		setSecurityHeaders(w)
		if r.URL.Path != "/v1/health" {
			writeJSON(w, http.StatusNotFound, map[string]any{
				"error": map[string]string{
					"code":    "not_found",
					"message": "route not found",
				},
			})
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func setSecurityHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
	h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func redactErr(err error, dbURL string) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	if dbURL != "" {
		msg = strings.ReplaceAll(msg, dbURL, "[redacted-dsn]")
		if parsed, pErr := url.Parse(dbURL); pErr == nil && parsed.User != nil {
			if pw, ok := parsed.User.Password(); ok && pw != "" {
				msg = strings.ReplaceAll(msg, pw, "[redacted]")
			}
		}
	}
	lower := strings.ToLower(msg)
	if strings.Contains(lower, "password") || strings.Contains(lower, "secret") || strings.Contains(lower, "vault") {
		return "database operation failed"
	}
	return msg
}
