package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func clearPhiloEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{
		"PHILO_DATABASE_URL",
		"PHILO_DATABASE_URL_FILE",
		"PHILO_DATA_DIR",
		"PHILO_HTTP_ADDR",
		"PHILO_AUTH_CREDENTIALS",
		"PHILO_AUTH_CREDENTIALS_FILE",
		"PHILO_VAULT_KEY",
		"PHILO_VAULT_KEY_FILE",
		"PHILO_ALLOWED_ORIGINS",
		"PHILO_LOG_LEVEL",
		"PHILO_LOG_FORMAT",
		"PHILO_SHUTDOWN_TIMEOUT_SEC",
	} {
		t.Setenv(k, "")
	}
}

func TestFromEnvRequiresDatabaseOrDataDir(t *testing.T) {
	clearPhiloEnv(t)
	if _, err := FromEnv(); err == nil {
		t.Fatal("expected error when both PHILO_DATABASE_URL and PHILO_DATA_DIR are unset")
	}
}

func TestFromEnvParsesPostgresAndFileSecrets(t *testing.T) {
	clearPhiloEnv(t)
	validHex := strings.Repeat("ab", 32)
	keyFile := filepath.Join(t.TempDir(), "vault.hex")
	if err := os.WriteFile(keyFile, []byte(validHex+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PHILO_DATABASE_URL", "postgres://user:pass@127.0.0.1:5432/philo")
	t.Setenv("PHILO_VAULT_KEY_FILE", keyFile)
	t.Setenv("PHILO_ALLOWED_ORIGINS", "https://a.example, https://b.example")
	t.Setenv("PHILO_LOG_LEVEL", "debug")
	t.Setenv("PHILO_LOG_FORMAT", "json")
	t.Setenv("PHILO_SHUTDOWN_TIMEOUT_SEC", "20")

	cfg, err := FromEnv()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.StoreDriver != DriverPostgres || cfg.Database.Driver != DriverPostgres {
		t.Fatalf("StoreDriver = %q, want postgres", cfg.StoreDriver)
	}
	if cfg.HTTPAddr != "127.0.0.1:8080" {
		t.Fatalf("HTTPAddr = %q, want 127.0.0.1:8080", cfg.HTTPAddr)
	}
	if cfg.VaultKeyHex != validHex {
		t.Fatalf("VaultKeyHex mismatch: %q", cfg.VaultKeyHex)
	}
	if len(cfg.AllowedOrigins) != 2 || cfg.AllowedOrigins[0] != "https://a.example" || cfg.AllowedOrigins[1] != "https://b.example" {
		t.Fatalf("AllowedOrigins = %#v", cfg.AllowedOrigins)
	}
	if cfg.EffectiveLogLevel() != "debug" || cfg.EffectiveLogFormat() != "json" || cfg.ShutdownTimeoutSec != 20 {
		t.Fatalf("unexpected log/shutdown settings: %+v", cfg)
	}
}

func TestFromEnvRejectsDirectAndFileSecretConflict(t *testing.T) {
	clearPhiloEnv(t)
	t.Setenv("PHILO_DATA_DIR", t.TempDir())
	t.Setenv("PHILO_VAULT_KEY", strings.Repeat("aa", 32))
	t.Setenv("PHILO_VAULT_KEY_FILE", "/tmp/does-not-matter")
	if _, err := FromEnv(); err == nil {
		t.Fatal("expected error when both PHILO_VAULT_KEY and PHILO_VAULT_KEY_FILE are set")
	}
}

func TestFromEnvResolvesDataDirSQLiteAndMemory(t *testing.T) {
	clearPhiloEnv(t)
	dir := filepath.Join(t.TempDir(), "data")
	t.Setenv("PHILO_DATA_DIR", dir)

	cfg, err := FromEnv()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.StoreDriver != DriverSQLite || cfg.DatabaseURL != filepath.Join(dir, "philo.db") {
		t.Fatalf("unexpected sqlite config: %+v", cfg)
	}
	if IsInMemorySQLite(cfg.DatabaseURL) {
		t.Fatal("file path sqlite should not be detected as in-memory")
	}
	if !IsInMemorySQLite("sqlite://:memory:") {
		t.Fatal("sqlite://:memory: should be detected as in-memory")
	}
}
