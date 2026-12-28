package workflow

import (
	"context"
	"encoding/json"
	"log/slog"
	"runtime"
	"sync"
	"testing"
	"time"

	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/llm"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type channelApprovals struct {
	ch chan string
}

func (c *channelApprovals) Request(_ context.Context, runID, stepID string) error {
	c.ch <- runID + ":" + stepID
	return nil
}

func waitUntil(t *testing.T, timeout time.Duration, pred func() bool, desc string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for !pred() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", desc)
		}
		runtime.Gosched()
	}
}

func TestSaveProposalVersioningPreviewStaleRunAsAndApprovalShows(t *testing.T) {
	ctx := t.Context()
	db := newTestDB(t)
	store := mustNewStore(t, db)
	reg, err := buildTestRegistry()
	if err != nil {
		t.Fatal(err)
	}
	rt, err := durablesqlite.New(durablesqlite.HostOptions(db, slog.New(slog.DiscardHandler), 20*time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	rt.DeclareHandlers(HandlerName)
	interp := mustNewInterpreter(t, store, rt, &Options{
		Tools:      &fakeToolRunner{},
		AgentSteps: &fakeAgentRunner{},
	})
	deps := &ValidationDeps{
		Agents:         reg,
		KnownTools:     []string{"read_file", "write_file", "web_fetch", "web_search"},
		EffectfulTools: []string{"write_file"},
		SinkTools:      []string{"web_fetch"},
		CheckToolCall:  func(string, json.RawMessage) error { return nil },
		StepAllowed:    func(string, principal.Class, string) (bool, bool) { return true, true },
	}
	interp.setDeps(deps)

	badShows := &Spec{
		ID:      "bad_shows",
		Goal:    "Check shows validation",
		Version: 1,
		Source:  SourceGenerated,
		Steps: []StepSpec{
			{ID: "fetch", Timeout: time.Minute, Executor: ExecutorSpec{Kind: KindTool, ToolID: strPtr("read_file")}},
			{ID: "later", Timeout: time.Minute, DependsOn: []string{"gate"}, Executor: ExecutorSpec{Kind: KindTool, ToolID: strPtr("read_file")}},
			{ID: "gate", DependsOn: []string{"fetch"}, Shows: []string{"later"}, Executor: ExecutorSpec{Kind: KindApproval}},
		},
	}
	if err := Validate(badShows, deps); !fault.HasCode(err, ErrorCodeSpecInvalid) {
		t.Fatalf("non-ancestor shows err = %v, want %s", err, ErrorCodeSpecInvalid)
	}

	goodSpec := &Spec{
		ID:      "prop_spec",
		Goal:    "Fetch and review",
		Version: 1,
		Source:  SourceGenerated,
		RunAs:   "main",
		Steps: []StepSpec{
			{ID: "fetch", Timeout: time.Minute, Executor: ExecutorSpec{Kind: KindTool, ToolID: strPtr("read_file")}},
			{ID: "gate", DependsOn: []string{"fetch"}, Shows: []string{"fetch"}, Executor: ExecutorSpec{Kind: KindApproval}},
		},
	}
	if err := Validate(goodSpec, deps); err != nil {
		t.Fatalf("valid approval shows spec failed: %v", err)
	}
	if goodSpec.Steps[1].Timeout != DefaultApprovalTimeout || DefaultApprovalTimeout != 7*24*time.Hour {
		t.Fatalf("approval timeout = %v, want 7d (%v)", goodSpec.Steps[1].Timeout, DefaultApprovalTimeout)
	}

	now := time.Now().UTC()
	if err := turnstore.NewTurnStore(db).CreateSession(ctx, &turn.Session{
		ID: "sess-1", OwnerID: principal.OwnerID, AgentID: "main", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	p1 := &Proposal{
		ID:          "prop_1",
		AgentID:     "main",
		PrincipalID: principal.OwnerID,
		SessionID:   "sess-1",
		Spec:        goodSpec,
		PlanText:    "1. fetch\n2. gate",
		Digest:      "digest-prop-1",
		Status:      ProposalProposed,
		CreatedAt:   now,
	}
	if err := store.CreateProposal(ctx, p1); err != nil {
		t.Fatal(err)
	}
	if _, err := interp.SaveProposalAsRoutine(ctx, p1.ID, "Daily Digest", "wrong-digest"); !fault.HasCode(err, ErrorCodeDigestMismatch) {
		t.Fatalf("digest mismatch err = %v, want %s", err, ErrorCodeDigestMismatch)
	}

	ops, err := NewOperations(&OperationDeps{Store: store, Interpreter: interp})
	if err != nil {
		t.Fatal(err)
	}
	ctrl, err := NewController(&ControllerDeps{Interpreter: interp, Runs: store, Registry: reg})
	if err != nil {
		t.Fatal(err)
	}
	tp, err := NewToolProvider(ctrl)
	if err != nil {
		t.Fatal(err)
	}
	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Tools:    tp.Tools(),
		Catalogs: []operation.Catalog{Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return ops.Bindings() },
	})
	saveInput := json.RawMessage(`{"proposal_id":"prop_1","name":"Daily Digest","digest":"digest-prop-1"}`)
	if _, serr := rig.Registry.Invoke(ctx, "workflow.save-proposal", &operation.Call{
		Caller:        operation.Caller{PrincipalID: principal.OwnerID, Class: principal.ClassOwner, Surface: operation.SurfaceChat, Direct: true},
		Input:         saveInput,
		PreviewDigest: "stale-preview-digest",
	}); !fault.HasCode(serr, operation.ErrorCodePreviewStale) {
		t.Fatalf("stale PreviewDigest err = %v, want %s", serr, operation.ErrorCodePreviewStale)
	}

	v1, err := interp.SaveProposalAsRoutine(ctx, p1.ID, "Daily Digest", p1.Digest)
	if err != nil {
		t.Fatalf("SaveProposalAsRoutine v1: %v", err)
	}
	if v1.Version != 1 || v1.ID != "routine_daily_digest" || v1.RunAs != "main" {
		t.Fatalf("v1 = %+v, want routine_daily_digest v1 with RunAs=main", v1)
	}

	taintedProp := &Proposal{
		ID:          "prop_tainted",
		AgentID:     "main",
		PrincipalID: principal.OwnerID,
		SessionID:   "sess-1",
		Spec:        goodSpec,
		PlanText:    "1. fetch\n2. gate",
		Digest:      "digest-prop-tainted",
		Status:      ProposalProposed,
		Tainted:     true,
		CreatedAt:   now,
	}
	if err := store.CreateProposal(ctx, taintedProp); err != nil {
		t.Fatal(err)
	}
	if _, err := interp.SaveProposalAsRoutine(ctx, taintedProp.ID, "Daily Digest", taintedProp.Digest); !fault.HasCode(err, ErrorCodeRoutineInvalid) {
		t.Fatalf("tainted proposal err = %v, want %s", err, ErrorCodeRoutineInvalid)
	}

	spec2 := &Spec{
		ID:      "prop_spec_2",
		Goal:    "Fetch and review v2",
		Version: 1,
		Source:  SourceGenerated,
		RunAs:   "main",
		Steps:   goodSpec.Steps,
	}
	p2 := &Proposal{
		ID:          "prop_2",
		AgentID:     "main",
		PrincipalID: principal.OwnerID,
		SessionID:   "sess-1",
		Spec:        spec2,
		PlanText:    "1. fetch\n2. gate",
		Digest:      "digest-prop-2",
		Status:      ProposalProposed,
		CreatedAt:   now,
	}
	if err := store.CreateProposal(ctx, p2); err != nil {
		t.Fatal(err)
	}
	v2, err := interp.SaveProposalAsRoutine(ctx, p2.ID, "Daily Digest", p2.Digest)
	if err != nil {
		t.Fatalf("SaveProposalAsRoutine v2: %v", err)
	}
	if v2.Version != 2 {
		t.Fatalf("v2.Version = %d, want 2", v2.Version)
	}
	origV1, err := store.Definition(ctx, v1.ID, 1)
	if err != nil || origV1.Goal != "Fetch and review" {
		t.Fatalf("v1 must remain unmutated: %+v, %v", origV1, err)
	}

	installedSpec := &Spec{
		ID:      "yaml_file_flow",
		Goal:    "File-defined workflow without name",
		Version: 1,
		Source:  SourceDefined,
		Steps: []StepSpec{
			{ID: "read", Timeout: time.Minute, Executor: ExecutorSpec{Kind: KindTool, ToolID: strPtr("read_file")}},
		},
	}
	if err := interp.Install(ctx, []*Spec{installedSpec}, deps); err != nil {
		t.Fatal(err)
	}
	approvedList, err := store.ApprovedRoutines(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var foundInstalled bool
	for _, sp := range approvedList {
		if sp.ID == "yaml_file_flow" {
			foundInstalled = true
		}
	}
	if !foundInstalled {
		t.Fatalf("ApprovedRoutines must include file-defined installed workflows with empty Name, got %+v", approvedList)
	}

	cat := Catalog()
	for _, d := range cat.Descriptors {
		if d.ID == "workflow.approve" && d.Risk != operation.RiskTrustGrant {
			t.Fatalf("workflow.approve risk = %q, want %q", d.Risk, operation.RiskTrustGrant)
		}
	}
}

type redoTrackingAgent struct {
	mu           sync.Mutex
	calls        int
	comments     []string
	prevOutputs  []string
	actedOnFirst bool
}

func (a *redoTrackingAgent) RunStep(_ context.Context, call *AgentStepCall) (AgentStepResult, error) {
	a.mu.Lock()
	a.calls++
	n := a.calls
	a.comments = append(a.comments, call.RedoComment)
	a.prevOutputs = append(a.prevOutputs, string(call.RedoPreviousOutput))
	acted := a.actedOnFirst && n == 1
	a.mu.Unlock()
	out, err := json.Marshal(struct {
		Draft   int    `json:"draft"`
		Comment string `json:"comment"`
	}{Draft: n, Comment: call.RedoComment})
	if err != nil {
		return AgentStepResult{}, err
	}
	return AgentStepResult{Output: out, Acted: acted}, nil
}

func TestApprovalRedoLimitActedGuardAndStopPreservesOutputs(t *testing.T) {
	runWithAgent := func(t *testing.T, agent *redoTrackingAgent) (*Interpreter, *Store, *channelApprovals, *Spec) {
		t.Helper()
		subCtx, subCancel := context.WithTimeout(t.Context(), 15*time.Second)
		t.Cleanup(subCancel)
		db := newTestDB(t)
		store := mustNewStore(t, db)
		reg, err := buildTestRegistry()
		if err != nil {
			t.Fatal(err)
		}
		rt, err := durablesqlite.New(durablesqlite.HostOptions(db, slog.New(slog.DiscardHandler), 10*time.Millisecond))
		if err != nil {
			t.Fatal(err)
		}
		approvals := &channelApprovals{ch: make(chan string, 16)}
		interp := mustNewInterpreter(t, store, rt, &Options{
			Driver:     DriverSerial,
			Tools:      &fakeToolRunner{},
			AgentSteps: agent,
			Approvals:  approvals,
		})
		hostCtx, stopHost := context.WithCancel(context.WithoutCancel(subCtx))
		hostDone := make(chan error, 1)
		go func() { hostDone <- rt.Run(hostCtx) }()
		t.Cleanup(func() {
			stopHost()
			<-hostDone
		})

		deps := &ValidationDeps{
			Agents:         reg,
			KnownTools:     []string{"read_file", "write_file"},
			EffectfulTools: []string{"write_file"},
			StepAllowed:    func(string, principal.Class, string) (bool, bool) { return true, true },
		}
		spec := &Spec{
			ID:      "redo_flow",
			Goal:    "Draft and approve",
			Version: 1,
			Source:  SourceDefined,
			Steps: []StepSpec{
				{ID: "draft", Timeout: time.Minute, Executor: ExecutorSpec{Kind: KindAgent, AgentID: strPtr("main"), Prompt: "write a draft", Tools: []string{"read_file"}, Output: OutputJSON}},
				{ID: "gate", DependsOn: []string{"draft"}, Shows: []string{"draft"}, Executor: ExecutorSpec{Kind: KindApproval}},
			},
		}
		if err := interp.Install(subCtx, []*Spec{spec}, deps); err != nil {
			t.Fatal(err)
		}
		return interp, store, approvals, spec
	}

	awaitApproval := func(t *testing.T, approvals *channelApprovals, store *Store, runID string) {
		t.Helper()
		select {
		case <-approvals.ch:
		case <-time.After(5 * time.Second):
			t.Fatalf("timed out awaiting approval request for run %s", runID)
		}
		waitUntil(t, 5*time.Second, func() bool {
			run, err := store.Run(t.Context(), runID)
			return err == nil && run.Status == RunSuspended
		}, "run suspended")
	}

	t.Run("redo up to 3 times passes comment and previous output then enforces redo_limit", func(t *testing.T) {
		ctx := t.Context()
		agent := &redoTrackingAgent{}
		interp, store, approvals, spec := runWithAgent(t, agent)
		ops, err := NewOperations(&OperationDeps{Store: store, Interpreter: interp})
		if err != nil {
			t.Fatal(err)
		}
		run, err := interp.Start(ctx, spec.ID, &RunInput{Objective: "draft email"}, ownerOrigin())
		if err != nil {
			t.Fatal(err)
		}
		awaitApproval(t, approvals, store, run.ID)

		for i := 1; i <= MaxRedoCount; i++ {
			payload, _ := json.Marshal(map[string]any{"decision": "redo", "comment": "shorter please"})
			if err := interp.Signal(ctx, run.ID, "approval.gate", payload); err != nil {
				t.Fatalf("redo signal %d: %v", i, err)
			}
			awaitApproval(t, approvals, store, run.ID)
		}

		agent.mu.Lock()
		if agent.calls != MaxRedoCount+1 {
			t.Fatalf("agent calls = %d, want %d", agent.calls, MaxRedoCount+1)
		}
		if agent.comments[1] != "shorter please" || agent.prevOutputs[1] == "" {
			t.Fatalf("redo context missing comment/prevOutput: comments=%v prev=%v", agent.comments, agent.prevOutputs)
		}
		agent.mu.Unlock()

		_, err = ops.approve(ctx, &operation.Call{
			Caller: operation.Caller{PrincipalID: principal.OwnerID, Class: principal.ClassOwner, Surface: operation.SurfaceChat},
			Input:  json.RawMessage(`{"run_id":"` + run.ID + `","step":"gate","decision":"redo","comment":"fourth try"}`),
		})
		if !fault.HasCode(err, ErrorCodeRedoLimit) {
			t.Fatalf("4th redo err = %v, want %s", err, ErrorCodeRedoLimit)
		}

		contPayload, _ := json.Marshal(map[string]any{"decision": "continue", "comment": "looks great"})
		if err := interp.Signal(ctx, run.ID, "approval.gate", contPayload); err != nil {
			t.Fatal(err)
		}
		waitUntil(t, 5*time.Second, func() bool {
			cur, err := store.Run(ctx, run.ID)
			return err == nil && cur.Status == RunSucceeded
		}, "run succeeded")
		steps, err := store.Steps(ctx, run.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, sr := range steps {
			if sr.StepID == "gate" && sr.Tainted {
				t.Fatal("owner comment on approval must not taint approval step")
			}
		}
	})

	t.Run("acted step blocks redo fail-closed and stop cancels preserving outputs", func(t *testing.T) {
		ctx := t.Context()
		agent := &redoTrackingAgent{actedOnFirst: true}
		interp, store, approvals, spec := runWithAgent(t, agent)
		ops, err := NewOperations(&OperationDeps{Store: store, Interpreter: interp})
		if err != nil {
			t.Fatal(err)
		}
		run, err := interp.Start(ctx, spec.ID, &RunInput{Objective: "send notice"}, ownerOrigin())
		if err != nil {
			t.Fatal(err)
		}
		awaitApproval(t, approvals, store, run.ID)

		_, err = ops.approve(ctx, &operation.Call{
			Caller: operation.Caller{PrincipalID: principal.OwnerID, Class: principal.ClassOwner, Surface: operation.SurfaceChat},
			Input:  json.RawMessage(`{"run_id":"` + run.ID + `","step":"gate","decision":"redo","comment":"undo"}`),
		})
		if !fault.HasCode(err, ErrorCodeStepAlreadyActed) {
			t.Fatalf("redo after acted step err = %v, want %s", err, ErrorCodeStepAlreadyActed)
		}

		stopPayload, _ := json.Marshal(map[string]any{"decision": "stop", "comment": "stop here"})
		if err := interp.Signal(ctx, run.ID, "approval.gate", stopPayload); err != nil {
			t.Fatal(err)
		}
		waitUntil(t, 5*time.Second, func() bool {
			cur, err := store.Run(ctx, run.ID)
			return err == nil && cur.Status == RunCancelled
		}, "run cancelled")
		steps, err := store.Steps(ctx, run.ID)
		if err != nil {
			t.Fatal(err)
		}
		var draftHasOutput bool
		for _, sr := range steps {
			if sr.StepID == "draft" && len(sr.Output) > 0 {
				draftHasOutput = true
			}
		}
		if !draftHasOutput {
			t.Fatal("stop decision must preserve prior step outputs")
		}
	})
}

func TestCrossStartSerializationPromotedRightsAndFailClosedActed(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	db := newTestDB(t)
	store := mustNewStore(t, db)
	reg, err := buildTestRegistry()
	if err != nil {
		t.Fatal(err)
	}
	rt, err := durablesqlite.New(durablesqlite.HostOptions(db, slog.New(slog.DiscardHandler), 10*time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	approvals := &channelApprovals{ch: make(chan string, 16)}
	gateAgent := &fakeAgentRunner{}
	interp := mustNewInterpreter(t, store, rt, &Options{
		Driver:     DriverSerial,
		Tools:      &fakeToolRunner{},
		AgentSteps: gateAgent,
		Approvals:  approvals,
	})
	hostCtx, stopHost := context.WithCancel(context.WithoutCancel(ctx))
	hostDone := make(chan error, 1)
	go func() { hostDone <- rt.Run(hostCtx) }()
	t.Cleanup(func() {
		stopHost()
		<-hostDone
	})

	deps := &ValidationDeps{
		Agents:      reg,
		KnownTools:  []string{"read_file", "web_search", "web_fetch"},
		StepAllowed: func(string, principal.Class, string) (bool, bool) { return true, true },
	}
	spec := &Spec{
		ID:      "serial_routine",
		Goal:    "Wait on gate",
		Version: 1,
		Source:  SourceDefined,
		Steps: []StepSpec{
			{ID: "step1", Timeout: time.Minute, Executor: ExecutorSpec{Kind: KindAgent, AgentID: strPtr("main"), Prompt: "work", Tools: []string{"read_file"}, Output: OutputJSON}},
			{ID: "gate", DependsOn: []string{"step1"}, Executor: ExecutorSpec{Kind: KindApproval}},
		},
	}
	if err := interp.Install(ctx, []*Spec{spec}, deps); err != nil {
		t.Fatal(err)
	}

	r1, err := interp.Start(ctx, spec.ID, &RunInput{Objective: "first"}, ownerOrigin())
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-approvals.ch:
	case <-time.After(5 * time.Second):
		t.Fatal("r1 never reached approval stop")
	}
	waitUntil(t, 5*time.Second, func() bool {
		cur, err := store.Run(ctx, r1.ID)
		return err == nil && cur.Status == RunSuspended
	}, "r1 suspended")

	r2, err := interp.Start(ctx, spec.ID, &RunInput{Objective: "second queued"}, ownerOrigin())
	if err != nil {
		t.Fatalf("second start behind suspended run should queue: %v", err)
	}
	if r2.Status != RunQueued {
		t.Fatalf("r2 initial status = %q, want %q", r2.Status, RunQueued)
	}

	if _, err := interp.Start(ctx, spec.ID, &RunInput{Objective: "third overflow"}, ownerOrigin()); !fault.HasCode(err, ErrorCodeSkippedOverlap) {
		t.Fatalf("third concurrent start err = %v, want %s", err, ErrorCodeSkippedOverlap)
	}

	_ = interp.Signal(ctx, r1.ID, "approval.gate", []byte(`{"decision":"continue"}`))
	select {
	case <-approvals.ch:
	case <-time.After(5 * time.Second):
		t.Fatal("r2 never reached approval stop after r1 completed")
	}
	waitUntil(t, 5*time.Second, func() bool {
		cur1, _ := store.Run(ctx, r1.ID)
		cur2, _ := store.Run(ctx, r2.ID)
		return cur1 != nil && cur1.Status == RunSucceeded && cur2 != nil && cur2.Status == RunSuspended
	}, "r1 succeeded and r2 suspended")

	_ = interp.Signal(ctx, r2.ID, "approval.gate", []byte(`{"decision":"continue"}`))
	waitUntil(t, 5*time.Second, func() bool {
		cur2, _ := store.Run(ctx, r2.ID)
		return cur2 != nil && cur2.Status == RunSucceeded
	}, "r2 succeeded")

	promotedFull, metaFull, err := interp.PromoteJobToRoutine(ctx, &PromoteJobRequest{
		OriginJobID: "job_full_1",
		Name:        "Full access check",
		Prompt:      "Inspect workspace and report",
		AgentID:     "main",
		Access:      "ask",
		Tell:        "matters",
		Places:      []string{"app"},
		Context:     "full",
		Version:     2,
	})
	if err != nil {
		t.Fatalf("PromoteJobToRoutine full: %v", err)
	}
	if len(promotedFull.Steps[0].Executor.Tools) != 0 {
		t.Fatalf("context=full promoted job must not hardcode web-only tools, got %v", promotedFull.Steps[0].Executor.Tools)
	}
	if metaFull.Access != "ask" {
		t.Fatalf("metaFull.Access = %q, want ask", metaFull.Access)
	}
	rFull, err := interp.Start(ctx, promotedFull.ID, &RunInput{Objective: "run full"}, ownerOrigin())
	if err != nil {
		t.Fatalf("start full promoted routine: %v", err)
	}
	if rFull.Origin.ToolConstraints == nil || !rFull.Origin.ToolConstraints.AccessAsk || !rFull.Origin.ToolConstraints.DenyAutomationMutations {
		t.Fatalf("full promoted routine must enforce AccessAsk + DenyAutomationMutations, got %+v", rFull.Origin.ToolConstraints)
	}
	_ = interp.Cancel(ctx, rFull.ID)

	mergedFull := mergeAgentToolRestriction(nil, rFull.Origin.ToolConstraints, true)
	if mergedFull.Allowed != nil || !mergedFull.AccessAsk || !mergedFull.DenyAutomationMutations {
		t.Fatalf("promoted full mergeAgentToolRestriction = %+v, want nil Allowed with AccessAsk", mergedFull)
	}

	now := time.Now().UTC()
	if err := store.UpsertRoutineMeta(ctx, &RoutineMeta{
		DefinitionID: spec.ID,
		OriginJobID:  "job_origin_1",
		Access:       "look",
		Tell:         "matters",
		Places:       []string{"app"},
		Context:      "web_only",
		Tainted:      true,
		TaintSource:  "outside page",
		NeedsCheck:   true,
		Version:      1,
		CreatedAt:    now,
		UpdatedAt:    now,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := interp.Start(ctx, spec.ID, &RunInput{Objective: "blocked"}, ownerOrigin()); !fault.HasCode(err, ErrorCodeRoutineNeedsCheck) {
		t.Fatalf("needs_check start err = %v, want %s", err, ErrorCodeRoutineNeedsCheck)
	}
	if err := store.ConfirmRoutineMeta(ctx, spec.ID, "web_only"); err != nil {
		t.Fatal(err)
	}
	rWebOnly, err := interp.Start(ctx, spec.ID, &RunInput{Objective: "web only run"}, ownerOrigin())
	if err != nil {
		t.Fatalf("confirmed web_only routine start: %v", err)
	}
	if rWebOnly.Origin.ToolConstraints == nil || len(rWebOnly.Origin.ToolConstraints.Allowed) != 2 || !rWebOnly.Origin.ToolConstraints.AccessLook {
		t.Fatalf("web_only routine must enforce web_only + AccessLook ToolConstraints, got %+v", rWebOnly.Origin.ToolConstraints)
	}
	_ = interp.Cancel(ctx, rWebOnly.ID)

	if !isPreExecutionDenial(fault.New(toolbroker.ResultPolicyDenied, "denied")) {
		t.Fatal("policy_denied must be treated as pre-execution denial")
	}
	if isPreExecutionDenial(fault.New(toolbroker.ResultExecutionFailed, "timeout after write")) {
		t.Fatal("execution_failed must NOT be treated as pre-execution denial")
	}
	tally := &turnTally{}
	tally.observeToolResult(&llm.FunctionResponse{
		Name:     "write_file",
		Response: map[string]any{"error": string(toolbroker.ResultPolicyDenied) + ": blocked"},
	})
	if tally.acted {
		t.Fatal("pre-execution policy_denied must not set tally.acted")
	}
	tally.observeToolResult(&llm.FunctionResponse{
		Name:     "write_file",
		Response: map[string]any{"error": string(toolbroker.ResultExecutionFailed) + ": connection reset"},
	})
	if !tally.acted {
		t.Fatal("execution_failed on changing/unknown tool must set tally.acted fail-closed")
	}
	if !tools.IsChangingTool(&tools.Definition{Name: "write_file", Effectful: true}) {
		t.Fatal("expected Effectful tool to be changing")
	}
	if tools.IsChangingTool(&tools.Definition{Name: "read_file"}) {
		t.Fatal("expected read-only tool not to be changing")
	}

	mergedRelief := mergeAgentToolRestriction(nil, &turn.ToolRestriction{
		AccessLook:                true,
		DisableBoundedQueryRelief: true,
		DenyAutomationMutations:   true,
	}, true)
	if !mergedRelief.DisableBoundedQueryRelief || !mergedRelief.AccessLook || mergedRelief.Allowed != nil {
		t.Fatalf("mergeAgentToolRestriction dropped DisableBoundedQueryRelief: %+v", mergedRelief)
	}
}

type restrictionCaptureBroker struct {
	sinkBroker
	mu           sync.Mutex
	restrictions []*turn.ToolRestriction
}

func (b *restrictionCaptureBroker) Execute(ctx context.Context, request *toolbroker.ToolRequest) (toolbroker.ToolResult, error) {
	b.mu.Lock()
	b.restrictions = append(b.restrictions, turn.ToolRestrictionFrom(ctx))
	b.mu.Unlock()
	return b.sinkBroker.Execute(ctx, request)
}

func TestToolStepRunnerEnforcesSavedRoutineLookAndAsk(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	db := newTestDB(t)
	store := mustNewStore(t, db)
	reg, err := buildTestRegistry()
	if err != nil {
		t.Fatal(err)
	}
	broker := &restrictionCaptureBroker{
		sinkBroker: sinkBroker{
			definitions: map[string]tools.Definition{
				"read_file":  {Name: "read_file", Version: tools.Version, Risk: tools.RiskRead},
				"write_file": {Name: "write_file", Version: tools.Version, Risk: tools.RiskChange, Effectful: true},
			},
		},
	}
	toolRunner, err := NewToolStepRunner(&ToolStepRunnerDeps{
		Broker:   broker,
		Sessions: ownerRunSession{},
		Registry: reg,
		Runs:     store,
	})
	if err != nil {
		t.Fatal(err)
	}
	rt, err := durablesqlite.New(durablesqlite.HostOptions(db, slog.New(slog.DiscardHandler), 10*time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	interp := mustNewInterpreter(t, store, rt, &Options{
		Driver:     DriverSerial,
		Tools:      toolRunner,
		AgentSteps: &fakeAgentRunner{},
	})
	deps := &ValidationDeps{
		Agents:         reg,
		KnownTools:     []string{"read_file", "write_file"},
		EffectfulTools: []string{"write_file"},
		CheckToolCall:  func(string, json.RawMessage) error { return nil },
		StepAllowed:    func(string, principal.Class, string) (bool, bool) { return true, true },
	}
	interp.setDeps(deps)

	now := time.Now().UTC()
	if err := turnstore.NewTurnStore(db).CreateSession(ctx, &turn.Session{
		ID: "sess-tool-routine", OwnerID: principal.OwnerID, AgentID: "main", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	readSpec := &Spec{
		ID:      "prop_read_tool",
		Goal:    "Read a file via saved routine",
		Version: 1,
		Source:  SourceGenerated,
		Steps: []StepSpec{
			{ID: "read", Timeout: time.Minute, Executor: ExecutorSpec{Kind: KindTool, ToolID: strPtr("read_file"), ToolArgs: json.RawMessage(`{"path":"a.txt"}`)}},
		},
	}
	pRead := &Proposal{
		ID:          "prop_read_1",
		AgentID:     "main",
		PrincipalID: principal.OwnerID,
		SessionID:   "sess-tool-routine",
		Spec:        readSpec,
		PlanText:    "1. read",
		Digest:      "digest-read-1",
		Status:      ProposalProposed,
		CreatedAt:   now,
	}
	if err := store.CreateProposal(ctx, pRead); err != nil {
		t.Fatal(err)
	}
	savedRead, err := interp.SaveProposalAsRoutine(ctx, pRead.ID, "Read Saved Routine", pRead.Digest)
	if err != nil {
		t.Fatalf("SaveProposalAsRoutine read: %v", err)
	}
	readApproval, err := store.Approval(ctx, savedRead.ID, savedRead.Version)
	if err != nil {
		t.Fatal(err)
	}
	readRun, err := interp.Start(ctx, savedRead.ID, &RunInput{Objective: "read"}, ownerOrigin())
	if err != nil {
		t.Fatalf("Start read routine: %v", err)
	}
	readDigest, err := Digest(savedRead)
	if err != nil {
		t.Fatal(err)
	}
	readCallCtx := WithStepCall(ctx, &StepCall{
		RunID:             readRun.ID,
		StepID:            "read",
		Origin:            readRun.Origin,
		DefinitionID:      savedRead.ID,
		DefinitionVersion: savedRead.Version,
		DefinitionDigest:  readDigest,
		Approval:          *readApproval,
	})
	if _, err := toolRunner.Invoke(readCallCtx, "read_file", json.RawMessage(`{"path":"a.txt"}`)); err != nil {
		t.Fatalf("read_file under access=look saved routine must succeed, got %v", err)
	}

	writeSpec := &Spec{
		ID:      "prop_write_tool",
		Goal:    "Write a file via saved routine",
		Version: 1,
		Source:  SourceGenerated,
		Steps: []StepSpec{
			{ID: "gate", Executor: ExecutorSpec{Kind: KindApproval}},
			{ID: "write", DependsOn: []string{"gate"}, Timeout: time.Minute, Executor: ExecutorSpec{Kind: KindTool, ToolID: strPtr("write_file"), ToolArgs: json.RawMessage(`{"path":"a.txt","content":"hi"}`)}},
		},
	}
	pWrite := &Proposal{
		ID:          "prop_write_1",
		AgentID:     "main",
		PrincipalID: principal.OwnerID,
		SessionID:   "sess-tool-routine",
		Spec:        writeSpec,
		PlanText:    "1. write",
		Digest:      "digest-write-1",
		Status:      ProposalProposed,
		CreatedAt:   now,
	}
	if err := store.CreateProposal(ctx, pWrite); err != nil {
		t.Fatal(err)
	}
	savedWrite, err := interp.SaveProposalAsRoutine(ctx, pWrite.ID, "Write Saved Routine", pWrite.Digest)
	if err != nil {
		t.Fatalf("SaveProposalAsRoutine write: %v", err)
	}
	writeApproval, err := store.Approval(ctx, savedWrite.ID, savedWrite.Version)
	if err != nil {
		t.Fatal(err)
	}
	writeDigest, err := Digest(savedWrite)
	if err != nil {
		t.Fatal(err)
	}
	writeRunLook, err := interp.Start(ctx, savedWrite.ID, &RunInput{Objective: "write under look"}, ownerOrigin())
	if err != nil {
		t.Fatalf("Start write routine under look: %v", err)
	}
	lookCallCtx := WithStepCall(ctx, &StepCall{
		RunID:             writeRunLook.ID,
		StepID:            "write",
		Origin:            writeRunLook.Origin,
		DefinitionID:      savedWrite.ID,
		DefinitionVersion: savedWrite.Version,
		DefinitionDigest:  writeDigest,
		Approval:          *writeApproval,
	})
	if _, err := toolRunner.Invoke(lookCallCtx, "write_file", json.RawMessage(`{"path":"a.txt","content":"hi"}`)); !fault.HasCode(err, ErrorCodeCapabilityExceeded) {
		t.Fatalf("write_file under access=look err = %v, want %s", err, ErrorCodeCapabilityExceeded)
	}
	_ = interp.Cancel(ctx, writeRunLook.ID)

	if err := store.UpsertRoutineMeta(ctx, &RoutineMeta{
		DefinitionID: savedWrite.ID,
		Access:       "ask",
		Tell:         "matters",
		Places:       []string{"app"},
		Context:      "full",
		Version:      2,
		CreatedAt:    now,
		UpdatedAt:    now,
	}); err != nil {
		t.Fatal(err)
	}
	writeRunAsk, err := interp.Start(ctx, savedWrite.ID, &RunInput{Objective: "write under ask"}, ownerOrigin())
	if err != nil {
		t.Fatalf("Start write routine under ask: %v", err)
	}
	askCallCtx := WithStepCall(ctx, &StepCall{
		RunID:             writeRunAsk.ID,
		StepID:            "write",
		Origin:            writeRunAsk.Origin,
		DefinitionID:      savedWrite.ID,
		DefinitionVersion: savedWrite.Version,
		DefinitionDigest:  writeDigest,
		Approval:          *writeApproval,
	})
	resAsk, err := toolRunner.Invoke(askCallCtx, "write_file", json.RawMessage(`{"path":"a.txt","content":"hi"}`))
	if err != nil {
		t.Fatalf("write_file under access=ask must succeed, got %v", err)
	}
	if !resAsk.Acted {
		t.Fatal("write_file under access=ask must set Acted=true")
	}
	broker.mu.Lock()
	gotRestrictions := append([]*turn.ToolRestriction(nil), broker.restrictions...)
	broker.mu.Unlock()
	if len(gotRestrictions) != 2 || gotRestrictions[0] == nil || !gotRestrictions[0].AccessLook || gotRestrictions[1] == nil || !gotRestrictions[1].AccessAsk {
		t.Fatalf("broker did not receive expected ToolRestrictions in ctx: %+v", gotRestrictions)
	}
}
