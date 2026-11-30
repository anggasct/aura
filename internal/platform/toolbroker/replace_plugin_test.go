package toolbroker

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/capability/capabilitytest"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/tools"
)

func makePluginReg(pluginID, toolName string) ToolRegistration {
	return ToolRegistration{
		Definition: tools.Definition{
			Name:    toolName,
			Version: "v1",
			Schema:  json.RawMessage(`{"type":"object"}`),
			Plugin:  &tools.PluginRef{ID: pluginID, Description: "test tool"},
			Validator: func(raw json.RawMessage) (json.RawMessage, error) {
				return raw, nil
			},
		},
		Adapter: func(context.Context, *ToolRequest, approval.Constraints) (ToolResult, error) {
			return ToolResult{Output: json.RawMessage(`{"ok":true}`)}, nil
		},
		Rule: approval.Rule{
			ToolName:     toolName,
			ToolVersion:  "v1",
			AllowedTrust: []approval.TrustLabel{approval.TrustOwnerInput},
			Constraints:  approval.Constraints{MaxOutputBytes: 4096, Timeout: time.Second},
		},
	}
}

func TestReplacePluginToolsAtomicAndRollbackSafe(t *testing.T) {
	broker, err := New(&Options{HostCapabilities: capabilitytest.Host(t)})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if got := broker.CatalogVersion(); got != 0 {
		t.Fatalf("initial CatalogVersion = %d, want 0", got)
	}

	regA := makePluginReg("alpha", "plugin_alpha_one")
	regB := makePluginReg("beta", "plugin_beta_one")
	if err := broker.ReplacePluginTools("alpha", []ToolRegistration{regA}); err != nil {
		t.Fatalf("ReplacePluginTools(alpha): %v", err)
	}
	if err := broker.ReplacePluginTools("beta", []ToolRegistration{regB}); err != nil {
		t.Fatalf("ReplacePluginTools(beta): %v", err)
	}
	vBefore := broker.CatalogVersion()
	if vBefore != 2 {
		t.Fatalf("CatalogVersion = %d, want 2", vBefore)
	}

	badPlugin := makePluginReg("other", "plugin_other_x")
	if err := broker.ReplacePluginTools("alpha", []ToolRegistration{badPlugin}); !fault.HasCode(err, ResultInvalidArgument) {
		t.Fatalf("ReplacePluginTools(mismatched plugin) = %v, want invalid_argument", err)
	}
	if broker.CatalogVersion() != vBefore {
		t.Fatalf("CatalogVersion bumped on failed ReplacePluginTools: got %d want %d", broker.CatalogVersion(), vBefore)
	}
	if _, ok := broker.Definition("plugin_alpha_one", "v1"); !ok {
		t.Fatal("failed ReplacePluginTools removed existing alpha tool")
	}

	badRule := makePluginReg("alpha", "plugin_alpha_two")
	badRule.Rule.Constraints.MaxOutputBytes = -1
	if err := broker.ReplacePluginTools("alpha", []ToolRegistration{badRule}); err == nil {
		t.Fatal("ReplacePluginTools(invalid rule) succeeded, want error")
	}
	if broker.CatalogVersion() != vBefore {
		t.Fatalf("CatalogVersion bumped on invalid rule: got %d want %d", broker.CatalogVersion(), vBefore)
	}
	if _, ok := broker.Definition("plugin_alpha_one", "v1"); !ok {
		t.Fatal("invalid rule ReplacePluginTools mutated alpha tools")
	}

	regA2 := makePluginReg("alpha", "plugin_alpha_two")
	if err := broker.ReplacePluginTools("alpha", []ToolRegistration{regA2}); err != nil {
		t.Fatalf("ReplacePluginTools(alpha upgrade): %v", err)
	}
	if broker.CatalogVersion() != vBefore+1 {
		t.Fatalf("CatalogVersion = %d, want %d", broker.CatalogVersion(), vBefore+1)
	}
	if _, ok := broker.Definition("plugin_alpha_one", "v1"); ok {
		t.Fatal("old alpha tool still registered after replacement")
	}
	if _, ok := broker.Definition("plugin_alpha_two", "v1"); !ok {
		t.Fatal("new alpha tool missing after replacement")
	}
	if _, ok := broker.Definition("plugin_beta_one", "v1"); !ok {
		t.Fatal("unrelated beta tool affected by alpha replacement")
	}

	if err := broker.ReplacePluginTools("alpha", nil); err != nil {
		t.Fatalf("ReplacePluginTools(alpha remove): %v", err)
	}
	if _, ok := broker.Definition("plugin_alpha_two", "v1"); ok {
		t.Fatal("alpha tool still present after remove")
	}
	if _, ok := broker.Definition("plugin_beta_one", "v1"); !ok {
		t.Fatal("beta tool missing after alpha remove")
	}
}

func TestReplacePluginToolsRejectsBuiltinAndCrossPluginCollisions(t *testing.T) {
	broker, err := New(&Options{HostCapabilities: capabilitytest.Host(t)})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	builtinDef := tools.Definition{
		Name:    "read_file",
		Version: "v1",
		Schema:  json.RawMessage(`{"type":"object"}`),
		Validator: func(raw json.RawMessage) (json.RawMessage, error) {
			return raw, nil
		},
	}
	builtinRule := approval.Rule{
		ToolName:     "read_file",
		ToolVersion:  "v1",
		AllowedTrust: []approval.TrustLabel{approval.TrustOwnerInput},
		Constraints:  approval.Constraints{MaxOutputBytes: 4096, Timeout: time.Second},
	}
	if err := broker.RegisterTool(&builtinDef, func(context.Context, *ToolRequest, approval.Constraints) (ToolResult, error) {
		return ToolResult{Output: json.RawMessage(`{"builtin":true}`)}, nil
	}, &builtinRule); err != nil {
		t.Fatalf("RegisterTool(builtin): %v", err)
	}
	if err := broker.ReplacePluginTools("beta", []ToolRegistration{makePluginReg("beta", "plugin_beta_shared")}); err != nil {
		t.Fatalf("ReplacePluginTools(beta): %v", err)
	}
	if err := broker.ReplacePluginTools("alpha", []ToolRegistration{makePluginReg("alpha", "plugin_alpha_orig")}); err != nil {
		t.Fatalf("ReplacePluginTools(alpha): %v", err)
	}
	vBefore := broker.CatalogVersion()

	builtinCollision := makePluginReg("alpha", "read_file")
	if err := broker.ReplacePluginTools("alpha", []ToolRegistration{builtinCollision}); !fault.HasCode(err, ResultInvalidArgument) {
		t.Fatalf("ReplacePluginTools(builtin collision) = %v, want invalid_argument", err)
	}
	if broker.CatalogVersion() != vBefore {
		t.Fatalf("CatalogVersion bumped on builtin collision: got %d want %d", broker.CatalogVersion(), vBefore)
	}
	if got, ok := broker.Definition("read_file", "v1"); !ok || got.Plugin != nil {
		t.Fatalf("builtin read_file was mutated: found=%v plugin=%v", ok, got.Plugin)
	}
	if _, ok := broker.Definition("plugin_alpha_orig", "v1"); !ok {
		t.Fatal("existing alpha tool removed on builtin collision refusal")
	}

	crossCollision := makePluginReg("alpha", "plugin_beta_shared")
	if err := broker.ReplacePluginTools("alpha", []ToolRegistration{crossCollision}); !fault.HasCode(err, ResultInvalidArgument) {
		t.Fatalf("ReplacePluginTools(cross-plugin collision) = %v, want invalid_argument", err)
	}
	if broker.CatalogVersion() != vBefore {
		t.Fatalf("CatalogVersion bumped on cross-plugin collision: got %d want %d", broker.CatalogVersion(), vBefore)
	}
	if got, ok := broker.Definition("plugin_beta_shared", "v1"); !ok || got.Plugin == nil || got.Plugin.ID != "beta" {
		t.Fatalf("beta tool was mutated: found=%v plugin=%+v", ok, got.Plugin)
	}
	if _, ok := broker.Definition("plugin_alpha_orig", "v1"); !ok {
		t.Fatal("existing alpha tool removed on cross-plugin collision refusal")
	}
}

func TestReplacePluginToolsConcurrentChurn(t *testing.T) {
	broker, err := New(&Options{HostCapabilities: capabilitytest.Host(t)})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	reg1 := makePluginReg("churn", "plugin_churn_a")
	reg2 := makePluginReg("churn", "plugin_churn_b")

	var wg sync.WaitGroup
	stop := make(chan struct{})
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
					_ = broker.CatalogVersion()
					_ = broker.Definitions()
				}
			}
		}()
	}

	for range 40 {
		if err := broker.ReplacePluginTools("churn", []ToolRegistration{reg1}); err != nil {
			t.Fatalf("ReplacePluginTools(reg1): %v", err)
		}
		if err := broker.ReplacePluginTools("churn", []ToolRegistration{reg2}); err != nil {
			t.Fatalf("ReplacePluginTools(reg2): %v", err)
		}
		if err := broker.ReplacePluginTools("churn", nil); err != nil {
			t.Fatalf("ReplacePluginTools(nil): %v", err)
		}
	}
	close(stop)
	wg.Wait()
}
