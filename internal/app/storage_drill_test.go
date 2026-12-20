package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/storage"
	storageops "github.com/anggasct/aura/internal/platform/storage/ops"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func TestStorageDrillAndCheckpointOperationsEndToEnd(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	root := t.TempDir()

	cfg := appconfig.Default()
	cfg.Storage.Path = root
	dbPath, artifactRoot, backupDir, err := storage.ResolvePaths(&cfg.Storage)
	if err != nil {
		t.Fatalf("ResolvePaths: %v", err)
	}

	db, err := dbsqlite.Open(ctx, dbPath, dbsqlite.Options{MaxOpenConnections: 2})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := dbsqlite.Migrate(ctx, db, Migrations()); err != nil {
		t.Fatalf("sqlite.Migrate: %v", err)
	}

	identity, err := appdevice.LoadOrCreateIdentity(filepath.Dir(dbPath))
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	kek, err := identity.DeriveSecretVaultKEK()
	if err != nil {
		t.Fatalf("DeriveSecretVaultKEK: %v", err)
	}
	defer clear(kek)

	secretStore, err := configcontrol.NewSecretStore(db, configcontrol.SecretStoreOptions{KEK: kek})
	if err != nil {
		t.Fatalf("NewSecretStore: %v", err)
	}
	if _, err := secretStore.Put(ctx, "drill_test_secret", "sk-secret-drill-payload", configcontrol.MeshScopeGlobal, "owner"); err != nil {
		t.Fatalf("secretStore.Put: %v", err)
	}

	sessSvc := turnstore.NewSessionService(db)
	if err := sessSvc.Create(ctx, &turn.Session{
		ID:      "main/app/drilltest000000000000000001",
		OwnerID: principal.OwnerID,
		AgentID: "main",
		Origin:  "app",
	}); err != nil {
		t.Fatalf("create session: %v", err)
	}
	artifacts := storage.NewArtifactStore(db, artifactRoot, storage.DefaultArtifactQuotaBytes)
	if _, err := artifacts.Put(ctx, strings.NewReader("end to end drill artifact"), &storage.ArtifactMetadata{
		ID:        "art-e2e-drill",
		SessionID: "main/app/drilltest000000000000000001",
		Filename:  "e2e.txt",
		MediaType: "text/plain",
	}); err != nil {
		t.Fatalf("artifacts.Put: %v", err)
	}

	ops := storageops.NewOperations(&storageops.OperationDeps{
		Config:        &cfg.Storage,
		DB:            db,
		Migrations:    Migrations(),
		VaultVerifier: buildRestoreVaultVerifier(&cfg, dbPath, nil),
	})
	bindings := map[string]operation.Handler{}
	for _, b := range ops.Bindings() {
		bindings[b.ID] = b.Handle
	}

	cpRes, err := bindings["storage.checkpoint"](ctx, &operation.Call{Input: json.RawMessage(`{"mode":"truncate"}`)})
	if err != nil {
		t.Fatalf("storage.checkpoint: %v", err)
	}
	var cpOut struct {
		Optimized     bool  `json:"optimized"`
		WALBytesAfter int64 `json:"wal_bytes_after"`
	}
	if err := json.Unmarshal(cpRes.Data, &cpOut); err != nil {
		t.Fatalf("decode checkpoint output: %v", err)
	}
	if !cpOut.Optimized || cpOut.WALBytesAfter != 0 {
		t.Fatalf("unexpected checkpoint output: %+v", cpOut)
	}

	drillRes, err := bindings["storage.drill"](ctx, &operation.Call{Input: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatalf("storage.drill: %v", err)
	}
	var drillOut struct {
		IntegrityOK          bool `json:"integrity_ok"`
		ForeignKeysOK        bool `json:"foreign_keys_ok"`
		BlobCount            int  `json:"blob_count"`
		VaultSecretsVerified int  `json:"vault_secrets_verified"`
		SchemaVersion        int  `json:"schema_version"`
	}
	if err := json.Unmarshal(drillRes.Data, &drillOut); err != nil {
		t.Fatalf("decode drill output: %v", err)
	}
	if !drillOut.IntegrityOK || !drillOut.ForeignKeysOK || drillOut.BlobCount != 1 || drillOut.VaultSecretsVerified != 1 || drillOut.SchemaVersion <= 0 {
		t.Fatalf("unexpected drill output: %+v", drillOut)
	}

	recordPath := filepath.Join(backupDir, storage.LastRestoreDrillFilename)
	info, err := os.Stat(recordPath)
	if err != nil {
		t.Fatalf("stat last-restore-drill.json: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("last-restore-drill.json mode = %o, want 0600", info.Mode().Perm())
	}
}
