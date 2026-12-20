package shellexec

import (
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sandbox"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/turn"
	"github.com/anggasct/aura/internal/platform/workspace"
)

const defaultStopGrace = 2 * time.Second

type JobProcess interface {
	Done() <-chan struct{}
	Wait() sandbox.Result
	Stop(ctx context.Context, grace time.Duration) sandbox.Result
}

type ProcessStarter func(ctx context.Context, spec *sandbox.Spec, opts sandbox.ProcessOptions, command string, args ...string) (JobProcess, error)

type JobManagerDeps struct {
	Store                  *JobStore
	Config                 BackgroundConfig
	Workspace              string
	Environment            []string
	Vault                  *secret.Vault
	TaintTracker           *workspace.Tracker
	Logger                 *slog.Logger
	Now                    func() time.Time
	StartProcess           ProcessStarter
	StartUnconfinedProcess ProcessStarter
	OnOutboxEnqueued       func()
}

type activeJob struct {
	job                Job
	proc               JobProcess
	cancel             context.CancelFunc
	stdout             *tailRingBuffer
	stderr             *tailRingBuffer
	effectScope        workspace.EffectScope
	launchTainted      bool
	hadRecordsAtLaunch bool
	launchHasErr       bool
	started            time.Time

	mu             sync.Mutex
	waitingInline  bool
	stoppedByUser  bool
	suppressWakeup bool
	shuttingDown   bool
	done           chan struct{}
	settled        *Job
}

type JobManager struct {
	store               *JobStore
	cfg                 BackgroundConfig
	workspace           string
	environment         []string
	vault               *secret.Vault
	tracker             *workspace.Tracker
	logger              *slog.Logger
	now                 func() time.Time
	startProc           ProcessStarter
	startUnconfinedProc ProcessStarter
	onOutboxEnqueued    func()

	mu           sync.Mutex
	shuttingDown bool
	active       map[string]*activeJob
	sessionCount map[string]int
	wg           sync.WaitGroup
}

func NewJobManager(deps *JobManagerDeps) *JobManager {
	cfg := deps.Config
	if !cfg.Enabled && cfg.MaxOutputBytes == 0 {
		cfg = DefaultBackgroundConfig()
		cfg.Enabled = false
	}
	now := deps.Now
	if now == nil {
		now = time.Now
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	starter := deps.StartProcess
	if starter == nil {
		starter = func(ctx context.Context, spec *sandbox.Spec, opts sandbox.ProcessOptions, command string, args ...string) (JobProcess, error) {
			return sandbox.StartProcess(ctx, spec, opts, command, args...)
		}
	}
	unconfinedStarter := deps.StartUnconfinedProcess
	if unconfinedStarter == nil {
		unconfinedStarter = func(ctx context.Context, spec *sandbox.Spec, opts sandbox.ProcessOptions, command string, args ...string) (JobProcess, error) {
			return sandbox.StartProcessUnconfined(ctx, spec, opts, command, args...)
		}
	}
	return &JobManager{
		store:               deps.Store,
		cfg:                 cfg,
		workspace:           deps.Workspace,
		environment:         normalizeEnvironment(deps.Environment),
		vault:               deps.Vault,
		tracker:             deps.TaintTracker,
		logger:              logger,
		now:                 now,
		startProc:           starter,
		startUnconfinedProc: unconfinedStarter,
		onOutboxEnqueued:    deps.OnOutboxEnqueued,
		active:              make(map[string]*activeJob),
		sessionCount:        make(map[string]int),
	}
}

func (m *JobManager) nudgeOutbox() {
	if m != nil && m.onOutboxEnqueued != nil {
		m.onOutboxEnqueued()
	}
}

type LaunchJobRequest struct {
	IdempotencyKey     string
	SessionID          string
	TurnID             string
	AgentID            string
	OwnerID            string
	Origin             string
	ReplyContextJSON   json.RawMessage
	WakeupDepth        int
	Command            []string
	Shell              bool
	Cwd                string
	WorkDir            string
	Subdir             string
	Profile            sandbox.Profile
	WorkingDirReadOnly bool
	ReadOnlyPaths      []string
	ReadWritePaths     []string
	Unconfined         bool
	Timeout            time.Duration
	WaitSeconds        int
	Tainted            bool
	TaintSource        string
}

type LaunchJobResult struct {
	Job              Job
	FinishedInline   bool
	WakeupSuppressed bool
	LaunchTainted    bool
}

func (m *JobManager) Launch(ctx context.Context, req *LaunchJobRequest) (*LaunchJobResult, error) {
	if m == nil || m.store == nil {
		return nil, fault.New(ErrorCodeExecJobUnavailable, "background exec supervisor is not running")
	}
	if req.IdempotencyKey != "" {
		existing, found, err := m.store.GetByIdempotency(ctx, req.SessionID, req.IdempotencyKey)
		if err != nil {
			return nil, err
		}
		if found && existing != nil {
			snap, err := m.Status(ctx, existing.ID)
			if err == nil && snap != nil {
				return &LaunchJobResult{
					Job:            *snap,
					FinishedInline: snap.State != JobStateRunning,
					LaunchTainted:  snap.Tainted,
				}, nil
			}
			return &LaunchJobResult{
				Job:            *existing,
				FinishedInline: existing.State != JobStateRunning,
				LaunchTainted:  existing.Tainted,
			}, nil
		}
	}

	jobID, err := newJobID()
	if err != nil {
		return nil, err
	}

	m.mu.Lock()
	if m.shuttingDown {
		m.mu.Unlock()
		return nil, fault.New(ErrorCodeExecJobUnavailable, "background exec supervisor is shutting down")
	}
	if m.sessionCount[req.SessionID] >= m.cfg.MaxConcurrentPerSession {
		m.mu.Unlock()
		return nil, fault.New(ErrorCodeExecConcurrencyLimit, "session background exec concurrency limit reached")
	}
	if len(m.active) >= m.cfg.MaxConcurrentGlobal {
		m.mu.Unlock()
		return nil, fault.New(ErrorCodeExecConcurrencyLimit, "global background exec concurrency limit reached")
	}
	m.active[jobID] = nil
	m.sessionCount[req.SessionID]++
	m.wg.Add(1)
	m.mu.Unlock()

	releaseSlot := func() {
		m.mu.Lock()
		delete(m.active, jobID)
		if m.sessionCount[req.SessionID] > 1 {
			m.sessionCount[req.SessionID]--
		} else {
			delete(m.sessionCount, req.SessionID)
		}
		m.mu.Unlock()
		m.wg.Done()
	}

	var effectScope workspace.EffectScope
	var hadRecordsAtLaunch bool
	var launchHasErr bool
	if m.tracker != nil && m.tracker.Store() != nil {
		effectScope = m.tracker.BeginEffect(ctx, req.Tainted, req.TaintSource, req.SessionID)
		has, hErr := m.tracker.Store().HasRecords(ctx)
		hadRecordsAtLaunch = has
		launchHasErr = hErr != nil
		if req.Tainted || hadRecordsAtLaunch || launchHasErr {
			src := req.TaintSource
			if src == "" {
				src = "workspace"
			}
			_, _ = m.tracker.Store().RecordWorkspaceWide(ctx, src, req.SessionID)
		}
	}

	launchTainted := req.Tainted || hadRecordsAtLaunch || launchHasErr
	taintSource := req.TaintSource
	if launchTainted && taintSource == "" {
		taintSource = "workspace"
	}

	cmdName := req.Command[0]
	cmdArgs := slices.Clone(req.Command[1:])
	if req.Shell {
		cmdName = "/bin/sh"
		cmdArgs = []string{"-c", strings.Join(req.Command, " ")}
	}

	outCap := int(m.cfg.MaxOutputBytes)
	if outCap <= 0 {
		outCap = 65536
	}
	stdoutRB := newTailRingBuffer(outCap)
	stderrRB := newTailRingBuffer(outCap)

	var spec *sandbox.Spec
	starter := m.startProc
	if req.Unconfined {
		workDir := req.WorkDir
		if workDir == "" {
			workDir = m.workspace
		}
		spec = &sandbox.Spec{
			WorkingDir: workDir,
			AllowEnv:   unconfinedEnvironment(m.environment, m.vault),
			Limits: sandbox.Limits{
				Timeout: req.Timeout,
			},
		}
		starter = m.startUnconfinedProc
	} else {
		workDir := req.WorkDir
		if workDir == "" {
			workDir = m.workspace
		}
		rwPaths := slices.Clone(req.ReadWritePaths)
		if len(rwPaths) == 0 && !req.WorkingDirReadOnly && req.Profile != sandbox.ProfileReadOnly && workDir != "" {
			rwPaths = []string{workDir}
		}
		spec = &sandbox.Spec{
			Profile:            req.Profile,
			WorkingDir:         workDir,
			WorkingDirReadOnly: req.WorkingDirReadOnly,
			Subdir:             req.Subdir,
			ReadOnlyPaths:      slices.Clone(req.ReadOnlyPaths),
			ReadWritePaths:     rwPaths,
			AllowEnv:           slices.Clone(m.environment),
			Limits: sandbox.Limits{
				Timeout:         req.Timeout,
				MemoryBytes:     m.cfg.MemoryBytes,
				MaxProcesses:    m.cfg.MaxProcesses,
				NoProcessRlimit: true,
				MaxOpenFiles:    m.cfg.MaxOpenFiles,
				FileBytes:       m.cfg.FileBytes,
			},
		}
	}

	procCtx, procCancel := context.WithCancel(context.WithoutCancel(ctx))
	proc, err := starter(procCtx, spec, sandbox.ProcessOptions{
		Stdout: stdoutRB,
		Stderr: stderrRB,
	}, cmdName, cmdArgs...)
	if err != nil {
		procCancel()
		if m.tracker != nil {
			_ = m.tracker.EndEffect(context.WithoutCancel(ctx), &effectScope)
		}
		releaseSlot()
		return nil, err
	}

	m.mu.Lock()
	shuttingDownAfterStart := m.shuttingDown
	m.mu.Unlock()
	if shuttingDownAfterStart {
		procCancel()
		_ = proc.Stop(context.WithoutCancel(ctx), 0)
		if m.tracker != nil {
			_ = m.tracker.EndEffect(context.WithoutCancel(ctx), &effectScope)
		}
		releaseSlot()
		return nil, fault.New(ErrorCodeExecJobUnavailable, "background exec supervisor is shutting down")
	}

	started := m.now()
	startedText := started.UTC().Format(jobTimeFormat)
	job := Job{
		ID:               jobID,
		IdempotencyKey:   req.IdempotencyKey,
		SessionID:        req.SessionID,
		TurnID:           req.TurnID,
		AgentID:          req.AgentID,
		OwnerID:          req.OwnerID,
		Origin:           req.Origin,
		ReplyContextJSON: string(req.ReplyContextJSON),
		WakeupDepth:      req.WakeupDepth,
		CommandSummary:   formatCommandSummary(req.Command, m.vault),
		Cwd:              req.Cwd,
		Shell:            req.Shell,
		State:            JobStateRunning,
		Tainted:          launchTainted,
		TaintSource:      taintSource,
		TimeoutMS:        req.Timeout.Milliseconds(),
		StartedAt:        startedText,
		UpdatedAt:        startedText,
	}

	if err := m.store.Insert(context.WithoutCancel(ctx), &job); err != nil {
		procCancel()
		_ = proc.Stop(context.WithoutCancel(ctx), 0)
		if m.tracker != nil {
			_ = m.tracker.EndEffect(context.WithoutCancel(ctx), &effectScope)
		}
		releaseSlot()
		return nil, err
	}

	aj := &activeJob{
		job:                job,
		proc:               proc,
		cancel:             procCancel,
		stdout:             stdoutRB,
		stderr:             stderrRB,
		effectScope:        effectScope,
		launchTainted:      req.Tainted,
		hadRecordsAtLaunch: hadRecordsAtLaunch,
		launchHasErr:       launchHasErr,
		started:            started,
		waitingInline:      req.WaitSeconds > 0,
		done:               make(chan struct{}),
	}

	m.mu.Lock()
	if m.shuttingDown {
		m.mu.Unlock()
		procCancel()
		_ = proc.Stop(context.WithoutCancel(ctx), 0)
		if m.tracker != nil {
			_ = m.tracker.EndEffect(context.WithoutCancel(ctx), &effectScope)
		}
		_ = m.store.Settle(context.WithoutCancel(ctx), &JobSettleUpdate{
			ID:            jobID,
			State:         JobStateInterruptedByRestart,
			Tainted:       launchTainted,
			TaintSource:   taintSource,
			Reason:        "process terminated when aura server restarted",
			EnqueueOutbox: true,
			OutboxSummary: "process terminated when aura server restarted",
		})
		releaseSlot()
		return nil, fault.New(ErrorCodeExecJobUnavailable, "background exec supervisor is shutting down")
	}
	m.active[jobID] = aj
	m.mu.Unlock()

	go m.supervise(procCtx, aj)

	if req.WaitSeconds > 0 {
		timer := time.NewTimer(time.Duration(req.WaitSeconds) * time.Second)
		defer timer.Stop()
		select {
		case <-aj.done:
			return m.inlineResult(aj, launchTainted), nil
		case <-timer.C:
		case <-ctx.Done():
		}
		aj.mu.Lock()
		claimed := aj.suppressWakeup
		if !claimed {
			aj.waitingInline = false
		}
		aj.mu.Unlock()
		if claimed {
			<-aj.done
			return m.inlineResult(aj, launchTainted), nil
		}
	}

	liveSnap := m.snapshotActive(aj)
	return &LaunchJobResult{
		Job:           liveSnap,
		LaunchTainted: launchTainted,
	}, nil
}

func (m *JobManager) inlineResult(aj *activeJob, launchTainted bool) *LaunchJobResult {
	aj.mu.Lock()
	settled := aj.settled
	suppressed := aj.suppressWakeup
	aj.mu.Unlock()
	if settled != nil {
		return &LaunchJobResult{
			Job:              *settled,
			FinishedInline:   true,
			WakeupSuppressed: suppressed,
			LaunchTainted:    launchTainted || settled.Tainted,
		}
	}
	return &LaunchJobResult{
		Job:              m.snapshotActive(aj),
		FinishedInline:   true,
		WakeupSuppressed: suppressed,
		LaunchTainted:    launchTainted,
	}
}

func (m *JobManager) supervise(procCtx context.Context, aj *activeJob) {
	defer m.wg.Done()
	defer aj.cancel()
	defer close(aj.done)

	res := aj.proc.Wait()
	bgCtx := context.WithoutCancel(procCtx)

	var outputTainted, hasAfter, afterErr bool
	if m.tracker != nil {
		outputTainted = m.tracker.EndEffect(bgCtx, &aj.effectScope)
		if m.tracker.Store() != nil {
			h, err := m.tracker.Store().HasRecords(bgCtx)
			hasAfter = h
			afterErr = err != nil
			if !aj.launchTainted && !aj.hadRecordsAtLaunch && !aj.launchHasErr && (hasAfter || afterErr) {
				_, _ = m.tracker.Store().RecordWorkspaceWide(bgCtx, "workspace", aj.job.SessionID)
			}
		}
	}

	finalTainted := aj.launchTainted || aj.hadRecordsAtLaunch || aj.launchHasErr || outputTainted || hasAfter || afterErr
	taintSource := aj.job.TaintSource
	if finalTainted && taintSource == "" {
		taintSource = "workspace"
	}

	rawOut, outBytes, outTrunc := aj.stdout.Snapshot()
	rawErr, errBytes, errTrunc := aj.stderr.Snapshot()
	redOut := redactStream(rawOut, m.vault)
	redErr := redactStream(rawErr, m.vault)

	durationMS := m.now().Sub(aj.started).Milliseconds()
	if durationMS < 0 {
		durationMS = 0
	}

	aj.mu.Lock()
	stoppedByUser := aj.stoppedByUser
	shuttingDown := aj.shuttingDown
	inline := aj.waitingInline
	if inline {
		aj.suppressWakeup = true
	}
	suppressWakeup := aj.suppressWakeup || stoppedByUser
	aj.mu.Unlock()

	state, reason, sigName := classifyJobOutcome(&res, jobOutcomeFlags{
		stoppedByUser: stoppedByUser,
		shuttingDown:  shuttingDown,
		shell:         aj.job.Shell,
	})
	exitCode := res.ExitCode
	exitPtr := &exitCode

	settle := &JobSettleUpdate{
		ID:              aj.job.ID,
		State:           state,
		Tainted:         finalTainted,
		TaintSource:     taintSource,
		ExitCode:        exitPtr,
		Signal:          res.Signal,
		SignalName:      sigName,
		Reason:          reason,
		OOMKilled:       res.OOMKilled,
		PidsLimited:     res.PidsLimited,
		DiskLimited:     res.DiskLimited,
		FileLimited:     res.FileLimited,
		StdoutTail:      redOut,
		StderrTail:      redErr,
		StdoutBytes:     outBytes,
		StderrBytes:     errBytes,
		StdoutTruncated: outTrunc,
		StderrTruncated: errTrunc,
		DurationMS:      durationMS,
		EnqueueOutbox:   !suppressWakeup,
		OutboxSummary:   BuildOutboxSummary(redOut, redErr, reason, m.vault),
	}

	if err := m.store.Settle(bgCtx, settle); err != nil {
		m.logger.WarnContext(bgCtx, "failed to settle background exec job",
			"component", "shellexec",
			"job_id", aj.job.ID,
			"error", err,
		)
	} else if settle.EnqueueOutbox {
		m.nudgeOutbox()
	}

	finalJob := aj.job
	finalJob.State = state
	finalJob.Tainted = finalTainted
	finalJob.TaintSource = taintSource
	finalJob.ExitCode = exitPtr
	finalJob.Signal = res.Signal
	finalJob.SignalName = sigName
	finalJob.Reason = reason
	finalJob.OOMKilled = res.OOMKilled
	finalJob.PidsLimited = res.PidsLimited
	finalJob.DiskLimited = res.DiskLimited
	finalJob.FileLimited = res.FileLimited
	finalJob.StdoutTail = redOut
	finalJob.StderrTail = redErr
	finalJob.StdoutBytes = outBytes
	finalJob.StderrBytes = errBytes
	finalJob.StdoutTruncated = outTrunc
	finalJob.StderrTruncated = errTrunc
	finalJob.DurationMS = durationMS
	finalJob.FinishedAt = m.now().UTC().Format(jobTimeFormat)
	finalJob.UpdatedAt = finalJob.FinishedAt

	aj.mu.Lock()
	aj.settled = &finalJob
	aj.mu.Unlock()

	m.mu.Lock()
	delete(m.active, aj.job.ID)
	if m.sessionCount[aj.job.SessionID] > 1 {
		m.sessionCount[aj.job.SessionID]--
	} else {
		delete(m.sessionCount, aj.job.SessionID)
	}
	m.mu.Unlock()
}

func (m *JobManager) Status(ctx context.Context, id string) (*Job, error) {
	if m == nil || m.store == nil {
		return nil, fault.New(ErrorCodeExecJobUnavailable, "background exec supervisor is not running")
	}
	m.mu.Lock()
	aj := m.active[id]
	m.mu.Unlock()
	if aj != nil {
		snap := m.snapshotActive(aj)
		return &snap, nil
	}
	return m.store.Get(ctx, id)
}

func (m *JobManager) Stop(ctx context.Context, id string) (*Job, bool, error) {
	if m == nil || m.store == nil {
		return nil, false, fault.New(ErrorCodeExecJobUnavailable, "background exec supervisor is not running")
	}
	m.mu.Lock()
	aj := m.active[id]
	m.mu.Unlock()
	if aj == nil {
		job, err := m.store.Get(ctx, id)
		if err != nil {
			return nil, false, err
		}
		return job, false, nil
	}
	aj.mu.Lock()
	aj.stoppedByUser = true
	aj.suppressWakeup = true
	aj.mu.Unlock()

	_ = aj.proc.Stop(ctx, defaultStopGrace)
	<-aj.done
	job, err := m.store.Get(ctx, id)
	if err != nil {
		return nil, false, err
	}
	return job, job.State == JobStateStopped, nil
}

func (m *JobManager) ReconcileOnStart(ctx context.Context) (int, error) {
	if m == nil || m.store == nil {
		return 0, fault.New(ErrorCodeExecJobStorageFailed, "exec job manager requires a store")
	}
	reconciled, err := m.store.ReconcileRunningOnStart(ctx, "process terminated when aura server restarted")
	if err == nil && reconciled > 0 {
		m.nudgeOutbox()
	}
	return reconciled, err
}

func (m *JobManager) Shutdown(ctx context.Context) error {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	m.shuttingDown = true
	active := make([]*activeJob, 0, len(m.active))
	for _, aj := range m.active {
		if aj != nil {
			active = append(active, aj)
		}
	}
	m.mu.Unlock()

	var stopWG sync.WaitGroup
	for _, aj := range active {
		aj.mu.Lock()
		aj.shuttingDown = true
		aj.mu.Unlock()
		stopWG.Add(1)
		go func(j *activeJob) {
			defer stopWG.Done()
			_ = j.proc.Stop(ctx, defaultStopGrace)
			if j.cancel != nil {
				j.cancel()
			}
		}(aj)
	}
	stopWG.Wait()
	m.wg.Wait()
	return nil
}

func (m *JobManager) snapshotActive(aj *activeJob) Job {
	rawOut, outBytes, outTrunc := aj.stdout.Snapshot()
	rawErr, errBytes, errTrunc := aj.stderr.Snapshot()
	snap := aj.job
	snap.StdoutTail = redactStream(rawOut, m.vault)
	snap.StderrTail = redactStream(rawErr, m.vault)
	snap.StdoutBytes = outBytes
	snap.StderrBytes = errBytes
	snap.StdoutTruncated = outTrunc
	snap.StderrTruncated = errTrunc
	dur := m.now().Sub(aj.started).Milliseconds()
	if dur < 0 {
		dur = 0
	}
	snap.DurationMS = dur
	return snap
}

type jobOutcomeFlags struct {
	stoppedByUser bool
	shuttingDown  bool
	shell         bool
}

func classifyJobOutcome(res *sandbox.Result, flags jobOutcomeFlags) (state, reason, sigName string) {
	if res.Signal > 0 {
		sigName = signalName(res.Signal)
	}
	switch {
	case flags.stoppedByUser:
		return JobStateStopped, "stopped by request", sigName
	case flags.shuttingDown:
		return JobStateInterruptedByRestart, "process terminated when aura server restarted", sigName
	case res.TimedOut:
		return JobStateTimedOut, "killed after exceeding background execution timeout", sigName
	case res.OOMKilled:
		return JobStateFailed, "killed after exceeding memory limit (OOM)", sigName
	case res.PidsLimited:
		return JobStateFailed, "failed after exceeding process limit", sigName
	case res.Terminated:
		_, _, reason := classifyExecFailure(res, sigName, flags.shell)
		return JobStateFailed, reason, sigName
	case res.ExitCode == 0 && res.Signal == 0:
		return JobStateSucceeded, "", ""
	default:
		_, _, reason := classifyExecFailure(res, sigName, flags.shell)
		return JobStateFailed, reason, sigName
	}
}

func redactStream(text string, vault *secret.Vault) string {
	if text == "" {
		return ""
	}
	return secret.RedactSensitive(text, vault)
}

func formatCommandSummary(command []string, vault *secret.Vault) string {
	joined := strings.Join(command, " ")
	redacted := redactStream(joined, vault)
	neutralized := turn.NeutralizeUntrustedMarkers(redacted)
	var b strings.Builder
	b.Grow(len(neutralized))
	for _, r := range neutralized {
		if r == 0x061C || r == 0x200E || r == 0x200F || (r >= 0x202A && r <= 0x202E) || (r >= 0x2066 && r <= 0x2069) {
			continue
		}
		if unicode.IsControl(r) {
			b.WriteByte(' ')
			continue
		}
		b.WriteRune(r)
	}
	trimmed := strings.TrimSpace(truncateUTF8Bytes(b.String(), maxCommandSummaryBytes))
	if trimmed == "" {
		return "exec"
	}
	return trimmed
}
