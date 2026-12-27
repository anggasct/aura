package child_test

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/child"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type stubChildExec struct {
	fn func(ctx context.Context, req *child.RunRequest) (child.Result, error)
}

func (s *stubChildExec) RunSession(ctx context.Context, req *child.RunRequest) (child.Result, error) {
	return s.fn(ctx, req)
}

func (s *stubChildExec) CancelSession(context.Context, string) error { return nil }

func TestClassifyFailureAndSecretRedaction(t *testing.T) {
	vault := secret.New()
	vault.Set("api_key", "sk-super-secret-value-99999")

	code, msg, tool := child.ClassifyFailure(
		child.StatusFailed,
		&child.Result{FailedTool: "web_search"},
		errors.New("upstream provider error 503 with key sk-super-secret-value-99999"),
		vault,
	)
	if code != child.FailureCodeProviderError {
		t.Fatalf("errorCode = %q, want %q", code, child.FailureCodeProviderError)
	}
	if tool != "web_search" {
		t.Fatalf("failedTool = %q, want web_search", tool)
	}
	if strings.Contains(msg, "sk-super-secret-value-99999") {
		t.Fatalf("error_message leaked secret: %q", msg)
	}

	bCode, _, bTool := child.ClassifyFailure(
		child.StatusFailed,
		&child.Result{FailedTool: "web_search"},
		child.Errorf(child.ErrorCodeBudgetExceeded, "child budget is exceeded"),
		vault,
	)
	if bCode != child.FailureCodeBudgetExceeded || bTool != "" {
		t.Fatalf("budget classify = (%q, %q), want (%q, empty)", bCode, bTool, child.FailureCodeBudgetExceeded)
	}

	cCode, _, cTool := child.ClassifyFailure(
		child.StatusFailed,
		&child.Result{FailedTool: "web_search"},
		child.Errorf(child.ErrorCodeBudgetExceeded, "child cost budget is exceeded"),
		vault,
	)
	if cCode != child.FailureCodeCostBudgetExceeded || cTool != "" {
		t.Fatalf("cost budget classify = (%q, %q), want (%q, empty)", cCode, cTool, child.FailureCodeCostBudgetExceeded)
	}

	tbCode, _, tbTool := child.ClassifyFailure(
		child.StatusFailed,
		&child.Result{FailedTool: "read_file"},
		fault.New(turn.ErrorCodeToolBudgetExhausted, "tool budget exceeded"),
		vault,
	)
	if tbCode != child.FailureCodeToolBudgetExceeded || tbTool != "" {
		t.Fatalf("tool budget classify = (%q, %q), want (%q, empty)", tbCode, tbTool, child.FailureCodeToolBudgetExceeded)
	}

	tCode, _, _ := child.ClassifyFailure(child.StatusFailed, nil, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "policy denied"), vault)
	if tCode != child.FailureCodeToolDenied {
		t.Fatalf("tool denied code = %q, want %q", tCode, child.FailureCodeToolDenied)
	}

	aCode, _, _ := child.ClassifyFailure(child.StatusFailed, nil, toolbroker.Errorf(toolbroker.ResultApprovalRequired, "approval needed"), vault)
	if aCode != child.FailureCodeApprovalDenied {
		t.Fatalf("approval denied code = %q, want %q", aCode, child.FailureCodeApprovalDenied)
	}
}

func TestHandlerPersistsFailureDiagnosticsAndOutboxSummary(t *testing.T) {
	ctx := t.Context()
	dbPath := filepath.Join(t.TempDir(), "child-diag.db")
	sqlitetest.Seed(t, dbPath, turnstore.Schema(), child.Schema())
	db, err := sqlite.Open(ctx, dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	ts := turnstore.NewTurnStore(db)
	for _, id := range []string{"main/app/p1", "child:ch-fail", "child:ch-budget", "child:ch-cost-cap"} {
		if err := ts.CreateSession(ctx, &turn.Session{
			ID: id, OwnerID: principal.OwnerID, AgentID: "main", CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			t.Fatalf("CreateSession(%s): %v", id, err)
		}
	}

	store, err := child.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	runs, err := child.NewStoreHandlerRuns(store)
	if err != nil {
		t.Fatalf("NewStoreHandlerRuns: %v", err)
	}
	vault := secret.New()
	vault.Set("token", "secret-tok-abc123456")

	for _, tc := range []struct {
		id     string
		sess   string
		budget string
	}{
		{id: "ch-fail", sess: "child:ch-fail", budget: `{"max_tokens":64000}`},
		{id: "ch-budget", sess: "child:ch-budget", budget: `{"max_tokens":500}`},
	} {
		if err := store.InsertRun(ctx, &child.Run{
			ID:               tc.id,
			IdempotencyKey:   "idem-" + tc.id,
			ParentSessionID:  "main/app/p1",
			ParentTurnID:     "turn-1",
			ParentInvocation: "inv-1",
			ChildSessionID:   tc.sess,
			DurableKey:       "child/" + tc.id + "/g1",
			ContextDigest:    "dig-1",
			GrantsJSON:       `[]`,
			BudgetJSON:       tc.budget,
			State:            child.StatusQueued,
			Background:       true,
			AgentID:          "researcher",
			TaskSummary:      "research market trends",
			Deadline:         now.Add(5 * time.Minute),
			CreatedAt:        now,
			UpdatedAt:        now,
		}); err != nil {
			t.Fatalf("InsertRun(%s): %v", tc.id, err)
		}
	}

	handler, err := child.NewHandler(&child.HandlerDeps{
		Runs:  runs,
		Vault: vault,
		Exec: &stubChildExec{fn: func(_ context.Context, req *child.RunRequest) (child.Result, error) {
			if req.ChildID == "ch-fail" {
				return child.Result{
					TokensUsed: 1200,
					CostMicros: 400,
					FailedTool: "web_search",
				}, errors.New("rate limit 429 using secret-tok-abc123456")
			}
			return child.Result{
				Status:     "completed",
				Output:     "done",
				TokensUsed: 900,
				CostMicros: 200,
			}, nil
		}},
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	for _, tc := range []struct {
		id   string
		sess string
	}{
		{id: "ch-fail", sess: "child:ch-fail"},
		{id: "ch-budget", sess: "child:ch-budget"},
	} {
		payload, err := json.Marshal(child.StartPayload{
			ChildID:    tc.id,
			SessionID:  tc.sess,
			DurableKey: "child/" + tc.id + "/g1",
			Generation: 1,
			Task:       "research market trends",
		})
		if err != nil {
			t.Fatalf("marshal start payload: %v", err)
		}
		_ = handler.HandleInvocation(ctx, payload, func() time.Time { return now.Add(time.Second) })
	}

	gotFail, found, err := store.GetRun(ctx, "ch-fail")
	if err != nil || !found {
		t.Fatalf("GetRun(ch-fail) = (%+v, %v, %v)", gotFail, found, err)
	}
	if gotFail.State != child.StatusFailed || gotFail.ErrorCode != child.FailureCodeProviderRateLimited || gotFail.FailedTool != "web_search" {
		t.Fatalf("ch-fail diagnostics = state=%q code=%q tool=%q msg=%q", gotFail.State, gotFail.ErrorCode, gotFail.FailedTool, gotFail.ErrorMessage)
	}
	if strings.Contains(gotFail.ErrorMessage, "secret-tok-abc123456") {
		t.Fatalf("ch-fail error_message leaked secret: %q", gotFail.ErrorMessage)
	}

	gotBudget, found, err := store.GetRun(ctx, "ch-budget")
	if err != nil || !found {
		t.Fatalf("GetRun(ch-budget) = (%+v, %v, %v)", gotBudget, found, err)
	}
	if gotBudget.State != child.StatusFailed || gotBudget.ErrorCode != child.FailureCodeBudgetExceeded {
		t.Fatalf("ch-budget diagnostics = state=%q code=%q msg=%q", gotBudget.State, gotBudget.ErrorCode, gotBudget.ErrorMessage)
	}

	var outboxSummary string
	if err := db.QueryRowContext(ctx, `SELECT summary FROM child_completion_outbox WHERE child_id = 'ch-fail'`).Scan(&outboxSummary); err != nil {
		t.Fatalf("query outbox: %v", err)
	}
	if !strings.Contains(outboxSummary, child.FailureCodeProviderRateLimited) || strings.Contains(outboxSummary, "secret-tok-abc123456") {
		t.Fatalf("outbox summary = %q, want error_code without secret", outboxSummary)
	}

	ops, err := child.NewOperations(&child.OperationDeps{Store: store})
	if err != nil {
		t.Fatalf("NewOperations: %v", err)
	}
	bindings := map[string]operation.Handler{}
	for _, b := range ops.Bindings() {
		bindings[b.ID] = b.Handle
	}
	showRes, err := bindings["children.show"](ctx, &operation.Call{Input: json.RawMessage(`{"id":"ch-fail"}`)})
	if err != nil {
		t.Fatalf("children.show: %v", err)
	}
	var shown map[string]any
	if err := json.Unmarshal(showRes.Data, &shown); err != nil {
		t.Fatalf("unmarshal show: %v", err)
	}
	if shown["error_code"] != child.FailureCodeProviderRateLimited || shown["failed_tool"] != "web_search" {
		t.Fatalf("children.show = %+v, want error_code and failed_tool", shown)
	}

	costRun := &child.Run{
		ID:               "ch-cost-cap",
		IdempotencyKey:   "idem-cost-cap",
		ParentSessionID:  "main/app/p1",
		ParentTurnID:     "turn-1",
		ParentInvocation: "inv-1",
		ChildSessionID:   "child:ch-cost-cap",
		DurableKey:       child.DurableChildKey("ch-cost-cap"),
		ContextDigest:    "sha256:cost-cap",
		AgentID:          "coder",
		State:            child.StatusRunning,
		Generation:       1,
		BudgetJSON:       `{"max_tokens":100000,"max_cost":500,"max_tools":20}`,
		GrantsJSON:       `[]`,
		Deadline:         now.Add(time.Minute),
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	if err := store.InsertRun(ctx, costRun); err != nil {
		t.Fatalf("InsertRun(ch-cost-cap): %v", err)
	}
	_, settleErr := store.SettleWithOutcome(ctx, "ch-cost-cap", 1, child.StatusSucceeded, &child.StoredResult{
		Status:      "completed",
		Output:      "partial work before cost cap",
		TokensUsed:  100,
		CostMicros:  600,
		CompletedAt: now.Add(time.Second),
	}, false, now.Add(time.Second))
	if !fault.HasCode(settleErr, child.ErrorCodeBudgetExceeded) {
		t.Fatalf("SettleWithOutcome(ch-cost-cap) err = %v, want %s", settleErr, child.ErrorCodeBudgetExceeded)
	}
	gotCost, found, err := store.GetRun(ctx, "ch-cost-cap")
	if err != nil || !found {
		t.Fatalf("GetRun(ch-cost-cap) = (%+v, %v, %v)", gotCost, found, err)
	}
	if gotCost.State != child.StatusFailed || gotCost.ErrorCode != child.FailureCodeCostBudgetExceeded {
		t.Fatalf("ch-cost-cap = (state=%q, error_code=%q), want (failed, %s)", gotCost.State, gotCost.ErrorCode, child.FailureCodeCostBudgetExceeded)
	}
}
