//go:build linux

package selfupdate_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/health"
	"github.com/anggasct/aura/internal/platform/selfupdate"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func TestRealBinaryDetachedFinalizeSuccessAndWALRollbackAndBootReconcile(t *testing.T) {
	repoRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatalf("resolve repo root: %v", err)
	}
	auraBin := filepath.Join(t.TempDir(), "aura-test-bin")
	buildCmd := exec.CommandContext(t.Context(), "go", "build", "-o", auraBin, "./cmd/aura")
	buildCmd.Dir = repoRoot
	buildCmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, buildErr := buildCmd.CombinedOutput(); buildErr != nil {
		t.Fatalf("build aura binary: %v\n%s", buildErr, string(out))
	}

	t.Run("healthy detached finalize transitions to succeeded and boot reconciler notifies once", func(t *testing.T) {
		storageDir := t.TempDir()
		liveDBPath := filepath.Join(storageDir, "aura.db")
		db := openTestAuraDB(t, liveDBPath)
		backupDir, migrationsBefore, err := selfupdate.CreatePreUpdateBackup(t.Context(), db, storageDir, "job-ok")
		if err != nil {
			_ = db.Close()
			t.Fatalf("CreatePreUpdateBackup: %v", err)
		}
		_ = db.Close()

		binDir := t.TempDir()
		liveBin := filepath.Join(binDir, "aura")
		bakBin := filepath.Join(binDir, "aura.bak.111111111111")
		if err := os.WriteFile(liveBin, []byte("new-binary"), 0o755); err != nil {
			t.Fatalf("write live bin: %v", err)
		}
		if err := os.WriteFile(bakBin, []byte("old-binary"), 0o755); err != nil {
			t.Fatalf("write backup bin: %v", err)
		}

		readyzSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/readyz" {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(health.ProbeBody{
				Status:    health.ProbeStatusReady,
				Code:      health.ProbeCodeReady,
				Version:   "v0.4.0",
				Commit:    "22222222",
				CheckedAt: time.Now().UTC(),
			})
		}))
		defer readyzSrv.Close()

		fakeBinDir := t.TempDir()
		systemctlLog := filepath.Join(fakeBinDir, "systemctl.log")
		fakeSystemctl := filepath.Join(fakeBinDir, "systemctl")
		script := fmt.Sprintf("#!/usr/bin/env sh\necho \"$@\" >> %q\nexit 0\n", systemctlLog)
		if err := os.WriteFile(fakeSystemctl, []byte(script), 0o755); err != nil {
			t.Fatalf("write fake systemctl: %v", err)
		}

		cfgPath := filepath.Join(t.TempDir(), "config.yaml")
		cfgYAML := fmt.Sprintf("version: 1\nstorage:\n  path: %q\n", storageDir)
		if err := os.WriteFile(cfgPath, []byte(cfgYAML), 0o600); err != nil {
			t.Fatalf("write config: %v", err)
		}

		now := time.Now().UTC()
		if err := selfupdate.WriteJobStateAtomic(storageDir, &selfupdate.JobState{
			JobID:                  "job-ok",
			Action:                 selfupdate.ActionApply,
			State:                  selfupdate.JobPhaseRestarting,
			PreviousVersion:        "v0.3.0",
			PreviousCommit:         "11111111",
			TargetVersion:          "v0.4.0",
			TargetCommit:           "22222222",
			ExpectedVersion:        "v0.4.0",
			ExpectedCommit:         "22222222",
			ServiceName:            "aura.service",
			ProbeURL:               readyzSrv.URL + "/readyz",
			BinaryPath:             liveBin,
			BinaryBackupPath:       bakBin,
			BackupDir:              backupDir,
			WatchdogUnit:           "aura-selfupdate-job-ok",
			SchemaMigrationsBefore: migrationsBefore,
			ProgressPct:            90,
			StartedAt:              now,
			UpdatedAt:              now,
		}); err != nil {
			t.Fatalf("WriteJobStateAtomic: %v", err)
		}

		cmd := exec.CommandContext(t.Context(), auraBin, "--config", cfgPath, "update", "--finalize-job", "--ready-timeout=5s")
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		cmd.Env = append(os.Environ(), "PATH="+fakeBinDir+":"+os.Getenv("PATH"), "XDG_RUNTIME_DIR="+t.TempDir())
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("detached finalize failed: %v\n%s", err, string(out))
		}

		finalState, exists, err := selfupdate.ReadJobStateVerified(storageDir)
		if err != nil || !exists {
			t.Fatalf("ReadJobStateVerified: exists=%t err=%v", exists, err)
		}
		if finalState.State != selfupdate.JobPhaseSucceeded || finalState.CompletedAt == nil {
			t.Fatalf("expected succeeded state, got %+v", finalState)
		}

		var notified atomic.Int32
		recState, didNotify, err := selfupdate.ReconcileBootState(t.Context(), selfupdate.ReconcileOptions{
			StoragePath: storageDir,
			Service:     &fakeLifecycleService{},
			OnComplete: func(_ context.Context, st selfupdate.JobState) error {
				if st.State != selfupdate.JobPhaseSucceeded {
					t.Errorf("OnComplete saw unexpected state %q", st.State)
				}
				notified.Add(1)
				return nil
			},
		})
		if err != nil || !didNotify || recState.NotifiedAt == nil || notified.Load() != 1 {
			t.Fatalf("ReconcileBootState = state:%+v notify:%t count:%d err:%v", recState, didNotify, notified.Load(), err)
		}

		_, didNotifyAgain, err := selfupdate.ReconcileBootState(t.Context(), selfupdate.ReconcileOptions{
			StoragePath: storageDir,
			Service:     &fakeLifecycleService{},
			OnComplete: func(_ context.Context, _ selfupdate.JobState) error {
				notified.Add(1)
				return nil
			},
		})
		if err != nil || didNotifyAgain || notified.Load() != 1 {
			t.Fatalf("second ReconcileBootState should be no-op, notify=%t count=%d err=%v", didNotifyAgain, notified.Load(), err)
		}
	})

	t.Run("broken new binary advancing schema and WAL triggers full WAL-safe rollback", func(t *testing.T) {
		storageDir := t.TempDir()
		liveDBPath := filepath.Join(storageDir, "aura.db")
		db := openTestAuraDB(t, liveDBPath)
		nowTS := time.Now().UTC().Truncate(time.Millisecond)
		if err := turnstore.NewSessionService(db).Create(t.Context(), &turn.Session{
			ID: "session-good", OwnerID: "owner-1", CreatedAt: nowTS, UpdatedAt: nowTS, Metadata: json.RawMessage(`{}`),
		}); err != nil {
			_ = db.Close()
			t.Fatalf("seed session: %v", err)
		}
		backupDir, migrationsBefore, err := selfupdate.CreatePreUpdateBackup(t.Context(), db, storageDir, "job-rb")
		if err != nil {
			_ = db.Close()
			t.Fatalf("CreatePreUpdateBackup: %v", err)
		}

		if _, err := db.ExecContext(t.Context(), `PRAGMA wal_autocheckpoint = 0`); err != nil {
			_ = db.Close()
			t.Fatalf("disable autocheckpoint: %v", err)
		}
		if _, err := db.ExecContext(t.Context(),
			`INSERT INTO schema_migration (version, owner, checksum, applied_at) VALUES (9999, 'broken', 'badsum', ?)`,
			time.Now().UTC().Format(time.RFC3339),
		); err != nil {
			_ = db.Close()
			t.Fatalf("insert broken migration: %v", err)
		}
		if err := turnstore.NewSessionService(db).Create(t.Context(), &turn.Session{
			ID: "session-broken-wal", OwnerID: "owner-1", CreatedAt: nowTS, UpdatedAt: nowTS, Metadata: json.RawMessage(`{}`),
		}); err != nil {
			_ = db.Close()
			t.Fatalf("insert broken session: %v", err)
		}
		walBytes, err := os.ReadFile(liveDBPath + "-wal")
		if err != nil || len(walBytes) == 0 {
			_ = db.Close()
			t.Fatalf("expected WAL bytes before close: err=%v len=%d", err, len(walBytes))
		}
		if err := db.Close(); err != nil {
			t.Fatalf("close db: %v", err)
		}
		if err := os.WriteFile(liveDBPath+"-wal", walBytes, 0o600); err != nil {
			t.Fatalf("re-seed stale WAL: %v", err)
		}
		if err := os.WriteFile(liveDBPath+"-shm", make([]byte, 32), 0o600); err != nil {
			t.Fatalf("re-seed stale SHM: %v", err)
		}

		binDir := t.TempDir()
		liveBin := filepath.Join(binDir, "aura")
		bakBin := filepath.Join(binDir, "aura.bak.111111111111")
		if err := os.WriteFile(liveBin, []byte("broken-new-binary"), 0o755); err != nil {
			t.Fatalf("write live bin: %v", err)
		}
		if err := os.WriteFile(bakBin, []byte("known-good-old-binary"), 0o755); err != nil {
			t.Fatalf("write backup bin: %v", err)
		}

		var rolledBackStarted atomic.Bool
		readyzSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !rolledBackStarted.Load() {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(health.ProbeBody{
				Status:    health.ProbeStatusReady,
				Code:      health.ProbeCodeReady,
				Version:   "v0.3.0",
				Commit:    "11111111",
				CheckedAt: time.Now().UTC(),
			})
		}))
		defer readyzSrv.Close()

		fakeBinDir := t.TempDir()
		stateMarker := filepath.Join(fakeBinDir, "service-state")
		if err := os.WriteFile(stateMarker, []byte("active"), 0o600); err != nil {
			t.Fatalf("write marker: %v", err)
		}
		systemctlLog := filepath.Join(fakeBinDir, "systemctl.log")
		startSignalSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			rolledBackStarted.Store(true)
			w.WriteHeader(http.StatusOK)
		}))
		defer startSignalSrv.Close()

		fakeSystemctl := filepath.Join(fakeBinDir, "systemctl")
		script := fmt.Sprintf(`#!/usr/bin/env sh
echo "$@" >> %q
case "$2" in
  stop)
    echo "inactive" > %q
    exit 0
    ;;
  is-active)
    if [ "$(cat %q)" = "active" ]; then
      exit 0
    fi
    exit 3
    ;;
  start)
    echo "active" > %q
    curl -fsS %q >/dev/null 2>&1 || wget -qO- %q >/dev/null 2>&1 || true
    exit 0
    ;;
  *)
    exit 0
    ;;
esac
`, systemctlLog, stateMarker, stateMarker, stateMarker, startSignalSrv.URL, startSignalSrv.URL)
		if err := os.WriteFile(fakeSystemctl, []byte(script), 0o755); err != nil {
			t.Fatalf("write fake systemctl: %v", err)
		}

		cfgPath := filepath.Join(t.TempDir(), "config.yaml")
		cfgYAML := fmt.Sprintf("version: 1\nstorage:\n  path: %q\n", storageDir)
		if err := os.WriteFile(cfgPath, []byte(cfgYAML), 0o600); err != nil {
			t.Fatalf("write config: %v", err)
		}

		now := time.Now().UTC()
		if err := selfupdate.WriteJobStateAtomic(storageDir, &selfupdate.JobState{
			JobID:                  "job-rb",
			Action:                 selfupdate.ActionApply,
			State:                  selfupdate.JobPhaseRestarting,
			PreviousVersion:        "v0.3.0",
			PreviousCommit:         "11111111",
			TargetVersion:          "v0.4.0",
			TargetCommit:           "22222222",
			ExpectedVersion:        "v0.4.0",
			ExpectedCommit:         "22222222",
			ServiceName:            "aura.service",
			ProbeURL:               readyzSrv.URL + "/readyz",
			BinaryPath:             liveBin,
			BinaryBackupPath:       bakBin,
			BackupDir:              backupDir,
			WatchdogUnit:           "aura-selfupdate-job-rb",
			SchemaMigrationsBefore: migrationsBefore,
			ProgressPct:            90,
			StartedAt:              now,
			UpdatedAt:              now,
		}); err != nil {
			t.Fatalf("WriteJobStateAtomic: %v", err)
		}

		cmd := exec.CommandContext(t.Context(), auraBin, "--config", cfgPath, "update", "--finalize-job", "--ready-timeout=1s")
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		cmd.Env = append(os.Environ(), "PATH="+fakeBinDir+":"+os.Getenv("PATH"), "XDG_RUNTIME_DIR="+t.TempDir())
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("detached rollback finalize failed: %v\n%s", err, string(out))
		}

		finalState, exists, err := selfupdate.ReadJobStateVerified(storageDir)
		if err != nil || !exists {
			t.Fatalf("ReadJobStateVerified: exists=%t err=%v", exists, err)
		}
		if finalState.State != selfupdate.JobPhaseRolledBack || finalState.FailureReason == "" {
			t.Fatalf("expected rolled_back state with failure_reason, got %+v", finalState)
		}

		restoredBin, err := os.ReadFile(liveBin)
		if err != nil || !bytes.Equal(restoredBin, []byte("known-good-old-binary")) {
			t.Fatalf("binary was not restored: %q (err=%v)", string(restoredBin), err)
		}

		logBytes, _ := os.ReadFile(systemctlLog)
		logStr := string(logBytes)
		for _, want := range []string{"restart", "stop", "is-active", "reset-failed", "start"} {
			if !strings.Contains(logStr, want) {
				t.Errorf("expected systemctl log to contain %q, got:\n%s", want, logStr)
			}
		}

		reopened, err := sqlite.Open(t.Context(), liveDBPath, sqlite.Options{})
		if err != nil {
			t.Fatalf("reopen rolled-back DB: %v", err)
		}
		defer func() { _ = reopened.Close() }()
		var integrity string
		if err := reopened.QueryRowContext(t.Context(), `PRAGMA integrity_check`).Scan(&integrity); err != nil || integrity != "ok" {
			t.Fatalf("rolled-back DB integrity = %q err=%v", integrity, err)
		}
		var brokenCount int
		if err := reopened.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM schema_migration WHERE version = 9999`).Scan(&brokenCount); err != nil || brokenCount != 0 {
			t.Fatalf("broken migration 9999 survived rollback: count=%d err=%v", brokenCount, err)
		}
		if _, err := turnstore.NewSessionService(reopened).Get(t.Context(), "session-good"); err != nil {
			t.Fatalf("pre-update session-good missing after rollback: %v", err)
		}
		if _, err := turnstore.NewSessionService(reopened).Get(t.Context(), "session-broken-wal"); err == nil {
			t.Fatalf("broken WAL session-broken-wal replayed into rolled-back DB")
		}
	})
}
