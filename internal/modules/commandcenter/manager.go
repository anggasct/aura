package commandcenter

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	cc "github.com/anggasct/aura/internal/platform/commandcenter"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	maxTitleRunes = 120
	maxFocusRunes = 100
	maxStepRunes  = 80
)

type ManagerDeps struct {
	Config                 *Config
	Store                  *SQLiteStore
	Launcher               WorkerLauncher
	Wakeups                WakeupAdmitter
	ClarificationCanceller ClarificationCanceller
	LiveChecker            LiveTurnChecker
	Vault                  *secret.Vault
	Logger                 *slog.Logger
	Now                    func() time.Time
}

type StartRunInput struct {
	SessionID              string
	ParentTurnID           string
	ParentAgentID          string
	ParentOrigin           turn.Origin
	ParentReplyContextJSON string
	ParentWakeupDepth      int
	Title                  string
	Focus                  string
	Steps                  []cc.RunStep
	MaxWorkers             int
	MaxMessages            int
	MaxTokens              int64
	MaxCostMicros          int64
	Duration               time.Duration
	Tainted                bool
	TaintSource            string
}

type SpawnWorkerInput struct {
	RunID                 string
	WorkerName            string
	Role                  cc.WorkerRole
	SessionID             string
	ParentInvocation      string
	IdempotencyKey        string
	OwnerID               string
	TargetAgentID         string
	Task                  string
	RequestedCapabilities []string
	ParentCapabilities    []string
	BudgetTokens          int64
	BudgetCostMicros      int64
	BudgetTools           int
	Timeout               time.Duration
	WakeupDepth           int
	ParentTainted         bool
	ParentTaintSource     string
	WorkspaceMode         string
	RepoPath              string
	BaseRef               string
	PrincipalClass        principal.Class
}

type Manager struct {
	cfg                    *Config
	store                  *SQLiteStore
	launcher               WorkerLauncher
	board                  *BoardService
	sweeper                *OutboxSweeper
	clarificationCanceller ClarificationCanceller
	liveChecker            LiveTurnChecker
	vault                  *secret.Vault
	logger                 *slog.Logger
	now                    func() time.Time

	obsMu     sync.RWMutex
	nextObsID int
	observers map[int]observerEntry
}

type observerEntry struct {
	runID string
	obs   cc.HubObserver
}

func NewManager(deps *ManagerDeps) (*Manager, error) {
	if deps == nil || deps.Store == nil {
		return nil, Errorf(ErrorCodeInvalidArgument, "manager requires store")
	}
	cfg := deps.Config
	if cfg == nil {
		cfg = Default()
	}
	nowFn := deps.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	sweeper, err := NewOutboxSweeper(&OutboxSweeperDeps{
		Config:   cfg,
		Store:    deps.Store,
		Launcher: deps.Launcher,
		Wakeups:  deps.Wakeups,
		Logger:   logger,
		Now:      nowFn,
	})
	if err != nil {
		return nil, err
	}
	m := &Manager{
		cfg:                    cfg,
		store:                  deps.Store,
		launcher:               deps.Launcher,
		sweeper:                sweeper,
		clarificationCanceller: deps.ClarificationCanceller,
		liveChecker:            deps.LiveChecker,
		vault:                  deps.Vault,
		logger:                 logger,
		now:                    nowFn,
		observers:              make(map[int]observerEntry),
	}
	m.board = NewBoardService(deps.Store, sweeper.Nudge, m.notifyBoardMessage, nowFn)
	return m, nil
}

func (m *Manager) Board() *BoardService    { return m.board }
func (m *Manager) Sweeper() *OutboxSweeper { return m.sweeper }

func (m *Manager) Subscribe(runID string, obs cc.HubObserver) (unsubscribe func()) {
	if m == nil || obs == nil {
		return func() {}
	}
	m.obsMu.Lock()
	id := m.nextObsID
	m.nextObsID++
	m.observers[id] = observerEntry{runID: runID, obs: obs}
	m.obsMu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			m.obsMu.Lock()
			delete(m.observers, id)
			m.obsMu.Unlock()
		})
	}
}

func (m *Manager) notifySnapshot(ctx context.Context, runID string) {
	snap, err := m.GetSnapshot(ctx, runID, true)
	if err != nil || snap == nil {
		return
	}
	m.obsMu.RLock()
	targets := make([]cc.HubObserver, 0, len(m.observers))
	for _, entry := range m.observers {
		if entry.runID == "" || entry.runID == runID {
			targets = append(targets, entry.obs)
		}
	}
	m.obsMu.RUnlock()
	for _, obs := range targets {
		obs.OnSnapshot(ctx, snap)
	}
}

func (m *Manager) notifyBoardMessage(ctx context.Context, msg *cc.BoardMessage) {
	if msg == nil {
		return
	}
	m.obsMu.RLock()
	targets := make([]cc.HubObserver, 0, len(m.observers))
	for _, entry := range m.observers {
		if entry.runID == "" || entry.runID == msg.RunID {
			targets = append(targets, entry.obs)
		}
	}
	m.obsMu.RUnlock()
	for _, obs := range targets {
		obs.OnBoardMessage(ctx, msg)
	}
}

func (m *Manager) StartRun(ctx context.Context, in *StartRunInput) (*cc.CommandCenterSnapshot, error) {
	if in == nil || strings.TrimSpace(in.SessionID) == "" || strings.TrimSpace(in.Title) == "" {
		return nil, Errorf(ErrorCodeInvalidArgument, "session_id and title are required")
	}
	title := strings.TrimSpace(in.Title)
	if len([]rune(title)) > maxTitleRunes {
		return nil, Errorf(ErrorCodeInvalidArgument, "title exceeds %d runes", maxTitleRunes)
	}
	focus := strings.TrimSpace(in.Focus)
	if len([]rune(focus)) > maxFocusRunes {
		return nil, Errorf(ErrorCodeInvalidArgument, "focus exceeds %d runes", maxFocusRunes)
	}
	if err := m.validateSteps(in.Steps); err != nil {
		return nil, err
	}

	maxWorkers := clampCap(in.MaxWorkers, m.cfg.MaxWorkersPerRun)
	maxMessages := clampCap(in.MaxMessages, m.cfg.MaxMessagesPerRun)
	maxTokens := clampCap64(in.MaxTokens, m.cfg.MaxTokensPerRun)
	maxCost := m.cfg.MaxCostMicrosPerRun
	if in.MaxCostMicros > 0 && (maxCost == 0 || in.MaxCostMicros < maxCost) {
		maxCost = in.MaxCostMicros
	}
	dur := time.Duration(m.cfg.MaxRunDuration)
	if in.Duration > 0 && in.Duration < dur {
		dur = in.Duration
	}

	now := m.now().UTC()
	runID := newCommandRunID()
	run := &RunRecord{
		ID:                     runID,
		SessionID:              in.SessionID,
		ParentTurnID:           in.ParentTurnID,
		ParentAgentID:          in.ParentAgentID,
		ParentOrigin:           string(in.ParentOrigin),
		ParentReplyContextJSON: in.ParentReplyContextJSON,
		ParentWakeupDepth:      in.ParentWakeupDepth,
		Title:                  title,
		Focus:                  focus,
		State:                  cc.RunStateRunning,
		Tainted:                in.Tainted,
		TaintSource:            in.TaintSource,
		VerificationState:      cc.VerdictPending,
		MaxWorkers:             maxWorkers,
		MaxMessages:            maxMessages,
		MaxTokens:              maxTokens,
		MaxCostMicros:          maxCost,
		DeadlineAt:             now.Add(dur),
		CreatedAt:              now,
		UpdatedAt:              now,
	}

	err := sqlite.RunInTx(ctx, m.store.db, func(txCtx context.Context) error {
		sessActive, globalActive, err := m.store.CountActiveRuns(txCtx, in.SessionID)
		if err != nil {
			return err
		}
		if sessActive >= m.cfg.MaxActiveRunsPerSession {
			return Errorf(ErrorCodeRunLimitExceeded, "session %q reached max active command runs (%d)", in.SessionID, m.cfg.MaxActiveRunsPerSession)
		}
		if globalActive >= m.cfg.MaxActiveRunsGlobal {
			return Errorf(ErrorCodeRunLimitExceeded, "global active command runs cap (%d) reached", m.cfg.MaxActiveRunsGlobal)
		}
		return m.store.CreateRun(txCtx, run, in.Steps)
	})
	if err != nil {
		return nil, err
	}
	m.notifySnapshot(ctx, runID)
	return m.GetSnapshot(ctx, runID, true)
}

func (m *Manager) SpawnWorker(ctx context.Context, in *SpawnWorkerInput) (WorkerRecord, error) {
	if m.launcher == nil {
		return WorkerRecord{}, Errorf(ErrorCodeUnavailable, "worker launcher is unavailable")
	}
	if in == nil || strings.TrimSpace(in.RunID) == "" || !ValidWorkerName(in.WorkerName) {
		return WorkerRecord{}, Errorf(ErrorCodeInvalidArgument, "valid run_id and worker_name are required")
	}
	role := in.Role
	if role == "" {
		role = cc.WorkerRoleSpecialist
	}

	run, found, err := m.store.GetRun(ctx, in.RunID)
	if err != nil {
		return WorkerRecord{}, err
	}
	if !found {
		return WorkerRecord{}, Errorf(ErrorCodeRunNotFound, "command run %q not found", in.RunID)
	}
	if strings.TrimSpace(in.SessionID) == "" || strings.TrimSpace(in.SessionID) != run.SessionID {
		return WorkerRecord{}, Errorf(ErrorCodePermissionDenied, "session does not own command run %q", run.ID)
	}
	if run.State.IsTerminal() {
		return WorkerRecord{}, Errorf(ErrorCodeRunTerminal, "command run %q is terminal (%s)", run.ID, run.State)
	}
	if err := m.checkRunBudgets(&run); err != nil {
		return WorkerRecord{}, err
	}
	existingWorkers, err := m.store.ListWorkers(ctx, run.ID)
	if err != nil {
		return WorkerRecord{}, err
	}
	if len(existingWorkers) >= run.MaxWorkers {
		return WorkerRecord{}, Errorf(ErrorCodeWorkerLimitExceeded, "command run %q reached worker limit (%d)", run.ID, run.MaxWorkers)
	}
	for i := range existingWorkers {
		if existingWorkers[i].WorkerName == in.WorkerName {
			return WorkerRecord{}, Errorf(ErrorCodeWorkerConflict, "worker %q already exists in run %q", in.WorkerName, run.ID)
		}
	}

	remaining := run.DeadlineAt.Sub(m.now().UTC())
	timeout := in.Timeout
	if timeout <= 0 || timeout > remaining {
		timeout = remaining
	}

	parentTainted := run.Tainted || in.ParentTainted
	parentTaintSource := in.ParentTaintSource
	if parentTainted && parentTaintSource == "" {
		parentTaintSource = run.TaintSource
		if parentTaintSource == "" {
			parentTaintSource = "command_center"
		}
	}
	wakeupDepth := run.ParentWakeupDepth
	if in.WakeupDepth > 0 {
		wakeupDepth = in.WakeupDepth
	}

	spawnRes, err := m.launcher.SpawnWorker(ctx, &WorkerSpawnRequest{
		RunID:                    run.ID,
		WorkerName:               in.WorkerName,
		Role:                     role,
		IdempotencyKey:           in.IdempotencyKey,
		ParentSessionID:          run.SessionID,
		ParentTurnID:             run.ParentTurnID,
		ParentInvocation:         in.ParentInvocation,
		OwnerID:                  in.OwnerID,
		ParentAgentID:            run.ParentAgentID,
		TargetAgentID:            in.TargetAgentID,
		ParentOrigin:             turn.Origin(run.ParentOrigin),
		ParentReplyContextJSON:   run.ParentReplyContextJSON,
		ParentWakeupDepth:        wakeupDepth,
		ParentTainted:            parentTainted,
		ParentTaintSource:        parentTaintSource,
		Task:                     in.Task,
		RequestedCapabilities:    in.RequestedCapabilities,
		ParentCapabilities:       in.ParentCapabilities,
		BudgetTokens:             in.BudgetTokens,
		BudgetCostMicros:         in.BudgetCostMicros,
		BudgetTools:              in.BudgetTools,
		Timeout:                  timeout,
		Background:               true,
		SuppressCompletionWakeup: true,
		WorkspaceMode:            in.WorkspaceMode,
		RepoPath:                 in.RepoPath,
		BaseRef:                  in.BaseRef,
		PrincipalClass:           in.PrincipalClass,
	})
	if err != nil {
		return WorkerRecord{}, err
	}

	now := m.now().UTC()
	rec := WorkerRecord{
		RunID:          run.ID,
		WorkerName:     in.WorkerName,
		Role:           role,
		ChildID:        spawnRes.ChildID,
		ChildSessionID: spawnRes.ChildSessionID,
		AgentID:        spawnRes.AgentID,
		State:          spawnRes.State,
		Tainted:        parentTainted,
		WorkspaceRoot:  spawnRes.WorkspaceRoot,
		WorktreeBranch: spawnRes.WorktreeBranch,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	if err := sqlite.RunInTx(ctx, m.store.db, func(txCtx context.Context) error {
		latestRun, ok, gErr := m.store.GetRun(txCtx, run.ID)
		if gErr != nil {
			return gErr
		}
		if !ok {
			return Errorf(ErrorCodeRunNotFound, "command run %q not found", run.ID)
		}
		if latestRun.State.IsTerminal() {
			return Errorf(ErrorCodeRunTerminal, "command run %q is terminal (%s)", run.ID, latestRun.State)
		}
		if bErr := checkRunBudgetsAt(&latestRun, now); bErr != nil {
			return bErr
		}
		currentWorkers, lErr := m.store.ListWorkers(txCtx, run.ID)
		if lErr != nil {
			return lErr
		}
		if len(currentWorkers) >= latestRun.MaxWorkers {
			return Errorf(ErrorCodeWorkerLimitExceeded, "command run %q reached worker limit (%d)", run.ID, latestRun.MaxWorkers)
		}
		if in.WakeupDepth >= 0 && in.WakeupDepth != latestRun.ParentWakeupDepth {
			if uErr := m.store.UpdateWakeupDepthTx(txCtx, run.ID, in.WakeupDepth, now); uErr != nil {
				return uErr
			}
		}
		return m.store.InsertWorker(txCtx, &rec)
	}); err != nil {
		_, _ = m.launcher.CancelWorker(context.WithoutCancel(ctx), spawnRes.ChildID)
		return WorkerRecord{}, err
	}
	m.notifySnapshot(ctx, run.ID)
	return rec, nil
}

func (m *Manager) UpdateSteps(ctx context.Context, runID, sessionID, focus string, steps []cc.RunStep) (*cc.CommandCenterSnapshot, error) {
	focus = strings.TrimSpace(focus)
	if len([]rune(focus)) > maxFocusRunes {
		return nil, Errorf(ErrorCodeInvalidArgument, "focus exceeds %d runes", maxFocusRunes)
	}
	if err := m.validateSteps(steps); err != nil {
		return nil, err
	}
	if len(steps) == 0 {
		return nil, Errorf(ErrorCodeInvalidArgument, "at least one step is required")
	}

	err := sqlite.RunInTx(ctx, m.store.db, func(txCtx context.Context) error {
		run, found, err := m.store.GetRun(txCtx, runID)
		if err != nil {
			return err
		}
		if !found {
			return Errorf(ErrorCodeRunNotFound, "command run %q not found", runID)
		}
		if strings.TrimSpace(sessionID) == "" || strings.TrimSpace(sessionID) != run.SessionID {
			return Errorf(ErrorCodePermissionDenied, "session does not own command run %q", runID)
		}
		if run.State.IsTerminal() {
			return Errorf(ErrorCodeRunTerminal, "command run %q is terminal (%s)", runID, run.State)
		}
		if err := m.store.UpdateStepsTx(txCtx, runID, focus, steps, m.now().UTC()); err != nil {
			return err
		}
		sqlite.AfterCommit(txCtx, m.store.db, func() {
			m.notifySnapshot(context.WithoutCancel(ctx), runID)
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return m.GetSnapshot(ctx, runID, true)
}

type CancelPlan struct {
	State                  cc.RunState
	ActiveWorkerIDs        []string
	WorktreeWorkerIDs      []string
	PendingClarificationID string
}

func (m *Manager) FinishRun(ctx context.Context, runID, sessionID string, finalState cc.RunState) (*cc.CommandCenterSnapshot, error) {
	return m.finishRun(ctx, runID, sessionID, finalState, true)
}

func (m *Manager) finishRunTx(txCtx context.Context, runID, sessionID string, finalState cc.RunState, checkSession bool) (CancelPlan, error) {
	if !finalState.IsTerminal() {
		return CancelPlan{}, Errorf(ErrorCodeInvalidArgument, "final state %q must be terminal", finalState)
	}
	run, found, err := m.store.GetRun(txCtx, runID)
	if err != nil {
		return CancelPlan{}, err
	}
	if !found {
		return CancelPlan{}, Errorf(ErrorCodeRunNotFound, "command run %q not found", runID)
	}
	if checkSession && (strings.TrimSpace(sessionID) == "" || strings.TrimSpace(sessionID) != run.SessionID) {
		return CancelPlan{}, Errorf(ErrorCodePermissionDenied, "session does not own command run %q", runID)
	}
	if run.State.IsTerminal() {
		return CancelPlan{State: run.State}, nil
	}
	var pendingClarificationID string
	if run.PendingActionJSON != "" {
		var pa cc.PendingAction
		if json.Unmarshal([]byte(run.PendingActionJSON), &pa) == nil && pa.Kind == "clarification" {
			pendingClarificationID = pa.ActionID
		}
	}
	workers, err := m.store.ListWorkers(txCtx, runID)
	if err != nil {
		return CancelPlan{}, err
	}
	activeWorkerIDs := make([]string, 0, len(workers))
	worktreeWorkerIDs := make([]string, 0, len(workers))
	for i := range workers {
		if !isTerminalWorkerState(workers[i].State) {
			activeWorkerIDs = append(activeWorkerIDs, workers[i].ChildID)
		} else if workers[i].WorkspaceRoot != "" {
			worktreeWorkerIDs = append(worktreeWorkerIDs, workers[i].ChildID)
		}
	}
	now := m.now().UTC()
	if err := m.store.UpdateRunState(txCtx, runID, finalState, "", time.Time{}, now); err != nil {
		return CancelPlan{}, err
	}
	if err := m.store.SupersedeRunOutbox(txCtx, runID, now); err != nil {
		return CancelPlan{}, err
	}
	notifyCtx := context.WithoutCancel(txCtx)
	sqlite.AfterCommit(txCtx, m.store.db, func() {
		m.notifySnapshot(notifyCtx, runID)
	})
	return CancelPlan{
		State:                  finalState,
		ActiveWorkerIDs:        activeWorkerIDs,
		WorktreeWorkerIDs:      worktreeWorkerIDs,
		PendingClarificationID: pendingClarificationID,
	}, nil
}

func (m *Manager) CleanupCancelledRun(ctx context.Context, plan *CancelPlan) {
	if plan == nil {
		return
	}
	if m.launcher != nil {
		for _, childID := range plan.ActiveWorkerIDs {
			if _, err := m.launcher.CancelWorker(ctx, childID); err != nil {
				m.logger.WarnContext(ctx, "command center cancel worker failed", "component", "commandcenter", "child_id", childID, "error", err)
			}
		}
		if cleaner, ok := m.launcher.(WorkerWorktreeCleaner); ok {
			for _, childID := range plan.WorktreeWorkerIDs {
				if err := cleaner.CleanupWorkerWorktree(ctx, childID); err != nil {
					m.logger.WarnContext(ctx, "command center worktree cleanup failed", "component", "commandcenter", "child_id", childID, "error", err)
				}
			}
		}
	}
	if plan.PendingClarificationID != "" && m.clarificationCanceller != nil {
		if err := m.clarificationCanceller.Cancel(ctx, plan.PendingClarificationID); err != nil {
			m.logger.WarnContext(ctx, "command center cancel clarification failed", "component", "commandcenter", "clarification_id", plan.PendingClarificationID, "error", err)
		}
	}
}

func (m *Manager) CancelRunTx(txCtx context.Context, runID, sessionID string, checkSession bool) (CancelPlan, error) {
	return m.finishRunTx(txCtx, runID, sessionID, cc.RunStateCancelled, checkSession)
}

func (m *Manager) CancelWorkerTx(txCtx context.Context, runID, workerName, sessionID string, checkSession bool) (CancelPlan, error) {
	run, found, err := m.store.GetRun(txCtx, runID)
	if err != nil {
		return CancelPlan{}, err
	}
	if !found {
		return CancelPlan{}, Errorf(ErrorCodeRunNotFound, "command run %q not found", runID)
	}
	if checkSession && (strings.TrimSpace(sessionID) == "" || run.SessionID != strings.TrimSpace(sessionID)) {
		return CancelPlan{}, Errorf(ErrorCodePermissionDenied, "session does not own command run %q", runID)
	}
	w, found, err := m.store.GetWorkerByName(txCtx, runID, strings.TrimSpace(workerName))
	if err != nil {
		return CancelPlan{}, err
	}
	if !found {
		return CancelPlan{}, Errorf(ErrorCodeWorkerNotBound, "worker %q not found in run %q", workerName, runID)
	}
	if isTerminalWorkerState(w.State) {
		return CancelPlan{State: run.State}, nil
	}
	now := m.now().UTC()
	if err := m.store.MarkWorkerCancelledTx(txCtx, runID, w.ChildID, now); err != nil {
		return CancelPlan{}, err
	}
	return CancelPlan{
		State:           run.State,
		ActiveWorkerIDs: []string{w.ChildID},
	}, nil
}

func (m *Manager) CancelWorker(ctx context.Context, runID, workerName string) (*cc.CommandCenterSnapshot, error) {
	var plan CancelPlan
	err := sqlite.RunInTx(ctx, m.store.db, func(txCtx context.Context) error {
		var txErr error
		plan, txErr = m.CancelWorkerTx(txCtx, runID, workerName, "", false)
		return txErr
	})
	if err != nil {
		return nil, err
	}
	m.CleanupCancelledRun(ctx, &plan)
	m.notifySnapshot(ctx, runID)
	return m.GetSnapshot(ctx, runID, true)
}

func (m *Manager) CancelRunsByParentTurn(ctx context.Context, sessionID, turnID string) (int, error) {
	if m == nil || m.store == nil {
		return 0, Errorf(ErrorCodeUnavailable, "command center manager is not initialized")
	}
	if strings.TrimSpace(sessionID) == "" || strings.TrimSpace(turnID) == "" {
		return 0, nil
	}
	drainCtx := ctx
	if ctx.Err() != nil {
		drainCtx = context.WithoutCancel(ctx)
	}
	runs, err := m.store.ListActiveRunsByParentTurn(drainCtx, strings.TrimSpace(sessionID), strings.TrimSpace(turnID))
	if err != nil {
		return 0, err
	}
	cancelled := 0
	for i := range runs {
		if _, err := m.finishRun(drainCtx, runs[i].ID, "", cc.RunStateCancelled, false); err != nil {
			m.logger.WarnContext(drainCtx, "command center cancel run on parent turn cancel failed", "component", "commandcenter", "run_id", runs[i].ID, "error", err)
			continue
		}
		cancelled++
	}
	return cancelled, nil
}

func (m *Manager) finishRun(ctx context.Context, runID, sessionID string, finalState cc.RunState, checkSession bool) (*cc.CommandCenterSnapshot, error) {
	var plan CancelPlan
	err := sqlite.RunInTx(ctx, m.store.db, func(txCtx context.Context) error {
		var txErr error
		plan, txErr = m.finishRunTx(txCtx, runID, sessionID, finalState, checkSession)
		return txErr
	})
	if err != nil {
		return nil, err
	}
	m.CleanupCancelledRun(ctx, &plan)
	return m.GetSnapshot(ctx, runID, true)
}

func (m *Manager) CancelRun(ctx context.Context, runID string) (cc.RunState, error) {
	snap, err := m.finishRun(ctx, runID, "", cc.RunStateCancelled, false)
	if err != nil {
		return "", err
	}
	return snap.State, nil
}

func (m *Manager) SteerRun(ctx context.Context, runID, message, target string) (int64, error) {
	if strings.TrimSpace(target) == "" {
		target = "coordinator"
	}
	msg, err := m.board.PostMessage(ctx, &PostMessageInput{
		RunID:      runID,
		IsOperator: true,
		Body:       message,
		Target:     target,
	})
	if err != nil {
		return 0, err
	}
	return msg.Seq, nil
}

func (m *Manager) ListRuns(ctx context.Context, stateFilter cc.RunState, limit int) ([]cc.CommandCenterSnapshot, error) {
	runs, err := m.store.ListRuns(ctx, stateFilter, limit)
	if err != nil {
		return nil, err
	}
	out := make([]cc.CommandCenterSnapshot, 0, len(runs))
	for i := range runs {
		snap, err := m.buildSnapshot(ctx, &runs[i], false)
		if err != nil {
			return nil, err
		}
		out = append(out, *snap)
	}
	return out, nil
}

func (m *Manager) ListRunsBySession(ctx context.Context, sessionID string, stateFilter cc.RunState, limit int) ([]cc.CommandCenterSnapshot, error) {
	runs, err := m.store.ListRunsBySession(ctx, sessionID, stateFilter, limit)
	if err != nil {
		return nil, err
	}
	out := make([]cc.CommandCenterSnapshot, 0, len(runs))
	for i := range runs {
		snap, err := m.buildSnapshot(ctx, &runs[i], false)
		if err != nil {
			return nil, err
		}
		out = append(out, *snap)
	}
	return out, nil
}

func (m *Manager) GetSnapshot(ctx context.Context, runID string, includePanel bool) (*cc.CommandCenterSnapshot, error) {
	run, found, err := m.store.GetRun(ctx, runID)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, Errorf(ErrorCodeRunNotFound, "command run %q not found", runID)
	}
	return m.buildSnapshot(ctx, &run, includePanel)
}

func (m *Manager) ListMessages(ctx context.Context, runID string, sinceSeq int64, limit int) ([]cc.BoardMessage, error) {
	return m.board.ReadBoard(ctx, runID, "", false, true, sinceSeq, limit)
}

func (m *Manager) OnClarificationOpened(ctx context.Context, sessionID, clarificationID, summary string, expiresAt time.Time, maxCredit time.Duration) error {
	run, found, err := m.store.GetActiveRunForSession(ctx, sessionID)
	if err != nil || !found {
		return err
	}
	pa := cc.PendingAction{
		Kind:      "clarification",
		ActionID:  clarificationID,
		Summary:   summary,
		ExpiresAt: expiresAt,
	}
	raw, err := json.Marshal(pa)
	if err != nil {
		return err
	}
	now := m.now().UTC()
	credit := time.Until(expiresAt)
	if !expiresAt.IsZero() {
		credit = expiresAt.Sub(now)
	}
	if credit < 0 {
		credit = 0
	}
	if maxCredit > 0 && credit > maxCredit {
		credit = maxCredit
	}
	newDeadline := run.DeadlineAt.Add(credit)
	if err := m.store.UpdateRunState(ctx, run.ID, cc.RunStateAwaitingClarification, string(raw), newDeadline, now); err != nil {
		return err
	}
	m.notifySnapshot(ctx, run.ID)
	return nil
}

func (m *Manager) OnClarificationResolved(ctx context.Context, sessionID, clarificationID string) error {
	run, found, err := m.store.GetActiveRunForSession(ctx, sessionID)
	if err != nil || !found || run.State != cc.RunStateAwaitingClarification {
		return err
	}
	if run.PendingActionJSON != "" {
		var pa cc.PendingAction
		if json.Unmarshal([]byte(run.PendingActionJSON), &pa) == nil && pa.ActionID != "" && pa.ActionID != clarificationID {
			return nil
		}
	}
	if err := m.store.UpdateRunState(ctx, run.ID, cc.RunStateRunning, "", time.Time{}, m.now().UTC()); err != nil {
		return err
	}
	m.notifySnapshot(ctx, run.ID)
	return nil
}

func (m *Manager) RunSettlementSync(ctx context.Context) {
	if m == nil || m.launcher == nil {
		<-ctx.Done()
		return
	}
	ch := make(chan string, 64)
	unsub := m.launcher.SubscribeSettlements(func(childID string) {
		select {
		case ch <- childID:
		default:
		}
	})
	defer unsub()
	for {
		select {
		case <-ctx.Done():
			return
		case childID := <-ch:
			m.SyncWorkerSettlement(ctx, childID)
		}
	}
}

func (m *Manager) StartSettlementSync(ctx context.Context) func() {
	if m.launcher == nil {
		return func() {}
	}
	ch := make(chan string, 64)
	stop := make(chan struct{})
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-stop:
				return
			case childID := <-ch:
				m.SyncWorkerSettlement(ctx, childID)
			}
		}
	}()
	unsub := m.launcher.SubscribeSettlements(func(childID string) {
		select {
		case ch <- childID:
		default:
		}
	})
	var once sync.Once
	return func() {
		once.Do(func() {
			unsub()
			close(stop)
		})
	}
}

func (m *Manager) SyncWorkerSettlement(ctx context.Context, childID string) {
	if m.launcher == nil {
		return
	}
	view, found, err := m.launcher.GetWorker(ctx, childID)
	if err != nil || !found {
		return
	}
	var updatedRunID string
	var fallbackMsg *cc.BoardMessage
	err = sqlite.RunInTx(ctx, m.store.db, func(txCtx context.Context) error {
		w, ok, err := m.store.SyncWorkerSettlementTx(txCtx, childID, &view, m.now().UTC())
		if err != nil || !ok {
			return err
		}
		updatedRunID = w.RunID
		if w.Role != cc.WorkerRoleSpecialist || !isTerminalWorkerState(view.State) {
			return nil
		}
		run, runFound, err := m.store.GetRun(txCtx, w.RunID)
		if err != nil || !runFound || run.State.IsTerminal() {
			return err
		}
		mentioned, err := m.store.WorkerMentionedCoordinatorSince(txCtx, w.RunID, w.WorkerName, w.CreatedAt)
		if err != nil || mentioned {
			return err
		}
		summary := strings.TrimSpace(view.ResultOutput)
		if summary == "" {
			summary = view.State
		}
		body := fmt.Sprintf("@coordinator Worker %s finished (%s): %s", w.WorkerName, view.State, summary)
		created, err := m.store.AppendMessageAndOutboxTx(txCtx, &AppendMessageParams{
			RunID:       w.RunID,
			MaxMessages: run.MaxMessages,
			SenderRole:  "worker",
			SenderName:  w.WorkerName,
			Mentions:    []string{"coordinator"},
			Body:        body,
			Tainted:     w.Tainted || view.Tainted,
			TaintSource: "command_center",
			Targets:     []OutboxTarget{{Kind: "coordinator", Name: "coordinator"}},
			Now:         m.now().UTC(),
		})
		if err != nil {
			if fault.HasCode(err, ErrorCodeMessageLimitExceeded) {
				return nil
			}
			return err
		}
		fallbackMsg = &created
		sqlite.AfterCommit(txCtx, m.store.db, m.sweeper.Nudge)
		return nil
	})
	if err != nil {
		m.logger.WarnContext(ctx, "command center settlement sync failed", "component", "commandcenter", "child_id", childID, "error", err)
		return
	}
	if fallbackMsg != nil {
		m.notifyBoardMessage(ctx, fallbackMsg)
	}
	if updatedRunID != "" {
		m.notifySnapshot(ctx, updatedRunID)
	}
}

func (m *Manager) ReconcileOnStart(ctx context.Context) error {
	runs, err := m.store.ListNonTerminalRuns(ctx)
	if err != nil {
		return err
	}
	now := m.now().UTC()
	for i := range runs {
		run := &runs[i]
		workers, err := m.store.ListWorkers(ctx, run.ID)
		if err != nil {
			return err
		}
		for j := range workers {
			if !isTerminalWorkerState(workers[j].State) && m.launcher != nil {
				if view, ok, gErr := m.launcher.GetWorker(ctx, workers[j].ChildID); gErr == nil && ok {
					_ = sqlite.RunInTx(ctx, m.store.db, func(txCtx context.Context) error {
						_, _, sErr := m.store.SyncWorkerSettlementTx(txCtx, workers[j].ChildID, &view, now)
						return sErr
					})
					workers[j].State = view.State
				}
			}
		}

		keepParked := false
		switch run.State {
		case cc.RunStateAwaitingClarification, cc.RunStateAwaitingApproval:
			var pa cc.PendingAction
			if json.Unmarshal([]byte(run.PendingActionJSON), &pa) == nil && pa.ActionID != "" {
				if m.liveChecker != nil && m.liveChecker.IsWaitActive(ctx, pa.Kind, pa.ActionID) {
					keepParked = true
				}
			}
		case cc.RunStateRunning, cc.RunStateVerifying:
			if m.liveChecker != nil && m.liveChecker.IsTurnLive(ctx, run.SessionID, run.ParentTurnID) {
				keepParked = true
			}
		default:
		}

		if keepParked {
			continue
		}

		if err := sqlite.RunInTx(ctx, m.store.db, func(txCtx context.Context) error {
			if uErr := m.store.UpdateRunState(txCtx, run.ID, cc.RunStateInterrupted, "", time.Time{}, now); uErr != nil {
				return uErr
			}
			return m.store.SupersedeRunOutbox(txCtx, run.ID, now)
		}); err != nil {
			return err
		}
		if m.launcher != nil {
			for j := range workers {
				if !isTerminalWorkerState(workers[j].State) {
					_, _ = m.launcher.CancelWorker(ctx, workers[j].ChildID)
				}
			}
		}
	}
	return nil
}

func (m *Manager) PruneExpired(ctx context.Context) (int64, error) {
	cutoff := m.now().UTC().Add(-time.Duration(m.cfg.RetentionTTL))
	return m.store.PruneTerminalRuns(ctx, cutoff, 100)
}

func (m *Manager) buildSnapshot(ctx context.Context, run *RunRecord, includePanel bool) (*cc.CommandCenterSnapshot, error) {
	steps, err := m.store.ListSteps(ctx, run.ID)
	if err != nil {
		return nil, err
	}
	workers, err := m.store.ListWorkers(ctx, run.ID)
	if err != nil {
		return nil, err
	}
	msgCount, lastSeq, err := m.store.MessageStats(ctx, run.ID)
	if err != nil {
		return nil, err
	}
	workerSummaries := make([]cc.WorkerSummary, 0, len(workers))
	for i := range workers {
		w := &workers[i]
		ws := cc.WorkerSummary{
			Name:           w.WorkerName,
			Role:           w.Role,
			ChildID:        w.ChildID,
			ChildSessionID: w.ChildSessionID,
			AgentID:        w.AgentID,
			State:          w.State,
			Tainted:        w.Tainted,
			TokensUsed:     w.TokensUsed,
			CostMicros:     w.CostMicros,
			WorkspaceRoot:  w.WorkspaceRoot,
			WorktreeBranch: w.WorktreeBranch,
			UpdatedAt:      w.UpdatedAt,
		}
		if m.launcher != nil && w.ChildID != "" && w.State != "succeeded" {
			if view, found, getErr := m.launcher.GetWorker(ctx, w.ChildID); getErr == nil && found {
				if ws.ChildSessionID == "" {
					ws.ChildSessionID = view.ChildSessionID
				}
				ws.ErrorCode = view.ErrorCode
				ws.ErrorMessage = view.ErrorMessage
				ws.FailedTool = view.FailedTool
			}
		}
		workerSummaries = append(workerSummaries, ws)
	}
	snap := &cc.CommandCenterSnapshot{
		SchemaVersion: cc.SnapshotSchemaVersion,
		RunID:         run.ID,
		SessionID:     run.SessionID,
		Title:         run.Title,
		Focus:         run.Focus,
		State:         run.State,
		Tainted:       run.Tainted,
		Steps:         steps,
		Workers:       workerSummaries,
		MessageCount:  msgCount,
		LastSeq:       lastSeq,
		TokensUsed:    run.TokensUsed,
		CostMicros:    run.CostMicros,
		UpdatedAt:     run.UpdatedAt,
	}
	if run.VerificationJSON != "" {
		var verdict cc.VerificationVerdict
		if json.Unmarshal([]byte(run.VerificationJSON), &verdict) == nil {
			snap.Verification = &verdict
		}
	}
	if run.PendingActionJSON != "" {
		var pa cc.PendingAction
		if json.Unmarshal([]byte(run.PendingActionJSON), &pa) == nil {
			snap.PendingAction = &pa
		}
	}
	if includePanel {
		recent, _ := m.store.ListMessages(ctx, run.ID, max(0, lastSeq-10), 10)
		snap.Panel = cc.BuildPanel(snap, recent, m.vault)
	}
	return snap, nil
}

func (m *Manager) validateSteps(steps []cc.RunStep) error {
	if len(steps) > m.cfg.MaxStepsPerRun {
		return Errorf(ErrorCodeInvalidArgument, "steps count %d exceeds max_steps_per_run (%d)", len(steps), m.cfg.MaxStepsPerRun)
	}
	for i := range steps {
		title := strings.TrimSpace(steps[i].Title)
		if title == "" || len([]rune(title)) > maxStepRunes {
			return Errorf(ErrorCodeInvalidArgument, "step %d title must be 1..%d runes", i+1, maxStepRunes)
		}
		if !steps[i].Status.Valid() {
			return Errorf(ErrorCodeInvalidArgument, "step %d has invalid status %q", i+1, steps[i].Status)
		}
	}
	return nil
}

func (m *Manager) checkRunBudgets(run *RunRecord) error {
	return checkRunBudgetsAt(run, m.now().UTC())
}

func checkRunBudgetsAt(run *RunRecord, now time.Time) error {
	if !run.DeadlineAt.IsZero() && !now.Before(run.DeadlineAt) {
		return Errorf(ErrorCodeBudgetExceeded, "command run %q deadline exceeded", run.ID)
	}
	if run.MaxTokens > 0 && run.TokensUsed >= run.MaxTokens {
		return Errorf(ErrorCodeBudgetExceeded, "command run %q token budget exceeded", run.ID)
	}
	if run.MaxCostMicros > 0 && run.CostMicros >= run.MaxCostMicros {
		return Errorf(ErrorCodeBudgetExceeded, "command run %q cost budget exceeded", run.ID)
	}
	return nil
}

func clampCap(requested, maxAllowed int) int {
	if requested <= 0 || requested > maxAllowed {
		return maxAllowed
	}
	return requested
}

func clampCap64(requested, maxAllowed int64) int64 {
	if requested <= 0 || requested > maxAllowed {
		return maxAllowed
	}
	return requested
}

func newCommandRunID() string {
	var raw [8]byte
	_, _ = rand.Read(raw[:])
	return "cc-" + hex.EncodeToString(raw[:])
}
