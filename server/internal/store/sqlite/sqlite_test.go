package sqlite

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"

	"github.com/yosuang/philo/server/internal/domain"
	"github.com/yosuang/philo/server/internal/store/storetest"
	"github.com/yosuang/philo/server/internal/vault"
)

func openTestSQLite(tb testing.TB) *Store {
	tb.Helper()
	v, err := vault.New(bytes.Repeat([]byte{0x42}, vault.KeySize))
	if err != nil {
		tb.Fatal(err)
	}
	dbPath := filepath.Join(tb.TempDir(), "philo.db")
	st, err := Open(dbPath, v)
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() {
		_ = st.Close()
	})
	if err := st.Migrate(context.Background()); err != nil {
		tb.Fatal(err)
	}
	return st
}

func TestSQLiteConformance(t *testing.T) {
	storetest.Run(t, func(t *testing.T) storetest.Harness {
		st := openTestSQLite(t)
		return storetest.Harness{
			Store: st,
			CorruptSecret: func(ctx context.Context, ownerID domain.OwnerID, secretID domain.SecretID) error {
				_, err := st.writer.ExecContext(ctx, `
					UPDATE secrets
					SET ciphertext = X'FF' || substr(ciphertext, 2)
					WHERE owner_id = ? AND secret_id = ?
				`, string(ownerID), string(secretID))
				return err
			},
		}
	})
}

func TestSQLiteInMemoryMode(t *testing.T) {
	v, err := vault.New(bytes.Repeat([]byte{0x24}, vault.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	st, err := Open("sqlite://:memory:", v)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	agent, err := st.CreateAgent(ctx, domain.Agent{OwnerID: "o1", Name: "MemBot"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.OpenDefaultSession(ctx, "o1", agent.ID); err != nil {
		t.Fatal(err)
	}
}

func BenchmarkSQLiteAppendAndLease(b *testing.B) {
	st := openTestSQLite(b)
	storetest.RunLeaseAppendBenchmark(b, st)
}
