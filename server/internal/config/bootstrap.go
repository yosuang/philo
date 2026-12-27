package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	DriverPostgres            = "postgres"
	DriverSQLite              = "sqlite"
	DefaultHTTPAddr           = "127.0.0.1:8080"
	DefaultLogLevel           = "info"
	DefaultLogFormat          = "auto"
	DefaultShutdownTimeoutSec = 15
)

type DatabaseConfig struct {
	Driver      string
	DSN         string
	AutoMigrate bool
}

type Config struct {
	StoreDriver        string
	DatabaseURL        string
	Database           DatabaseConfig
	DataDir            string
	HTTPAddr           string
	RawCredentials     string
	VaultKeyHex        string
	AllowedOrigins     []string
	LogLevel           string
	LogFormat          string
	ShutdownTimeoutSec int
}

func FromEnv() (Config, error) {
	rawDB, err := envOrFile("PHILO_DATABASE_URL", "PHILO_DATABASE_URL_FILE")
	if err != nil {
		return Config{}, err
	}
	rawCreds, err := envOrFile("PHILO_AUTH_CREDENTIALS", "PHILO_AUTH_CREDENTIALS_FILE")
	if err != nil {
		return Config{}, err
	}
	rawVaultKey, err := envOrFile("PHILO_VAULT_KEY", "PHILO_VAULT_KEY_FILE")
	if err != nil {
		return Config{}, err
	}

	dataDir := strings.TrimSpace(os.Getenv("PHILO_DATA_DIR"))

	driver, dbURL, err := resolveStore(rawDB, dataDir)
	if err != nil {
		return Config{}, err
	}

	httpAddr := strings.TrimSpace(os.Getenv("PHILO_HTTP_ADDR"))
	if httpAddr == "" {
		httpAddr = DefaultHTTPAddr
	}

	logLevel := strings.TrimSpace(os.Getenv("PHILO_LOG_LEVEL"))
	if logLevel == "" {
		logLevel = DefaultLogLevel
	}
	logFormat := strings.TrimSpace(os.Getenv("PHILO_LOG_FORMAT"))
	if logFormat == "" {
		logFormat = DefaultLogFormat
	}

	shutdownSec := DefaultShutdownTimeoutSec
	if rawTimeout := strings.TrimSpace(os.Getenv("PHILO_SHUTDOWN_TIMEOUT_SEC")); rawTimeout != "" {
		parsed, pErr := strconv.Atoi(rawTimeout)
		if pErr != nil || parsed <= 0 {
			return Config{}, errors.New("PHILO_SHUTDOWN_TIMEOUT_SEC must be a positive integer")
		}
		shutdownSec = parsed
	}

	return Config{
		StoreDriver: driver,
		DatabaseURL: dbURL,
		Database: DatabaseConfig{
			Driver:      driver,
			DSN:         dbURL,
			AutoMigrate: true,
		},
		DataDir:            dataDir,
		HTTPAddr:           httpAddr,
		RawCredentials:     rawCreds,
		VaultKeyHex:        rawVaultKey,
		AllowedOrigins:     parseCSV(os.Getenv("PHILO_ALLOWED_ORIGINS")),
		LogLevel:           logLevel,
		LogFormat:          logFormat,
		ShutdownTimeoutSec: shutdownSec,
	}, nil
}

func (c Config) EffectiveShutdownTimeout() time.Duration {
	if c.ShutdownTimeoutSec > 0 {
		return time.Duration(c.ShutdownTimeoutSec) * time.Second
	}
	return DefaultShutdownTimeoutSec * time.Second
}

func (c Config) EffectiveLogLevel() string {
	if strings.TrimSpace(c.LogLevel) != "" {
		return strings.TrimSpace(c.LogLevel)
	}
	return DefaultLogLevel
}

func (c Config) EffectiveLogFormat() string {
	if strings.TrimSpace(c.LogFormat) != "" {
		return strings.TrimSpace(c.LogFormat)
	}
	return DefaultLogFormat
}

func IsInMemorySQLite(dsn string) bool {
	trimmed := strings.TrimPrefix(strings.TrimSpace(dsn), "sqlite://")
	if trimmed == ":memory:" || strings.HasPrefix(trimmed, "file::memory:") {
		return true
	}
	return strings.Contains(trimmed, "mode=memory")
}

func envOrFile(envKey, fileEnvKey string) (string, error) {
	direct := strings.TrimSpace(os.Getenv(envKey))
	filePath := strings.TrimSpace(os.Getenv(fileEnvKey))
	if direct != "" && filePath != "" {
		return "", fmt.Errorf("cannot set both %s and %s", envKey, fileEnvKey)
	}
	if filePath != "" {
		data, err := os.ReadFile(filePath)
		if err != nil {
			return "", fmt.Errorf("read %s: %w", fileEnvKey, err)
		}
		return strings.TrimSpace(string(data)), nil
	}
	return direct, nil
}

func resolveStore(rawDB, dataDir string) (string, string, error) {
	switch {
	case strings.HasPrefix(rawDB, "postgres://") || strings.HasPrefix(rawDB, "postgresql://"):
		return DriverPostgres, rawDB, nil
	case strings.HasPrefix(rawDB, "sqlite://") || strings.HasPrefix(rawDB, "file:"):
		return DriverSQLite, rawDB, nil
	case rawDB != "":
		return "", "", errors.New("PHILO_DATABASE_URL must use postgres, postgresql, sqlite, or file URI scheme")
	case dataDir != "":
		return DriverSQLite, filepath.Join(dataDir, "philo.db"), nil
	default:
		return "", "", errors.New("PHILO_DATABASE_URL or PHILO_DATA_DIR is required")
	}
}

func parseCSV(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}
