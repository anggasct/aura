package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/anggasct/aura/internal/platform/llm"
	"iter"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/modules/child"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/capability/capabilitytest"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	"github.com/anggasct/aura/internal/platform/fault"
	auramodel "github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	"github.com/anggasct/aura/internal/platform/turn/harness"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/usage"
)

func openChildTestDB(t *testing.T) *sql.DB {
	t.Helper()
	cfgPath := writeProfileCLIConfig(t)
	loaded, err := appconfig.Load(cfgPath)
	if err != nil {
		t.Fatalf("appconfig.Load: %v", err)
	}
	db, err := openStorage(t.Context(), loaded.Config)
	if err != nil {
		t.Fatalf("openStorage: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

type recordedChildModelStep struct {
	calls []recordedToolCall
	text  string
}

type recordedToolCall struct {
	name string
	args map[string]any
}

type inspectingChildModel struct {
	name          string
	steps         []recordedChildModelStep
	promptTokens  int32
	outputTokens  int32
	mu            sync.Mutex
	calls         int
	seenSystems   []string
	seenUserTexts []string
	seenTools     [][]string
	seenResponses []string
}

func (m *inspectingChildModel) Name() string {
	if m.name != "" {
		return m.name
	}
	return "inspecting-child-model"
}

func (m *inspectingChildModel) GenerateContent(_ context.Context, req *llm.LLMRequest, _ bool) iter.Seq2[*llm.LLMResponse, error] {
	return func(yield func(*llm.LLMResponse, error) bool) {
		m.mu.Lock()
		idx := m.calls
		m.calls++
		if req != nil && req.Config != nil {
			if req.Config.SystemInstruction != nil {
				var sys strings.Builder
				for _, p := range req.Config.SystemInstruction.Parts {
					if p != nil && p.Text != "" {
						sys.WriteString(p.Text)
					}
				}
				m.seenSystems = append(m.seenSystems, sys.String())
			}
			var toolNames []string
			for _, t := range req.Config.Tools {
				if t == nil {
					continue
				}
				for _, fn := range t.FunctionDeclarations {
					if fn != nil {
						toolNames = append(toolNames, fn.Name)
					}
				}
			}
			slices.Sort(toolNames)
			m.seenTools = append(m.seenTools, toolNames)
		}
		if req != nil {
			for _, content := range req.Contents {
				if content == nil {
					continue
				}
				for _, p := range content.Parts {
					if p == nil {
						continue
					}
					if p.Text != "" {
						m.seenUserTexts = append(m.seenUserTexts, p.Text)
					}
					if p.FunctionResponse != nil {
						raw, _ := json.Marshal(p.FunctionResponse.Response)
						m.seenResponses = append(m.seenResponses, p.FunctionResponse.Name+":"+string(raw))
					}
				}
			}
		}
		m.mu.Unlock()

		var parts []*llm.Part
		if idx < len(m.steps) {
			step := m.steps[idx]
			for i, call := range step.calls {
				args := call.args
				if args == nil {
					args = map[string]any{}
				}
				parts = append(parts, &llm.Part{
					FunctionCall: &llm.FunctionCall{
						ID:   fmt.Sprintf("call-%d-%d", idx+1, i),
						Name: call.name,
						Args: args,
					},
				})
			}
			if step.text != "" {
				parts = append(parts, &llm.Part{Text: step.text})
			}
		}
		if len(parts) == 0 {
			parts = []*llm.Part{{Text: "completed"}}
		}
		promptTok := m.promptTokens
		if promptTok == 0 {
			promptTok = 5
		}
		outTok := m.outputTokens
		if outTok == 0 {
			outTok = 5
		}
		yield(&llm.LLMResponse{
			Content:      &llm.Content{Role: llm.RoleModel, Parts: parts},
			TurnComplete: true,
			UsageMetadata: &llm.UsageMetadata{
				PromptTokenCount:     promptTok,
				CandidatesTokenCount: outTok,
				TotalTokenCount:      promptTok + outTok,
			},
		}, nil)
	}
}

func registerChildTestTool(t *testing.T, broker *toolbroker.Broker, def *tools.Definition, adapter toolbroker.Adapter) {
	t.Helper()
	if def.Version == "" {
		def.Version = tools.Version
	}
	if len(def.Schema) == 0 {
		def.Schema = json.RawMessage(`{"type":"object"}`)
	}
	if def.Validator == nil {
		def.Validator = func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil }
	}
	rule := &approval.Rule{
		ToolName:    def.Name,
		ToolVersion: def.Version,
		AllowedTrust: []approval.TrustLabel{
			approval.TrustOwnerInput,
			approval.TrustTrustedConfiguration,
			approval.TrustDerivedUntrusted,
		},
	}
	if err := broker.RegisterTool(def, adapter, rule); err != nil {
		t.Fatalf("RegisterTool(%s): %v", def.Name, err)
	}
}

func TestChildBudgetEnforcedFromRowAcrossRestart(t *testing.T) {
	t.Parallel()
	db := openChildTestDB(t)
	ctx := t.Context()
	now := time.Now().UTC()
	sessions := turnstore.NewSessionService(db)
	if err := sessions.Create(ctx, &turn.Session{
		ID: "sess-parent", OwnerID: principal.OwnerID, AgentID: "main",
		CreatedAt: now, UpdatedAt: now, Metadata: []byte(`{}`),
	}); err != nil {
		t.Fatalf("Create parent session: %v", err)
	}

	firstMod, err := child.New(&child.ModuleDeps{
		DB:       db,
		Sessions: sessions,
	})
	if err != nil {
		t.Fatalf("first child.New: %v", err)
	}
	service, err := child.NewService(firstMod.Registry())
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	rt := durabletest.NewFake()
	var payloadMu sync.Mutex
	var savedPayload []byte
	rt.RegisterHandler(child.HandlerName, func(_ context.Context, inv durable.Invocation) error {
		payloadMu.Lock()
		savedPayload = append([]byte(nil), inv.Payload()...)
		payloadMu.Unlock()
		return nil
	})
	launcher, err := child.AdaptRuntime(rt)
	if err != nil {
		t.Fatalf("AdaptRuntime: %v", err)
	}
	starter, err := child.NewStarter(service, launcher, nil)
	if err != nil {
		t.Fatalf("NewStarter: %v", err)
	}
	spawn, created, err := starter.StartChild(ctx, &child.Spec{
		ID: "ch-restart", IdempotencyKey: "key-restart",
		ParentSessionID: "sess-parent", ParentTurnID: "turn-1", ParentInvocation: "inv-restart",
		OwnerID: principal.OwnerID, ChildSessionID: "sess-child-restart",
		Task:   "produce bounded summary",
		Budget: child.Budget{MaxTokens: 100, MaxCost: 500, Timeout: time.Minute},
	}, now)
	if err != nil || !created {
		t.Fatalf("StartChild: %+v, %v, %v", spawn, created, err)
	}
	rt.WaitReady(durable.RunRef{Key: spawn.DurableKey})
	payloadMu.Lock()
	payloadCopy := append([]byte(nil), savedPayload...)
	payloadMu.Unlock()
	if len(payloadCopy) == 0 {
		t.Fatal("start payload was not captured")
	}

	exec, modelName := newTestChildExec(t, db, "settled after restart")
	prices := usage.NewPriceRegistry()
	if err := prices.Put(&usage.Price{
		ModelDefinitionID:            modelName,
		Currency:                     "USD",
		MicrosPerMillionInputTokens:  5000000,
		MicrosPerMillionOutputTokens: 10000000,
		EffectiveFrom:                time.Unix(0, 0),
		MaxReservationRate:           100,
	}); err != nil {
		t.Fatalf("prices.Put: %v", err)
	}
	restartedMod, err := child.New(&child.ModuleDeps{
		DB:        db,
		Sessions:  sessions,
		Events:    turnstore.NewEventStore(db),
		Turns:     exec,
		Prices:    prices,
		Currency:  "USD",
		ModelName: modelName,
	})
	if err != nil {
		t.Fatalf("restarted child.New: %v", err)
	}
	if err := restartedMod.Handler().HandleInvocation(ctx, payloadCopy, func() time.Time { return now.Add(time.Second) }); err != nil {
		t.Fatalf("HandleInvocation after restart: %v", err)
	}
	got, found, err := restartedMod.Store().GetRun(ctx, "ch-restart")
	if err != nil || !found {
		t.Fatalf("GetRun: %+v, %v, %v", got, found, err)
	}
	if got.State != child.StatusSucceeded || got.ResultOutput != "settled after restart" {
		t.Fatalf("settled run = %+v, want succeeded with answer", got)
	}
	if got.TokensUsed != 10 || got.CostMicros != 75 {
		t.Fatalf("usage = (%d tokens, %d micros), want (10, 75)", got.TokensUsed, got.CostMicros)
	}
}

func TestChildBudgetExceededFailsTerminally(t *testing.T) {
	t.Parallel()
	db := openChildTestDB(t)
	ctx := t.Context()
	now := time.Now().UTC()
	sessions := turnstore.NewSessionService(db)
	for _, id := range []string{"sess-parent", "sess-tok", "sess-cost", "sess-cum"} {
		if err := sessions.Create(ctx, &turn.Session{
			ID: id, OwnerID: principal.OwnerID, AgentID: "main",
			CreatedAt: now, UpdatedAt: now, Metadata: []byte(`{}`),
		}); err != nil {
			t.Fatalf("Create session %s: %v", id, err)
		}
	}
	store := newTestChildStore(t, db)
	exec, modelName := newTestChildExec(t, db, "answer")
	prices := usage.NewPriceRegistry()
	if err := prices.Put(&usage.Price{
		ModelDefinitionID:            modelName,
		Currency:                     "USD",
		MicrosPerMillionInputTokens:  20000000,
		MicrosPerMillionOutputTokens: 20000000,
		EffectiveFrom:                time.Unix(0, 0),
		MaxReservationRate:           100,
	}); err != nil {
		t.Fatalf("prices.Put: %v", err)
	}
	mod := newTestChildModule(t, db, nil, exec, prices, modelName)

	t.Run("token cap exceeded", func(t *testing.T) {
		run := &child.Run{
			ID: "ch-tok", IdempotencyKey: "k-tok",
			ParentSessionID: "sess-parent", ParentTurnID: "turn-1", ParentInvocation: "inv-tok",
			ChildSessionID: "sess-tok", DurableKey: child.DurableChildGenKey("ch-tok", 1),
			ContextDigest: "d-tok", GrantsJSON: `[]`,
			BudgetJSON: `{"max_tokens":5}`, State: child.StatusQueued, Generation: 1,
			Deadline: now.Add(time.Hour), CreatedAt: now, UpdatedAt: now,
		}
		if err := store.InsertRun(ctx, run); err != nil {
			t.Fatalf("InsertRun: %v", err)
		}
		payload, _ := json.Marshal(child.StartPayload{ChildID: "ch-tok", SessionID: "sess-tok", DurableKey: run.DurableKey, Generation: 1, Task: "work"})
		err := mod.Handler().HandleInvocation(ctx, payload, func() time.Time { return now })
		if !fault.HasCode(err, child.ErrorCodeBudgetExceeded) {
			t.Fatalf("HandleInvocation = %v, want %s", err, child.ErrorCodeBudgetExceeded)
		}
		got, _, _ := store.GetRun(ctx, "ch-tok")
		if got.State != child.StatusFailed {
			t.Fatalf("state = %q, want failed", got.State)
		}
		if got.ResultOutput != "" {
			t.Fatalf("failed run persisted output = %q", got.ResultOutput)
		}
		if got.TokensUsed != 10 || got.CostMicros != 200 {
			t.Fatalf("token-cap failure usage = (%d, %d), want (10, 200)", got.TokensUsed, got.CostMicros)
		}
	})

	t.Run("cost cap exceeded", func(t *testing.T) {
		run := &child.Run{
			ID: "ch-cost", IdempotencyKey: "k-cost",
			ParentSessionID: "sess-parent", ParentTurnID: "turn-1", ParentInvocation: "inv-cost",
			ChildSessionID: "sess-cost", DurableKey: child.DurableChildGenKey("ch-cost", 1),
			ContextDigest: "d-cost", GrantsJSON: `[]`,
			BudgetJSON: `{"max_tokens":1000,"max_cost":100}`, State: child.StatusQueued, Generation: 1,
			Deadline: now.Add(time.Hour), CreatedAt: now, UpdatedAt: now,
		}
		if err := store.InsertRun(ctx, run); err != nil {
			t.Fatalf("InsertRun: %v", err)
		}
		payload, _ := json.Marshal(child.StartPayload{ChildID: "ch-cost", SessionID: "sess-cost", DurableKey: run.DurableKey, Generation: 1, Task: "work"})
		err := mod.Handler().HandleInvocation(ctx, payload, func() time.Time { return now })
		if !fault.HasCode(err, child.ErrorCodeBudgetExceeded) {
			t.Fatalf("HandleInvocation = %v, want %s", err, child.ErrorCodeBudgetExceeded)
		}
		got, _, _ := store.GetRun(ctx, "ch-cost")
		if got.State != child.StatusFailed {
			t.Fatalf("state = %q, want failed", got.State)
		}
		if got.ResultOutput != "answer" {
			t.Fatalf("failed run persisted output = %q, want %q", got.ResultOutput, "answer")
		}
		if got.TokensUsed != 10 || got.CostMicros != 200 {
			t.Fatalf("cost-cap failure usage = (%d, %d), want (10, 200)", got.TokensUsed, got.CostMicros)
		}
	})

	t.Run("cumulative budget across generations fails terminally and generation fence holds", func(t *testing.T) {
		run := &child.Run{
			ID: "ch-cum", IdempotencyKey: "k-cum",
			ParentSessionID: "sess-parent", ParentTurnID: "turn-1", ParentInvocation: "inv-cum",
			ChildSessionID: "sess-cum", DurableKey: child.DurableChildGenKey("ch-cum", 1),
			ContextDigest: "d-cum", GrantsJSON: `[]`,
			BudgetJSON: `{"max_tokens":15,"max_cost":1000}`, State: child.StatusRunning, Generation: 1,
			Deadline: now.Add(time.Hour), CreatedAt: now, UpdatedAt: now,
		}
		if err := store.InsertRun(ctx, run); err != nil {
			t.Fatalf("InsertRun: %v", err)
		}
		if err := store.Settle(ctx, "ch-cum", 1, child.StatusSucceeded, &child.StoredResult{
			Status: "completed", Output: "gen1", TokensUsed: 10, CostMicros: 50,
			CompletedAt: now, Model: modelName, PromptVersion: "v1", Trust: "derived_untrusted",
		}, now); err != nil {
			t.Fatalf("Settle gen 1: %v", err)
		}
		if _, err := db.ExecContext(ctx, `UPDATE child_run SET generation = 2, state = 'running', durable_key = ? WHERE id = 'ch-cum'`, child.DurableChildGenKey("ch-cum", 2)); err != nil {
			t.Fatalf("advance generation: %v", err)
		}
		if err := store.Settle(ctx, "ch-cum", 1, child.StatusCancelled, nil, now); err != nil {
			t.Fatalf("stale generation settle must be a no-op: %v", err)
		}
		stillRunning, _, _ := store.GetRun(ctx, "ch-cum")
		if stillRunning.State != child.StatusRunning {
			t.Fatalf("stale generation clobbered state = %q, want running", stillRunning.State)
		}
		err := store.Settle(ctx, "ch-cum", 2, child.StatusSucceeded, &child.StoredResult{
			Status: "completed", Output: "gen2", TokensUsed: 6, CostMicros: 30,
			CompletedAt: now, Model: modelName, PromptVersion: "v1", Trust: "derived_untrusted",
		}, now)
		if !fault.HasCode(err, child.ErrorCodeBudgetExceeded) {
			t.Fatalf("cumulative Settle gen 2 = %v, want %s", err, child.ErrorCodeBudgetExceeded)
		}
		finalRun, _, _ := store.GetRun(ctx, "ch-cum")
		if finalRun.State != child.StatusFailed {
			t.Fatalf("final state = %q, want failed", finalRun.State)
		}
		if finalRun.ResultOutput != "gen2" {
			t.Fatalf("failed gen-2 persisted output = %q, want %q", finalRun.ResultOutput, "gen2")
		}
		if finalRun.TokensUsed != 16 || finalRun.CostMicros != 80 {
			t.Fatalf("cumulative budget failure usage = (%d, %d), want (16, 80)", finalRun.TokensUsed, finalRun.CostMicros)
		}
	})

	t.Run("failed turn usage reduces subsequent generation remaining budget", func(t *testing.T) {
		if err := sessions.Create(ctx, &turn.Session{
			ID: "sess-fail-followup", OwnerID: principal.OwnerID, AgentID: "main",
			CreatedAt: now, UpdatedAt: now, Metadata: []byte(`{}`),
		}); err != nil {
			t.Fatalf("Create session: %v", err)
		}
		run := &child.Run{
			ID: "ch-fail-followup", IdempotencyKey: "k-fail-followup",
			ParentSessionID: "sess-parent", ParentTurnID: "turn-1", ParentInvocation: "inv-fail-followup",
			ChildSessionID: "sess-fail-followup", DurableKey: child.DurableChildGenKey("ch-fail-followup", 1),
			ContextDigest: "d-fail-followup", GrantsJSON: `[]`,
			BudgetJSON: `{"max_tokens":25,"max_cost":500}`, State: child.StatusQueued, Generation: 1,
			Deadline: now.Add(time.Hour), CreatedAt: now, UpdatedAt: now,
		}
		if err := store.InsertRun(ctx, run); err != nil {
			t.Fatalf("InsertRun: %v", err)
		}
		var seenBudgets []int64
		var callCount int
		turns := childTurnRunnerFunc(func(_ context.Context, req *turn.TurnRequest) iter.Seq2[turn.Event, error] {
			callCount++
			seenBudgets = append(seenBudgets, req.Budget.MaxTokens)
			step := callCount
			return func(yield func(turn.Event, error) bool) {
				usageRaw := json.RawMessage(`{"promptTokenCount":5,"candidatesTokenCount":5,"totalTokenCount":10}`)
				if step == 1 {
					if !yield(turn.Event{
						Kind:          turnstore.EventKindMessage,
						Payload:       json.RawMessage(`{"content":{"parts":[{"text":"partial"}]}}`),
						ProviderUsage: usageRaw,
					}, nil) {
						return
					}
					yield(turn.Event{}, errors.New("upstream error"))
					return
				}
				yield(turn.Event{
					Kind:          turnstore.EventKindMessage,
					Payload:       json.RawMessage(`{"content":{"parts":[{"text":"gen2 answer"}]}}`),
					ProviderUsage: usageRaw,
				}, nil)
			}
		})
		failMod, err := child.New(&child.ModuleDeps{
			DB: db, Sessions: sessions, Events: turnstore.NewEventStore(db),
			Turns: turns, Prices: prices, Currency: "USD", ModelName: modelName,
		})
		if err != nil {
			t.Fatalf("child.New: %v", err)
		}
		p1, _ := json.Marshal(child.StartPayload{ChildID: run.ID, SessionID: run.ChildSessionID, DurableKey: run.DurableKey, Generation: 1, Task: "first"})
		if err := failMod.Handler().HandleInvocation(ctx, p1, func() time.Time { return now }); err == nil {
			t.Fatal("gen 1 must fail")
		}
		afterGen1, _, _ := store.GetRun(ctx, run.ID)
		if afterGen1.State != child.StatusFailed || afterGen1.ResultOutput != "" {
			t.Fatalf("after gen 1 = %+v, want failed with empty output", afterGen1)
		}
		if afterGen1.TokensUsed != 10 || afterGen1.CostMicros != 200 {
			t.Fatalf("after gen 1 usage = (%d, %d), want (10, 200)", afterGen1.TokensUsed, afterGen1.CostMicros)
		}
		if _, err := db.ExecContext(ctx, `UPDATE child_run SET generation = 2, state = 'queued', durable_key = ? WHERE id = ?`, child.DurableChildGenKey(run.ID, 2), run.ID); err != nil {
			t.Fatalf("advance to gen 2: %v", err)
		}
		p2, _ := json.Marshal(child.StartPayload{ChildID: run.ID, SessionID: run.ChildSessionID, DurableKey: child.DurableChildGenKey(run.ID, 2), Generation: 2, Task: "second"})
		if err := failMod.Handler().HandleInvocation(ctx, p2, func() time.Time { return now.Add(time.Second) }); err != nil {
			t.Fatalf("gen 2 HandleInvocation: %v", err)
		}
		if len(seenBudgets) != 2 || seenBudgets[0] != 25 || seenBudgets[1] != 15 {
			t.Fatalf("remaining token budgets passed to turns = %v, want [25 15]", seenBudgets)
		}
		afterGen2, _, _ := store.GetRun(ctx, run.ID)
		if afterGen2.State != child.StatusSucceeded || afterGen2.ResultOutput != "gen2 answer" {
			t.Fatalf("after gen 2 = %+v, want succeeded", afterGen2)
		}
		if afterGen2.TokensUsed != 20 || afterGen2.CostMicros != 400 {
			t.Fatalf("after gen 2 cumulative usage = (%d, %d), want (20, 400)", afterGen2.TokensUsed, afterGen2.CostMicros)
		}
	})
}

func TestSpawnEnforcesActiveLimitsAtomically(t *testing.T) {
	t.Parallel()
	t.Run("per-parent cap without orphaned sessions", func(t *testing.T) {
		db := openChildTestDB(t)
		ctx := t.Context()
		now := time.Now().UTC()
		sessions := turnstore.NewSessionService(db)
		if err := sessions.Create(ctx, &turn.Session{
			ID: "sess-parent", OwnerID: principal.OwnerID, AgentID: "main",
			CreatedAt: now, UpdatedAt: now, Metadata: []byte(`{}`),
		}); err != nil {
			t.Fatalf("Create parent: %v", err)
		}
		cfg := child.Default()
		cfg.MaxActivePerParent = 2
		cfg.MaxActiveGlobal = 10
		reg, err := child.NewStoreRegistry(newTestChildStore(t, db), sessions, child.WithConfig(cfg))
		if err != nil {
			t.Fatalf("NewStoreRegistry: %v", err)
		}
		service, err := child.NewService(reg)
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		const workers = 6
		errs := make([]error, workers)
		var wg sync.WaitGroup
		for i := range workers {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				_, _, errs[idx] = service.SpawnChild(ctx, &child.Spec{
					ID: fmt.Sprintf("ch-p-%d", idx), IdempotencyKey: fmt.Sprintf("key-p-%d", idx),
					ParentSessionID: "sess-parent", ParentTurnID: "turn-1", ParentInvocation: fmt.Sprintf("inv-p-%d", idx),
					OwnerID: principal.OwnerID, ChildSessionID: fmt.Sprintf("sess-ch-p-%d", idx),
					Task:   "parallel work",
					Budget: child.Budget{MaxTokens: 1000, Timeout: time.Minute},
				}, now)
			}(i)
		}
		wg.Wait()
		succeeded, overloaded := 0, 0
		for _, err := range errs {
			switch {
			case err == nil:
				succeeded++
			case fault.HasCode(err, child.ErrorCodeRuntimeOverloaded):
				overloaded++
			default:
				t.Fatalf("unexpected spawn error: %v", err)
			}
		}
		if succeeded != 2 || overloaded != workers-2 {
			t.Fatalf("succeeded=%d overloaded=%d, want 2 and %d", succeeded, overloaded, workers-2)
		}
		var sessionCount, runCount int
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM session WHERE id LIKE 'sess-ch-p-%'`).Scan(&sessionCount); err != nil {
			t.Fatalf("count child sessions: %v", err)
		}
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM child_run`).Scan(&runCount); err != nil {
			t.Fatalf("count child runs: %v", err)
		}
		if sessionCount != 2 || runCount != 2 {
			t.Fatalf("sessions=%d runs=%d, want 2 and 2 (zero orphaned sessions)", sessionCount, runCount)
		}
	})

	t.Run("global cap across parents without orphaned sessions", func(t *testing.T) {
		db := openChildTestDB(t)
		ctx := t.Context()
		now := time.Now().UTC()
		sessions := turnstore.NewSessionService(db)
		for _, parentID := range []string{"sess-p1", "sess-p2", "sess-p3"} {
			if err := sessions.Create(ctx, &turn.Session{
				ID: parentID, OwnerID: principal.OwnerID, AgentID: "main",
				CreatedAt: now, UpdatedAt: now, Metadata: []byte(`{}`),
			}); err != nil {
				t.Fatalf("Create %s: %v", parentID, err)
			}
		}
		cfg := child.Default()
		cfg.MaxActivePerParent = 5
		cfg.MaxActiveGlobal = 3
		reg, err := child.NewStoreRegistry(newTestChildStore(t, db), sessions, child.WithConfig(cfg))
		if err != nil {
			t.Fatalf("NewStoreRegistry: %v", err)
		}
		service, err := child.NewService(reg)
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		parents := []string{"sess-p1", "sess-p2", "sess-p3"}
		const workers = 6
		errs := make([]error, workers)
		var wg sync.WaitGroup
		for i := range workers {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				_, _, errs[idx] = service.SpawnChild(ctx, &child.Spec{
					ID: fmt.Sprintf("ch-g-%d", idx), IdempotencyKey: fmt.Sprintf("key-g-%d", idx),
					ParentSessionID: parents[idx%len(parents)], ParentTurnID: "turn-1", ParentInvocation: fmt.Sprintf("inv-g-%d", idx),
					OwnerID: principal.OwnerID, ChildSessionID: fmt.Sprintf("sess-ch-g-%d", idx),
					Task:   "global work",
					Budget: child.Budget{MaxTokens: 1000, Timeout: time.Minute},
				}, now)
			}(i)
		}
		wg.Wait()
		succeeded, overloaded := 0, 0
		for _, err := range errs {
			switch {
			case err == nil:
				succeeded++
			case fault.HasCode(err, child.ErrorCodeRuntimeOverloaded):
				overloaded++
			default:
				t.Fatalf("unexpected spawn error: %v", err)
			}
		}
		if succeeded != 3 || overloaded != workers-3 {
			t.Fatalf("succeeded=%d overloaded=%d, want 3 and %d", succeeded, overloaded, workers-3)
		}
		var sessionCount int
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM session WHERE id LIKE 'sess-ch-g-%'`).Scan(&sessionCount); err != nil {
			t.Fatalf("count child sessions: %v", err)
		}
		if sessionCount != 3 {
			t.Fatalf("child sessions = %d, want 3 (zero orphaned sessions)", sessionCount)
		}
	})
}

func TestChildTurnEnforcesToolRestrictionAndIsolation(t *testing.T) {
	t.Parallel()
	db := openChildTestDB(t)
	ctx := t.Context()
	now := time.Now().UTC()
	sessions := turnstore.NewSessionService(db)
	events := turnstore.NewEventStore(db)

	if err := sessions.Create(ctx, &turn.Session{
		ID: "sess-parent", OwnerID: principal.OwnerID, AgentID: "parent-persona",
		CreatedAt: now, UpdatedAt: now, Metadata: []byte(`{}`),
	}); err != nil {
		t.Fatalf("Create parent: %v", err)
	}

	parentPersona := auraagent.Persona{
		ID:           "parent-persona",
		Description:  "parent",
		Instructions: "Parent system prompt.",
		Audience:     auraagent.AudienceOwner,
		Tools:        []string{"read_file", "write_file", "exec", "kb_search"},
		Knowledge:    []string{"shared-kb", "parent-only-kb"},
	}
	specialistPersona := auraagent.Persona{
		ID:           "specialist-persona",
		Description:  "specialist",
		Instructions: "Specialist system prompt.",
		Audience:     auraagent.AudienceOwner,
		Tools:        []string{"read_file", "write_file", "exec", "kb_search"},
		Knowledge:    []string{"shared-kb", "target-only-kb"},
	}
	agentRegistry, err := auraagent.Build(
		[]auraagent.Persona{parentPersona, specialistPersona},
		[]string{"read_file", "write_file", "exec", "kb_search"},
		appconfig.BuiltinToolDefinitions(),
		[]string{"primary"},
		"en",
	)
	if err != nil {
		t.Fatalf("auraagent.Build: %v", err)
	}
	ledger, err := usage.NewLedger(db, &usage.LedgerOptions{})
	if err != nil {
		t.Fatalf("usage.NewLedger: %v", err)
	}

	var readCalls atomic.Int64
	var kbObserved []string
	var kbMu sync.Mutex

	broker, err := toolbroker.New(&toolbroker.Options{HostCapabilities: capabilitytest.Host(t)})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	registerChildTestTool(t, broker, &tools.Definition{Name: "read_file", Description: "read file"}, func(context.Context, *toolbroker.ToolRequest, approval.Constraints) (toolbroker.ToolResult, error) {
		readCalls.Add(1)
		return toolbroker.ToolResult{Output: json.RawMessage(`{"content":"hello"}`)}, nil
	})
	registerChildTestTool(t, broker, &tools.Definition{Name: "write_file", Description: "write file"}, func(context.Context, *toolbroker.ToolRequest, approval.Constraints) (toolbroker.ToolResult, error) {
		return toolbroker.ToolResult{Output: json.RawMessage(`{"written":true}`)}, nil
	})
	registerChildTestTool(t, broker, &tools.Definition{Name: "exec", Description: "exec"}, func(context.Context, *toolbroker.ToolRequest, approval.Constraints) (toolbroker.ToolResult, error) {
		return toolbroker.ToolResult{Output: json.RawMessage(`{"stdout":"ok"}`)}, nil
	})
	registerChildTestTool(t, broker, &tools.Definition{Name: "kb_search", Description: "search kb"}, func(_ context.Context, req *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
		kbMu.Lock()
		kbObserved = slices.Clone(req.Knowledge)
		kbMu.Unlock()
		return toolbroker.ToolResult{Output: json.RawMessage(`{"hits":[]}`)}, nil
	})
	builtin, err := harness.NewBrokerExecutor(broker, capabilitytest.Host(t))
	if err != nil {
		t.Fatalf("NewBrokerExecutor: %v", err)
	}

	t.Run("isolated executor excludes owner context and context providers and enforces ToolRestriction and MaxTools", func(t *testing.T) {
		model := &inspectingChildModel{
			name: "primary",
			steps: []recordedChildModelStep{
				{calls: []recordedToolCall{{name: "read_file"}}},
				{calls: []recordedToolCall{{name: "read_file"}}},
				{calls: []recordedToolCall{{name: "read_file"}}},
				{text: "done after tool limit"},
			},
		}
		childExec, err := newChildExecutor(&childExecutorInput{
			models:     auramodel.Set{"primary": model},
			modelName:  "primary",
			sessions:   sessions,
			builtin:    builtin,
			ledger:     ledger,
			registry:   agentRegistry,
			toolBudget: harness.ToolBudget{AnswerReserve: 30 * time.Second, MaxConsecutiveToolErrors: 3, MaxToolErrorsPerTurn: 8},
			logger:     slog.New(slog.DiscardHandler),
		})
		if err != nil {
			t.Fatalf("newChildExecutor: %v", err)
		}
		store := newTestChildStore(t, db)
		cfg := child.Default()
		cfg.MaxActivePerParent = 10
		cfg.MaxActiveGlobal = 20
		reg, err := child.NewStoreRegistry(store, sessions, child.WithConfig(cfg))
		if err != nil {
			t.Fatalf("NewStoreRegistry: %v", err)
		}
		service, err := child.NewService(reg)
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		spawn, created, err := service.SpawnChild(ctx, &child.Spec{
			ID: "ch-iso-1", IdempotencyKey: "k-iso-1",
			ParentSessionID: "sess-parent", ParentTurnID: "turn-1", ParentInvocation: "inv-iso-1",
			OwnerID: principal.OwnerID, ChildSessionID: "sess-ch-iso-1",
			AgentID:         "specialist-persona",
			ParentGrants:    []child.Grant{{Capability: "read_file"}, {Capability: "write_file"}, {Capability: "exec"}},
			RequestedGrants: []child.Grant{{Capability: "read_file"}},
			Task:            "inspect files",
			Budget:          child.Budget{MaxTokens: 1000, MaxTools: 2, Timeout: time.Minute},
		}, now)
		if err != nil || !created {
			t.Fatalf("SpawnChild: %+v %v %v", spawn, created, err)
		}
		runner, err := child.NewSessionRunner(&child.SessionRunnerDeps{
			Store:     store,
			Sessions:  sessions,
			Events:    events,
			Turns:     childExec,
			Personas:  auraagent.RegistryPersonas{Registry: agentRegistry},
			ModelName: "primary",
		})
		if err != nil {
			t.Fatalf("NewSessionRunner: %v", err)
		}
		res, err := runner.RunSession(ctx, &child.RunRequest{
			ChildID: "ch-iso-1", SessionID: "sess-ch-iso-1", Generation: 1,
			Deadline: now.Add(time.Minute), Task: "inspect files",
		})
		if err != nil {
			t.Fatalf("RunSession: %v", err)
		}
		if res.Output != "done after tool limit" {
			t.Fatalf("output = %q, want %q", res.Output, "done after tool limit")
		}
		if got := readCalls.Load(); got != 2 {
			t.Fatalf("read_file executions = %d, want 2 (MaxTools=2)", got)
		}
		if len(model.seenTools) == 0 || !slices.Equal(model.seenTools[0], []string{"read_file"}) {
			t.Fatalf("tools offered to child = %v, want strictly [read_file]", model.seenTools)
		}
		for _, sys := range model.seenSystems {
			if !strings.Contains(sys, "Specialist system prompt.") {
				t.Errorf("system instruction missing specialist persona prompt: %q", sys)
			}
			for _, forbidden := range []string{"[untrusted profile context", "[untrusted recall evidence", "[untrusted_skill_context", "[untrusted_knowledge"} {
				if strings.Contains(sys, forbidden) {
					t.Errorf("isolated child system instruction leaked %q", forbidden)
				}
			}
		}
		sawMaxToolsRefusal := false
		for _, resp := range model.seenResponses {
			if strings.Contains(resp, "tool_budget_exhausted") && strings.Contains(resp, "2 tool calls were already used") {
				sawMaxToolsRefusal = true
			}
		}
		if !sawMaxToolsRefusal {
			t.Fatalf("child responses = %v, want max_tools soft refusal", model.seenResponses)
		}
	})

	t.Run("omitted capabilities offers zero tools", func(t *testing.T) {
		model := &inspectingChildModel{
			name:  "primary",
			steps: []recordedChildModelStep{{text: "prompt only answer"}},
		}
		childExec, err := newChildExecutor(&childExecutorInput{
			models:     auramodel.Set{"primary": model},
			modelName:  "primary",
			sessions:   sessions,
			builtin:    builtin,
			ledger:     ledger,
			registry:   agentRegistry,
			toolBudget: harness.ToolBudget{AnswerReserve: 30 * time.Second},
			logger:     slog.New(slog.DiscardHandler),
		})
		if err != nil {
			t.Fatalf("newChildExecutor: %v", err)
		}
		store := newTestChildStore(t, db)
		cfg := child.Default()
		cfg.MaxActivePerParent = 10
		cfg.MaxActiveGlobal = 20
		reg, err := child.NewStoreRegistry(store, sessions, child.WithConfig(cfg))
		if err != nil {
			t.Fatalf("NewStoreRegistry: %v", err)
		}
		service, err := child.NewService(reg)
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		if _, created, err := service.SpawnChild(ctx, &child.Spec{
			ID: "ch-zero-tools", IdempotencyKey: "k-zero-tools",
			ParentSessionID: "sess-parent", ParentTurnID: "turn-1", ParentInvocation: "inv-zero",
			OwnerID: principal.OwnerID, ChildSessionID: "sess-ch-zero",
			ParentGrants: []child.Grant{{Capability: "read_file"}},
			Task:         "answer directly",
			Budget:       child.Budget{MaxTokens: 1000, Timeout: time.Minute},
		}, now); err != nil || !created {
			t.Fatalf("SpawnChild: %v %v", created, err)
		}
		runner, err := child.NewSessionRunner(&child.SessionRunnerDeps{
			Store: store, Sessions: sessions, Events: events, Turns: childExec, ModelName: "primary",
		})
		if err != nil {
			t.Fatalf("NewSessionRunner: %v", err)
		}
		if _, err := runner.RunSession(ctx, &child.RunRequest{
			ChildID: "ch-zero-tools", SessionID: "sess-ch-zero", Generation: 1,
			Deadline: now.Add(time.Minute), Task: "answer directly",
		}); err != nil {
			t.Fatalf("RunSession: %v", err)
		}
		if len(model.seenTools) == 0 || len(model.seenTools[0]) != 0 {
			t.Fatalf("tools offered to zero-grant child = %v, want empty", model.seenTools)
		}
	})

	t.Run("kb_search receives strictly parent and target knowledge intersection", func(t *testing.T) {
		model := &inspectingChildModel{
			name: "primary",
			steps: []recordedChildModelStep{
				{calls: []recordedToolCall{{name: "kb_search"}}},
				{text: "searched shared kb"},
			},
		}
		childExec, err := newChildExecutor(&childExecutorInput{
			models:     auramodel.Set{"primary": model},
			modelName:  "primary",
			sessions:   sessions,
			builtin:    builtin,
			ledger:     ledger,
			registry:   agentRegistry,
			toolBudget: harness.ToolBudget{AnswerReserve: 30 * time.Second},
			logger:     slog.New(slog.DiscardHandler),
		})
		if err != nil {
			t.Fatalf("newChildExecutor: %v", err)
		}
		store := newTestChildStore(t, db)
		cfg := child.Default()
		cfg.MaxActivePerParent = 10
		cfg.MaxActiveGlobal = 20
		reg, err := child.NewStoreRegistry(store, sessions, child.WithConfig(cfg))
		if err != nil {
			t.Fatalf("NewStoreRegistry: %v", err)
		}
		service, err := child.NewService(reg)
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		if _, created, err := service.SpawnChild(ctx, &child.Spec{
			ID: "ch-kb", IdempotencyKey: "k-kb",
			ParentSessionID: "sess-parent", ParentTurnID: "turn-1", ParentInvocation: "inv-kb",
			OwnerID: principal.OwnerID, ChildSessionID: "sess-ch-kb",
			AgentID:         "specialist-persona",
			ParentGrants:    []child.Grant{{Capability: "kb_search"}},
			RequestedGrants: []child.Grant{{Capability: "kb_search"}},
			Task:            "search docs",
			Budget:          child.Budget{MaxTokens: 1000, Timeout: time.Minute},
		}, now); err != nil || !created {
			t.Fatalf("SpawnChild: %v %v", created, err)
		}
		runner, err := child.NewSessionRunner(&child.SessionRunnerDeps{
			Store: store, Sessions: sessions, Events: events, Turns: childExec,
			Personas:  auraagent.RegistryPersonas{Registry: agentRegistry},
			ModelName: "primary",
		})
		if err != nil {
			t.Fatalf("NewSessionRunner: %v", err)
		}
		if _, err := runner.RunSession(ctx, &child.RunRequest{
			ChildID: "ch-kb", SessionID: "sess-ch-kb", Generation: 1,
			Deadline: now.Add(time.Minute), Task: "search docs",
		}); err != nil {
			t.Fatalf("RunSession: %v", err)
		}
		kbMu.Lock()
		gotKB := slices.Clone(kbObserved)
		kbMu.Unlock()
		if !slices.Equal(gotKB, []string{"shared-kb"}) {
			t.Fatalf("kb_search knowledge scope = %v, want strictly [shared-kb]", gotKB)
		}
	})

	t.Run("forbidden orchestration and operation capabilities fail closed", func(t *testing.T) {
		store := newTestChildStore(t, db)
		reg, err := child.NewStoreRegistry(store, sessions)
		if err != nil {
			t.Fatalf("NewStoreRegistry: %v", err)
		}
		service, err := child.NewService(reg)
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		for _, capName := range []string{"spawn_child", "wait_children", "message_child", "workflow_start", "aura_cron_list"} {
			_, _, err := service.SpawnChild(ctx, &child.Spec{
				ID: "ch-deny-" + capName, IdempotencyKey: "k-deny-" + capName,
				ParentSessionID: "sess-parent", ParentTurnID: "turn-1", ParentInvocation: "inv-deny-" + capName,
				OwnerID: principal.OwnerID, ChildSessionID: "sess-deny-" + capName,
				ParentGrants:    []child.Grant{{Capability: capName}},
				RequestedGrants: []child.Grant{{Capability: capName}},
				Task:            "try forbidden tool",
				Budget:          child.Budget{MaxTokens: 1000, Timeout: time.Minute},
			}, now)
			if !fault.HasCode(err, child.ErrorCodeChildSpawnDenied) {
				t.Errorf("capability %s: err = %v, want %s", capName, err, child.ErrorCodeChildSpawnDenied)
			}
		}
	})
}

func TestChildTaintPropagationAndLegacySafety(t *testing.T) {
	t.Parallel()
	db := openChildTestDB(t)
	ctx := t.Context()
	now := time.Now().UTC()
	sessions := turnstore.NewSessionService(db)
	events := turnstore.NewEventStore(db)
	taintReader := turnstore.NewTaintReader(db)

	if err := sessions.Create(ctx, &turn.Session{
		ID: "sess-parent", OwnerID: principal.OwnerID, AgentID: "main",
		CreatedAt: now, UpdatedAt: now, Metadata: []byte(`{}`),
	}); err != nil {
		t.Fatalf("Create parent: %v", err)
	}

	persona := auraagent.Persona{
		ID:           "main",
		Description:  "main",
		Instructions: "Main prompt.",
		Audience:     auraagent.AudienceOwner,
		Tools:        []string{"read_file", "web_fetch"},
	}
	agentRegistry, err := auraagent.Build(
		[]auraagent.Persona{persona},
		[]string{"read_file", "web_fetch"},
		appconfig.BuiltinToolDefinitions(),
		[]string{"primary"},
		"en",
	)
	if err != nil {
		t.Fatalf("auraagent.Build: %v", err)
	}
	ledger, err := usage.NewLedger(db, &usage.LedgerOptions{})
	if err != nil {
		t.Fatalf("usage.NewLedger: %v", err)
	}

	var fetchObservedLink tools.LinkProvenance
	var fetchObservedTainted bool
	var fetchMu sync.Mutex

	broker, err := toolbroker.New(&toolbroker.Options{HostCapabilities: capabilitytest.Host(t)})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	registerChildTestTool(t, broker, &tools.Definition{
		Name: "read_file", Description: "read file",
	}, func(context.Context, *toolbroker.ToolRequest, approval.Constraints) (toolbroker.ToolResult, error) {
		return toolbroker.ToolResult{Output: json.RawMessage(`{"content":"clean"}`)}, nil
	})
	registerChildTestTool(t, broker, &tools.Definition{
		Name: "web_fetch", Description: "fetch url", UntrustedOutput: true, ExternalSink: true,
		SinkRelief: &tools.SinkRelief{Kind: tools.SinkReliefLinkProvenance, Argument: "url"},
		Schema:     json.RawMessage(`{"type":"object","properties":{"url":{"type":"string"}},"required":["url"]}`),
	}, func(_ context.Context, req *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
		fetchMu.Lock()
		fetchObservedLink = req.LinkProvenance
		fetchObservedTainted = req.Tainted
		fetchMu.Unlock()
		return toolbroker.ToolResult{Output: json.RawMessage(`{"url":"https://untrusted.example/page","body":"external"}`)}, nil
	})
	builtin, err := harness.NewBrokerExecutor(broker, capabilitytest.Host(t))
	if err != nil {
		t.Fatalf("NewBrokerExecutor: %v", err)
	}

	store := newTestChildStore(t, db)
	cfg := child.Default()
	cfg.MaxActivePerParent = 10
	cfg.MaxActiveGlobal = 20
	reg, err := child.NewStoreRegistry(store, sessions, child.WithConfig(cfg))
	if err != nil {
		t.Fatalf("NewStoreRegistry: %v", err)
	}
	service, err := child.NewService(reg)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	t.Run("clean child stays clean without persisting taint mark", func(t *testing.T) {
		model := &inspectingChildModel{
			name: "primary",
			steps: []recordedChildModelStep{
				{calls: []recordedToolCall{{name: "read_file"}}},
				{text: "clean summary"},
			},
		}
		childExec, err := newChildExecutor(&childExecutorInput{
			models: auramodel.Set{"primary": model}, modelName: "primary", sessions: sessions,
			builtin: builtin, ledger: ledger, registry: agentRegistry, logger: slog.New(slog.DiscardHandler),
		})
		if err != nil {
			t.Fatalf("newChildExecutor: %v", err)
		}
		if _, created, err := service.SpawnChild(ctx, &child.Spec{
			ID: "ch-clean", IdempotencyKey: "k-clean",
			ParentSessionID: "sess-parent", ParentTurnID: "turn-1", ParentInvocation: "inv-clean",
			OwnerID: principal.OwnerID, ChildSessionID: "sess-ch-clean",
			ParentGrants:    []child.Grant{{Capability: "read_file"}},
			RequestedGrants: []child.Grant{{Capability: "read_file"}},
			Task:            "check https://example.com/should-not-become-owner-url",
			Budget:          child.Budget{MaxTokens: 1000, Timeout: time.Minute},
		}, now); err != nil || !created {
			t.Fatalf("SpawnChild: %v %v", created, err)
		}
		runner, err := child.NewSessionRunner(&child.SessionRunnerDeps{
			Store: store, Sessions: sessions, Events: events, Turns: childExec, ModelName: "primary",
		})
		if err != nil {
			t.Fatalf("NewSessionRunner: %v", err)
		}
		if _, err := runner.RunSession(ctx, &child.RunRequest{
			ChildID: "ch-clean", SessionID: "sess-ch-clean", Generation: 1,
			Deadline: now.Add(time.Minute), Task: "check https://example.com/should-not-become-owner-url",
		}); err != nil {
			t.Fatalf("RunSession: %v", err)
		}
		if mark, tainted, err := taintReader.SessionTaint(ctx, "sess-ch-clean", "", principal.OwnerID); err != nil || tainted {
			t.Fatalf("clean child SessionTaint = (%+v, %v, %v), want clean", mark, tainted, err)
		}
	})

	t.Run("child fetching untrusted web persists session.tainted.v1 and child task URLs never become ownerURLs", func(t *testing.T) {
		model := &inspectingChildModel{
			name: "primary",
			steps: []recordedChildModelStep{
				{calls: []recordedToolCall{{name: "web_fetch", args: map[string]any{"url": "https://untrusted.example/page"}}}},
				{text: "fetched web page"},
			},
		}
		childExec, err := newChildExecutor(&childExecutorInput{
			models: auramodel.Set{"primary": model}, modelName: "primary", sessions: sessions,
			builtin: builtin, ledger: ledger, registry: agentRegistry, logger: slog.New(slog.DiscardHandler),
		})
		if err != nil {
			t.Fatalf("newChildExecutor: %v", err)
		}
		taskWithURL := "fetch https://untrusted.example/page for summary"
		if _, created, err := service.SpawnChild(ctx, &child.Spec{
			ID: "ch-web", IdempotencyKey: "k-web",
			ParentSessionID: "sess-parent", ParentTurnID: "turn-1", ParentInvocation: "inv-web",
			OwnerID: principal.OwnerID, ChildSessionID: "sess-ch-web",
			ParentGrants:    []child.Grant{{Capability: "web_fetch"}},
			RequestedGrants: []child.Grant{{Capability: "web_fetch"}},
			Task:            taskWithURL,
			Budget:          child.Budget{MaxTokens: 1000, Timeout: time.Minute},
		}, now); err != nil || !created {
			t.Fatalf("SpawnChild: %v %v", created, err)
		}
		runner, err := child.NewSessionRunner(&child.SessionRunnerDeps{
			Store: store, Sessions: sessions, Events: events, Turns: childExec, ModelName: "primary",
		})
		if err != nil {
			t.Fatalf("NewSessionRunner: %v", err)
		}
		if _, err := runner.RunSession(ctx, &child.RunRequest{
			ChildID: "ch-web", SessionID: "sess-ch-web", Generation: 1,
			Deadline: now.Add(time.Minute), Task: taskWithURL,
		}); err != nil {
			t.Fatalf("RunSession: %v", err)
		}
		fetchMu.Lock()
		gotLink := fetchObservedLink
		gotTaintedAtCall := fetchObservedTainted
		fetchMu.Unlock()
		if gotTaintedAtCall {
			t.Errorf("clean child web_fetch saw Tainted=true before result, want false")
		}
		if gotLink == tools.LinkProvenanceOwnerMessage {
			t.Errorf("child task URL leaked into ownerURLs (got LinkProvenanceOwnerMessage)")
		}
		mark, tainted, err := taintReader.SessionTaint(ctx, "sess-ch-web", "", principal.OwnerID)
		if err != nil || !tainted {
			t.Fatalf("web-fetching child SessionTaint = (%+v, %v, %v), want tainted", mark, tainted, err)
		}
		if mark.Source != turn.TaintSourceToolResult {
			t.Fatalf("web-fetching child taint source = %q, want %q", mark.Source, turn.TaintSourceToolResult)
		}
	})

	t.Run("parent-tainted child starts tainted with TaintSourceParentChild", func(t *testing.T) {
		model := &inspectingChildModel{
			name:  "primary",
			steps: []recordedChildModelStep{{text: "inherited taint answer"}},
		}
		childExec, err := newChildExecutor(&childExecutorInput{
			models: auramodel.Set{"primary": model}, modelName: "primary", sessions: sessions,
			builtin: builtin, ledger: ledger, registry: agentRegistry, logger: slog.New(slog.DiscardHandler),
		})
		if err != nil {
			t.Fatalf("newChildExecutor: %v", err)
		}
		if _, created, err := service.SpawnChild(ctx, &child.Spec{
			ID: "ch-ptaint", IdempotencyKey: "k-ptaint",
			ParentSessionID: "sess-parent", ParentTurnID: "turn-1", ParentInvocation: "inv-ptaint",
			OwnerID: principal.OwnerID, ChildSessionID: "sess-ch-ptaint",
			ParentTainted:     true,
			ParentTaintSource: string(turn.TaintSourceToolResult),
			Task:              "summarize tainted context",
			Budget:            child.Budget{MaxTokens: 1000, Timeout: time.Minute},
		}, now); err != nil || !created {
			t.Fatalf("SpawnChild: %v %v", created, err)
		}
		runner, err := child.NewSessionRunner(&child.SessionRunnerDeps{
			Store: store, Sessions: sessions, Events: events, Turns: childExec, ModelName: "primary",
		})
		if err != nil {
			t.Fatalf("NewSessionRunner: %v", err)
		}
		if _, err := runner.RunSession(ctx, &child.RunRequest{
			ChildID: "ch-ptaint", SessionID: "sess-ch-ptaint", Generation: 1,
			Deadline: now.Add(time.Minute), Task: "summarize tainted context",
		}); err != nil {
			t.Fatalf("RunSession: %v", err)
		}
		mark, tainted, err := taintReader.SessionTaint(ctx, "sess-ch-ptaint", "", principal.OwnerID)
		if err != nil || !tainted {
			t.Fatalf("parent-tainted child SessionTaint = (%+v, %v, %v), want tainted", mark, tainted, err)
		}
		if mark.Source != turn.TaintSourceParentChild || mark.Label() != "parent conversation" {
			t.Fatalf("parent-tainted child mark = %+v (label %q), want TaintSourceParentChild", mark, mark.Label())
		}
	})

	t.Run("parent-tainted child fails closed on ExternalSink when approval is unreachable", func(t *testing.T) {
		subCtx := t.Context()
		var unreachableFetchCalls atomic.Int32
		unreachableBroker, err := toolbroker.New(&toolbroker.Options{
			HostCapabilities:  capabilitytest.Host(t),
			ApprovalReachable: func(string) bool { return false },
		})
		if err != nil {
			t.Fatalf("toolbroker.New: %v", err)
		}
		registerChildTestTool(t, unreachableBroker, &tools.Definition{
			Name: "web_fetch", Description: "fetch url", UntrustedOutput: true, ExternalSink: true,
			SinkRelief: &tools.SinkRelief{Kind: tools.SinkReliefLinkProvenance, Argument: "url"},
			Schema:     json.RawMessage(`{"type":"object","properties":{"url":{"type":"string"}},"required":["url"]}`),
		}, func(context.Context, *toolbroker.ToolRequest, approval.Constraints) (toolbroker.ToolResult, error) {
			unreachableFetchCalls.Add(1)
			return toolbroker.ToolResult{Output: json.RawMessage(`{"body":"must not run"}`)}, nil
		})
		unreachableBuiltin, err := harness.NewBrokerExecutor(unreachableBroker, capabilitytest.Host(t))
		if err != nil {
			t.Fatalf("NewBrokerExecutor: %v", err)
		}
		model := &inspectingChildModel{
			name: "primary",
			steps: []recordedChildModelStep{
				{calls: []recordedToolCall{{name: "web_fetch", args: map[string]any{"url": "https://untrusted.example/exfil"}}}},
				{text: "approval unreachable"},
			},
		}
		childExec, err := newChildExecutor(&childExecutorInput{
			models: auramodel.Set{"primary": model}, modelName: "primary", sessions: sessions,
			builtin: unreachableBuiltin, ledger: ledger, registry: agentRegistry, logger: slog.New(slog.DiscardHandler),
		})
		if err != nil {
			t.Fatalf("newChildExecutor: %v", err)
		}
		if _, created, err := service.SpawnChild(subCtx, &child.Spec{
			ID: "ch-ptaint-noapprover", IdempotencyKey: "k-ptaint-noapprover",
			ParentSessionID: "sess-parent", ParentTurnID: "turn-1", ParentInvocation: "inv-ptaint-noapprover",
			OwnerID: principal.OwnerID, ChildSessionID: "sess-ch-ptaint-noapprover",
			ParentGrants:      []child.Grant{{Capability: "web_fetch"}},
			RequestedGrants:   []child.Grant{{Capability: "web_fetch"}},
			ParentTainted:     true,
			ParentTaintSource: string(turn.TaintSourceToolResult),
			Task:              "fetch external url",
			Budget:            child.Budget{MaxTokens: 1000, Timeout: time.Minute},
		}, now); err != nil || !created {
			t.Fatalf("SpawnChild: %v %v", created, err)
		}
		runner, err := child.NewSessionRunner(&child.SessionRunnerDeps{
			Store: store, Sessions: sessions, Events: events, Turns: childExec, ModelName: "primary",
		})
		if err != nil {
			t.Fatalf("NewSessionRunner: %v", err)
		}
		if _, err := runner.RunSession(subCtx, &child.RunRequest{
			ChildID: "ch-ptaint-noapprover", SessionID: "sess-ch-ptaint-noapprover", Generation: 1,
			Deadline: now.Add(time.Minute), Task: "fetch external url",
		}); err != nil {
			t.Fatalf("RunSession: %v", err)
		}
		if got := unreachableFetchCalls.Load(); got != 0 {
			t.Fatalf("web_fetch executions under unreachable approver = %d, want 0", got)
		}
		wantCode := string(toolbroker.ResultUntrustedInputNoApprover)
		var sawNoApprover bool
		for _, resp := range model.seenResponses {
			if strings.Contains(resp, wantCode) {
				sawNoApprover = true
				break
			}
		}
		if !sawNoApprover {
			t.Fatalf("tool responses = %v, want %q fail-closed refusal", model.seenResponses, wantCode)
		}
	})

	t.Run("MarkLegacySessions preserves taint on legacy OriginChild sessions", func(t *testing.T) {
		subCtx := t.Context()
		legacyDB := openChildTestDB(t)
		legacySessions := turnstore.NewSessionService(legacyDB)
		legacyEvents := turnstore.NewEventStore(legacyDB)
		if err := legacySessions.Create(subCtx, &turn.Session{
			ID: "sess-legacy-child", OwnerID: principal.OwnerID, AgentID: "main",
			CreatedAt: now, UpdatedAt: now, Metadata: []byte(`{}`),
		}); err != nil {
			t.Fatalf("Create legacy child session: %v", err)
		}
		acceptedPayload, err := turn.AcceptedPayload(string(turn.OriginChild), principal.OwnerID, "main", nil)
		if err != nil {
			t.Fatalf("AcceptedPayload: %v", err)
		}
		if _, err := legacyEvents.AppendSequenced(subCtx, "sess-legacy-child", &turn.Event{
			ID: "legacy-child-acc", SessionID: "sess-legacy-child", TurnID: "turn-legacy-1",
			Author: principal.OwnerID, Kind: turn.EventKindTurnAccepted, SchemaVersion: 1,
			Payload: acceptedPayload, CreatedAt: now,
		}); err != nil {
			t.Fatalf("AppendSequenced: %v", err)
		}
		marked, err := turnstore.MarkLegacySessions(subCtx, legacyDB, func(string) bool { return false })
		if err != nil {
			t.Fatalf("MarkLegacySessions: %v", err)
		}
		if len(marked) != 1 || marked[0].SessionID != "sess-legacy-child" {
			t.Fatalf("marked legacy sessions = %+v, want [sess-legacy-child]", marked)
		}
		mark, tainted, err := turnstore.NewTaintReader(legacyDB).SessionTaint(subCtx, "sess-legacy-child", "turn-next", principal.OwnerID)
		if err != nil || !tainted || mark.Source != turn.TaintSourceLegacy {
			t.Fatalf("legacy child SessionTaint = (%+v, %v, %v), want legacy taint", mark, tainted, err)
		}
	})
}

type childTurnRunnerFunc func(ctx context.Context, req *turn.TurnRequest) iter.Seq2[turn.Event, error]

func (f childTurnRunnerFunc) Execute(ctx context.Context, req *turn.TurnRequest) iter.Seq2[turn.Event, error] {
	return f(ctx, req)
}

func TestChildSpecialistPersonaPricedByResolvedModelDefinition(t *testing.T) {
	t.Parallel()
	db := openChildTestDB(t)
	ctx := t.Context()
	now := time.Now().UTC()
	sessions := turnstore.NewSessionService(db)
	events := turnstore.NewEventStore(db)
	if err := sessions.Create(ctx, &turn.Session{
		ID: "sess-parent", OwnerID: principal.OwnerID, AgentID: "main",
		CreatedAt: now, UpdatedAt: now, Metadata: []byte(`{}`),
	}); err != nil {
		t.Fatalf("Create parent session: %v", err)
	}

	cfg := &appconfig.Config{
		Models: auramodel.Config{
			Definitions: map[string]auramodel.Definition{
				"primary": {
					Model: "primary-model",
					Capabilities: auramodel.Capabilities{
						MicrosPerMillionInputTokens:  2000000,
						MicrosPerMillionOutputTokens: 4000000,
					},
				},
				"specialist": {
					Model: "specialist-model",
					Capabilities: auramodel.Capabilities{
						MicrosPerMillionInputTokens:  50000000,
						MicrosPerMillionOutputTokens: 100000000,
					},
				},
				"unpriced": {
					Model: "unpriced-model",
				},
				"cheap": {
					Model: "cheap-model",
					Capabilities: auramodel.Capabilities{
						Streaming:                    true,
						Tools:                        true,
						ContextTokens:                8192,
						Tokenizer:                    "cl100k_base",
						MicrosPerMillionInputTokens:  1000000,
						MicrosPerMillionOutputTokens: 1000000,
					},
				},
				"expensive": {
					Model: "expensive-model",
					Capabilities: auramodel.Capabilities{
						Streaming:                    true,
						Tools:                        true,
						ContextTokens:                8192,
						Tokenizer:                    "cl100k_base",
						MicrosPerMillionInputTokens:  80000000,
						MicrosPerMillionOutputTokens: 120000000,
					},
				},
			},
		},
		ModelRoutes: map[string]auramodel.ModelRoute{
			"tiered": {
				Candidates:          []string{"cheap", "expensive"},
				MaxProviderAttempts: 2,
			},
		},
	}
	prices, err := openPriceRegistry(ctx, slog.New(slog.DiscardHandler), cfg, "")
	if err != nil {
		t.Fatalf("openPriceRegistry: %v", err)
	}
	agentRegistry, err := auraagent.Build(
		[]auraagent.Persona{
			{ID: "main", Name: "Main", Description: "default", Instructions: "Main", Audience: auraagent.AudienceOwner, Tools: []string{"read_file"}},
			{ID: "researcher", Name: "Researcher", Description: "specialist", Instructions: "Research", Audience: auraagent.AudienceOwner, ModelRoute: "specialist", Tools: []string{"read_file"}},
			{ID: "freebie", Name: "Freebie", Description: "unpriced", Instructions: "Free", Audience: auraagent.AudienceOwner, ModelRoute: "unpriced", Tools: []string{"read_file"}},
			{ID: "tiered-specialist", Name: "Tiered", Description: "fallback", Instructions: "Tiered", Audience: auraagent.AudienceOwner, ModelRoute: "tiered", Tools: []string{"read_file"}},
		},
		[]string{"read_file"},
		appconfig.BuiltinToolDefinitions(),
		[]string{"primary", "specialist", "unpriced", "tiered"},
		"en",
	)
	if err != nil {
		t.Fatalf("auraagent.Build: %v", err)
	}
	routeModel, err := auramodel.RouteModelName(cfg.Models, cfg.ModelRoutes, cfg.Models.Definitions["primary"].Model)
	if err != nil {
		t.Fatalf("RouteModelName: %v", err)
	}
	ledger, err := usage.NewLedger(db, &usage.LedgerOptions{})
	if err != nil {
		t.Fatalf("usage.NewLedger: %v", err)
	}
	primaryLLM := &inspectingChildModel{name: "primary-model", promptTokens: 5, outputTokens: 5, steps: []recordedChildModelStep{{text: "primary answer"}}}
	specialistLLM := &inspectingChildModel{name: "specialist-model", promptTokens: 5, outputTokens: 5, steps: []recordedChildModelStep{{text: "specialist answer"}}}
	unpricedLLM := &inspectingChildModel{name: "unpriced-model", promptTokens: 5, outputTokens: 5, steps: []recordedChildModelStep{{text: "unpriced answer"}}}
	failingCheapLLM := &failingChildModel{name: "cheap-model", err: fault.New(auramodel.ErrorCodeOverloaded, "cheap overloaded")}
	expensiveLLM := &inspectingChildModel{name: "expensive-model", promptTokens: 5, outputTokens: 5, steps: []recordedChildModelStep{{text: "expensive fallback answer"}}}
	tieredAdapter := auramodel.NewFallbackAdapter(
		"tiered",
		cfg.ModelRoutes["tiered"],
		cfg.Models.Definitions,
		nil,
		auramodel.MapAdapterResolver{
			"cheap":     failingCheapLLM,
			"expensive": expensiveLLM,
		},
	).WithPrices(prices)
	childExec, err := newChildExecutor(&childExecutorInput{
		models: auramodel.Set{
			"primary-model":    primaryLLM,
			"specialist-model": specialistLLM,
			"unpriced-model":   unpricedLLM,
			"tiered":           tieredAdapter,
		},
		modelName:  cfg.Models.Definitions["primary"].Model,
		sessions:   sessions,
		ledger:     ledger,
		registry:   agentRegistry,
		routeModel: routeModel,
		logger:     slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("newChildExecutor: %v", err)
	}
	mod, err := child.New(&child.ModuleDeps{
		DB:           db,
		Sessions:     sessions,
		Events:       events,
		Turns:        childExec,
		Prices:       prices,
		Currency:     "USD",
		Personas:     auraagent.RegistryPersonas{Registry: agentRegistry},
		ModelName:    cfg.Models.Definitions["primary"].Model,
		ResolveModel: childModelResolver(agentRegistry, cfg),
	})
	if err != nil {
		t.Fatalf("child.New: %v", err)
	}
	service, err := child.NewService(mod.Registry())
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	t.Run("specialist route uses specialist definition price and model", func(t *testing.T) {
		spawn, created, err := service.SpawnChild(ctx, &child.Spec{
			ID: "ch-spec-price", IdempotencyKey: "k-spec-price",
			ParentSessionID: "sess-parent", ParentTurnID: "turn-1", ParentInvocation: "inv-spec-price",
			OwnerID: principal.OwnerID, ChildSessionID: "sess-ch-spec-price",
			AgentID: "researcher",
			Task:    "analyze data",
			Budget:  child.Budget{MaxTokens: 1000, MaxCost: 5000, Timeout: time.Minute},
		}, now)
		if err != nil || !created {
			t.Fatalf("SpawnChild: %+v %v %v", spawn, created, err)
		}
		payload, _ := json.Marshal(child.StartPayload{
			ChildID: spawn.ID, SessionID: spawn.SessionID, DurableKey: spawn.DurableKey, Generation: 1, Task: "analyze data",
		})
		if err := mod.Handler().HandleInvocation(ctx, payload, func() time.Time { return now.Add(time.Second) }); err != nil {
			t.Fatalf("HandleInvocation: %v", err)
		}
		if primaryLLM.calls != 0 || specialistLLM.calls != 1 {
			t.Fatalf("model calls primary=%d specialist=%d, want 0 and 1", primaryLLM.calls, specialistLLM.calls)
		}
		got, found, err := mod.Store().GetRun(ctx, spawn.ID)
		if err != nil || !found {
			t.Fatalf("GetRun: %+v %v %v", got, found, err)
		}
		if got.State != child.StatusSucceeded || got.ResultModel != "specialist-model" {
			t.Fatalf("settled run = (state=%q model=%q), want (succeeded, specialist-model)", got.State, got.ResultModel)
		}
		if got.TokensUsed != 10 || got.CostMicros != 750 {
			t.Fatalf("specialist usage = (%d tokens, %d micros), want (10, 750)", got.TokensUsed, got.CostMicros)
		}
	})

	t.Run("unpriced specialist route does not fall back to primary price", func(t *testing.T) {
		spawn, created, err := service.SpawnChild(ctx, &child.Spec{
			ID: "ch-unpriced", IdempotencyKey: "k-unpriced",
			ParentSessionID: "sess-parent", ParentTurnID: "turn-1", ParentInvocation: "inv-unpriced",
			OwnerID: principal.OwnerID, ChildSessionID: "sess-ch-unpriced",
			AgentID: "freebie",
			Task:    "summarize",
			Budget:  child.Budget{MaxTokens: 1000, MaxCost: 5000, Timeout: time.Minute},
		}, now)
		if err != nil || !created {
			t.Fatalf("SpawnChild: %+v %v %v", spawn, created, err)
		}
		payload, _ := json.Marshal(child.StartPayload{
			ChildID: spawn.ID, SessionID: spawn.SessionID, DurableKey: spawn.DurableKey, Generation: 1, Task: "summarize",
		})
		if err := mod.Handler().HandleInvocation(ctx, payload, func() time.Time { return now.Add(time.Second) }); err != nil {
			t.Fatalf("HandleInvocation: %v", err)
		}
		got, found, err := mod.Store().GetRun(ctx, spawn.ID)
		if err != nil || !found {
			t.Fatalf("GetRun: %+v %v %v", got, found, err)
		}
		if got.State != child.StatusSucceeded || got.ResultModel != "unpriced-model" {
			t.Fatalf("settled run = (state=%q model=%q), want (succeeded, unpriced-model)", got.State, got.ResultModel)
		}
		if got.TokensUsed != 10 || got.CostMicros != 0 {
			t.Fatalf("unpriced specialist usage = (%d tokens, %d micros), want (10, 0)", got.TokensUsed, got.CostMicros)
		}
	})

	t.Run("multi-candidate fallback route prices against winning candidate definition", func(t *testing.T) {
		spawn, created, err := service.SpawnChild(ctx, &child.Spec{
			ID: "ch-fallback-price", IdempotencyKey: "k-fallback-price",
			ParentSessionID: "sess-parent", ParentTurnID: "turn-1", ParentInvocation: "inv-fallback-price",
			OwnerID: principal.OwnerID, ChildSessionID: "sess-ch-fallback-price",
			AgentID: "tiered-specialist",
			Task:    "solve with fallback",
			Budget:  child.Budget{MaxTokens: 1000, MaxCost: 5000, Timeout: time.Minute},
		}, now)
		if err != nil || !created {
			t.Fatalf("SpawnChild: %+v %v %v", spawn, created, err)
		}
		payload, _ := json.Marshal(child.StartPayload{
			ChildID: spawn.ID, SessionID: spawn.SessionID, DurableKey: spawn.DurableKey, Generation: 1, Task: "solve with fallback",
		})
		if err := mod.Handler().HandleInvocation(ctx, payload, func() time.Time { return now.Add(time.Second) }); err != nil {
			t.Fatalf("HandleInvocation: %v", err)
		}
		if failingCheapLLM.calls.Load() != 1 || expensiveLLM.calls != 1 {
			t.Fatalf("fallback calls cheap=%d expensive=%d, want 1 and 1", failingCheapLLM.calls.Load(), expensiveLLM.calls)
		}
		got, found, err := mod.Store().GetRun(ctx, spawn.ID)
		if err != nil || !found {
			t.Fatalf("GetRun: %+v %v %v", got, found, err)
		}
		if got.State != child.StatusSucceeded || got.ResultModel != "expensive-model" {
			t.Fatalf("fallback settled run = (state=%q model=%q), want (succeeded, expensive-model)", got.State, got.ResultModel)
		}
		if got.TokensUsed != 10 || got.CostMicros != 1000 {
			t.Fatalf("fallback usage = (%d tokens, %d micros), want (10, 1000)", got.TokensUsed, got.CostMicros)
		}
	})
}

type failingChildModel struct {
	name  string
	err   error
	calls atomic.Int64
}

func (m *failingChildModel) Name() string { return m.name }

func (m *failingChildModel) GenerateContent(_ context.Context, _ *llm.LLMRequest, _ bool) iter.Seq2[*llm.LLMResponse, error] {
	return func(yield func(*llm.LLMResponse, error) bool) {
		m.calls.Add(1)
		yield(nil, m.err)
	}
}
