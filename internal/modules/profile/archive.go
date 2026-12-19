package profile

import (
	"context"
	"database/sql"
	"strings"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

type ArchiveFact struct {
	ID                      string
	OwnerID                 string
	AgentID                 string
	Category                string
	FactKey                 string
	FactValue               string
	ValueDigest             string
	Status                  string
	Origin                  string
	OwnerVerified           bool
	Confidence              float64
	ConfidencePolicyVersion string
	ConflictsWithID         *string
	SupersededByID          *string
	ValidFrom               *string
	ValidUntil              *string
	FadedAt                 *string
	TaintSource             *string
	CreatedAt               string
	UpdatedAt               string
}

func (s *SQLiteStore) ListOwnerFactsForArchive(ctx context.Context, ownerID string) ([]ArchiveFact, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "profile store must not be nil")
	}
	if strings.TrimSpace(ownerID) == "" {
		return nil, fault.New(ErrorCodeInvalidArgument, "owner id must not be empty")
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT id, owner_id, agent_id, category, fact_key, fact_value, value_digest,
		       status, origin, owner_verified, confidence, confidence_policy_version,
		       conflicts_with_id, superseded_by_id, valid_from, valid_until, faded_at,
		       taint_source, created_at, updated_at
		FROM profile_fact
		WHERE owner_id = ?
		ORDER BY created_at ASC, id ASC
	`, ownerID)
	if err != nil {
		return nil, sqlite.Classify(err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]ArchiveFact, 0)
	for rows.Next() {
		var rec ArchiveFact
		var ownerVerified int64
		var conflictsWith, supersededBy, validFrom, validUntil, fadedAt, taintSource sql.NullString
		if err := rows.Scan(
			&rec.ID, &rec.OwnerID, &rec.AgentID, &rec.Category, &rec.FactKey, &rec.FactValue, &rec.ValueDigest,
			&rec.Status, &rec.Origin, &ownerVerified, &rec.Confidence, &rec.ConfidencePolicyVersion,
			&conflictsWith, &supersededBy, &validFrom, &validUntil, &fadedAt,
			&taintSource, &rec.CreatedAt, &rec.UpdatedAt,
		); err != nil {
			return nil, sqlite.Classify(err)
		}
		rec.OwnerVerified = ownerVerified != 0
		if conflictsWith.Valid {
			v := conflictsWith.String
			rec.ConflictsWithID = &v
		}
		if supersededBy.Valid {
			v := supersededBy.String
			rec.SupersededByID = &v
		}
		if validFrom.Valid {
			v := validFrom.String
			rec.ValidFrom = &v
		}
		if validUntil.Valid {
			v := validUntil.String
			rec.ValidUntil = &v
		}
		if fadedAt.Valid {
			v := fadedAt.String
			rec.FadedAt = &v
		}
		if taintSource.Valid {
			v := taintSource.String
			rec.TaintSource = &v
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(err)
	}
	return out, nil
}

func (s *SQLiteStore) ImportArchiveFact(ctx context.Context, rec *ArchiveFact) (bool, error) {
	if s == nil || s.db == nil || rec == nil {
		return false, fault.New(ErrorCodeInvalidArgument, "profile store and fact must not be nil")
	}
	ownerVerified := 0
	if rec.OwnerVerified {
		ownerVerified = 1
	}
	var conflictsWith, supersededBy, validFrom, validUntil, fadedAt, taintSource any
	if rec.ConflictsWithID != nil {
		conflictsWith = *rec.ConflictsWithID
	}
	if rec.SupersededByID != nil {
		supersededBy = *rec.SupersededByID
	}
	if rec.ValidFrom != nil {
		validFrom = *rec.ValidFrom
	}
	if rec.ValidUntil != nil {
		validUntil = *rec.ValidUntil
	}
	if rec.FadedAt != nil {
		fadedAt = *rec.FadedAt
	}
	if rec.TaintSource != nil {
		taintSource = *rec.TaintSource
	}
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT OR IGNORE INTO profile_fact (
			id, owner_id, agent_id, category, fact_key, fact_value, value_digest,
			status, origin, owner_verified, confidence, confidence_policy_version,
			conflicts_with_id, superseded_by_id, valid_from, valid_until, faded_at,
			taint_source, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, rec.ID, rec.OwnerID, rec.AgentID, rec.Category, rec.FactKey, rec.FactValue, rec.ValueDigest,
		rec.Status, rec.Origin, ownerVerified, rec.Confidence, rec.ConfidencePolicyVersion,
		conflictsWith, supersededBy, validFrom, validUntil, fadedAt,
		taintSource, rec.CreatedAt, rec.UpdatedAt)
	if err != nil {
		return false, sqlite.Classify(err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, sqlite.Classify(err)
	}
	return n > 0, nil
}

func (s *SQLiteStore) DeleteOwnerFactForArchive(ctx context.Context, ownerID, factID string) (bool, error) {
	if s == nil || s.db == nil {
		return false, fault.New(ErrorCodeInvalidArgument, "profile store must not be nil")
	}
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		DELETE FROM profile_fact WHERE owner_id = ? AND id = ?
	`, ownerID, factID)
	if err != nil {
		return false, sqlite.Classify(err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, sqlite.Classify(err)
	}
	return n > 0, nil
}

func (s *SQLiteStore) DeleteOwnerEntityForArchive(ctx context.Context, ownerID, entityID string) (bool, error) {
	if s == nil || s.db == nil {
		return false, fault.New(ErrorCodeInvalidArgument, "profile store must not be nil")
	}
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		DELETE FROM profile_entity WHERE owner_id = ? AND id = ?
	`, ownerID, entityID)
	if err != nil {
		return false, sqlite.Classify(err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, sqlite.Classify(err)
	}
	return n > 0, nil
}
