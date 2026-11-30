//go:build linux

package app

import (
	"context"
	"encoding/json"
	"log/slog"
	"testing"
	"time"

	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/modules/codemode"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/telemetry"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	"go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestCodeModeToolResolverMultiAudienceAndOperations(t *testing.T) {
	cfg := appconfig.Default()
	cfg.Memory.Enabled = true
	cfg.Profile.Enabled = false

	known := append(definitionNames(), "aura_memory_search", "aura_profile_accept")
	catalog := append(appconfig.BuiltinToolDefinitions(),
		tools.Definition{Name: "aura_memory_search", Version: tools.Version, Operation: "memory.search", Risk: tools.RiskRead},
		tools.Definition{Name: "aura_profile_accept", Version: tools.Version, Operation: "profile.accept"},
	)

	reg, err := auraagent.BuildWithMCP([]auraagent.Persona{
		{
			ID:           "owner-agent",
			Description:  "Owner test agent",
			Instructions: "You help the owner.",
			Audience:     auraagent.AudienceOwner,
			Tools:        []string{"read_file", "code_mode_run", "mcp_docs_search", "aura_memory_search", "aura_profile_accept"},
			Plugins:      []string{"gmail"},
			Knowledge:    []string{"handbook"},
		},
		{
			ID:           "trusted-agent",
			Description:  "Trusted test agent",
			Instructions: "You help trusted users.",
			Audience:     auraagent.AudienceTrusted,
			Tools:        []string{"read_file", "code_mode_run"},
		},
		{
			ID:           "public-agent",
			Description:  "Public test agent",
			Instructions: "You help public users.",
			Audience:     auraagent.AudiencePublic,
			Tools:        []string{"read_file", "code_mode_run"},
		},
	}, known, catalog, []string{"docs", "other"}, nil, "")
	if err != nil {
		t.Fatalf("BuildWithMCP: %v", err)
	}

	resolver := newCodeModeToolResolver(&cfg, reg)

	readFileDef := &tools.Definition{Name: "read_file", Version: tools.Version}
	writeFileDef := &tools.Definition{Name: "write_file", Version: tools.Version}
	gmailDef := &tools.Definition{Name: "plugin_gmail_list", Version: tools.Version, Plugin: &tools.PluginRef{ID: "gmail"}}
	otherPluginDef := &tools.Definition{Name: "plugin_github_list", Version: tools.Version, Plugin: &tools.PluginRef{ID: "github"}}
	mcpDef := &tools.Definition{Name: "mcp_docs_search", Version: tools.Version, Server: "docs"}
	otherMCPDef := &tools.Definition{Name: "mcp_other_search", Version: tools.Version, Server: "other"}
	kbDef := &tools.Definition{Name: "kb_search", Version: tools.Version}
	emailDef := &tools.Definition{Name: "email_send", Version: tools.Version, Channel: principal.ChannelEmail}

	if !resolver.AllowsTool("owner-agent", principal.ClassOwner, readFileDef) {
		t.Error("expected owner-agent to allow read_file")
	}
	if resolver.AllowsTool("owner-agent", principal.ClassOwner, writeFileDef) {
		t.Error("expected owner-agent to deny unlisted write_file")
	}
	if !resolver.AllowsTool("owner-agent", principal.ClassOwner, gmailDef) {
		t.Error("expected owner-agent to allow listed plugin gmail")
	}
	if resolver.AllowsTool("owner-agent", principal.ClassOwner, otherPluginDef) {
		t.Error("expected owner-agent to deny unlisted plugin github")
	}
	if !resolver.AllowsTool("owner-agent", principal.ClassOwner, mcpDef) {
		t.Error("expected owner-agent to allow listed MCP tool")
	}
	if resolver.AllowsTool("owner-agent", principal.ClassOwner, otherMCPDef) {
		t.Error("expected owner-agent to deny unlisted MCP tool")
	}
	if !resolver.AllowsTool("owner-agent", principal.ClassOwner, kbDef) {
		t.Error("expected owner-agent with knowledge scope to allow kb_search")
	}
	if resolver.AllowsTool("owner-agent", principal.ClassOwner, emailDef) {
		t.Error("expected owner-agent to deny channel tool email_send")
	}

	if !resolver.AllowsTool("trusted-agent", principal.ClassOwner, readFileDef) {
		t.Error("expected owner turn on trusted-agent to allow read_file")
	}
	if !resolver.AllowsTool("public-agent", principal.ClassOwner, readFileDef) {
		t.Error("expected owner turn on public-agent to allow read_file")
	}
	if resolver.AllowsTool("trusted-agent", principal.ClassOwner, kbDef) {
		t.Error("expected trusted-agent without knowledge scope to deny kb_search")
	}
	if resolver.AllowsTool("owner-agent", principal.ClassTrusted, readFileDef) {
		t.Error("expected non-owner ClassTrusted to be denied")
	}
	if resolver.AllowsTool("owner-agent", principal.ClassPublic, readFileDef) {
		t.Error("expected non-owner ClassPublic to be denied")
	}

	if !resolver.AllowsReadOperation("owner-agent", "aura_memory_search") {
		t.Error("expected owner-agent to allow enabled read operation aura_memory_search")
	}
	if resolver.AllowsReadOperation("owner-agent", "aura_profile_accept") {
		t.Error("expected owner-agent to deny disabled group operation aura_profile_accept")
	}
	if resolver.AllowsReadOperation("trusted-agent", "aura_memory_search") {
		t.Error("expected trusted-agent (non-owner audience) to deny operation tool")
	}
	if resolver.AllowsReadOperation("owner-agent", "aura_memory_forget") {
		t.Error("expected unlisted operation tool to be denied")
	}
}

func TestCodeModeWiringRuleBoundsTelemetryAndAdmission(t *testing.T) {
	cfg := appconfig.Default()
	cfg.CodeMode.MaxTimeout = configkit.Duration(3 * time.Minute)
	cfg.CodeMode.MaxOutputBytes = 131072

	reader := metric.NewManualReader()
	mp := metric.NewMeterProvider(metric.WithReader(reader))
	recorder, err := telemetry.NewCodeModeRecorder(mp)
	if err != nil {
		t.Fatalf("NewCodeModeRecorder: %v", err)
	}
	obs := &codeModeObserver{recorder: recorder}
	obs.RecordRun("ok", false, 0.25, 2)
	obs.RecordInnerCall("ok")
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if len(rm.ScopeMetrics) == 0 {
		t.Fatal("expected recorded code mode metrics")
	}

	pyResolver := &codeModePythonResolver{}
	bin, _, err := pyResolver.ResolvePython()
	if err != nil || bin == "" {
		t.Fatalf("ResolvePython() = (%q, %v), want python3 path", bin, err)
	}

	broker, err := toolbroker.New(&toolbroker.Options{
		HostCapabilities: []string{"exec-linux"},
	})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	mod, err := codemode.New(&codemode.Deps{
		Config:           cfg.CodeMode,
		Broker:           broker,
		HostCapabilities: []string{"exec-linux"},
		PythonResolver:   pyResolver,
		RunRoot:          t.TempDir(),
		Observer:         obs,
		Logger:           slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("codemode.New: %v", err)
	}
	if err := broker.RegisterProvider(mod); err != nil {
		t.Fatalf("RegisterProvider: %v", err)
	}

	policy := broker.Policy()
	rule, ok := policy.Rules[codemode.ToolName]
	if !ok {
		t.Fatalf("missing policy rule for %s", codemode.ToolName)
	}
	if rule.Constraints.Timeout < 5*time.Minute {
		t.Errorf("rule Timeout = %v, want >= 5m", rule.Constraints.Timeout)
	}
	if rule.Constraints.MaxOutputBytes < 131072 {
		t.Errorf("rule MaxOutputBytes = %d, want >= 131072", rule.Constraints.MaxOutputBytes)
	}

	rawArgs := json.RawMessage(`{"script":"aura.output(1)"}`)
	for _, tc := range []struct {
		name   string
		class  principal.Class
		origin turn.Origin
	}{
		{name: "trusted_principal", class: principal.ClassTrusted, origin: turn.OriginTerminal},
		{name: "public_principal", class: principal.ClassPublic, origin: turn.OriginTerminal},
		{name: "child_origin", class: principal.ClassOwner, origin: turn.OriginChild},
		{name: "workflow_origin", class: principal.ClassOwner, origin: turn.OriginWorkflow},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, execErr := broker.Execute(context.Background(), &toolbroker.ToolRequest{
				RequestID:      "req-" + tc.name,
				TurnID:         "turn-1",
				SessionID:      "sess-1",
				PrincipalID:    "user-1",
				PrincipalClass: tc.class,
				AgentID:        "main",
				Origin:         tc.origin,
				ToolName:       codemode.ToolName,
				ToolVersion:    tools.Version,
				Arguments:      rawArgs,
				Capabilities:   []string{"exec-linux"},
				Trust:          approval.TrustDerivedUntrusted,
				IdempotencyKey: "idem-" + tc.name,
			})
			if !fault.HasCode(execErr, toolbroker.ResultToolTierDenied) {
				t.Fatalf("Execute(%s) err = %v, want tool_tier_denied", tc.name, execErr)
			}
		})
	}
}
