package security

import (
	"cmp"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/tools"
)

type ExceptionEffect string

const (
	ExceptionEffectAlwaysAsk ExceptionEffect = "always_ask"
	ExceptionEffectNever     ExceptionEffect = "never"
)

func (e ExceptionEffect) Valid() bool {
	return e == ExceptionEffectAlwaysAsk || e == ExceptionEffectNever
}

type Exception struct {
	ID        string            `json:"id"`
	OwnerID   string            `json:"owner_id"`
	Action    tools.SafetyGroup `json:"action"`
	AppID     string            `json:"app_id,omitempty"`
	Effect    ExceptionEffect   `json:"effect"`
	CreatedAt time.Time         `json:"created_at"`
	CreatedOn string            `json:"created_on"`
}

type AddExceptionRequest struct {
	OwnerID   string
	Action    tools.SafetyGroup
	AppID     string
	Effect    ExceptionEffect
	CreatedOn string
}

type ExceptionStore struct {
	db  *sql.DB
	now func() time.Time
}

func NewExceptionStore(db *sql.DB, now func() time.Time) *ExceptionStore {
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	return &ExceptionStore{db: db, now: now}
}

func (s *ExceptionStore) Add(ctx context.Context, req *AddExceptionRequest) (Exception, error) {
	if s == nil || s.db == nil {
		return Exception{}, Errorf(ErrorCodeStorageFailed, "security exception store is unavailable")
	}
	if ctx == nil || req == nil {
		return Exception{}, Errorf(ErrorCodeInvalidArgument, "exception request is required")
	}
	ownerID := cmp.Or(strings.TrimSpace(req.OwnerID), principal.OwnerID)
	action := tools.SafetyGroup(strings.ToLower(strings.TrimSpace(string(req.Action))))
	if !action.Valid() {
		return Exception{}, Errorf(ErrorCodeInvalidArgument, "action must be one of messaging, deletion, commands, external_files, home_devices, or app_tool")
	}
	appID := strings.TrimSpace(req.AppID)
	if action == tools.SafetyGroupAppTool && appID == "" {
		return Exception{}, Errorf(ErrorCodeInvalidArgument, "app_id is required when action is app_tool")
	}
	if action != tools.SafetyGroupAppTool && appID != "" {
		return Exception{}, Errorf(ErrorCodeInvalidArgument, "app_id is only allowed when action is app_tool")
	}
	effect := ExceptionEffect(strings.ToLower(strings.TrimSpace(string(req.Effect))))
	if !effect.Valid() {
		return Exception{}, Errorf(ErrorCodeInvalidArgument, "effect must be always_ask or never")
	}
	createdOn := cmp.Or(strings.TrimSpace(req.CreatedOn), "owner")
	now := s.now().UTC()
	var buf [12]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return Exception{}, fault.Wrap(ErrorCodeStorageFailed, "generate exception id", err)
	}
	id := "exc_" + hex.EncodeToString(buf[:])

	conn := sqlite.Conn(ctx, s.db)
	var storedID, storedCreatedAt, storedCreatedOn string
	err := conn.QueryRowContext(
		ctx,
		`INSERT INTO security_exception (id, owner_id, action, app_id, effect, created_at, created_on)
		 VALUES (?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(owner_id, action, app_id) DO UPDATE SET
			effect = excluded.effect,
			created_at = excluded.created_at,
			created_on = excluded.created_on
		 RETURNING id, created_at, created_on`,
		id, ownerID, string(action), appID, string(effect), sqlite.FormatTime(now), createdOn,
	).Scan(&storedID, &storedCreatedAt, &storedCreatedOn)
	if err != nil {
		return Exception{}, fault.Wrap(ErrorCodeStorageFailed, "save security exception", sqlite.Classify(err))
	}
	parsedCreated, err := sqlite.ParseTime(storedCreatedAt)
	if err != nil {
		parsedCreated = now
	}
	return Exception{
		ID:        storedID,
		OwnerID:   ownerID,
		Action:    action,
		AppID:     appID,
		Effect:    effect,
		CreatedAt: parsedCreated.UTC(),
		CreatedOn: storedCreatedOn,
	}, nil
}

func (s *ExceptionStore) Remove(ctx context.Context, ownerID, id string) (bool, error) {
	if s == nil || s.db == nil {
		return false, Errorf(ErrorCodeStorageFailed, "security exception store is unavailable")
	}
	owner := cmp.Or(strings.TrimSpace(ownerID), principal.OwnerID)
	trimmedID := strings.TrimSpace(id)
	if trimmedID == "" {
		return false, Errorf(ErrorCodeInvalidArgument, "exception id is required")
	}
	conn := sqlite.Conn(ctx, s.db)
	res, err := conn.ExecContext(ctx, `DELETE FROM security_exception WHERE owner_id = ? AND id = ?`, owner, trimmedID)
	if err != nil {
		return false, fault.Wrap(ErrorCodeStorageFailed, "delete security exception", sqlite.Classify(err))
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, fault.Wrap(ErrorCodeStorageFailed, "delete security exception rows affected", err)
	}
	return affected > 0, nil
}

func (s *ExceptionStore) List(ctx context.Context, ownerID string) ([]Exception, error) {
	if s == nil || s.db == nil {
		return nil, Errorf(ErrorCodeStorageFailed, "security exception store is unavailable")
	}
	owner := cmp.Or(strings.TrimSpace(ownerID), principal.OwnerID)
	conn := sqlite.Conn(ctx, s.db)
	rows, err := conn.QueryContext(
		ctx,
		`SELECT id, owner_id, action, app_id, effect, created_at, created_on
		 FROM security_exception
		 WHERE owner_id = ?
		 ORDER BY created_at DESC, id ASC`,
		owner,
	)
	if err != nil {
		return nil, fault.Wrap(ErrorCodeStorageFailed, "list security exceptions", sqlite.Classify(err))
	}
	defer func() { _ = rows.Close() }()
	var out []Exception
	for rows.Next() {
		var rec Exception
		var actionRaw, effectRaw, createdRaw string
		if err := rows.Scan(&rec.ID, &rec.OwnerID, &actionRaw, &rec.AppID, &effectRaw, &createdRaw, &rec.CreatedOn); err != nil {
			return nil, fault.Wrap(ErrorCodeStorageFailed, "scan security exception", err)
		}
		rec.Action = tools.SafetyGroup(actionRaw)
		rec.Effect = ExceptionEffect(effectRaw)
		if parsed, pErr := sqlite.ParseTime(createdRaw); pErr == nil {
			rec.CreatedAt = parsed.UTC()
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, fault.Wrap(ErrorCodeStorageFailed, "iterate security exceptions", err)
	}
	return out, nil
}

func (s *ExceptionStore) Evaluate(ctx context.Context, ownerID string, group tools.SafetyGroup, appID string) (ExceptionEffect, string, error) {
	if s == nil || s.db == nil {
		return "", "", Errorf(ErrorCodeStorageFailed, "security exception store is unavailable")
	}
	if !group.Valid() {
		return "", "", nil
	}
	owner := cmp.Or(strings.TrimSpace(ownerID), principal.OwnerID)
	targetApp := ""
	if group == tools.SafetyGroupAppTool {
		targetApp = strings.TrimSpace(appID)
		if targetApp == "" {
			return "", "", nil
		}
	}
	conn := sqlite.Conn(ctx, s.db)
	rows, err := conn.QueryContext(
		ctx,
		`SELECT id, effect
		 FROM security_exception
		 WHERE owner_id = ? AND action = ? AND app_id = ?`,
		owner, string(group), targetApp,
	)
	if err != nil {
		return "", "", fault.Wrap(ErrorCodeStorageFailed, "evaluate security exception", sqlite.Classify(err))
	}
	defer func() { _ = rows.Close() }()
	var matchedEffect ExceptionEffect
	var matchedID string
	for rows.Next() {
		var id, effRaw string
		if err := rows.Scan(&id, &effRaw); err != nil {
			return "", "", fault.Wrap(ErrorCodeStorageFailed, "scan security exception match", err)
		}
		eff := ExceptionEffect(effRaw)
		if eff == ExceptionEffectNever {
			return ExceptionEffectNever, id, nil
		}
		if eff == ExceptionEffectAlwaysAsk && matchedEffect == "" {
			matchedEffect = ExceptionEffectAlwaysAsk
			matchedID = id
		}
	}
	if err := rows.Err(); err != nil {
		return "", "", fault.Wrap(ErrorCodeStorageFailed, "iterate security exception matches", err)
	}
	return matchedEffect, matchedID, nil
}

func SafetyGroupLabel(group tools.SafetyGroup, appID string) string {
	switch group {
	case tools.SafetyGroupMessaging:
		return "Sending messages and emails"
	case tools.SafetyGroupDeletion:
		return "Deleting files and records"
	case tools.SafetyGroupCommands:
		return "Running commands and browser actions"
	case tools.SafetyGroupExternalFiles:
		return "Editing files outside the project"
	case tools.SafetyGroupHomeDevices:
		return "Controlling home devices"
	case tools.SafetyGroupAppTool:
		if strings.TrimSpace(appID) != "" {
			return "Connected app: " + strings.TrimSpace(appID)
		}
		return "Connected app tools"
	default:
		return string(group)
	}
}
