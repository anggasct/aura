package sqlite

import (
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
)

func TestOpenAppliesJournalSizeLimit(t *testing.T) {
	t.Parallel()
	db := openFresh(t, Options{})
	got := pragmaValue(t, db, "journal_size_limit")
	want := strconv.Itoa(DefaultJournalSizeLimitBytes)
	if got != want {
		t.Fatalf("journal_size_limit = %q, want %q", got, want)
	}
}

func TestOpenInMemorySucceedsWithJournalSizeLimitPolicy(t *testing.T) {
	t.Parallel()
	db, err := Open(t.Context(), ":memory:", Options{})
	if err != nil {
		t.Fatalf("Open(:memory:): %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
}

func TestCheckpointWALTruncatesIdleWAL(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dbPath := filepath.Join(t.TempDir(), "aura.db")
	db, err := Open(ctx, dbPath, Options{MaxOpenConnections: 2})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	if _, err := db.ExecContext(ctx, `CREATE TABLE kv (k TEXT PRIMARY KEY, v TEXT NOT NULL)`); err != nil {
		t.Fatalf("create table: %v", err)
	}
	payload := strings.Repeat("a", 8192)
	for i := range 64 {
		if _, err := db.ExecContext(ctx, `INSERT INTO kv(k, v) VALUES(?, ?)`, strconv.Itoa(i), payload); err != nil {
			t.Fatalf("insert %d: %v", i, err)
		}
	}

	before, err := WALSizeBytes(dbPath)
	if err != nil {
		t.Fatalf("WALSizeBytes before: %v", err)
	}
	if before == 0 {
		t.Fatal("expected non-empty WAL before checkpoint")
	}

	res, err := CheckpointWAL(ctx, db, dbPath, CheckpointModeTruncate)
	if err != nil {
		t.Fatalf("CheckpointWAL: %v", err)
	}
	if !res.Optimized {
		t.Fatal("expected PRAGMA optimize to run")
	}
	if res.FallbackToPassive {
		t.Fatalf("expected clean truncate when idle, got fallback: %+v", res)
	}
	if res.WALBytesAfter != 0 {
		t.Fatalf("WALBytesAfter = %d, want 0 after idle truncate", res.WALBytesAfter)
	}
}

func TestCheckpointWALFallsBackToPassiveUnderReaderLock(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dbPath := filepath.Join(t.TempDir(), "aura.db")
	db, err := Open(ctx, dbPath, Options{BusyTimeout: 5 * time.Second, MaxOpenConnections: 4})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	if _, err := db.ExecContext(ctx, `CREATE TABLE kv (k TEXT PRIMARY KEY, v TEXT NOT NULL)`); err != nil {
		t.Fatalf("create table: %v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO kv(k, v) VALUES('seed', '1')`); err != nil {
		t.Fatalf("seed: %v", err)
	}

	readerDB, err := OpenReadOnly(ctx, dbPath)
	if err != nil {
		t.Fatalf("OpenReadOnly: %v", err)
	}
	t.Cleanup(func() { _ = readerDB.Close() })
	readerTx, err := readerDB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin reader tx: %v", err)
	}
	defer func() { _ = readerTx.Rollback() }()
	var seed string
	if err := readerTx.QueryRowContext(ctx, `SELECT v FROM kv WHERE k = 'seed'`).Scan(&seed); err != nil {
		t.Fatalf("reader select: %v", err)
	}

	payload := strings.Repeat("b", 4096)
	for i := range 16 {
		if _, err := db.ExecContext(ctx, `INSERT INTO kv(k, v) VALUES(?, ?)`, "w-"+strconv.Itoa(i), payload); err != nil {
			t.Fatalf("writer insert %d: %v", i, err)
		}
	}

	start := time.Now()
	res, err := CheckpointWAL(ctx, db, dbPath, CheckpointModeTruncate)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("CheckpointWAL: %v", err)
	}
	if !res.FallbackToPassive || res.Mode != CheckpointModePassive {
		t.Fatalf("expected passive fallback under active reader lock, got %+v", res)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("checkpoint blocked for %s, want non-blocking fallback", elapsed)
	}
	if !res.Optimized {
		t.Fatal("expected PRAGMA optimize to run after fallback")
	}
}

func TestCheckpointWALValidation(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	if _, err := CheckpointWAL(ctx, nil, "", CheckpointModeTruncate); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("nil db error = %v, want invalid_argument", err)
	}
	db := openFresh(t, Options{})
	if _, err := CheckpointWAL(ctx, db, "", CheckpointMode("restart")); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("invalid mode error = %v, want invalid_argument", err)
	}
}

func TestVerifyIntegrityReportsCleanAndForeignKeyViolation(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dbPath := filepath.Join(t.TempDir(), "aura.db")
	db, err := Open(ctx, dbPath, Options{MaxOpenConnections: 1})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	migrations := []Migration{
		{Version: 1, Owner: "test", SQL: `CREATE TABLE parent (id TEXT PRIMARY KEY); CREATE TABLE child (id TEXT PRIMARY KEY, parent_id TEXT NOT NULL REFERENCES parent(id));`},
	}
	if err := Migrate(ctx, db, migrations); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO parent(id) VALUES('p1'); INSERT INTO child(id, parent_id) VALUES('c1', 'p1');`); err != nil {
		t.Fatalf("insert valid rows: %v", err)
	}

	clean, err := VerifyIntegrity(ctx, db)
	if err != nil {
		t.Fatalf("VerifyIntegrity clean: %v", err)
	}
	if !clean.IntegrityOK || !clean.ForeignKeysOK || clean.SchemaVersion != 1 {
		t.Fatalf("unexpected clean integrity report: %+v", clean)
	}

	if _, err := db.ExecContext(ctx, `PRAGMA foreign_keys = OFF; INSERT INTO child(id, parent_id) VALUES('c2', 'missing'); PRAGMA foreign_keys = ON;`); err != nil {
		t.Fatalf("insert orphan child: %v", err)
	}
	broken, err := VerifyIntegrity(ctx, db)
	if err != nil {
		t.Fatalf("VerifyIntegrity broken: %v", err)
	}
	if broken.ForeignKeysOK || broken.ForeignKeyRows == 0 {
		t.Fatalf("expected foreign key violation, got %+v", broken)
	}
}
