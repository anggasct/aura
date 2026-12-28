package workflow

import (
	"cmp"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base32"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	policy "github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/usage"
)

const (
	runIDPrefix     = "run"
	idRandomByteLen = 16
	MaxRunIDLen     = policy.MaxWorkflowRunIDLen
)

type SessionCreator interface {
	CreateSession(ctx context.Context, sess *turn.Session) error
}

type Store struct {
	db       *sql.DB
	sessions SessionCreator
	newRunID func() string
}

func NewStore(db *sql.DB, sessions SessionCreator) (*Store, error) {
	if db == nil {
		return nil, codedError(ErrorCodeInvalidArgument, "workflow store requires a database")
	}
	if sessions == nil {
		return nil, codedError(ErrorCodeInvalidArgument, "workflow store requires a session creator")
	}
	return &Store{db: db, sessions: sessions, newRunID: func() string { return newID(runIDPrefix) }}, nil
}

func RunSessionID(runID string) string {
	return "wf-" + runID
}

func StepSessionID(runID, stepID string, attempt int) string {
	return RunSessionID(runID) + "-" + stepID + "-" + strconv.Itoa(attempt)
}

var idBase32 = base32.StdEncoding.WithPadding(base32.NoPadding)

func newID(prefix string) string {
	var raw [idRandomByteLen]byte
	if _, err := rand.Read(raw[:]); err != nil {
		panic(fmt.Errorf("workflow: generate random id: %w", err))
	}
	return prefix + "-" + idBase32.EncodeToString(raw[:])
}

func withAgentDefaults(spec *Spec) *Spec {
	canonical := *spec
	canonical.Steps = slices.Clone(spec.Steps)
	for index := range canonical.Steps {
		if canonical.Steps[index].Executor.Kind == KindAgent {
			canonical.Steps[index].Executor.applyAgentDefaults()
		}
	}
	return &canonical
}

func specJSON(spec *Spec) ([]byte, error) {
	encoded, err := json.Marshal(withAgentDefaults(spec))
	if err != nil {
		return nil, codedError(ErrorCodeSpecInvalid, "encode spec: "+err.Error())
	}
	return encoded, nil
}

func isConstraintUnique(err error) bool {
	classified := sqlite.Classify(err)
	return fault.HasCode(classified, sqlite.ErrorCodeConstraintUnique) ||
		fault.HasCode(classified, sqlite.ErrorCodeConstraintPrimaryKey)
}

func (s *Store) SaveDefinition(ctx context.Context, spec *Spec) error {
	return s.saveDefinition(ctx, spec, nil)
}

func (s *Store) saveDefinition(ctx context.Context, spec *Spec, approval *Approval) error {
	encoded, err := specJSON(spec)
	if err != nil {
		return err
	}
	digest := sha256Hex(encoded)
	now := time.Now().UTC().Format(time.RFC3339Nano)
	return sqlite.RunInTx(ctx, s.db, func(ctx context.Context) error {
		q := sqlite.Conn(ctx, s.db)
		var stored string
		err := q.QueryRowContext(ctx,
			`SELECT spec_sha256 FROM workflow_definition WHERE id = ? AND version = ?`,
			spec.ID, spec.Version,
		).Scan(&stored)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			if _, err := q.ExecContext(ctx,
				`INSERT INTO workflow_definition (id, version, goal, source, spec_json, spec_sha256, created_at, name) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
				spec.ID, spec.Version, spec.Goal, string(spec.Source), string(encoded), digest, now, nullable(spec.Name),
			); err != nil {
				if isConstraintUnique(err) {
					return codedError(ErrorCodeSpecInvalid, fmt.Sprintf("definition %s version %d already exists with different content", spec.ID, spec.Version))
				}
				return sqlite.Classify(fmt.Errorf("insert definition: %w", err))
			}
		case err != nil:
			return sqlite.Classify(fmt.Errorf("read definition: %w", err))
		case stored != digest:
			return codedError(ErrorCodeSpecInvalid, fmt.Sprintf("definition %s version %d already exists with different content", spec.ID, spec.Version))
		}
		if approval != nil {
			record := *approval
			record.DefinitionID, record.DefinitionVersion, record.Digest = spec.ID, spec.Version, digest
			record.ApprovedAt = time.Now().UTC()
			if err := insertApproval(ctx, q, &record); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) Definition(ctx context.Context, id string, version int) (*Spec, error) {
	var encoded string
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx,
		`SELECT spec_json FROM workflow_definition WHERE id = ? AND version = ?`,
		id, version,
	).Scan(&encoded)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, codedError(ErrorCodeDefinitionNotFound, fmt.Sprintf("definition %s version %d is not registered", id, version))
	}
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("read definition: %w", err))
	}
	return decodeSpec(encoded)
}

func (s *Store) Definitions(ctx context.Context) ([]*Spec, error) {
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `SELECT spec_json FROM workflow_definition ORDER BY id, version`)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list definitions: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var specs []*Spec
	for rows.Next() {
		var encoded string
		if err := rows.Scan(&encoded); err != nil {
			return nil, sqlite.Classify(fmt.Errorf("scan definition: %w", err))
		}
		spec, err := decodeSpec(encoded)
		if err != nil {
			return nil, err
		}
		specs = append(specs, spec)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("iterate definitions: %w", err))
	}
	return specs, nil
}

func decodeSpec(encoded string) (*Spec, error) {
	var spec Spec
	if err := json.Unmarshal([]byte(encoded), &spec); err != nil {
		return nil, codedError(ErrorCodeSpecInvalid, "decode stored spec: "+err.Error())
	}
	return &spec, nil
}

type runCreate struct {
	Spec            *Spec
	Input           *RunInput
	Origin          *RunOrigin
	DurableKey      string
	ParentRunID     string
	ClaimProposalID string
}

func cloneToolRestriction(r *turn.ToolRestriction) *turn.ToolRestriction {
	if r == nil {
		return nil
	}
	cp := *r
	cp.Allowed = slices.Clone(r.Allowed)
	cp.AllowedRecipients = slices.Clone(r.AllowedRecipients)
	cp.AllowedDomains = slices.Clone(r.AllowedDomains)
	return &cp
}

func encodeToolConstraints(r *turn.ToolRestriction) (string, error) {
	if r == nil {
		return "", nil
	}
	encoded, err := json.Marshal(r)
	if err != nil {
		return "", codedError(ErrorCodeInvalidArgument, "encode tool constraints: "+err.Error())
	}
	return string(encoded), nil
}

func decodeToolConstraints(raw string) (*turn.ToolRestriction, error) {
	var out turn.ToolRestriction
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, codedError(ErrorCodeSpecInvalid, "decode tool constraints: "+err.Error())
	}
	return &out, nil
}

func (s *Store) createRun(ctx context.Context, create *runCreate) (*RunSummary, error) {
	spec, origin := create.Spec, create.Origin
	if !origin.Complete() {
		return nil, codedError(ErrorCodeOriginIncomplete, "a run needs a principal, a known principal class and an agent")
	}
	if err := origin.Reply.Validate(); err != nil {
		return nil, err
	}
	budgetPool := cmp.Or(origin.BudgetPool, usage.PoolChat)
	if budgetPool != usage.PoolChat && budgetPool != usage.PoolProactive {
		return nil, codedError(ErrorCodeInvalidArgument, "budget pool must be chat or proactive")
	}
	constraintsJSON, err := encodeToolConstraints(origin.ToolConstraints)
	if err != nil {
		return nil, err
	}
	encodedInput, err := json.Marshal(create.Input)
	if err != nil {
		return nil, codedError(ErrorCodeSpecInvalid, "encode run input: "+err.Error())
	}
	now := time.Now().UTC()
	copiedOrigin := *origin
	copiedOrigin.BudgetPool = budgetPool
	copiedOrigin.ToolConstraints = cloneToolRestriction(origin.ToolConstraints)
	summary := &RunSummary{
		Origin:            copiedOrigin,
		ID:                s.newRunID(),
		DefinitionID:      spec.ID,
		DefinitionVersion: spec.Version,
		DurableKey:        create.DurableKey,
		ParentRunID:       create.ParentRunID,
		Goal:              spec.Goal,
		Status:            RunQueued,
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	if err := sqlite.RunInTx(ctx, s.db, func(ctx context.Context) error {
		q := sqlite.Conn(ctx, s.db)
		var inheritedProjectID string
		if strings.TrimSpace(origin.SessionID) != "" {
			var pid sql.NullString
			if scanErr := q.QueryRowContext(ctx, `SELECT project_id FROM session WHERE id = ? AND owner_id = ?`, origin.SessionID, origin.PrincipalID).Scan(&pid); scanErr == nil && pid.Valid {
				inheritedProjectID = strings.TrimSpace(pid.String)
			}
		}
		if err := s.sessions.CreateSession(ctx, &turn.Session{
			ID: RunSessionID(summary.ID), OwnerID: origin.PrincipalID, AgentID: origin.AgentID,
			ProjectID: inheritedProjectID,
			CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			if fault.HasCode(err, turnstore.ErrorCodeSessionIDConflict) {
				return codedError(ErrorCodeSessionInvalid, "session "+RunSessionID(summary.ID)+" already exists")
			}
			return sqlite.Classify(fmt.Errorf("create run session: %w", err))
		}
		if _, err := q.ExecContext(ctx,
			`INSERT INTO workflow_run (id, definition_id, definition_version, durable_key, goal, input_json, status, created_at, updated_at, principal_id, principal_class, agent_id, bot_version_id, origin_session_id, reply_channel, reply_account, reply_channel_id, reply_thread_id, tainted, parent_run_id, budget_pool, budget_scope_key, goal_id, tool_constraints_json) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			summary.ID, summary.DefinitionID, summary.DefinitionVersion, summary.DurableKey, summary.Goal,
			string(encodedInput), summary.Status,
			summary.CreatedAt.Format(time.RFC3339Nano), summary.UpdatedAt.Format(time.RFC3339Nano),
			nullable(summary.Origin.PrincipalID), nullable(summary.Origin.PrincipalClass), nullable(summary.Origin.AgentID), summary.Origin.BotVersionID, nullable(summary.Origin.SessionID),
			nullable(summary.Origin.Reply.Channel), nullable(summary.Origin.Reply.Account), nullable(summary.Origin.Reply.ChannelID), nullable(summary.Origin.Reply.ThreadID),
			summary.Origin.Tainted, nullable(summary.ParentRunID),
			summary.Origin.BudgetPool, summary.Origin.BudgetScopeKey, summary.Origin.GoalID, constraintsJSON,
		); err != nil {
			return sqlite.Classify(fmt.Errorf("insert run: %w", err))
		}
		if create.ClaimProposalID != "" {
			if err := claimProposalRun(ctx, q, create.ClaimProposalID, summary.ID); err != nil {
				return err
			}
		}
		for index := range spec.Steps {
			if _, err := q.ExecContext(ctx,
				`INSERT INTO workflow_step_run (run_id, step_id, status, attempt, updated_at) VALUES (?, ?, ?, 0, ?)`,
				summary.ID, spec.Steps[index].ID, StepPending, summary.UpdatedAt.Format(time.RFC3339Nano),
			); err != nil {
				return sqlite.Classify(fmt.Errorf("insert step row: %w", err))
			}
		}
		return nil
	}); err != nil {
		return nil, err
	}
	return summary, nil
}

func matchExistingRun(existing *RunSummary, create *runCreate) error {
	if existing.ParentRunID != create.ParentRunID || existing.DefinitionID != create.Spec.ID {
		return codedError(ErrorCodeCompositionInvalid, "durable key "+create.DurableKey+" already belongs to another run")
	}
	return nil
}

func (s *Store) getOrCreateRun(ctx context.Context, create *runCreate) (*RunSummary, error) {
	if create == nil || create.Spec == nil || create.DurableKey == "" {
		return nil, codedError(ErrorCodeInvalidArgument, "idempotent run creation requires a spec and durable key")
	}
	var summary *RunSummary
	txErr := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		existing, found, err := s.RunByDurableKey(txCtx, create.DurableKey)
		if err != nil {
			return err
		}
		if found {
			if err := matchExistingRun(existing, create); err != nil {
				return err
			}
			summary = existing
			return nil
		}
		created, err := s.createRun(txCtx, create)
		if err != nil {
			return err
		}
		summary = created
		return nil
	})
	if txErr != nil {
		if isConstraintUnique(txErr) && !sqlite.InTx(ctx, s.db) {
			existing, found, err := s.RunByDurableKey(ctx, create.DurableKey)
			if err != nil {
				return nil, err
			}
			if found {
				if err := matchExistingRun(existing, create); err != nil {
					return nil, err
				}
				return existing, nil
			}
		}
		return nil, txErr
	}
	return summary, nil
}

type stepSession struct {
	ID        string
	OwnerID   string
	PersonaID string
	ProjectID string
}

func (s *Store) createStepSession(ctx context.Context, session *stepSession) error {
	now := time.Now().UTC()
	err := s.sessions.CreateSession(ctx, &turn.Session{ID: session.ID, OwnerID: session.OwnerID, AgentID: session.PersonaID, ProjectID: session.ProjectID, CreatedAt: now, UpdatedAt: now})
	if err != nil && !fault.HasCode(err, turnstore.ErrorCodeSessionIDConflict) {
		return sqlite.Classify(fmt.Errorf("create step session: %w", err))
	}
	return nil
}

func claimProposalRun(ctx context.Context, q sqlite.Querier, proposalID, runID string) error {
	result, err := q.ExecContext(ctx, `UPDATE workflow_proposal SET run_id = ? WHERE id = ? AND run_id IS NULL`, runID, proposalID)
	if err != nil {
		return sqlite.Classify(fmt.Errorf("claim proposal run: %w", err))
	}
	if changed, err := result.RowsAffected(); err != nil || changed == 1 {
		return sqlite.Classify(err)
	}
	var tainted bool
	err = q.QueryRowContext(ctx, `SELECT tainted FROM workflow_proposal WHERE id = ?`, proposalID).Scan(&tainted)
	switch {
	case err == nil && !tainted:
		return nil
	case err != nil && !errors.Is(err, sql.ErrNoRows):
		return sqlite.Classify(fmt.Errorf("read proposal taint: %w", err))
	}
	return codedError(ErrorCodeApprovalSpent, "the approval of proposal "+proposalID+" already ran")
}

func (s *Store) Run(ctx context.Context, runID string) (*RunSummary, error) {
	var summary RunSummary
	var createdAt, updatedAt, constraintsRaw string
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx,
		`SELECT id, definition_id, definition_version, COALESCE(durable_key, ''), goal, status, created_at, updated_at,
			`+runOriginColumns+` FROM workflow_run WHERE id = ?`,
		runID,
	).Scan(&summary.ID, &summary.DefinitionID, &summary.DefinitionVersion, &summary.DurableKey, &summary.Goal, &summary.Status, &createdAt, &updatedAt,
		&summary.Origin.PrincipalID, &summary.Origin.PrincipalClass, &summary.Origin.AgentID, &summary.Origin.BotVersionID, &summary.Origin.SessionID, &summary.Origin.Reply.Channel, &summary.Origin.Reply.Account, &summary.Origin.Reply.ChannelID, &summary.Origin.Reply.ThreadID, &summary.Origin.Tainted, &summary.ParentRunID,
		&summary.Origin.BudgetPool, &summary.Origin.BudgetScopeKey, &summary.Origin.GoalID, &constraintsRaw, &summary.ErrorCode)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, codedError(ErrorCodeRunNotFound, "run "+runID+" is not registered")
	}
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("read run: %w", err))
	}
	if strings.TrimSpace(constraintsRaw) != "" {
		constraints, err := decodeToolConstraints(constraintsRaw)
		if err != nil {
			return nil, err
		}
		summary.Origin.ToolConstraints = constraints
	}
	summary.CreatedAt, _ = time.Parse(time.RFC3339Nano, createdAt)
	summary.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updatedAt)
	return &summary, nil
}

func (s *Store) Runs(ctx context.Context, status string) ([]*RunSummary, error) {
	query := `SELECT id, definition_id, definition_version, COALESCE(durable_key, ''), goal, status, created_at, updated_at FROM workflow_run`
	args := []any{}
	if status != "" {
		query += ` WHERE status = ?`
		args = append(args, status)
	}
	query += ` ORDER BY id`
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, query, args...)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list runs: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var runs []*RunSummary
	for rows.Next() {
		var summary RunSummary
		var createdAt, updatedAt string
		if err := rows.Scan(&summary.ID, &summary.DefinitionID, &summary.DefinitionVersion, &summary.DurableKey, &summary.Goal, &summary.Status, &createdAt, &updatedAt); err != nil {
			return nil, sqlite.Classify(fmt.Errorf("scan run: %w", err))
		}
		summary.CreatedAt, _ = time.Parse(time.RFC3339Nano, createdAt)
		summary.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updatedAt)
		runs = append(runs, &summary)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("iterate runs: %w", err))
	}
	return runs, nil
}

func (s *Store) Steps(ctx context.Context, runID string) ([]*StepRun, error) {
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		`SELECT step_id, status, attempt, started_at, ended_at, COALESCE(output_json, ''), COALESCE(output_artifact_digest, ''), COALESCE(error_code, ''), updated_at, tainted, private, acted, redo_count, comment FROM workflow_step_run WHERE run_id = ? ORDER BY step_id`,
		runID,
	)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list steps: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var steps []*StepRun
	for rows.Next() {
		step := &StepRun{RunID: runID}
		var startedAt, endedAt, updatedAt sql.NullString
		var output string
		var actedInt int
		if err := rows.Scan(&step.StepID, &step.Status, &step.Attempt, &startedAt, &endedAt, &output, &step.OutputArtifactDigest, &step.ErrorCode, &updatedAt, &step.Tainted, &step.Private, &actedInt, &step.RedoCount, &step.Comment); err != nil {
			return nil, sqlite.Classify(fmt.Errorf("scan step: %w", err))
		}
		step.Acted = actedInt != 0
		step.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updatedAt.String)
		if startedAt.Valid {
			parsed, _ := time.Parse(time.RFC3339Nano, startedAt.String)
			step.StartedAt = &parsed
		}
		if endedAt.Valid {
			parsed, _ := time.Parse(time.RFC3339Nano, endedAt.String)
			step.EndedAt = &parsed
		}
		if output != "" {
			step.Output = []byte(output)
		}
		steps = append(steps, step)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("iterate steps: %w", err))
	}
	return steps, nil
}

func (s *Store) SetRunFailure(ctx context.Context, runID, errorCode string) error {
	result, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`UPDATE workflow_run SET status = ?, error_code = ?, updated_at = ? WHERE id = ? AND status NOT IN (?, ?, ?)`,
		RunFailed, errorCode, time.Now().UTC().Format(time.RFC3339Nano), runID, RunSucceeded, RunFailed, RunCancelled,
	)
	if err != nil {
		return sqlite.Classify(fmt.Errorf("update run failure: %w", err))
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return sqlite.Classify(fmt.Errorf("read run failure update: %w", err))
	}
	if affected == 0 {
		var existing string
		err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `SELECT status FROM workflow_run WHERE id = ?`, runID).Scan(&existing)
		if errors.Is(err, sql.ErrNoRows) {
			return codedError(ErrorCodeRunNotFound, "run "+runID+" is not registered")
		}
		if err != nil {
			return sqlite.Classify(fmt.Errorf("check run status: %w", err))
		}
	}
	return nil
}

func (s *Store) SetRunStatus(ctx context.Context, runID, status string) error {
	if status == RunCancelled {
		return s.cancelRunTree(ctx, runID)
	}
	result, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`UPDATE workflow_run SET status = ?, updated_at = ? WHERE id = ? AND status NOT IN (?, ?, ?)`,
		status, time.Now().UTC().Format(time.RFC3339Nano), runID, RunSucceeded, RunFailed, RunCancelled,
	)
	if err != nil {
		return sqlite.Classify(fmt.Errorf("update run status: %w", err))
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return sqlite.Classify(fmt.Errorf("read run update: %w", err))
	}
	if affected == 0 {
		var existing string
		err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `SELECT status FROM workflow_run WHERE id = ?`, runID).Scan(&existing)
		if errors.Is(err, sql.ErrNoRows) {
			return codedError(ErrorCodeRunNotFound, "run "+runID+" is not registered")
		}
		if err != nil {
			return sqlite.Classify(fmt.Errorf("check run status: %w", err))
		}
	}
	return nil
}

func (s *Store) cancelRunTree(ctx context.Context, runID string) error {
	return sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		q := sqlite.Conn(txCtx, s.db)
		var existing string
		err := q.QueryRowContext(txCtx, `SELECT status FROM workflow_run WHERE id = ?`, runID).Scan(&existing)
		if errors.Is(err, sql.ErrNoRows) {
			return codedError(ErrorCodeRunNotFound, "run "+runID+" is not registered")
		}
		if err != nil {
			return sqlite.Classify(fmt.Errorf("check run status: %w", err))
		}
		if existing == RunSucceeded || existing == RunFailed {
			return nil
		}
		if _, err := q.ExecContext(txCtx,
			`WITH RECURSIVE tree(id) AS (
				SELECT ?1 UNION SELECT r.id FROM workflow_run r JOIN tree ON r.parent_run_id = tree.id
			)
			UPDATE workflow_run SET status = ?2, updated_at = ?3
			WHERE id IN (SELECT id FROM tree) AND status NOT IN (?4, ?5, ?6)`,
			runID, RunCancelled, time.Now().UTC().Format(time.RFC3339Nano), RunSucceeded, RunFailed, RunCancelled,
		); err != nil {
			return sqlite.Classify(fmt.Errorf("cancel run tree: %w", err))
		}
		return nil
	})
}

type stepUpdate struct {
	Status         string
	Attempt        int
	StartedAt      *time.Time
	EndedAt        *time.Time
	Output         []byte
	ArtifactDigest string
	ErrorCode      string
	Detail         string
	Tokens         int64
	Tainted        bool
	Private        bool
	Acted          bool
	RedoCount      int
	Comment        string
}

func (s *Store) updateStep(ctx context.Context, runID, stepID string, update *stepUpdate) error {
	format := func(t *time.Time) any {
		if t == nil {
			return nil
		}
		return t.UTC().Format(time.RFC3339Nano)
	}
	var output any
	if len(update.Output) > 0 {
		output = string(update.Output)
	}
	actedInt := 0
	if update.Acted {
		actedInt = 1
	}
	result, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`UPDATE workflow_step_run SET status = ?, attempt = ?, started_at = ?, ended_at = ?, output_json = ?, output_artifact_digest = ?, error_code = ?, updated_at = ?, tainted = ?, private = ?, acted = CASE WHEN ? = 1 THEN 1 ELSE acted END, redo_count = CASE WHEN ? > redo_count THEN ? ELSE redo_count END, comment = CASE WHEN ? <> '' THEN ? ELSE comment END WHERE run_id = ? AND step_id = ?`,
		update.Status, update.Attempt, format(update.StartedAt), format(update.EndedAt), output, nullIfEmpty(update.ArtifactDigest), nullIfEmpty(update.ErrorCode), time.Now().UTC().Format(time.RFC3339Nano), update.Tainted, update.Private, actedInt, update.RedoCount, update.RedoCount, update.Comment, update.Comment, runID, stepID,
	)
	if err != nil {
		return sqlite.Classify(fmt.Errorf("update step %s: %w", stepID, err))
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return sqlite.Classify(fmt.Errorf("read step update: %w", err))
	}
	if affected == 0 {
		return codedError(ErrorCodeRunNotFound, fmt.Sprintf("run %s has no step %s", runID, stepID))
	}
	return nil
}

func nullIfEmpty(value string) any {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	return value
}

func (s *Store) RunInputFor(ctx context.Context, runID string) (*RunInput, error) {
	var encoded string
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `SELECT input_json FROM workflow_run WHERE id = ?`, runID).Scan(&encoded)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, codedError(ErrorCodeRunNotFound, "run "+runID+" is not registered")
	}
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("read run input: %w", err))
	}
	var input RunInput
	if err := json.Unmarshal([]byte(encoded), &input); err != nil {
		return nil, codedError(ErrorCodeSpecInvalid, "decode run input: "+err.Error())
	}
	return &input, nil
}

func nullable(value string) any {
	if value == "" {
		return nil
	}
	return value
}

const runOriginColumns = `COALESCE(principal_id, ''), COALESCE(principal_class, ''), COALESCE(agent_id, ''), COALESCE(bot_version_id, ''), COALESCE(origin_session_id, ''),
	COALESCE(reply_channel, ''), COALESCE(reply_account, ''), COALESCE(reply_channel_id, ''), COALESCE(reply_thread_id, ''), tainted, COALESCE(parent_run_id, ''),
	budget_pool, budget_scope_key, goal_id, tool_constraints_json, error_code`

const MaxCompletionAttempts = 5

func (s *Store) PendingCompletions(ctx context.Context, limit int) ([]*RunSummary, error) {
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `SELECT id, definition_id, definition_version, COALESCE(durable_key, ''), goal, status, created_at, updated_at, `+runOriginColumns+`
		FROM workflow_run WHERE (origin_session_id IS NOT NULL OR length(goal_id) > 0) AND completion_notified_at IS NULL AND parent_run_id IS NULL AND status IN (?, ?, ?)
		ORDER BY updated_at, id LIMIT ?`, RunSucceeded, RunFailed, RunCancelled, limit)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list pending completions: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var runs []*RunSummary
	for rows.Next() {
		var summary RunSummary
		var createdAt, updatedAt, constraintsRaw string
		if err := rows.Scan(&summary.ID, &summary.DefinitionID, &summary.DefinitionVersion, &summary.DurableKey, &summary.Goal, &summary.Status, &createdAt, &updatedAt,
			&summary.Origin.PrincipalID, &summary.Origin.PrincipalClass, &summary.Origin.AgentID, &summary.Origin.BotVersionID, &summary.Origin.SessionID, &summary.Origin.Reply.Channel, &summary.Origin.Reply.Account, &summary.Origin.Reply.ChannelID, &summary.Origin.Reply.ThreadID, &summary.Origin.Tainted, &summary.ParentRunID,
			&summary.Origin.BudgetPool, &summary.Origin.BudgetScopeKey, &summary.Origin.GoalID, &constraintsRaw, &summary.ErrorCode); err != nil {
			return nil, sqlite.Classify(fmt.Errorf("scan pending completion: %w", err))
		}
		if strings.TrimSpace(constraintsRaw) != "" {
			constraints, err := decodeToolConstraints(constraintsRaw)
			if err != nil {
				return nil, err
			}
			summary.Origin.ToolConstraints = constraints
		}
		summary.CreatedAt, _ = time.Parse(time.RFC3339Nano, createdAt)
		summary.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updatedAt)
		runs = append(runs, &summary)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("iterate pending completions: %w", err))
	}
	return runs, nil
}

func (s *Store) ClaimCompletion(ctx context.Context, runID string, at time.Time) (bool, error) {
	result, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `UPDATE workflow_run SET completion_notified_at = ? WHERE id = ? AND completion_notified_at IS NULL`,
		at.UTC().Format(time.RFC3339Nano), runID)
	if err != nil {
		return false, sqlite.Classify(fmt.Errorf("claim completion: %w", err))
	}
	claimed, err := result.RowsAffected()
	if err != nil {
		return false, sqlite.Classify(fmt.Errorf("claim completion: %w", err))
	}
	return claimed == 1, nil
}

func (s *Store) ReleaseCompletion(ctx context.Context, runID string) (exhausted bool, err error) {
	var attempts int
	err = sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `UPDATE workflow_run SET completion_attempts = completion_attempts + 1,
		completion_notified_at = CASE WHEN completion_attempts + 1 >= ? THEN completion_notified_at ELSE NULL END
		WHERE id = ? RETURNING completion_attempts`, MaxCompletionAttempts, runID).Scan(&attempts)
	if err != nil {
		return false, sqlite.Classify(fmt.Errorf("release completion: %w", err))
	}
	return attempts >= MaxCompletionAttempts, nil
}

func (s *Store) CompletionAttempts(ctx context.Context, runID string) (int, error) {
	var attempts int
	if err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `SELECT completion_attempts FROM workflow_run WHERE id = ?`, runID).Scan(&attempts); err != nil {
		return 0, sqlite.Classify(fmt.Errorf("read completion attempts: %w", err))
	}
	return attempts, nil
}

func (s *Store) runStatus(ctx context.Context, runID string) (string, error) {
	var status string
	if err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `SELECT status FROM workflow_run WHERE id = ?`, runID).Scan(&status); err != nil {
		return "", sqlite.Classify(fmt.Errorf("read run status: %w", err))
	}
	return status, nil
}

func (s *Store) LatestDefinition(ctx context.Context, id string) (*Spec, error) {
	var encoded string
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `SELECT spec_json FROM workflow_definition WHERE id = ? ORDER BY version DESC LIMIT 1`, id).Scan(&encoded)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, codedError(ErrorCodeDefinitionNotFound, "definition "+id+" is not registered")
	}
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("read latest definition: %w", err))
	}
	return decodeSpec(encoded)
}

func (s *Store) LatestActiveDefinition(ctx context.Context, id string) (*Spec, error) {
	var encoded string
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `SELECT spec_json FROM workflow_definition WHERE id = ? AND retired_at IS NULL ORDER BY version DESC LIMIT 1`, id).Scan(&encoded)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, codedError(ErrorCodeDefinitionNotFound, "definition "+id+" is not registered")
	}
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("read latest active definition: %w", err))
	}
	return decodeSpec(encoded)
}

func (s *Store) LatestApprovedDefinition(ctx context.Context, id string) (*Spec, error) {
	var encoded string
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT d.spec_json
		FROM workflow_definition d
		JOIN workflow_approval a ON a.definition_id = d.id AND a.definition_version = d.version AND a.spec_sha256 = d.spec_sha256
		WHERE d.id = ? AND d.retired_at IS NULL
		ORDER BY d.version DESC LIMIT 1`, id,
	).Scan(&encoded)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, codedError(ErrorCodeDefinitionNotFound, "approved definition "+id+" is not registered")
	}
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("read latest approved definition: %w", err))
	}
	return decodeSpec(encoded)
}

func (s *Store) ApprovedRoutines(ctx context.Context) ([]*Spec, error) {
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT d.spec_json
		FROM workflow_definition d
		JOIN workflow_approval a ON a.definition_id = d.id AND a.definition_version = d.version AND a.spec_sha256 = d.spec_sha256
		WHERE d.retired_at IS NULL
		  AND (d.name IS NOT NULL OR a.kind IN ('promoted_job', 'installed'))
		  AND a.kind IN ('routine', 'promoted_job', 'self_improve', 'installed')
		  AND d.version = (
			SELECT MAX(d2.version)
			FROM workflow_definition d2
			JOIN workflow_approval a2 ON a2.definition_id = d2.id AND a2.definition_version = d2.version AND a2.spec_sha256 = d2.spec_sha256
			WHERE d2.id = d.id AND d2.retired_at IS NULL
		  )
		ORDER BY d.id ASC`)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list approved routines: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var routines []*Spec
	for rows.Next() {
		var encoded string
		if err := rows.Scan(&encoded); err != nil {
			return nil, sqlite.Classify(fmt.Errorf("scan approved routine: %w", err))
		}
		spec, err := decodeSpec(encoded)
		if err != nil {
			return nil, err
		}
		routines = append(routines, spec)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("iterate approved routines: %w", err))
	}
	return routines, nil
}

func (s *Store) RunHasActedStep(ctx context.Context, runID string) (bool, error) {
	var exists int
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx,
		`SELECT EXISTS(SELECT 1 FROM workflow_step_run WHERE run_id = ? AND acted = 1)`,
		runID,
	).Scan(&exists)
	if err != nil {
		return false, sqlite.Classify(fmt.Errorf("check acted steps: %w", err))
	}
	return exists == 1, nil
}

func (s *Store) ActiveRunCountsForDefinition(ctx context.Context, defID string) (running, suspended, queued int, err error) {
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		`SELECT status, COUNT(*) FROM workflow_run WHERE definition_id = ? AND status IN (?, ?, ?) GROUP BY status`,
		defID, RunRunning, RunSuspended, RunQueued,
	)
	if err != nil {
		return 0, 0, 0, sqlite.Classify(fmt.Errorf("count active runs by status: %w", err))
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var st string
		var cnt int
		if err := rows.Scan(&st, &cnt); err != nil {
			return 0, 0, 0, sqlite.Classify(fmt.Errorf("scan active run count: %w", err))
		}
		switch st {
		case RunRunning:
			running = cnt
		case RunSuspended:
			suspended = cnt
		case RunQueued:
			queued = cnt
		}
	}
	return running, suspended, queued, rows.Err()
}

func (s *Store) RunsForDefinition(ctx context.Context, defID string, limit int) ([]*RunSummary, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		`SELECT id, definition_id, definition_version, COALESCE(durable_key, ''), goal, status, created_at, updated_at, `+runOriginColumns+`
		FROM workflow_run WHERE definition_id = ? ORDER BY created_at DESC, id DESC LIMIT ?`,
		defID, limit,
	)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list runs for definition: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var runs []*RunSummary
	for rows.Next() {
		var summary RunSummary
		var createdAt, updatedAt, constraintsRaw string
		if err := rows.Scan(&summary.ID, &summary.DefinitionID, &summary.DefinitionVersion, &summary.DurableKey, &summary.Goal, &summary.Status, &createdAt, &updatedAt,
			&summary.Origin.PrincipalID, &summary.Origin.PrincipalClass, &summary.Origin.AgentID, &summary.Origin.BotVersionID, &summary.Origin.SessionID, &summary.Origin.Reply.Channel, &summary.Origin.Reply.Account, &summary.Origin.Reply.ChannelID, &summary.Origin.Reply.ThreadID, &summary.Origin.Tainted, &summary.ParentRunID,
			&summary.Origin.BudgetPool, &summary.Origin.BudgetScopeKey, &summary.Origin.GoalID, &constraintsRaw, &summary.ErrorCode); err != nil {
			return nil, sqlite.Classify(fmt.Errorf("scan definition run: %w", err))
		}
		if strings.TrimSpace(constraintsRaw) != "" {
			if c, cerr := decodeToolConstraints(constraintsRaw); cerr == nil {
				summary.Origin.ToolConstraints = c
			}
		}
		summary.CreatedAt, _ = time.Parse(time.RFC3339Nano, createdAt)
		summary.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updatedAt)
		runs = append(runs, &summary)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("iterate definition runs: %w", err))
	}
	return runs, nil
}

func (s *Store) UpsertRoutineMeta(ctx context.Context, meta *RoutineMeta) error {
	if meta == nil || strings.TrimSpace(meta.DefinitionID) == "" {
		return codedError(ErrorCodeInvalidArgument, "routine meta requires definition_id")
	}
	now := time.Now().UTC()
	if meta.CreatedAt.IsZero() {
		meta.CreatedAt = now
	}
	if meta.UpdatedAt.IsZero() {
		meta.UpdatedAt = now
	}
	access := cmp.Or(strings.TrimSpace(meta.Access), "look")
	tell := cmp.Or(strings.TrimSpace(meta.Tell), "matters")
	ctxMode := cmp.Or(strings.TrimSpace(meta.Context), "full")
	places := meta.Places
	if len(places) == 0 {
		places = []string{"app"}
	}
	placesRaw, err := json.Marshal(places)
	if err != nil {
		return codedError(ErrorCodeInvalidArgument, "encode routine places: "+err.Error())
	}
	version := max(meta.Version, int64(1))
	taintedInt := 0
	var taintSource any
	if meta.Tainted {
		taintedInt = 1
		src := strings.TrimSpace(meta.TaintSource)
		if src == "" {
			src = "content from outside your control"
		}
		if len(src) > 120 {
			src = src[:120]
		}
		taintSource = src
	}
	needsCheckInt := 0
	if meta.NeedsCheck {
		needsCheckInt = 1
	}
	_, err = sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT INTO workflow_routine_meta (
			definition_id, origin_job_id, access, tell, places_json, project_id,
			context, tainted, taint_source, needs_check, version, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(definition_id) DO UPDATE SET
			access = excluded.access,
			tell = excluded.tell,
			places_json = excluded.places_json,
			project_id = excluded.project_id,
			context = excluded.context,
			tainted = excluded.tainted,
			taint_source = excluded.taint_source,
			needs_check = excluded.needs_check,
			version = excluded.version,
			updated_at = excluded.updated_at`,
		meta.DefinitionID, strings.TrimSpace(meta.OriginJobID), access, tell, string(placesRaw), strings.TrimSpace(meta.ProjectID),
		ctxMode, taintedInt, taintSource, needsCheckInt, version,
		meta.CreatedAt.UTC().Format(time.RFC3339Nano), meta.UpdatedAt.UTC().Format(time.RFC3339Nano),
	)
	if err != nil {
		return sqlite.Classify(fmt.Errorf("upsert routine meta: %w", err))
	}
	return nil
}

func scanRoutineMeta(scan func(dest ...any) error) (*RoutineMeta, error) {
	var (
		m            RoutineMeta
		placesRaw    string
		taintedInt   int
		taintSource  sql.NullString
		needsCheckIn int
		createdRaw   string
		updatedRaw   string
	)
	if err := scan(
		&m.DefinitionID, &m.OriginJobID, &m.Access, &m.Tell, &placesRaw, &m.ProjectID,
		&m.Context, &taintedInt, &taintSource, &needsCheckIn, &m.Version, &createdRaw, &updatedRaw,
	); err != nil {
		return nil, err
	}
	m.Tainted = taintedInt != 0
	if taintSource.Valid {
		m.TaintSource = taintSource.String
	}
	m.NeedsCheck = needsCheckIn != 0
	_ = json.Unmarshal([]byte(placesRaw), &m.Places)
	if len(m.Places) == 0 {
		m.Places = []string{"app"}
	}
	m.CreatedAt, _ = time.Parse(time.RFC3339Nano, createdRaw)
	m.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updatedRaw)
	return &m, nil
}

const routineMetaCols = `definition_id, origin_job_id, access, tell, places_json, project_id, context, tainted, taint_source, needs_check, version, created_at, updated_at`

func (s *Store) GetRoutineMeta(ctx context.Context, defID string) (*RoutineMeta, bool, error) {
	row := sqlite.Conn(ctx, s.db).QueryRowContext(ctx,
		`SELECT `+routineMetaCols+` FROM workflow_routine_meta WHERE definition_id = ?`,
		strings.TrimSpace(defID),
	)
	m, err := scanRoutineMeta(row.Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, sqlite.Classify(fmt.Errorf("get routine meta: %w", err))
	}
	return m, true, nil
}

func (s *Store) GetRoutineMetaByOriginJobID(ctx context.Context, originJobID string) (*RoutineMeta, bool, error) {
	if strings.TrimSpace(originJobID) == "" {
		return nil, false, nil
	}
	row := sqlite.Conn(ctx, s.db).QueryRowContext(ctx,
		`SELECT `+routineMetaCols+` FROM workflow_routine_meta WHERE origin_job_id = ?`,
		strings.TrimSpace(originJobID),
	)
	m, err := scanRoutineMeta(row.Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, sqlite.Classify(fmt.Errorf("get routine meta by origin_job_id: %w", err))
	}
	return m, true, nil
}

func (s *Store) BumpRoutineMetaVersionCAS(ctx context.Context, defID string, expectVersion int64, markTainted bool, taintSource string) (int64, error) {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	var res sql.Result
	var err error
	if markTainted {
		src := cmp.Or(strings.TrimSpace(taintSource), "content from outside your control")
		if len(src) > 120 {
			src = src[:120]
		}
		res, err = sqlite.Conn(ctx, s.db).ExecContext(ctx,
			`UPDATE workflow_routine_meta
			 SET version = version + 1,
			     needs_check = 1,
			     tainted = 1,
			     taint_source = COALESCE(taint_source, ?),
			     updated_at = ?
			 WHERE definition_id = ? AND version = ?`,
			src, now, strings.TrimSpace(defID), expectVersion,
		)
	} else {
		res, err = sqlite.Conn(ctx, s.db).ExecContext(ctx,
			`UPDATE workflow_routine_meta SET version = version + 1, updated_at = ? WHERE definition_id = ? AND version = ?`,
			now, strings.TrimSpace(defID), expectVersion,
		)
	}
	if err != nil {
		return 0, sqlite.Classify(fmt.Errorf("bump routine meta version: %w", err))
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, sqlite.Classify(fmt.Errorf("bump routine meta version rows: %w", err))
	}
	if n != 1 {
		return 0, codedError(ErrorCodeVersionConflict, "automation changed concurrently; reload and retry")
	}
	return expectVersion + 1, nil
}

func (s *Store) ConfirmRoutineMeta(ctx context.Context, defID, newContext string) error {
	ctxVal := cmp.Or(strings.TrimSpace(newContext), "full")
	now := time.Now().UTC().Format(time.RFC3339Nano)
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`UPDATE workflow_routine_meta SET needs_check = 0, tainted = 0, taint_source = NULL, context = ?, version = version + 1, updated_at = ? WHERE definition_id = ?`,
		ctxVal, now, strings.TrimSpace(defID),
	)
	if err != nil {
		return sqlite.Classify(fmt.Errorf("confirm routine meta: %w", err))
	}
	return nil
}

type RoutineStats struct {
	ID            string
	Name          string
	Version       int
	SpecDigest    string
	RunCount      int64
	LastRunAt     time.Time
	CreatedAt     time.Time
	RetiredReason string
}

func (s *Store) Routines(ctx context.Context) ([]*Spec, error) {
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `SELECT d.spec_json FROM workflow_definition d
		WHERE d.name IS NOT NULL AND d.source = ? AND d.retired_at IS NULL
		  AND d.version = (SELECT MAX(version) FROM workflow_definition WHERE id = d.id AND retired_at IS NULL)
		ORDER BY d.id`, string(SourceGenerated))
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list routines: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var routines []*Spec
	for rows.Next() {
		var encoded string
		if err := rows.Scan(&encoded); err != nil {
			return nil, sqlite.Classify(fmt.Errorf("scan routine: %w", err))
		}
		spec, err := decodeSpec(encoded)
		if err != nil {
			return nil, err
		}
		routines = append(routines, spec)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("iterate routines: %w", err))
	}
	return routines, nil
}

func (s *Store) ListRoutinesWithStats(ctx context.Context) ([]RoutineStats, error) {
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT d.id, COALESCE(d.name, ''), d.version, d.spec_sha256, d.created_at, d.retired_reason,
		       COUNT(r.id) AS run_count, COALESCE(MAX(r.created_at), '') AS last_run_at
		FROM workflow_definition d
		LEFT JOIN workflow_run r ON r.definition_id = d.id
		WHERE d.name IS NOT NULL AND d.source = ? AND d.retired_at IS NULL
		  AND d.version = (SELECT MAX(version) FROM workflow_definition WHERE id = d.id AND retired_at IS NULL)
		GROUP BY d.id, d.name, d.version, d.spec_sha256, d.created_at, d.retired_reason
		ORDER BY d.id ASC`, string(SourceGenerated))
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list routine stats: %w", err))
	}
	defer func() { _ = rows.Close() }()
	out := []RoutineStats{}
	for rows.Next() {
		var item RoutineStats
		var createdRaw, lastRunRaw string
		if err := rows.Scan(&item.ID, &item.Name, &item.Version, &item.SpecDigest, &createdRaw, &item.RetiredReason, &item.RunCount, &lastRunRaw); err != nil {
			return nil, sqlite.Classify(fmt.Errorf("scan routine stats: %w", err))
		}
		if createdRaw != "" {
			if parsed, perr := time.Parse(time.RFC3339Nano, createdRaw); perr == nil {
				item.CreatedAt = parsed
			}
		}
		if lastRunRaw != "" {
			if parsed, perr := time.Parse(time.RFC3339Nano, lastRunRaw); perr == nil {
				item.LastRunAt = parsed
			}
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("iterate routine stats: %w", err))
	}
	return out, nil
}

func (s *Store) HasActiveRunsForDefinition(ctx context.Context, id string) (bool, error) {
	var count int
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT COUNT(*) FROM workflow_run
		WHERE definition_id = ? AND status IN (?, ?, ?)`,
		id, string(RunQueued), string(RunRunning), string(RunSuspended),
	).Scan(&count)
	if err != nil {
		return false, sqlite.Classify(fmt.Errorf("count active runs for definition: %w", err))
	}
	return count > 0, nil
}

func (s *Store) HasActiveRunsPinnedToPersona(ctx context.Context, agentID, soulSHA256 string) (bool, error) {
	if agentID == "" {
		return false, codedError(ErrorCodeInvalidArgument, "agent_id must not be empty")
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT a.persona_pins
		FROM workflow_run r
		JOIN workflow_approval a
		  ON a.definition_id = r.definition_id AND a.definition_version = r.definition_version
		WHERE r.status IN (?, ?, ?)`,
		string(RunQueued), string(RunRunning), string(RunSuspended),
	)
	if err != nil {
		return false, sqlite.Classify(fmt.Errorf("query active pinned workflow runs: %w", err))
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var rawPins string
		if err := rows.Scan(&rawPins); err != nil {
			return false, sqlite.Classify(fmt.Errorf("scan persona pins: %w", err))
		}
		var pins map[string]PersonaPin
		if err := json.Unmarshal([]byte(rawPins), &pins); err != nil {
			continue
		}
		pin, ok := pins[agentID]
		if !ok {
			continue
		}
		if soulSHA256 == "" || pin.SoulSHA256 == soulSHA256 {
			return true, nil
		}
	}
	if err := rows.Err(); err != nil {
		return false, sqlite.Classify(fmt.Errorf("iterate active pinned workflow runs: %w", err))
	}
	return false, nil
}

func (s *Store) RetireRoutineVersion(ctx context.Context, id string, version int, reason string, at time.Time) error {
	if id == "" || version < 1 {
		return codedError(ErrorCodeInvalidArgument, "routine id and positive version are required")
	}
	if len(reason) > 512 {
		return codedError(ErrorCodeInvalidArgument, "retired reason exceeds 512 bytes")
	}
	return sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		active, err := s.HasActiveRunsForDefinition(txCtx, id)
		if err != nil {
			return err
		}
		if active {
			return codedError(ErrorCodeRoutineInvalid, "routine "+id+" has active runs and cannot be retired")
		}
		res, err := sqlite.Conn(txCtx, s.db).ExecContext(txCtx, `
			UPDATE workflow_definition
			SET retired_at = ?, retired_reason = ?
			WHERE id = ? AND version = ? AND retired_at IS NULL`,
			at.UTC().Format(time.RFC3339Nano), reason, id, version,
		)
		if err != nil {
			return sqlite.Classify(fmt.Errorf("retire routine version: %w", err))
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return sqlite.Classify(fmt.Errorf("retire routine version: %w", err))
		}
		if affected != 1 {
			return codedError(ErrorCodeDefinitionNotFound, fmt.Sprintf("active routine %s version %d not found", id, version))
		}
		return nil
	})
}

func (s *Store) RestoreRoutineVersion(ctx context.Context, id string, version int) error {
	if id == "" || version < 1 {
		return codedError(ErrorCodeInvalidArgument, "routine id and positive version are required")
	}
	return sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		var newerActive int
		if err := conn.QueryRowContext(txCtx, `
			SELECT COUNT(*) FROM workflow_definition
			WHERE id = ? AND version > ? AND retired_at IS NULL`,
			id, version,
		).Scan(&newerActive); err != nil {
			return sqlite.Classify(fmt.Errorf("check newer active routine version: %w", err))
		}
		if newerActive > 0 {
			return codedError(ErrorCodeApprovalConflict, fmt.Sprintf("routine %s has a newer active version than %d", id, version))
		}
		res, err := conn.ExecContext(txCtx, `
			UPDATE workflow_definition
			SET retired_at = NULL, retired_reason = ''
			WHERE id = ? AND version = ? AND retired_at IS NOT NULL`,
			id, version,
		)
		if err != nil {
			return sqlite.Classify(fmt.Errorf("restore routine version: %w", err))
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return sqlite.Classify(fmt.Errorf("restore routine version: %w", err))
		}
		if affected != 1 {
			return codedError(ErrorCodeDefinitionNotFound, fmt.Sprintf("retired routine %s version %d not found", id, version))
		}
		return nil
	})
}

func (s *Store) RunByDurableKey(ctx context.Context, durableKey string) (*RunSummary, bool, error) {
	var runID string
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `SELECT id FROM workflow_run WHERE durable_key = ?`, durableKey).Scan(&runID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, sqlite.Classify(fmt.Errorf("read run by durable key: %w", err))
	}
	run, err := s.Run(ctx, runID)
	return run, err == nil, err
}

const durableKeyBatchSize = 500

func (s *Store) DurableKeysByRunIDs(ctx context.Context, runIDs []string) (map[string]string, error) {
	keys := make(map[string]string)
	if len(runIDs) == 0 {
		return keys, nil
	}
	for start := 0; start < len(runIDs); start += durableKeyBatchSize {
		end := min(start+durableKeyBatchSize, len(runIDs))
		if err := s.durableKeysBatch(ctx, runIDs[start:end], keys); err != nil {
			return nil, err
		}
	}
	return keys, nil
}

func (s *Store) durableKeysBatch(ctx context.Context, batch []string, out map[string]string) error {
	encoded, err := json.Marshal(batch)
	if err != nil {
		return fmt.Errorf("workflow durable keys: encode batch: %w", err)
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		`SELECT id, COALESCE(durable_key, '') FROM workflow_run WHERE id IN (SELECT value FROM json_each(?))`,
		string(encoded),
	)
	if err != nil {
		return sqlite.Classify(fmt.Errorf("workflow durable keys: %w", err))
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id, durableKey string
		if err := rows.Scan(&id, &durableKey); err != nil {
			return sqlite.Classify(fmt.Errorf("workflow durable keys: %w", err))
		}
		if durableKey != "" {
			out[id] = durableKey
		}
	}
	if err := rows.Err(); err != nil {
		return sqlite.Classify(fmt.Errorf("workflow durable keys: %w", err))
	}
	return nil
}
