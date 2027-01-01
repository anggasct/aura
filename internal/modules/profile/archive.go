package profile

import (
	"context"
	"database/sql"
	"strings"
	"time"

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
	ResumesID               *string
	ResumesUntil            *string
	ForgottenStatus         *string
	ValidFrom               *string
	ValidUntil              *string
	FadedAt                 *string
	TaintSource             *string
	CreatedAt               string
	UpdatedAt               string
}

type ArchiveEvidence struct {
	ID                    string
	FactID                string
	SourceEventID         *string
	SourceDocID           *string
	SourceDigest          string
	ExtractorProvider     *string
	ExtractorModel        *string
	ExtractorModelVersion *string
	PromptVersion         *string
	PromptDigest          *string
	ObservedAt            string
}

type ArchiveForgetTombstone struct {
	ID           string
	OwnerID      string
	AgentID      string
	ScopeKind    string
	Category     string
	FactKey      string
	ValueDigest  string
	EntityKey    string
	TopicQuery   string
	SourceCutoff string
	CreatedAt    string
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
		       taint_source, created_at, updated_at, resumes_id, resumes_until, forgotten_status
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
		var conflictsWith, supersededBy, validFrom, validUntil, fadedAt, taintSource, resumes, resumesUntil, forgotten sql.NullString
		if err := rows.Scan(
			&rec.ID, &rec.OwnerID, &rec.AgentID, &rec.Category, &rec.FactKey, &rec.FactValue, &rec.ValueDigest,
			&rec.Status, &rec.Origin, &ownerVerified, &rec.Confidence, &rec.ConfidencePolicyVersion,
			&conflictsWith, &supersededBy, &validFrom, &validUntil, &fadedAt,
			&taintSource, &rec.CreatedAt, &rec.UpdatedAt, &resumes, &resumesUntil, &forgotten,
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
		if forgotten.Valid {
			rec.ForgottenStatus = &forgotten.String
		}
		if resumes.Valid {
			rec.ResumesID = &resumes.String
			if resumesUntil.Valid {
				rec.ResumesUntil = &resumesUntil.String
			}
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
	var validFrom, validUntil, fadedAt, taintSource any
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
	var forgotten any
	if rec.ForgottenStatus != nil && profileStatuses[*rec.ForgottenStatus] {
		forgotten = *rec.ForgottenStatus
	}
	status := rec.Status
	if status == StatusActive && rec.ValidFrom != nil {
		// Archives from before plans had a status of their own.
		if start, err := sqlite.ParseTime(*rec.ValidFrom); err == nil {
			status = statusFor(&start, nil, time.Now())
			if status == StatusScheduled && rec.ValidUntil != nil {
				// A plan that was replaced before it started is history.
				if end, err := sqlite.ParseTime(*rec.ValidUntil); err == nil && !start.Before(end) {
					status = StatusSuperseded
				}
			}
		}
	}
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT OR IGNORE INTO profile_fact (
			id, owner_id, agent_id, category, fact_key, fact_value, value_digest,
			status, origin, owner_verified, confidence, confidence_policy_version,
			conflicts_with_id, superseded_by_id, valid_from, valid_until, faded_at,
			taint_source, created_at, updated_at, forgotten_status
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULL, NULL, ?, ?, ?, ?, ?, ?, ?)
	`, rec.ID, rec.OwnerID, rec.AgentID, rec.Category, rec.FactKey, rec.FactValue, rec.ValueDigest,
		status, rec.Origin, ownerVerified, rec.Confidence, rec.ConfidencePolicyVersion,
		validFrom, validUntil, fadedAt, taintSource, rec.CreatedAt, rec.UpdatedAt, forgotten)
	if err != nil {
		return false, sqlite.Classify(err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, sqlite.Classify(err)
	}
	return n > 0, nil
}

func (s *SQLiteStore) UpdateArchiveFactLinks(ctx context.Context, ownerID, factID string, conflictsWithID, supersededByID, resumesID, resumesUntil *string) error {
	if s == nil || s.db == nil {
		return fault.New(ErrorCodeInvalidArgument, "profile store must not be nil")
	}
	var cw, sb, resumes, until any
	if conflictsWithID != nil {
		cw = *conflictsWithID
	}
	if supersededByID != nil {
		sb = *supersededByID
	}
	if resumesID != nil {
		resumes = *resumesID
		if resumesUntil != nil {
			until = *resumesUntil
		}
	}
	if _, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE profile_fact
		SET conflicts_with_id = COALESCE(?, conflicts_with_id),
		    superseded_by_id = COALESCE(?, superseded_by_id),
		    resumes_id = COALESCE(?, resumes_id),
		    resumes_until = COALESCE(?, resumes_until)
		WHERE owner_id = ? AND id = ?
	`, cw, sb, resumes, until, ownerID, factID); err != nil {
		return sqlite.Classify(err)
	}
	if supersededByID != nil {
		return s.reopenLinked(ctx, ownerID, *supersededByID, time.Now())
	}
	return nil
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

func (s *SQLiteStore) ListOwnerEvidenceForArchive(ctx context.Context, ownerID string) ([]ArchiveEvidence, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "profile store must not be nil")
	}
	if strings.TrimSpace(ownerID) == "" {
		return nil, fault.New(ErrorCodeInvalidArgument, "owner id must not be empty")
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT pe.id, pe.fact_id, pe.source_event_id, pe.source_doc_id, pe.source_digest,
		       pe.extractor_provider, pe.extractor_model, pe.extractor_model_version,
		       pe.prompt_version, pe.prompt_digest, pe.observed_at
		FROM profile_evidence pe
		INNER JOIN profile_fact pf ON pf.id = pe.fact_id
		WHERE pf.owner_id = ?
		ORDER BY pe.observed_at ASC, pe.id ASC
	`, ownerID)
	if err != nil {
		return nil, sqlite.Classify(err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]ArchiveEvidence, 0)
	for rows.Next() {
		var rec ArchiveEvidence
		var srcEvent, srcDoc, extProv, extModel, extVer, promptVer, promptDigest sql.NullString
		if err := rows.Scan(
			&rec.ID, &rec.FactID, &srcEvent, &srcDoc, &rec.SourceDigest,
			&extProv, &extModel, &extVer, &promptVer, &promptDigest, &rec.ObservedAt,
		); err != nil {
			return nil, sqlite.Classify(err)
		}
		if srcEvent.Valid {
			v := srcEvent.String
			rec.SourceEventID = &v
		}
		if srcDoc.Valid {
			v := srcDoc.String
			rec.SourceDocID = &v
		}
		if extProv.Valid {
			v := extProv.String
			rec.ExtractorProvider = &v
		}
		if extModel.Valid {
			v := extModel.String
			rec.ExtractorModel = &v
		}
		if extVer.Valid {
			v := extVer.String
			rec.ExtractorModelVersion = &v
		}
		if promptVer.Valid {
			v := promptVer.String
			rec.PromptVersion = &v
		}
		if promptDigest.Valid {
			v := promptDigest.String
			rec.PromptDigest = &v
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(err)
	}
	return out, nil
}

func (s *SQLiteStore) ImportArchiveEvidence(ctx context.Context, rec *ArchiveEvidence) (bool, error) {
	if s == nil || s.db == nil || rec == nil {
		return false, fault.New(ErrorCodeInvalidArgument, "profile store and evidence must not be nil")
	}
	var srcEvent, srcDoc, extProv, extModel, extVer, promptVer, promptDigest any
	if rec.SourceEventID != nil {
		srcEvent = *rec.SourceEventID
	}
	if rec.SourceDocID != nil {
		srcDoc = *rec.SourceDocID
	}
	if rec.ExtractorProvider != nil {
		extProv = *rec.ExtractorProvider
	}
	if rec.ExtractorModel != nil {
		extModel = *rec.ExtractorModel
	}
	if rec.ExtractorModelVersion != nil {
		extVer = *rec.ExtractorModelVersion
	}
	if rec.PromptVersion != nil {
		promptVer = *rec.PromptVersion
	}
	if rec.PromptDigest != nil {
		promptDigest = *rec.PromptDigest
	}
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT OR IGNORE INTO profile_evidence (
			id, fact_id, source_event_id, source_doc_id, source_digest,
			extractor_provider, extractor_model, extractor_model_version,
			prompt_version, prompt_digest, observed_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, rec.ID, rec.FactID, srcEvent, srcDoc, rec.SourceDigest,
		extProv, extModel, extVer, promptVer, promptDigest, rec.ObservedAt)
	if err != nil {
		return false, sqlite.Classify(err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, sqlite.Classify(err)
	}
	return n > 0, nil
}

func (s *SQLiteStore) ListOwnerForgetTombstonesForArchive(ctx context.Context, ownerID string) ([]ArchiveForgetTombstone, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "profile store must not be nil")
	}
	if strings.TrimSpace(ownerID) == "" {
		return nil, fault.New(ErrorCodeInvalidArgument, "owner id must not be empty")
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT id, owner_id, agent_id, scope_kind, category, fact_key,
		       value_digest, entity_key, topic_query, source_cutoff_at, created_at
		FROM profile_forget_tombstone
		WHERE owner_id = ?
		ORDER BY created_at ASC, id ASC
	`, ownerID)
	if err != nil {
		return nil, sqlite.Classify(err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]ArchiveForgetTombstone, 0)
	for rows.Next() {
		var rec ArchiveForgetTombstone
		if err := rows.Scan(
			&rec.ID, &rec.OwnerID, &rec.AgentID, &rec.ScopeKind, &rec.Category, &rec.FactKey,
			&rec.ValueDigest, &rec.EntityKey, &rec.TopicQuery, &rec.SourceCutoff, &rec.CreatedAt,
		); err != nil {
			return nil, sqlite.Classify(err)
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(err)
	}
	return out, nil
}

func (s *SQLiteStore) ImportArchiveForgetTombstone(ctx context.Context, rec *ArchiveForgetTombstone) (bool, error) {
	if s == nil || s.db == nil || rec == nil {
		return false, fault.New(ErrorCodeInvalidArgument, "profile store and forget tombstone must not be nil")
	}
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT OR IGNORE INTO profile_forget_tombstone (
			id, owner_id, agent_id, scope_kind, category, fact_key,
			value_digest, entity_key, topic_query, source_cutoff_at, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, rec.ID, rec.OwnerID, rec.AgentID, rec.ScopeKind, rec.Category, rec.FactKey,
		rec.ValueDigest, rec.EntityKey, rec.TopicQuery, rec.SourceCutoff, rec.CreatedAt)
	if err != nil {
		return false, sqlite.Classify(err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, sqlite.Classify(err)
	}
	return n > 0, nil
}

func (s *SQLiteStore) DeleteSessionEvidenceForArchive(ctx context.Context, ownerID, sessionID string) error {
	if s == nil || s.db == nil {
		return fault.New(ErrorCodeInvalidArgument, "profile store must not be nil")
	}
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		DELETE FROM profile_evidence
		WHERE fact_id IN (SELECT id FROM profile_fact WHERE owner_id = ?)
		  AND source_event_id IN (SELECT id FROM runtime_event WHERE session_id = ?)
	`, ownerID, sessionID)
	if err != nil {
		return sqlite.Classify(err)
	}
	return nil
}

func (s *SQLiteStore) DeleteDocumentEvidenceForArchive(ctx context.Context, ownerID, documentID string) error {
	if s == nil || s.db == nil {
		return fault.New(ErrorCodeInvalidArgument, "profile store must not be nil")
	}
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		DELETE FROM profile_evidence
		WHERE fact_id IN (SELECT id FROM profile_fact WHERE owner_id = ?)
		  AND source_doc_id = ?
	`, ownerID, documentID)
	if err != nil {
		return sqlite.Classify(err)
	}
	return nil
}
