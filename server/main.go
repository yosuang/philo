package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/yosuang/philo/server/internal/auth"
	"github.com/yosuang/philo/server/internal/config"
	"github.com/yosuang/philo/server/internal/hands"
	"github.com/yosuang/philo/server/internal/httpapi"
	"github.com/yosuang/philo/server/internal/hub"
	"github.com/yosuang/philo/server/internal/llm"
	"github.com/yosuang/philo/server/internal/memory"
	"github.com/yosuang/philo/server/internal/policy"
	"github.com/yosuang/philo/server/internal/runtime"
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

	handler, rt := buildApp(st, cfg)
	rt.Start(ctx)
	defer rt.Wait()

	srv := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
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
		stop()
		if lErr != nil {
			log.Fatalf("listen: %v", lErr)
		}
	}
}

func buildApp(st store.Store, cfg config.Config) (http.Handler, *runtime.Runtime) {
	wsHub := hub.New(cfg.AllowedOrigins)
	llmClient := llm.NewClient(nil, st.GetSecret)
	resolver := runtime.ResolveRoleBinding(st)
	router := llm.NewRoleRouter(llmClient, resolver)
	gate := policy.NewGate(nil)
	handsReg := hands.NewDefaultRegistry()
	emb, rer, sum := runtime.NewMemoryAdapters(router, resolver)
	memEngine := memory.NewEngine(st, emb, rer, sum)

	workspaceBase := filepath.Join(os.TempDir(), "philo-workspaces")
	if strings.TrimSpace(cfg.DataDir) != "" {
		workspaceBase = filepath.Join(cfg.DataDir, "workspaces")
	}

	rt := runtime.New(runtime.Dependencies{
		Store:      st,
		LLMClient:  llmClient,
		RoleRouter: router,
		Hands:      handsReg,
		Gate:       gate,
		Memory:     memEngine,
		Hub:        wsHub,
	}, runtime.Config{
		WorkspaceBaseDir: workspaceBase,
	})

	apiSrv := httpapi.NewServer(httpapi.Dependencies{
		Store:       st,
		StoreDriver: cfg.StoreDriver,
		Auth:        auth.New(cfg.Credentials),
		Hub:         wsHub,
		LLMClient:   llmClient,
		RoleRouter:  router,
		Hands:       handsReg,
		Memory:      memEngine,
		Runtime:     rt,
	}, httpapi.Options{
		AllowedOrigins: cfg.AllowedOrigins,
	})

	return apiSrv, rt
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
