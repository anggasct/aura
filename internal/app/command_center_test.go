package app

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/child"
	"github.com/anggasct/aura/internal/modules/commandcenter"
	"github.com/anggasct/aura/internal/modules/fetch"
	"github.com/anggasct/aura/internal/modules/filesystem"
	"github.com/anggasct/aura/internal/modules/limitation"
	"github.com/anggasct/aura/internal/platform/approval"
	cc "github.com/anggasct/aura/internal/platform/commandcenter"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/server"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type fakeAppCCLauncher struct {
	t              *testing.T
	db             func(string)
	views          map[string]commandcenter.WorkerStateView
	spawned        []commandcenter.WorkerSpawnRequest
	verifierOutput string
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
		if f.verifierOutput != "" {
			output = f.verifierOutput
		}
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

func (s staticAgentTools) EffectiveDelegatedTools(string, string) ([]string, bool) {
	return s.tools, true
}

func TestCommandCenterToolsBrokerAndVerifierIntegration(t *testing.T) {
	t.Parallel()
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
		Inspector:  commandCenterToolInspector{broker: broker, activeCapabilities: []string{"workspace-read", "workspace-write"}},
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
		"run_id":      started.RunID,
		"worker_name": "spec-1",
		"task":        "Gather facts",
		"tools":       []string{"read_file"},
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
	t.Parallel()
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

type mapAgentTools struct {
	byAgent map[string][]string
}

func (m mapAgentTools) EffectiveOwnerTools(agentID string) ([]string, bool) {
	caps, ok := m.byAgent[agentID]
	return caps, ok
}

func (m mapAgentTools) EffectiveDelegatedTools(parentAgentID, targetAgentID string) ([]string, bool) {
	p, ok := m.byAgent[parentAgentID]
	if !ok {
		return nil, false
	}
	t, ok := m.byAgent[targetAgentID]
	if !ok {
		return nil, false
	}
	tSet := make(map[string]struct{}, len(t))
	for _, item := range t {
		tSet[item] = struct{}{}
	}
	var out []string
	for _, item := range p {
		if _, ok := tSet[item]; ok {
			out = append(out, item)
		}
	}
	return out, true
}

func mustMarshalCCJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	return raw
}

func TestCommandCenterApprovedVerdictDoesNotBypassApprovalAndReadBoardTaint(t *testing.T) {
	t.Parallel()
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
	seedSession("sess-bypass")

	var approvalPrompts int
	effects, err := newChannelEffects(db, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("newChannelEffects: %v", err)
	}
	broker, err := toolbroker.New(&toolbroker.Options{
		Effects:           effects,
		HostCapabilities:  []string{"workspace-read", "workspace-write"},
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
	launcher := &fakeAppCCLauncher{t: t, db: seedSession}
	cfg := commandcenter.Default()
	cfg.Enabled = true
	mod, err := commandcenter.New(&commandcenter.ModuleDeps{
		Config:     cfg,
		DB:         db,
		Launcher:   launcher,
		Inspector:  commandCenterToolInspector{broker: broker, activeCapabilities: []string{"workspace-read", "workspace-write"}},
		AgentTools: staticAgentTools{tools: []string{"read_file", "write_file"}},
		Logger:     slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("commandcenter.New: %v", err)
	}
	if err := broker.RegisterProvider(mod); err != nil {
		t.Fatalf("RegisterProvider(cc): %v", err)
	}

	startRes, err := broker.Execute(t.Context(), &toolbroker.ToolRequest{
		RequestID:      "req-start",
		TurnID:         "turn-1",
		SessionID:      "sess-bypass",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		AgentID:        "main",
		Origin:         turn.OriginTerminal,
		ToolName:       commandcenter.StartRunToolName,
		ToolVersion:    tools.Version,
		Arguments:      json.RawMessage(`{"title":"Approval Invariant"}`),
		Trust:          approval.TrustOwnerInput,
		IdempotencyKey: "idem-start-b",
	})
	if err != nil {
		t.Fatalf("cc_start_run: %v", err)
	}
	var started cc.CommandCenterSnapshot
	if err := json.Unmarshal(startRes.Output, &started); err != nil {
		t.Fatalf("unmarshal start: %v", err)
	}

	spawnArgs := mustMarshalCCJSON(t, map[string]any{
		"run_id":      started.RunID,
		"worker_name": "w-taint",
		"task":        "Fetch data",
		"tools":       []string{"read_file"},
	})
	if _, err := broker.Execute(t.Context(), &toolbroker.ToolRequest{
		RequestID:      "req-spawn",
		TurnID:         "turn-1",
		SessionID:      "sess-bypass",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		AgentID:        "main",
		Origin:         turn.OriginTerminal,
		ToolName:       commandcenter.SpawnWorkerToolName,
		ToolVersion:    tools.Version,
		Arguments:      spawnArgs,
		Trust:          approval.TrustOwnerInput,
		IdempotencyKey: "idem-spawn-b",
	}); err != nil {
		t.Fatalf("cc_spawn_worker: %v", err)
	}

	postArgs := mustMarshalCCJSON(t, map[string]any{
		"run_id": started.RunID,
		"body":   "@coordinator tainted findings",
	})
	if _, err := broker.Execute(t.Context(), &toolbroker.ToolRequest{
		RequestID:      "req-post",
		TurnID:         "turn-child",
		SessionID:      "sess-w-taint",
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
		IdempotencyKey: "idem-post-b",
	}); err != nil {
		t.Fatalf("cc_post_message: %v", err)
	}

	readArgs := mustMarshalCCJSON(t, map[string]any{"run_id": started.RunID})
	readRes, err := broker.Execute(t.Context(), &toolbroker.ToolRequest{
		RequestID:      "req-read",
		TurnID:         "turn-2",
		SessionID:      "sess-bypass",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		AgentID:        "main",
		Origin:         turn.OriginTerminal,
		Tainted:        false,
		ToolName:       commandcenter.ReadBoardToolName,
		ToolVersion:    tools.Version,
		Arguments:      readArgs,
		Trust:          approval.TrustOwnerInput,
		IdempotencyKey: "idem-read-b",
	})
	if err != nil {
		t.Fatalf("cc_read_board: %v", err)
	}
	if !readRes.Untrusted {
		t.Fatal("clean coordinator reading tainted board must return Untrusted == true")
	}

	verifyArgs := mustMarshalCCJSON(t, map[string]any{
		"run_id":           started.RunID,
		"proposal_summary": "Ready to write",
	})
	if _, err := broker.Execute(t.Context(), &toolbroker.ToolRequest{
		RequestID:      "req-verify",
		TurnID:         "turn-2",
		SessionID:      "sess-bypass",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		AgentID:        "main",
		Origin:         turn.OriginTerminal,
		Tainted:        true,
		TaintSource:    "command_center",
		ToolName:       commandcenter.VerifyProposalToolName,
		ToolVersion:    tools.Version,
		Arguments:      verifyArgs,
		Trust:          approval.TrustDerivedUntrusted,
		IdempotencyKey: "idem-verify-b",
	}); err != nil {
		t.Fatalf("cc_verify_proposal: %v", err)
	}
	if approvalPrompts != 0 {
		t.Fatalf("approvalPrompts before write_file = %d, want 0", approvalPrompts)
	}

	if _, err := broker.Execute(t.Context(), &toolbroker.ToolRequest{
		RequestID:      "req-write",
		TurnID:         "turn-2",
		SessionID:      "sess-bypass",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		AgentID:        "main",
		Origin:         turn.OriginTerminal,
		Tainted:        true,
		TaintSource:    "command_center",
		ToolName:       filesystem.WriteFileToolName,
		ToolVersion:    tools.Version,
		Arguments:      json.RawMessage(`{"path":"out.txt","content":"hello"}`),
		Trust:          approval.TrustDerivedUntrusted,
		IdempotencyKey: "idem-write-b",
		EventSequence:  1,
	}); err != nil {
		t.Fatalf("write_file: %v", err)
	}
	if approvalPrompts != 1 {
		t.Fatalf("approvalPrompts after write_file = %d, want 1 (APPROVED verdict must never bypass approval)", approvalPrompts)
	}
}

func TestCommandCenterSpawnWorkerGrantEscalationAndPersonaIntersection(t *testing.T) {
	t.Parallel()
	db := sqlitetest.OpenMigrated(t, Schemas()...)
	now := time.Date(2026, 12, 1, 16, 30, 0, 0, time.UTC)
	if _, err := db.ExecContext(t.Context(),
		`INSERT INTO session (id, owner_id, agent_id, created_at, updated_at) VALUES (?, ?, 'main', ?, ?)`,
		"sess-esc", principal.OwnerID, sqlite.FormatTime(now), sqlite.FormatTime(now),
	); err != nil {
		t.Fatalf("seed session: %v", err)
	}

	fakeRuntime := durabletest.NewFake()
	fakeRuntime.RegisterHandler(child.HandlerName, func(context.Context, durable.Invocation) error { return nil })
	childCfg := child.Default()
	childCfg.Enabled = true
	childMod, err := child.New(&child.ModuleDeps{
		DB:       db,
		Config:   childCfg,
		Sessions: turnstore.NewSessionService(db),
		Events:   turnstore.NewEventStore(db),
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
	launcher := &childCommandCenterLauncher{
		childMod:   childMod,
		childStore: childMod.Store(),
		starter:    starter,
		cfg:        childCfg,
	}

	broker, err := toolbroker.New(&toolbroker.Options{})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	ccCfg := commandcenter.Default()
	ccCfg.Enabled = true
	mod, err := commandcenter.New(&commandcenter.ModuleDeps{
		Config:   ccCfg,
		DB:       db,
		Launcher: launcher,
		AgentTools: mapAgentTools{byAgent: map[string][]string{
			"main":     {"read_file", "write_file"},
			"readonly": {"read_file"},
		}},
		Logger: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("commandcenter.New: %v", err)
	}
	if err := broker.RegisterProvider(mod); err != nil {
		t.Fatalf("RegisterProvider: %v", err)
	}

	snap, err := mod.Manager().StartRun(t.Context(), &commandcenter.StartRunInput{
		SessionID:     "sess-esc",
		ParentTurnID:  "turn-esc",
		ParentAgentID: "main",
		Title:         "Escalation Test",
	})
	if err != nil {
		t.Fatalf("StartRun: %v", err)
	}

	execSpawn := func(name, agentID string, toolNames []string) error {
		args := mustMarshalCCJSON(t, map[string]any{
			"run_id":      snap.RunID,
			"worker_name": name,
			"agent_id":    agentID,
			"task":        "test",
			"tools":       toolNames,
		})
		_, err := broker.Execute(t.Context(), &toolbroker.ToolRequest{
			RequestID:      "req-" + name,
			TurnID:         "turn-esc",
			SessionID:      "sess-esc",
			PrincipalID:    principal.OwnerID,
			PrincipalClass: principal.ClassOwner,
			AgentID:        "main",
			Origin:         turn.OriginTerminal,
			ToolName:       commandcenter.SpawnWorkerToolName,
			ToolVersion:    tools.Version,
			Arguments:      args,
			Trust:          approval.TrustOwnerInput,
			IdempotencyKey: "idem-" + name,
		})
		return err
	}

	legacyArgs := mustMarshalCCJSON(t, map[string]any{
		"run_id":       snap.RunID,
		"worker_name":  "w-legacy",
		"agent_id":     "readonly",
		"task":         "test",
		"capabilities": []string{"read_file"},
	})
	if _, err := broker.Execute(t.Context(), &toolbroker.ToolRequest{
		RequestID:      "req-w-legacy",
		TurnID:         "turn-esc",
		SessionID:      "sess-esc",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		AgentID:        "main",
		Origin:         turn.OriginTerminal,
		ToolName:       commandcenter.SpawnWorkerToolName,
		ToolVersion:    tools.Version,
		Arguments:      legacyArgs,
		Trust:          approval.TrustOwnerInput,
		IdempotencyKey: "idem-w-legacy",
	}); !fault.HasCode(err, toolbroker.ResultInvalidArgument) {
		t.Fatalf("legacy capabilities field err = %v, want invalid_argument", err)
	}

	if err := execSpawn("w-ineligible", "guest-agent", []string{"read_file"}); !fault.HasCode(err, toolbroker.ResultToolTierDenied) {
		t.Fatalf("ineligible target agent err = %v, want tool_tier_denied", err)
	}
	if err := execSpawn("w-intersect", "readonly", []string{"write_file"}); !fault.HasCode(err, toolbroker.ResultPolicyDenied) || !strings.Contains(err.Error(), "allowed tools: read_file") {
		t.Fatalf("write_file outside target persona intersection err = %v, want policy_denied with allowed tools", err)
	}
	if err := execSpawn("w-sandbox-name", "readonly", []string{"workspace-read"}); !fault.HasCode(err, toolbroker.ResultPolicyDenied) || !strings.Contains(err.Error(), "allowed tools: read_file") {
		t.Fatalf("workspace-read err = %v, want policy_denied with allowed tools", err)
	}
	if err := execSpawn("w-forbid-cc", "main", []string{commandcenter.StartRunToolName}); !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
		t.Fatalf("forbidden coordinator cc_start_run err = %v, want policy_denied", err)
	}
	if err := execSpawn("w-forbid-child", "main", []string{child.SpawnToolName}); !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
		t.Fatalf("forbidden spawn_child err = %v, want policy_denied", err)
	}
	if err := execSpawn("w-ok", "readonly", []string{"read_file"}); err != nil {
		t.Fatalf("valid intersected spawn err = %v", err)
	}
}

func TestCommandCenterOperationsRegistryAndRealDurableCancel(t *testing.T) {
	t.Parallel()
	db := sqlitetest.OpenMigrated(t, Schemas()...)
	now := time.Date(2026, 12, 1, 17, 0, 0, 0, time.UTC)
	for _, sid := range []string{"sess-op-1", "sess-op-2"} {
		if _, err := db.ExecContext(t.Context(),
			`INSERT INTO session (id, owner_id, agent_id, created_at, updated_at) VALUES (?, ?, 'main', ?, ?)`,
			sid, principal.OwnerID, sqlite.FormatTime(now), sqlite.FormatTime(now),
		); err != nil {
			t.Fatalf("seed session %q: %v", sid, err)
		}
	}

	rt, err := durablesqlite.New(&durablesqlite.Options{DB: db})
	if err != nil {
		t.Fatalf("durablesqlite.New: %v", err)
	}
	rt.RegisterHandler(child.HandlerName, func(ctx context.Context, _ durable.Invocation) error {
		<-ctx.Done()
		return ctx.Err()
	})

	childCfg := child.Default()
	childCfg.Enabled = true
	childMod, err := child.New(&child.ModuleDeps{
		DB:       db,
		Config:   childCfg,
		Sessions: turnstore.NewSessionService(db),
		Events:   turnstore.NewEventStore(db),
		Runtime:  rt,
		Logger:   slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("child.New: %v", err)
	}
	svc, err := child.NewService(childMod.Registry())
	if err != nil {
		t.Fatalf("child.NewService: %v", err)
	}
	durableLauncher, err := child.AdaptRuntime(rt)
	if err != nil {
		t.Fatalf("child.AdaptRuntime: %v", err)
	}
	starter, err := child.NewStarter(svc, durableLauncher, nil)
	if err != nil {
		t.Fatalf("child.NewStarter: %v", err)
	}
	canceller, err := child.NewDurableCanceller(rt)
	if err != nil {
		t.Fatalf("child.NewDurableCanceller: %v", err)
	}
	launcher := &childCommandCenterLauncher{
		childMod:   childMod,
		childStore: childMod.Store(),
		starter:    starter,
		canceller:  canceller,
		cfg:        childCfg,
	}

	ccCfg := commandcenter.Default()
	ccCfg.Enabled = true
	mod, err := commandcenter.New(&commandcenter.ModuleDeps{
		Config:                 ccCfg,
		DB:                     db,
		Launcher:               launcher,
		ClarificationCanceller: newCommandCenterClarificationCanceller(db, rt),
		LiveChecker:            newCommandCenterLiveChecker(db),
		Logger:                 slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("commandcenter.New: %v", err)
	}

	effects, err := newChannelEffects(db, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("newChannelEffects: %v", err)
	}
	broker, err := toolbroker.New(&toolbroker.Options{
		Effects:           effects,
		ApprovalReachable: func(string) bool { return true },
		ApprovalDecider:   func(context.Context, *toolbroker.ApprovalPrompt) (bool, error) { return true, nil },
	})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	opReg, err := operation.NewRegistry([]operation.Catalog{commandcenter.Catalog()}, mod.Bindings(), &operation.Deps{
		DB:      db,
		Effects: effects,
		Tools:   broker,
		Logger:  slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("operation.NewRegistry: %v", err)
	}
	if err := broker.RegisterProvider(opReg); err != nil {
		t.Fatalf("RegisterProvider(opReg): %v", err)
	}

	snap, err := mod.Manager().StartRun(t.Context(), &commandcenter.StartRunInput{
		SessionID:     "sess-op-1",
		ParentTurnID:  "turn-op-1",
		ParentAgentID: "main",
		Title:         "Op Registry Run",
	})
	if err != nil {
		t.Fatalf("StartRun: %v", err)
	}
	worker, err := mod.Manager().SpawnWorker(t.Context(), &commandcenter.SpawnWorkerInput{
		RunID:                 snap.RunID,
		SessionID:             "sess-op-1",
		WorkerName:            "w-durable",
		Role:                  cc.WorkerRoleSpecialist,
		IdempotencyKey:        "idem-w-durable",
		OwnerID:               principal.OwnerID,
		Task:                  "Long task",
		ParentCapabilities:    []string{"read_file"},
		RequestedCapabilities: []string{"read_file"},
	})
	if err != nil {
		t.Fatalf("SpawnWorker: %v", err)
	}

	if _, err := opReg.Invoke(t.Context(), "center.steer", &operation.Call{
		Input:  json.RawMessage(`{"run_id":"` + snap.RunID + `","message":"forged"}`),
		Caller: operation.Caller{Surface: operation.SurfaceAgent, SessionID: "sess-op-1", PrincipalID: principal.OwnerID},
	}); err == nil {
		t.Fatal("center.steer must be denied on SurfaceAgent")
	}
	if _, err := broker.Execute(t.Context(), &toolbroker.ToolRequest{
		RequestID:      "req-steer-tool",
		TurnID:         "turn-op-1",
		SessionID:      "sess-op-1",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		AgentID:        "main",
		Origin:         turn.OriginTerminal,
		ToolName:       "aura_center_steer",
		ToolVersion:    tools.Version,
		Arguments:      json.RawMessage(`{"run_id":"` + snap.RunID + `","message":"forged"}`),
		Trust:          approval.TrustOwnerInput,
		IdempotencyKey: "idem-steer-tool",
	}); err == nil {
		t.Fatal("aura_center_steer must not be registered as an LLM tool")
	}

	if _, err := opReg.Invoke(t.Context(), "center.steer", &operation.Call{
		Input:  json.RawMessage(`{"run_id":"` + snap.RunID + `","message":"owner guidance"}`),
		Caller: operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: principal.OwnerID},
	}); err != nil {
		t.Fatalf("center.steer on SurfaceCLI: %v", err)
	}

	execOpTool := func(toolName, sessionID, reqID string) error {
		_, err := broker.Execute(t.Context(), &toolbroker.ToolRequest{
			RequestID:      reqID,
			TurnID:         "turn-op-2",
			SessionID:      sessionID,
			PrincipalID:    principal.OwnerID,
			PrincipalClass: principal.ClassOwner,
			AgentID:        "main",
			Origin:         turn.OriginTerminal,
			ToolName:       toolName,
			ToolVersion:    tools.Version,
			Arguments:      json.RawMessage(`{"run_id":"` + snap.RunID + `"}`),
			Trust:          approval.TrustOwnerInput,
			IdempotencyKey: "idem-" + reqID,
			EventSequence:  1,
		})
		return err
	}
	for _, tc := range []struct {
		tool  string
		reqID string
	}{
		{"aura_center_status", "op-status-other"},
		{"aura_center_log", "op-log-other"},
		{"aura_center_cancel", "op-cancel-other"},
	} {
		err := execOpTool(tc.tool, "sess-op-2", tc.reqID)
		if err == nil || !strings.Contains(err.Error(), string(commandcenter.ErrorCodePermissionDenied)) {
			t.Fatalf("cross-session %s err = %v, want %q", tc.tool, err, commandcenter.ErrorCodePermissionDenied)
		}
	}
	if err := execOpTool("aura_center_status", "sess-op-1", "op-status-own"); err != nil {
		t.Fatalf("same-session aura_center_status: %v", err)
	}

	if _, err := opReg.Invoke(t.Context(), "center.cancel", &operation.Call{
		Input:  json.RawMessage(`{"run_id":"` + snap.RunID + `"}`),
		Caller: operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: principal.OwnerID},
	}); err != nil {
		t.Fatalf("center.cancel with real durablesqlite.Runtime: %v", err)
	}

	childRun, found, err := childMod.Store().GetRun(t.Context(), worker.ChildID)
	if err != nil || !found {
		t.Fatalf("child GetRun = (%v, %v)", found, err)
	}
	if childRun.State != child.StatusCancelled {
		t.Fatalf("child state after center.cancel = %q, want %q", childRun.State, child.StatusCancelled)
	}
	runningKeys, err := durablesqlite.RunningKeys(t.Context(), db, []string{childRun.DurableKey})
	if err != nil {
		t.Fatalf("RunningKeys: %v", err)
	}
	if runningKeys[childRun.DurableKey] {
		t.Fatalf("durable run %q still running after center.cancel", childRun.DurableKey)
	}
}

func TestCommandCenterReconcileStageAndLiveChecker(t *testing.T) {
	t.Parallel()
	db := sqlitetest.OpenMigrated(t, Schemas()...)
	now := time.Now().UTC()
	if _, err := db.ExecContext(t.Context(),
		`INSERT INTO session (id, owner_id, agent_id, created_at, updated_at) VALUES (?, ?, 'main', ?, ?)`,
		"sess-live", principal.OwnerID, sqlite.FormatTime(now), sqlite.FormatTime(now),
	); err != nil {
		t.Fatalf("seed session: %v", err)
	}

	rt, err := durablesqlite.New(&durablesqlite.Options{DB: db})
	if err != nil {
		t.Fatalf("durablesqlite.New: %v", err)
	}
	rt.RegisterHandler("test.live", func(ctx context.Context, _ durable.Invocation) error {
		<-ctx.Done()
		return ctx.Err()
	})
	if _, err := rt.Start(t.Context(), durable.StartRequest{
		Handler: "test.live",
		Key:     "turn-live-1",
	}); err != nil {
		t.Fatalf("rt.Start: %v", err)
	}

	clarifStore := durablesqlite.NewClarificationStore(db)
	if err := clarifStore.Create(t.Context(), &durable.PendingClarification{
		TokenID:          "tok-clrf-1",
		ClarificationID:  "clrf-live-1",
		RunKey:           "turn-live-1",
		SignalName:       "sig-1",
		SessionID:        "sess-live",
		TurnID:           "turn-live-1",
		PersonaID:        "main",
		Channel:          "telegram",
		QuestionsJSON:    `[{"question":"Proceed?"}]`,
		DraftAnswersJSON: `{}`,
		State:            durable.ClarificationStatePending,
		CreatedAt:        now,
		ExpiresAt:        now.Add(10 * time.Minute),
	}); err != nil {
		t.Fatalf("Create clarification: %v", err)
	}

	liveChecker := newCommandCenterLiveChecker(db)
	if !liveChecker.IsTurnLive(t.Context(), "sess-live", "turn-live-1") {
		t.Fatal("expected running durable turn to report IsTurnLive == true")
	}
	if !liveChecker.IsWaitActive(t.Context(), "clarification", "clrf-live-1") {
		t.Fatal("expected active pending clarification to report IsWaitActive == true")
	}
	if liveChecker.IsTurnLive(t.Context(), "sess-live", "turn-nonexistent") {
		t.Fatal("expected unknown turn to report IsTurnLive == false")
	}

	canceller := newCommandCenterClarificationCanceller(db, nil)
	if err := canceller.Cancel(t.Context(), "clrf-live-1"); err != nil {
		t.Fatalf("ClarificationCanceller.Cancel: %v", err)
	}
	if liveChecker.IsWaitActive(t.Context(), "clarification", "clrf-live-1") {
		t.Fatal("expected cancelled clarification to report IsWaitActive == false")
	}

	ccCfg := commandcenter.Default()
	ccCfg.Enabled = true
	mod, err := commandcenter.New(&commandcenter.ModuleDeps{
		Config:      ccCfg,
		DB:          db,
		LiveChecker: liveChecker,
		Logger:      slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("commandcenter.New: %v", err)
	}

	group := server.NewLifecycleGroup(server.LifecycleOptions{Logger: slog.New(slog.DiscardHandler)})
	if err := group.Add(&commandCenterReconcileStage{mgr: mod.Manager(), logger: slog.New(slog.DiscardHandler)}); err != nil {
		t.Fatalf("add reconcile stage: %v", err)
	}
	if err := group.Add(server.Background("commandcenter_settlement_sync", mod.Manager().RunSettlementSync)); err != nil {
		t.Fatalf("add settlement sync stage: %v", err)
	}
	if err := group.Start(t.Context()); err != nil {
		t.Fatalf("group.Start: %v", err)
	}
	if err := group.Stop(t.Context()); err != nil {
		t.Fatalf("group.Stop: %v", err)
	}
}

func TestCommandCenterVerifierActiveCapabilitiesAndLimitationObserver(t *testing.T) {
	t.Parallel()
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), commandcenter.Schema(), limitation.Schema(), child.Schema())
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	nowText := sqlite.FormatTime(now)
	seedSession := func(id string) {
		if _, err := db.ExecContext(t.Context(),
			`INSERT INTO session (id, owner_id, agent_id, created_at, updated_at) VALUES (?, 'owner', 'main', ?, ?)`,
			id, nowText, nowText,
		); err != nil {
			t.Fatalf("seed session %s: %v", id, err)
		}
	}
	seedSession("sess-cc-obs")

	broker, err := toolbroker.New(&toolbroker.Options{
		HostCapabilities: []string{"workspace-read"},
	})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	noop := func(context.Context, *toolbroker.ToolRequest, approval.Constraints) (toolbroker.ToolResult, error) {
		return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: json.RawMessage(`{}`)}, nil
	}
	gitReadDef := tools.Definition{
		Name:                 "git_status",
		Version:              tools.Version,
		Description:          "git status",
		RequiredCapabilities: []string{"exec-linux"},
	}
	if err := broker.RegisterProvider(staticCCProvider{
		regs: []toolbroker.ToolRegistration{
			{
				Definition: tools.Definition{Name: "read_file", Version: tools.Version, Description: "read"},
				Rule:       toolbroker.DefaultRule(&tools.Definition{Name: "read_file", Version: tools.Version}),
				Adapter:    noop,
			},
			{
				Definition: gitReadDef,
				Rule:       toolbroker.DefaultRule(&gitReadDef),
				Adapter:    noop,
			},
		},
	}); err != nil {
		t.Fatalf("RegisterProvider: %v", err)
	}

	limStore, err := limitation.NewSQLiteStore(db, func() time.Time { return now })
	if err != nil {
		t.Fatalf("limitation.NewSQLiteStore: %v", err)
	}
	limMod, err := limitation.NewModule(&limitation.ModuleDeps{
		Store:  limStore,
		Config: limitation.Default(),
		Now:    func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("limitation.NewModule: %v", err)
	}

	launcher := &fakeAppCCLauncher{t: t, db: seedSession, verifierOutput: "malformed plain text"}
	cfg := commandcenter.Default()
	cfg.Enabled = true
	mod, err := commandcenter.New(&commandcenter.ModuleDeps{
		Config:     cfg,
		DB:         db,
		Launcher:   launcher,
		Inspector:  commandCenterToolInspector{broker: broker, activeCapabilities: []string{"workspace-read"}},
		Observer:   commandCenterVerificationObserver{limitation: limMod},
		AgentTools: staticAgentTools{tools: []string{"read_file", "git_status"}},
		Logger:     slog.New(slog.DiscardHandler),
		Now:        func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("commandcenter.New: %v", err)
	}

	snap, err := mod.Manager().StartRun(t.Context(), &commandcenter.StartRunInput{
		SessionID:     "sess-cc-obs",
		ParentTurnID:  "turn-obs-1",
		ParentAgentID: "main",
		Title:         "Observer Wiring",
	})
	if err != nil {
		t.Fatalf("StartRun: %v", err)
	}

	res, err := mod.Verifier().VerifyProposal(t.Context(), &commandcenter.VerifyProposalInput{
		RunID:              snap.RunID,
		SessionID:          "sess-cc-obs",
		OwnerID:            principal.OwnerID,
		ProposalSummary:    "Check active caps",
		ParentCapabilities: []string{"read_file", "git_status"},
		Timeout:            4 * time.Second,
	})
	if err != nil {
		t.Fatalf("VerifyProposal: %v", err)
	}
	if len(res.ReadOnlyTools) != 1 || res.ReadOnlyTools[0] != "read_file" {
		t.Fatalf("ReadOnlyTools = %v, want [read_file] (git_status lacks active exec-linux)", res.ReadOnlyTools)
	}
	if res.Verdict.Status != cc.VerdictChangesRequested {
		t.Fatalf("verdict = %+v, want fail-closed CHANGES_REQUESTED", res.Verdict)
	}

	entries, err := limStore.List(t.Context(), &limitation.ListFilter{Status: "all", Limit: 10, IncludeTainted: true})
	if err != nil {
		t.Fatalf("limStore.List: %v", err)
	}
	if len(entries) != 1 || entries[0].Category != limitation.CategoryToolFailure || entries[0].SubjectKey != "cc_verify_proposal:invalid_format" {
		t.Fatalf("limitation entries = %+v, want 1 cc_verify_proposal:invalid_format", entries)
	}

	childStore, err := child.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("child.NewSQLiteStore: %v", err)
	}
	seedSession("child:ch-gen-1")
	if err := childStore.InsertRun(t.Context(), &child.Run{
		ID:               "ch-gen-1",
		IdempotencyKey:   "idem-gen-1",
		ParentSessionID:  "sess-cc-obs",
		ParentTurnID:     "turn-obs-1",
		ParentInvocation: "inv-1",
		ChildSessionID:   "child:ch-gen-1",
		DurableKey:       "child/ch-gen-1/g1",
		ContextDigest:    "digest-1",
		GrantsJSON:       `[]`,
		BudgetJSON:       `{}`,
		State:            child.StatusSucceeded,
		Generation:       0,
		Deadline:         now.Add(time.Minute),
		CreatedAt:        now,
		UpdatedAt:        now,
	}); err != nil {
		t.Fatalf("InsertRun: %v", err)
	}
	childLauncher := &childCommandCenterLauncher{childStore: childStore}
	view, found, err := childLauncher.GetWorker(t.Context(), "ch-gen-1")
	if err != nil || !found || view.Generation != 1 {
		t.Fatalf("GetWorker = (%+v, %v, %v), want found with Generation=1", view, found, err)
	}
}
