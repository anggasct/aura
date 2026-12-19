package consolidation

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

const (
	DefaultAgentID = "main"

	TriggerIdle    = "idle"
	TriggerManual  = "manual"
	TriggerRebuild = "rebuild"

	RunStatusRunning      = "running"
	RunStatusSucceeded    = "succeeded"
	RunStatusBudgetPaused = "budget_paused"
	RunStatusSuperseded   = "superseded"
	RunStatusFailed       = "failed"

	PlaybookStatusQuarantined = "quarantined"
	PlaybookStatusVerified    = "verified"
	PlaybookStatusActive      = "active"
	PlaybookStatusRetired     = "retired"

	maxQueryLimit = 500
)

type Relation struct {
	ID              string     `json:"id"`
	OwnerID         string     `json:"owner_id"`
	AgentID         string     `json:"agent_id"`
	SubjectEntityID string     `json:"subject_entity_id"`
	Predicate       string     `json:"predicate"`
	ObjectEntityID  string     `json:"object_entity_id,omitempty"`
	ObjectLiteral   string     `json:"object_literal,omitempty"`
	Confidence      float64    `json:"confidence"`
	Tainted         bool       `json:"tainted"`
	ValidFrom       time.Time  `json:"valid_from"`
	ValidUntil      *time.Time `json:"valid_until,omitempty"`
	SupersededBy    string     `json:"superseded_by,omitempty"`
	SourceDocIDs    []string   `json:"source_doc_ids"`
	NeedsReverify   bool       `json:"needs_reverify"`
	CreatedAt       time.Time  `json:"created_at"`
}

type PlaybookStep struct {
	Tool            string `json:"tool"`
	Summary         string `json:"summary"`
	ExpectedOutcome string `json:"expected_outcome,omitempty"`
}

type Playbook struct {
	ID               string         `json:"id"`
	OwnerID          string         `json:"owner_id"`
	AgentID          string         `json:"agent_id"`
	Slug             string         `json:"slug"`
	Title            string         `json:"title"`
	TriggerPattern   string         `json:"trigger_pattern"`
	Steps            []PlaybookStep `json:"steps"`
	Status           string         `json:"status"`
	Tainted          bool           `json:"tainted"`
	SourceSessionIDs []string       `json:"source_session_ids"`
	BenchmarkRunID   string         `json:"benchmark_run_id,omitempty"`
	VerifiedBy       string         `json:"verified_by,omitempty"`
	CreatedAt        time.Time      `json:"created_at"`
	UpdatedAt        time.Time      `json:"updated_at"`
}

type Cursor struct {
	OwnerID          string
	AgentID          string
	LastDocCreatedAt time.Time
	LastDocID        string
	Generation       int64
	UpdatedAt        time.Time
}

type RunRecord struct {
	ID                     string     `json:"id"`
	OwnerID                string     `json:"owner_id"`
	AgentID                string     `json:"agent_id"`
	TriggerKind            string     `json:"trigger_kind"`
	Generation             int64      `json:"generation"`
	Status                 string     `json:"status"`
	WatermarkDocCreatedAt  string     `json:"watermark_doc_created_at,omitempty"`
	WatermarkDocID         string     `json:"watermark_doc_id,omitempty"`
	DocsScanned            int        `json:"docs_scanned"`
	EntitiesUpserted       int        `json:"entities_upserted"`
	RelationsUpserted      int        `json:"relations_upserted"`
	ContradictionsResolved int        `json:"contradictions_resolved"`
	PlaybooksProposed      int        `json:"playbooks_proposed"`
	TokensUsed             int        `json:"tokens_used"`
	CostMicros             int64      `json:"cost_micros"`
	StartedAt              time.Time  `json:"started_at"`
	FinishedAt             *time.Time `json:"finished_at,omitempty"`
	ErrorCode              string     `json:"error_code,omitempty"`
}

type RelationFilter struct {
	OwnerID           string
	AgentIDs          []string
	EntityIDs         []string
	Predicate         string
	IncludeHistorical bool
	CleanOnly         bool
	Limit             int
}

type PlaybookFilter struct {
	OwnerID   string
	AgentIDs  []string
	Status    string
	CleanOnly bool
	Limit     int
}

type ForgetResult struct {
	RelationsDeleted    int
	RelationsReverified int
	PlaybooksDeleted    int
	PlaybooksRetired    int
	PlaybooksUpdated    int
}

type SQLiteStore struct {
	db *sql.DB
}

func NewSQLiteStore(db *sql.DB) (*SQLiteStore, error) {
	if db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "consolidation db must not be nil")
	}
	return &SQLiteStore{db: db}, nil
}

func (s *SQLiteStore) DB() *sql.DB {
	if s == nil {
		return nil
	}
	return s.db
}

func newID(prefix string) (string, error) {
	var buf [12]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("generate id: %w", err)
	}
	return prefix + "_" + hex.EncodeToString(buf[:]), nil
}

func normalizeAgentID(agentID string) string {
	trimmed := strings.TrimSpace(agentID)
	if trimmed == "" {
		return DefaultAgentID
	}
	return trimmed
}

func dedupeStrings(items []string) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		trimmed := strings.TrimSpace(item)
		if trimmed == "" || slices.Contains(out, trimmed) {
			continue
		}
		out = append(out, trimmed)
	}
	slices.Sort(out)
	return out
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func (s *SQLiteStore) EnsureCursor(ctx context.Context, ownerID, agentID string, now time.Time) (Cursor, error) {
	if s == nil || s.db == nil {
		return Cursor{}, fault.New(ErrorCodeInvalidArgument, "consolidation store must not be nil")
	}
	owner := strings.TrimSpace(ownerID)
	if owner == "" {
		return Cursor{}, fault.New(ErrorCodeInvalidArgument, "owner id must not be empty")
	}
	agent := normalizeAgentID(agentID)
	nowUTC := now.UTC()
	if nowUTC.IsZero() {
		nowUTC = time.Now().UTC()
	}
	conn := sqlite.Conn(ctx, s.db)
	if _, err := conn.ExecContext(ctx,
		`INSERT INTO memory_consolidation_cursor (owner_id, agent_id, last_doc_created_at, last_doc_id, generation, updated_at)
		 VALUES (?, ?, '', '', 1, ?)
		 ON CONFLICT(owner_id, agent_id) DO NOTHING`,
		owner, agent, sqlite.FormatTime(nowUTC),
	); err != nil {
		return Cursor{}, sqlite.Classify(fmt.Errorf("ensure consolidation cursor: %w", err))
	}
	cur, found, err := s.GetCursor(ctx, owner, agent)
	if err != nil {
		return Cursor{}, err
	}
	if !found {
		return Cursor{}, fault.New(ErrorCodeNotFound, "consolidation cursor not found")
	}
	return cur, nil
}

func (s *SQLiteStore) GetCursor(ctx context.Context, ownerID, agentID string) (Cursor, bool, error) {
	if s == nil || s.db == nil {
		return Cursor{}, false, fault.New(ErrorCodeInvalidArgument, "consolidation store must not be nil")
	}
	owner := strings.TrimSpace(ownerID)
	if owner == "" {
		return Cursor{}, false, fault.New(ErrorCodeInvalidArgument, "owner id must not be empty")
	}
	agent := normalizeAgentID(agentID)
	var cur Cursor
	var lastCreatedRaw, updatedRaw string
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx,
		`SELECT owner_id, agent_id, last_doc_created_at, last_doc_id, generation, updated_at
		 FROM memory_consolidation_cursor
		 WHERE owner_id = ? AND agent_id = ?`,
		owner, agent,
	).Scan(&cur.OwnerID, &cur.AgentID, &lastCreatedRaw, &cur.LastDocID, &cur.Generation, &updatedRaw)
	if errors.Is(err, sql.ErrNoRows) {
		return Cursor{}, false, nil
	}
	if err != nil {
		return Cursor{}, false, sqlite.Classify(fmt.Errorf("get consolidation cursor: %w", err))
	}
	if strings.TrimSpace(lastCreatedRaw) != "" {
		parsed, perr := sqlite.ParseTime(lastCreatedRaw)
		if perr != nil {
			return Cursor{}, false, fmt.Errorf("parse cursor last_doc_created_at: %w", perr)
		}
		cur.LastDocCreatedAt = parsed.UTC()
	}
	updatedAt, perr := sqlite.ParseTime(updatedRaw)
	if perr != nil {
		return Cursor{}, false, fmt.Errorf("parse cursor updated_at: %w", perr)
	}
	cur.UpdatedAt = updatedAt.UTC()
	return cur, true, nil
}

func (s *SQLiteStore) AdvanceCursorIfGeneration(
	ctx context.Context,
	ownerID, agentID string,
	expectedGen int64,
	lastDocCreatedAt time.Time,
	lastDocID string,
	now time.Time,
) (bool, error) {
	if s == nil || s.db == nil {
		return false, fault.New(ErrorCodeInvalidArgument, "consolidation store must not be nil")
	}
	owner := strings.TrimSpace(ownerID)
	if owner == "" {
		return false, fault.New(ErrorCodeInvalidArgument, "owner id must not be empty")
	}
	if expectedGen <= 0 {
		return false, fault.New(ErrorCodeInvalidArgument, "expected generation must be positive")
	}
	agent := normalizeAgentID(agentID)
	nowUTC := now.UTC()
	if nowUTC.IsZero() {
		nowUTC = time.Now().UTC()
	}
	lastCreatedStr := ""
	if !lastDocCreatedAt.IsZero() {
		lastCreatedStr = sqlite.FormatTime(lastDocCreatedAt.UTC())
	}
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`UPDATE memory_consolidation_cursor
		 SET last_doc_created_at = ?, last_doc_id = ?, updated_at = ?
		 WHERE owner_id = ? AND agent_id = ? AND generation = ?`,
		lastCreatedStr, strings.TrimSpace(lastDocID), sqlite.FormatTime(nowUTC), owner, agent, expectedGen,
	)
	if err != nil {
		return false, sqlite.Classify(fmt.Errorf("advance consolidation cursor: %w", err))
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, sqlite.Classify(fmt.Errorf("consolidation cursor rows affected: %w", err))
	}
	return affected > 0, nil
}

func (s *SQLiteStore) BeginRebuildScope(ctx context.Context, ownerID, agentID string, now time.Time) (int64, error) {
	if s == nil || s.db == nil {
		return 0, fault.New(ErrorCodeInvalidArgument, "consolidation store must not be nil")
	}
	owner := strings.TrimSpace(ownerID)
	if owner == "" {
		return 0, fault.New(ErrorCodeInvalidArgument, "owner id must not be empty")
	}
	agent := normalizeAgentID(agentID)
	nowUTC := now.UTC()
	if nowUTC.IsZero() {
		nowUTC = time.Now().UTC()
	}
	var newGen int64
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		if _, err := conn.ExecContext(txCtx,
			`INSERT INTO memory_consolidation_cursor (owner_id, agent_id, last_doc_created_at, last_doc_id, generation, updated_at)
			 VALUES (?, ?, '', '', 2, ?)
			 ON CONFLICT(owner_id, agent_id) DO UPDATE SET
			     generation = memory_consolidation_cursor.generation + 1,
			     last_doc_created_at = '',
			     last_doc_id = '',
			     updated_at = excluded.updated_at`,
			owner, agent, sqlite.FormatTime(nowUTC),
		); err != nil {
			return sqlite.Classify(fmt.Errorf("increment consolidation generation: %w", err))
		}
		if err := conn.QueryRowContext(txCtx,
			`SELECT generation FROM memory_consolidation_cursor WHERE owner_id = ? AND agent_id = ?`,
			owner, agent,
		).Scan(&newGen); err != nil {
			return sqlite.Classify(fmt.Errorf("read rebuilt generation: %w", err))
		}
		if _, err := conn.ExecContext(txCtx,
			`DELETE FROM memory_relation WHERE owner_id = ? AND agent_id = ?`,
			owner, agent,
		); err != nil {
			return sqlite.Classify(fmt.Errorf("truncate memory relations for rebuild: %w", err))
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return newGen, nil
}

func (s *SQLiteStore) InsertRun(ctx context.Context, run *RunRecord) error {
	if s == nil || s.db == nil {
		return fault.New(ErrorCodeInvalidArgument, "consolidation store must not be nil")
	}
	if run == nil {
		return fault.New(ErrorCodeInvalidArgument, "run record must not be nil")
	}
	if strings.TrimSpace(run.ID) == "" {
		id, err := newID("crun")
		if err != nil {
			return err
		}
		run.ID = id
	}
	owner := strings.TrimSpace(run.OwnerID)
	if owner == "" {
		return fault.New(ErrorCodeInvalidArgument, "run owner id must not be empty")
	}
	agent := normalizeAgentID(run.AgentID)
	started := run.StartedAt.UTC()
	if started.IsZero() {
		started = time.Now().UTC()
		run.StartedAt = started
	}
	var finished any
	if run.FinishedAt != nil && !run.FinishedAt.IsZero() {
		finished = sqlite.FormatTime(run.FinishedAt.UTC())
	}
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`INSERT INTO memory_consolidation_run (
			id, owner_id, agent_id, trigger_kind, generation, status,
			watermark_doc_created_at, watermark_doc_id,
			docs_scanned, entities_upserted, relations_upserted, contradictions_resolved, playbooks_proposed,
			tokens_used, cost_micros, started_at, finished_at, error_code
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		run.ID, owner, agent, run.TriggerKind, run.Generation, run.Status,
		run.WatermarkDocCreatedAt, run.WatermarkDocID,
		run.DocsScanned, run.EntitiesUpserted, run.RelationsUpserted, run.ContradictionsResolved, run.PlaybooksProposed,
		run.TokensUsed, run.CostMicros, sqlite.FormatTime(started), finished, run.ErrorCode,
	)
	if err != nil {
		return sqlite.Classify(fmt.Errorf("insert consolidation run: %w", err))
	}
	return nil
}

func (s *SQLiteStore) FinishRun(ctx context.Context, run *RunRecord) error {
	if s == nil || s.db == nil {
		return fault.New(ErrorCodeInvalidArgument, "consolidation store must not be nil")
	}
	if run == nil || strings.TrimSpace(run.ID) == "" {
		return fault.New(ErrorCodeInvalidArgument, "run record with id is required")
	}
	finishedAt := time.Now().UTC()
	if run.FinishedAt != nil && !run.FinishedAt.IsZero() {
		finishedAt = run.FinishedAt.UTC()
	}
	run.FinishedAt = &finishedAt
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`UPDATE memory_consolidation_run
		 SET status = ?, watermark_doc_created_at = ?, watermark_doc_id = ?,
		     docs_scanned = ?, entities_upserted = ?, relations_upserted = ?,
		     contradictions_resolved = ?, playbooks_proposed = ?,
		     tokens_used = ?, cost_micros = ?, finished_at = ?, error_code = ?
		 WHERE id = ?`,
		run.Status, run.WatermarkDocCreatedAt, run.WatermarkDocID,
		run.DocsScanned, run.EntitiesUpserted, run.RelationsUpserted,
		run.ContradictionsResolved, run.PlaybooksProposed,
		run.TokensUsed, run.CostMicros, sqlite.FormatTime(finishedAt), run.ErrorCode,
		run.ID,
	)
	if err != nil {
		return sqlite.Classify(fmt.Errorf("finish consolidation run: %w", err))
	}
	return nil
}

func (s *SQLiteStore) ListRuns(ctx context.Context, ownerID, agentID string, limit int) ([]RunRecord, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "consolidation store must not be nil")
	}
	if limit <= 0 || limit > maxQueryLimit {
		limit = 50
	}
	query := `SELECT id, owner_id, agent_id, trigger_kind, generation, status,
		watermark_doc_created_at, watermark_doc_id,
		docs_scanned, entities_upserted, relations_upserted, contradictions_resolved, playbooks_proposed,
		tokens_used, cost_micros, started_at, finished_at, error_code
		FROM memory_consolidation_run WHERE owner_id = ?`
	args := []any{strings.TrimSpace(ownerID)}
	if strings.TrimSpace(agentID) != "" {
		query += ` AND agent_id = ?`
		args = append(args, strings.TrimSpace(agentID))
	}
	query += ` ORDER BY started_at DESC, id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, query, args...)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list consolidation runs: %w", err))
	}
	defer func() { _ = rows.Close() }()
	out := make([]RunRecord, 0)
	for rows.Next() {
		var r RunRecord
		var startedRaw string
		var finishedRaw sql.NullString
		if err := rows.Scan(
			&r.ID, &r.OwnerID, &r.AgentID, &r.TriggerKind, &r.Generation, &r.Status,
			&r.WatermarkDocCreatedAt, &r.WatermarkDocID,
			&r.DocsScanned, &r.EntitiesUpserted, &r.RelationsUpserted, &r.ContradictionsResolved, &r.PlaybooksProposed,
			&r.TokensUsed, &r.CostMicros, &startedRaw, &finishedRaw, &r.ErrorCode,
		); err != nil {
			return nil, sqlite.Classify(fmt.Errorf("scan consolidation run: %w", err))
		}
		st, perr := sqlite.ParseTime(startedRaw)
		if perr != nil {
			return nil, fmt.Errorf("parse run started_at: %w", perr)
		}
		r.StartedAt = st.UTC()
		if finishedRaw.Valid && strings.TrimSpace(finishedRaw.String) != "" {
			ft, ferr := sqlite.ParseTime(finishedRaw.String)
			if ferr != nil {
				return nil, fmt.Errorf("parse run finished_at: %w", ferr)
			}
			ftUTC := ft.UTC()
			r.FinishedAt = &ftUTC
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list consolidation runs: %w", err))
	}
	return out, nil
}

func (s *SQLiteStore) UpsertRelation(ctx context.Context, rel *Relation, now time.Time) (Relation, int, error) {
	if s == nil || s.db == nil {
		return Relation{}, 0, fault.New(ErrorCodeInvalidArgument, "consolidation store must not be nil")
	}
	if rel == nil {
		return Relation{}, 0, fault.New(ErrorCodeInvalidArgument, "relation must not be nil")
	}
	owner := strings.TrimSpace(rel.OwnerID)
	subjectID := strings.TrimSpace(rel.SubjectEntityID)
	predicate := strings.TrimSpace(rel.Predicate)
	objEntityID := strings.TrimSpace(rel.ObjectEntityID)
	objLiteral := strings.TrimSpace(rel.ObjectLiteral)
	if owner == "" || subjectID == "" || predicate == "" {
		return Relation{}, 0, fault.New(ErrorCodeInvalidArgument, "relation owner, subject_entity_id, and predicate are required")
	}
	if objEntityID == "" && objLiteral == "" {
		return Relation{}, 0, fault.New(ErrorCodeInvalidArgument, "relation requires object_entity_id or object_literal")
	}
	if rel.Confidence < 0 || rel.Confidence > 1 {
		return Relation{}, 0, fault.New(ErrorCodeInvalidArgument, "relation confidence must be between 0 and 1")
	}
	agent := normalizeAgentID(rel.AgentID)
	nowUTC := now.UTC()
	if nowUTC.IsZero() {
		nowUTC = time.Now().UTC()
	}
	validFrom := rel.ValidFrom.UTC()
	if validFrom.IsZero() {
		validFrom = nowUTC
	}
	sourceIDs := dedupeStrings(rel.SourceDocIDs)

	var result Relation
	var contradicted int
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		existing, err := s.listActiveRelationsForPredicate(txCtx, owner, agent, subjectID, predicate)
		if err != nil {
			return err
		}
		for i := range existing {
			cur := existing[i]
			if cur.ObjectEntityID == objEntityID && cur.ObjectLiteral == objLiteral && cur.Tainted == rel.Tainted {
				mergedSources := dedupeStrings(append(slices.Clone(cur.SourceDocIDs), sourceIDs...))
				sourcesJSON, merr := json.Marshal(mergedSources)
				if merr != nil {
					return fmt.Errorf("marshal relation sources: %w", merr)
				}
				conf := max(cur.Confidence, rel.Confidence)
				if _, err := conn.ExecContext(txCtx,
					`UPDATE memory_relation
					 SET confidence = ?, source_doc_ids_json = ?, needs_reverify = 0
					 WHERE id = ?`,
					conf, string(sourcesJSON), cur.ID,
				); err != nil {
					return sqlite.Classify(fmt.Errorf("merge existing memory relation: %w", err))
				}
				for _, docID := range sourceIDs {
					if _, err := conn.ExecContext(txCtx,
						`INSERT OR IGNORE INTO memory_relation_source (relation_id, source_doc_id) VALUES (?, ?)`,
						cur.ID, docID,
					); err != nil {
						return sqlite.Classify(fmt.Errorf("insert relation source: %w", err))
					}
				}
				cur.Confidence = conf
				cur.SourceDocIDs = mergedSources
				cur.NeedsReverify = false
				result = cur
				return nil
			}
		}

		id := strings.TrimSpace(rel.ID)
		if id == "" {
			var idErr error
			id, idErr = newID("mrel")
			if idErr != nil {
				return idErr
			}
		}
		sourcesJSON, merr := json.Marshal(sourceIDs)
		if merr != nil {
			return fmt.Errorf("marshal relation sources: %w", merr)
		}
		var objEntityArg any
		if objEntityID != "" {
			objEntityArg = objEntityID
		}
		var validUntilArg any
		if rel.ValidUntil != nil && !rel.ValidUntil.IsZero() {
			validUntilArg = sqlite.FormatTime(rel.ValidUntil.UTC())
		}
		createdAt := rel.CreatedAt.UTC()
		if createdAt.IsZero() {
			createdAt = nowUTC
		}
		if _, err := conn.ExecContext(txCtx,
			`INSERT INTO memory_relation (
				id, owner_id, agent_id, subject_entity_id, predicate,
				object_entity_id, object_literal, confidence, tainted,
				valid_from, valid_until, superseded_by, source_doc_ids_json,
				needs_reverify, created_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULL, ?, 0, ?)`,
			id, owner, agent, subjectID, predicate,
			objEntityArg, objLiteral, rel.Confidence, boolToInt(rel.Tainted),
			sqlite.FormatTime(validFrom), validUntilArg, string(sourcesJSON),
			sqlite.FormatTime(createdAt),
		); err != nil {
			return sqlite.Classify(fmt.Errorf("insert memory relation: %w", err))
		}
		for _, docID := range sourceIDs {
			if _, err := conn.ExecContext(txCtx,
				`INSERT OR IGNORE INTO memory_relation_source (relation_id, source_doc_id) VALUES (?, ?)`,
				id, docID,
			); err != nil {
				return sqlite.Classify(fmt.Errorf("insert relation source: %w", err))
			}
		}

		if !rel.Tainted {
			for i := range existing {
				cur := existing[i]
				if cur.ID == id {
					continue
				}
				if cur.ObjectEntityID == objEntityID && cur.ObjectLiteral == objLiteral {
					continue
				}
				closeAt := validFrom
				if closeAt.Before(cur.ValidFrom) {
					closeAt = cur.ValidFrom
				}
				if _, err := conn.ExecContext(txCtx,
					`UPDATE memory_relation
					 SET valid_until = ?, superseded_by = ?
					 WHERE id = ? AND id <> ?`,
					sqlite.FormatTime(closeAt), id, cur.ID, id,
				); err != nil {
					return sqlite.Classify(fmt.Errorf("supersede contradicted relation: %w", err))
				}
				contradicted++
			}
		}

		result = Relation{
			ID:              id,
			OwnerID:         owner,
			AgentID:         agent,
			SubjectEntityID: subjectID,
			Predicate:       predicate,
			ObjectEntityID:  objEntityID,
			ObjectLiteral:   objLiteral,
			Confidence:      rel.Confidence,
			Tainted:         rel.Tainted,
			ValidFrom:       validFrom,
			ValidUntil:      rel.ValidUntil,
			SourceDocIDs:    sourceIDs,
			NeedsReverify:   false,
			CreatedAt:       createdAt,
		}
		return nil
	})
	if err != nil {
		return Relation{}, 0, err
	}
	return result, contradicted, nil
}

func (s *SQLiteStore) listActiveRelationsForPredicate(ctx context.Context, ownerID, agentID, subjectEntityID, predicate string) ([]Relation, error) {
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		`SELECT id, owner_id, agent_id, subject_entity_id, predicate,
		        object_entity_id, object_literal, confidence, tainted,
		        valid_from, valid_until, superseded_by, source_doc_ids_json,
		        needs_reverify, created_at
		 FROM memory_relation
		 WHERE owner_id = ? AND agent_id = ? AND subject_entity_id = ? AND predicate = ?
		   AND valid_until IS NULL AND superseded_by IS NULL
		 ORDER BY created_at ASC, id ASC`,
		ownerID, agentID, subjectEntityID, predicate,
	)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list active relations for predicate: %w", err))
	}
	defer func() { _ = rows.Close() }()
	return scanRelations(rows)
}

func (s *SQLiteStore) ListRelations(ctx context.Context, filter *RelationFilter) ([]Relation, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "consolidation store must not be nil")
	}
	if filter == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "relation filter must not be nil")
	}
	owner := strings.TrimSpace(filter.OwnerID)
	if owner == "" {
		return nil, fault.New(ErrorCodeInvalidArgument, "owner id must not be empty")
	}
	limit := filter.Limit
	if limit <= 0 || limit > maxQueryLimit {
		limit = 50
	}
	var b strings.Builder
	b.WriteString(`SELECT id, owner_id, agent_id, subject_entity_id, predicate,
		object_entity_id, object_literal, confidence, tainted,
		valid_from, valid_until, superseded_by, source_doc_ids_json,
		needs_reverify, created_at
		FROM memory_relation WHERE owner_id = ?`)
	args := []any{owner}
	if len(filter.AgentIDs) > 0 {
		placeholders := make([]string, len(filter.AgentIDs))
		for i, a := range filter.AgentIDs {
			placeholders[i] = "?"
			args = append(args, a)
		}
		b.WriteString(` AND agent_id IN (` + strings.Join(placeholders, ",") + `)`)
	}
	if len(filter.EntityIDs) > 0 {
		placeholders := make([]string, len(filter.EntityIDs))
		for i, id := range filter.EntityIDs {
			placeholders[i] = "?"
			args = append(args, id)
		}
		inClause := strings.Join(placeholders, ",")
		b.WriteString(` AND (subject_entity_id IN (` + inClause + `) OR object_entity_id IN (` + inClause + `))`)
		for _, id := range filter.EntityIDs {
			args = append(args, id)
		}
	}
	if pred := strings.TrimSpace(filter.Predicate); pred != "" {
		b.WriteString(` AND predicate = ?`)
		args = append(args, pred)
	}
	if !filter.IncludeHistorical {
		b.WriteString(` AND valid_until IS NULL AND superseded_by IS NULL`)
	}
	if filter.CleanOnly {
		b.WriteString(` AND tainted = 0`)
	}
	b.WriteString(` ORDER BY valid_from DESC, id DESC LIMIT ?`)
	args = append(args, limit)
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, b.String(), args...)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list memory relations: %w", err))
	}
	defer func() { _ = rows.Close() }()
	return scanRelations(rows)
}

func scanRelations(rows *sql.Rows) ([]Relation, error) {
	out := make([]Relation, 0)
	for rows.Next() {
		var r Relation
		var objEntityID, validUntilRaw, supersededBy sql.NullString
		var taintedInt, needsReverifyInt int
		var validFromRaw, sourcesRaw, createdAtRaw string
		if err := rows.Scan(
			&r.ID, &r.OwnerID, &r.AgentID, &r.SubjectEntityID, &r.Predicate,
			&objEntityID, &r.ObjectLiteral, &r.Confidence, &taintedInt,
			&validFromRaw, &validUntilRaw, &supersededBy, &sourcesRaw,
			&needsReverifyInt, &createdAtRaw,
		); err != nil {
			return nil, sqlite.Classify(fmt.Errorf("scan memory relation: %w", err))
		}
		if objEntityID.Valid {
			r.ObjectEntityID = objEntityID.String
		}
		if supersededBy.Valid {
			r.SupersededBy = supersededBy.String
		}
		r.Tainted = taintedInt != 0
		r.NeedsReverify = needsReverifyInt != 0
		vf, err := sqlite.ParseTime(validFromRaw)
		if err != nil {
			return nil, fmt.Errorf("parse relation valid_from: %w", err)
		}
		r.ValidFrom = vf.UTC()
		if validUntilRaw.Valid && strings.TrimSpace(validUntilRaw.String) != "" {
			vu, err := sqlite.ParseTime(validUntilRaw.String)
			if err != nil {
				return nil, fmt.Errorf("parse relation valid_until: %w", err)
			}
			vuUTC := vu.UTC()
			r.ValidUntil = &vuUTC
		}
		ca, err := sqlite.ParseTime(createdAtRaw)
		if err != nil {
			return nil, fmt.Errorf("parse relation created_at: %w", err)
		}
		r.CreatedAt = ca.UTC()
		var sources []string
		if err := json.Unmarshal([]byte(sourcesRaw), &sources); err != nil {
			return nil, fmt.Errorf("unmarshal relation source_doc_ids_json: %w", err)
		}
		r.SourceDocIDs = sources
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("scan memory relations: %w", err))
	}
	return out, nil
}

func (s *SQLiteStore) UpsertPlaybook(ctx context.Context, pb *Playbook, now time.Time) (Playbook, bool, error) {
	if s == nil || s.db == nil {
		return Playbook{}, false, fault.New(ErrorCodeInvalidArgument, "consolidation store must not be nil")
	}
	if pb == nil {
		return Playbook{}, false, fault.New(ErrorCodeInvalidArgument, "playbook must not be nil")
	}
	owner := strings.TrimSpace(pb.OwnerID)
	slug := strings.TrimSpace(pb.Slug)
	title := strings.TrimSpace(pb.Title)
	trigger := strings.TrimSpace(pb.TriggerPattern)
	if owner == "" || slug == "" || title == "" || trigger == "" {
		return Playbook{}, false, fault.New(ErrorCodeInvalidArgument, "playbook owner, slug, title, and trigger_pattern are required")
	}
	if len(pb.Steps) == 0 {
		return Playbook{}, false, fault.New(ErrorCodeInvalidArgument, "playbook must contain at least one step")
	}
	agent := normalizeAgentID(pb.AgentID)
	nowUTC := now.UTC()
	if nowUTC.IsZero() {
		nowUTC = time.Now().UTC()
	}
	stepsJSON, err := json.Marshal(pb.Steps)
	if err != nil {
		return Playbook{}, false, fmt.Errorf("marshal playbook steps: %w", err)
	}
	sessions := dedupeStrings(pb.SourceSessionIDs)

	var out Playbook
	var created bool
	err = sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		existing, found, gerr := s.getPlaybookBySlug(txCtx, owner, agent, slug)
		if gerr != nil {
			return gerr
		}
		if found {
			mergedSessions := dedupeStrings(append(slices.Clone(existing.SourceSessionIDs), sessions...))
			sessionsJSON, merr := json.Marshal(mergedSessions)
			if merr != nil {
				return fmt.Errorf("marshal playbook source sessions: %w", merr)
			}
			tainted := existing.Tainted || pb.Tainted
			if existing.Status == PlaybookStatusActive {
				if _, err := conn.ExecContext(txCtx,
					`UPDATE memory_playbook
					 SET source_session_ids_json = ?, updated_at = ?
					 WHERE id = ?`,
					string(sessionsJSON), sqlite.FormatTime(nowUTC), existing.ID,
				); err != nil {
					return sqlite.Classify(fmt.Errorf("update active playbook sessions: %w", err))
				}
				existing.SourceSessionIDs = mergedSessions
				existing.UpdatedAt = nowUTC
				out = existing
				return nil
			}
			if _, err := conn.ExecContext(txCtx,
				`UPDATE memory_playbook
				 SET title = ?, trigger_pattern = ?, steps_json = ?,
				     tainted = ?, source_session_ids_json = ?, updated_at = ?
				 WHERE id = ?`,
				title, trigger, string(stepsJSON),
				boolToInt(tainted), string(sessionsJSON), sqlite.FormatTime(nowUTC), existing.ID,
			); err != nil {
				return sqlite.Classify(fmt.Errorf("update playbook: %w", err))
			}
			existing.Title = title
			existing.TriggerPattern = trigger
			existing.Steps = slices.Clone(pb.Steps)
			existing.Tainted = tainted
			existing.SourceSessionIDs = mergedSessions
			existing.UpdatedAt = nowUTC
			out = existing
			return nil
		}

		id := strings.TrimSpace(pb.ID)
		if id == "" {
			var idErr error
			id, idErr = newID("mpb")
			if idErr != nil {
				return idErr
			}
		}
		sessionsJSON, merr := json.Marshal(sessions)
		if merr != nil {
			return fmt.Errorf("marshal playbook source sessions: %w", merr)
		}
		status := PlaybookStatusQuarantined
		if pb.Status == PlaybookStatusVerified {
			status = PlaybookStatusVerified
		}
		if _, err := conn.ExecContext(txCtx,
			`INSERT INTO memory_playbook (
				id, owner_id, agent_id, slug, title, trigger_pattern,
				steps_json, status, tainted, source_session_ids_json,
				benchmark_run_id, verified_by, created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			id, owner, agent, slug, title, trigger,
			string(stepsJSON), status, boolToInt(pb.Tainted), string(sessionsJSON),
			strings.TrimSpace(pb.BenchmarkRunID), strings.TrimSpace(pb.VerifiedBy),
			sqlite.FormatTime(nowUTC), sqlite.FormatTime(nowUTC),
		); err != nil {
			return sqlite.Classify(fmt.Errorf("insert playbook: %w", err))
		}
		created = true
		out = Playbook{
			ID:               id,
			OwnerID:          owner,
			AgentID:          agent,
			Slug:             slug,
			Title:            title,
			TriggerPattern:   trigger,
			Steps:            slices.Clone(pb.Steps),
			Status:           status,
			Tainted:          pb.Tainted,
			SourceSessionIDs: sessions,
			BenchmarkRunID:   strings.TrimSpace(pb.BenchmarkRunID),
			VerifiedBy:       strings.TrimSpace(pb.VerifiedBy),
			CreatedAt:        nowUTC,
			UpdatedAt:        nowUTC,
		}
		return nil
	})
	if err != nil {
		return Playbook{}, false, err
	}
	return out, created, nil
}

func (s *SQLiteStore) getPlaybookBySlug(ctx context.Context, ownerID, agentID, slug string) (Playbook, bool, error) {
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		`SELECT id, owner_id, agent_id, slug, title, trigger_pattern,
		        steps_json, status, tainted, source_session_ids_json,
		        benchmark_run_id, verified_by, created_at, updated_at
		 FROM memory_playbook
		 WHERE owner_id = ? AND agent_id = ? AND slug = ?`,
		ownerID, agentID, slug,
	)
	if err != nil {
		return Playbook{}, false, sqlite.Classify(fmt.Errorf("get playbook by slug: %w", err))
	}
	defer func() { _ = rows.Close() }()
	list, err := scanPlaybooks(rows)
	if err != nil {
		return Playbook{}, false, err
	}
	if len(list) == 0 {
		return Playbook{}, false, nil
	}
	return list[0], true, nil
}

func (s *SQLiteStore) GetPlaybook(ctx context.Context, ownerID, idOrSlug string) (Playbook, bool, error) {
	if s == nil || s.db == nil {
		return Playbook{}, false, fault.New(ErrorCodeInvalidArgument, "consolidation store must not be nil")
	}
	owner := strings.TrimSpace(ownerID)
	key := strings.TrimSpace(idOrSlug)
	if owner == "" || key == "" {
		return Playbook{}, false, fault.New(ErrorCodeInvalidArgument, "owner id and playbook id or slug are required")
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		`SELECT id, owner_id, agent_id, slug, title, trigger_pattern,
		        steps_json, status, tainted, source_session_ids_json,
		        benchmark_run_id, verified_by, created_at, updated_at
		 FROM memory_playbook
		 WHERE owner_id = ? AND (id = ? OR slug = ?)
		 ORDER BY CASE WHEN id = ? THEN 0 ELSE 1 END, updated_at DESC
		 LIMIT 1`,
		owner, key, key, key,
	)
	if err != nil {
		return Playbook{}, false, sqlite.Classify(fmt.Errorf("get playbook: %w", err))
	}
	defer func() { _ = rows.Close() }()
	list, err := scanPlaybooks(rows)
	if err != nil {
		return Playbook{}, false, err
	}
	if len(list) == 0 {
		return Playbook{}, false, nil
	}
	return list[0], true, nil
}

func (s *SQLiteStore) ListPlaybooks(ctx context.Context, filter *PlaybookFilter) ([]Playbook, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "consolidation store must not be nil")
	}
	if filter == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "playbook filter must not be nil")
	}
	owner := strings.TrimSpace(filter.OwnerID)
	if owner == "" {
		return nil, fault.New(ErrorCodeInvalidArgument, "owner id must not be empty")
	}
	limit := filter.Limit
	if limit <= 0 || limit > maxQueryLimit {
		limit = 50
	}
	var b strings.Builder
	b.WriteString(`SELECT id, owner_id, agent_id, slug, title, trigger_pattern,
		steps_json, status, tainted, source_session_ids_json,
		benchmark_run_id, verified_by, created_at, updated_at
		FROM memory_playbook WHERE owner_id = ?`)
	args := []any{owner}
	if len(filter.AgentIDs) > 0 {
		placeholders := make([]string, len(filter.AgentIDs))
		for i, a := range filter.AgentIDs {
			placeholders[i] = "?"
			args = append(args, a)
		}
		b.WriteString(` AND agent_id IN (` + strings.Join(placeholders, ",") + `)`)
	}
	if st := strings.TrimSpace(filter.Status); st != "" {
		b.WriteString(` AND status = ?`)
		args = append(args, st)
	}
	if filter.CleanOnly {
		b.WriteString(` AND tainted = 0`)
	}
	b.WriteString(` ORDER BY updated_at DESC, id DESC LIMIT ?`)
	args = append(args, limit)
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, b.String(), args...)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list playbooks: %w", err))
	}
	defer func() { _ = rows.Close() }()
	return scanPlaybooks(rows)
}

func scanPlaybooks(rows *sql.Rows) ([]Playbook, error) {
	out := make([]Playbook, 0)
	for rows.Next() {
		var pb Playbook
		var stepsRaw, sessionsRaw, createdRaw, updatedRaw string
		var taintedInt int
		if err := rows.Scan(
			&pb.ID, &pb.OwnerID, &pb.AgentID, &pb.Slug, &pb.Title, &pb.TriggerPattern,
			&stepsRaw, &pb.Status, &taintedInt, &sessionsRaw,
			&pb.BenchmarkRunID, &pb.VerifiedBy, &createdRaw, &updatedRaw,
		); err != nil {
			return nil, sqlite.Classify(fmt.Errorf("scan playbook: %w", err))
		}
		pb.Tainted = taintedInt != 0
		if err := json.Unmarshal([]byte(stepsRaw), &pb.Steps); err != nil {
			return nil, fmt.Errorf("unmarshal playbook steps_json: %w", err)
		}
		if err := json.Unmarshal([]byte(sessionsRaw), &pb.SourceSessionIDs); err != nil {
			return nil, fmt.Errorf("unmarshal playbook source_session_ids_json: %w", err)
		}
		ca, err := sqlite.ParseTime(createdRaw)
		if err != nil {
			return nil, fmt.Errorf("parse playbook created_at: %w", err)
		}
		pb.CreatedAt = ca.UTC()
		ua, err := sqlite.ParseTime(updatedRaw)
		if err != nil {
			return nil, fmt.Errorf("parse playbook updated_at: %w", err)
		}
		pb.UpdatedAt = ua.UTC()
		out = append(out, pb)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("scan playbooks: %w", err))
	}
	return out, nil
}

func (s *SQLiteStore) SetPlaybookActive(ctx context.Context, ownerID, id, benchmarkRunID, verifiedBy string, now time.Time) (Playbook, error) {
	if s == nil || s.db == nil {
		return Playbook{}, fault.New(ErrorCodeInvalidArgument, "consolidation store must not be nil")
	}
	nowUTC := now.UTC()
	if nowUTC.IsZero() {
		nowUTC = time.Now().UTC()
	}
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`UPDATE memory_playbook
		 SET status = ?, benchmark_run_id = ?, verified_by = ?, updated_at = ?
		 WHERE owner_id = ? AND id = ? AND tainted = 0 AND status IN ('quarantined','verified')`,
		PlaybookStatusActive, strings.TrimSpace(benchmarkRunID), strings.TrimSpace(verifiedBy), sqlite.FormatTime(nowUTC),
		strings.TrimSpace(ownerID), strings.TrimSpace(id),
	)
	if err != nil {
		return Playbook{}, sqlite.Classify(fmt.Errorf("activate playbook: %w", err))
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return Playbook{}, sqlite.Classify(fmt.Errorf("activate playbook rows affected: %w", err))
	}
	if affected == 0 {
		return Playbook{}, fault.New(ErrorCodeConflict, "playbook cannot be activated in its current state")
	}
	pb, found, err := s.GetPlaybook(ctx, ownerID, id)
	if err != nil {
		return Playbook{}, err
	}
	if !found {
		return Playbook{}, fault.New(ErrorCodeNotFound, "playbook not found")
	}
	return pb, nil
}

func (s *SQLiteStore) RetirePlaybook(ctx context.Context, ownerID, idOrSlug string, now time.Time) (Playbook, error) {
	if s == nil || s.db == nil {
		return Playbook{}, fault.New(ErrorCodeInvalidArgument, "consolidation store must not be nil")
	}
	pb, found, err := s.GetPlaybook(ctx, ownerID, idOrSlug)
	if err != nil {
		return Playbook{}, err
	}
	if !found {
		return Playbook{}, fault.New(ErrorCodeNotFound, "playbook not found")
	}
	if pb.Status == PlaybookStatusRetired {
		return pb, nil
	}
	nowUTC := now.UTC()
	if nowUTC.IsZero() {
		nowUTC = time.Now().UTC()
	}
	if _, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`UPDATE memory_playbook SET status = ?, updated_at = ? WHERE id = ?`,
		PlaybookStatusRetired, sqlite.FormatTime(nowUTC), pb.ID,
	); err != nil {
		return Playbook{}, sqlite.Classify(fmt.Errorf("retire playbook: %w", err))
	}
	pb.Status = PlaybookStatusRetired
	pb.UpdatedAt = nowUTC
	return pb, nil
}

func (s *SQLiteStore) DeletePlaybook(ctx context.Context, ownerID, idOrSlug string) (bool, error) {
	if s == nil || s.db == nil {
		return false, fault.New(ErrorCodeInvalidArgument, "consolidation store must not be nil")
	}
	pb, found, err := s.GetPlaybook(ctx, ownerID, idOrSlug)
	if err != nil {
		return false, err
	}
	if !found {
		return false, nil
	}
	if _, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `DELETE FROM memory_playbook WHERE id = ?`, pb.ID); err != nil {
		return false, sqlite.Classify(fmt.Errorf("delete playbook: %w", err))
	}
	return true, nil
}

type affectedRel struct {
	id         string
	sourcesRaw string
}

func listAffectedRelationsForForget(ctx context.Context, conn sqlite.Querier, inClause string, args []any) ([]affectedRel, error) {
	rows, err := conn.QueryContext(ctx,
		`SELECT DISTINCT r.id, r.source_doc_ids_json
		 FROM memory_relation_source mrs
		 JOIN memory_relation r ON r.id = mrs.relation_id
		 WHERE r.owner_id = ? AND mrs.source_doc_id IN (`+inClause+`)`,
		args...,
	)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("query affected relations for forget: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var affected []affectedRel
	for rows.Next() {
		var item affectedRel
		if err := rows.Scan(&item.id, &item.sourcesRaw); err != nil {
			return nil, sqlite.Classify(fmt.Errorf("scan affected relation: %w", err))
		}
		affected = append(affected, item)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("iterate affected relations: %w", err))
	}
	return affected, nil
}

func (s *SQLiteStore) CascadeForgetDocuments(ctx context.Context, ownerID string, docIDs []string, now time.Time) (ForgetResult, error) {
	if s == nil || s.db == nil {
		return ForgetResult{}, fault.New(ErrorCodeInvalidArgument, "consolidation store must not be nil")
	}
	cleanDocs := dedupeStrings(docIDs)
	if len(cleanDocs) == 0 {
		return ForgetResult{}, nil
	}
	owner := strings.TrimSpace(ownerID)
	if owner == "" {
		return ForgetResult{}, fault.New(ErrorCodeInvalidArgument, "owner id must not be empty")
	}
	var out ForgetResult
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		placeholders := make([]string, len(cleanDocs))
		args := make([]any, 0, len(cleanDocs)+1)
		args = append(args, owner)
		for i, id := range cleanDocs {
			placeholders[i] = "?"
			args = append(args, id)
		}
		inClause := strings.Join(placeholders, ",")
		affected, err := listAffectedRelationsForForget(txCtx, conn, inClause, args)
		if err != nil {
			return err
		}
		if len(affected) == 0 {
			return nil
		}

		delArgs := make([]any, 0, len(cleanDocs))
		for _, id := range cleanDocs {
			delArgs = append(delArgs, id)
		}
		if _, err := conn.ExecContext(txCtx,
			`DELETE FROM memory_relation_source
			 WHERE source_doc_id IN (`+inClause+`)
			   AND relation_id IN (SELECT id FROM memory_relation WHERE owner_id = ?)`,
			append(delArgs, owner)...,
		); err != nil {
			return sqlite.Classify(fmt.Errorf("delete forgotten relation sources: %w", err))
		}

		for _, item := range affected {
			var remaining int
			if err := conn.QueryRowContext(txCtx,
				`SELECT COUNT(*) FROM memory_relation_source WHERE relation_id = ?`,
				item.id,
			).Scan(&remaining); err != nil {
				return sqlite.Classify(fmt.Errorf("count remaining relation sources: %w", err))
			}
			if remaining == 0 {
				if _, err := conn.ExecContext(txCtx, `DELETE FROM memory_relation WHERE id = ?`, item.id); err != nil {
					return sqlite.Classify(fmt.Errorf("delete zero-source relation: %w", err))
				}
				out.RelationsDeleted++
				continue
			}
			var existingIDs []string
			if err := json.Unmarshal([]byte(item.sourcesRaw), &existingIDs); err != nil {
				return fmt.Errorf("unmarshal relation source_doc_ids_json: %w", err)
			}
			surviving := make([]string, 0, len(existingIDs))
			for _, id := range existingIDs {
				if !slices.Contains(cleanDocs, id) {
					surviving = append(surviving, id)
				}
			}
			surviving = dedupeStrings(surviving)
			raw, merr := json.Marshal(surviving)
			if merr != nil {
				return fmt.Errorf("marshal surviving source_doc_ids_json: %w", merr)
			}
			if _, err := conn.ExecContext(txCtx,
				`UPDATE memory_relation SET source_doc_ids_json = ?, needs_reverify = 1 WHERE id = ?`,
				string(raw), item.id,
			); err != nil {
				return sqlite.Classify(fmt.Errorf("update surviving relation sources: %w", err))
			}
			out.RelationsReverified++
		}
		return nil
	})
	if err != nil {
		return ForgetResult{}, err
	}
	return out, nil
}

func (s *SQLiteStore) listAllPlaybooksForOwner(ctx context.Context, ownerID string) ([]Playbook, error) {
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		`SELECT id, owner_id, agent_id, slug, title, trigger_pattern,
		        steps_json, status, tainted, source_session_ids_json,
		        benchmark_run_id, verified_by, created_at, updated_at
		 FROM memory_playbook
		 WHERE owner_id = ?
		 ORDER BY updated_at DESC, id DESC`,
		ownerID,
	)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list all owner playbooks: %w", err))
	}
	defer func() { _ = rows.Close() }()
	return scanPlaybooks(rows)
}

func (s *SQLiteStore) CascadeForgetSessions(ctx context.Context, ownerID string, sessionIDs []string, now time.Time) (ForgetResult, error) {
	if s == nil || s.db == nil {
		return ForgetResult{}, fault.New(ErrorCodeInvalidArgument, "consolidation store must not be nil")
	}
	cleanSessions := dedupeStrings(sessionIDs)
	if len(cleanSessions) == 0 {
		return ForgetResult{}, nil
	}
	owner := strings.TrimSpace(ownerID)
	if owner == "" {
		return ForgetResult{}, fault.New(ErrorCodeInvalidArgument, "owner id must not be empty")
	}
	nowUTC := now.UTC()
	if nowUTC.IsZero() {
		nowUTC = time.Now().UTC()
	}
	var out ForgetResult
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		playbooks, err := s.listAllPlaybooksForOwner(txCtx, owner)
		if err != nil {
			return err
		}
		conn := sqlite.Conn(txCtx, s.db)
		for i := range playbooks {
			pb := playbooks[i]
			changed := false
			surviving := make([]string, 0, len(pb.SourceSessionIDs))
			for _, sid := range pb.SourceSessionIDs {
				if slices.Contains(cleanSessions, sid) {
					changed = true
					continue
				}
				surviving = append(surviving, sid)
			}
			if !changed {
				continue
			}
			if len(surviving) == 0 {
				if pb.Status == PlaybookStatusQuarantined || pb.Status == PlaybookStatusVerified {
					if _, err := conn.ExecContext(txCtx, `DELETE FROM memory_playbook WHERE id = ?`, pb.ID); err != nil {
						return sqlite.Classify(fmt.Errorf("delete zero-source playbook: %w", err))
					}
					out.PlaybooksDeleted++
					continue
				}
				if _, err := conn.ExecContext(txCtx,
					`UPDATE memory_playbook SET source_session_ids_json = '[]', status = ?, updated_at = ? WHERE id = ?`,
					PlaybookStatusRetired, sqlite.FormatTime(nowUTC), pb.ID,
				); err != nil {
					return sqlite.Classify(fmt.Errorf("retire zero-source active playbook: %w", err))
				}
				out.PlaybooksRetired++
				continue
			}
			raw, merr := json.Marshal(dedupeStrings(surviving))
			if merr != nil {
				return fmt.Errorf("marshal surviving playbook sessions: %w", merr)
			}
			if _, err := conn.ExecContext(txCtx,
				`UPDATE memory_playbook SET source_session_ids_json = ?, updated_at = ? WHERE id = ?`,
				string(raw), sqlite.FormatTime(nowUTC), pb.ID,
			); err != nil {
				return sqlite.Classify(fmt.Errorf("update playbook surviving sessions: %w", err))
			}
			out.PlaybooksUpdated++
		}
		return nil
	})
	if err != nil {
		return ForgetResult{}, err
	}
	return out, nil
}

type Eraser struct {
	db *sql.DB
}

func NewEraser(db *sql.DB) (*Eraser, error) {
	if db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "consolidation eraser db must not be nil")
	}
	return &Eraser{db: db}, nil
}

func (e *Eraser) ErasePrincipal(ctx context.Context, state *principal.ErasureState) error {
	if e == nil || e.db == nil {
		return fault.New(ErrorCodeInvalidArgument, "consolidation eraser db must not be nil")
	}
	if state == nil {
		return fault.New(ErrorCodeInvalidArgument, "erasure state must not be nil")
	}
	scope := state.Scope()
	if !scope.Apply {
		return nil
	}
	conn := sqlite.Conn(ctx, e.db)
	for _, stmt := range []string{
		`DELETE FROM memory_relation WHERE owner_id = ?`,
		`DELETE FROM memory_playbook WHERE owner_id = ?`,
		`DELETE FROM memory_consolidation_cursor WHERE owner_id = ?`,
		`DELETE FROM memory_consolidation_run WHERE owner_id = ?`,
	} {
		if _, err := conn.ExecContext(ctx, stmt, scope.PrincipalID); err != nil {
			return sqlite.Classify(fmt.Errorf("erase consolidation principal data: %w", err))
		}
	}
	return nil
}
