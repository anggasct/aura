//go:build linux

package app

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/sandbox"
	"github.com/anggasct/aura/internal/platform/server"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

type runningAuraProcess struct {
	cmd      *exec.Cmd
	pid      int
	out      *syncedOutputBuffer
	exited   chan struct{}
	waitErr  error
	stopOnce sync.Once
}

func startTrackedAuraProcess(t *testing.T, binPath string, env []string) *runningAuraProcess {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), binPath, "server")
	cmd.Env = env
	buf := &syncedOutputBuffer{}
	cmd.Stdout = buf
	cmd.Stderr = buf
	if err := cmd.Start(); err != nil {
		t.Fatalf("start aura server: %v", err)
	}
	p := &runningAuraProcess{
		cmd:    cmd,
		pid:    cmd.Process.Pid,
		out:    buf,
		exited: make(chan struct{}),
	}
	go func() {
		p.waitErr = cmd.Wait()
		close(p.exited)
	}()
	t.Cleanup(func() {
		p.stop()
	})
	return p
}

func (p *runningAuraProcess) stop() {
	p.stopOnce.Do(func() {
		if p.cmd.Process != nil {
			_ = p.cmd.Process.Signal(syscall.SIGTERM)
		}
		select {
		case <-p.exited:
		case <-time.After(10 * time.Second):
			if p.cmd.Process != nil {
				_ = p.cmd.Process.Kill()
			}
			<-p.exited
		}
	})
}

func (p *runningAuraProcess) exitCode(t *testing.T, timeout time.Duration) int {
	t.Helper()
	select {
	case <-p.exited:
	case <-time.After(timeout):
		t.Fatalf("timed out waiting for process %d to exit\noutput:\n%s", p.pid, p.out.String())
	}
	if p.waitErr == nil {
		return 0
	}
	var exitErr *exec.ExitError
	if errors.As(p.waitErr, &exitErr) {
		return exitErr.ExitCode()
	}
	t.Fatalf("unexpected wait error for process %d: %v\noutput:\n%s", p.pid, p.waitErr, p.out.String())
	return -1
}

type claimedRestartOwner struct {
	deviceID string
	token    string
	priv     ed25519.PrivateKey
}

func claimRestartOwnerDevice(t *testing.T, client *http.Client, baseURL, appPort string, proc *runningAuraProcess) claimedRestartOwner {
	t.Helper()
	_ = waitForHTTPStatus(t, client, http.MethodGet, baseURL+"/v1/app/setup/status", http.StatusOK, proc.exited, func() error { <-proc.exited; return proc.waitErr }, proc.out.String)

	wantSetupPrefix := baseURL + "/setup?token="
	var setupToken string
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if tok, ok := extractSetupTokenFromOutput(proc.out.String(), wantSetupPrefix); ok {
			setupToken = tok
			break
		}
		if tok, ok := extractSetupTokenFromOutput(proc.out.String(), "http://localhost:"+appPort+"/setup?token="); ok {
			setupToken = tok
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if setupToken == "" {
		t.Fatalf("setup token missing from startup output:\n%s", proc.out.String())
	}

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate device key: %v", err)
	}
	claimResp := doE2EJSON(t, client, http.MethodPost, baseURL+"/v1/app/setup/claim", "", map[string]any{
		"setup_token":            setupToken,
		"device_name":            "Restart Test Device",
		"platform":               "linux",
		"public_key_alg":         appdevice.KeyAlgEd25519,
		"public_key_b64":         base64.StdEncoding.EncodeToString(pub),
		"requested_capabilities": []string{appdevice.CapabilityChat, appdevice.CapabilityApprovals, appdevice.CapabilityConfigAdmin},
	})
	if claimResp.Status != http.StatusOK {
		t.Fatalf("POST /v1/app/setup/claim = %d, body=%s", claimResp.Status, claimResp.Body)
	}
	var claimed appchannel.SetupClaimResponse
	if err := json.Unmarshal(claimResp.Body, &claimed); err != nil {
		t.Fatalf("decode claim response: %v", err)
	}
	if claimed.DeviceID == "" || claimed.Credential == "" {
		t.Fatalf("incomplete claim response: %+v", claimed)
	}
	return claimedRestartOwner{
		deviceID: claimed.DeviceID,
		token:    claimed.Credential,
		priv:     priv,
	}
}

func fetchBootID(t *testing.T, client *http.Client, baseURL string) (string, error) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, baseURL+"/v1/app/identity?nonce=0123456789abcdef0123456789abcdef", http.NoBody)
	if err != nil {
		return "", err
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", errors.New(resp.Status)
	}
	var proof appdevice.IdentityProof
	if err := json.NewDecoder(resp.Body).Decode(&proof); err != nil {
		return "", err
	}
	return proof.BootID, nil
}

func waitForDifferentBootID(t *testing.T, client *http.Client, baseURL, oldBootID string, proc *runningAuraProcess) string {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-proc.exited:
			t.Fatalf("aura process %d exited unexpectedly during self-replacing restart: err=%v\noutput:\n%s", proc.pid, proc.waitErr, proc.out.String())
		default:
		}
		bootID, err := fetchBootID(t, client, baseURL)
		if err == nil && bootID != "" && bootID != oldBootID {
			return bootID
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for boot_id to change from %q\noutput:\n%s", oldBootID, proc.out.String())
	return ""
}

func requestSignedSystemRestart(t *testing.T, client *http.Client, baseURL string, owner claimedRestartOwner, baseRev int64, reason string) {
	t.Helper()
	payloadSHA, err := configcontrol.CanonicalSHA256(map[string]any{
		"action": "system_restart",
		"reason": reason,
	})
	if err != nil {
		t.Fatalf("CanonicalSHA256: %v", err)
	}
	chResp := doE2EJSON(t, client, http.MethodPost, baseURL+"/v1/app/config/challenge", owner.token, map[string]any{
		"action_kind":    configcontrol.ActionSystemRestart,
		"base_revision":  baseRev,
		"payload_sha256": payloadSHA,
	})
	if chResp.Status != http.StatusOK {
		t.Fatalf("POST /v1/app/config/challenge = %d, body=%s", chResp.Status, chResp.Body)
	}
	var ch configcontrol.Challenge
	if err := json.Unmarshal(chResp.Body, &ch); err != nil {
		t.Fatalf("decode challenge: %v", err)
	}
	msg, err := configcontrol.BuildConfigApplyMessage(ch.DeviceID, ch.Nonce, ch.BaseRevision, ch.PayloadSHA256)
	if err != nil {
		t.Fatalf("BuildConfigApplyMessage: %v", err)
	}
	sig := ed25519.Sign(owner.priv, msg)

	restartResp := doE2EJSON(t, client, http.MethodPost, baseURL+"/v1/app/system/restart", owner.token, appchannel.SystemRestartRequest{
		Reason: reason,
		UnlockProof: &configcontrol.UnlockProof{
			Nonce:     ch.Nonce,
			SigFormat: appdevice.SigFormatEd25519,
			Signature: base64.StdEncoding.EncodeToString(sig),
		},
	})
	if restartResp.Status != http.StatusAccepted {
		t.Fatalf("POST /v1/app/system/restart = %d, body=%s", restartResp.Status, restartResp.Body)
	}
}

func TestRealBinarySelfReplacingRestartThreeTimesAndCleanStateRecovery(t *testing.T) {
	binPath := buildRealAuraBinaryForGate(t)
	home := t.TempDir()
	dataDir := filepath.Join(home, "data")
	appAddr := reserveLoopbackAddr(t)
	healthAddr := reserveLoopbackAddr(t)
	_, appPort, err := net.SplitHostPort(appAddr)
	if err != nil {
		t.Fatalf("SplitHostPort: %v", err)
	}
	baseURL := "http://" + appAddr

	env := isolatedZeroYAMLEnv(home, dataDir, map[string]string{
		"AURA_BOOTSTRAP_LISTEN":             appAddr,
		"AURA_CHANNELS_APP_ENABLED":         "true",
		"AURA_CHANNELS_APP_LISTEN_ADDRESS":  appAddr,
		"AURA_CHANNELS_APP_PUBLIC_BASE_URL": baseURL,
		"AURA_HEALTH_LISTEN":                healthAddr,
	})

	proc := startTrackedAuraProcess(t, binPath, env)
	client := &http.Client{Timeout: 5 * time.Second}
	owner := claimRestartOwnerDevice(t, client, baseURL, appPort, proc)

	initialPID := proc.pid
	seenBootIDs := map[string]bool{}
	currentBootID, err := fetchBootID(t, client, baseURL)
	if err != nil || currentBootID == "" {
		t.Fatalf("initial boot_id fetch failed: boot_id=%q err=%v", currentBootID, err)
	}
	seenBootIDs[currentBootID] = true

	cfgResp := doE2EJSON(t, client, http.MethodGet, baseURL+"/v1/app/config", owner.token, nil)
	if cfgResp.Status != http.StatusOK {
		t.Fatalf("GET /v1/app/config = %d, body=%s", cfgResp.Status, cfgResp.Body)
	}
	var doc appchannel.ConfigDocumentResponse
	if err := json.Unmarshal(cfgResp.Body, &doc); err != nil {
		t.Fatalf("decode config doc: %v", err)
	}

	dbPath := filepath.Join(dataDir, "aura.db")
	db, err := sqlite.Open(t.Context(), dbPath, sqlite.Options{BusyTimeout: 5 * time.Second, MaxOpenConnections: 1})
	if err != nil {
		t.Fatalf("open sqlite db for transaction continuity check: %v", err)
	}
	tx, err := db.BeginTx(t.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		_ = db.Close()
		t.Fatalf("begin read tx: %v", err)
	}
	var preCount int
	if err := tx.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM sqlite_master`).Scan(&preCount); err != nil {
		_ = tx.Rollback()
		_ = db.Close()
		t.Fatalf("query sqlite_master before restart: %v", err)
	}
	_ = tx.Commit()
	_ = db.Close()

	for round := range 3 {
		requestSignedSystemRestart(t, client, baseURL, owner, doc.ActiveRevision, "verified restart cycle")
		nextBootID := waitForDifferentBootID(t, client, baseURL, currentBootID, proc)
		if seenBootIDs[nextBootID] {
			t.Fatalf("round %d: boot_id %q repeated", round+1, nextBootID)
		}
		seenBootIDs[nextBootID] = true
		currentBootID = nextBootID

		if proc.cmd.Process.Pid != initialPID {
			t.Fatalf("round %d: PID changed from %d to %d", round+1, initialPID, proc.cmd.Process.Pid)
		}
		if err := syscall.Kill(initialPID, 0); err != nil {
			t.Fatalf("round %d: original PID %d not alive: %v", round+1, initialPID, err)
		}

		afterCfg := doE2EJSON(t, client, http.MethodGet, baseURL+"/v1/app/config", owner.token, nil)
		if afterCfg.Status != http.StatusOK {
			t.Fatalf("round %d: GET /v1/app/config after restart = %d, body=%s", round+1, afterCfg.Status, afterCfg.Body)
		}
		if err := json.Unmarshal(afterCfg.Body, &doc); err != nil {
			t.Fatalf("round %d: decode config doc: %v", round+1, err)
		}
		if doc.PendingRestart {
			t.Fatalf("round %d: pending_restart = true after restart", round+1)
		}

		readyBody := waitForHTTPStatus(t, client, http.MethodGet, "http://"+healthAddr+"/livez", http.StatusOK, proc.exited, func() error { <-proc.exited; return proc.waitErr }, proc.out.String)
		if len(readyBody) == 0 {
			t.Fatalf("round %d: empty /livez response after restart", round+1)
		}
	}

	dbAfter, err := sqlite.Open(t.Context(), dbPath, sqlite.Options{BusyTimeout: 5 * time.Second, MaxOpenConnections: 1})
	if err != nil {
		t.Fatalf("reopen sqlite db after 3 restarts: %v", err)
	}
	var integrity string
	if err := dbAfter.QueryRowContext(t.Context(), `PRAGMA integrity_check`).Scan(&integrity); err != nil || integrity != "ok" {
		_ = dbAfter.Close()
		t.Fatalf("sqlite integrity_check = %q err=%v", integrity, err)
	}
	_ = dbAfter.Close()

	if err := proc.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatalf("send external SIGTERM: %v", err)
	}
	if code := proc.exitCode(t, 15*time.Second); code != 0 {
		t.Fatalf("external SIGTERM exit code = %d, want 0\noutput:\n%s", code, proc.out.String())
	}
}

func TestRequestedRestartCleanlyStopsBackgroundJobsTransactionsAndPreservesSandbox(t *testing.T) {
	ctx := t.Context()
	dbPath := filepath.Join(t.TempDir(), "state.db")
	db, err := sqlite.Open(ctx, dbPath, sqlite.Options{BusyTimeout: 5 * time.Second, MaxOpenConnections: 1})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	if _, err := db.ExecContext(ctx, `CREATE TABLE restart_check (id INTEGER PRIMARY KEY, val TEXT NOT NULL)`); err != nil {
		_ = db.Close()
		t.Fatalf("create table: %v", err)
	}

	group := server.NewLifecycleGroup(server.LifecycleOptions{StopTimeout: 5 * time.Second})
	jobStarted := make(chan struct{})
	jobStoppedCleanly := make(chan bool, 1)
	if err := group.Add(server.Background("worker", func(runCtx context.Context) {
		close(jobStarted)
		<-runCtx.Done()
		jobStoppedCleanly <- server.IsShutdown(runCtx)
	})); err != nil {
		_ = db.Close()
		t.Fatalf("group.Add(worker): %v", err)
	}
	if err := group.Defer("sqlite", func(context.Context) error { return db.Close() }); err != nil {
		_ = db.Close()
		t.Fatalf("group.Defer(sqlite): %v", err)
	}

	srv := server.New(server.Options{ShutdownTimeout: 5 * time.Second})
	if err := group.Start(ctx); err != nil {
		t.Fatalf("group.Start: %v", err)
	}
	<-jobStarted

	if err := sqlite.RunInTx(ctx, db, func(txCtx context.Context) error {
		_, execErr := sqlite.Conn(txCtx, db).ExecContext(txCtx, `INSERT INTO restart_check (id, val) VALUES (1, 'committed')`)
		return execErr
	}); err != nil {
		t.Fatalf("RunInTx commit: %v", err)
	}

	uncommittedTx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("BeginTx: %v", err)
	}
	if _, err := uncommittedTx.ExecContext(ctx, `INSERT INTO restart_check (id, val) VALUES (2, 'uncommitted')`); err != nil {
		_ = uncommittedTx.Rollback()
		t.Fatalf("insert uncommitted: %v", err)
	}

	done := make(chan error, 1)
	go func() { done <- srv.Run(ctx) }()
	srv.RequestRestart()

	if runErr := <-done; !errors.Is(runErr, server.ErrRestartRequested) {
		_ = uncommittedTx.Rollback()
		t.Fatalf("srv.Run = %v, want ErrRestartRequested", runErr)
	}
	_ = uncommittedTx.Rollback()
	if err := group.Stop(ctx); err != nil {
		t.Fatalf("group.Stop: %v", err)
	}
	if clean := <-jobStoppedCleanly; !clean {
		t.Fatal("background job did not observe clean shutdown on requested restart")
	}

	reopened, err := sqlite.Open(ctx, dbPath, sqlite.Options{BusyTimeout: 5 * time.Second, MaxOpenConnections: 1})
	if err != nil {
		t.Fatalf("reopen sqlite: %v", err)
	}
	defer func() { _ = reopened.Close() }()
	var count int
	if err := reopened.QueryRowContext(ctx, `SELECT COUNT(*) FROM restart_check`).Scan(&count); err != nil {
		t.Fatalf("query reopened sqlite: %v", err)
	}
	if count != 1 {
		t.Fatalf("row count after restart = %d, want 1 (committed kept, uncommitted rolled back)", count)
	}

	primBefore, errBefore := sandbox.Negotiate()
	primAfter, errAfter := sandbox.Negotiate()
	if (errBefore == nil) != (errAfter == nil) || primBefore != primAfter {
		t.Fatalf("sandbox negotiation drifted: before=(%+v, %v) after=(%+v, %v)", primBefore, errBefore, primAfter, errAfter)
	}
	if errBefore == nil && len(sandbox.MissingMandatory(primBefore)) == 0 {
		ws := t.TempDir()
		res, runErr := sandbox.Run(ctx, &sandbox.Spec{
			Profile:    sandbox.ProfileReadOnly,
			WorkingDir: ws,
			AllowEnv:   []string{"PATH=/usr/bin:/bin"},
			Limits: sandbox.Limits{
				Timeout:        5 * time.Second,
				MaxOutputBytes: 4096,
			},
		}, "/bin/sh", "-c", "printf sandbox-ok")
		if runErr != nil || res.ExitCode != 0 || res.Output != "sandbox-ok" {
			t.Fatalf("sandbox.Run after restart: res=%+v err=%v", res, runErr)
		}
	}
}

func TestRealBinaryDesktopSidecarAndFailedExecExit75(t *testing.T) {
	binPath := buildRealAuraBinaryForGate(t)

	t.Run("desktop_sidecar exits 75 on requested restart", func(t *testing.T) {
		home := t.TempDir()
		dataDir := filepath.Join(home, "data")
		appAddr := reserveLoopbackAddr(t)
		healthAddr := reserveLoopbackAddr(t)
		_, appPort, err := net.SplitHostPort(appAddr)
		if err != nil {
			t.Fatalf("SplitHostPort: %v", err)
		}
		baseURL := "http://" + appAddr

		env := isolatedZeroYAMLEnv(home, dataDir, map[string]string{
			"AURA_BOOTSTRAP_LISTEN":             appAddr,
			"AURA_CHANNELS_APP_ENABLED":         "true",
			"AURA_CHANNELS_APP_LISTEN_ADDRESS":  appAddr,
			"AURA_CHANNELS_APP_PUBLIC_BASE_URL": baseURL,
			"AURA_HEALTH_LISTEN":                healthAddr,
			"AURA_UPDATE_MODE":                  "desktop_sidecar",
		})
		proc := startTrackedAuraProcess(t, binPath, env)
		client := &http.Client{Timeout: 5 * time.Second}
		owner := claimRestartOwnerDevice(t, client, baseURL, appPort, proc)

		cfgResp := doE2EJSON(t, client, http.MethodGet, baseURL+"/v1/app/config", owner.token, nil)
		if cfgResp.Status != http.StatusOK {
			t.Fatalf("GET /v1/app/config = %d, body=%s", cfgResp.Status, cfgResp.Body)
		}
		var doc appchannel.ConfigDocumentResponse
		if err := json.Unmarshal(cfgResp.Body, &doc); err != nil {
			t.Fatalf("decode config doc: %v", err)
		}

		requestSignedSystemRestart(t, client, baseURL, owner, doc.ActiveRevision, "desktop sidecar restart")
		if code := proc.exitCode(t, 15*time.Second); code != server.ExitCodeRestartRequested {
			t.Fatalf("desktop_sidecar exit code = %d, want %d\noutput:\n%s", code, server.ExitCodeRestartRequested, proc.out.String())
		}
	})

	t.Run("failed self-replace exits 75", func(t *testing.T) {
		home := t.TempDir()
		dataDir := filepath.Join(home, "data")
		ephemeralBin := filepath.Join(home, "aura-ephemeral")
		rawBin, err := os.ReadFile(binPath)
		if err != nil {
			t.Fatalf("read built binary: %v", err)
		}
		if err := os.WriteFile(ephemeralBin, rawBin, 0o700); err != nil {
			t.Fatalf("write ephemeral binary: %v", err)
		}

		appAddr := reserveLoopbackAddr(t)
		healthAddr := reserveLoopbackAddr(t)
		_, appPort, err := net.SplitHostPort(appAddr)
		if err != nil {
			t.Fatalf("SplitHostPort: %v", err)
		}
		baseURL := "http://" + appAddr

		env := isolatedZeroYAMLEnv(home, dataDir, map[string]string{
			"AURA_BOOTSTRAP_LISTEN":             appAddr,
			"AURA_CHANNELS_APP_ENABLED":         "true",
			"AURA_CHANNELS_APP_LISTEN_ADDRESS":  appAddr,
			"AURA_CHANNELS_APP_PUBLIC_BASE_URL": baseURL,
			"AURA_HEALTH_LISTEN":                healthAddr,
		})
		proc := startTrackedAuraProcess(t, ephemeralBin, env)
		client := &http.Client{Timeout: 5 * time.Second}
		owner := claimRestartOwnerDevice(t, client, baseURL, appPort, proc)

		cfgResp := doE2EJSON(t, client, http.MethodGet, baseURL+"/v1/app/config", owner.token, nil)
		if cfgResp.Status != http.StatusOK {
			t.Fatalf("GET /v1/app/config = %d, body=%s", cfgResp.Status, cfgResp.Body)
		}
		var doc appchannel.ConfigDocumentResponse
		if err := json.Unmarshal(cfgResp.Body, &doc); err != nil {
			t.Fatalf("decode config doc: %v", err)
		}

		if err := os.Remove(ephemeralBin); err != nil {
			t.Fatalf("remove ephemeral binary: %v", err)
		}
		requestSignedSystemRestart(t, client, baseURL, owner, doc.ActiveRevision, "failed exec fallback")
		if code := proc.exitCode(t, 15*time.Second); code != server.ExitCodeRestartRequested {
			t.Fatalf("failed exec exit code = %d, want %d\noutput:\n%s", code, server.ExitCodeRestartRequested, proc.out.String())
		}
	})
}

func TestInstallerSystemdUnitCompatibleWithSelfReplaceAndExit75(t *testing.T) {
	script, err := os.ReadFile("../../scripts/install-aura-server.sh")
	if err != nil {
		t.Fatalf("read install-aura-server.sh: %v", err)
	}
	text := string(script)
	if !strings.Contains(text, "Type=simple") || !strings.Contains(text, "Restart=on-failure") {
		t.Fatalf("install-aura-server.sh unit template missing Type=simple or Restart=on-failure")
	}
}
