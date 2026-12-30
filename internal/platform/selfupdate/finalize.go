package selfupdate

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/storage"
)

const (
	selfUpdateDirName       = "selfupdate"
	stateFileName           = "state.json"
	preUpdateBackupPrefix   = "pre-update-"
	preUpdateBackupKeep     = 3
	maxStateFileBytes       = 256 << 10
	defaultFinalizeLockWait = 10 * time.Second
	defaultBootLockWait     = finalizeReadyTimeout + 15*time.Second

	ActionApply    = "apply"
	ActionRollback = "rollback"
)

type JobPhase string

const (
	JobPhaseIdle           JobPhase = "idle"
	JobPhaseDownloading    JobPhase = "downloading"
	JobPhaseVerifying      JobPhase = "verifying"
	JobPhaseBackingUp      JobPhase = "backing_up"
	JobPhaseSwapping       JobPhase = "swapping"
	JobPhaseRestarting     JobPhase = "restarting"
	JobPhaseVerifyingReady JobPhase = "verifying_ready"
	JobPhaseSucceeded      JobPhase = "succeeded"
	JobPhaseRolledBack     JobPhase = "rolled_back"
	JobPhaseFailed         JobPhase = "failed"
)

func (p JobPhase) IsTerminal() bool {
	return p == JobPhaseSucceeded || p == JobPhaseRolledBack || p == JobPhaseFailed
}

type SchemaMigrationRecord struct {
	Version  int    `json:"version"`
	Owner    string `json:"owner"`
	Checksum string `json:"checksum"`
}

type JobState struct {
	JobID                  string                  `json:"job_id"`
	Action                 string                  `json:"action"`
	State                  JobPhase                `json:"state"`
	IdempotencyKey         string                  `json:"idempotency_key,omitempty"`
	ActorDeviceID          string                  `json:"actor_device_id,omitempty"`
	ChallengeNonce         string                  `json:"challenge_nonce,omitempty"`
	UnlockProofSHA256      string                  `json:"unlock_proof_sha256,omitempty"`
	PreviousVersion        string                  `json:"previous_version"`
	PreviousCommit         string                  `json:"previous_commit"`
	TargetVersion          string                  `json:"target_version"`
	TargetCommit           string                  `json:"target_commit"`
	ExpectedVersion        string                  `json:"expected_version,omitempty"`
	ExpectedCommit         string                  `json:"expected_commit,omitempty"`
	TargetSHA256           string                  `json:"target_sha256,omitempty"`
	ServiceName            string                  `json:"service_name,omitempty"`
	ProbeURL               string                  `json:"probe_url,omitempty"`
	BinaryPath             string                  `json:"binary_path,omitempty"`
	BinaryBackupPath       string                  `json:"binary_backup_path,omitempty"`
	BackupDir              string                  `json:"backup_dir,omitempty"`
	WatchdogUnit           string                  `json:"watchdog_unit,omitempty"`
	SchemaMigrationsBefore []SchemaMigrationRecord `json:"schema_migrations_before,omitempty"`
	ProgressPct            int                     `json:"progress_pct"`
	FailureCode            string                  `json:"failure_code,omitempty"`
	FailureReason          string                  `json:"failure_reason,omitempty"`
	StartedAt              time.Time               `json:"started_at"`
	UpdatedAt              time.Time               `json:"updated_at"`
	CompletedAt            *time.Time              `json:"completed_at,omitempty"`
	NotifiedAt             *time.Time              `json:"notified_at,omitempty"`
}

type JobProgressEvent struct {
	JobID           string   `json:"job_id"`
	Action          string   `json:"action"`
	State           JobPhase `json:"state"`
	PreviousVersion string   `json:"previous_version"`
	TargetVersion   string   `json:"target_version"`
	ProgressPct     int      `json:"progress_pct"`
	Message         string   `json:"message"`
}

type FinalizeOptions struct {
	StoragePath  string
	LiveDBPath   string
	ArtifactRoot string
	Service      LifecycleServiceController
	ReadyTimeout time.Duration
	StopTimeout  time.Duration
	LockTimeout  time.Duration
	Logger       *slog.Logger
	Now          func() time.Time
}

type ReconcileOptions struct {
	StoragePath string
	Service     ServiceController
	LockTimeout time.Duration
	Logger      *slog.Logger
	Now         func() time.Time
	OnComplete  func(ctx context.Context, state JobState) error
}

type JobManagerDeps struct {
	Updater      *Updater
	DB           *sql.DB
	StoragePath  string
	ConfigPath   string
	ServiceName  string
	ProbeURL     string
	KeepBackups  int
	Service      LifecycleServiceController
	Logger       *slog.Logger
	Now          func() time.Time
	OnProgress   func(ctx context.Context, evt JobProgressEvent)
	OnComplete   func(ctx context.Context, state JobState)
	GenerateID   func() string
	HostingCheck func(ctx context.Context) HostingStatus
}

type ApplyJobRequest struct {
	Repo              string
	Channel           string
	TargetVersion     string
	TargetTag         string
	ExpectedSHA256    string
	IdempotencyKey    string
	ActorDeviceID     string
	ChallengeNonce    string
	UnlockProofSHA256 string
}

type RollbackJobRequest struct {
	TargetVersion     string
	TargetSHA256      string
	IdempotencyKey    string
	ActorDeviceID     string
	ChallengeNonce    string
	UnlockProofSHA256 string
}

type JobManager struct {
	updater      *Updater
	db           *sql.DB
	storagePath  string
	configPath   string
	serviceName  string
	probeURL     string
	keepBackups  int
	service      LifecycleServiceController
	logger       *slog.Logger
	now          func() time.Time
	onProgress   func(ctx context.Context, evt JobProgressEvent)
	onComplete   func(ctx context.Context, state JobState)
	generateID   func() string
	hostingCheck func(ctx context.Context) HostingStatus

	bgMu     sync.Mutex
	bgCancel context.CancelFunc
	bgWG     sync.WaitGroup
	closed   bool
}

func NewJobManager(deps *JobManagerDeps) (*JobManager, error) {
	if deps == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "job manager deps must not be nil")
	}
	if deps.Updater == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "job manager requires an updater")
	}
	if deps.DB == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "job manager requires a database handle")
	}
	storagePath := strings.TrimSpace(deps.StoragePath)
	if storagePath == "" {
		return nil, fault.New(ErrorCodeInvalidArgument, "job manager requires a storage path")
	}
	service := deps.Service
	if service == nil {
		service = NewSystemdController(nil)
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	nowFn := deps.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	genID := deps.GenerateID
	if genID == nil {
		genID = defaultJobID
	}
	keepBackups := deps.KeepBackups
	if keepBackups <= 0 {
		keepBackups = DefaultKeepBackups
	}
	serviceName := cmp.Or(strings.TrimSpace(deps.ServiceName), DefaultServiceName)
	probeURL := cmp.Or(strings.TrimSpace(deps.ProbeURL), DefaultProbeURL)
	hostingCheck := deps.HostingCheck
	if hostingCheck == nil {
		hostingCheck = func(ctx context.Context) HostingStatus {
			return DetectHostingMode(ctx, &HostingDetectOptions{
				ServiceName: serviceName,
				BinaryPath:  deps.Updater.binaryPath,
				GOOS:        deps.Updater.goos,
			})
		}
	}
	return &JobManager{
		updater:      deps.Updater,
		db:           deps.DB,
		storagePath:  storagePath,
		configPath:   strings.TrimSpace(deps.ConfigPath),
		serviceName:  serviceName,
		probeURL:     probeURL,
		keepBackups:  keepBackups,
		service:      service,
		logger:       logger,
		now:          nowFn,
		onProgress:   deps.OnProgress,
		onComplete:   deps.OnComplete,
		generateID:   genID,
		hostingCheck: hostingCheck,
	}, nil
}

func (m *JobManager) Close(ctx context.Context) error {
	if m == nil {
		return nil
	}
	m.bgMu.Lock()
	m.closed = true
	cancel := m.bgCancel
	m.bgMu.Unlock()
	if cancel != nil {
		cancel()
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		m.bgWG.Wait()
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (m *JobManager) beginBackgroundJob(parent context.Context) (bgCtx context.Context, finish func(), err error) {
	m.bgMu.Lock()
	defer m.bgMu.Unlock()
	if m.closed {
		return nil, nil, fault.New(ErrorCodeSwapFailed, "job manager is shutting down")
	}
	bgCtx, cancel := context.WithCancel(context.WithoutCancel(parent))
	m.bgCancel = cancel
	m.bgWG.Add(1)
	finish = func() {
		cancel()
		m.bgMu.Lock()
		if m.bgCancel != nil {
			m.bgCancel = nil
		}
		m.bgMu.Unlock()
		m.bgWG.Done()
	}
	return bgCtx, finish, nil
}

func (m *JobManager) StartApply(ctx context.Context, req *ApplyJobRequest) (JobState, error) {
	if m == nil {
		return JobState{}, fault.New(ErrorCodeInvalidArgument, "job manager is nil")
	}
	if req == nil {
		return JobState{}, fault.New(ErrorCodeInvalidArgument, "apply job request must not be nil")
	}
	hosting := m.hostingCheck(ctx)
	if hosting.Mode != HostingModeSystemdBinary || !hosting.UpdateSupported {
		return JobState{}, fault.New(ErrorCodeModeUnsupported, cmp.Or(hosting.Guidance, "in-app server update is not supported on this host"))
	}
	if err := ValidateLoopbackReadyzURL(m.probeURL); err != nil {
		return JobState{}, err
	}
	if !validServiceNamePattern.MatchString(m.serviceName) {
		return JobState{}, fault.New(ErrorCodeInvalidArgument, "service name is invalid")
	}
	wantSHA := strings.ToLower(strings.TrimSpace(req.ExpectedSHA256))
	if !validSHA256Pattern.MatchString(wantSHA) {
		return JobState{}, fault.New(ErrorCodeInvalidArgument, "target SHA-256 must be 64 hex characters")
	}
	repo := cmp.Or(strings.TrimSpace(req.Repo), DefaultRepo)
	if !validRepoPattern.MatchString(repo) {
		return JobState{}, fault.New(ErrorCodeInvalidArgument, "repo must use owner/name format")
	}
	targetRef, allowFallback, err := resolveRequestedTarget(req.Channel, req.TargetTag, m.updater.fallbackTag)
	if err != nil {
		return JobState{}, err
	}
	targetPath, err := m.updater.resolveTargetBinaryPath()
	if err != nil {
		return JobState{}, err
	}

	root, err := openSelfUpdateRoot(m.storagePath)
	if err != nil {
		return JobState{}, err
	}
	closeRoot := true
	defer func() {
		if closeRoot {
			_ = root.Close()
		}
	}()

	if idemp := strings.TrimSpace(req.IdempotencyKey); idemp != "" {
		if existing, exists, readErr := readJobStateFromRoot(root); readErr == nil && exists && existing.IdempotencyKey == idemp {
			return existing, nil
		}
	}

	unlock, err := acquireUpdateLock(ctx, root, true, 0)
	if err != nil {
		return JobState{}, err
	}
	locked := true
	defer func() {
		if locked {
			unlock()
		}
	}()

	if idemp := strings.TrimSpace(req.IdempotencyKey); idemp != "" {
		if existing, exists, readErr := readJobStateFromRoot(root); readErr == nil && exists && existing.IdempotencyKey == idemp {
			return existing, nil
		}
	}

	release, _, _, err := m.updater.fetchReleaseWithETag(ctx, repo, targetRef, allowFallback, "")
	if err != nil {
		return JobState{}, err
	}
	verified, err := m.updater.verifyReleaseManifest(ctx, repo, release)
	if err != nil {
		return JobState{}, err
	}
	_, downgrade := evaluateUpgradeEligibility(&m.updater.current, release.TagName, &verified.comment)
	if downgrade {
		return JobState{}, fault.New(ErrorCodeDowngradeRejected, "refusing downgrade via apply; use explicit rollback instead")
	}
	if subtle.ConstantTimeCompare([]byte(wantSHA), []byte(strings.ToLower(verified.expectedHash))) != 1 {
		return JobState{}, fault.New(ErrorCodeTargetChanged, "target release archive changed since check")
	}

	now := m.now()
	jobID := m.generateID()
	watchdogUnit := buildWatchdogUnitName(jobID)
	state := JobState{
		JobID:             jobID,
		Action:            ActionApply,
		State:             JobPhaseDownloading,
		IdempotencyKey:    strings.TrimSpace(req.IdempotencyKey),
		ActorDeviceID:     strings.TrimSpace(req.ActorDeviceID),
		ChallengeNonce:    strings.TrimSpace(req.ChallengeNonce),
		UnlockProofSHA256: strings.TrimSpace(req.UnlockProofSHA256),
		PreviousVersion:   m.updater.current.Version,
		PreviousCommit:    m.updater.current.Commit,
		TargetVersion:     cmp.Or(strings.TrimSpace(req.TargetVersion), cmp.Or(verified.comment.Version, release.TagName)),
		TargetCommit:      shortCommit(verified.comment.Commit),
		TargetSHA256:      wantSHA,
		ServiceName:       m.serviceName,
		ProbeURL:          m.probeURL,
		BinaryPath:        targetPath,
		WatchdogUnit:      watchdogUnit,
		ProgressPct:       10,
		StartedAt:         now,
		UpdatedAt:         now,
	}
	if err := writeJobStateToRoot(root, &state); err != nil {
		return JobState{}, err
	}

	bgCtx, finish, err := m.beginBackgroundJob(ctx)
	if err != nil {
		return JobState{}, err
	}
	m.emitProgress(ctx, &state, "Downloading signed server release")

	closeRoot = false
	locked = false
	asyncState := state
	go m.finishApplyAsync(bgCtx, finish, root, unlock, &asyncState, repo, verified, targetPath, wantSHA)
	return state, nil
}

func (m *JobManager) finishApplyAsync(
	ctx context.Context,
	finish func(),
	root *os.Root,
	unlock func(),
	state *JobState,
	repo string,
	verified *verifiedRelease,
	targetPath string,
	wantSHA string,
) {
	defer finish()
	defer func() { _ = root.Close() }()
	locked := true
	defer func() {
		if locked {
			unlock()
		}
	}()

	failJob := func(runErr error) {
		failTime := m.now()
		state.State = JobPhaseFailed
		state.UpdatedAt = failTime
		state.CompletedAt = &failTime
		if code, ok := fault.CodeOf[ErrorCode](runErr); ok {
			state.FailureCode = string(code)
		} else {
			state.FailureCode = string(ErrorCodeSwapFailed)
		}
		state.FailureReason = sanitizeFailureMessage(runErr)
		_ = writeJobStateToRoot(root, state)
		if m.onComplete != nil {
			m.onComplete(ctx, *state)
		}
	}

	state.State = JobPhaseVerifying
	state.ProgressPct = 35
	state.UpdatedAt = m.now()
	_ = writeJobStateToRoot(root, state)
	m.emitProgress(ctx, state, "Verifying archive integrity and binary profile")

	stageDir, err := os.MkdirTemp(filepath.Dir(targetPath), ".aura-update-*")
	if err != nil {
		failJob(fault.Wrap(ErrorCodeSwapFailed, "failed to create staging directory", err))
		return
	}
	defer func() { _ = os.RemoveAll(stageDir) }()

	stagedBinary, newMeta, actualHash, err := m.updater.downloadAndStage(ctx, repo, verified, stageDir, wantSHA)
	if err != nil {
		failJob(err)
		return
	}
	state.TargetSHA256 = actualHash
	state.ExpectedVersion = cmp.Or(newMeta.Version, verified.comment.Version)
	state.ExpectedCommit = shortCommit(cmp.Or(newMeta.Commit, verified.comment.Commit))
	state.TargetVersion = state.ExpectedVersion
	state.TargetCommit = state.ExpectedCommit

	state.State = JobPhaseBackingUp
	state.ProgressPct = 60
	state.UpdatedAt = m.now()
	_ = writeJobStateToRoot(root, state)
	m.emitProgress(ctx, state, "Backing up database before update")

	backupDir, migrationsBefore, err := CreatePreUpdateBackup(ctx, m.db, m.storagePath, state.JobID)
	if err != nil {
		failJob(err)
		return
	}
	state.BackupDir = backupDir
	state.SchemaMigrationsBefore = migrationsBefore

	state.State = JobPhaseSwapping
	state.ProgressPct = 80
	state.UpdatedAt = m.now()
	_ = writeJobStateToRoot(root, state)
	m.emitProgress(ctx, state, "Swapping server binary atomically")

	backupBinPath, err := createBackup(targetPath)
	if err != nil {
		failJob(err)
		return
	}
	state.BinaryBackupPath = backupBinPath

	if err := os.Rename(stagedBinary, targetPath); err != nil {
		failJob(fault.Wrap(ErrorCodeSwapFailed, "failed to swap server binary atomically", err))
		return
	}
	_ = syncDir(filepath.Dir(targetPath))
	pruneBackups(targetPath, m.keepBackups)

	state.State = JobPhaseRestarting
	state.ProgressPct = 90
	state.UpdatedAt = m.now()
	if err := writeJobStateToRoot(root, state); err != nil {
		_ = atomicRestoreBinary(backupBinPath, targetPath)
		failJob(err)
		return
	}

	unlock()
	locked = false

	if err := m.service.SpawnWatchdog(ctx, state.WatchdogUnit, backupBinPath, m.configPath); err != nil {
		_ = atomicRestoreBinary(backupBinPath, targetPath)
		relock, relockErr := acquireUpdateLock(ctx, root, false, defaultFinalizeLockWait)
		if relockErr == nil {
			defer relock()
			failJob(err)
		}
		return
	}
	m.emitProgress(ctx, state, "Restarting server and verifying readiness")
}

func (m *JobManager) StartRollback(ctx context.Context, req *RollbackJobRequest) (JobState, error) {
	if m == nil {
		return JobState{}, fault.New(ErrorCodeInvalidArgument, "job manager is nil")
	}
	if req == nil {
		return JobState{}, fault.New(ErrorCodeInvalidArgument, "rollback job request must not be nil")
	}
	hosting := m.hostingCheck(ctx)
	if hosting.Mode != HostingModeSystemdBinary || !hosting.UpdateSupported {
		return JobState{}, fault.New(ErrorCodeModeUnsupported, cmp.Or(hosting.Guidance, "in-app server rollback is not supported on this host"))
	}
	if err := ValidateLoopbackReadyzURL(m.probeURL); err != nil {
		return JobState{}, err
	}
	if !validServiceNamePattern.MatchString(m.serviceName) {
		return JobState{}, fault.New(ErrorCodeInvalidArgument, "service name is invalid")
	}
	targetPath, err := m.updater.resolveTargetBinaryPath()
	if err != nil {
		return JobState{}, err
	}

	root, err := openSelfUpdateRoot(m.storagePath)
	if err != nil {
		return JobState{}, err
	}
	closeRoot := true
	defer func() {
		if closeRoot {
			_ = root.Close()
		}
	}()

	if idemp := strings.TrimSpace(req.IdempotencyKey); idemp != "" {
		if existing, exists, readErr := readJobStateFromRoot(root); readErr == nil && exists && existing.IdempotencyKey == idemp {
			return existing, nil
		}
	}

	unlock, err := acquireUpdateLock(ctx, root, true, 0)
	if err != nil {
		return JobState{}, err
	}
	locked := true
	defer func() {
		if locked {
			unlock()
		}
	}()

	if idemp := strings.TrimSpace(req.IdempotencyKey); idemp != "" {
		if existing, exists, readErr := readJobStateFromRoot(root); readErr == nil && exists && existing.IdempotencyKey == idemp {
			return existing, nil
		}
	}

	matchedBackup, err := FindBackupBySHA256(targetPath, req.TargetSHA256)
	if err != nil {
		return JobState{}, err
	}
	backupMeta, err := m.updater.verifier.Verify(ctx, matchedBackup)
	if err != nil {
		return JobState{}, fault.Wrap(ErrorCodeBinaryInvalid, "rollback backup binary failed verification", err)
	}

	now := m.now()
	jobID := m.generateID()
	watchdogUnit := buildWatchdogUnitName(jobID)
	state := JobState{
		JobID:             jobID,
		Action:            ActionRollback,
		State:             JobPhaseBackingUp,
		IdempotencyKey:    strings.TrimSpace(req.IdempotencyKey),
		ActorDeviceID:     strings.TrimSpace(req.ActorDeviceID),
		ChallengeNonce:    strings.TrimSpace(req.ChallengeNonce),
		UnlockProofSHA256: strings.TrimSpace(req.UnlockProofSHA256),
		PreviousVersion:   m.updater.current.Version,
		PreviousCommit:    m.updater.current.Commit,
		TargetVersion:     cmp.Or(backupMeta.Version, strings.TrimSpace(req.TargetVersion)),
		TargetCommit:      shortCommit(backupMeta.Commit),
		ExpectedVersion:   backupMeta.Version,
		ExpectedCommit:    shortCommit(backupMeta.Commit),
		TargetSHA256:      strings.ToLower(strings.TrimSpace(req.TargetSHA256)),
		ServiceName:       m.serviceName,
		ProbeURL:          m.probeURL,
		BinaryPath:        targetPath,
		WatchdogUnit:      watchdogUnit,
		ProgressPct:       40,
		StartedAt:         now,
		UpdatedAt:         now,
	}
	if err := writeJobStateToRoot(root, &state); err != nil {
		return JobState{}, err
	}

	bgCtx, finish, err := m.beginBackgroundJob(ctx)
	if err != nil {
		return JobState{}, err
	}
	m.emitProgress(ctx, &state, "Backing up database before rollback")

	closeRoot = false
	locked = false
	asyncState := state
	go m.finishRollbackAsync(bgCtx, finish, root, unlock, &asyncState, matchedBackup, targetPath)
	return state, nil
}

func (m *JobManager) finishRollbackAsync(
	ctx context.Context,
	finish func(),
	root *os.Root,
	unlock func(),
	state *JobState,
	matchedBackup string,
	targetPath string,
) {
	defer finish()
	defer func() { _ = root.Close() }()
	locked := true
	defer func() {
		if locked {
			unlock()
		}
	}()

	failJob := func(runErr error) {
		failTime := m.now()
		state.State = JobPhaseFailed
		state.UpdatedAt = failTime
		state.CompletedAt = &failTime
		if code, ok := fault.CodeOf[ErrorCode](runErr); ok {
			state.FailureCode = string(code)
		} else {
			state.FailureCode = string(ErrorCodeSwapFailed)
		}
		state.FailureReason = sanitizeFailureMessage(runErr)
		_ = writeJobStateToRoot(root, state)
		if m.onComplete != nil {
			m.onComplete(ctx, *state)
		}
	}

	backupDir, migrationsBefore, err := CreatePreUpdateBackup(ctx, m.db, m.storagePath, state.JobID)
	if err != nil {
		failJob(err)
		return
	}
	state.BackupDir = backupDir
	state.SchemaMigrationsBefore = migrationsBefore

	state.State = JobPhaseSwapping
	state.ProgressPct = 75
	state.UpdatedAt = m.now()
	_ = writeJobStateToRoot(root, state)
	m.emitProgress(ctx, state, "Restoring backup binary atomically")

	currentBackupPath, err := createBackup(targetPath)
	if err != nil {
		failJob(err)
		return
	}
	state.BinaryBackupPath = currentBackupPath

	if err := atomicRestoreBinary(matchedBackup, targetPath); err != nil {
		failJob(fault.Wrap(ErrorCodeSwapFailed, "failed to restore rollback binary", err))
		return
	}

	state.State = JobPhaseRestarting
	state.ProgressPct = 90
	state.UpdatedAt = m.now()
	if err := writeJobStateToRoot(root, state); err != nil {
		_ = atomicRestoreBinary(currentBackupPath, targetPath)
		failJob(err)
		return
	}

	unlock()
	locked = false

	if err := m.service.SpawnWatchdog(ctx, state.WatchdogUnit, currentBackupPath, m.configPath); err != nil {
		_ = atomicRestoreBinary(currentBackupPath, targetPath)
		relock, relockErr := acquireUpdateLock(ctx, root, false, defaultFinalizeLockWait)
		if relockErr == nil {
			defer relock()
			failJob(err)
		}
		return
	}
	m.emitProgress(ctx, state, "Restarting server with previous binary")
}

func (m *JobManager) ReadStatus() (JobState, error) {
	if m == nil {
		return JobState{}, fault.New(ErrorCodeInvalidArgument, "job manager is nil")
	}
	state, exists, err := ReadJobStateVerified(m.storagePath)
	if err != nil {
		return JobState{}, err
	}
	if !exists {
		return JobState{State: JobPhaseIdle}, nil
	}
	return state, nil
}

func (m *JobManager) HostingStatus(ctx context.Context) HostingStatus {
	if m == nil || m.hostingCheck == nil {
		return unsupportedHostingStatus()
	}
	return m.hostingCheck(ctx)
}

func (m *JobManager) Check(ctx context.Context, req *CheckRequest) (CheckResult, error) {
	if m == nil || m.updater == nil {
		return CheckResult{}, fault.New(ErrorCodeInvalidArgument, "job manager is nil")
	}
	return m.updater.Check(ctx, req)
}

// CachedStatus is Updater.CachedStatus for the updater of the manager.
func (m *JobManager) CachedStatus() (CheckResult, bool) {
	if m == nil {
		return CheckResult{}, false
	}
	return m.updater.CachedStatus()
}

func (m *JobManager) AvailableBackups(ctx context.Context) []BackupInfo {
	if m == nil || m.updater == nil {
		return nil
	}
	targetPath, err := m.updater.resolveTargetBinaryPath()
	if err != nil {
		return nil
	}
	return ListAvailableBackups(ctx, targetPath, m.updater.verifier)
}

func (m *JobManager) ExecuteApply(ctx context.Context, req *ApplyJobRequest) (JobState, error) {
	if m == nil {
		return JobState{}, fault.New(ErrorCodeInvalidArgument, "job manager is nil")
	}
	if req == nil {
		return JobState{}, fault.New(ErrorCodeInvalidArgument, "apply job request must not be nil")
	}
	hosting := m.hostingCheck(ctx)
	if hosting.Mode != HostingModeSystemdBinary || !hosting.UpdateSupported {
		return JobState{}, fault.New(ErrorCodeModeUnsupported, cmp.Or(hosting.Guidance, "in-app server update is not supported on this host"))
	}
	if err := ValidateLoopbackReadyzURL(m.probeURL); err != nil {
		return JobState{}, err
	}
	if !validServiceNamePattern.MatchString(m.serviceName) {
		return JobState{}, fault.New(ErrorCodeInvalidArgument, "service name is invalid")
	}
	wantSHA := strings.ToLower(strings.TrimSpace(req.ExpectedSHA256))
	if !validSHA256Pattern.MatchString(wantSHA) {
		return JobState{}, fault.New(ErrorCodeInvalidArgument, "target SHA-256 must be 64 hex characters")
	}
	targetPath, err := m.updater.resolveTargetBinaryPath()
	if err != nil {
		return JobState{}, err
	}

	root, err := openSelfUpdateRoot(m.storagePath)
	if err != nil {
		return JobState{}, err
	}
	defer func() { _ = root.Close() }()

	if idemp := strings.TrimSpace(req.IdempotencyKey); idemp != "" {
		if existing, exists, readErr := readJobStateFromRoot(root); readErr == nil && exists && existing.IdempotencyKey == idemp {
			return existing, nil
		}
	}

	unlock, err := acquireUpdateLock(ctx, root, true, 0)
	if err != nil {
		return JobState{}, err
	}
	locked := true
	defer func() {
		if locked {
			unlock()
		}
	}()

	if idemp := strings.TrimSpace(req.IdempotencyKey); idemp != "" {
		if existing, exists, readErr := readJobStateFromRoot(root); readErr == nil && exists && existing.IdempotencyKey == idemp {
			return existing, nil
		}
	}

	now := m.now()
	jobID := m.generateID()
	watchdogUnit := buildWatchdogUnitName(jobID)
	state := JobState{
		JobID:           jobID,
		Action:          ActionApply,
		State:           JobPhaseDownloading,
		IdempotencyKey:  strings.TrimSpace(req.IdempotencyKey),
		PreviousVersion: m.updater.current.Version,
		PreviousCommit:  m.updater.current.Commit,
		TargetVersion:   cmp.Or(strings.TrimSpace(req.TargetVersion), strings.TrimSpace(req.TargetTag)),
		TargetSHA256:    wantSHA,
		ServiceName:     m.serviceName,
		ProbeURL:        m.probeURL,
		BinaryPath:      targetPath,
		WatchdogUnit:    watchdogUnit,
		ProgressPct:     10,
		StartedAt:       now,
		UpdatedAt:       now,
	}
	if err := writeJobStateToRoot(root, &state); err != nil {
		return JobState{}, err
	}
	m.emitProgress(ctx, &state, "Downloading signed server release")

	failJob := func(runErr error) (JobState, error) {
		failTime := m.now()
		state.State = JobPhaseFailed
		state.UpdatedAt = failTime
		state.CompletedAt = &failTime
		if code, ok := fault.CodeOf[ErrorCode](runErr); ok {
			state.FailureCode = string(code)
		} else {
			state.FailureCode = string(ErrorCodeSwapFailed)
		}
		state.FailureReason = sanitizeFailureMessage(runErr)
		_ = writeJobStateToRoot(root, &state)
		return state, runErr
	}

	repo := cmp.Or(strings.TrimSpace(req.Repo), DefaultRepo)
	if !validRepoPattern.MatchString(repo) {
		return failJob(fault.New(ErrorCodeInvalidArgument, "repo must use owner/name format"))
	}
	targetRef, allowFallback, err := resolveRequestedTarget(req.Channel, req.TargetTag, m.updater.fallbackTag)
	if err != nil {
		return failJob(err)
	}
	release, _, _, err := m.updater.fetchReleaseWithETag(ctx, repo, targetRef, allowFallback, "")
	if err != nil {
		return failJob(err)
	}

	state.State = JobPhaseVerifying
	state.ProgressPct = 35
	state.UpdatedAt = m.now()
	_ = writeJobStateToRoot(root, &state)
	m.emitProgress(ctx, &state, "Verifying Minisign signature and archive integrity")

	verified, err := m.updater.verifyReleaseManifest(ctx, repo, release)
	if err != nil {
		return failJob(err)
	}
	_, downgrade := evaluateUpgradeEligibility(&m.updater.current, release.TagName, &verified.comment)
	if downgrade {
		return failJob(fault.New(ErrorCodeDowngradeRejected, "refusing downgrade via apply; use explicit rollback instead"))
	}
	if subtle.ConstantTimeCompare([]byte(wantSHA), []byte(strings.ToLower(verified.expectedHash))) != 1 {
		return failJob(fault.New(ErrorCodeTargetChanged, "target release archive changed since check"))
	}

	stageDir, err := os.MkdirTemp(filepath.Dir(targetPath), ".aura-update-*")
	if err != nil {
		return failJob(fault.Wrap(ErrorCodeSwapFailed, "failed to create staging directory", err))
	}
	defer func() { _ = os.RemoveAll(stageDir) }()

	stagedBinary, newMeta, actualHash, err := m.updater.downloadAndStage(ctx, repo, verified, stageDir, wantSHA)
	if err != nil {
		return failJob(err)
	}
	state.TargetSHA256 = actualHash
	state.ExpectedVersion = cmp.Or(newMeta.Version, verified.comment.Version)
	state.ExpectedCommit = shortCommit(cmp.Or(newMeta.Commit, verified.comment.Commit))
	state.TargetVersion = state.ExpectedVersion
	state.TargetCommit = state.ExpectedCommit

	state.State = JobPhaseBackingUp
	state.ProgressPct = 60
	state.UpdatedAt = m.now()
	_ = writeJobStateToRoot(root, &state)
	m.emitProgress(ctx, &state, "Backing up database before update")

	backupDir, migrationsBefore, err := CreatePreUpdateBackup(ctx, m.db, m.storagePath, jobID)
	if err != nil {
		return failJob(err)
	}
	state.BackupDir = backupDir
	state.SchemaMigrationsBefore = migrationsBefore

	state.State = JobPhaseSwapping
	state.ProgressPct = 80
	state.UpdatedAt = m.now()
	_ = writeJobStateToRoot(root, &state)
	m.emitProgress(ctx, &state, "Swapping server binary atomically")

	backupBinPath, err := createBackup(targetPath)
	if err != nil {
		return failJob(err)
	}
	state.BinaryBackupPath = backupBinPath

	if err := os.Rename(stagedBinary, targetPath); err != nil {
		return failJob(fault.Wrap(ErrorCodeSwapFailed, "failed to swap server binary atomically", err))
	}
	_ = syncDir(filepath.Dir(targetPath))
	pruneBackups(targetPath, m.keepBackups)

	state.State = JobPhaseRestarting
	state.ProgressPct = 90
	state.UpdatedAt = m.now()
	if err := writeJobStateToRoot(root, &state); err != nil {
		_ = atomicRestoreBinary(backupBinPath, targetPath)
		return failJob(err)
	}

	unlock()
	locked = false

	if err := m.service.SpawnWatchdog(ctx, watchdogUnit, backupBinPath, m.configPath); err != nil {
		_ = atomicRestoreBinary(backupBinPath, targetPath)
		relock, relockErr := acquireUpdateLock(ctx, root, false, defaultFinalizeLockWait)
		if relockErr == nil {
			defer relock()
			return failJob(err)
		}
		return state, err
	}
	m.emitProgress(ctx, &state, "Restarting server and verifying readiness")
	return state, nil
}

func (m *JobManager) ExecuteRollback(ctx context.Context, req *RollbackJobRequest) (JobState, error) {
	if m == nil {
		return JobState{}, fault.New(ErrorCodeInvalidArgument, "job manager is nil")
	}
	if req == nil {
		return JobState{}, fault.New(ErrorCodeInvalidArgument, "rollback job request must not be nil")
	}
	hosting := m.hostingCheck(ctx)
	if hosting.Mode != HostingModeSystemdBinary || !hosting.UpdateSupported {
		return JobState{}, fault.New(ErrorCodeModeUnsupported, cmp.Or(hosting.Guidance, "in-app server rollback is not supported on this host"))
	}
	if err := ValidateLoopbackReadyzURL(m.probeURL); err != nil {
		return JobState{}, err
	}
	if !validServiceNamePattern.MatchString(m.serviceName) {
		return JobState{}, fault.New(ErrorCodeInvalidArgument, "service name is invalid")
	}
	targetPath, err := m.updater.resolveTargetBinaryPath()
	if err != nil {
		return JobState{}, err
	}

	root, err := openSelfUpdateRoot(m.storagePath)
	if err != nil {
		return JobState{}, err
	}
	defer func() { _ = root.Close() }()

	if idemp := strings.TrimSpace(req.IdempotencyKey); idemp != "" {
		if existing, exists, readErr := readJobStateFromRoot(root); readErr == nil && exists && existing.IdempotencyKey == idemp {
			return existing, nil
		}
	}

	unlock, err := acquireUpdateLock(ctx, root, true, 0)
	if err != nil {
		return JobState{}, err
	}
	locked := true
	defer func() {
		if locked {
			unlock()
		}
	}()

	if idemp := strings.TrimSpace(req.IdempotencyKey); idemp != "" {
		if existing, exists, readErr := readJobStateFromRoot(root); readErr == nil && exists && existing.IdempotencyKey == idemp {
			return existing, nil
		}
	}

	matchedBackup, err := FindBackupBySHA256(targetPath, req.TargetSHA256)
	if err != nil {
		return JobState{}, err
	}
	backupMeta, err := m.updater.verifier.Verify(ctx, matchedBackup)
	if err != nil {
		return JobState{}, fault.Wrap(ErrorCodeBinaryInvalid, "rollback backup binary failed verification", err)
	}

	now := m.now()
	jobID := m.generateID()
	watchdogUnit := buildWatchdogUnitName(jobID)
	state := JobState{
		JobID:           jobID,
		Action:          ActionRollback,
		State:           JobPhaseBackingUp,
		IdempotencyKey:  strings.TrimSpace(req.IdempotencyKey),
		PreviousVersion: m.updater.current.Version,
		PreviousCommit:  m.updater.current.Commit,
		TargetVersion:   cmp.Or(backupMeta.Version, strings.TrimSpace(req.TargetVersion)),
		TargetCommit:    shortCommit(backupMeta.Commit),
		ExpectedVersion: backupMeta.Version,
		ExpectedCommit:  shortCommit(backupMeta.Commit),
		TargetSHA256:    strings.ToLower(strings.TrimSpace(req.TargetSHA256)),
		ServiceName:     m.serviceName,
		ProbeURL:        m.probeURL,
		BinaryPath:      targetPath,
		WatchdogUnit:    watchdogUnit,
		ProgressPct:     40,
		StartedAt:       now,
		UpdatedAt:       now,
	}
	if err := writeJobStateToRoot(root, &state); err != nil {
		return JobState{}, err
	}
	m.emitProgress(ctx, &state, "Backing up database before rollback")

	failJob := func(runErr error) (JobState, error) {
		failTime := m.now()
		state.State = JobPhaseFailed
		state.UpdatedAt = failTime
		state.CompletedAt = &failTime
		if code, ok := fault.CodeOf[ErrorCode](runErr); ok {
			state.FailureCode = string(code)
		} else {
			state.FailureCode = string(ErrorCodeSwapFailed)
		}
		state.FailureReason = sanitizeFailureMessage(runErr)
		_ = writeJobStateToRoot(root, &state)
		return state, runErr
	}

	backupDir, migrationsBefore, err := CreatePreUpdateBackup(ctx, m.db, m.storagePath, jobID)
	if err != nil {
		return failJob(err)
	}
	state.BackupDir = backupDir
	state.SchemaMigrationsBefore = migrationsBefore

	state.State = JobPhaseSwapping
	state.ProgressPct = 75
	state.UpdatedAt = m.now()
	_ = writeJobStateToRoot(root, &state)
	m.emitProgress(ctx, &state, "Restoring backup binary atomically")

	currentBackupPath, err := createBackup(targetPath)
	if err != nil {
		return failJob(err)
	}
	state.BinaryBackupPath = currentBackupPath

	if err := atomicRestoreBinary(matchedBackup, targetPath); err != nil {
		return failJob(fault.Wrap(ErrorCodeSwapFailed, "failed to restore rollback binary", err))
	}

	state.State = JobPhaseRestarting
	state.ProgressPct = 90
	state.UpdatedAt = m.now()
	if err := writeJobStateToRoot(root, &state); err != nil {
		_ = atomicRestoreBinary(currentBackupPath, targetPath)
		return failJob(err)
	}

	unlock()
	locked = false

	if err := m.service.SpawnWatchdog(ctx, watchdogUnit, currentBackupPath, m.configPath); err != nil {
		_ = atomicRestoreBinary(currentBackupPath, targetPath)
		relock, relockErr := acquireUpdateLock(ctx, root, false, defaultFinalizeLockWait)
		if relockErr == nil {
			defer relock()
			return failJob(err)
		}
		return state, err
	}
	m.emitProgress(ctx, &state, "Restarting server with previous binary")
	return state, nil
}

func (m *JobManager) emitProgress(ctx context.Context, state *JobState, msg string) {
	if m.onProgress == nil || state == nil {
		return
	}
	m.onProgress(ctx, JobProgressEvent{
		JobID:           state.JobID,
		Action:          state.Action,
		State:           state.State,
		PreviousVersion: state.PreviousVersion,
		TargetVersion:   state.TargetVersion,
		ProgressPct:     state.ProgressPct,
		Message:         msg,
	})
}

func CreatePreUpdateBackup(ctx context.Context, db *sql.DB, storagePath, jobID string) (string, []SchemaMigrationRecord, error) {
	if db == nil {
		return "", nil, fault.New(ErrorCodeBackupFailed, "database handle is nil")
	}
	if strings.TrimSpace(storagePath) == "" || strings.TrimSpace(jobID) == "" {
		return "", nil, fault.New(ErrorCodeInvalidArgument, "storage path and job ID are required for pre-update backup")
	}
	migrations, err := SnapshotSchemaMigrations(ctx, db)
	if err != nil {
		return "", nil, fault.Wrap(ErrorCodeBackupFailed, "failed to snapshot schema migrations before backup", err)
	}
	backupsDir := filepath.Join(storagePath, "backups")
	if err := os.MkdirAll(backupsDir, 0o700); err != nil {
		return "", nil, fault.Wrap(ErrorCodeBackupFailed, "failed to create backups directory", err)
	}
	destDir := filepath.Join(backupsDir, preUpdateBackupPrefix+sanitizeJobIDSegment(jobID))
	if _, err := storage.Backup(ctx, db, destDir); err != nil {
		return "", nil, fault.Wrap(ErrorCodeBackupFailed, "failed to create pre-update database backup", err)
	}
	if _, err := storage.ReadBackupManifest(destDir); err != nil {
		return "", nil, fault.Wrap(ErrorCodeBackupFailed, "failed to verify pre-update backup manifest", err)
	}
	if err := verifySQLiteIntegrityReadOnly(ctx, filepath.Join(destDir, "aura.db")); err != nil {
		return "", nil, fault.Wrap(ErrorCodeBackupFailed, "pre-update backup database integrity check failed", err)
	}
	prunePreUpdateBackups(backupsDir, preUpdateBackupKeep)
	return destDir, migrations, nil
}

func SnapshotSchemaMigrations(ctx context.Context, db *sql.DB) ([]SchemaMigrationRecord, error) {
	rows, err := db.QueryContext(ctx, `SELECT version, owner, checksum FROM schema_migration ORDER BY version ASC`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var records []SchemaMigrationRecord
	for rows.Next() {
		var rec SchemaMigrationRecord
		if err := rows.Scan(&rec.Version, &rec.Owner, &rec.Checksum); err != nil {
			return nil, err
		}
		records = append(records, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return records, nil
}

func RunFinalizeJob(ctx context.Context, opts *FinalizeOptions) error {
	if opts == nil {
		return fault.New(ErrorCodeInvalidArgument, "finalize options must not be nil")
	}
	storagePath := strings.TrimSpace(opts.StoragePath)
	if storagePath == "" {
		return fault.New(ErrorCodeInvalidArgument, "storage path is required for finalize job")
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	svc := opts.Service
	if svc == nil {
		svc = NewSystemdController(nil)
	}
	readyTimeout := opts.ReadyTimeout
	if readyTimeout <= 0 {
		readyTimeout = finalizeReadyTimeout
	}
	stopTimeout := opts.StopTimeout
	if stopTimeout <= 0 {
		stopTimeout = defaultStopTimeout
	}
	lockTimeout := opts.LockTimeout
	if lockTimeout <= 0 {
		lockTimeout = defaultFinalizeLockWait
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	liveDBPath := cmp.Or(strings.TrimSpace(opts.LiveDBPath), filepath.Join(storagePath, storage.LiveDatabaseFilename))
	artifactRoot := cmp.Or(strings.TrimSpace(opts.ArtifactRoot), storagePath)

	root, err := openSelfUpdateRootExisting(storagePath)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()

	if _, exists, err := readJobStateFromRoot(root); err != nil {
		return err
	} else if !exists {
		return fault.New(ErrorCodeInvalidArgument, "no pending update state found")
	}

	unlock, err := acquireUpdateLock(ctx, root, false, lockTimeout)
	if err != nil {
		return err
	}
	defer unlock()

	state, exists, err := readJobStateFromRoot(root)
	if err != nil {
		return err
	}
	if !exists {
		return fault.New(ErrorCodeInvalidArgument, "no pending update state found")
	}
	if state.State.IsTerminal() {
		return nil
	}
	if state.State != JobPhaseRestarting && state.State != JobPhaseVerifyingReady {
		return fault.New(ErrorCodeInvalidArgument, "update job state is not ready for finalization")
	}
	if err := ValidateFinalizeState(&state); err != nil {
		return err
	}

	state.State = JobPhaseVerifyingReady
	state.ProgressPct = 95
	state.UpdatedAt = nowFn()
	if err := writeJobStateToRoot(root, &state); err != nil {
		return err
	}

	logger.InfoContext(ctx, "restarting service for update finalization", "job_id", state.JobID, "service", state.ServiceName)
	verifyErr := svc.Restart(ctx, state.ServiceName)
	if verifyErr == nil {
		_, verifyErr = svc.WaitReadyMatch(ctx, state.ProbeURL, readyTimeout, state.ExpectedVersion, state.ExpectedCommit)
	}
	if verifyErr == nil {
		completed := nowFn()
		state.State = JobPhaseSucceeded
		state.ProgressPct = 100
		state.UpdatedAt = completed
		state.CompletedAt = &completed
		state.FailureCode = ""
		state.FailureReason = ""
		if err := writeJobStateToRoot(root, &state); err != nil {
			return err
		}
		logger.InfoContext(ctx, "server update finalized successfully", "job_id", state.JobID, "version", state.ExpectedVersion)
		return nil
	}

	logger.WarnContext(ctx, "new server build failed verification, initiating automatic rollback", "job_id", state.JobID, "error", sanitizeFailureMessage(verifyErr))
	rbErr := rollbackAfterFailedFinalize(ctx, &state, svc, liveDBPath, artifactRoot, stopTimeout, readyTimeout, logger)
	completed := nowFn()
	state.UpdatedAt = completed
	state.CompletedAt = &completed
	state.FailureCode = string(ErrorCodeHealthCheckFailed)
	if rbErr != nil {
		state.State = JobPhaseFailed
		state.FailureReason = sanitizeFailureMessage(errors.Join(verifyErr, rbErr))
		_ = writeJobStateToRoot(root, &state)
		return fault.Wrap(ErrorCodeHealthCheckFailed, "update failed and automatic rollback failed", errors.Join(verifyErr, rbErr))
	}
	state.State = JobPhaseRolledBack
	state.FailureReason = sanitizeFailureMessage(verifyErr)
	if err := writeJobStateToRoot(root, &state); err != nil {
		return err
	}
	logger.InfoContext(ctx, "automatic rollback completed and service recovered", "job_id", state.JobID)
	return nil
}

func rollbackAfterFailedFinalize(
	ctx context.Context,
	state *JobState,
	svc LifecycleServiceController,
	liveDBPath string,
	artifactRoot string,
	stopTimeout time.Duration,
	readyTimeout time.Duration,
	logger *slog.Logger,
) error {
	if err := svc.Stop(ctx, state.ServiceName); err != nil {
		logger.WarnContext(ctx, "service stop returned error during rollback", "job_id", state.JobID, "error", sanitizeFailureMessage(err))
	}
	if err := svc.WaitInactive(ctx, state.ServiceName, stopTimeout); err != nil {
		return fault.Wrap(ErrorCodeSwapFailed, "service did not stop before rollback", err)
	}
	if err := atomicRestoreBinary(state.BinaryBackupPath, state.BinaryPath); err != nil {
		return fault.Wrap(ErrorCodeSwapFailed, "failed to restore previous binary", err)
	}

	if state.BackupDir != "" {
		needsDBRestore := liveDatabaseNeedsRestore(ctx, liveDBPath, state.SchemaMigrationsBefore)
		if needsDBRestore {
			logger.WarnContext(ctx, "restoring pre-update database backup during rollback", "job_id", state.JobID)
			if _, err := storage.Restore(ctx, state.BackupDir, artifactRoot, liveDBPath, storage.RestoreOptions{Force: true}); err != nil {
				return fault.Wrap(ErrorCodeBackupFailed, "failed to restore pre-update database backup", err)
			}
		}
	}

	if err := svc.ResetFailed(ctx, state.ServiceName); err != nil {
		logger.WarnContext(ctx, "reset-failed returned error during rollback", "job_id", state.JobID, "error", sanitizeFailureMessage(err))
	}
	if err := svc.Start(ctx, state.ServiceName); err != nil {
		return fault.Wrap(ErrorCodeHealthCheckFailed, "failed to start service after rollback", err)
	}
	if err := svc.WaitReady(ctx, state.ProbeURL, readyTimeout); err != nil {
		return fault.Wrap(ErrorCodeHealthCheckFailed, "rolled-back service did not become ready", err)
	}
	return nil
}

func ReconcileBootState(ctx context.Context, opts ReconcileOptions) (JobState, bool, error) {
	storagePath := strings.TrimSpace(opts.StoragePath)
	if storagePath == "" {
		return JobState{}, false, fault.New(ErrorCodeInvalidArgument, "storage path is required for boot reconcile")
	}
	root, err := openSelfUpdateRootExisting(storagePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return JobState{State: JobPhaseIdle}, false, nil
		}
		return JobState{}, false, err
	}
	defer func() { _ = root.Close() }()

	lockTimeout := opts.LockTimeout
	if lockTimeout <= 0 {
		lockTimeout = defaultBootLockWait
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	svc := opts.Service
	if svc == nil {
		svc = NewSystemdController(nil)
	}

	unlock, err := acquireUpdateLock(ctx, root, false, lockTimeout)
	if err != nil {
		return JobState{}, false, err
	}
	defer unlock()

	state, exists, err := readJobStateFromRoot(root)
	if err != nil || !exists {
		if err != nil {
			return JobState{}, false, err
		}
		return JobState{State: JobPhaseIdle}, false, nil
	}

	if state.State == JobPhaseRestarting || state.State == JobPhaseVerifyingReady {
		unitActive := false
		if state.WatchdogUnit != "" {
			active, checkErr := svc.IsActive(ctx, state.WatchdogUnit)
			if checkErr == nil && active {
				unitActive = true
			}
		}
		if unitActive {
			return state, false, nil
		}
		now := nowFn()
		state.State = JobPhaseFailed
		state.FailureCode = string(ErrorCodeHealthCheckFailed)
		state.FailureReason = "update finalizer exited before completing"
		state.UpdatedAt = now
		state.CompletedAt = &now
		if err := writeJobStateToRoot(root, &state); err != nil {
			return JobState{}, false, err
		}
	}

	if !state.State.IsTerminal() || state.NotifiedAt != nil {
		return state, false, nil
	}
	if opts.OnComplete != nil {
		if err := opts.OnComplete(ctx, state); err != nil {
			return state, false, err
		}
	}
	notified := nowFn()
	state.NotifiedAt = &notified
	state.UpdatedAt = notified
	if err := writeJobStateToRoot(root, &state); err != nil {
		return state, false, err
	}
	return state, true, nil
}

func ReadJobStateVerified(storagePath string) (JobState, bool, error) {
	root, err := openSelfUpdateRootExisting(storagePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return JobState{}, false, nil
		}
		return JobState{}, false, err
	}
	defer func() { _ = root.Close() }()
	return readJobStateFromRoot(root)
}

func WriteJobStateAtomic(storagePath string, state *JobState) error {
	if state == nil {
		return fault.New(ErrorCodeInvalidArgument, "job state must not be nil")
	}
	root, err := openSelfUpdateRoot(storagePath)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	return writeJobStateToRoot(root, state)
}

func ValidateFinalizeState(state *JobState) error {
	if state == nil {
		return fault.New(ErrorCodeInvalidArgument, "job state must not be nil")
	}
	if !validServiceNamePattern.MatchString(state.ServiceName) {
		return fault.New(ErrorCodeInvalidArgument, "job state contains invalid service name")
	}
	if err := ValidateLoopbackReadyzURL(state.ProbeURL); err != nil {
		return err
	}
	if strings.TrimSpace(state.BinaryPath) == "" || strings.TrimSpace(state.BinaryBackupPath) == "" {
		return fault.New(ErrorCodeInvalidArgument, "job state is missing binary paths")
	}
	return nil
}

func ValidateLoopbackReadyzURL(raw string) error {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Host == "" || parsed.User != nil {
		return fault.New(ErrorCodeInvalidArgument, "probe URL is invalid")
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return fault.New(ErrorCodeInvalidArgument, "probe URL scheme must be http or https")
	}
	ip := net.ParseIP(parsed.Hostname())
	if ip == nil || !ip.IsLoopback() {
		return fault.New(ErrorCodeInvalidArgument, "probe URL host must be a loopback IP")
	}
	if parsed.Path != "/readyz" || parsed.RawQuery != "" || parsed.Fragment != "" {
		return fault.New(ErrorCodeInvalidArgument, "probe URL path must be /readyz")
	}
	return nil
}

func openSelfUpdateRoot(storagePath string) (*os.Root, error) {
	dir := filepath.Join(storagePath, selfUpdateDirName)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fault.Wrap(ErrorCodeSwapFailed, "failed to create selfupdate state directory", err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fault.Wrap(ErrorCodeSwapFailed, "failed to open selfupdate state directory", err)
	}
	return root, nil
}

func openSelfUpdateRootExisting(storagePath string) (*os.Root, error) {
	dir := filepath.Join(storagePath, selfUpdateDirName)
	return os.OpenRoot(dir)
}

func readJobStateFromRoot(root *os.Root) (JobState, bool, error) {
	linfo, err := root.Lstat(stateFileName)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return JobState{}, false, nil
		}
		return JobState{}, false, fault.Wrap(ErrorCodeSwapFailed, "failed to stat update state file", err)
	}
	if !linfo.Mode().IsRegular() {
		return JobState{}, false, fault.New(ErrorCodeInvalidArgument, "update state file must be a regular file")
	}
	if err := verifyStateFileMode(linfo); err != nil {
		return JobState{}, false, err
	}
	if err := verifyFileOwnerUID(linfo); err != nil {
		return JobState{}, false, err
	}
	f, err := root.Open(stateFileName)
	if err != nil {
		return JobState{}, false, fault.Wrap(ErrorCodeSwapFailed, "failed to open update state file", err)
	}
	defer func() { _ = f.Close() }()
	finfo, err := f.Stat()
	if err != nil {
		return JobState{}, false, fault.Wrap(ErrorCodeSwapFailed, "failed to verify opened update state file", err)
	}
	if !finfo.Mode().IsRegular() || !os.SameFile(linfo, finfo) {
		return JobState{}, false, fault.New(ErrorCodeInvalidArgument, "update state file changed during open")
	}
	if err := verifyStateFileMode(finfo); err != nil {
		return JobState{}, false, err
	}
	if err := verifyFileOwnerUID(finfo); err != nil {
		return JobState{}, false, err
	}
	raw, err := readBounded(f, maxStateFileBytes)
	if err != nil {
		return JobState{}, false, fault.Wrap(ErrorCodeSwapFailed, "failed to read update state file", err)
	}
	var state JobState
	if err := json.Unmarshal(raw, &state); err != nil {
		return JobState{}, false, fault.Wrap(ErrorCodeSwapFailed, "update state file contains invalid JSON", err)
	}
	return state, true, nil
}

func writeJobStateToRoot(root *os.Root, state *JobState) error {
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return fault.Wrap(ErrorCodeSwapFailed, "failed to encode update state", err)
	}
	tmpName := fmt.Sprintf(".state-%s.tmp", randomHexSuffix(6))
	f, err := root.OpenFile(tmpName, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		return fault.Wrap(ErrorCodeSwapFailed, "failed to create temp update state file", err)
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = root.Remove(tmpName)
		}
	}()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return fault.Wrap(ErrorCodeSwapFailed, "failed to write update state", err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return fault.Wrap(ErrorCodeSwapFailed, "failed to fsync update state", err)
	}
	if err := f.Close(); err != nil {
		return fault.Wrap(ErrorCodeSwapFailed, "failed to close update state", err)
	}
	if err := root.Rename(tmpName, stateFileName); err != nil {
		return fault.Wrap(ErrorCodeSwapFailed, "failed to commit update state atomically", err)
	}
	cleanup = false
	dirFile, err := root.Open(".")
	if err == nil {
		_ = dirFile.Sync()
		_ = dirFile.Close()
	}
	return nil
}

func liveDatabaseNeedsRestore(ctx context.Context, liveDBPath string, before []SchemaMigrationRecord) bool {
	if err := verifySQLiteIntegrityReadOnly(ctx, liveDBPath); err != nil {
		return true
	}
	db, err := sqlite.OpenReadOnly(ctx, liveDBPath)
	if err != nil {
		return true
	}
	defer func() { _ = db.Close() }()
	current, err := SnapshotSchemaMigrations(ctx, db)
	if err != nil {
		return true
	}
	return !slices.Equal(before, current)
}

func verifySQLiteIntegrityReadOnly(ctx context.Context, dbPath string) error {
	db, err := sqlite.OpenReadOnly(ctx, dbPath)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	rows, err := db.QueryContext(ctx, `PRAGMA integrity_check`)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	count := 0
	for rows.Next() {
		var result string
		if err := rows.Scan(&result); err != nil {
			return err
		}
		count++
		if result != "ok" {
			return fault.New(ErrorCodeBackupFailed, "database integrity check failed")
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if count != 1 {
		return fault.New(ErrorCodeBackupFailed, "database integrity check returned unexpected row count")
	}
	return nil
}

func prunePreUpdateBackups(backupsDir string, keep int) {
	if keep <= 0 {
		return
	}
	entries, err := os.ReadDir(backupsDir)
	if err != nil {
		return
	}
	type backupDirItem struct {
		name    string
		modTime time.Time
	}
	var items []backupDirItem
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), preUpdateBackupPrefix) {
			continue
		}
		info, infoErr := entry.Info()
		if infoErr != nil {
			continue
		}
		items = append(items, backupDirItem{name: entry.Name(), modTime: info.ModTime()})
	}
	if len(items) <= keep {
		return
	}
	slices.SortFunc(items, func(a, b backupDirItem) int {
		if b.modTime.After(a.modTime) {
			return 1
		}
		if a.modTime.After(b.modTime) {
			return -1
		}
		return strings.Compare(b.name, a.name)
	})
	for _, old := range items[keep:] {
		_ = os.RemoveAll(filepath.Join(backupsDir, old.name))
	}
}

func buildWatchdogUnitName(jobID string) string {
	seg := sanitizeJobIDSegment(jobID)
	if len(seg) > 16 {
		seg = seg[:16]
	}
	if seg == "" {
		seg = "job"
	}
	return "aura-selfupdate-" + seg
}

func sanitizeJobIDSegment(jobID string) string {
	var b strings.Builder
	for _, r := range jobID {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func defaultJobID() string {
	return "upd-" + randomHexSuffix(6)
}

func randomHexSuffix(numBytes int) string {
	buf := make([]byte, numBytes)
	if _, err := io.ReadFull(rand.Reader, buf); err != nil {
		return fmt.Sprintf("%x", time.Now().UnixNano())
	}
	return hex.EncodeToString(buf)
}

func sanitizeFailureMessage(err error) string {
	if err == nil {
		return ""
	}
	msg := strings.TrimSpace(err.Error())
	if len(msg) > 256 {
		return msg[:256]
	}
	return msg
}
