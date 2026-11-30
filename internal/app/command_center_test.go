package app

import (
	"context"
	"encoding/json"
	"log/slog"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/child"
	"github.com/anggasct/aura/internal/modules/commandcenter"
	"github.com/anggasct/aura/internal/modules/fetch"
	"github.com/anggasct/aura/internal/modules/filesystem"
	"github.com/anggasct/aura/internal/platform/approval"
	cc "github.com/anggasct/aura/internal/platform/commandcenter"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type fakeAppCCLauncher struct {
	t       *testing.T
	db      func(string)
	views   map[string]commandcenter.WorkerStateView
	spawned []commandcenter.WorkerSpawnRequest
}

func (f *fakeAppCCLauncher) SpawnWorker(_ context.Context, req *commandcenter.WorkerSpawnRequest) (commandcenter.WorkerSpawnResult, error) {
	f.spawned = append(f.spawned, *req)
	childID := "ch-" + req.WorkerName
	childSess := "sess-" + req.WorkerName
	f.db(childSess)
	if f.views == nil {
		f.views = make(map[string]commandcenter.WorkerStateView)
	}
	state := "running"
	output := ""
	if req.Role == cc.WorkerRoleVerifier {
		state = "succeeded"
		output = `{"verdict":"APPROVED","summary":"all clear","findings":[]}`
	}
	f.views[childID] = commandcenter.WorkerStateView{
		ChildID:        childID,
		ChildSessionID: childSess,
		State:          state,
		ResultOutput:   output,
	}
	return commandcenter.WorkerSpawnResult{
		ChildID:        childID,
		ChildSessionID: childSess,
		AgentID:        "main",
		State:          state,
	}, nil
}

func (f *fakeAppCCLauncher) MessageWorker(context.Context, string, string, string, bool, bool, string) error {
	return nil
}

func (f *fakeAppCCLauncher) CancelWorker(_ context.Context, childID string) (string, error) {
	if v, ok := f.views[childID]; ok {
		v.State = "cancelled"
		f.views[childID] = v
	}
	return "cancelled", nil
}

func (f *fakeAppCCLauncher) GetWorker(_ context.Context, childID string) (commandcenter.WorkerStateView, bool, error) {
	v, ok := f.views[childID]
	return v, ok, nil
}

func (f *fakeAppCCLauncher) SubscribeSettlements(func(childID string)) func() { return func() {} }

type staticAgentTools struct {
	tools []string
}

func (s staticAgentTools) EffectiveOwnerTools(string) ([]string, bool) {
	return s.tools, true
}

func TestCommandCenterToolsBrokerAndVerifierIntegration(t *testing.T) {
	db := sqlitetest.OpenMigrated(t, Schemas()...)
	seedSession := func(id string) {
		now := sqlite.FormatTime(time.Now().UTC())
		if _, err := db.ExecContext(t.Context(),
			`INSERT INTO session (id, owner_id, agent_id, created_at, updated_at) VALUES (?, 'owner', 'main', ?, ?)`,
			id, now, now,
		); err != nil {
			t.Fatalf("seed session %q: %v", id, err)
		}
	}
	seedSession("sess-cc")

	var approvalPrompts int
	broker, err := toolbroker.New(&toolbroker.Options{
		HostCapabilities:  []string{"workspace-read", "workspace-write", "public-web"},
		ApprovalReachable: func(string) bool { return true },
		ApprovalDecider: func(_ context.Context, _ *toolbroker.ApprovalPrompt) (bool, error) {
			approvalPrompts++
			return true, nil
		},
	})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}

	noop := func(context.Context, *toolbroker.ToolRequest, approval.Constraints) (toolbroker.ToolResult, error) {
		return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: json.RawMessage(`{}`)}, nil
	}
	if err := broker.RegisterProvider(filesystem.NewToolProvider(map[string]toolbroker.Adapter{
		filesystem.ReadFileToolName + "@" + tools.Version:  noop,
		filesystem.WriteFileToolName + "@" + tools.Version: noop,
	})); err != nil {
		t.Fatalf("RegisterProvider(fs): %v", err)
	}
	fetchDef := fetch.ToolDefinition()
	if err := broker.RegisterProvider(staticCCProvider{
		regs: []toolbroker.ToolRegistration{{
			Definition: fetchDef,
			Rule:       toolbroker.DefaultRule(&fetchDef),
			Adapter:    noop,
		}},
	}); err != nil {
		t.Fatalf("RegisterProvider(fetch): %v", err)
	}

	launcher := &fakeAppCCLauncher{t: t, db: seedSession}
	cfg := commandcenter.Default()
	cfg.Enabled = true
	mod, err := commandcenter.New(&commandcenter.ModuleDeps{
		Config:     cfg,
		DB:         db,
		Launcher:   launcher,
		Inspector:  commandCenterToolInspector{broker: broker},
		AgentTools: staticAgentTools{tools: []string{"read_file", "write_file", "web_fetch"}},
		Logger:     slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("commandcenter.New: %v", err)
	}
	if err := broker.RegisterProvider(mod); err != nil {
		t.Fatalf("RegisterProvider(commandcenter): %v", err)
	}

	startRes, err := broker.Execute(t.Context(), &toolbroker.ToolRequest{
		RequestID:      "req-start",
		TurnID:         "turn-1",
		SessionID:      "sess-cc",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		AgentID:        "main",
		Origin:         turn.OriginTerminal,
		ToolName:       commandcenter.StartRunToolName,
		ToolVersion:    tools.Version,
		Arguments:      json.RawMessage(`{"title":"App Mission"}`),
		Trust:          approval.TrustOwnerInput,
		IdempotencyKey: "idem-start",
	})
	if err != nil {
		t.Fatalf("cc_start_run: %v", err)
	}
	var started cc.CommandCenterSnapshot
	if err := json.Unmarshal(startRes.Output, &started); err != nil {
		t.Fatalf("unmarshal start: %v", err)
	}

	spawnArgs, err := json.Marshal(map[string]any{
		"run_id":       started.RunID,
		"worker_name":  "spec-1",
		"task":         "Gather facts",
		"capabilities": []string{"read_file"},
	})
	if err != nil {
		t.Fatalf("marshal spawn args: %v", err)
	}
	if _, err := broker.Execute(t.Context(), &toolbroker.ToolRequest{
		RequestID:      "req-spawn",
		TurnID:         "turn-1",
		SessionID:      "sess-cc",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		AgentID:        "main",
		Origin:         turn.OriginTerminal,
		ToolName:       commandcenter.SpawnWorkerToolName,
		ToolVersion:    tools.Version,
		Arguments:      spawnArgs,
		Trust:          approval.TrustOwnerInput,
		IdempotencyKey: "idem-spawn",
	}); err != nil {
		t.Fatalf("cc_spawn_worker: %v", err)
	}

	postArgs, err := json.Marshal(map[string]any{
		"run_id": started.RunID,
		"body":   "@coordinator [done] checked files",
	})
	if err != nil {
		t.Fatalf("marshal post args: %v", err)
	}
	postRes, err := broker.Execute(t.Context(), &toolbroker.ToolRequest{
		RequestID:      "req-post",
		TurnID:         "turn-child",
		SessionID:      "sess-spec-1",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		AgentID:        "main",
		Origin:         turn.OriginChild,
		Unattended:     true,
		Tainted:        true,
		TaintSource:    "web_fetch",
		ToolName:       commandcenter.PostMessageToolName,
		ToolVersion:    tools.Version,
		Arguments:      postArgs,
		Trust:          approval.TrustDerivedUntrusted,
		IdempotencyKey: "idem-post",
	})
	if err != nil {
		t.Fatalf("tainted unattended child cc_post_message: %v", err)
	}
	if !postRes.Untrusted {
		t.Fatal("expected cc_post_message from tainted child to return Untrusted == true")
	}

	verifyArgs, err := json.Marshal(map[string]any{
		"run_id":           started.RunID,
		"proposal_summary": "Final plan",
	})
	if err != nil {
		t.Fatalf("marshal verify args: %v", err)
	}
	verifyRes, err := broker.Execute(t.Context(), &toolbroker.ToolRequest{
		RequestID:      "req-verify",
		TurnID:         "turn-2",
		SessionID:      "sess-cc",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		AgentID:        "main",
		Origin:         turn.OriginTerminal,
		Unattended:     true,
		Tainted:        true,
		TaintSource:    "command_center",
		ToolName:       commandcenter.VerifyProposalToolName,
		ToolVersion:    tools.Version,
		Arguments:      verifyArgs,
		Trust:          approval.TrustDerivedUntrusted,
		IdempotencyKey: "idem-verify",
	})
	if err != nil {
		t.Fatalf("tainted cc_verify_proposal should not require approval: %v", err)
	}
	if approvalPrompts != 0 {
		t.Fatalf("approvalPrompts = %d, want 0 for cc_post_message + cc_verify_proposal", approvalPrompts)
	}
	if !verifyRes.Untrusted {
		t.Fatal("expected tainted cc_verify_proposal to return Untrusted == true")
	}

	if _, err := broker.Execute(t.Context(), &toolbroker.ToolRequest{
		RequestID:      "req-spawn-child-denied",
		TurnID:         "turn-child",
		SessionID:      "sess-spec-1",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		AgentID:        "main",
		Origin:         turn.OriginChild,
		ToolName:       commandcenter.SpawnWorkerToolName,
		ToolVersion:    tools.Version,
		Arguments:      spawnArgs,
		Trust:          approval.TrustDerivedUntrusted,
		IdempotencyKey: "idem-spawn-denied",
	}); !fault.HasCode(err, toolbroker.ResultToolTierDenied) {
		t.Fatalf("child cc_spawn_worker err = %v, want tool_tier_denied", err)
	}
}

type staticCCProvider struct {
	regs []toolbroker.ToolRegistration
}

func (p staticCCProvider) Tools() []toolbroker.ToolRegistration { return p.regs }

func TestChildCommandCenterLauncherRealStarterAndChildTaint(t *testing.T) {
	db := sqlitetest.OpenMigrated(t, Schemas()...)
	now := time.Date(2026, 12, 1, 16, 0, 0, 0, time.UTC)
	if _, err := db.ExecContext(t.Context(),
		`INSERT INTO session (id, owner_id, agent_id, created_at, updated_at) VALUES (?, ?, 'main', ?, ?)`,
		"sess-parent", principal.OwnerID, sqlite.FormatTime(now), sqlite.FormatTime(now),
	); err != nil {
		t.Fatalf("seed parent session: %v", err)
	}

	fakeRuntime := durabletest.NewFake()
	fakeRuntime.RegisterHandler(child.HandlerName, func(context.Context, durable.Invocation) error {
		return nil
	})
	childCfg := child.Default()
	childCfg.Enabled = true
	sessions := turnstore.NewSessionService(db)
	events := turnstore.NewEventStore(db)
	childMod, err := child.New(&child.ModuleDeps{
		DB:       db,
		Config:   childCfg,
		Sessions: sessions,
		Events:   events,
		Runtime:  fakeRuntime,
		Logger:   slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("child.New: %v", err)
	}
	svc, err := child.NewService(childMod.Registry())
	if err != nil {
		t.Fatalf("child.NewService: %v", err)
	}
	durableLauncher, err := child.AdaptRuntime(fakeRuntime)
	if err != nil {
		t.Fatalf("child.AdaptRuntime: %v", err)
	}
	starter, err := child.NewStarter(svc, durableLauncher, nil)
	if err != nil {
		t.Fatalf("child.NewStarter: %v", err)
	}
	canceller, err := child.NewDurableCanceller(fakeRuntime)
	if err != nil {
		t.Fatalf("child.NewDurableCanceller: %v", err)
	}
	launcher := &childCommandCenterLauncher{
		childMod:    childMod,
		starter:     starter,
		canceller:   canceller,
		taintReader: turnstore.NewTaintReader(db),
		cfg:         childCfg,
	}

	spawnRes, err := launcher.SpawnWorker(t.Context(), &commandcenter.WorkerSpawnRequest{
		RunID:                    "cc-real-1",
		WorkerName:               "spec-real",
		Role:                     cc.WorkerRoleSpecialist,
		IdempotencyKey:           "idem-real-spec",
		ParentSessionID:          "sess-parent",
		ParentTurnID:             "turn-1",
		ParentInvocation:         "inv-1",
		OwnerID:                  principal.OwnerID,
		ParentOrigin:             turn.OriginTerminal,
		Task:                     "Inspect workspace",
		ParentCapabilities:       []string{"read_file"},
		RequestedCapabilities:    []string{"read_file"},
		BudgetTokens:             1000,
		BudgetCostMicros:         5000,
		BudgetTools:              5,
		Timeout:                  time.Minute,
		Background:               true,
		SuppressCompletionWakeup: true,
	})
	if err != nil {
		t.Fatalf("SpawnWorker(specialist): %v", err)
	}
	if spawnRes.ChildID == "" || spawnRes.ChildSessionID != "child:"+spawnRes.ChildID {
		t.Fatalf("unexpected spawn result: %+v", spawnRes)
	}

	view, found, err := launcher.GetWorker(t.Context(), spawnRes.ChildID)
	if err != nil || !found {
		t.Fatalf("GetWorker(clean) = (%+v, %v, %v)", view, found, err)
	}
	if view.Tainted {
		t.Fatal("expected clean child worker to report Tainted == false")
	}

	if _, err := events.AppendSequenced(t.Context(), spawnRes.ChildSessionID, &turn.Event{
		ID:            "ev-child-taint-1",
		SessionID:     spawnRes.ChildSessionID,
		TurnID:        "child-turn-1",
		Author:        "system",
		Kind:          turn.EventKindSessionTainted,
		SchemaVersion: 1,
		Payload:       json.RawMessage(`{"source":"web_fetch","detail":"untrusted fetch"}`),
		CreatedAt:     now,
	}); err != nil {
		t.Fatalf("append child taint event: %v", err)
	}

	viewAfter, found, err := launcher.GetWorker(t.Context(), spawnRes.ChildID)
	if err != nil || !found {
		t.Fatalf("GetWorker(tainted) = (%+v, %v, %v)", viewAfter, found, err)
	}
	if !viewAfter.Tainted {
		t.Fatal("expected child worker with tainted child session to report Tainted == true")
	}
}
