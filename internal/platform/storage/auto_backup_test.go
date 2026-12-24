package storage

import (
	"context"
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

func TestHygieneRunnerCreatesInitialBackupAndEnforcesRetention(t *testing.T) {
	t.Parallel()
	fix := setupDrillFixture(t)

	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	runner, err := NewHygieneRunner(&HygieneOptions{
		DB:                 fix.db,
		DBPath:             fix.dbPath,
		ArtifactRoot:       fix.artifactRoot,
		BackupDir:          fix.backupDir,
		CheckpointInterval: time.Hour,
		BackupInterval:     24 * time.Hour,
		BackupRetention:    2,
		Clock:              func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewHygieneRunner: %v", err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- runner.Run(ctx)
	}()

	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := LastBackupTime(fix.backupDir); err == nil {
			break
		}
		if time.Now().After(deadline) {
			cancel()
			t.Fatal("initial backup was not created on HygieneRunner startup")
		}
		time.Sleep(25 * time.Millisecond)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("HygieneRunner.Run: %v", err)
	}

	entries, err := os.ReadDir(fix.backupDir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("initial backup count = %d, want 1", len(entries))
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
	entries, err = os.ReadDir(fix.backupDir)
	if err != nil {
		t.Fatalf("ReadDir after prune: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("retained backup count = %d, want 2", len(entries))
	}
}
