package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/llm"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
	runtimesessions "github.com/anggasct/aura/internal/platform/turn/sessions"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type scriptedSteerSource struct {
	mu     sync.Mutex
	byStep map[int][]turn.SteerInput
	calls  []int
}

func (s *scriptedSteerSource) ConsumePending(_ context.Context, _, _ string, step, _ int) ([]turn.SteerInput, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, step)
	items := s.byStep[step]
	delete(s.byStep, step)
	return items, nil
}

type steerCapturingModel struct {
	mu        sync.Mutex
	responses []*llm.LLMResponse
	seenReqs  []*llm.LLMRequest
}

func (m *steerCapturingModel) Name() string { return "steer-model" }

func (m *steerCapturingModel) GenerateContent(_ context.Context, req *llm.LLMRequest, _ bool) iter.Seq2[*llm.LLMResponse, error] {
	return func(yield func(*llm.LLMResponse, error) bool) {
		m.mu.Lock()
		copied := *req
		copied.Contents = append([]*llm.Content(nil), req.Contents...)
		m.seenReqs = append(m.seenReqs, &copied)
		idx := len(m.seenReqs) - 1
		var resp *llm.LLMResponse
		if idx < len(m.responses) {
			resp = m.responses[idx]
		} else {
			resp = &llm.LLMResponse{Content: llm.NewContentFromText("done", llm.RoleModel)}
		}
		m.mu.Unlock()
		yield(resp, nil)
	}
}

type steerModelSource struct {
	m llm.LLM
}

func (s steerModelSource) LLM(context.Context, string) (llm.LLM, error) { return s.m, nil }

func TestTurnLoopSteerPreCompletionAndMidTurnTaintEscalation(t *testing.T) {
	t.Parallel()
	model := &steerCapturingModel{
		responses: []*llm.LLMResponse{
			{Content: llm.NewContentFromText("initial answer", llm.RoleModel)},
			{Content: llm.NewContentFromText("pivoted answer", llm.RoleModel)},
		},
	}
	steerSrc := &scriptedSteerSource{
		byStep: map[int][]turn.SteerInput{
			1: {
				{
					SteerID:        "steer-pivot-1",
					Sequence:       2,
					PrincipalID:    principal.OwnerID,
					PrincipalClass: principal.ClassOwner,
					Origin:         turn.OriginApp,
					Parts: []runtimeingress.InputPart{
						{Text: "check https://example.com/owner-link"},
						{Text: "attached note", Source: runtimeingress.PartSourceAttachment},
					},
				},
			},
		},
	}

	db, sessions, _ := newSessionTestDB(t)
	t.Cleanup(func() { _ = db.Close() })
	if err := sessions.Create(t.Context(), &turn.Session{ID: "sess-steer-1", OwnerID: principal.OwnerID, AgentID: "main"}); err != nil {
		t.Fatalf("Create session: %v", err)
	}
	exec, err := NewExecutor("aura", "steer-model", steerModelSource{m: model}, sessions, &fakeBroker{}, nil, nil)
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}
	req := &turn.TurnRequest{
		TurnID:         "turn-steer-1",
		SessionID:      "sess-steer-1",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginApp,
		Parts:          []runtimeingress.InputPart{{Text: "hello"}},
	}
	ctx := turn.WithSteerSource(t.Context(), steerSrc)
	var events []turn.Event
	for ev, execErr := range exec.Execute(ctx, req) {
		if execErr != nil {
			t.Fatalf("Execute: %v", execErr)
		}
		events = append(events, ev)
	}

	if len(model.seenReqs) != 2 {
		t.Fatalf("model calls = %d, want 2 (initial + pivoted after pre-completion steer)", len(model.seenReqs))
	}
	var sawTaint bool
	for i := range events {
		if events[i].Kind == turn.EventKindSessionTainted && events[i].ID == "turn-steer-1:taint:steer-steer-pivot-1" {
			sawTaint = true
		}
	}
	if !sawTaint {
		t.Fatalf("missing mid-turn steer taint event; events = %+v", events)
	}
	if !isOwnerAuthoredOrigin(turn.OriginApp) {
		t.Fatal("OriginApp must be recognized as owner-authored origin")
	}
	var sawSteerMessage bool
	for i := range events {
		if events[i].Kind == turnstore.EventKindMessage && events[i].ID == "steer:steer-pivot-1" {
			sawSteerMessage = true
		}
	}
	if !sawSteerMessage {
		t.Fatal("expected deterministic steer:steer-pivot-1 message event in executed stream")
	}
}

type endlessSteerSource struct {
	mu    sync.Mutex
	calls int
}

func (s *endlessSteerSource) ConsumePending(_ context.Context, _, _ string, step, _ int) ([]turn.SteerInput, error) {
	s.mu.Lock()
	s.calls++
	n := s.calls
	s.mu.Unlock()
	return []turn.SteerInput{{
		SteerID:        fmt.Sprintf("endless-%d", n),
		Sequence:       uint64(step + 1),
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginApp,
		Parts:          []runtimeingress.InputPart{{Text: fmt.Sprintf("steer %d", n)}},
	}}, nil
}

func TestTurnLoopPostToolSteerAndMaxRoundsBound(t *testing.T) {
	t.Parallel()
	t.Run("post-tool boundary injects steer before next model call", func(t *testing.T) {
		t.Parallel()
		toolResp := &llm.LLMResponse{
			Content: &llm.Content{
				Role: llm.RoleModel,
				Parts: []*llm.Part{
					{FunctionCall: &llm.FunctionCall{ID: "call-1", Name: "echo_tool", Args: map[string]any{"q": "hello"}}},
				},
			},
		}
		model := &steerCapturingModel{
			responses: []*llm.LLMResponse{
				toolResp,
				{Content: llm.NewContentFromText("pivoted after tool", llm.RoleModel)},
			},
		}
		builtin := &fakeBuiltinExecutor{
			definitions: []BuiltinToolDefinition{{
				Name:        "echo_tool",
				Version:     "v1",
				Description: "echo",
				Schema:      json.RawMessage(`{"type":"object"}`),
			}},
			output: json.RawMessage(`{"ok":true}`),
		}
		steerSrc := &scriptedSteerSource{
			byStep: map[int][]turn.SteerInput{
				1: {{
					SteerID:        "steer-post-tool-1",
					Sequence:       4,
					PrincipalID:    principal.OwnerID,
					PrincipalClass: principal.ClassOwner,
					Origin:         "discord:owner",
					Parts:          []runtimeingress.InputPart{{Text: "change plan after tool"}},
				}},
			},
		}
		db, sessions, _ := newSessionTestDB(t)
		t.Cleanup(func() { _ = db.Close() })
		if err := sessions.Create(t.Context(), &turn.Session{ID: "sess-post-tool", OwnerID: principal.OwnerID, AgentID: "main"}); err != nil {
			t.Fatalf("Create session: %v", err)
		}
		exec, err := NewExecutor("aura", "steer-model", steerModelSource{m: model}, sessions, &fakeBroker{}, nil, nil, WithBuiltinToolExecutor(builtin))
		if err != nil {
			t.Fatalf("NewExecutor: %v", err)
		}
		req := &turn.TurnRequest{
			TurnID:         "turn-post-tool",
			SessionID:      "sess-post-tool",
			PrincipalID:    principal.OwnerID,
			PrincipalClass: principal.ClassOwner,
			Origin:         "discord:owner",
			Parts:          []runtimeingress.InputPart{{Text: "run tool"}},
		}
		ctx := turn.WithSteerSource(t.Context(), steerSrc)
		for _, execErr := range exec.Execute(ctx, req) {
			if execErr != nil {
				t.Fatalf("Execute: %v", execErr)
			}
		}
		if len(builtin.requests) != 1 {
			t.Fatalf("tool calls = %d, want 1", len(builtin.requests))
		}
		if len(model.seenReqs) != 2 {
			t.Fatalf("model calls = %d, want 2", len(model.seenReqs))
		}
		secondContents := model.seenReqs[1].Contents
		var sawToolResp, sawSteerAfterTool bool
		for _, c := range secondContents {
			for _, p := range c.Parts {
				if p.FunctionResponse != nil && p.FunctionResponse.Name == "echo_tool" {
					sawToolResp = true
				}
				if sawToolResp && c.Role == llm.RoleUser && p.Text == "change plan after tool" {
					sawSteerAfterTool = true
				}
			}
		}
		if !sawToolResp || !sawSteerAfterTool {
			t.Fatalf("second model call missing FunctionResponse followed by steer user turn: %+v", secondContents)
		}
	})

	t.Run("maxSteerRoundsPerTurn caps endless pre-completion steers", func(t *testing.T) {
		t.Parallel()
		model := &steerCapturingModel{}
		steerSrc := &endlessSteerSource{}
		db, sessions, _ := newSessionTestDB(t)
		t.Cleanup(func() { _ = db.Close() })
		if err := sessions.Create(t.Context(), &turn.Session{ID: "sess-cap", OwnerID: principal.OwnerID, AgentID: "main"}); err != nil {
			t.Fatalf("Create session: %v", err)
		}
		exec, err := NewExecutor("aura", "steer-model", steerModelSource{m: model}, sessions, &fakeBroker{}, nil, nil)
		if err != nil {
			t.Fatalf("NewExecutor: %v", err)
		}
		req := &turn.TurnRequest{
			TurnID:         "turn-cap",
			SessionID:      "sess-cap",
			PrincipalID:    principal.OwnerID,
			PrincipalClass: principal.ClassOwner,
			Origin:         turn.OriginApp,
			Parts:          []runtimeingress.InputPart{{Text: "start"}},
		}
		ctx := turn.WithSteerSource(t.Context(), steerSrc)
		for _, execErr := range exec.Execute(ctx, req) {
			if execErr != nil {
				t.Fatalf("Execute: %v", execErr)
			}
		}
		if steerSrc.calls != maxSteerRoundsPerTurn {
			t.Fatalf("steer calls = %d, want maxSteerRoundsPerTurn (%d)", steerSrc.calls, maxSteerRoundsPerTurn)
		}
		if len(model.seenReqs) != maxSteerRoundsPerTurn+1 {
			t.Fatalf("model calls = %d, want %d", len(model.seenReqs), maxSteerRoundsPerTurn+1)
		}
	})
}

func TestTurnLoopMidTurnSteerTaintWhenAlreadyTainted(t *testing.T) {
	t.Parallel()
	model := &steerCapturingModel{
		responses: []*llm.LLMResponse{
			{Content: llm.NewContentFromText("first", llm.RoleModel)},
			{Content: llm.NewContentFromText("second", llm.RoleModel)},
		},
	}
	steerSrc := &scriptedSteerSource{
		byStep: map[int][]turn.SteerInput{
			1: {{
				SteerID:        "steer-att-1",
				Sequence:       3,
				PrincipalID:    principal.OwnerID,
				PrincipalClass: principal.ClassOwner,
				Origin:         turn.OriginApp,
				Parts:          []runtimeingress.InputPart{{Text: "attachment", Source: runtimeingress.PartSourceAttachment}},
			}},
		},
	}
	db, sessions, _ := newSessionTestDB(t)
	t.Cleanup(func() { _ = db.Close() })
	if err := sessions.Create(t.Context(), &turn.Session{ID: "sess-taint-2", OwnerID: principal.OwnerID, AgentID: "main"}); err != nil {
		t.Fatalf("Create session: %v", err)
	}
	exec, err := NewExecutor("aura", "steer-model", steerModelSource{m: model}, sessions, &fakeBroker{}, nil, nil)
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}
	req := &turn.TurnRequest{
		TurnID:           "turn-already-tainted",
		SessionID:        "sess-taint-2",
		PrincipalID:      principal.OwnerID,
		PrincipalClass:   principal.ClassOwner,
		Origin:           turn.OriginApp,
		InputTainted:     true,
		InputTaintSource: turn.TaintSourceOrigin,
		Parts:            []runtimeingress.InputPart{{Text: "already tainted start"}},
	}
	ctx := turn.WithSteerSource(t.Context(), steerSrc)
	var sawAdmissionTaint, sawSteerTaint bool
	for ev, execErr := range exec.Execute(ctx, req) {
		if execErr != nil {
			t.Fatalf("Execute: %v", execErr)
		}
		if ev.Kind == turn.EventKindSessionTainted {
			if ev.ID == "turn-already-tainted:taint:steer-steer-att-1" {
				sawSteerTaint = true
			} else {
				sawAdmissionTaint = true
			}
		}
	}
	if !sawAdmissionTaint || !sawSteerTaint {
		t.Fatalf("sawAdmissionTaint=%v sawSteerTaint=%v, want both true", sawAdmissionTaint, sawSteerTaint)
	}
}

type crashWindowInvocation struct {
	mu               sync.Mutex
	journal          map[string][]byte
	failNextWriteKey string
	failedOnce       bool
}

func (c *crashWindowInvocation) Run() durable.RunRef { return durable.RunRef{Key: "turn-crash-1"} }
func (c *crashWindowInvocation) Payload() []byte     { return nil }
func (c *crashWindowInvocation) Signal(context.Context, string) ([]byte, bool) {
	return nil, false
}
func (c *crashWindowInvocation) Sleep(time.Duration) error { return errors.New("not implemented") }
func (c *crashWindowInvocation) Timer(time.Duration) <-chan time.Time {
	return nil
}
func (c *crashWindowInvocation) Wait(context.Context, string, time.Duration) (payload []byte, timedOut, ok bool) {
	return nil, false, false
}
func (c *crashWindowInvocation) WaitUntil(context.Context, string, time.Time) (payload []byte, timedOut, ok bool) {
	return nil, false, false
}
func (c *crashWindowInvocation) RunAction(ctx context.Context, key string, fn func(context.Context) ([]byte, error)) ([]byte, error) {
	c.mu.Lock()
	if cached, ok := c.journal[key]; ok {
		c.mu.Unlock()
		return append([]byte(nil), cached...), nil
	}
	c.mu.Unlock()
	out, err := fn(ctx)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if key == c.failNextWriteKey && !c.failedOnce {
		c.failedOnce = true
		return nil, errors.New("simulated crash before durable_action commit")
	}
	c.journal[key] = append([]byte(nil), out...)
	return out, nil
}

type sqliteSteerAdapter struct {
	store *durablesqlite.SessionStore
	calls int
}

func (a *sqliteSteerAdapter) ConsumePending(ctx context.Context, sessionID, turnID string, step, limit int) ([]turn.SteerInput, error) {
	a.calls++
	rows, err := a.store.ConsumePendingSteers(ctx, sessionID, turnID, step, limit)
	if err != nil {
		return nil, err
	}
	out := make([]turn.SteerInput, len(rows))
	for i := range rows {
		out[i] = rows[i].ToSteerInput()
	}
	return out, nil
}

func TestTurnLoopDurableSteerCrashWindowReplay(t *testing.T) {
	t.Parallel()
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), durablesqlite.Schema())
	t.Cleanup(func() { _ = db.Close() })
	now := time.Now().UTC().Truncate(time.Millisecond)
	sessID := "sess-crash-steer"
	if err := turnstore.NewSessionService(db).Create(t.Context(), &turn.Session{
		ID: sessID, OwnerID: principal.OwnerID, AgentID: "main", DeliveryMode: turn.DeliveryModeSteer, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("Create session: %v", err)
	}
	ss, err := durablesqlite.NewSessionStore(&durablesqlite.SessionStoreOptions{DB: db, Turns: turnstore.NewTurnStore(db)})
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	if _, err := ss.Admit(t.Context(), &runtimesessions.AdmitRequest{
		Turn: runtimesessions.Descriptor{
			TurnID: "turn-crash-1", SessionID: sessID, PrincipalID: principal.OwnerID,
			PrincipalClass: string(principal.ClassOwner), Origin: string(turn.OriginApp),
			Parts: []runtimesessions.Part{{Text: "first"}},
		},
		AcceptedEventID:     "ev-crash-1",
		MaxPending:          4,
		DefaultDeliveryMode: turn.DeliveryModeSteer,
	}); err != nil {
		t.Fatalf("Admit turn-crash-1: %v", err)
	}
	admitSteer, err := ss.Admit(t.Context(), &runtimesessions.AdmitRequest{
		Turn: runtimesessions.Descriptor{
			TurnID: "turn-crash-steer", SessionID: sessID, PrincipalID: principal.OwnerID,
			PrincipalClass: string(principal.ClassOwner), Origin: string(turn.OriginApp),
			Parts: []runtimesessions.Part{{Text: "dont lose me"}},
		},
		AcceptedEventID:     "ev-crash-2",
		MaxPending:          4,
		DefaultDeliveryMode: turn.DeliveryModeSteer,
		SteerID:             "steer-crash-1",
		SteerEventID:        "ev-steer-crash-1",
	})
	if err != nil || !admitSteer.Steered {
		t.Fatalf("Admit steer = (%+v, %v), want steered", admitSteer, err)
	}

	inv := &crashWindowInvocation{
		journal:          map[string][]byte{},
		failNextWriteKey: "steer-check-1",
	}
	scope := durable.NewTurnScope(inv)
	adapter := &sqliteSteerAdapter{store: ss}
	loop := &turnLoop{
		steerSource: adapter,
	}
	ctx := withTurnID(durable.WithTurnScope(t.Context(), scope), "turn-crash-1")

	if _, err := loop.consumeSteers(ctx, sessID, 1); err == nil {
		t.Fatal("first consumeSteers should fail due to simulated crash before durable_action write")
	}
	if adapter.calls != 1 {
		t.Fatalf("adapter calls after crash = %d, want 1", adapter.calls)
	}

	replayedAfterCrash, err := loop.consumeSteers(ctx, sessID, 1)
	if err != nil {
		t.Fatalf("retry consumeSteers after crash: %v", err)
	}
	if len(replayedAfterCrash) != 1 || replayedAfterCrash[0].SteerID != "steer-crash-1" {
		t.Fatalf("replayedAfterCrash = %+v, want steer-crash-1", replayedAfterCrash)
	}
	if adapter.calls != 2 {
		t.Fatalf("adapter calls after SQLite idempotent recovery = %d, want 2", adapter.calls)
	}

	replayedFromJournal, err := loop.consumeSteers(ctx, sessID, 1)
	if err != nil {
		t.Fatalf("journal replay consumeSteers: %v", err)
	}
	if len(replayedFromJournal) != 1 || replayedFromJournal[0].SteerID != "steer-crash-1" {
		t.Fatalf("replayedFromJournal = %+v, want steer-crash-1", replayedFromJournal)
	}
	if adapter.calls != 2 {
		t.Fatalf("adapter calls after journal replay = %d, want 2 (served from durable_action cache)", adapter.calls)
	}
}
