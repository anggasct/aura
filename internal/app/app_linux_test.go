package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/modules/knowledge"
	"github.com/anggasct/aura/internal/modules/skills"
	"github.com/anggasct/aura/internal/modules/workflow"
	"github.com/anggasct/aura/internal/platform/capability/capabilitytest"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/turn/harness"
)

const compositionPersonaYAML = `agents:
  definitions:
    - id: desk
      description: trusted desk
      instructions: "You answer trusted callers."
      audience: trusted
      tools: [read_file]
      principal_tools: [read_file]
access:
  budgets:
    trusted:
      max_tokens_per_day: 100000
      max_turns_per_minute: 50
`

func writeCompositionConfig(t *testing.T, models, extra string) string {
	t.Helper()
	root := t.TempDir()
	dataRoot := filepath.Join(root, "data")
	content := fmt.Sprintf("version: 1\nstorage:\n  path: %s\ntools: {}\n", dataRoot) + models + extra
	path := filepath.Join(root, "aura.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	seedStorageIfAbsent(t, dataRoot)
	return path
}

func serverCompositionOptions(result *appconfig.LoadResult, logs io.Writer) *Options {
	return &Options{Surface: SurfaceServer, Config: result, LogLevel: "debug", LogFormat: "json", LogOutput: logs}
}

func TestCompositionServerStartsAndStopsInOrder(t *testing.T) {
	restoreDefaultLogger(t)
	t.Setenv("AURA_TEST_MODEL_KEY", "test-key")
	result := loadCompositionConfig(t, writeCompositionConfig(t, compositionModelsYAML, ""))
	logs := &syncBuffer{}
	app := buildApp(t, serverCompositionOptions(result, logs))

	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	ran := make(chan error, 1)
	go func() { ran <- app.Run(ctx) }()
	probeAddr := awaitBoundAddr(t, app.probe)
	waitForProbe(t, probeAddr, "/livez")
	response, err := probeGet(ctx, probeAddr, "/livez")
	if err != nil {
		t.Fatalf("GET /livez: %v", err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("/livez status = %d, want 200", response.StatusCode)
	}
	if err := app.Close(ctx); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("Close during Run = %v, want %s", err, ErrorCodeInvalidArgument)
	}
	cancel()
	select {
	case err := <-ran:
		if err != nil {
			t.Fatalf("Run after cancel = %v, want nil", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("Run did not return after the context was cancelled")
	}
	if err := app.Close(t.Context()); err != nil {
		t.Fatalf("Close: %v", err)
	}
	requireNames(t, "lifecycle started", lifecycleNames(t, logs.String(), "lifecycle started"),
		[]string{"legacy_taint", "session_previews", "effect_started_sweep", "bot_version_retention", "memory_purge", "memory_summary", "memory_message_index_backfill", "knowledge_folder_sync", "session_titler", "broadcast_resume", "schedule_resume", "schedule_pass", "nodes_retention", "nodes_lease_sweeper", "proactive_pass", "goals_pass", "smarthome_ambient_migration", "smarthome_ws", "meetings_rehydrate", "meetings_retention", "meetings_watchdog", "constitution_timelock", "constitution_dead_man", "self_improvement", "reviewer", "turn_recovery", "channels", "approval_card_reconcile", "exec_jobs", "durable_host", "turn_engine", "turn_recovery_pass", "plugin_reconciler", "clarification_reconcile", "exec_completion_outbox", "selfupdate_boot_reconciler", "restore_boot_verifier", "workflow_proposal_cards", "handoff_sweeper", "retention_sweeps", "storage_hygiene", "run_retention", "workflow_completion", "persona_eval_schedules"})
	requireNames(t, "lifecycle stopped", lifecycleNames(t, logs.String(), "lifecycle stopped"),
		[]string{"persona_eval_schedules", "workflow_completion", "run_retention", "storage_hygiene", "retention_sweeps", "handoff_sweeper", "workflow_proposal_cards", "restore_boot_verifier", "selfupdate_boot_reconciler", "exec_completion_outbox", "clarification_reconcile", "plugin_reconciler", "turn_recovery_pass", "turn_engine", "durable_host", "exec_jobs", "approval_card_reconcile", "channels", "turn_recovery", "reviewer", "self_improvement", "constitution_dead_man", "constitution_timelock", "talk", "meetings_watchdog", "meetings_retention", "meetings_rehydrate", "smarthome_ws", "smarthome_ambient_migration", "goals_pass", "proactive_pass", "nodes_lease_sweeper", "nodes_retention", "schedule_pass", "schedule_resume", "broadcast_resume", "session_titler", "knowledge", "knowledge_folder_sync", "memory_message_index_backfill", "memory_summary", "memory_purge", "mcp", "plugin_connector", "bot_version_retention", "effect_started_sweep", "resilience_dispatcher", "session_previews", "legacy_taint", "telemetry", "sqlite"})
}

func TestCompositionServerBuildFailureReleasesWhatWasBuilt(t *testing.T) {
	restoreDefaultLogger(t)
	blockedRoot := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blockedRoot, []byte("x"), 0o600); err != nil {
		t.Fatalf("write blocking file: %v", err)
	}
	extra := fmt.Sprintf("memory:\n  enabled: false\nskills:\n  enabled: true\n  roots: [%s]\n", blockedRoot)
	result := loadCompositionConfig(t, writeCompositionConfig(t, "", extra))
	logs := &syncBuffer{}
	app, err := Build(t.Context(), serverCompositionOptions(result, logs))
	if app != nil {
		t.Fatal("Build returned an app for a config with an unavailable skills root")
	}
	if !fault.HasCode(err, skills.ErrorCodeSkillUnavailable) {
		t.Fatalf("Build error = %v, want %s", err, skills.ErrorCodeSkillUnavailable)
	}
	requireNames(t, "lifecycle stopped", lifecycleNames(t, logs.String(), "lifecycle stopped"), []string{"mcp", "plugin_connector", "resilience_dispatcher", "telemetry", "sqlite"})
}

func TestCompositionServerRegistersEveryConfiguredEntry(t *testing.T) {
	restoreDefaultLogger(t)
	t.Setenv("AURA_TEST_MODEL_KEY", "test-key")
	result := loadCompositionConfig(t, writeCompositionConfig(t, compositionModelsYAML, "context:\n  enabled: true\nprofile:\n  enabled: true\n"))
	app := buildApp(t, serverCompositionOptions(result, &syncBuffer{}))
	requireNames(t, "entries", app.group.Names(), []string{
		"sqlite", "telemetry", "legacy_taint", "session_previews", "resilience_dispatcher", "effect_started_sweep", "bot_version_retention", "plugin_connector", "mcp", "compaction_auto", "memory_purge", "memory_summary", "memory_message_index_backfill", "profile_extraction", "profile_consolidator", "knowledge_folder_sync", "knowledge", "session_titler", "broadcast_resume", "schedule_resume",
		"schedule_pass", "nodes_retention", "nodes_lease_sweeper", "proactive_pass", "goals_pass", "smarthome_ambient_migration", "smarthome_ws", "meetings_rehydrate", "meetings_retention", "meetings_watchdog", "talk", "constitution_timelock", "constitution_dead_man", "self_improvement", "reviewer", "turn_recovery", "channels", "approval_card_reconcile", "exec_jobs", "durable_host", "turn_engine", "turn_recovery_pass", "plugin_reconciler", "clarification_reconcile", "exec_completion_outbox", "selfupdate_boot_reconciler", "restore_boot_verifier", "workflow_proposal_cards", "handoff_sweeper", "retention_sweeps", "storage_hygiene", "run_retention", "workflow_completion", "persona_eval_schedules",
	})
	var hasAskQuestion bool
	for _, def := range app.builtin.Definitions() {
		if def.Name == "ask_question" {
			hasAskQuestion = true
			break
		}
	}
	if !hasAskQuestion {
		t.Fatal("server app.Build did not expose ask_question on the builtin tool catalog")
	}
	if err := app.Close(t.Context()); err != nil {
		t.Fatalf("Close without Run: %v", err)
	}
}

func requirePersonaCeiling(t *testing.T, app *App) {
	t.Helper()
	call := func(tool string) error {
		_, err := app.builtin.Execute(t.Context(), &harness.BuiltinToolRequest{
			RequestID: "call-" + tool, TurnID: "turn-1", SessionID: "sess-ceiling", PrincipalID: "friend",
			PrincipalClass: principal.ClassTrusted, AgentID: "desk", ToolName: tool, ToolVersion: "v1",
			Arguments: json.RawMessage(`{"path":"."}`), Capabilities: []string{"workspace-read"}, Trust: "derived_untrusted",
			Deadline: time.Now().Add(time.Minute), IdempotencyKey: "ceiling/" + tool,
		})
		return err
	}
	if fault.HasCode(call("read_file"), toolbroker.ResultToolTierDenied) {
		t.Fatal("read_file inside the persona ceiling was refused with tool_tier_denied")
	}
	if err := call("list_dir"); !fault.HasCode(err, toolbroker.ResultToolTierDenied) {
		t.Fatalf("list_dir outside the persona ceiling = %v, want tool_tier_denied", err)
	}
}

func TestCompositionServerToolsHonourThePersonaCeiling(t *testing.T) {
	restoreDefaultLogger(t)
	t.Setenv("AURA_TEST_MODEL_KEY", "test-key")
	result := loadCompositionConfig(t, writeCompositionConfig(t, compositionModelsYAML, compositionPersonaYAML))
	result.CapabilityReport = capabilitytest.Report(t, "workspace-read")
	app := buildApp(t, serverCompositionOptions(result, &syncBuffer{}))
	t.Cleanup(func() { _ = app.Close(context.Background()) })
	requirePersonaCeiling(t, app)
}

func TestCompositionServerWithWorkflowsKeepsThePersonaCeiling(t *testing.T) {
	restoreDefaultLogger(t)
	t.Setenv("AURA_TEST_MODEL_KEY", "test-key")
	definitions := t.TempDir()
	if err := os.WriteFile(filepath.Join(definitions, "demo.yaml"), []byte(validWorkflowYAML), 0o600); err != nil {
		t.Fatalf("write definition: %v", err)
	}
	extra := compositionPersonaYAML + fmt.Sprintf("workflows:\n  definitions_dir: %s\n", definitions)
	result := loadCompositionConfig(t, writeCompositionConfig(t, compositionModelsYAML, extra))
	result.CapabilityReport = capabilitytest.Report(t, "workspace-read")
	app := buildApp(t, serverCompositionOptions(result, &syncBuffer{}))
	t.Cleanup(func() { _ = app.Close(context.Background()) })
	requirePersonaCeiling(t, app)
}

func TestCompositionServerRefusesABrokenWorkflowDefinition(t *testing.T) {
	restoreDefaultLogger(t)
	t.Setenv("AURA_TEST_MODEL_KEY", "test-key")
	definitions := t.TempDir()
	broken := "id: broken\nversion: 1\ngoal: g\nsteps:\n  - id: a\n    executor: { kind: shell }\n    timeout: 1m\n"
	if err := os.WriteFile(filepath.Join(definitions, "broken.yaml"), []byte(broken), 0o600); err != nil {
		t.Fatalf("write definition: %v", err)
	}
	extra := fmt.Sprintf("workflows:\n  definitions_dir: %s\n", definitions)
	result := loadCompositionConfig(t, writeCompositionConfig(t, compositionModelsYAML, extra))
	_, err := Build(t.Context(), serverCompositionOptions(result, &syncBuffer{}))
	if code, ok := fault.CodeOf[workflow.ErrorCode](err); !ok || code != workflow.ErrorCodeExecutorInvalid {
		t.Fatalf("Build error = %v, want %s", err, workflow.ErrorCodeExecutorInvalid)
	}
}

func TestCompositionCloseWithoutRunReleasesResources(t *testing.T) {
	restoreDefaultLogger(t)
	t.Setenv("AURA_TEST_MODEL_KEY", "test-key")
	result := loadCompositionConfig(t, writeCompositionConfig(t, compositionModelsYAML, ""))
	logs := &syncBuffer{}
	app := buildApp(t, serverCompositionOptions(result, logs))
	if err := app.Close(t.Context()); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := app.Close(t.Context()); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	requireNames(t, "lifecycle stopped", lifecycleNames(t, logs.String(), "lifecycle stopped"), []string{"talk", "knowledge", "mcp", "plugin_connector", "resilience_dispatcher", "telemetry", "sqlite"})
	if started := lifecycleNames(t, logs.String(), "lifecycle started"); len(started) != 0 {
		t.Fatalf("lifecycle started = %v, want none", started)
	}
}

const compositionKnowledgePersonaYAML = `agents:
  definitions:
    - id: lobby
      description: front desk
      instructions: "Help visitors."
      audience: public
      knowledge: [faq]
`

func TestCompositionServerWithKnowledgeDiscoversModuleContracts(t *testing.T) {
	restoreDefaultLogger(t)
	t.Setenv("AURA_TEST_MODEL_KEY", "test-key")
	result := loadCompositionConfig(t, writeCompositionConfig(t, compositionModelsYAML, compositionKnowledgePersonaYAML))
	logs := &syncBuffer{}

	b := newBuild(serverCompositionOptions(result, logs))
	for _, step := range b.phases(t.Context()) {
		if err := step(); err != nil {
			if b.group != nil {
				_ = b.group.Stop(t.Context())
			}
			t.Fatalf("build phase: %v", err)
		}
	}
	app := &App{
		surface: SurfaceServer, group: b.group, builtin: b.builtin, serve: b.serve,
		logger: b.logger, db: b.db, turns: b.turns, result: b.result,
		runtime: b.runtime, interpreter: b.interpreter, models: b.models, knowledge: b.knowledge,
		probe: b.server.probe,
	}

	probeBuild := &build{opts: b.opts, cfg: b.cfg, group: b.group, server: b.server}
	probeMod, err := knowledge.New(t.Context(), &knowledge.ModuleDeps{
		Config: b.cfg.Knowledge, DBPath: b.cfg.Storage.Path + "/aura.db", Secrets: &knowledgeSecrets{cfg: b.cfg},
	})
	if err != nil {
		t.Fatalf("knowledge.New probe: %v", err)
	}
	t.Cleanup(func() { _ = probeMod.Close() })
	if err := probeBuild.registerModule("knowledge-probe", probeMod); err != nil {
		t.Fatalf("registerModule probe: %v", err)
	}
	if len(probeBuild.execOpts) != 1 {
		t.Fatalf("registerModule execOpts = %d, want 1 (ContextProvider)", len(probeBuild.execOpts))
	}

	output, err := app.builtin.Execute(t.Context(), &harness.BuiltinToolRequest{
		RequestID: "call-kb", TurnID: "turn-1", SessionID: "sess-kb", PrincipalID: principal.OwnerID,
		PrincipalClass: principal.ClassOwner, AgentID: "lobby", ToolName: "kb_search", ToolVersion: "v1",
		Arguments: json.RawMessage(`{"query":"refunds"}`), Trust: "derived_untrusted",
		Deadline: time.Now().Add(time.Minute), IdempotencyKey: "kb/owner",
		Knowledge: []string{"faq"},
	})
	if err != nil {
		t.Fatalf("kb_search via discovered ToolProvider failed: %v", err)
	}
	var searchOut knowledge.SearchOutput
	if err := json.Unmarshal(output.Output, &searchOut); err != nil {
		t.Fatalf("decode kb_search output %s: %v", output.Output, err)
	}

	checkIDs := map[string]bool{}
	for i := range b.server.checks {
		checkIDs[b.server.checks[i].ID] = true
	}
	if !checkIDs[knowledge.ComponentKnowledge] || !checkIDs[knowledge.ComponentKnowledgeEmbedding] {
		t.Fatalf("discovered server health checks = %v, want %q and %q", checkIDs, knowledge.ComponentKnowledge, knowledge.ComponentKnowledgeEmbedding)
	}

	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	ran := make(chan error, 1)
	go func() { ran <- app.Run(ctx) }()
	probeAddr := awaitBoundAddr(t, app.probe)
	waitForProbe(t, probeAddr, "/livez")

	response, err := probeGet(ctx, probeAddr, "/readyz")
	if err != nil {
		t.Fatalf("GET /readyz: %v", err)
	}
	_ = response.Body.Close()

	cancel()
	select {
	case err := <-ran:
		if err != nil {
			t.Fatalf("Run after cancel = %v, want nil", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
	if err := app.Close(t.Context()); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestCompositionServerWithKnowledgeVectorsStopsLoaderBeforePools(t *testing.T) {
	restoreDefaultLogger(t)
	t.Setenv("AURA_TEST_MODEL_KEY", "test-key")
	extra := compositionKnowledgePersonaYAML + `knowledge:
  embedding:
    base_url: https://api.example.com/v1
    model: embed-v1
    dimensions: 4
`
	result := loadCompositionConfig(t, writeCompositionConfig(t, compositionModelsYAML, extra))
	logs := &syncBuffer{}
	app := buildApp(t, serverCompositionOptions(result, logs))

	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	ran := make(chan error, 1)
	go func() { ran <- app.Run(ctx) }()
	probeAddr := awaitBoundAddr(t, app.probe)
	waitForProbe(t, probeAddr, "/livez")
	cancel()
	select {
	case err := <-ran:
		if err != nil {
			t.Fatalf("Run after cancel = %v, want nil", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
	if err := app.Close(t.Context()); err != nil {
		t.Fatalf("Close: %v", err)
	}
	stopped := lifecycleNames(t, logs.String(), "lifecycle stopped")
	vectorsIdx := slices.Index(stopped, "knowledge_vectors")
	poolsIdx := slices.Index(stopped, "knowledge")
	if vectorsIdx < 0 || poolsIdx < 0 || vectorsIdx >= poolsIdx {
		t.Fatalf("stopped order = %v, want knowledge_vectors before knowledge", stopped)
	}
}

func TestCompositionCloseWithoutRunClosesKnowledgePools(t *testing.T) {
	restoreDefaultLogger(t)
	t.Setenv("AURA_TEST_MODEL_KEY", "test-key")
	result := loadCompositionConfig(t, writeCompositionConfig(t, compositionModelsYAML, compositionKnowledgePersonaYAML))
	logs := &syncBuffer{}
	app := buildApp(t, serverCompositionOptions(result, logs))
	if err := app.Close(t.Context()); err != nil {
		t.Fatalf("Close without Run: %v", err)
	}
	stopped := lifecycleNames(t, logs.String(), "lifecycle stopped")
	if !slices.Contains(stopped, "knowledge") {
		t.Fatalf("stopped = %v, want knowledge defer to close pools even without Run", stopped)
	}
}

func TestMCPCloseWithoutRunClosesSubprocesses(t *testing.T) {
	restoreDefaultLogger(t)
	t.Setenv("AURA_TEST_MODEL_KEY", "test-key")
	extra := "mcp:\n  servers:\n    - name: docs\n      transport: stdio\n      command: /usr/local/bin/docs-mcp\n"
	result := loadCompositionConfig(t, writeCompositionConfig(t, compositionModelsYAML, extra))
	logs := &syncBuffer{}
	app := buildApp(t, serverCompositionOptions(result, logs))
	if err := app.Close(t.Context()); err != nil {
		t.Fatalf("Close without Run: %v", err)
	}
	stopped := lifecycleNames(t, logs.String(), "lifecycle stopped")
	if !slices.Contains(stopped, "mcp") {
		t.Fatalf("stopped = %v, want mcp defer to close subprocesses even without Run", stopped)
	}
}

func TestCompositionChatWithToolsAndNoEnabledCapabilities(t *testing.T) {
	restoreDefaultLogger(t)
	t.Setenv("AURA_TEST_MODEL_KEY", "test-key")
	result := loadCompositionConfig(t, writeChatCompositionConfig(t, "tools: {}\n"))
	app := buildApp(t, chatCompositionOptions(result, &syncBuffer{}))
	if err := app.Run(t.Context()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if err := app.Close(t.Context()); err != nil {
		t.Fatalf("Close: %v", err)
	}
}
