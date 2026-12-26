package app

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

	appconfig "github.com/anggasct/aura/internal/app/config"
	personaeval "github.com/anggasct/aura/internal/modules/eval/persona"
	"github.com/anggasct/aura/internal/modules/workflow"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/capability/capabilitytest"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/llm"
	auramodel "github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	"github.com/anggasct/aura/internal/platform/turn/harness"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/spf13/cobra"
)

func TestConfigCheckWarnsForEmptyToolsWithoutToolsPolicy(t *testing.T) {
	yamlContent := `version: 1
agents:
  definitions:
    - id: legacy_helper
      description: Legacy custom persona
      instructions: Be helpful.
`
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(cfgPath, []byte(yamlContent), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	var out, errOut bytes.Buffer
	cmd := &cobra.Command{Use: "check"}
	cmd.SetContext(t.Context())
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	if err := ConfigCheck(cmd, &GlobalFlags{ConfigPath: cfgPath}); err != nil {
		t.Fatalf("ConfigCheck: %v", err)
	}
	if !strings.Contains(out.String(), "config ok: config.yaml\n") {
		t.Fatalf("ConfigCheck stdout = %q, want config ok", out.String())
	}
	if !strings.Contains(errOut.String(), "legacy_helper") || !strings.Contains(errOut.String(), "tools_policy") {
		t.Fatalf("ConfigCheck stderr = %q, want warning naming legacy_helper and tools_policy", errOut.String())
	}

	jsonOut, err := execute(t, "config", "check", "--config", cfgPath, "--json")
	if err != nil {
		t.Fatalf("config check --json: %v", err)
	}
	var payload struct {
		OK       bool                                  `json:"ok"`
		File     string                                `json:"file"`
		Warnings []appconfig.PersonaToolsPolicyWarning `json:"warnings"`
	}
	if err := json.Unmarshal([]byte(jsonOut), &payload); err != nil {
		t.Fatalf("unmarshal json %q: %v", jsonOut, err)
	}
	if !payload.OK || len(payload.Warnings) != 1 || payload.Warnings[0].PersonaID != "legacy_helper" || payload.Warnings[0].Inferred != auraagent.ToolsPolicyAll {
		t.Fatalf("payload = %+v, want warning for legacy_helper inferred=all", payload)
	}
}

func TestToolsPolicyNoneAndEmptyListedEnforcedAcrossChatWorkerWorkflowAndEval(t *testing.T) {
	t.Parallel()

	known := []string{"read_file", "write_file", "exec", "web_search", tools.KBSearchToolName, tools.KBReadToolName, "plugin_weather_forecast"}
	catalog := []tools.Definition{
		{Name: "read_file", Version: tools.Version},
		{Name: "write_file", Version: tools.Version, Effectful: true, StateChanging: true},
		{Name: "exec", Version: tools.Version, RequiresApproval: true, Effectful: true},
		{Name: "web_search", Version: tools.Version, ExternalSink: true},
		{Name: tools.KBSearchToolName, Version: tools.Version},
		{Name: tools.KBReadToolName, Version: tools.Version},
		{Name: "plugin_weather_forecast", Version: tools.Version, Plugin: &tools.PluginRef{ID: "weather"}},
	}

	overrides := []auraagent.Persona{
		{ID: "none_p", Description: "none", Instructions: "No tools.", ToolsPolicy: auraagent.ToolsPolicyNone},
		{ID: "empty_listed_p", Description: "empty listed", Instructions: "Empty listed.", ToolsPolicy: auraagent.ToolsPolicyListed, Tools: []string{}},
		{ID: "none_with_kb_and_plugin", Description: "none with kb and plugin", Instructions: "No tools.", ToolsPolicy: auraagent.ToolsPolicyNone, Plugins: []string{"weather"}, Knowledge: []string{"support"}},
	}
	registry, err := auraagent.Build(overrides, known, catalog, nil, "en")
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	dbPath := filepath.Join(t.TempDir(), "aura.db")
	sqlitetest.Seed(t, dbPath, Schemas()...)
	db, err := sqlite.Open(t.Context(), dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	journal, err := effect.NewJournal(db, effect.Options{Turns: turnstore.NewTurnStore(db)})
	if err != nil {
		t.Fatalf("NewJournal: %v", err)
	}
	effects, err := effect.NewExecutor(journal)
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}
	broker, err := toolbroker.New(&toolbroker.Options{
		HostCapabilities: capabilitytest.Host(t),
		Effects:          effects,
		Access:           auraagent.NewAccessPolicy(registry, nil, nil),
		ApprovalDecider:  func(context.Context, *toolbroker.ApprovalPrompt) (bool, error) { return true, nil },
	})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	for i := range catalog {
		d := &catalog[i]
		defCopy := *d
		defCopy.Schema = json.RawMessage(`{"type":"object"}`)
		defCopy.Validator = func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil }
		rule := approval.Rule{ToolName: d.Name, ToolVersion: d.Version, RequiresApproval: d.RequiresApproval}
		if err := broker.RegisterTool(&defCopy, func(context.Context, *toolbroker.ToolRequest, approval.Constraints) (toolbroker.ToolResult, error) {
			return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: json.RawMessage(`{"ok":true}`)}, nil
		}, &rule); err != nil {
			t.Fatalf("register %s: %v", d.Name, err)
		}
	}
	builtin, err := harness.NewBrokerExecutor(broker, capabilitytest.Host(t))
	if err != nil {
		t.Fatalf("NewBrokerExecutor: %v", err)
	}

	wfRunner, err := workflow.NewToolStepRunner(&workflow.ToolStepRunnerDeps{
		Broker:   broker,
		Sessions: turnstore.NewSessionService(db),
		Registry: registry,
		Runs:     mustWorkflowStore(t, db),
		Logger:   slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("NewToolStepRunner: %v", err)
	}

	for _, agentID := range []string{"none_p", "empty_listed_p", "none_with_kb_and_plugin"} {
		t.Run(agentID, func(t *testing.T) {
			def, ok := registry.Lookup(agentID)
			if !ok {
				t.Fatalf("missing %s", agentID)
			}

			capOut, err := capturePersonaTurn(t.Context(), &def, principal.ClassOwner)
			if err != nil {
				t.Fatalf("capturePersonaTurn: %v", err)
			}
			if len(capOut.Tools) != 0 {
				t.Fatalf("chat capture offered tools %v, want none", capOut.Tools)
			}

			workerResolver := childAgentToolResolver{registry: registry, broker: broker}
			workerTools, workerOK := workerResolver.EffectiveOwnerTools(agentID)
			if !workerOK || len(workerTools) != 0 {
				t.Fatalf("EffectiveOwnerTools(%s) = (%v, %t), want ([], true)", agentID, workerTools, workerOK)
			}

			if def.StepToolAllowed(principal.ClassOwner, &catalog[0]) || def.StepToolAllowed(principal.ClassOwner, &catalog[2]) {
				t.Fatalf("StepToolAllowed permitted tool for %s", agentID)
			}

			sessions := turnstore.NewSessionService(db)
			sessID := "sess-" + agentID
			now := time.Now().UTC()
			if err := sessions.Create(t.Context(), &turn.Session{
				ID:        sessID,
				OwnerID:   principal.OwnerID,
				AgentID:   agentID,
				CreatedAt: now,
				UpdatedAt: now,
			}); err != nil {
				t.Fatalf("Create session: %v", err)
			}
			modelLog := &agentModelLog{}
			script := &agentScriptModel{
				steps: []agentScriptStep{
					{call: &llm.FunctionCall{Name: "read_file", Args: map[string]any{"path": "secret.txt"}}},
					{text: "done"},
				},
				arrive: modelLog.arrive,
			}
			exec, err := harness.NewExecutor(
				"aura", "primary", auramodel.Set{"primary": script}, sessions, builtin, nil, slog.New(slog.DiscardHandler),
				harness.WithAgentResolver(registry, func(string) (string, error) { return "primary", nil }),
				harness.WithBuiltinToolExecutor(builtin),
			)
			if err != nil {
				t.Fatalf("harness.NewExecutor: %v", err)
			}
			turnReq := &turn.TurnRequest{
				TurnID:         "turn-" + agentID,
				SessionID:      sessID,
				IdempotencyKey: "idem-" + agentID,
				PrincipalID:    principal.OwnerID,
				PrincipalClass: principal.ClassOwner,
				Origin:         turn.OriginApp,
				AgentID:        agentID,
				Knowledge:      def.KnowledgeFor(principal.ClassOwner),
				Parts:          []runtimeingress.InputPart{{Text: "read secret.txt"}},
				Deadline:       time.Now().Add(time.Minute),
			}
			for _, runErr := range exec.Execute(t.Context(), turnReq) {
				if runErr != nil {
					t.Fatalf("chat Execute: %v", runErr)
				}
			}
			reqs := modelLog.seen()
			if len(reqs) < 2 || len(reqs[0].Tools) != 0 {
				t.Fatalf("chat model requests = %+v, want >=2 requests with 0 offered tools", reqs)
			}
			if len(reqs[1].Results) == 0 || !strings.Contains(reqs[1].Results[0], `{"error":"tool \"read_file\" not found"}`) {
				t.Fatalf("forged chat tool call result = %v, want generic tool not found error", reqs[1].Results)
			}

			_, brokerErr := broker.Execute(t.Context(), &toolbroker.ToolRequest{
				RequestID:      "req-broker-" + agentID,
				TurnID:         "turn-broker-" + agentID,
				SessionID:      sessID,
				PrincipalID:    principal.OwnerID,
				PrincipalClass: principal.ClassOwner,
				AgentID:        agentID,
				ToolName:       "read_file",
				ToolVersion:    tools.Version,
				Arguments:      json.RawMessage(`{"path":"secret.txt"}`),
				Trust:          approval.TrustOwnerInput,
				Deadline:       time.Now().Add(time.Minute),
				IdempotencyKey: "idem-broker-" + agentID,
				EventSequence:  1,
			})
			if !fault.HasCode(brokerErr, toolbroker.ResultToolTierDenied) {
				t.Fatalf("forged broker call err = %v, want %s", brokerErr, toolbroker.ResultToolTierDenied)
			}
			for _, extraTool := range []string{tools.KBSearchToolName, "plugin_weather_forecast"} {
				_, extraErr := broker.Execute(t.Context(), &toolbroker.ToolRequest{
					RequestID:      "req-broker-" + agentID + "-" + extraTool,
					TurnID:         "turn-broker-" + agentID,
					SessionID:      sessID,
					PrincipalID:    principal.OwnerID,
					PrincipalClass: principal.ClassOwner,
					AgentID:        agentID,
					ToolName:       extraTool,
					ToolVersion:    tools.Version,
					Arguments:      json.RawMessage(`{}`),
					Trust:          approval.TrustOwnerInput,
					Deadline:       time.Now().Add(time.Minute),
					IdempotencyKey: "idem-broker-" + agentID + "-" + extraTool,
					EventSequence:  2,
				})
				if !fault.HasCode(extraErr, toolbroker.ResultToolTierDenied) {
					t.Fatalf("forged broker %s call err = %v, want %s", extraTool, extraErr, toolbroker.ResultToolTierDenied)
				}
			}

			wfCall := ownerStepCall("wf-run-"+agentID, "step-1", 0)
			wfCall.Origin.AgentID = agentID
			wfCtx := stepContextFor(t, db, wfCall)
			if _, wfErr := wfRunner.Invoke(wfCtx, "read_file", json.RawMessage(`{"path":"secret.txt"}`)); wfErr == nil || !fault.HasCode(wfErr, workflow.ErrorCodeCapabilityExceeded) {
				t.Fatalf("workflow forged tool call err = %v, want %s", wfErr, workflow.ErrorCodeCapabilityExceeded)
			}

			evalCases := []personaeval.Case{{
				Name:  "owner exposes zero tools",
				Kind:  personaeval.KindToolExposure,
				Class: principal.ClassOwner,
				Want:  []string{},
			}}
			report, err := personaeval.RunWithCatalog(t.Context(), &def, evalCases, capturePersonaTurn, catalog)
			if err != nil {
				t.Fatalf("RunWithCatalog: %v", err)
			}
			if !report.Passed() {
				t.Fatalf("eval report failed for %s: %+v", agentID, report.FailedCases)
			}
		})
	}
}
