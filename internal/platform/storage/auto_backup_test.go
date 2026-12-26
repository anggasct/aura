package storage

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPruneBackupsRetainsNewestSnapshotsAndPreservesNonBackups(t *testing.T) {
	t.Parallel()
	backupDir := t.TempDir()
	base := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)

	names := []string{
		"backup-20261220T000000.000000000Z",
		"backup-20261221T000000.000000000Z",
		"backup-20261222T000000.000000000Z",
		"backup-20261223T000000.000000000Z",
	}
	for i, name := range names {
		dir := filepath.Join(backupDir, name)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", name, err)
		}
		snap := filepath.Join(dir, backupDatabaseFilename)
		if err := os.WriteFile(snap, []byte("snapshot"), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
		modTime := base.Add(time.Duration(i) * 24 * time.Hour)
		if err := writeBackupManifest(dir, &BackupManifest{
			Version:   BackupManifestVersion2,
			Kind:      BackupKindNightly,
			CreatedAt: modTime,
			Verification: BackupVerification{
				Status: BackupVerificationOK,
			},
		}); err != nil {
			t.Fatalf("write manifest %s: %v", name, err)
		}
		if err := os.Chtimes(dir, modTime, modTime); err != nil {
			t.Fatalf("chtimes %s: %v", name, err)
		}
	}
	unrelatedDir := filepath.Join(backupDir, "notes-keep")
	if err := os.MkdirAll(unrelatedDir, 0o700); err != nil {
		t.Fatalf("mkdir unrelated: %v", err)
	}
	drillFile := filepath.Join(backupDir, LastRestoreDrillFilename)
	if err := os.WriteFile(drillFile, []byte(`{}`), 0o600); err != nil {
		t.Fatalf("write drill file: %v", err)
	}

	pruned, err := PruneBackups(backupDir, 2)
	if err != nil {
		t.Fatalf("PruneBackups: %v", err)
	}
	if pruned != 2 {
		t.Fatalf("pruned = %d, want 2", pruned)
	}
	for _, removed := range names[:2] {
		if _, err := os.Stat(filepath.Join(backupDir, removed)); !os.IsNotExist(err) {
			t.Errorf("expected %s to be pruned, stat err=%v", removed, err)
		}
	}
	for _, kept := range names[2:] {
		if _, err := os.Stat(filepath.Join(backupDir, kept)); err != nil {
			t.Errorf("expected %s to be retained, stat err=%v", kept, err)
		}
	}
	if _, err := os.Stat(unrelatedDir); err != nil {
		t.Errorf("unrelated directory was deleted: %v", err)
	}
	if _, err := os.Stat(drillFile); err != nil {
		t.Errorf("restore drill metadata file was deleted: %v", err)
	}
}

func TestHygieneRunnerEnforcesRetentionAndDSTSchedule(t *testing.T) {
	t.Parallel()
	fix := setupDrillFixture(t)

	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	runner, err := NewHygieneRunner(&HygieneOptions{
		DB:                 fix.db,
		DBPath:             fix.dbPath,
		ArtifactRoot:       fix.artifactRoot,
		BackupDir:          fix.backupDir,
		CheckpointInterval: time.Hour,
		BackupAt:           "03:00",
		BackupEvery:        BackupEveryDaily,
		BackupRetention:    2,
		SkipDiskPreflight:  true,
		Clock:              func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewHygieneRunner: %v", err)
	}

	if _, _, err := runner.RunBackupOnce(t.Context()); err != nil {
		t.Fatalf("RunBackupOnce #1: %v", err)
	}
	now = now.Add(time.Second)
	if _, _, err := runner.RunBackupOnce(t.Context()); err != nil {
		t.Fatalf("RunBackupOnce #2: %v", err)
	}
	now = now.Add(time.Second)
	_, pruned, err := runner.RunBackupOnce(t.Context())
	if err != nil {
		t.Fatalf("RunBackupOnce #3: %v", err)
	}
	if pruned != 1 {
		t.Fatalf("pruned = %d, want 1", pruned)
	}
	entries, err := os.ReadDir(fix.backupDir)
	if err != nil {
		t.Fatalf("ReadDir after prune: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("retained backup count = %d, want 2", len(entries))
	}

	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatalf("LoadLocation: %v", err)
	}
	beforeSpringDST := time.Date(2026, 3, 7, 12, 0, 0, 0, ny)
	nextRun, err := NextBackupWindow(beforeSpringDST, ny, "03:00", BackupEveryDaily)
	if err != nil {
		t.Fatalf("NextBackupWindow DST: %v", err)
	}
	localNext := nextRun.In(ny)
	if localNext.Year() != 2026 || localNext.Month() != 3 || localNext.Day() != 8 || localNext.Hour() != 3 || localNext.Minute() != 0 {
		t.Fatalf("DST next run = %v, want 2026-03-08 03:00 EDT", localNext)
	}
	if !ShouldCatchUpMissedBackup(time.Date(2026, 3, 8, 4, 0, 0, 0, ny), time.Time{}, false, ny, "03:00", BackupEveryDaily) {
		t.Fatal("expected missed-window catch-up when >10m past window with no backup")
	}
	if ShouldCatchUpMissedBackup(time.Date(2026, 3, 8, 3, 5, 0, 0, ny), time.Time{}, false, ny, "03:00", BackupEveryDaily) {
		t.Fatal("did not expect missed-window catch-up within 10m grace")
	}
}
