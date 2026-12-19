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

	_, err = svc.Apply(context.Background(), dev, appchannel.ConfigApplyRequest{
		BaseRevision: r1.ActiveRevision,
		Patch:        map[string]any{"logging": map[string]any{"level": "debug"}},
		MeshScope:    MeshScopeNodeLocal,
	})
	if err != nil {
		t.Fatalf("Apply node_local: %v", err)
	}

	doc, err := svc.GetConfig(context.Background(), "")
	if err != nil {
		t.Fatalf("GetConfig: %v", err)
	}
	logProv, ok := doc.Provenance["/logging/level"].(FieldProvenance)
	if !ok || !logProv.NodeOverride || logProv.MeshScope != MeshScopeNodeLocal {
		t.Fatalf("expected /logging/level node_override=true, got %+v", doc.Provenance["/logging/level"])
	}
	tzProv, ok := doc.Provenance["/broadcast/timezone"].(FieldProvenance)
	if !ok || tzProv.NodeOverride || tzProv.MeshScope != MeshScopeGlobal {
		t.Fatalf("expected /broadcast/timezone node_override=false, got %+v", doc.Provenance["/broadcast/timezone"])
	}
}
