package app

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/child"
	"github.com/anggasct/aura/internal/modules/commandcenter"
	"github.com/anggasct/aura/internal/modules/staff"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/usage"
)

func buildChiefOfStaffTestRegistry(t *testing.T, includeDelegatesTo bool) *auraagent.Registry {
	t.Helper()
	mainPersona := auraagent.Persona{
		ID:       "main",
		Name:     "Chief of Staff",
		Audience: auraagent.AudienceOwner,
		Tools:    []string{"read_file", "aura_operation_search", "aura_staff_delegate", "aura_staff_message", "aura_staff_list", "aura_staff_cancel", "aura_staff_answer", "aura_staff_specialists"},
	}
	if includeDelegatesTo {
		mainPersona.DelegatesTo = []string{"researcher", "coder"}
	}
	overrides := []auraagent.Persona{
		mainPersona,
		{
			ID:           "researcher",
			Name:         "Research Specialist",
			Description:  "Web research and synthesis",
			Instructions: "Conduct focused research.",
			Audience:     auraagent.AudienceOwner,
			MemoryScope:  auraagent.MemoryScopePersona,
			RoutingTags:  []string{auraagent.RoutingTagWebSearch},
			Knowledge:    []string{"research-kb"},
			Tools:        []string{"web_search", "read_file"},
		},
		{
			ID:           "coder",
			Name:         "Code Specialist",
			Description:  "Go engineering",
			Instructions: "Write clean Go code.",
			Audience:     auraagent.AudienceOwner,
			MemoryScope:  auraagent.MemoryScopePersona,
			RoutingTags:  []string{auraagent.RoutingTagRepositoryWrite},
			Knowledge:    []string{"code-kb"},
			Tools:        []string{"read_file", "write_file"},
		},
		{
			ID:           "unlisted",
			Name:         "Unlisted Specialist",
			Description:  "Not in main delegates_to",
			Instructions: "Unlisted persona.",
			Audience:     auraagent.AudienceOwner,
			MemoryScope:  auraagent.MemoryScopePersona,
			Tools:        []string{"read_file"},
		},
	}
	known := []string{
		"read_file", "write_file", "edit_file", "delete_file", "list_dir", "find_files", "grep_search", "move_file",
		"exec", "web_fetch", "web_search", "kb_search", "kb_read", "ask_question", "ask_coordinator",
		"aura_operation_search", "aura_staff_delegate", "aura_staff_message", "aura_staff_list",
		"aura_staff_cancel", "aura_staff_answer", "aura_staff_specialists",
	}
	reg, err := auraagent.Build(overrides, known, nil, []string{"primary"}, "en")
	if err != nil {
		t.Fatalf("auraagent.Build: %v", err)
	}
	return reg
}

func newChiefOfStaffTestBroker(t *testing.T, effectsExec *effect.Executor) *toolbroker.Broker {
	t.Helper()
	broker, err := toolbroker.New(&toolbroker.Options{Effects: effectsExec})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	noop := func(context.Context, *toolbroker.ToolRequest, approval.Constraints) (toolbroker.ToolResult, error) {
		return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: json.RawMessage(`{}`)}, nil
	}
	passthrough := func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil }
	var regs []toolbroker.ToolRegistration
	for _, name := range []string{"read_file", "write_file", "web_search"} {
		def := tools.Definition{
			Name:      name,
			Version:   tools.Version,
			Schema:    json.RawMessage(`{"$schema":"https://json-schema.org/draft/2020-12/schema","type":"object","additionalProperties":true}`),
			Validator: passthrough,
		}
		regs = append(regs, toolbroker.ToolRegistration{
			Definition: def,
			Rule:       toolbroker.DefaultRule(&def),
			Adapter:    noop,
		})
	}
	if err := broker.RegisterProvider(staticCCProvider{regs: regs}); err != nil {
		t.Fatalf("RegisterProvider(base tools): %v", err)
	}
	return broker
}

func TestChiefOfStaffDelegationPolicyAndKnowledgeScope(t *testing.T) {
	t.Parallel()

	broker := newChiefOfStaffTestBroker(t, nil)
	explicitReg := buildChiefOfStaffTestRegistry(t, true)
	resolver := childAgentToolResolver{registry: explicitReg, broker: broker}

	resTools, ok := resolver.EffectiveDelegatedTools("main", "researcher")
	if !ok {
		t.Fatal("expected main -> researcher to be allowed when listed in delegates_to")
	}
	hasReadFile := false
	for _, name := range resTools {
		if name == "read_file" {
			hasReadFile = true
		}
		if name == "web_search" {
			t.Fatalf("delegated specialist under delegates_to must be intersected with coordinator tools, got %v", resTools)
		}
		if strings.HasPrefix(name, "aura_") {
			t.Fatalf("orchestration/operation tool %q must be stripped from delegated specialist", name)
		}
	}
	if !hasReadFile {
		t.Fatalf("expected researcher to keep shared read_file tool under delegates_to, got %v", resTools)
	}

	if _, ok := resolver.EffectiveDelegatedTools("main", "unlisted"); ok {
		t.Fatal("expected unlisted specialist to fail closed when delegates_to is configured")
	}

	personas := auraagent.RegistryPersonas{Registry: explicitReg}
	if !personas.ExplicitlyDelegatesTo("main", "researcher") {
		t.Fatal("expected ExplicitlyDelegatesTo(main, researcher) == true")
	}
	if personas.ExplicitlyDelegatesTo("main", "unlisted") {
		t.Fatal("expected ExplicitlyDelegatesTo(main, unlisted) == false")
	}

	fallbackReg := buildChiefOfStaffTestRegistry(t, false)
	fallbackResolver := childAgentToolResolver{registry: fallbackReg, broker: broker}
	intersected, ok := fallbackResolver.EffectiveDelegatedTools("main", "researcher")
	if !ok {
		t.Fatal("expected fallback delegation to be allowed when delegates_to is omitted")
	}
	for _, name := range intersected {
		if name == "web_search" {
			t.Fatalf("expected fallback delegation without delegates_to to intersect with parent tools, got %v", intersected)
		}
	}
}

func TestChiefOfStaffParallelDelegationTaintClarificationAndCascade(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := sqlitetest.OpenMigrated(t, Schemas()...)
	now := time.Now().UTC()
	nowText := sqlite.FormatTime(now)

	if _, err := db.ExecContext(ctx,
		`INSERT INTO session (id, owner_id, agent_id, created_at, updated_at) VALUES (?, ?, 'main', ?, ?)`,
		"sess-cos", principal.OwnerID, nowText, nowText,
	); err != nil {
		t.Fatalf("seed parent session: %v", err)
	}

	fakeRuntime := durabletest.NewFake()
	fakeRuntime.RegisterHandler(child.HandlerName, func(context.Context, durable.Invocation) error {
		return nil
	})

	sessions := turnstore.NewSessionService(db)
	events := turnstore.NewEventStore(db)
	taintReader := turnstore.NewTaintReader(db)
	agentReg := buildChiefOfStaffTestRegistry(t, true)

	journal, err := effect.NewJournal(db, effect.Options{
		Logger: slog.New(slog.DiscardHandler),
		Turns:  turnstore.NewTurnStore(db),
	})
	if err != nil {
		t.Fatalf("effect.NewJournal: %v", err)
	}
	effectsExec, err := effect.NewExecutor(journal)
	if err != nil {
		t.Fatalf("effect.NewExecutor: %v", err)
	}
	broker := newChiefOfStaffTestBroker(t, effectsExec)

	childCfg := child.Default()
	childCfg.Enabled = true
	exposeDirectTools := false
	childMod, err := child.New(&child.ModuleDeps{
		DB:                db,
		Config:            childCfg,
		Sessions:          sessions,
		Events:            events,
		Runtime:           fakeRuntime,
		TaintReader:       taintReader,
		AgentTools:        childAgentToolResolver{registry: agentReg, broker: broker},
		ExtraChildTools:   []string{staff.AskCoordinatorToolName},
		Logger:            slog.New(slog.DiscardHandler),
		Personas:          auraagent.RegistryPersonas{Registry: agentReg},
		ExposeDirectTools: &exposeDirectTools,
	})
	if err != nil {
		t.Fatalf("child.New: %v", err)
	}
	if childMod.Tools() != nil {
		t.Fatal("child.New with ExposeDirectTools=false must suppress direct spawn_child tools")
	}
	if childMod.Messages() == nil || len(childMod.Bindings()) == 0 {
		t.Fatal("child.New with ExposeDirectTools=false must keep Messages() and operation bindings active")
	}

	childSvc, err := child.NewService(childMod.Registry())
	if err != nil {
		t.Fatalf("child.NewService: %v", err)
	}
	durableLauncher, err := child.AdaptRuntime(fakeRuntime)
	if err != nil {
		t.Fatalf("child.AdaptRuntime: %v", err)
	}
	starter, err := child.NewStarter(childSvc, durableLauncher, nil)
	if err != nil {
		t.Fatalf("child.NewStarter: %v", err)
	}
	canceller, err := child.NewDurableCanceller(fakeRuntime)
	if err != nil {
		t.Fatalf("child.NewDurableCanceller: %v", err)
	}

	staffCfg := staff.Default()
	staffCfg.Enabled = true
	vault := secret.New()
	vault.Set("tok", "top-secret-token-42")
	backend := &staffDelegationBackend{
		childMod:        childMod,
		childStore:      childMod.Store(),
		starter:         starter,
		canceller:       canceller,
		taintReader:     taintReader,
		vault:           vault,
		extraChildTools: []string{staff.AskCoordinatorToolName},
		cfg:             childCfg,
	}
	staffMod, err := staff.New(&staff.ModuleDeps{
		DB:            db,
		Config:        staffCfg,
		Catalog:       staffSpecialistCatalog{registry: agentReg, toolResolver: childAgentToolResolver{registry: agentReg, broker: broker}},
		Backend:       backend,
		Signals:       staffSignalSender{runtime: fakeRuntime},
		ToolInspector: staffToolActivityInspector{sessions: sessions, broker: broker},
		TaintReader:   taintReader,
		Secrets:       staticVaultSecretSource{vault: vault},
		Logger:        slog.New(slog.DiscardHandler),
		Now:           func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("staff.New: %v", err)
	}

	if err := broker.RegisterProvider(staffMod); err != nil {
		t.Fatalf("RegisterProvider(staffMod): %v", err)
	}
	opReg, err := operation.NewRegistry([]operation.Catalog{staff.Catalog()}, staffMod.Bindings(), &operation.Deps{
		DB:      db,
		Effects: effectsExec,
		Tools:   broker,
		Logger:  slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("operation.NewRegistry: %v", err)
	}
	if err := broker.RegisterProvider(opReg); err != nil {
		t.Fatalf("RegisterProvider(opReg): %v", err)
	}

	var seq uint64
	execStaffTool := func(turnID, reqID, toolName, idemp string, tainted bool, args string) (toolbroker.ToolResult, error) {
		seq++
		return broker.Execute(ctx, &toolbroker.ToolRequest{
			RequestID:           reqID,
			TurnID:              turnID,
			SessionID:           "sess-cos",
			PrincipalID:         principal.OwnerID,
			PrincipalClass:      principal.ClassOwner,
			AgentID:             "main",
			ToolName:            toolName,
			ToolVersion:         tools.Version,
			Arguments:           json.RawMessage(args),
			Trust:               approval.TrustOwnerInput,
			IdempotencyKey:      idemp,
			EventSequence:       seq,
			EventInvocation:     "inv-" + turnID,
			EventBranch:         "main",
			EventAuthor:         "main",
			Origin:              turn.OriginTerminal,
			Tainted:             tainted,
			ContentTaintTracked: true,
		})
	}

	delRes, err := execStaffTool("turn-bg", "req-bg", "aura_staff_delegate", "k-bg-1", false,
		`{"tasks":[{"agent_id":"researcher","task":"Compare Go and Rust"},{"agent_id":"coder","task":"Benchmark parser"}],"background":true}`)
	if err != nil {
		t.Fatalf("aura_staff_delegate(bg): %v", err)
	}
	var bgOut staff.DelegateResponse
	if err := json.Unmarshal(delRes.Output, &bgOut); err != nil || len(bgOut.Delegations) != 2 {
		t.Fatalf("unexpected bg delegate output: %s, err=%v", string(delRes.Output), err)
	}

	child1 := bgOut.Delegations[0]
	child2 := bgOut.Delegations[1]

	run1, found, err := childMod.Store().GetRun(ctx, child1.ChildID)
	if err != nil || !found {
		t.Fatalf("GetRun(child1) = (%+v, %v, %v)", run1, found, err)
	}
	if run1.ParentAgentID != "main" {
		t.Fatalf("ParentAgentID = %q, want main", run1.ParentAgentID)
	}
	if !strings.Contains(run1.GrantsJSON, staff.AskCoordinatorToolName) {
		t.Fatalf("expected %q in child grants, got %s", staff.AskCoordinatorToolName, run1.GrantsJSON)
	}

	if _, err := events.AppendSequenced(ctx, child1.ChildSessionID, &turn.Event{
		ID:            "ev-cos-taint",
		SessionID:     child1.ChildSessionID,
		TurnID:        "child-t1",
		Author:        "system",
		Kind:          turn.EventKindSessionTainted,
		SchemaVersion: 1,
		Payload:       json.RawMessage(`{"source":"web_fetch","detail":"fetched webpage"}`),
		CreatedAt:     now,
	}); err != nil {
		t.Fatalf("append child taint event: %v", err)
	}

	openRes, err := staffMod.Clarifications().OpenWait(ctx, &toolbroker.DurableWaitOpenRequest{
		RunKey:     run1.DurableKey,
		SignalName: "clarify-sig-1",
		OpenedAt:   now,
		Request: &toolbroker.ToolRequest{
			SessionID:      child1.ChildSessionID,
			AgentID:        "researcher",
			PrincipalClass: principal.ClassOwner,
			Origin:         turn.OriginChild,
			Arguments:      json.RawMessage(`{"question":"Include benchmarks from 2026?"}`),
		},
	})
	if err != nil || openRes.Refused || openRes.TokenID == "" {
		t.Fatalf("OpenWait = (%+v, %v)", openRes, err)
	}

	listRes, err := execStaffTool("turn-bg", "req-list", "aura_staff_list", "k-list-1", false, `{}`)
	if err != nil {
		t.Fatalf("aura_staff_list: %v", err)
	}
	if listRes.Untrusted {
		t.Fatal("aura_staff_list must not taint clean turns")
	}
	var listOut staff.GroupListResponse
	if err := json.Unmarshal(listRes.Output, &listOut); err != nil || len(listOut.Rows) != 1 {
		t.Fatalf("unexpected group list: %s, err=%v", string(listRes.Output), err)
	}
	if !listOut.Rows[0].NeedsYou || listOut.Rows[0].Total != 2 {
		t.Fatalf("expected group row with needs_you=true total=2: %+v", listOut.Rows[0])
	}

	ansRes, err := execStaffTool("turn-wakeup", "req-ans", "aura_staff_answer", "k-ans-1", true,
		`{"token_id":"`+openRes.TokenID+`","answer":"Yes, include 2026 benchmarks."}`)
	if err != nil {
		t.Fatalf("aura_staff_answer on tainted turn without approver must succeed: %v", err)
	}
	if !strings.Contains(string(ansRes.Output), `"answered"`) {
		t.Fatalf("unexpected answer output: %s", string(ansRes.Output))
	}

	msgRes, err := execStaffTool("turn-bg", "req-msg-2", "aura_staff_message", "k-msg-2", false,
		`{"child_id":"`+child2.ChildID+`","message":"Focus on allocation benchmarks","background":true}`)
	if err != nil {
		t.Fatalf("aura_staff_message(child2): %v", err)
	}
	var msgOut staff.MessageResponse
	if err := json.Unmarshal(msgRes.Output, &msgOut); err != nil {
		t.Fatalf("unmarshal aura_staff_message output: %v (%s)", err, string(msgRes.Output))
	}
	if msgOut.ChildID != child2.ChildID || msgOut.DeliveredMode == "" {
		t.Fatalf("unexpected aura_staff_message output: %+v", msgOut)
	}

	if _, err := execStaffTool("turn-bg", "req-cancel-1", "aura_staff_cancel", "k-cancel-1", false,
		`{"child_id":"`+child1.ChildID+`"}`); err != nil {
		t.Fatalf("aura_staff_cancel(child1): %v", err)
	}
	after1, _, _ := childMod.Store().GetRun(ctx, child1.ChildID)
	after2, _, _ := childMod.Store().GetRun(ctx, child2.ChildID)
	if after1.State != child.StatusCancelled {
		t.Fatalf("child1 state = %q, want cancelled", after1.State)
	}
	if after2.State == child.StatusCancelled {
		t.Fatalf("child2 must remain active when only child1 is cancelled")
	}

	run2, _, _ := childMod.Store().GetRun(ctx, child2.ChildID)
	openRes2, err := staffMod.Clarifications().OpenWait(ctx, &toolbroker.DurableWaitOpenRequest{
		RunKey:     run2.DurableKey,
		SignalName: "clarify-sig-2",
		OpenedAt:   now,
		Request: &toolbroker.ToolRequest{
			SessionID:      child2.ChildSessionID,
			AgentID:        "coder",
			PrincipalClass: principal.ClassOwner,
			Origin:         turn.OriginChild,
			Arguments:      json.RawMessage(`{"question":"Keep compatibility layer?"}`),
		},
	})
	if err != nil || openRes2.Refused {
		t.Fatalf("OpenWait(child2) = (%+v, %v)", openRes2, err)
	}

	ccStore, err := commandcenter.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("commandcenter.NewSQLiteStore: %v", err)
	}
	ccMgr, err := commandcenter.NewManager(&commandcenter.ManagerDeps{
		Config: commandcenter.Default(),
		Store:  ccStore,
		Now:    func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("commandcenter.NewManager: %v", err)
	}
	ccSnap, err := ccMgr.StartRun(ctx, &commandcenter.StartRunInput{
		SessionID:     "sess-cos",
		ParentTurnID:  "turn-bg",
		ParentAgentID: "main",
		ParentOrigin:  turn.OriginTerminal,
		Title:         "Cascade check",
	})
	if err != nil {
		t.Fatalf("ccMgr.StartRun: %v", err)
	}

	if _, err := childMod.CancelByParentTurn(ctx, "sess-cos", "turn-bg", now.Add(time.Minute)); err != nil {
		t.Fatalf("CancelByParentTurn: %v", err)
	}
	if _, err := ccMgr.CancelRunsByParentTurn(ctx, "sess-cos", "turn-bg"); err != nil {
		t.Fatalf("CancelRunsByParentTurn: %v", err)
	}
	if err := staffMod.CancelClarificationsByParentTurn(ctx, "sess-cos", "turn-bg"); err != nil {
		t.Fatalf("CancelClarificationsByParentTurn: %v", err)
	}

	afterCascadeChild2, _, _ := childMod.Store().GetRun(ctx, child2.ChildID)
	if afterCascadeChild2.State != child.StatusCancelled {
		t.Fatalf("expected child2 cancelled by parent turn cascade, got %q", afterCascadeChild2.State)
	}
	afterCascadeClar2, _, _ := staffMod.Store().GetByToken(ctx, openRes2.TokenID)
	if afterCascadeClar2.State != staff.ClarificationStateCancelled {
		t.Fatalf("expected clarification cancelled by parent turn cascade, got %q", afterCascadeClar2.State)
	}
	afterCascadeCC, err := ccMgr.GetSnapshot(ctx, ccSnap.RunID, false)
	if err != nil || afterCascadeCC.State != "cancelled" {
		t.Fatalf("expected command center run cancelled by parent turn cascade, got (%+v, %v)", afterCascadeCC, err)
	}
}

func TestChiefOfStaffSpecialistApprovalRouteHTTPPriorityAndNoStandingGrant(t *testing.T) {
	t.Parallel()

	deleg := &turn.DelegationContext{
		ChildID:           "ch-spec-1",
		SpecialistAgentID: "coder",
		SpecialistName:    "Code Specialist",
		TaskSummary:       "Patch authentication handler",
		ParentOrigin:      turn.OriginHTTP,
		ParentReplyCtx:    json.RawMessage(`{"channel":"http"}`),
		ParentSessionID:   "sess-http-owner",
		ParentAgentID:     "main",
	}
	origin, replyCtx := effectiveApprovalRoute(turn.OriginChild, nil, deleg)
	if origin != turn.OriginHTTP {
		t.Fatalf("effectiveApprovalRoute origin = %q, want %q", origin, turn.OriginHTTP)
	}
	if strings.TrimSpace(string(replyCtx)) != `{"channel":"http"}` {
		t.Fatalf("effectiveApprovalRoute replyCtx = %s", string(replyCtx))
	}

	tgDeleg := &turn.DelegationContext{
		ChildID:           "ch-spec-2",
		SpecialistAgentID: "researcher",
		SpecialistName:    "Research Specialist",
		ParentOrigin:      turn.Origin("telegram:default"),
		ParentReplyCtx:    json.RawMessage(`{"chat_id":42}`),
	}
	tgOrigin, tgReply := effectiveApprovalRoute(turn.OriginChild, nil, tgDeleg)
	if tgOrigin != turn.Origin("telegram:default") || strings.TrimSpace(string(tgReply)) != `{"chat_id":42}` {
		t.Fatalf("telegram effectiveApprovalRoute = (%q, %s)", tgOrigin, string(tgReply))
	}
}

func runGitCmd(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
}

func TestStaffDelegationWorktreeBudgetPropagationAndToolVisibility(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := sqlitetest.OpenMigrated(t, Schemas()...)
	now := time.Now().UTC()
	nowText := sqlite.FormatTime(now)

	if _, err := db.ExecContext(ctx,
		`INSERT INTO session (id, owner_id, agent_id, created_at, updated_at) VALUES (?, ?, 'main', ?, ?)`,
		"sess-wt", principal.OwnerID, nowText, nowText,
	); err != nil {
		t.Fatalf("seed parent session: %v", err)
	}

	tmpRoot := t.TempDir()
	repoDir := filepath.Join(tmpRoot, "repo")
	outsideDir := filepath.Join(tmpRoot, "outside")
	wtBaseDir := filepath.Join(tmpRoot, "worktrees")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatalf("mkdir repo: %v", err)
	}
	if err := os.MkdirAll(outsideDir, 0o755); err != nil {
		t.Fatalf("mkdir outside: %v", err)
	}
	runGitCmd(t, repoDir, "init")
	runGitCmd(t, repoDir, "config", "user.email", "test@aura.local")
	runGitCmd(t, repoDir, "config", "user.name", "Aura Test")
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("hello\n"), 0o600); err != nil {
		t.Fatalf("write README: %v", err)
	}
	runGitCmd(t, repoDir, "add", "README.md")
	runGitCmd(t, repoDir, "commit", "-m", "initial")

	fakeRuntime := durabletest.NewFake()
	fakeRuntime.RegisterHandler(child.HandlerName, func(context.Context, durable.Invocation) error {
		return nil
	})
	sessions := turnstore.NewSessionService(db)
	events := turnstore.NewEventStore(db)
	taintReader := turnstore.NewTaintReader(db)
	agentReg := buildChiefOfStaffTestRegistry(t, true)
	broker := newChiefOfStaffTestBroker(t, nil)

	childCfg := child.Default()
	childCfg.Enabled = true
	childCfg.DefaultTimeout = configkit.Duration(45 * time.Second)
	childCfg.MaxTimeout = configkit.Duration(2 * time.Minute)
	wtMgr := &child.WorktreeManager{
		DefaultWorkspace: repoDir,
		WorktreeBaseDir:  wtBaseDir,
	}

	exposeFalse := false
	hiddenChildMod, err := child.New(&child.ModuleDeps{
		DB:                db,
		Config:            childCfg,
		Sessions:          sessions,
		Events:            events,
		Runtime:           fakeRuntime,
		TaintReader:       taintReader,
		AgentTools:        childAgentToolResolver{registry: agentReg, broker: broker},
		ExtraChildTools:   []string{staff.AskCoordinatorToolName},
		Logger:            slog.New(slog.DiscardHandler),
		Personas:          auraagent.RegistryPersonas{Registry: agentReg},
		Worktrees:         wtMgr,
		ExposeDirectTools: &exposeFalse,
	})
	if err != nil {
		t.Fatalf("child.New(hidden): %v", err)
	}
	if err := broker.RegisterProvider(hiddenChildMod); err != nil {
		t.Fatalf("RegisterProvider(hiddenChildMod): %v", err)
	}
	for _, hiddenTool := range []string{child.SpawnToolName, child.WaitToolName, child.MessageToolName} {
		if _, ok := broker.Definition(hiddenTool, tools.Version); ok {
			t.Fatalf("tool %q must not be registered in broker when ExposeDirectTools=false", hiddenTool)
		}
	}

	fallbackBroker := newChiefOfStaffTestBroker(t, nil)
	exposeTrue := true
	visibleChildMod, err := child.New(&child.ModuleDeps{
		DB:                db,
		Config:            childCfg,
		Sessions:          sessions,
		Events:            events,
		Runtime:           fakeRuntime,
		TaintReader:       taintReader,
		AgentTools:        childAgentToolResolver{registry: agentReg, broker: fallbackBroker},
		Logger:            slog.New(slog.DiscardHandler),
		Personas:          auraagent.RegistryPersonas{Registry: agentReg},
		Worktrees:         wtMgr,
		ExposeDirectTools: &exposeTrue,
	})
	if err != nil {
		t.Fatalf("child.New(visible): %v", err)
	}
	if err := fallbackBroker.RegisterProvider(visibleChildMod); err != nil {
		t.Fatalf("RegisterProvider(visibleChildMod): %v", err)
	}
	for _, directTool := range []string{child.SpawnToolName, child.WaitToolName, child.MessageToolName} {
		if _, ok := fallbackBroker.Definition(directTool, tools.Version); !ok {
			t.Fatalf("tool %q must be registered in broker when ExposeDirectTools=true", directTool)
		}
	}

	childSvc, err := child.NewService(hiddenChildMod.Registry())
	if err != nil {
		t.Fatalf("child.NewService: %v", err)
	}
	durableLauncher, err := child.AdaptRuntime(fakeRuntime)
	if err != nil {
		t.Fatalf("child.AdaptRuntime: %v", err)
	}
	starter, err := child.NewStarter(childSvc, durableLauncher, nil)
	if err != nil {
		t.Fatalf("child.NewStarter: %v", err)
	}
	backend := &staffDelegationBackend{
		childMod:        hiddenChildMod,
		childStore:      hiddenChildMod.Store(),
		starter:         starter,
		taintReader:     taintReader,
		extraChildTools: []string{staff.AskCoordinatorToolName},
		cfg:             childCfg,
		worktrees:       wtMgr,
	}

	target := &turn.ExecutionTarget{
		ProjectID: "proj_wt",
		Folders: []turn.ResolvedProjectFolder{{
			Alias:     "repo",
			Location:  turn.ExecutionTargetModeStation,
			RootPath:  repoDir,
			IsPrimary: true,
		}},
	}
	reqCtx := usage.WithAttribution(ctx, &usage.Attribution{BudgetPool: "owner-pool", ScopeKey: "scope-wt"})
	reqCtx = turn.WithToolRestriction(reqCtx, &turn.ToolRestriction{
		AllowedDomains:  []string{"example.com"},
		DenyDestructive: true,
	})

	if _, err := backend.Spawn(reqCtx, &staff.SpawnDelegationRequest{
		PrincipalClass:  principal.ClassOwner,
		ParentSessionID: "sess-wt",
		ParentTurnID:    "turn-wt-deny",
		ParentAgentID:   "main",
		TargetAgentID:   "coder",
		Task:            "Try outside folder",
		AllowedTools:    []string{"read_file"},
		IdempotencyKey:  "wt-deny-1",
		ParentOrigin:    turn.OriginTerminal,
		ExecutionTarget: target,
		WorkspaceMode:   child.WorkspaceModeWorktree,
		RepoPath:        outsideDir,
	}); !fault.HasCode(err, staff.ErrorCodePermissionDenied) {
		t.Fatalf("outside-folder worktree err = %v, want %s", err, staff.ErrorCodePermissionDenied)
	}

	spawned, err := backend.Spawn(reqCtx, &staff.SpawnDelegationRequest{
		PrincipalClass:  principal.ClassOwner,
		ParentSessionID: "sess-wt",
		ParentTurnID:    "turn-wt-1",
		ParentAgentID:   "main",
		TargetAgentID:   "coder",
		Task:            "Edit README in isolated worktree",
		AllowedTools:    []string{"read_file", "write_file"},
		IdempotencyKey:  "wt-key-1",
		ParentOrigin:    turn.OriginTerminal,
		ExecutionTarget: target,
		WorkspaceMode:   child.WorkspaceModeWorktree,
		RepoPath:        repoDir,
		Background:      true,
	})
	if err != nil {
		t.Fatalf("Spawn worktree: %v", err)
	}
	if spawned.WorkspaceRoot == "" || spawned.WorktreeBranch == "" {
		t.Fatalf("expected worktree root & branch, got %+v", spawned)
	}

	replayed, err := backend.Spawn(reqCtx, &staff.SpawnDelegationRequest{
		PrincipalClass:  principal.ClassOwner,
		ParentSessionID: "sess-wt",
		ParentTurnID:    "turn-wt-1",
		ParentAgentID:   "main",
		TargetAgentID:   "coder",
		Task:            "Edit README in isolated worktree",
		AllowedTools:    []string{"read_file", "write_file"},
		IdempotencyKey:  "wt-key-1",
		ParentOrigin:    turn.OriginTerminal,
		ExecutionTarget: target,
		WorkspaceMode:   child.WorkspaceModeWorktree,
		RepoPath:        repoDir,
		Background:      true,
	})
	if err != nil {
		t.Fatalf("Replay worktree spawn: %v", err)
	}
	if replayed.ChildID != spawned.ChildID || replayed.WorkspaceRoot != spawned.WorkspaceRoot || replayed.WorktreeBranch != spawned.WorktreeBranch {
		t.Fatalf("replayed worktree mismatch: got %+v, want %+v", replayed, spawned)
	}
	entries, err := os.ReadDir(wtBaseDir)
	if err != nil {
		t.Fatalf("readdir worktree base: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("expected replay duplicate worktree cleaned up (1 remaining), found %d", len(entries))
	}

	run, found, err := hiddenChildMod.Store().GetRun(ctx, spawned.ChildID)
	if err != nil || !found {
		t.Fatalf("GetRun: found=%v err=%v", found, err)
	}
	var persistedBudget child.Budget
	if err := json.Unmarshal([]byte(run.BudgetJSON), &persistedBudget); err != nil {
		t.Fatalf("unmarshal budget: %v", err)
	}
	if persistedBudget.ExecutionTarget == nil || persistedBudget.ExecutionTarget.ProjectID != "proj_wt" {
		t.Fatalf("persisted ExecutionTarget = %+v, want proj_wt", persistedBudget.ExecutionTarget)
	}
	if persistedBudget.BudgetPool != "owner-pool" || persistedBudget.BudgetScopeKey != "scope-wt" {
		t.Fatalf("persisted usage attribution = (%q, %q)", persistedBudget.BudgetPool, persistedBudget.BudgetScopeKey)
	}
	if !persistedBudget.DenyDestructive || len(persistedBudget.AllowedDomains) != 1 || persistedBudget.AllowedDomains[0] != "example.com" {
		t.Fatalf("persisted tool restriction = %+v", persistedBudget)
	}

	if err := os.WriteFile(filepath.Join(spawned.WorkspaceRoot, "README.md"), []byte("hello\nupdated\n"), 0o600); err != nil {
		t.Fatalf("modify worktree file: %v", err)
	}
	activeRec, ok, err := backend.Get(ctx, spawned.ChildID)
	if err != nil || !ok {
		t.Fatalf("Get active worktree run: ok=%v err=%v", ok, err)
	}
	if activeRec.Dirty || len(activeRec.ChangedFiles) != 0 {
		t.Fatalf("active run Get must skip git worktree inspection, got dirty=%v files=%v", activeRec.Dirty, activeRec.ChangedFiles)
	}

	if _, err := backend.Message(ctx, &staff.MessageDelegationRequest{
		ChildID:         spawned.ChildID,
		ParentSessionID: "sess-wt",
		IdempotencyKey:  "msg-clamp-1",
		Message:         "Proceed with edit",
		Background:      true,
		Timeout:         10 * time.Minute,
	}); err != nil {
		t.Fatalf("Message with timeout > MaxTimeout must clamp instead of failing: %v", err)
	}
	if _, err := backend.Message(ctx, &staff.MessageDelegationRequest{
		ChildID:         spawned.ChildID,
		ParentSessionID: "sess-wt",
		IdempotencyKey:  "msg-default-timeout-1",
		Message:         "Second follow-up",
		Background:      true,
		Timeout:         0,
	}); err != nil {
		t.Fatalf("Message with omitted timeout on MaxTimeout<5m must succeed: %v", err)
	}

	if _, err := db.ExecContext(ctx, `UPDATE child_run SET state = ? WHERE id = ?`, child.StatusSucceeded, spawned.ChildID); err != nil {
		t.Fatalf("mark child succeeded: %v", err)
	}
	termRec, ok, err := backend.Get(ctx, spawned.ChildID)
	if err != nil || !ok {
		t.Fatalf("Get terminal worktree run: ok=%v err=%v", ok, err)
	}
	if !termRec.Dirty || len(termRec.ChangedFiles) == 0 {
		t.Fatalf("terminal run Get must populate worktree diff metadata, got dirty=%v files=%v stat=%q", termRec.Dirty, termRec.ChangedFiles, termRec.DiffStat)
	}
}
