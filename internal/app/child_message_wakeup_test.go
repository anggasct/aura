package app

import (
	"context"
	"encoding/json"
	"iter"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/child"
	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type testWakeupAdmitter struct {
	mu   sync.Mutex
	reqs []*child.WakeupTurnRequest
}

func (a *testWakeupAdmitter) AdmitChildWakeup(_ context.Context, req *child.WakeupTurnRequest) error {
	a.mu.Lock()
	a.reqs = append(a.reqs, req)
	a.mu.Unlock()
	return nil
}

func (a *testWakeupAdmitter) snapshot() []*child.WakeupTurnRequest {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]*child.WakeupTurnRequest(nil), a.reqs...)
}

func TestMessageChildContinuesSameSessionAndHandlesInterrupt(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	releaseBlock := make(chan struct{})
	var closeBlockOnce sync.Once
	t.Cleanup(func() { closeBlockOnce.Do(func() { close(releaseBlock) }) })

	h := newChildToolHarness(t, child.Default(), func(_ context.Context, _ *toolbroker.ApprovalPrompt) (bool, error) {
		return true, nil
	}, func(execCtx context.Context, req *turn.TurnRequest) iter.Seq2[turn.Event, error] {
		text := req.Parts[0].Text
		if strings.Contains(text, "HOLD_GEN") {
			select {
			case <-releaseBlock:
			case <-execCtx.Done():
				return func(yield func(turn.Event, error) bool) {
					yield(turn.Event{}, execCtx.Err())
				}
			}
		}
		return func(yield func(turn.Event, error) bool) {
			yield(turn.Event{
				ID:        "ev-" + req.TurnID,
				SessionID: req.SessionID,
				TurnID:    req.TurnID,
				Author:    "aura",
				Kind:      turnstore.EventKindMessage,
				Payload:   json.RawMessage(`{"content":{"role":"model","parts":[{"text":"ack:` + text + `"}]}}`),
			}, nil)
		}
	})

	spawnRes, err := h.broker.Execute(ctx, &toolbroker.ToolRequest{
		RequestID:      "req-sp-1",
		TurnID:         "turn-1",
		SessionID:      "parent-sess-1",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		AgentID:        "main",
		Origin:         turn.OriginTerminal,
		ToolName:       child.SpawnToolName,
		ToolVersion:    tools.Version,
		Trust:          approval.TrustOwnerInput,
		Arguments:      json.RawMessage(`{"idempotency_key":"m-init","task":"initial step","budget_tokens":1000}`),
	})
	if err != nil {
		t.Fatalf("spawn_child: %v", err)
	}
	var spawned struct {
		ChildID   string `json:"child_id"`
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal(spawnRes.Output, &spawned); err != nil {
		t.Fatalf("unmarshal spawn: %v", err)
	}

	msgRes, err := h.broker.Execute(ctx, &toolbroker.ToolRequest{
		RequestID:      "req-msg-1",
		TurnID:         "turn-2",
		SessionID:      "parent-sess-1",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		AgentID:        "main",
		Origin:         turn.OriginTerminal,
		ToolName:       child.MessageToolName,
		ToolVersion:    tools.Version,
		Trust:          approval.TrustOwnerInput,
		Arguments:      json.RawMessage(`{"child_id":"` + spawned.ChildID + `","idempotency_key":"m-gen2","message":"follow up step","additional_tokens":2000}`),
	})
	if err != nil {
		t.Fatalf("message_child gen2: %v", err)
	}
	var msgOut struct {
		ChildID       string `json:"child_id"`
		SessionID     string `json:"session_id"`
		Generation    int    `json:"generation"`
		State         string `json:"state"`
		DeliveredMode string `json:"delivered_mode"`
		Output        string `json:"output"`
		Tainted       bool   `json:"tainted"`
	}
	if err := json.Unmarshal(msgRes.Output, &msgOut); err != nil {
		t.Fatalf("unmarshal msgOut: %v", err)
	}
	if msgOut.SessionID != spawned.SessionID || msgOut.Generation != 2 || msgOut.State != child.StatusSucceeded || msgOut.DeliveredMode != child.DeliveredModeNewGeneration || msgOut.Tainted {
		t.Fatalf("unexpected gen2 outcome: %+v", msgOut)
	}
	if !strings.Contains(msgOut.Output, "ack:follow up step") {
		t.Fatalf("gen2 output = %q", msgOut.Output)
	}

	var eventCount int
	if err := h.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM runtime_event WHERE session_id = ?`, spawned.SessionID).Scan(&eventCount); err != nil {
		t.Fatalf("count child events: %v", err)
	}
	if eventCount < 2 {
		t.Fatalf("child session events = %d, want >= 2 (prior history retained across generations)", eventCount)
	}

	replayRes, err := h.broker.Execute(ctx, &toolbroker.ToolRequest{
		RequestID:      "req-msg-1-replay",
		TurnID:         "turn-2",
		SessionID:      "parent-sess-1",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		AgentID:        "main",
		Origin:         turn.OriginTerminal,
		ToolName:       child.MessageToolName,
		ToolVersion:    tools.Version,
		Trust:          approval.TrustOwnerInput,
		Arguments:      json.RawMessage(`{"child_id":"` + spawned.ChildID + `","idempotency_key":"m-gen2","message":"follow up step","additional_tokens":2000}`),
	})
	if err != nil {
		t.Fatalf("message_child replay: %v", err)
	}
	var replayOut struct {
		Generation int    `json:"generation"`
		State      string `json:"state"`
	}
	if err := json.Unmarshal(replayRes.Output, &replayOut); err != nil {
		t.Fatalf("unmarshal replayOut: %v", err)
	}
	if replayOut.Generation != 2 || replayOut.State != child.StatusSucceeded {
		t.Fatalf("replay = %+v, want gen 2 succeeded", replayOut)
	}

	if _, err := h.broker.Execute(ctx, &toolbroker.ToolRequest{
		RequestID:      "req-msg-conflict",
		TurnID:         "turn-2",
		SessionID:      "parent-sess-1",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		AgentID:        "main",
		Origin:         turn.OriginTerminal,
		ToolName:       child.MessageToolName,
		ToolVersion:    tools.Version,
		Trust:          approval.TrustOwnerInput,
		Arguments:      json.RawMessage(`{"child_id":"` + spawned.ChildID + `","idempotency_key":"m-gen2","message":"DIFFERENT MESSAGE"}`),
	}); !fault.HasCode(err, toolbroker.ResultInvalidArgument) || !strings.Contains(err.Error(), string(child.ErrorCodeChildConflict)) {
		t.Fatalf("conflict err = %v, want %s", err, child.ErrorCodeChildConflict)
	}

	if _, err := h.broker.Execute(ctx, &toolbroker.ToolRequest{
		RequestID:      "req-msg-foreign",
		TurnID:         "turn-foreign",
		SessionID:      "parent-sess-2",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		AgentID:        "main",
		Origin:         turn.OriginTerminal,
		ToolName:       child.MessageToolName,
		ToolVersion:    tools.Version,
		Trust:          approval.TrustOwnerInput,
		Arguments:      json.RawMessage(`{"child_id":"` + spawned.ChildID + `","idempotency_key":"m-foreign","message":"hijack"}`),
	}); !fault.HasCode(err, toolbroker.ResultInvalidArgument) || !strings.Contains(err.Error(), string(child.ErrorCodeChildNotFound)) {
		t.Fatalf("foreign message_child err = %v, want %s", err, child.ErrorCodeChildNotFound)
	}

	if _, err := h.broker.Execute(ctx, &toolbroker.ToolRequest{
		RequestID:      "req-msg-hold",
		TurnID:         "turn-3",
		SessionID:      "parent-sess-1",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		AgentID:        "main",
		Origin:         turn.OriginTerminal,
		ToolName:       child.MessageToolName,
		ToolVersion:    tools.Version,
		Trust:          approval.TrustOwnerInput,
		Arguments:      json.RawMessage(`{"child_id":"` + spawned.ChildID + `","idempotency_key":"m-gen3","message":"HOLD_GEN","background":true}`),
	}); err != nil {
		t.Fatalf("message_child gen3 hold: %v", err)
	}

	queuedRes, err := h.broker.Execute(ctx, &toolbroker.ToolRequest{
		RequestID:      "req-msg-queued",
		TurnID:         "turn-3",
		SessionID:      "parent-sess-1",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		AgentID:        "main",
		Origin:         turn.OriginTerminal,
		ToolName:       child.MessageToolName,
		ToolVersion:    tools.Version,
		Trust:          approval.TrustOwnerInput,
		Arguments:      json.RawMessage(`{"child_id":"` + spawned.ChildID + `","idempotency_key":"m-queued","message":"queued revision","background":true}`),
	})
	if err != nil {
		t.Fatalf("message_child queued: %v", err)
	}
	var queuedOut struct {
		DeliveredMode string `json:"delivered_mode"`
	}
	if err := json.Unmarshal(queuedRes.Output, &queuedOut); err != nil {
		t.Fatalf("unmarshal queuedOut: %v", err)
	}
	if queuedOut.DeliveredMode != child.DeliveredModeQueuedFollowup {
		t.Fatalf("queued DeliveredMode = %q, want %q", queuedOut.DeliveredMode, child.DeliveredModeQueuedFollowup)
	}

	intRes, err := h.broker.Execute(ctx, &toolbroker.ToolRequest{
		RequestID:      "req-msg-int",
		TurnID:         "turn-4",
		SessionID:      "parent-sess-1",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		AgentID:        "main",
		Origin:         turn.OriginTerminal,
		Tainted:        true,
		TaintSource:    "web_fetch",
		ToolName:       child.MessageToolName,
		ToolVersion:    tools.Version,
		Trust:          approval.TrustDerivedUntrusted,
		Arguments:      json.RawMessage(`{"child_id":"` + spawned.ChildID + `","idempotency_key":"m-int","message":"interrupt now","interrupt":true}`),
	})
	if err != nil {
		t.Fatalf("message_child interrupt: %v", err)
	}
	var intOut struct {
		Generation    int    `json:"generation"`
		State         string `json:"state"`
		DeliveredMode string `json:"delivered_mode"`
		Output        string `json:"output"`
		Tainted       bool   `json:"tainted"`
	}
	if err := json.Unmarshal(intRes.Output, &intOut); err != nil {
		t.Fatalf("unmarshal intOut: %v", err)
	}
	if intOut.Generation != 4 || intOut.State != child.StatusSucceeded || intOut.DeliveredMode != child.DeliveredModeInterrupted || !intOut.Tainted {
		t.Fatalf("unexpected interrupt outcome: %+v", intOut)
	}
	var supersededCount int
	if err := h.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM child_message WHERE child_id = ? AND idempotency_key = 'm-queued' AND state = 'superseded'`, spawned.ChildID).Scan(&supersededCount); err != nil {
		t.Fatalf("count superseded: %v", err)
	}
	if supersededCount != 1 {
		t.Fatalf("superseded queued messages = %d, want 1", supersededCount)
	}
}

func TestBackgroundChildCompletionWakesParentSession(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	h := newChildToolHarness(t, child.Default(), nil, nil)
	admitter := &testWakeupAdmitter{}
	h.mod.BindParentWakeup(admitter)

	if _, err := h.db.ExecContext(ctx, `UPDATE session SET owner_id = 'telegram:999', agent_id = 'main' WHERE id = 'parent-sess-1'`); err != nil {
		t.Fatalf("update parent session owner/agent: %v", err)
	}

	bgRes, err := h.broker.Execute(ctx, &toolbroker.ToolRequest{
		RequestID:      "req-bg-wake",
		TurnID:         "turn-wake-1",
		SessionID:      "parent-sess-1",
		PrincipalID:    "telegram:999",
		PrincipalClass: principal.ClassOwner,
		AgentID:        "main",
		Origin:         turn.Origin("telegram:main"),
		ReplyContext:   json.RawMessage(`{"chat_id":"123"}`),
		WakeupDepth:    0,
		ToolName:       child.SpawnToolName,
		ToolVersion:    tools.Version,
		Trust:          approval.TrustOwnerInput,
		Arguments:      json.RawMessage(`{"idempotency_key":"wake-1","task":"background job","agent_id":"specialist","background":true}`),
	})
	if err != nil {
		t.Fatalf("spawn_child background: %v", err)
	}
	var bgOut struct {
		ChildID string `json:"child_id"`
	}
	if err := json.Unmarshal(bgRes.Output, &bgOut); err != nil {
		t.Fatalf("unmarshal bgOut: %v", err)
	}

	sub, unsub := h.mod.Bus().Subscribe(bgOut.ChildID)
	defer unsub()
	waitTimer := time.NewTimer(5 * time.Second)
	defer waitTimer.Stop()
	for {
		run, found, err := h.mod.Store().GetRun(ctx, bgOut.ChildID)
		if err == nil && found && run.State == child.StatusSucceeded {
			break
		}
		select {
		case <-sub:
		case <-waitTimer.C:
			t.Fatal("timed out waiting for background child settlement")
		}
	}

	delivered, err := h.mod.Outbox().SweepOnce(ctx)
	if err != nil {
		t.Fatalf("SweepOnce: %v", err)
	}
	if delivered != 1 {
		t.Fatalf("delivered = %d, want 1", delivered)
	}
	reqs := admitter.snapshot()
	if len(reqs) != 1 || reqs[0].SessionID != "parent-sess-1" || reqs[0].AgentID != "main" || reqs[0].WakeupDepth != 1 || reqs[0].InputTainted || string(reqs[0].ReplyContext) != `{"chat_id":"123"}` {
		t.Fatalf("unexpected wakeup request: %+v", reqs)
	}

	if _, err := h.broker.Execute(ctx, &toolbroker.ToolRequest{
		RequestID:      "req-bg-depth-cap",
		TurnID:         "turn-wake-cap",
		SessionID:      "parent-sess-1",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		AgentID:        "main",
		Origin:         turn.OriginTerminal,
		WakeupDepth:    2,
		ToolName:       child.SpawnToolName,
		ToolVersion:    tools.Version,
		Trust:          approval.TrustOwnerInput,
		Arguments:      json.RawMessage(`{"idempotency_key":"wake-cap","task":"loop","background":true}`),
	}); !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
		t.Fatalf("wakeup depth cap err = %v, want %s", err, toolbroker.ResultPolicyDenied)
	}
}

func TestParentCancelCancelsNonBackgroundChildrenOnly(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	cfg := child.Default()
	cfg.MaxActivePerParent = 10
	cfg.MaxActiveGlobal = 10
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })

	h := newChildToolHarness(t, cfg, nil, func(execCtx context.Context, _ *turn.TurnRequest) iter.Seq2[turn.Event, error] {
		select {
		case <-release:
		case <-execCtx.Done():
		}
		return func(yield func(turn.Event, error) bool) {
			if execCtx.Err() != nil {
				yield(turn.Event{}, execCtx.Err())
			}
		}
	})

	var syncIDs []string
	var bgIDs []string
	now := time.Now().UTC()
	for i := range 5 {
		id := "ch-sync-" + string(rune('a'+i))
		if _, _, err := h.mod.Registry().Spawn(ctx, &child.Spec{
			ID:               id,
			IdempotencyKey:   "idem-" + id,
			ParentSessionID:  "parent-sess-1",
			ParentTurnID:     "t-1",
			ParentInvocation: "inv-1",
			OwnerID:          principal.OwnerID,
			ChildSessionID:   "child:" + id,
			Task:             "sync work",
			ContextDigest:    child.ContextDigest("sync work", nil),
			Budget:           child.Budget{MaxTokens: 1000, Timeout: time.Minute},
			Background:       false,
		}, now); err != nil {
			t.Fatalf("spawn sync %s: %v", id, err)
		}
		syncIDs = append(syncIDs, id)
	}
	for i := range 2 {
		id := "ch-bg-" + string(rune('a'+i))
		if _, _, err := h.mod.Registry().Spawn(ctx, &child.Spec{
			ID:               id,
			IdempotencyKey:   "idem-" + id,
			ParentSessionID:  "parent-sess-1",
			ParentTurnID:     "t-1",
			ParentInvocation: "inv-1",
			OwnerID:          principal.OwnerID,
			ChildSessionID:   "child:" + id,
			Task:             "bg work",
			ContextDigest:    child.ContextDigest("bg work", nil),
			Budget:           child.Budget{MaxTokens: 1000, Timeout: time.Minute},
			Background:       true,
		}, now); err != nil {
			t.Fatalf("spawn bg %s: %v", id, err)
		}
		bgIDs = append(bgIDs, id)
	}

	results, err := h.mod.CancelTree(ctx, "parent-sess-1", time.Now().UTC(), true)
	if err != nil {
		t.Fatalf("CancelTree: %v", err)
	}
	for _, id := range syncIDs {
		if results[id] != child.StatusCancelled {
			t.Fatalf("sync child %s result = %q, want %q", id, results[id], child.StatusCancelled)
		}
	}
	for _, id := range bgIDs {
		if results[id] == child.StatusCancelled {
			t.Fatalf("background child %s was cancelled, want preserved", id)
		}
	}
}
