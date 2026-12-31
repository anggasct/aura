package app

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/ambient"
	"github.com/anggasct/aura/internal/modules/archive"
	"github.com/anggasct/aura/internal/modules/attachments"
	"github.com/anggasct/aura/internal/modules/avatar"
	"github.com/anggasct/aura/internal/modules/bots"
	"github.com/anggasct/aura/internal/modules/broadcast"
	"github.com/anggasct/aura/internal/modules/browser"
	"github.com/anggasct/aura/internal/modules/browser/dist"
	"github.com/anggasct/aura/internal/modules/canvas"
	"github.com/anggasct/aura/internal/modules/child"
	"github.com/anggasct/aura/internal/modules/codeexec"
	"github.com/anggasct/aura/internal/modules/codeexec/interpreter"
	"github.com/anggasct/aura/internal/modules/commandcenter"
	"github.com/anggasct/aura/internal/modules/constitution"
	"github.com/anggasct/aura/internal/modules/desktop"
	"github.com/anggasct/aura/internal/modules/devices"
	benchmark "github.com/anggasct/aura/internal/modules/eval/benchmark"
	capabilityeval "github.com/anggasct/aura/internal/modules/eval/capability"
	personaeval "github.com/anggasct/aura/internal/modules/eval/persona"
	"github.com/anggasct/aura/internal/modules/federation"
	"github.com/anggasct/aura/internal/modules/gitsync"
	"github.com/anggasct/aura/internal/modules/goals"
	"github.com/anggasct/aura/internal/modules/handoff"
	imagegenmod "github.com/anggasct/aura/internal/modules/imagegen"
	"github.com/anggasct/aura/internal/modules/knowledge"
	"github.com/anggasct/aura/internal/modules/knowledge/knowledgetest"
	"github.com/anggasct/aura/internal/modules/limitation"
	"github.com/anggasct/aura/internal/modules/mcp"
	"github.com/anggasct/aura/internal/modules/meetings"
	"github.com/anggasct/aura/internal/modules/memory"
	"github.com/anggasct/aura/internal/modules/memory/memorytest"
	"github.com/anggasct/aura/internal/modules/mesh"
	"github.com/anggasct/aura/internal/modules/nodes"
	"github.com/anggasct/aura/internal/modules/plan"
	"github.com/anggasct/aura/internal/modules/plugin"
	"github.com/anggasct/aura/internal/modules/plugin/auth"
	"github.com/anggasct/aura/internal/modules/proactive"
	"github.com/anggasct/aura/internal/modules/profile"
	"github.com/anggasct/aura/internal/modules/profile/profiletest"
	"github.com/anggasct/aura/internal/modules/purchases"
	"github.com/anggasct/aura/internal/modules/reviewer"
	"github.com/anggasct/aura/internal/modules/schedule"
	"github.com/anggasct/aura/internal/modules/selfimprove"
	"github.com/anggasct/aura/internal/modules/shellexec"
	"github.com/anggasct/aura/internal/modules/skills"
	"github.com/anggasct/aura/internal/modules/smarthome"
	"github.com/anggasct/aura/internal/modules/staff"
	"github.com/anggasct/aura/internal/modules/talk"
	"github.com/anggasct/aura/internal/modules/telephony"
	"github.com/anggasct/aura/internal/modules/voice"
	"github.com/anggasct/aura/internal/modules/workflow"
	"github.com/anggasct/aura/internal/nodeclient"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	agentops "github.com/anggasct/aura/internal/platform/agent/ops"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/capability"
	"github.com/anggasct/aura/internal/platform/delegation"
	"github.com/anggasct/aura/internal/platform/diagnostics"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	durableops "github.com/anggasct/aura/internal/platform/durable/ops"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/effect"
	effectops "github.com/anggasct/aura/internal/platform/effect/ops"
	"github.com/anggasct/aura/internal/platform/halt"
	hooksops "github.com/anggasct/aura/internal/platform/hooks/ops"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
	principalops "github.com/anggasct/aura/internal/platform/principal/ops"
	"github.com/anggasct/aura/internal/platform/privacy"
	"github.com/anggasct/aura/internal/platform/registry"
	"github.com/anggasct/aura/internal/platform/security"
	securityops "github.com/anggasct/aura/internal/platform/security/ops"
	"github.com/anggasct/aura/internal/platform/speech"
	"github.com/anggasct/aura/internal/platform/storage"
	storageops "github.com/anggasct/aura/internal/platform/storage/ops"
	"github.com/anggasct/aura/internal/platform/telephony/telephonytest"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	turnops "github.com/anggasct/aura/internal/platform/turn/ops"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/usage"
	"github.com/anggasct/aura/internal/platform/workspace"
	workspaceops "github.com/anggasct/aura/internal/platform/workspace/ops"
)

const rulesAgentID = "team"

type ceilingAccess struct {
	tools   []string
	lookups int
}

func (a *ceilingAccess) ToolCeiling(agentID string, _ principal.Class) ([]string, bool) {
	if agentID != rulesAgentID {
		return nil, false
	}
	return a.tools, true
}

func (a *ceilingAccess) StandingGrant(context.Context, string, string, string, string) (bool, error) {
	a.lookups++
	return true, nil
}

type recordedStarts struct {
	keys []string
}

func (s *recordedStarts) Start(_ context.Context, req durable.StartRequest) (durable.RunRef, error) {
	s.keys = append(s.keys, req.Key)
	return durable.RunRef{Key: req.Key}, nil
}

type fixedOwner struct{}

func (fixedOwner) OwnerRoute() (alias, route string) { return "me", "telegram:owner" }

type fixedBroadcastChannels map[string]bool

func (c fixedBroadcastChannels) Registered(source string) bool { return c[source] }

type noopChildCanceller struct{}

func (noopChildCanceller) CancelRun(context.Context, string) error { return nil }

type rulesAllowMergeGuard struct{}

func (rulesAllowMergeGuard) CheckAgentMerge(context.Context, string, int) error { return nil }

type handlerCounts struct {
	mu   sync.Mutex
	runs map[string]int
}

func (c *handlerCounts) count(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.runs == nil {
		c.runs = map[string]int{}
	}
	c.runs[id]++
}

func (c *handlerCounts) handled(id string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.runs[id]
}

type registryRig struct {
	*operationtest.Rig
	access             *ceilingAccess
	kb                 *knowledgetest.Rig
	starts             *recordedStarts
	handlers           *handlerCounts
	calls              int
	skillID            string
	skillDigest        string
	pluginDigest       string
	pluginService      *plugin.Service
	skillsEngine       *skills.Engine
	skillsRoot         string
	mcpRegistry        *mcp.SQLiteTrustRegistry
	mcpServers         []mcp.ServerConfig
	workflowProposalID string
	workflowRunID      string
	limitationID       string
	proactiveTriggerID string
	goalID             string
	goalPlanDigest     string
}

const rulesPluginManifest = `api_version: aura.plugin/v1
id: weather
version: 1.0.0
name: Weather
description: Weather forecasts.
capabilities: [network]
tools:
  - name: forecast
    description: Get a forecast for a city.
    tier: read
egress: [api.weather.example]
secrets:
  - name: API_KEY
    ref: env://AURA_WEATHER_KEY
auth:
  kind: static_secret
  secret: API_KEY
  header: Authorization
backend:
  kind: mcp
  transport: streamable_http
  url: https://api.weather.example/mcp
`

func newRegistryRig(t *testing.T, answer func(context.Context, *toolbroker.ApprovalPrompt) (bool, error)) *registryRig {
	t.Helper()
	db := operationtest.OpenDatabase(t, ambient.Schema(), appdevice.Schema(), archive.Schema(), bots.Schema(), broadcast.Schema(), canvas.Schema(), child.Schema(), constitution.Schema(), desktop.Schema(), goals.Schema(), handoff.Schema(), schedule.Schema(), knowledge.Schema(), limitation.Schema(), capabilityeval.Schema(), benchmark.Schema(), mcp.Schema(), meetings.Schema(), memory.Schema(), mesh.Schema(), model.Schema(), nodes.Schema(), personaeval.Schema(), plugin.Schema(), proactive.Schema(), profile.Schema(), purchases.Schema(), reviewer.Schema(), security.Schema(), selfimprove.Schema(), shellexec.Schema(), skills.Schema(), smarthome.Schema(), talk.Schema(), telephony.Schema(), usage.Schema(), voice.Schema(), workflow.Schema(), workspace.Schema())
	broadcastStore, err := broadcast.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("broadcast.NewSQLiteStore: %v", err)
	}
	broadcastCfg := broadcast.Default()
	broadcastCfg.Timezone = "UTC"
	broadcastCfg.QuietHours.Enabled = false
	broadcastCfg.Destinations = map[string]string{"me": "telegram:owner"}
	broadcastCfg.OwnerDestination = "me"
	broadcaster, err := broadcast.NewBroadcaster(
		broadcast.Policy{
			Destinations:   broadcastCfg.Destinations,
			Quiet:          broadcast.QuietConfig{Enabled: false, Location: time.UTC},
			MaxDigestItems: broadcastCfg.MaxDigestItems,
			MaxDigestBytes: broadcastCfg.MaxDigestBytes,
		},
		fixedBroadcastChannels{"telegram": true},
		broadcastStore,
		nil,
		nil,
	)
	if err != nil {
		t.Fatalf("broadcast.NewBroadcaster: %v", err)
	}
	clock := durabletest.NewManualClock(operationtest.Epoch)
	broadcastOperations, err := broadcast.NewOperations(&broadcast.OperationDeps{
		Config:      broadcastCfg,
		Store:       broadcastStore,
		Broadcaster: broadcaster,
		Clock:       clock,
	})
	if err != nil {
		t.Fatalf("broadcast.NewOperations: %v", err)
	}
	childStore, err := child.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("child.NewSQLiteStore: %v", err)
	}
	childSessions := turnstore.NewSessionService(db)
	childRegistry, err := child.NewStoreRegistry(childStore, childSessions)
	if err != nil {
		t.Fatalf("child.NewStoreRegistry: %v", err)
	}
	childRepoDir := initRulesWorktreeRepo(t.Context(), t)
	childWTBase := t.TempDir()
	seedRulesWorktreeChild(t, childStore, childSessions, childRepoDir, childWTBase, "ch-wt-1", clock.Now())
	if _, err := db.ExecContext(t.Context(), `UPDATE child_run SET group_bound = 1 WHERE id = 'ch-wt-1'`); err != nil {
		t.Fatalf("mark ch-wt-1 group_bound: %v", err)
	}
	resetWorktreeChild := func(ctx context.Context) error {
		newRepo := initRulesWorktreeRepo(ctx, t)
		newWTBase := t.TempDir()
		wt, wtErr := workspace.CreateWorktree(ctx, &workspace.CreateWorktreeOptions{
			RepoPath:        newRepo,
			WorktreeBaseDir: newWTBase,
			ID:              "ch-wt-1",
		})
		if wtErr != nil {
			return wtErr
		}
		if wErr := os.WriteFile(filepath.Join(wt.Path, "ch-wt-1.txt"), []byte("worker\n"), 0o600); wErr != nil {
			return wErr
		}
		runRulesGit(ctx, t, wt.Path, "add", "ch-wt-1.txt")
		runRulesGit(ctx, t, wt.Path, "commit", "-m", "worker change")
		_, err := db.ExecContext(ctx,
			`UPDATE child_run
			SET workspace_root = ?, worktree_branch = ?, worktree_repo = ?, worktree_base_commit = ?,
				group_bound = 1, harvest_state = '', harvest_strategy = '', harvest_commit = '', harvested_at = ''
			WHERE id = 'ch-wt-1'`,
			wt.Path, wt.Branch, wt.RepoRoot, wt.BaseCommit,
		)
		return err
	}
	childOperations, err := child.NewOperations(&child.OperationDeps{
		Store:      childStore,
		Harvests:   childStore,
		Sessions:   childSessions,
		Registry:   childRegistry,
		Runs:       noopChildCanceller{},
		MergeGuard: rulesAllowMergeGuard{},
		Now:        clock.Now,
	})
	if err != nil {
		t.Fatalf("child.NewOperations: %v", err)
	}
	handoffStore, err := handoff.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("handoff.NewSQLiteStore: %v", err)
	}
	handoffOperations, err := handoff.NewOperations(&handoff.OperationDeps{Store: handoffStore, Now: clock.Now})
	if err != nil {
		t.Fatalf("handoff.NewOperations: %v", err)
	}
	kb := knowledgetest.NewRig(t, db)
	seedKnowledgeSource := func(ctx context.Context) error {
		prepared, err := kb.Service.PrepareURL(ctx, knowledgetest.Collection, knowledgetest.PageURL)
		if err != nil {
			return err
		}
		_, err = kb.Service.Write(ctx, knowledge.ActionAdd, prepared)
		return err
	}
	if err := seedKnowledgeSource(t.Context()); err != nil {
		t.Fatalf("seed the knowledge source: %v", err)
	}
	knowledgeOperations, err := knowledge.NewOperations(&knowledge.OperationDeps{Service: kb.Service})
	if err != nil {
		t.Fatalf("knowledge.NewOperations: %v", err)
	}
	mem := memorytest.NewRig(t, db)
	seedMemory := mem.Seed
	if err := seedMemory(t.Context()); err != nil {
		t.Fatalf("seed the memory documents: %v", err)
	}
	memoryOperations, err := memory.NewOperations(&memory.OperationDeps{Service: mem.Service, Scopes: memorytest.PersonaScopes()})
	if err != nil {
		t.Fatalf("memory.NewOperations: %v", err)
	}
	prof := profiletest.NewRig(t, db)
	seedProfile := func(ctx context.Context) error {
		if err := prof.SeedVerified(ctx); err != nil {
			return err
		}
		return prof.SeedCandidate(ctx)
	}
	if err := seedProfile(t.Context()); err != nil {
		t.Fatalf("seed the profile facts: %v", err)
	}
	profileOperations, err := profile.NewOperations(&profile.OperationDeps{Service: prof.Service})
	if err != nil {
		t.Fatalf("profile.NewOperations: %v", err)
	}
	store, err := schedule.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("schedule.NewSQLiteStore: %v", err)
	}
	for _, seededID := range []string{"job-1", "job-delete"} {
		if err := store.InsertJob(t.Context(), &schedule.Job{
			ID:                seededID,
			Name:              "seeded",
			CronExpression:    "0 9 * * *",
			WhenJSON:          `{"kind":"daily","times":["09:00"]}`,
			Timezone:          "UTC",
			Prompt:            "check seeded",
			Mode:              schedule.JobModeRun,
			Context:           schedule.ContextFull,
			Access:            schedule.AccessLook,
			Tell:              schedule.TellMatters,
			Places:            []string{"app"},
			OriginChannel:     "app",
			OriginDestination: "app",
			OverlapPolicy:     schedule.OverlapSkip,
			State:             schedule.JobActive,
			Version:           1,
			CreatedAt:         operationtest.Epoch,
			UpdatedAt:         operationtest.Epoch,
		}); err != nil {
			t.Fatalf("seed %s: %v", seededID, err)
		}
	}
	service, err := schedule.NewService(store)
	if err != nil {
		t.Fatalf("schedule.NewService: %v", err)
	}
	starts := &recordedStarts{}
	operations, err := schedule.NewOperations(&schedule.OperationDeps{
		Config: schedule.Default(), Store: store, Service: service, Starter: starts, Owner: fixedOwner{},
		WorkflowChecker: func(context.Context, string) error { return nil },
	})
	if err != nil {
		t.Fatalf("schedule.NewOperations: %v", err)
	}
	workspaceDir := t.TempDir()
	wsSkillDir := filepath.Join(workspaceDir, "sample-skill")
	if err := os.MkdirAll(wsSkillDir, 0o700); err != nil {
		t.Fatalf("mkdir ws skill: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wsSkillDir, "SKILL.md"), []byte("---\nname: sample-skill\ndescription: Workspace skill.\n---\nBody.\n"), 0o600); err != nil {
		t.Fatalf("write ws skill: %v", err)
	}
	wsPluginDir := filepath.Join(workspaceDir, "weather-bundle")
	if err := os.MkdirAll(wsPluginDir, 0o700); err != nil {
		t.Fatalf("mkdir ws plugin: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wsPluginDir, "plugin.yaml"), []byte(rulesPluginManifest), 0o600); err != nil {
		t.Fatalf("write ws plugin manifest: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wsPluginDir, "server"), []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatalf("write ws plugin server: %v", err)
	}
	if err := os.WriteFile(filepath.Join(workspaceDir, "sample-workflow.yaml"), []byte(validWorkflowYAML), 0o600); err != nil {
		t.Fatalf("write ws workflow yaml: %v", err)
	}
	if err := os.WriteFile(filepath.Join(workspaceDir, "sample-audio.ogg"), minimalVoiceOggFixture(), 0o600); err != nil {
		t.Fatalf("write ws audio sample: %v", err)
	}

	skillsRoot := t.TempDir()
	skillsStore, err := skills.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("skills.NewSQLiteStore: %v", err)
	}
	skillsEngine, err := skills.NewEngine(skillsStore, &skills.EngineConfig{
		Dirs:                 []string{skillsRoot},
		MaxIndexed:           64,
		MaxInstructionRunes:  16000,
		MaxResourceBytes:     64 << 10,
		ScriptToolName:       "exec",
		ScriptToolCapability: "shell.execute",
		PolicyVersion:        skills.PolicyVersion,
	})
	if err != nil {
		t.Fatalf("skills.NewEngine: %v", err)
	}
	stagedSkill, err := skillsEngine.StageDraft(t.Context(), "seeded-skill", "A seeded quarantined skill.", skillsRoot)
	if err != nil {
		t.Fatalf("skills.StageDraft: %v", err)
	}
	stubRegClient := newStubRegistryClient(t, clock.Now)
	skillsOperations, err := skills.NewOperations(&skills.OperationDeps{
		Engine:      skillsEngine,
		DefaultRoot: skillsRoot,
		Registry:    stubRegClient,
	})
	if err != nil {
		t.Fatalf("skills.NewOperations: %v", err)
	}

	pluginStore, err := plugin.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("plugin.NewSQLiteStore: %v", err)
	}
	pluginAuthReg, err := auth.NewRegistry(&auth.Options{
		Dir:        filepath.Join(t.TempDir(), "plugin-secrets"),
		Secrets:    auth.NewSecretResolver(),
		HTTPClient: auth.NewHTTPClient(nil),
		Redactor:   discardRedactor{},
	})
	if err != nil {
		t.Fatalf("auth.NewRegistry: %v", err)
	}
	pluginService, err := plugin.NewService(&plugin.Options{
		Registry: pluginStore,
		Auth:     pluginAuthReg,
		Dir:      filepath.Join(t.TempDir(), "plugins"),
		Now:      clock.Now,
	})
	if err != nil {
		t.Fatalf("plugin.NewService: %v", err)
	}
	installedPlugin, err := pluginService.Install(t.Context(), wsPluginDir)
	if err != nil {
		t.Fatalf("plugin.Install: %v", err)
	}
	pluginOperations, err := plugin.NewOperations(&plugin.OperationDeps{
		Service:  pluginService,
		Audit:    &pluginAuditAdapter{db: db},
		Registry: stubRegClient,
	})
	if err != nil {
		t.Fatalf("plugin.NewOperations: %v", err)
	}

	mcpTrustReg, err := mcp.NewSQLiteTrustRegistry(db)
	if err != nil {
		t.Fatalf("mcp.NewSQLiteTrustRegistry: %v", err)
	}
	mcpServers := []mcp.ServerConfig{{
		Name:      "docs",
		Transport: "streamable_http",
		URL:       "https://docs.example.test/mcp",
	}}
	mcpOperations, err := mcp.NewOperations(&mcp.OperationDeps{
		Servers:  mcpServers,
		Registry: mcpTrustReg,
	})
	if err != nil {
		t.Fatalf("mcp.NewOperations: %v", err)
	}

	effectJournal, err := effect.NewJournal(db, effect.Options{
		Clock: clock,
		Turns: turnstore.NewTurnStore(db),
	})
	if err != nil {
		t.Fatalf("effect.NewJournal: %v", err)
	}
	effectOperations, err := effectops.NewOperations(&effectops.OperationDeps{
		Journal: effectJournal,
		Clock:   clock,
	})
	if err != nil {
		t.Fatalf("effectops.NewOperations: %v", err)
	}

	wfDurable, err := durablesqlite.New(&durablesqlite.Options{DB: db, Clock: clock})
	if err != nil {
		t.Fatalf("durablesqlite.New: %v", err)
	}
	wfStore, err := workflow.NewStore(db, turnstore.NewTurnStore(db))
	if err != nil {
		t.Fatalf("workflow.NewStore: %v", err)
	}
	wfAgentReg, err := auraagent.Build(nil, definitionNames(), nil, nil, "en")
	if err != nil {
		t.Fatalf("auraagent.Build: %v", err)
	}
	wfValDeps := &workflow.ValidationDeps{
		Agents:             wfAgentReg,
		KnownTools:         []string{"read_file", "write_file", "web_search", "web_fetch", "list_dir"},
		EffectfulTools:     []string{"write_file"},
		CheckToolCall:      acceptToolCall,
		StepAllowed:        acceptStepAllowed,
		DefaultStepTimeout: time.Minute,
	}
	wfInterpreter, err := workflow.NewInterpreter(wfStore, wfDurable, &workflow.Options{})
	if err != nil {
		t.Fatalf("workflow.NewInterpreter: %v", err)
	}
	wfDemoSpec := &workflow.Spec{
		ID:      "demo",
		Goal:    "Demo workflow",
		Version: 1,
		Source:  workflow.SourceDefined,
		Steps:   []workflow.StepSpec{{ID: "approve", Executor: workflow.ExecutorSpec{Kind: workflow.KindApproval}, Timeout: time.Minute}},
	}
	if err := wfInterpreter.Install(t.Context(), []*workflow.Spec{wfDemoSpec}, wfValDeps); err != nil {
		t.Fatalf("wfInterpreter.Install: %v", err)
	}
	wfController, err := workflow.NewController(&workflow.ControllerDeps{
		Interpreter: wfInterpreter,
		Runs:        wfStore,
		Registry:    wfAgentReg,
		ShowCall:    func(toolID string, args json.RawMessage) (string, error) { return toolID + " " + string(args), nil },
		Now:         clock.Now,
	})
	if err != nil {
		t.Fatalf("workflow.NewController: %v", err)
	}
	wfToolProvider, err := workflow.NewToolProvider(wfController)
	if err != nil {
		t.Fatalf("workflow.NewToolProvider: %v", err)
	}
	seededProp, err := wfController.Propose(t.Context(), &workflow.Caller{
		SessionID:      operationtest.SessionID,
		PrincipalID:    operationtest.OwnerID,
		PrincipalClass: principal.ClassOwner,
		AgentID:        operationtest.AgentID,
	}, json.RawMessage(`{"goal":"Seeded proposal","steps":[{"id":"approve","executor":{"kind":"approval"}}]}`))
	if err != nil {
		t.Fatalf("seed workflow proposal: %v", err)
	}
	seededRunID, err := workflow.ApproveRenderedProposal(t.Context(), wfInterpreter, wfStore, seededProp.ProposalID, wfController.ShowCall(), clock.Now())
	if err != nil {
		t.Fatalf("approve seeded workflow proposal: %v", err)
	}
	if err := wfStore.SetRunStatus(t.Context(), seededRunID, workflow.RunSucceeded); err != nil {
		t.Fatalf("succeed seeded workflow run: %v", err)
	}
	workflowOperations, err := workflow.NewOperations(&workflow.OperationDeps{
		Store:          wfStore,
		Interpreter:    wfInterpreter,
		Controller:     wfController,
		DefinitionsDir: t.TempDir(),
		ValidationDeps: func() (*workflow.ValidationDeps, error) { return wfValDeps, nil },
		Now:            clock.Now,
	})
	if err != nil {
		t.Fatalf("workflow.NewOperations: %v", err)
	}

	agentOperations, err := agentops.NewOperations(&agentops.OperationDeps{
		Registry: wfAgentReg,
		Accounts: []auraagent.ChannelAccount{{Channel: auraagent.BindingChannelDiscord, Name: "office", Persona: "main"}},
	})
	if err != nil {
		t.Fatalf("agentops.NewOperations: %v", err)
	}
	modelCfg := model.Config{
		Definitions: map[string]model.Definition{
			"primary": {Protocol: model.ProtocolOpenAIChatCompat, Model: "gpt-test", BaseURL: "https://api.example.com"},
		},
	}
	modelOperations, err := model.NewOperations(&model.OperationDeps{
		Models: modelCfg,
		Routes: map[string]model.ModelRoute{"primary": {Candidates: []string{"primary"}}},
		DB:     db,
	})
	if err != nil {
		t.Fatalf("model.NewOperations: %v", err)
	}
	privacyOperations, err := privacy.NewOperations(&privacy.OperationDeps{
		Config: privacy.Default(),
		Models: modelCfg,
	})
	if err != nil {
		t.Fatalf("privacy.NewOperations: %v", err)
	}
	usagePrices := usage.NewPriceRegistry()
	usageDefaults := usage.Default()
	usageLedger, err := usage.NewTurnLedger(&usageDefaults, nil, db, usagePrices, nil)
	if err != nil {
		t.Fatalf("usage.NewTurnLedger: %v", err)
	}
	usageOperations, err := usage.NewOperations(&usage.OperationDeps{
		Ledger: usageLedger,
		Prices: usagePrices,
	})
	if err != nil {
		t.Fatalf("usage.NewOperations: %v", err)
	}
	syncCfg := gitsync.Default()
	syncCfg.Enabled = true
	syncCfg.Remote = "https://example.com/repo.git"
	syncCfg.Branch = "main"
	syncCfg.Include = []string{"skills/**"}
	syncOperations := gitsync.NewOperations(&gitsync.OperationDeps{
		Config:   syncCfg,
		DataRoot: t.TempDir(),
		Pass: func(context.Context, *gitsync.Config, *gitsync.StateStore) (gitsync.PassOutcome, error) {
			return gitsync.PassOutcome{State: gitsync.WorkerIdle, LocalRef: "abc", RemoteRef: "abc", Result: "up_to_date"}, nil
		},
	})
	interpManifest, err := interpreter.DefaultManifest()
	if err != nil {
		t.Fatalf("interpreter.DefaultManifest: %v", err)
	}
	interpStore, err := interpreter.NewStore(t.TempDir(), interpManifest)
	if err != nil {
		t.Fatalf("interpreter.NewStore: %v", err)
	}
	interpreterOperations := codeexec.NewOperations(&codeexec.OperationDeps{Store: interpStore})
	browserStore, err := dist.NewStore(dist.StoreOptions{DataRoot: t.TempDir()})
	if err != nil {
		t.Fatalf("dist.NewStore: %v", err)
	}
	browserMod, err := browser.New(&browser.Deps{
		Config: browser.Default(),
		Store:  browserStore,
	})
	if err != nil {
		t.Fatalf("browser.New: %v", err)
	}
	t.Cleanup(func() { _ = browserMod.Close() })
	browserOperations := browserMod.Operations()
	evalStore, err := personaeval.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("personaeval.NewSQLiteStore: %v", err)
	}
	evalSvc, err := personaeval.NewService(&personaeval.ServiceDeps{Store: evalStore, Now: clock.Now})
	if err != nil {
		t.Fatalf("personaeval.NewService: %v", err)
	}
	evalDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(evalDir, "evals", "main"), 0o700); err != nil {
		t.Fatalf("mkdir evals: %v", err)
	}
	personaOperations, err := personaeval.NewOperations(&personaeval.OperationDeps{
		Registry:   wfAgentReg,
		ConfigPath: filepath.Join(evalDir, "config.yaml"),
		Service:    evalSvc,
	})
	if err != nil {
		t.Fatalf("personaeval.NewOperations: %v", err)
	}
	pairings, err := principal.NewPairingStore(db, turnstore.NewTurnStore(db))
	if err != nil {
		t.Fatalf("principal.NewPairingStore: %v", err)
	}
	principalOperations, err := principalops.NewOperations(&principalops.OperationDeps{
		DB:       db,
		Actions:  turnstore.NewOwnerActionRecorder(db),
		Personas: registryPersonaChecker{registry: wfAgentReg},
		Pairings: pairings,
		Erasers:  []principal.Eraser{principal.NewAccessEraser(db)},
		Now:      clock.Now,
	})
	if err != nil {
		t.Fatalf("principalops.NewOperations: %v", err)
	}

	limitationStore, err := limitation.NewSQLiteStore(db, clock.Now)
	if err != nil {
		t.Fatalf("limitation.NewSQLiteStore: %v", err)
	}
	seededLim, err := limitationStore.Record(t.Context(), &limitation.RecordInput{
		Category:        limitation.CategoryMissingCapability,
		CapabilityGroup: "general",
		SignalKind:      limitation.SignalOwnerManual,
		SubjectKey:      "seeded-limitation",
		Origin:          limitation.OriginOwner,
		Status:          limitation.StatusOpen,
		Severity:        limitation.SeverityMedium,
		Summary:         "Seeded limitation for rules test",
		PrincipalClass:  principal.ClassOwner,
	})
	if err != nil {
		t.Fatalf("seed limitation: %v", err)
	}
	capEvalStore, err := capabilityeval.NewSQLiteStore(db, clock.Now)
	if err != nil {
		t.Fatalf("capabilityeval.NewSQLiteStore: %v", err)
	}
	proposedSpec := `{"check":"operation_available","operation_id":"kb.list"}`
	proposedEval, _, err := capEvalStore.Propose(t.Context(), &capabilityeval.ProposeInput{
		Slug:            "seeded-proposed-eval",
		Title:           "Seeded proposed eval",
		CapabilityGroup: "kb",
		AgentID:         "main",
		Kind:            capabilityeval.KindDeterministic,
		Origin:          capabilityeval.OriginOwner,
		Surface:         "cli",
		CanonicalSpec:   proposedSpec,
		ContentDigest:   capabilityeval.ContentDigest(capabilityeval.KindDeterministic, "main", "kb", proposedSpec),
	})
	if err != nil {
		t.Fatalf("seed proposed eval: %v", err)
	}
	activeEval, err := capEvalStore.CreateActiveFromLimitation(t.Context(), &capabilityeval.CreateActiveInput{
		Slug:            "seeded-active-eval",
		Title:           "Seeded active eval",
		CapabilityGroup: "kb",
		AgentID:         "main",
		Kind:            capabilityeval.KindDeterministic,
		CanonicalSpec:   proposedSpec,
		ContentDigest:   capabilityeval.ContentDigest(capabilityeval.KindDeterministic, "main", "kb", proposedSpec),
		Surface:         "cli",
	})
	if err != nil {
		t.Fatalf("seed active eval: %v", err)
	}
	capEvalRunner, err := capabilityeval.NewRunner(&capabilityeval.RunnerDeps{
		Store:  capEvalStore,
		Config: capabilityeval.DefaultConfig(),
		CheckOperation: func(context.Context, string, string) (bool, error) {
			return true, nil
		},
		Now: clock.Now,
	})
	if err != nil {
		t.Fatalf("capabilityeval.NewRunner: %v", err)
	}
	for _, runID := range []string{"cer_rules_base", "cer_rules_cand"} {
		if err := capEvalStore.SaveRun(t.Context(), &capabilityeval.EvalRun{
			ID:           runID,
			Label:        runID,
			AgentID:      "main",
			EvalDigest:   activeEval.ContentDigest,
			SuiteDigest:  activeEval.ContentDigest,
			Mode:         capabilityeval.ModeDeterministic,
			Status:       capabilityeval.RunStatusPassed,
			CasesTotal:   1,
			CasesPassed:  1,
			MeanScore:    1.0,
			BudgetMicros: 500000,
		}, []capabilityeval.RunCaseResult{{
			CaseID:     activeEval.ID,
			CaseDigest: activeEval.ContentDigest,
			Passed:     true,
			Score:      1.0,
		}}); err != nil {
			t.Fatalf("capEvalStore.SaveRun(%s): %v", runID, err)
		}
	}
	capEvalOperations, err := capabilityeval.NewOperations(&capabilityeval.OperationDeps{
		Store:  capEvalStore,
		Runner: capEvalRunner,
		Now:    clock.Now,
	})
	if err != nil {
		t.Fatalf("capabilityeval.NewOperations: %v", err)
	}
	benchmarkStore, err := benchmark.NewSQLiteStore(db, clock.Now)
	if err != nil {
		t.Fatalf("benchmark.NewSQLiteStore: %v", err)
	}
	_, benchCanon, err := benchmark.ValidateAndCanonicalizeFixture(json.RawMessage(`{"schema_version":1,"prefix_events":[],"trigger_turn":{"text":"hello","origin":"cli"},"tool_replay_policy":"strict_deny","expectation":{"outcome":"completed","required_kinds":["turn.message"],"min_score":100}}`), nil)
	if err != nil {
		t.Fatalf("benchmark.ValidateAndCanonicalizeFixture: %v", err)
	}
	seededBench, err := benchmarkStore.CreateActive(t.Context(), &benchmark.CapturedFixtureInput{
		Slug:          "seeded-active-benchmark",
		Title:         "Seeded active benchmark fixture",
		Category:      benchmark.CategoryRegression,
		AgentID:       "main",
		Origin:        benchmark.OriginOwner,
		FixtureJSON:   benchCanon,
		ContentDigest: benchmark.ContentDigest(benchmark.CategoryRegression, "main", benchCanon),
		Surface:       "cli",
	})
	if err != nil {
		t.Fatalf("benchmarkStore.CreateActive: %v", err)
	}
	benchSuiteDigest := benchmark.SuiteDigest([]benchmark.Fixture{seededBench})
	_, benchVarJSON, benchVarDigest, err := benchmark.CanonicalizeVariant(&benchmark.VariantConfig{Name: "default"})
	if err != nil {
		t.Fatalf("benchmark.CanonicalizeVariant: %v", err)
	}
	for _, runID := range []string{"bmr_rules_base", "bmr_rules_cand"} {
		if err := benchmarkStore.SaveRun(t.Context(), &benchmark.BenchmarkRun{
			ID:               runID,
			AgentID:          "main",
			Mode:             benchmark.ModeOfflineReplay,
			Status:           benchmark.RunStatusPassed,
			SuiteDigest:      benchSuiteDigest,
			VariantName:      "default",
			VariantJSON:      benchVarJSON,
			VariantDigest:    benchVarDigest,
			FixturesTotal:    1,
			TrialsPerFixture: 1,
			KValue:           1,
			TrialsCompleted:  1,
			TrialsPassed:     1,
			PassAt1:          1.0,
			PassAtK:          1.0,
			PassPowK:         1.0,
		}, []benchmark.BenchmarkTrial{{
			FixtureID:     seededBench.ID,
			TrialIndex:    1,
			FixtureDigest: seededBench.ContentDigest,
			Passed:        true,
			Score:         1.0,
		}}); err != nil {
			t.Fatalf("benchmarkStore.SaveRun(%s): %v", runID, err)
		}
	}
	benchmarkRunner, err := benchmark.NewRunner(&benchmark.RunnerDeps{
		Store:  benchmarkStore,
		Config: benchmark.DefaultConfig(),
		Now:    clock.Now,
	})
	if err != nil {
		t.Fatalf("benchmark.NewRunner: %v", err)
	}
	benchmarkOperations, err := benchmark.NewOperations(&benchmark.OperationDeps{
		Store:       benchmarkStore,
		Runner:      benchmarkRunner,
		Lineage:     &turnstoreLineageAdapter{db: db},
		Limitations: &limitationOccurrenceAdapter{store: limitationStore},
		Config:      benchmark.DefaultConfig(),
		Now:         clock.Now,
	})
	if err != nil {
		t.Fatalf("benchmark.NewOperations: %v", err)
	}
	limitationOperations, err := limitation.NewOperations(&limitation.OperationDeps{
		Store:    limitationStore,
		Config:   limitation.Default(),
		Promoter: &limitationEvalPromoter{store: capEvalStore},
		Now:      clock.Now,
	})
	if err != nil {
		t.Fatalf("limitation.NewOperations: %v", err)
	}
	execJobStore := shellexec.NewJobStore(db, clock.Now)
	if err := execJobStore.Insert(t.Context(), &shellexec.Job{
		ID:             "ej_rules_1",
		SessionID:      operationtest.SessionID,
		OwnerID:        principal.OwnerID,
		CommandSummary: "echo ok",
		State:          shellexec.JobStateSucceeded,
		TimeoutMS:      60000,
	}); err != nil {
		t.Fatalf("seed exec job: %v", err)
	}
	execJobMgr := shellexec.NewJobManager(&shellexec.JobManagerDeps{
		Store:     execJobStore,
		Config:    shellexec.DefaultBackgroundConfig(),
		Workspace: workspaceDir,
		Now:       clock.Now,
	})
	t.Cleanup(func() { _ = execJobMgr.Shutdown(context.Background()) })
	shellExecOperations := shellexec.NewOperationsWithJobs(db, execJobStore, execJobMgr, clock.Now)
	access := &ceilingAccess{}
	handlers := &handlerCounts{}
	var proactiveTriggerID string
	var seededGoalID string
	var seededGoalPlanDigest string
	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Clock:    clock,
		Tools:    wfToolProvider.Tools(),
		Catalogs: operationCatalogs(),
		Files:    &operation.FileDeps{Workspace: workspaceDir},
		Bindings: func(*operationtest.Stubs) []operation.Binding {
			approvalOperations, err := durableops.NewOperations(&durableops.OperationDeps{
				Store: durablesqlite.NewApprovalCardStore(db),
			})
			if err != nil {
				t.Fatalf("durableops.NewOperations: %v", err)
			}
			secPolicy, err := security.NewPolicy(security.Default(), security.NewStore(db, clock.Now), clock.Now)
			if err != nil {
				t.Fatalf("security.NewPolicy: %v", err)
			}
			securityOperations := securityops.NewOperations(secPolicy)
			haltSvc, err := halt.NewService(&halt.ServiceOptions{Store: halt.NewStore(db, clock.Now)})
			if err != nil {
				t.Fatalf("halt.NewService: %v", err)
			}
			safetyOperations := halt.NewSafetyOperations(haltSvc, nil)
			hooksOperations := hooksops.NewOperations(nil)
			planMod, err := plan.New(&plan.ServiceOptions{Config: plan.Default(), Store: turnstore.NewTurnStore(db), Now: clock.Now})
			if err != nil {
				t.Fatalf("plan.New: %v", err)
			}
			proactiveMod, err := proactive.New(&proactive.ModuleDeps{
				Config:           proactive.Default(),
				DB:               db,
				Notifier:         &proactiveNotifier{broadcaster: broadcaster},
				OwnerDestination: &proactiveOwnerDest{cfg: &broadcastCfg},
				Budget:           usageLedger,
				Now:              clock.Now,
			})
			if err != nil {
				t.Fatalf("proactive.New: %v", err)
			}
			seededTrigger, err := proactiveMod.Service().AddTrigger(t.Context(), &proactive.AddTriggerInput{
				Name:   "Sample Trigger",
				Kind:   proactive.TriggerKindConditional,
				Source: proactive.SourceApprovals,
				Condition: proactive.Condition{
					Predicates: []proactive.Predicate{{Field: "title", Op: "contains", Value: "approval"}},
				},
			})
			if err != nil {
				t.Fatalf("seed proactive trigger: %v", err)
			}
			proactiveTriggerID = seededTrigger.ID
			goalsCfg := goals.Default()
			goalsCfg.Enabled = true
			goalsMod, err := goals.New(&goals.ModuleDeps{
				Config:   goalsCfg,
				DB:       db,
				Triggers: &proactiveGoalTriggersAdapter{svc: proactiveMod.Service()},
				Budget:   usageLedger,
				Notifier: &broadcastGoalNotifier{broadcaster: broadcaster, broadcast: &broadcastCfg},
				Now:      clock.Now,
			})
			if err != nil {
				t.Fatalf("goals.New: %v", err)
			}
			seededGoal := &goals.Goal{
				ID:              "goal_rules_sample",
				OwnerID:         principal.OwnerID,
				AgentID:         "main",
				Title:           "Sample Goal",
				Intent:          "Track sample milestone and keep owner informed.",
				Status:          goals.StatusDraft,
				BudgetMicros:    goalsCfg.DefaultGoalBudgetMicros,
				DeadlineAt:      clock.Now().Add(30 * 24 * time.Hour),
				OriginSessionID: operationtest.SessionID,
				CreatedAt:       clock.Now(),
				UpdatedAt:       clock.Now(),
			}
			if err := goalsMod.Store().CreateGoal(t.Context(), seededGoal); err != nil {
				t.Fatalf("seed goal: %v", err)
			}
			seededPlan, err := goalsMod.Service().PlanGoal(t.Context(), &goals.Caller{
				PrincipalID:    principal.OwnerID,
				PrincipalClass: principal.ClassOwner,
				AgentID:        "main",
				SessionID:      operationtest.SessionID,
			}, &goals.PlanGoalInput{
				GoalID:  seededGoal.ID,
				Summary: "Initial sample watcher plan",
				Watchers: []goals.WatcherSpec{{
					Key:           "sample_watch",
					Name:          "Sample Watch",
					Kind:          "conditional",
					Source:        "approvals",
					ConditionJSON: json.RawMessage(`{"predicates":[{"field":"title","op":"contains","value":"sample"}]}`),
				}},
			})
			if err != nil {
				t.Fatalf("seed goal plan: %v", err)
			}
			seededGoalID = seededGoal.ID
			seededGoalPlanDigest = seededPlan.Plan.PlanDigest
			workspaceOperations := workspaceops.NewOperations(workspace.NewTaintStore(db))
			diagnosticsStore, err := diagnostics.NewStore(db, nil)
			if err != nil {
				t.Fatalf("diagnostics.NewStore: %v", err)
			}
			diagnosticsOperations, err := diagnostics.NewOperations(&diagnostics.OperationDeps{Store: diagnosticsStore})
			if err != nil {
				t.Fatalf("diagnostics.NewOperations: %v", err)
			}
			storageOperations := storageops.NewOperations(&storageops.OperationDeps{DB: db})
			turnOperations := turnops.NewOperations(&turnops.OperationDeps{DB: db, Clock: clock})
			voiceIntake, err := speech.NewIntake(&speech.IntakeOptions{TempDir: t.TempDir()})
			if err != nil {
				t.Fatalf("speech.NewIntake: %v", err)
			}
			voiceMod, err := voice.New(&voice.ModuleDeps{
				Config:  speech.Default(),
				DB:      db,
				Intake:  voiceIntake,
				STT:     &rulesStubSpeech{},
				TTS:     &rulesStubSpeech{audio: minimalVoiceOggFixture()},
				TempDir: t.TempDir(),
				Now:     clock.Now,
			})
			if err != nil {
				t.Fatalf("voice.New: %v", err)
			}
			devicesStore := appdevice.NewStore(&appdevice.StoreOptions{DB: db, Clock: clock.Now})
			devicesMod, err := devices.New(&devices.ModuleDeps{Store: devicesStore, Clock: clock.Now})
			if err != nil {
				t.Fatalf("devices.New: %v", err)
			}
			selfImproveMod, err := selfimprove.New(&selfimprove.Deps{DB: db, Now: clock.Now})
			if err != nil {
				t.Fatalf("selfimprove.New: %v", err)
			}
			reviewerMod, err := reviewer.New(&reviewer.Deps{DB: db, Config: reviewer.Default(), Clock: clock})
			if err != nil {
				t.Fatalf("reviewer.New: %v", err)
			}
			if _, err := reviewerMod.AddRule(t.Context(), &reviewer.Rule{
				ID:          "rvr_rules_1",
				Name:        "Seed calendar rule",
				Description: "Approve personal calendar standup events",
				Effect:      reviewer.RuleEffectAllow,
				Scope: reviewer.RuleScope{
					Targets: []string{"calendar_create"},
					ArgumentConstraints: []reviewer.ArgumentConstraint{
						{Field: "calendar", Op: "equals", Value: "personal"},
					},
				},
				Limits: reviewer.RuleLimits{
					MaxApprovalsPerDay:     10,
					MaxApprovalsPerSession: 3,
					AllowedOrigins:         []string{"terminal"},
				},
			}, principal.OwnerID); err != nil {
				t.Fatalf("seed reviewer rule: %v", err)
			}
			canvasMod, err := canvas.New(&canvas.ModuleDeps{DB: db, Now: clock.Now})
			if err != nil {
				t.Fatalf("canvas.New: %v", err)
			}
			talkMod, err := talk.New(&talk.ModuleDeps{DB: db, Now: clock.Now})
			if err != nil {
				t.Fatalf("talk.New: %v", err)
			}
			telephonyCfg := telephony.Default()
			telephonyCfg.Enabled = true
			telephonyCfg.Provider.CallerIDE164 = "+14155550100"
			telephonyMod, err := telephony.New(&telephony.ModuleDeps{
				DB:       db,
				Config:   telephonyCfg,
				Provider: telephonytest.NewFakeProvider("rules-test-secret"),
				Now:      clock.Now,
			})
			if err != nil {
				t.Fatalf("telephony.New: %v", err)
			}
			avatarMod, err := avatar.New(&avatar.ModuleDeps{DB: db, Now: clock.Now})
			if err != nil {
				t.Fatalf("avatar.New: %v", err)
			}
			federationMod, err := federation.New(&federation.ModuleDeps{DB: db})
			if err != nil {
				t.Fatalf("federation.New: %v", err)
			}
			delegationStore, err := delegation.NewStore(&delegation.StoreOptions{DB: db})
			if err != nil {
				t.Fatalf("delegation.NewStore: %v", err)
			}
			rulesNodeIdentity, idErr := appdevice.LoadOrCreateIdentity(t.TempDir())
			if idErr != nil {
				t.Fatalf("LoadOrCreateIdentity: %v", idErr)
			}
			rulesNodeTransport := &rulesStubNodeTransport{deviceID: "devrules0001"}
			nodesMod, err := buildNodesModule(&nodesModuleWiring{
				cfg:       nodes.Default(),
				db:        db,
				devices:   devicesStore,
				identity:  rulesNodeIdentity,
				transport: rulesNodeTransport,
				clock:     clock.Now,
			})
			if err != nil {
				t.Fatalf("buildNodesModule: %v", err)
			}
			rulesNodeTransport.svc = nodesMod.Service()
			nowStr := clock.Now().UTC().Format("2006-01-02T15:04:05.000000000Z")
			expStr := clock.Now().UTC().Add(24 * time.Hour).Format("2006-01-02T15:04:05.000000000Z")
			if _, err := db.ExecContext(t.Context(), `
				INSERT INTO app_device (
					id, owner_id, principal_id, principal_class, name, platform,
					public_key_alg, public_key_b64, capabilities_json, secret_sha256,
					paired_at, last_seen_at, idle_expires_at
				) VALUES ('devrules0001', ?, ?, 'owner', 'Rules Phone', 'android', 'ed25519', 'cHVi', '["nodes"]',
				          'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa', ?, ?, ?)`,
				operationtest.OwnerID, operationtest.OwnerID, nowStr, nowStr, expStr,
			); err != nil {
				t.Fatalf("seed rules device: %v", err)
			}
			if _, err := nodesMod.Service().Store().UpsertHello(t.Context(), "devrules0001", operationtest.OwnerID, &nodes.NodeManifest{
				ProtocolVersion: nodes.ProtocolVersionV1,
				NodeClass:       nodes.NodeClassMobile,
				OSPlatform:      "android",
				AppForeground:   true,
				Capabilities: []nodes.ManifestCapability{
					{ID: nodes.CapCalendarWrite, OSSupported: true, OSPermission: nodes.OSPermGranted},
					{ID: nodes.CapMessagesSend, OSSupported: true, OSPermission: nodes.OSPermGranted},
					{ID: nodes.CapCommandsDevice, OSSupported: true, OSPermission: nodes.OSPermGranted},
					{ID: nodes.CapLocationCurrent, OSSupported: true, OSPermission: nodes.OSPermGranted},
					{ID: nodes.CapCameraCapture, OSSupported: true, OSPermission: nodes.OSPermGranted},
					{ID: nodes.CapContactsSearch, OSSupported: true, OSPermission: nodes.OSPermGranted},
				},
			}); err != nil {
				t.Fatalf("seed rules node hello: %v", err)
			}
			for _, capID := range []string{nodes.CapCalendarWrite, nodes.CapMessagesSend, nodes.CapCommandsDevice, nodes.CapLocationCurrent, nodes.CapCameraCapture, nodes.CapContactsSearch} {
				pol := ""
				if capID == nodes.CapCameraCapture {
					pol = nodes.PolicyAllowed
				}
				if _, err := nodesMod.Service().Store().EnableCapabilitySync(t.Context(), "devrules0001", capID, pol, nil, operationtest.OwnerID); err != nil {
					t.Fatalf("enable rules capability %s: %v", capID, err)
				}
			}
			smarthomeBridge := &rulesSmartHomeBridge{
				entities: map[string]smarthome.EntitySnapshot{
					"light.living_room": {EntityID: "light.living_room", Domain: "light", FriendlyName: "Living Room Light", State: "off"},
					"lock.front_door":   {EntityID: "lock.front_door", Domain: "lock", FriendlyName: "Front Door", State: "locked"},
				},
			}
			smarthomeMod, err := smarthome.New(&smarthome.ModuleDeps{
				Config: smarthome.Default(),
				DB:     db,
				Bridge: smarthomeBridge,
				Now:    clock.Now,
			})
			if err != nil {
				t.Fatalf("smarthome.New: %v", err)
			}
			purchasesCfg := purchases.Default()
			purchasesCfg.Enabled = true
			purchasesMod, err := purchases.New(&purchases.ModuleDeps{
				Config:           purchasesCfg,
				DB:               db,
				Issuer:           &rulesPurchaseIssuer{},
				Connectors:       []purchases.MerchantCheckoutPort{&rulesPurchaseConnector{}},
				DisputeSubmitter: &rulesPurchaseDisputeSubmitter{},
				Clock:            clock,
			})
			if err != nil {
				t.Fatalf("purchases.New: %v", err)
			}
			perPurchase := int64(100_000)
			daily := int64(500_000)
			monthly := int64(2_000_000)
			if _, err := purchasesMod.Service().SetPolicy(t.Context(), operationtest.OwnerID, false, &purchases.SetPolicyRequest{
				BaseCurrency:          "USD",
				PerPurchaseLimitMinor: &perPurchase,
				DailyLimitMinor:       &daily,
				MonthlyLimitMinor:     &monthly,
				AllowedCurrencies:     []string{"USD"},
				Timezone:              "UTC",
			}); err != nil {
				t.Fatalf("seed purchase policy: %v", err)
			}
			seededOrder := purchases.Order{
				ID:             "ord_rules_1",
				OwnerID:        operationtest.OwnerID,
				Status:         purchases.OrderStatusPrepared,
				MerchantName:   "Rules Merchant",
				MerchantDomain: "rules.example",
				CheckoutMode:   purchases.CheckoutModeConnector,
				ConnectorID:    "rules_conn",
				CheckoutURL:    "https://rules.example/checkout",
				Currency:       "USD",
				SubtotalMinor:  2500,
				TotalMinor:     2500,
				MaxChargeMinor: 2550,
				LineItems:      []purchases.LineItem{{Name: "Item", Quantity: 1, UnitPriceMinor: 2500, TotalMinor: 2500}},
				DeliveryStatus: purchases.DeliveryStatusPending,
				DisputeStatus:  purchases.DisputeStatusDraft,
				ExpiresAt:      clock.Now().Add(time.Hour),
				CreatedAt:      clock.Now(),
				UpdatedAt:      clock.Now(),
			}
			seededDigest, err := purchases.ComputeOrderDigest(&seededOrder)
			if err != nil {
				t.Fatalf("compute seeded order digest: %v", err)
			}
			seededOrder.OrderDigest = seededDigest
			if err := purchasesMod.Store().CreateOrder(t.Context(), &seededOrder); err != nil {
				t.Fatalf("seed purchase order: %v", err)
			}
			if err := purchasesMod.Store().CreateDispute(t.Context(), &purchases.Dispute{
				ID:           "dsp_rules_1",
				OrderID:      seededOrder.ID,
				Kind:         purchases.DisputeKindDamaged,
				Status:       purchases.DisputeRecordDraft,
				Reason:       "Damaged on arrival",
				EvidenceJSON: json.RawMessage(`{}`),
				CreatedAt:    clock.Now(),
				UpdatedAt:    clock.Now(),
			}); err != nil {
				t.Fatalf("seed purchase dispute: %v", err)
			}
			if _, _, _, err := smarthomeMod.Service().SyncDevices(t.Context()); err != nil {
				t.Fatalf("seed smarthome devices: %v", err)
			}
			for _, id := range []string{"light.living_room", "lock.front_door"} {
				if _, err := smarthomeMod.Store().AllowEntity(t.Context(), id, smarthome.AccessModeControl, "", principal.OwnerID, clock.Now()); err != nil {
					t.Fatalf("allow smarthome entity %s: %v", id, err)
				}
			}
			archiveMod, err := archive.New(&archive.ModuleDeps{
				DB:       db,
				DataRoot: t.TempDir(),
				Now:      clock.Now,
			})
			if err != nil {
				t.Fatalf("archive.New: %v", err)
			}
			ambientDisp := &rulesAmbientDispatcher{}
			ambientMod, err := ambient.New(&ambient.ModuleDeps{
				Config:     ambient.Default(),
				DB:         db,
				Dispatcher: ambientDisp,
				Now:        clock.Now,
			})
			if err != nil {
				t.Fatalf("ambient.New: %v", err)
			}
			meetingsMod, err := meetings.New(&meetings.ModuleDeps{
				Config:       meetings.Default(),
				DB:           db,
				ApprovalGate: &rulesMeetingApprovalGate{},
				Dispatcher:   &rulesMeetingDispatcher{},
				Clock:        clock.Now,
			})
			if err != nil {
				t.Fatalf("meetings.New: %v", err)
			}
			nowMeeting := clock.Now().UTC()
			if err := meetingsMod.Store().CreateMeeting(t.Context(), &meetings.Meeting{
				ID:          "mtg_rules_1",
				OwnerID:     operationtest.OwnerID,
				AgentID:     "main",
				Title:       "Rules Meeting",
				Status:      meetings.StatusCompleted,
				CaptureMode: meetings.CaptureModeLocalDevice,
				Consent: meetings.ConsentAttestation{
					JurisdictionMode:     meetings.JurisdictionAllParty,
					ParticipantsNotified: true,
					AllPartyConfirmed:    true,
					DisclosureMethod:     meetings.DisclosureVerbalRoom,
					AttestedBy:           operationtest.OwnerID,
					AttestedAt:           nowMeeting,
				},
				Tainted:   true,
				StartedAt: nowMeeting,
				ExpiresAt: nowMeeting.Add(24 * time.Hour),
				CreatedAt: nowMeeting,
				UpdatedAt: nowMeeting,
			}); err != nil {
				t.Fatalf("seed meeting: %v", err)
			}
			if err := meetingsMod.Store().InsertFollowUpDraft(t.Context(), &meetings.FollowUpDraft{
				ID:              "mfd_rules_1",
				MeetingID:       "mtg_rules_1",
				Kind:            meetings.FollowUpEmail,
				IsExternalSink:  true,
				Status:          meetings.FollowUpStatusDraft,
				Title:           "Rules Recap",
				Recipients:      []string{"partner@example.com"},
				Payload:         json.RawMessage(`{"subject":"Rules Recap","body":"Summary"}`),
				ApprovalTokenID: "rules_appr_1",
				CreatedAt:       nowMeeting,
				UpdatedAt:       nowMeeting,
			}); err != nil {
				t.Fatalf("seed meeting followup draft: %v", err)
			}
			meetingsBindings := meetingsMod.Bindings()
			for i := range meetingsBindings {
				if meetingsBindings[i].ID == "meetings.followup-send" {
					origHandle := meetingsBindings[i].Handle
					meetingsBindings[i].Handle = func(ctx context.Context, call *operation.Call) (operation.Result, error) {
						res, hErr := origHandle(ctx, call)
						if hErr == nil {
							_, _ = db.ExecContext(ctx, `UPDATE meeting_followup_draft SET status = 'draft' WHERE id = 'mfd_rules_1'`)
						}
						return res, hErr
					}
				}
			}
			ambPub, _, err := ed25519.GenerateKey(rand.Reader)
			if err != nil {
				t.Fatalf("ed25519.GenerateKey: %v", err)
			}
			ambNode, err := ambientMod.Service().RegisterNode(t.Context(), &ambient.NodeRecord{
				ID:        "amb_rules_1",
				OwnerID:   operationtest.OwnerID,
				Name:      "Rules Ambient Node",
				NodeClass: ambient.NodeClassSmartHome,
				PubKeyAlg: ambient.PubKeyAlgEd25519,
				PubKeyB64: base64.StdEncoding.EncodeToString(ambPub),
				Capabilities: ambient.NodeCapabilities{
					Actuators: []ambient.ActuatorDescriptor{
						{ID: "living_light", HazardClass: ambient.HazardReversibleEnv, OSPermissionGranted: true},
						{ID: "front_lock", HazardClass: ambient.HazardSecurityCritical, OSPermissionGranted: true},
					},
				},
			})
			if err != nil {
				t.Fatalf("seed ambient node: %v", err)
			}
			if _, err := ambientMod.Service().ApproveNode(t.Context(), operationtest.OwnerID, ambNode.ID, ambNode.CapabilitiesSHA256); err != nil {
				t.Fatalf("approve ambient node: %v", err)
			}
			ambPhone, err := ambientMod.Service().RegisterNode(t.Context(), &ambient.NodeRecord{
				ID:        "owner_phone",
				OwnerID:   operationtest.OwnerID,
				Name:      "Owner Phone",
				NodeClass: ambient.NodeClassMobile,
				PubKeyAlg: ambient.PubKeyAlgEd25519,
				PubKeyB64: base64.StdEncoding.EncodeToString(ambPub),
				Capabilities: ambient.NodeCapabilities{
					Sensors: []ambient.SensorDescriptor{
						{ID: "geofence", EventKind: "location.arrive", OSPermissionGranted: true},
					},
				},
			})
			if err != nil {
				t.Fatalf("seed owner_phone node: %v", err)
			}
			if _, err := ambientMod.Service().ApproveNode(t.Context(), operationtest.OwnerID, ambPhone.ID, ambPhone.CapabilitiesSHA256); err != nil {
				t.Fatalf("approve owner_phone node: %v", err)
			}
			meshMod, err := mesh.New(&mesh.ModuleDeps{
				Config:   mesh.Default(),
				DB:       db,
				DataRoot: t.TempDir(),
				Now:      clock.Now,
			})
			if err != nil {
				t.Fatalf("mesh.New: %v", err)
			}
			meshSeedPub := base64.StdEncoding.EncodeToString(make([]byte, 32))
			if _, err := meshMod.Service().ApprovePeer(t.Context(), principal.OwnerID, &mesh.ApprovePeerRequest{
				NodeID:       "peer-laptop-1",
				Name:         "laptop",
				Role:         mesh.RoleStandby,
				SigAlg:       mesh.SigAlgEd25519,
				PubKeySigB64: meshSeedPub,
				KEMAlg:       mesh.KEMAlgX25519,
				PubKeyKEMB64: meshSeedPub,
			}); err != nil {
				t.Fatalf("seed mesh peer: %v", err)
			}
			constitutionMod, err := constitution.New(&constitution.ModuleDeps{
				DB:       db,
				DataRoot: t.TempDir(),
				Now:      clock.Now,
			})
			if err != nil {
				t.Fatalf("constitution.New: %v", err)
			}
			if _, err := canvasMod.Service().Present(t.Context(), &canvas.PresentInput{
				PanelID:   "pnl_rules_1",
				OwnerID:   principal.OwnerID,
				SessionID: operationtest.SessionID,
				Kind:      canvas.PanelKindStatus,
				Title:     "Rules Seed Panel",
				Status:    canvas.PanelStatusActive,
				Components: []canvas.Component{
					{Type: canvas.ComponentText, Markdown: "Ready"},
				},
			}); err != nil {
				t.Fatalf("seed canvas panel: %v", err)
			}
			seededView, err := canvasMod.Service().KeepView(t.Context(), &canvas.KeepSavedViewInput{
				OwnerID:   principal.OwnerID,
				Title:     "Rules Seed View",
				SessionID: operationtest.SessionID,
				Blueprint: json.RawMessage(`{"schema_version":"a2ui.v1","root":{"type":"text","text":"Ready"}}`),
			})
			if err != nil {
				t.Fatalf("seed saved view: %v", err)
			}
			if _, err := canvasMod.Service().TriggerManualRenewal(t.Context(), principal.OwnerID, seededView.View.ID); err != nil {
				t.Fatalf("lock seeded saved view for commit-refresh: %v", err)
			}
			viewsBindings := canvasMod.ViewsBindings()
			for i := range viewsBindings {
				orig := viewsBindings[i].Handle
				if orig != nil {
					viewsBindings[i].Handle = func(ctx context.Context, call *operation.Call) (operation.Result, error) {
						patched := *call
						patched.Input = []byte(strings.ReplaceAll(string(call.Input), "sv_rules_1", seededView.View.ID))
						return orig(ctx, &patched)
					}
				}
			}
			rulesArtifacts := storage.NewArtifactStore(db, filepath.Join(t.TempDir(), "artifacts"), storage.DefaultArtifactQuotaBytes)
			attachmentsMod, err := attachments.New(&attachments.ModuleDeps{
				DB:        db,
				Artifacts: rulesArtifacts,
				Now:       clock.Now,
			})
			if err != nil {
				t.Fatalf("attachments.New: %v", err)
			}
			if _, err := rulesArtifacts.Put(t.Context(), strings.NewReader("seeded rules attachment body"), &storage.ArtifactMetadata{
				ID:        "att_rules_1",
				SessionID: operationtest.SessionID,
				Filename:  "rules.txt",
				MediaType: "text/plain",
				Metadata:  json.RawMessage(`{"source":"rules_test"}`),
			}); err != nil {
				t.Fatalf("seed attachment: %v", err)
			}
			desktopCfg := desktop.Default()
			desktopCfg.Enabled = true
			desktopMod, err := desktop.New(&desktop.Deps{
				Config:         desktopCfg,
				DB:             db,
				VirtualBackend: &rulesDesktopBackend{},
				VaultResolver:  rulesDesktopVault{},
				Artifacts:      rulesArtifacts,
				TaintRecorder: &appTalkTaintRecorder{
					sessions: turnstore.NewSessionService(db),
					events:   turnstore.NewEventStore(db),
					now:      clock.Now,
				},
				Now: clock.Now,
			})
			if err != nil {
				t.Fatalf("desktop.New: %v", err)
			}
			seededDesktop, err := desktopMod.Service().StartSession(t.Context(), &desktop.StartSessionInput{
				OwnerID:               operationtest.OwnerID,
				ConversationSessionID: operationtest.SessionID,
				Target:                desktop.TargetVirtual,
				Origin:                "direct",
				IsOwnerPersona:        true,
			})
			if err != nil {
				t.Fatalf("seed desktop session: %v", err)
			}
			inspectedDesktop, err := desktopMod.Service().Inspect(t.Context(), seededDesktop.ID)
			if err != nil {
				t.Fatalf("inspect seeded desktop session: %v", err)
			}
			desktopSnapHash := desktop.SnapshotHash(inspectedDesktop)
			patchDesktopInput := func(raw []byte) []byte {
				s := strings.ReplaceAll(string(raw), "dsess_rules_1", seededDesktop.ID)
				s = strings.ReplaceAll(s, "com.example.App", inspectedDesktop.FocusedAppID)
				s = strings.ReplaceAll(s, "0123456789abcdef", desktopSnapHash)
				return []byte(s)
			}
			desktopBindings := desktopMod.Bindings()
			for i := range desktopBindings {
				orig := desktopBindings[i].Handle
				origPreview := desktopBindings[i].Preview
				if orig != nil {
					desktopBindings[i].Handle = func(ctx context.Context, call *operation.Call) (operation.Result, error) {
						patched := *call
						patched.Input = patchDesktopInput(call.Input)
						return orig(ctx, &patched)
					}
				}
				if origPreview != nil {
					desktopBindings[i].Preview = func(ctx context.Context, call *operation.Call) (operation.Preview, error) {
						patched := *call
						patched.Input = patchDesktopInput(call.Input)
						return origPreview(ctx, &patched)
					}
				}
			}
			projectStore, err := workspace.NewProjectStore(&workspace.ProjectStoreDeps{DB: db})
			if err != nil {
				t.Fatalf("workspace.NewProjectStore: %v", err)
			}
			projectsOperations, err := workspaceops.NewProjectsOperations(&workspaceops.ProjectsOperationsDeps{Store: projectStore})
			if err != nil {
				t.Fatalf("workspaceops.NewProjectsOperations: %v", err)
			}
			bindings := slices.Concat(
				auraBindings(nil, nil, capability.Report{}, nil),
				agentOperations.Bindings(),
				bots.UnavailableOperations().Bindings(),
				approvalOperations.Bindings(),
				archiveMod.Bindings(),
				meshMod.Bindings(),
				attachmentsMod.Bindings(),
				broadcastOperations.Bindings(),
				browserOperations.Bindings(),
				canvasMod.Bindings(),
				viewsBindings,
				imagegenmod.UnavailableOperations().Bindings(),
				commandcenter.UnavailableOperations().Bindings(),
				staff.UnavailableOperations().Bindings(),
				childOperations.Bindings(),
				configBindings(nil, "", capability.Report{}),
				secretsBindings(nil, "", nil),
				constitutionMod.Bindings(),
				constitutionMod.LimitsBindings(),
				devicesMod.Bindings(),
				nodeclient.Bindings(),
				nodesMod.Bindings(),
				desktopBindings,
				effectOperations.Bindings(),
				capEvalOperations.Bindings(),
				benchmarkOperations.Bindings(),
				shellExecOperations.Bindings(),
				goalsMod.Bindings(),
				smarthomeMod.Bindings(),
				purchasesMod.Bindings(),
				ambientMod.Bindings(),
				meetingsBindings,
				handoffOperations.Bindings(),
				interpreterOperations.Bindings(),
				operations.Bindings(),
				operations.ReminderBindings(),
				operations.AutomationBindings(),
				knowledgeOperations.Bindings(),
				limitationOperations.Bindings(),
				mcpOperations.Bindings(),
				memoryOperations.Bindings(),
				modelOperations.Bindings(),
				privacyOperations.Bindings(),
				personaOperations.Bindings(),
				planMod.Bindings(),
				pluginOperations.Bindings(),
				principalOperations.Bindings(),
				proactiveMod.Bindings(),
				profileOperations.Bindings(),
				reviewerMod.Bindings(),
				safetyOperations.Bindings(),
				securityOperations.Bindings(),
				hooksOperations.Bindings(),
				selfImproveMod.Bindings(),
				turnOperations.Bindings(),
				skillsOperations.Bindings(),
				storageOperations.Bindings(),
				storageOperations.BackupBindings(),
				estateBindings(nil, nil),
				syncOperations.Bindings(),
				avatarMod.Bindings(),
				talkMod.Bindings(),
				telephonyMod.Bindings(),
				federationMod.Bindings(),
				delegationStore.Bindings(),
				usageOperations.Bindings(),
				voiceMod.Bindings(),
				workflowOperations.Bindings(),
				workspaceOperations.Bindings(),
				projectsOperations.Bindings(),
				diagnosticsOperations.Bindings(),
			)
			seedEmbedded := func(ctx context.Context) error {
				_, err := kb.Service.Embed(ctx, knowledgetest.Collection)
				return err
			}
			resetQuarantinedSkill := func(ctx context.Context) error {
				_, err := db.ExecContext(ctx, `UPDATE skill_package SET state = ?, granted_capabilities_json = '[]', accepted_taint_source = NULL WHERE id = ?`, skills.StateQuarantined, stagedSkill.ID)
				return err
			}
			resetActiveSkill := func(ctx context.Context) error {
				_, err := db.ExecContext(ctx, `UPDATE skill_package SET state = ? WHERE id = ?`, skills.StateActive, stagedSkill.ID)
				return err
			}
			seedPlugin := func(ctx context.Context) error {
				if _, err := pluginStore.Get(ctx, "weather"); err != nil {
					_, err = pluginService.Install(ctx, wsPluginDir)
					return err
				}
				return nil
			}
			resetProfileCandidate := func(ctx context.Context) error {
				_, err := db.ExecContext(ctx, `UPDATE profile_fact SET status = ?, owner_verified = 0, taint_source = NULL, conflicts_with_id = NULL, superseded_by_id = NULL, valid_from = NULL, valid_until = NULL, faded_at = NULL WHERE id = ?`, profile.StatusCandidate, profileSampleCandidateID)
				return err
			}
			resetProfileActive := func(ctx context.Context) error {
				if _, err := db.ExecContext(ctx, `UPDATE profile_fact SET status = ?, owner_verified = 1, taint_source = NULL, conflicts_with_id = NULL, superseded_by_id = NULL, valid_from = NULL, valid_until = NULL, faded_at = NULL WHERE id = ?`, profile.StatusActive, profileSampleFactID); err != nil {
					return err
				}
				_, err := db.ExecContext(ctx, `DELETE FROM profile_forget_tombstone`)
				return err
			}
			resetProfileSetTarget := func(ctx context.Context) error {
				_, err := db.ExecContext(ctx, `DELETE FROM profile_fact WHERE owner_id = ? AND category = 'workflow' AND fact_key = 'shell'`, principal.OwnerID)
				return err
			}
			resetGoalPending := func(ctx context.Context) error {
				if _, err := db.ExecContext(ctx, `UPDATE goal SET status = ?, active_envelope_id = '', active_plan_revision = 0, pause_reason = '', completed_at = '' WHERE id = ?`, goals.StatusPendingApproval, seededGoalID); err != nil {
					return err
				}
				_, err := db.ExecContext(ctx, `UPDATE goal_plan SET status = ? WHERE goal_id = ? AND revision = 1`, goals.PlanPendingApproval, seededGoalID)
				return err
			}
			resetGoalPaused := func(ctx context.Context) error {
				_, err := db.ExecContext(ctx, `UPDATE goal SET status = ?, pause_reason = 'paused', completed_at = '' WHERE id = ?`, goals.StatusPaused, seededGoalID)
				return err
			}
			resetProposedEval := func(ctx context.Context) error {
				_, err := db.ExecContext(ctx, `UPDATE capability_eval_case SET status = 'proposed', activated_at = NULL WHERE id = ?`, proposedEval.ID)
				return err
			}
			resetActiveEval := func(ctx context.Context) error {
				_, err := db.ExecContext(ctx, `UPDATE capability_eval_case SET status = 'active', retired_reason = '', retired_at = NULL WHERE id = ?`, activeEval.ID)
				return err
			}
			reseeds := map[string]func(context.Context) error{
				"children.discard": resetWorktreeChild,
				"children.merge":   resetWorktreeChild,
				"evals.activate":   resetProposedEval,
				"evals.retire":     resetActiveEval,
				"evals.update":     resetActiveEval,
				"kb.remove":        seedKnowledgeSource,
				"kb.unembed":       seedEmbedded,
				"memory.forget":    seedMemory,
				"memory.purge":     seedMemory,
				"profile.accept":   resetProfileCandidate,
				"profile.date":     resetProfileActive,
				"profile.forget":   resetProfileActive,
				"profile.reject":   resetProfileActive,
				"profile.set":      resetProfileSetTarget,
				"skills.accept":    resetQuarantinedSkill,
				"skills.reject":    resetQuarantinedSkill,
				"skills.disable":   resetActiveSkill,
				"plugin.approve":   seedPlugin,
				"plugin.remove":    seedPlugin,
				"goals.approve":    resetGoalPending,
				"goals.cancel":     resetGoalPending,
				"goals.pause":      resetGoalPending,
				"goals.resume":     resetGoalPaused,
			}
			for i := range bindings {
				id, handle, preview := bindings[i].ID, bindings[i].Handle, bindings[i].Preview
				reseed := reseeds[id]
				bindings[i].Handle = func(ctx context.Context, call *operation.Call) (operation.Result, error) {
					handlers.count(id)
					if reseed != nil {
						if err := reseed(ctx); err != nil {
							return operation.Result{}, err
						}
					}
					return handle(ctx, call)
				}
				if preview != nil && reseed != nil {
					bindings[i].Preview = func(ctx context.Context, call *operation.Call) (operation.Preview, error) {
						if err := reseed(ctx); err != nil {
							return operation.Preview{}, err
						}
						return preview(ctx, call)
					}
				}
			}
			return bindings
		},
		Access:      access,
		AnswerCards: answer,

		WithDiscovery: true,
		Behaviors: slices.Concat(
			new(memory.Module).Behaviors(),
			limitation.Behaviors(),
			proactive.Behaviors(),
			goals.Behaviors(),
			voice.Behaviors(),
			selfimprove.Behaviors(),
			reviewer.Behaviors(),
			ambient.Behaviors(),
			meetings.Behaviors(),
			purchases.Behaviors(),
			smarthome.Behaviors(),
		),
	})
	registrations := rig.Registry.Tools()
	for i := range registrations {
		access.tools = append(access.tools, registrations[i].Definition.Name)
	}
	return &registryRig{
		Rig:                rig,
		access:             access,
		kb:                 kb,
		starts:             starts,
		handlers:           handlers,
		skillID:            stagedSkill.ID,
		skillDigest:        stagedSkill.Digest,
		pluginDigest:       installedPlugin.Digest,
		pluginService:      pluginService,
		skillsEngine:       skillsEngine,
		skillsRoot:         skillsRoot,
		mcpRegistry:        mcpTrustReg,
		mcpServers:         mcpServers,
		workflowProposalID: seededProp.ProposalID,
		workflowRunID:      seededRunID,
		limitationID:       seededLim.ID,
		proactiveTriggerID: proactiveTriggerID,
		goalID:             seededGoalID,
		goalPlanDigest:     seededGoalPlanDigest,
	}
}

func (r *registryRig) request(name string, input json.RawMessage) *toolbroker.ToolRequest {
	r.calls++
	request := operationtest.RequestFor(name, input, "rules-"+strconv.Itoa(r.calls))
	request.RequestID = "call-" + strconv.Itoa(r.calls)
	return request
}

func (r *registryRig) requireNothingHappened(t *testing.T, before string) {
	t.Helper()
	if after := operationtest.Snapshot(t, r.DB); after != before {
		t.Errorf("the refused call changed the database")
	}
	if prompts := r.Prompts(); len(prompts) != 0 {
		t.Errorf("the refused call raised %d approval cards", len(prompts))
	}
	if len(r.starts.keys) != 0 {
		t.Errorf("the refused call started runs %v", r.starts.keys)
	}
	if r.access.lookups != 0 {
		t.Errorf("the refused call looked up %d standing grants", r.access.lookups)
	}
}

func mustSeededPurchaseCheckoutInput() string {
	order := purchases.Order{
		MerchantName:   "Rules Merchant",
		MerchantDomain: "rules.example",
		CheckoutMode:   purchases.CheckoutModeConnector,
		CheckoutURL:    "https://rules.example/checkout",
		Currency:       "USD",
		SubtotalMinor:  2500,
		TotalMinor:     2500,
		MaxChargeMinor: 2550,
		LineItems:      []purchases.LineItem{{Name: "Item", Quantity: 1, UnitPriceMinor: 2500, TotalMinor: 2500}},
	}
	digest, err := purchases.ComputeOrderDigest(&order)
	if err != nil {
		panic(err)
	}
	return `{"order_id":"ord_rules_1","order_digest":"` + digest + `"}`
}

type rulesPurchaseIssuer struct {
	seq int
}

func (r *rulesPurchaseIssuer) ProviderName() string { return "rules_issuer" }
func (r *rulesPurchaseIssuer) IssueCard(_ context.Context, req *purchases.IssueCardRequest) (*purchases.IssuedCard, error) {
	r.seq++
	return &purchases.IssuedCard{
		Provider:         "rules_issuer",
		ExternalCardID:   "ext_rules_" + strconv.Itoa(r.seq),
		Brand:            "Visa",
		Last4:            "4242",
		ExpMonth:         12,
		ExpYear:          2028,
		Currency:         req.Currency,
		SpendingLimitMin: req.SpendingLimitMinor,
		ExpiresAt:        req.ExpiresAt,
		Credentials:      &purchases.EphemeralCardCredentials{PAN: []byte("4111111111114242"), CVV: []byte("123"), ExpMonth: 12, ExpYear: 2028},
	}, nil
}
func (r *rulesPurchaseIssuer) CloseCard(context.Context, string, string) error { return nil }
func (r *rulesPurchaseIssuer) ListCardTransactions(context.Context, string) ([]purchases.CardTransaction, error) {
	return nil, nil
}

type rulesPurchaseConnector struct{}

func (rulesPurchaseConnector) ConnectorID() string          { return "rules_conn" }
func (rulesPurchaseConnector) SupportsDomain(d string) bool { return d == "rules.example" }
func (rulesPurchaseConnector) VerifyQuote(_ context.Context, o *purchases.Order) (*purchases.QuoteVerification, error) {
	return &purchases.QuoteVerification{MerchantDomain: o.MerchantDomain, Currency: o.Currency, TotalMinor: o.TotalMinor, LineItemsMatch: true}, nil
}
func (rulesPurchaseConnector) SubmitPayment(_ context.Context, o *purchases.Order, _ *purchases.IssuedCard) (*purchases.CheckoutConfirmation, error) {
	return &purchases.CheckoutConfirmation{MerchantOrderRef: "mref_rules", ChargedMinor: o.TotalMinor, Currency: o.Currency, IssuerTxID: "tx_rules"}, nil
}
func (rulesPurchaseConnector) FetchDeliveryStatus(context.Context, string) (*purchases.DeliveryUpdate, error) {
	return &purchases.DeliveryUpdate{}, nil
}

type rulesPurchaseDisputeSubmitter struct{}

func (rulesPurchaseDisputeSubmitter) SubmitDispute(context.Context, *purchases.Order, *purchases.Dispute) (string, error) {
	return "case_rules_1", nil
}

var registrySampleInput = map[string]string{
	"aura_telephony_status":              `{}`,
	"aura_telephony_configure":           `{"disclosure_name":"Owner"}`,
	"aura_telephony_call_owner":          `{"reason":"urgent status check","urgent":false}`,
	"aura_telephony_call_outbound":       `{"callee_name":"Bistro","callee_number_e164":"+14155550155","purpose":"Reserve table for 2 at 7pm"}`,
	"aura_telephony_calls":               `{}`,
	"aura_telephony_transcript":          `{"call_id":"call_rules_1"}`,
	"aura_telephony_hangup":              `{"call_id":"call_rules_1"}`,
	"aura_telephony_takeover":            `{"call_id":"call_rules_1"}`,
	"aura_mesh_status":                   `{}`,
	"aura_mesh_peers_list":               `{}`,
	"aura_mesh_peers_approve":            `{"node_id":"peer-laptop-1","name":"laptop","role":"standby","sig_alg":"ed25519","pubkey_sig_b64":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=","kem_alg":"x25519","pubkey_kem_b64":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="}`,
	"aura_mesh_peers_revoke":             `{"node_id":"peer-laptop-1","owner_sig_b64":"AAAA","created_at":"2026-12-19T12:00:00Z"}`,
	"aura_mesh_sync_now":                 `{}`,
	"aura_mesh_failover":                 `{"target_node_id":"peer-laptop-1","fencing_epoch":2,"owner_sig_b64":"AAAA"}`,
	"aura_images_generate":               `{"prompt":"a minimalist diagram of a tree","size":"1024x1024","count":1}`,
	"aura_images_edit":                   `{"source_artifact_id":"art-img-1","prompt":"make it warmer"}`,
	"aura_images_list":                   `{}`,
	"aura_images_show":                   `{"id":"img-1"}`,
	"aura_ambient_actuate":               `{"node_id":"amb_rules_1","actuator_id":"living_light","action":"turn_on"}`,
	"aura_ambient_actuate_critical":      `{"node_id":"amb_rules_1","actuator_id":"front_lock","action":"unlock","preconditions":[{"name":"owner_home","source_node_id":"owner_phone","expected_state":"home","actual_state":"home","verified":true,"verified_at":"2026-08-12T09:00:00Z"}]}`,
	"aura_ambient_nodes_list":            `{}`,
	"aura_ambient_rules_list":            `{}`,
	"aura_federation_peers_list":         `{}`,
	"aura_federation_tasks_list":         `{}`,
	"aura_agents_list":                   `{}`,
	"aura_agents_show":                   `{"id":"main"}`,
	"aura_attachments_list":              `{}`,
	"aura_attachments_read":              `{"artifact_id":"att_rules_1"}`,
	"aura_attachments_send":              `{"filename":"summary.txt","content":"hello from rules"}`,
	"aura_aura_doctor":                   `{}`,
	"aura_aura_status":                   `{}`,
	"aura_aura_version":                  `{}`,
	"aura_benchmarks_compare":            `{"baseline":"bmr_rules_base","candidate":"bmr_rules_cand"}`,
	"aura_benchmarks_list":               `{}`,
	"aura_benchmarks_show":               `{"id":"seeded-active-benchmark"}`,
	"aura_reviewer_rule_add":             `{"name":"Calendar standups","description":"Approve personal calendar standups","effect":"allow","scope":{"targets":["calendar_create"],"argument_constraints":[{"field":"calendar","op":"equals","value":"personal"}]},"limits":{"max_approvals_per_day":10,"max_approvals_per_session":3,"allowed_origins":["terminal"]}}`,
	"aura_reviewer_rule_update":          `{"id":"rvr_rules_1","name":"Calendar standups v2","description":"Updated standups rule","effect":"allow","enabled":true,"scope":{"targets":["calendar_create"],"argument_constraints":[{"field":"calendar","op":"equals","value":"personal"}]},"limits":{"max_approvals_per_day":10,"max_approvals_per_session":3,"allowed_origins":["terminal"]}}`,
	"aura_reviewer_rule_delete":          `{"id":"rvr_rules_1"}`,
	"aura_bindings_explain":              `{"channel":"discord","account":"office"}`,
	"aura_broadcast_notify":              `{"message":"status check"}`,
	"aura_broadcast_status":              `{}`,
	"aura_browser_close":                 `{}`,
	"aura_browser_status":                `{}`,
	"aura_desktop_session_start":         `{"target":"virtual"}`,
	"aura_desktop_session_stop":          `{"session_id":"dsess_rules_1"}`,
	"aura_desktop_inspect":               `{"session_id":"dsess_rules_1"}`,
	"aura_desktop_screenshot":            `{"session_id":"dsess_rules_1"}`,
	"aura_desktop_navigate":              `{"session_id":"dsess_rules_1","action_kind":"focus","node_ref_id":"n_1"}`,
	"aura_desktop_act_batch":             `{"session_id":"dsess_rules_1","expected_app_id":"com.example.App","expected_snapshot_hash":"0123456789abcdef","steps":[{"action_kind":"focus","node_ref_id":"n_1"}]}`,
	"aura_desktop_type":                  `{"session_id":"dsess_rules_1","node_ref_id":"n_1","text":"hello"}`,
	"aura_desktop_type_secret":           `{"session_id":"dsess_rules_1","node_ref_id":"n_pwd","secret_ref":"vault://demo"}`,
	"aura_desktop_commit":                `{"session_id":"dsess_rules_1","action_kind":"click","node_ref_id":"n_submit"}`,
	"aura_canvas_dismiss":                `{"panel_id":"pnl_rules_1"}`,
	"aura_canvas_list":                   `{}`,
	"aura_canvas_present":                `{"panel_id":"pnl_rules_new","title":"Build Status","components":[{"type":"text","markdown":"All green"}]}`,
	"aura_canvas_present_a2ui":           `{"panel_id":"pnl_rules_a2ui","title":"Interactive Controls","blueprint":{"schema_version":"a2ui.v1","root":{"type":"text","text":"Ready"}}}`,
	"aura_canvas_present_mcp_app":        `{"panel_id":"pnl_rules_mcp","title":"MCP Widget","mcp_server":"demo","resource_uri":"ui://demo/widget"}`,
	"aura_canvas_update":                 `{"panel_id":"pnl_rules_1","status":"success"}`,
	"aura_views_commit_refresh":          `{"view_id":"sv_rules_1","blueprint":{"schema_version":"a2ui.v1","root":{"type":"text","text":"Updated"}},"summary":"Refreshed"}`,
	"aura_views_get":                     `{"view_id":"sv_rules_1"}`,
	"aura_views_list":                    `{}`,
	"aura_views_propose_keep":            `{"panel_id":"pnl_rules_1","title":"Build Status"}`,
	"aura_home_actuate":                  `{"entity_id":"light.living_room","service":"turn_on"}`,
	"aura_home_list":                     `{}`,
	"aura_home_rules_list":               `{}`,
	"aura_home_security_actuate":         `{"entity_id":"lock.front_door","service":"unlock"}`,
	"aura_home_status":                   `{}`,
	"aura_center_cancel":                 `{"run_id":"cc-1"}`,
	"aura_center_log":                    `{"run_id":"cc-1"}`,
	"aura_center_status":                 `{}`,
	"aura_children_cancel":               `{"id":"ch-1"}`,
	"aura_children_diff":                 `{"id":"ch-wt-1"}`,
	"aura_children_discard":              `{"id":"ch-wt-1","force":true}`,
	"aura_children_list":                 `{}`,
	"aura_children_merge":                `{"id":"ch-wt-1","strategy":"squash"}`,
	"aura_children_show":                 `{"id":"ch-1"}`,
	"aura_config_check":                  `{}`,
	"aura_config_inspect":                `{}`,
	"aura_config_schema":                 `{}`,
	"aura_cron_add":                      `{"name":"nightly","schedule":"0 21 * * *","timezone":"UTC","prompt":"summarize","context":"full"}`,
	"aura_cron_delete":                   `{"id":"job-delete"}`,
	"aura_cron_list":                     `{}`,
	"aura_cron_pause":                    `{"id":"job-1"}`,
	"aura_cron_resume":                   `{"id":"job-1"}`,
	"aura_cron_run_now":                  `{"id":"job-1"}`,
	"aura_cron_runs":                     `{"id":"job-1"}`,
	"aura_cron_update":                   `{"id":"job-1","version":1,"name":"updated"}`,
	"aura_automation_starts_set":         `{"id":"job-1","version":1,"starts":[{"kind":"time","when":{"kind":"daily","times":["08:00"]}}]}`,
	"aura_reminder_add":                  `{"text":"Take medicine","when":{"kind":"once","in_minutes":10}}`,
	"aura_effects_list":                  `{}`,
	"aura_nodes_calendar_write":          `{"mode":"create","title":"Dentist","start_at":"2026-12-20T10:00:00Z","end_at":"2026-12-20T11:00:00Z"}`,
	"aura_nodes_capture":                 `{"kind":"photo"}`,
	"aura_nodes_command":                 `{"action":"find_device_ring"}`,
	"aura_nodes_delete":                  `{"kind":"reminder","item_id":"rem_1"}`,
	"aura_nodes_list":                    `{}`,
	"aura_nodes_message_send":            `{"recipient":"+15550001234","text":"On my way"}`,
	"aura_nodes_query":                   `{"kind":"contacts","query":"Alice"}`,
	"aura_nodes_sense":                   `{"kind":"location"}`,
	"aura_evals_activate":                `{"id":"seeded-proposed-eval"}`,
	"aura_evals_compare":                 `{"baseline":"cer_rules_base","candidate":"cer_rules_cand"}`,
	"aura_evals_list":                    `{}`,
	"aura_evals_propose":                 `{"slug":"rules-propose-case","title":"Rules proposed case","capability_group":"kb","kind":"deterministic","spec":{"check":"operation_available","operation_id":"kb.list"}}`,
	"aura_evals_results":                 `{}`,
	"aura_evals_retire":                  `{"id":"seeded-active-eval","reason":"Superseded"}`,
	"aura_evals_run":                     `{"mode":"deterministic"}`,
	"aura_evals_show":                    `{"id":"seeded-active-eval"}`,
	"aura_evals_update":                  `{"id":"seeded-active-eval","spec":{"check":"operation_available","operation_id":"kb.show"},"reason":"Refine check"}`,
	"aura_exec_jobs_list":                `{}`,
	"aura_exec_jobs_status":              `{"id":"ej_rules_1"}`,
	"aura_exec_jobs_stop":                `{"id":"ej_rules_1"}`,
	"aura_goals_create":                  `{"title":"Rules test goal","intent":"Verify goal creation under broker rules.","budget_usd":"2.50"}`,
	"aura_goals_list":                    `{}`,
	"aura_handoff_list":                  `{}`,
	"aura_interpreter_list":              `{}`,
	"aura_kb_add":                        `{"collection":"support","source":"https://docs.example.test/refunds"}`,
	"aura_kb_check":                      `{}`,
	"aura_kb_embed":                      `{"collection":"support"}`,
	"aura_kb_folder_sync":                `{"collection":"support"}`,
	"aura_kb_list":                       `{}`,
	"aura_kb_refresh":                    `{"collection":"support"}`,
	"aura_kb_remove":                     `{"collection":"support","source":"https://docs.example.test/refunds"}`,
	"aura_kb_show":                       `{"collection":"support"}`,
	"aura_kb_unembed":                    `{"collection":"support"}`,
	"aura_limitations_list":              `{}`,
	"aura_limitations_report":            `{"capability_group":"general","category":"missing_capability","topic":"pdf-table","summary":"Cannot parse complex PDF tables"}`,
	"aura_limitations_summary":           `{}`,
	"aura_mcp_list":                      `{}`,
	"aura_mcp_trust_approve":             `{"server":"docs"}`,
	"aura_mcp_trust_revoke":              `{"server":"docs"}`,
	"aura_memory_forget":                 `{"id":"mem-a1"}`,
	"aura_memory_graph_search":           `{}`,
	"aura_memory_inspect":                `{}`,
	"aura_memory_playbooks_list":         `{}`,
	"aura_memory_purge":                  `{}`,
	"aura_memory_search":                 `{"query":"alpha"}`,
	"aura_models_circuit_reset":          `{"definition_id":"primary"}`,
	"aura_models_circuits":               `{}`,
	"aura_models_routes":                 `{}`,
	"aura_owner_whoami":                  `{}`,
	"aura_persona_eval":                  `{"id":"main"}`,
	"aura_persona_eval_results":          `{"id":"main"}`,
	"aura_persona_list":                  `{}`,
	"aura_plugin_disable":                `{"id":"weather"}`,
	"aura_plugin_install":                `{"path":"./weather-bundle"}`,
	"aura_plugin_list":                   `{}`,
	"aura_plugin_remove":                 `{"id":"weather"}`,
	"aura_plugin_review":                 `{"id":"weather"}`,
	"aura_plugin_search":                 `{}`,
	"aura_profile_accept":                `{"id":"` + profileSampleCandidateID + `"}`,
	"aura_profile_date":                  `{"id":"` + profileSampleFactID + `","valid_from":"2026-01-01T00:00:00Z"}`,
	"aura_profile_entities":              `{}`,
	"aura_profile_forget":                `{"id":"` + profileSampleFactID + `"}`,
	"aura_profile_list":                  `{}`,
	"aura_profile_query":                 `{}`,
	"aura_profile_reject":                `{"id":"` + profileSampleFactID + `"}`,
	"aura_proactive_budget":              `{"daily_micros":1000000,"monthly_micros":20000000}`,
	"aura_proactive_configure":           `{"enabled":true,"interval_seconds":1800}`,
	"aura_proactive_run":                 `{"kind":"periodic"}`,
	"aura_proactive_runs":                `{}`,
	"aura_improve_list":                  `{}`,
	"aura_improve_runs":                  `{}`,
	"aura_improve_show":                  `{"id":"sip_sample"}`,
	"aura_improve_status":                `{}`,
	"aura_proactive_status":              `{}`,
	"aura_proactive_suppress":            `{"action":"list"}`,
	"aura_proactive_trigger_add":         `{"name":"Watch Approvals","kind":"conditional","source":"approvals","condition":{"predicates":[{"field":"title","op":"contains","value":"pending"}]}}`,
	"aura_proactive_trigger_list":        `{}`,
	"aura_profile_set":                   `{"category":"workflow","key":"shell","value":"zsh"}`,
	"aura_profile_show":                  `{"id":"` + profileSampleFactID + `"}`,
	"aura_profile_timeline":              `{"category":"communication","key":"backend"}`,
	"aura_skills_create":                 `{"name":"fresh-draft","description":"Draft from test."}`,
	"aura_skills_doctor":                 `{}`,
	"aura_skills_list":                   `{}`,
	"aura_skills_search":                 `{}`,
	"aura_skills_validate":               `{"path":"sample-skill"}`,
	"aura_staff_answer":                  `{"token_id":"sc_sample","answer":"Proceed with option A"}`,
	"aura_staff_cancel":                  `{"child_id":"ch-sample"}`,
	"aura_staff_delegate":                `{"task":"Summarize findings","background":true}`,
	"aura_staff_finish":                  `{"group_id":"sg_sample"}`,
	"aura_staff_list":                    `{}`,
	"aura_staff_message":                 `{"child_id":"ch-sample","message":"Focus on tests","background":true}`,
	"aura_staff_retry":                   `{"group_id":"sg_sample"}`,
	"aura_staff_show":                    `{"group_id":"sg_sample"}`,
	"aura_staff_specialists":             `{}`,
	"aura_sessions_compact":              `{}`,
	"aura_storage_reconcile":             `{}`,
	"aura_sync_doctor":                   `{}`,
	"aura_sync_run":                      `{}`,
	"aura_sync_status":                   `{}`,
	"aura_usage_entries":                 `{}`,
	"aura_usage_prices":                  `{}`,
	"aura_usage_reconcile":               `{}`,
	"aura_usage_status":                  `{}`,
	"aura_voice_configure":               `{"scope":"global","reply_mode":"inbound_voice","tts_voice":"alloy","stt_language":"en"}`,
	"aura_voice_speak":                   `{"text":"Hello from Aura"}`,
	"aura_voice_status":                  `{}`,
	"aura_voice_transcribe":              `{"source":"sample-audio.ogg"}`,
	"aura_workflow_proposals":            `{}`,
	"aura_workflow_propose":              `{"spec":{"goal":"Summarize news","steps":[{"id":"approve","executor":{"kind":"approval"}}]}}`,
	"aura_workflow_runs":                 `{}`,
	"aura_workflow_validate":             `{"file":"sample-workflow.yaml"}`,
	"workflow_list":                      `{}`,
	"workflow_start":                     `{"id":"demo"}`,
	"aura_constitution_show":             `{}`,
	"aura_constitution_set":              `{"document":{"format_version":"constitution.v1","spend_limits":{"max_tx_usd":100}}}`,
	"aura_constitution_halt":             `{"reason":"emergency"}`,
	"aura_constitution_resume":           `{"halt_event_id":"halt-1","challenge_nonce":"nonce-1","sig_alg":"ed25519","signer_key_id":"owner-1","signature_b64":"AAAA"}`,
	"aura_constitution_trust_status":     `{}`,
	"aura_constitution_trust_promote":    `{"operation_class":"read","target_level":"L1","replay_passed":true,"sig_alg":"ed25519","signer_key_id":"owner-1","signature_b64":"AAAA"}`,
	"aura_constitution_estate_configure": `{"threshold_k":2,"total_n":3,"dead_man_window_days":30,"preserve_circles":["spouse_family"],"shred_circles":["private_self"],"post_mortem_simulation":"forbid"}`,
	"aura_meetings_list":                 `{}`,
	"aura_meetings_get":                  `{"meeting_id":"mtg_rules_1"}`,
	"aura_meetings_transcript":           `{"meeting_id":"mtg_rules_1"}`,
	"aura_meetings_search":               `{"query":"roadmap"}`,
	"aura_meetings_ask":                  `{"meeting_id":"mtg_rules_1","question":"what was decided?"}`,
	"aura_meetings_followup_send":        `{"meeting_id":"mtg_rules_1","draft_id":"mfd_rules_1","approval_token_id":"rules_appr_1"}`,
	"aura_purchases_prepare":             `{"merchant_name":"Rules Merchant","merchant_domain":"rules.example","checkout_url":"https://rules.example/checkout","currency":"USD","subtotal_minor":2500,"total_minor":2500,"line_items":[{"name":"Item","quantity":1,"unit_price_minor":2500,"total_minor":2500}]}`,
	"aura_purchases_checkout":            mustSeededPurchaseCheckoutInput(),
	"aura_purchases_list":                `{}`,
	"aura_purchases_show":                `{"order_id":"ord_rules_1"}`,
	"aura_purchases_dispute_draft":       `{"order_id":"ord_rules_1","kind":"damaged","reason":"Item arrived damaged"}`,
	"aura_purchases_dispute_submit":      `{"dispute_id":"dsp_rules_1"}`,
}

var (
	profileSampleFactID      = profiletest.VerifiedFactID()
	profileSampleCandidateID = profiletest.CandidateFactID()
)

func marshalSampleInput(t *testing.T, value any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	return raw
}

func (r *registryRig) sampleInput(t *testing.T, name string) json.RawMessage {
	t.Helper()
	switch name {
	case "aura_limitations_show":
		return marshalSampleInput(t, struct {
			ID string `json:"id"`
		}{ID: r.limitationID})
	case "aura_goals_show", "aura_goals_resume":
		return marshalSampleInput(t, struct {
			ID string `json:"id"`
		}{ID: r.goalID})
	case "aura_goals_edit":
		return marshalSampleInput(t, struct {
			ID    string `json:"id"`
			Title string `json:"title"`
		}{ID: r.goalID, Title: "Sample Goal Updated"})
	case "aura_goals_plan":
		return marshalSampleInput(t, struct {
			ID       string              `json:"id"`
			Summary  string              `json:"summary"`
			Watchers []goals.WatcherSpec `json:"watchers"`
		}{
			ID:      r.goalID,
			Summary: "Updated watcher plan",
			Watchers: []goals.WatcherSpec{{
				Key:           "rules_watch",
				Name:          "Rules Watch",
				Kind:          "conditional",
				Source:        "approvals",
				ConditionJSON: json.RawMessage(`{"predicates":[{"field":"title","op":"contains","value":"rules"}]}`),
			}},
		})
	case "aura_goals_approve":
		return marshalSampleInput(t, struct {
			ID       string `json:"id"`
			Revision int    `json:"revision"`
			Digest   string `json:"digest"`
		}{ID: r.goalID, Revision: 1, Digest: r.goalPlanDigest})
	case "aura_goals_pause", "aura_goals_cancel":
		return marshalSampleInput(t, struct {
			ID     string `json:"id"`
			Reason string `json:"reason"`
		}{ID: r.goalID, Reason: "rules check"})
	case "aura_plugin_approve":
		return marshalSampleInput(t, struct {
			ID     string `json:"id"`
			Digest string `json:"digest"`
		}{ID: "weather", Digest: r.pluginDigest[:plugin.MinDigestPrefix]})
	case "aura_skills_accept":
		return marshalSampleInput(t, struct {
			ID     string   `json:"id"`
			Digest string   `json:"digest"`
			Grant  []string `json:"grant"`
		}{ID: r.skillID, Digest: r.skillDigest, Grant: []string{"shell.execute"}})
	case "aura_skills_disable", "aura_skills_reject", "aura_skills_review", "aura_skills_show":
		return marshalSampleInput(t, struct {
			ID string `json:"id"`
		}{ID: r.skillID})
	case "aura_workflow_proposal_show":
		return marshalSampleInput(t, struct {
			ID string `json:"id"`
		}{ID: r.workflowProposalID})
	case "aura_workflow_save_routine":
		return marshalSampleInput(t, struct {
			RunID string `json:"run_id"`
			Name  string `json:"name"`
		}{RunID: r.workflowRunID, Name: "rules routine"})
	case "workflow_status", "workflow_cancel":
		return marshalSampleInput(t, struct {
			RunID string `json:"run_id"`
		}{RunID: r.workflowRunID})
	case "aura_proactive_trigger_update":
		return marshalSampleInput(t, struct {
			ID     string `json:"id"`
			Action string `json:"action"`
		}{ID: r.proactiveTriggerID, Action: "pause"})
	}
	input, ok := registrySampleInput[name]
	if !ok {
		t.Fatalf("%s needs an entry in registrySampleInput", name)
	}
	return json.RawMessage(input)
}

func registeredTools(t *testing.T, rig *registryRig) []toolbroker.ToolRegistration {
	t.Helper()
	registrations := rig.Registry.Tools()
	if len(registrations) == 0 {
		t.Fatal("the operation registry holds no tools")
	}
	return registrations
}

func TestEveryOperationToolIsOwnerOnly(t *testing.T) {
	t.Parallel()
	denied := []struct {
		name   string
		mutate func(request *toolbroker.ToolRequest)
	}{
		{name: "trusted class", mutate: func(r *toolbroker.ToolRequest) { r.PrincipalClass, r.AgentID = principal.ClassTrusted, rulesAgentID }},
		{name: "public class", mutate: func(r *toolbroker.ToolRequest) { r.PrincipalClass, r.AgentID = principal.ClassPublic, rulesAgentID }},
		{name: "webhook principal", mutate: func(r *toolbroker.ToolRequest) {
			r.PrincipalClass, r.PrincipalID, r.AgentID, r.Origin = principal.ClassTrusted, "webhook:billing", rulesAgentID, turn.OriginWebhook
		}},
		{name: "child origin", mutate: func(r *toolbroker.ToolRequest) { r.Origin = turn.OriginChild }},
		{name: "workflow origin", mutate: func(r *toolbroker.ToolRequest) { r.Origin = turn.OriginWorkflow }},
		{name: "unset origin", mutate: func(r *toolbroker.ToolRequest) { r.Origin = "" }},
	}
	rig := newRegistryRig(t, nil)
	before := operationtest.Snapshot(t, rig.DB)
	registrations := registeredTools(t, rig)
	for i := range registrations {
		name := registrations[i].Definition.Name
		for _, tc := range denied {
			t.Run(name+" for a "+tc.name, func(t *testing.T) {
				request := rig.request(name, rig.sampleInput(t, name))
				tc.mutate(request)

				got := rig.Execute(t.Context(), request)

				if got.Class != toolbroker.ResultToolTierDenied {
					t.Errorf("outcome = %+v, want %s", got, toolbroker.ResultToolTierDenied)
				}
			})
		}
	}
	rig.requireNothingHappened(t, before)
}

func TestEveryPrivilegedOperationAlwaysAsksTheOwner(t *testing.T) {
	t.Parallel()
	var privileged int
	probe := newRegistryRig(t, nil)
	registrations := registeredTools(t, probe)
	for i := range registrations {
		definition := &registrations[i].Definition
		if !definition.Privileged() {
			continue
		}
		privileged++
		name := definition.Name
		freshApproval := definition.FreshApproval

		if definition.Risk == tools.RiskTrustGrant {
			t.Run(name+" is refused on a tainted turn without a card", func(t *testing.T) {
				t.Parallel()
				rig := newRegistryRig(t, nil)
				before := operationtest.Snapshot(t, rig.DB)
				request := rig.request(name, rig.sampleInput(t, name))
				request.Tainted = true

				got := rig.Execute(t.Context(), request)

				if got.Class != toolbroker.ResultUntrustedInputTrustGrant {
					t.Fatalf("outcome = %+v, want %s", got, toolbroker.ResultUntrustedInputTrustGrant)
				}
				rig.requireNothingHappened(t, before)
			})
		} else {
			t.Run(name+" still asks on a tainted turn", func(t *testing.T) {
				t.Parallel()
				rig := newRegistryRig(t, nil)
				request := rig.request(name, rig.sampleInput(t, name))
				request.Tainted = true

				got := rig.Execute(t.Context(), request)

				if got.Class == toolbroker.ResultUntrustedInputTrustGrant {
					t.Fatalf("outcome = %+v, a call that is not a trust grant is refused as one", got)
				}
				if prompts := rig.Prompts(); len(prompts) != 1 {
					t.Fatalf("approval cards = %d, want exactly one before anything runs", len(prompts))
				}
			})
		}
		for _, tracked := range []bool{false, true} {
			t.Run(name+" asks on every call tracked="+strconv.FormatBool(tracked), func(t *testing.T) {
				t.Parallel()
				rig := newRegistryRig(t, nil)
				input := rig.sampleInput(t, name)
				for i := range 2 {
					if i > 0 && name == "aura_purchases_checkout" {
						_, _ = rig.DB.ExecContext(t.Context(), `DELETE FROM purchase_virtual_card WHERE order_id = 'ord_rules_1'`)
						_, _ = rig.DB.ExecContext(t.Context(), `DELETE FROM purchase_spend_ledger WHERE order_id = 'ord_rules_1'`)
						_, _ = rig.DB.ExecContext(t.Context(), `DELETE FROM purchase_receipt WHERE order_id = 'ord_rules_1'`)
						_, _ = rig.DB.ExecContext(t.Context(), `UPDATE purchase_order SET status = 'prepared' WHERE id = 'ord_rules_1'`)
					}
					if i > 0 && name == "aura_purchases_dispute_submit" {
						_, _ = rig.DB.ExecContext(t.Context(), `UPDATE purchase_dispute SET status = 'draft' WHERE id = 'dsp_rules_1'`)
					}
					if i > 0 && (name == "aura_cron_update" || name == "aura_automation_starts_set") {
						_, _ = rig.DB.ExecContext(t.Context(), `UPDATE scheduled_job SET version = 1, state = 'active' WHERE id = 'job-1'`)
					}
					request := rig.request(name, input)
					request.ContentTaintTracked = tracked
					if got := rig.Execute(t.Context(), request); got.Class != toolbroker.ResultOK {
						t.Fatalf("outcome = %+v, want ok", got)
					}
				}
				prompts := rig.Prompts()
				if len(prompts) != 2 {
					t.Fatalf("approval cards = %d, want one per call", len(prompts))
				}
				for _, prompt := range prompts {
					if prompt.StandingGrantAllowed {
						t.Error("the card offers a standing grant")
					}
				}
				if rig.access.lookups != 0 {
					t.Errorf("standing grant lookups = %d, want none", rig.access.lookups)
				}
			})
		}
		t.Run(name+" refuses an attached grant", func(t *testing.T) {
			t.Parallel()
			rig := newRegistryRig(t, nil)
			before := operationtest.Snapshot(t, rig.DB)
			request := rig.request(name, rig.sampleInput(t, name))
			grant, err := rig.Broker.Grant(t.Context(), request, time.Minute)
			if err != nil {
				t.Fatalf("Grant: %v", err)
			}
			request.Approval = &grant

			got := rig.Execute(t.Context(), request)

			wantClass := toolbroker.ResultToolTierDenied
			if freshApproval {
				wantClass = toolbroker.ResultFreshApprovalRequired
			}
			if got.Class != wantClass {
				t.Fatalf("outcome = %+v, want %s", got, wantClass)
			}
			rig.requireNothingHappened(t, before)
		})
		t.Run(name+" does nothing when the owner rejects the card", func(t *testing.T) {
			t.Parallel()
			rig := newRegistryRig(t, func(context.Context, *toolbroker.ApprovalPrompt) (bool, error) { return false, nil })

			got := rig.Execute(t.Context(), rig.request(name, rig.sampleInput(t, name)))

			if got.Class != toolbroker.ResultApprovalRequired {
				t.Fatalf("outcome = %+v, want %s", got, toolbroker.ResultApprovalRequired)
			}
			if len(rig.starts.keys) != 0 {
				t.Errorf("a rejected card started runs %v", rig.starts.keys)
			}
		})
	}
	if privileged == 0 {
		t.Fatal("the registry holds no privileged operation to check")
	}
}

type stubRoundTripper func(*http.Request) (*http.Response, error)

func (fn stubRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}

func newStubRegistryClient(t *testing.T, now func() time.Time) *registry.Client {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate ed25519 key: %v", err)
	}
	baseTime := now().UTC()
	idx := registry.Index{
		SchemaVersion: registry.IndexSchemaVersion,
		RegistryID:    "test-registry",
		Serial:        1,
		GeneratedAt:   baseTime.Add(-time.Hour),
		ExpiresAt:     baseTime.Add(24 * time.Hour),
		Plugins: []registry.PluginEntry{
			{
				ID:          "gmail",
				Name:        "Gmail",
				Description: "Gmail connector plugin",
				TrustTier:   "official",
				BackendKind: "connector",
				AuthKind:    "oauth2",
				Egress:      []string{"gmail.googleapis.com"},
				Tools:       []registry.PluginToolSummary{{Name: "search_messages", Tier: "read"}},
				Versions: []registry.VersionEntry{
					{
						Version:       "1.0.0",
						ReleasedAt:    baseTime,
						ContentDigest: strings.Repeat("a", 64),
						Artifacts: map[string]registry.Artifact{
							"any": {
								URL:       "https://registry.example.test/gmail.tar.gz",
								SHA256:    strings.Repeat("b", 64),
								SizeBytes: 128,
							},
						},
					},
				},
			},
		},
		Skills: []registry.SkillEntry{
			{
				ID:          "pdf-extract",
				Name:        "pdf-extract",
				Description: "Extract text from PDFs",
				TrustTier:   "official",
				Versions: []registry.VersionEntry{
					{
						Version:       "1.0.0",
						ReleasedAt:    baseTime,
						ContentDigest: strings.Repeat("c", 64),
						Artifacts: map[string]registry.Artifact{
							"any": {
								URL:       "https://registry.example.test/pdf.tar.gz",
								SHA256:    strings.Repeat("d", 64),
								SizeBytes: 64,
							},
						},
					},
				},
			},
		},
	}
	rawIndex, err := json.Marshal(idx)
	if err != nil {
		t.Fatalf("marshal stub index: %v", err)
	}
	rawSig, err := registry.SignIndex(rawIndex, "test-key-1", priv)
	if err != nil {
		t.Fatalf("sign stub index: %v", err)
	}
	cfg := registry.Default()
	cfg.IndexURL = "https://registry.example.test/index.json"
	cfg.SignatureURL = "https://registry.example.test/index.json.sig"
	cfg.AllowedDownloadHosts = []string{"registry.example.test"}
	cfg.PublicKeys = []registry.PublicKey{{
		ID:        "test-key-1",
		Algorithm: "ed25519",
		PublicKey: base64.StdEncoding.EncodeToString(pub),
	}}
	httpClient := &http.Client{
		Transport: stubRoundTripper(func(req *http.Request) (*http.Response, error) {
			var body []byte
			switch req.URL.Path {
			case "/index.json":
				body = rawIndex
			case "/index.json.sig":
				body = rawSig
			default:
				return &http.Response{
					StatusCode: http.StatusNotFound,
					Body:       io.NopCloser(bytes.NewReader(nil)),
					Header:     make(http.Header),
				}, nil
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(bytes.NewReader(body)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		}),
	}
	client, err := registry.NewClient(cfg, t.TempDir(), &registry.ClientOptions{
		HTTPClient: httpClient,
		Now:        now,
	})
	if err != nil {
		t.Fatalf("registry.NewClient: %v", err)
	}
	return client
}

type rulesSmartHomeBridge struct {
	entities map[string]smarthome.EntitySnapshot
}

func (b *rulesSmartHomeBridge) Probe(context.Context) (smarthome.BridgeInfo, error) {
	return smarthome.BridgeInfo{Version: "2026.12.0", UnitSystem: "°C"}, nil
}

func (b *rulesSmartHomeBridge) ListEntities(context.Context) ([]smarthome.EntitySnapshot, error) {
	out := make([]smarthome.EntitySnapshot, 0, len(b.entities))
	for k := range b.entities {
		out = append(out, b.entities[k])
	}
	return out, nil
}

func (b *rulesSmartHomeBridge) GetEntityState(_ context.Context, entityID string) (smarthome.EntitySnapshot, error) {
	return b.entities[entityID], nil
}

func (b *rulesSmartHomeBridge) CallService(_ context.Context, call *smarthome.ServiceCall) ([]smarthome.EntitySnapshot, error) {
	ent := b.entities[call.EntityID]
	if exp := smarthome.DeriveExpectedState(call.Domain, call.Service, call.Data); exp != "" {
		ent.State = exp
		b.entities[call.EntityID] = ent
	}
	return []smarthome.EntitySnapshot{ent}, nil
}

func (b *rulesSmartHomeBridge) Subscribe(ctx context.Context, _ func(context.Context, *smarthome.StateChangeEvent), _ func(bool, string)) error {
	<-ctx.Done()
	return ctx.Err()
}

func runRulesGit(ctx context.Context, t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"GIT_AUTHOR_NAME=Rules",
		"GIT_AUTHOR_EMAIL=rules@example.com",
		"GIT_COMMITTER_NAME=Rules",
		"GIT_COMMITTER_EMAIL=rules@example.com",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, string(out))
	}
}

func initRulesWorktreeRepo(ctx context.Context, t *testing.T) string {
	t.Helper()
	repoDir := t.TempDir()
	runRulesGit(ctx, t, repoDir, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("base\n"), 0o600); err != nil {
		t.Fatalf("write README: %v", err)
	}
	runRulesGit(ctx, t, repoDir, "add", ".")
	runRulesGit(ctx, t, repoDir, "commit", "-m", "init")
	return repoDir
}

func seedRulesWorktreeChild(t *testing.T, store *child.SQLiteStore, sessions turnstore.SessionService, repoDir, wtBase, id string, now time.Time) {
	t.Helper()
	ctx := t.Context()
	if _, err := sessions.Get(ctx, operationtest.SessionID); err != nil {
		if cErr := sessions.Create(ctx, &turn.Session{
			ID:        operationtest.SessionID,
			OwnerID:   principal.OwnerID,
			AgentID:   rulesAgentID,
			CreatedAt: now,
			UpdatedAt: now,
		}); cErr != nil {
			t.Fatalf("create rules parent session: %v", cErr)
		}
	}
	if err := sessions.Create(ctx, &turn.Session{
		ID:        "child/" + id,
		OwnerID:   principal.OwnerID,
		AgentID:   rulesAgentID,
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("create rules child session: %v", err)
	}
	wt, err := workspace.CreateWorktree(ctx, &workspace.CreateWorktreeOptions{
		RepoPath:        repoDir,
		WorktreeBaseDir: wtBase,
		ID:              id,
	})
	if err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wt.Path, id+".txt"), []byte("worker "+id+"\n"), 0o600); err != nil {
		t.Fatalf("write %s.txt: %v", id, err)
	}
	runRulesGit(ctx, t, wt.Path, "add", id+".txt")
	runRulesGit(ctx, t, wt.Path, "commit", "-m", "worker change "+id)

	if err := store.InsertRun(ctx, &child.Run{
		ID:                 id,
		IdempotencyKey:     "idemp-" + id,
		ParentSessionID:    operationtest.SessionID,
		ParentTurnID:       "turn-rules-1",
		ParentInvocation:   "inv-" + id,
		ChildSessionID:     "child/" + id,
		DurableKey:         "dur-" + id,
		ContextDigest:      "sha256:rules",
		GrantsJSON:         `{}`,
		BudgetJSON:         `{}`,
		State:              child.StatusSucceeded,
		Deadline:           now.Add(time.Hour),
		CreatedAt:          now,
		UpdatedAt:          now,
		WorkspaceRoot:      wt.Path,
		WorktreeBranch:     wt.Branch,
		WorktreeRepo:       wt.RepoRoot,
		WorktreeBaseCommit: wt.BaseCommit,
	}); err != nil {
		t.Fatalf("InsertRun %s: %v", id, err)
	}
}

type rulesAmbientDispatcher struct{}

func (*rulesAmbientDispatcher) IsReachable(context.Context, string) bool { return true }

func (*rulesAmbientDispatcher) Dispatch(_ context.Context, cmd *ambient.DispatchCommand) (*ambient.DispatchResult, error) {
	return &ambient.DispatchResult{
		Status:     "executed",
		State:      map[string]any{"action": cmd.Action},
		ExecutedAt: time.Now().UTC(),
	}, nil
}

func (*rulesAmbientDispatcher) QueryActuatorState(context.Context, string, string) (*ambient.DispatchResult, error) {
	return &ambient.DispatchResult{
		Status:     "executed",
		ExecutedAt: time.Now().UTC(),
	}, nil
}

type rulesMeetingApprovalGate struct{}

func (*rulesMeetingApprovalGate) RequestExternalFollowUpApproval(_ context.Context, _ *meetings.ApprovalRequest) (*meetings.ApprovalReceipt, error) {
	return &meetings.ApprovalReceipt{TokenID: "rules_appr_1", Approved: true}, nil
}

func (*rulesMeetingApprovalGate) VerifyApproval(_ context.Context, _, tokenID string) (bool, error) {
	return tokenID == "rules_appr_1", nil
}

type rulesMeetingDispatcher struct{}

func (*rulesMeetingDispatcher) SendExternal(_ context.Context, _ string, _ *meetings.FollowUpDraft) (string, error) {
	return "eff_rules_ext_1", nil
}

func (*rulesMeetingDispatcher) ApplyOwnerItem(_ context.Context, _ string, _ *meetings.FollowUpDraft) (string, error) {
	return "eff_rules_own_1", nil
}

type rulesDesktopVault struct{}

func (rulesDesktopVault) LookupVaultSecret(_ context.Context, _ string) ([]byte, error) {
	return []byte("rules-vault-secret"), nil
}

type rulesDesktopBackend struct{}

func (*rulesDesktopBackend) Start(_ context.Context, req *desktop.StartBackendRequest) (desktop.BackendSession, error) {
	return desktop.BackendSession{SessionID: req.SessionID, Target: req.Target, DisplayWidth: 64, DisplayHeight: 64, StartedAt: time.Now().UTC()}, nil
}

func (*rulesDesktopBackend) Inspect(_ context.Context, _ string) (*desktop.AccessibilitySnapshot, error) {
	return &desktop.AccessibilitySnapshot{
		DisplayWidth:  64,
		DisplayHeight: 64,
		FocusedAppID:  "org.app.Demo",
		Nodes: []desktop.A11yNode{
			{RefID: "n_1", Role: "entry", Name: "Memo", Editable: true, AppID: "org.app.Demo"},
			{RefID: "n_pwd", Role: "entry", Name: "Password", Editable: true, PasswordField: true, AppID: "org.app.Demo"},
			{RefID: "n_submit", Role: "button", Name: "Submit", AppID: "org.app.Demo"},
		},
	}, nil
}

func (*rulesDesktopBackend) CaptureMasked(_ context.Context, _ string) (*desktop.MaskedCapture, error) {
	oneByOnePNG := []byte{
		0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x00, 0x00, 0x0d,
		0x49, 0x48, 0x44, 0x52, 0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
		0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4, 0x89, 0x00, 0x00, 0x00,
		0x0a, 0x49, 0x44, 0x41, 0x54, 0x78, 0x9c, 0x63, 0x00, 0x01, 0x00, 0x00,
		0x05, 0x00, 0x01, 0x0d, 0x0a, 0x2d, 0xb4, 0x00, 0x00, 0x00, 0x00, 0x49,
		0x45, 0x4e, 0x44, 0xae, 0x42, 0x60, 0x82,
	}
	return &desktop.MaskedCapture{
		PNGBytes:   oneByOnePNG,
		Width:      1,
		Height:     1,
		Perceptual: "0000000000000000",
		CapturedAt: time.Now().UTC(),
	}, nil
}

func (*rulesDesktopBackend) PerformAction(_ context.Context, _ *desktop.ActionRequest) error {
	return nil
}

func (*rulesDesktopBackend) InjectSecret(_ context.Context, _ *desktop.SecretInjectRequest) error {
	return nil
}

func (*rulesDesktopBackend) SubscribePreview(_ context.Context, _ string, _ int) (<-chan desktop.PreviewFrame, error) {
	ch := make(chan desktop.PreviewFrame)
	close(ch)
	return ch, nil
}

func (*rulesDesktopBackend) Abort(_ context.Context, _, _ string) error {
	return nil
}

func (*rulesDesktopBackend) Close(_ context.Context, _ string) error {
	return nil
}
