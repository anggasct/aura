package sqlite

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
)

const bootstrapSchemaMigrationTableSQL = `
CREATE TABLE IF NOT EXISTS schema_migration (
    version INTEGER PRIMARY KEY,
    owner TEXT NOT NULL,
    checksum TEXT NOT NULL,
    applied_at TEXT NOT NULL
);`

type Migration struct {
	Version            int
	Owner              string
	SQL                string
	DisableForeignKeys bool
}

func Migrate(ctx context.Context, db *sql.DB, history []Migration) error {
	if db == nil {
		return fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	if len(history) == 0 {
		return fault.New(ErrorCodeInvalidArgument, "migration history must not be empty")
	}
	if err := validateMigrationOrder(history); err != nil {
		return err
	}
	for _, m := range history {
		if strings.TrimSpace(m.Owner) == "" {
			return fault.New(ErrorCodeInvalidArgument, fmt.Sprintf("migration %d owner must not be empty", m.Version))
		}
	}
	if err := checkDBCompatibility(ctx, db); err != nil {
		return err
	}
	if _, err := db.ExecContext(ctx, bootstrapSchemaMigrationTableSQL); err != nil {
		return Classify(fmt.Errorf("bootstrap schema_migration table: %w", err))
	}
	applied, err := loadAppliedMigrations(ctx, db)
	if err != nil {
		return err
	}
	maxApplied := 0
	for version := range applied {
		if version > maxApplied {
			maxApplied = version
		}
	}
	maxVersion := history[len(history)-1].Version
	if maxApplied > maxVersion {
		return fault.New(ErrorCodeMigrationSequenceInvalid,
			fmt.Sprintf("database schema version %d is newer than this binary supports (%d)", maxApplied, maxVersion))
	}
	for _, m := range history {
		if stored, ok := applied[m.Version]; ok {
			if err := verifyAppliedMigration(stored, m); err != nil {
				return err
			}
			continue
		}
		if err := applyMigration(ctx, db, m); err != nil {
			return err
		}
	}
	return nil
}

func verifyAppliedMigration(stored appliedMigration, m Migration) error {
	if stored.owner != m.Owner {
		return fault.New(ErrorCodeMigrationChecksumMismatch,
			fmt.Sprintf("migration %d: stored owner %q does not match %q", m.Version, stored.owner, m.Owner))
	}
	checksum := Checksum(m.SQL)
	if stored.checksum != checksum {
		return fault.New(ErrorCodeMigrationChecksumMismatch,
			fmt.Sprintf("migration %d: stored checksum %s does not match %s", m.Version, stored.checksum, checksum))
	}
	return nil
}

type appliedMigration struct {
	owner    string
	checksum string
}

func loadAppliedMigrations(ctx context.Context, db *sql.DB) (map[int]appliedMigration, error) {
	rows, err := db.QueryContext(ctx, `SELECT version, owner, checksum FROM schema_migration`)
	if err != nil {
		return nil, Classify(fmt.Errorf("read applied migration state: %w", err))
	}
	defer func() { _ = rows.Close() }()
	applied := make(map[int]appliedMigration)
	for rows.Next() {
		var version int
		var owner, checksum string
		if err := rows.Scan(&version, &owner, &checksum); err != nil {
			return nil, Classify(fmt.Errorf("read applied migration state: %w", err))
		}
		applied[version] = appliedMigration{owner: owner, checksum: checksum}
	}
	if err := rows.Err(); err != nil {
		return nil, Classify(fmt.Errorf("read applied migration state: %w", err))
	}
	return applied, nil
}

func SchemaVersions(ctx context.Context, db *sql.DB, history []Migration) (applied, latest int, err error) {
	if db == nil {
		return 0, 0, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	if len(history) == 0 {
		return 0, 0, fault.New(ErrorCodeInvalidArgument, "migration history must not be empty")
	}
	if err := checkDBCompatibility(ctx, db); err != nil {
		return 0, 0, err
	}
	latest = history[len(history)-1].Version
	var appliedMax sql.NullInt64
	if err := db.QueryRowContext(ctx, `SELECT MAX(version) FROM schema_migration`).Scan(&appliedMax); err != nil {
		return 0, 0, Classify(fmt.Errorf("read applied migration state: %w", err))
	}
	if appliedMax.Valid {
		applied = int(appliedMax.Int64)
	}
	return applied, latest, nil
}

func Checksum(sqlText string) string {
	sum := sha256.Sum256([]byte(sqlText))
	return hex.EncodeToString(sum[:])
}

func validateMigrationOrder(history []Migration) error {
	if len(history) == 0 {
		return nil
	}
	if history[0].Version <= 0 {
		return fault.New(ErrorCodeMigrationSequenceInvalid,
			fmt.Sprintf("migration %d must be positive", history[0].Version))
	}
	for i := 1; i < len(history); i++ {
		if history[i].Version <= history[i-1].Version {
			return fault.New(ErrorCodeMigrationSequenceInvalid,
				fmt.Sprintf("migration %d follows %d, versions must be strictly increasing", history[i].Version, history[i-1].Version))
		}
	}
	return nil
}

func applyMigration(ctx context.Context, db *sql.DB, m Migration) error {
	if strings.TrimSpace(m.Owner) == "" {
		return fault.New(ErrorCodeInvalidArgument, fmt.Sprintf("migration %d owner must not be empty", m.Version))
	}
	checksum := Checksum(m.SQL)

	if m.DisableForeignKeys {
		return applyMigrationWithoutForeignKeys(ctx, db, m, checksum)
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return Classify(fmt.Errorf("begin migration %d: %w", m.Version, err))
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, m.SQL); err != nil {
		return Classify(fmt.Errorf("apply migration %d: %w", m.Version, err))
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO schema_migration (version, owner, checksum, applied_at) VALUES (?, ?, ?, ?)`,
		m.Version, m.Owner, checksum, time.Now().UTC().Format(time.RFC3339Nano),
	); err != nil {
		return Classify(fmt.Errorf("record migration %d: %w", m.Version, err))
	}
	return Classify(tx.Commit())
}

func applyMigrationWithoutForeignKeys(ctx context.Context, db *sql.DB, m Migration, checksum string) error {
	conn, err := db.Conn(ctx)
	if err != nil {
		return Classify(fmt.Errorf("acquire connection for migration %d: %w", m.Version, err))
	}
	defer func() {
		_, _ = conn.ExecContext(context.WithoutCancel(ctx), `PRAGMA foreign_keys = ON`)
		_ = conn.Close()
	}()

	if _, err := conn.ExecContext(ctx, `PRAGMA foreign_keys = OFF`); err != nil {
		return Classify(fmt.Errorf("disable foreign keys for migration %d: %w", m.Version, err))
	}

	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return Classify(fmt.Errorf("begin migration %d: %w", m.Version, err))
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, m.SQL); err != nil {
		return Classify(fmt.Errorf("apply migration %d: %w", m.Version, err))
	}
	if err := verifyForeignKeyIntegrity(ctx, tx, m.Version); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO schema_migration (version, owner, checksum, applied_at) VALUES (?, ?, ?, ?)`,
		m.Version, m.Owner, checksum, time.Now().UTC().Format(time.RFC3339Nano),
	); err != nil {
		return Classify(fmt.Errorf("record migration %d: %w", m.Version, err))
	}
	return Classify(tx.Commit())
}

func verifyForeignKeyIntegrity(ctx context.Context, tx *sql.Tx, version int) error {
	rows, err := tx.QueryContext(ctx, `PRAGMA foreign_key_check`)
	if err != nil {
		return Classify(fmt.Errorf("foreign key check for migration %d: %w", version, err))
	}
	defer func() { _ = rows.Close() }()
	if rows.Next() {
		var table, parent string
		var rowid, fkid sql.NullInt64
		if scanErr := rows.Scan(&table, &rowid, &parent, &fkid); scanErr != nil {
			return Classify(fmt.Errorf("scan foreign key check for migration %d: %w", version, scanErr))
		}
		return fault.New(ErrorCodeConstraintForeignKey,
			fmt.Sprintf("migration %d failed foreign key integrity check on table %q referencing %q", version, table, parent))
	}
	if err := rows.Err(); err != nil {
		return Classify(fmt.Errorf("iterate foreign key check for migration %d: %w", version, err))
	}
	return nil
}
