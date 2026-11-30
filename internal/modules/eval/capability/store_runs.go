package capability

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/anggasct/aura/internal/platform/sqlite"
)

const (
	ModeDeterministic = "deterministic"
	ModeLive          = "live"
	ModeAll           = "all"

	RunStatusPassed          = "passed"
	RunStatusFailed          = "failed"
	RunStatusBudgetExhausted = "budget_exhausted"
)

type EvalRun struct {
	ID           string  `json:"id"`
	Label        string  `json:"label"`
	AgentID      string  `json:"agent_id"`
	EvalDigest   string  `json:"eval_digest"`
	SuiteDigest  string  `json:"suite_digest"`
	Mode         string  `json:"mode"`
	Status       string  `json:"status"`
	CasesTotal   int     `json:"cases_total"`
	CasesPassed  int     `json:"cases_passed"`
	CasesFailed  int     `json:"cases_failed"`
	CasesSkipped int     `json:"cases_skipped"`
	MeanScore    float64 `json:"mean_score"`
	CostMicros   int64   `json:"cost_micros"`
	BudgetMicros int64   `json:"budget_micros"`
	CreatedAt    string  `json:"created_at"`
}

type RunCaseResult struct {
	RunID        string  `json:"run_id"`
	CaseID       string  `json:"case_id"`
	CaseSlug     string  `json:"case_slug"`
	CaseStatus   string  `json:"case_status"`
	CaseKind     string  `json:"case_kind"`
	CaseSpecJSON string  `json:"-"`
	CaseDigest   string  `json:"case_digest"`
	Passed       bool    `json:"passed"`
	Score        float64 `json:"score"`
	FailureCode  string  `json:"failure_code"`
	CostMicros   int64   `json:"cost_micros"`
	DurationMS   int64   `json:"duration_ms"`
}

type RunListFilter struct {
	AgentID string
	Label   string
	Limit   int
}

func (s *SQLiteStore) SaveRun(ctx context.Context, run *EvalRun, results []RunCaseResult) error {
	if run == nil {
		return errorf(ErrorCodeInvalidArgument, "run is required")
	}
	if run.ID == "" {
		id, err := newID("cer_")
		if err != nil {
			return err
		}
		run.ID = id
	}
	if run.CreatedAt == "" {
		run.CreatedAt = s.now().UTC().Format(timeFormat)
	}
	return sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		if _, err := conn.ExecContext(txCtx, `
			INSERT INTO capability_eval_run (
				id, label, agent_id, eval_digest, suite_digest, mode, status,
				cases_total, cases_passed, cases_failed, cases_skipped,
				mean_score, cost_micros, budget_micros, created_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			run.ID, run.Label, run.AgentID, run.EvalDigest, run.SuiteDigest, run.Mode, run.Status,
			run.CasesTotal, run.CasesPassed, run.CasesFailed, run.CasesSkipped,
			run.MeanScore, run.CostMicros, run.BudgetMicros, run.CreatedAt,
		); err != nil {
			return storageErr(err, "insert capability eval run")
		}
		for i := range results {
			r := &results[i]
			r.RunID = run.ID
			passedInt := 0
			if r.Passed {
				passedInt = 1
			}
			if _, err := conn.ExecContext(txCtx, `
				INSERT INTO capability_eval_case_result (
					run_id, case_id, case_digest, passed, score, failure_code, cost_micros, duration_ms
				) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
				r.RunID, r.CaseID, r.CaseDigest, passedInt, r.Score, r.FailureCode, r.CostMicros, r.DurationMS,
			); err != nil {
				return storageErr(err, "insert capability eval case result")
			}
		}
		return nil
	})
}

func (s *SQLiteStore) ListRuns(ctx context.Context, filter *RunListFilter) ([]EvalRun, error) {
	if filter == nil {
		filter = &RunListFilter{}
	}
	limit := filter.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 50 {
		limit = 50
	}
	var conds []string
	var args []any
	if filter.AgentID != "" {
		conds = append(conds, "agent_id = ?")
		args = append(args, filter.AgentID)
	}
	if filter.Label != "" {
		conds = append(conds, "label = ?")
		args = append(args, filter.Label)
	}
	query := `
		SELECT id, label, agent_id, eval_digest, suite_digest, mode, status,
		       cases_total, cases_passed, cases_failed, cases_skipped,
		       mean_score, cost_micros, budget_micros, created_at
		FROM capability_eval_run`
	if len(conds) > 0 {
		query += " WHERE " + strings.Join(conds, " AND ")
	}
	query += " ORDER BY created_at DESC, id DESC LIMIT ?"
	args = append(args, limit)

	conn := sqlite.Conn(ctx, s.db)
	rows, err := conn.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, storageErr(err, "list capability eval runs")
	}
	defer func() { _ = rows.Close() }()

	out := []EvalRun{}
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, storageErr(err, "scan capability eval run")
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, storageErr(err, "iterate capability eval runs")
	}
	return out, nil
}

func (s *SQLiteStore) GetRun(ctx context.Context, id string) (*EvalRun, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "run id is required")
	}
	conn := sqlite.Conn(ctx, s.db)
	r, err := scanRun(conn.QueryRowContext(ctx, `
		SELECT id, label, agent_id, eval_digest, suite_digest, mode, status,
		       cases_total, cases_passed, cases_failed, cases_skipped,
		       mean_score, cost_micros, budget_micros, created_at
		FROM capability_eval_run
		WHERE id = ?`, id))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errorf(ErrorCodeNotFound, "eval run %q not found", id)
		}
		return nil, storageErr(err, "query capability eval run")
	}
	return &r, nil
}

func (s *SQLiteStore) GetRunResults(ctx context.Context, runID string) ([]RunCaseResult, error) {
	conn := sqlite.Conn(ctx, s.db)
	rows, err := conn.QueryContext(ctx, `
		SELECT r.run_id, r.case_id, c.slug, c.status, c.kind, c.spec_json,
		       r.case_digest, r.passed, r.score, r.failure_code, r.cost_micros, r.duration_ms
		FROM capability_eval_case_result r
		JOIN capability_eval_case c ON c.id = r.case_id
		WHERE r.run_id = ?
		ORDER BY c.slug ASC`, runID)
	if err != nil {
		return nil, storageErr(err, "query capability eval run results")
	}
	defer func() { _ = rows.Close() }()

	out := []RunCaseResult{}
	for rows.Next() {
		var item RunCaseResult
		var passed int
		if err := rows.Scan(
			&item.RunID, &item.CaseID, &item.CaseSlug, &item.CaseStatus, &item.CaseKind, &item.CaseSpecJSON,
			&item.CaseDigest, &passed, &item.Score, &item.FailureCode, &item.CostMicros, &item.DurationMS,
		); err != nil {
			return nil, storageErr(err, "scan capability eval run result")
		}
		item.Passed = passed == 1
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, storageErr(err, "iterate capability eval run results")
	}
	return out, nil
}

func (s *SQLiteStore) SelectActiveCases(ctx context.Context, agentID, capabilityGroup, mode string, selectors []string, maxCases int) ([]EvalCase, error) {
	if agentID == "" {
		agentID = "main"
	}
	conds := []string{"status = 'active'", "agent_id = ?"}
	args := []any{agentID}
	if capabilityGroup != "" {
		conds = append(conds, "capability_group = ?")
		args = append(args, capabilityGroup)
	}
	switch mode {
	case ModeDeterministic:
		conds = append(conds, "kind = 'deterministic'")
	case ModeLive:
		conds = append(conds, "kind = 'rubric'")
	case ModeAll:
	default:
		return nil, errorf(ErrorCodeInvalidArgument, "unsupported eval mode %q", mode)
	}

	query := selectCaseCols + " WHERE " + strings.Join(conds, " AND ") + " ORDER BY CASE kind WHEN 'deterministic' THEN 0 ELSE 1 END, slug ASC"
	conn := sqlite.Conn(ctx, s.db)
	rows, err := conn.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, storageErr(err, "select active capability eval cases")
	}
	defer func() { _ = rows.Close() }()

	all := []EvalCase{}
	for rows.Next() {
		c, err := scanCase(rows)
		if err != nil {
			return nil, storageErr(err, "scan active capability eval case")
		}
		all = append(all, c)
	}
	if err := rows.Err(); err != nil {
		return nil, storageErr(err, "iterate active capability eval cases")
	}

	selected := all
	if len(selectors) > 0 {
		byID := make(map[string]EvalCase, len(all))
		bySlug := make(map[string]EvalCase, len(all))
		for i := range all {
			byID[all[i].ID] = all[i]
			bySlug[all[i].Slug] = all[i]
		}
		seen := make(map[string]bool, len(selectors))
		selected = make([]EvalCase, 0, len(selectors))
		for _, rawSel := range selectors {
			sel := strings.TrimSpace(rawSel)
			if sel == "" {
				continue
			}
			c, ok := byID[sel]
			if !ok {
				c, ok = bySlug[sel]
			}
			if !ok {
				return nil, errorf(ErrorCodeNotFound, "active eval case %q not found for agent %q and mode %q", sel, agentID, mode)
			}
			if !seen[c.ID] {
				seen[c.ID] = true
				selected = append(selected, c)
			}
		}
	}
	if maxCases > 0 && len(selected) > maxCases {
		return nil, errorf(ErrorCodeInvalidArgument, "selected %d active cases exceeds max_cases_per_run (%d)", len(selected), maxCases)
	}
	return selected, nil
}

func scanRun(r rowScanner) (EvalRun, error) {
	var run EvalRun
	err := r.Scan(
		&run.ID, &run.Label, &run.AgentID, &run.EvalDigest, &run.SuiteDigest, &run.Mode, &run.Status,
		&run.CasesTotal, &run.CasesPassed, &run.CasesFailed, &run.CasesSkipped,
		&run.MeanScore, &run.CostMicros, &run.BudgetMicros, &run.CreatedAt,
	)
	if err != nil {
		return EvalRun{}, err
	}
	return run, nil
}
