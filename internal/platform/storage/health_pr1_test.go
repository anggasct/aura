package storage

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/sqlite"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func insertTestSession(ctx context.Context, t *testing.T, db *sql.DB, id string) {
	t.Helper()
	sess := newSession(id)
	if err := turnstore.NewSessionService(db).Create(ctx, &sess); err != nil {
		t.Fatalf("create session %s: %v", id, err)
	}
}

func TestV2CompleteBackupAndExactRestoreToEmptyServer(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	srcRoot := t.TempDir()
	dbPath := filepath.Join(srcRoot, "aura.db")
	configPath := filepath.Join(srcRoot, "config.yaml")

	migrations, err := sqlite.History(turnstore.Schema(), Schema(), configcontrol.Schema())
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	db, err := sqlite.OpenAndMigrate(ctx, dbPath, sqlite.Options{MaxOpenConnections: 1}, migrations)
	if err != nil {
		t.Fatalf("OpenAndMigrate: %v", err)
	}
	defer func() { _ = db.Close() }()

	insertTestSession(ctx, t, db, "sess-1")
	artifacts := NewArtifactStore(db, srcRoot, 10<<20)
	art, err := artifacts.Put(ctx, strings.NewReader("important-file-contents"), &ArtifactMetadata{
		ID: "art-1", SessionID: "sess-1", Filename: "doc.txt", MediaType: "text/plain",
	})
	if err != nil {
		t.Fatalf("Put artifact: %v", err)
	}

	seed := bytes.Repeat([]byte{0x5A}, 32)
	if err := os.WriteFile(filepath.Join(srcRoot, backupIdentityKeyName), seed, 0o600); err != nil {
		t.Fatalf("write identity key: %v", err)
	}
	for _, k := range []string{backupOperationConfirmKeyName, backupVAPIDKeyName, backupAstralKeyName, backupConstitutionAnchorName} {
		if err := os.WriteFile(filepath.Join(srcRoot, k), []byte("key-data-"+k), 0o600); err != nil {
			t.Fatalf("write %s: %v", k, err)
		}
	}
	circleRaw := `{"owner_deks":{"owner-1":{"private_self":"RAW_SECRET_DEK_MUST_BE_STRIPPED"}},"wrapped_preserve_deks":{"owner-1":{"spouse_family":{"ciphertext":"wrapped-ok"}}}}`
	if err := os.WriteFile(filepath.Join(srcRoot, backupCircleKeysName), []byte(circleRaw), 0o600); err != nil {
		t.Fatalf("write circle-keys.json: %v", err)
	}
	if err := os.WriteFile(configPath, []byte("version: 1\n"), 0o600); err != nil {
		t.Fatalf("write config.yaml: %v", err)
	}
	if err := os.WriteFile(filepath.Join(srcRoot, "prices.yaml"), []byte("prices: {}\n"), 0o600); err != nil {
		t.Fatalf("write prices.yaml: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(srcRoot, "skills", "demo"), 0o700); err != nil {
		t.Fatalf("mkdir skills: %v", err)
	}
	if err := os.WriteFile(filepath.Join(srcRoot, "skills", "demo", "SKILL.md"), []byte("# Demo\n"), 0o600); err != nil {
		t.Fatalf("write skill: %v", err)
	}

	matrixPath := filepath.Join(srcRoot, backupMatrixE2EEFilename)
	matrixDB, err := sqlite.Open(ctx, matrixPath, sqlite.Options{MaxOpenConnections: 1})
	if err != nil {
		t.Fatalf("open matrix db: %v", err)
	}
	if _, err := matrixDB.ExecContext(ctx, `CREATE TABLE matrix_media_dedupe (id TEXT PRIMARY KEY, artifact_ref_id TEXT NOT NULL); INSERT INTO matrix_media_dedupe VALUES ('m1', 'art-1')`); err != nil {
		t.Fatalf("seed matrix db: %v", err)
	}
	if err := matrixDB.Close(); err != nil {
		t.Fatalf("close matrix db: %v", err)
	}

	kek, err := secret.DeriveDefaultKEK(seed)
	if err != nil {
		t.Fatalf("DeriveDefaultKEK: %v", err)
	}
	ss, err := configcontrol.NewSecretStore(db, configcontrol.SecretStoreOptions{KEK: kek})
	if err != nil {
		t.Fatalf("NewSecretStore: %v", err)
	}
	if _, err := ss.Put(ctx, "openai_key", "sk-test-complete-backup-123", configcontrol.MeshScopeGlobal, "owner"); err != nil {
		t.Fatalf("vault Put: %v", err)
	}

	backupDir := filepath.Join(t.TempDir(), BackupSnapshotDirNameForKind(time.Now().UTC(), BackupKindNightly))
	manifest, err := BackupV2(ctx, db, backupDir, &BackupOptions{
		Kind:              BackupKindNightly,
		DataRoot:          srcRoot,
		ConfigPath:        configPath,
		AuraVersion:       "1.2.3",
		ServerID:          "sha256:server1",
		KnownOrigins:      []string{"https://aura.example.com"},
		KEKSource:         BackupKEKSourceIdentity,
		SkipDiskPreflight: true,
	})
	if err != nil {
		t.Fatalf("BackupV2: %v", err)
	}
	if manifest.Version != BackupManifestVersion2 || manifest.KEKFingerprint == "" {
		t.Fatalf("unexpected v2 manifest: %+v", manifest)
	}

	strippedCircle, err := os.ReadFile(filepath.Join(backupDir, backupKeysSubdir, backupCircleKeysName))
	if err != nil {
		t.Fatalf("read backed-up circle-keys.json: %v", err)
	}
	if strings.Contains(string(strippedCircle), "RAW_SECRET_DEK_MUST_BE_STRIPPED") || strings.Contains(string(strippedCircle), "owner_deks") {
		t.Fatalf("circle-keys.json leaked raw owner_deks: %s", strippedCircle)
	}
	if !strings.Contains(string(strippedCircle), "wrapped-ok") {
		t.Fatalf("circle-keys.json lost wrapped_preserve_deks: %s", strippedCircle)
	}

	report, err := VerifyBackupSet(ctx, backupDir, srcRoot, VerifyBackupOptions{
		LiveDB:         db,
		UpdateManifest: true,
	})
	if err != nil {
		t.Fatalf("VerifyBackupSet: %v", err)
	}
	if report.Status != BackupVerificationOK || report.VerifiedVaultRows != 1 || report.VerifiedBlobs != 1 {
		t.Fatalf("unexpected verify report: %+v", report)
	}

	dstRoot := filepath.Join(t.TempDir(), "restored-data")
	if err := os.MkdirAll(dstRoot, 0o700); err != nil {
		t.Fatalf("mkdir dstRoot: %v", err)
	}
	dstDBPath := filepath.Join(dstRoot, "aura.db")
	dstConfigPath := filepath.Join(dstRoot, "config-restored.yaml")
	if _, err := Restore(ctx, backupDir, srcRoot, dstDBPath, RestoreOptions{Exact: true, ConfigPath: dstConfigPath}); err != nil {
		t.Fatalf("Restore exact: %v", err)
	}
	if cfgData, err := os.ReadFile(dstConfigPath); err != nil || string(cfgData) != "version: 1\n" {
		t.Fatalf("restored config.yaml mismatch: data=%q err=%v", cfgData, err)
	}

	restoredSeed, err := os.ReadFile(filepath.Join(dstRoot, backupIdentityKeyName))
	if err != nil || !bytes.Equal(restoredSeed, seed) {
		t.Fatalf("restored identity key mismatch: err=%v", err)
	}
	restoredDB, err := sqlite.OpenReadOnly(ctx, dstDBPath)
	if err != nil {
		t.Fatalf("open restored db: %v", err)
	}
	defer func() { _ = restoredDB.Close() }()
	restoredKEK, err := secret.DeriveDefaultKEK(restoredSeed)
	if err != nil {
		t.Fatalf("DeriveDefaultKEK restored: %v", err)
	}
	restoredSS, err := configcontrol.NewSecretStore(restoredDB, configcontrol.SecretStoreOptions{KEK: restoredKEK})
	if err != nil {
		t.Fatalf("NewSecretStore restored: %v", err)
	}
	gotSecret, err := restoredSS.Get(ctx, "openai_key")
	if err != nil || gotSecret != "sk-test-complete-backup-123" {
		t.Fatalf("restored secret = (%q, %v), want sk-test-complete-backup-123", gotSecret, err)
	}
	if _, err := os.Stat(filepath.Join(dstRoot, backupMatrixE2EEFilename)); err != nil {
		t.Fatalf("restored matrix_e2ee.db missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dstRoot, "skills", "demo", "SKILL.md")); err != nil {
		t.Fatalf("restored skill missing: %v", err)
	}
	if art.BlobDigest == "" {
		t.Fatal("expected artifact blob digest")
	}
}

func TestHardErasureVsBackupPinnedRetention(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	root := t.TempDir()
	dbPath := filepath.Join(root, "aura.db")
	backupRoot := filepath.Join(root, "backups")
	migrations, err := sqlite.History(turnstore.Schema(), Schema())
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	db, err := sqlite.OpenAndMigrate(ctx, dbPath, sqlite.Options{MaxOpenConnections: 1}, migrations)
	if err != nil {
		t.Fatalf("OpenAndMigrate: %v", err)
	}
	defer func() { _ = db.Close() }()

	insertTestSession(ctx, t, db, "sess-1")
	store := NewArtifactStore(db, root, 10<<20)
	pinnedArt, err := store.Put(ctx, strings.NewReader("routine-delete-pinned"), &ArtifactMetadata{
		ID: "art-pinned", SessionID: "sess-1", Filename: "p.txt", MediaType: "text/plain",
	})
	if err != nil {
		t.Fatalf("Put pinned: %v", err)
	}
	erasedArt, err := store.Put(ctx, strings.NewReader("hard-erased-secret"), &ArtifactMetadata{
		ID: "art-erased", SessionID: "sess-1", Filename: "e.txt", MediaType: "text/plain",
	})
	if err != nil {
		t.Fatalf("Put erased: %v", err)
	}

	b1Dir := filepath.Join(backupRoot, BackupSnapshotDirNameForKind(time.Date(2026, 12, 20, 3, 0, 0, 0, time.UTC), BackupKindNightly))
	if _, err := BackupV2(ctx, db, b1Dir, &BackupOptions{Kind: BackupKindNightly, DataRoot: root, SkipDiskPreflight: true}); err != nil {
		t.Fatalf("BackupV2: %v", err)
	}
	if _, err := VerifyBackupSet(ctx, b1Dir, root, VerifyBackupOptions{LiveDB: db, UpdateManifest: true}); err != nil {
		t.Fatalf("VerifyBackupSet initial: %v", err)
	}

	if err := store.Unlink(ctx, pinnedArt.ID); err != nil {
		t.Fatalf("Unlink pinned: %v", err)
	}
	collReport, err := CollectWithBackupDir(ctx, db, root, backupRoot, time.Now().UTC().Add(time.Hour))
	if err != nil {
		t.Fatalf("CollectWithBackupDir: %v", err)
	}
	if collReport.DeletedBlobs != 0 || collReport.PinnedBlobs != 1 {
		t.Fatalf("expected pinned blob spared by Collect, got %+v", collReport)
	}
	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(blobRelativePath(pinnedArt.BlobDigest)))); err != nil {
		t.Fatalf("pinned blob file must remain on disk: %v", err)
	}

	if err := EraseBlob(ctx, db, root, erasedArt.BlobDigest, EraseReasonPrincipalErase); err != nil {
		t.Fatalf("EraseBlob: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(blobRelativePath(erasedArt.BlobDigest)))); !os.IsNotExist(err) {
		t.Fatalf("hard-erased blob must be deleted immediately, stat err=%v", err)
	}

	vReport, err := VerifyBackupSet(ctx, b1Dir, root, VerifyBackupOptions{LiveDB: db})
	if err != nil {
		t.Fatalf("VerifyBackupSet after hard erasure: %v", err)
	}
	if vReport.Status != BackupVerificationOK || vReport.SkippedErasedBlobs != 1 || vReport.VerifiedBlobs != 1 {
		t.Fatalf("expected backup valid with 1 skipped erased blob, got %+v", vReport)
	}

	corruptDir := filepath.Join(backupRoot, BackupSnapshotDirNameForKind(time.Date(2026, 12, 21, 3, 0, 0, 0, time.UTC), BackupKindNightly))
	if err := os.MkdirAll(corruptDir, 0o700); err != nil {
		t.Fatalf("mkdir corruptDir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(corruptDir, backupManifestFilename), []byte("{corrupt"), 0o600); err != nil {
		t.Fatalf("write corrupt manifest: %v", err)
	}
	if _, err := CollectWithBackupDir(ctx, db, root, backupRoot, time.Now().UTC().Add(time.Hour)); err == nil {
		t.Fatal("expected CollectWithBackupDir to fail closed on unreadable kept backup manifest")
	}
	_ = os.RemoveAll(corruptDir)

	for i := range 3 {
		bDir := filepath.Join(backupRoot, BackupSnapshotDirNameForKind(time.Date(2026, 12, 22+i, 3, 0, 0, 0, time.UTC), BackupKindNightly))
		if _, err := BackupV2(ctx, db, bDir, &BackupOptions{Kind: BackupKindNightly, DataRoot: root, SkipDiskPreflight: true}); err != nil {
			t.Fatalf("BackupV2 #%d: %v", i, err)
		}
		if _, err := VerifyBackupSet(ctx, bDir, root, VerifyBackupOptions{LiveDB: db, UpdateManifest: true}); err != nil {
			t.Fatalf("VerifyBackupSet #%d: %v", i, err)
		}
	}
	pruned, err := PruneBackupsByPolicy(ctx, backupRoot, DefaultRetentionPolicy(3), func(cCtx context.Context) error {
		_, cErr := CollectWithBackupDir(cCtx, db, root, backupRoot, time.Now().UTC().Add(time.Hour))
		return cErr
	})
	if err != nil {
		t.Fatalf("PruneBackupsByPolicy: %v", err)
	}
	if pruned != 1 {
		t.Fatalf("pruned = %d, want 1", pruned)
	}
	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(blobRelativePath(pinnedArt.BlobDigest)))); !os.IsNotExist(err) {
		t.Fatalf("expected pinned blob reclaimed immediately after last backup referencing it was pruned, err=%v", err)
	}
}

func TestVerifyBackupSetCorruptionMatrixMarksDamaged(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	makeGoodBackup := func(t *testing.T) (root, backupDir, blobPath string, db *sql.DB) {
		t.Helper()
		root = t.TempDir()
		dbPath := filepath.Join(root, "aura.db")
		migrations, err := sqlite.History(turnstore.Schema(), Schema(), configcontrol.Schema())
		if err != nil {
			t.Fatalf("History: %v", err)
		}
		db, err = sqlite.OpenAndMigrate(ctx, dbPath, sqlite.Options{MaxOpenConnections: 1}, migrations)
		if err != nil {
			t.Fatalf("OpenAndMigrate: %v", err)
		}
		t.Cleanup(func() { _ = db.Close() })
		insertTestSession(ctx, t, db, "sess-1")
		store := NewArtifactStore(db, root, 10<<20)
		art, err := store.Put(ctx, strings.NewReader("verify-matrix-blob"), &ArtifactMetadata{
			ID: "art-m", SessionID: "sess-1", Filename: "m.txt", MediaType: "text/plain",
		})
		if err != nil {
			t.Fatalf("Put: %v", err)
		}
		seed := bytes.Repeat([]byte{0x33}, 32)
		if err := os.WriteFile(filepath.Join(root, backupIdentityKeyName), seed, 0o600); err != nil {
			t.Fatalf("write key: %v", err)
		}
		kek, err := secret.DeriveDefaultKEK(seed)
		if err != nil {
			t.Fatalf("DeriveDefaultKEK: %v", err)
		}
		ss, err := configcontrol.NewSecretStore(db, configcontrol.SecretStoreOptions{KEK: kek})
		if err != nil {
			t.Fatalf("NewSecretStore: %v", err)
		}
		if _, err := ss.Put(ctx, "api_key", "sk-matrix-1234", configcontrol.MeshScopeGlobal, "owner"); err != nil {
			t.Fatalf("vault Put: %v", err)
		}
		matrixDB, err := sqlite.Open(ctx, filepath.Join(root, backupMatrixE2EEFilename), sqlite.Options{MaxOpenConnections: 1})
		if err != nil {
			t.Fatalf("open matrix: %v", err)
		}
		_, _ = matrixDB.ExecContext(ctx, `CREATE TABLE t (id TEXT PRIMARY KEY); INSERT INTO t VALUES ('1')`)
		_ = matrixDB.Close()

		backupDir = filepath.Join(t.TempDir(), BackupSnapshotDirName(time.Now().UTC()))
		if _, err := BackupV2(ctx, db, backupDir, &BackupOptions{
			Kind:              BackupKindNightly,
			DataRoot:          root,
			SkipDiskPreflight: true,
		}); err != nil {
			t.Fatalf("BackupV2: %v", err)
		}
		return root, backupDir, filepath.Join(root, filepath.FromSlash(blobRelativePath(art.BlobDigest))), db
	}

	flipByte := func(t *testing.T, p string) {
		t.Helper()
		raw, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("read %s: %v", p, err)
		}
		raw[len(raw)/2] ^= 0xFF
		if err := os.WriteFile(p, raw, 0o600); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
	}

	cases := []struct {
		name    string
		corrupt func(t *testing.T, root, backupDir, blobPath string)
	}{
		{
			name: "flip aura.db",
			corrupt: func(t *testing.T, _, backupDir, _ string) {
				flipByte(t, filepath.Join(backupDir, backupDatabaseFilename))
			},
		},
		{
			name: "flip matrix_e2ee.db",
			corrupt: func(t *testing.T, _, backupDir, _ string) {
				flipByte(t, filepath.Join(backupDir, backupMatrixE2EEFilename))
			},
		},
		{
			name: "flip blob",
			corrupt: func(t *testing.T, _, _, blobPath string) {
				flipByte(t, blobPath)
			},
		},
		{
			name: "flip key file",
			corrupt: func(t *testing.T, _, backupDir, _ string) {
				flipByte(t, filepath.Join(backupDir, backupKeysSubdir, backupIdentityKeyName))
			},
		},
		{
			name: "missing files.json",
			corrupt: func(t *testing.T, _, backupDir, _ string) {
				_ = os.Remove(filepath.Join(backupDir, backupFilesFilename))
			},
		},
		{
			name: "symlink inside backup",
			corrupt: func(t *testing.T, _, backupDir, _ string) {
				_ = os.Symlink("/etc/passwd", filepath.Join(backupDir, "evil-link"))
			},
		},
		{
			name: "truncated manifest",
			corrupt: func(t *testing.T, _, backupDir, _ string) {
				_ = os.WriteFile(filepath.Join(backupDir, backupManifestFilename), []byte(`{"version":2`), 0o600)
			},
		},
	}
	if runtime.GOOS != "windows" {
		cases = append(cases, struct {
			name    string
			corrupt func(t *testing.T, root, backupDir, blobPath string)
		}{
			name: "unsafe key permissions",
			corrupt: func(t *testing.T, _, backupDir, _ string) {
				_ = os.Chmod(filepath.Join(backupDir, backupKeysSubdir, backupIdentityKeyName), 0o644)
			},
		})
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root, backupDir, blobPath, db := makeGoodBackup(t)
			tc.corrupt(t, root, backupDir, blobPath)
			rep, err := VerifyBackupSet(ctx, backupDir, root, VerifyBackupOptions{LiveDB: db, UpdateManifest: true})
			if err == nil && rep.Status == BackupVerificationOK {
				t.Fatalf("case %q: expected damaged status or error, got ok (%+v)", tc.name, rep)
			}
			if rep.Status != BackupVerificationDamaged {
				t.Fatalf("case %q: status = %q, want %q", tc.name, rep.Status, BackupVerificationDamaged)
			}
			if tc.name == "symlink inside backup" || tc.name == "unsafe key permissions" {
				persisted, mErr := ReadBackupManifest(backupDir)
				if mErr != nil {
					t.Fatalf("case %q: expected readable manifest after damaged mark: %v", tc.name, mErr)
				}
				if persisted.Verification.Status != BackupVerificationDamaged || persisted.Verification.FailureReason == "" {
					t.Fatalf("case %q: expected persisted damaged manifest, got %+v", tc.name, persisted.Verification)
				}
			}
			if _, rErr := Restore(ctx, backupDir, root, filepath.Join(t.TempDir(), "out.db"), RestoreOptions{Exact: true}); rErr == nil {
				t.Fatalf("case %q: Restore should reject damaged backup", tc.name)
			}
		})
	}
}

func TestDBLockExclusiveFencingAndCrashRecoveryAtAllSevenPhases(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	lockDir := t.TempDir()
	lock, err := AcquireDBLock(lockDir)
	if err != nil {
		t.Fatalf("AcquireDBLock: %v", err)
	}
	if _, err := TryAcquireDBLock(lockDir); !fault.HasCode(err, ErrorCodeRestoreBusy) {
		t.Fatalf("TryAcquireDBLock while held = %v, want ErrorCodeRestoreBusy", err)
	}
	if locked, err := ProbeDBLock(lockDir); err != nil || !locked {
		t.Fatalf("ProbeDBLock while held = (%v, %v), want (true, nil)", locked, err)
	}
	if err := lock.DowngradeShared(); err != nil {
		t.Fatalf("DowngradeShared: %v", err)
	}
	if locked, err := ProbeDBLock(lockDir); err != nil || locked {
		t.Fatalf("ProbeDBLock while shared = (%v, %v), want (false, nil)", locked, err)
	}
	if _, err := TryAcquireDBLock(lockDir); !fault.HasCode(err, ErrorCodeRestoreBusy) {
		t.Fatalf("TryAcquireDBLock while shared = %v, want ErrorCodeRestoreBusy", err)
	}
	if err := lock.UpgradeExclusive(); err != nil {
		t.Fatalf("UpgradeExclusive: %v", err)
	}
	if locked, err := ProbeDBLock(lockDir); err != nil || !locked {
		t.Fatalf("ProbeDBLock after re-upgrade = (%v, %v), want (true, nil)", locked, err)
	}
	if err := lock.Release(); err != nil {
		t.Fatalf("Release: %v", err)
	}
	if locked, err := ProbeDBLock(lockDir); err != nil || locked {
		t.Fatalf("ProbeDBLock after release = (%v, %v), want (false, nil)", locked, err)
	}

	stopPhases := []RestorePhase{
		PhaseStaged,
		PhaseMergedVerified,
		PhaseSwappingDB,
		PhaseSwappingFiles,
		PhaseBootVerifying,
	}
	for _, stopPhase := range stopPhases {
		t.Run("crash_at_"+string(stopPhase), func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			backupRoot := filepath.Join(root, "backups")
			dbPath := filepath.Join(root, "aura.db")
			migrations, err := sqlite.History(turnstore.Schema(), Schema(), configcontrol.Schema())
			if err != nil {
				t.Fatalf("History: %v", err)
			}
			db, err := sqlite.OpenAndMigrate(ctx, dbPath, sqlite.Options{MaxOpenConnections: 1}, migrations)
			if err != nil {
				t.Fatalf("OpenAndMigrate: %v", err)
			}
			insertTestSession(ctx, t, db, "sess-old")
			bID := BackupSnapshotDirNameForKind(time.Date(2026, 12, 25, 3, 0, 0, 0, time.UTC), BackupKindNightly)
			bDir := filepath.Join(backupRoot, bID)
			if _, err := BackupV2(ctx, db, bDir, &BackupOptions{Kind: BackupKindNightly, DataRoot: root, SkipDiskPreflight: true}); err != nil {
				t.Fatalf("BackupV2: %v", err)
			}
			manifestSHA, _ := ManifestSHA256(bDir)
			insertTestSession(ctx, t, db, "sess-new")
			beforeID := BackupSnapshotDirNameForKind(time.Date(2026, 12, 25, 4, 0, 0, 0, time.UTC), BackupKindBeforeGoingBack)
			if _, err := BackupV2(ctx, db, filepath.Join(backupRoot, beforeID), &BackupOptions{Kind: BackupKindBeforeGoingBack, DataRoot: root, SkipDiskPreflight: true}); err != nil {
				t.Fatalf("BackupV2 before_going_back: %v", err)
			}
			_ = db.Close()

			if err := WriteRestoreRequest(root, &RestoreRequest{
				BackupID:       bID,
				ManifestSHA256: manifestSHA,
				BeforeBackupID: beforeID,
				Mode:           RestoreModeInPlace,
			}); err != nil {
				t.Fatalf("WriteRestoreRequest: %v", err)
			}

			if _, err := ExecuteOrResumeRestore(ctx, &RestoreEngineOptions{
				DataRoot:       root,
				BackupDir:      backupRoot,
				ArtifactRoot:   root,
				Migrations:     migrations,
				StopAfterPhase: stopPhase,
			}); err != nil {
				t.Fatalf("ExecuteOrResumeRestore(stop=%s): %v", stopPhase, err)
			}

			st, err := ExecuteOrResumeRestore(ctx, &RestoreEngineOptions{
				DataRoot:     root,
				BackupDir:    backupRoot,
				ArtifactRoot: root,
				Migrations:   migrations,
			})
			if err != nil {
				t.Fatalf("resume after %s: %v", stopPhase, err)
			}
			if st.Phase != PhaseBootVerifying {
				t.Fatalf("phase after resume = %q, want %q", st.Phase, PhaseBootVerifying)
			}
			doneSt, err := MarkRestoreBootVerified(root)
			if err != nil || doneSt.Phase != PhaseDone {
				t.Fatalf("MarkRestoreBootVerified = (%+v, %v), want done", doneSt, err)
			}

			checkDB, err := sqlite.OpenReadOnly(ctx, dbPath)
			if err != nil {
				t.Fatalf("open final db: %v", err)
			}
			defer func() { _ = checkDB.Close() }()
			integrity, err := sqlite.VerifyIntegrity(ctx, checkDB)
			if err != nil || !integrity.IntegrityOK || !integrity.ForeignKeysOK {
				t.Fatalf("final integrity failed: %+v, err=%v", integrity, err)
			}
			var count int
			_ = checkDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM session WHERE id = 'sess-new'`).Scan(&count)
			if count != 0 {
				t.Fatalf("expected sess-new gone after restore, count=%d", count)
			}
		})
	}

	t.Run("crash_between_rename1_and_rename2_and_revert_on_2nd_boot_fail", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		backupRoot := filepath.Join(root, "backups")
		dbPath := filepath.Join(root, "aura.db")
		migrations, err := sqlite.History(turnstore.Schema(), Schema(), configcontrol.Schema())
		if err != nil {
			t.Fatalf("History: %v", err)
		}
		db, err := sqlite.OpenAndMigrate(ctx, dbPath, sqlite.Options{MaxOpenConnections: 1}, migrations)
		if err != nil {
			t.Fatalf("OpenAndMigrate: %v", err)
		}
		insertTestSession(ctx, t, db, "sess-old")
		bID := BackupSnapshotDirNameForKind(time.Date(2026, 12, 25, 3, 0, 0, 0, time.UTC), BackupKindNightly)
		bDir := filepath.Join(backupRoot, bID)
		if _, err := BackupV2(ctx, db, bDir, &BackupOptions{Kind: BackupKindNightly, DataRoot: root, SkipDiskPreflight: true}); err != nil {
			t.Fatalf("BackupV2: %v", err)
		}
		manifestSHA, _ := ManifestSHA256(bDir)
		insertTestSession(ctx, t, db, "sess-live-keep-on-revert")
		_ = db.Close()

		if err := WriteRestoreRequest(root, &RestoreRequest{
			BackupID:       bID,
			ManifestSHA256: manifestSHA,
			Mode:           RestoreModeInPlace,
		}); err != nil {
			t.Fatalf("WriteRestoreRequest: %v", err)
		}
		if _, err := ExecuteOrResumeRestore(ctx, &RestoreEngineOptions{
			DataRoot:       root,
			BackupDir:      backupRoot,
			ArtifactRoot:   root,
			Migrations:     migrations,
			StopAfterPhase: PhaseSwappingDB,
		}); err != nil {
			t.Fatalf("stop at swapping_db: %v", err)
		}

		if err := os.Rename(dbPath, dbPath+".prev"); err != nil {
			t.Fatalf("simulate rename 1: %v", err)
		}
		if _, err := os.Stat(dbPath); !os.IsNotExist(err) {
			t.Fatalf("expected aura.db absent between rename 1 and rename 2")
		}

		st, err := ExecuteOrResumeRestore(ctx, &RestoreEngineOptions{
			DataRoot:     root,
			BackupDir:    backupRoot,
			ArtifactRoot: root,
			Migrations:   migrations,
		})
		if err != nil || st.Phase != PhaseBootVerifying || st.BootAttempts != 1 {
			t.Fatalf("resume between rename1/2 = (%+v, %v)", st, err)
		}

		st2, err := ExecuteOrResumeRestore(ctx, &RestoreEngineOptions{
			DataRoot:     root,
			BackupDir:    backupRoot,
			ArtifactRoot: root,
			Migrations:   migrations,
		})
		if err != nil || st2.Phase != PhaseBootVerifying || st2.BootAttempts != 2 {
			t.Fatalf("2nd boot attempt = (%+v, %v)", st2, err)
		}

		st3, err := ExecuteOrResumeRestore(ctx, &RestoreEngineOptions{
			DataRoot:     root,
			BackupDir:    backupRoot,
			ArtifactRoot: root,
			Migrations:   migrations,
		})
		if err != nil || st3.Phase != PhaseReverted {
			t.Fatalf("auto-revert after 2nd boot failure = (%+v, %v), want reverted", st3, err)
		}
		if st3.DataEpochAfter <= st.DataEpochAfter {
			t.Fatalf("expected data_epoch bumped on revert: before=%d after=%d", st.DataEpochAfter, st3.DataEpochAfter)
		}

		revertedDB, err := sqlite.OpenReadOnly(ctx, dbPath)
		if err != nil {
			t.Fatalf("open reverted db: %v", err)
		}
		defer func() { _ = revertedDB.Close() }()
		var count int
		_ = revertedDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM session WHERE id = 'sess-live-keep-on-revert'`).Scan(&count)
		if count != 1 {
			t.Fatalf("expected live session restored on auto-revert, count=%d", count)
		}
	})
}

func TestPreviewBackupRestoreExactDiffAndMissingKeys(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	root := t.TempDir()
	dbPath := filepath.Join(root, "aura.db")
	migrations, err := sqlite.History(turnstore.Schema(), Schema(), configcontrol.Schema())
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	db, err := sqlite.OpenAndMigrate(ctx, dbPath, sqlite.Options{MaxOpenConnections: 1}, migrations)
	if err != nil {
		t.Fatalf("OpenAndMigrate: %v", err)
	}
	defer func() { _ = db.Close() }()

	insertTestSession(ctx, t, db, "sess-1")
	insertTestSession(ctx, t, db, "sess-deleted-later")
	bDir := filepath.Join(t.TempDir(), BackupSnapshotDirName(time.Now().UTC()))
	if _, err := BackupV2(ctx, db, bDir, &BackupOptions{Kind: BackupKindNightly, DataRoot: root, SkipDiskPreflight: true}); err != nil {
		t.Fatalf("BackupV2: %v", err)
	}

	insertTestSession(ctx, t, db, "sess-added-after-1")
	insertTestSession(ctx, t, db, "sess-added-after-2")
	if _, err := db.ExecContext(ctx, `DELETE FROM session WHERE id = 'sess-deleted-later'`); err != nil {
		t.Fatalf("delete session: %v", err)
	}

	preview, err := PreviewBackupRestore(ctx, db, bDir, root, &RestoreEngineOptions{
		DataRoot:     root,
		ArtifactRoot: root,
		Migrations:   migrations,
		ClampConfig: func(_, _ string) (string, []ClampedSettingNote, error) {
			return `{"models":{"api_key_ref":"vault://rotated_key"}}`, []ClampedSettingNote{{Path: "security.approval_mode", Reason: "kept strict"}}, nil
		},
	})
	if err != nil {
		t.Fatalf("PreviewBackupRestore: %v", err)
	}
	if !preview.Usable {
		t.Fatalf("expected usable preview, got %+v", preview)
	}
	if preview.Missing.Sessions != 2 {
		t.Fatalf("preview.Missing.Sessions = %d, want 2", preview.Missing.Sessions)
	}
	if preview.ComesBack.Sessions != 1 {
		t.Fatalf("preview.ComesBack.Sessions = %d, want 1", preview.ComesBack.Sessions)
	}
	raw, err := json.Marshal(preview)
	if err != nil || len(raw) == 0 {
		t.Fatalf("marshal preview failed: %v", err)
	}
}

func TestRevertRestoreInProcessRevertsSidecarsFromBeforeGoingBack(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	root := t.TempDir()
	backupRoot := filepath.Join(root, "backups")
	dbPath := filepath.Join(root, "aura.db")
	migrations, err := sqlite.History(turnstore.Schema(), Schema(), configcontrol.Schema())
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	db, err := sqlite.OpenAndMigrate(ctx, dbPath, sqlite.Options{MaxOpenConnections: 1}, migrations)
	if err != nil {
		t.Fatalf("OpenAndMigrate: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(root, "skills", "alpha"), 0o700); err != nil {
		t.Fatalf("mkdir skills: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "skills", "alpha", "SKILL.md"), []byte("v1-backup"), 0o600); err != nil {
		t.Fatalf("write v1 skill: %v", err)
	}
	bID := BackupSnapshotDirNameForKind(time.Date(2026, 12, 25, 3, 0, 0, 0, time.UTC), BackupKindNightly)
	bDir := filepath.Join(backupRoot, bID)
	if _, err := BackupV2(ctx, db, bDir, &BackupOptions{Kind: BackupKindNightly, DataRoot: root, SkipDiskPreflight: true}); err != nil {
		t.Fatalf("BackupV2 v1: %v", err)
	}
	manifestSHA, _ := ManifestSHA256(bDir)

	if err := os.WriteFile(filepath.Join(root, "skills", "alpha", "SKILL.md"), []byte("v2-live-before-going-back"), 0o600); err != nil {
		t.Fatalf("write v2 skill: %v", err)
	}
	beforeID := BackupSnapshotDirNameForKind(time.Date(2026, 12, 25, 4, 0, 0, 0, time.UTC), BackupKindBeforeGoingBack)
	if _, err := BackupV2(ctx, db, filepath.Join(backupRoot, beforeID), &BackupOptions{Kind: BackupKindBeforeGoingBack, DataRoot: root, SkipDiskPreflight: true}); err != nil {
		t.Fatalf("BackupV2 before_going_back: %v", err)
	}
	_ = db.Close()

	if err := WriteRestoreRequest(root, &RestoreRequest{
		BackupID:       bID,
		ManifestSHA256: manifestSHA,
		BeforeBackupID: beforeID,
		Mode:           RestoreModeInPlace,
	}); err != nil {
		t.Fatalf("WriteRestoreRequest: %v", err)
	}
	st, err := ExecuteOrResumeRestore(ctx, &RestoreEngineOptions{
		DataRoot:     root,
		BackupDir:    backupRoot,
		ArtifactRoot: root,
		Migrations:   migrations,
	})
	if err != nil || st.Phase != PhaseBootVerifying {
		t.Fatalf("ExecuteOrResumeRestore = (%+v, %v)", st, err)
	}
	afterSwap, err := os.ReadFile(filepath.Join(root, "skills", "alpha", "SKILL.md"))
	if err != nil || string(afterSwap) != "v1-backup" {
		t.Fatalf("skill after swap = (%q, %v), want v1-backup", afterSwap, err)
	}

	reverted, err := RevertRestoreInProcess(ctx, &RestoreEngineOptions{
		DataRoot:     root,
		BackupDir:    backupRoot,
		ArtifactRoot: root,
		Migrations:   migrations,
	}, st, "boot verification failed")
	if err != nil || reverted.Phase != PhaseReverted {
		t.Fatalf("RevertRestoreInProcess = (%+v, %v)", reverted, err)
	}
	afterRevert, err := os.ReadFile(filepath.Join(root, "skills", "alpha", "SKILL.md"))
	if err != nil || string(afterRevert) != "v2-live-before-going-back" {
		t.Fatalf("skill after revert = (%q, %v), want v2-live-before-going-back", afterRevert, err)
	}
}

func TestBackupV2ConstitutionKeysAndStrippedNestedCircleKeys(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	srcRoot := filepath.Join(t.TempDir(), "src-data")
	if err := os.MkdirAll(filepath.Join(srcRoot, backupConstitutionKeysDirName), 0o700); err != nil {
		t.Fatalf("mkdir constitution-keys: %v", err)
	}
	dbPath := filepath.Join(srcRoot, "aura.db")
	migrations, err := sqlite.History(turnstore.Schema(), Schema(), configcontrol.Schema())
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	db, err := sqlite.OpenAndMigrate(ctx, dbPath, sqlite.Options{MaxOpenConnections: 1}, migrations)
	if err != nil {
		t.Fatalf("OpenAndMigrate: %v", err)
	}
	defer func() { _ = db.Close() }()

	const signerKeysJSON = `[{"key_id":"owner-ed25519-1","sig_alg":"ed25519","public_key_b64":"AAAA","private_key_b64":"BBBB","created_at":"2026-12-27T00:00:00Z"}]`
	if err := os.WriteFile(filepath.Join(srcRoot, backupConstitutionKeysDirName, backupConstitutionKeysFile), []byte(signerKeysJSON), 0o600); err != nil {
		t.Fatalf("write constitution keys.json: %v", err)
	}
	nestedCircle := `{"owner_deks":{"owner":{"private_self":"RAW_NESTED_DEK_SECRET"}},"wrapped_preserve_deks":{"owner":{"family":{"ciphertext":"nested-wrapped-ok"}}}}`
	if err := os.WriteFile(filepath.Join(srcRoot, backupConstitutionKeysDirName, backupCircleKeysName), []byte(nestedCircle), 0o600); err != nil {
		t.Fatalf("write nested circle-keys.json: %v", err)
	}

	backupDir := filepath.Join(t.TempDir(), BackupSnapshotDirNameForKind(time.Now().UTC(), BackupKindManual))
	manifest, err := BackupV2(ctx, db, backupDir, &BackupOptions{
		Kind:              BackupKindManual,
		DataRoot:          srcRoot,
		KEKSource:         BackupKEKSourceIdentity,
		SkipDiskPreflight: true,
	})
	if err != nil {
		t.Fatalf("BackupV2: %v", err)
	}
	keysRel := backupKeysSubdir + "/" + backupConstitutionKeysDirName + "/" + backupConstitutionKeysFile
	circleRel := backupKeysSubdir + "/" + backupConstitutionKeysDirName + "/" + backupCircleKeysName
	if _, ok := manifest.Files[keysRel]; !ok {
		t.Fatalf("manifest missing %s: %+v", keysRel, manifest.Files)
	}
	if _, ok := manifest.Files[circleRel]; !ok {
		t.Fatalf("manifest missing %s: %+v", circleRel, manifest.Files)
	}

	backedCircle, err := os.ReadFile(filepath.Join(backupDir, backupKeysSubdir, backupConstitutionKeysDirName, backupCircleKeysName))
	if err != nil {
		t.Fatalf("read backed-up nested circle-keys.json: %v", err)
	}
	if strings.Contains(string(backedCircle), "RAW_NESTED_DEK_SECRET") || strings.Contains(string(backedCircle), "owner_deks") {
		t.Fatalf("nested circle-keys.json leaked owner_deks: %s", backedCircle)
	}
	if !strings.Contains(string(backedCircle), "nested-wrapped-ok") {
		t.Fatalf("nested circle-keys.json lost wrapped_preserve_deks: %s", backedCircle)
	}

	report, err := VerifyBackupSet(ctx, backupDir, srcRoot, VerifyBackupOptions{LiveDB: db, UpdateManifest: true})
	if err != nil || report.Status != BackupVerificationOK {
		t.Fatalf("VerifyBackupSet = (%+v, %v)", report, err)
	}

	dstRoot := filepath.Join(t.TempDir(), "restored-data")
	if err := os.MkdirAll(dstRoot, 0o700); err != nil {
		t.Fatalf("mkdir dstRoot: %v", err)
	}
	if _, err := Restore(ctx, backupDir, dstRoot, filepath.Join(dstRoot, "aura.db"), RestoreOptions{Exact: true}); err != nil {
		t.Fatalf("Restore exact: %v", err)
	}
	restoredKeys, err := os.ReadFile(filepath.Join(dstRoot, backupConstitutionKeysDirName, backupConstitutionKeysFile))
	if err != nil || string(restoredKeys) != signerKeysJSON {
		t.Fatalf("restored keys.json = (%q, %v)", restoredKeys, err)
	}
	restoredCircle, err := os.ReadFile(filepath.Join(dstRoot, backupConstitutionKeysDirName, backupCircleKeysName))
	if err != nil || strings.Contains(string(restoredCircle), "owner_deks") || !strings.Contains(string(restoredCircle), "nested-wrapped-ok") {
		t.Fatalf("restored nested circle-keys.json = (%q, %v)", restoredCircle, err)
	}

	symlinkSrc := filepath.Join(t.TempDir(), "symlink-data")
	if err := os.MkdirAll(filepath.Join(symlinkSrc, backupConstitutionKeysDirName), 0o700); err != nil {
		t.Fatalf("mkdir symlink-data: %v", err)
	}
	outside := filepath.Join(t.TempDir(), "outside.json")
	if err := os.WriteFile(outside, []byte(signerKeysJSON), 0o600); err != nil {
		t.Fatalf("write outside: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(symlinkSrc, backupConstitutionKeysDirName, backupConstitutionKeysFile)); err != nil {
		t.Fatalf("symlink keys.json: %v", err)
	}
	if _, err := BackupV2(ctx, db, filepath.Join(t.TempDir(), "backup-symlink"), &BackupOptions{
		Kind:              BackupKindManual,
		DataRoot:          symlinkSrc,
		KEKSource:         BackupKEKSourceIdentity,
		SkipDiskPreflight: true,
	}); !fault.HasCode(err, ErrorCodeBackupInvalid) {
		t.Fatalf("BackupV2 with symlink constitution keys.json err = %v, want backup_invalid", err)
	}
}
