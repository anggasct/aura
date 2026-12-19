package hooksops

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/hooks"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
)

func TestHooksOperationsOwnerOnlyAndDryRun(t *testing.T) {
	t.Parallel()

	cat := Catalog()
	if err := operation.ValidateCatalogs([]operation.Catalog{cat}); err != nil {
		t.Fatalf("ValidateCatalogs: %v", err)
	}
	if len(cat.Descriptors) != 2 {
		t.Fatalf("descriptor count = %d, want 2", len(cat.Descriptors))
	}
	for i := range cat.Descriptors {
		d := &cat.Descriptors[i]
		if d.Exposure != operation.ExposureOwner {
			t.Fatalf("descriptor %q exposure = %q, want %q", d.ID, d.Exposure, operation.ExposureOwner)
		}
		if d.GeneratesTool() {
			t.Fatalf("descriptor %q must never generate an agent tool", d.ID)
		}
		if d.Risk != operation.RiskRead || d.Commit != operation.CommitNone {
			t.Fatalf("descriptor %q risk=%q commit=%q, want read/none", d.ID, d.Risk, d.Commit)
		}
	}

	eng, err := hooks.NewEngine(&hooks.EngineConfig{
		Config: hooks.Config{
			Enabled:        true,
			MaxStopRetries: 2,
			DefaultTimeout: configkit.Duration(5 * time.Second),
			Rules: []hooks.Rule{
				{
					ID:    "deny-prod",
					Event: hooks.EventPreToolUse,
					Mode:  hooks.ModeBuiltinGuard,
					Match: hooks.Matcher{Tools: []string{"write_file"}},
					Guard: &hooks.BuiltinGuard{
						Action:        hooks.DecisionDeny,
						DenyPathGlobs: []string{"deploy/prod/**"},
						Reason:        "prod manifests are locked",
					},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("hooks.NewEngine: %v", err)
	}

	ops := NewOperations(eng)
	rig := operationtest.NewRig(t, &operationtest.Options{
		Catalogs: []operation.Catalog{cat},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return ops.Bindings() },
	})

	owner := operation.Caller{
		Surface:     operation.SurfaceChat,
		PrincipalID: principal.OwnerID,
		Class:       principal.ClassOwner,
		Direct:      true,
	}

	listRes, err := rig.Registry.Invoke(t.Context(), operationHooksList, &operation.Call{Caller: owner, Input: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatalf("Invoke hooks.list: %v", err)
	}
	var listed struct {
		Items []hooks.RuleSummary `json:"items"`
	}
	if err := json.Unmarshal(listRes.Data, &listed); err != nil {
		t.Fatalf("Unmarshal hooks.list: %v", err)
	}
	if len(listed.Items) != 1 || listed.Items[0].ID != "deny-prod" {
		t.Fatalf("hooks.list = %+v", listed.Items)
	}

	testRes, err := rig.Registry.Invoke(t.Context(), operationHooksTest, &operation.Call{
		Caller: owner,
		Input:  json.RawMessage(`{"id":"deny-prod","tool_name":"write_file","arguments_json":"{\"path\":\"deploy/prod/app.yaml\"}"}`),
	})
	if err != nil {
		t.Fatalf("Invoke hooks.test: %v", err)
	}
	var dry struct {
		ID       string `json:"id"`
		Matched  bool   `json:"matched"`
		Decision string `json:"decision"`
	}
	if err := json.Unmarshal(testRes.Data, &dry); err != nil {
		t.Fatalf("Unmarshal hooks.test: %v", err)
	}
	if dry.ID != "deny-prod" || !dry.Matched || dry.Decision != hooks.DecisionDeny {
		t.Fatalf("hooks.test = %+v, want deny-prod matched deny", dry)
	}
}
