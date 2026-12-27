package store_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/yosuang/philo/server/internal/config"
	"github.com/yosuang/philo/server/internal/domain"
	"github.com/yosuang/philo/server/internal/store"
	"github.com/yosuang/philo/server/internal/store/storetest"
)

func openTestSQLite(tb testing.TB) store.Store {
	tb.Helper()
	dbPath := filepath.Join(tb.TempDir(), "philo.db")
	st, err := store.Open(context.Background(), config.DatabaseConfig{
		Driver:      config.DriverSQLite,
		DSN:         dbPath,
		AutoMigrate: true,
	})
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() {
		_ = st.Close()
	})
	return st
}

func TestSQLiteConformance(t *testing.T) {
	storetest.Run(t, func(t *testing.T) storetest.Harness {
		t.Helper()
		st := openTestSQLite(t)
		return storetest.Harness{
			Store: st,
			CorruptSecret: func(ctx context.Context, ownerID domain.OwnerID, secretID domain.SecretID) error {
				sec, err := st.GetEncryptedSecret(ctx, ownerID, secretID)
				if err != nil {
					return err
				}
				if len(sec.Ciphertext) > 0 {
					sec.Ciphertext[0] ^= 0xff
				}
				return st.UpsertEncryptedSecret(ctx, sec)
			},
		}
	})
}

func TestSQLiteInMemoryMode(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, config.DatabaseConfig{
		Driver:      config.DriverSQLite,
		DSN:         "sqlite://:memory:",
		AutoMigrate: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	agent, err := st.CreateAgent(ctx, domain.Agent{OwnerID: "o1", Name: "MemBot"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.OpenDefaultSession(ctx, "o1", agent.ID); err != nil {
		t.Fatal(err)
	}
}

func TestPostgresConformance(t *testing.T) {
	baseURL := strings.TrimSpace(os.Getenv("PHILO_TEST_DATABASE_URL"))
	if baseURL == "" {
		t.Skip("PHILO_TEST_DATABASE_URL is not set")
	}

	storetest.Run(t, func(t *testing.T) storetest.Harness {
		t.Helper()
		ctx := context.Background()
		schemaName := "philo_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
		quotedSchema := pgx.Identifier{schemaName}.Sanitize()

		adminPool, err := pgxpool.New(ctx, baseURL)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := adminPool.Exec(ctx, "CREATE SCHEMA "+quotedSchema); err != nil {
			adminPool.Close()
			t.Fatal(err)
		}

		cfg, err := pgxpool.ParseConfig(baseURL)
		if err != nil {
			adminPool.Close()
			t.Fatal(err)
		}
		if cfg.ConnConfig.RuntimeParams == nil {
			cfg.ConnConfig.RuntimeParams = map[string]string{}
		}
		cfg.ConnConfig.RuntimeParams["search_path"] = schemaName + ",public"

		scopedPool, err := pgxpool.NewWithConfig(ctx, cfg)
		if err != nil {
			_, _ = adminPool.Exec(ctx, "DROP SCHEMA IF EXISTS "+quotedSchema+" CASCADE")
			adminPool.Close()
			t.Fatal(err)
		}

		st, err := store.OpenPostgresFromPool(scopedPool)
		if err != nil {
			scopedPool.Close()
			adminPool.Close()
			t.Fatal(err)
		}
		if err := st.Migrate(ctx); err != nil {
			_ = st.Close()
			_, _ = adminPool.Exec(ctx, "DROP SCHEMA IF EXISTS "+quotedSchema+" CASCADE")
			adminPool.Close()
			t.Fatal(err)
		}

		t.Cleanup(func() {
			_ = st.Close()
			_, _ = adminPool.Exec(context.Background(), "DROP SCHEMA IF EXISTS "+quotedSchema+" CASCADE")
			adminPool.Close()
		})

		return storetest.Harness{
			Store: st,
			CorruptSecret: func(ctx context.Context, ownerID domain.OwnerID, secretID domain.SecretID) error {
				sec, err := st.GetEncryptedSecret(ctx, ownerID, secretID)
				if err != nil {
					return err
				}
				if len(sec.Ciphertext) > 0 {
					sec.Ciphertext[0] ^= 0xff
				}
				return st.UpsertEncryptedSecret(ctx, sec)
			},
		}
	})
}

func BenchmarkSQLiteAppendAndLease(b *testing.B) {
	st := openTestSQLite(b)
	storetest.RunLeaseAppendBenchmark(b, st)
}
