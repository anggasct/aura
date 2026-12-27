package app

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/child"
	"github.com/anggasct/aura/internal/modules/staff"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/approval"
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
	"github.com/anggasct/aura/internal/platform/workspace"
)

func TestEveryRegisteredToolClassifiedAndEnforcedInReadAndChildModes(t *testing.T) {
	t.Parallel()
	broker, err := toolbroker.New(&toolbroker.Options{})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	registerAllBuiltinToolProviders(t, broker)
	registerOperationToolProvider(t, broker)

	expectedNonOpClassification := map[string]bool{
		"a2a_delegate":       true,
		"artifact_grep":      false,
		"artifact_read":      false,
		"ask_coordinator":    false,
		"ask_question":       false,
		"browser_click":      true,
		"browser_fill":       true,
		"browser_navigate":   false,
		"browser_screenshot": false,
		"cc_finish_run":      false,
		"cc_post_message":    false,
		"cc_read_board":      false,
		"cc_spawn_worker":    false,
		"cc_start_run":       false,
		"cc_update_steps":    false,
		"cc_verify_proposal": false,
		"code_execute":       true,
		"code_mode_run":      false,
		"delete_file":        true,
		"edit_file":          true,
		"email_send":         true,
		"exec":               true,
		"find_files":         false,
		"git_branch":         true,
		"git_commit":         true,
		"git_diff":           false,
		"git_log":            false,
		"git_push":           true,
		"git_status":         false,
		"grep_search":        false,
		"handoff_to_owner":   true,
		"inspect_image":      false,
		"kb_read":            false,
		"kb_search":          false,
		"list_dir":           false,
		"lsp_query":          false,
		"message_child":      false,
		"move_file":          true,
		"multi_edit":         true,
		"plan_step":          false,
		"plan_submit":        false,
		"read_file":          false,
		"skill_run_script":   true,
		"spawn_child":        false,
		"todo_update":        false,
		"wait_children":      false,
		"web_fetch":          false,
		"web_search":         false,
		"workflow_cancel":    true,
		"workflow_list":      false,
		"workflow_start":     false,
		"workflow_status":    false,
		"write_file":         true,
	}

	inspector := staffToolActivityInspector{broker: broker}
	var seenNonOp int
	var foundBrowserNav bool
	for _, def := range broker.Definitions() {
		if tools.IsOperationEntry(def.Name) {
			if !tools.IsForbiddenChildCapability(def.Name) {
				t.Errorf("operation tool %q must be forbidden for delegated workers", def.Name)
			}
			continue
		}
		seenNonOp++
		wantActing, classified := expectedNonOpClassification[def.Name]
		if !classified {
			t.Errorf("registered tool %q has no entry in expectedNonOpClassification", def.Name)
			continue
		}
		gotActing := tools.IsActingTool(&def)
		if gotActing != wantActing {
			t.Errorf("tools.IsActingTool(%q) = %v, want %v", def.Name, gotActing, wantActing)
		}
		if inspector.IsActingTool(def.Name) != wantActing {
			t.Errorf("staffToolActivityInspector.IsActingTool(%q) = %v, want %v", def.Name, inspector.IsActingTool(def.Name), wantActing)
		}
		if def.Name == "browser_navigate" {
			foundBrowserNav = true
			if !def.ExternalSink {
				t.Fatal("browser_navigate must set ExternalSink=true")
			}
		}
	}
	if seenNonOp != len(expectedNonOpClassification) {
		t.Fatalf("classified %d non-operation tools, table has %d", seenNonOp, len(expectedNonOpClassification))
	}
	if !foundBrowserNav {
		t.Fatal("browser_navigate not registered in full tool broker")
	}
	if !tools.IsActingTool(nil) || !inspector.IsActingTool("forged_unknown_tool") {
		t.Fatal("unknown tools must fail closed as acting")
	}

	known := make([]string, 0, len(broker.Definitions()))
	for _, def := range broker.Definitions() {
		known = append(known, def.Name)
	}
	forbiddenToList := []string{
		"plan_submit", "plan_step", "ask_question", "todo_update", "handoff_to_owner",
		"spawn_child", "wait_children", "message_child", "workflow_start", "workflow_list",
		"aura_staff_delegate", "aura_operation_search",
	}
	customTools := append([]string{"read_file", "write_file", "code_execute", "web_search", "browser_navigate"}, forbiddenToList...)
	reg, err := auraagent.Build([]auraagent.Persona{
		{
			ID:          "main",
			Name:        "Aura",
			Audience:    auraagent.AudienceOwner,
			DelegatesTo: []string{"custom_worker"},
		},
		{
			ID:           "custom_worker",
			Name:         "Custom Worker",
			Description:  "Custom worker persona",
			Audience:     auraagent.AudienceOwner,
			Instructions: "Custom worker instructions.",
			Tools:        customTools,
		},
	}, known, nil, []string{"primary"}, "en")
	if err != nil {
		t.Fatalf("auraagent.Build: %v", err)
	}
	resolver := childAgentToolResolver{registry: reg, broker: broker}
	delegated, ok := resolver.EffectiveDelegatedTools("main", "custom_worker")
	if !ok {
		t.Fatal("EffectiveDelegatedTools(main, custom_worker) = false")
	}
	for _, name := range delegated {
		if tools.IsForbiddenChildCapability(name) {
			t.Errorf("forbidden child capability %q leaked into delegated tools", name)
		}
	}
	for _, banned := range forbiddenToList {
		if slices.Contains(delegated, banned) {
			t.Errorf("explicitly listed forbidden tool %q leaked into delegated tools", banned)
		}
	}
	for _, name := range delegated {
		if !inspector.IsActingTool(name) && (name == "write_file" || name == "code_execute") {
			t.Errorf("acting tool %q was classified as read-only", name)
		}
	}
}

func TestCoordinatorCeilingIntersectionAndGeneralPluginMCPKnowledgeInheritance(t *testing.T) {
	t.Parallel()
	broker, err := toolbroker.New(&toolbroker.Options{})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	passthrough := func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil }
	noop := func(context.Context, *toolbroker.ToolRequest, approval.Constraints) (toolbroker.ToolResult, error) {
		return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: json.RawMessage(`{}`)}, nil
	}
	schema := json.RawMessage(`{"$schema":"https://json-schema.org/draft/2020-12/schema","type":"object","additionalProperties":true}`)

	register := func(def tools.Definition) {
		t.Helper()
		def.Version = tools.Version
		def.Schema = schema
		def.Validator = passthrough
		rule := toolbroker.DefaultRule(&def)
		if err := broker.RegisterTool(&def, noop, &rule); err != nil {
			t.Fatalf("RegisterTool(%s): %v", def.Name, err)
		}
	}
	register(tools.Definition{Name: "read_file"})
	register(tools.Definition{Name: "write_file", Effectful: true, StateChanging: true})
	register(tools.Definition{Name: "web_search", ReachesNetwork: true, ExternalSink: true})
	register(tools.Definition{Name: "kb_search"})
	register(tools.Definition{Name: "kb_read"})
	register(tools.Definition{Name: "mcp_docs_search", Server: "docs"})
	register(tools.Definition{Name: "plugin_cal_list", Plugin: &tools.PluginRef{ID: "cal"}})
	register(tools.Definition{Name: "plan_submit"})

	known := []string{"read_file", "write_file", "web_search", "kb_search", "kb_read", "mcp_docs", "mcp_docs_search", "plugin_cal", "plugin_cal_list", "plan_submit"}
	buildReg := func(mainTools []string) *auraagent.Registry {
		t.Helper()
		reg, bErr := auraagent.BuildWithMCP([]auraagent.Persona{
			{
				ID:          "main",
				Name:        "Aura",
				Audience:    auraagent.AudienceOwner,
				Tools:       mainTools,
				Knowledge:   []string{"company-docs"},
				Plugins:     []string{"cal"},
				DelegatesTo: []string{"general", "specialist", "disjoint"},
			},
			{
				ID:           "general",
				Name:         "General",
				Description:  "General worker persona",
				Audience:     auraagent.AudienceOwner,
				Instructions: "General worker instructions.",
			},
			{
				ID:           "specialist",
				Name:         "Specialist",
				Description:  "Specialist persona",
				Audience:     auraagent.AudienceOwner,
				Instructions: "Specialist instructions.",
				Tools:        []string{"read_file", "write_file", "web_search"},
			},
			{
				ID:           "disjoint",
				Name:         "Disjoint",
				Description:  "Disjoint specialist persona",
				Audience:     auraagent.AudienceOwner,
				Instructions: "Disjoint specialist instructions.",
				Tools:        []string{"web_search"},
			},
		}, known, broker.Definitions(), []string{"docs"}, []string{"primary"}, "en")
		if bErr != nil {
			t.Fatalf("auraagent.Build: %v", bErr)
		}
		return reg
	}

	regFull := buildReg([]string{"read_file", "write_file", "kb_search", "kb_read", "mcp_docs", "plugin_cal", "plan_submit"})
	resFull := childAgentToolResolver{registry: regFull, broker: broker}

	genTools, ok := resFull.EffectiveDelegatedTools("main", "general")
	if !ok {
		t.Fatal("EffectiveDelegatedTools(main, general) = false")
	}
	for _, want := range []string{"read_file", "write_file", "kb_search", "kb_read", "mcp_docs_search", "plugin_cal_list"} {
		if !slices.Contains(genTools, want) {
			t.Errorf("general missing inherited tool %q in %v", want, genTools)
		}
	}
	if slices.Contains(genTools, "plan_submit") || slices.Contains(genTools, "web_search") {
		t.Errorf("general got forbidden or non-coordinator tool in %v", genTools)
	}

	specTools, ok := resFull.EffectiveDelegatedTools("main", "specialist")
	if !ok {
		t.Fatal("EffectiveDelegatedTools(main, specialist) = false")
	}
	if !slices.Equal(specTools, []string{"read_file", "write_file"}) {
		t.Fatalf("specialist under delegates_to = %v, want [read_file write_file]", specTools)
	}

	regNarrow := buildReg([]string{"read_file"})
	resNarrow := childAgentToolResolver{registry: regNarrow, broker: broker}
	specAfterRemoval, ok := resNarrow.EffectiveDelegatedTools("main", "specialist")
	if !ok || !slices.Equal(specAfterRemoval, []string{"read_file"}) {
		t.Fatalf("removing write_file from main must remove it from specialist, got %v (ok=%v)", specAfterRemoval, ok)
	}
	disjointTools, ok := resNarrow.EffectiveDelegatedTools("main", "disjoint")
	if !ok || len(disjointTools) != 0 {
		t.Fatalf("disjoint intersection = %v (ok=%v), want empty", disjointTools, ok)
	}

	regListedGeneral, bErr := auraagent.BuildWithMCP([]auraagent.Persona{
		{
			ID:           "main",
			Name:         "Aura",
			Audience:     auraagent.AudienceOwner,
			Instructions: "Coordinator instructions.",
			Tools:        []string{"read_file", "write_file", "web_search"},
			DelegatesTo:  []string{"general"},
		},
		{
			ID:           "general",
			Name:         "General",
			Description:  "Narrowed general worker",
			Audience:     auraagent.AudienceOwner,
			Instructions: "Narrowed general worker.",
			ToolsPolicy:  auraagent.ToolsPolicyListed,
			Tools:        []string{"read_file"},
		},
	}, known, broker.Definitions(), []string{"docs"}, []string{"primary"}, "en")
	if bErr != nil {
		t.Fatalf("auraagent.Build listed general: %v", bErr)
	}
	resListedGeneral := childAgentToolResolver{registry: regListedGeneral, broker: broker}
	listedGenTools, ok := resListedGeneral.EffectiveDelegatedTools("main", "general")
	if !ok || !slices.Equal(listedGenTools, []string{"read_file"}) {
		t.Fatalf("general with tools_policy=listed got %v (ok=%v), want [read_file]", listedGenTools, ok)
	}
}

func TestRealGitWorktreeCopyAndCopyUnavailableAndPinnedPreTaskSnapshots(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := sqlitetest.OpenMigrated(t, Schemas()...)
	now := time.Date(2026, 12, 26, 11, 0, 0, 0, time.UTC)
	nowText := sqlite.FormatTime(now)
	if _, err := db.ExecContext(ctx,
		`INSERT INTO session (id, owner_id, agent_id, created_at, updated_at) VALUES (?, ?, 'main', ?, ?)`,
		"sess-copy", principal.OwnerID, nowText, nowText,
	); err != nil {
		t.Fatalf("seed session: %v", err)
	}

	fakeRuntime := durabletest.NewFake()
	fakeRuntime.RegisterHandler(child.HandlerName, func(context.Context, durable.Invocation) error { return nil })
	sessions := turnstore.NewSessionService(db)
	events := turnstore.NewEventStore(db)
	taintReader := turnstore.NewTaintReader(db)
	agentReg := buildChiefOfStaffTestRegistry(t, true)
	broker := newChiefOfStaffTestBroker(t, nil)

	childCfg := child.Default()
	childCfg.Enabled = true
	wtBaseDir := t.TempDir()
	wtMgr := &child.WorktreeManager{
		WorktreeBaseDir: wtBaseDir,
	}
	exposeFalse := false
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
		Worktrees:         wtMgr,
		ExposeDirectTools: &exposeFalse,
	})
	if err != nil {
		t.Fatalf("child.New: %v", err)
	}
	childSvc, _ := child.NewService(childMod.Registry())
	launcher, _ := child.AdaptRuntime(fakeRuntime)
	starter, _ := child.NewStarter(childSvc, launcher, nil)
	canceller, _ := child.NewDurableCanceller(fakeRuntime)

	chkCfg := workspace.DefaultCheckpointConfig()
	chkCfg.MaxFileBytes = 64 << 10
	chkCfg.MaxPerSession = 50
	chkMgr, err := workspace.NewCheckpointManager(&workspace.CheckpointManagerDeps{
		DB:       db,
		DataRoot: t.TempDir(),
		Config:   chkCfg,
		Clock:    func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewCheckpointManager: %v", err)
	}

	backend := &staffDelegationBackend{
		childMod:        childMod,
		childStore:      childMod.Store(),
		starter:         starter,
		canceller:       canceller,
		taintReader:     taintReader,
		extraChildTools: []string{staff.AskCoordinatorToolName},
		cfg:             childCfg,
		staffCfg:        staff.Default(),
		worktrees:       wtMgr,
	}
	staffMod, err := staff.New(&staff.ModuleDeps{
		DB:            db,
		Config:        staff.Default(),
		Catalog:       staffSpecialistCatalog{registry: agentReg, toolResolver: childAgentToolResolver{registry: agentReg, broker: broker}},
		Backend:       backend,
		Signals:       staffSignalSender{runtime: fakeRuntime},
		ToolInspector: staffToolActivityInspector{sessions: sessions, broker: broker},
		Snapshotter:   staffCheckpointSnapshotter{checkpoints: chkMgr, events: events},
		TaintReader:   taintReader,
		Logger:        slog.New(slog.DiscardHandler),
		Now:           func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("staff.New: %v", err)
	}

	gitRepo := t.TempDir()
	runGitCmd(t, gitRepo, "init")
	runGitCmd(t, gitRepo, "config", "user.email", "test@example.com")
	runGitCmd(t, gitRepo, "config", "user.name", "Aura Test")
	origContent := []byte("committed-v1\n")
	if err := os.WriteFile(filepath.Join(gitRepo, "app.txt"), origContent, 0o600); err != nil {
		t.Fatalf("write app.txt: %v", err)
	}
	runGitCmd(t, gitRepo, "add", "app.txt")
	runGitCmd(t, gitRepo, "commit", "-m", "initial")
	uncommittedContent := []byte("uncommitted-local-edit\n")
	if err := os.WriteFile(filepath.Join(gitRepo, "app.txt"), uncommittedContent, 0o600); err != nil {
		t.Fatalf("dirty app.txt: %v", err)
	}

	gitTarget := &turn.ExecutionTarget{
		Mode:      turn.ExecutionTargetModeStation,
		ProjectID: "proj_git",
		Folders: []turn.ResolvedProjectFolder{{
			ID:        "fld_git",
			Alias:     "repo",
			Location:  turn.ExecutionTargetModeStation,
			RootPath:  gitRepo,
			IsPrimary: true,
		}},
	}
	gitResp, err := staffMod.Service().Delegate(ctx, &staff.DelegateRequest{
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-copy",
		ParentTurnID:       "turn-git-wt",
		OwnerID:            principal.OwnerID,
		PrincipalClass:     principal.ClassOwner,
		ExecutionTarget:    gitTarget,
		Background:         true,
		Tasks: []staff.DelegationTaskSpec{{
			AgentID: "coder",
			Task:    "edit app.txt",
			Access:  staff.TaskAccessWrite,
		}},
	})
	if err != nil {
		t.Fatalf("Delegate git write: %v", err)
	}
	if len(gitResp.Delegations) != 1 {
		t.Fatalf("delegations = %d, want 1", len(gitResp.Delegations))
	}
	gd := gitResp.Delegations[0]
	if gd.WorkspaceMode != staff.WorkspaceModeWorktree || !gd.UncommittedLeftOut || gd.WorkspaceRoot == "" || gd.WorkspaceRoot == gitRepo {
		t.Fatalf("git write delegation = %+v, want worktree with UncommittedLeftOut=true", gd)
	}
	if err := os.WriteFile(filepath.Join(gd.WorkspaceRoot, "app.txt"), []byte("worker-change\n"), 0o600); err != nil {
		t.Fatalf("write inside worktree: %v", err)
	}
	afterProjectBytes, err := os.ReadFile(filepath.Join(gitRepo, "app.txt"))
	if err != nil {
		t.Fatalf("read project app.txt: %v", err)
	}
	if !bytes.Equal(afterProjectBytes, uncommittedContent) {
		t.Fatalf("project file changed during worktree write: got %q, want %q", afterProjectBytes, uncommittedContent)
	}

	emptyRepo := t.TempDir()
	runGitCmd(t, emptyRepo, "init")
	emptyTarget := &turn.ExecutionTarget{
		Mode:      turn.ExecutionTargetModeStation,
		ProjectID: "proj_empty",
		Folders: []turn.ResolvedProjectFolder{{
			ID:        "fld_empty",
			Alias:     "empty",
			Location:  turn.ExecutionTargetModeStation,
			RootPath:  emptyRepo,
			IsPrimary: true,
		}},
	}
	noCommitResp, err := staffMod.Service().Delegate(ctx, &staff.DelegateRequest{
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-copy",
		ParentTurnID:       "turn-no-commit",
		OwnerID:            principal.OwnerID,
		PrincipalClass:     principal.ClassOwner,
		ExecutionTarget:    emptyTarget,
		Background:         true,
		Tasks:              []staff.DelegationTaskSpec{{AgentID: "coder", Task: "edit empty repo", Access: staff.TaskAccessWrite}},
	})
	if err != nil {
		t.Fatalf("Delegate empty git repo: %v", err)
	}
	if noCommitResp.Delegations[0].State != staff.TaskStateFailed ||
		noCommitResp.Delegations[0].ErrorCode != string(staff.ErrorCodeCopyUnavailable) ||
		noCommitResp.Delegations[0].CopyUnavailableReason != string(staff.CopyUnavailableNoCommit) {
		t.Fatalf("no-commit delegation = %+v, want failed/staff_copy_unavailable/no_commit", noCommitResp.Delegations[0])
	}

	wtMgr.MinFreeBytes = 100 << 20
	wtMgr.FreeSpaceFn = func(string) (int64, error) { return 512, nil }
	noSpaceResp, err := staffMod.Service().Delegate(ctx, &staff.DelegateRequest{
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-copy",
		ParentTurnID:       "turn-no-space",
		OwnerID:            principal.OwnerID,
		PrincipalClass:     principal.ClassOwner,
		ExecutionTarget:    gitTarget,
		Background:         true,
		Tasks:              []staff.DelegationTaskSpec{{AgentID: "coder", Task: "edit full disk", Access: staff.TaskAccessWrite}},
	})
	if err != nil {
		t.Fatalf("Delegate full disk: %v", err)
	}
	if noSpaceResp.Delegations[0].ErrorCode != string(staff.ErrorCodeCopyUnavailable) ||
		noSpaceResp.Delegations[0].CopyUnavailableReason != string(staff.CopyUnavailableNoSpace) {
		t.Fatalf("no-space delegation = %+v, want staff_copy_unavailable/no_space", noSpaceResp.Delegations[0])
	}
	wtMgr.MinFreeBytes = 0
	wtMgr.FreeSpaceFn = nil

	backend.worktrees = nil
	disabledWTResp, err := staffMod.Service().Delegate(ctx, &staff.DelegateRequest{
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-copy",
		ParentTurnID:       "turn-wt-disabled",
		OwnerID:            principal.OwnerID,
		PrincipalClass:     principal.ClassOwner,
		ExecutionTarget:    gitTarget,
		Background:         true,
		Tasks:              []staff.DelegationTaskSpec{{AgentID: "coder", Task: "edit wt disabled", Access: staff.TaskAccessWrite}},
	})
	if err != nil {
		t.Fatalf("Delegate wt disabled: %v", err)
	}
	if disabledWTResp.Delegations[0].ErrorCode != string(staff.ErrorCodeCopyUnavailable) ||
		disabledWTResp.Delegations[0].CopyUnavailableReason != string(staff.CopyUnavailableDisabled) {
		t.Fatalf("disabled worktree delegation = %+v, want staff_copy_unavailable/disabled", disabledWTResp.Delegations[0])
	}
	backend.worktrees = wtMgr

	nonGitDir := t.TempDir()
	docPath := filepath.Join(nonGitDir, "report.txt")
	if err := os.WriteFile(docPath, []byte("before-change\n"), 0o600); err != nil {
		t.Fatalf("write report.txt: %v", err)
	}
	if err := os.WriteFile(filepath.Join(nonGitDir, "large.bin"), bytes.Repeat([]byte("A"), 70<<10), 0o600); err != nil {
		t.Fatalf("write large.bin: %v", err)
	}
	if err := os.Symlink(docPath, filepath.Join(nonGitDir, "report-link.txt")); err != nil {
		t.Fatalf("symlink report-link.txt: %v", err)
	}
	nonGitTarget := &turn.ExecutionTarget{
		Mode:      turn.ExecutionTargetModeStation,
		ProjectID: "proj_docs",
		Folders: []turn.ResolvedProjectFolder{{
			ID:        "fld_docs",
			Alias:     "docs",
			Location:  turn.ExecutionTargetModeStation,
			RootPath:  nonGitDir,
			IsPrimary: true,
		}},
	}
	ngResp, err := staffMod.Service().Delegate(ctx, &staff.DelegateRequest{
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-copy",
		ParentTurnID:       "turn-nongit",
		OwnerID:            principal.OwnerID,
		PrincipalClass:     principal.ClassOwner,
		ExecutionTarget:    nonGitTarget,
		Background:         true,
		Tasks:              []staff.DelegationTaskSpec{{AgentID: "coder", Task: "organize docs", Access: staff.TaskAccessWrite}},
	})
	if err != nil {
		t.Fatalf("Delegate non-git shared: %v", err)
	}
	ngd := ngResp.Delegations[0]
	if ngd.WorkspaceMode != staff.WorkspaceModeShared || ngd.CheckpointID == "" || ngd.SkippedLargeFiles != 1 || ngd.SkippedSymlinks != 1 {
		t.Fatalf("non-git shared delegation = %+v, want shared with checkpoint and skipped=(1,1)", ngd)
	}
	chk, found, err := chkMgr.Get(ctx, ngd.CheckpointID)
	if err != nil || !found || chk.SessionID != "sess-copy" || chk.PinnedUntil.IsZero() {
		t.Fatalf("pre-task checkpoint = (%+v, found=%v, err=%v), want pinned under parent session", chk, found, err)
	}

	if err := os.WriteFile(docPath, []byte("mutated-by-worker\n"), 0o600); err != nil {
		t.Fatalf("mutate report.txt: %v", err)
	}
	if _, err := chkMgr.Restore(ctx, ngd.CheckpointID); err != nil {
		t.Fatalf("Restore non-git pre-task snapshot: %v", err)
	}
	restored, err := os.ReadFile(docPath)
	if err != nil || string(restored) != "before-change\n" {
		t.Fatalf("restored report.txt = %q (err=%v), want before-change", string(restored), err)
	}

	gitSharedResp, err := staffMod.Service().Delegate(ctx, &staff.DelegateRequest{
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-copy",
		ParentTurnID:       "turn-git-shared",
		OwnerID:            principal.OwnerID,
		PrincipalClass:     principal.ClassOwner,
		ExecutionTarget:    gitTarget,
		Background:         true,
		Tasks: []staff.DelegationTaskSpec{{
			AgentID:       "coder",
			Task:          "edit git repo directly",
			Access:        staff.TaskAccessWrite,
			WorkspaceMode: staff.WorkspaceModeShared,
		}},
	})
	if err != nil {
		t.Fatalf("Delegate git shared: %v", err)
	}
	gsd := gitSharedResp.Delegations[0]
	if gsd.WorkspaceMode != staff.WorkspaceModeShared || gsd.CheckpointID == "" {
		t.Fatalf("git shared delegation = %+v, want shared with pre-task checkpoint", gsd)
	}
	if _, err := staffMod.Service().Delegate(ctx, &staff.DelegateRequest{
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-copy",
		ParentTurnID:       "turn-no-tools",
		OwnerID:            principal.OwnerID,
		PrincipalClass:     principal.ClassOwner,
		Background:         true,
		Tasks: []staff.DelegationTaskSpec{{
			AgentID: "coder",
			Task:    "request forbidden tool",
			Access:  staff.TaskAccessWrite,
			Tools:   []string{"plan_submit"},
		}},
	}); !fault.HasCode(err, staff.ErrorCodePermissionDenied) {
		t.Fatalf("forged forbidden tool err = %v, want %s", err, staff.ErrorCodePermissionDenied)
	}

	parentGitRepo := t.TempDir()
	runGitCmd(t, parentGitRepo, "init")
	runGitCmd(t, parentGitRepo, "config", "user.email", "test@example.com")
	runGitCmd(t, parentGitRepo, "config", "user.name", "Aura Test")
	subInGit := filepath.Join(parentGitRepo, "sub-attached")
	if err := os.MkdirAll(subInGit, 0o700); err != nil {
		t.Fatalf("mkdir sub-attached: %v", err)
	}
	if err := os.WriteFile(filepath.Join(subInGit, "sub.txt"), []byte("sub-v1\n"), 0o600); err != nil {
		t.Fatalf("write sub.txt: %v", err)
	}
	runGitCmd(t, parentGitRepo, "add", ".")
	runGitCmd(t, parentGitRepo, "commit", "-m", "initial")
	subGitTarget := &turn.ExecutionTarget{
		Mode:      turn.ExecutionTargetModeStation,
		ProjectID: "proj_sub_git",
		Folders: []turn.ResolvedProjectFolder{{
			ID:        "fld_sub_git",
			Alias:     "sub",
			Location:  turn.ExecutionTargetModeStation,
			RootPath:  subInGit,
			IsPrimary: true,
		}},
	}
	if _, err := staffMod.Service().Delegate(ctx, &staff.DelegateRequest{
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-copy",
		ParentTurnID:       "turn-sub-git-explicit-wt",
		OwnerID:            principal.OwnerID,
		PrincipalClass:     principal.ClassOwner,
		ExecutionTarget:    subGitTarget,
		Background:         true,
		Tasks: []staff.DelegationTaskSpec{{
			AgentID:       "coder",
			Task:          "try escaping worktree",
			Access:        staff.TaskAccessWrite,
			WorkspaceMode: staff.WorkspaceModeWorktree,
		}},
	}); !fault.HasCode(err, staff.ErrorCodePermissionDenied) {
		t.Fatalf("explicit worktree on subfolder of parent git repo err = %v, want %s", err, staff.ErrorCodePermissionDenied)
	}
	subFallbackResp, err := staffMod.Service().Delegate(ctx, &staff.DelegateRequest{
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-copy",
		ParentTurnID:       "turn-sub-git-default",
		OwnerID:            principal.OwnerID,
		PrincipalClass:     principal.ClassOwner,
		ExecutionTarget:    subGitTarget,
		Background:         true,
		Tasks: []staff.DelegationTaskSpec{{
			AgentID: "coder",
			Task:    "edit inside attached subfolder",
			Access:  staff.TaskAccessWrite,
		}},
	})
	if err != nil {
		t.Fatalf("Delegate subfolder of parent git repo: %v", err)
	}
	if len(subFallbackResp.Delegations) != 1 || subFallbackResp.Delegations[0].WorkspaceMode != staff.WorkspaceModeShared || subFallbackResp.Delegations[0].CheckpointID == "" {
		t.Fatalf("subfolder inside parent git repo delegation = %+v, want shared with pre-task checkpoint", subFallbackResp.Delegations)
	}

	roGitTarget := &turn.ExecutionTarget{
		Mode:      turn.ExecutionTargetModeStation,
		ProjectID: "proj_ro_git",
		Folders: []turn.ResolvedProjectFolder{{
			ID:        "fld_ro_git",
			Alias:     "ro-repo",
			Location:  turn.ExecutionTargetModeStation,
			RootPath:  gitRepo,
			ReadOnly:  true,
			IsPrimary: true,
		}},
	}
	for _, mode := range []string{"", staff.WorkspaceModeWorktree, staff.WorkspaceModeShared} {
		if _, err := staffMod.Service().Delegate(ctx, &staff.DelegateRequest{
			CoordinatorAgentID: "main",
			ParentSessionID:    "sess-copy",
			ParentTurnID:       "turn-ro-" + mode,
			OwnerID:            principal.OwnerID,
			PrincipalClass:     principal.ClassOwner,
			ExecutionTarget:    roGitTarget,
			Background:         true,
			Tasks: []staff.DelegationTaskSpec{{
				AgentID:       "coder",
				Task:          "write to read-only repo",
				Access:        staff.TaskAccessWrite,
				WorkspaceMode: mode,
			}},
		}); !fault.HasCode(err, staff.ErrorCodePermissionDenied) {
			t.Fatalf("read-only git folder write (mode=%q) err = %v, want %s", mode, err, staff.ErrorCodePermissionDenied)
		}
	}
}
