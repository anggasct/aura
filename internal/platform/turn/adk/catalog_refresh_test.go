package runtimeadk

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"testing"
	"time"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/capability/capabilitytest"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	auratools "github.com/anggasct/aura/internal/platform/tools"
)

func makeHotReloadPluginReg(pluginID, toolName, server string) toolbroker.ToolRegistration {
	return toolbroker.ToolRegistration{
		Definition: auratools.Definition{
			Name:    toolName,
			Version: "v1",
			Server:  server,
			Schema:  json.RawMessage(`{"type":"object"}`),
			Plugin:  &auratools.PluginRef{ID: pluginID, Description: "hot reloaded tool"},
			Validator: func(raw json.RawMessage) (json.RawMessage, error) {
				return raw, nil
			},
		},
		Adapter: func(context.Context, *toolbroker.ToolRequest, approval.Constraints) (toolbroker.ToolResult, error) {
			return toolbroker.ToolResult{Output: json.RawMessage(`{"ok":true}`)}, nil
		},
		Rule: approval.Rule{
			ToolName:     toolName,
			ToolVersion:  "v1",
			AllowedTrust: []approval.TrustLabel{approval.TrustOwnerInput},
			Constraints:  approval.Constraints{MaxOutputBytes: 4096, Timeout: time.Second},
		},
	}
}

func TestADKExecutorEmptyBootAndDynamicPluginRefresh(t *testing.T) {
	broker, err := toolbroker.New(&toolbroker.Options{HostCapabilities: capabilitytest.Host(t)})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	brokerExec, err := NewBrokerExecutor(broker, capabilitytest.Host(t))
	if err != nil {
		t.Fatalf("NewBrokerExecutor: %v", err)
	}
	executor, _, _ := newAgentTestExecutor(t, "test-model", nil, WithBuiltinToolExecutor(brokerExec))

	calPersona := &auraagent.Definition{ID: "cal-agent", Plugins: []string{"cal"}}
	otherPersona := &auraagent.Definition{ID: "other-agent"}

	if got := toolNames(executor.toolsFor(calPersona, principal.ClassOwner, "", &turnContext{})); len(got) != 0 {
		t.Fatalf("initial empty-boot tools = %v, want empty", got)
	}

	if err := broker.ReplacePluginTools("cal", []toolbroker.ToolRegistration{
		makeHotReloadPluginReg("cal", "plugin_cal_list", "plugin_cal"),
	}); err != nil {
		t.Fatalf("ReplacePluginTools(add): %v", err)
	}

	if got := toolNames(executor.toolsFor(calPersona, principal.ClassOwner, "", &turnContext{})); !slices.Equal(got, []string{"plugin_cal_list"}) {
		t.Fatalf("calPersona owner tools = %v, want [plugin_cal_list]", got)
	}
	if got := toolNames(executor.toolsFor(otherPersona, principal.ClassOwner, "", &turnContext{})); len(got) != 0 {
		t.Fatalf("otherPersona owner tools = %v, want empty", got)
	}
	if got := toolNames(executor.toolsFor(calPersona, principal.ClassPublic, "", &turnContext{})); len(got) != 0 {
		t.Fatalf("calPersona public tools = %v, want empty", got)
	}

	if err := broker.ReplacePluginTools("cal", nil); err != nil {
		t.Fatalf("ReplacePluginTools(remove): %v", err)
	}
	if got := toolNames(executor.toolsFor(calPersona, principal.ClassOwner, "", &turnContext{})); len(got) != 0 {
		t.Fatalf("calPersona tools after remove = %v, want empty", got)
	}
}

func TestADKExecutorConcurrentSnapshotRefreshRaceFree(t *testing.T) {
	broker, err := toolbroker.New(&toolbroker.Options{HostCapabilities: capabilitytest.Host(t)})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	brokerExec, err := NewBrokerExecutor(broker, capabilitytest.Host(t))
	if err != nil {
		t.Fatalf("NewBrokerExecutor: %v", err)
	}
	executor, _, _ := newAgentTestExecutor(t, "test-model", nil, WithBuiltinToolExecutor(brokerExec))
	calPersona := &auraagent.Definition{ID: "cal-agent", Plugins: []string{"cal"}}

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
					snap, snapErr := executor.currentToolSnapshot()
					if snapErr != nil {
						t.Errorf("currentToolSnapshot: %v", snapErr)
						return
					}
					_ = executor.toolsFor(calPersona, principal.ClassOwner, "", &turnContext{catalog: snap})
				}
			}
		}()
	}

	regA := makeHotReloadPluginReg("cal", "plugin_cal_a", "")
	regB := makeHotReloadPluginReg("cal", "plugin_cal_b", "")
	for range 40 {
		if err := broker.ReplacePluginTools("cal", []toolbroker.ToolRegistration{regA}); err != nil {
			t.Fatalf("ReplacePluginTools(regA): %v", err)
		}
		if err := broker.ReplacePluginTools("cal", []toolbroker.ToolRegistration{regB}); err != nil {
			t.Fatalf("ReplacePluginTools(regB): %v", err)
		}
		if err := broker.ReplacePluginTools("cal", nil); err != nil {
			t.Fatalf("ReplacePluginTools(nil): %v", err)
		}
	}
	close(stop)
	wg.Wait()
}
