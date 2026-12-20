package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"

	"github.com/anggasct/aura/internal/platform/fault"
)

type CheckpointMode string

const (
	CheckpointModePassive  CheckpointMode = "passive"
	CheckpointModeTruncate CheckpointMode = "truncate"
)

type WALCheckpointResult struct {
	Mode               CheckpointMode `json:"mode"`
	Busy               int            `json:"busy"`
	LogFrames          int            `json:"log_frames"`
	CheckpointedFrames int            `json:"checkpointed_frames"`
	WALBytesBefore     int64          `json:"wal_bytes_before"`
	WALBytesAfter      int64          `json:"wal_bytes_after"`
	FallbackToPassive  bool           `json:"fallback_to_passive"`
	Optimized          bool           `json:"optimized"`
}

func WALSizeBytes(dbPath string) (int64, error) {
	if dbPath == "" || dbPath == ":memory:" {
		return 0, nil
	}
	info, err := os.Lstat(dbPath + "-wal")
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, unavailable("inspect wal file", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return 0, unavailable("wal file is not a regular file", errors.New("unsafe wal file"))
	}
	return info.Size(), nil
}

func CheckpointWAL(ctx context.Context, db *sql.DB, dbPath string, mode CheckpointMode) (WALCheckpointResult, error) {
	if db == nil {
		return WALCheckpointResult{}, fault.New(ErrorCodeInvalidArgument, "database handle must not be nil")
	}
	if mode == "" {
		mode = CheckpointModeTruncate
	}
	if mode != CheckpointModePassive && mode != CheckpointModeTruncate {
		return WALCheckpointResult{}, fault.New(ErrorCodeInvalidArgument, fmt.Sprintf("invalid checkpoint mode %q", mode))
	}

	beforeBytes, err := WALSizeBytes(dbPath)
	if err != nil {
		return WALCheckpointResult{}, err
	}

	conn, err := db.Conn(ctx)
	if err != nil {
		return WALCheckpointResult{}, Classify(fmt.Errorf("acquire sqlite connection for wal checkpoint: %w", err))
	}
	defer func() { _ = conn.Close() }()

	res := WALCheckpointResult{
		Mode:           mode,
		WALBytesBefore: beforeBytes,
	}

	if _, optErr := conn.ExecContext(ctx, `PRAGMA optimize`); optErr != nil {
		return WALCheckpointResult{}, Classify(fmt.Errorf("pragma optimize: %w", optErr))
	}
	res.Optimized = true

	if mode == CheckpointModeTruncate {
		prevBusyTimeout := defaultBusyTimeoutMS
		_ = conn.QueryRowContext(ctx, `PRAGMA busy_timeout`).Scan(&prevBusyTimeout)
		if _, execErr := conn.ExecContext(ctx, `PRAGMA busy_timeout = 0`); execErr != nil {
			return WALCheckpointResult{}, Classify(fmt.Errorf("disable busy timeout for non-blocking checkpoint: %w", execErr))
		}
		defer func() {
			restoreCtx := context.WithoutCancel(ctx)
			_, _ = conn.ExecContext(restoreCtx, fmt.Sprintf("PRAGMA busy_timeout = %d", prevBusyTimeout))
		}()

		if scanErr := conn.QueryRowContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&res.Busy, &res.LogFrames, &res.CheckpointedFrames); scanErr != nil {
			return WALCheckpointResult{}, Classify(fmt.Errorf("wal checkpoint truncate: %w", scanErr))
		}
		if res.Busy != 0 {
			res.FallbackToPassive = true
			res.Mode = CheckpointModePassive
			if scanErr := conn.QueryRowContext(ctx, `PRAGMA wal_checkpoint(PASSIVE)`).Scan(&res.Busy, &res.LogFrames, &res.CheckpointedFrames); scanErr != nil {
				return WALCheckpointResult{}, Classify(fmt.Errorf("wal checkpoint passive fallback: %w", scanErr))
			}
		}
	} else {
		if scanErr := conn.QueryRowContext(ctx, `PRAGMA wal_checkpoint(PASSIVE)`).Scan(&res.Busy, &res.LogFrames, &res.CheckpointedFrames); scanErr != nil {
			return WALCheckpointResult{}, Classify(fmt.Errorf("wal checkpoint passive: %w", scanErr))
		}
	}

	afterBytes, err := WALSizeBytes(dbPath)
	if err != nil {
		return WALCheckpointResult{}, err
	}
	res.WALBytesAfter = afterBytes
	return res, nil
}

type IntegrityReport struct {
	IntegrityOK      bool
	ForeignKeysOK    bool
	SchemaVersion    int
	IntegrityDetails []string
	ForeignKeyRows   int
}

func VerifyIntegrity(ctx context.Context, db *sql.DB) (IntegrityReport, error) {
	if db == nil {
		return IntegrityReport{}, fault.New(ErrorCodeInvalidArgument, "database handle must not be nil")
	}

	report := IntegrityReport{
		IntegrityOK:   true,
		ForeignKeysOK: true,
	}

	rows, err := db.QueryContext(ctx, `PRAGMA integrity_check`)
	if err != nil {
		return IntegrityReport{}, Classify(fmt.Errorf("pragma integrity_check: %w", err))
	}
	defer func() { _ = rows.Close() }()

	sawRow := false
	for rows.Next() {
		sawRow = true
		var line string
		if scanErr := rows.Scan(&line); scanErr != nil {
			return IntegrityReport{}, Classify(fmt.Errorf("scan integrity_check: %w", scanErr))
		}
		if !strings.EqualFold(strings.TrimSpace(line), "ok") {
			report.IntegrityOK = false
			report.IntegrityDetails = append(report.IntegrityDetails, line)
		}
	}
	if iterErr := rows.Err(); iterErr != nil {
		return IntegrityReport{}, Classify(fmt.Errorf("iterate integrity_check: %w", iterErr))
	}
	if !sawRow {
		report.IntegrityOK = false
	}

	fkRows, err := db.QueryContext(ctx, `PRAGMA foreign_key_check`)
	if err != nil {
		return IntegrityReport{}, Classify(fmt.Errorf("pragma foreign_key_check: %w", err))
	}
	defer func() { _ = fkRows.Close() }()

	for fkRows.Next() {
		var table, parent string
		var rowID sql.NullInt64
		var fkid int
		if scanErr := fkRows.Scan(&table, &rowID, &parent, &fkid); scanErr != nil {
			return IntegrityReport{}, Classify(fmt.Errorf("scan foreign_key_check: %w", scanErr))
		}
		report.ForeignKeysOK = false
		report.ForeignKeyRows++
	}
	if iterErr := fkRows.Err(); iterErr != nil {
		return IntegrityReport{}, Classify(fmt.Errorf("iterate foreign_key_check: %w", iterErr))
	}

	if verErr := db.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migration`).Scan(&report.SchemaVersion); verErr != nil {
		var hasTable int
		checkErr := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='schema_migration'`).Scan(&hasTable)
		if checkErr == nil && hasTable == 0 {
			report.SchemaVersion = 0
		} else {
			return IntegrityReport{}, Classify(fmt.Errorf("read schema_migration version: %w", verErr))
		}
	}
	return report, nil
}
