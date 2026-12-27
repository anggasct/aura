package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/modules/constitution"
	"github.com/anggasct/aura/internal/modules/plugin"
	"github.com/anggasct/aura/internal/modules/reviewer"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
)

func TestCatalogPermanentL0Invariants(t *testing.T) {
	t.Parallel()

	broker, err := toolbroker.New(&toolbroker.Options{})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	registerAllBuiltinToolProviders(t, broker)
	registerOperationToolProvider(t, broker)

	gmailManifestBytes, err := os.ReadFile(filepath.Join("..", "..", "plugins", "gmail", "plugin.yaml"))
	if err != nil {
		t.Fatalf("read gmail plugin.yaml: %v", err)
	}
	gmailManifest, err := plugin.ParseManifest(gmailManifestBytes)
	if err != nil {
		t.Fatalf("ParseManifest(gmail): %v", err)
	}

	definitions := append([]tools.Definition(nil), broker.Definitions()...)
	for i := range gmailManifest.Tools {
		toolSpec := gmailManifest.Tools[i]
		isEffect := strings.EqualFold(strings.TrimSpace(toolSpec.Tier), "effect")
		cat := toolSpec.ActionCategory
		if cat == tools.ActionCategoryNone {
			cat = tools.InferPluginActionCategory("gmail", toolSpec.Name, isEffect)
		}
		definitions = append(definitions, tools.Definition{
			Name:             "plugin_gmail_" + toolSpec.Name,
			Version:          tools.Version,
			Description:      toolSpec.Description,
			Schema:           json.RawMessage(`{"$schema":"https://json-schema.org/draft/2020-12/schema","type":"object"}`),
			RequiresApproval: isEffect,
			Effectful:        isEffect,
			ActionCategory:   cat,
			Plugin:           &tools.PluginRef{ID: "gmail", Description: toolSpec.Description},
		})
	}
	definitions = append(definitions, tools.Definition{
		Name:             "plugin_slack_send_message",
		Version:          tools.Version,
		Description:      "Send an outbound Slack message",
		Schema:           json.RawMessage(`{"$schema":"https://json-schema.org/draft/2020-12/schema","type":"object"}`),
		RequiresApproval: true,
		Effectful:        true,
		ActionCategory:   tools.InferPluginActionCategory("slack", "send_message", true),
		Plugin:           &tools.PluginRef{ID: "slack", Description: "Send an outbound Slack message"},
	})

	permanentL0Ops := buildPermanentL0OperationSet()
	constDB := sqlitetest.OpenMigrated(t, constitution.Schema())
	constMod, err := constitution.New(&constitution.ModuleDeps{
		Config:   constitution.Config{Enabled: true},
		DataRoot: t.TempDir(),
		DB:       constDB,
		PermanentL0Check: func(opClass string) bool {
			_, ok := permanentL0Ops[strings.ToLower(strings.TrimSpace(opClass))]
			return ok
		},
	})
	if err != nil {
		t.Fatalf("constitution.New: %v", err)
	}
	if _, err := constMod.Service().SetConstitution(t.Context(), principal.OwnerID, &constitution.SetRequest{
		Document: constitution.OwnerConstitution{
			SpendLimits: constitution.SpendLimits{Currency: "USD", MaxTxMinor: 5000},
		},
	}); err != nil {
		t.Fatalf("SetConstitution: %v", err)
	}

	mustBePinned := map[string]bool{
		"email_send":                false,
		"exec":                      false,
		"code_execute":              false,
		"a2a_delegate":              false,
		"home.security-actuate":     false,
		"ambient.actuate-critical":  false,
		"nodes.message.send":        false,
		"purchases.checkout":        false,
		"telephony.call-outbound":   false,
		"plugin_gmail_send":         false,
		"plugin_slack_send_message": false,
	}

	opCatalogByID := map[string]operation.Descriptor{}
	for _, cat := range operationCatalogs() {
		for i := range cat.Descriptors {
			d := cat.Descriptors[i]
			opCatalogByID[d.ID] = d
		}
	}

	checkedPermanent := 0
	for i := range definitions {
		def := &definitions[i]
		canonical := tools.CanonicalOperationClass(def)
		if _, tracked := mustBePinned[def.Operation]; tracked {
			mustBePinned[def.Operation] = true
		}
		if _, tracked := mustBePinned[def.Name]; tracked {
			mustBePinned[def.Name] = true
		}

		shouldBePermanentL0 := tools.IsPermanentL0Definition(def)
		if desc, ok := opCatalogByID[def.Operation]; ok {
			if desc.Risk == operation.RiskDestructive ||
				desc.Risk == operation.RiskTrustGrant ||
				desc.FreshApproval ||
				desc.Confirmation == operation.ConfirmPreviewUntilApply ||
				tools.IsPermanentL0ActionCategory(desc.ActionCategory) ||
				tools.IsPermanentL0Target(desc.ID) {
				shouldBePermanentL0 = true
			}
		}
		if !shouldBePermanentL0 {
			continue
		}
		checkedPermanent++

		if tier := toolbroker.TrustTierFor(&toolbroker.ToolRequest{ToolName: def.Name}, def, toolbroker.PreGateDecision{Outcome: toolbroker.PreGateAllow, MaxTrustLevel: toolbroker.TrustLevelL2}); tier != toolbroker.TrustLevelL0 {
			t.Errorf("toolbroker.TrustTierFor(%s / op=%s / cat=%s) = %s, want L0", def.Name, def.Operation, def.ActionCategory, tier)
		}

		revInfo := reviewer.DefinitionTargetInfo(def)
		if revInfo.Eligible {
			t.Errorf("reviewer.DefinitionTargetInfo(%s / op=%s / cat=%s).Eligible = true, want false", def.Name, def.Operation, def.ActionCategory)
		}

		if _, pErr := constMod.Service().TrustPromoteWithVerifiedOwnerProof(t.Context(), principal.OwnerID, &constitution.TrustPromoteRequest{
			OperationClass: canonical,
			TargetLevel:    "L1",
			ReplayPassed:   true,
		}); !fault.HasCode(pErr, constitution.ErrorCodeForbidden) {
			t.Errorf("constitution TrustPromote(%s / def=%s) = %v, want %s", canonical, def.Name, pErr, constitution.ErrorCodeForbidden)
		}
		lvl, lErr := constMod.Service().EffectiveTrustLevel(t.Context(), principal.OwnerID, canonical, string(def.Risk), false, def.ExternalSink)
		if lErr != nil || lvl != "L0" {
			t.Errorf("constitution EffectiveTrustLevel(%s / def=%s) = (%q, %v), want (L0, nil)", canonical, def.Name, lvl, lErr)
		}
	}

	for _, opID := range []string{"limits.understand", "constitution.set", "reviewer.pause", "delegation.revoke", "federation.peers-approve"} {
		if _, pErr := constMod.Service().TrustPromoteWithVerifiedOwnerProof(t.Context(), principal.OwnerID, &constitution.TrustPromoteRequest{
			OperationClass: opID,
			TargetLevel:    "L1",
			ReplayPassed:   true,
		}); !fault.HasCode(pErr, constitution.ErrorCodeForbidden) {
			t.Errorf("constitution TrustPromote(%s) = %v, want %s", opID, pErr, constitution.ErrorCodeForbidden)
		}
	}

	if checkedPermanent < 25 {
		t.Fatalf("checkedPermanent = %d, want at least 25 permanent L0 definitions", checkedPermanent)
	}
	for name, seen := range mustBePinned {
		if !seen {
			t.Errorf("expected permanent L0 tool/operation %q was not observed in catalog", name)
		}
	}
}
