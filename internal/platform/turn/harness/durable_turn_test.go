package harness

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"github.com/anggasct/aura/internal/platform/llm"
	"iter"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/capability/capabilitytest"
	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/durable/sqlite"
	auramodel "github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	"github.com/anggasct/aura/internal/platform/turn/engine"
	"github.com/anggasct/aura/internal/platform/turn/store"
)

const (
	durableTurnPoll    = 10 * time.Millisecond
	durableTurnHostTTL = time.Second
	durableTurnWait    = 20 * time.Second
	durableTurnText    = "find the answer"
)

type requestPart struct {
	role         string
	text         string
	callID       string
	callName     string
	responseID   string
	responseName string
	output       string
}

type requestParts []requestPart

func (r requestParts) count(match func(requestPart) bool) int {
	n := 0
	for _, part := range r {
		if match(part) {
			n++
		}
	}
	return n
}

func isUserText(part requestPart) bool { return part.text == durableTurnText }
func isCall(part requestPart) bool     { return part.callName != "" }
func isResponse(part requestPart) bool { return part.responseName != "" }

func capturedParts(req *llm.LLMRequest) requestParts {
	var seen requestParts
	for _, content := range req.Contents {
		for _, part := range content.Parts {
			captured := requestPart{role: content.Role, text: part.Text}
			if part.FunctionCall != nil {
				captured.callID, captured.callName = part.FunctionCall.ID, part.FunctionCall.Name
			}
			if part.FunctionResponse != nil {
				captured.responseID, captured.responseName = part.FunctionResponse.ID, part.FunctionResponse.Name
				output, err := json.Marshal(part.FunctionResponse.Response)
				if err != nil {
					output = []byte(err.Error())
				}
				captured.output = string(output)
			}
			seen = append(seen, captured)
		}
	}
	return seen
}

type toolThenTextModel struct {
	callID  string
	queries []string

	mu       sync.Mutex
	requests []requestParts
}

func (m *toolThenTextModel) Name() string { return "tool-then-text-model" }

func (m *toolThenTextModel) GenerateContent(_ context.Context, req *llm.LLMRequest, _ bool) iter.Seq2[*llm.LLMResponse, error] {
	return func(yield func(*llm.LLMResponse, error) bool) {
		seen := capturedParts(req)
		m.mu.Lock()
		m.requests = append(m.requests, seen)
		call := len(m.requests)
		m.mu.Unlock()
		parts := []*llm.Part{{Text: "done"}}
		if call == 1 && len(m.queries) > 0 {
			parts = nil
			for _, query := range m.queries {
				parts = append(parts, &llm.Part{FunctionCall: &llm.FunctionCall{Name: "tool-a", Args: map[string]any{"query": query}}})
			}
		} else if call == 1 {
			parts = []*llm.Part{{FunctionCall: &llm.FunctionCall{ID: m.callID, Name: "tool-a", Args: map[string]any{"query": "x"}}}}
		}
		yield(&llm.LLMResponse{
			Content:      &llm.Content{Role: llm.RoleModel, Parts: parts},
			TurnComplete: true,
			UsageMetadata: &llm.UsageMetadata{
				PromptTokenCount: 1, CandidatesTokenCount: 1, TotalTokenCount: 2,
			},
		}, nil)
	}
}

func (m *toolThenTextModel) seen() []requestParts {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]requestParts(nil), m.requests...)
}

type gatedBrokerTools struct {
	broker  *toolbroker.Broker
	release chan struct{}

	mu         sync.Mutex
	keys       []string
	executions int
	runs       map[string]int
	stalled    string
	overlap    *overlapGate
}

func (g *gatedBrokerTools) Definitions() []BuiltinToolDefinition {
	return []BuiltinToolDefinition{{Name: "tool-a", Version: "v1", Schema: json.RawMessage(`{"type":"object"}`)}}
}

func evaluateThrough(ctx context.Context, broker *toolbroker.Broker, request *approval.ToolRequest) (approval.PolicyDecision, error) {
	return broker.Evaluate(ctx, &toolbroker.ToolRequest{
		RequestID: request.RequestID, TurnID: request.TurnID, SessionID: request.SessionID,
		PrincipalID: request.PrincipalID, ToolName: request.ToolName, ToolVersion: request.ToolVersion,
		Arguments: request.Arguments, RequestDigest: request.RequestDigest, Capabilities: request.Capabilities,
		Trust: request.Trust, Deadline: request.Deadline, IdempotencyKey: request.IdempotencyKey,
	})
}

func (g *gatedBrokerTools) Evaluate(ctx context.Context, request *approval.ToolRequest) (approval.PolicyDecision, error) {
	return evaluateThrough(ctx, g.broker, request)
}

func (g *gatedBrokerTools) Execute(ctx context.Context, request *BuiltinToolRequest) (BuiltinToolResult, error) {
	g.mu.Lock()
	g.keys = append(g.keys, request.IdempotencyKey)
	g.mu.Unlock()
	select {
	case <-g.release:
	case <-ctx.Done():
		return BuiltinToolResult{}, ctx.Err()
	}
	result, err := g.broker.Execute(ctx, &toolbroker.ToolRequest{
		RequestID:      request.RequestID,
		TurnID:         request.TurnID,
		SessionID:      request.SessionID,
		PrincipalID:    request.PrincipalID,
		ToolName:       request.ToolName,
		ToolVersion:    request.ToolVersion,
		Arguments:      request.Arguments,
		Capabilities:   request.Capabilities,
		Trust:          approval.TrustLabel(request.Trust),
		Deadline:       request.Deadline,
		IdempotencyKey: request.IdempotencyKey,
	})
	if err != nil {
		return BuiltinToolResult{}, err
	}
	return BuiltinToolResult{Output: result.Output, Untrusted: result.Untrusted, WorkspaceTainted: result.WorkspaceTainted}, nil
}

func (g *gatedBrokerTools) execute(ctx context.Context, request *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
	var arguments struct {
		Query string `json:"query"`
	}
	if err := json.Unmarshal(request.Arguments, &arguments); err != nil {
		return toolbroker.ToolResult{}, err
	}
	g.mu.Lock()
	g.executions++
	g.runs[arguments.Query]++
	stall := arguments.Query == g.stalled && g.runs[arguments.Query] == 1
	g.mu.Unlock()
	if stall {
		<-ctx.Done()
		return toolbroker.ToolResult{}, ctx.Err()
	}
	if g.overlap != nil {
		if err := g.overlap.pass(ctx, arguments.Query); err != nil {
			return toolbroker.ToolResult{}, err
		}
	}
	output, err := json.Marshal(map[string]string{"query": arguments.Query})
	return toolbroker.ToolResult{Output: output}, err
}

func (g *gatedBrokerTools) runsOf(query string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.runs[query]
}

func (g *gatedBrokerTools) seenKeys() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]string(nil), g.keys...)
}

func (g *gatedBrokerTools) executionCount() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.executions
}

type turnTools interface {
	BuiltinToolExecutor
	turn.ToolBroker
}

type durableTurnRig struct {
	db       *sql.DB
	engine   *runtimeengine.Engine
	model    llm.LLM
	tools    turnTools
	gated    *gatedBrokerTools
	sessions turnstore.SessionService
	events   turnstore.EventStore
	stopHost func()
}

func newDurableTurnRig(t *testing.T, model llm.LLM) *durableTurnRig {
	t.Helper()
	db, sessions, events := newSessionTestDB(t)
	mustCreateSession(t, db, "session-1")
	return &durableTurnRig{db: db, model: model, sessions: sessions, events: events}
}

func newGatedTools(t *testing.T) *gatedBrokerTools {
	t.Helper()
	broker, err := toolbroker.New(&toolbroker.Options{HostCapabilities: capabilitytest.Host(t)})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	gated := &gatedBrokerTools{broker: broker, release: make(chan struct{}), runs: map[string]int{}}
	if err := broker.RegisterTool(
		&tools.Definition{Name: "tool-a", Version: "v1", Validator: func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil }},
		gated.execute,
		&approval.Rule{ToolName: "tool-a", ToolVersion: "v1"},
	); err != nil {
		t.Fatalf("register tool-a: %v", err)
	}
	return gated
}

func startDurableTurnRig(t *testing.T, model *toolThenTextModel) *durableTurnRig {
	t.Helper()
	rig := newDurableTurnRig(t, model)
	gated := newGatedTools(t)
	rig.tools, rig.gated = gated, gated
	rig.startLife(t)
	return rig
}

func (r *durableTurnRig) startLife(t *testing.T) {
	t.Helper()
	executor, err := NewExecutor("aura", r.model.Name(), auramodel.Set{r.model.Name(): r.model}, r.sessions, r.tools, nil, nil, WithBuiltinToolExecutor(r.tools))
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}
	rt, err := sqlite.New(&sqlite.Options{DB: r.db, Logger: slog.New(slog.DiscardHandler), PollInterval: durableTurnPoll, HostTTL: durableTurnHostTTL})
	if err != nil {
		t.Fatalf("sqlite.New: %v", err)
	}
	sessionStore, err := sqlite.NewSessionStore(&sqlite.SessionStoreOptions{DB: r.db, Turns: turnstore.NewTurnStore(r.db)})
	if err != nil {
		t.Fatalf("sqlite.NewSessionStore: %v", err)
	}
	limits := engineLimits(4, 16)
	limits.TurnTimeout = configkit.Duration(time.Minute)
	eng, err := runtimeengine.New(&runtimeengine.Deps{
		Events:     r.events,
		Dedupe:     turnstore.NewDedupeStore(r.db),
		Executor:   executor,
		Logger:     slog.New(slog.DiscardHandler),
		Config:     limits,
		Durable:    &runtimeengine.DurableConfig{Sessions: sessionStore, Runtime: rt},
		LiveEvents: turn.NewEventBus(nil),
	})
	if err != nil {
		t.Fatalf("runtimeengine.New: %v", err)
	}
	hostCtx, cancelHost := context.WithCancel(context.WithoutCancel(t.Context()))
	hostDone := make(chan error, 1)
	go func() { hostDone <- rt.Run(hostCtx) }()
	stopHost := sync.OnceFunc(func() {
		cancelHost()
		select {
		case <-hostDone:
		case <-time.After(durableTurnWait):
			t.Error("durable host did not stop")
		}
	})
	t.Cleanup(func() {
		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 5*time.Second)
		defer cancel()
		_ = eng.Shutdown(shutdownCtx)
		stopHost()
	})
	if r.engine == nil {
		r.engine = eng
	}
	r.stopHost = stopHost
}

func (r *durableTurnRig) run(ctx context.Context) <-chan error {
	return r.runRequest(ctx, ownerTurn("turn-1"))
}

func (r *durableTurnRig) runRequest(ctx context.Context, req *turn.TurnRequest) <-chan error {
	out := make(chan error, 1)
	go func() {
		var streamErr error
		for _, err := range r.engine.Run(ctx, req) {
			if err != nil {
				streamErr = err
				break
			}
		}
		out <- streamErr
	}()
	return out
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.NewTimer(durableTurnWait)
	defer deadline.Stop()
	tick := time.NewTicker(2 * time.Millisecond)
	defer tick.Stop()
	for !cond() {
		select {
		case <-tick.C:
		case <-deadline.C:
			t.Fatalf("timed out waiting until %s", what)
		}
	}
}

func awaitStream(t *testing.T, done <-chan error) {
	t.Helper()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("turn stream: %v", err)
		}
	case <-time.After(durableTurnWait):
		t.Fatal("the turn stream never ended")
	}
}

func (r *durableTurnRig) runClaim(t *testing.T) int {
	t.Helper()
	var claim int
	if err := r.db.QueryRowContext(t.Context(), `SELECT claim FROM durable_run WHERE key = ?`, "turn-1").Scan(&claim); err != nil {
		t.Fatalf("read the claim of turn-1: %v", err)
	}
	return claim
}

func (r *durableTurnRig) turnEvents(t *testing.T) []turn.Event {
	t.Helper()
	events, err := turnstore.NewDedupeStore(r.db).ListTurnEvents(t.Context(), "session-1", "turn-1")
	if err != nil {
		t.Fatalf("list the events of turn-1: %v", err)
	}
	return events
}

func requireEachMessageOnce(t *testing.T, request requestParts) {
	t.Helper()
	if n := request.count(isUserText); n != 1 {
		t.Errorf("user text in the request = %d, want 1 (request %+v)", n, request)
	}
	if n := request.count(isCall); n != 1 {
		t.Errorf("function calls in the request = %d, want 1 (request %+v)", n, request)
	}
	if n := request.count(isResponse); n != 1 {
		t.Errorf("function responses in the request = %d, want 1 (request %+v)", n, request)
	}
}

func TestDurableTurnGivesTheModelEachMessageOnce(t *testing.T) {
	model := &toolThenTextModel{callID: "call-1"}
	rig := startDurableTurnRig(t, model)
	close(rig.gated.release)

	awaitStream(t, rig.run(context.WithoutCancel(t.Context())))

	requests := model.seen()
	if len(requests) != 2 {
		t.Fatalf("model calls = %d, want 2", len(requests))
	}
	requireEachMessageOnce(t, requests[1])
}

func TestReplayedTurnGivesTheModelEachMessageOnce(t *testing.T) {
	model := &toolThenTextModel{}
	rig := startDurableTurnRig(t, model)
	done := rig.run(context.WithoutCancel(t.Context()))
	waitFor(t, "the first invocation reaches tool-a", func() bool { return len(rig.gated.seenKeys()) == 1 })

	if _, err := rig.db.ExecContext(t.Context(), `DELETE FROM durable_host`); err != nil {
		t.Fatalf("delete the host lease: %v", err)
	}
	waitFor(t, "the run of turn-1 is claimed again", func() bool { return rig.runClaim(t) >= 2 })
	close(rig.gated.release)
	awaitStream(t, done)

	events := rig.turnEvents(t)
	var terminals []turn.Event
	var msgs []turn.Event
	for i := range events {
		switch events[i].Kind {
		case turn.EventKindTurnCompleted, turn.EventKindTurnFailed, turn.EventKindTurnCancelled:
			terminals = append(terminals, events[i])
		case turnstore.EventKindMessage:
			msgs = append(msgs, events[i])
		}
	}
	if len(terminals) != 1 || terminals[0].Kind != turn.EventKindTurnCompleted || terminals[0].ID != "turn-1-terminal" {
		t.Fatalf("terminal events = %+v, want one turn.completed with the id turn-1-terminal", terminals)
	}
	for i := range msgs {
		if want := fmt.Sprintf("turn-1-ev-%d", i+1); msgs[i].ID != want {
			t.Errorf("stored message event %d id = %q, want %q", i+1, msgs[i].ID, want)
		}
	}
	stored := msgEventParts(t, msgs)
	requireEachMessageOnce(t, stored)
	callID, responseID := callAndResponseIDs(stored)
	requireAuraCallID(t, callID)
	if responseID != callID {
		t.Errorf("stored function call id = %q, response id = %q, want one id on both", callID, responseID)
	}

	requests := model.seen()
	if len(requests) != 2 {
		t.Fatalf("model calls = %d, want 2", len(requests))
	}
	afterReplay := requests[1]
	requireEachMessageOnce(t, afterReplay)
	if afterCall, afterResponse := callAndResponseIDs(afterReplay); afterCall != callID || afterResponse != callID {
		t.Errorf("request after replay carries call id %q and response id %q, want the stored id %q on both", afterCall, afterResponse, callID)
	}
	keys := rig.gated.seenKeys()
	if len(keys) != 2 || keys[0] != keys[1] {
		t.Errorf("tool-a idempotency keys = %v, want the same key in both invocations", keys)
	}
	if n := rig.gated.executionCount(); n != 1 {
		t.Errorf("tool-a executions = %d, want 1", n)
	}
}

func TestDurableTurnReplayWithDoomLoopNudgeAndKill(t *testing.T) {
	releaseFinalModel := make(chan struct{})
	var finalStepEntered sync.Once
	finalStepCh := make(chan struct{})

	var toolRuns int
	var toolMu sync.Mutex

	model := &doomLoopReplayModel{
		onStep: func(ctx context.Context, step int) error {
			if step == 4 {
				finalStepEntered.Do(func() { close(finalStepCh) })
				select {
				case <-releaseFinalModel:
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			return nil
		},
	}

	db, sessions, events := newSessionTestDB(t)
	mustCreateSession(t, db, "session-1")
	broker, err := toolbroker.New(&toolbroker.Options{HostCapabilities: capabilitytest.Host(t)})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	if err := broker.RegisterTool(
		&tools.Definition{Name: "tool-a", Version: "v1", Schema: json.RawMessage(`{"type":"object"}`), Validator: func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil }},
		func(context.Context, *toolbroker.ToolRequest, approval.Constraints) (toolbroker.ToolResult, error) {
			toolMu.Lock()
			toolRuns++
			toolMu.Unlock()
			return toolbroker.ToolResult{Output: json.RawMessage(`{"ok":true,"status":"same"}`)}, nil
		},
		&approval.Rule{ToolName: "tool-a", ToolVersion: "v1"},
	); err != nil {
		t.Fatalf("register tool-a: %v", err)
	}
	builtin, err := NewBrokerExecutor(broker, capabilitytest.Host(t))
	if err != nil {
		t.Fatalf("NewBrokerExecutor: %v", err)
	}
	cfg := runtimeengine.Default()
	cfg.TurnTimeout = configkit.Duration(time.Minute)
	executor, err := NewExecutor(
		"aura",
		model.Name(),
		auramodel.Set{model.Name(): model},
		sessions,
		builtin,
		nil,
		slog.New(slog.DiscardHandler),
		WithBuiltinToolExecutor(builtin),
		WithToolBudget(ToolBudget{
			AnswerReserve:            time.Duration(cfg.AnswerReserve),
			MaxConsecutiveToolErrors: cfg.MaxConsecutiveToolErrors,
			MaxToolErrorsPerTurn:     cfg.MaxToolErrorsPerTurn,
			MaxRepeatedToolCalls:     cfg.MaxRepeatedToolCalls,
			LoopOscillationCycles:    cfg.LoopOscillationCycles,
			MaxLoopNudges:            cfg.MaxLoopNudges,
		}),
	)
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}
	rt, err := sqlite.New(&sqlite.Options{DB: db, Logger: slog.New(slog.DiscardHandler), PollInterval: durableTurnPoll, HostTTL: durableTurnHostTTL})
	if err != nil {
		t.Fatalf("sqlite.New: %v", err)
	}
	sessionStore, err := sqlite.NewSessionStore(&sqlite.SessionStoreOptions{DB: db, Turns: turnstore.NewTurnStore(db)})
	if err != nil {
		t.Fatalf("sqlite.NewSessionStore: %v", err)
	}
	eng, err := runtimeengine.New(&runtimeengine.Deps{
		Events:     events,
		Dedupe:     turnstore.NewDedupeStore(db),
		Executor:   executor,
		Logger:     slog.New(slog.DiscardHandler),
		Config:     cfg,
		Durable:    &runtimeengine.DurableConfig{Sessions: sessionStore, Runtime: rt},
		LiveEvents: turn.NewEventBus(nil),
	})
	if err != nil {
		t.Fatalf("runtimeengine.New: %v", err)
	}
	hostCtx, cancelHost := context.WithCancel(context.WithoutCancel(t.Context()))
	hostDone := make(chan error, 1)
	go func() { hostDone <- rt.Run(hostCtx) }()
	stopHost := sync.OnceFunc(func() {
		cancelHost()
		<-hostDone
	})
	t.Cleanup(func() {
		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 5*time.Second)
		defer cancel()
		_ = eng.Shutdown(shutdownCtx)
		stopHost()
	})

	done := make(chan []turn.Event, 1)
	errCh := make(chan error, 1)
	go func() {
		var collected []turn.Event
		for ev, runErr := range eng.Run(context.WithoutCancel(t.Context()), ownerTurn("turn-doom-replay")) {
			if runErr != nil {
				errCh <- runErr
				return
			}
			collected = append(collected, ev)
		}
		done <- collected
	}()

	select {
	case <-finalStepCh:
	case <-time.After(durableTurnWait):
		t.Fatal("timed out waiting for turn to reach final model step after Stage 2 refusal")
	}

	if _, err := db.ExecContext(t.Context(), `DELETE FROM durable_host`); err != nil {
		t.Fatalf("delete host lease: %v", err)
	}
	waitFor(t, "turn-doom-replay claimed again", func() bool {
		var claim int
		if err := db.QueryRowContext(t.Context(), `SELECT claim FROM durable_run WHERE key = ?`, "turn-doom-replay").Scan(&claim); err != nil {
			return false
		}
		return claim >= 2
	})
	close(releaseFinalModel)

	var collected []turn.Event
	select {
	case runErr := <-errCh:
		t.Fatalf("engine.Run: %v", runErr)
	case collected = <-done:
	case <-time.After(durableTurnWait):
		t.Fatal("timed out waiting for replayed doom-loop turn")
	}
	if len(collected) == 0 || collected[len(collected)-1].Kind != turn.EventKindTurnCompleted {
		t.Fatalf("terminal event = %+v, want %q", collected, turn.EventKindTurnCompleted)
	}
	toolMu.Lock()
	gotRuns := toolRuns
	toolMu.Unlock()
	if gotRuns != 3 {
		t.Errorf("tool-a executions = %d, want 3 (4th refused and never re-executed on replay)", gotRuns)
	}
	if raw := dbActionResult(t, db, "turn-doom-replay", "call-4-0/budget"); raw != `{"allowed":false,"reason":"loop_repeat"}` {
		t.Errorf("call-4-0/budget = %s, want loop_repeat refusal", raw)
	}
	step3Reqs := model.requestsAtStep(3)
	if len(step3Reqs) == 0 {
		t.Fatal("missing captured model request at step 3")
	}
	if nudges := findNudgeParts(step3Reqs[0]); len(nudges) != 1 || !strings.Contains(nudges[0].text, "[runtime_loop_nudge kind=repeat tool=tool-a occurrences=3]") {
		t.Errorf("step 3 nudges = %+v, want one repeat nudge for tool-a", nudges)
	}
	step4Reqs := model.requestsAtStep(4)
	if len(step4Reqs) < 2 {
		t.Fatalf("step 4 model invocations = %d, want >= 2 (initial + replay)", len(step4Reqs))
	}
	replayedStep4 := step4Reqs[len(step4Reqs)-1]
	if nudges := findNudgeParts(replayedStep4); len(nudges) != 0 {
		t.Errorf("replayed step 4 had duplicate nudges: %+v", nudges)
	}
	if out, ok := lastFunctionResponseOutput(replayedStep4, "tool-a"); !ok || !strings.Contains(out, "tool_budget_exhausted: the tool tool-a repeated the same call without new results") {
		t.Errorf("replayed step 4 tool-a response = %s, want loop_repeat refusal", out)
	}
}

type doomLoopReplayModel struct {
	onStep func(ctx context.Context, step int) error
	mu     sync.Mutex
	byStep map[int][]requestParts
}

func (m *doomLoopReplayModel) Name() string { return "doom-loop-replay-model" }

func (m *doomLoopReplayModel) requestsAtStep(step int) []requestParts {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]requestParts(nil), m.byStep[step]...)
}

func (m *doomLoopReplayModel) GenerateContent(ctx context.Context, req *llm.LLMRequest, _ bool) iter.Seq2[*llm.LLMResponse, error] {
	return func(yield func(*llm.LLMResponse, error) bool) {
		parts := capturedParts(req)
		step := parts.count(isResponse)
		m.mu.Lock()
		if m.byStep == nil {
			m.byStep = make(map[int][]requestParts)
		}
		m.byStep[step] = append(m.byStep[step], parts)
		m.mu.Unlock()
		if m.onStep != nil {
			if err := m.onStep(ctx, step); err != nil {
				yield(nil, err)
				return
			}
		}
		var reply []*llm.Part
		if step < 4 {
			reply = []*llm.Part{{
				FunctionCall: &llm.FunctionCall{
					ID:   fmt.Sprintf("call-%d", step+1),
					Name: "tool-a",
					Args: map[string]any{"query": "same"},
				},
			}}
		} else {
			reply = []*llm.Part{{Text: "finished after replay"}}
		}
		yield(&llm.LLMResponse{
			Content:      &llm.Content{Role: llm.RoleModel, Parts: reply},
			TurnComplete: true,
		}, nil)
	}
}
