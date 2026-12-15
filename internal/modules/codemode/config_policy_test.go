package codemode

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
)

type stubToolResolver struct {
	allowedTools map[string]bool
	allowedOps   map[string]bool
}

func (r stubToolResolver) AllowsTool(_ string, _ principal.Class, def *tools.Definition) bool {
	return r.allowedTools[def.Name]
}

func (r stubToolResolver) AllowsReadOperation(_, toolName string) bool {
	return r.allowedOps[toolName]
}

func TestConfigDefaultAndValidation(t *testing.T) {
	if err := Default().Validate(); err != nil {
		t.Fatalf("Default().Validate() = %v", err)
	}
	if err := (&Config{}).Validate(); err != nil {
		t.Fatalf("disabled zero Config.Validate() = %v", err)
	}
	highCalls := Default()
	highCalls.MaxToolCalls = 100
	if err := highCalls.Validate(); err != nil {
		t.Fatalf("MaxToolCalls=100 Validate() = %v, want nil", err)
	}

	cases := map[string]func(*Config){
		"max timeout too low":   func(c *Config) { c.MaxTimeout = configkit.Duration(500 * time.Millisecond) },
		"max timeout too high":  func(c *Config) { c.MaxTimeout = configkit.Duration(10 * time.Minute) },
		"default > max timeout": func(c *Config) { c.DefaultTimeout = configkit.Duration(3 * time.Minute) },
		"script bytes too low":  func(c *Config) { c.MaxScriptBytes = 1024 },
		"tool calls too high":   func(c *Config) { c.MaxToolCalls = 101 },
		"batch > tool calls":    func(c *Config) { c.MaxToolCalls = 4; c.MaxBatchSize = 5 },
		"parallel > batch":      func(c *Config) { c.MaxBatchSize = 2; c.MaxParallelCalls = 3 },
		"inner req too low":     func(c *Config) { c.MaxInnerRequestBytes = 100 },
		"inner res too high":    func(c *Config) { c.MaxInnerResultBytes = 1 << 20 },
		"output bytes too low":  func(c *Config) { c.MaxOutputBytes = 100 },
		"concurrent too high":   func(c *Config) { c.MaxConcurrentRuns = 17 },
		"memory too low":        func(c *Config) { c.MemoryBytes = 16 << 20 },
		"processes too low":     func(c *Config) { c.MaxProcesses = 2 },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			cfg := Default()
			mutate(cfg)
			if err := cfg.Validate(); err == nil {
				t.Fatalf("expected validation error for %s", name)
			}
		})
	}
}

func TestToolRuleOverridesDefaultRuleCaps(t *testing.T) {
	ruleNil := ToolRule(nil)
	if ruleNil.Constraints.Timeout < 5*time.Minute {
		t.Fatalf("ToolRule(nil) Timeout = %v, want >= 5m", ruleNil.Constraints.Timeout)
	}
	if ruleNil.Constraints.MaxOutputBytes < 64*1024 {
		t.Fatalf("ToolRule(nil) MaxOutputBytes = %d, want >= 64KiB", ruleNil.Constraints.MaxOutputBytes)
	}

	custom := Default()
	custom.MaxTimeout = configkit.Duration(4 * time.Minute)
	custom.MaxOutputBytes = 256 * 1024
	ruleCustom := ToolRule(custom)
	if ruleCustom.Constraints.Timeout != 5*time.Minute {
		t.Fatalf("custom Timeout = %v, want 5m", ruleCustom.Constraints.Timeout)
	}
	if ruleCustom.Constraints.MaxOutputBytes != 256*1024 {
		t.Fatalf("custom MaxOutputBytes = %d, want 256KiB", ruleCustom.Constraints.MaxOutputBytes)
	}
}

func TestCodeModeOutputTaintsFailClosed(t *testing.T) {
	tainting := []string{
		"",
		"not json",
		`{}`,
		`{"tainted":"false"}`,
		`{"tainted":true}`,
	}
	for _, raw := range tainting {
		if !codeModeOutputTaints([]byte(raw)) {
			t.Errorf("codeModeOutputTaints(%q) = false, want true", raw)
		}
	}
	if codeModeOutputTaints([]byte(`{"ok":true,"tainted":false}`)) {
		t.Error("codeModeOutputTaints(tainted:false) = true, want false")
	}
}

func TestPhase1EligibilityAndOuterAdmissionGates(t *testing.T) {
	allCaps := []string{"exec-linux", "web"}
	resolver := stubToolResolver{
		allowedTools: map[string]bool{
			"read_file": true,
			"web_fetch": true,
		},
		allowedOps: map[string]bool{
			"aura_cron_list": true,
		},
	}

	if err := checkInnerToolEligibility(&tools.Definition{Name: "read_file"}, "main", principal.ClassOwner, allCaps, resolver); err != nil {
		t.Fatalf("read_file should be eligible: %v", err)
	}
	if err := checkInnerToolEligibility(&tools.Definition{Name: "aura_cron_list", Operation: "cron.list", Risk: tools.RiskRead}, "main", principal.ClassOwner, allCaps, resolver); err != nil {
		t.Fatalf("read op should be eligible: %v", err)
	}

	denied := map[string]tools.Definition{
		"recursive":         {Name: ToolName},
		"orchestration":     {Name: "spawn_child", Orchestration: true},
		"operation_search":  {Name: tools.OperationSearchToolName},
		"channel":           {Name: "email_send", Channel: principal.ChannelEmail},
		"effectful":         {Name: "write_file", Effectful: true},
		"state_changing":    {Name: "workflow_cancel", StateChanging: true},
		"requires_approval": {Name: "exec", RequiresApproval: true},
		"no_standing_grant": {Name: "skill_run_script", NoStandingGrant: true},
		"fresh_approval":    {Name: "danger", FreshApproval: true},
		"non_read_op":       {Name: "aura_cron_delete", Operation: "cron.delete", Risk: tools.RiskChange},
		"missing_cap":       {Name: "read_file", RequiredCapabilities: []string{"missing-cap"}},
		"persona_denied":    {Name: "other_read"},
		"op_persona_denied": {Name: "aura_other_list", Operation: "other.list", Risk: tools.RiskRead},
	}
	for name, def := range denied {
		t.Run(name, func(t *testing.T) {
			err := checkInnerToolEligibility(&def, "main", principal.ClassOwner, allCaps, resolver)
			if err == nil {
				t.Fatalf("expected denial for %s", name)
			}
			if name == "recursive" && !fault.HasCode(err, ErrorCodeRecursionDenied) {
				t.Errorf("recursive error = %v, want %q", err, ErrorCodeRecursionDenied)
			}
		})
	}

	disabledAdapter := NewAdapter(&Config{Enabled: false}, nil)
	if _, err := disabledAdapter.Execute(t.Context(), &toolbroker.ToolRequest{
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginTerminal,
		Arguments:      json.RawMessage(`{"script":"aura.output(1)"}`),
	}, approval.Constraints{}); !fault.HasCode(err, toolbroker.ResultCapabilityUnavailable) {
		t.Fatalf("disabled execute = %v, want capability_unavailable", err)
	}

	adapter := NewAdapter(Default(), nil)
	for _, tc := range []struct {
		name  string
		class principal.Class
		org   turn.Origin
	}{
		{"trusted principal", principal.ClassTrusted, turn.OriginTerminal},
		{"public principal", principal.ClassPublic, turn.OriginTerminal},
		{"child origin", principal.ClassOwner, turn.OriginChild},
		{"workflow origin", principal.ClassOwner, turn.OriginWorkflow},
		{"empty origin", principal.ClassOwner, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := adapter.Execute(t.Context(), &toolbroker.ToolRequest{
				PrincipalClass: tc.class,
				Origin:         tc.org,
				Arguments:      json.RawMessage(`{"script":"aura.output(1)"}`),
			}, approval.Constraints{})
			if !fault.HasCode(err, toolbroker.ResultToolTierDenied) {
				t.Fatalf("%s error = %v, want tool_tier_denied", tc.name, err)
			}
		})
	}

	_, err := adapter.Execute(withInCodeMode(t.Context()), &toolbroker.ToolRequest{
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginTerminal,
		Arguments:      json.RawMessage(`{"script":"aura.output(1)"}`),
	}, approval.Constraints{})
	if !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
		t.Fatalf("recursive outer execute = %v, want policy_denied", err)
	}

	badArgs := []string{
		`{}`,
		`{"script":""}`,
		`{"script":"ok","extra":1}`,
		`{"script":"ok","timeout_seconds":0}`,
		`{"script":"ok","timeout_seconds":999}`,
		`{"script":"` + strings.Repeat("a", defaultMaxScriptBytes+1) + `"}`,
	}
	for _, raw := range badArgs {
		if _, err := adapter.Execute(t.Context(), &toolbroker.ToolRequest{
			PrincipalClass: principal.ClassOwner,
			Origin:         turn.OriginTerminal,
			Arguments:      json.RawMessage(raw),
		}, approval.Constraints{}); !fault.HasCode(err, toolbroker.ResultInvalidArgument) {
			t.Errorf("bad args %q error = %v, want invalid_argument", raw[:min(40, len(raw))], err)
		}
	}
}

func TestToolDefinitionDocumentsBatchAndRunLimits(t *testing.T) {
	desc := ToolDefinition().Description
	for _, want := range []string{
		"1-8 calls per batch",
		"up to 4 run in parallel",
		"20 total tool calls per run",
		"code_mode.max_batch_size",
	} {
		if !strings.Contains(desc, want) {
			t.Errorf("ToolDefinition().Description missing %q: %s", want, desc)
		}
	}
}
