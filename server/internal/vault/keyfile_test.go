package vault

import (
	"bytes"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yosuang/philo/server/internal/config"
)

func TestResolveKeyPostgresRequiresExplicitKey(t *testing.T) {
	cfg := config.Config{
		StoreDriver: config.DriverPostgres,
		DatabaseURL: "postgres://user:pass@127.0.0.1:5432/philo",
	}
	if _, _, err := ResolveKey(cfg); err == nil {
		t.Fatal("expected error when postgres has no vault key")
	}

	validHex := strings.Repeat("ab", 32)
	cfg.VaultKeyHex = validHex
	key, ephemeral, err := ResolveKey(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if ephemeral {
		t.Fatal("expected non-ephemeral key")
	}
	want, _ := hex.DecodeString(validHex)
	if !bytes.Equal(key, want) {
		t.Fatal("decoded key mismatch")
	}
}

func TestResolveKeySQLiteDataDirPersistsAndRefusesSymlink(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	cfg := config.Config{
		StoreDriver: config.DriverSQLite,
		DataDir:     dir,
		DatabaseURL: filepath.Join(dir, "philo.db"),
	}

	key1, ephemeral1, err := ResolveKey(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if ephemeral1 || len(key1) != KeySize {
		t.Fatalf("unexpected key state: ephemeral=%v len=%d", ephemeral1, len(key1))
	}

	keyPath := filepath.Join(dir, "vault.key")
	info, err := os.Lstat(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("vault.key mode = %o, want 0600", info.Mode().Perm())
	}

	key2, ephemeral2, err := ResolveKey(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if ephemeral2 || !bytes.Equal(key1, key2) {
		t.Fatal("persisted vault.key was not reused across restarts")
	}

	if err := os.Remove(keyPath); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.WriteFile(target, make([]byte, KeySize), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, keyPath); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ResolveKey(cfg); err == nil {
		t.Fatal("symlinked vault.key was accepted")
	}
}

func TestResolveKeyInMemorySQLiteGeneratesEphemeralKey(t *testing.T) {
	cfg := config.Config{
		StoreDriver: config.DriverSQLite,
		DatabaseURL: "sqlite://:memory:",
	}
	key, ephemeral, err := ResolveKey(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !ephemeral || len(key) != KeySize {
		t.Fatalf("unexpected ephemeral key state: ephemeral=%v len=%d", ephemeral, len(key))
	}
}
