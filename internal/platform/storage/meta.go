package storage

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/sqlite"
)

const MetaKeyDataEpoch = "data_epoch"

func GetDataEpoch(ctx context.Context, db *sql.DB) (int64, error) {
	if db == nil {
		return 1, errNilArgument("database handle")
	}
	var hasTable int
	if err := sqlite.Conn(ctx, db).QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='storage_meta'`).Scan(&hasTable); err != nil {
		return 1, classify(err)
	}
	if hasTable == 0 {
		return 1, nil
	}
	var raw string
	err := sqlite.Conn(ctx, db).QueryRowContext(ctx, `SELECT value FROM storage_meta WHERE key = ?`, MetaKeyDataEpoch).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return 1, nil
	}
	if err != nil {
		return 1, classify(err)
	}
	epoch, parseErr := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if parseErr != nil {
		return 1, Errorf(ErrorCodeInvalidArgument, "invalid data_epoch value")
	}
	if epoch < 1 {
		return 1, nil
	}
	return epoch, nil
}

func SetDataEpoch(ctx context.Context, db *sql.DB, epoch int64) error {
	if db == nil {
		return errNilArgument("database handle")
	}
	if epoch < 1 {
		return Errorf(ErrorCodeInvalidArgument, "data_epoch must be at least 1")
	}
	now := sqlite.FormatTime(time.Now().UTC())
	_, err := sqlite.Conn(ctx, db).ExecContext(ctx, `
		INSERT INTO storage_meta (key, value, updated_at)
		VALUES (?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
		MetaKeyDataEpoch, strconv.FormatInt(epoch, 10), now,
	)
	if err != nil {
		return classify(err)
	}
	return nil
}

func IncrementDataEpoch(ctx context.Context, db *sql.DB) (int64, error) {
	if db == nil {
		return 0, errNilArgument("database handle")
	}
	var next int64
	err := sqlite.RunInTx(ctx, db, func(txCtx context.Context) error {
		cur, err := GetDataEpoch(txCtx, db)
		if err != nil {
			return err
		}
		next = cur + 1
		return SetDataEpoch(txCtx, db, next)
	})
	if err != nil {
		return 0, err
	}
	return next, nil
}
