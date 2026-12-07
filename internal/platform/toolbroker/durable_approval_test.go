package toolbroker

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/capability/capabilitytest"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/toolcall"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type testDurableBridge struct {
	mu           sync.Mutex
	store        *durablesqlite.ApprovalCardStore
	openCalls    int
	emitted      []DurableApprovalOpenResult
	expired      []string
	cancelled    []string
	lastPrompt   *ApprovalPrompt
	approvalTTL  time.Duration
	reachable    bool
	openedSignal chan DurableApprovalOpenResult
}

func (b *testDurableBridge) Reachable(string, turn.Origin, json.RawMessage, *turn.DelegationContext) bool {
	return b.reachable
}

func (b *testDurableBridge) FullViewLimit(string, turn.Origin, json.RawMessage, *turn.DelegationContext) int {
	return tools.ApprovalFullViewLimit
}

func (b *testDurableBridge) ApprovalTimeout(string) time.Duration {
	if b.approvalTTL > 0 {
		return b.approvalTTL
	}
	return 30 * time.Minute
}

func (b *testDurableBridge) OpenCard(ctx context.Context, req *DurableApprovalOpenRequest) (DurableApprovalOpenResult, error) {
	b.mu.Lock()
	b.openCalls++
	p := *req.Prompt
	b.lastPrompt = &p
	b.mu.Unlock()

	if existing, found, err := b.store.GetCardByApprovalID(ctx, req.ApprovalID); err == nil && found {
		return DurableApprovalOpenResult{
			TokenID:    existing.TokenID,
			ApprovalID: existing.ApprovalID,
			SignalName: existing.SignalName,
			OpenedAt:   existing.CreatedAt,
			ExpiresAt:  existing.ExpiresAt,
		}, nil
	}
	tokenID := "tok" + strings.Repeat("a", 23)
	if len(b.emitted) > 0 {
		tokenID = "tok" + strings.Repeat("b", 23)
	}
	card := &durable.ApprovalCard{
		TokenID:         tokenID,
		ApprovalID:      req.ApprovalID,
		RunKey:          req.RunKey,
		SignalName:      req.SignalName,
		SessionID:       req.Prompt.SessionID,
		TurnID:          req.Prompt.TurnID,
		ToolName:        req.Prompt.ToolName,
		ToolVersion:     req.Prompt.ToolVersion,
		ArgumentsDigest: req.Prompt.ArgumentsDigest,
		PreviewDigest:   req.Prompt.PreviewDigest,
		Requester:       req.Prompt.PrincipalID,
		RequesterClass:  string(req.RequesterClass),
		PersonaID:       req.AgentID,
		Channel:         durable.ApprovalChannelHTTP,
		DeliveryClosed:  true,
		CardText:        req.Prompt.Arguments,
		ReasonCode:      req.Prompt.ReasonCode,
		TaintSource:     req.Prompt.TaintSource,
		StandingAllowed: req.Prompt.StandingGrantAllowed,
		ScopedGrantKey:  req.Prompt.ScopedGrantKey,
		State:           durable.ApprovalCardStatePending,
		CreatedAt:       req.OpenedAt,
		ExpiresAt:       req.ExpiresAt,
	}
	if err := b.store.CreateCard(ctx, card); err != nil {
		return DurableApprovalOpenResult{}, err
	}
	res := DurableApprovalOpenResult{
		TokenID:    tokenID,
		ApprovalID: req.ApprovalID,
		SignalName: req.SignalName,
		OpenedAt:   req.OpenedAt,
		ExpiresAt:  req.ExpiresAt,
	}
	return res, nil
}

func (b *testDurableBridge) ExpireCard(ctx context.Context, tokenID string, now time.Time) error {
	b.mu.Lock()
	b.expired = append(b.expired, tokenID)
	b.mu.Unlock()
	_, _, err := b.store.TransitionCardTerminal(ctx, tokenID, durable.ApprovalCardStateExpired, now)
	return err
}

func (b *testDurableBridge) CancelCard(ctx context.Context, tokenID string, now time.Time) error {
	b.mu.Lock()
	b.cancelled = append(b.cancelled, tokenID)
	b.mu.Unlock()
	_, _, err := b.store.TransitionCardTerminal(ctx, tokenID, durable.ApprovalCardStateCancelled, now)
	return err
}

func (b *testDurableBridge) EmitApprovalRequired(_ context.Context, _ *DurableApprovalOpenRequest, open *DurableApprovalOpenResult) error {
	b.mu.Lock()
	b.emitted = append(b.emitted, *open)
	ch := b.openedSignal
	b.mu.Unlock()
	if ch != nil {
		select {
		case ch <- *open:
		default:
		}
	}
	return nil
}

func newDurableApprovalTestDB(t *testing.T, clock durable.Clock) (*durablesqlite.Runtime, *durablesqlite.ApprovalCardStore, *durablesqlite.ApprovalResolver) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "durable-appr.db")
	sqlitetest.Seed(t, path, turnstore.Schema(), durablesqlite.Schema(), effect.Schema())
	db, err := dbsqlite.Open(t.Context(), path, dbsqlite.Options{})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	rt, err := durablesqlite.New(&durablesqlite.Options{
		DB:           db,
		Logger:       slog.New(slog.DiscardHandler),
		Clock:        clock,
		PollInterval: 5 * time.Millisecond,
		StopGrace:    2 * time.Second,
	})
	if err != nil {
		t.Fatalf("durable.New: %v", err)
	}
	store := durablesqlite.NewApprovalCardStore(db)
	resolver := durablesqlite.NewApprovalResolver(db, rt, clock, nil, nil, nil)
	return rt, store, resolver
}

func TestDurableApprovalBridgeLongWaitRefreshesDeadlinesAndExecutesOnce(t *testing.T) {
	start := time.Now().UTC()
	clock := durabletest.NewManualClock(start)
	rt, store, resolver := newDurableApprovalTestDB(t, clock)

	bridge := &testDurableBridge{
		store:        store,
		reachable:    true,
		approvalTTL:  30 * time.Minute,
		openedSignal: make(chan DurableApprovalOpenResult, 1),
	}
	broker, err := New(&Options{
		HostCapabilities: capabilitytest.Host(t),
		Clock:            clock,
		DurableApprovals: bridge,
	})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}

	var toolRuns atomic.Int32
	def := tools.Definition{
		Name:    "deploy",
		Version: tools.Version,
		Schema:  json.RawMessage(`{"type":"object","properties":{"env":{"type":"string"}},"required":["env"],"additionalProperties":false}`),
		Validator: func(raw json.RawMessage) (json.RawMessage, error) {
			return raw, nil
		},
	}
	rule := DefaultRule(&def)
	rule.RequiresApproval = true
	rule.Constraints.Timeout = time.Minute
	rule.Constraints.MaxOutputBytes = 4096
	if err := broker.RegisterTool(&def, func(_ context.Context, req *ToolRequest, _ approval.Constraints) (ToolResult, error) {
		toolRuns.Add(1)
		if !req.Deadline.After(clock.Now()) {
			t.Errorf("tool req.Deadline %v was not refreshed past post-wait clock %v", req.Deadline, clock.Now())
		}
		return ToolResult{Output: json.RawMessage(`{"deployed":true}`)}, nil
	}, &rule); err != nil {
		t.Fatalf("RegisterTool: %v", err)
	}

	rt.RegisterHandler("turn", func(ctx context.Context, inv durable.Invocation) error {
		scope := durable.NewTurnScope(inv)
		execCtx, ctrl := turn.NewDeadlineController(ctx, &turn.DeadlineControllerOptions{
			StartedAt:     start,
			TurnTimeout:   5 * time.Minute,
			AnswerReserve: 30 * time.Second,
			Clock:         clock.Now,
		})
		defer ctrl.Close()

		execCtx = durable.WithTurnScope(execCtx, scope)
		batch := toolcall.NewBatch(1, 1)
		slot := batch.Slot(0)
		slot.TaintRecorded()
		defer slot.Close()
		execCtx = toolcall.With(execCtx, slot)
		res, execErr := broker.Execute(execCtx, &ToolRequest{
			RequestID:      "req-1",
			TurnID:         "turn-long-wait",
			SessionID:      "sess-1",
			PrincipalID:    principal.OwnerID,
			PrincipalClass: principal.ClassOwner,
			AgentID:        "main",
			Origin:         turn.Origin("discord:main"),
			ReplyContext:   json.RawMessage(`{"route":"http"}`),
			ToolName:       def.Name,
			ToolVersion:    def.Version,
			Arguments:      json.RawMessage(`{"env":"prod"}`),
			Trust:          approval.TrustOwnerInput,
			Deadline:       ctrl.CurrentSoftDeadline(),
			IdempotencyKey: "idem-deploy-1",
		})
		if execErr != nil {
			t.Errorf("broker.Execute failed: %v", execErr)
			return execErr
		}
		if res.Class != ResultOK {
			t.Errorf("result class = %s, want ok", res.Class)
		}
		return nil
	})

	hostCtx, cancelHost := context.WithCancel(t.Context())
	hostDone := make(chan error, 1)
	go func() { hostDone <- rt.Run(hostCtx) }()
	defer func() {
		cancelHost()
		<-hostDone
	}()

	ref, err := rt.Start(t.Context(), durable.StartRequest{Handler: "turn", Key: "turn-long-wait", Payload: []byte(`{}`)})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	open := <-bridge.openedSignal
	clock.Advance(10 * time.Minute)
	if _, err := resolver.Resolve(t.Context(), &durable.ResolveApprovalCardRequest{
		TokenID:         open.TokenID,
		Action:          durable.ApprovalActionApprove,
		ArgumentsDigest: bridge.lastPrompt.ArgumentsDigest,
		CheckDigest:     true,
		ResolvedBy:      principal.OwnerID,
	}); err != nil {
		t.Fatalf("Resolve: %v", err)
	}

	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	for {
		st, stErr := rt.Status(t.Context(), ref)
		if stErr == nil && st.State != durable.RunRunning {
			if st.State != durable.RunSucceeded {
				t.Fatalf("run state = %s (%s), want succeeded", st.State, st.Detail)
			}
			break
		}
		select {
		case <-deadline.C:
			t.Fatal("timed out waiting for durable turn to complete")
		case <-time.After(10 * time.Millisecond):
		}
	}

	if toolRuns.Load() != 1 {
		t.Fatalf("toolRuns = %d, want 1", toolRuns.Load())
	}
	bridge.mu.Lock()
	opens := bridge.openCalls
	emitted := len(bridge.emitted)
	bridge.mu.Unlock()
	if opens != 1 || emitted != 1 {
		t.Fatalf("opens=%d emitted=%d, want 1 and 1", opens, emitted)
	}
}

func TestDurableApprovalBridgeFailsClosedOnSensitiveArguments(t *testing.T) {
	start := time.Now().UTC()
	clock := durabletest.NewManualClock(start)
	rt, store, _ := newDurableApprovalTestDB(t, clock)

	bridge := &testDurableBridge{store: store, reachable: true}
	broker, err := New(&Options{
		HostCapabilities: capabilitytest.Host(t),
		Clock:            clock,
		Secrets:          []string{"super-secret-api-token-999999"},
		DurableApprovals: bridge,
	})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}

	def := tools.Definition{
		Name:    "deploy",
		Version: tools.Version,
		Schema:  json.RawMessage(`{"type":"object","properties":{"note":{"type":"string"}},"required":["note"],"additionalProperties":false}`),
		Validator: func(raw json.RawMessage) (json.RawMessage, error) {
			return raw, nil
		},
	}
	rule := DefaultRule(&def)
	rule.RequiresApproval = true
	if err := broker.RegisterTool(&def, func(_ context.Context, _ *ToolRequest, _ approval.Constraints) (ToolResult, error) {
		return ToolResult{Output: json.RawMessage(`{}`)}, nil
	}, &rule); err != nil {
		t.Fatalf("RegisterTool: %v", err)
	}

	fake := durabletest.NewFake().WithClock(clock)
	var gotErr error
	done := make(chan struct{})
	fake.RegisterHandler("turn", func(ctx context.Context, inv durable.Invocation) error {
		defer close(done)
		scope := durable.NewTurnScope(inv)
		execCtx := durable.WithTurnScope(ctx, scope)
		slot := toolcall.NewBatch(1, 1).Slot(0)
		slot.TaintRecorded()
		defer slot.Close()
		execCtx = toolcall.With(execCtx, slot)
		_, gotErr = broker.Execute(execCtx, &ToolRequest{
			RequestID:      "req-secret",
			TurnID:         "turn-secret",
			SessionID:      "sess-1",
			PrincipalID:    principal.OwnerID,
			PrincipalClass: principal.ClassOwner,
			AgentID:        "main",
			Origin:         turn.Origin("discord:main"),
			ToolName:       def.Name,
			ToolVersion:    def.Version,
			Arguments:      json.RawMessage(`{"note":"ghp_1234567890abcdef1234567890abcdef1234"}`),
			Trust:          approval.TrustOwnerInput,
			Deadline:       start.Add(5 * time.Minute),
			IdempotencyKey: "idem-secret",
		})
		return nil
	})
	if _, err := fake.Start(t.Context(), durable.StartRequest{Handler: "turn", Key: "turn-secret", Payload: []byte(`{}`)}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	<-done
	if !fault.HasCode(gotErr, ResultPolicyDenied) {
		t.Fatalf("gotErr = %v, want %s", gotErr, ResultPolicyDenied)
	}
	if bridge.openCalls != 0 {
		t.Fatalf("openCalls = %d, want 0 when sensitive text detected", bridge.openCalls)
	}
	_ = rt
}

func TestDurableApprovalBridgeBatchGrantComputesDigestAndForbidsStanding(t *testing.T) {
	start := time.Now().UTC()
	clock := durabletest.NewManualClock(start)
	rt, store, resolver := newDurableApprovalTestDB(t, clock)

	bridge := &testDurableBridge{
		store:        store,
		reachable:    true,
		openedSignal: make(chan DurableApprovalOpenResult, 1),
	}
	broker, err := New(&Options{
		HostCapabilities: capabilitytest.Host(t),
		Clock:            clock,
		Tainted:          TaintedLimits{Fetches: 5, Queries: 5},
		DurableApprovals: bridge,
	})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}

	def := tools.Definition{
		Name:                 "web_fetch",
		Version:              tools.Version,
		ExternalSink:         true,
		RequiredCapabilities: []string{"public-web"},
		Schema:               json.RawMessage(`{"type":"object","properties":{"url":{"type":"string"}},"required":["url"],"additionalProperties":false}`),
		SinkRelief:           &tools.SinkRelief{Kind: tools.SinkReliefLinkProvenance, Argument: "url"},
		Validator:            func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil },
	}
	rule := DefaultRule(&def)
	if err := broker.RegisterTool(&def, func(_ context.Context, _ *ToolRequest, _ approval.Constraints) (ToolResult, error) {
		return ToolResult{Output: json.RawMessage(`{"ok":true}`)}, nil
	}, &rule); err != nil {
		t.Fatalf("RegisterTool: %v", err)
	}

	rt.RegisterHandler("turn", func(ctx context.Context, inv durable.Invocation) error {
		scope := durable.NewTurnScope(inv)
		execCtx, ctrl := turn.NewDeadlineController(ctx, &turn.DeadlineControllerOptions{
			StartedAt:     start,
			TurnTimeout:   5 * time.Minute,
			AnswerReserve: 30 * time.Second,
			Clock:         clock.Now,
		})
		defer ctrl.Close()
		execCtx = durable.WithTurnScope(execCtx, scope)
		slot := toolcall.NewBatch(1, 1).Slot(0)
		slot.TaintRecorded()
		defer slot.Close()
		execCtx = toolcall.With(execCtx, slot)
		res, execErr := broker.Execute(execCtx, &ToolRequest{
			RequestID:      "req-batch",
			TurnID:         "turn-batch",
			SessionID:      "sess-1",
			PrincipalID:    principal.OwnerID,
			PrincipalClass: principal.ClassOwner,
			AgentID:        "main",
			Origin:         turn.Origin("discord:main"),
			ToolName:       def.Name,
			ToolVersion:    def.Version,
			Arguments:      json.RawMessage(`{"url":"https://docs.example/a"}`),
			Trust:          approval.TrustDerivedUntrusted,
			Tainted:        true,
			TaintSource:    "knowledge",
			LinkProvenance: tools.LinkProvenanceSearchResult,
			ResultBatch: &tools.ResultBatch{
				CallID:  "batch-1",
				Queries: []string{"go docs"},
				URLs:    []string{"https://docs.example/a"},
			},
			Deadline:       ctrl.CurrentSoftDeadline(),
			IdempotencyKey: "idem-batch-1",
		})
		if execErr != nil {
			t.Errorf("broker.Execute failed: %v", execErr)
			return execErr
		}
		if res.Class != ResultOK {
			t.Errorf("result class = %s, want ok", res.Class)
		}
		return nil
	})

	hostCtx, cancelHost := context.WithCancel(t.Context())
	hostDone := make(chan error, 1)
	go func() { hostDone <- rt.Run(hostCtx) }()
	defer func() {
		cancelHost()
		<-hostDone
	}()

	ref, err := rt.Start(t.Context(), durable.StartRequest{Handler: "turn", Key: "turn-batch", Payload: []byte(`{}`)})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	open := <-bridge.openedSignal

	bridge.mu.Lock()
	prompt := *bridge.lastPrompt
	bridge.mu.Unlock()
	if len(prompt.ArgumentsDigest) != 64 || prompt.StandingGrantAllowed || prompt.ScopedGrantKey != "" {
		t.Fatalf("batch prompt = %+v, want 64-hex digest, standing=false, scoped=''", prompt)
	}

	if _, err := resolver.Resolve(t.Context(), &durable.ResolveApprovalCardRequest{
		TokenID:         open.TokenID,
		Action:          durable.ApprovalActionApprove,
		ArgumentsDigest: prompt.ArgumentsDigest,
		CheckDigest:     true,
		ResolvedBy:      principal.OwnerID,
	}); err != nil {
		t.Fatalf("Resolve batch: %v", err)
	}

	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	for {
		st, stErr := rt.Status(t.Context(), ref)
		if stErr == nil && st.State != durable.RunRunning {
			if st.State != durable.RunSucceeded {
				t.Fatalf("run state = %s (%s), want succeeded", st.State, st.Detail)
			}
			break
		}
		select {
		case <-deadline.C:
			t.Fatal("timed out waiting for batch turn")
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func TestDurableApprovalBridgePreemptionPreservesCardVsRealCancelCancelsCard(t *testing.T) {
	runCase := func(t *testing.T, cause error, wantCancelCalls int, wantState string) {
		t.Helper()
		start := time.Now().UTC()
		clock := durabletest.NewManualClock(start)
		rt, store, _ := newDurableApprovalTestDB(t, clock)
		rt.DeclareHandlers("turn")
		if _, err := rt.Start(t.Context(), durable.StartRequest{Handler: "turn", Key: "turn-cancel", Payload: []byte(`{}`)}); err != nil {
			t.Fatalf("seed durable_run: %v", err)
		}
		bridge := &testDurableBridge{
			store:        store,
			reachable:    true,
			approvalTTL:  30 * time.Minute,
			openedSignal: make(chan DurableApprovalOpenResult, 1),
		}
		broker, err := New(&Options{
			HostCapabilities: capabilitytest.Host(t),
			Clock:            clock,
			DurableApprovals: bridge,
		})
		if err != nil {
			t.Fatalf("toolbroker.New: %v", err)
		}
		def := tools.Definition{
			Name:    "deploy",
			Version: tools.Version,
			Schema:  json.RawMessage(`{"type":"object","properties":{"env":{"type":"string"}},"required":["env"],"additionalProperties":false}`),
			Validator: func(raw json.RawMessage) (json.RawMessage, error) {
				return raw, nil
			},
		}
		rule := DefaultRule(&def)
		rule.RequiresApproval = true
		if err := broker.RegisterTool(&def, func(_ context.Context, _ *ToolRequest, _ approval.Constraints) (ToolResult, error) {
			return ToolResult{Output: json.RawMessage(`{}`)}, nil
		}, &rule); err != nil {
			t.Fatalf("RegisterTool: %v", err)
		}

		fake := durabletest.NewFake().WithClock(clock)
		invCtx, cancelInv := context.WithCancelCause(t.Context())
		errCh := make(chan error, 1)
		fake.RegisterHandler("turn", func(_ context.Context, inv durable.Invocation) error {
			scope := durable.NewTurnScope(inv)
			execCtx, ctrl := turn.NewDeadlineController(invCtx, &turn.DeadlineControllerOptions{
				StartedAt:     start,
				TurnTimeout:   5 * time.Minute,
				AnswerReserve: 30 * time.Second,
				Clock:         clock.Now,
			})
			defer ctrl.Close()
			execCtx = durable.WithTurnScope(execCtx, scope)
			slot := toolcall.NewBatch(1, 1).Slot(0)
			slot.TaintRecorded()
			defer slot.Close()
			execCtx = toolcall.With(execCtx, slot)
			_, execErr := broker.Execute(execCtx, &ToolRequest{
				RequestID:      "req-cancel",
				TurnID:         "turn-cancel",
				SessionID:      "sess-1",
				PrincipalID:    principal.OwnerID,
				PrincipalClass: principal.ClassOwner,
				AgentID:        "main",
				Origin:         turn.Origin("discord:main"),
				ToolName:       def.Name,
				ToolVersion:    def.Version,
				Arguments:      json.RawMessage(`{"env":"prod"}`),
				Trust:          approval.TrustOwnerInput,
				Deadline:       ctrl.CurrentSoftDeadline(),
				IdempotencyKey: "idem-cancel",
			})
			errCh <- execErr
			return nil
		})
		if _, err := fake.Start(t.Context(), durable.StartRequest{Handler: "turn", Key: "turn-cancel", Payload: []byte(`{}`)}); err != nil {
			t.Fatalf("Start: %v", err)
		}
		open := <-bridge.openedSignal
		cancelInv(cause)
		gotErr := <-errCh
		if cause != nil && !fault.HasCode(gotErr, ResultDeadlineExceeded) && !errors.Is(gotErr, cause) {
			if !strings.Contains(gotErr.Error(), cause.Error()) {
				t.Fatalf("execErr = %v, want %v", gotErr, cause)
			}
		}
		bridge.mu.Lock()
		cancels := len(bridge.cancelled)
		bridge.mu.Unlock()
		if cancels != wantCancelCalls {
			t.Fatalf("CancelCard calls = %d, want %d", cancels, wantCancelCalls)
		}
		stored, found, err := store.GetCardByToken(t.Context(), open.TokenID)
		if err != nil || !found {
			t.Fatalf("GetCardByToken: found=%v err=%v", found, err)
		}
		if stored.State != wantState {
			t.Fatalf("card state = %q, want %q", stored.State, wantState)
		}
	}

	t.Run("ErrHostStopping preserves pending card without calling CancelCard", func(t *testing.T) {
		runCase(t, durable.ErrHostStopping, 0, durable.ApprovalCardStatePending)
	})
	t.Run("real cancel transitions card to cancelled", func(t *testing.T) {
		runCase(t, context.Canceled, 1, durable.ApprovalCardStateCancelled)
	})
}

func TestDurableApprovalBridgeDeterministicTimeoutReplayCredit(t *testing.T) {
	start := time.Now().UTC()
	clock := durabletest.NewManualClock(start)
	rt, store, _ := newDurableApprovalTestDB(t, clock)
	bridge := &testDurableBridge{
		store:        store,
		reachable:    true,
		approvalTTL:  2 * time.Minute,
		openedSignal: make(chan DurableApprovalOpenResult, 1),
	}
	broker, err := New(&Options{
		HostCapabilities: capabilitytest.Host(t),
		Clock:            clock,
		DurableApprovals: bridge,
	})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	def := tools.Definition{
		Name:    "deploy",
		Version: tools.Version,
		Schema:  json.RawMessage(`{"type":"object","properties":{"env":{"type":"string"}},"required":["env"],"additionalProperties":false}`),
		Validator: func(raw json.RawMessage) (json.RawMessage, error) {
			return raw, nil
		},
	}
	rule := DefaultRule(&def)
	rule.RequiresApproval = true
	if err := broker.RegisterTool(&def, func(_ context.Context, _ *ToolRequest, _ approval.Constraints) (ToolResult, error) {
		return ToolResult{Output: json.RawMessage(`{}`)}, nil
	}, &rule); err != nil {
		t.Fatalf("RegisterTool: %v", err)
	}

	var credited time.Duration
	var gotErr error
	rt.RegisterHandler("turn", func(ctx context.Context, inv durable.Invocation) error {
		scope := durable.NewTurnScope(inv)
		execCtx, ctrl := turn.NewDeadlineController(ctx, &turn.DeadlineControllerOptions{
			StartedAt:     start,
			TurnTimeout:   5 * time.Minute,
			AnswerReserve: 30 * time.Second,
			Clock:         clock.Now,
		})
		defer ctrl.Close()
		ctrl.OnCredit(func(delta time.Duration) { credited += delta })
		execCtx = durable.WithTurnScope(execCtx, scope)
		slot := toolcall.NewBatch(1, 1).Slot(0)
		slot.TaintRecorded()
		defer slot.Close()
		execCtx = toolcall.With(execCtx, slot)
		_, gotErr = broker.Execute(execCtx, &ToolRequest{
			RequestID:      "req-timeout",
			TurnID:         "turn-timeout",
			SessionID:      "sess-1",
			PrincipalID:    principal.OwnerID,
			PrincipalClass: principal.ClassOwner,
			AgentID:        "main",
			Origin:         turn.Origin("discord:main"),
			ToolName:       def.Name,
			ToolVersion:    def.Version,
			Arguments:      json.RawMessage(`{"env":"prod"}`),
			Trust:          approval.TrustOwnerInput,
			Deadline:       ctrl.CurrentSoftDeadline(),
			IdempotencyKey: "idem-timeout",
		})
		return nil
	})

	hostCtx, cancelHost := context.WithCancel(t.Context())
	hostDone := make(chan error, 1)
	go func() { hostDone <- rt.Run(hostCtx) }()
	defer func() {
		cancelHost()
		<-hostDone
	}()

	ref, err := rt.Start(t.Context(), durable.StartRequest{Handler: "turn", Key: "turn-timeout", Payload: []byte(`{}`)})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	open := <-bridge.openedSignal
	clock.Advance(10 * time.Minute)

	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	for {
		st, stErr := rt.Status(t.Context(), ref)
		if stErr == nil && st.State != durable.RunRunning {
			if st.State != durable.RunSucceeded {
				t.Fatalf("run state = %s (%s), want succeeded", st.State, st.Detail)
			}
			break
		}
		select {
		case <-deadline.C:
			t.Fatal("timed out waiting for timeout turn")
		case <-time.After(10 * time.Millisecond):
		}
	}
	if !fault.HasCode(gotErr, ResultPolicyDenied) {
		t.Fatalf("gotErr = %v, want %s", gotErr, ResultPolicyDenied)
	}
	if credited != 2*time.Minute {
		t.Fatalf("credited = %v, want deterministic 2m (openRec.ExpiresAt - OpenedAt), not 10m wall clock", credited)
	}
	stored, found, err := store.GetCardByToken(t.Context(), open.TokenID)
	if err != nil || !found {
		t.Fatalf("GetCardByToken: found=%v err=%v", found, err)
	}
	if stored.State != durable.ApprovalCardStateExpired || !stored.ResolvedAt.Equal(open.ExpiresAt) {
		t.Fatalf("stored = (%q, %v), want expired at %v", stored.State, stored.ResolvedAt, open.ExpiresAt)
	}
}
