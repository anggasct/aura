package toolbroker_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/resilience"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type ambiguousTransientErr struct {
	cause error
}

func (e ambiguousTransientErr) Error() string     { return e.cause.Error() }
func (e ambiguousTransientErr) Unwrap() error     { return e.cause }
func (e ambiguousTransientErr) IsAmbiguous() bool { return true }

func rulePtr(r approval.Rule) *approval.Rule { return &r }

func passThroughValidator(raw json.RawMessage) (json.RawMessage, error) { return raw, nil }

func newRetryTestBroker(t *testing.T, clock *durabletest.ManualClock, observer toolbroker.Observer, decider toolbroker.ApprovalDecider, sleeps *[]time.Duration) (*toolbroker.Broker, *effect.Journal) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "retry.db")
	sqlitetest.Seed(t, path, turnstore.Schema(), effect.Schema())
	db, err := sqlite.Open(t.Context(), path, sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	sessions := turnstore.NewSessionService(db)
	for _, sid := range []string{"s1", "s2", "s3", "s4", "s5"} {
		if err := sessions.Create(t.Context(), &turn.Session{
			ID:        sid,
			OwnerID:   principal.OwnerID,
			CreatedAt: clock.Now(),
			UpdatedAt: clock.Now(),
		}); err != nil {
			t.Fatalf("seed session %s: %v", sid, err)
		}
	}
	journal, err := effect.NewJournal(db, effect.Options{Turns: turnstore.NewTurnStore(db), Clock: clock})
	if err != nil {
		t.Fatalf("effect.NewJournal: %v", err)
	}
	effects, err := effect.NewExecutor(journal)
	if err != nil {
		t.Fatalf("effect.NewExecutor: %v", err)
	}
	var sleepMu sync.Mutex
	broker, err := toolbroker.New(&toolbroker.Options{
		Effects:         effects,
		Observer:        observer,
		ApprovalDecider: decider,
		Clock:           clock,
		Retry: toolbroker.RetryConfig{
			Enabled:     true,
			MaxAttempts: 3,
			InitialWait: 200 * time.Millisecond,
			MaxWait:     time.Second,
			Multiplier:  2.0,
			Jitter:      0.25,
			MinBudget:   100 * time.Millisecond,
		},
		RandFloat64: func() float64 { return 0.5 },
		Sleep: func(ctx context.Context, d time.Duration) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			sleepMu.Lock()
			if sleeps != nil {
				*sleeps = append(*sleeps, d)
			}
			sleepMu.Unlock()
			clock.Advance(d)
			return nil
		},
	})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	return broker, journal
}

func TestReadOnlyTransientRetryRecoveryAndExhaustion(t *testing.T) {
	t.Parallel()
	clock := durabletest.NewManualClock(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
	var obs []toolbroker.Observation
	var sleeps []time.Duration
	broker, _ := newRetryTestBroker(t, clock, func(_ context.Context, o toolbroker.Observation) {
		obs = append(obs, o)
	}, nil, &sleeps)

	var calls atomic.Int32
	def := tools.Definition{
		Name:    "web_fetch",
		Version: "v1",
		Schema:  json.RawMessage(`{"type":"object"}`), Validator: passThroughValidator,
	}
	if err := broker.RegisterTool(&def, func(_ context.Context, _ *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
		n := calls.Add(1)
		if n < 3 {
			return toolbroker.ToolResult{
				Class:           toolbroker.ResultExecutionFailed,
				Output:          json.RawMessage(`{"status_code":503}`),
				TransientStatus: 503,
			}, nil
		}
		return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: json.RawMessage(`{"ok":true}`)}, nil
	}, rulePtr(toolbroker.DefaultRule(&def))); err != nil {
		t.Fatalf("RegisterTool: %v", err)
	}

	res, err := broker.Execute(t.Context(), &toolbroker.ToolRequest{
		RequestID:      "r1",
		ToolName:       "web_fetch",
		ToolVersion:    "v1",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginTerminal,
		Trust:          approval.TrustOwnerInput,
		Arguments:      json.RawMessage(`{}`),
		Tainted:        true,
		TaintSource:    "web_fetch",
	})
	if err != nil || res.Class != toolbroker.ResultOK {
		t.Fatalf("Execute = (%+v, %v), want ResultOK", res, err)
	}
	if calls.Load() != 3 {
		t.Fatalf("adapter calls = %d, want 3", calls.Load())
	}
	if len(sleeps) != 2 || sleeps[0] != 200*time.Millisecond || sleeps[1] != 400*time.Millisecond {
		t.Fatalf("sleeps = %v, want [200ms 400ms]", sleeps)
	}
	if len(obs) != 1 || obs[0].RetryAttempts != 2 || obs[0].RetryExhausted || !obs[0].Tainted {
		t.Fatalf("observation = %+v, want RetryAttempts=2 RetryExhausted=false Tainted=true", obs)
	}

	calls.Store(0)
	sleeps = nil
	obs = nil
	def2 := tools.Definition{
		Name:    "fetch_exhaust",
		Version: "v1",
		Schema:  json.RawMessage(`{"type":"object"}`), Validator: passThroughValidator,
	}
	if err := broker.RegisterTool(&def2, func(_ context.Context, _ *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
		calls.Add(1)
		return toolbroker.ToolResult{
			Class:           toolbroker.ResultExecutionFailed,
			Output:          json.RawMessage(`{"status_code":429}`),
			TransientStatus: 429,
		}, nil
	}, rulePtr(toolbroker.DefaultRule(&def2))); err != nil {
		t.Fatalf("RegisterTool exhaust: %v", err)
	}
	res2, err := broker.Execute(t.Context(), &toolbroker.ToolRequest{
		RequestID:      "r2",
		ToolName:       "fetch_exhaust",
		ToolVersion:    "v1",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginTerminal,
		Trust:          approval.TrustOwnerInput,
		Arguments:      json.RawMessage(`{}`),
	})
	if err != nil || res2.Class != toolbroker.ResultExecutionFailed || string(res2.Output) != `{"status_code":429}` {
		t.Fatalf("exhausted Execute = (%+v, %v), want intact 429 ResultExecutionFailed", res2, err)
	}
	if calls.Load() != 3 || len(obs) != 1 || obs[0].RetryAttempts != 2 || !obs[0].RetryExhausted {
		t.Fatalf("exhausted calls=%d obs=%+v", calls.Load(), obs)
	}
}

func TestNonIdempotentAndStateUnknownNeverAutoRetry(t *testing.T) {
	t.Parallel()
	clock := durabletest.NewManualClock(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
	var approvalCalls atomic.Int32
	decider := func(_ context.Context, _ *toolbroker.ApprovalPrompt) (bool, error) {
		approvalCalls.Add(1)
		return true, nil
	}
	broker, journal := newRetryTestBroker(t, clock, nil, decider, nil)

	var nonIdempCalls atomic.Int32
	nonIdempDef := tools.Definition{
		Name:             "send_msg",
		Version:          "v1",
		Effectful:        true,
		IdempotentEffect: false,
		RequiresApproval: true,
		Schema:           json.RawMessage(`{"type":"object"}`), Validator: passThroughValidator,
	}
	if err := broker.RegisterTool(&nonIdempDef, func(_ context.Context, _ *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
		nonIdempCalls.Add(1)
		return toolbroker.ToolResult{}, io.ErrUnexpectedEOF
	}, rulePtr(toolbroker.DefaultRule(&nonIdempDef))); err != nil {
		t.Fatalf("RegisterTool nonIdemp: %v", err)
	}
	if _, err := broker.Execute(t.Context(), &toolbroker.ToolRequest{
		RequestID:      "eff-1",
		SessionID:      "s1",
		TurnID:         "t1",
		EventSequence:  1,
		IdempotencyKey: "k-nonidemp",
		ToolName:       "send_msg",
		ToolVersion:    "v1",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginTerminal,
		Trust:          approval.TrustOwnerInput,
		Arguments:      json.RawMessage(`{}`),
	}); err == nil {
		t.Fatal("expected error from non-idempotent effectful tool")
	}
	if nonIdempCalls.Load() != 1 {
		t.Fatalf("non-idempotent calls = %d, want 1", nonIdempCalls.Load())
	}
	if approvalCalls.Load() != 1 {
		t.Fatalf("approval calls = %d, want 1", approvalCalls.Load())
	}
	intent, found, err := journal.GetByKey(t.Context(), "builtin-tools", "send_msg", "k-nonidemp")
	if err != nil || !found || intent.State != effect.StateUnknown {
		t.Fatalf("non-idempotent intent = (%+v, %v, %v), want StateUnknown", intent, found, err)
	}

	var stateChangeCalls atomic.Int32
	stateChangeDef := tools.Definition{
		Name:          "cancel_wf",
		Version:       "v1",
		StateChanging: true,
		Schema:        json.RawMessage(`{"type":"object"}`), Validator: passThroughValidator,
	}
	if err := broker.RegisterTool(&stateChangeDef, func(_ context.Context, _ *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
		stateChangeCalls.Add(1)
		return toolbroker.ToolResult{}, io.ErrUnexpectedEOF
	}, rulePtr(toolbroker.DefaultRule(&stateChangeDef))); err != nil {
		t.Fatalf("RegisterTool stateChange: %v", err)
	}
	if _, err := broker.Execute(t.Context(), &toolbroker.ToolRequest{
		RequestID:      "sc-1",
		ToolName:       "cancel_wf",
		ToolVersion:    "v1",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginTerminal,
		Trust:          approval.TrustOwnerInput,
		Arguments:      json.RawMessage(`{}`),
	}); err == nil {
		t.Fatal("expected error from state-changing tool")
	}
	if stateChangeCalls.Load() != 1 {
		t.Fatalf("state-changing calls = %d, want 1", stateChangeCalls.Load())
	}

	var idempCalls atomic.Int32
	var seenKeys []string
	idempDef := tools.Definition{
		Name:             "idemp_api",
		Version:          "v1",
		Effectful:        true,
		IdempotentEffect: true,
		RequiresApproval: true,
		Schema:           json.RawMessage(`{"type":"object"}`), Validator: passThroughValidator,
	}
	if err := broker.RegisterTool(&idempDef, func(_ context.Context, req *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
		seenKeys = append(seenKeys, req.IdempotencyKey)
		if idempCalls.Add(1) < 3 {
			return toolbroker.ToolResult{}, io.ErrUnexpectedEOF
		}
		return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: json.RawMessage(`{"created":true}`)}, nil
	}, rulePtr(toolbroker.DefaultRule(&idempDef))); err != nil {
		t.Fatalf("RegisterTool idemp: %v", err)
	}
	approvalCalls.Store(0)
	res, err := broker.Execute(t.Context(), &toolbroker.ToolRequest{
		RequestID:      "eff-idemp-1",
		SessionID:      "s2",
		TurnID:         "t2",
		EventSequence:  1,
		IdempotencyKey: "same-key-42",
		ToolName:       "idemp_api",
		ToolVersion:    "v1",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginTerminal,
		Trust:          approval.TrustOwnerInput,
		Arguments:      json.RawMessage(`{}`),
	})
	if err != nil || res.Class != toolbroker.ResultOK {
		t.Fatalf("idempotent Execute = (%+v, %v), want ResultOK", res, err)
	}
	if idempCalls.Load() != 3 || approvalCalls.Load() != 1 {
		t.Fatalf("idempCalls=%d approvalCalls=%d, want 3 and 1 (never re-prompted)", idempCalls.Load(), approvalCalls.Load())
	}
	for _, k := range seenKeys {
		if k != "same-key-42" {
			t.Fatalf("saw mismatched idempotency key %q", k)
		}
	}

	var ambigCalls atomic.Int32
	ambigDef := tools.Definition{
		Name:             "idemp_ambig",
		Version:          "v1",
		Effectful:        true,
		IdempotentEffect: true,
		Schema:           json.RawMessage(`{"type":"object"}`), Validator: passThroughValidator,
	}
	if err := broker.RegisterTool(&ambigDef, func(_ context.Context, _ *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
		ambigCalls.Add(1)
		return toolbroker.ToolResult{}, ambiguousTransientErr{cause: io.ErrUnexpectedEOF}
	}, rulePtr(toolbroker.DefaultRule(&ambigDef))); err != nil {
		t.Fatalf("RegisterTool ambig: %v", err)
	}
	if _, err := broker.Execute(t.Context(), &toolbroker.ToolRequest{
		RequestID:      "eff-ambig-1",
		SessionID:      "s3",
		TurnID:         "t3",
		EventSequence:  1,
		IdempotencyKey: "k-ambig",
		ToolName:       "idemp_ambig",
		ToolVersion:    "v1",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginTerminal,
		Trust:          approval.TrustOwnerInput,
		Arguments:      json.RawMessage(`{}`),
	}); err == nil {
		t.Fatal("expected error from ambiguous idempotent tool")
	}
	if ambigCalls.Load() != 1 {
		t.Fatalf("ambiguous calls = %d, want 1", ambigCalls.Load())
	}

	var preCommitCalls atomic.Int32
	preCommitDef := tools.Definition{
		Name:      "precommit_tool",
		Version:   "v1",
		Effectful: true,
		Schema:    json.RawMessage(`{"type":"object"}`), Validator: passThroughValidator,
	}
	if err := broker.RegisterTool(&preCommitDef, func(_ context.Context, _ *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
		if preCommitCalls.Add(1) == 1 {
			return toolbroker.ToolResult{}, toolbroker.NotPerformed("connect_reset", io.ErrUnexpectedEOF)
		}
		return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: json.RawMessage(`{"ok":true}`)}, nil
	}, rulePtr(toolbroker.DefaultRule(&preCommitDef))); err != nil {
		t.Fatalf("RegisterTool precommit: %v", err)
	}
	resPC, err := broker.Execute(t.Context(), &toolbroker.ToolRequest{
		RequestID:      "eff-pc-1",
		SessionID:      "s4",
		TurnID:         "t4",
		EventSequence:  1,
		IdempotencyKey: "k-pc",
		ToolName:       "precommit_tool",
		ToolVersion:    "v1",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginTerminal,
		Trust:          approval.TrustOwnerInput,
		Arguments:      json.RawMessage(`{}`),
	})
	if err != nil || resPC.Class != toolbroker.ResultOK || preCommitCalls.Load() != 2 {
		t.Fatalf("precommit transient retry = (%+v, %v, calls=%d), want OK with 2 calls", resPC, err, preCommitCalls.Load())
	}

	var circuitCalls atomic.Int32
	circuitDef := tools.Definition{
		Name:      "circuit_tool",
		Version:   "v1",
		Effectful: true,
		Schema:    json.RawMessage(`{"type":"object"}`), Validator: passThroughValidator,
	}
	if err := broker.RegisterTool(&circuitDef, func(_ context.Context, _ *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
		circuitCalls.Add(1)
		return toolbroker.ToolResult{}, toolbroker.NotPerformed(string(resilience.ErrCircuitOpen), errors.New("circuit open"))
	}, rulePtr(toolbroker.DefaultRule(&circuitDef))); err != nil {
		t.Fatalf("RegisterTool circuit: %v", err)
	}
	if _, err := broker.Execute(t.Context(), &toolbroker.ToolRequest{
		RequestID:      "eff-co-1",
		SessionID:      "s5",
		TurnID:         "t5",
		EventSequence:  1,
		IdempotencyKey: "k-co",
		ToolName:       "circuit_tool",
		ToolVersion:    "v1",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginTerminal,
		Trust:          approval.TrustOwnerInput,
		Arguments:      json.RawMessage(`{}`),
	}); err == nil {
		t.Fatal("expected error from circuit-open tool")
	}
	if circuitCalls.Load() != 1 {
		t.Fatalf("circuit-open calls = %d, want 1", circuitCalls.Load())
	}
	coIntent, coFound, err := journal.GetByKey(t.Context(), "builtin-tools", "circuit_tool", "k-co")
	if err != nil || !coFound || coIntent.State != effect.StateFailed {
		t.Fatalf("circuit-open intent = (%+v, %v, %v), want StateFailed", coIntent, coFound, err)
	}
}
