package config

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/yosuang/philo/server/internal/auth"
	"github.com/yosuang/philo/server/internal/vault"
)

const (
	DriverPostgres  = "postgres"
	DriverSQLite    = "sqlite"
	DefaultHTTPAddr = "127.0.0.1:8080"
)

type Config struct {
	StoreDriver       string
	DatabaseURL       string
	DataDir           string
	HTTPAddr          string
	Credentials       []auth.Credential
	VaultKey          []byte
	EphemeralVaultKey bool
	AllowedOrigins    []string
}

func FromEnv() (Config, error) {
	creds, err := auth.ParseCredentials(os.Getenv("PHILO_AUTH_CREDENTIALS"))
	if err != nil {
		return Config{}, err
	}

	rawDB := strings.TrimSpace(os.Getenv("PHILO_DATABASE_URL"))
	dataDir := strings.TrimSpace(os.Getenv("PHILO_DATA_DIR"))

	driver, dbURL, err := resolveStore(rawDB, dataDir)
	if err != nil {
		return Config{}, err
	}

	vaultKey, ephemeral, err := resolveVaultKey(strings.TrimSpace(os.Getenv("PHILO_VAULT_KEY")), driver, dataDir, dbURL)
	if err != nil {
		return Config{}, err
	}

	httpAddr := strings.TrimSpace(os.Getenv("PHILO_HTTP_ADDR"))
	if httpAddr == "" {
		httpAddr = DefaultHTTPAddr
	}

	return Config{
		StoreDriver:       driver,
		DatabaseURL:       dbURL,
		DataDir:           dataDir,
		HTTPAddr:          httpAddr,
		Credentials:       creds,
		VaultKey:          vaultKey,
		EphemeralVaultKey: ephemeral,
		AllowedOrigins:    parseCSV(os.Getenv("PHILO_ALLOWED_ORIGINS")),
	}, nil
}

func resolveStore(rawDB, dataDir string) (string, string, error) {
	switch {
	case strings.HasPrefix(rawDB, "postgres://") || strings.HasPrefix(rawDB, "postgresql://"):
		return DriverPostgres, rawDB, nil
	case strings.HasPrefix(rawDB, "sqlite://") || strings.HasPrefix(rawDB, "file:"):
		return DriverSQLite, rawDB, nil
	case rawDB != "":
		return "", "", errors.New("PHILO_DATABASE_URL must start with postgres://, postgresql://, sqlite://, or file:")
	case dataDir != "":
		return DriverSQLite, filepath.Join(dataDir, "philo.db"), nil
	default:
		return "", "", errors.New("PHILO_DATABASE_URL or PHILO_DATA_DIR is required")
	}
}

func resolveVaultKey(rawHex, driver, dataDir, dbURL string) ([]byte, bool, error) {
	if rawHex != "" {
		if len(rawHex) != vault.KeySize*2 {
			return nil, false, errors.New("PHILO_VAULT_KEY must be 64 hex characters (32 bytes)")
		}
		decoded, err := hex.DecodeString(rawHex)
		if err != nil || len(decoded) != vault.KeySize {
			return nil, false, errors.New("PHILO_VAULT_KEY must be valid 64-character hex")
		}
		return decoded, false, nil
	}

	if driver == DriverPostgres {
		return nil, false, errors.New("PHILO_VAULT_KEY is required when StoreDriver is postgres")
	}

	if dataDir != "" {
		key, err := loadOrCreateVaultKeyFile(dataDir)
		if err != nil {
			return nil, false, err
		}
		return key, false, nil
	}

	if isInMemorySQLite(dbURL) {
		key := make([]byte, vault.KeySize)
		if _, err := io.ReadFull(rand.Reader, key); err != nil {
			return nil, false, err
		}
		return key, true, nil
	}

	return nil, false, errors.New("PHILO_VAULT_KEY or PHILO_DATA_DIR is required for persistent sqlite")
}

func isInMemorySQLite(dsn string) bool {
	trimmed := strings.TrimPrefix(dsn, "sqlite://")
	if trimmed == ":memory:" || strings.HasPrefix(trimmed, "file::memory:") {
		return true
	}
	return strings.Contains(trimmed, "mode=memory")
}

func loadOrCreateVaultKeyFile(dataDir string) ([]byte, error) {
	if err := ensureSecureDir(dataDir); err != nil {
		return nil, err
	}
	keyPath := filepath.Join(dataDir, "vault.key")
	if key, err := readVaultKeyFile(keyPath); err == nil {
		return key, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}

	key := make([]byte, vault.KeySize)
	if _, err := io.ReadFull(rand.Reader, key); err != nil {
		return nil, err
	}
	var suffix [8]byte
	if _, err := io.ReadFull(rand.Reader, suffix[:]); err != nil {
		return nil, err
	}
	tmpPath := filepath.Join(dataDir, ".vault.key.tmp."+hex.EncodeToString(suffix[:]))
	f, err := os.OpenFile(tmpPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, err
	}
	_, writeErr := f.Write(key)
	syncErr := f.Sync()
	closeErr := f.Close()
	if writeErr != nil || syncErr != nil || closeErr != nil {
		_ = os.Remove(tmpPath)
		return nil, errors.Join(writeErr, syncErr, closeErr)
	}

	linkErr := os.Link(tmpPath, keyPath)
	_ = os.Remove(tmpPath)
	if linkErr != nil {
		if errors.Is(linkErr, os.ErrExist) {
			return readVaultKeyFile(keyPath)
		}
		return nil, linkErr
	}
	return key, nil
}

func ensureSecureDir(dir string) error {
	info, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		if mkErr := os.MkdirAll(dir, 0o700); mkErr != nil {
			return mkErr
		}
		info, err = os.Lstat(dir)
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("data dir %q must be a real directory, not a symlink", dir)
	}
	return nil
}

func readVaultKeyFile(keyPath string) ([]byte, error) {
	info, err := os.Lstat(keyPath)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, errors.New("vault.key must be a regular file, not a symlink")
	}
	if info.Mode().Perm()&0o077 != 0 {
		return nil, errors.New("vault.key permissions must be 0600")
	}
	f, err := os.OpenFile(keyPath, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	fInfo, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fInfo.Mode().IsRegular() || fInfo.Mode().Perm()&0o077 != 0 {
		return nil, errors.New("vault.key failed regular file or 0600 permission check")
	}
	data, err := io.ReadAll(io.LimitReader(f, vault.KeySize+1))
	if err != nil {
		return nil, err
	}
	if len(data) != vault.KeySize {
		return nil, fmt.Errorf("vault.key must contain %d bytes, got %d", vault.KeySize, len(data))
	}
	return data, nil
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
