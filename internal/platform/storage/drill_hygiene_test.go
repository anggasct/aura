package storage

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/sqlite"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type drillFixture struct {
	db           *sql.DB
	dbPath       string
	artifactRoot string
	backupDir    string
	vaultStore   *configcontrol.SecretStore
	blobDigest   string
}

func setupDrillFixture(t *testing.T) drillFixture {
	t.Helper()
	ctx := t.Context()
	root := t.TempDir()
	dbPath := filepath.Join(root, "aura.db")
	artifactRoot := filepath.Join(root, "artifacts")
	backupDir := filepath.Join(root, "backups")

	migrations, err := sqlite.History(turnstore.Schema(), Schema(), configcontrol.Schema())
	if err != nil {
		t.Fatalf("sqlite.History: %v", err)
	}
	db, err := sqlite.Open(ctx, dbPath, sqlite.Options{MaxOpenConnections: 2})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := sqlite.Migrate(ctx, db, migrations); err != nil {
		t.Fatalf("sqlite.Migrate: %v", err)
	}

	mustCreateSession(t, db, "sess-1")
	artifacts := NewArtifactStore(db, artifactRoot, 1<<20)
	blob, err := artifacts.Put(ctx, strings.NewReader("drill payload bytes"), &ArtifactMetadata{
		ID:        "art-drill-1",
		SessionID: "sess-1",
		Filename:  "drill.txt",
		MediaType: "text/plain",
	})
	if err != nil {
		t.Fatalf("Put artifact: %v", err)
	}

	seed := make([]byte, 32)
	for i := range seed {
		seed[i] = byte(i + 1)
	}
	if err := os.WriteFile(filepath.Join(root, backupIdentityKeyName), seed, 0o600); err != nil {
		t.Fatalf("write identity key: %v", err)
	}
	kek, err := secret.DeriveDefaultKEK(seed)
	if err != nil {
		t.Fatalf("DeriveDefaultKEK: %v", err)
	}
	vaultStore, err := configcontrol.NewSecretStore(db, configcontrol.SecretStoreOptions{KEK: kek})
	if err != nil {
		t.Fatalf("NewSecretStore: %v", err)
	}
	if _, err := vaultStore.Put(ctx, "openai_api_key", "sk-drill-secret-value-1234", configcontrol.MeshScopeGlobal, "owner"); err != nil {
		t.Fatalf("vault Put: %v", err)
	}

	return drillFixture{
		db:           db,
		dbPath:       dbPath,
		artifactRoot: artifactRoot,
		backupDir:    backupDir,
		vaultStore:   vaultStore,
		blobDigest:   blob.BlobDigest,
	}
}

func TestRunRestoreDrillPassesAndWritesRecordAndCleansTempDirs(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	fx := setupDrillFixture(t)
	fixedNow := time.Date(2026, 12, 20, 15, 30, 0, 0, time.UTC)

	rec, err := RunRestoreDrill(ctx, &RestoreDrillOptions{
		DB:            fx.db,
		ArtifactRoot:  fx.artifactRoot,
		BackupDir:     fx.backupDir,
		VaultVerifier: fx.vaultStore.VerifyRestoredDB,
		Now:           func() time.Time { return fixedNow },
	})
	if err != nil {
		t.Fatalf("RunRestoreDrill: %v", err)
	}
	if !rec.IntegrityOK || !rec.ForeignKeysOK {
		t.Fatalf("expected integrity and foreign keys ok: %+v", rec)
	}
	if rec.BlobCount != 1 {
		t.Fatalf("BlobCount = %d, want 1", rec.BlobCount)
	}
	if rec.VaultSecretsVerified != 1 {
		t.Fatalf("VaultSecretsVerified = %d, want 1", rec.VaultSecretsVerified)
	}
	if !rec.VerifiedAt.Equal(fixedNow) {
		t.Fatalf("VerifiedAt = %s, want %s", rec.VerifiedAt, fixedNow)
	}

	recordPath := filepath.Join(fx.backupDir, LastRestoreDrillFilename)
	info, err := os.Stat(recordPath)
	if err != nil {
		t.Fatalf("stat record file: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("record mode = %o, want 0600", info.Mode().Perm())
	}

	loaded, err := ReadLastRestoreDrill(fx.backupDir)
	if err != nil {
		t.Fatalf("ReadLastRestoreDrill: %v", err)
	}
	if loaded != rec {
		t.Fatalf("loaded record = %+v, want %+v", loaded, rec)
	}

	entries, err := os.ReadDir(fx.backupDir)
	if err != nil {
		t.Fatalf("readdir backupDir: %v", err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".restore-drill-") {
			t.Fatalf("leftover restore drill temp dir: %s", entry.Name())
		}
	}
}

func TestRunRestoreDrillFailsOnCorruptedBlobWithoutAdvancingRecord(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	fx := setupDrillFixture(t)
	firstNow := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)

	firstRec, err := RunRestoreDrill(ctx, &RestoreDrillOptions{
		DB:            fx.db,
		ArtifactRoot:  fx.artifactRoot,
		BackupDir:     fx.backupDir,
		VaultVerifier: fx.vaultStore.VerifyRestoredDB,
		Now:           func() time.Time { return firstNow },
	})
	if err != nil {
		t.Fatalf("initial RunRestoreDrill: %v", err)
	}

	var relPath string
	if err := fx.db.QueryRowContext(ctx, `SELECT relative_path FROM blob WHERE digest = ?`, fx.blobDigest).Scan(&relPath); err != nil {
		t.Fatalf("query blob path: %v", err)
	}
	blobPath := filepath.Join(fx.artifactRoot, filepath.FromSlash(relPath))
	if err := os.WriteFile(blobPath, []byte("corrupted bytes"), 0o600); err != nil {
		t.Fatalf("corrupt blob: %v", err)
	}

	secondNow := firstNow.Add(24 * time.Hour)
	_, err = RunRestoreDrill(ctx, &RestoreDrillOptions{
		DB:            fx.db,
		ArtifactRoot:  fx.artifactRoot,
		BackupDir:     fx.backupDir,
		VaultVerifier: fx.vaultStore.VerifyRestoredDB,
		Now:           func() time.Time { return secondNow },
	})
	if !fault.HasCode(err, ErrorCodeBackupInvalid) {
		t.Fatalf("corrupted blob drill error = %v, want backup_invalid", err)
	}

	loaded, err := ReadLastRestoreDrill(fx.backupDir)
	if err != nil {
		t.Fatalf("ReadLastRestoreDrill after failure: %v", err)
	}
	if !loaded.VerifiedAt.Equal(firstRec.VerifiedAt) {
		t.Fatalf("record advanced on failed drill: got %s, want %s", loaded.VerifiedAt, firstRec.VerifiedAt)
	}

	entries, err := os.ReadDir(fx.backupDir)
	if err != nil {
		t.Fatalf("readdir backupDir: %v", err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".restore-drill-") {
			t.Fatalf("leftover restore drill temp dir after failure: %s", entry.Name())
		}
	}
}

func TestRunRestoreDrillFailsOnVaultVerificationErrorWithoutAdvancingRecord(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	fx := setupDrillFixture(t)

	_, err := RunRestoreDrill(ctx, &RestoreDrillOptions{
		DB:           fx.db,
		ArtifactRoot: fx.artifactRoot,
		BackupDir:    fx.backupDir,
		VaultVerifier: func(context.Context, *sql.DB) (int, error) {
			return 0, errors.New("kek mismatch")
		},
	})
	if !fault.HasCode(err, ErrorCodeBackupInvalid) {
		t.Fatalf("vault failure error = %v, want backup_invalid", err)
	}
	if _, statErr := os.Stat(filepath.Join(fx.backupDir, LastRestoreDrillFilename)); !os.IsNotExist(statErr) {
		t.Fatalf("expected no last-restore-drill.json after failure, stat err = %v", statErr)
	}
}

func TestHygieneRunnerPeriodicLoopAndShutdown(t *testing.T) {
	t.Parallel()
	fx := setupDrillFixture(t)

	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		runner, err := NewHygieneRunner(&HygieneOptions{
			DB:                   fx.db,
			DBPath:               fx.dbPath,
			ArtifactRoot:         fx.artifactRoot,
			BackupDir:            fx.backupDir,
			VaultVerifier:        fx.vaultStore.VerifyRestoredDB,
			CheckpointInterval:   time.Second,
			RestoreDrillInterval: 2 * time.Second,
		})
		if err != nil {
			t.Fatalf("NewHygieneRunner: %v", err)
		}

		done := make(chan error, 1)
		go func() {
			done <- runner.Run(ctx)
		}()

		time.Sleep(2500 * time.Millisecond)
		synctest.Wait()

		cancel()
		synctest.Wait()

		if err := <-done; err != nil {
			t.Fatalf("HygieneRunner.Run: %v", err)
		}

		rec, err := ReadLastRestoreDrill(fx.backupDir)
		if err != nil {
			t.Fatalf("expected scheduled restore drill record: %v", err)
		}
		if !rec.IntegrityOK || rec.VaultSecretsVerified != 1 {
			t.Fatalf("unexpected scheduled drill record: %+v", rec)
		}
	})
}
