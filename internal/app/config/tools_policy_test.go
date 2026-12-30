package config

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/configkit"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
)

func newTestConfigControlService(t *testing.T, baseYAML string) (*ControlService, *appdevice.Device) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "aura.db")
	sqlitetest.Seed(t, dbPath, durablesqlite.Schema(), appdevice.Schema(), configcontrol.Schema())
	db, err := dbsqlite.Open(t.Context(), dbPath, dbsqlite.Options{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	store, err := configcontrol.NewStore(db, configcontrol.StoreOptions{})
	if err != nil {
		t.Fatalf("configcontrol.NewStore: %v", err)
	}
	svc, err := NewControlService(&ControlServiceOptions{
		BaseYAMLBytes: []byte(baseYAML),
		Store:         store,
	})
	if err != nil {
		t.Fatalf("NewControlService: %v", err)
	}
	dev := &appdevice.Device{
		ID:             "dev-admin",
		OwnerID:        principal.OwnerID,
		PrincipalID:    principal.OwnerID,
		PrincipalClass: string(principal.ClassOwner),
		Capabilities:   []string{appdevice.CapabilityConfigAdmin},
	}
	return svc, dev
}

func TestStatefulMutationsRequireToolsPolicy(t *testing.T) {
	t.Parallel()

	t.Run("App API refuses newly added custom persona with empty tools and omitted tools_policy", func(t *testing.T) {
		t.Parallel()
		svc, dev := newTestConfigControlService(t, "version: 1\n")
		_, err := svc.Apply(t.Context(), dev, appchannel.ConfigApplyRequest{
			BaseRevision: 0,
			Patch: map[string]any{
				"agents": map[string]any{
					"definitions": []any{
						map[string]any{
							"id":           "helper",
							"name":         "Helper",
							"description":  "Helps with text",
							"instructions": "Be concise.",
						},
					},
				},
			},
			Reason: "add custom persona without tools_policy",
		})
		if !fault.HasCode(err, configcontrol.ErrorCodePersonaToolsPolicyRequired) {
			t.Fatalf("Apply error = %v, want %s", err, configcontrol.ErrorCodePersonaToolsPolicyRequired)
		}
	})

	t.Run("App API refuses emptying tools on existing persona without explicit tools_policy", func(t *testing.T) {
		t.Parallel()
		baseYAML := "version: 1\nagents:\n  definitions:\n    - id: helper\n      description: Helper\n      instructions: Be concise.\n      tools: [read_file]\n"
		svc, dev := newTestConfigControlService(t, baseYAML)
		_, err := svc.Apply(t.Context(), dev, appchannel.ConfigApplyRequest{
			BaseRevision: 0,
			Patch: map[string]any{
				"agents": map[string]any{
					"definitions": []any{
						map[string]any{
							"id":           "helper",
							"description":  "Helper",
							"instructions": "Be concise.",
							"tools":        []any{},
						},
					},
				},
			},
			Reason: "empty tools without tools_policy",
		})
		if !fault.HasCode(err, configcontrol.ErrorCodePersonaToolsPolicyRequired) {
			t.Fatalf("Apply error = %v, want %s", err, configcontrol.ErrorCodePersonaToolsPolicyRequired)
		}
	})

	t.Run("App API refuses stripping tools_policy from none persona", func(t *testing.T) {
		t.Parallel()
		baseYAML := "version: 1\nagents:\n  definitions:\n    - id: helper\n      description: Helper\n      instructions: Be concise.\n      tools_policy: none\n"
		svc, dev := newTestConfigControlService(t, baseYAML)
		_, err := svc.Apply(t.Context(), dev, appchannel.ConfigApplyRequest{
			BaseRevision: 0,
			Patch: map[string]any{
				"agents": map[string]any{
					"definitions": []any{
						map[string]any{
							"id":           "helper",
							"description":  "Helper",
							"instructions": "Be concise.",
						},
					},
				},
			},
			Reason: "strip tools_policy",
		})
		if !fault.HasCode(err, configcontrol.ErrorCodePersonaToolsPolicyRequired) {
			t.Fatalf("Apply error = %v, want %s", err, configcontrol.ErrorCodePersonaToolsPolicyRequired)
		}
	})

	t.Run("App API accepts explicit none and empty listed without unlock_proof", func(t *testing.T) {
		t.Parallel()
		svc, dev := newTestConfigControlService(t, "version: 1\n")
		res, err := svc.Apply(t.Context(), dev, appchannel.ConfigApplyRequest{
			BaseRevision: 0,
			Patch: map[string]any{
				"agents": map[string]any{
					"definitions": []any{
						map[string]any{
							"id":           "text_only",
							"description":  "Text only",
							"instructions": "Be concise.",
							"tools_policy": "none",
						},
						map[string]any{
							"id":           "empty_listed",
							"description":  "Empty listed",
							"instructions": "Be concise.",
							"tools_policy": "listed",
							"tools":        []any{},
						},
					},
				},
			},
			Reason: "add safe personas",
		})
		if err != nil {
			t.Fatalf("Apply safe personas: %v", err)
		}
		if res.ActiveRevision != 1 {
			t.Fatalf("ActiveRevision = %d, want 1", res.ActiveRevision)
		}
	})

	t.Run("ImportYAML refuses empty tools custom persona without tools_policy", func(t *testing.T) {
		t.Parallel()
		svc, dev := newTestConfigControlService(t, "version: 1\n")
		_, err := svc.ImportYAML(t.Context(), dev, appchannel.ConfigImportRequest{
			BaseRevision: 0,
			YAML: `version: 1
agents:
  definitions:
    - id: imported_helper
      description: Imported
      instructions: Be helpful.
`,
			Reason: "import without tools_policy",
		})
		if !fault.HasCode(err, configcontrol.ErrorCodePersonaToolsPolicyRequired) {
			t.Fatalf("ImportYAML error = %v, want %s", err, configcontrol.ErrorCodePersonaToolsPolicyRequired)
		}
	})

	t.Run("Mesh global revision envelope rejects pre-PR-1 empty tools persona without tools_policy", func(t *testing.T) {
		t.Parallel()
		ownerPub, ownerPriv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatalf("GenerateKey: %v", err)
		}
		ownerPubB64 := base64.StdEncoding.EncodeToString(ownerPub)
		patchJSON := `{"agents":{"definitions":[{"id":"legacy_mesh","description":"Mesh","instructions":"Help."}]}}`
		rawSum := sha256.Sum256([]byte(patchJSON))
		sum := hex.EncodeToString(rawSum[:])
		env := &configcontrol.GlobalRevisionEnvelope{
			StreamKind:     configcontrol.StreamKindConfigGlobal,
			Revision:       1,
			ParentRevision: 0,
			MeshScope:      configcontrol.MeshScopeGlobal,
			HLCTS:          "0000000000000001-0000-node-primary",
			PatchJSON:      patchJSON,
			SnapshotSHA256: sum,
			ActorPrincipal: principal.OwnerID,
			ActorDeviceID:  "dev-1",
		}
		if err := configcontrol.SignGlobalEnvelope(env, configcontrol.Ed25519EnvelopeSigner{Priv: ownerPriv}); err != nil {
			t.Fatalf("SignGlobalEnvelope: %v", err)
		}
		err = appchannel.VerifyGlobalRevisionEnvelope(env, appdevice.KeyAlgEd25519, ownerPubB64, nil)
		if !fault.HasCode(err, configcontrol.ErrorCodePersonaToolsPolicyRequired) {
			t.Fatalf("VerifyGlobalRevisionEnvelope error = %v, want %s", err, configcontrol.ErrorCodePersonaToolsPolicyRequired)
		}
	})
}

func TestStatelessLoadInfersToolsPolicyWithWarning(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	content := `version: 1
agents:
  definitions:
    - id: legacy_all
      description: Legacy persona
      instructions: Be helpful.
    - id: legacy_listed
      description: Legacy listed persona
      instructions: Read files only.
      tools:
        - read_file
    - id: main
      description: Aura override
`
	if err := os.WriteFile(cfgPath, []byte(content), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	res, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	defs := res.Config.Agents.Definitions
	if len(defs) != 3 {
		t.Fatalf("definitions len = %d, want 3", len(defs))
	}
	if defs[0].ToolsPolicy != auraagent.ToolsPolicyAll {
		t.Errorf("legacy_all ToolsPolicy = %q, want %q", defs[0].ToolsPolicy, auraagent.ToolsPolicyAll)
	}
	if defs[1].ToolsPolicy != auraagent.ToolsPolicyListed {
		t.Errorf("legacy_listed ToolsPolicy = %q, want %q", defs[1].ToolsPolicy, auraagent.ToolsPolicyListed)
	}
	if defs[2].ToolsPolicy != "" {
		t.Errorf("builtin main ToolsPolicy = %q, want empty (inherited)", defs[2].ToolsPolicy)
	}
	if len(res.PersonaWarnings) != 1 {
		t.Fatalf("PersonaWarnings len = %d, want 1 (%+v)", len(res.PersonaWarnings), res.PersonaWarnings)
	}
	w := res.PersonaWarnings[0]
	if w.PersonaID != "legacy_all" || w.Inferred != auraagent.ToolsPolicyAll || w.Path != "agents.definitions[0].tools_policy" {
		t.Fatalf("unexpected PersonaWarning = %+v", w)
	}
}

func TestPersonaActingRightsBiometricOnLowerClassification(t *testing.T) {
	t.Parallel()

	tree := schemaTree(t)
	for _, field := range []string{
		"agents.definitions[].tools",
		"agents.definitions[].tools_policy",
		"agents.definitions[].plugins",
		"agents.definitions[].delegates_to",
	} {
		node := lookupSchemaNode(t, tree, field)
		if got, _ := node["x-aura-biometric"].(string); got != BiometricOnLower {
			t.Errorf("%s x-aura-biometric = %q, want %q", field, got, BiometricOnLower)
		}
	}
	if got := FieldMetaForPath("agents.definitions[0].devices").Biometric; got != BiometricOnLower {
		t.Errorf("devices biometric = %q, want %q", got, BiometricOnLower)
	}
	for _, field := range []string{
		"agents.definitions[].principal_tools",
		"agents.definitions[].public_tools",
		"agents.definitions[].audience",
		"agents.definitions[].a2a.expose",
	} {
		node := lookupSchemaNode(t, tree, field)
		if got, _ := node["x-aura-biometric"].(string); got != BiometricSensitive {
			t.Errorf("%s x-aura-biometric = %q, want %q", field, got, BiometricSensitive)
		}
	}

	baseEmpty, err := LoadEffective(&EffectiveOptions{})
	if err != nil {
		t.Fatalf("LoadEffective baseEmpty: %v", err)
	}
	baseWithActing, err := LoadEffective(&EffectiveOptions{
		OverlayMap: map[string]any{
			"plugins": map[string]any{
				"desired": []any{
					map[string]any{"id": "gmail", "version": "1.0.0", "enabled": true},
				},
			},
			"agents": map[string]any{
				"definitions": []any{
					map[string]any{
						"id":           "worker",
						"description":  "Worker",
						"instructions": "Work carefully.",
						"tools_policy": "listed",
						"tools":        []any{"read_file", "exec", "code_execute"},
						"plugins":      []any{"gmail"},
						"delegates_to": []any{"researcher"},
					},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("LoadEffective baseWithActing: %v", err)
	}
	baseWithAll, err := LoadEffective(&EffectiveOptions{
		OverlayMap: map[string]any{
			"agents": map[string]any{
				"definitions": []any{
					map[string]any{
						"id":           "broad",
						"description":  "Broad",
						"instructions": "Help.",
						"tools_policy": "all",
					},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("LoadEffective baseWithAll: %v", err)
	}

	baseWithNonePlugin, err := LoadEffective(&EffectiveOptions{
		OverlayMap: map[string]any{
			"plugins": map[string]any{
				"desired": []any{
					map[string]any{"id": "gmail", "version": "1.0.0", "enabled": true},
				},
			},
			"agents": map[string]any{
				"definitions": []any{
					map[string]any{
						"id":           "worker",
						"description":  "Worker",
						"instructions": "Work carefully.",
						"tools_policy": "none",
						"plugins":      []any{"gmail"},
					},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("LoadEffective baseWithNonePlugin: %v", err)
	}
	baseWithRestrictedEngineer, err := LoadEffective(&EffectiveOptions{
		OverlayMap: map[string]any{
			"agents": map[string]any{
				"definitions": []any{
					map[string]any{
						"id":           "engineer",
						"description":  "Restricted engineer",
						"instructions": "Read only.",
						"tools_policy": "none",
					},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("LoadEffective baseWithRestrictedEngineer: %v", err)
	}
	baseWithRestrictedGeneral, err := LoadEffective(&EffectiveOptions{
		OverlayMap: map[string]any{
			"agents": map[string]any{
				"definitions": []any{
					map[string]any{
						"id":           "general",
						"description":  "Restricted General",
						"instructions": "Read only.",
						"tools_policy": "none",
					},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("LoadEffective baseWithRestrictedGeneral: %v", err)
	}
	baseWithRestrictedReviewer, err := LoadEffective(&EffectiveOptions{
		OverlayMap: map[string]any{
			"agents": map[string]any{
				"definitions": []any{
					map[string]any{
						"id":           "reviewer",
						"description":  "Restricted reviewer",
						"instructions": "No tools.",
						"tools_policy": "none",
					},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("LoadEffective baseWithRestrictedReviewer: %v", err)
	}

	cases := []struct {
		name          string
		base          *EffectiveConfig
		patch         map[string]any
		wantBiometric bool
	}{
		{
			name: "adding_none_persona_needs_no_proof",
			base: baseEmpty,
			patch: map[string]any{
				"agents": map[string]any{"definitions": []any{
					map[string]any{"id": "p", "description": "d", "instructions": "i", "tools_policy": "none"},
				}},
			},
			wantBiometric: false,
		},
		{
			name: "adding_readonly_tools_needs_no_proof",
			base: baseEmpty,
			patch: map[string]any{
				"agents": map[string]any{"definitions": []any{
					map[string]any{"id": "p", "description": "d", "instructions": "i", "tools_policy": "listed", "tools": []any{"read_file", "web_search", "web_fetch"}},
				}},
			},
			wantBiometric: false,
		},
		{
			name: "adding_all_policy_requires_proof",
			base: baseEmpty,
			patch: map[string]any{
				"agents": map[string]any{"definitions": []any{
					map[string]any{"id": "p", "description": "d", "instructions": "i", "tools_policy": "all"},
				}},
			},
			wantBiometric: true,
		},
		{
			name: "adding_code_execute_requires_proof",
			base: baseEmpty,
			patch: map[string]any{
				"agents": map[string]any{"definitions": []any{
					map[string]any{"id": "p", "description": "d", "instructions": "i", "tools_policy": "listed", "tools": []any{"read_file", "code_execute"}},
				}},
			},
			wantBiometric: true,
		},
		{
			name: "adding_exec_requires_proof",
			base: baseEmpty,
			patch: map[string]any{
				"agents": map[string]any{"definitions": []any{
					map[string]any{"id": "p", "description": "d", "instructions": "i", "tools_policy": "listed", "tools": []any{"exec"}},
				}},
			},
			wantBiometric: true,
		},
		{
			name: "adding_plugin_requires_proof",
			base: baseEmpty,
			patch: map[string]any{
				"agents": map[string]any{"definitions": []any{
					map[string]any{"id": "p", "description": "d", "instructions": "i", "tools_policy": "listed", "tools": []any{}, "plugins": []any{"gmail"}},
				}},
			},
			wantBiometric: true,
		},
		{
			name: "adding_none_with_plugin_needs_no_proof",
			base: baseEmpty,
			patch: map[string]any{
				"agents": map[string]any{"definitions": []any{
					map[string]any{"id": "p", "description": "d", "instructions": "i", "tools_policy": "none", "plugins": []any{"gmail"}},
				}},
			},
			wantBiometric: false,
		},
		{
			name: "upgrading_none_to_listed_with_existing_plugin_requires_proof",
			base: baseWithNonePlugin,
			patch: map[string]any{
				"agents": map[string]any{"definitions": []any{
					map[string]any{"id": "worker", "description": "Worker", "instructions": "Work carefully.", "tools_policy": "listed", "tools": []any{}, "plugins": []any{"gmail"}},
				}},
			},
			wantBiometric: true,
		},
		{
			name: "deleting_restricted_builtin_override_requires_proof",
			base: baseWithRestrictedGeneral,
			patch: map[string]any{
				"agents": map[string]any{"definitions": []any{}},
			},
			wantBiometric: true,
		},
		{
			name: "deleting_a_former_builtin_persona_needs_no_proof",
			base: baseWithRestrictedEngineer,
			patch: map[string]any{
				"agents": map[string]any{"definitions": []any{}},
			},
			wantBiometric: false,
		},
		{
			name: "deleting_readonly_reviewer_override_needs_no_proof",
			base: baseWithRestrictedReviewer,
			patch: map[string]any{
				"agents": map[string]any{"definitions": []any{}},
			},
			wantBiometric: false,
		},
		{
			name: "adding_delegates_to_requires_proof",
			base: baseEmpty,
			patch: map[string]any{
				"agents": map[string]any{"definitions": []any{
					map[string]any{"id": "p", "description": "d", "instructions": "i", "tools_policy": "none", "delegates_to": []any{"researcher"}},
				}},
			},
			wantBiometric: true,
		},
		{
			name: "removing_exec_code_execute_plugin_and_delegates_needs_no_proof",
			base: baseWithActing,
			patch: map[string]any{
				"agents": map[string]any{"definitions": []any{
					map[string]any{
						"id":           "worker",
						"description":  "Worker",
						"instructions": "Work carefully.",
						"tools_policy": "listed",
						"tools":        []any{"read_file"},
						"plugins":      []any{},
						"delegates_to": []any{},
					},
				}},
			},
			wantBiometric: false,
		},
		{
			name: "narrowing_listed_to_none_needs_no_proof",
			base: baseWithActing,
			patch: map[string]any{
				"agents": map[string]any{"definitions": []any{
					map[string]any{
						"id":           "worker",
						"description":  "Worker",
						"instructions": "Work carefully.",
						"tools_policy": "none",
						"tools":        []any{},
						"plugins":      []any{"gmail"},
						"delegates_to": []any{"researcher"},
					},
				}},
			},
			wantBiometric: false,
		},
		{
			name: "narrowing_all_to_listed_plain_tool_needs_no_proof",
			base: baseWithAll,
			patch: map[string]any{
				"agents": map[string]any{"definitions": []any{
					map[string]any{
						"id":           "broad",
						"description":  "Broad",
						"instructions": "Help.",
						"tools_policy": "listed",
						"tools":        []any{"exec"},
					},
				}},
			},
			wantBiometric: false,
		},
		{
			name: "narrowing_all_to_none_needs_no_proof",
			base: baseWithAll,
			patch: map[string]any{
				"agents": map[string]any{"definitions": []any{
					map[string]any{
						"id":           "broad",
						"description":  "Broad",
						"instructions": "Help.",
						"tools_policy": "none",
					},
				}},
			},
			wantBiometric: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			plan, err := ValidateAndClassifyPatch(tc.base, tc.patch, nil)
			if err != nil {
				t.Fatalf("ValidateAndClassifyPatch: %v", err)
			}
			if !plan.Valid {
				t.Fatalf("plan invalid: %+v", plan.Errors)
			}
			if plan.BiometricRequired != tc.wantBiometric {
				t.Fatalf("BiometricRequired = %t, want %t (reasons=%v)", plan.BiometricRequired, tc.wantBiometric, plan.BiometricReasons)
			}
		})
	}
}

func TestRollbackUnknownKeysAndDowngradeWideningHazard(t *testing.T) {
	t.Parallel()

	rawYAML := `version: 1
agents:
  definitions:
    - id: reader
      description: Read-only helper
      instructions: Never run tools.
      tools_policy: none
`
	doc, err := parseDocument([]byte(rawYAML))
	if err != nil {
		t.Fatalf("parseDocument: %v", err)
	}
	var collector envCollector
	input, err := loadLayers(doc, &collector)
	if err != nil {
		t.Fatalf("loadLayers: %v", err)
	}

	prePR0Index := make(fieldIndex, len(configIndex))
	for k, v := range configIndex {
		if k == "agents.definitions.tools_policy" {
			continue
		}
		prePR0Index[k] = v
	}

	problems := reportUnknownKeysWithIndex(doc, cloneAnyMap(input), prePR0Index)
	if len(problems) != 1 {
		t.Fatalf("unknown key problems = %d, want 1 (%v)", len(problems), problems)
	}
	if !fault.HasCode(problems[0], configkit.ErrorCodeUnknownKey) || !strings.Contains(problems[0].Error(), "agents.definitions[0].tools_policy") {
		t.Fatalf("unexpected unknown key problem: %v", problems[0])
	}

	strippedYAML := strings.ReplaceAll(rawYAML, "      tools_policy: none\n", "")
	strippedPath := filepath.Join(t.TempDir(), "stripped.yaml")
	if err := os.WriteFile(strippedPath, []byte(strippedYAML), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	res, err := Load(strippedPath)
	if err != nil {
		t.Fatalf("Load stripped: %v", err)
	}
	reg, err := auraagent.Build(res.Config.Agents.Definitions, []string{"read_file", "exec"}, nil, nil, "en")
	if err != nil {
		t.Fatalf("Build stripped: %v", err)
	}
	widened, ok := reg.Lookup("reader")
	if !ok {
		t.Fatal("reader missing")
	}
	if widened.EffectiveToolsPolicy() != auraagent.ToolsPolicyAll || !widened.OffersPlainTool(principal.ClassOwner, "exec") {
		t.Fatalf("expected stripped persona to demonstrate widening hazard (policy=%q, offers_exec=%t)", widened.EffectiveToolsPolicy(), widened.OffersPlainTool(principal.ClassOwner, "exec"))
	}

	safeDowngradedYAML := strippedYAML + "      enabled: false\n"
	safePath := filepath.Join(t.TempDir(), "safe.yaml")
	if err := os.WriteFile(safePath, []byte(safeDowngradedYAML), 0o600); err != nil {
		t.Fatalf("WriteFile safe: %v", err)
	}
	safeRes, err := Load(safePath)
	if err != nil {
		t.Fatalf("Load safe: %v", err)
	}
	safeReg, err := auraagent.Build(safeRes.Config.Agents.Definitions, []string{"read_file", "exec"}, nil, nil, "en")
	if err != nil {
		t.Fatalf("Build safe: %v", err)
	}
	safeReader, _ := safeReg.Lookup("reader")
	if safeReader.Enabled {
		t.Fatal("safe downgrade must keep tools_policy: none persona disabled before stripping tools_policy")
	}

	rawJSON, err := json.Marshal(res.PersonaWarnings)
	if err != nil || !slices.Contains([]string{auraagent.ToolsPolicyAll}, res.PersonaWarnings[0].Inferred) || len(rawJSON) == 0 {
		t.Fatalf("unexpected PersonaWarnings: %+v", res.PersonaWarnings)
	}
}
