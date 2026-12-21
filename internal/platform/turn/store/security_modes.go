package turnstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/turn"
)

type SessionSecurityModes struct {
	ProjectID        string
	ApprovalMode     string
	SandboxMode      string
	SandboxExpiresAt *time.Time
}

type SetSessionSecurityModesRequest struct {
	OwnerID             string
	SessionID           string
	ApprovalMode        *string
	SandboxMode         *string
	SandboxExpiresAt    *time.Time
	UpdateSandboxExpiry bool
}

func isValidSessionApprovalOverride(mode string) bool {
	switch mode {
	case "", "strict", "auto_safe", "bypass":
		return true
	default:
		return false
	}
}

func isValidSessionSandboxOverride(mode string) bool {
	switch mode {
	case "", "enforce", "none":
		return true
	default:
		return false
	}
}

func (s *TurnStore) GetSessionSecurityModes(ctx context.Context, sessionID string) (SessionSecurityModes, bool, error) {
	if s == nil || s.db == nil {
		return SessionSecurityModes{}, false, errNilArgument("db")
	}
	id := strings.TrimSpace(sessionID)
	if id == "" {
		return SessionSecurityModes{}, false, nil
	}
	var projectID, approvalMode, sandboxMode, sandboxExpiresRaw sql.NullString
	err := sqlite.Conn(ctx, s.db).QueryRowContext(
		ctx,
		`SELECT project_id, approval_mode, sandbox_mode, sandbox_expires_at FROM session WHERE id = ?`,
		id,
	).Scan(&projectID, &approvalMode, &sandboxMode, &sandboxExpiresRaw)
	if errors.Is(err, sql.ErrNoRows) {
		return SessionSecurityModes{}, false, nil
	}
	if err != nil {
		return SessionSecurityModes{}, false, classify(fmt.Errorf("load session security modes %s: %w", id, err))
	}
	out := SessionSecurityModes{}
	if projectID.Valid {
		out.ProjectID = projectID.String
	}
	if approvalMode.Valid {
		out.ApprovalMode = approvalMode.String
	}
	if sandboxMode.Valid {
		out.SandboxMode = sandboxMode.String
	}
	if sandboxExpiresRaw.Valid {
		exp, pErr := sqlite.ParseTime(sandboxExpiresRaw.String)
		if pErr != nil {
			return SessionSecurityModes{}, false, fmt.Errorf("parse session sandbox_expires_at %s: %w", id, pErr)
		}
		expUTC := exp.UTC()
		out.SandboxExpiresAt = &expUTC
	}
	return out, true, nil
}

func (s *TurnStore) SetSessionSecurityModes(ctx context.Context, req *SetSessionSecurityModesRequest) (SessionSecurityModes, error) {
	if s == nil || s.db == nil {
		return SessionSecurityModes{}, errNilArgument("db")
	}
	if req == nil {
		return SessionSecurityModes{}, errNilArgument("request")
	}
	owner := strings.TrimSpace(req.OwnerID)
	if owner == "" {
		return SessionSecurityModes{}, fault.New(ErrorCodeInvalidArgument, "owner_id is required")
	}
	id := strings.TrimSpace(req.SessionID)
	if id == "" || turn.IsReservedSessionID(id) {
		return SessionSecurityModes{}, fault.New(ErrorCodeInvalidArgument, "invalid session id for security mode update")
	}

	var approvalVal string
	if req.ApprovalMode != nil {
		approvalVal = strings.ToLower(strings.TrimSpace(*req.ApprovalMode))
		if !isValidSessionApprovalOverride(approvalVal) {
			return SessionSecurityModes{}, fault.New(ErrorCodeInvalidArgument, "approval_mode must be strict, auto_safe, bypass, or empty")
		}
	}
	var sandboxVal string
	if req.SandboxMode != nil {
		sandboxVal = strings.ToLower(strings.TrimSpace(*req.SandboxMode))
		if !isValidSessionSandboxOverride(sandboxVal) {
			return SessionSecurityModes{}, fault.New(ErrorCodeInvalidArgument, "sandbox_mode must be enforce, none, or empty")
		}
	}

	var updated SessionSecurityModes
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		var sessionOwner string
		var projectID, curApproval, curSandbox, curExpires sql.NullString
		if err := conn.QueryRowContext(
			txCtx,
			`SELECT owner_id, project_id, approval_mode, sandbox_mode, sandbox_expires_at FROM session WHERE id = ?`,
			id,
		).Scan(&sessionOwner, &projectID, &curApproval, &curSandbox, &curExpires); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return fault.New(ErrorCodeSessionNotFound, "session not found")
			}
			return classify(fmt.Errorf("load session %s: %w", id, err))
		}
		if sessionOwner != owner {
			return fault.New(ErrorCodePolicyDenied, "session access denied")
		}

		nextApproval := curApproval
		if req.ApprovalMode != nil {
			if approvalVal == "" {
				nextApproval = sql.NullString{}
			} else {
				nextApproval = sql.NullString{String: approvalVal, Valid: true}
			}
		}

		nextSandbox := curSandbox
		nextExpires := curExpires
		if req.SandboxMode != nil {
			if sandboxVal == "" {
				nextSandbox = sql.NullString{}
				nextExpires = sql.NullString{}
			} else {
				nextSandbox = sql.NullString{String: sandboxVal, Valid: true}
				switch {
				case sandboxVal != "none":
					nextExpires = sql.NullString{}
				case req.UpdateSandboxExpiry && req.SandboxExpiresAt != nil && !req.SandboxExpiresAt.IsZero():
					nextExpires = sql.NullString{String: sqlite.FormatTime(req.SandboxExpiresAt.UTC()), Valid: true}
				default:
					nextExpires = sql.NullString{}
				}
			}
		} else if req.UpdateSandboxExpiry {
			if nextSandbox.Valid && nextSandbox.String == "none" && req.SandboxExpiresAt != nil && !req.SandboxExpiresAt.IsZero() {
				nextExpires = sql.NullString{String: sqlite.FormatTime(req.SandboxExpiresAt.UTC()), Valid: true}
			} else {
				nextExpires = sql.NullString{}
			}
		}

		now := sqlite.FormatTime(time.Now().UTC())
		res, err := conn.ExecContext(
			txCtx,
			`UPDATE session SET approval_mode = ?, sandbox_mode = ?, sandbox_expires_at = ?, updated_at = ? WHERE id = ? AND owner_id = ?`,
			nextApproval, nextSandbox, nextExpires, now, id, owner,
		)
		if err != nil {
			return classify(fmt.Errorf("update session security modes %s: %w", id, err))
		}
		rows, err := res.RowsAffected()
		if err != nil {
			return classify(err)
		}
		if rows == 0 {
			return fault.New(ErrorCodeSessionNotFound, "session not found")
		}

		updated = SessionSecurityModes{
			ProjectID:    projectID.String,
			ApprovalMode: nextApproval.String,
			SandboxMode:  nextSandbox.String,
		}
		if nextExpires.Valid {
			exp, pErr := sqlite.ParseTime(nextExpires.String)
			if pErr != nil {
				return fmt.Errorf("parse session sandbox_expires_at %s: %w", id, pErr)
			}
			expUTC := exp.UTC()
			updated.SandboxExpiresAt = &expUTC
		}
		return nil
	})
	if err != nil {
		return SessionSecurityModes{}, err
	}
	return updated, nil
}
