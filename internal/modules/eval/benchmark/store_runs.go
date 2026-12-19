package benchmark

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/sqlite"
)

type BenchmarkRun struct {
	ID                    string          `json:"id"`
	Label                 string          `json:"label,omitempty"`
	AgentID               string          `json:"agent_id"`
	Mode                  string          `json:"mode"`
	Status                string          `json:"status"`
	SuiteDigest           string          `json:"suite_digest"`
	VariantName           string          `json:"variant_name"`
	VariantJSON           json.RawMessage `json:"variant_json"`
	VariantDigest         string          `json:"variant_digest"`
	FixturesTotal         int             `json:"fixtures_total"`
	TrialsPerFixture      int             `json:"trials_per_fixture"`
	KValue                int             `json:"k_value"`
	TrialsCompleted       int             `json:"trials_completed"`
	TrialsPassed          int             `json:"trials_passed"`
	TrialsSkipped         int             `json:"trials_skipped"`
	PassAt1               float64         `json:"pass_at_1"`
	PassAtK               float64         `json:"pass_at_k"`
	PassPowK              float64         `json:"pass_pow_k"`
	LoopRate              float64         `json:"loop_rate"`
	MeanLoopInterventions float64         `json:"mean_loop_interventions"`
	CacheHitRatio         float64         `json:"cache_hit_ratio"`
	PromptTokensTotal     int64           `json:"prompt_tokens_total"`
	CachedTokensTotal     int64           `json:"cached_tokens_total"`
	OutputTokensTotal     int64           `json:"output_tokens_total"`
	ThinkingTokensTotal   int64           `json:"thinking_tokens_total"`
	MeanCostMicros        int64           `json:"mean_cost_micros"`
	TotalCostMicros       int64           `json:"total_cost_micros"`
	BudgetMicros          int64           `json:"budget_micros"`
	P50DurationMS         int64           `json:"p50_duration_ms"`
	P95DurationMS         int64           `json:"p95_duration_ms"`
	CreatedAt             time.Time       `json:"created_at"`
}

type BenchmarkTrial struct {
	RunID             string  `json:"run_id"`
	FixtureID         string  `json:"fixture_id"`
	TrialIndex        int     `json:"trial_index"`
	FixtureDigest     string  `json:"fixture_digest"`
	Passed            bool    `json:"passed"`
	Score             float64 `json:"score"`
	LoopTriggered     bool    `json:"loop_triggered"`
	LoopInterventions int     `json:"loop_interventions"`
	PromptTokens      int64   `json:"prompt_tokens"`
	CachedTokens      int64   `json:"cached_tokens"`
	OutputTokens      int64   `json:"output_tokens"`
	ThinkingTokens    int64   `json:"thinking_tokens"`
	ToolCalls         int     `json:"tool_calls"`
	CostMicros        int64   `json:"cost_micros"`
	DurationMS        int64   `json:"duration_ms"`
	FailureCode       string  `json:"failure_code,omitempty"`
	TraceDigest       string  `json:"trace_digest,omitempty"`
}

type ABComparisonRecord struct {
	ID             string          `json:"id"`
	BaselineRunID  string          `json:"baseline_run_id"`
	CandidateRunID string          `json:"candidate_run_id"`
	SuiteDigest    string          `json:"suite_digest"`
	GatePolicyJSON json.RawMessage `json:"gate_policy_json"`
	Verdict        string          `json:"verdict"`
	SummaryJSON    json.RawMessage `json:"summary_json"`
	CreatedAt      time.Time       `json:"created_at"`
}

type FixtureTrialSummary struct {
	RunID         string    `json:"run_id"`
	VariantName   string    `json:"variant_name"`
	Mode          string    `json:"mode"`
	Trials        int       `json:"trials"`
	Passed        int       `json:"passed"`
	LoopTriggered int       `json:"loop_triggered"`
	CacheHitRatio float64   `json:"cache_hit_ratio"`
	MeanCostMicro int64     `json:"mean_cost_micros"`
	CreatedAt     time.Time `json:"created_at"`
}

const selectRunColumns = `id, label, agent_id, mode, status, suite_digest, variant_name,
	variant_json, variant_digest, fixtures_total, trials_per_fixture, k_value,
	trials_completed, trials_passed, trials_skipped, pass_at_1, pass_at_k, pass_pow_k,
	loop_rate, mean_loop_interventions, cache_hit_ratio, prompt_tokens_total,
	cached_tokens_total, output_tokens_total, thinking_tokens_total, mean_cost_micros,
	total_cost_micros, budget_micros, p50_duration_ms, p95_duration_ms, created_at`

const selectTrialColumns = `run_id, fixture_id, trial_index, fixture_digest, passed, score,
	loop_triggered, loop_interventions, prompt_tokens, cached_tokens, output_tokens,
	thinking_tokens, tool_calls, cost_micros, duration_ms, failure_code, trace_digest`

func (s *SQLiteStore) SaveRun(ctx context.Context, run *BenchmarkRun, trials []BenchmarkTrial) error {
	if run == nil {
		return errorf(ErrorCodeInvalidArgument, "benchmark run must not be nil")
	}
	if run.ID == "" {
		id, err := newID("bmr_")
		if err != nil {
			return err
		}
		run.ID = id
	}
	if run.CreatedAt.IsZero() {
		run.CreatedAt = s.now().UTC()
	}
	createdText := sqlite.FormatTime(run.CreatedAt)

	return sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		q := sqlite.Conn(txCtx, s.db)
		_, err := q.ExecContext(txCtx,
			`INSERT INTO benchmark_run (
				id, label, agent_id, mode, status, suite_digest, variant_name,
				variant_json, variant_digest, fixtures_total, trials_per_fixture, k_value,
				trials_completed, trials_passed, trials_skipped, pass_at_1, pass_at_k, pass_pow_k,
				loop_rate, mean_loop_interventions, cache_hit_ratio, prompt_tokens_total,
				cached_tokens_total, output_tokens_total, thinking_tokens_total, mean_cost_micros,
				total_cost_micros, budget_micros, p50_duration_ms, p95_duration_ms, created_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			run.ID, run.Label, run.AgentID, run.Mode, run.Status, run.SuiteDigest, run.VariantName,
			string(run.VariantJSON), run.VariantDigest, run.FixturesTotal, run.TrialsPerFixture, run.KValue,
			run.TrialsCompleted, run.TrialsPassed, run.TrialsSkipped, run.PassAt1, run.PassAtK, run.PassPowK,
			run.LoopRate, run.MeanLoopInterventions, run.CacheHitRatio, run.PromptTokensTotal,
			run.CachedTokensTotal, run.OutputTokensTotal, run.ThinkingTokensTotal, run.MeanCostMicros,
			run.TotalCostMicros, run.BudgetMicros, run.P50DurationMS, run.P95DurationMS, createdText,
		)
		if err != nil {
			return mapSQLiteError(err, "insert benchmark run")
		}
		for i := range trials {
			tr := &trials[i]
			tr.RunID = run.ID
			passedInt := 0
			if tr.Passed {
				passedInt = 1
			}
			loopInt := 0
			if tr.LoopTriggered {
				loopInt = 1
			}
			_, err := q.ExecContext(txCtx,
				`INSERT INTO benchmark_trial (
					run_id, fixture_id, trial_index, fixture_digest, passed, score,
					loop_triggered, loop_interventions, prompt_tokens, cached_tokens, output_tokens,
					thinking_tokens, tool_calls, cost_micros, duration_ms, failure_code, trace_digest
				) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				tr.RunID, tr.FixtureID, tr.TrialIndex, tr.FixtureDigest, passedInt, tr.Score,
				loopInt, tr.LoopInterventions, tr.PromptTokens, tr.CachedTokens, tr.OutputTokens,
				tr.ThinkingTokens, tr.ToolCalls, tr.CostMicros, tr.DurationMS, tr.FailureCode, tr.TraceDigest,
			)
			if err != nil {
				return mapSQLiteError(err, "insert benchmark trial")
			}
		}
		return nil
	})
}

func (s *SQLiteStore) GetRun(ctx context.Context, runID string) (BenchmarkRun, []BenchmarkTrial, error) {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return BenchmarkRun{}, nil, errorf(ErrorCodeInvalidArgument, "run id is required")
	}
	q := sqlite.Conn(ctx, s.db)
	row := q.QueryRowContext(ctx,
		`SELECT `+selectRunColumns+` FROM benchmark_run WHERE id = ?`,
		runID,
	)
	run, err := scanRun(row)
	if errors.Is(err, sql.ErrNoRows) {
		return BenchmarkRun{}, nil, errorf(ErrorCodeNotFound, "benchmark run %q not found", runID)
	}
	if err != nil {
		return BenchmarkRun{}, nil, mapSQLiteError(err, "load benchmark run")
	}

	rows, err := q.QueryContext(ctx,
		`SELECT `+selectTrialColumns+`
		 FROM benchmark_trial
		 WHERE run_id = ?
		 ORDER BY fixture_id ASC, trial_index ASC`,
		runID,
	)
	if err != nil {
		return BenchmarkRun{}, nil, mapSQLiteError(err, "load benchmark trials")
	}
	defer func() { _ = rows.Close() }()

	var trials []BenchmarkTrial
	for rows.Next() {
		tr, scanErr := scanTrial(rows)
		if scanErr != nil {
			return BenchmarkRun{}, nil, mapSQLiteError(scanErr, "scan benchmark trial")
		}
		trials = append(trials, tr)
	}
	if err := rows.Err(); err != nil {
		return BenchmarkRun{}, nil, mapSQLiteError(err, "iterate benchmark trials")
	}
	return run, trials, nil
}

func (s *SQLiteStore) RecentFixtureTrials(ctx context.Context, fixtureID string, limit int) ([]FixtureTrialSummary, error) {
	if limit < 0 {
		return nil, errorf(ErrorCodeInvalidArgument, "limit must not be negative")
	}
	if limit == 0 {
		return nil, nil
	}
	if limit > 20 {
		limit = 20
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		`SELECT r.id, r.variant_name, r.mode, COUNT(t.trial_index), SUM(t.passed),
			SUM(t.loop_triggered), SUM(t.cached_tokens), SUM(t.prompt_tokens),
			CAST(AVG(t.cost_micros) AS INTEGER), r.created_at
		 FROM benchmark_trial t
		 JOIN benchmark_run r ON r.id = t.run_id
		 WHERE t.fixture_id = ?
		 GROUP BY r.id
		 ORDER BY r.created_at DESC
		 LIMIT ?`,
		fixtureID, limit,
	)
	if err != nil {
		return nil, mapSQLiteError(err, "query recent fixture trials")
	}
	defer func() { _ = rows.Close() }()

	var out []FixtureTrialSummary
	for rows.Next() {
		var item FixtureTrialSummary
		var cachedSum, promptSum int64
		var createdAtText string
		if scanErr := rows.Scan(
			&item.RunID, &item.VariantName, &item.Mode, &item.Trials, &item.Passed,
			&item.LoopTriggered, &cachedSum, &promptSum, &item.MeanCostMicro, &createdAtText,
		); scanErr != nil {
			return nil, mapSQLiteError(scanErr, "scan recent fixture trial summary")
		}
		item.CacheHitRatio = CacheHitRatio(cachedSum, promptSum)
		t, parseErr := sqlite.ParseTime(createdAtText)
		if parseErr != nil {
			return nil, wrapError(ErrorCodeStorageFailed, "parse run created_at", parseErr)
		}
		item.CreatedAt = t
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, mapSQLiteError(err, "iterate recent fixture trials")
	}
	return out, nil
}

func (s *SQLiteStore) SaveComparison(ctx context.Context, rec *ABComparisonRecord) error {
	if rec == nil {
		return errorf(ErrorCodeInvalidArgument, "comparison record must not be nil")
	}
	if rec.ID == "" {
		id, err := newID("bmc_")
		if err != nil {
			return err
		}
		rec.ID = id
	}
	if rec.CreatedAt.IsZero() {
		rec.CreatedAt = s.now().UTC()
	}
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`INSERT INTO benchmark_ab_comparison (
			id, baseline_run_id, candidate_run_id, suite_digest,
			gate_policy_json, verdict, summary_json, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		rec.ID, rec.BaselineRunID, rec.CandidateRunID, rec.SuiteDigest,
		string(rec.GatePolicyJSON), rec.Verdict, string(rec.SummaryJSON), sqlite.FormatTime(rec.CreatedAt),
	)
	if err != nil {
		return mapSQLiteError(err, "insert benchmark comparison")
	}
	return nil
}

func (s *SQLiteStore) GetComparison(ctx context.Context, id string) (ABComparisonRecord, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return ABComparisonRecord{}, errorf(ErrorCodeInvalidArgument, "comparison id is required")
	}
	var rec ABComparisonRecord
	var gateJSON, summaryJSON, createdText string
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx,
		`SELECT id, baseline_run_id, candidate_run_id, suite_digest,
			gate_policy_json, verdict, summary_json, created_at
		 FROM benchmark_ab_comparison
		 WHERE id = ?`,
		id,
	).Scan(&rec.ID, &rec.BaselineRunID, &rec.CandidateRunID, &rec.SuiteDigest, &gateJSON, &rec.Verdict, &summaryJSON, &createdText)
	if errors.Is(err, sql.ErrNoRows) {
		return ABComparisonRecord{}, errorf(ErrorCodeNotFound, "benchmark comparison %q not found", id)
	}
	if err != nil {
		return ABComparisonRecord{}, mapSQLiteError(err, "load benchmark comparison")
	}
	rec.GatePolicyJSON = json.RawMessage(gateJSON)
	rec.SummaryJSON = json.RawMessage(summaryJSON)
	t, parseErr := sqlite.ParseTime(createdText)
	if parseErr != nil {
		return ABComparisonRecord{}, wrapError(ErrorCodeStorageFailed, "parse comparison created_at", parseErr)
	}
	rec.CreatedAt = t
	return rec, nil
}

func scanRun(row rowScanner) (BenchmarkRun, error) {
	var r BenchmarkRun
	var variantJSON, createdText string
	err := row.Scan(
		&r.ID, &r.Label, &r.AgentID, &r.Mode, &r.Status, &r.SuiteDigest, &r.VariantName,
		&variantJSON, &r.VariantDigest, &r.FixturesTotal, &r.TrialsPerFixture, &r.KValue,
		&r.TrialsCompleted, &r.TrialsPassed, &r.TrialsSkipped, &r.PassAt1, &r.PassAtK, &r.PassPowK,
		&r.LoopRate, &r.MeanLoopInterventions, &r.CacheHitRatio, &r.PromptTokensTotal,
		&r.CachedTokensTotal, &r.OutputTokensTotal, &r.ThinkingTokensTotal, &r.MeanCostMicros,
		&r.TotalCostMicros, &r.BudgetMicros, &r.P50DurationMS, &r.P95DurationMS, &createdText,
	)
	if err != nil {
		return BenchmarkRun{}, err
	}
	r.VariantJSON = json.RawMessage(variantJSON)
	t, err := sqlite.ParseTime(createdText)
	if err != nil {
		return BenchmarkRun{}, wrapError(ErrorCodeStorageFailed, "parse run created_at", err)
	}
	r.CreatedAt = t
	return r, nil
}

func scanTrial(row rowScanner) (BenchmarkTrial, error) {
	var tr BenchmarkTrial
	var passedInt, loopInt int
	err := row.Scan(
		&tr.RunID, &tr.FixtureID, &tr.TrialIndex, &tr.FixtureDigest, &passedInt, &tr.Score,
		&loopInt, &tr.LoopInterventions, &tr.PromptTokens, &tr.CachedTokens, &tr.OutputTokens,
		&tr.ThinkingTokens, &tr.ToolCalls, &tr.CostMicros, &tr.DurationMS, &tr.FailureCode, &tr.TraceDigest,
	)
	if err != nil {
		return BenchmarkTrial{}, err
	}
	tr.Passed = passedInt == 1
	tr.LoopTriggered = loopInt == 1
	return tr, nil
}
