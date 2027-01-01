package profile

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

const (
	ConsolidationOutcomeOK           = "ok"
	ConsolidationOutcomeBudgetPaused = "budget_paused"
	ConsolidationOutcomeFailed       = "failed"
	ConsolidationOutcomeNoop         = "noop"
)

type ConsolidationCursor struct {
	OwnerID          string
	AgentID          string
	LastDocCreatedAt time.Time
	LastDocID        string
	LastRunAt        time.Time
	LastOutcome      string
	MergedCount      int64
	SupersededCount  int64
	DistilledCount   int64
	FadedCount       int64
}

func (s *SQLiteStore) GetConsolidationCursor(ctx context.Context, ownerID, agentID string) (ConsolidationCursor, bool, error) {
	if s == nil || s.db == nil {
		return ConsolidationCursor{}, false, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	var cur ConsolidationCursor
	var lastDocAtRaw, lastRunAtRaw string
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx,
		`SELECT owner_id, agent_id, last_doc_created_at, last_doc_id, last_run_at, last_outcome,
			merged_count, superseded_count, distilled_count, faded_count
		 FROM profile_consolidation_cursor
		 WHERE owner_id = ? AND agent_id = ?`,
		ownerID, normalizeAgentID(agentID),
	).Scan(
		&cur.OwnerID, &cur.AgentID, &lastDocAtRaw, &cur.LastDocID, &lastRunAtRaw, &cur.LastOutcome,
		&cur.MergedCount, &cur.SupersededCount, &cur.DistilledCount, &cur.FadedCount,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return ConsolidationCursor{}, false, nil
	}
	if err != nil {
		return ConsolidationCursor{}, false, sqlite.Classify(fmt.Errorf("get consolidation cursor: %w", err))
	}
	if strings.TrimSpace(lastDocAtRaw) != "" {
		parsed, err := sqlite.ParseTime(lastDocAtRaw)
		if err != nil {
			return ConsolidationCursor{}, false, fmt.Errorf("parse cursor last_doc_created_at: %w", err)
		}
		cur.LastDocCreatedAt = parsed.UTC()
	}
	if strings.TrimSpace(lastRunAtRaw) != "" {
		parsed, err := sqlite.ParseTime(lastRunAtRaw)
		if err != nil {
			return ConsolidationCursor{}, false, fmt.Errorf("parse cursor last_run_at: %w", err)
		}
		cur.LastRunAt = parsed.UTC()
	}
	return cur, true, nil
}

func (s *SQLiteStore) UpsertConsolidationCursor(ctx context.Context, cur *ConsolidationCursor) error {
	if s == nil || s.db == nil {
		return fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	if cur == nil {
		return fault.New(ErrorCodeInvalidArgument, "consolidation cursor must not be nil")
	}
	lastDocAt := ""
	if !cur.LastDocCreatedAt.IsZero() {
		lastDocAt = sqlite.FormatTime(cur.LastDocCreatedAt.UTC())
	}
	lastRunAt := sqlite.FormatTime(cur.LastRunAt.UTC())
	outcome := cmp.Or(cur.LastOutcome, ConsolidationOutcomeOK)
	if _, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`INSERT INTO profile_consolidation_cursor (
			owner_id, agent_id, last_doc_created_at, last_doc_id, last_run_at, last_outcome,
			merged_count, superseded_count, distilled_count, faded_count
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(owner_id, agent_id) DO UPDATE SET
			last_doc_created_at = excluded.last_doc_created_at,
			last_doc_id = excluded.last_doc_id,
			last_run_at = excluded.last_run_at,
			last_outcome = excluded.last_outcome,
			merged_count = excluded.merged_count,
			superseded_count = excluded.superseded_count,
			distilled_count = excluded.distilled_count,
			faded_count = excluded.faded_count`,
		cur.OwnerID, normalizeAgentID(cur.AgentID), lastDocAt, cur.LastDocID, lastRunAt, outcome,
		cur.MergedCount, cur.SupersededCount, cur.DistilledCount, cur.FadedCount,
	); err != nil {
		return sqlite.Classify(fmt.Errorf("upsert consolidation cursor: %w", err))
	}
	return nil
}

func (s *SQLiteStore) ListConsolidationCursorAgents(ctx context.Context, ownerID string) ([]string, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		`SELECT DISTINCT agent_id FROM profile_consolidation_cursor WHERE owner_id = ? ORDER BY agent_id ASC`,
		ownerID,
	)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list consolidation cursor agents: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var agents []string
	for rows.Next() {
		var agent string
		if err := rows.Scan(&agent); err != nil {
			return nil, sqlite.Classify(fmt.Errorf("scan consolidation cursor agent: %w", err))
		}
		agents = append(agents, agent)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list consolidation cursor agents: %w", err))
	}
	return agents, nil
}

func (s *SQLiteStore) ListLiveFactsForConsolidation(ctx context.Context, ownerID, agentID string) ([]Fact, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		`SELECT `+selectProfileFactColumns+`
		 FROM profile_fact
		 WHERE owner_id = ? AND agent_id = ? AND status IN ('candidate','active')
		 ORDER BY category ASC, owner_verified DESC, confidence DESC, created_at ASC, id ASC`,
		ownerID, normalizeAgentID(agentID),
	)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list live facts for consolidation: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var out []Fact
	for rows.Next() {
		f, err := scanProfileFact(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list live facts for consolidation: %w", err))
	}
	return out, nil
}

func (s *SQLiteStore) FactLatestObservedAt(ctx context.Context, factID string, fallback time.Time) (time.Time, error) {
	if s == nil || s.db == nil {
		return time.Time{}, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		`SELECT observed_at FROM profile_evidence WHERE fact_id = ?`, factID,
	)
	if err != nil {
		return time.Time{}, sqlite.Classify(fmt.Errorf("query evidence observed_at: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var latest time.Time
	hasAny := false
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return time.Time{}, sqlite.Classify(fmt.Errorf("scan evidence observed_at: %w", err))
		}
		parsed, err := sqlite.ParseTime(raw)
		if err != nil {
			return time.Time{}, fmt.Errorf("parse evidence observed_at: %w", err)
		}
		if !hasAny || parsed.After(latest) {
			latest = parsed.UTC()
			hasAny = true
		}
	}
	if err := rows.Err(); err != nil {
		return time.Time{}, sqlite.Classify(fmt.Errorf("query evidence observed_at: %w", err))
	}
	if !hasAny {
		return fallback.UTC(), nil
	}
	return latest, nil
}

func (s *SQLiteStore) ExpireScoped(ctx context.Context, ownerID string, agents []string, now time.Time) ([]Fact, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	if len(agents) == 0 {
		return []Fact{}, nil
	}
	var expired []Fact
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		ended, err := s.settle(txCtx, now)
		if err != nil {
			return err
		}
		expired = slices.DeleteFunc(ended, func(f Fact) bool {
			return f.OwnerID != ownerID || !agentInScope(f.NormalizedAgentID(), agents)
		})
		ids, err := s.expireScopedCandidateIDs(txCtx, ownerID, agents, now)
		if err != nil {
			return err
		}
		if len(ids) == 0 {
			return nil
		}
		nowUTC := now.UTC()
		conn := sqlite.Conn(txCtx, s.db)
		for _, id := range ids {
			f, ok, err := s.GetFact(txCtx, id)
			if err != nil {
				return err
			}
			if !ok || f.ValidUntil == nil || f.ValidUntil.After(nowUTC) {
				continue
			}
			if _, err := conn.ExecContext(txCtx,
				`UPDATE profile_fact SET status = 'expired', updated_at = ? WHERE id = ?`,
				sqlite.FormatTime(nowUTC), id,
			); err != nil {
				return sqlite.Classify(fmt.Errorf("expire scoped profile fact: %w", err))
			}
			f.Status = StatusExpired
			f.UpdatedAt = nowUTC
			expired = append(expired, f)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return expired, nil
}

func (s *SQLiteStore) expireScopedCandidateIDs(ctx context.Context, ownerID string, agents []string, now time.Time) ([]string, error) {
	clause, agentArgs := agentInClause("agent_id", agents)
	args := make([]any, 0, 2+len(agentArgs))
	args = append(args, ownerID)
	args = append(args, agentArgs...)
	args = append(args, sqlite.FormatTime(now.UTC()))
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		`SELECT id FROM profile_fact
		 WHERE owner_id = ? AND `+clause+`
		   AND status IN ('candidate','active')
		   AND valid_until IS NOT NULL
		   AND strftime('%Y-%m-%dT%H:%M:%fZ', valid_until) <= strftime('%Y-%m-%dT%H:%M:%fZ', ?)
		 ORDER BY id ASC`,
		args...,
	)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("expire scoped profile facts: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, sqlite.Classify(fmt.Errorf("expire scoped profile facts: %w", err))
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("expire scoped profile facts: %w", err))
	}
	return ids, nil
}

func (s *SQLiteStore) MergeDuplicateFact(ctx context.Context, winnerID, loserID string, now time.Time) (bool, error) {
	if s == nil || s.db == nil {
		return false, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	if winnerID == loserID {
		return false, fault.New(ErrorCodeProfileConflict, "cannot merge a fact into itself")
	}
	merged := false
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		winner, wOK, err := s.GetFact(txCtx, winnerID)
		if err != nil {
			return err
		}
		loser, lOK, err := s.GetFact(txCtx, loserID)
		if err != nil {
			return err
		}
		if !wOK || !lOK {
			return fault.New(ErrorCodeProfileNotFound, "fact does not exist")
		}
		if winner.Status != StatusCandidate && winner.Status != StatusActive {
			return fault.New(ErrorCodeProfileConflict, "cannot merge into a non-live winner fact")
		}
		if loser.OwnerVerified {
			return fault.New(ErrorCodeProfileConflict, "cannot merge an owner-verified fact as loser")
		}
		if loser.Status != StatusCandidate && loser.Status != StatusActive {
			return nil
		}
		conn := sqlite.Conn(txCtx, s.db)
		loserEvidence, err := s.ListEvidence(txCtx, loser.ID)
		if err != nil {
			return err
		}
		for i := range loserEvidence {
			ev := loserEvidence[i]
			ev.ID = ""
			if _, err := s.AddEvidence(txCtx, winner.ID, &ev); err != nil {
				return err
			}
		}
		if _, err := conn.ExecContext(txCtx,
			`INSERT OR IGNORE INTO profile_fact_entity (fact_id, entity_id, role, created_at)
			 SELECT ?1, entity_id, role, created_at FROM profile_fact_entity WHERE fact_id = ?2`,
			winner.ID, loser.ID,
		); err != nil {
			return sqlite.Classify(fmt.Errorf("merge fact entity links: %w", err))
		}
		if _, err := conn.ExecContext(txCtx,
			`DELETE FROM profile_fact_entity WHERE fact_id = ?`, loser.ID,
		); err != nil {
			return sqlite.Classify(fmt.Errorf("cleanup loser fact entity links: %w", err))
		}
		if !winner.OwnerVerified {
			var evCount int
			if err := conn.QueryRowContext(txCtx,
				`SELECT COUNT(*) FROM profile_evidence WHERE fact_id = ?`, winner.ID,
			).Scan(&evCount); err != nil {
				return sqlite.Classify(fmt.Errorf("count merged evidence: %w", err))
			}
			if evCount > 0 {
				nextConf := ConfidenceV1(evCount)
				if nextConf > winner.Confidence {
					winner.Confidence = nextConf
				}
			}
			if winner.TaintSource == "" && loser.TaintSource != "" {
				winner.TaintSource = loser.TaintSource
			}
		}
		winner.FadedAt = nil
		winner.UpdatedAt = now.UTC()
		if err := s.UpdateFact(txCtx, &winner); err != nil {
			return err
		}
		loser.Status = StatusRejected
		loser.ConflictsWithID = winner.ID
		loser.SupersededByID = ""
		loser.UpdatedAt = now.UTC()
		if err := s.UpdateFact(txCtx, &loser); err != nil {
			return err
		}
		merged = true
		return nil
	})
	return merged, err
}

func (s *SQLiteStore) listFadeCandidateIDs(ctx context.Context, ownerID, agentID string, maxConfidence float64, cutoff time.Time) ([]string, error) {
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		`SELECT id, updated_at FROM profile_fact
		 WHERE owner_id = ? AND agent_id = ?
		   AND owner_verified = 0
		   AND status IN ('candidate','active')
		   AND faded_at IS NULL
		   AND confidence <= ?
		 ORDER BY id ASC`,
		ownerID, normalizeAgentID(agentID), maxConfidence,
	)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("query stale profile facts: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var fadeIDs []string
	for rows.Next() {
		var id, updatedRaw string
		if err := rows.Scan(&id, &updatedRaw); err != nil {
			return nil, sqlite.Classify(fmt.Errorf("scan stale profile fact: %w", err))
		}
		updatedAt, err := sqlite.ParseTime(updatedRaw)
		if err != nil {
			return nil, fmt.Errorf("parse stale fact updated_at: %w", err)
		}
		if !updatedAt.After(cutoff) {
			fadeIDs = append(fadeIDs, id)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("query stale profile facts: %w", err))
	}
	return fadeIDs, nil
}

func (s *SQLiteStore) FadeStaleFacts(ctx context.Context, ownerID, agentID string, maxConfidence float64, cutoff, now time.Time) (int, error) {
	if s == nil || s.db == nil {
		return 0, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	if maxConfidence <= 0 {
		return 0, nil
	}
	faded := 0
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		fadeIDs, err := s.listFadeCandidateIDs(txCtx, ownerID, agentID, maxConfidence, cutoff)
		if err != nil {
			return err
		}
		if len(fadeIDs) == 0 {
			return nil
		}
		clause, idArgs := agentInClause("id", fadeIDs)
		formattedNow := sqlite.FormatTime(now.UTC())
		args := append([]any{formattedNow, formattedNow}, idArgs...)
		if _, err := sqlite.Conn(txCtx, s.db).ExecContext(txCtx,
			`UPDATE profile_fact SET faded_at = ?, updated_at = ? WHERE `+clause,
			args...,
		); err != nil {
			return sqlite.Classify(fmt.Errorf("fade stale profile facts: %w", err))
		}
		faded = len(fadeIDs)
		return nil
	})
	return faded, err
}

func (s *SQLiteStore) SweepTombstonedDerivedFacts(ctx context.Context, ownerID, agentID string, now time.Time) (int, error) {
	if s == nil || s.db == nil {
		return 0, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	swept := 0
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		candidates, err := s.listNonDeletedDerivedFacts(txCtx, ownerID, agentID)
		if err != nil {
			return err
		}
		var deleteIDs []string
		for i := range candidates {
			f := &candidates[i]
			observedAt, err := s.FactLatestObservedAt(txCtx, f.ID, f.CreatedAt)
			if err != nil {
				return err
			}
			links, err := s.ListFactEntities(txCtx, f.ID)
			if err != nil {
				return err
			}
			entityNames := make([]string, 0, len(links))
			for j := range links {
				entityNames = append(entityNames, links[j].CanonicalName)
			}
			blocked, err := s.IsTombstoned(txCtx, ownerID, agentID, f.Category, f.Key, f.Value, f.ValueDigest, entityNames, observedAt)
			if err != nil {
				return err
			}
			if blocked {
				deleteIDs = append(deleteIDs, f.ID)
			}
		}
		if len(deleteIDs) == 0 {
			return nil
		}
		slices.Sort(deleteIDs)
		if _, err := s.SoftDeleteFacts(txCtx, deleteIDs, nil, nil, now.UTC()); err != nil {
			return err
		}
		swept = len(deleteIDs)
		return nil
	})
	return swept, err
}

func (s *SQLiteStore) listNonDeletedDerivedFacts(ctx context.Context, ownerID, agentID string) ([]Fact, error) {
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		`SELECT `+selectProfileFactColumns+`
		 FROM profile_fact
		 WHERE owner_id = ? AND agent_id = ?
		   AND origin = 'derived'
		   AND owner_verified = 0
		   AND status != 'deleted'
		 ORDER BY id ASC`,
		ownerID, normalizeAgentID(agentID),
	)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list derived facts for tombstone sweep: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var out []Fact
	for rows.Next() {
		f, err := scanProfileFact(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list derived facts for tombstone sweep: %w", err))
	}
	return out, nil
}
