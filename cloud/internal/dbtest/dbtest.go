// Package dbtest gives each test an isolated, migrated Postgres schema.
package dbtest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/shaoyanji/agentledger/cloud/internal/db"
)

// EnvURL names the variable holding the test database URL.
const EnvURL = "AGENTLEDGER_TEST_DATABASE_URL"

// Pool returns a pool bound to a fresh schema with every migration applied.
// The schema is dropped when the test ends. Without a database the test is
// skipped, unless AGENTLEDGER_REQUIRE_DB=1 (CI), in which case it fails.
func Pool(t testing.TB) *pgxpool.Pool {
	t.Helper()
	url := os.Getenv(EnvURL)
	if url == "" {
		if os.Getenv("AGENTLEDGER_REQUIRE_DB") == "1" {
			t.Fatalf("%s is not set", EnvURL)
		}
		t.Skipf("%s not set; skipping database test", EnvURL)
	}
	ctx := context.Background()
	admin, err := db.Open(ctx, url, "")
	if err != nil {
		t.Fatal(err)
	}
	var b [8]byte
	_, _ = rand.Read(b[:])
	schema := "t_" + hex.EncodeToString(b[:])
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	pool, err := db.Open(ctx, url, schema)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool.Close()
		_, _ = admin.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
		admin.Close()
	})
	if _, err := db.Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	return pool
}
