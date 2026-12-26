package turnstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/turn"
)

type SessionSecurityModes struct {
	ProjectID         string
	ApprovalMode      string
	ApprovalExpiresAt *time.Time
	SandboxMode       string
	SandboxExpiresAt  *time.Time
}

type SetSessionSecurityModesRequest struct {
	OwnerID              string
	SessionID            string
	ApprovalMode         *string
	ApprovalExpiresAt    *time.Time
	UpdateApprovalExpiry bool
	SandboxMode          *string
	SandboxExpiresAt     *time.Time
	UpdateSandboxExpiry  bool
}

type SetSessionOptionsRequest struct {
	OwnerID    string
	SessionID  string
	Pace       *turn.SessionPace
	Model      *string
	Skill      *string
	Learn      *bool
	ClearLearn bool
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
	var projectID, approvalMode, approvalExpiresRaw, sandboxMode, sandboxExpiresRaw sql.NullString
	err := sqlite.Conn(ctx, s.db).QueryRowContext(
		ctx,
		`SELECT project_id, approval_mode, approval_expires_at, sandbox_mode, sandbox_expires_at FROM session WHERE id = ?`,
		id,
	).Scan(&projectID, &approvalMode, &approvalExpiresRaw, &sandboxMode, &sandboxExpiresRaw)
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
	if approvalExpiresRaw.Valid {
		exp, pErr := sqlite.ParseTime(approvalExpiresRaw.String)
		if pErr != nil {
			return SessionSecurityModes{}, false, fmt.Errorf("parse session approval_expires_at %s: %w", id, pErr)
		}
		expUTC := exp.UTC()
		out.ApprovalExpiresAt = &expUTC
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
		var projectID, curApproval, curApprovalExpires, curSandbox, curExpires sql.NullString
		if err := conn.QueryRowContext(
			txCtx,
			`SELECT owner_id, project_id, approval_mode, approval_expires_at, sandbox_mode, sandbox_expires_at FROM session WHERE id = ?`,
			id,
		).Scan(&sessionOwner, &projectID, &curApproval, &curApprovalExpires, &curSandbox, &curExpires); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return fault.New(ErrorCodeSessionNotFound, "session not found")
			}
			return classify(fmt.Errorf("load session %s: %w", id, err))
		}
		if sessionOwner != owner {
			return fault.New(ErrorCodePolicyDenied, "session access denied")
		}

		nextApproval := curApproval
		nextApprovalExpires := curApprovalExpires
		if req.ApprovalMode != nil {
			if approvalVal == "" {
				nextApproval = sql.NullString{}
				nextApprovalExpires = sql.NullString{}
			} else {
				nextApproval = sql.NullString{String: approvalVal, Valid: true}
				switch {
				case approvalVal != "bypass":
					nextApprovalExpires = sql.NullString{}
				case req.UpdateApprovalExpiry && req.ApprovalExpiresAt != nil && !req.ApprovalExpiresAt.IsZero():
					nextApprovalExpires = sql.NullString{String: sqlite.FormatTime(req.ApprovalExpiresAt.UTC()), Valid: true}
				case req.UpdateApprovalExpiry:
					nextApprovalExpires = sql.NullString{}
				}
			}
		} else if req.UpdateApprovalExpiry {
			if nextApproval.Valid && nextApproval.String == "bypass" && req.ApprovalExpiresAt != nil && !req.ApprovalExpiresAt.IsZero() {
				nextApprovalExpires = sql.NullString{String: sqlite.FormatTime(req.ApprovalExpiresAt.UTC()), Valid: true}
			} else {
				nextApprovalExpires = sql.NullString{}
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
			`UPDATE session SET approval_mode = ?, approval_expires_at = ?, sandbox_mode = ?, sandbox_expires_at = ?, updated_at = ? WHERE id = ? AND owner_id = ?`,
			nextApproval, nextApprovalExpires, nextSandbox, nextExpires, now, id, owner,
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
		if nextApprovalExpires.Valid {
			exp, pErr := sqlite.ParseTime(nextApprovalExpires.String)
			if pErr != nil {
				return fmt.Errorf("parse session approval_expires_at %s: %w", id, pErr)
			}
			expUTC := exp.UTC()
			updated.ApprovalExpiresAt = &expUTC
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

func (s *TurnStore) GetSessionOptions(ctx context.Context, sessionID string) (turn.SessionOptions, bool, error) {
	if s == nil || s.db == nil {
		return turn.SessionOptions{}, false, errNilArgument("db")
	}
	id := strings.TrimSpace(sessionID)
	if id == "" {
		return turn.SessionOptions{}, false, nil
	}
	var raw string
	err := sqlite.Conn(ctx, s.db).QueryRowContext(
		ctx,
		`SELECT options_json FROM session WHERE id = ?`,
		id,
	).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return turn.SessionOptions{}, false, nil
	}
	if err != nil {
		return turn.SessionOptions{}, false, classify(fmt.Errorf("load session options %s: %w", id, err))
	}
	var opts turn.SessionOptions
	if strings.TrimSpace(raw) != "" && strings.TrimSpace(raw) != "{}" {
		if uErr := json.Unmarshal([]byte(raw), &opts); uErr != nil {
			return turn.SessionOptions{}, false, fmt.Errorf("parse session options %s: %w", id, uErr)
		}
	}
	return opts, true, nil
}

func (s *TurnStore) SetSessionOptions(ctx context.Context, req *SetSessionOptionsRequest) (turn.SessionOptions, error) {
	if s == nil || s.db == nil {
		return turn.SessionOptions{}, errNilArgument("db")
	}
	if req == nil {
		return turn.SessionOptions{}, errNilArgument("request")
	}
	owner := strings.TrimSpace(req.OwnerID)
	if owner == "" {
		return turn.SessionOptions{}, fault.New(ErrorCodeInvalidArgument, "owner_id is required")
	}
	id := strings.TrimSpace(req.SessionID)
	if id == "" || turn.IsReservedSessionID(id) {
		return turn.SessionOptions{}, fault.New(ErrorCodeInvalidArgument, "invalid session id for options update")
	}
	if req.Pace != nil && !req.Pace.Valid() {
		return turn.SessionOptions{}, fault.New(ErrorCodeInvalidArgument, "pace must be fast, balanced, thorough, or empty")
	}

	var updated turn.SessionOptions
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		var sessionOwner, raw string
		if err := conn.QueryRowContext(
			txCtx,
			`SELECT owner_id, options_json FROM session WHERE id = ?`,
			id,
		).Scan(&sessionOwner, &raw); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return fault.New(ErrorCodeSessionNotFound, "session not found")
			}
			return classify(fmt.Errorf("load session %s: %w", id, err))
		}
		if sessionOwner != owner {
			return fault.New(ErrorCodePolicyDenied, "session access denied")
		}
		var opts turn.SessionOptions
		if strings.TrimSpace(raw) != "" && strings.TrimSpace(raw) != "{}" {
			if uErr := json.Unmarshal([]byte(raw), &opts); uErr != nil {
				return fmt.Errorf("parse session options %s: %w", id, uErr)
			}
		}
		if req.Pace != nil {
			p := turn.SessionPace(strings.ToLower(strings.TrimSpace(string(*req.Pace))))
			if p == turn.SessionPaceBalanced {
				p = ""
			}
			opts.Pace = p
		}
		if req.Model != nil {
			opts.Model = strings.TrimSpace(*req.Model)
		}
		if req.Skill != nil {
			opts.Skill = strings.TrimSpace(*req.Skill)
		}
		if req.ClearLearn {
			opts.Learn = nil
		} else if req.Learn != nil {
			v := *req.Learn
			opts.Learn = &v
		}
		encoded, mErr := json.Marshal(opts)
		if mErr != nil {
			return fmt.Errorf("marshal session options %s: %w", id, mErr)
		}
		learnInt := 1
		if opts.Learn != nil && !*opts.Learn {
			learnInt = 0
		}
		now := sqlite.FormatTime(time.Now().UTC())
		res, err := conn.ExecContext(
			txCtx,
			`UPDATE session SET options_json = ?, learn = ?, updated_at = ? WHERE id = ? AND owner_id = ?`,
			string(encoded), learnInt, now, id, owner,
		)
		if err != nil {
			return classify(fmt.Errorf("update session options %s: %w", id, err))
		}
		rows, err := res.RowsAffected()
		if err != nil {
			return classify(err)
		}
		if rows == 0 {
			return fault.New(ErrorCodeSessionNotFound, "session not found")
		}
		updated = opts
		return nil
	})
	if err != nil {
		return turn.SessionOptions{}, err
	}
	return updated, nil
}
