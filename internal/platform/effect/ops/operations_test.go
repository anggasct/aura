package effectops_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/anggasct/aura/internal/platform/clikit"
	"github.com/anggasct/aura/internal/platform/command"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	"github.com/anggasct/aura/internal/platform/effect"
	effectops "github.com/anggasct/aura/internal/platform/effect/ops"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type effectsOpFixture struct {
	rig     *operationtest.Rig
	journal *effect.Journal
	clock   *durabletest.ManualClock
	seq     uint64
}

func newEffectsOpFixture(t *testing.T) *effectsOpFixture {
	t.Helper()
	db := operationtest.OpenDatabase(t)
	clock := durabletest.NewManualClock(operationtest.Epoch)
	journal, err := effect.NewJournal(db, effect.Options{
		Clock:  clock,
		Logger: slog.New(slog.DiscardHandler),
		Turns:  turnstore.NewTurnStore(db),
	})
	if err != nil {
		t.Fatalf("effect.NewJournal: %v", err)
	}
	ops, err := effectops.NewOperations(&effectops.OperationDeps{
		Journal: journal,
		Clock:   clock,
	})
	if err != nil {
		t.Fatalf("effectops.NewOperations: %v", err)
	}
	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Clock:    clock,
		Catalogs: []operation.Catalog{effectops.Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return ops.Bindings() },
	})
	return &effectsOpFixture{rig: rig, journal: journal, clock: clock}
}

func (f *effectsOpFixture) seedUnknownIntent(t *testing.T, key string) *effect.Intent {
	t.Helper()
	f.seq++
	prepared, err := f.journal.Prepare(t.Context(), &effect.PrepareRequest{
		SessionID:       operationtest.SessionID,
		TurnID:          "turn-eff",
		ToolCallID:      "call-" + key,
		IdempotencyKey:  key,
		Provider:        "telegram",
		Operation:       "send_message",
		Classification:  effect.ClassificationEffectful,
		Request:         json.RawMessage(`{"chat":"owner","secret_text":"never-show-this"}`),
		EventSequence:   f.seq,
		EventInvocation: "inv-eff",
		EventBranch:     "main",
		EventAuthor:     "agent",
	})
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	started, err := f.journal.Start(t.Context(), prepared.ID)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	unknown, err := f.journal.MarkUnknown(t.Context(), started.ID, started.LeaseToken)
	if err != nil {
		t.Fatalf("MarkUnknown: %v", err)
	}
	return unknown
}

func cliCall(input, stdin string) *operation.Call {
	call := &operation.Call{
		Caller: operation.Caller{
			Surface:     operation.SurfaceCLI,
			PrincipalID: principal.OwnerID,
			Class:       principal.ClassOwner,
		},
		Input: json.RawMessage(input),
	}
	if stdin != "" {
		call.Terminal = &operation.Terminal{In: strings.NewReader(stdin), Out: &bytes.Buffer{}}
	}
	return call
}

func chatCall(input, key string) *operation.Call {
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

func TestNewOperationsRejectsNilDeps(t *testing.T) {
	if _, err := effectops.NewOperations(nil); !fault.HasCode(err, effect.ErrorCodeInvalidArgument) {
		t.Fatalf("NewOperations(nil) = %v, want %s", err, effect.ErrorCodeInvalidArgument)
	}
	if _, err := effectops.NewOperations(&effectops.OperationDeps{}); !fault.HasCode(err, effect.ErrorCodeInvalidArgument) {
		t.Fatalf("NewOperations(empty) = %v, want %s", err, effect.ErrorCodeInvalidArgument)
	}
}

func TestEffectsListParityAcrossCLIAndChatAndAgent(t *testing.T) {
	f := newEffectsOpFixture(t)
	intent := f.seedUnknownIntent(t, "list-1")
	f.clock.Advance(45 * time.Second)

	cliResult, err := f.rig.Registry.Invoke(t.Context(), "effects.list", cliCall(`{"state":"unknown","limit":10}`, ""))
	if err != nil {
		t.Fatalf("CLI effects.list: %v", err)
	}
	chatResult, err := f.rig.Registry.Invoke(t.Context(), "effects.list", chatCall(`{"state":"unknown","limit":10}`, "chat-list-1"))
	if err != nil {
		t.Fatalf("chat effects.list: %v", err)
	}
	agentOutcome := f.rig.Execute(t.Context(), operationtest.RequestFor("aura_effects_list", json.RawMessage(`{"state":"unknown","limit":10}`), "agent-list-1"))
	if agentOutcome.Class != toolbroker.ResultOK {
		t.Fatalf("agent aura_effects_list = %+v, want ok", agentOutcome)
	}

	for surface, raw := range map[string]string{
		"cli":   string(cliResult.Data),
		"chat":  string(chatResult.Data),
		"agent": agentOutcome.Output,
	} {
		if strings.Contains(raw, "never-show-this") {
			t.Errorf("%s leaked request payload: %s", surface, raw)
		}
		var decoded struct {
			Rows []struct {
				ID             string `json:"id"`
				State          string `json:"state"`
				Provider       string `json:"provider"`
				Operation      string `json:"operation"`
				Classification string `json:"classification"`
				UpdatedAt      string `json:"updated_at"`
				Age            string `json:"age"`
			} `json:"rows"`
		}
		if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
			t.Fatalf("%s decode: %v (%s)", surface, err, raw)
		}
		if len(decoded.Rows) != 1 || decoded.Rows[0].ID != intent.ID || decoded.Rows[0].State != "unknown" || decoded.Rows[0].Provider != "telegram" || decoded.Rows[0].Age != "45s" {
			t.Errorf("%s rows = %+v", surface, decoded.Rows)
		}
	}
}

func TestEffectsApproveMarkAndRetryLifecycle(t *testing.T) {
	f := newEffectsOpFixture(t)
	first := f.seedUnknownIntent(t, "lifecycle-mark")
	second := f.seedUnknownIntent(t, "lifecycle-retry")

	approveOut, err := f.rig.Registry.Invoke(t.Context(), "effects.approve", cliCall(`{"id":"`+first.ID+`","action":"mark-failed","reason":"verified not delivered","expires":"10m"}`, ""))
	if err != nil {
		t.Fatalf("effects.approve mark: %v", err)
	}
	var approved struct {
		Token     string `json:"token"`
		ExpiresAt string `json:"expires_at"`
	}
	if err := json.Unmarshal(approveOut.Data, &approved); err != nil || approved.Token == "" || approved.ExpiresAt == "" {
		t.Fatalf("approve output = %s, %v", approveOut.Data, err)
	}

	markOut, err := f.rig.Registry.Invoke(t.Context(), "effects.mark", cliCall(`{"id":"`+first.ID+`","failed":true,"reason":"verified not delivered"}`, approved.Token+"\n"))
	if err != nil {
		t.Fatalf("effects.mark via stdin: %v", err)
	}
	var marked struct {
		ID    string `json:"id"`
		State string `json:"state"`
	}
	if err := json.Unmarshal(markOut.Data, &marked); err != nil || marked.ID != first.ID || marked.State != string(effect.StateFailed) {
		t.Fatalf("mark output = %s, %v", markOut.Data, err)
	}

	retryApproveOut, err := f.rig.Registry.Invoke(t.Context(), "effects.approve", cliCall(`{"id":"`+second.ID+`","action":"retry","reason":"safe to retry"}`, ""))
	if err != nil {
		t.Fatalf("effects.approve retry: %v", err)
	}
	var retryApproved struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(retryApproveOut.Data, &retryApproved); err != nil || retryApproved.Token == "" {
		t.Fatalf("retry approve output = %s, %v", retryApproveOut.Data, err)
	}
	retryOut, err := f.rig.Registry.Invoke(t.Context(), "effects.retry", cliCall(`{"id":"`+second.ID+`","approval_token":"`+retryApproved.Token+`"}`, ""))
	if err != nil {
		t.Fatalf("effects.retry: %v", err)
	}
	var retried struct {
		ID      string `json:"id"`
		RetryOf string `json:"retry_of"`
		State   string `json:"state"`
	}
	if err := json.Unmarshal(retryOut.Data, &retried); err != nil || retried.ID == "" || retried.RetryOf != second.ID || retried.State != string(effect.StatePrepared) {
		t.Fatalf("retry output = %s, %v", retryOut.Data, err)
	}
}

func TestEffectsValidationAndPreEffectRefusals(t *testing.T) {
	f := newEffectsOpFixture(t)
	intent := f.seedUnknownIntent(t, "validation-1")

	if _, err := f.rig.Registry.Invoke(t.Context(), "effects.approve", cliCall(`{"id":"`+intent.ID+`","action":"retry","reason":"   ","expires":"5m"}`, "")); !fault.HasCode(err, operation.ErrorCodeInputInvalid) {
		t.Fatalf("blank reason = %v, want %s", err, operation.ErrorCodeInputInvalid)
	}
	if _, err := f.rig.Registry.Invoke(t.Context(), "effects.approve", cliCall(`{"id":"`+intent.ID+`","action":"retry","reason":"ok","expires":"48h"}`, "")); !fault.HasCode(err, operation.ErrorCodeInputInvalid) {
		t.Fatalf("expires > 24h = %v, want %s", err, operation.ErrorCodeInputInvalid)
	}
	if _, err := f.rig.Registry.Invoke(t.Context(), "effects.approve", cliCall(`{"id":"`+intent.ID+`","action":"retry","reason":"ok","expires":"0s"}`, "")); !fault.HasCode(err, operation.ErrorCodeInputInvalid) {
		t.Fatalf("expires = 0s = %v, want %s", err, operation.ErrorCodeInputInvalid)
	}
	if _, err := f.rig.Registry.Invoke(t.Context(), "effects.mark", cliCall(`{"id":"`+intent.ID+`","succeeded":true,"failed":true,"reason":"ok","approval_token":"tok"}`, "")); !fault.HasCode(err, operation.ErrorCodeInputInvalid) {
		t.Fatalf("both succeeded and failed = %v, want %s", err, operation.ErrorCodeInputInvalid)
	}
	if _, err := f.rig.Registry.Invoke(t.Context(), "effects.mark", cliCall(`{"id":"`+intent.ID+`","reason":"ok","approval_token":"tok"}`, "")); !fault.HasCode(err, operation.ErrorCodeInputInvalid) {
		t.Fatalf("neither succeeded nor failed = %v, want %s", err, operation.ErrorCodeInputInvalid)
	}
	if _, err := f.rig.Registry.Invoke(t.Context(), "effects.list", cliCall(`{"state":"unknown","limit":0}`, "")); !fault.HasCode(err, operation.ErrorCodeInputInvalid) {
		t.Fatalf("limit = 0 = %v, want %s", err, operation.ErrorCodeInputInvalid)
	}
	if _, err := f.rig.Registry.Invoke(t.Context(), "effects.list", cliCall(`{"state":"unknown","limit":501}`, "")); !fault.HasCode(err, operation.ErrorCodeInputInvalid) {
		t.Fatalf("limit = 501 = %v, want %s", err, operation.ErrorCodeInputInvalid)
	}
	if _, err := f.rig.Registry.Invoke(t.Context(), "effects.mark", cliCall(`{"id":"`+intent.ID+`","failed":true,"reason":"ok"}`, "")); !fault.HasCode(err, operation.ErrorCodeInputInvalid) {
		t.Fatalf("missing token = %v, want %s", err, operation.ErrorCodeInputInvalid)
	}
	if _, err := f.rig.Registry.Invoke(t.Context(), "effects.mark", cliCall(`{"id":"`+intent.ID+`","failed":true,"reason":"ok","approval_token":""}`, "fallback-token\n")); !fault.HasCode(err, operation.ErrorCodeInputInvalid) {
		t.Fatalf("empty approval_token = %v, want %s", err, operation.ErrorCodeInputInvalid)
	}
	emptyTokenFile := filepath.Join(t.TempDir(), "empty-token")
	if err := os.WriteFile(emptyTokenFile, nil, 0o600); err != nil {
		t.Fatalf("write empty token file: %v", err)
	}
	cmds, err := operation.Commands([]operation.Catalog{effectops.Catalog()}, func(cmd *cobra.Command, _ *operation.Descriptor, run func(context.Context, operation.Invoker) error) error {
		return run(cmd.Context(), f.rig.Registry)
	})
	if err != nil {
		t.Fatalf("operation.Commands: %v", err)
	}
	cmds[0].SetIn(bytes.NewBufferString("fallback-token\n"))
	cmds[0].SetOut(&bytes.Buffer{})
	cmds[0].SetErr(&bytes.Buffer{})
	cmds[0].SetArgs([]string{"mark", intent.ID, "--failed", "--reason", "ok", "--approval-token-file", emptyTokenFile})
	if err := cmds[0].ExecuteContext(t.Context()); !clikit.IsUsageError(err) {
		t.Fatalf("empty --approval-token-file error = %v, want usage error", err)
	}
	if _, err := f.rig.Registry.Invoke(t.Context(), "effects.prune", cliCall(`{"before":"not-a-timestamp"}`, "")); !fault.HasCode(err, operation.ErrorCodeInputInvalid) {
		t.Fatalf("invalid before = %v, want %s", err, operation.ErrorCodeInputInvalid)
	}

	retryCases := []struct {
		name     string
		id       string
		token    string
		wantCode effect.ErrorCode
	}{
		{name: "invalid token", id: intent.ID, token: "bogus-token", wantCode: effect.ErrorCodeApprovalInvalid},
	}
	for _, tc := range retryCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := f.rig.Registry.Invoke(t.Context(), "effects.retry", cliCall(`{"id":"`+tc.id+`","approval_token":"`+tc.token+`"}`, ""))
			if !fault.HasCode(err, tc.wantCode) {
				t.Fatalf("effects.retry = %v, want %s", err, tc.wantCode)
			}
			if strings.Count(err.Error(), string(tc.wantCode)) != 1 {
				t.Errorf("error %q should print code %s once", err.Error(), tc.wantCode)
			}
		})
	}

	approveOut, err := f.rig.Registry.Invoke(t.Context(), "effects.approve", cliCall(`{"id":"`+intent.ID+`","action":"retry","reason":"expire test","expires":"1m"}`, ""))
	if err != nil {
		t.Fatalf("approve: %v", err)
	}
	var approved struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(approveOut.Data, &approved); err != nil {
		t.Fatalf("decode: %v", err)
	}
	f.clock.Advance(2 * time.Minute)
	if _, err := f.rig.Registry.Invoke(t.Context(), "effects.retry", cliCall(`{"id":"`+intent.ID+`","approval_token":"`+approved.Token+`"}`, "")); !fault.HasCode(err, effect.ErrorCodeApprovalExpired) {
		t.Fatalf("expired token = %v, want %s", err, effect.ErrorCodeApprovalExpired)
	}
}

func TestEffectsPruneAndWriteGuard(t *testing.T) {
	f := newEffectsOpFixture(t)
	intent := f.seedUnknownIntent(t, "prune-1")
	if _, err := f.rig.DB.ExecContext(t.Context(), `
		UPDATE effect_intent
		SET state = 'succeeded', finished_at = '2000-01-01T00:00:00Z', updated_at = '2000-01-01T00:00:00Z'
		WHERE id = ?`, intent.ID); err != nil {
		t.Fatalf("age intent: %v", err)
	}

	operationtest.RequireWritesOnlyInCommit(t, &operationtest.WriteProbe{
		Registry: f.rig.Registry,
		DB:       f.rig.DB,
		ID:       "effects.prune",
		Input:    json.RawMessage(`{}`),
	})

	audited := f.seedUnknownIntent(t, "prune-audit-1")
	if _, err := f.journal.ResolveByOperator(t.Context(), &effect.OperatorResolutionRequest{
		IntentID:  audited.ID,
		Succeeded: true,
		OwnerID:   operationtest.OwnerID,
		Reason:    "old audit",
	}); err != nil {
		t.Fatalf("ResolveByOperator: %v", err)
	}
	if _, err := f.rig.DB.ExecContext(t.Context(), `
		UPDATE effect_intent
		SET finished_at = '2000-01-01T00:00:00Z', updated_at = '2000-01-01T00:00:00Z'
		WHERE id = ?`, audited.ID); err != nil {
		t.Fatalf("age audited intent: %v", err)
	}
	if _, err := f.rig.DB.ExecContext(t.Context(), `
		UPDATE effect_approval
		SET issued_at = '2000-01-01T00:00:00Z', expires_at = '2000-01-01T00:00:00Z', consumed_at = '2000-01-01T00:00:00Z'
		WHERE intent_id = ?`, audited.ID); err != nil {
		t.Fatalf("age audited approval: %v", err)
	}
	pruneOut, err := f.rig.Registry.Invoke(t.Context(), "effects.prune", cliCall(`{}`, ""))
	if err != nil {
		t.Fatalf("effects.prune: %v", err)
	}
	var report struct {
		Deleted         int `json:"deleted"`
		DeletedAudits   int `json:"deleted_audits"`
		PreservedAudits int `json:"preserved_audits"`
	}
	if err := json.Unmarshal(pruneOut.Data, &report); err != nil {
		t.Fatalf("decode prune report %s: %v", pruneOut.Data, err)
	}
	if report.Deleted != 0 || report.DeletedAudits != 1 || report.PreservedAudits != 0 {
		t.Fatalf("prune report = %+v, want Deleted=0 DeletedAudits=1 PreservedAudits=0", report)
	}

	listOut, err := f.rig.Registry.Invoke(t.Context(), "effects.list", cliCall(`{"state":"succeeded"}`, ""))
	if err != nil {
		t.Fatalf("list after prune: %v", err)
	}
	if strings.Contains(string(listOut.Data), intent.ID) {
		t.Fatalf("pruned intent still listed: %s", listOut.Data)
	}
}

func TestEffectsChatScopeOwnerAndRedelivery(t *testing.T) {
	f := newEffectsOpFixture(t)
	intent := f.seedUnknownIntent(t, "chat-1")
	if _, err := f.rig.DB.ExecContext(t.Context(), `
		UPDATE effect_intent
		SET state = 'succeeded', finished_at = '2000-01-01T00:00:00Z', updated_at = '2000-01-01T00:00:00Z'
		WHERE id = ?`, intent.ID); err != nil {
		t.Fatalf("age intent: %v", err)
	}

	chat, err := operation.NewChat(&operation.ChatDeps{Registry: f.rig.Registry})
	if err != nil {
		t.Fatalf("NewChat: %v", err)
	}

	for _, verb := range []string{"approve", "mark", "retry"} {
		plan := chat.Plan("effects", []string{verb, intent.ID})
		if plan.Refusal == nil || !strings.Contains(strings.Join(plan.Refusal.Lines, " "), string(operation.ErrorCodeNotExposed)) {
			t.Errorf("chat /effects %s plan = %+v, want %s", verb, plan, operation.ErrorCodeNotExposed)
		}
	}

	plan := chat.Plan("effects", []string{"prune"})
	if plan.Refusal != nil {
		t.Fatalf("Plan(/effects prune) refused: %+v", plan.Refusal)
	}

	groupCaller := &command.Caller{
		PrincipalID: operationtest.OwnerID,
		Class:       principal.ClassOwner,
		SessionID:   operationtest.SessionID,
		Direct:      false,
	}
	groupReply := chat.Run(t.Context(), &command.OperationRun{Caller: groupCaller, Plan: &plan, IdempotencyKey: "chat-group-1"})
	if groupReply.Code != command.ErrorCodeDenied {
		t.Fatalf("group chat prune = %+v, want denied", groupReply)
	}

	guestCaller := &command.Caller{
		PrincipalID: "trusted-user",
		Class:       principal.ClassTrusted,
		SessionID:   operationtest.SessionID,
		Direct:      true,
	}
	guestReply := chat.Run(t.Context(), &command.OperationRun{Caller: guestCaller, Plan: &plan, IdempotencyKey: "chat-guest-1"})
	if guestReply.Code != command.ErrorCodeDenied {
		t.Fatalf("non-owner chat prune = %+v, want denied", guestReply)
	}

	ownerCaller := &command.Caller{
		PrincipalID: operationtest.OwnerID,
		Class:       principal.ClassOwner,
		SessionID:   operationtest.SessionID,
		Direct:      true,
	}
	first := chat.Run(t.Context(), &command.OperationRun{Caller: ownerCaller, Plan: &plan, IdempotencyKey: "chat-prune-1"})
	if first.Code != "" || !strings.Contains(strings.Join(first.Lines, "\n"), "deleted: 1") {
		t.Fatalf("first chat prune = %+v, want deleted: 1", first)
	}
	redelivered := chat.Run(t.Context(), &command.OperationRun{Caller: ownerCaller, Plan: &plan, IdempotencyKey: "chat-prune-1"})
	if redelivered.Code != "" || strings.Join(redelivered.Lines, "\n") != strings.Join(first.Lines, "\n") {
		t.Fatalf("redelivered chat prune = %+v, want same lines as %+v", redelivered, first)
	}
}

type staticReconciler struct {
	evidence effect.Evidence
	err      error
}

func (r staticReconciler) Reconcile(context.Context, *effect.Intent) (effect.Evidence, error) {
	return r.evidence, r.err
}

func TestEffectsReconcileLifecycle(t *testing.T) {
	cmds, err := operation.Commands([]operation.Catalog{effectops.Catalog()}, func(_ *cobra.Command, _ *operation.Descriptor, _ func(context.Context, operation.Invoker) error) error {
		return nil
	})
	if err != nil {
		t.Fatalf("operation.Commands: %v", err)
	}
	if len(cmds) != 1 || cmds[0].Name() != "effects" {
		t.Fatalf("commands = %v, want single effects group", cmds)
	}
	if sub, _, err := cmds[0].Find([]string{"reconcile", "eff-1"}); err != nil || sub.Name() != "reconcile" {
		t.Fatalf("Find(reconcile) = %v, %v; want reconcile subcommand", sub, err)
	}

	db := operationtest.OpenDatabase(t)
	clock := durabletest.NewManualClock(time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC))
	journal, err := effect.NewJournal(db, effect.Options{Clock: clock, Turns: turnstore.NewTurnStore(db)})
	if err != nil {
		t.Fatalf("NewJournal: %v", err)
	}
	executor, err := effect.NewExecutor(journal)
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}
	reconcilers := effect.NewReconcilerRegistry()
	if err := reconcilers.Register("custom", "sync", nil, staticReconciler{
		evidence: effect.Evidence{Definitive: true, Succeeded: true, Receipt: json.RawMessage(`{"ok":true}`)},
	}); err != nil {
		t.Fatalf("Register reconciler: %v", err)
	}
	if err := reconcilers.Register("custom", "inconclusive", nil, staticReconciler{
		evidence: effect.Evidence{Definitive: false},
	}); err != nil {
		t.Fatalf("Register inconclusive reconciler: %v", err)
	}
	ops, err := effectops.NewOperations(&effectops.OperationDeps{
		Journal:     journal,
		Executor:    executor,
		Reconcilers: reconcilers,
		Clock:       clock,
	})
	if err != nil {
		t.Fatalf("NewOperations: %v", err)
	}
	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Clock:    clock,
		Catalogs: []operation.Catalog{effectops.Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return ops.Bindings() },
	})

	startIntent := func(provider, op, key string) *effect.Intent {
		t.Helper()
		prep, err := journal.Prepare(t.Context(), &effect.PrepareRequest{
			SessionID:        operationtest.SessionID,
			IdempotencyKey:   key,
			Provider:         provider,
			Operation:        op,
			Classification:   effect.ClassificationEffectful,
			Request:          json.RawMessage(`{"k":"` + key + `"}`),
			EventKind:        effect.EventKindChannelRequested,
			AllocateSequence: true,
		})
		if err != nil {
			t.Fatalf("Prepare: %v", err)
		}
		started, err := journal.Start(t.Context(), prep.ID)
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		return started
	}

	reconcileCall := func(id, key string) *operation.Call {
		call := cliCall(`{"id":"`+id+`"}`, "")
		call.IdempotencyKey = key
		return call
	}

	live := startIntent("custom", "sync", "k-live")
	if _, err := rig.Registry.Invoke(t.Context(), "effects.reconcile", reconcileCall(live.ID, "cli:rec-live")); !fault.HasCode(err, effect.ErrorCodeInProgress) {
		t.Fatalf("reconcile live started = %v, want %s", err, effect.ErrorCodeInProgress)
	}

	unsupported := startIntent("builtin-tools", "code_execute", "k-unsup")
	inconclusive := startIntent("custom", "inconclusive", "k-inconc")
	clock.Advance(61 * time.Second)

	res, err := rig.Registry.Invoke(t.Context(), "effects.reconcile", reconcileCall(live.ID, "cli:rec-ok"))
	if err != nil || !strings.Contains(string(res.Data), `"state":"succeeded"`) || !strings.Contains(string(res.Data), `"resolved":true`) {
		t.Fatalf("reconcile expired supported = %s, %v", res.Data, err)
	}

	inconcRes, err := rig.Registry.Invoke(t.Context(), "effects.reconcile", reconcileCall(inconclusive.ID, "cli:rec-inconc"))
	if err != nil || !strings.Contains(string(inconcRes.Data), `"state":"unknown"`) || !strings.Contains(string(inconcRes.Data), `"resolved":false`) {
		t.Fatalf("reconcile inconclusive = %s, %v; want state=unknown resolved=false", inconcRes.Data, err)
	}
	gotInconc, err := journal.Get(t.Context(), inconclusive.ID)
	if err != nil || gotInconc.State != effect.StateUnknown {
		t.Fatalf("inconclusive intent after reconcile = %+v, %v; want unknown", gotInconc, err)
	}

	if _, err := rig.Registry.Invoke(t.Context(), "effects.reconcile", reconcileCall(unsupported.ID, "cli:rec-unsup")); !fault.HasCode(err, effect.ErrorCodeReconciliationUnsupported) {
		t.Fatalf("reconcile unsupported = %v, want %s", err, effect.ErrorCodeReconciliationUnsupported)
	}
	gotUnsup, err := journal.Get(t.Context(), unsupported.ID)
	if err != nil || gotUnsup.State != effect.StateUnknown {
		t.Fatalf("unsupported intent after reconcile = %+v, %v; want unknown", gotUnsup, err)
	}
}
