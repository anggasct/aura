package halt

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

type StopItem struct {
	Kind  string `json:"kind"`
	ID    string `json:"id,omitempty"`
	Label string `json:"label"`
	Count int    `json:"count,omitempty"`
}

type StopFailure struct {
	Kind   string `json:"kind"`
	ID     string `json:"id,omitempty"`
	Label  string `json:"label"`
	Reason string `json:"reason"`
}

type StopResult struct {
	Ended  []StopItem    `json:"ended"`
	Failed []StopFailure `json:"failed"`
}

type WaitingItem struct {
	Kind  string `json:"kind"`
	ID    string `json:"id"`
	Label string `json:"label"`
}

type ResumeResult struct {
	Waiting                 []WaitingItem `json:"waiting"`
	ConstitutionStillHalted bool          `json:"constitution_still_halted"`
}

type Record struct {
	OwnerID   string     `json:"owner_id"`
	HaltedAt  time.Time  `json:"halted_at"`
	HaltedOn  string     `json:"halted_on"`
	Reason    string     `json:"reason,omitempty"`
	Result    StopResult `json:"result"`
	ResumedAt *time.Time `json:"resumed_at,omitempty"`
}

func (r *Record) Active() bool {
	return r != nil && !r.HaltedAt.IsZero() && r.ResumedAt == nil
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

func normalizeOwnerID(ownerID string) string {
	trimmed := strings.TrimSpace(ownerID)
	if trimmed == "" {
		return principal.OwnerID
	}
	return trimmed
}

func (s *Store) SetHalted(ctx context.Context, ownerID, haltedOn, reason string) (Record, error) {
	if s == nil || s.db == nil {
		return Record{}, Errorf(ErrorCodeStorageFailed, "owner halt store is unavailable")
	}
	if ctx == nil {
		return Record{}, Errorf(ErrorCodeInvalidArgument, "context must not be nil")
	}
	owner := normalizeOwnerID(ownerID)
	device := strings.TrimSpace(haltedOn)
	if device == "" {
		device = "server"
	}
	cleanReason := strings.TrimSpace(reason)
	now := s.now().UTC()
	nowRaw := sqlite.FormatTime(now)
	emptyResult := `{"ended":[],"failed":[]}`

	conn := sqlite.Conn(ctx, s.db)
	_, err := conn.ExecContext(
		ctx,
		`INSERT INTO owner_halt (owner_id, halted_at, halted_on, reason, result_json, resumed_at)
		 VALUES (?, ?, ?, ?, ?, NULL)
		 ON CONFLICT(owner_id) DO UPDATE SET
			halted_at = excluded.halted_at,
			halted_on = excluded.halted_on,
			reason = excluded.reason,
			result_json = excluded.result_json,
			resumed_at = NULL`,
		owner, nowRaw, device, cleanReason, emptyResult,
	)
	if err != nil {
		return Record{}, fault.Wrap(ErrorCodeStorageFailed, "persist owner halt", sqlite.Classify(err))
	}
	return Record{
		OwnerID:  owner,
		HaltedAt: now,
		HaltedOn: device,
		Reason:   cleanReason,
		Result:   StopResult{Ended: []StopItem{}, Failed: []StopFailure{}},
	}, nil
}

func (s *Store) UpdateResult(ctx context.Context, ownerID string, res StopResult) error {
	if s == nil || s.db == nil {
		return Errorf(ErrorCodeStorageFailed, "owner halt store is unavailable")
	}
	if ctx == nil {
		return Errorf(ErrorCodeInvalidArgument, "context must not be nil")
	}
	if res.Ended == nil {
		res.Ended = []StopItem{}
	}
	if res.Failed == nil {
		res.Failed = []StopFailure{}
	}
	encoded, err := json.Marshal(res)
	if err != nil {
		return fault.Wrap(ErrorCodeStorageFailed, "marshal owner halt result", err)
	}
	conn := sqlite.Conn(ctx, s.db)
	if _, err := conn.ExecContext(
		ctx,
		`UPDATE owner_halt SET result_json = ? WHERE owner_id = ?`,
		string(encoded), normalizeOwnerID(ownerID),
	); err != nil {
		return fault.Wrap(ErrorCodeStorageFailed, "update owner halt result", sqlite.Classify(err))
	}
	return nil
}

func (s *Store) SetResumed(ctx context.Context, ownerID string) (Record, error) {
	if s == nil || s.db == nil {
		return Record{}, Errorf(ErrorCodeStorageFailed, "owner halt store is unavailable")
	}
	if ctx == nil {
		return Record{}, Errorf(ErrorCodeInvalidArgument, "context must not be nil")
	}
	owner := normalizeOwnerID(ownerID)
	now := s.now().UTC()
	nowRaw := sqlite.FormatTime(now)
	conn := sqlite.Conn(ctx, s.db)
	if _, err := conn.ExecContext(
		ctx,
		`UPDATE owner_halt SET resumed_at = ? WHERE owner_id = ? AND resumed_at IS NULL`,
		nowRaw, owner,
	); err != nil {
		return Record{}, fault.Wrap(ErrorCodeStorageFailed, "clear owner halt", sqlite.Classify(err))
	}
	rec, found, err := s.Load(ctx, owner)
	if err != nil {
		return Record{}, err
	}
	if !found {
		return Record{OwnerID: owner, ResumedAt: &now}, nil
	}
	return rec, nil
}

func (s *Store) Load(ctx context.Context, ownerID string) (Record, bool, error) {
	if s == nil || s.db == nil {
		return Record{}, false, Errorf(ErrorCodeStorageFailed, "owner halt store is unavailable")
	}
	if ctx == nil {
		return Record{}, false, Errorf(ErrorCodeInvalidArgument, "context must not be nil")
	}
	owner := normalizeOwnerID(ownerID)
	var haltedAtRaw, haltedOn, reason, resultRaw string
	var resumedAtRaw sql.NullString
	err := sqlite.Conn(ctx, s.db).QueryRowContext(
		ctx,
		`SELECT halted_at, halted_on, reason, result_json, resumed_at FROM owner_halt WHERE owner_id = ?`,
		owner,
	).Scan(&haltedAtRaw, &haltedOn, &reason, &resultRaw, &resumedAtRaw)
	if errors.Is(err, sql.ErrNoRows) {
		return Record{}, false, nil
	}
	if err != nil {
		return Record{}, false, fault.Wrap(ErrorCodeStorageFailed, "load owner halt", sqlite.Classify(err))
	}
	haltedAt, err := sqlite.ParseTime(haltedAtRaw)
	if err != nil {
		return Record{}, false, fault.Wrap(ErrorCodeStorageFailed, "parse owner halt halted_at", err)
	}
	rec := Record{
		OwnerID:  owner,
		HaltedAt: haltedAt.UTC(),
		HaltedOn: haltedOn,
		Reason:   reason,
		Result:   StopResult{Ended: []StopItem{}, Failed: []StopFailure{}},
	}
	if strings.TrimSpace(resultRaw) != "" && strings.TrimSpace(resultRaw) != "{}" {
		if uErr := json.Unmarshal([]byte(resultRaw), &rec.Result); uErr != nil {
			return Record{}, false, fault.Wrap(ErrorCodeStorageFailed, "parse owner halt result_json", uErr)
		}
		if rec.Result.Ended == nil {
			rec.Result.Ended = []StopItem{}
		}
		if rec.Result.Failed == nil {
			rec.Result.Failed = []StopFailure{}
		}
	}
	if resumedAtRaw.Valid {
		parsed, pErr := sqlite.ParseTime(resumedAtRaw.String)
		if pErr != nil {
			return Record{}, false, fault.Wrap(ErrorCodeStorageFailed, "parse owner halt resumed_at", pErr)
		}
		resumedUTC := parsed.UTC()
		rec.ResumedAt = &resumedUTC
	}
	return rec, true, nil
}

func (s *Store) IsHalted(ctx context.Context, ownerID string) (bool, error) {
	if s == nil || s.db == nil {
		return true, Errorf(ErrorCodeStorageFailed, "owner halt store is unavailable")
	}
	if ctx == nil {
		return true, Errorf(ErrorCodeInvalidArgument, "context must not be nil")
	}
	var active int
	err := sqlite.Conn(ctx, s.db).QueryRowContext(
		ctx,
		`SELECT 1 FROM owner_halt WHERE owner_id = ? AND resumed_at IS NULL`,
		normalizeOwnerID(ownerID),
	).Scan(&active)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return true, fault.Wrap(ErrorCodeStorageFailed, "query owner halt", sqlite.Classify(err))
	}
	return active == 1, nil
}
