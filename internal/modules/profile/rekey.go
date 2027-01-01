package profile

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

type Rekeyer struct {
	db *sql.DB
}

func NewRekeyer(db *sql.DB) (*Rekeyer, error) {
	if db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	return &Rekeyer{db: db}, nil
}

func (r *Rekeyer) RekeyOwner(ctx context.Context, state *principal.RekeyState, move principal.OwnerMove) error {
	if r == nil || r.db == nil {
		return fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	if state == nil {
		return fault.New(ErrorCodeInvalidArgument, "rekey state must not be nil")
	}
	return sqlite.RunInTx(ctx, r.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, r.db)
		histResult, err := conn.ExecContext(txCtx,
			`UPDATE profile_fact SET owner_id = ?1
			 WHERE owner_id = ?2 AND status NOT IN ('candidate','active','scheduled')`,
			move.To, move.From,
		)
		if err != nil {
			return sqlite.Classify(err)
		}
		histAffected, err := histResult.RowsAffected()
		if err != nil {
			return sqlite.Classify(err)
		}
		liveResult, err := conn.ExecContext(txCtx,
			`UPDATE profile_fact SET owner_id = ?1
			 WHERE owner_id = ?2 AND status IN ('candidate','active','scheduled')
			 AND NOT EXISTS (
				SELECT 1 FROM profile_fact AS target
				WHERE target.owner_id = ?1
					AND target.agent_id = profile_fact.agent_id
					AND target.category = profile_fact.category
					AND target.fact_key = profile_fact.fact_key
					AND target.value_digest = profile_fact.value_digest
					AND target.status IN ('candidate','active','scheduled')
					AND (target.status = 'scheduled') = (profile_fact.status = 'scheduled')
			 )`,
			move.To, move.From,
		)
		if err != nil {
			return sqlite.Classify(err)
		}
		liveAffected, err := liveResult.RowsAffected()
		if err != nil {
			return sqlite.Classify(err)
		}
		if _, err := conn.ExecContext(txCtx,
			`UPDATE profile_fact SET conflicts_with_id = NULL
			 WHERE owner_id = ?1 AND conflicts_with_id IN (SELECT id FROM profile_fact WHERE owner_id = ?2)`,
			move.To, move.From,
		); err != nil {
			return sqlite.Classify(err)
		}
		if _, err := conn.ExecContext(txCtx,
			`UPDATE profile_fact SET superseded_by_id = NULL
			 WHERE owner_id = ?1 AND superseded_by_id IN (SELECT id FROM profile_fact WHERE owner_id = ?2)`,
			move.To, move.From,
		); err != nil {
			return sqlite.Classify(err)
		}
		if _, err := conn.ExecContext(txCtx,
			`UPDATE profile_fact SET resumes_id = NULL, resumes_until = NULL
			 WHERE owner_id = ?1 AND resumes_id IN (SELECT id FROM profile_fact WHERE owner_id = ?2)`,
			move.To, move.From,
		); err != nil {
			return sqlite.Classify(err)
		}
		if _, err := conn.ExecContext(txCtx,
			`UPDATE profile_fact SET conflicts_with_id = NULL
			 WHERE owner_id = ?1 AND conflicts_with_id IN (SELECT id FROM profile_fact WHERE owner_id = ?2)`,
			move.From, move.To,
		); err != nil {
			return sqlite.Classify(err)
		}
		if _, err := conn.ExecContext(txCtx,
			`UPDATE profile_fact SET superseded_by_id = NULL
			 WHERE owner_id = ?1 AND superseded_by_id IN (SELECT id FROM profile_fact WHERE owner_id = ?2)`,
			move.From, move.To,
		); err != nil {
			return sqlite.Classify(err)
		}
		if _, err := conn.ExecContext(txCtx,
			`UPDATE profile_fact SET resumes_id = NULL, resumes_until = NULL
			 WHERE owner_id = ?1 AND resumes_id IN (SELECT id FROM profile_fact WHERE owner_id = ?2)`,
			move.From, move.To,
		); err != nil {
			return sqlite.Classify(err)
		}
		if err := r.rekeyEntities(txCtx, move); err != nil {
			return err
		}
		if _, err := conn.ExecContext(txCtx,
			`UPDATE profile_forget_tombstone SET owner_id = ?1 WHERE owner_id = ?2`,
			move.To, move.From,
		); err != nil {
			return sqlite.Classify(err)
		}
		if err := r.rekeyCursors(txCtx, move); err != nil {
			return err
		}
		if err := state.Record(principal.RekeyLineProfileFacts, histAffected+liveAffected); err != nil {
			return err
		}
		var conflicts int64
		if err := conn.QueryRowContext(txCtx, `SELECT COUNT(*) FROM profile_fact WHERE owner_id = ?`, move.From).Scan(&conflicts); err != nil {
			return sqlite.Classify(err)
		}
		return state.Record(principal.RekeyLineProfileFactConflicts, conflicts)
	})
}

type rekeyEntityRow struct {
	id           string
	agentID      string
	kind         string
	canonical    string
	canonicalKey string
	aliasesJSON  string
	summary      string
	taint        sql.NullString
	createdAt    string
	updatedAt    string
	hasMoved     bool
	hasRemaining bool
	dstID        sql.NullString
	dstAliases   sql.NullString
	dstTaint     sql.NullString
	dstSummary   sql.NullString
}

func (r *Rekeyer) loadFromEntities(ctx context.Context, move principal.OwnerMove) ([]rekeyEntityRow, error) {
	conn := sqlite.Conn(ctx, r.db)
	rows, err := conn.QueryContext(ctx,
		`SELECT src.id, src.agent_id, src.kind, src.canonical_name, src.canonical_key,
			src.aliases_json, src.summary, src.taint_source, src.created_at, src.updated_at,
			EXISTS (
				SELECT 1 FROM profile_fact_entity fe
				JOIN profile_fact f ON f.id = fe.fact_id
				WHERE fe.entity_id = src.id AND f.owner_id = ?1
			) AS has_moved,
			EXISTS (
				SELECT 1 FROM profile_fact_entity fe
				JOIN profile_fact f ON f.id = fe.fact_id
				WHERE fe.entity_id = src.id AND f.owner_id = ?2
			) AS has_remaining,
			dst.id, dst.aliases_json, dst.taint_source, dst.summary
		 FROM profile_entity src
		 LEFT JOIN profile_entity dst
			ON dst.owner_id = ?1
			AND dst.agent_id = src.agent_id
			AND dst.kind = src.kind
			AND dst.canonical_key = src.canonical_key
		 WHERE src.owner_id = ?2
		 ORDER BY src.id ASC`,
		move.To, move.From,
	)
	if err != nil {
		return nil, sqlite.Classify(err)
	}
	defer func() { _ = rows.Close() }()
	var out []rekeyEntityRow
	for rows.Next() {
		var m rekeyEntityRow
		var hasMoved, hasRemaining int64
		if err := rows.Scan(
			&m.id, &m.agentID, &m.kind, &m.canonical, &m.canonicalKey,
			&m.aliasesJSON, &m.summary, &m.taint, &m.createdAt, &m.updatedAt,
			&hasMoved, &hasRemaining,
			&m.dstID, &m.dstAliases, &m.dstTaint, &m.dstSummary,
		); err != nil {
			return nil, sqlite.Classify(err)
		}
		m.hasMoved = hasMoved != 0
		m.hasRemaining = hasRemaining != 0
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(err)
	}
	return out, nil
}

func (r *Rekeyer) rekeyEntities(ctx context.Context, move principal.OwnerMove) error {
	conn := sqlite.Conn(ctx, r.db)
	entities, err := r.loadFromEntities(ctx, move)
	if err != nil {
		return err
	}
	for i := range entities {
		m := &entities[i]
		if m.hasRemaining && !m.hasMoved {
			continue
		}
		if !m.hasRemaining && !m.dstID.Valid {
			if _, err := conn.ExecContext(ctx,
				`UPDATE profile_entity SET owner_id = ?1 WHERE id = ?2`,
				move.To, m.id,
			); err != nil {
				return sqlite.Classify(err)
			}
			continue
		}
		targetID := m.dstID.String
		if m.dstID.Valid {
			var srcA, dstA []string
			if err := json.Unmarshal([]byte(m.aliasesJSON), &srcA); err != nil {
				return fmt.Errorf("decode source entity aliases: %w", err)
			}
			if err := json.Unmarshal([]byte(m.dstAliases.String), &dstA); err != nil {
				return fmt.Errorf("decode target entity aliases: %w", err)
			}
			merged := mergeAliases(dstA, srcA, m.canonicalKey)
			mergedRaw, err := json.Marshal(merged)
			if err != nil {
				return fmt.Errorf("encode merged entity aliases: %w", err)
			}
			nextTaint := m.dstTaint.String
			if nextTaint == "" && m.taint.String != "" {
				nextTaint = m.taint.String
			}
			nextSummary := m.dstSummary.String
			if nextSummary == "" && m.summary != "" {
				nextSummary = m.summary
			}
			if _, err := conn.ExecContext(ctx,
				`UPDATE profile_entity SET aliases_json = ?, taint_source = ?, summary = ? WHERE id = ?`,
				string(mergedRaw), nullProfileText(nextTaint), nextSummary, targetID,
			); err != nil {
				return sqlite.Classify(err)
			}
		} else {
			targetID = EntityID(move.To, m.agentID, m.kind, m.canonicalKey)
			if _, err := conn.ExecContext(ctx,
				`INSERT INTO profile_entity (
					id, owner_id, agent_id, kind, canonical_name, canonical_key,
					aliases_json, summary, taint_source, created_at, updated_at
				) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				targetID, move.To, m.agentID, m.kind, m.canonical, m.canonicalKey,
				m.aliasesJSON, m.summary, nullProfileText(m.taint.String), m.createdAt, m.updatedAt,
			); err != nil {
				return sqlite.Classify(err)
			}
		}
		if _, err := conn.ExecContext(ctx,
			`INSERT OR IGNORE INTO profile_fact_entity (fact_id, entity_id, role, created_at)
			 SELECT fe.fact_id, ?1, fe.role, fe.created_at
			 FROM profile_fact_entity fe
			 JOIN profile_fact f ON f.id = fe.fact_id
			 WHERE fe.entity_id = ?2 AND f.owner_id = ?3`,
			targetID, m.id, move.To,
		); err != nil {
			return sqlite.Classify(err)
		}
		if _, err := conn.ExecContext(ctx,
			`DELETE FROM profile_fact_entity
			 WHERE entity_id = ?1
			   AND fact_id IN (SELECT id FROM profile_fact WHERE owner_id = ?2)`,
			m.id, move.To,
		); err != nil {
			return sqlite.Classify(err)
		}
		if !m.hasRemaining {
			if _, err := conn.ExecContext(ctx,
				`DELETE FROM profile_entity WHERE id = ?`, m.id,
			); err != nil {
				return sqlite.Classify(err)
			}
		}
	}
	return nil
}

type rekeyCursorMerge struct {
	agentID string
	srcAt   string
	srcID   string
	srcM    int64
	srcS    int64
	srcD    int64
	srcF    int64
	dstAt   string
	dstID   string
	dstM    int64
	dstS    int64
	dstD    int64
	dstF    int64
}

func (r *Rekeyer) loadCursorMerges(ctx context.Context, move principal.OwnerMove) ([]rekeyCursorMerge, error) {
	conn := sqlite.Conn(ctx, r.db)
	rows, err := conn.QueryContext(ctx,
		`SELECT src.agent_id, src.last_doc_created_at, src.last_doc_id, src.merged_count, src.superseded_count, src.distilled_count, src.faded_count,
			dst.last_doc_created_at, dst.last_doc_id, dst.merged_count, dst.superseded_count, dst.distilled_count, dst.faded_count
		 FROM profile_consolidation_cursor src
		 JOIN profile_consolidation_cursor dst
			ON dst.owner_id = ?1 AND dst.agent_id = src.agent_id
		 WHERE src.owner_id = ?2`,
		move.To, move.From,
	)
	if err != nil {
		return nil, sqlite.Classify(err)
	}
	defer func() { _ = rows.Close() }()
	var merges []rekeyCursorMerge
	for rows.Next() {
		var m rekeyCursorMerge
		if err := rows.Scan(&m.agentID, &m.srcAt, &m.srcID, &m.srcM, &m.srcS, &m.srcD, &m.srcF,
			&m.dstAt, &m.dstID, &m.dstM, &m.dstS, &m.dstD, &m.dstF); err != nil {
			return nil, sqlite.Classify(err)
		}
		merges = append(merges, m)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(err)
	}
	return merges, nil
}

func (r *Rekeyer) rekeyCursors(ctx context.Context, move principal.OwnerMove) error {
	conn := sqlite.Conn(ctx, r.db)
	if _, err := conn.ExecContext(ctx,
		`UPDATE profile_consolidation_cursor SET owner_id = ?1
		 WHERE owner_id = ?2 AND NOT EXISTS (
			SELECT 1 FROM profile_consolidation_cursor AS target
			WHERE target.owner_id = ?1 AND target.agent_id = profile_consolidation_cursor.agent_id
		 )`,
		move.To, move.From,
	); err != nil {
		return sqlite.Classify(err)
	}
	merges, err := r.loadCursorMerges(ctx, move)
	if err != nil {
		return err
	}
	for i := range merges {
		m := &merges[i]
		keepAt, keepID, err := earlierCursorWatermark(m.dstAt, m.dstID, m.srcAt, m.srcID)
		if err != nil {
			return err
		}
		if _, err := conn.ExecContext(ctx,
			`UPDATE profile_consolidation_cursor
			 SET last_doc_created_at = ?, last_doc_id = ?,
				merged_count = ?, superseded_count = ?, distilled_count = ?, faded_count = ?
			 WHERE owner_id = ? AND agent_id = ?`,
			keepAt, keepID, m.dstM+m.srcM, m.dstS+m.srcS, m.dstD+m.srcD, m.dstF+m.srcF, move.To, m.agentID,
		); err != nil {
			return sqlite.Classify(err)
		}
		if _, err := conn.ExecContext(ctx,
			`DELETE FROM profile_consolidation_cursor WHERE owner_id = ? AND agent_id = ?`,
			move.From, m.agentID,
		); err != nil {
			return sqlite.Classify(err)
		}
	}
	return nil
}

func earlierCursorWatermark(dstAt, dstID, srcAt, srcID string) (at, docID string, err error) {
	if dstAt == "" {
		return srcAt, srcID, nil
	}
	if srcAt == "" {
		return dstAt, dstID, nil
	}
	dstTime, err := sqlite.ParseTime(dstAt)
	if err != nil {
		return "", "", fmt.Errorf("parse destination cursor timestamp: %w", err)
	}
	srcTime, err := sqlite.ParseTime(srcAt)
	if err != nil {
		return "", "", fmt.Errorf("parse source cursor timestamp: %w", err)
	}
	if srcTime.Before(dstTime) || (srcTime.Equal(dstTime) && srcID < dstID) {
		return srcAt, srcID, nil
	}
	return dstAt, dstID, nil
}
