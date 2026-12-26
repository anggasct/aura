package workflow_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/anggasct/aura/internal/modules/workflow"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/command"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type recordingOfferer struct {
	mu      sync.Mutex
	cards   []workflow.ProposalCard
	offered chan struct{}
}

func (o *recordingOfferer) OfferProposal(_ context.Context, card workflow.ProposalCard, _ func(context.Context, bool) (workflow.ProposalDecision, error)) error {
	o.mu.Lock()
	o.cards = append(o.cards, card)
	o.mu.Unlock()
	select {
	case o.offered <- struct{}{}:
	default:
	}
	return nil
}

func (o *recordingOfferer) ServesSession(string) bool { return true }

func (o *recordingOfferer) count() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return len(o.cards)
}

type trackingDurable struct {
	*durablesqlite.Runtime
	mu          sync.Mutex
	cancelCalls int
	signalCalls int
	startCalls  int
	cancelErr   error
}

type personaAccess struct {
	registry *auraagent.Registry
}

func (a personaAccess) ToolCeiling(agentID string, class principal.Class) ([]string, bool) {
	def, ok := a.registry.Lookup(agentID)
	if !ok {
		return nil, false
	}
	switch class {
	case principal.ClassPublic:
		return def.PublicTools, true
	case principal.ClassTrusted:
		return def.PrincipalTools, true
	default:
		return def.Tools, true
	}
}

func (a personaAccess) AllowsOwnerTool(agentID string, definition *tools.Definition) (allowed, known bool) {
	def, ok := a.registry.Lookup(agentID)
	if !ok || definition == nil {
		return false, false
	}
	if def.AllowsTool(principal.ClassOwner, definition) {
		return true, true
	}
	if definition.Operation != "" && def.EffectiveToolsPolicy() == auraagent.ToolsPolicyListed && slices.Contains(def.Tools, tools.OperationSearchToolName) {
		return true, true
	}
	return false, true
}

func (personaAccess) StandingGrant(context.Context, string, string, string, string) (bool, error) {
	return false, nil
}

func (t *trackingDurable) Start(ctx context.Context, req durable.StartRequest) (durable.RunRef, error) {
	t.mu.Lock()
	t.startCalls++
	t.mu.Unlock()
	return t.Runtime.Start(ctx, req)
}

func (t *trackingDurable) Signal(ctx context.Context, run durable.RunRef, name string, payload []byte) error {
	t.mu.Lock()
	t.signalCalls++
	t.mu.Unlock()
	return t.Runtime.Signal(ctx, run, name, payload)
}

func (t *trackingDurable) Cancel(ctx context.Context, run durable.RunRef) error {
	t.mu.Lock()
	t.cancelCalls++
	err := t.cancelErr
	t.mu.Unlock()
	if err != nil {
		return err
	}
	return t.Runtime.Cancel(ctx, run)
}

func (t *trackingDurable) cancels() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.cancelCalls
}

type workflowOpFixture struct {
	db             *sql.DB
	rig            *operationtest.Rig
	store          *workflow.Store
	interpreter    *workflow.Interpreter
	controller     *workflow.Controller
	ops            *workflow.Operations
	durable        *trackingDurable
	offerer        *recordingOfferer
	workspaceDir   string
	definitionsDir string
	validationDeps *workflow.ValidationDeps
	clock          *durabletest.ManualClock
}

func waitingSpec(id, goal string) *workflow.Spec {
	event := id + ".done"
	return &workflow.Spec{
		ID:      id,
		Goal:    goal,
		Version: 1,
		Source:  workflow.SourceDefined,
		RunAs:   "ops",
		Steps: []workflow.StepSpec{
			{
				ID:       "hold",
				Executor: workflow.ExecutorSpec{Kind: workflow.KindWait, Event: &event},
				Timeout:  time.Minute,
			},
		},
	}
}

func approvalSpec(id, goal string) *workflow.Spec {
	return &workflow.Spec{
		ID:      id,
		Goal:    goal,
		Version: 1,
		Source:  workflow.SourceDefined,
		RunAs:   "main",
		Steps: []workflow.StepSpec{
			{
				ID:       "gate",
				Executor: workflow.ExecutorSpec{Kind: workflow.KindApproval},
				Timeout:  time.Minute,
			},
		},
	}
}

func newWorkflowOpFixture(t *testing.T) *workflowOpFixture {
	t.Helper()
	db := operationtest.OpenDatabase(t, workflow.Schema())
	clock := durabletest.NewManualClock(operationtest.Epoch)
	baseRuntime, err := durablesqlite.New(&durablesqlite.Options{DB: db, Clock: clock, Logger: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatalf("durablesqlite.New: %v", err)
	}
	tracked := &trackingDurable{Runtime: baseRuntime}
	store, err := workflow.NewStore(db, turnstore.NewTurnStore(db))
	if err != nil {
		t.Fatalf("workflow.NewStore: %v", err)
	}
	knownTools := []string{"read_file", "write_file", "web_search", "web_fetch", "list_dir", workflow.ListToolName, workflow.StartToolName, workflow.StatusToolName, workflow.CancelToolName, tools.OperationSearchToolName}
	toolDefs := make([]tools.Definition, 0, len(knownTools))
	for _, name := range knownTools {
		toolDefs = append(toolDefs, tools.Definition{Name: name, Version: tools.Version})
	}
	personas := []auraagent.Persona{
		{ID: "main", Description: "main", Instructions: "main", Audience: auraagent.AudienceOwner, Tools: []string{"read_file", "write_file", "web_search", "web_fetch", workflow.ListToolName, workflow.StartToolName, workflow.StatusToolName, workflow.CancelToolName, tools.OperationSearchToolName}},
		{ID: "ops", Description: "ops", Instructions: "ops", Audience: auraagent.AudienceOwner, Tools: []string{"read_file", "write_file", "web_search"}},
		{ID: "lobby", Description: "lobby", Instructions: "lobby", Audience: auraagent.AudiencePublic, Tools: []string{workflow.ListToolName, workflow.StartToolName, workflow.StatusToolName, workflow.CancelToolName}, PrincipalTools: []string{workflow.ListToolName, workflow.StartToolName, workflow.StatusToolName, workflow.CancelToolName}, PublicTools: []string{workflow.ListToolName, workflow.StartToolName, workflow.StatusToolName, workflow.CancelToolName}, Workflows: []string{"book_visit"}},
	}
	agentReg, err := auraagent.Build(personas, knownTools, toolDefs, nil, "en")
	if err != nil {
		t.Fatalf("auraagent.Build: %v", err)
	}
	vdeps := &workflow.ValidationDeps{
		Agents:         agentReg,
		KnownTools:     []string{"read_file", "write_file", "web_search", "web_fetch", "list_dir"},
		EffectfulTools: []string{"write_file"},
		CheckToolCall:  func(string, json.RawMessage) error { return nil },
		StepAllowed: func(agentID string, _ principal.Class, toolID string) (bool, bool) {
			def, ok := agentReg.Lookup(agentID)
			if !ok {
				return false, false
			}
			return slices.Contains(def.Tools, toolID), true
		},
		DefaultStepTimeout: time.Minute,
	}
	interpreter, err := workflow.NewInterpreter(store, tracked, &workflow.Options{Logger: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatalf("workflow.NewInterpreter: %v", err)
	}
	specs := []*workflow.Spec{
		waitingSpec("book_visit", "Book a visit"),
		approvalSpec("refund", "Issue a refund"),
	}
	if err := interpreter.Install(t.Context(), specs, vdeps); err != nil {
		t.Fatalf("interpreter.Install: %v", err)
	}
	offerer := &recordingOfferer{offered: make(chan struct{}, 8)}
	showCall := func(toolID string, args json.RawMessage) (string, error) {
		return "call " + toolID + " " + string(args), nil
	}
	controller, err := workflow.NewController(&workflow.ControllerDeps{
		Interpreter: interpreter,
		Runs:        store,
		Registry:    agentReg,
		Offerers:    []workflow.ProposalOfferer{offerer},
		ShowCall:    showCall,
		Logger:      slog.New(slog.DiscardHandler),
		Now:         clock.Now,
	})
	if err != nil {
		t.Fatalf("workflow.NewController: %v", err)
	}
	cardsCtx, cancelCards := context.WithCancel(t.Context())
	cardsDone := make(chan struct{})
	go func() {
		defer close(cardsDone)
		controller.RunProposalCards(cardsCtx)
	}()
	t.Cleanup(func() {
		cancelCards()
		<-cardsDone
	})
	toolProvider, err := workflow.NewToolProvider(controller)
	if err != nil {
		t.Fatalf("workflow.NewToolProvider: %v", err)
	}
	workspaceDir := t.TempDir()
	defsDir := t.TempDir()
	ops, err := workflow.NewOperations(&workflow.OperationDeps{
		Store:          store,
		Interpreter:    interpreter,
		Controller:     controller,
		DefinitionsDir: defsDir,
		ValidationDeps: func() (*workflow.ValidationDeps, error) { return vdeps, nil },
		Now:            clock.Now,
	})
	if err != nil {
		t.Fatalf("workflow.NewOperations: %v", err)
	}
	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Clock:    clock,
		Tools:    toolProvider.Tools(),
		Catalogs: []operation.Catalog{workflow.Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return ops.Bindings() },
		Files:    &operation.FileDeps{Workspace: workspaceDir},
		Access:   personaAccess{registry: agentReg},
	})
	return &workflowOpFixture{
		db:             db,
		rig:            rig,
		store:          store,
		interpreter:    interpreter,
		controller:     controller,
		ops:            ops,
		durable:        tracked,
		offerer:        offerer,
		workspaceDir:   workspaceDir,
		definitionsDir: defsDir,
		validationDeps: vdeps,
		clock:          clock,
	}
}

func wfCLICall(input string) *operation.Call {
	return &operation.Call{
		Caller: operation.Caller{
			Surface:     operation.SurfaceCLI,
			PrincipalID: principal.OwnerID,
			Class:       principal.ClassOwner,
		},
		Input: json.RawMessage(input),
	}
}

func wfChatCall(input, key string) *operation.Call {
	return &operation.Call{
		Caller: operation.Caller{
			Surface:     operation.SurfaceChat,
			PrincipalID: operationtest.OwnerID,
			Class:       principal.ClassOwner,
			SessionID:   operationtest.SessionID,
			AgentID:     operationtest.AgentID,
			Direct:      true,
		},
		Input:          json.RawMessage(input),
		IdempotencyKey: key,
		RequestDigest:  operation.Digest(json.RawMessage(input)),
	}
}

const sampleProposalSpec = `{"goal":"Write the release note","steps":[
	{"id":"approve","executor":{"kind":"approval"}},
	{"id":"write","depends_on":["approve"],"executor":{"kind":"tool","tool":"write_file","args":{"path":"note.md","content":"hi"}}}
]}`

func TestWorkflowModuleToolsProjectTheirOperations(t *testing.T) {
	f := newWorkflowOpFixture(t)

	expectedProjections := map[string]string{
		"workflow.definitions": workflow.ListToolName,
		"workflow.start":       workflow.StartToolName,
		"workflow.inspect":     workflow.StatusToolName,
		"workflow.cancel":      workflow.CancelToolName,
	}
	for opID, toolName := range expectedProjections {
		desc, ok := f.rig.Registry.Descriptor(opID)
		if !ok {
			t.Fatalf("missing descriptor %s", opID)
		}
		if desc.ModuleTool != toolName {
			t.Errorf("%s ModuleTool = %q, want %q", opID, desc.ModuleTool, toolName)
		}
		def, found := f.rig.Broker.Definition(toolName, tools.Version)
		if !found {
			t.Fatalf("module tool %s not registered", toolName)
		}
		if def.Operation != "" {
			t.Errorf("module tool %s should not carry Operation=%q", toolName, def.Operation)
		}
		if !strings.Contains(string(def.Schema), `"$id":"aura://tools/`+toolName+`/v1"`) {
			t.Errorf("module tool %s schema lost $id: %s", toolName, def.Schema)
		}
		if _, dup := f.rig.Broker.Definition(operation.ToolName(opID), tools.Version); dup {
			t.Errorf("generated duplicate %s should not exist for ModuleTool %s", operation.ToolName(opID), toolName)
		}
	}

	statusDef, _ := f.rig.Broker.Definition(workflow.StatusToolName, tools.Version)
	if !statusDef.UntrustedOutput {
		t.Fatal("workflow_status must declare UntrustedOutput=true")
	}

	for _, removed := range []string{"workflow_propose", "workflow_save_routine"} {
		if _, found := f.rig.Broker.Definition(removed, tools.Version); found {
			t.Errorf("legacy module tool %s should be removed", removed)
		}
	}
	for _, generated := range []string{
		"aura_workflow_propose",
		"aura_workflow_save_routine",
		"aura_workflow_proposal_show",
		"aura_workflow_proposals",
		"aura_workflow_runs",
		"aura_workflow_validate",
	} {
		if _, found := f.rig.Broker.Definition(generated, tools.Version); !found {
			t.Errorf("generated tool %s not registered", generated)
		}
	}
	for _, ownerOnly := range []string{
		"aura_workflow_approve",
		"aura_workflow_proposal_approve",
		"aura_workflow_proposal_reject",
		"aura_workflow_signal",
	} {
		if _, found := f.rig.Broker.Definition(ownerOnly, tools.Version); found {
			t.Errorf("owner-only tool %s must not be offered to the model", ownerOnly)
		}
	}
}

func TestModuleToolProjectionMismatchIsRejected(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(defs []tools.Definition)
		want   string
	}{
		{
			name: "schema minLength differs",
			mutate: func(defs []tools.Definition) {
				for i := range defs {
					if defs[i].Name == workflow.CancelToolName {
						defs[i].Schema = []byte(`{"type":"object","properties":{"run_id":{"type":"string","minLength":5}},"required":["run_id"]}`)
					}
				}
			},
			want: "differs on minLength",
		},
		{
			name: "extra property on module tool",
			mutate: func(defs []tools.Definition) {
				for i := range defs {
					if defs[i].Name == workflow.ListToolName {
						defs[i].Schema = []byte(`{"type":"object","properties":{"filter":{"type":"string"}}}`)
					}
				}
			},
			want: "has a property filter",
		},
		{
			name: "UntrustedOutput differs",
			mutate: func(defs []tools.Definition) {
				for i := range defs {
					if defs[i].Name == workflow.StatusToolName {
						defs[i].UntrustedOutput = false
					}
				}
			},
			want: "does not agree on untrusted output",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			defs := workflow.ToolDefinitions()
			tc.mutate(defs)
			ptrs := make([]*tools.Definition, len(defs))
			for i := range defs {
				ptrs[i] = &defs[i]
			}
			rig := operationtest.NewRig(t, &operationtest.Options{
				Catalogs:     []operation.Catalog{workflow.Catalog()},
				Bindings:     func(*operationtest.Stubs) []operation.Binding { return workflow.UnavailableOperations().Bindings() },
				Tools:        operationtest.LegacyTools(ptrs...),
				AllowInvalid: true,
			})
			if rig.RegistryErr == nil || !fault.HasCode(rig.RegistryErr, operation.ErrorCodeInvalid) || !strings.Contains(rig.RegistryErr.Error(), tc.want) {
				t.Fatalf("RegistryErr = %v, want %s containing %q", rig.RegistryErr, operation.ErrorCodeInvalid, tc.want)
			}
		})
	}
}

func TestWorkflowOperationsKeepCallerSemantics(t *testing.T) {
	f := newWorkflowOpFixture(t)

	execTool := func(class principal.Class, principalID, agentID, toolName, args string, tainted bool) operationtest.Outcome {
		req := &toolbroker.ToolRequest{
			RequestID:      "req-" + toolName + "-" + principalID,
			TurnID:         "turn-1",
			SessionID:      operationtest.SessionID,
			AgentID:        agentID,
			PrincipalID:    principalID,
			PrincipalClass: class,
			Origin:         "discord:main",
			ToolName:       toolName,
			ToolVersion:    tools.Version,
			Arguments:      json.RawMessage(args),
			Trust:          approval.TrustOwnerInput,
			Tainted:        tainted,
			IdempotencyKey: "key-" + toolName + "-" + principalID + "-" + args,
		}
		return f.rig.Execute(t.Context(), req)
	}

	pubList := execTool(principal.ClassPublic, "discord:guest", "lobby", workflow.ListToolName, `{}`, false)
	if pubList.Class != toolbroker.ResultOK || !strings.Contains(pubList.Output, `"book_visit"`) || strings.Contains(pubList.Output, `"refund"`) {
		t.Fatalf("public workflow_list = %+v, want only book_visit", pubList)
	}

	deniedStart := execTool(principal.ClassPublic, "discord:guest", "lobby", workflow.StartToolName, `{"id":"refund"}`, false)
	if deniedStart.Class != toolbroker.ResultPolicyDenied {
		t.Fatalf("public start of refund = %+v, want policy_denied", deniedStart)
	}

	started := execTool(principal.ClassPublic, "discord:guest", "lobby", workflow.StartToolName, `{"id":"book_visit","objective":"Saturday"}`, false)
	if started.Class != toolbroker.ResultOK {
		t.Fatalf("public start of book_visit = %+v, want ok", started)
	}
	var state workflow.RunState
	if err := json.Unmarshal([]byte(started.Output), &state); err != nil || state.RunID == "" {
		t.Fatalf("decode start = %s, %v", started.Output, err)
	}

	otherStatus := execTool(principal.ClassTrusted, "discord:other", "lobby", workflow.StatusToolName, `{"run_id":"`+state.RunID+`"}`, false)
	if otherStatus.Class != toolbroker.ResultInvalidArgument {
		t.Fatalf("other principal status = %+v, want invalid_argument (not found)", otherStatus)
	}

	taintedCancel := execTool(principal.ClassPublic, "discord:guest", "lobby", workflow.CancelToolName, `{"run_id":"`+state.RunID+`"}`, true)
	if taintedCancel.Class != toolbroker.ResultUntrustedInputNoApprover {
		t.Fatalf("tainted cancel = %+v, want untrusted_input_no_approver", taintedCancel)
	}

	ownerRun := execTool(principal.ClassOwner, operationtest.OwnerID, "main", workflow.StartToolName, `{"id":"refund","objective":"Order 9"}`, false)
	if ownerRun.Class != toolbroker.ResultOK {
		t.Fatalf("owner start = %+v, want ok", ownerRun)
	}
	var ownerRunState workflow.RunState
	if err := json.Unmarshal([]byte(ownerRun.Output), &ownerRunState); err != nil || ownerRunState.RunID == "" {
		t.Fatalf("decode owner start = %s, %v", ownerRun.Output, err)
	}
	promptsBefore := len(f.rig.Prompts())
	taintedOwnerCancel := execTool(principal.ClassOwner, operationtest.OwnerID, "main", workflow.CancelToolName, `{"run_id":"`+ownerRunState.RunID+`"}`, true)
	if taintedOwnerCancel.Class != toolbroker.ResultOK || !strings.Contains(taintedOwnerCancel.Output, `"status":"cancelled"`) {
		t.Fatalf("approved tainted owner cancel = %+v, want ok cancelled", taintedOwnerCancel)
	}
	promptsAfter := f.rig.Prompts()
	if len(promptsAfter) != promptsBefore+1 || promptsAfter[len(promptsAfter)-1].ReasonCode != approval.ReasonUntrustedInput {
		t.Fatalf("prompts = %+v, want one untrusted_input prompt", promptsAfter[promptsBefore:])
	}
	storedOwnerRun, err := f.store.Run(t.Context(), ownerRunState.RunID)
	if err != nil || storedOwnerRun.Status != workflow.RunCancelled {
		t.Fatalf("stored owner run after approved tainted cancel = %+v, %v, want cancelled", storedOwnerRun, err)
	}

	queuedStart := execTool(principal.ClassPublic, "discord:guest", "lobby", workflow.StartToolName, `{"id":"book_visit","objective":"Sunday"}`, false)
	if queuedStart.Class != toolbroker.ResultOK {
		t.Fatalf("public queued start = %+v, want ok", queuedStart)
	}
	var queuedState workflow.RunState
	if err := json.Unmarshal([]byte(queuedStart.Output), &queuedState); err != nil || queuedState.RunID == "" {
		t.Fatalf("decode queued start = %s, %v", queuedStart.Output, err)
	}
	f.durable.cancelErr = nil
	queuedCancel := execTool(principal.ClassPublic, "discord:guest", "lobby", workflow.CancelToolName, `{"run_id":"`+queuedState.RunID+`"}`, false)
	if queuedCancel.Class != toolbroker.ResultOK || !strings.Contains(queuedCancel.Output, `"status":"cancelled"`) {
		t.Fatalf("queued cancel = %+v, want ok cancelled", queuedCancel)
	}
	storedQueued, err := f.store.Run(t.Context(), queuedState.RunID)
	if err != nil || storedQueued.Status != workflow.RunCancelled {
		t.Fatalf("stored queued run after cancel = %+v, %v, want cancelled", storedQueued, err)
	}

	f.durable.cancelErr = durable.ErrUnknownRun
	cancelled := execTool(principal.ClassPublic, "discord:guest", "lobby", workflow.CancelToolName, `{"run_id":"`+state.RunID+`"}`, false)
	f.durable.cancelErr = nil
	if cancelled.Class != toolbroker.ResultOK || !strings.Contains(cancelled.Output, `"status":"cancelled"`) {
		t.Fatalf("unknown-durable cancel = %+v, want ok cancelled", cancelled)
	}

	finishedStart := execTool(principal.ClassOwner, operationtest.OwnerID, "main", workflow.StartToolName, `{"id":"book_visit","objective":"Done"}`, false)
	if finishedStart.Class != toolbroker.ResultOK {
		t.Fatalf("owner start for succeeded check = %+v, want ok", finishedStart)
	}
	var finishedState workflow.RunState
	if err := json.Unmarshal([]byte(finishedStart.Output), &finishedState); err != nil || finishedState.RunID == "" {
		t.Fatalf("decode finished start = %s, %v", finishedStart.Output, err)
	}
	if err := f.store.SetRunStatus(t.Context(), finishedState.RunID, workflow.RunSucceeded); err != nil {
		t.Fatalf("SetRunStatus: %v", err)
	}
	finishedCancel := execTool(principal.ClassOwner, operationtest.OwnerID, "main", workflow.CancelToolName, `{"run_id":"`+finishedState.RunID+`"}`, false)
	if finishedCancel.Class != toolbroker.ResultOK || !strings.Contains(finishedCancel.Output, `"status":"succeeded"`) {
		t.Fatalf("finished cancel = %+v, want preserved succeeded status", finishedCancel)
	}

	taintedSave := f.rig.Execute(t.Context(), func() *toolbroker.ToolRequest {
		r := operationtest.RequestFor("aura_workflow_save_routine", json.RawMessage(`{"run_id":"`+state.RunID+`","name":"weekly"}`), "save-tainted")
		r.Tainted = true
		return r
	}())
	if taintedSave.Class != toolbroker.ResultExecutionFailed || !strings.Contains(taintedSave.Err.Error(), string(workflow.ErrorCodeNotPermitted)) {
		t.Fatalf("tainted save_routine = %+v, want %s", taintedSave, workflow.ErrorCodeNotPermitted)
	}
}

func TestWorkflowStartCLITakesFullRunInput(t *testing.T) {
	f := newWorkflowOpFixture(t)

	input := `{
		"id":"book_visit",
		"objective":"  Book Saturday visit  ",
		"resources":[{"kind":"doc","uri":"https://example.test/r"}],
		"artifacts":[{"digest":"sha256:abc","uri":"artifact://1"}],
		"permissions":["read_file","web_search"],
		"metadata":{"ticket":"OPS-42"}
	}`
	res, err := f.rig.Registry.Invoke(t.Context(), "workflow.start", wfCLICall(input))
	if err != nil {
		t.Fatalf("CLI workflow.start: %v", err)
	}
	var started workflow.RunState
	if err := json.Unmarshal(res.Data, &started); err != nil || started.RunID == "" || started.WorkflowID != "book_visit" {
		t.Fatalf("start result = %s, %v", res.Data, err)
	}
	run, err := f.store.Run(t.Context(), started.RunID)
	if err != nil {
		t.Fatalf("store.Run: %v", err)
	}
	if run.Origin.PrincipalID != principal.OwnerID || run.Origin.PrincipalClass != string(principal.ClassOwner) || run.Origin.AgentID != "ops" {
		t.Fatalf("origin = %+v, want owner with configured run_as ops", run.Origin)
	}
	storedInput, err := f.store.RunInputFor(t.Context(), started.RunID)
	if err != nil {
		t.Fatalf("RunInputFor: %v", err)
	}
	if storedInput.Objective != "Book Saturday visit" ||
		len(storedInput.Resources) != 1 || storedInput.Resources[0].Kind != "doc" ||
		len(storedInput.Artifacts) != 1 || storedInput.Artifacts[0].Digest != "sha256:abc" ||
		!slices.Equal(storedInput.Permissions, []string{"read_file", "web_search"}) ||
		storedInput.Metadata["ticket"] != "OPS-42" {
		t.Fatalf("stored run input = %+v, want full typed CLI input", storedInput)
	}

	if _, err := f.rig.Registry.Invoke(t.Context(), "workflow.start", wfCLICall(`{"id":"book_visit","resources":[{"unknown":1}]}`)); !fault.HasCode(err, operation.ErrorCodeInputInvalid) {
		t.Fatalf("invalid resources field = %v, want %s", err, operation.ErrorCodeInputInvalid)
	}
}

func TestWorkflowOperationsParityAndValidation(t *testing.T) {
	f := newWorkflowOpFixture(t)

	cliDefs, err := f.rig.Registry.Invoke(t.Context(), "workflow.definitions", wfCLICall(`{}`))
	if err != nil {
		t.Fatalf("CLI definitions: %v", err)
	}
	chatDefs, err := f.rig.Registry.Invoke(t.Context(), "workflow.definitions", wfChatCall(`{}`, "defs-1"))
	if err != nil {
		t.Fatalf("chat definitions: %v", err)
	}
	if string(cliDefs.Data) != string(chatDefs.Data) || !strings.Contains(string(cliDefs.Data), `"book_visit"`) || !strings.Contains(string(cliDefs.Data), `"steps":"hold"`) {
		t.Fatalf("definitions CLI=%s chat=%s", cliDefs.Data, chatDefs.Data)
	}

	validYAML := "id: sample\nversion: 1\ngoal: Validate me\nsteps:\n  - id: approve\n    executor: { kind: approval }\n"
	wsFile := filepath.Join(f.workspaceDir, "sample.yaml")
	if err := os.WriteFile(wsFile, []byte(validYAML), 0o600); err != nil {
		t.Fatalf("write workspace yaml: %v", err)
	}
	outsideFile := filepath.Join(t.TempDir(), "outside.yaml")
	if err := os.WriteFile(outsideFile, []byte(validYAML), 0o600); err != nil {
		t.Fatalf("write outside yaml: %v", err)
	}
	cliVal, err := f.rig.Registry.Invoke(t.Context(), "workflow.validate", wfCLICall(`{"file":`+mustJSON(t, wsFile)+`}`))
	if err != nil {
		t.Fatalf("CLI validate: %v", err)
	}
	if !strings.Contains(string(cliVal.Data), `"valid":true`) {
		t.Fatalf("CLI validate = %s, want valid:true", cliVal.Data)
	}
	assertAgentValidateAuthority(t, f, string(cliVal.Data), outsideFile)

	proposeReq := operationtest.RequestFor("aura_workflow_propose", json.RawMessage(`{"spec":`+sampleProposalSpec+`}`), "propose-1")
	proposeReq.ContentTaintTracked = true
	proposed := f.rig.Execute(t.Context(), proposeReq)
	if proposed.Class != toolbroker.ResultOK {
		t.Fatalf("propose = %+v, want ok", proposed)
	}
	var propSummary workflow.ProposalSummary
	if err := json.Unmarshal([]byte(proposed.Output), &propSummary); err != nil || propSummary.ProposalID == "" {
		t.Fatalf("decode propose = %s, %v", proposed.Output, err)
	}
	select {
	case <-f.offerer.offered:
	case <-time.After(2 * time.Second):
		t.Fatal("proposal card was not offered")
	}
	if f.offerer.count() != 1 {
		t.Fatalf("offerer calls = %d, want 1", f.offerer.count())
	}

	cliProps, err := f.rig.Registry.Invoke(t.Context(), "workflow.proposals", wfCLICall(`{"status":"proposed"}`))
	if err != nil {
		t.Fatalf("CLI proposals: %v", err)
	}
	agentProps := f.rig.Execute(t.Context(), operationtest.RequestFor("aura_workflow_proposals", json.RawMessage(`{"status":"proposed"}`), "props-1"))
	if agentProps.Class != toolbroker.ResultOK || agentProps.Output != string(cliProps.Data) {
		t.Fatalf("proposals CLI=%s agent=%+v", cliProps.Data, agentProps)
	}

	cliShow, err := f.rig.Registry.Invoke(t.Context(), "workflow.proposal.show", wfCLICall(`{"id":"`+propSummary.ProposalID+`"}`))
	if err != nil {
		t.Fatalf("CLI proposal.show: %v", err)
	}
	agentShow := f.rig.Execute(t.Context(), operationtest.RequestFor("aura_workflow_proposal_show", json.RawMessage(`{"id":"`+propSummary.ProposalID+`"}`), "show-1"))
	if agentShow.Class != toolbroker.ResultOK || agentShow.Output != string(cliShow.Data) {
		t.Fatalf("proposal.show CLI=%s agent=%+v", cliShow.Data, agentShow)
	}

	approveRes, err := f.rig.Registry.Invoke(t.Context(), "workflow.proposal.approve", wfCLICall(`{"id":"`+propSummary.ProposalID+`"}`))
	if err != nil {
		t.Fatalf("proposal.approve: %v", err)
	}
	var approved struct {
		Approved string `json:"approved"`
		RunID    string `json:"run_id"`
	}
	if err := json.Unmarshal(approveRes.Data, &approved); err != nil || approved.RunID == "" {
		t.Fatalf("proposal.approve = %s, %v", approveRes.Data, err)
	}

	cliRuns, err := f.rig.Registry.Invoke(t.Context(), "workflow.runs", wfCLICall(`{}`))
	if err != nil {
		t.Fatalf("CLI runs: %v", err)
	}
	agentRuns := f.rig.Execute(t.Context(), operationtest.RequestFor("aura_workflow_runs", json.RawMessage(`{}`), "runs-1"))
	if agentRuns.Class != toolbroker.ResultOK || agentRuns.Output != string(cliRuns.Data) {
		t.Fatalf("runs CLI=%s agent=%+v", cliRuns.Data, agentRuns)
	}

	if err := f.store.SetRunStatus(t.Context(), approved.RunID, workflow.RunSucceeded); err != nil {
		t.Fatalf("SetRunStatus: %v", err)
	}
	saveReq := operationtest.RequestFor("aura_workflow_save_routine", json.RawMessage(`{"run_id":"`+approved.RunID+`","name":"release note"}`), "save-1")
	saveReq.ContentTaintTracked = true
	savedAgent := f.rig.Execute(t.Context(), saveReq)
	if savedAgent.Class != toolbroker.ResultOK || !strings.Contains(savedAgent.Output, `"id":"routine_release_note"`) {
		t.Fatalf("agent save-routine = %+v", savedAgent)
	}
	if _, ok := f.interpreter.Spec("routine_release_note"); !ok {
		t.Fatal("saved routine was not registered in interpreter specs after commit")
	}
}

func TestWorkflowTransactionalOperationsWriteOnlyInsideCommit(t *testing.T) {
	t.Run("workflow.start", func(t *testing.T) {
		f := newWorkflowOpFixture(t)
		operationtest.RequireWritesOnlyInCommit(t, &operationtest.WriteProbe{
			Registry: f.rig.Registry,
			DB:       f.rig.DB,
			ID:       "workflow.start",
			Input:    json.RawMessage(`{"id":"book_visit","objective":"probe"}`),
		})
	})

	t.Run("workflow.cancel", func(t *testing.T) {
		f := newWorkflowOpFixture(t)
		started, err := f.controller.Start(t.Context(), &workflow.Caller{
			SessionID:      operationtest.SessionID,
			PrincipalID:    operationtest.OwnerID,
			PrincipalClass: principal.ClassOwner,
			AgentID:        operationtest.AgentID,
		}, "book_visit", "to cancel")
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		operationtest.RequireWritesOnlyInCommit(t, &operationtest.WriteProbe{
			Registry: f.rig.Registry,
			DB:       f.rig.DB,
			ID:       "workflow.cancel",
			Input:    json.RawMessage(`{"run_id":"` + started.RunID + `"}`),
			Outside: func() string {
				return strings.Repeat("c", f.durable.cancels())
			},
		})
		if f.durable.cancels() != 1 {
			t.Fatalf("durable Cancel calls = %d, want 1 (zero on replay)", f.durable.cancels())
		}
	})

	t.Run("workflow.cancel propagates non-ErrUnknownRun without mutating DB", func(t *testing.T) {
		f := newWorkflowOpFixture(t)
		started, err := f.controller.Start(t.Context(), &workflow.Caller{
			SessionID:      operationtest.SessionID,
			PrincipalID:    operationtest.OwnerID,
			PrincipalClass: principal.ClassOwner,
			AgentID:        operationtest.AgentID,
		}, "book_visit", "fail cancel")
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		before := operationtest.Snapshot(t, f.rig.DB)
		f.durable.cancelErr = errors.New("durable unavailable")
		_, err = f.rig.Registry.Invoke(t.Context(), "workflow.cancel", wfChatCall(`{"run_id":"`+started.RunID+`"}`, "cancel-fail-1"))
		if err == nil {
			t.Fatal("workflow.cancel succeeded despite durable error")
		}
		if operationtest.Snapshot(t, f.rig.DB) != before {
			t.Fatal("failed workflow.cancel mutated the database")
		}
	})

	t.Run("workflow.approve", func(t *testing.T) {
		f := newWorkflowOpFixture(t)
		started, err := f.controller.Start(t.Context(), &workflow.Caller{
			SessionID:      operationtest.SessionID,
			PrincipalID:    operationtest.OwnerID,
			PrincipalClass: principal.ClassOwner,
			AgentID:        operationtest.AgentID,
		}, "refund", "approve probe")
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		operationtest.RequireWritesOnlyInCommit(t, &operationtest.WriteProbe{
			Registry: f.rig.Registry,
			DB:       f.rig.DB,
			ID:       "workflow.approve",
			Input:    json.RawMessage(`{"run_id":"` + started.RunID + `","step":"gate"}`),
		})
	})

	t.Run("workflow.signal", func(t *testing.T) {
		f := newWorkflowOpFixture(t)
		started, err := f.controller.Start(t.Context(), &workflow.Caller{
			SessionID:      operationtest.SessionID,
			PrincipalID:    operationtest.OwnerID,
			PrincipalClass: principal.ClassOwner,
			AgentID:        operationtest.AgentID,
		}, "book_visit", "signal probe")
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		operationtest.RequireWritesOnlyInCommit(t, &operationtest.WriteProbe{
			Registry: f.rig.Registry,
			DB:       f.rig.DB,
			ID:       "workflow.signal",
			Input:    json.RawMessage(`{"run_id":"` + started.RunID + `","step":"hold","payload":{"ok":true}}`),
		})
	})

	t.Run("workflow.proposal.approve", func(t *testing.T) {
		f := newWorkflowOpFixture(t)
		prop, err := f.controller.Propose(t.Context(), &workflow.Caller{
			SessionID:      operationtest.SessionID,
			PrincipalID:    operationtest.OwnerID,
			PrincipalClass: principal.ClassOwner,
			AgentID:        operationtest.AgentID,
		}, json.RawMessage(sampleProposalSpec))
		if err != nil {
			t.Fatalf("Propose: %v", err)
		}
		operationtest.RequireWritesOnlyInCommit(t, &operationtest.WriteProbe{
			Registry: f.rig.Registry,
			DB:       f.rig.DB,
			ID:       "workflow.proposal.approve",
			Input:    json.RawMessage(`{"id":"` + prop.ProposalID + `"}`),
		})
	})

	t.Run("workflow.proposal.reject", func(t *testing.T) {
		f := newWorkflowOpFixture(t)
		prop, err := f.controller.Propose(t.Context(), &workflow.Caller{
			SessionID:      operationtest.SessionID,
			PrincipalID:    operationtest.OwnerID,
			PrincipalClass: principal.ClassOwner,
			AgentID:        operationtest.AgentID,
		}, json.RawMessage(sampleProposalSpec))
		if err != nil {
			t.Fatalf("Propose: %v", err)
		}
		operationtest.RequireWritesOnlyInCommit(t, &operationtest.WriteProbe{
			Registry: f.rig.Registry,
			DB:       f.rig.DB,
			ID:       "workflow.proposal.reject",
			Input:    json.RawMessage(`{"id":"` + prop.ProposalID + `"}`),
		})
	})

	t.Run("workflow.save-routine and rolled-back tx leaves memory untouched", func(t *testing.T) {
		f := newWorkflowOpFixture(t)
		prop, err := f.controller.Propose(t.Context(), &workflow.Caller{
			SessionID:      operationtest.SessionID,
			PrincipalID:    operationtest.OwnerID,
			PrincipalClass: principal.ClassOwner,
			AgentID:        operationtest.AgentID,
		}, json.RawMessage(sampleProposalSpec))
		if err != nil {
			t.Fatalf("Propose: %v", err)
		}
		runID, err := workflow.ApproveRenderedProposal(t.Context(), f.interpreter, f.store, prop.ProposalID, f.controller.ShowCall(), f.clock.Now())
		if err != nil {
			t.Fatalf("ApproveRenderedProposal: %v", err)
		}
		if err := f.store.SetRunStatus(t.Context(), runID, workflow.RunSucceeded); err != nil {
			t.Fatalf("SetRunStatus: %v", err)
		}

		rollbackErr := errors.New("force rollback")
		err = sqlite.RunInTx(t.Context(), f.rig.DB, func(txCtx context.Context) error {
			if _, saveErr := f.interpreter.SaveRoutine(txCtx, runID, "rolled back"); saveErr != nil {
				return saveErr
			}
			return rollbackErr
		})
		if !errors.Is(err, rollbackErr) {
			t.Fatalf("rolled-back SaveRoutine tx = %v, want %v", err, rollbackErr)
		}
		if _, found := f.interpreter.Spec("routine_rolled_back"); found {
			t.Fatal("rolled-back SaveRoutine mutated interpreter in-memory specs")
		}

		operationtest.RequireWritesOnlyInCommit(t, &operationtest.WriteProbe{
			Registry: f.rig.Registry,
			DB:       f.rig.DB,
			ID:       "workflow.save-routine",
			Input:    json.RawMessage(`{"run_id":"` + runID + `","name":"saved once"}`),
		})
	})

	t.Run("workflow.propose offers card only post-commit and once on replay", func(t *testing.T) {
		f := newWorkflowOpFixture(t)
		req := operationtest.RequestFor("aura_workflow_propose", json.RawMessage(`{"spec":`+sampleProposalSpec+`}`), "propose-replay-key")
		req.ContentTaintTracked = true
		first := f.rig.Execute(t.Context(), req)
		if first.Class != toolbroker.ResultOK {
			t.Fatalf("first propose = %+v, want ok", first)
		}
		select {
		case <-f.offerer.offered:
		case <-time.After(2 * time.Second):
			t.Fatal("proposal card was not offered")
		}
		before := operationtest.Snapshot(t, f.rig.DB)
		replayed := f.rig.Execute(t.Context(), req)
		if replayed.Class != toolbroker.ResultOK || replayed.Output != first.Output {
			t.Fatalf("replayed propose = %+v, want %s", replayed, first.Output)
		}
		if operationtest.Snapshot(t, f.rig.DB) != before {
			t.Fatal("replayed propose mutated database")
		}
		if f.offerer.count() != 1 {
			t.Fatalf("offerer count after replay = %d, want 1", f.offerer.count())
		}
	})
}

func TestWorkflowUntrustedOutputKernelEscapingNoDoubleEscape(t *testing.T) {
	f := newWorkflowOpFixture(t)
	started, err := f.controller.Start(t.Context(), &workflow.Caller{
		SessionID:      operationtest.SessionID,
		PrincipalID:    operationtest.OwnerID,
		PrincipalClass: principal.ClassOwner,
		AgentID:        operationtest.AgentID,
	}, "book_visit", "")
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	hostileGoal := "path\\dir\tline1\nline2\u202erev"
	if _, err := f.rig.DB.ExecContext(t.Context(), `UPDATE workflow_run SET goal = ? WHERE id = ?`, hostileGoal, started.RunID); err != nil {
		t.Fatalf("seed hostile goal: %v", err)
	}

	cmds, err := operation.Commands([]operation.Catalog{workflow.Catalog()}, func(cmd *cobra.Command, _ *operation.Descriptor, run func(context.Context, operation.Invoker) error) error {
		return run(cmd.Context(), f.rig.Registry)
	})
	if err != nil {
		t.Fatalf("operation.Commands: %v", err)
	}

	var textOut bytes.Buffer
	cmds[0].SetOut(&textOut)
	cmds[0].SetErr(&bytes.Buffer{})
	cmds[0].SetArgs([]string{"inspect", started.RunID})
	if err := cmds[0].ExecuteContext(t.Context()); err != nil {
		t.Fatalf("CLI inspect: %v", err)
	}
	wantEscaped := `goal: path\\dir\tline1\nline2\u{202e}rev`
	if !strings.Contains(textOut.String(), wantEscaped) {
		t.Fatalf("CLI inspect output = %q, want single kernel escaping %q", textOut.String(), wantEscaped)
	}
	if strings.Contains(textOut.String(), `\\\\`) {
		t.Fatalf("CLI inspect double-escaped backslashes: %q", textOut.String())
	}

	jsonRes, err := f.rig.Registry.Invoke(t.Context(), "workflow.inspect", wfCLICall(`{"run_id":"`+started.RunID+`"}`))
	if err != nil {
		t.Fatalf("Invoke inspect: %v", err)
	}
	var decoded struct {
		Goal string `json:"goal"`
	}
	if err := json.Unmarshal(jsonRes.Data, &decoded); err != nil || decoded.Goal != hostileGoal {
		t.Fatalf("JSON inspect goal = %q, want raw %q", decoded.Goal, hostileGoal)
	}
}

func TestWorkflowChatScopeOwnerAndRedelivery(t *testing.T) {
	f := newWorkflowOpFixture(t)
	chat, err := operation.NewChat(&operation.ChatDeps{Registry: f.rig.Registry})
	if err != nil {
		t.Fatalf("NewChat: %v", err)
	}

	valPlan := chat.Plan("workflow", []string{"validate", "sample.yaml"})
	if valPlan.Refusal == nil || !strings.Contains(strings.Join(valPlan.Refusal.Lines, " "), string(operation.ErrorCodeNotExposed)) {
		t.Fatalf("chat /workflow validate = %+v, want %s", valPlan, operation.ErrorCodeNotExposed)
	}

	plan := chat.Plan("workflow", []string{"start", "book_visit", "--objective", "chat start"})
	if plan.Refusal != nil {
		t.Fatalf("Plan(/workflow start) refused: %+v", plan.Refusal)
	}

	groupReply := chat.Run(t.Context(), &command.OperationRun{
		Caller: &command.Caller{
			PrincipalID: operationtest.OwnerID,
			Class:       principal.ClassOwner,
			SessionID:   operationtest.SessionID,
			AgentID:     operationtest.AgentID,
			Direct:      false,
		},
		Plan:           &plan,
		IdempotencyKey: "wf-chat-group",
	})
	if groupReply.Code != command.ErrorCodeDenied {
		t.Fatalf("group chat start = %+v, want denied", groupReply)
	}

	guestReply := chat.Run(t.Context(), &command.OperationRun{
		Caller: &command.Caller{
			PrincipalID: "trusted-user",
			Class:       principal.ClassTrusted,
			SessionID:   operationtest.SessionID,
			AgentID:     operationtest.AgentID,
			Direct:      true,
		},
		Plan:           &plan,
		IdempotencyKey: "wf-chat-guest",
	})
	if guestReply.Code != command.ErrorCodeDenied {
		t.Fatalf("non-owner chat start = %+v, want denied", guestReply)
	}

	ownerCaller := &command.Caller{
		PrincipalID: operationtest.OwnerID,
		Class:       principal.ClassOwner,
		SessionID:   operationtest.SessionID,
		AgentID:     operationtest.AgentID,
		Direct:      true,
	}
	first := chat.Run(t.Context(), &command.OperationRun{Caller: ownerCaller, Plan: &plan, IdempotencyKey: "wf-chat-start-1"})
	if first.Code != "" || !strings.Contains(strings.Join(first.Lines, "\n"), "workflow_id: book_visit") {
		t.Fatalf("first chat start = %+v", first)
	}
	redelivered := chat.Run(t.Context(), &command.OperationRun{Caller: ownerCaller, Plan: &plan, IdempotencyKey: "wf-chat-start-1"})
	if redelivered.Code != "" || strings.Join(redelivered.Lines, "\n") != strings.Join(first.Lines, "\n") {
		t.Fatalf("redelivered chat start = %+v, want %+v", redelivered, first)
	}
	runs, err := f.store.Runs(t.Context(), "")
	if err != nil || len(runs) != 1 {
		t.Fatalf("runs after redelivered chat start = %d (%v), want 1", len(runs), err)
	}
}

func TestStoreSetRunStatusPreservesTerminalStatus(t *testing.T) {
	f := newWorkflowOpFixture(t)
	started, err := f.controller.Start(t.Context(), &workflow.Caller{
		SessionID:      operationtest.SessionID,
		PrincipalID:    operationtest.OwnerID,
		PrincipalClass: principal.ClassOwner,
		AgentID:        operationtest.AgentID,
	}, "book_visit", "")
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if err := f.store.SetRunStatus(t.Context(), started.RunID, workflow.RunCancelled); err != nil {
		t.Fatalf("SetRunStatus cancelled: %v", err)
	}
	if err := f.store.SetRunStatus(t.Context(), started.RunID, workflow.RunSucceeded); err != nil {
		t.Fatalf("SetRunStatus late succeeded: %v", err)
	}
	run, err := f.store.Run(t.Context(), started.RunID)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if run.Status != workflow.RunCancelled {
		t.Fatalf("run status after late succeeded = %q, want %q", run.Status, workflow.RunCancelled)
	}
	if err := f.store.SetRunStatus(t.Context(), "missing-run", workflow.RunCancelled); !fault.HasCode(err, workflow.ErrorCodeRunNotFound) {
		t.Fatalf("SetRunStatus missing = %v, want %s", err, workflow.ErrorCodeRunNotFound)
	}
}

func TestWorkflowCancelDoesNotMutateDurableOnConflictingOrReplayedKey(t *testing.T) {
	f := newWorkflowOpFixture(t)
	owner := &workflow.Caller{
		SessionID:      operationtest.SessionID,
		PrincipalID:    operationtest.OwnerID,
		PrincipalClass: principal.ClassOwner,
		AgentID:        operationtest.AgentID,
	}
	first, err := f.controller.Start(t.Context(), owner, "book_visit", "run A")
	if err != nil {
		t.Fatalf("Start A: %v", err)
	}
	second, err := f.controller.Start(t.Context(), owner, "book_visit", "run B")
	if err != nil {
		t.Fatalf("Start B: %v", err)
	}

	firstRes, err := f.rig.Registry.Invoke(t.Context(), "workflow.cancel", wfChatCall(`{"run_id":"`+first.RunID+`"}`, "cancel-key-1"))
	if err != nil {
		t.Fatalf("first cancel: %v", err)
	}
	if got := f.durable.cancels(); got != 1 {
		t.Fatalf("durable cancel calls after first cancel = %d, want 1", got)
	}

	replayedRes, err := f.rig.Registry.Invoke(t.Context(), "workflow.cancel", wfChatCall(`{"run_id":"`+first.RunID+`"}`, "cancel-key-1"))
	if err != nil || string(replayedRes.Data) != string(firstRes.Data) {
		t.Fatalf("replayed cancel = %s, %v; want %s", replayedRes.Data, err, firstRes.Data)
	}
	if got := f.durable.cancels(); got != 1 {
		t.Fatalf("durable cancel calls after exact replay = %d, want 1", got)
	}

	_, err = f.rig.Registry.Invoke(t.Context(), "workflow.cancel", wfChatCall(`{"run_id":"`+second.RunID+`"}`, "cancel-key-1"))
	if !fault.HasCode(err, operation.ErrorCodeKeyReused) {
		t.Fatalf("conflicting cancel = %v, want %s", err, operation.ErrorCodeKeyReused)
	}
	if got := f.durable.cancels(); got != 1 {
		t.Fatalf("durable cancel calls after conflicting key = %d, want 1", got)
	}
	runB, err := f.store.Run(t.Context(), second.RunID)
	if err != nil || runB.Status != workflow.RunQueued {
		t.Fatalf("run B after conflicting cancel = %+v, %v, want queued", runB, err)
	}
}

func TestWorkflowInspectAndRunsExposeAwaitingApprovalStepMetadata(t *testing.T) {
	f := newWorkflowOpFixture(t)
	toolName := "read_file"
	multiStep := &workflow.Spec{
		ID:      "deploy_release",
		Goal:    "Prepare then await approval",
		Version: 1,
		Source:  workflow.SourceDefined,
		RunAs:   "main",
		Steps: []workflow.StepSpec{
			{
				ID:       "prepare",
				Executor: workflow.ExecutorSpec{Kind: workflow.KindTool, ToolID: &toolName, ToolArgs: json.RawMessage(`{"path":"README.md"}`)},
				Timeout:  time.Minute,
			},
			{
				ID:        "gate",
				DependsOn: []string{"prepare"},
				Executor:  workflow.ExecutorSpec{Kind: workflow.KindApproval},
				Timeout:   time.Minute,
			},
		},
	}
	if err := f.interpreter.Install(t.Context(), []*workflow.Spec{multiStep}, f.validationDeps); err != nil {
		t.Fatalf("Install multiStep: %v", err)
	}

	owner := &workflow.Caller{
		SessionID:      operationtest.SessionID,
		PrincipalID:    operationtest.OwnerID,
		PrincipalClass: principal.ClassOwner,
		AgentID:        operationtest.AgentID,
	}
	started, err := f.controller.Start(t.Context(), owner, "deploy_release", "ship release")
	if err != nil {
		t.Fatalf("Start deploy_release: %v", err)
	}
	if err := f.store.SetRunStatus(t.Context(), started.RunID, workflow.RunSuspended); err != nil {
		t.Fatalf("SetRunStatus suspended: %v", err)
	}
	if _, err := f.db.ExecContext(t.Context(), `UPDATE workflow_step_run SET status = ?, attempt = 1 WHERE run_id = ? AND step_id = ?`, workflow.StepSucceeded, started.RunID, "prepare"); err != nil {
		t.Fatalf("update prepare step: %v", err)
	}
	if _, err := f.db.ExecContext(t.Context(), `UPDATE workflow_step_run SET status = ?, attempt = 1 WHERE run_id = ? AND step_id = ?`, workflow.StepRunning, started.RunID, "gate"); err != nil {
		t.Fatalf("update gate step: %v", err)
	}

	waitStarted, err := f.controller.Start(t.Context(), owner, "book_visit", "await webhook")
	if err != nil {
		t.Fatalf("Start book_visit: %v", err)
	}
	if err := f.store.SetRunStatus(t.Context(), waitStarted.RunID, workflow.RunSuspended); err != nil {
		t.Fatalf("SetRunStatus wait suspended: %v", err)
	}
	if _, err := f.db.ExecContext(t.Context(), `UPDATE workflow_step_run SET status = ?, attempt = 1 WHERE run_id = ? AND step_id = ?`, workflow.StepRunning, waitStarted.RunID, "hold"); err != nil {
		t.Fatalf("update hold step: %v", err)
	}

	runsRes, err := f.rig.Registry.Invoke(t.Context(), "workflow.runs", wfCLICall(`{"status":"suspended"}`))
	if err != nil {
		t.Fatalf("workflow.runs: %v", err)
	}
	var runsPayload struct {
		Rows []struct {
			ID               string `json:"id"`
			Status           string `json:"status"`
			AwaitingStepID   string `json:"awaiting_step_id"`
			AwaitingStepKind string `json:"awaiting_step_kind"`
			WaitingApproval  bool   `json:"waiting_approval"`
		} `json:"rows"`
	}
	if err := json.Unmarshal(runsRes.Data, &runsPayload); err != nil {
		t.Fatalf("unmarshal workflow.runs: %v", err)
	}
	byID := make(map[string]struct {
		status, stepID, stepKind string
		waitingApproval          bool
	}, len(runsPayload.Rows))
	for _, r := range runsPayload.Rows {
		byID[r.ID] = struct {
			status, stepID, stepKind string
			waitingApproval          bool
		}{r.Status, r.AwaitingStepID, r.AwaitingStepKind, r.WaitingApproval}
	}
	if got := byID[started.RunID]; got.status != workflow.RunSuspended || got.stepID != "gate" || got.stepKind != string(workflow.KindApproval) || !got.waitingApproval {
		t.Fatalf("approval run row = %+v, want suspended/gate/approval/true", got)
	}
	if got := byID[waitStarted.RunID]; got.status != workflow.RunSuspended || got.stepID != "hold" || got.stepKind != string(workflow.KindWait) || got.waitingApproval {
		t.Fatalf("wait run row = %+v, want suspended/hold/wait/false", got)
	}

	inspectRes, err := f.rig.Registry.Invoke(t.Context(), "workflow.inspect", wfCLICall(`{"run_id":"`+started.RunID+`"}`))
	if err != nil {
		t.Fatalf("workflow.inspect: %v", err)
	}
	var inspected struct {
		Status           string `json:"status"`
		AwaitingStepID   string `json:"awaiting_step_id"`
		AwaitingStepKind string `json:"awaiting_step_kind"`
		Steps            []struct {
			ID     string `json:"id"`
			Kind   string `json:"kind"`
			Status string `json:"status"`
		} `json:"steps"`
	}
	if err := json.Unmarshal(inspectRes.Data, &inspected); err != nil {
		t.Fatalf("unmarshal workflow.inspect: %v", err)
	}
	if inspected.Status != workflow.RunSuspended || inspected.AwaitingStepID != "gate" || inspected.AwaitingStepKind != string(workflow.KindApproval) {
		t.Fatalf("inspected header = %+v, want suspended/gate/approval", inspected)
	}
	stepsByID := make(map[string]struct{ kind, status string }, len(inspected.Steps))
	for _, st := range inspected.Steps {
		stepsByID[st.ID] = struct{ kind, status string }{st.Kind, st.Status}
	}
	if len(stepsByID) != 2 || stepsByID["prepare"].kind != string(workflow.KindTool) || stepsByID["prepare"].status != workflow.StepSucceeded {
		t.Fatalf("inspected prepare step = %+v, want tool/succeeded (all=%+v)", stepsByID["prepare"], inspected.Steps)
	}
	if stepsByID["gate"].kind != string(workflow.KindApproval) || stepsByID["gate"].status != workflow.StepRunning {
		t.Fatalf("inspected gate step = %+v, want approval/running (all=%+v)", stepsByID["gate"], inspected.Steps)
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	return string(raw)
}
