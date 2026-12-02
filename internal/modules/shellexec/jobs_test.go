package shellexec_test

import (
	"context"
	"encoding/json"
	"errors"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/shellexec"
	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sandbox"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/workspace"
)

type fakeJobProcess struct {
	doneCh  chan struct{}
	once    sync.Once
	mu      sync.Mutex
	res     sandbox.Result
	stopped atomic.Bool
}

func newFakeJobProcess() *fakeJobProcess {
	return &fakeJobProcess{doneCh: make(chan struct{})}
}

func (p *fakeJobProcess) finish(res sandbox.Result) {
	p.once.Do(func() {
		p.mu.Lock()
		p.res = res
		p.mu.Unlock()
		close(p.doneCh)
	})
}

func (p *fakeJobProcess) Done() <-chan struct{} { return p.doneCh }

func (p *fakeJobProcess) Wait() sandbox.Result {
	<-p.doneCh
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.res
}

func (p *fakeJobProcess) Stop(_ context.Context, _ time.Duration) sandbox.Result {
	p.stopped.Store(true)
	p.finish(sandbox.Result{ExitCode: -1, Signal: 15, Terminated: true})
	return p.Wait()
}

func seedExecSession(t *testing.T, store turnstore.SessionService, id string) {
	t.Helper()
	if err := store.Create(t.Context(), &turn.Session{
		ID:      id,
		OwnerID: operationtest.OwnerID,
		AgentID: "main",
	}); err != nil {
		t.Fatalf("seed session %s: %v", id, err)
	}
}

func TestBackgroundConfigValidateBounds(t *testing.T) {
	t.Parallel()
	cfg := shellexec.Default()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Default().Validate(): %v", err)
	}

	disabled := shellexec.Config{
		Timeout:        configkit.Duration(30 * time.Second),
		MaxStdoutBytes: 65536,
		MaxStderrBytes: 65536,
	}
	if err := disabled.Validate(); err != nil {
		t.Fatalf("disabled background config Validate(): %v", err)
	}

	cases := []struct {
		name   string
		mutate func(*shellexec.BackgroundConfig)
	}{
		{"max_duration too low", func(b *shellexec.BackgroundConfig) { b.MaxDuration = configkit.Duration(500 * time.Millisecond) }},
		{"default_duration over max", func(b *shellexec.BackgroundConfig) { b.DefaultDuration = configkit.Duration(2 * time.Hour) }},
		{"per_session over global", func(b *shellexec.BackgroundConfig) {
			b.MaxConcurrentGlobal = 2
			b.MaxConcurrentPerSession = 3
		}},
		{"max_output_bytes too low", func(b *shellexec.BackgroundConfig) { b.MaxOutputBytes = 1024 }},
		{"memory_bytes too low", func(b *shellexec.BackgroundConfig) { b.MemoryBytes = 1 << 20 }},
		{"max_processes too low", func(b *shellexec.BackgroundConfig) { b.MaxProcesses = 4 }},
		{"max_open_files too low", func(b *shellexec.BackgroundConfig) { b.MaxOpenFiles = 16 }},
		{"file_bytes too low", func(b *shellexec.BackgroundConfig) { b.FileBytes = 512 }},
		{"retention too low", func(b *shellexec.BackgroundConfig) { b.Retention = configkit.Duration(30 * time.Minute) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := shellexec.Default()
			tc.mutate(&c.Background)
			err := c.Validate()
			if err == nil || !fault.HasCode(err, configkit.ErrorCodeInvalid) {
				t.Fatalf("Validate(%s) = %v, want %s", tc.name, err, configkit.ErrorCodeInvalid)
			}
		})
	}
}

func TestBackgroundExecLifecycleGatesTaintAndOperations(t *testing.T) {
	t.Parallel()
	db := operationtest.OpenDatabase(t, workspace.Schema(), shellexec.Schema())
	clock := durabletest.NewManualClock(operationtest.Epoch)
	sessSvc := turnstore.NewSessionService(db)
	seedExecSession(t, sessSvc, "sess-1")
	seedExecSession(t, sessSvc, "sess-2")

	wsDir := t.TempDir()
	vault := secret.New()
	vault.Set("api", "SUPER_SECRET_BG_TOKEN_99")
	tracker := workspace.NewTracker(wsDir, workspace.NewTaintStore(db), 1000, nil, nil)
	jobStore := shellexec.NewJobStore(db, clock.Now)

	var procsMu sync.Mutex
	var spawned []*fakeJobProcess
	var onSpawn func()
	bgCfg := shellexec.DefaultBackgroundConfig()
	bgCfg.MaxConcurrentPerSession = 1
	bgCfg.MaxConcurrentGlobal = 2

	mgr := shellexec.NewJobManager(&shellexec.JobManagerDeps{
		Store:        jobStore,
		Config:       bgCfg,
		Workspace:    wsDir,
		Vault:        vault,
		TaintTracker: tracker,
		Now:          clock.Now,
		StartProcess: func(_ context.Context, spec *sandbox.Spec, opts sandbox.ProcessOptions, _ string, _ ...string) (shellexec.JobProcess, error) {
			if !spec.Limits.NoProcessRlimit || spec.Limits.MemoryBytes != bgCfg.MemoryBytes || spec.Limits.MaxProcesses != bgCfg.MaxProcesses {
				t.Errorf("unexpected background limits: %+v", spec.Limits)
			}
			p := newFakeJobProcess()
			_, _ = opts.Stdout.Write([]byte("live SUPER_SECRET_BG_TOKEN_99 line\n"))
			procsMu.Lock()
			spawned = append(spawned, p)
			cb := onSpawn
			procsMu.Unlock()
			if cb != nil {
				cb()
			}
			return p, nil
		},
	})
	t.Cleanup(func() { _ = mgr.Shutdown(context.Background()) })

	adapter, err := shellexec.NewAdapter(&shellexec.Options{
		Workspace:      wsDir,
		Timeout:        30 * time.Second,
		MaxStdoutBytes: 65536,
		MaxStderrBytes: 65536,
		Background:     bgCfg,
		Jobs:           mgr,
		TaintTracker:   tracker,
	})
	if err != nil {
		t.Fatalf("NewAdapter: %v", err)
	}

	scoper := shellexec.NewApprovalScoper(shellexec.NewAllowStore(db), tracker, wsDir)
	scope, err := scoper(t.Context(), &toolbroker.ToolRequest{
		ToolName:  "exec",
		Arguments: json.RawMessage(`{"command":["ls","-la"],"background":true}`),
	})
	if err != nil {
		t.Fatalf("scoper: %v", err)
	}
	if scope.AutoOnTainted || !scope.AutoOnClean {
		t.Fatalf("background safe command scope = %+v, want AutoOnTainted=false AutoOnClean=true", scope)
	}

	if _, err := adapter(t.Context(), &toolbroker.ToolRequest{
		ToolName:       "exec",
		ToolVersion:    "v1",
		PrincipalClass: principal.ClassTrusted,
		PrincipalID:    "trusted-1",
		SessionID:      "sess-1",
		Origin:         turn.Origin("discord"),
		Arguments:      json.RawMessage(`{"command":["echo","hi"],"background":true}`),
	}, approval.Constraints{}); err == nil {
		t.Fatal("non-owner background exec err = nil, want denial")
	} else {
		requireNotPerformedCode(t, err, shellexec.ErrorCodeExecBackgroundDenied)
	}

	if _, err := adapter(t.Context(), &toolbroker.ToolRequest{
		ToolName:       "exec",
		ToolVersion:    "v1",
		PrincipalClass: principal.ClassOwner,
		PrincipalID:    operationtest.OwnerID,
		SessionID:      "sess-1",
		Origin:         turn.Origin("discord"),
		WakeupDepth:    2,
		Arguments:      json.RawMessage(`{"command":["echo","hi"],"background":true}`),
	}, approval.Constraints{}); err == nil {
		t.Fatal("wakeup depth 2 err = nil, want denial")
	} else {
		requireNotPerformedCode(t, err, shellexec.ErrorCodeExecWakeupDepth)
	}

	ctxCancel, cancel := context.WithCancel(t.Context())
	defer cancel()
	procsMu.Lock()
	onSpawn = cancel
	procsMu.Unlock()
	launchRes, err := adapter(ctxCancel, &toolbroker.ToolRequest{
		ToolName:       "exec",
		ToolVersion:    "v1",
		PrincipalClass: principal.ClassOwner,
		PrincipalID:    operationtest.OwnerID,
		SessionID:      "sess-1",
		Origin:         turn.Origin("discord"),
		IdempotencyKey: "bg-key-1",
		Tainted:        true,
		TaintSource:    "web_fetch",
		Arguments:      json.RawMessage(`{"command":["echo","SUPER_SECRET_BG_TOKEN_99"],"background":true,"wait_seconds":5}`),
	}, approval.Constraints{})
	if err != nil || launchRes.Class != toolbroker.ResultOK {
		t.Fatalf("background launch during cancelled wait_seconds = %+v, err=%v, want ResultOK running", launchRes, err)
	}
	var runningPayload struct {
		JobID   string `json:"job_id"`
		State   string `json:"state"`
		Stdout  string `json:"stdout"`
		Tainted bool   `json:"tainted"`
	}
	if err := json.Unmarshal(launchRes.Output, &runningPayload); err != nil {
		t.Fatalf("unmarshal runningPayload: %v", err)
	}
	if runningPayload.State != shellexec.JobStateRunning || !runningPayload.Tainted || strings.Contains(runningPayload.Stdout, "SUPER_SECRET_BG_TOKEN_99") {
		t.Fatalf("runningPayload = %+v", runningPayload)
	}
	wide, err := tracker.Store().HasWorkspaceWide(t.Context())
	if err != nil || !wide {
		t.Fatalf("expected pre-return RecordWorkspaceWide on tainted launch; wide=%v err=%v", wide, err)
	}

	replayRes, err := adapter(t.Context(), &toolbroker.ToolRequest{
		ToolName:       "exec",
		ToolVersion:    "v1",
		PrincipalClass: principal.ClassOwner,
		PrincipalID:    operationtest.OwnerID,
		SessionID:      "sess-1",
		Origin:         turn.Origin("discord"),
		IdempotencyKey: "bg-key-1",
		Arguments:      json.RawMessage(`{"command":["echo","hi"],"background":true}`),
	}, approval.Constraints{})
	if err != nil || replayRes.Class != toolbroker.ResultOK || !strings.Contains(string(replayRes.Output), runningPayload.JobID) {
		t.Fatalf("idempotent replay = %+v, err=%v", replayRes, err)
	}

	if _, err := adapter(t.Context(), &toolbroker.ToolRequest{
		ToolName:       "exec",
		ToolVersion:    "v1",
		PrincipalClass: principal.ClassOwner,
		PrincipalID:    operationtest.OwnerID,
		SessionID:      "sess-1",
		Origin:         turn.Origin("discord"),
		IdempotencyKey: "bg-key-2",
		Arguments:      json.RawMessage(`{"command":["echo","second"],"background":true}`),
	}, approval.Constraints{}); err == nil {
		t.Fatal("2nd session job err = nil, want concurrency limit")
	} else {
		requireNotPerformedCode(t, err, shellexec.ErrorCodeExecConcurrencyLimit)
	}

	ops := shellexec.NewOperationsWithJobs(db, jobStore, mgr, clock.Now)
	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Clock:    clock,
		Catalogs: []operation.Catalog{shellexec.Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return ops.Bindings() },
	})

	sess2StatusReq := operationtest.RequestFor("aura_exec_jobs_status", json.RawMessage(`{"id":"`+runningPayload.JobID+`"}`), "status-s2")
	sess2StatusReq.SessionID = "sess-2"
	if got := rig.Execute(t.Context(), sess2StatusReq); got.Class == toolbroker.ResultOK || got.Err == nil || !strings.Contains(got.Err.Error(), string(shellexec.ErrorCodeExecJobNotFound)) {
		t.Fatalf("cross-session status = %+v, want %s", got, shellexec.ErrorCodeExecJobNotFound)
	}

	sess1ListReq := operationtest.RequestFor("aura_exec_jobs_list", json.RawMessage(`{}`), "list-s1")
	sess1ListReq.SessionID = "sess-1"
	listOut := rig.Execute(t.Context(), sess1ListReq)
	if listOut.Class != toolbroker.ResultOK || !strings.Contains(listOut.Output, runningPayload.JobID) || strings.Contains(listOut.Output, "SUPER_SECRET_BG_TOKEN_99") {
		t.Fatalf("aura_exec_jobs_list = %+v", listOut)
	}

	sess1StopReq := operationtest.RequestFor("aura_exec_jobs_stop", json.RawMessage(`{"id":"`+runningPayload.JobID+`"}`), "stop-s1-1")
	sess1StopReq.SessionID = "sess-1"
	stopOut := rig.Execute(t.Context(), sess1StopReq)
	if stopOut.Class != toolbroker.ResultOK || !strings.Contains(stopOut.Output, `"stopped":true`) {
		t.Fatalf("aura_exec_jobs_stop = %+v", stopOut)
	}
	sess1StopAgain := operationtest.RequestFor("aura_exec_jobs_stop", json.RawMessage(`{"id":"`+runningPayload.JobID+`"}`), "stop-s1-2")
	sess1StopAgain.SessionID = "sess-1"
	stopAgain := rig.Execute(t.Context(), sess1StopAgain)
	if stopAgain.Class != toolbroker.ResultOK || !strings.Contains(stopAgain.Output, `"stopped":false`) {
		t.Fatalf("idempotent aura_exec_jobs_stop = %+v", stopAgain)
	}

	noMgrOps := shellexec.NewOperations(db, clock.Now)
	noMgrRig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Clock:    clock,
		Catalogs: []operation.Catalog{shellexec.Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return noMgrOps.Bindings() },
	})
	noMgrStopReq := operationtest.RequestFor("aura_exec_jobs_stop", json.RawMessage(`{"id":"`+runningPayload.JobID+`"}`), "stop-nomgr")
	noMgrStopReq.SessionID = "sess-1"
	if got := noMgrRig.Execute(t.Context(), noMgrStopReq); got.Class == toolbroker.ResultOK || got.Err == nil || !strings.Contains(got.Err.Error(), string(shellexec.ErrorCodeExecJobUnavailable)) {
		t.Fatalf("no-manager jobs-stop = %+v, want %s", got, shellexec.ErrorCodeExecJobUnavailable)
	}

	if err := jobStore.Insert(t.Context(), &shellexec.Job{
		ID:             "ej_crashed_1",
		SessionID:      "sess-1",
		OwnerID:        operationtest.OwnerID,
		CommandSummary: "sleep 999",
		State:          shellexec.JobStateRunning,
		TimeoutMS:      60000,
	}); err != nil {
		t.Fatalf("insert crashed job: %v", err)
	}
	reconciled, err := mgr.ReconcileOnStart(t.Context())
	if err != nil || reconciled != 1 {
		t.Fatalf("ReconcileOnStart = %d, err=%v, want 1", reconciled, err)
	}
	recJob, err := jobStore.Get(t.Context(), "ej_crashed_1")
	if err != nil || recJob.State != shellexec.JobStateInterruptedByRestart {
		t.Fatalf("reconciled job = %+v, err=%v", recJob, err)
	}
	pruned, err := jobStore.PruneTerminal(t.Context(), clock.Now().Add(time.Hour))
	if err != nil || pruned != 2 {
		t.Fatalf("PruneTerminal = %d, err=%v, want 2", pruned, err)
	}
}

func TestJobManagerLaunchDuringShutdownRace(t *testing.T) {
	t.Parallel()
	db := operationtest.OpenDatabase(t, workspace.Schema(), shellexec.Schema())
	clock := durabletest.NewManualClock(operationtest.Epoch)
	seedExecSession(t, turnstore.NewSessionService(db), "sess-race")

	enteredStart := make(chan struct{})
	releaseStart := make(chan struct{})
	proc := newFakeJobProcess()
	bgCfg := shellexec.DefaultBackgroundConfig()
	bgCfg.MaxConcurrentPerSession = 1

	mgr := shellexec.NewJobManager(&shellexec.JobManagerDeps{
		Store:     shellexec.NewJobStore(db, clock.Now),
		Config:    bgCfg,
		Workspace: t.TempDir(),
		Now:       clock.Now,
		StartProcess: func(_ context.Context, _ *sandbox.Spec, _ sandbox.ProcessOptions, _ string, _ ...string) (shellexec.JobProcess, error) {
			close(enteredStart)
			<-releaseStart
			return proc, nil
		},
	})

	launchErrCh := make(chan error, 1)
	go func() {
		_, err := mgr.Launch(t.Context(), &shellexec.LaunchJobRequest{
			SessionID: "sess-race",
			OwnerID:   operationtest.OwnerID,
			Origin:    "discord",
			Command:   []string{"echo", "race"},
			Timeout:   time.Minute,
		})
		launchErrCh <- err
	}()

	<-enteredStart

	shutdownErrCh := make(chan error, 1)
	go func() {
		shutdownErrCh <- mgr.Shutdown(t.Context())
	}()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		_, probeErr := mgr.Launch(t.Context(), &shellexec.LaunchJobRequest{
			SessionID: "sess-race",
			OwnerID:   operationtest.OwnerID,
			Origin:    "discord",
			Command:   []string{"echo", "probe"},
			Timeout:   time.Minute,
		})
		if fault.HasCode(probeErr, shellexec.ErrorCodeExecJobUnavailable) {
			break
		}
		runtime.Gosched()
	}

	close(releaseStart)

	launchErr := <-launchErrCh
	if !fault.HasCode(launchErr, shellexec.ErrorCodeExecJobUnavailable) {
		t.Fatalf("Launch during Shutdown err = %v, want %s", launchErr, shellexec.ErrorCodeExecJobUnavailable)
	}
	if err := <-shutdownErrCh; err != nil {
		t.Fatalf("Shutdown err = %v", err)
	}
	if !proc.stopped.Load() {
		t.Fatal("expected spawned process to be stopped when Shutdown raced with Launch")
	}
}

func TestJobManagerWaitSecondsInlineAndOutboxParity(t *testing.T) {
	t.Parallel()
	db := operationtest.OpenDatabase(t, workspace.Schema(), shellexec.Schema())
	clock := durabletest.NewManualClock(operationtest.Epoch)
	seedExecSession(t, turnstore.NewSessionService(db), "sess-wait")

	wsDir := t.TempDir()
	jobStore := shellexec.NewJobStore(db, clock.Now)

	var mu sync.Mutex
	var finishImmediately bool
	var onSpawn func(*fakeJobProcess)
	mgr := shellexec.NewJobManager(&shellexec.JobManagerDeps{
		Store:     jobStore,
		Config:    shellexec.DefaultBackgroundConfig(),
		Workspace: wsDir,
		Now:       clock.Now,
		StartProcess: func(_ context.Context, _ *sandbox.Spec, opts sandbox.ProcessOptions, _ string, _ ...string) (shellexec.JobProcess, error) {
			p := newFakeJobProcess()
			_, _ = opts.Stdout.Write([]byte("inline output\n"))
			mu.Lock()
			imm := finishImmediately
			cb := onSpawn
			mu.Unlock()
			if imm {
				p.finish(sandbox.Result{ExitCode: 0})
			}
			if cb != nil {
				cb(p)
			}
			return p, nil
		},
	})
	t.Cleanup(func() { _ = mgr.Shutdown(context.Background()) })

	countOutbox := func(jobID string) int {
		t.Helper()
		var n int
		if err := db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM exec_completion_outbox WHERE job_id = ?`, jobID).Scan(&n); err != nil {
			t.Fatalf("query exec_completion_outbox: %v", err)
		}
		return n
	}

	mu.Lock()
	finishImmediately = true
	mu.Unlock()
	inlineRes, err := mgr.Launch(t.Context(), &shellexec.LaunchJobRequest{
		SessionID:   "sess-wait",
		OwnerID:     operationtest.OwnerID,
		Origin:      "discord",
		Command:     []string{"echo", "fast"},
		Timeout:     time.Minute,
		WaitSeconds: 5,
	})
	if err != nil {
		t.Fatalf("inline Launch: %v", err)
	}
	if !inlineRes.FinishedInline || !inlineRes.WakeupSuppressed || inlineRes.Job.State != shellexec.JobStateSucceeded {
		t.Fatalf("inlineRes = %+v, want FinishedInline=true WakeupSuppressed=true State=succeeded", inlineRes)
	}
	if got := countOutbox(inlineRes.Job.ID); got != 0 {
		t.Fatalf("inline outbox count = %d, want 0", got)
	}

	var asyncProc *fakeJobProcess
	ctxCancel, cancel := context.WithCancel(t.Context())
	defer cancel()
	mu.Lock()
	finishImmediately = false
	onSpawn = func(p *fakeJobProcess) {
		asyncProc = p
		cancel()
	}
	mu.Unlock()

	asyncRes, err := mgr.Launch(ctxCancel, &shellexec.LaunchJobRequest{
		SessionID:   "sess-wait",
		OwnerID:     operationtest.OwnerID,
		Origin:      "discord",
		Command:     []string{"echo", "slow"},
		Timeout:     time.Minute,
		WaitSeconds: 5,
	})
	if err != nil {
		t.Fatalf("async Launch: %v", err)
	}
	if asyncRes.FinishedInline || asyncRes.WakeupSuppressed || asyncRes.Job.State != shellexec.JobStateRunning {
		t.Fatalf("asyncRes = %+v, want FinishedInline=false WakeupSuppressed=false State=running", asyncRes)
	}

	asyncProc.finish(sandbox.Result{ExitCode: 0})
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		snap, sErr := mgr.Status(t.Context(), asyncRes.Job.ID)
		if sErr == nil && snap.State == shellexec.JobStateSucceeded {
			break
		}
		runtime.Gosched()
	}
	if got := countOutbox(asyncRes.Job.ID); got != 1 {
		t.Fatalf("async outbox count = %d, want 1", got)
	}

	mu.Lock()
	finishImmediately = true
	onSpawn = nil
	mu.Unlock()
	adapter, err := shellexec.NewAdapter(&shellexec.Options{
		Workspace:      wsDir,
		Timeout:        30 * time.Second,
		MaxStdoutBytes: 65536,
		MaxStderrBytes: 65536,
		Background:     shellexec.DefaultBackgroundConfig(),
		Jobs:           mgr,
	})
	if err != nil {
		t.Fatalf("NewAdapter: %v", err)
	}
	fallbackRes, err := adapter(t.Context(), &toolbroker.ToolRequest{
		ToolName:       "exec",
		ToolVersion:    "v1",
		PrincipalClass: principal.ClassOwner,
		PrincipalID:    "",
		SessionID:      "sess-wait",
		Origin:         turn.Origin("discord"),
		Arguments:      json.RawMessage(`{"command":["echo","owner"],"background":true,"wait_seconds":5}`),
	}, approval.Constraints{})
	if err != nil || fallbackRes.Class != toolbroker.ResultOK {
		t.Fatalf("empty PrincipalID background exec = %+v, err=%v", fallbackRes, err)
	}
}

func requireNotPerformedCode(t *testing.T, err error, want shellexec.ErrorCode) {
	t.Helper()
	var np *toolbroker.NotPerformedError
	if !errors.As(err, &np) || np.Code != string(want) {
		t.Fatalf("err = %v, want NotPerformedError with code %s", err, want)
	}
	if !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
		t.Fatalf("err = %v, want ResultPolicyDenied", err)
	}
}

func TestJobManagerElapsedDurationUsesRawClockAndClampsBackwardJump(t *testing.T) {
	t.Parallel()
	db := operationtest.OpenDatabase(t, workspace.Schema(), shellexec.Schema())
	seedExecSession(t, turnstore.NewSessionService(db), "sess-clock")
	wsDir := t.TempDir()
	var currentMu sync.Mutex
	base := time.Date(2026, 4, 1, 12, 0, 0, 0, time.FixedZone("UTC+7", 7*3600))
	current := base
	nowFn := func() time.Time {
		currentMu.Lock()
		defer currentMu.Unlock()
		return current
	}
	setNow := func(ts time.Time) {
		currentMu.Lock()
		current = ts
		currentMu.Unlock()
	}

	var procMu sync.Mutex
	var lastProc *fakeJobProcess
	var capturedEnv []string
	mgr := shellexec.NewJobManager(&shellexec.JobManagerDeps{
		Store:     shellexec.NewJobStore(db, nowFn),
		Config:    shellexec.DefaultBackgroundConfig(),
		Workspace: wsDir,
		Now:       nowFn,
		StartProcess: func(_ context.Context, spec *sandbox.Spec, _ sandbox.ProcessOptions, _ string, _ ...string) (shellexec.JobProcess, error) {
			proc := newFakeJobProcess()
			procMu.Lock()
			lastProc = proc
			capturedEnv = append([]string(nil), spec.AllowEnv...)
			procMu.Unlock()
			return proc, nil
		},
	})
	t.Cleanup(func() { _ = mgr.Shutdown(t.Context()) })

	res, err := mgr.Launch(t.Context(), &shellexec.LaunchJobRequest{
		SessionID: "sess-clock",
		OwnerID:   operationtest.OwnerID,
		Origin:    "discord",
		Command:   []string{"sleep", "5"},
		Timeout:   time.Minute,
	})
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if !strings.HasSuffix(res.Job.StartedAt, "Z") {
		t.Fatalf("StartedAt = %q, want UTC RFC3339 timestamp", res.Job.StartedAt)
	}
	procMu.Lock()
	envSnap := append([]string(nil), capturedEnv...)
	proc := lastProc
	procMu.Unlock()
	var hasPath, hasGitLocks bool
	for _, kv := range envSnap {
		if strings.HasPrefix(kv, "PATH=") {
			hasPath = true
		}
		if kv == "GIT_OPTIONAL_LOCKS=0" {
			hasGitLocks = true
		}
	}
	if !hasPath || !hasGitLocks {
		t.Fatalf("normalized AllowEnv = %v, want PATH and GIT_OPTIONAL_LOCKS=0", envSnap)
	}

	setNow(base.Add(750 * time.Millisecond))
	snap, err := mgr.Status(t.Context(), res.Job.ID)
	if err != nil {
		t.Fatalf("Status forward: %v", err)
	}
	if snap.DurationMS != 750 {
		t.Fatalf("active DurationMS = %d, want 750", snap.DurationMS)
	}

	setNow(base.Add(-5 * time.Second))
	snapBack, err := mgr.Status(t.Context(), res.Job.ID)
	if err != nil {
		t.Fatalf("Status backward: %v", err)
	}
	if snapBack.DurationMS != 0 {
		t.Fatalf("backward jump active DurationMS = %d, want 0", snapBack.DurationMS)
	}

	setNow(base.Add(1500 * time.Millisecond))
	proc.finish(sandbox.Result{ExitCode: 0})
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		settled, sErr := mgr.Status(t.Context(), res.Job.ID)
		if sErr == nil && settled.State == shellexec.JobStateSucceeded {
			if settled.DurationMS != 1500 {
				t.Fatalf("settled DurationMS = %d, want 1500", settled.DurationMS)
			}
			return
		}
		runtime.Gosched()
	}
	t.Fatal("job did not settle before deadline")
}

func TestBackgroundExecJobSeccompSIGSYSShellClarity(t *testing.T) {
	const (
		shellReason  = "killed by sandbox seccomp policy (shell subshells are blocked; pass direct argv command without shell: true)"
		directReason = "killed by sandbox seccomp policy (disallowed syscall)"
	)
	for _, tc := range []struct {
		name       string
		shell      bool
		wantReason string
	}{
		{name: "shell true", shell: true, wantReason: shellReason},
		{name: "shell false", shell: false, wantReason: directReason},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := operationtest.OpenDatabase(t, workspace.Schema(), shellexec.Schema())
			seedExecSession(t, turnstore.NewSessionService(db), "sess-sigsys")
			store := shellexec.NewJobStore(db, nil)
			cfg := shellexec.DefaultBackgroundConfig()
			cfg.Enabled = true
			mgr := shellexec.NewJobManager(&shellexec.JobManagerDeps{
				Store:     store,
				Config:    cfg,
				Workspace: t.TempDir(),
				StartProcess: func(_ context.Context, _ *sandbox.Spec, _ sandbox.ProcessOptions, _ string, _ ...string) (shellexec.JobProcess, error) {
					proc := newFakeJobProcess()
					proc.finish(sandbox.Result{ExitCode: -1, Signal: int(syscall.SIGSYS)})
					return proc, nil
				},
			})
			defer func() { _ = mgr.Shutdown(t.Context()) }()
			res, err := mgr.Launch(t.Context(), &shellexec.LaunchJobRequest{
				SessionID:   "sess-sigsys",
				TurnID:      "turn-sigsys",
				AgentID:     "main",
				OwnerID:     principal.OwnerID,
				Origin:      string(turn.OriginTerminal),
				Command:     []string{"echo", "hi"},
				Shell:       tc.shell,
				Timeout:     10 * time.Second,
				WaitSeconds: 5,
			})
			if err != nil {
				t.Fatalf("Launch: %v", err)
			}
			if !res.FinishedInline || res.Job.State != shellexec.JobStateFailed || res.Job.SignalName != "SIGSYS" || res.Job.Reason != tc.wantReason {
				t.Fatalf("job = %+v, want failed SIGSYS reason %q", res.Job, tc.wantReason)
			}
		})
	}
}
