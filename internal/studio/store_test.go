package studio

import (
	"context"
	"testing"
	"time"
)

func TestStorePreloadsApplicationTables(t *testing.T) {
	root := t.TempDir()
	db, err := openStore(root)
	if err != nil {
		t.Fatal(err)
	}
	// Use the tables from a clean install to cover future schema additions.
	tables, err := db.Tables(t.Context())
	if err == nil {
		_, err = db.Exec(t.Context(), `
			ALTER TABLE agent_connection RENAME TO pending_rename;
			ALTER TABLE pending_rename RENAME TO AGENT_CONNECTION;
			CREATE TABLE "backup 2025" (id INTEGER);
		`)
	}
	db.Close(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	db, err = openStore(root)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close(context.Background())
	// Hold the only connection. Every model's field lookup must be a cache hit.
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	pool, err := db.Master()
	if err != nil {
		t.Fatal(err)
	}
	conn, err := pool.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	for _, table := range tables {
		fields, err := db.TableFields(ctx, table)
		if err != nil || len(fields) == 0 {
			t.Fatalf("local table %q not preloaded: %v", table, err)
		}
	}
}
