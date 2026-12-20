package health

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWALCheckerRequiresConsecutiveBreachesAndNeverReportsDown(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

	currentSize := int64(300 << 20)
	checker := NewWALChecker(WALCheckerOptions{
		SizeBytes:        func(context.Context) (int64, error) { return currentSize, nil },
		MaxBytes:         256 << 20,
		ConsecutiveLimit: 2,
		Now:              func() time.Time { return now },
	})

	first := checker.Check(ctx)
	if len(first) != 1 || first[0].Status != StatusUp || first[0].Code != "ok" {
		t.Fatalf("first breach findings = %+v, want single ok finding", first)
	}

	second := checker.Check(ctx)
	if len(second) != 1 || second[0].Status != StatusDegraded || second[0].Code != CodeWALBloated {
		t.Fatalf("second breach findings = %+v, want degraded sqlite_wal_bloated", second)
	}

	currentSize = 16 << 20
	recovered := checker.Check(ctx)
	if len(recovered) != 1 || recovered[0].Status != StatusUp || recovered[0].Code != "ok" {
		t.Fatalf("recovered findings = %+v, want ok", recovered)
	}

	currentSize = 300 << 20
	afterReset := checker.Check(ctx)
	if len(afterReset) != 1 || afterReset[0].Status != StatusUp {
		t.Fatalf("post-reset single spike = %+v, want ok", afterReset)
	}
}

func TestWALCheckerHandlesProbeErrorAndNil(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	var nilChecker *WALChecker
	if got := nilChecker.Check(ctx); len(got) != 1 || got[0].Status != StatusUnknown || got[0].Code != CodeWALUnknown {
		t.Fatalf("nil checker findings = %+v, want unknown", got)
	}

	errChecker := NewWALChecker(WALCheckerOptions{
		SizeBytes: func(context.Context) (int64, error) { return 0, errors.New("stat failed") },
	})
	if got := errChecker.Check(ctx); len(got) != 1 || got[0].Status != StatusUnknown || got[0].Code != CodeWALUnknown {
		t.Fatalf("error checker findings = %+v, want unknown", got)
	}
}

func TestBackupCheckerChecksRestoreVerificationFreshness(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

	dir := t.TempDir()
	drillPath := filepath.Join(dir, lastRestoreDrillFilename)
	validRecord := `{"verified_at":"2026-12-19T12:00:00Z","schema_version":5,"blob_count":2,"vault_secrets_verified":1,"integrity_ok":true,"foreign_keys_ok":true,"duration_ms":42}`
	if err := os.WriteFile(drillPath, []byte(validRecord), 0o600); err != nil {
		t.Fatalf("write drill file: %v", err)
	}

	verifiedAt, err := LastRestoreDrillTime(dir)
	if err != nil {
		t.Fatalf("LastRestoreDrillTime: %v", err)
	}
	if !verifiedAt.Equal(time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)) {
		t.Fatalf("verifiedAt = %s, want 2026-12-19T12:00:00Z", verifiedAt)
	}

	freshChecker := BackupChecker{
		LastBackup:              func(context.Context) (time.Time, error) { return now.Add(-1 * time.Hour), nil },
		MaxAge:                  24 * time.Hour,
		LastRestoreVerification: func(context.Context) (time.Time, error) { return LastRestoreDrillTime(dir) },
		RestoreMaxAge:           30 * 24 * time.Hour,
		Now:                     func() time.Time { return now },
	}
	fresh := freshChecker.Check(ctx)
	if len(fresh) != 1 || fresh[0].Status != StatusUp {
		t.Fatalf("fresh backup + drill findings = %+v, want single ok", fresh)
	}

	staleChecker := BackupChecker{
		LastBackup:              func(context.Context) (time.Time, error) { return now.Add(-1 * time.Hour), nil },
		MaxAge:                  24 * time.Hour,
		LastRestoreVerification: func(context.Context) (time.Time, error) { return now.Add(-31 * 24 * time.Hour), nil },
		RestoreMaxAge:           30 * 24 * time.Hour,
		Now:                     func() time.Time { return now },
	}
	stale := staleChecker.Check(ctx)
	if len(stale) != 1 || stale[0].Code != "restore_verification_stale" || stale[0].Status != StatusDegraded {
		t.Fatalf("stale drill findings = %+v, want restore_verification_stale degraded", stale)
	}

	missingChecker := BackupChecker{
		LastBackup:                 func(context.Context) (time.Time, error) { return now.Add(-1 * time.Hour), nil },
		MaxAge:                     24 * time.Hour,
		LastRestoreVerification:    func(context.Context) (time.Time, error) { return LastRestoreDrillTime(t.TempDir()) },
		RestoreMaxAge:              30 * 24 * time.Hour,
		RequireRestoreVerification: true,
		Now:                        func() time.Time { return now },
	}
	missing := missingChecker.Check(ctx)
	if len(missing) != 1 || missing[0].Code != "restore_verification_missing" || missing[0].Status != StatusDegraded {
		t.Fatalf("missing drill findings = %+v, want restore_verification_missing degraded", missing)
	}
}
