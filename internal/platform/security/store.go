package security

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

type Override struct {
	ApprovalMode     ApprovalMode
	SandboxMode      SandboxMode
	SandboxExpiresAt *time.Time
	UpdatedAt        time.Time
	UpdatedBy        string
}

type Store struct {
	db  *sql.DB
	now func() time.Time
}

func NewStore(db *sql.DB, now func() time.Time) *Store {
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	return &Store{db: db, now: now}
}

func (s *Store) Load(ctx context.Context) (Override, bool, error) {
	if s == nil || s.db == nil {
		return Override{}, false, Errorf(ErrorCodeStorageFailed, "security override store is unavailable")
	}
	if ctx == nil {
		return Override{}, false, Errorf(ErrorCodeInvalidArgument, "context must not be nil")
	}
	conn := sqlite.Conn(ctx, s.db)
	var approvalRaw, sandboxRaw, sandboxExpiresRaw sql.NullString
	var updatedAtRaw, updatedBy string
	err := conn.QueryRowContext(
		ctx,
		`SELECT approval_mode, sandbox_mode, sandbox_expires_at, updated_at, updated_by FROM security_mode_override WHERE id = 1`,
	).Scan(&approvalRaw, &sandboxRaw, &sandboxExpiresRaw, &updatedAtRaw, &updatedBy)
	if errors.Is(err, sql.ErrNoRows) {
		return Override{}, false, nil
	}
	if err != nil {
		return Override{}, false, fault.Wrap(ErrorCodeStorageFailed, "load security mode override", sqlite.Classify(err))
	}
	var out Override
	if approvalRaw.Valid {
		mode := ApprovalMode(approvalRaw.String)
		if !mode.Valid() {
			return Override{}, false, Errorf(ErrorCodeStorageFailed, "stored approval mode override is invalid")
		}
		out.ApprovalMode = mode
	}
	if sandboxRaw.Valid {
		mode := SandboxMode(sandboxRaw.String)
		if !mode.Valid() {
			return Override{}, false, Errorf(ErrorCodeStorageFailed, "stored sandbox mode override is invalid")
		}
		out.SandboxMode = mode
	}
	if sandboxExpiresRaw.Valid {
		parsedExpiry, err := sqlite.ParseTime(sandboxExpiresRaw.String)
		if err != nil {
			return Override{}, false, fault.Wrap(ErrorCodeStorageFailed, "parse security sandbox expiry timestamp", err)
		}
		exp := parsedExpiry.UTC()
		out.SandboxExpiresAt = &exp
	}
	parsedTime, err := sqlite.ParseTime(updatedAtRaw)
	if err != nil {
		return Override{}, false, fault.Wrap(ErrorCodeStorageFailed, "parse security override timestamp", err)
	}
	out.UpdatedAt = parsedTime.UTC()
	out.UpdatedBy = updatedBy
	return out, true, nil
}

func (s *Store) SetApprovalMode(ctx context.Context, mode ApprovalMode, updatedBy string) (Override, error) {
	if !mode.Valid() {
		return Override{}, Errorf(ErrorCodeInvalidArgument, "approval mode must be strict, auto_safe, or bypass")
	}
	return s.upsert(ctx, &mode, nil, false, nil, updatedBy)
}

func (s *Store) SetSandboxMode(ctx context.Context, mode SandboxMode, updatedBy string) (Override, error) {
	return s.SetSandboxModeWithExpiry(ctx, mode, nil, updatedBy)
}

func (s *Store) SetSandboxModeWithExpiry(ctx context.Context, mode SandboxMode, expiresAt *time.Time, updatedBy string) (Override, error) {
	if !mode.Valid() {
		return Override{}, Errorf(ErrorCodeInvalidArgument, "sandbox mode must be enforce or none")
	}
	var cleanExpiry *time.Time
	if mode == SandboxModeNone {
		cleanExpiry = cloneTimePtr(expiresAt)
	}
	return s.upsert(ctx, nil, &mode, true, cleanExpiry, updatedBy)
}

func (s *Store) Reset(ctx context.Context) error {
	if s == nil || s.db == nil {
		return Errorf(ErrorCodeStorageFailed, "security override store is unavailable")
	}
	if ctx == nil {
		return Errorf(ErrorCodeInvalidArgument, "context must not be nil")
	}
	conn := sqlite.Conn(ctx, s.db)
	if _, err := conn.ExecContext(ctx, `DELETE FROM security_mode_override WHERE id = 1`); err != nil {
		return fault.Wrap(ErrorCodeStorageFailed, "reset security mode override", sqlite.Classify(err))
	}
	return nil
}

func (s *Store) upsert(ctx context.Context, approvalMode *ApprovalMode, sandboxMode *SandboxMode, updateExpiry bool, expiresAt *time.Time, updatedBy string) (Override, error) {
	if s == nil || s.db == nil {
		return Override{}, Errorf(ErrorCodeStorageFailed, "security override store is unavailable")
	}
	if ctx == nil {
		return Override{}, Errorf(ErrorCodeInvalidArgument, "context must not be nil")
	}
	actor := strings.TrimSpace(updatedBy)
	if actor == "" {
		actor = "owner"
	}
	var approvalArg, sandboxArg string
	if approvalMode != nil {
		approvalArg = string(*approvalMode)
	}
	if sandboxMode != nil {
		sandboxArg = string(*sandboxMode)
	}
	var expiryArg any
	if updateExpiry && expiresAt != nil && !expiresAt.IsZero() {
		expiryArg = sqlite.FormatTime(expiresAt.UTC())
	}
	updateExpiryFlag := 0
	if updateExpiry {
		updateExpiryFlag = 1
	}
	now := s.now().UTC()

	conn := sqlite.Conn(ctx, s.db)
	var approvalRaw, sandboxRaw, sandboxExpiresRaw sql.NullString
	var updatedAtRaw, storedActor string
	err := conn.QueryRowContext(
		ctx,
		`INSERT INTO security_mode_override (id, approval_mode, sandbox_mode, sandbox_expires_at, updated_at, updated_by)
		 VALUES (1, ?, ?, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET
			approval_mode = COALESCE(excluded.approval_mode, security_mode_override.approval_mode),
			sandbox_mode = COALESCE(excluded.sandbox_mode, security_mode_override.sandbox_mode),
			sandbox_expires_at = CASE WHEN ? = 1 THEN excluded.sandbox_expires_at ELSE security_mode_override.sandbox_expires_at END,
			updated_at = excluded.updated_at,
			updated_by = excluded.updated_by
		 RETURNING approval_mode, sandbox_mode, sandbox_expires_at, updated_at, updated_by`,
		nullableString(approvalArg),
		nullableString(sandboxArg),
		expiryArg,
		sqlite.FormatTime(now),
		actor,
		updateExpiryFlag,
	).Scan(&approvalRaw, &sandboxRaw, &sandboxExpiresRaw, &updatedAtRaw, &storedActor)
	if err != nil {
		return Override{}, fault.Wrap(ErrorCodeStorageFailed, "save security mode override", sqlite.Classify(err))
	}
	out := Override{
		UpdatedAt: now,
		UpdatedBy: storedActor,
	}
	if approvalRaw.Valid {
		out.ApprovalMode = ApprovalMode(approvalRaw.String)
	}
	if sandboxRaw.Valid {
		out.SandboxMode = SandboxMode(sandboxRaw.String)
	}
	if sandboxExpiresRaw.Valid {
		parsedExpiry, err := sqlite.ParseTime(sandboxExpiresRaw.String)
		if err != nil {
			return Override{}, fault.Wrap(ErrorCodeStorageFailed, "parse security sandbox expiry timestamp", err)
		}
		exp := parsedExpiry.UTC()
		out.SandboxExpiresAt = &exp
	}
	return out, nil
}

func nullableString(v string) any {
	if v == "" {
		return nil
	}
	return v
}
