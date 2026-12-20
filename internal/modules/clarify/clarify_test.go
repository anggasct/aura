package clarify_test

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/clarify"
	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/toolcall"
	"github.com/anggasct/aura/internal/platform/turn"
)

type staticSecretSource struct {
	vault *secret.Vault
}

func (s staticSecretSource) Snapshot(context.Context) (secret.Screen, error) {
	return s.vault, nil
}

type stubBridge struct {
	res durable.ClarificationResolution
}

func (b stubBridge) Ask(context.Context, durable.ClarificationPrompt) (durable.ClarificationResolution, error) {
	return b.res, nil
}

func TestAskQuestionDefinitionAndValidation(t *testing.T) {
	t.Parallel()
	def := clarify.ToolDefinition()
	if !def.Orchestration || !def.RunsAlone() {
		t.Fatalf("Orchestration=%v RunsAlone=%v, want true", def.Orchestration, def.RunsAlone())
	}
	if !def.DurableWait {
		t.Fatalf("DurableWait = false, want true")
	}
	if def.RepliesToRequester || def.RequiresApproval || def.Effectful || def.ExternalSink || def.StateChanging || def.UntrustedOutput {
		t.Fatalf("unexpected flags on ToolDefinition: %+v", def)
	}
	if def.Risk != "" {
		t.Fatalf("Risk = %q, want empty", def.Risk)
	}

	valid := `{"questions":[{"prompt":"Which repo?","options":[{"label":"aura","recommended":true},{"label":"vault"}]}]}`
	norm, err := def.Validate(json.RawMessage(valid))
	if err != nil {
		t.Fatalf("Validate valid: %v", err)
	}
	if !strings.Contains(string(norm), `"id":"q1"`) {
		t.Fatalf("normalized missing default id q1: %s", norm)
	}

	cases := []struct {
		name string
		raw  string
	}{
		{"empty questions", `{"questions":[]}`},
		{"too many questions", `{"questions":[{"prompt":"1","options":[{"label":"a"},{"label":"b"}]},{"prompt":"2","options":[{"label":"a"},{"label":"b"}]},{"prompt":"3","options":[{"label":"a"},{"label":"b"}]},{"prompt":"4","options":[{"label":"a"},{"label":"b"}]},{"prompt":"5","options":[{"label":"a"},{"label":"b"}]}]}`},
		{"too few options", `{"questions":[{"prompt":"1","options":[{"label":"a"}]}]}`},
		{"duplicate id", `{"questions":[{"id":"q1","prompt":"1","options":[{"label":"a"},{"label":"b"}]},{"id":"q1","prompt":"2","options":[{"label":"a"},{"label":"b"}]}]}`},
		{"duplicate label case-insensitive", `{"questions":[{"prompt":"1","options":[{"label":"Aura"},{"label":"aura"}]}]}`},
		{"recommended not first", `{"questions":[{"prompt":"1","options":[{"label":"a"},{"label":"b","recommended":true}]}]}`},
		{"two recommended", `{"questions":[{"prompt":"1","options":[{"label":"a","recommended":true},{"label":"b","recommended":true}]}]}`},
		{"bidi control char", `{"questions":[{"prompt":"hello\u202eworld","options":[{"label":"a"},{"label":"b"}]}]}`},
		{"credential pattern in prompt", `{"questions":[{"prompt":"Use AKIAIOSFODNN7EXAMPLE?","options":[{"label":"yes"},{"label":"no"}]}]}`},
		{"unknown field", `{"questions":[{"prompt":"1","options":[{"label":"a"},{"label":"b"}]}],"extra":true}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if _, err := def.Validate(json.RawMessage(tc.raw)); err == nil {
				t.Fatalf("Validate(%s) = nil, want error", tc.name)
			}
		})
	}
}

func TestAskQuestionUnattendedOwnerVaultSecretAndTaintGates(t *testing.T) {
	t.Parallel()
	vault := secret.New()
	vault.Set("prod_token", "super-secret-canary-987654")
	adapter := clarify.NewAdapter(&clarify.AdapterDeps{
		Bridge: stubBridge{res: durable.ClarificationResolution{
			Status:  durable.ClarificationStateAnswered,
			Answers: []durable.ClarificationAnswer{{ID: "q1", Prompt: "Which repo?", Selected: []string{"aura"}}},
		}},
		Secrets: staticSecretSource{vault: vault},
	})
	broker, err := toolbroker.New(&toolbroker.Options{})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	if err := broker.RegisterProvider(clarify.NewToolProvider(adapter)); err != nil {
		t.Fatalf("RegisterProvider: %v", err)
	}

	validArgs := json.RawMessage(`{"questions":[{"prompt":"Which repo?","options":[{"label":"aura","recommended":true},{"label":"vault"}]}]}`)

	unattendedOrigins := []turn.Origin{
		turn.OriginSchedule,
		turn.OriginWebhook,
		turn.OriginChild,
		turn.OriginWorkflow,
		turn.OriginInternal,
		turn.Origin("email:primary"),
		turn.Origin(""),
	}
	for _, origin := range unattendedOrigins {
		t.Run("unattended/"+string(origin), func(t *testing.T) {
			_, err := broker.Execute(t.Context(), &toolbroker.ToolRequest{
				RequestID:      "req-" + string(origin),
				TurnID:         "turn-1",
				SessionID:      "sess-1",
				PrincipalID:    principal.OwnerID,
				PrincipalClass: principal.ClassOwner,
				Origin:         origin,
				ToolName:       clarify.ToolName,
				ToolVersion:    "v1",
				Arguments:      validArgs,
				Trust:          approval.TrustOwnerInput,
			})
			if !fault.HasCode(err, toolbroker.ResultCapabilityUnavailable) {
				t.Fatalf("origin %q err = %v, want capability_unavailable", origin, err)
			}
		})
	}

	t.Run("explicit unattended flag", func(t *testing.T) {
		_, err := broker.Execute(t.Context(), &toolbroker.ToolRequest{
			RequestID:      "req-unattended-flag",
			TurnID:         "turn-1",
			SessionID:      "sess-1",
			PrincipalID:    principal.OwnerID,
			PrincipalClass: principal.ClassOwner,
			Origin:         turn.OriginHTTP,
			Unattended:     true,
			ToolName:       clarify.ToolName,
			ToolVersion:    "v1",
			Arguments:      validArgs,
			Trust:          approval.TrustOwnerInput,
		})
		if !fault.HasCode(err, toolbroker.ResultCapabilityUnavailable) {
			t.Fatalf("Unattended=true err = %v, want capability_unavailable", err)
		}
	})

	t.Run("non-owner denied", func(t *testing.T) {
		req := &toolbroker.ToolRequest{
			RequestID:      "req-trusted",
			TurnID:         "turn-1",
			SessionID:      "sess-1",
			PrincipalID:    "trusted-1",
			PrincipalClass: principal.ClassTrusted,
			Origin:         turn.OriginHTTP,
			ToolName:       clarify.ToolName,
			ToolVersion:    "v1",
			Arguments:      validArgs,
			Trust:          approval.TrustOwnerInput,
		}
		if _, err := broker.Execute(t.Context(), req); !fault.HasCode(err, toolbroker.ResultToolTierDenied) {
			t.Fatalf("broker non-owner err = %v, want tool_tier_denied", err)
		}
		if _, err := adapter.Execute(t.Context(), req, approval.Constraints{}); !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
			t.Fatalf("adapter non-owner err = %v, want policy_denied", err)
		}
	})

	t.Run("runtime vault secret denied", func(t *testing.T) {
		secretArgs := json.RawMessage(`{"questions":[{"prompt":"Use super-secret-canary-987654?","options":[{"label":"yes"},{"label":"no"}]}]}`)
		_, err := broker.Execute(t.Context(), &toolbroker.ToolRequest{
			RequestID:      "req-vault",
			TurnID:         "turn-1",
			SessionID:      "sess-1",
			PrincipalID:    principal.OwnerID,
			PrincipalClass: principal.ClassOwner,
			Origin:         turn.OriginTerminal,
			ToolName:       clarify.ToolName,
			ToolVersion:    "v1",
			Arguments:      secretArgs,
			Trust:          approval.TrustOwnerInput,
		})
		if !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
			t.Fatalf("vault secret err = %v, want policy_denied", err)
		}
	})

	t.Run("tainted owner turn allowed without approval card and returns untrusted=false", func(t *testing.T) {
		res, err := broker.Execute(t.Context(), &toolbroker.ToolRequest{
			RequestID:      "req-tainted",
			TurnID:         "turn-1",
			SessionID:      "sess-1",
			PrincipalID:    principal.OwnerID,
			PrincipalClass: principal.ClassOwner,
			Origin:         turn.OriginTerminal,
			Tainted:        true,
			TaintSource:    "web_fetch",
			ToolName:       clarify.ToolName,
			ToolVersion:    "v1",
			Arguments:      validArgs,
			Trust:          approval.TrustDerivedUntrusted,
		})
		if err != nil {
			t.Fatalf("tainted owner Execute: %v", err)
		}
		if res.Class != toolbroker.ResultOK || res.Untrusted {
			t.Fatalf("result = %+v, want ResultOK + Untrusted=false", res)
		}
	})
}

func TestBrokerDurableWaitClarificationParkPreemptAndResume(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "durable-clarify.db")
	sqlitetest.Seed(t, path, durablesqlite.Schema())
	db, err := sqlite.Open(t.Context(), path, sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	now := time.Now().UTC()
	clock := durabletest.NewManualClock(now)
	rt, err := durablesqlite.New(&durablesqlite.Options{
		DB:           db,
		Logger:       slog.New(slog.DiscardHandler),
		Clock:        clock,
		PollInterval: 5 * time.Millisecond,
		StopGrace:    2 * time.Second,
	})
	if err != nil {
		t.Fatalf("durablesqlite.New: %v", err)
	}
	store := durablesqlite.NewClarificationStore(db)
	resolver := durablesqlite.NewClarificationResolver(db, rt, clock, nil, nil)
	adapter := clarify.NewAdapter(&clarify.AdapterDeps{
		Store: store,
		Clock: clock,
	})
	broker, err := toolbroker.New(&toolbroker.Options{Clock: clock})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	if err := broker.RegisterProvider(clarify.NewToolProvider(adapter)); err != nil {
		t.Fatalf("RegisterProvider: %v", err)
	}

	var parked atomic.Bool
	var parkedCount atomic.Int32
	parkedCh := make(chan struct{}, 4)
	resultCh := make(chan toolbroker.ToolResult, 1)
	errCh := make(chan error, 1)

	handler := func(ctx context.Context, inv durable.Invocation) error {
		scope := durable.NewTurnScope(inv)
		execCtx, ctrl := turn.NewDeadlineController(durable.WithTurnScope(ctx, scope), &turn.DeadlineControllerOptions{
			StartedAt:   now,
			TurnTimeout: 5 * time.Minute,
			Clock:       clock.Now,
			OnPark: func() {
				parked.Store(true)
				parkedCount.Add(1)
				select {
				case parkedCh <- struct{}{}:
				default:
				}
			},
			OnUnpark: func() {
				parked.Store(false)
			},
		})
		defer ctrl.Close()

		slot := toolcall.NewBatch(1, 1).Slot(0)
		defer slot.Close()
		res, execErr := broker.Execute(toolcall.With(execCtx, slot), &toolbroker.ToolRequest{
			RequestID:      "call-clarify-1",
			TurnID:         inv.Run().Key,
			SessionID:      "sess-durable",
			PrincipalID:    principal.OwnerID,
			PrincipalClass: principal.ClassOwner,
			Origin:         turn.OriginHTTP,
			ToolName:       clarify.ToolName,
			ToolVersion:    "v1",
			Arguments:      json.RawMessage(`{"questions":[{"prompt":"Which repo?","options":[{"label":"aura","recommended":true},{"label":"vault"}]}]}`),
			Trust:          approval.TrustOwnerInput,
		})
		if execErr != nil {
			if !durable.Preempted(ctx) {
				errCh <- execErr
			}
			return execErr
		}
		resultCh <- res
		return nil
	}
	rt.RegisterHandler("clarify-turn", handler)

	if _, err := rt.Start(t.Context(), durable.StartRequest{Handler: "clarify-turn", Key: "turn-durable-1", Payload: []byte(`{}`)}); err != nil {
		t.Fatalf("rt.Start: %v", err)
	}
	host1Ctx, cancelHost1 := context.WithCancel(t.Context())
	host1Done := make(chan error, 1)
	go func() {
		host1Done <- rt.Run(host1Ctx)
	}()

	select {
	case <-parkedCh:
	case runErr := <-errCh:
		cancelHost1()
		t.Fatalf("handler failed before parking: %v", runErr)
	case hostErr := <-host1Done:
		t.Fatalf("host1 exited before parking: %v", hostErr)
	case <-time.After(5 * time.Second):
		cancelHost1()
		t.Fatalf("timed out waiting for pending clarification to park")
	}
	openRec, found, err := store.GetActiveBySession(t.Context(), "sess-durable")
	if err != nil || !found || openRec == nil {
		cancelHost1()
		t.Fatalf("GetActiveBySession = %v, %v, %v; want active clarification", openRec, found, err)
	}
	if parkedCount.Load() < 1 {
		cancelHost1()
		t.Fatalf("expected OnPark to fire")
	}

	cancelHost1()
	select {
	case <-host1Done:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for host1 shutdown")
	}

	stillOpen, found, err := store.GetByToken(t.Context(), openRec.TokenID)
	if err != nil || !found || stillOpen.State != durable.ClarificationStatePending {
		t.Fatalf("after preemption: found=%v state=%v err=%v, want pending", found, stillOpen, err)
	}

	var execActionCount int
	if err := db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM durable_action WHERE run_key = 'turn-durable-1' AND action_key LIKE '%execution'`).Scan(&execActionCount); err != nil {
		t.Fatalf("count execution actions: %v", err)
	}
	if execActionCount != 0 {
		t.Fatalf("preemption journaled %d execution actions, want 0", execActionCount)
	}

	clock.Advance(3 * time.Minute)
	if _, err := resolver.ResolveComplete(t.Context(), &durable.ResolveClarificationRequest{
		TokenID:    openRec.TokenID,
		Status:     durable.ClarificationStateAnswered,
		Answers:    []durable.ClarificationAnswer{{ID: "q1", Selected: []string{"aura"}}},
		ResolvedBy: principal.OwnerID,
	}); err != nil {
		t.Fatalf("ResolveComplete: %v", err)
	}

	rt2, err := durablesqlite.New(&durablesqlite.Options{
		DB:           db,
		Logger:       slog.New(slog.DiscardHandler),
		Clock:        clock,
		PollInterval: 5 * time.Millisecond,
		StopGrace:    2 * time.Second,
	})
	if err != nil {
		t.Fatalf("durablesqlite.New (restart): %v", err)
	}
	rt2.RegisterHandler("clarify-turn", handler)

	host2Ctx, cancelHost2 := context.WithCancel(t.Context())
	defer cancelHost2()
	host2Done := make(chan error, 1)
	go func() {
		host2Done <- rt2.Run(host2Ctx)
	}()
	t.Cleanup(func() {
		cancelHost2()
		<-host2Done
	})
	select {
	case res := <-resultCh:
		if res.Class != toolbroker.ResultOK || !strings.Contains(string(res.Output), `"status":"answered"`) || !strings.Contains(string(res.Output), `"aura"`) {
			t.Fatalf("resumed result = %+v (%s)", res, res.Output)
		}
	case runErr := <-errCh:
		t.Fatalf("unexpected run error: %v", runErr)
	case hostErr := <-host2Done:
		t.Fatalf("host2 exited early: %v", hostErr)
	case <-time.After(5 * time.Second):
		st, _ := rt.Status(t.Context(), durable.RunRef{Key: "turn-durable-1"})
		t.Fatalf("timed out waiting for clarification result (run status=%+v)", st)
	}
}

type stubOpener struct {
	fail  bool
	msg   string
	calls atomic.Int32
}

func (s *stubOpener) OpenPrompt(_ context.Context, rec *durable.PendingClarification) (deliveryChannel, deliveryMessageID string, err error) {
	s.calls.Add(1)
	if s.fail {
		return "", "", errors.New("telegram api failed")
	}
	ch := "telegram"
	if rec != nil && rec.Channel != "" {
		ch = rec.Channel
	}
	return ch, s.msg, nil
}

func TestOpenWaitDeletesOpeningRowOnOpenerFailureAndBridgeOnlyRegistration(t *testing.T) {
	t.Parallel()
	bridgeReg := clarify.ToolRegistration(clarify.NewAdapter(&clarify.AdapterDeps{
		Bridge: stubBridge{},
	}))
	if bridgeReg.DurableWait != nil {
		t.Fatalf("bridge-only registration set DurableWait != nil, want nil")
	}

	path := filepath.Join(t.TempDir(), "open-fail.db")
	sqlitetest.Seed(t, path, durablesqlite.Schema())
	db, err := sqlite.Open(t.Context(), path, sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	now := time.Now().UTC()
	ts := now.Format(time.RFC3339Nano)
	if _, err := db.ExecContext(t.Context(),
		`INSERT INTO durable_run (key, handler, payload, state, created_at, updated_at) VALUES ('run-open-fail', 'turn', X'7B7D', 'running', ?, ?)`,
		ts, ts); err != nil {
		t.Fatalf("insert durable_run: %v", err)
	}

	store := durablesqlite.NewClarificationStore(db)
	opener := &stubOpener{fail: true, msg: "msg-2"}
	adapter := clarify.NewAdapter(&clarify.AdapterDeps{
		Store:  store,
		Opener: opener,
		Clock:  durabletest.NewManualClock(now),
	})

	req := &toolbroker.DurableWaitOpenRequest{
		RunKey:     "run-open-fail",
		SignalName: "clrf-1",
		SlotKey:    "call-1",
		OpenedAt:   now,
		Request: &toolbroker.ToolRequest{
			RequestID:      "req-1",
			TurnID:         "run-open-fail",
			SessionID:      "sess-open-fail",
			PrincipalID:    principal.OwnerID,
			PrincipalClass: principal.ClassOwner,
			Origin:         turn.Origin("telegram:main"),
			ToolName:       clarify.ToolName,
			ToolVersion:    "v1",
			Arguments:      json.RawMessage(`{"questions":[{"prompt":"Which repo?","options":[{"label":"aura","recommended":true},{"label":"vault"}]}]}`),
		},
	}
	if _, err := adapter.OpenWait(t.Context(), req); err == nil {
		t.Fatalf("OpenWait with failing opener = nil, want error")
	}
	if _, found, err := store.GetActiveBySession(t.Context(), "sess-open-fail"); err != nil || found {
		t.Fatalf("after opener failure: found=%v err=%v, want false, nil", found, err)
	}

	opener.fail = false
	req.SignalName = "clrf-2"
	res, err := adapter.OpenWait(t.Context(), req)
	if err != nil || res.Refused || res.TokenID == "" {
		t.Fatalf("second OpenWait after cleanup = %+v, %v; want success", res, err)
	}
}

func TestIsInteractiveOriginAndOriginAppOpenWait(t *testing.T) {
	t.Parallel()
	originCases := []struct {
		origin turn.Origin
		want   bool
	}{
		{turn.OriginTerminal, true},
		{turn.OriginHTTP, true},
		{turn.OriginApp, true},
		{turn.Origin("app:mobile"), true},
		{turn.Origin("telegram:main"), true},
		{turn.Origin("discord:main"), true},
		{turn.Origin("slack:main"), false},
		{turn.Origin("matrix:main"), false},
		{turn.OriginSchedule, false},
		{turn.OriginWorkflow, false},
		{turn.OriginChild, false},
		{turn.OriginProactive, false},
		{turn.OriginSelfImprove, false},
		{turn.OriginWebhook, false},
		{turn.OriginInternal, false},
		{turn.Origin(""), false},
	}
	for _, tc := range originCases {
		if got := clarify.IsInteractiveOrigin(tc.origin); got != tc.want {
			t.Errorf("IsInteractiveOrigin(%q) = %t, want %t", tc.origin, got, tc.want)
		}
	}

	path := filepath.Join(t.TempDir(), "origin-app.db")
	sqlitetest.Seed(t, path, durablesqlite.Schema())
	db, err := sqlite.Open(t.Context(), path, sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	now := time.Now().UTC()
	ts := now.Format(time.RFC3339Nano)
	for _, runKey := range []string{"run-app-no-opener", "run-app-with-opener"} {
		if _, err := db.ExecContext(t.Context(),
			`INSERT INTO durable_run (key, handler, payload, state, created_at, updated_at) VALUES (?, 'turn', X'7B7D', 'running', ?, ?)`,
			runKey, ts, ts); err != nil {
			t.Fatalf("insert durable_run %s: %v", runKey, err)
		}
	}

	store := durablesqlite.NewClarificationStore(db)
	validArgs := json.RawMessage(`{"questions":[{"prompt":"Which target?","options":[{"label":"mobile","recommended":true},{"label":"desktop"}]}]}`)

	t.Run("OriginApp succeeds without opener", func(t *testing.T) {
		adapter := clarify.NewAdapter(&clarify.AdapterDeps{
			Store: store,
			Clock: durabletest.NewManualClock(now),
		})
		res, err := adapter.OpenWait(t.Context(), &toolbroker.DurableWaitOpenRequest{
			RunKey:     "run-app-no-opener",
			SignalName: "clrf-app-1",
			SlotKey:    "call-1",
			OpenedAt:   now,
			Request: &toolbroker.ToolRequest{
				RequestID:      "req-app-1",
				TurnID:         "run-app-no-opener",
				SessionID:      "sess-app-1",
				PrincipalID:    principal.OwnerID,
				PrincipalClass: principal.ClassOwner,
				Origin:         turn.OriginApp,
				ToolName:       clarify.ToolName,
				ToolVersion:    "v1",
				Arguments:      validArgs,
			},
		})
		if err != nil || res.Refused || res.TokenID == "" {
			t.Fatalf("OpenWait(OriginApp, no opener) = %+v, %v; want success", res, err)
		}
		rec, found, err := store.GetByToken(t.Context(), res.TokenID)
		if err != nil || !found {
			t.Fatalf("GetByToken: found=%v err=%v", found, err)
		}
		if rec.Channel != durable.ClarificationChannelApp || rec.State != durable.ClarificationStatePending {
			t.Fatalf("rec = {Channel:%q State:%q}, want channel=app state=pending", rec.Channel, rec.State)
		}
	})

	t.Run("OriginApp calls opener when wired", func(t *testing.T) {
		opener := &stubOpener{msg: ""}
		adapter := clarify.NewAdapter(&clarify.AdapterDeps{
			Store:  store,
			Opener: opener,
			Clock:  durabletest.NewManualClock(now),
		})
		res, err := adapter.OpenWait(t.Context(), &toolbroker.DurableWaitOpenRequest{
			RunKey:     "run-app-with-opener",
			SignalName: "clrf-app-2",
			SlotKey:    "call-1",
			OpenedAt:   now,
			Request: &toolbroker.ToolRequest{
				RequestID:      "req-app-2",
				TurnID:         "run-app-with-opener",
				SessionID:      "sess-app-2",
				PrincipalID:    principal.OwnerID,
				PrincipalClass: principal.ClassOwner,
				Origin:         turn.OriginApp,
				ToolName:       clarify.ToolName,
				ToolVersion:    "v1",
				Arguments:      validArgs,
			},
		})
		if err != nil || res.Refused || res.TokenID == "" {
			t.Fatalf("OpenWait(OriginApp, opener) = %+v, %v; want success", res, err)
		}
		if opener.calls.Load() != 1 {
			t.Fatalf("opener calls = %d, want 1", opener.calls.Load())
		}
		rec, found, err := store.GetByToken(t.Context(), res.TokenID)
		if err != nil || !found {
			t.Fatalf("GetByToken: found=%v err=%v", found, err)
		}
		if rec.Channel != durable.ClarificationChannelApp || rec.State != durable.ClarificationStatePending {
			t.Fatalf("rec = {Channel:%q State:%q}, want channel=app state=pending", rec.Channel, rec.State)
		}
	})

	t.Run("OriginApp still rejects unattended and non-owner fail-closed", func(t *testing.T) {
		adapter := clarify.NewAdapter(&clarify.AdapterDeps{
			Store: store,
			Clock: durabletest.NewManualClock(now),
		})
		if _, err := adapter.OpenWait(t.Context(), &toolbroker.DurableWaitOpenRequest{
			RunKey:     "run-app-no-opener",
			SignalName: "clrf-app-unattended",
			SlotKey:    "call-2",
			OpenedAt:   now,
			Request: &toolbroker.ToolRequest{
				RequestID:      "req-app-unattended",
				TurnID:         "run-app-no-opener",
				SessionID:      "sess-app-3",
				PrincipalID:    principal.OwnerID,
				PrincipalClass: principal.ClassOwner,
				Origin:         turn.OriginApp,
				Unattended:     true,
				ToolName:       clarify.ToolName,
				ToolVersion:    "v1",
				Arguments:      validArgs,
			},
		}); !fault.HasCode(err, toolbroker.ResultCapabilityUnavailable) {
			t.Fatalf("OriginApp Unattended=true err = %v, want capability_unavailable", err)
		}

		if _, err := adapter.OpenWait(t.Context(), &toolbroker.DurableWaitOpenRequest{
			RunKey:     "run-app-no-opener",
			SignalName: "clrf-app-public",
			SlotKey:    "call-3",
			OpenedAt:   now,
			Request: &toolbroker.ToolRequest{
				RequestID:      "req-app-public",
				TurnID:         "run-app-no-opener",
				SessionID:      "sess-app-4",
				PrincipalID:    "public-1",
				PrincipalClass: principal.ClassPublic,
				Origin:         turn.OriginApp,
				ToolName:       clarify.ToolName,
				ToolVersion:    "v1",
				Arguments:      validArgs,
			},
		}); !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
			t.Fatalf("OriginApp ClassPublic err = %v, want policy_denied", err)
		}
	})
}
