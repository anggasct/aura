package config

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"path/filepath"
	"testing"
	"time"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/fault"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
)

func TestControlServiceMeshScopeAndNodeOverrideProvenance(t *testing.T) {
	ctx := t.Context()
	dbPath := filepath.Join(t.TempDir(), "mesh.db")
	sqlitetest.Seed(t, dbPath, appdevice.Schema(), configcontrol.Schema())
	db, err := dbsqlite.Open(ctx, dbPath, dbsqlite.Options{})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	now := time.Date(2026, 12, 19, 18, 30, 0, 0, time.UTC)
	store, err := configcontrol.NewStore(db, configcontrol.StoreOptions{
		Clock:          func() time.Time { return now },
		NodeID:         "node-a",
		EnvelopeSigner: configcontrol.Ed25519EnvelopeSigner{Priv: priv},
	})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	svc, err := NewControlService(&ControlServiceOptions{
		BaseYAMLBytes: []byte("version: 1\n"),
		Store:         store,
		Clock:         func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewControlService: %v", err)
	}

	dev := &appdevice.Device{ID: "dev-web-1", OwnerID: "owner", PrincipalID: "owner"}

	_, err = svc.Apply(context.Background(), dev, appchannel.ConfigApplyRequest{
		BaseRevision: 0,
		Patch:        map[string]any{"logging": map[string]any{"level": "debug"}},
		MeshScope:    MeshScopeGlobal,
	})
	if !fault.HasCode(err, configcontrol.ErrorCodeMeshScopeViolation) {
		t.Fatalf("expected mesh scope violation for logging.level in global scope, got %v", err)
	}

	r1, err := svc.Apply(context.Background(), dev, appchannel.ConfigApplyRequest{
		BaseRevision: 0,
		Patch:        map[string]any{"broadcast": map[string]any{"timezone": "Asia/Jakarta"}},
		MeshScope:    MeshScopeGlobal,
	})
	if err != nil {
		t.Fatalf("Apply global: %v", err)
	}

	r2, err := svc.Apply(context.Background(), dev, appchannel.ConfigApplyRequest{
		BaseRevision: r1.ActiveRevision,
		Patch:        map[string]any{"logging": map[string]any{"level": "debug"}},
		MeshScope:    MeshScopeNodeLocal,
	})
	if err != nil {
		t.Fatalf("Apply node_local 1: %v", err)
	}

	r3, err := svc.Apply(context.Background(), dev, appchannel.ConfigApplyRequest{
		BaseRevision: r2.ActiveRevision,
		Patch:        map[string]any{"logging": map[string]any{"format": "json"}},
		MeshScope:    MeshScopeNodeLocal,
	})
	if err != nil {
		t.Fatalf("Apply node_local 2: %v", err)
	}

	doc, err := svc.GetConfig(context.Background(), "")
	if err != nil {
		t.Fatalf("GetConfig: %v", err)
	}
	logProv, ok := doc.Provenance["/logging/level"].(FieldProvenance)
	if !ok || !logProv.NodeOverride || logProv.MeshScope != MeshScopeNodeLocal {
		t.Fatalf("expected /logging/level node_override=true preserved across later node_local rev, got %+v", doc.Provenance["/logging/level"])
	}
	fmtProv, ok := doc.Provenance["/logging/format"].(FieldProvenance)
	if !ok || !fmtProv.NodeOverride || fmtProv.MeshScope != MeshScopeNodeLocal {
		t.Fatalf("expected /logging/format node_override=true, got %+v", doc.Provenance["/logging/format"])
	}
	tzProv, ok := doc.Provenance["/broadcast/timezone"].(FieldProvenance)
	if !ok || tzProv.NodeOverride || tzProv.MeshScope != MeshScopeGlobal {
		t.Fatalf("expected /broadcast/timezone node_override=false, got %+v", doc.Provenance["/broadcast/timezone"])
	}

	_, err = svc.ImportYAML(context.Background(), dev, appchannel.ConfigImportRequest{
		BaseRevision: r3.ActiveRevision,
		YAML:         "version: 1\nlogging:\n  level: warn\n",
		MeshScope:    MeshScopeGlobal,
	})
	if !fault.HasCode(err, configcontrol.ErrorCodeMeshScopeViolation) {
		t.Fatalf("ImportYAML(global) with node_local field = %v, want %s", err, configcontrol.ErrorCodeMeshScopeViolation)
	}

	_, err = svc.Rollback(context.Background(), dev, appchannel.ConfigRollbackRequest{
		BaseRevision:   r3.ActiveRevision,
		TargetRevision: r1.Revision,
		MeshScope:      MeshScopeGlobal,
	})
	if !fault.HasCode(err, configcontrol.ErrorCodeMeshScopeViolation) {
		t.Fatalf("Rollback(global) touching node_local fields = %v, want %s", err, configcontrol.ErrorCodeMeshScopeViolation)
	}

	curatedPatches := []map[string]any{
		{
			"models": map[string]any{
				"definitions": map[string]any{
					"primary": map[string]any{
						"protocol": "openai_chat_compat",
						"model":    "llama3.3",
						"base_url": "http://127.0.0.1:11434/v1",
						"capabilities": map[string]any{
							"egress_zone":    "local",
							"context_tokens": 131072,
							"tokenizer":      "heuristic",
						},
					},
					"auxiliary": map[string]any{
						"protocol": "openai_chat_compat",
						"model":    "llama3.3",
						"base_url": "http://127.0.0.1:11434/v1",
						"capabilities": map[string]any{
							"egress_zone":    "local",
							"context_tokens": 131072,
							"tokenizer":      "heuristic",
						},
					},
				},
			},
			"model_routes": map[string]any{
				"default":   map[string]any{"candidates": []any{"primary"}},
				"auxiliary": map[string]any{"candidates": []any{"primary"}},
			},
			"usage": map[string]any{
				"daily_budget_micros":   15000000,
				"monthly_budget_micros": 150000000,
			},
		},
		{
			"security": map[string]any{
				"approval_mode": "bypass",
				"sandbox_mode":  "enforce",
			},
		},
		{
			"broadcast": map[string]any{
				"timezone":         "Asia/Jakarta",
				"min_dispatch_gap": "5m",
				"max_digest_items": 10,
				"quiet_hours": map[string]any{
					"enabled": true,
					"start":   "22:00",
					"end":     "07:00",
				},
			},
		},
	}
	for i, p := range curatedPatches {
		rawPlan, valErr := svc.Validate(context.Background(), appchannel.ConfigValidateRequest{
			BaseRevision: r3.ActiveRevision,
			Patch:        p,
		})
		if valErr != nil {
			t.Fatalf("curated patch %d Validate error: %v", i, valErr)
		}
		plan, ok := rawPlan.(*PatchPlan)
		if !ok || !plan.Valid {
			t.Fatalf("curated patch %d expected valid PatchPlan, got %+v", i, rawPlan)
		}
	}
}
