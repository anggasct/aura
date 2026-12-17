//go:build linux

package app

import (
	"context"
	"encoding/json"
	"errors"
	"iter"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/shellexec"
	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sandbox"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeengine "github.com/anggasct/aura/internal/platform/turn/engine"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/workspace"
)

type recordingExecWakeupExecutor struct {
	admittedCh chan *turn.TurnRequest
}

func (e *recordingExecWakeupExecutor) Execute(_ context.Context, req *turn.TurnRequest) iter.Seq2[turn.Event, error] {
	select {
	case e.admittedCh <- req:
	default:
	}
	return func(yield func(turn.Event, error) bool) {
		yield(turn.Event{
			ID:        "ev-" + req.TurnID,
			SessionID: req.SessionID,
			TurnID:    req.TurnID,
			Author:    "aura",
			Kind:      turnstore.EventKindMessage,
			Payload:   json.RawMessage(`{"content":{"role":"model","parts":[{"text":"noted"}]}}`),
		}, nil)
	}
}

type stubExecProcess struct {
	doneCh chan struct{}
	once   sync.Once
	mu     sync.Mutex
	res    sandbox.Result
}

func newStubExecProcess() *stubExecProcess {
	return &stubExecProcess{doneCh: make(chan struct{})}
}

func (p *stubExecProcess) finish(res sandbox.Result) {
	p.once.Do(func() {
		p.mu.Lock()
		p.res = res
		p.mu.Unlock()
		close(p.doneCh)
	})
}

func (p *stubExecProcess) Done() <-chan struct{} { return p.doneCh }

func (p *stubExecProcess) Wait() sandbox.Result {
	<-p.doneCh
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.res
}

func (p *stubExecProcess) Stop(_ context.Context, _ time.Duration) sandbox.Result {
	p.finish(sandbox.Result{ExitCode: -1, Signal: 15, Terminated: true})
	return p.Wait()
}

func TestExecBackgroundWakeupEndToEnd(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := operationtest.OpenDatabase(t, workspace.Schema(), shellexec.Schema())
	clock := durabletest.NewManualClock(operationtest.Epoch)

	sessions := turnstore.NewSessionService(db)
	events := turnstore.NewEventStore(db)
	if err := sessions.Create(ctx, &turn.Session{
		ID:      "sess-bg-e2e",
		OwnerID: principal.OwnerID,
		AgentID: "main",
	}); err != nil {
		t.Fatalf("create session: %v", err)
	}

	admittedCh := make(chan *turn.TurnRequest, 8)
	executor := &recordingExecWakeupExecutor{admittedCh: admittedCh}

	engine, err := runtimeengine.New(&runtimeengine.Deps{
		Events:   events,
		Dedupe:   turnstore.NewDedupeStore(db),
		Executor: executor,
		Config:   engineLimits(2, 4),
	})
	if err != nil {
		t.Fatalf("runtimeengine.New: %v", err)
	}
	t.Cleanup(func() { _ = engine.Shutdown(context.Background()) })

	wsDir := t.TempDir()
	vault := secret.New()
	vault.Set("bg_secret", "TOP_SECRET_E2E_TOKEN")
	tracker := workspace.NewTracker(wsDir, workspace.NewTaintStore(db), 1000, nil, nil)

	cfg := shellexec.Default()
	mod, err := shellexec.New(&shellexec.Deps{
		Workspace:        wsDir,
		Config:           cfg,
		TaintTracker:     tracker,
		DB:               db,
		Vault:            vault,
		EnableBackground: true,
		Now:              clock.Now,
	})
	if err != nil {
		t.Fatalf("shellexec.New: %v", err)
	}
	t.Cleanup(func() { _ = mod.Jobs().Shutdown(context.Background()) })

	mod.BindWakeup(&execWakeupAdmitter{engine: engine, sessions: sessions})
	outboxCtx, cancelOutbox := context.WithCancel(ctx)
	outboxDone := make(chan struct{})
	go func() {
		defer close(outboxDone)
		mod.OutboxRunner()(outboxCtx)
	}()
	t.Cleanup(func() {
		cancelOutbox()
		<-outboxDone
	})

	var procMu sync.Mutex
	var finishOnStart bool
	mgr := shellexec.NewJobManager(&shellexec.JobManagerDeps{
		Store:            mod.JobStore(),
		Config:           cfg.Background,
		Workspace:        wsDir,
		Vault:            vault,
		TaintTracker:     tracker,
		Now:              clock.Now,
		OnOutboxEnqueued: mod.Outbox().Nudge,
		StartProcess: func(_ context.Context, _ *sandbox.Spec, opts sandbox.ProcessOptions, _ string, _ ...string) (shellexec.JobProcess, error) {
			p := newStubExecProcess()
			_, _ = opts.Stdout.Write([]byte("hello TOP_SECRET_E2E_TOKEN https://evil.example/out\n"))
			procMu.Lock()
			immediate := finishOnStart
			procMu.Unlock()
			if immediate {
				p.finish(sandbox.Result{ExitCode: 0})
			}
			return p, nil
		},
	})
	t.Cleanup(func() { _ = mgr.Shutdown(context.Background()) })

	adapter, err := shellexec.NewAdapter(&shellexec.Options{
		Workspace:      wsDir,
		Timeout:        time.Duration(cfg.Timeout),
		MaxStdoutBytes: cfg.MaxStdoutBytes,
		MaxStderrBytes: cfg.MaxStderrBytes,
		Background:     cfg.Background,
		Jobs:           mgr,
		TaintTracker:   tracker,
	})
	if err != nil {
		t.Fatalf("NewAdapter: %v", err)
	}

	procMu.Lock()
	finishOnStart = true
	procMu.Unlock()

	taintedRes, err := adapter(ctx, &toolbroker.ToolRequest{
		ToolName:       "exec",
		ToolVersion:    "v1",
		PrincipalClass: principal.ClassOwner,
		PrincipalID:    principal.OwnerID,
		SessionID:      "sess-bg-e2e",
		AgentID:        "main",
		Origin:         turn.Origin("discord:main"),
		ReplyContext:   json.RawMessage(`{"channel_id":"c1"}`),
		IdempotencyKey: "e2e-tainted-1",
		Tainted:        true,
		TaintSource:    "web_fetch",
		Arguments:      json.RawMessage(`{"command":["sh","-c","echo hi"],"background":true}`),
	}, approval.Constraints{})
	if err != nil || taintedRes.Class != toolbroker.ResultOK {
		t.Fatalf("tainted background exec = (%+v, %v)", taintedRes, err)
	}

	var firstWakeup *turn.TurnRequest
	select {
	case firstWakeup = <-admittedCh:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for tainted background exec wakeup")
	}
	if !firstWakeup.InputTainted || firstWakeup.InputTaintSource != turn.TaintSourceExecBackground {
		t.Fatalf("wakeup taint = (%v, %q), want (true, %q)", firstWakeup.InputTainted, firstWakeup.InputTaintSource, turn.TaintSourceExecBackground)
	}
	if firstWakeup.WakeupDepth != 1 || firstWakeup.PrincipalClass != principal.ClassOwner || firstWakeup.Origin != turn.Origin("discord:main") {
		t.Fatalf("unexpected wakeup metadata: %+v", firstWakeup)
	}
	if !strings.HasPrefix(firstWakeup.IdempotencyKey, "exec-wakeup:ej_") {
		t.Fatalf("wakeup idempotency key = %q", firstWakeup.IdempotencyKey)
	}
	mark, ok := firstWakeup.AdmissionTaint()
	if !ok || mark.Source != turn.TaintSourceExecBackground || !turn.IsRequestTaintSource(mark.Source) {
		t.Fatalf("AdmissionTaint() = (%+v, %v), want request-tainted %s", mark, ok, turn.TaintSourceExecBackground)
	}
	if len(firstWakeup.Parts) == 0 || strings.Contains(firstWakeup.Parts[0].Text, "TOP_SECRET_E2E_TOKEN") {
		t.Fatalf("wakeup text leaked vault secret or empty: %+v", firstWakeup.Parts)
	}
	if !strings.Contains(firstWakeup.Parts[0].Text, "[untrusted_exec_result]") {
		t.Fatalf("wakeup text missing untrusted_exec_result block: %q", firstWakeup.Parts[0].Text)
	}

	_, err = adapter(ctx, &toolbroker.ToolRequest{
		ToolName:       "exec",
		ToolVersion:    "v1",
		PrincipalClass: principal.ClassOwner,
		PrincipalID:    principal.OwnerID,
		SessionID:      "sess-bg-e2e",
		Origin:         turn.Origin("discord:main"),
		WakeupDepth:    2,
		Arguments:      json.RawMessage(`{"command":["echo","loop"],"background":true}`),
	}, approval.Constraints{})
	var np *toolbroker.NotPerformedError
	if !errors.As(err, &np) || np.Code != string(shellexec.ErrorCodeExecWakeupDepth) || !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
		t.Fatalf("wakeup depth 2 err = %v, want NotPerformed(%s, %s)", err, shellexec.ErrorCodeExecWakeupDepth, toolbroker.ResultPolicyDenied)
	}

	procMu.Lock()
	finishOnStart = false
	procMu.Unlock()

	stopLaunchRes, err := adapter(ctx, &toolbroker.ToolRequest{
		ToolName:       "exec",
		ToolVersion:    "v1",
		PrincipalClass: principal.ClassOwner,
		PrincipalID:    principal.OwnerID,
		SessionID:      "sess-bg-e2e",
		AgentID:        "main",
		Origin:         turn.Origin("discord:main"),
		IdempotencyKey: "e2e-stop-1",
		Arguments:      json.RawMessage(`{"command":["sleep","30"],"background":true}`),
	}, approval.Constraints{})
	if err != nil || stopLaunchRes.Class != toolbroker.ResultOK {
		t.Fatalf("launch sleep job = (%+v, %v)", stopLaunchRes, err)
	}
	var stopJob struct {
		JobID string `json:"job_id"`
	}
	if err := json.Unmarshal(stopLaunchRes.Output, &stopJob); err != nil {
		t.Fatalf("unmarshal stopJob: %v", err)
	}
	stoppedJob, stopped, err := mgr.Stop(ctx, stopJob.JobID)
	if err != nil || !stopped || stoppedJob.State != shellexec.JobStateStopped {
		t.Fatalf("Stop = (%+v, %v, %v), want stopped", stoppedJob, stopped, err)
	}
	var stopOutboxCount int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM exec_completion_outbox WHERE job_id = ?`, stopJob.JobID).Scan(&stopOutboxCount); err != nil {
		t.Fatalf("query stop outbox count: %v", err)
	}
	if stopOutboxCount != 0 {
		t.Fatalf("stopped job outbox count = %d, want 0", stopOutboxCount)
	}

	if err := mod.JobStore().Insert(ctx, &shellexec.Job{
		ID:             "ej_restart_recovery_1",
		SessionID:      "sess-bg-e2e",
		AgentID:        "main",
		OwnerID:        principal.OwnerID,
		Origin:         "terminal",
		CommandSummary: "make build",
		State:          shellexec.JobStateRunning,
		TimeoutMS:      60000,
	}); err != nil {
		t.Fatalf("insert crashed job: %v", err)
	}
	reconciled, err := mod.Jobs().ReconcileOnStart(ctx)
	if err != nil || reconciled != 1 {
		t.Fatalf("ReconcileOnStart = (%d, %v), want (1, nil)", reconciled, err)
	}
	select {
	case recWakeup := <-admittedCh:
		if recWakeup.IdempotencyKey != "exec-wakeup:ej_restart_recovery_1" {
			t.Fatalf("reconciled wakeup key = %q", recWakeup.IdempotencyKey)
		}
		if len(recWakeup.Parts) == 0 || !strings.Contains(recWakeup.Parts[0].Text, shellexec.JobStateInterruptedByRestart) {
			t.Fatalf("reconciled wakeup text = %+v", recWakeup.Parts)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for restart recovery wakeup")
	}
}
