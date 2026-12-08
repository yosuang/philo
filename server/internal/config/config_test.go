package config

import (
	"bytes"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func clearPhiloEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{
		"PHILO_DATABASE_URL",
		"PHILO_DATA_DIR",
		"PHILO_HTTP_ADDR",
		"PHILO_AUTH_CREDENTIALS",
		"PHILO_VAULT_KEY",
		"PHILO_ALLOWED_ORIGINS",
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

func TestPostgresRequiresExplicitVaultKey(t *testing.T) {
	clearPhiloEnv(t)
	t.Setenv("PHILO_DATABASE_URL", "postgres://user:pass@127.0.0.1:5432/philo")
	if _, err := FromEnv(); err == nil {
		t.Fatal("expected error when postgres has no PHILO_VAULT_KEY")
	}

	validHex := strings.Repeat("ab", 32)
	t.Setenv("PHILO_VAULT_KEY", validHex)
	t.Setenv("PHILO_ALLOWED_ORIGINS", "https://a.example, https://b.example")
	cfg, err := FromEnv()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.StoreDriver != DriverPostgres {
		t.Fatalf("StoreDriver = %q, want postgres", cfg.StoreDriver)
	}
	if cfg.HTTPAddr != "127.0.0.1:8080" {
		t.Fatalf("HTTPAddr = %q, want 127.0.0.1:8080", cfg.HTTPAddr)
	}
	if cfg.EphemeralVaultKey {
		t.Fatal("expected non-ephemeral vault key")
	}
	wantKey, _ := hex.DecodeString(validHex)
	if !bytes.Equal(cfg.VaultKey, wantKey) {
		t.Fatal("VaultKey mismatch")
	}
	if len(cfg.AllowedOrigins) != 2 || cfg.AllowedOrigins[0] != "https://a.example" || cfg.AllowedOrigins[1] != "https://b.example" {
		t.Fatalf("AllowedOrigins = %#v", cfg.AllowedOrigins)
	}
}

func TestSQLiteDataDirPersistsVaultKeyAndRefusesSymlink(t *testing.T) {
	clearPhiloEnv(t)
	dir := filepath.Join(t.TempDir(), "data")
	t.Setenv("PHILO_DATA_DIR", dir)

	cfg1, err := FromEnv()
	if err != nil {
		t.Fatal(err)
	}
	if cfg1.StoreDriver != DriverSQLite {
		t.Fatalf("StoreDriver = %q, want sqlite", cfg1.StoreDriver)
	}
	if cfg1.DatabaseURL != filepath.Join(dir, "philo.db") {
		t.Fatalf("DatabaseURL = %q", cfg1.DatabaseURL)
	}
	if cfg1.EphemeralVaultKey || len(cfg1.VaultKey) != 32 {
		t.Fatalf("unexpected key state: ephemeral=%v len=%d", cfg1.EphemeralVaultKey, len(cfg1.VaultKey))
	}

	keyPath := filepath.Join(dir, "vault.key")
	info, err := os.Lstat(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("vault.key mode = %o, want 0600", info.Mode().Perm())
	}

	cfg2, err := FromEnv()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(cfg1.VaultKey, cfg2.VaultKey) {
		t.Fatal("persisted vault.key was not reused across restarts")
	}

	if err := os.Remove(keyPath); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.WriteFile(target, make([]byte, 32), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, keyPath); err != nil {
		t.Fatal(err)
	}
	if _, err := FromEnv(); err == nil {
		t.Fatal("symlinked vault.key was accepted")
	}
}

func TestInMemorySQLiteGeneratesEphemeralVaultKey(t *testing.T) {
	clearPhiloEnv(t)
	t.Setenv("PHILO_DATABASE_URL", "sqlite://:memory:")
	cfg, err := FromEnv()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.StoreDriver != DriverSQLite || !cfg.EphemeralVaultKey || len(cfg.VaultKey) != 32 {
		t.Fatalf("unexpected in-memory config: %+v", cfg)
	}
}
