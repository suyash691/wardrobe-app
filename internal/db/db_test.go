package db

import (
	"context"
	"path/filepath"
	"testing"
)

func TestOpenAndMigrate_memory(t *testing.T) {
	ctx := context.Background()
	conn, err := OpenAndMigrate(ctx, MemoryDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	if err := Ping(ctx, conn); err != nil {
		t.Fatalf("ping after migrate: %v", err)
	}
	v, err := Version(ctx, conn)
	if err != nil {
		t.Fatal(err)
	}
	if v < 1 {
		t.Errorf("schema version = %d, want >= 1", v)
	}

	if err := Migrate(ctx, conn); err != nil {
		t.Fatalf("second migrate: %v", err)
	}
}

func TestOpenAndMigrate_fileCreatesDirAndEnablesWAL(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "nested", "dir", "w.db")
	conn, err := OpenAndMigrate(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	var mode string
	if err := conn.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&mode); err != nil {
		t.Fatal(err)
	}
	if mode != "wal" {
		t.Errorf("journal_mode = %q, want wal", mode)
	}
	var fk int
	if err := conn.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&fk); err != nil {
		t.Fatal(err)
	}
	if fk != 1 {
		t.Errorf("foreign_keys = %d, want 1", fk)
	}

	_, err = conn.ExecContext(ctx, `INSERT INTO household (id, name, created_at, updated_at) VALUES (1, 'Home', '2026-01-01', '2026-01-01')`)
	if err != nil {
		t.Fatalf("insert row 1: %v", err)
	}
	_, err = conn.ExecContext(ctx, `INSERT INTO household (id, name, created_at, updated_at) VALUES (2, 'Other', '2026-01-01', '2026-01-01')`)
	if err == nil {
		t.Error("second household row accepted; CHECK (id = 1) missing")
	}
}

func TestPing_failsWithoutSchema(t *testing.T) {
	ctx := context.Background()
	conn, err := Open(ctx, MemoryDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := Ping(ctx, conn); err == nil {
		t.Error("ping succeeded on empty database")
	}
}

func TestOpen_badPath(t *testing.T) {
	base := filepath.Join(t.TempDir(), "file")
	if err := writeFile(base); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(context.Background(), filepath.Join(base, "x", "w.db")); err == nil {
		t.Error("expected error creating dir under a file")
	}
}

func TestOpen_directoryAsDatabaseFails(t *testing.T) {
	if _, err := Open(context.Background(), t.TempDir()); err == nil {
		t.Error("expected error opening a directory as a database")
	}
}

func TestOpenAndMigrate_conflictingSchemaFails(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "w.db")
	conn, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, "CREATE TABLE household (x INTEGER)"); err != nil {
		t.Fatal(err)
	}
	_ = conn.Close()
	if _, err := OpenAndMigrate(ctx, path); err == nil {
		t.Error("expected migration failure on conflicting schema")
	}
}

func TestMustSub_panicsOnBadDir(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("expected panic")
		}
	}()
	mustSub(migrations, "../escape")
}

func TestMigrate_closedConnFails(t *testing.T) {
	ctx := context.Background()
	conn, err := Open(ctx, MemoryDSN)
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.Close()
	if err := Migrate(ctx, conn); err == nil {
		t.Error("expected migrate to fail on closed connection")
	}
	if _, err := Version(ctx, conn); err == nil {
		t.Error("expected version to fail on closed connection")
	}
}
