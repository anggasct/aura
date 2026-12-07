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
	"github.com/anggasct/aura/internal/modules/staff"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func buildChiefOfStaffTestRegistry(t *testing.T, includeDelegatesTo bool) *auraagent.Registry {
	t.Helper()
	mainPersona := auraagent.Persona{
		ID:       "main",
		Name:     "Chief of Staff",
		Audience: auraagent.AudienceOwner,
		Tools:    []string{"read_file", "aura_operation_search", "aura_staff_delegate", "aura_staff_list", "aura_staff_cancel", "aura_staff_answer", "aura_staff_specialists"},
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
		"aura_operation_search", "aura_staff_delegate", "aura_staff_list",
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
	hasWebSearch := false
	for _, name := range resTools {
		if name == "web_search" {
			hasWebSearch = true
		}
		if strings.HasPrefix(name, "aura_") {
			t.Fatalf("orchestration/operation tool %q must be stripped from delegated specialist", name)
		}
	}
	if !hasWebSearch {
		t.Fatalf("expected researcher to retain its own web_search tool under delegates_to, got %v", resTools)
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
	childMod, err := child.New(&child.ModuleDeps{
		DB:              db,
		Config:          childCfg,
		Sessions:        sessions,
		Events:          events,
		Runtime:         fakeRuntime,
		TaintReader:     taintReader,
		AgentTools:      childAgentToolResolver{registry: agentReg, broker: broker},
		ExtraChildTools: []string{staff.AskCoordinatorToolName},
		Logger:          slog.New(slog.DiscardHandler),
		Personas:        auraagent.RegistryPersonas{Registry: agentReg},
	})
	if err != nil {
		t.Fatalf("child.New: %v", err)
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
		DB:          db,
		Config:      staffCfg,
		Catalog:     staffSpecialistCatalog{registry: agentReg, toolResolver: childAgentToolResolver{registry: agentReg, broker: broker}},
		Backend:     backend,
		Signals:     staffSignalSender{runtime: fakeRuntime},
		TaintReader: taintReader,
		Secrets:     staticVaultSecretSource{vault: vault},
		Logger:      slog.New(slog.DiscardHandler),
		Now:         func() time.Time { return now },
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
	var snap staff.StaffSnapshot
	if err := json.Unmarshal(listRes.Output, &snap); err != nil || len(snap.Rows) != 2 {
		t.Fatalf("unexpected snapshot: %s, err=%v", string(listRes.Output), err)
	}
	seenTaintedChild1 := false
	seenPending := false
	for _, r := range snap.Rows {
		if r.ChildID == child1.ChildID {
			seenTaintedChild1 = r.Tainted
			seenPending = r.PendingClarification == openRes.TokenID
		}
	}
	if !seenTaintedChild1 || !seenPending {
		t.Fatalf("expected child1 tainted and pending clarification %q in snapshot: %+v", openRes.TokenID, snap.Rows)
	}

	ansRes, err := execStaffTool("turn-wakeup", "req-ans", "aura_staff_answer", "k-ans-1", true,
		`{"token_id":"`+openRes.TokenID+`","answer":"Yes, include 2026 benchmarks."}`)
	if err != nil {
		t.Fatalf("aura_staff_answer on tainted turn without approver must succeed: %v", err)
	}
	if !strings.Contains(string(ansRes.Output), `"answered"`) {
		t.Fatalf("unexpected answer output: %s", string(ansRes.Output))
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
