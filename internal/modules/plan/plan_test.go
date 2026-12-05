package plan

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/security"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type staticToolProvider []toolbroker.ToolRegistration

func (p staticToolProvider) Tools() []toolbroker.ToolRegistration {
	return p
}

func TestPlanLifecyclePersistenceReplayAndReadOnlyGate(t *testing.T) {
	db := sqlitetest.OpenMigrated(t, turnstore.Schema())
	store := turnstore.NewTurnStore(db)

	now := time.Date(2026, 12, 5, 7, 0, 0, 0, time.UTC)
	policyVer := "policy-v1"
	capDigest := "caps-v1"
	var progressUpdates []string

	mod, err := New(&ServiceOptions{
		Config:           Default(),
		Store:            store,
		PolicyVersion:    func(context.Context) string { return policyVer },
		CapabilityDigest: func() string { return capDigest },
		Now:              func() time.Time { return now },
		OnProgress: func(sessionID, activity string, completed, total int) {
			progressUpdates = append(progressUpdates, sessionID+":"+activity)
		},
	})
	if err != nil {
		t.Fatalf("plan.New: %v", err)
	}

	broker, err := toolbroker.New(&toolbroker.Options{
		ApprovalMode: func(_ context.Context, class principal.Class, origin turn.Origin) security.ApprovalMode {
			if security.OwnerEligible(class, origin) {
				return security.ApprovalModeBypass
			}
			return security.ApprovalModeAutoSafe
		},
		PlanningReadOnly: mod.IsReadOnlyPlanning,
	})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	if err := broker.RegisterProvider(mod); err != nil {
		t.Fatalf("RegisterProvider(plan): %v", err)
	}
	writeCalls := 0
	writeDef := tools.Definition{
		Name:             "write_file",
		Version:          tools.Version,
		StateChanging:    true,
		RequiresApproval: true,
		Validator:        func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil },
	}
	if err := broker.RegisterProvider(staticToolProvider{{
		Definition: writeDef,
		Adapter: func(_ context.Context, _ *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
			writeCalls++
			return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: json.RawMessage(`{}`)}, nil
		},
		Rule: toolbroker.DefaultRule(&writeDef),
	}}); err != nil {
		t.Fatalf("RegisterProvider(write_file): %v", err)
	}

	started, err := mod.Service().Start(t.Context(), "sess-1", principal.OwnerID, "Refactor auth package")
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if started.State != StateDraft {
		t.Fatalf("started.State = %q, want draft", started.State)
	}
	if !mod.IsReadOnlyPlanning(t.Context(), "sess-1") {
		t.Fatal("draft plan must enforce read-only planning gate")
	}

	if _, err := broker.Execute(t.Context(), &toolbroker.ToolRequest{
		SessionID:      "sess-1",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginTerminal,
		Trust:          approval.TrustOwnerInput,
		ToolName:       "write_file",
		ToolVersion:    tools.Version,
		Arguments:      json.RawMessage(`{}`),
	}); !fault.HasCode(err, toolbroker.ResultPolicyDenied) || writeCalls != 0 {
		t.Fatalf("write_file during draft plan must be denied even under bypass; err=%v calls=%d", err, writeCalls)
	}

	submitRes, err := broker.Execute(t.Context(), &toolbroker.ToolRequest{
		SessionID:      "sess-1",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginTerminal,
		Trust:          approval.TrustOwnerInput,
		ToolName:       PlanSubmitToolName,
		ToolVersion:    tools.Version,
		Arguments: json.RawMessage(`{
			"steps": [
				{"id":"s1","title":"Inspect auth handlers","tool":"read_file","risk":"read"},
				{"id":"s2","title":"Update auth handler","tool":"edit_file","risk":"change","depends_on":["s1"]}
			]
		}`),
	})
	if err != nil || submitRes.Class != toolbroker.ResultOK {
		t.Fatalf("plan_submit failed: err=%v res=%+v", err, submitRes)
	}
	st, err := mod.Service().LoadState(t.Context(), "sess-1")
	if err != nil || st.Plan == nil || st.Plan.State != StateAwaitingApproval || st.Plan.Revision != 2 || st.Plan.Digest == "" {
		t.Fatalf("after submit state = %+v (err=%v)", st.Plan, err)
	}

	if _, err := mod.Service().Approve(t.Context(), "sess-1", principal.OwnerID, "wrong-digest"); !fault.HasCode(err, ErrorCodePolicyDenied) {
		t.Fatalf("Approve(wrong digest) err = %v, want policy_denied", err)
	}
	if _, err := mod.Service().Execute(t.Context(), "sess-1", principal.OwnerID); !fault.HasCode(err, ErrorCodeApprovalRequired) {
		t.Fatalf("Execute(before approve) err = %v, want approval_required", err)
	}

	approved, err := mod.Service().Approve(t.Context(), "sess-1", principal.OwnerID, st.Plan.Digest)
	if err != nil || approved.State != StateApproved {
		t.Fatalf("Approve: %+v (err=%v)", approved, err)
	}
	if mod.IsReadOnlyPlanning(t.Context(), "sess-1") {
		t.Fatal("approved plan must lift read-only gate")
	}

	if _, err := broker.Execute(t.Context(), &toolbroker.ToolRequest{
		SessionID:      "sess-1",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginTerminal,
		Trust:          approval.TrustOwnerInput,
		ToolName:       "write_file",
		ToolVersion:    tools.Version,
		Arguments:      json.RawMessage(`{}`),
	}); err != nil || writeCalls != 1 {
		t.Fatalf("write_file after approval should succeed; err=%v calls=%d", err, writeCalls)
	}

	if _, err := mod.Service().AdvanceStep(t.Context(), "sess-1", "agent", "s2", "start", ""); !fault.HasCode(err, ErrorCodePlanStepBlocked) {
		t.Fatalf("AdvanceStep(s2 before s1) err = %v, want plan_step_blocked", err)
	}

	if _, err := mod.Service().AdvanceStep(t.Context(), "sess-1", "agent", "s1", "start", ""); err != nil {
		t.Fatalf("AdvanceStep(s1 start): %v", err)
	}
	if _, err := mod.Service().AdvanceStep(t.Context(), "sess-1", "agent", "s1", "complete", ""); err != nil {
		t.Fatalf("AdvanceStep(s1 complete): %v", err)
	}

	reopened, err := New(&ServiceOptions{
		Config:           Default(),
		Store:            store,
		PolicyVersion:    func(context.Context) string { return policyVer },
		CapabilityDigest: func() string { return capDigest },
		Now:              func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("reopen plan.New: %v", err)
	}
	restored, err := reopened.Service().LoadState(t.Context(), "sess-1")
	if err != nil || restored.Plan == nil || restored.Plan.State != StateExecuting || restored.Plan.Steps[0].State != StepCompleted {
		t.Fatalf("replayed state after restart = %+v (err=%v)", restored.Plan, err)
	}

	if _, err := reopened.Service().AdvanceStep(t.Context(), "sess-1", "agent", "s2", "complete", ""); err != nil {
		t.Fatalf("AdvanceStep(s2 complete): %v", err)
	}
	done, err := reopened.Service().LoadState(t.Context(), "sess-1")
	if err != nil || done.Plan == nil || done.Plan.State != StateCompleted {
		t.Fatalf("final plan state = %+v, want completed", done.Plan)
	}
	if len(progressUpdates) == 0 {
		t.Fatal("expected progress callback updates during plan execution")
	}
}

func TestPlanInvalidationFailureAndExpiry(t *testing.T) {
	now := time.Date(2026, 12, 5, 8, 0, 0, 0, time.UTC)
	policyVer := "policy-v1"
	svc, err := NewService(&ServiceOptions{
		Config:        Default(),
		PolicyVersion: func(context.Context) string { return policyVer },
		Now:           func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	p, err := svc.Submit(t.Context(), "sess-2", "owner", "Deploy fix", []Step{
		{ID: "s1", Title: "Run tests"},
		{ID: "s2", Title: "Apply patch", DependsOn: []string{"s1"}},
	})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if _, err := svc.Approve(t.Context(), "sess-2", "owner", p.Digest); err != nil {
		t.Fatalf("Approve: %v", err)
	}

	now = now.Add(DefaultApprovalTTL + time.Second)
	if _, err := svc.Execute(t.Context(), "sess-2", "owner"); !fault.HasCode(err, ErrorCodeApprovalRequired) {
		t.Fatalf("Execute after TTL expiry err = %v, want approval_required", err)
	}

	if _, err := svc.Approve(t.Context(), "sess-2", "owner", p.Digest); err != nil {
		t.Fatalf("Re-Approve: %v", err)
	}
	policyVer = "policy-v2"
	if _, err := svc.Execute(t.Context(), "sess-2", "owner"); !fault.HasCode(err, ErrorCodePolicyDenied) {
		t.Fatalf("Execute after policy mutation err = %v, want policy_denied", err)
	}

	policyVer = "policy-v1"
	failedPlan, err := svc.AdvanceStep(t.Context(), "sess-2", "agent", "s1", "fail", "unit test failed")
	if err != nil {
		t.Fatalf("AdvanceStep(fail): %v", err)
	}
	if failedPlan.State != StatePaused {
		t.Fatalf("failedPlan.State = %q, want paused", failedPlan.State)
	}
	if _, err := svc.AdvanceStep(t.Context(), "sess-2", "agent", "s2", "start", ""); !fault.HasCode(err, ErrorCodeApprovalRequired) {
		t.Fatalf("subsequent step after failure err = %v, want approval_required", err)
	}
}

func TestLightweightTodoUpdateAndTurnContext(t *testing.T) {
	var progress string
	mod, err := New(&ServiceOptions{
		Config: Default(),
		OnProgress: func(_, activity string, completed, total int) {
			progress = activity
		},
	})
	if err != nil {
		t.Fatalf("plan.New: %v", err)
	}
	st, err := mod.Service().UpdateTodos(t.Context(), "sess-todo", "agent", "Implementing handler", []TodoItem{
		{ID: "1", Title: "Read existing code", Status: StepCompleted},
		{ID: "2", Title: "Edit handler", Status: StepInProgress},
		{ID: "3", Title: "Run tests", Status: StepPending},
	})
	if err != nil {
		t.Fatalf("UpdateTodos: %v", err)
	}
	if len(st.Todos) != 3 || progress != "Implementing handler" {
		t.Fatalf("todos = %+v progress = %q", st.Todos, progress)
	}
	if mod.IsReadOnlyPlanning(t.Context(), "sess-todo") {
		t.Fatal("lightweight todo list must never activate read-only planning gate")
	}
	blocks, err := mod.TurnContext(t.Context(), &turn.TurnRequest{SessionID: "sess-todo"})
	if err != nil || len(blocks) != 1 || !strings.Contains(blocks[0].Content, "Edit handler") || blocks[0].Caveat == "" {
		t.Fatalf("TurnContext = %+v (err=%v)", blocks, err)
	}
	cleared, err := mod.Service().ClearTodos(t.Context(), "sess-todo", "owner")
	if err != nil || len(cleared.Todos) != 0 {
		t.Fatalf("ClearTodos = %+v (err=%v)", cleared.Todos, err)
	}
}

func TestPlanValidationCyclesAndBounds(t *testing.T) {
	cfg := Default()
	if _, err := validatePlanSteps([]Step{
		{ID: "a", Title: "A", DependsOn: []string{"b"}},
		{ID: "b", Title: "B", DependsOn: []string{"a"}},
	}, cfg); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("cycle err = %v, want invalid_argument", err)
	}
	if _, err := validatePlanSteps([]Step{
		{ID: "a", Title: "A", DependsOn: []string{"missing"}},
	}, cfg); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("missing dep err = %v, want invalid_argument", err)
	}
	if _, err := validatePlanSteps([]Step{
		{ID: "a", Title: "bad\x00title"},
	}, cfg); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("control char err = %v, want invalid_argument", err)
	}
	if _, err := validatePlanSteps([]Step{
		{ID: "a", Title: strings.Repeat("x", cfg.MaxStepTitleBytes+1)},
	}, cfg); !fault.HasCode(err, ErrorCodePlanTooLarge) {
		t.Fatalf("oversized title err = %v, want plan_too_large", err)
	}
}

func FuzzValidatePlanSteps(f *testing.F) {
	f.Add("s1", "Inspect files", "s2", "Apply fix", "s1")
	f.Add("a", "bad\x00title", "b", "ok", "a")
	f.Fuzz(func(_ *testing.T, id1, t1, id2, t2, dep string) {
		_, _ = validatePlanSteps([]Step{
			{ID: id1, Title: t1},
			{ID: id2, Title: t2, DependsOn: []string{dep}},
		}, Default())
	})
}

type failingEventStore struct{}

func (failingEventStore) ListSessionEvents(context.Context, string, turn.EventFilter) ([]turn.Event, error) {
	return nil, errPlan(ErrorCodeStorageFailed, "simulated db error")
}

func (failingEventStore) AllocateSequence(context.Context, string) (uint64, error) {
	return 0, errPlan(ErrorCodeStorageFailed, "simulated db error")
}

func (failingEventStore) AppendEvent(context.Context, *turn.Event) error {
	return errPlan(ErrorCodeStorageFailed, "simulated db error")
}

func (failingEventStore) CreateSession(context.Context, *turn.Session) error {
	return errPlan(ErrorCodeStorageFailed, "simulated db error")
}

func (failingEventStore) SessionOwner(context.Context, string) (string, error) {
	return "", errPlan(ErrorCodeStorageFailed, "simulated db error")
}

func TestPlanReviewHardeningRegressions(t *testing.T) {
	disabledSvc, err := NewService(&ServiceOptions{Config: Config{Enabled: false}})
	if err != nil {
		t.Fatalf("NewService(disabled): %v", err)
	}
	if disabledSvc.Config().Enabled {
		t.Fatal("Config{Enabled: false} must stay disabled")
	}
	if _, err := disabledSvc.Approve(t.Context(), "s", "owner", ""); !fault.HasCode(err, ErrorCodeCapabilityUnavailable) {
		t.Fatalf("Approve(disabled) err = %v, want capability_unavailable", err)
	}

	failClosedSvc, err := NewService(&ServiceOptions{Config: Default(), Store: failingEventStore{}})
	if err != nil {
		t.Fatalf("NewService(failingStore): %v", err)
	}
	if !failClosedSvc.IsReadOnlyPlanning(t.Context(), "cold-session") {
		t.Fatal("IsReadOnlyPlanning must fail closed (true) on cold storage error")
	}

	now := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)
	capDigest := "caps-a"
	svc, err := NewService(&ServiceOptions{
		Config:           Default(),
		CapabilityDigest: func() string { return capDigest },
		Now:              func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	p, err := svc.Submit(t.Context(), "sess-reg", "owner", "Test hardening", []Step{
		{ID: "s1", Title: "Step one"},
		{ID: "s2", Title: "Step two", DependsOn: []string{"s1"}},
	})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if _, err := svc.Approve(t.Context(), "sess-reg", "owner", p.Digest); err != nil {
		t.Fatalf("Approve: %v", err)
	}

	if _, err := svc.AdvanceStep(t.Context(), "sess-reg", "agent", "s1", "bogus", ""); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("AdvanceStep(bogus) err = %v, want invalid_argument", err)
	}
	stAfterBogus, err := svc.LoadState(t.Context(), "sess-reg")
	if err != nil || stAfterBogus.Plan.State != StateApproved {
		t.Fatalf("invalid AdvanceStep action must not transition state; got %+v", stAfterBogus.Plan)
	}

	capDigest = "caps-b"
	if _, err := svc.Execute(t.Context(), "sess-reg", "owner"); !fault.HasCode(err, ErrorCodePolicyDenied) {
		t.Fatalf("Execute after capability change err = %v, want policy_denied", err)
	}
	capDigest = "caps-a"

	if _, err := svc.AdvanceStep(t.Context(), "sess-reg", "agent", "s1", "complete", ""); err != nil {
		t.Fatalf("AdvanceStep(s1 complete): %v", err)
	}
	if _, err := svc.AdvanceStep(t.Context(), "sess-reg", "agent", "s1", "start", ""); !fault.HasCode(err, ErrorCodePlanInvalidState) {
		t.Fatalf("re-starting completed step err = %v, want plan_invalid_state", err)
	}

	now = now.Add(DefaultApprovalTTL + time.Second)
	if !svc.IsReadOnlyPlanning(t.Context(), "sess-reg") {
		t.Fatal("expired executing plan must revert to awaiting_approval and re-engage read-only gate")
	}

	revised, err := svc.Submit(t.Context(), "sess-reg", "owner", "Revised goal", []Step{
		{ID: "s1", Title: "Retry step"},
	})
	if err != nil || !svc.IsReadOnlyPlanning(t.Context(), "sess-reg") || revised.Reason != "" {
		t.Fatalf("revised plan must re-engage read-only gate and clear reason; err=%v plan=%+v", err, revised)
	}
	if _, err := svc.Approve(t.Context(), "sess-reg", "owner", revised.Digest); err != nil {
		t.Fatalf("Approve(revised): %v", err)
	}
	paused, err := svc.AdvanceStep(t.Context(), "sess-reg", "agent", "s1", "fail", "boom")
	if err != nil || paused.State != StatePaused || !svc.IsReadOnlyPlanning(t.Context(), "sess-reg") {
		t.Fatalf("paused plan after failure must re-engage read-only gate; err=%v plan=%+v", err, paused)
	}

	if _, err := validatePlanSubmitArgs(json.RawMessage(`{"steps":[{"id":"s1","title":"x","tool":123}]}`)); err == nil {
		t.Fatal("validatePlanSubmitArgs must reject non-string tool")
	}
	if _, err := validatePlanSubmitArgs(json.RawMessage(`{"steps":[{"id":"s1","title":"x","scope":true}]}`)); err == nil {
		t.Fatal("validatePlanSubmitArgs must reject non-string scope")
	}
}
