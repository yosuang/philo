package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/labstack/echo/v5"

	"github.com/yosuang/philo/server/internal/auth"
	"github.com/yosuang/philo/server/internal/config"
	"github.com/yosuang/philo/server/internal/events"
	"github.com/yosuang/philo/server/internal/hands"
	"github.com/yosuang/philo/server/internal/llm"
	"github.com/yosuang/philo/server/internal/memory"
	"github.com/yosuang/philo/server/internal/policy"
	"github.com/yosuang/philo/server/internal/runtime"
	"github.com/yosuang/philo/server/internal/server"
	"github.com/yosuang/philo/server/internal/store"
	"github.com/yosuang/philo/server/internal/telemetry"
	"github.com/yosuang/philo/server/internal/vault"
)

func main() {
	os.Exit(runServer())
}

func runServer() int {
	baseCtx := context.Background()
	bootLogger, _ := telemetry.NewLogger(telemetry.LoggerOptions{
		Writer: os.Stdout,
		Level:  config.DefaultLogLevel,
		Format: "json",
	})
	slog.SetDefault(bootLogger)

	cfg, err := config.FromEnv()
	if err != nil {
		bootLogger.ErrorContext(baseCtx, "config.load_failed", slog.String("component", "server"), slog.String("error.message", err.Error()))
		return 1
	}

	logger, err := telemetry.NewLogger(telemetry.LoggerOptions{
		Writer: os.Stdout,
		Level:  cfg.EffectiveLogLevel(),
		Format: cfg.EffectiveLogFormat(),
	})
	if err != nil {
		bootLogger.ErrorContext(baseCtx, "telemetry.init_failed", slog.String("component", "server"), slog.String("error.message", err.Error()))
		return 1
	}
	slog.SetDefault(logger)
	srvLog := logger.With(slog.String("component", "server"))

	creds, err := auth.ParseCredentials(cfg.RawCredentials)
	if err != nil {
		srvLog.ErrorContext(baseCtx, "auth.parse_credentials_failed", slog.String("error.message", err.Error()))
		return 1
	}

	vaultKey, ephemeral, err := vault.ResolveKey(cfg)
	if err != nil {
		srvLog.ErrorContext(baseCtx, "vault.resolve_key_failed", slog.String("error.message", err.Error()))
		return 1
	}
	if ephemeral {
		srvLog.WarnContext(baseCtx, "vault.ephemeral_key_active")
	}

	v, err := vault.New(vaultKey)
	if err != nil {
		srvLog.ErrorContext(baseCtx, "vault.init_failed", slog.String("error.message", err.Error()))
		return 1
	}

	ctx, stop := signal.NotifyContext(baseCtx, os.Interrupt, syscall.SIGTERM)
	defer stop()

	var draining atomic.Bool
	stopDrain := context.AfterFunc(ctx, func() { draining.Store(true) })
	defer stopDrain()

	st, err := store.OpenWithRetry(ctx, cfg.Database, 30, time.Second, srvLog)
	if err != nil {
		srvLog.ErrorContext(ctx, "store.open_failed", slog.String("db.driver", cfg.StoreDriver), slog.String("error.message", telemetry.RedactError(err, cfg.DatabaseURL)))
		return 1
	}
	defer func() {
		if cErr := st.Close(); cErr != nil {
			srvLog.ErrorContext(context.Background(), "store.close_failed", slog.String("error.message", telemetry.RedactError(cErr, cfg.DatabaseURL)))
		}
	}()

	handler, rt, wsHub := buildApp(st, v, cfg, creds, &draining, logger)
	defer func() {
		if cErr := wsHub.Close(); cErr != nil {
			srvLog.WarnContext(context.Background(), "events.close_failed", slog.String("error.message", cErr.Error()))
		}
	}()

	rt.Start(ctx)
	defer rt.Wait()

	srvLog.InfoContext(ctx, "server.started",
		slog.String("listen_addr", cfg.HTTPAddr),
		slog.String("db.driver", cfg.StoreDriver),
	)

	sc := echo.StartConfig{
		Address:         cfg.HTTPAddr,
		HideBanner:      true,
		HidePort:        true,
		GracefulTimeout: cfg.EffectiveShutdownTimeout(),
		BeforeServeFunc: func(s *http.Server) error {
			s.ReadHeaderTimeout = 10 * time.Second
			s.IdleTimeout = 120 * time.Second
			s.MaxHeaderBytes = 1 << 20
			return nil
		},
	}
	if err := sc.Start(ctx, handler); err != nil {
		srvLog.ErrorContext(context.Background(), "server.exited", slog.String("error.message", err.Error()))
		return 1
	}

	srvLog.InfoContext(context.Background(), "server.stopped")
	return 0
}

func buildApp(st store.Store, v *vault.Vault, cfg config.Config, creds []auth.Credential, draining *atomic.Bool, logger *slog.Logger) (http.Handler, *runtime.Runtime, *events.Hub) {
	wsHub := events.NewHub(cfg.AllowedOrigins, logger)
	secrets := runtime.NewSecretBox(st, v)
	llmClient := llm.NewClient(nil, secrets.Get)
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
		StoreDriver: cfg.StoreDriver,
		Auth:        auth.New(creds),
		Hub:         wsHub,
		Draining:    draining,
		Logger:      logger,
	}, server.Options{
		AllowedOrigins: cfg.AllowedOrigins,
	})

	return apiSrv.Handler(), rt, wsHub
}
