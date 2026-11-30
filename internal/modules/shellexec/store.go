package shellexec

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

const (
	maxActiveAllowRules = 256
	allowRuleIDPrefix   = "ear_"
)

type AllowRule struct {
	ID        string    `json:"id"`
	Pattern   string    `json:"pattern"`
	Label     string    `json:"label"`
	CreatedAt time.Time `json:"created_at"`
	CreatedBy string    `json:"created_by"`
}

type AllowStore struct {
	db *sql.DB
}

func NewAllowStore(db *sql.DB) *AllowStore {
	return &AllowStore{db: db}
}

func (s *AllowStore) Add(ctx context.Context, pattern, createdBy string, now time.Time) (rule AllowRule, created bool, err error) {
	if s == nil || s.db == nil {
		return AllowRule{}, false, fault.New(ErrorCodeAllowStorageFailed, "exec allow store is not available")
	}
	canonical, label, err := ValidatePattern(pattern)
	if err != nil {
		return AllowRule{}, false, err
	}
	actor := strings.TrimSpace(createdBy)
	if actor == "" {
		return AllowRule{}, false, fault.New(ErrorCodeInvalidArgument, "created_by must not be empty")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}

	err = sqlite.RunInTx(ctx, s.db, func(ctx context.Context) error {
		q := sqlite.Conn(ctx, s.db)
		existing, found, err := queryActiveByPattern(ctx, q, canonical)
		if err != nil {
			return err
		}
		if found {
			rule = existing
			created = false
			return nil
		}
		var activeCount int
		if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM exec_allow_rule WHERE revoked_at IS NULL`).Scan(&activeCount); err != nil {
			return mapStoreError("count active rules", err)
		}
		if activeCount >= maxActiveAllowRules {
			return fault.New(ErrorCodeAllowLimitExceeded, fmt.Sprintf("active exec allowlist limit (%d) reached", maxActiveAllowRules))
		}
		id, err := newAllowRuleID()
		if err != nil {
			return fault.Wrap(ErrorCodeAllowStorageFailed, "generate allow rule id", err)
		}
		_, err = q.ExecContext(ctx,
			`INSERT INTO exec_allow_rule (id, pattern, label, created_at, created_by, revoked_at)
			 VALUES (?, ?, ?, ?, ?, NULL)`,
			id, canonical, label, sqlite.FormatTime(now), actor,
		)
		if err != nil {
			if fault.HasCode(sqlite.Classify(err), sqlite.ErrorCodeConstraintUnique) {
				existing, found, qerr := queryActiveByPattern(ctx, q, canonical)
				if qerr == nil && found {
					rule = existing
					created = false
					return nil
				}
			}
			return mapStoreError("insert allow rule", err)
		}
		rule = AllowRule{
			ID:        id,
			Pattern:   canonical,
			Label:     label,
			CreatedAt: now,
			CreatedBy: actor,
		}
		created = true
		return nil
	})
	return rule, created, err
}

func (s *AllowStore) HasActive(ctx context.Context, pattern string) (bool, error) {
	if s == nil || s.db == nil {
		return false, fault.New(ErrorCodeAllowStorageFailed, "exec allow store is not available")
	}
	canonical, _, err := ValidatePattern(pattern)
	if err != nil {
		return false, err
	}
	_, found, err := queryActiveByPattern(ctx, sqlite.Conn(ctx, s.db), canonical)
	return found, err
}

func (s *AllowStore) RecordScopedGrant(ctx context.Context, toolName, grantKey, ownerID string, now time.Time) error {
	if toolName != ToolName {
		return fault.New(ErrorCodeAllowInvalidPattern, "scoped grant tool is not supported")
	}
	canonical, ok := PatternFromScopedGrantKey(grantKey)
	if !ok {
		return fault.New(ErrorCodeAllowInvalidPattern, "invalid exec scoped grant key")
	}
	_, _, err := s.Add(ctx, canonical, ownerID, now)
	return err
}

func (s *AllowStore) CountActive(ctx context.Context) (int, error) {
	if s == nil || s.db == nil {
		return 0, fault.New(ErrorCodeAllowStorageFailed, "exec allow store is not available")
	}
	var count int
	if err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx,
		`SELECT COUNT(*) FROM exec_allow_rule WHERE revoked_at IS NULL`,
	).Scan(&count); err != nil {
		return 0, mapStoreError("count active allow rules", err)
	}
	return count, nil
}

func (s *AllowStore) ListActive(ctx context.Context) ([]AllowRule, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeAllowStorageFailed, "exec allow store is not available")
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		`SELECT id, pattern, label, created_at, created_by
		 FROM exec_allow_rule
		 WHERE revoked_at IS NULL
		 ORDER BY pattern ASC`,
	)
	if err != nil {
		return nil, mapStoreError("list active allow rules", err)
	}
	defer func() { _ = rows.Close() }()
	rules := make([]AllowRule, 0)
	for rows.Next() {
		var r AllowRule
		var createdRaw string
		if err := rows.Scan(&r.ID, &r.Pattern, &r.Label, &createdRaw, &r.CreatedBy); err != nil {
			return nil, mapStoreError("scan allow rule", err)
		}
		parsed, err := sqlite.ParseTime(createdRaw)
		if err != nil {
			return nil, fault.Wrap(ErrorCodeAllowStorageFailed, "parse allow rule timestamp", err)
		}
		r.CreatedAt = parsed.UTC()
		rules = append(rules, r)
	}
	if err := rows.Err(); err != nil {
		return nil, mapStoreError("iterate allow rules", err)
	}
	return rules, nil
}

func (s *AllowStore) Revoke(ctx context.Context, target string, now time.Time) (AllowRule, bool, error) {
	if s == nil || s.db == nil {
		return AllowRule{}, false, fault.New(ErrorCodeAllowStorageFailed, "exec allow store is not available")
	}
	trimmed := strings.TrimSpace(target)
	if trimmed == "" {
		return AllowRule{}, false, fault.New(ErrorCodeAllowInvalidPattern, "target must not be empty")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	normalized := normalizePatternWhitespace(trimmed)
	var revoked AllowRule
	found := false
	err := sqlite.RunInTx(ctx, s.db, func(ctx context.Context) error {
		q := sqlite.Conn(ctx, s.db)
		var r AllowRule
		var createdRaw string
		err := q.QueryRowContext(ctx,
			`SELECT id, pattern, label, created_at, created_by
			 FROM exec_allow_rule
			 WHERE revoked_at IS NULL AND (id = ? OR pattern = ?)
			 ORDER BY CASE WHEN id = ? THEN 0 ELSE 1 END
			 LIMIT 1`,
			trimmed, normalized, trimmed,
		).Scan(&r.ID, &r.Pattern, &r.Label, &createdRaw, &r.CreatedBy)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return mapStoreError("lookup allow rule", err)
		}
		parsed, err := sqlite.ParseTime(createdRaw)
		if err != nil {
			return fault.Wrap(ErrorCodeAllowStorageFailed, "parse allow rule timestamp", err)
		}
		r.CreatedAt = parsed.UTC()
		res, err := q.ExecContext(ctx,
			`UPDATE exec_allow_rule SET revoked_at = ? WHERE id = ? AND revoked_at IS NULL`,
			sqlite.FormatTime(now), r.ID,
		)
		if err != nil {
			return mapStoreError("revoke allow rule", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return mapStoreError("revoke allow rule rows affected", err)
		}
		if n > 0 {
			revoked = r
			found = true
		}
		return nil
	})
	return revoked, found, err
}

func queryActiveByPattern(ctx context.Context, q sqlite.Querier, pattern string) (AllowRule, bool, error) {
	var r AllowRule
	var createdRaw string
	err := q.QueryRowContext(ctx,
		`SELECT id, pattern, label, created_at, created_by
		 FROM exec_allow_rule
		 WHERE revoked_at IS NULL AND pattern = ?`,
		pattern,
	).Scan(&r.ID, &r.Pattern, &r.Label, &createdRaw, &r.CreatedBy)
	if errors.Is(err, sql.ErrNoRows) {
		return AllowRule{}, false, nil
	}
	if err != nil {
		return AllowRule{}, false, mapStoreError("query active allow rule", err)
	}
	parsed, err := sqlite.ParseTime(createdRaw)
	if err != nil {
		return AllowRule{}, false, fault.Wrap(ErrorCodeAllowStorageFailed, "parse allow rule timestamp", err)
	}
	r.CreatedAt = parsed.UTC()
	return r, true, nil
}

func newAllowRuleID() (string, error) {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	return allowRuleIDPrefix + hex.EncodeToString(buf[:]), nil
}

func mapStoreError(action string, err error) error {
	return fault.Wrap(ErrorCodeAllowStorageFailed, "exec allow store: "+action, sqlite.Classify(err))
}
