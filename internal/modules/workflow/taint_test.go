package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	"github.com/anggasct/aura/internal/platform/fault"
)

type labelProbe struct {
	mu       sync.Mutex
	reported map[string]bool
	requests map[string]bool
	calls    []string
}

func (p *labelProbe) observe(stepID string, requestTainted bool) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls = append(p.calls, stepID)
	p.requests[stepID] = requestTainted
	return p.reported[stepID]
}

func (p *labelProbe) RunStep(_ context.Context, call *AgentStepCall) (AgentStepResult, error) {
	tainted := p.observe(call.StepID, call.Origin.Tainted)
	return AgentStepResult{Output: json.RawMessage(`{"ok":true}`), Tainted: tainted}, nil
}

func (p *labelProbe) Invoke(ctx context.Context, _ string, _ json.RawMessage) (ToolStepResult, error) {
	call, _ := StepCallFrom(ctx)
	tainted := p.observe(call.StepID, call.Origin.Tainted)
	return ToolStepResult{Output: json.RawMessage(`{"ok":true}`), Tainted: tainted}, nil
}

func (p *labelProbe) reset(reported map[string]bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.reported = reported
	p.requests = map[string]bool{}
	p.calls = nil
}

func (p *labelProbe) snapshot() (requests map[string]bool, calls []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return maps.Clone(p.requests), slices.Sorted(slices.Values(p.calls))
}

type journalWatch struct {
	durable.Invocation
	mu      sync.Mutex
	records map[string][]byte
	live    map[string]bool
}

func (w *journalWatch) RunAction(ctx context.Context, key string, fn func(ctx context.Context) ([]byte, error)) ([]byte, error) {
	inner := w.Invocation.RunAction
	w.mu.Lock()
	if w.live[key] {
		inner = func(ctx context.Context, _ string, fn func(ctx context.Context) ([]byte, error)) ([]byte, error) {
			return fn(ctx)
		}
	}
	w.mu.Unlock()
	raw, err := inner(ctx, key, fn)
	if err == nil {
		w.mu.Lock()
		w.records[key] = raw
		w.mu.Unlock()
	}
	return raw, err
}

func (w *journalWatch) attempt(t *testing.T, runID, stepID string) journaledAttempt {
	t.Helper()
	w.mu.Lock()
	raw, ok := w.records["run/"+runID+"/step/"+stepID+"/attempt/0"]
	w.mu.Unlock()
	if !ok {
		t.Fatalf("step %s has no journaled attempt", stepID)
	}
	var record journaledAttempt
	if err := json.Unmarshal(raw, &record); err != nil {
		t.Fatalf("decode journaled attempt of %s: %v", stepID, err)
	}
	return record
}

func labelStep(id string, executor ExecutorSpec, dependsOn ...string) StepSpec {
	return StepSpec{ID: id, DependsOn: dependsOn, Executor: executor, Timeout: 5 * time.Second}
}

func webAgent() ExecutorSpec {
	executor := agentExecutor("engineer")
	executor.Tools = []string{"web_search"}
	return executor
}

func workspaceAgent() ExecutorSpec {
	executor := agentExecutor("engineer")
	executor.Tools = []string{"read_file"}
	return executor
}

func toolExecutor(toolID string) ExecutorSpec {
	return ExecutorSpec{Kind: KindTool, ToolID: &toolID, ToolArgs: json.RawMessage(`{"path":"a"}`)}
}

func taintTestSetup(t *testing.T, probe *labelProbe) (*Interpreter, *durabletest.Fake, *Store) {
	t.Helper()
	fake := durabletest.NewFake()
	disk := newTestStore(t)
	interpreter := mustNewInterpreter(t, disk, fake, &Options{MaxConcurrentSteps: 2, AgentSteps: probe, Tools: probe, Driver: DriverSerial})
	return interpreter, fake, disk
}

func taintTestDeps() *ValidationDeps {
	deps := testValidationDeps()
	deps.KnownTools = append(deps.KnownTools, "web_fetch")
	return deps
}

func TestWorkflowStepTaint(t *testing.T) {
	leaf := toolSpec("leaf")
	cases := []struct {
		name         string
		origin       func() *RunOrigin
		approval     bool
		steps        []StepSpec
		reported     map[string]bool
		wantRequest  map[string]bool
		wantOutput   map[string]bool
		wantPrivate  map[string]bool
		replayed     []string
		wantChildren []bool
	}{
		{
			name:        "a web result taints the output of an agent step in an untainted run",
			steps:       []StepSpec{labelStep("research", webAgent())},
			reported:    map[string]bool{"research": true},
			wantRequest: map[string]bool{"research": false},
			wantOutput:  map[string]bool{"research": true},
			replayed:    []string{"research"},
		},
		{
			name:        "a tainted origin taints the request and the output of an agent step",
			origin:      func() *RunOrigin { origin := ownerOrigin(); origin.Tainted = true; return origin },
			steps:       []StepSpec{labelStep("summarize", agentExecutor("engineer"))},
			wantRequest: map[string]bool{"summarize": true},
			wantOutput:  map[string]bool{"summarize": true},
			replayed:    []string{"summarize"},
		},
		{
			name:        "a tainted approval taints the request and the output of an agent step",
			approval:    true,
			steps:       []StepSpec{labelStep("summarize", agentExecutor("engineer"))},
			wantRequest: map[string]bool{"summarize": true},
			wantOutput:  map[string]bool{"summarize": true},
			replayed:    []string{"summarize"},
		},
		{
			name: "an agent step reading a tainted dependency runs tainted",
			steps: []StepSpec{
				labelStep("research", webAgent()),
				labelStep("digest", agentExecutor("engineer"), "research"),
			},
			reported:    map[string]bool{"research": true},
			wantRequest: map[string]bool{"research": false, "digest": true},
			wantOutput:  map[string]bool{"research": true, "digest": true},
			replayed:    []string{"digest"},
		},
		{
			name: "a tool step after a tainted agent step with no condition stays untainted",
			steps: []StepSpec{
				labelStep("research", webAgent()),
				labelStep("record", toolExecutor("read_file"), "research"),
			},
			reported:    map[string]bool{"research": true},
			wantRequest: map[string]bool{"research": false, "record": false},
			wantOutput:  map[string]bool{"research": true, "record": false},
			replayed:    []string{"record"},
		},
		{
			name: "a condition on a tainted output steers a tool step and its transitive dependents",
			steps: []StepSpec{
				labelStep("research", webAgent()),
				withCondition(labelStep("gate", toolExecutor("read_file"), "research"), "steps.research.output.ok == true"),
				labelStep("later", toolExecutor("read_file"), "gate"),
				labelStep("plain", toolExecutor("read_file"), "research"),
			},
			reported:    map[string]bool{"research": true},
			wantRequest: map[string]bool{"research": false, "gate": true, "later": true, "plain": false},
			replayed:    []string{"gate", "later", "plain"},
		},
		{
			name: "a condition on the status of an unsteered step with a tainted output does not steer",
			steps: []StepSpec{
				labelStep("research", webAgent()),
				withCondition(labelStep("check", toolExecutor("read_file"), "research"), `steps.research.status == "succeeded"`),
			},
			reported:    map[string]bool{"research": true},
			wantRequest: map[string]bool{"research": false, "check": false},
			replayed:    []string{"check"},
		},
		{
			name: "a condition on the status of a steered step steers",
			steps: []StepSpec{
				labelStep("research", webAgent()),
				labelStep("mid", agentExecutor("engineer"), "research"),
				withCondition(labelStep("probe", toolExecutor("read_file"), "research"), `steps.mid.status == "succeeded"`),
			},
			reported:    map[string]bool{"research": true},
			wantRequest: map[string]bool{"research": false, "mid": true, "probe": true},
			replayed:    []string{"probe"},
		},
		{
			name: "a steered workflow step starts a tainted child run",
			steps: []StepSpec{
				labelStep("research", webAgent()),
				withCondition(labelStep("steered", ExecutorSpec{Kind: KindWorkflow, WorkflowID: ptr("leaf")}, "research"), "steps.research.output.ok == true"),
			},
			reported:     map[string]bool{"research": true},
			wantRequest:  map[string]bool{"research": false},
			replayed:     []string{"steered"},
			wantChildren: []bool{true},
		},
		{
			name: "an unsteered workflow step starts an untainted child run",
			steps: []StepSpec{
				labelStep("research", webAgent()),
				labelStep("plain", ExecutorSpec{Kind: KindWorkflow, WorkflowID: ptr("leaf")}, "research"),
			},
			reported:     map[string]bool{"research": true},
			wantRequest:  map[string]bool{"research": false},
			replayed:     []string{"plain"},
			wantChildren: []bool{false},
		},
		{
			name: "the output of a web fetch tool step is tainted and steers a condition",
			steps: []StepSpec{
				labelStep("fetch", toolExecutor("web_fetch")),
				withCondition(labelStep("use", toolExecutor("read_file"), "fetch"), "steps.fetch.output.ok == true"),
			},
			reported:    map[string]bool{"fetch": true},
			wantRequest: map[string]bool{"fetch": false, "use": true},
			wantOutput:  map[string]bool{"fetch": true, "use": false},
			replayed:    []string{"use"},
		},
		{
			name: "private labels follow tool steps, workspace agent steps and their readers",
			steps: []StepSpec{
				labelStep("research", webAgent()),
				labelStep("read", workspaceAgent()),
				labelStep("summarize", agentExecutor("engineer"), "read"),
				labelStep("record", toolExecutor("read_file")),
				labelStep("fetch", toolExecutor("web_fetch")),
			},
			wantPrivate: map[string]bool{"research": false, "read": true, "summarize": true, "record": true, "fetch": false},
			replayed:    []string{"summarize"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			probe := &labelProbe{}
			probe.reset(tc.reported)
			interpreter, fake, disk := taintTestSetup(t, probe)
			spec := &Spec{ID: "labels", Goal: "Labels", Version: 1, Source: SourceDefined, Steps: tc.steps}
			if err := interpreter.Install(ctx, []*Spec{leaf, spec}, taintTestDeps()); err != nil {
				t.Fatalf("Install: %v", err)
			}
			origin := ownerOrigin()
			if tc.origin != nil {
				origin = tc.origin()
			}
			var summary *RunSummary
			if tc.approval {
				holdWorkflowHandler(t, fake)
				summary = runStartedUnderATaintedApproval(t, interpreter, disk, spec)
			} else {
				started, err := disk.newRun(ctx, spec, &RunInput{}, origin)
				if err != nil {
					t.Fatalf("newRun: %v", err)
				}
				summary = started
			}
			inv, _ := holdInvocation(t, fake, "holder-labels")
			watch := &journalWatch{Invocation: inv, records: map[string][]byte{}, live: map[string]bool{}}

			if terminal, err := interpreter.DriveSerial(ctx, watch, summary.ID); err != nil || terminal != RunSucceeded {
				t.Fatalf("DriveSerial = %s, %v; want %s", terminal, err, RunSucceeded)
			}
			requests, _ := probe.snapshot()
			for stepID, want := range tc.wantRequest {
				if got, ok := requests[stepID]; !ok || got != want {
					t.Errorf("request taint of %s = %v (ran %v), want %v", stepID, got, ok, want)
				}
			}
			for stepID, want := range tc.wantOutput {
				if got := watch.attempt(t, summary.ID, stepID).Tainted; got != want {
					t.Errorf("journaled output taint of %s = %v, want %v", stepID, got, want)
				}
			}
			for stepID, want := range tc.wantPrivate {
				if got := watch.attempt(t, summary.ID, stepID).Private; got != want {
					t.Errorf("journaled private label of %s = %v, want %v", stepID, got, want)
				}
			}
			if tc.wantChildren != nil {
				assertChildTaint(t, disk, summary.ID, tc.wantChildren)
			}

			flipped := map[string]bool{}
			for stepID := range tc.reported {
				flipped[stepID] = !tc.reported[stepID]
			}
			for _, step := range tc.steps {
				if !slices.Contains(tc.replayed, step.ID) {
					flipped[step.ID] = !tc.reported[step.ID]
					continue
				}
				flipped[step.ID] = tc.reported[step.ID]
				watch.live["run/"+summary.ID+"/step/"+step.ID+"/attempt/0"] = true
				watch.live["run/"+summary.ID+"/step/"+step.ID+"/attempt/0/child"] = true
			}
			probe.reset(flipped)
			if terminal, err := interpreter.DriveSerial(ctx, watch, summary.ID); err != nil || terminal != RunSucceeded {
				t.Fatalf("replayed DriveSerial = %s, %v; want %s", terminal, err, RunSucceeded)
			}
			replayedRequests, calls := probe.snapshot()
			var want []string
			for _, step := range tc.steps {
				if slices.Contains(tc.replayed, step.ID) && step.Executor.Kind != KindWorkflow {
					want = append(want, step.ID)
				}
			}
			slices.Sort(want)
			if !slices.Equal(calls, want) {
				t.Fatalf("steps run again on the replayed drive = %v, want only %v", calls, want)
			}
			for _, stepID := range tc.replayed {
				if want, ok := tc.wantRequest[stepID]; ok && replayedRequests[stepID] != want {
					t.Errorf("replayed request taint of %s = %v, want %v", stepID, replayedRequests[stepID], want)
				}
			}
			for stepID, want := range tc.wantOutput {
				if got := watch.attempt(t, summary.ID, stepID).Tainted; got != want {
					t.Errorf("replayed output taint of %s = %v, want %v", stepID, got, want)
				}
			}
			if tc.wantChildren != nil {
				assertChildTaint(t, disk, summary.ID, tc.wantChildren)
			}
		})
	}
}

func holdWorkflowHandler(t *testing.T, fake *durabletest.Fake) {
	t.Helper()
	release := make(chan struct{})
	fake.RegisterHandler(HandlerName, func(ctx context.Context, _ durable.Invocation) error {
		select {
		case <-release:
		case <-ctx.Done():
		}
		return nil
	})
	t.Cleanup(func() { close(release) })
}

func runStartedUnderATaintedApproval(t *testing.T, interpreter *Interpreter, disk *Store, spec *Spec) *RunSummary {
	t.Helper()
	generated := NormalizeProposal(spec, "prop_taint")
	if err := interpreter.LoadAll(t.Context(), []*Spec{generated}, taintTestDeps()); err != nil {
		t.Fatal(err)
	}
	proposal := proposeSpec(t, disk, "prop_taint", "ops", true, generated)
	if err := disk.ApproveProposal(t.Context(), proposal.ID, proposalApproval(proposal)); err != nil {
		t.Fatal(err)
	}
	run, err := interpreter.StartApproved(t.Context(), proposal.ID, &RunInput{}, ownerOrigin())
	if err != nil {
		t.Fatal(err)
	}
	if !run.Origin.Tainted {
		t.Fatal("a run started under a tainted approval is not tainted")
	}
	return run
}

func assertChildTaint(t *testing.T, disk *Store, parentID string, want []bool) {
	t.Helper()
	rows, err := disk.db.QueryContext(t.Context(), `SELECT tainted FROM workflow_run WHERE parent_run_id = ? ORDER BY created_at, id`, parentID)
	if err != nil {
		t.Fatalf("read child runs: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var got []bool
	for rows.Next() {
		var tainted bool
		if err := rows.Scan(&tainted); err != nil {
			t.Fatalf("scan child run: %v", err)
		}
		got = append(got, tainted)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read child runs: %v", err)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("child run taints = %v, want %v", got, want)
	}
}

type codedAgentRunner struct {
	mu    sync.Mutex
	calls int
	err   error
}

func (r *codedAgentRunner) RunStep(context.Context, *AgentStepCall) (AgentStepResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	return AgentStepResult{}, r.err
}

func TestAgentStepFailureCodesFinalWithoutRetry(t *testing.T) {
	cases := []struct {
		name      string
		err       error
		wantCode  ErrorCode
		wantCalls int
	}{
		{name: "a persona that no longer admits the class", err: codedError(ErrorCodeNotPermitted, "denied"), wantCode: ErrorCodeNotPermitted, wantCalls: 1},
		{name: "an exhausted budget", err: codedError(ErrorCodeBudgetExhausted, "spent"), wantCode: ErrorCodeBudgetExhausted, wantCalls: 1},
		{name: "a wrapped final code", err: errors.Join(errors.New("context"), codedError(ErrorCodeNotPermitted, "denied")), wantCode: ErrorCodeNotPermitted, wantCalls: 1},
		{name: "a missing capability is retried", err: codedError(ErrorCodeCapabilityUnavailable, "no provider"), wantCode: ErrorCodeCapabilityUnavailable, wantCalls: 3},
		{name: "an uncoded error is retried", err: errors.New("boom"), wantCode: ErrorCodeStepFailed, wantCalls: 3},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			runner := &codedAgentRunner{err: tc.err}
			fake := durabletest.NewFake()
			disk := newTestStore(t)
			interpreter := mustNewInterpreter(t, disk, fake, &Options{MaxConcurrentSteps: 2, AgentSteps: runner, Driver: DriverSerial})
			step := labelStep("think", agentExecutor("engineer"))
			step.Retry = RetryPolicy{Attempts: 2}
			runID := startSerialRun(t, interpreter, disk, &Spec{ID: "final", Goal: "Final", Version: 1, Source: SourceDefined, Steps: []StepSpec{step}}, &RunInput{})
			inv, _ := holdInvocation(t, fake, "holder-final")
			if terminal, err := interpreter.DriveSerial(ctx, inv, runID); err != nil || terminal != RunFailed {
				t.Fatalf("DriveSerial = %s, %v; want %s", terminal, err, RunFailed)
			}
			steps, err := disk.Steps(ctx, runID)
			if err != nil || len(steps) != 1 {
				t.Fatalf("Steps = %d, %v; want one", len(steps), err)
			}
			if steps[0].ErrorCode != string(tc.wantCode) || runner.calls != tc.wantCalls {
				t.Fatalf("step code = %s after %d calls, want %s after %d", steps[0].ErrorCode, runner.calls, tc.wantCode, tc.wantCalls)
			}
		})
	}
}

func TestParseApprovalSignalStrictness(t *testing.T) {
	validCases := []struct {
		name         string
		payload      string
		wantApproved bool
		wantTainted  bool
	}{
		{name: "canonical approve", payload: `{"decision":"approve"}`, wantApproved: true, wantTainted: false},
		{name: "canonical approve with whitespace", payload: "  { \n \"decision\" : \"approve\" \t }  ", wantApproved: true, wantTainted: false},
		{name: "canonical reject", payload: `{"decision":"reject"}`, wantApproved: false, wantTainted: false},
		{name: "reject with note", payload: `{"decision":"reject","note":"no"}`, wantApproved: false, wantTainted: true},
		{name: "approve with note", payload: `{"decision":"approve","note":"looks good"}`, wantApproved: true, wantTainted: true},
		{name: "approve with target", payload: `{"decision":"approve","target":"prod"}`, wantApproved: true, wantTainted: true},
		{name: "approve with tainted true", payload: `{"decision":"approve","tainted":true}`, wantApproved: true, wantTainted: true},
		{name: "approve with self-attested tainted false", payload: `{"decision":"approve","tainted":false}`, wantApproved: true, wantTainted: true},
		{name: "approve with empty note", payload: `{"decision":"approve","note":""}`, wantApproved: true, wantTainted: true},
		{name: "approve with null flag", payload: `{"decision":"approve","flag":null}`, wantApproved: true, wantTainted: true},
	}
	for _, tc := range validCases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseApprovalSignal([]byte(tc.payload))
			if err != nil {
				t.Fatalf("parseApprovalSignal(%q) unexpected error: %v", tc.payload, err)
			}
			if got.approved != tc.wantApproved || got.tainted != tc.wantTainted {
				t.Fatalf("parseApprovalSignal(%q) = %+v, want approved=%v tainted=%v", tc.payload, got, tc.wantApproved, tc.wantTainted)
			}
		})
	}

	invalidCases := []struct {
		name    string
		payload []byte
	}{
		{name: "duplicate decision key", payload: []byte(`{"decision":"reject","decision":"approve"}`)},
		{name: "unicode escaped duplicate decision key", payload: []byte(`{"decision":"reject","\u0064ecision":"approve"}`)},
		{name: "duplicate extra key", payload: []byte(`{"decision":"approve","note":"a","note":"b"}`)},
		{name: "case folded Decision key", payload: []byte(`{"Decision":"approve"}`)},
		{name: "decision plus uppercase DECISION", payload: []byte(`{"decision":"approve","DECISION":"reject"}`)},
		{name: "empty decision string", payload: []byte(`{"decision":""}`)},
		{name: "null decision", payload: []byte(`{"decision":null}`)},
		{name: "numeric decision", payload: []byte(`{"decision":1}`)},
		{name: "boolean decision", payload: []byte(`{"decision":true}`)},
		{name: "missing decision", payload: []byte(`{"note":"ok"}`)},
		{name: "empty object", payload: []byte(`{}`)},
		{name: "json null", payload: []byte(`null`)},
		{name: "json array", payload: []byte(`["approve"]`)},
		{name: "json string", payload: []byte(`"approve"`)},
		{name: "json number", payload: []byte(`42`)},
		{name: "empty payload", payload: nil},
		{name: "utf8 BOM prefix", payload: append([]byte{0xEF, 0xBB, 0xBF}, `{"decision":"approve"}`...)},
		{name: "trailing object after approve", payload: []byte(`{"decision":"approve"}{}`)},
		{name: "trailing object after reject", payload: []byte(`{"decision":"reject"}{}`)},
		{name: "trailing garbage", payload: []byte(`{"decision":"approve"} trailing`)},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			if got, err := parseApprovalSignal(tc.payload); !fault.HasCode(err, ErrorCodeStepFailed) {
				t.Fatalf("parseApprovalSignal(%q) = (%+v, %v), want %s", string(tc.payload), got, err, ErrorCodeStepFailed)
			}
		})
	}

	t.Run("rejected approval fails without retry", func(t *testing.T) {
		ctx := t.Context()
		fake := durabletest.NewFake()
		disk := newTestStore(t)
		interpreter := mustNewInterpreter(t, disk, fake, &Options{MaxConcurrentSteps: 2, Driver: DriverSerial})
		step := labelStep("gate", ExecutorSpec{Kind: KindApproval})
		step.Retry = RetryPolicy{Attempts: 2}
		runID := startSerialRun(t, interpreter, disk, &Spec{ID: "reject-no-retry", Goal: "Reject", Version: 1, Source: SourceDefined, Steps: []StepSpec{step}}, &RunInput{})
		inv, ref := holdInvocation(t, fake, "holder-reject-no-retry")
		if err := fake.Signal(ctx, ref, "approval.gate", []byte(`{"decision":"reject","note":"no"}`)); err != nil {
			t.Fatalf("Signal: %v", err)
		}
		if terminal, err := interpreter.DriveSerial(ctx, inv, runID); err != nil || terminal != RunFailed {
			t.Fatalf("DriveSerial = %s, %v; want %s", terminal, err, RunFailed)
		}
		steps, err := disk.Steps(ctx, runID)
		if err != nil || len(steps) != 1 {
			t.Fatalf("Steps = %d, %v", len(steps), err)
		}
		if steps[0].ErrorCode != string(ErrorCodeApprovalRejected) || steps[0].Attempt != 1 {
			t.Fatalf("step = code %q attempt %d, want %s attempt 1", steps[0].ErrorCode, steps[0].Attempt, ErrorCodeApprovalRejected)
		}
	})
}

func TestWorkflowWaitAndApprovalTaint(t *testing.T) {
	runCase := func(t *testing.T, spec *Spec, signals map[string][]byte, wantStepTaint map[string]bool, wantReqTaint map[string]bool, wantChildTaint []bool) {
		t.Helper()
		ctx := t.Context()
		probe := &labelProbe{reported: map[string]bool{}, requests: map[string]bool{}}
		fake := durabletest.NewFake()
		disk := newTestStore(t)
		interpreter := mustNewInterpreter(t, disk, fake, &Options{MaxConcurrentSteps: 4, AgentSteps: probe, Tools: probe, Driver: DriverSerial})
		childSpec := &Spec{
			ID: "child-flow", Goal: "Child", Version: 1, Source: SourceDefined,
			Steps: []StepSpec{labelStep("noop", toolExecutor("read_file"))},
		}
		if err := interpreter.Install(ctx, []*Spec{childSpec}, taintTestDeps()); err != nil {
			t.Fatalf("Install child: %v", err)
		}
		runID := startSerialRun(t, interpreter, disk, spec, &RunInput{})
		inv, ref := holdInvocation(t, fake, "holder-"+spec.ID)
		for name, payload := range signals {
			if err := fake.Signal(ctx, ref, name, payload); err != nil {
				t.Fatalf("Signal(%s): %v", name, err)
			}
		}
		if terminal, err := interpreter.DriveSerial(ctx, inv, runID); err != nil || terminal != RunSucceeded {
			t.Fatalf("DriveSerial = %s, %v; want %s", terminal, err, RunSucceeded)
		}
		reqs, _ := probe.snapshot()
		for stepID, want := range wantReqTaint {
			if got, ok := reqs[stepID]; !ok || got != want {
				t.Errorf("live Origin.Tainted[%s] = %v (called=%v), want %v", stepID, got, ok, want)
			}
		}
		steps, err := disk.Steps(ctx, runID)
		if err != nil {
			t.Fatalf("Steps: %v", err)
		}
		for _, s := range steps {
			if want, check := wantStepTaint[s.StepID]; check {
				if s.Tainted != want || s.Private {
					t.Errorf("step %s persisted tainted=%v private=%v, want tainted=%v private=false", s.StepID, s.Tainted, s.Private, want)
				}
			}
		}
		if wantChildTaint != nil {
			assertChildTaint(t, disk, runID, wantChildTaint)
		}

		probe.reset(map[string]bool{})
		if terminal, err := interpreter.DriveSerial(ctx, inv, runID); err != nil || terminal != RunSucceeded {
			t.Fatalf("replay DriveSerial = %s, %v; want %s", terminal, err, RunSucceeded)
		}
		replayedSteps, err := disk.Steps(ctx, runID)
		if err != nil {
			t.Fatalf("replay Steps: %v", err)
		}
		for _, s := range replayedSteps {
			if want, check := wantStepTaint[s.StepID]; check && s.Tainted != want {
				t.Errorf("replay step %s tainted=%v, want %v", s.StepID, s.Tainted, want)
			}
		}
	}

	condPtr := func(s string) *string { return &s }
	childRef := "child-flow"
	waitEvent := "ci"
	waitSpec := func(id string) *Spec {
		condTool := labelStep("cond_tool", toolExecutor("read_file"), "hold")
		condTool.Condition = condPtr(`steps.hold.output.conclusion == "success"`)
		compoundLeft := labelStep("compound_left", toolExecutor("read_file"), "clean", "hold")
		compoundLeft.Condition = condPtr(`steps.hold.output.conclusion == "success" && steps.clean.output.ok == true`)
		compoundRight := labelStep("compound_right", toolExecutor("read_file"), "clean", "hold")
		compoundRight.Condition = condPtr(`steps.clean.output.ok == true && steps.hold.output.conclusion == "success"`)
		uncondTool := labelStep("uncond_tool", toolExecutor("read_file"), "hold")
		depAgent := labelStep("dep_agent", agentExecutor("engineer"), "hold")
		steeredChild := labelStep("steered_child", ExecutorSpec{Kind: KindWorkflow, WorkflowID: &childRef}, "hold")
		steeredChild.Condition = condPtr(`steps.hold.output.conclusion == "success"`)
		return &Spec{
			ID: id, Goal: "Wait taint", Version: 1, Source: SourceDefined,
			Steps: []StepSpec{
				labelStep("clean", toolExecutor("read_file")),
				labelStep("hold", ExecutorSpec{Kind: KindWait, Event: &waitEvent}),
				condTool,
				compoundLeft,
				compoundRight,
				uncondTool,
				depAgent,
				steeredChild,
			},
		}
	}

	t.Run("wait webhook payload taints wait, conditioned tools, compound conditions, dependent agent, and steered child", func(t *testing.T) {
		runCase(t, waitSpec("wait-webhook"),
			map[string][]byte{"wait.hold": []byte(`{"status":"completed","conclusion":"success"}`)},
			map[string]bool{"hold": true, "dep_agent": true},
			map[string]bool{
				"cond_tool":      true,
				"compound_left":  true,
				"compound_right": true,
				"uncond_tool":    false,
				"dep_agent":      true,
			},
			[]bool{true},
		)
	})

	t.Run("wait empty and manual json payload still taint", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			payload []byte
		}{
			{name: "empty object", payload: []byte(`{}`)},
			{name: "empty bytes", payload: nil},
		} {
			t.Run(tc.name, func(t *testing.T) {
				spec := &Spec{
					ID: "wait-empty-" + strings.ReplaceAll(tc.name, " ", "-"), Goal: "Wait empty", Version: 1, Source: SourceDefined,
					Steps: []StepSpec{
						labelStep("hold", ExecutorSpec{Kind: KindWait, Event: &waitEvent}),
						labelStep("uncond", toolExecutor("read_file"), "hold"),
						labelStep("agent", agentExecutor("engineer"), "hold"),
					},
				}
				runCase(t, spec,
					map[string][]byte{"wait.hold": tc.payload},
					map[string]bool{"hold": true, "agent": true},
					map[string]bool{"uncond": false, "agent": true},
					nil,
				)
			})
		}
	})

	approvalSpec := func(id string) *Spec {
		condTool := labelStep("cond_tool", toolExecutor("write_file"), "gate")
		condTool.Condition = condPtr(`steps.gate.output.decision == "approve"`)
		uncondTool := labelStep("uncond_tool", toolExecutor("write_file"), "gate")
		depAgent := labelStep("dep_agent", agentExecutor("engineer"), "gate")
		steeredChild := labelStep("steered_child", ExecutorSpec{Kind: KindWorkflow, WorkflowID: &childRef}, "gate")
		steeredChild.Condition = condPtr(`steps.gate.output.decision == "approve"`)
		return &Spec{
			ID: id, Goal: "Approval taint", Version: 1, Source: SourceDefined,
			Steps: []StepSpec{
				labelStep("gate", ExecutorSpec{Kind: KindApproval}),
				condTool,
				uncondTool,
				depAgent,
				steeredChild,
			},
		}
	}

	t.Run("canonical clean approval stays clean", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			payload string
		}{
			{name: "compact", payload: `{"decision":"approve"}`},
			{name: "whitespace", payload: ` { "decision" : "approve" } `},
		} {
			t.Run(tc.name, func(t *testing.T) {
				runCase(t, approvalSpec("approve-clean-"+tc.name),
					map[string][]byte{"approval.gate": []byte(tc.payload)},
					map[string]bool{"gate": false, "dep_agent": false},
					map[string]bool{"cond_tool": false, "uncond_tool": false, "dep_agent": false},
					[]bool{false},
				)
			})
		}
	})

	t.Run("non-canonical approval payloads fail closed to tainted", func(t *testing.T) {
		payloads := map[string]string{
			"note":          `{"decision":"approve","note":"owner pasted text"}`,
			"target":        `{"decision":"approve","target":"prod"}`,
			"tainted-true":  `{"decision":"approve","tainted":true}`,
			"tainted-false": `{"decision":"approve","tainted":false}`,
			"empty-note":    `{"decision":"approve","note":""}`,
			"null-flag":     `{"decision":"approve","flag":null}`,
		}
		for name, payload := range payloads {
			t.Run(name, func(t *testing.T) {
				runCase(t, approvalSpec("approve-tainted-"+name),
					map[string][]byte{"approval.gate": []byte(payload)},
					map[string]bool{"gate": true, "dep_agent": true},
					map[string]bool{"cond_tool": true, "uncond_tool": false, "dep_agent": true},
					[]bool{true},
				)
			})
		}
	})
}

type memoryArtifactSink struct {
	mu    sync.Mutex
	saved map[string][]byte
}

func (s *memoryArtifactSink) Put(_ context.Context, data []byte) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.saved == nil {
		s.saved = map[string][]byte{}
	}
	digest := "sha256:oversized"
	s.saved[digest] = append([]byte(nil), data...)
	return digest, nil
}

func TestOversizedWaitAndApprovalPayloadsKeepTaint(t *testing.T) {
	bigText := strings.Repeat("x", maxInlineOutputBytes+1024)
	waitEvent := "ci"

	cases := []struct {
		name      string
		kind      Kind
		signal    string
		payload   []byte
		condition string
	}{
		{
			name:      "oversized wait payload",
			kind:      KindWait,
			signal:    "wait.src",
			payload:   []byte(`{"blob":"` + bigText + `"}`),
			condition: `steps.src.output.artifact_digest != null`,
		},
		{
			name:      "oversized non-canonical approval payload",
			kind:      KindApproval,
			signal:    "approval.src",
			payload:   []byte(`{"decision":"approve","note":"` + bigText + `"}`),
			condition: `steps.src.output.artifact_digest != null`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			probe := &labelProbe{reported: map[string]bool{}, requests: map[string]bool{}}
			sink := &memoryArtifactSink{}
			fake := durabletest.NewFake()
			disk := newTestStore(t)
			interpreter := mustNewInterpreter(t, disk, fake, &Options{
				MaxConcurrentSteps: 2, AgentSteps: probe, Tools: probe, Artifacts: sink, Driver: DriverSerial,
			})
			exec := ExecutorSpec{Kind: tc.kind}
			if tc.kind == KindWait {
				exec.Event = &waitEvent
			}
			cond := tc.condition
			condStep := labelStep("cond", toolExecutor("read_file"), "src")
			condStep.Condition = &cond
			agentStep := labelStep("agent", agentExecutor("engineer"), "src")
			spec := &Spec{
				ID: "oversized-" + strings.ReplaceAll(tc.name, " ", "-"), Goal: "Oversized", Version: 1, Source: SourceDefined,
				Steps: []StepSpec{labelStep("src", exec), condStep, agentStep},
			}
			runID := startSerialRun(t, interpreter, disk, spec, &RunInput{})
			inv, ref := holdInvocation(t, fake, "holder-"+spec.ID)
			if err := fake.Signal(ctx, ref, tc.signal, tc.payload); err != nil {
				t.Fatalf("Signal: %v", err)
			}
			if terminal, err := interpreter.DriveSerial(ctx, inv, runID); err != nil || terminal != RunSucceeded {
				t.Fatalf("DriveSerial = %s, %v; want %s", terminal, err, RunSucceeded)
			}
			steps, err := disk.Steps(ctx, runID)
			if err != nil {
				t.Fatalf("Steps: %v", err)
			}
			for _, s := range steps {
				if s.StepID == "src" {
					if !s.Tainted || !strings.Contains(string(s.Output), "artifact_digest") {
						t.Errorf("src step = tainted:%v output:%s, want tainted offloaded output", s.Tainted, string(s.Output))
					}
				}
			}
			reqs, _ := probe.snapshot()
			if !reqs["cond"] || !reqs["agent"] {
				t.Errorf("requests = %v, want cond and agent both tainted", reqs)
			}
		})
	}
}

func TestSteeredStepOutputAndSkippedBranchConditionTaint(t *testing.T) {
	condPtr := func(s string) *string { return &s }
	waitEvent := "ci"
	childRef := "clean-child"

	t.Run("steered non-tainting approval, read tool, and child workflow propagate steering through output conditions", func(t *testing.T) {
		ctx := t.Context()
		probe := &labelProbe{reported: map[string]bool{}, requests: map[string]bool{}}
		fake := durabletest.NewFake()
		disk := newTestStore(t)
		interpreter := mustNewInterpreter(t, disk, fake, &Options{MaxConcurrentSteps: 4, AgentSteps: probe, Tools: probe, Driver: DriverSerial})
		childSpec := &Spec{
			ID: childRef, Goal: "Clean child", Version: 1, Source: SourceDefined,
			Steps: []StepSpec{labelStep("noop", toolExecutor("read_file"))},
		}
		if err := interpreter.Install(ctx, []*Spec{childSpec}, taintTestDeps()); err != nil {
			t.Fatalf("Install child: %v", err)
		}

		barrier := labelStep("z_barrier", toolExecutor("read_file"), "hold")

		midApprove := labelStep("a_mid_approve", ExecutorSpec{Kind: KindApproval}, "hold")
		midApprove.Condition = condPtr(`steps.hold.output.go == true`)
		afterApprove := labelStep("after_approve", toolExecutor("read_file"), "z_barrier")
		afterApprove.Condition = condPtr(`steps.a_mid_approve.output.decision == "approve"`)

		midRead := labelStep("a_mid_read", toolExecutor("read_file"), "hold")
		midRead.Condition = condPtr(`steps.hold.output.go == true`)
		afterRead := labelStep("after_read", toolExecutor("read_file"), "z_barrier")
		afterRead.Condition = condPtr(`steps.a_mid_read.output.ok == true`)

		midChild := labelStep("a_mid_child", ExecutorSpec{Kind: KindWorkflow, WorkflowID: &childRef}, "hold")
		midChild.Condition = condPtr(`steps.hold.output.go == true`)
		afterChild := labelStep("after_child", toolExecutor("read_file"), "z_barrier")
		afterChild.Condition = condPtr(`steps.a_mid_child.output.status == "succeeded"`)

		spec := &Spec{
			ID: "steered-mid-output", Goal: "Steered mid", Version: 1, Source: SourceDefined,
			Steps: []StepSpec{
				labelStep("hold", ExecutorSpec{Kind: KindWait, Event: &waitEvent}),
				midApprove, midRead, midChild,
				barrier,
				afterApprove, afterRead, afterChild,
			},
		}
		runID := startSerialRun(t, interpreter, disk, spec, &RunInput{})
		inv, ref := holdInvocation(t, fake, "holder-steered-mid")
		if err := fake.Signal(ctx, ref, "wait.hold", []byte(`{"go":true}`)); err != nil {
			t.Fatalf("Signal wait: %v", err)
		}
		if err := fake.Signal(ctx, ref, "approval.a_mid_approve", []byte(`{"decision":"approve"}`)); err != nil {
			t.Fatalf("Signal approval: %v", err)
		}
		if terminal, err := interpreter.DriveSerial(ctx, inv, runID); err != nil || terminal != RunSucceeded {
			t.Fatalf("DriveSerial = %s, %v; want %s", terminal, err, RunSucceeded)
		}
		reqs, _ := probe.snapshot()
		for _, id := range []string{"after_approve", "after_read", "after_child"} {
			if !reqs[id] {
				t.Errorf("Origin.Tainted[%s] = false, want true", id)
			}
		}
		if reqs["z_barrier"] {
			t.Errorf("Origin.Tainted[z_barrier] = true, want false")
		}
		assertChildTaint(t, disk, runID, []bool{true})
	})

	t.Run("skipped steered branch referenced by output == null or status == skipped steers else branch", func(t *testing.T) {
		ctx := t.Context()
		probe := &labelProbe{reported: map[string]bool{}, requests: map[string]bool{}}
		fake := durabletest.NewFake()
		disk := newTestStore(t)
		interpreter := mustNewInterpreter(t, disk, fake, &Options{MaxConcurrentSteps: 4, AgentSteps: probe, Tools: probe, Driver: DriverSerial})

		barrier := labelStep("barrier", toolExecutor("read_file"), "hold")
		skippedBranch := labelStep("branch", agentExecutor("engineer"), "hold")
		skippedBranch.Condition = condPtr(`steps.hold.output.go == true`)

		elseNull := labelStep("else_null", toolExecutor("read_file"), "barrier")
		elseNull.Condition = condPtr(`steps.branch.output.ok == null`)

		elseStatus := labelStep("else_status", toolExecutor("read_file"), "barrier")
		elseStatus.Condition = condPtr(`steps.branch.status == "skipped"`)

		spec := &Spec{
			ID: "skipped-branch-else", Goal: "Skipped branch", Version: 1, Source: SourceDefined,
			Steps: []StepSpec{
				labelStep("hold", ExecutorSpec{Kind: KindWait, Event: &waitEvent}),
				barrier,
				skippedBranch,
				elseNull,
				elseStatus,
			},
		}
		runID := startSerialRun(t, interpreter, disk, spec, &RunInput{})
		inv, ref := holdInvocation(t, fake, "holder-skipped-branch")
		if err := fake.Signal(ctx, ref, "wait.hold", []byte(`{"go":false}`)); err != nil {
			t.Fatalf("Signal wait: %v", err)
		}
		if terminal, err := interpreter.DriveSerial(ctx, inv, runID); err != nil || terminal != RunSucceeded {
			t.Fatalf("DriveSerial = %s, %v; want %s", terminal, err, RunSucceeded)
		}
		reqs, _ := probe.snapshot()
		if !reqs["else_null"] || !reqs["else_status"] {
			t.Errorf("requests = %v, want else_null and else_status both tainted", reqs)
		}
	})
}

func TestConcurrentDriverWaitAndApprovalTaintParity(t *testing.T) {
	waitEvent := "ci"
	cases := []struct {
		name           string
		kind           Kind
		signal         string
		payload        []byte
		condition      string
		wantSrcTainted bool
		wantCondTaint  bool
	}{
		{
			name:           "wait payload taints",
			kind:           KindWait,
			signal:         "wait.src",
			payload:        []byte(`{"go":true}`),
			condition:      `steps.src.output.go == true`,
			wantSrcTainted: true,
			wantCondTaint:  true,
		},
		{
			name:           "canonical clean approval stays clean",
			kind:           KindApproval,
			signal:         "approval.src",
			payload:        []byte(`{"decision":"approve"}`),
			condition:      `steps.src.output.decision == "approve"`,
			wantSrcTainted: false,
			wantCondTaint:  false,
		},
		{
			name:           "non-canonical approval taints",
			kind:           KindApproval,
			signal:         "approval.src",
			payload:        []byte(`{"decision":"approve","note":"hi"}`),
			condition:      `steps.src.output.decision == "approve"`,
			wantSrcTainted: true,
			wantCondTaint:  true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			probe := &labelProbe{reported: map[string]bool{}, requests: map[string]bool{}}
			fake := durabletest.NewFake()
			disk := newTestStore(t)
			interpreter := mustNewInterpreter(t, disk, fake, &Options{
				MaxConcurrentSteps: 2, AgentSteps: probe, Tools: probe, Driver: DriverConcurrent,
			})
			exec := ExecutorSpec{Kind: tc.kind}
			if tc.kind == KindWait {
				exec.Event = &waitEvent
			}
			condVal := tc.condition
			cond := labelStep("cond", toolExecutor("read_file"), "src")
			cond.Condition = &condVal
			uncond := labelStep("uncond", toolExecutor("read_file"), "src")
			spec := &Spec{
				ID: "concurrent-" + strings.ReplaceAll(tc.name, " ", "-"), Goal: "Parity", Version: 1, Source: SourceDefined,
				Steps: []StepSpec{labelStep("src", exec), cond, uncond},
			}
			if err := interpreter.Install(ctx, []*Spec{spec}, taintTestDeps()); err != nil {
				t.Fatalf("Install: %v", err)
			}
			summary, err := interpreter.Start(ctx, spec.ID, &RunInput{}, ownerOrigin())
			if err != nil {
				t.Fatalf("Start: %v", err)
			}
			deadline := time.Now().Add(5 * time.Second)
			for time.Now().Before(deadline) {
				if run, err := disk.Run(ctx, summary.ID); err == nil && run.Status == RunSuspended {
					break
				}
				time.Sleep(5 * time.Millisecond)
			}
			if err := interpreter.Signal(ctx, summary.ID, tc.signal, tc.payload); err != nil {
				t.Fatalf("Signal: %v", err)
			}
			deadline = time.Now().Add(5 * time.Second)
			for time.Now().Before(deadline) {
				if run, err := disk.Run(ctx, summary.ID); err == nil && run.Status == RunSucceeded {
					break
				}
				time.Sleep(5 * time.Millisecond)
			}
			run, err := disk.Run(ctx, summary.ID)
			if err != nil || run.Status != RunSucceeded {
				t.Fatalf("run = %+v (%v), want succeeded", run, err)
			}
			reqs, _ := probe.snapshot()
			if reqs["cond"] != tc.wantCondTaint || reqs["uncond"] {
				t.Errorf("concurrent requests = %v, want cond=%v uncond=false", reqs, tc.wantCondTaint)
			}
			steps, err := disk.Steps(ctx, summary.ID)
			if err != nil {
				t.Fatalf("Steps: %v", err)
			}
			for _, s := range steps {
				if s.StepID == "src" && (s.Tainted != tc.wantSrcTainted || s.Private) {
					t.Errorf("src step tainted=%v private=%v, want tainted=%v private=false", s.Tainted, s.Private, tc.wantSrcTainted)
				}
			}
		})
	}
}
