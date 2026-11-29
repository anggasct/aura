package storageops_test

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/storage"
	storageops "github.com/anggasct/aura/internal/platform/storage/ops"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func mustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	return raw
}

func TestStorageOperationsLifecycle(t *testing.T) {
	t.Parallel()
	if err := operation.ValidateCatalogs([]operation.Catalog{storageops.Catalog()}); err != nil {
		t.Fatalf("ValidateCatalogs: %v", err)
	}

	migrations, err := sqlite.History(turnstore.Schema(), storage.Schema())
	if err != nil {
		t.Fatalf("sqlite.History: %v", err)
	}

	root := t.TempDir()
	cfgVal := storage.Default()
	cfgVal.Path = filepath.Join(root, "aura.db")
	cfgVal.BackupDirectory = filepath.Join(root, "backups")
	cfg := &cfgVal
	db, err := storage.OpenAndMigrate(t.Context(), cfg, migrations)
	if err != nil {
		t.Fatalf("OpenAndMigrate: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	ops := storageops.NewOperations(&storageops.OperationDeps{
		Config: cfg,
		DB:     db,
	})
	bindings := map[string]operation.Handler{}
	for _, b := range ops.Bindings() {
		bindings[b.ID] = b.Handle
	}

	backupDir := filepath.Join(root, "snap-1")
	backupInput := mustJSON(t, map[string]any{"output": backupDir})
	res, err := bindings["storage.backup"](t.Context(), &operation.Call{Input: backupInput})
	if err != nil {
		t.Fatalf("storage.backup: %v", err)
	}
	var backupOut map[string]int
	if err := json.Unmarshal(res.Data, &backupOut); err != nil {
		t.Fatalf("unmarshal backup output: %v", err)
	}
	if backupOut["verified_blobs"] != 0 {
		t.Fatalf("verified_blobs = %d, want 0", backupOut["verified_blobs"])
	}

	verifyInput := mustJSON(t, map[string]any{"input": backupDir})
	res, err = bindings["storage.verify"](t.Context(), &operation.Call{Input: verifyInput})
	if err != nil {
		t.Fatalf("storage.verify: %v", err)
	}
	var verifyOut map[string]int
	if err := json.Unmarshal(res.Data, &verifyOut); err != nil {
		t.Fatalf("unmarshal verify output: %v", err)
	}
	if verifyOut["checksum_mismatches"] != 0 || verifyOut["missing_blobs"] != 0 {
		t.Fatalf("unexpected verify report: %+v", verifyOut)
	}

	res, err = bindings["storage.reconcile"](t.Context(), &operation.Call{Input: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatalf("storage.reconcile: %v", err)
	}
	var reconcileOut map[string]int
	if err := json.Unmarshal(res.Data, &reconcileOut); err != nil {
		t.Fatalf("unmarshal reconcile output: %v", err)
	}
	if reconcileOut["missing_blobs"] != 0 || reconcileOut["corrupted_blobs"] != 0 || reconcileOut["orphan_files"] != 0 {
		t.Fatalf("unexpected reconcile report: %+v", reconcileOut)
	}

	if _, err := bindings["storage.gc"](t.Context(), &operation.Call{Input: json.RawMessage(`{"before":"not-a-timestamp"}`)}); err == nil {
		t.Fatal("storage.gc with invalid before: expected error, got nil")
	}
	res, err = bindings["storage.gc"](t.Context(), &operation.Call{Input: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatalf("storage.gc: %v", err)
	}
	var gcOut map[string]int64
	if err := json.Unmarshal(res.Data, &gcOut); err != nil {
		t.Fatalf("unmarshal gc output: %v", err)
	}
	if gcOut["deleted_blobs"] != 0 {
		t.Fatalf("deleted_blobs = %d, want 0", gcOut["deleted_blobs"])
	}

	if err := db.Close(); err != nil {
		t.Fatalf("close db before restore: %v", err)
	}
	offlineOps := storageops.NewOperations(&storageops.OperationDeps{
		Config:     cfg,
		Migrations: migrations,
	})
	offlineBindings := map[string]operation.Handler{}
	for _, b := range offlineOps.Bindings() {
		offlineBindings[b.ID] = b.Handle
	}

	restoreNoForce := mustJSON(t, map[string]any{"input": backupDir, "force": false})
	if _, err := offlineBindings["storage.restore"](t.Context(), &operation.Call{Input: restoreNoForce}); err == nil {
		t.Fatal("storage.restore without force over existing db: expected error, got nil")
	}
	restoreForce := mustJSON(t, map[string]any{"input": backupDir, "force": true})
	if _, err := offlineBindings["storage.restore"](t.Context(), &operation.Call{Input: restoreForce}); err != nil {
		t.Fatalf("storage.restore with force: %v", err)
	}

	res, err = offlineBindings["storage.upgrade"](t.Context(), &operation.Call{Input: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatalf("storage.upgrade: %v", err)
	}
	var upgradeOut map[string]string
	if err := json.Unmarshal(res.Data, &upgradeOut); err != nil {
		t.Fatalf("unmarshal upgrade output: %v", err)
	}
	if upgradeOut["status"] != "ok" {
		t.Fatalf("upgrade status = %q, want ok", upgradeOut["status"])
	}
}
