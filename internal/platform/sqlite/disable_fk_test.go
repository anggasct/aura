package sqlite_test

import (
	"path/filepath"
	"testing"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

func TestMigrateDisableForeignKeysPreservesChildRowsAndRestoresPragma(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "fk.db"), sqlite.Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	step1 := sqlite.Migration{
		Version: 1,
		Owner:   "test",
		SQL: `
CREATE TABLE parent (
    id TEXT PRIMARY KEY,
    kind TEXT NOT NULL CHECK (kind IN ('a'))
);
CREATE TABLE child_restrict (
    id TEXT PRIMARY KEY,
    parent_id TEXT NOT NULL REFERENCES parent(id) ON DELETE RESTRICT
);
CREATE TABLE child_cascade (
    id TEXT PRIMARY KEY,
    parent_id TEXT NOT NULL REFERENCES parent(id) ON DELETE CASCADE
);`,
	}
	if err := sqlite.Migrate(ctx, db, []sqlite.Migration{step1}); err != nil {
		t.Fatalf("Migrate v1: %v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO parent (id, kind) VALUES ('p1', 'a')`); err != nil {
		t.Fatalf("insert parent: %v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO child_restrict (id, parent_id) VALUES ('r1', 'p1')`); err != nil {
		t.Fatalf("insert child_restrict: %v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO child_cascade (id, parent_id) VALUES ('c1', 'p1')`); err != nil {
		t.Fatalf("insert child_cascade: %v", err)
	}

	step2 := sqlite.Migration{
		Version:            2,
		Owner:              "test",
		DisableForeignKeys: true,
		SQL: `
CREATE TABLE parent_new (
    id TEXT PRIMARY KEY,
    kind TEXT NOT NULL CHECK (kind IN ('a', 'b'))
);
INSERT INTO parent_new (id, kind) SELECT id, kind FROM parent;
DROP TABLE parent;
ALTER TABLE parent_new RENAME TO parent;`,
	}
	if err := sqlite.Migrate(ctx, db, []sqlite.Migration{step1, step2}); err != nil {
		t.Fatalf("Migrate v2: %v", err)
	}

	var restrictCount, cascadeCount, fkEnabled int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM child_restrict`).Scan(&restrictCount); err != nil || restrictCount != 1 {
		t.Fatalf("child_restrict count = %d (%v), want 1", restrictCount, err)
	}
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM child_cascade`).Scan(&cascadeCount); err != nil || cascadeCount != 1 {
		t.Fatalf("child_cascade count = %d (%v), want 1", cascadeCount, err)
	}
	if err := db.QueryRowContext(ctx, `PRAGMA foreign_keys`).Scan(&fkEnabled); err != nil || fkEnabled != 1 {
		t.Fatalf("PRAGMA foreign_keys = %d (%v), want 1", fkEnabled, err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO parent (id, kind) VALUES ('p2', 'b')`); err != nil {
		t.Fatalf("insert widened kind: %v", err)
	}
}

func TestMigrateDisableForeignKeysRollsBackOnIntegrityViolation(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "fk-bad.db"), sqlite.Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	step1 := sqlite.Migration{
		Version: 1,
		Owner:   "test",
		SQL: `
CREATE TABLE parent (id TEXT PRIMARY KEY);
CREATE TABLE child (id TEXT PRIMARY KEY, parent_id TEXT NOT NULL REFERENCES parent(id) ON DELETE RESTRICT);`,
	}
	if err := sqlite.Migrate(ctx, db, []sqlite.Migration{step1}); err != nil {
		t.Fatalf("Migrate v1: %v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO parent (id) VALUES ('p1')`); err != nil {
		t.Fatalf("insert parent: %v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO child (id, parent_id) VALUES ('c1', 'p1')`); err != nil {
		t.Fatalf("insert child: %v", err)
	}

	badStep2 := sqlite.Migration{
		Version:            2,
		Owner:              "test",
		DisableForeignKeys: true,
		SQL: `
CREATE TABLE parent_new (id TEXT PRIMARY KEY);
DROP TABLE parent;
ALTER TABLE parent_new RENAME TO parent;`,
	}
	err = sqlite.Migrate(ctx, db, []sqlite.Migration{step1, badStep2})
	if !fault.HasCode(err, sqlite.ErrorCodeConstraintForeignKey) {
		t.Fatalf("Migrate bad v2 err = %v, want %s", err, sqlite.ErrorCodeConstraintForeignKey)
	}
	var parentCount, fkEnabled int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM parent`).Scan(&parentCount); err != nil || parentCount != 1 {
		t.Fatalf("parent count after rollback = %d (%v), want 1", parentCount, err)
	}
	if err := db.QueryRowContext(ctx, `PRAGMA foreign_keys`).Scan(&fkEnabled); err != nil || fkEnabled != 1 {
		t.Fatalf("PRAGMA foreign_keys after failure = %d (%v), want 1", fkEnabled, err)
	}
}
