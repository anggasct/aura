package harness

import (
	"context"
	"database/sql"
	"encoding/json"
	"github.com/anggasct/aura/internal/platform/llm"
	"iter"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/fault"
	auramodel "github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/principal"
	auratools "github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	"github.com/anggasct/aura/internal/platform/turn/engine"
	"github.com/anggasct/aura/internal/platform/turn/ingress"
	"github.com/anggasct/aura/internal/platform/turn/store"
)

type fakeTurnModel struct {
	answer    string
	toolCall  bool
	tokens    int32
	callCount int
}

func (f *fakeTurnModel) Name() string { return "fake-model" }

func (f *fakeTurnModel) GenerateContent(ctx context.Context, req *llm.LLMRequest, stream bool) iter.Seq2[*llm.LLMResponse, error] {
	return func(yield func(*llm.LLMResponse, error) bool) {
		f.callCount++
		parts := []*llm.Part{{Text: f.answer}}
		if f.toolCall && f.callCount == 1 {
			parts = []*llm.Part{{
				FunctionCall: &llm.FunctionCall{
					ID:   "call-1",
					Name: "sample_tool",
					Args: map[string]any{"query": "x"},
				},
			}}
		}
		if !yield(&llm.LLMResponse{
			Content:      &llm.Content{Role: llm.RoleModel, Parts: parts},
			TurnComplete: true,
			UsageMetadata: &llm.UsageMetadata{
				PromptTokenCount:     f.tokens,
				CandidatesTokenCount: f.tokens,
				TotalTokenCount:      f.tokens * 2,
			},
		}, nil) {
			return
		}
	}
}

func newFakeTool(t *testing.T) Tool {
	t.Helper()
	ft, _ := newRecordingTool(t)
	return ft
}

func newRecordingTool(t *testing.T) (ft Tool, executed *bool) {
	t.Helper()
	executed = new(bool)
	ft, err := NewFunctionTool(
		"sample_tool",
		"sample",
		nil,
		func(ctx context.Context, _ *CallMeta, args map[string]any) (map[string]any, error) {
			*executed = true
			return map[string]any{"ok": true}, nil
		},
	)
	if err != nil {
		t.Fatalf("newRecordingTool: %v", err)
	}
	return ft, executed
}

func fakeModelSet(model *fakeTurnModel) (name string, models auramodel.Set) {
	name = "fake-model"
	return name, auramodel.Set{name: model}
}

type fakeBroker struct {
	deny     bool
	checked  []string
	requests []approval.ToolRequest
}

type liveEventPublisher interface {
	Publish(*turn.Event)
}

type fakeBuiltinExecutor struct {
	definitions []BuiltinToolDefinition
	requests    []*BuiltinToolRequest
	events      turnstore.EventStore
	output      json.RawMessage
	err         error
	live        liveEventPublisher
	block       chan struct{}
}

func (f *fakeBuiltinExecutor) Definitions() []BuiltinToolDefinition {
	return cloneBuiltinDefinitions(f.definitions)
}

func (f *fakeBuiltinExecutor) Execute(ctx context.Context, request *BuiltinToolRequest) (BuiltinToolResult, error) {
	f.requests = append(f.requests, request)
	if f.events != nil {
		payload, err := json.Marshal(map[string]string{"operation": request.ToolName})
		if err != nil {
			return BuiltinToolResult{}, err
		}
		last, err := f.events.LastSequence(ctx, request.SessionID)
		if err != nil {
			return BuiltinToolResult{}, err
		}
		event := &turn.Event{
			ID: request.RequestID + "-requested", SessionID: request.SessionID, Sequence: last + 1,
			TurnID: request.TurnID, InvocationID: request.EventInvocation, Author: request.EventAuthor,
			Kind: turn.EventKindToolRequested, SchemaVersion: 1, Payload: payload, CreatedAt: time.Now().UTC(),
		}
		if err := f.events.Append(ctx, event); err != nil {
			return BuiltinToolResult{}, err
		}
		if f.live != nil {
			f.live.Publish(event)
		}
	}
	if f.block != nil {
		select {
		case <-f.block:
		case <-ctx.Done():
			return BuiltinToolResult{}, ctx.Err()
		}
	}
	if f.err != nil {
		return BuiltinToolResult{}, f.err
	}
	return BuiltinToolResult{Output: f.output}, nil
}

func (b *fakeBroker) Evaluate(ctx context.Context, req *approval.ToolRequest) (approval.PolicyDecision, error) {
	b.checked = append(b.checked, req.ToolName)
	b.requests = append(b.requests, *req)
	if b.deny {
		return approval.PolicyDecision{Outcome: "deny"}, nil
	}
	return approval.PolicyDecision{Outcome: "allow"}, nil
}

func newTestExecutor(t *testing.T, modelName string, models auramodel.Set, broker turn.ToolBroker, tools ...Tool) (*Executor, *sql.DB, turnstore.EventStore) {
	t.Helper()
	db, sessions, events := newSessionTestDB(t)
	executor, err := NewExecutor("aura", modelName, models, sessions, broker, tools, nil)
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}
	return executor, db, events
}

func TestNewExecutorRequiresModels(t *testing.T) {
	db, sessions, _ := newSessionTestDB(t)
	t.Cleanup(func() { _ = db.Close() })
	_, err := NewExecutor("aura", "model", nil, sessions, &fakeBroker{}, nil, nil)
	if code, ok := fault.CodeOf[turn.ErrorCode](err); !ok || code != turn.ErrorCodeInvalidArgument {
		t.Fatalf("CodeOf(%v) = %q, want invalid_argument", err, code)
	}
}

func TestExecutorRunsTurnAndPersists(t *testing.T) {
	model := &fakeTurnModel{answer: "final answer", tokens: 5}
	modelName, models := fakeModelSet(model)
	broker := &fakeBroker{}
	executor, db, _ := newTestExecutor(t, modelName, models, broker)
	mustCreateSession(t, db, "session-1")

	req := &turn.TurnRequest{
		TurnID:      "turn-1",
		SessionID:   "session-1",
		PrincipalID: "user-1",
		Origin:      turn.OriginTerminal,
		Parts:       []runtimeingress.InputPart{{Text: "hello"}},
	}
	var events []turn.Event
	for ev, err := range executor.Execute(context.Background(), req) {
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		events = append(events, ev)
	}
	if len(events) == 0 {
		t.Fatal("no events produced")
	}
	var final string
	for _, ev := range events {
		if ev.Kind == turnstore.EventKindMessage && ev.TurnID == "turn-1" {
			final = string(ev.Payload)
		}
	}
	if !strings.Contains(final, "final answer") {
		t.Errorf("payload = %s, want the model answer", final)
	}
	if len(broker.checked) != 0 {
		t.Errorf("unexpected tool evaluations: %v", broker.checked)
	}
}

func TestExecutorGatesToolCalls(t *testing.T) {
	model := &fakeTurnModel{answer: "call tool", toolCall: true, tokens: 3}
	modelName, models := fakeModelSet(model)
	broker := &fakeBroker{}
	executor, db, _ := newTestExecutor(t, modelName, models, broker, newFakeTool(t))
	mustCreateSession(t, db, "session-1")

	req := &turn.TurnRequest{TurnID: "turn-1", SessionID: "session-1", PrincipalID: "user-1", Origin: turn.OriginTerminal, Parts: []runtimeingress.InputPart{{Text: "hi"}}}
	for _, err := range executor.Execute(context.Background(), req) {
		if err != nil {
			t.Logf("executor error: %v", err)
		}
	}
	if len(broker.checked) == 0 {
		t.Fatal("tool call was not evaluated by the broker")
	}
	got := broker.requests[len(broker.requests)-1]
	if got.PrincipalID != "user-1" {
		t.Errorf("PrincipalID = %q, want user-1", got.PrincipalID)
	}
	if got.SessionID != "session-1" {
		t.Errorf("SessionID = %q, want session-1", got.SessionID)
	}
	if got.TurnID == "" || got.RequestID == "" {
		t.Errorf("TurnID/RequestID empty: %+v", got)
	}
	if got.ToolName != "sample_tool" {
		t.Errorf("ToolName = %q, want sample_tool", got.ToolName)
	}
	if got.Trust != approval.TrustDerivedUntrusted {
		t.Errorf("Trust = %q, want derived_untrusted", got.Trust)
	}
}

func TestExecutorDeniedToolFailsClosed(t *testing.T) {
	model := &fakeTurnModel{answer: "call tool", toolCall: true, tokens: 3}
	modelName, models := fakeModelSet(model)
	broker := &fakeBroker{deny: true}
	gateTool, executed := newRecordingTool(t)
	executor, db, _ := newTestExecutor(t, modelName, models, broker, gateTool)
	mustCreateSession(t, db, "session-1")

	req := &turn.TurnRequest{TurnID: "turn-1", SessionID: "session-1", PrincipalID: "user-1", Origin: turn.OriginTerminal, Parts: []runtimeingress.InputPart{{Text: "hi"}}}
	for _, err := range executor.Execute(context.Background(), req) {
		if err != nil {
			t.Logf("executor error: %v", err)
		}
	}
	if len(broker.checked) == 0 {
		t.Fatal("denied tool was not evaluated by the broker")
	}
	if *executed {
		t.Fatal("denied tool call was executed despite the denial")
	}
}

func TestExecutorRunsBuiltInThroughExecutor(t *testing.T) {
	model := &fakeTurnModel{answer: "call tool", toolCall: true, tokens: 3}
	modelName, models := fakeModelSet(model)
	builtin := &fakeBuiltinExecutor{
		definitions: []BuiltinToolDefinition{{
			Name:                 "sample_tool",
			Version:              "v1",
			Description:          "sample",
			Schema:               json.RawMessage(`{"type":"object","properties":{"query":{"type":"string"}},"required":["query"],"additionalProperties":false}`),
			RequiredCapabilities: []string{"sample-capability"},
		}},
		output: json.RawMessage(`{"ok":true}`),
	}
	db, sessions, _ := newSessionTestDB(t)
	executor, err := NewExecutor("aura", modelName, models, sessions, &fakeBroker{}, nil, nil, WithBuiltinToolExecutor(builtin))
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}
	mustCreateSession(t, db, "session-1")

	req := &turn.TurnRequest{TurnID: "turn-1", SessionID: "session-1", PrincipalID: "user-1", Origin: turn.OriginTerminal, Parts: []runtimeingress.InputPart{{Text: "hi"}}}
	for _, err := range executor.Execute(context.Background(), req) {
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
	}
	if len(builtin.requests) != 1 {
		t.Fatalf("builtin calls = %d, want 1", len(builtin.requests))
	}
	got := builtin.requests[0]
	if got.ToolName != "sample_tool" || got.ToolVersion != "v1" || got.TurnID != "turn-1" || got.SessionID != "session-1" || got.PrincipalID != "user-1" {
		t.Fatalf("builtin request identity = %+v", got)
	}
	if got.RequestID == "" || got.IdempotencyKey == "" {
		t.Fatalf("builtin request lacks execution identity = %+v", got)
	}
	if got.Trust != "derived_untrusted" || len(got.Capabilities) != 1 || got.Capabilities[0] != "sample-capability" {
		t.Fatalf("builtin request policy fields = %+v", got)
	}
}

func TestExecutorBudgetEnforced(t *testing.T) {
	model := &fakeTurnModel{answer: "final answer", tokens: 50}
	modelName, models := fakeModelSet(model)
	executor, db, _ := newTestExecutor(t, modelName, models, &fakeBroker{})
	mustCreateSession(t, db, "session-1")

	req := &turn.TurnRequest{
		TurnID: "turn-1", SessionID: "session-1", PrincipalID: "user-1", Origin: turn.OriginTerminal,
		Parts:  []runtimeingress.InputPart{{Text: "hi"}},
		Budget: turn.Budget{MaxTokens: 10},
	}
	var lastErr error
	for _, err := range executor.Execute(context.Background(), req) {
		if err != nil {
			lastErr = err
		}
	}
	if lastErr == nil {
		t.Fatal("budget exceeded but no error")
	}
	if code, ok := fault.CodeOf[turn.ErrorCode](lastErr); !ok || code != turn.ErrorCodeBudgetExhausted {
		t.Fatalf("CodeOf(%v) = %q, %v; want budget_exhausted", lastErr, code, ok)
	}
}

func TestBuiltinToolRequestStreamsWhileProviderRuns(t *testing.T) {
	model := &fakeTurnModel{answer: "done", toolCall: true, tokens: 3}
	modelName, models := fakeModelSet(model)
	db, sessions, events := newSessionTestDB(t)
	block := make(chan struct{})
	bus := turn.NewEventBus(nil)
	builtin := &fakeBuiltinExecutor{
		definitions: []BuiltinToolDefinition{{
			Name: "sample_tool", Version: "v1", Description: "sample",
			Schema: json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`),
		}},
		events: events,
		output: json.RawMessage(`{"ok":true}`),
		block:  block,
		live:   bus,
	}
	executor, err := NewExecutor("aura", modelName, models, sessions, &fakeBroker{}, nil, nil, WithBuiltinToolExecutor(builtin))
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}
	engine, err := runtimeengine.New(&runtimeengine.Deps{Events: events, Dedupe: turnstore.NewDedupeStore(db), Executor: executor, Config: runtimeengine.Default(), LiveEvents: bus})
	if err != nil {
		t.Fatalf("runtimeengine.New: %v", err)
	}
	mustCreateSession(t, db, "session-1")

	kinds := make(chan string, 16)
	runDone := make(chan error, 1)
	go func() {
		var runErr error
		for ev, err := range engine.Run(context.Background(), &turn.TurnRequest{
			TurnID: "turn-1", SessionID: "session-1", PrincipalID: "user-1", Origin: turn.OriginTerminal,
			Parts: []runtimeingress.InputPart{{Text: "hi"}},
		}) {
			if err != nil {
				runErr = err
				break
			}
			kinds <- ev.Kind
			if ev.Kind == turn.EventKindTurnCompleted || ev.Kind == turn.EventKindTurnFailed {
				break
			}
		}
		runDone <- runErr
	}()

	deadline := time.After(2 * time.Second)
	sawToolRequested := false
	for !sawToolRequested {
		select {
		case kind := <-kinds:
			if kind == turn.EventKindToolRequested {
				sawToolRequested = true
			}
		case <-deadline:
			t.Fatal("tool request did not stream while the provider was running")
		}
	}

	close(block)
	deadline = time.After(2 * time.Second)
	for {
		select {
		case kind := <-kinds:
			if kind == turn.EventKindTurnCompleted || kind == turn.EventKindTurnFailed {
				if err := <-runDone; err != nil {
					t.Fatalf("run: %v", err)
				}
				return
			}
		case <-deadline:
			t.Fatal("turn did not finish after the provider was released")
		}
	}
}

type toggleContextProvider struct {
	enabled bool
	blocks  []turn.ContextBlock
}

func (p *toggleContextProvider) TurnContext(context.Context, *turn.TurnRequest) ([]turn.ContextBlock, error) {
	if !p.enabled {
		return nil, nil
	}
	return p.blocks, nil
}

func (p *toggleContextProvider) Required(*turn.TurnRequest) bool { return false }

func TestSystemInstructionStaysIdenticalAcrossRecallAndKnowledgeHitMiss(t *testing.T) {
	model := &capturingModel{answer: "done", tokens: 1}
	db, sessions, _ := newSessionTestDB(t)
	mustCreateSession(t, db, "sess-cache-stable")
	provider := &toggleContextProvider{
		enabled: true,
		blocks: []turn.ContextBlock{
			{Order: turn.ContextOrderRecall, Placement: turn.ContextPlacementEphemeral, Content: "RECALL-HIT", Caveat: turn.RecallEvidenceCaveat},
			{Order: turn.ContextOrderKnowledge, Placement: turn.ContextPlacementEphemeral, Content: "KB-HIT", Caveat: "KB-SPECIFIC-CAVEAT"},
		},
	}
	resolver := &stubResolver{definition: auraagent.Definition{ID: auraagent.DefaultID, Instructions: "SOUL-STABLE"}}
	modelName, models := capturingModelSet(model)
	executor, err := NewExecutor("aura", modelName, models, sessions, &fakeBroker{}, nil, nil,
		WithAgentResolver(resolver, nil),
		WithContextProvider(provider),
	)
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}

	req1 := &turn.TurnRequest{
		TurnID:           "turn-hit",
		SessionID:        "sess-cache-stable",
		PrincipalID:      principal.OwnerID,
		PrincipalClass:   principal.ClassOwner,
		Origin:           turn.OriginTerminal,
		Parts:            []runtimeingress.InputPart{{Text: "first question"}},
		UntrustedContext: &turn.UntrustedRecall{Query: "q", Summary: "s"},
	}
	drainTurn(t, executor, req1)
	if len(model.systems) != 1 {
		t.Fatalf("turn 1 systems = %d, want 1", len(model.systems))
	}
	sysHit := model.systems[0]
	var sawKBCaveatInContents bool
	for _, c := range model.contents {
		for _, p := range c.Parts {
			if p != nil && strings.Contains(p.Text, "KB-SPECIFIC-CAVEAT") && strings.Contains(p.Text, "KB-HIT") {
				sawKBCaveatInContents = true
			}
		}
	}
	if !sawKBCaveatInContents {
		t.Fatal("block-specific caveat did not attach inside ephemeral user block")
	}

	provider.enabled = false
	req2 := &turn.TurnRequest{
		TurnID:         "turn-miss",
		SessionID:      "sess-cache-stable",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginTerminal,
		Parts:          []runtimeingress.InputPart{{Text: "second question"}},
	}
	drainTurn(t, executor, req2)
	if len(model.systems) != 2 {
		t.Fatalf("total systems = %d, want 2", len(model.systems))
	}
	sysMiss := model.systems[1]
	if sysHit != sysMiss {
		t.Fatalf("system instruction drifted across recall/knowledge hit vs miss:\n--- hit ---\n%s\n--- miss ---\n%s", sysHit, sysMiss)
	}
}

type observingMicroCompactor struct {
	seenContents [][]*llm.Content
}

func (o *observingMicroCompactor) ShouldAdvance(req *MicroCompactRequest) (advance bool, trigger string, err error) {
	o.seenContents = append(o.seenContents, req.Contents)
	return false, "", nil
}

func (o *observingMicroCompactor) MicroCompact(_ context.Context, req *MicroCompactRequest) (*MicroCompactResult, error) {
	return &MicroCompactResult{Contents: req.Contents, State: req.State.Clone()}, nil
}

func TestMicroCompactionRunsAfterEphemeralContextInsertion(t *testing.T) {
	model := &capturingModel{answer: "done", tokens: 1}
	db, sessions, _ := newSessionTestDB(t)
	mustCreateSession(t, db, "sess-mc-order")
	mc := &observingMicroCompactor{}
	provider := &stubContextProvider{
		blocks: []turn.ContextBlock{
			{Order: turn.ContextOrderProfile, Placement: turn.ContextPlacementEphemeral, Content: "EPHEMERAL-FOR-MC"},
		},
	}
	modelName, models := capturingModelSet(model)
	executor, err := NewExecutor("aura", modelName, models, sessions, &fakeBroker{}, nil, nil,
		WithContextProvider(provider),
		WithMicroCompactor(mc),
	)
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}
	drainTurn(t, executor, &turn.TurnRequest{
		TurnID:         "turn-mc",
		SessionID:      "sess-mc-order",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginTerminal,
		Parts:          []runtimeingress.InputPart{{Text: "hello"}},
	})
	if len(mc.seenContents) != 1 {
		t.Fatalf("MicroCompactor calls = %d, want 1", len(mc.seenContents))
	}
	sawEphemeral := false
	for _, c := range mc.seenContents[0] {
		for _, p := range c.Parts {
			if p != nil && p.Text == "EPHEMERAL-FOR-MC" {
				sawEphemeral = true
			}
		}
	}
	if !sawEphemeral {
		t.Fatalf("MicroCompactor ran before ephemeral context insertion: %+v", mc.seenContents[0])
	}
}

type countingListEventsSessionPort struct {
	SessionPort
	listCalls atomic.Int32
}

func (p *countingListEventsSessionPort) ListEvents(ctx context.Context, sessionID string, afterSequence uint64, limit int) ([]turn.Event, error) {
	p.listCalls.Add(1)
	return p.SessionPort.ListEvents(ctx, sessionID, afterSequence, limit)
}

func TestTurnStartListEventsSharedBetweenTaintAndSessionService(t *testing.T) {
	model := &capturingModel{answer: "done", tokens: 1}
	db, baseSessions, eventStore := newSessionTestDB(t)
	mustCreateSession(t, db, "sess-shared-list")
	priorEv := &llm.Event{
		ID: "prior-u1", Timestamp: time.Now().UTC(), InvocationID: "inv-0", Author: userAuthor,
		LLMResponse: llm.LLMResponse{Content: llm.NewContentFromText("earlier message", llm.RoleUser)},
	}
	re, err := turnstore.RuntimeEventFromLLM("sess-shared-list", "turn-0", priorEv)
	if err != nil {
		t.Fatalf("RuntimeEventFromLLM: %v", err)
	}
	if _, err := eventStore.AppendSequenced(t.Context(), "sess-shared-list", &re); err != nil {
		t.Fatalf("AppendSequenced: %v", err)
	}

	counting := &countingListEventsSessionPort{SessionPort: baseSessions}
	modelName, models := capturingModelSet(model)
	executor, err := NewExecutor("aura", modelName, models, counting, &fakeBroker{}, nil, nil)
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}
	drainTurn(t, executor, &turn.TurnRequest{
		TurnID:         "turn-1",
		SessionID:      "sess-shared-list",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginTerminal,
		Parts:          []runtimeingress.InputPart{{Text: "follow up"}},
	})
	if got := counting.listCalls.Load(); got != 1 {
		t.Fatalf("ListEvents calls = %d, want 1 (shared between taint tracker and session service)", got)
	}
}

type countingDefsBuiltinExecutor struct {
	defs       []BuiltinToolDefinition
	defsCalls  atomic.Int32
	execCalls  atomic.Int32
	catalogVer atomic.Uint64
}

func (c *countingDefsBuiltinExecutor) CatalogVersion() uint64 { return c.catalogVer.Load() }

func (c *countingDefsBuiltinExecutor) Definitions() []BuiltinToolDefinition {
	c.defsCalls.Add(1)
	return c.defs
}

func (c *countingDefsBuiltinExecutor) Execute(context.Context, *BuiltinToolRequest) (BuiltinToolResult, error) {
	c.execCalls.Add(1)
	return BuiltinToolResult{Output: json.RawMessage(`{"ok":true}`)}, nil
}

func TestExecutorUsesSnapshotLookupWithoutRescanningDefinitions(t *testing.T) {
	builtin := &countingDefsBuiltinExecutor{
		defs: []BuiltinToolDefinition{{
			Name:          "sample_tool",
			Version:       "v1",
			Description:   "sample",
			Schema:        json.RawMessage(`{"type":"object","properties":{"query":{"type":"string"}},"required":["query"],"additionalProperties":false}`),
			Risk:          auratools.RiskChange,
			StateChanging: true,
		}},
	}
	model := &fakeTurnModel{answer: "done", toolCall: true, tokens: 3}
	modelName, models := fakeModelSet(model)
	db, sessions, _ := newSessionTestDB(t)
	mustCreateSession(t, db, "sess-o1-lookup")
	executor, err := NewExecutor("aura", modelName, models, sessions, &fakeBroker{}, nil, nil, WithBuiltinToolExecutor(builtin))
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}
	afterInitCalls := builtin.defsCalls.Load()
	if !executor.isMutatingTool("sample_tool") {
		t.Fatal("isMutatingTool(sample_tool) = false, want true")
	}
	if builtin.defsCalls.Load() != afterInitCalls {
		t.Fatalf("isMutatingTool called Definitions(): %d -> %d", afterInitCalls, builtin.defsCalls.Load())
	}
	drainTurn(t, executor, &turn.TurnRequest{
		TurnID:         "turn-o1",
		SessionID:      "sess-o1-lookup",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginTerminal,
		Parts:          []runtimeingress.InputPart{{Text: "run tool"}},
	})
	if builtin.execCalls.Load() != 1 {
		t.Fatalf("execCalls = %d, want 1", builtin.execCalls.Load())
	}
	if builtin.defsCalls.Load() != afterInitCalls {
		t.Fatalf("executeBuiltinToolWithApproval called Definitions(): %d -> %d", afterInitCalls, builtin.defsCalls.Load())
	}
}
