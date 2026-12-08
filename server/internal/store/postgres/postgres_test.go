package postgres

import (
	"bytes"
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/yosuang/philo/server/internal/domain"
	"github.com/yosuang/philo/server/internal/store/storetest"
	"github.com/yosuang/philo/server/internal/vault"
)

func TestVectorAndMapHelpers(t *testing.T) {
	if got := formatOptionalVector(nil); got != nil {
		t.Fatalf("formatOptionalVector(nil) = %v, want nil", got)
	}
	lit := formatOptionalVector([]float32{0.5, -1.25, 2.0})
	if lit == nil || *lit != "[0.5,-1.25,2]" {
		t.Fatalf("formatOptionalVector = %v", lit)
	}
	parsed, err := parseOptionalVector(sql.NullString{String: *lit, Valid: true})
	if err != nil || len(parsed) != 3 || parsed[0] != 0.5 || parsed[1] != -1.25 || parsed[2] != 2.0 {
		t.Fatalf("parseOptionalVector = %v, err = %v", parsed, err)
	}
	emptyVec, err := parseOptionalVector(sql.NullString{Valid: false})
	if err != nil || emptyVec != nil {
		t.Fatalf("parseOptionalVector(null) = %v, err = %v", emptyVec, err)
	}

	rawMap, err := marshalStringMap(map[string]string{"X-Key": "val"})
	if err != nil {
		t.Fatal(err)
	}
	decodedMap, err := unmarshalStringMap(rawMap)
	if err != nil || decodedMap["X-Key"] != "val" {
		t.Fatalf("unmarshalStringMap = %v, err = %v", decodedMap, err)
	}
}

func TestPostgresConformance(t *testing.T) {
	baseURL := strings.TrimSpace(os.Getenv("PHILO_TEST_DATABASE_URL"))
	if baseURL == "" {
		t.Skip("PHILO_TEST_DATABASE_URL is not set")
	}

	storetest.Run(t, func(t *testing.T) storetest.Harness {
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

		v, err := vault.New(bytes.Repeat([]byte{0x42}, vault.KeySize))
		if err != nil {
			scopedPool.Close()
			adminPool.Close()
			t.Fatal(err)
		}
		st, err := NewFromPool(scopedPool, v)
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
				_, err := st.pool.Exec(ctx, `
					UPDATE secrets
					SET ciphertext = set_byte(ciphertext, 0, get_byte(ciphertext, 0) # 255)
					WHERE owner_id = $1 AND secret_id = $2
				`, string(ownerID), string(secretID))
				return err
			},
		}
	})
}
