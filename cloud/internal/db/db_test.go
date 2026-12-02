package db_test

import (
	"context"
	"testing"

	"github.com/shaoyanji/agentledger/cloud/internal/db"
	"github.com/shaoyanji/agentledger/cloud/internal/dbtest"
)

func TestMigrationsLoadInOrder(t *testing.T) {
	ms, err := db.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(ms) == 0 || ms[0].Version != 1 {
		t.Fatalf("unexpected migrations: %+v", ms)
	}
	for i := 1; i < len(ms); i++ {
		if ms[i].Version <= ms[i-1].Version {
			t.Fatal("migrations out of order")
		}
	}
}

func TestMigrateIsIdempotent(t *testing.T) {
	pool := dbtest.Pool(t)
	ctx := context.Background()
	again, err := db.Migrate(ctx, pool)
	if err != nil || len(again) != 0 {
		t.Fatalf("second migrate applied %v, %v", again, err)
	}
	pending, err := db.Pending(ctx, pool)
	if err != nil || len(pending) != 0 {
		t.Fatalf("pending %v, %v", pending, err)
	}
}

// No money column may be a float or numeric: integer micro-units only.
func TestNoFloatingPointColumns(t *testing.T) {
	pool := dbtest.Pool(t)
	rows, err := pool.Query(context.Background(), `
		SELECT table_name || '.' || column_name || ' ' || data_type
		FROM information_schema.columns
		WHERE table_schema = current_schema()
		  AND data_type IN ('real', 'double precision', 'numeric', 'money')`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var s string
		_ = rows.Scan(&s)
		t.Errorf("non-integer numeric column: %s", s)
	}
}
