package staff

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	aurausage "github.com/anggasct/aura/internal/platform/usage"
	"github.com/anggasct/aura/internal/platform/workspace"
)

const (
	defaultDispatchInterval      = 2 * time.Second
	defaultClaimStaleDuration    = 60 * time.Second
	defaultPausedLimitExpiry     = 24 * time.Hour
	defaultSnapshotTimeout       = 30 * time.Second
	defaultSnapshotPinTTL        = 14 * 24 * time.Hour
	defaultGroupReportMaxAttempt = 5
	defaultReportMaxTaskRunes    = 4096
	defaultReportMaxTotalRunes   = 16384
	maxAfterInputTotalRunes      = 6000
	taskErrorBudgetRetryPending  = "group_budget_retry"
	taskErrorBudgetFinal         = "group_budget_exceeded_final"
	pausedContinueMessage        = "continue"
	pendingFollowUpPrefix        = "\x00fg:"
	maxDispatcherTrackerEntries  = 512
)

type pendingFollowUpEnvelope struct {
	Message          string `json:"m"`
	AdditionalTokens int64  `json:"t,omitempty"`
	Interrupt        bool   `json:"i,omitempty"`
}

func encodePendingFollowUp(msg string, additionalTokens int64, interrupt bool) string {
	if additionalTokens == 0 && !interrupt {
		return msg
	}
	raw, err := json.Marshal(pendingFollowUpEnvelope{
		Message:          msg,
		AdditionalTokens: additionalTokens,
		Interrupt:        interrupt,
	})
	if err != nil {
		return msg
	}
	return pendingFollowUpPrefix + string(raw)
}

func decodePendingFollowUp(raw string) (msg string, additionalTokens int64, interrupt bool) {
	if !strings.HasPrefix(raw, pendingFollowUpPrefix) {
		return raw, 0, false
	}
	var env pendingFollowUpEnvelope
	if err := json.Unmarshal([]byte(strings.TrimPrefix(raw, pendingFollowUpPrefix)), &env); err != nil {
		return raw, 0, false
	}
	return env.Message, env.AdditionalTokens, env.Interrupt
}

func publicTaskErrorCode(taskState, taskCode, childCode string) string {
	code := strings.TrimSpace(taskCode)
	switch code {
	case taskErrorBudgetRetryPending:
		if taskState == TaskStateWaiting || taskState == TaskStateStarting || taskState == TaskStateRunning {
			return ""
		}
		return "group_budget_exceeded"
	case taskErrorBudgetFinal:
		return "group_budget_exceeded"
	case "":
		return strings.TrimSpace(childCode)
	default:
		return code
	}
}

type DispatcherDeps struct {
	Config          *Config
	Store           *SQLiteStore
	Catalog         SpecialistCatalog
	Backend         DelegationBackend
	GroupAdmitter   GroupWakeupAdmitter
	Privacy         PrivacyResolver
	UsageCaps       UsageGroupCapStore
	ToolInspector   ToolActivityInspector
	Snapshotter     TaskSnapshotter
	SnapshotTimeout time.Duration
	Approvals       ApprovalInspector
	CheckObserver   CheckObserver
	Secrets         secret.Source
	GroupBus        *GroupBus
	ClarBus         *ClarificationBus
	Logger          *slog.Logger
	Now             func() time.Time
	PollInterval    time.Duration
}

type Dispatcher struct {
	cfg                *Config
	store              *SQLiteStore
	catalog            SpecialistCatalog
	backend            DelegationBackend
	groupAdmitter      GroupWakeupAdmitter
	privacy            PrivacyResolver
	usageCaps          UsageGroupCapStore
	toolInspector      ToolActivityInspector
	snapshotter        TaskSnapshotter
	snapshotTimeoutDur time.Duration
	approvals          ApprovalInspector
	checkObserver      CheckObserver
	secrets            secret.Source
	groupBus           *GroupBus
	clarBus            *ClarificationBus
	logger             *slog.Logger
	now                func() time.Time
	pollInterval       time.Duration
	nudge              chan struct{}

	repairMu             sync.Mutex
	checkerRepairTried   map[string]bool
	checkerBudgetRetried map[string]int64
}

func NewDispatcher(deps *DispatcherDeps) (*Dispatcher, error) {
	if deps == nil {
		return nil, errNilArgument("deps")
	}
	if deps.Store == nil {
		return nil, errNilArgument("store")
	}
	if deps.Backend == nil {
		return nil, errNilArgument("backend")
	}
	cfg := deps.Config
	if cfg == nil {
		cfg = Default()
	}
	now := deps.Now
	if now == nil {
		now = time.Now
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	interval := deps.PollInterval
	if interval <= 0 {
		interval = defaultDispatchInterval
	}
	groupBus := deps.GroupBus
	if groupBus == nil {
		groupBus = NewGroupBus()
	}
	return &Dispatcher{
		cfg:                  cfg,
		store:                deps.Store,
		catalog:              deps.Catalog,
		backend:              deps.Backend,
		groupAdmitter:        deps.GroupAdmitter,
		privacy:              deps.Privacy,
		usageCaps:            deps.UsageCaps,
		toolInspector:        deps.ToolInspector,
		snapshotter:          deps.Snapshotter,
		snapshotTimeoutDur:   deps.SnapshotTimeout,
		approvals:            deps.Approvals,
		checkObserver:        deps.CheckObserver,
		secrets:              deps.Secrets,
		groupBus:             groupBus,
		clarBus:              deps.ClarBus,
		logger:               logger,
		now:                  now,
		pollInterval:         interval,
		nudge:                make(chan struct{}, 1),
		checkerRepairTried:   make(map[string]bool),
		checkerBudgetRetried: make(map[string]int64),
	}, nil
}

func (d *Dispatcher) defaultTaskTimeout() time.Duration {
	defaultTimeout := fallbackTaskTimeout
	if d != nil && d.backend != nil {
		if ta, ok := d.backend.(TimeoutAwareBackend); ok {
			if def, _ := ta.TimeoutLimits(); def > 0 {
				defaultTimeout = def
			}
		}
	}
	return defaultTimeout
}

func (d *Dispatcher) snapshotTimeout() time.Duration {
	if d != nil && d.snapshotTimeoutDur > 0 {
		return d.snapshotTimeoutDur
	}
	return defaultSnapshotTimeout
}

func (d *Dispatcher) Nudge() {
	if d == nil || d.nudge == nil {
		return
	}
	select {
	case d.nudge <- struct{}{}:
	default:
	}
}

func (d *Dispatcher) Run(ctx context.Context) error {
	if d == nil || d.store == nil || d.backend == nil {
		return Errorf(ErrorCodeInvalidArgument, "staff group dispatcher is not initialized")
	}
	unsubSettle := d.backend.SubscribeSettlement(func(string) {
		d.Nudge()
	})
	defer unsubSettle()
	var unsubClar func()
	if d.clarBus != nil {
		unsubClar = d.clarBus.SubscribeLifecycle(func(*ClarificationRecord) {
			d.Nudge()
		})
		defer unsubClar()
	}
	ticker := time.NewTicker(d.pollInterval)
	defer ticker.Stop()
	for {
		if err := d.DispatchOnce(ctx); err != nil && ctx.Err() == nil {
			d.logger.WarnContext(ctx, "staff group dispatch tick failed", "component", "staff", "error", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-d.nudge:
		case <-ticker.C:
		}
	}
}

func (d *Dispatcher) DispatchOnce(ctx context.Context) error {
	if d == nil || d.store == nil || d.backend == nil {
		return Errorf(ErrorCodeInvalidArgument, "staff group dispatcher is not initialized")
	}
	groups, err := d.store.ListOpenGroups(ctx, 256)
	if err != nil {
		return err
	}
	for i := range groups {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		tasks, tErr := d.store.ListGroupTasks(ctx, groups[i].ID)
		if tErr != nil {
			continue
		}
		if sErr := d.syncRunningTasks(ctx, &groups[i], tasks); sErr != nil && ctx.Err() == nil {
			d.logger.WarnContext(ctx, "staff group sync failed", "component", "staff", "group_id", groups[i].ID, "error", sErr)
		}
	}
	for i := range groups {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if gErr := d.processOpenGroup(ctx, &groups[i]); gErr != nil && ctx.Err() == nil {
			d.logger.WarnContext(ctx, "staff group processing failed", "component", "staff", "group_id", groups[i].ID, "error", gErr)
		}
	}
	if d.groupAdmitter != nil {
		if _, err := d.SweepGroupReportsOnce(ctx); err != nil && ctx.Err() == nil {
			d.logger.WarnContext(ctx, "staff group report sweep failed", "component", "staff", "error", err)
		}
	}
	return nil
}

func (d *Dispatcher) processOpenGroup(ctx context.Context, group *GroupRecord) error {
	tasks, err := d.store.ListGroupTasks(ctx, group.ID)
	if err != nil {
		return err
	}
	if err := d.syncRunningTasks(ctx, group, tasks); err != nil {
		return err
	}
	groupFresh, found, err := d.store.GetGroup(ctx, group.ID)
	if err != nil || !found || IsSettledGroupState(groupFresh.State) {
		return err
	}
	*group = groupFresh
	tasks, err = d.store.ListGroupTasks(ctx, group.ID)
	if err != nil {
		return err
	}

	expired, err := d.enforceTimingAndDeadlines(ctx, group, tasks)
	if err != nil {
		return err
	}
	if expired {
		return nil
	}

	groupFresh, found, err = d.store.GetGroup(ctx, group.ID)
	if err != nil || !found || IsSettledGroupState(groupFresh.State) {
		return err
	}
	*group = groupFresh
	tasks, err = d.store.ListGroupTasks(ctx, group.ID)
	if err != nil {
		return err
	}

	if group.State == GroupStatePausedLimit {
		return nil
	}

	if group.State == GroupStateWorking {
		if err := d.handlePausedTasks(ctx, group, tasks); err != nil {
			return err
		}
		groupFresh, found, err = d.store.GetGroup(ctx, group.ID)
		if err != nil || !found || groupFresh.State != GroupStateWorking {
			return err
		}
		*group = groupFresh
		tasks, err = d.store.ListGroupTasks(ctx, group.ID)
		if err != nil {
			return err
		}
		if err := d.dispatchReadyTasks(ctx, group, tasks); err != nil {
			return err
		}
	}

	groupFresh, found, err = d.store.GetGroup(ctx, group.ID)
	if err != nil || !found || IsSettledGroupState(groupFresh.State) || groupFresh.State == GroupStatePausedLimit {
		return err
	}
	*group = groupFresh
	tasks, err = d.store.ListGroupTasks(ctx, group.ID)
	if err != nil {
		return err
	}

	if err := d.advanceCheckAndSettle(ctx, group, tasks); err != nil {
		return err
	}
	return nil
}

func (d *Dispatcher) syncRunningTasks(ctx context.Context, group *GroupRecord, tasks []GroupTaskRecord) error {
	now := d.now().UTC()
	changed := false
	for i := range tasks {
		t := &tasks[i]
		if t.State != TaskStateRunning && (t.State != TaskStateStarting || strings.TrimSpace(t.ChildID) == "") {
			continue
		}
		rec, found, err := d.backend.Get(ctx, t.ChildID)
		if err != nil || !found {
			continue
		}
		if t.State == TaskStateStarting && !isTerminalChildState(rec.State) {
			if rec.State == "running" {
				if ok, trErr := d.store.TransitionTask(ctx, group.ID, t.Position, TaskStateStarting, t.ChildID, TaskStateRunning, "", true, false, now); trErr == nil && ok {
					t.State = TaskStateRunning
					changed = true
				}
			}
			continue
		}
		if !isTerminalChildState(rec.State) {
			continue
		}
		if rec.Tainted {
			_ = d.store.MarkGroupTainted(ctx, group.ID, string(turn.TaintSourceStaffGroup), now)
		}
		switch rec.State {
		case "succeeded":
			if strings.TrimSpace(t.PendingMessage) != "" {
				if ok, trErr := d.store.TransitionTask(ctx, group.ID, t.Position, t.State, t.ChildID, TaskStateWaiting, "", true, false, now); trErr == nil && ok {
					t.State = TaskStateWaiting
					changed = true
				}
				continue
			}
			if ok, trErr := d.store.TransitionTask(ctx, group.ID, t.Position, t.State, t.ChildID, TaskStateDone, "", true, true, now); trErr == nil && ok {
				t.State = TaskStateDone
				changed = true
			}
		case "failed":
			errCode := strings.TrimSpace(rec.ErrorCode)
			if errCode == "group_budget_exceeded" {
				nextCode := "group_budget_exceeded"
				if t.ErrorCode == taskErrorBudgetRetryPending {
					nextCode = taskErrorBudgetFinal
				}
				if ok, trErr := d.store.TransitionTask(ctx, group.ID, t.Position, t.State, t.ChildID, TaskStatePaused, nextCode, true, false, now); trErr == nil && ok {
					t.State = TaskStatePaused
					t.ErrorCode = nextCode
					changed = true
				}
				continue
			}
			if d.shouldAutoRetry(ctx, t, &rec) {
				if ok, trErr := d.store.ScheduleAutoRetryTask(ctx, group.ID, t.Position, t.State, t.ChildID, t.Attempt+1, now); trErr == nil && ok {
					t.State = TaskStateWaiting
					t.Attempt++
					t.ChildID = ""
					changed = true
				}
				continue
			}
			if errCode == "" {
				errCode = "child_execution_failed"
			}
			if ok, trErr := d.store.TransitionTask(ctx, group.ID, t.Position, t.State, t.ChildID, TaskStateFailed, errCode, true, true, now); trErr == nil && ok {
				t.State = TaskStateFailed
				t.ErrorCode = errCode
				changed = true
			}
		case "deadline_exceeded":
			if ok, trErr := d.store.TransitionTask(ctx, group.ID, t.Position, t.State, t.ChildID, TaskStateFailed, "deadline_exceeded", true, true, now); trErr == nil && ok {
				t.State = TaskStateFailed
				t.ErrorCode = "deadline_exceeded"
				changed = true
			}
		case "interrupted":
			if ok, trErr := d.store.TransitionTask(ctx, group.ID, t.Position, t.State, t.ChildID, TaskStateFailed, "interrupted", true, true, now); trErr == nil && ok {
				t.State = TaskStateFailed
				t.ErrorCode = "interrupted"
				changed = true
			}
		case "cancelled":
			if ok, trErr := d.store.TransitionTask(ctx, group.ID, t.Position, t.State, t.ChildID, TaskStateCancelled, "cancelled", true, true, now); trErr == nil && ok {
				t.State = TaskStateCancelled
				t.ErrorCode = "cancelled"
				changed = true
			}
		}
	}
	if changed {
		if err := d.cascadeSkippedDependents(ctx, group.ID, now); err != nil {
			return err
		}
		d.groupBus.Notify(group.ID)
		d.Nudge()
	}
	return nil
}

func (d *Dispatcher) shouldAutoRetry(ctx context.Context, task *GroupTaskRecord, rec *DelegationRecord) bool {
	if task == nil || rec == nil || task.Attempt >= 2 {
		return false
	}
	switch strings.TrimSpace(rec.ErrorCode) {
	case "provider_rate_limited", "provider_error", "model_unavailable":
	default:
		return false
	}
	if d.toolInspector == nil {
		return false
	}
	calls, err := d.toolInspector.ListChildToolCalls(ctx, rec.ChildSessionID)
	if err != nil {
		return false
	}
	for _, call := range calls {
		if d.toolInspector.IsActingTool(call.Name) {
			return false
		}
	}
	return true
}

func (d *Dispatcher) cascadeSkippedDependents(ctx context.Context, groupID string, now time.Time) error {
	for {
		tasks, err := d.store.ListGroupTasks(ctx, groupID)
		if err != nil {
			return err
		}
		stateByPos := make(map[int]string, len(tasks))
		for i := range tasks {
			stateByPos[tasks[i].Position] = tasks[i].State
		}
		progressed := false
		for i := range tasks {
			t := &tasks[i]
			if t.State != TaskStateWaiting {
				continue
			}
			for _, dep := range t.AfterPositions() {
				depState := stateByPos[dep]
				if depState == TaskStateFailed || depState == TaskStateCancelled || depState == TaskStateSkipped {
					if ok, trErr := d.store.TransitionTask(ctx, groupID, t.Position, TaskStateWaiting, t.ChildID, TaskStateSkipped, "dependency_failed", true, true, now); trErr == nil && ok {
						progressed = true
					}
					break
				}
			}
		}
		if !progressed {
			return nil
		}
	}
}

func (d *Dispatcher) enforceTimingAndDeadlines(ctx context.Context, group *GroupRecord, tasks []GroupTaskRecord) (bool, error) {
	now := d.now().UTC()
	if group.State == GroupStatePausedLimit {
		if !group.PausedAt.IsZero() && now.Sub(group.PausedAt) >= defaultPausedLimitExpiry {
			if err := d.autoFinishGroup(ctx, group, tasks, now); err != nil {
				return false, err
			}
			return true, nil
		}
		return false, nil
	}
	childIDs := make([]string, 0, len(tasks))
	for i := range tasks {
		if strings.TrimSpace(tasks[i].ChildID) != "" {
			childIDs = append(childIDs, tasks[i].ChildID)
		}
	}
	hasQuestion := false
	if len(childIDs) > 0 {
		if pending, err := d.store.ListPendingByChildIDs(ctx, childIDs); err == nil && len(pending) > 0 {
			hasQuestion = true
		}
	}
	hasApproval := false
	if d.approvals != nil && len(childIDs) > 0 {
		if pending, err := d.approvals.HasPendingApprovalForChildren(ctx, childIDs); err == nil && pending {
			hasApproval = true
		}
	}
	waitingOnOwner := hasQuestion || hasApproval
	if waitingOnOwner {
		if group.WaitingSince.IsZero() {
			if err := d.store.UpdateGroupTiming(ctx, group.ID, group.Round, group.DeadlineAt, now, now); err != nil {
				return false, err
			}
			group.WaitingSince = now
		}
		return false, nil
	}
	if !group.WaitingSince.IsZero() {
		pausedDur := now.Sub(group.WaitingSince)
		if pausedDur < 0 {
			pausedDur = 0
		}
		newDeadline := group.DeadlineAt.Add(pausedDur)
		if err := d.store.UpdateGroupTiming(ctx, group.ID, group.Round, newDeadline, time.Time{}, now); err != nil {
			return false, err
		}
		group.DeadlineAt = newDeadline
		group.WaitingSince = time.Time{}
	}
	if !group.DeadlineAt.IsZero() && !now.Before(group.DeadlineAt) {
		if err := d.expireGroupDeadline(ctx, group, tasks, now); err != nil {
			return false, err
		}
		return true, nil
	}
	return false, nil
}

func (d *Dispatcher) expireGroupDeadline(ctx context.Context, group *GroupRecord, tasks []GroupTaskRecord, now time.Time) error {
	var cancelKeys []string
	var childIDs []string
	for i := range tasks {
		t := &tasks[i]
		if IsSettledTaskState(t.State) {
			continue
		}
		if strings.TrimSpace(t.ChildID) != "" {
			childIDs = append(childIDs, t.ChildID)
			if target, err := d.backend.PrepareCancelOne(ctx, group.SessionID, t.ChildID, now); err == nil && target.DurableKey != "" {
				cancelKeys = append(cancelKeys, target.DurableKey)
			}
			_ = d.store.CancelByChild(ctx, t.ChildID, now)
		}
		_, _ = d.store.TransitionTask(ctx, group.ID, t.Position, t.State, t.ChildID, TaskStateFailed, "deadline_exceeded", true, true, now)
	}
	if group.CheckState == CheckStateDue || group.CheckState == CheckStateStarting || group.CheckState == CheckStateRunning {
		if checker, ok, _ := d.store.LatestCheckerChild(ctx, group.ID, group.Round); ok {
			if target, err := d.backend.PrepareCancelOne(ctx, group.SessionID, checker.ChildID, now); err == nil && target.DurableKey != "" {
				cancelKeys = append(cancelKeys, target.DurableKey)
			}
		}
		verdict := unavailableVerdict(group.Round, "", now, CheckFailureWorkerTimeout, "round deadline elapsed before check finished")
		_, _ = d.store.CompleteCheck(ctx, group.ID, group.Round, CheckStateUnavailable, marshalVerdictJSON(&verdict), group.CheckPrivate, now)
	}
	if d.approvals != nil && len(childIDs) > 0 {
		_ = d.approvals.CancelApprovalsForChildren(ctx, childIDs)
	}
	for _, key := range cancelKeys {
		_ = d.backend.CancelDurable(ctx, key)
	}
	freshTasks, err := d.store.ListGroupTasks(ctx, group.ID)
	if err != nil {
		return err
	}
	finalState := deriveSettledGroupState(freshTasks)
	if ok, err := d.store.SettleGroup(ctx, group.ID, group.State, group.Round, finalState, now); err == nil && ok {
		d.groupBus.Notify(group.ID)
	}
	return nil
}

func (d *Dispatcher) autoFinishGroup(ctx context.Context, group *GroupRecord, tasks []GroupTaskRecord, now time.Time) error {
	var cancelKeys []string
	var childIDs []string
	for i := range tasks {
		t := &tasks[i]
		if IsSettledTaskState(t.State) {
			continue
		}
		if strings.TrimSpace(t.ChildID) != "" {
			childIDs = append(childIDs, t.ChildID)
			if target, err := d.backend.PrepareCancelOne(ctx, group.SessionID, t.ChildID, now); err == nil && target.DurableKey != "" {
				cancelKeys = append(cancelKeys, target.DurableKey)
			}
			_ = d.store.CancelByChild(ctx, t.ChildID, now)
		}
		_, _ = d.store.TransitionTask(ctx, group.ID, t.Position, t.State, t.ChildID, TaskStateCancelled, "cancelled", true, true, now)
	}
	if d.approvals != nil && len(childIDs) > 0 {
		_ = d.approvals.CancelApprovalsForChildren(ctx, childIDs)
	}
	for _, key := range cancelKeys {
		_ = d.backend.CancelDurable(ctx, key)
	}
	freshTasks, err := d.store.ListGroupTasks(ctx, group.ID)
	if err != nil {
		return err
	}
	finalState := deriveSettledGroupState(freshTasks)
	if ok, err := d.store.FinishGroupState(ctx, group.ID, group.State, group.Round, finalState, now); err == nil && ok {
		d.groupBus.Notify(group.ID)
	}
	return nil
}

func (d *Dispatcher) handlePausedTasks(ctx context.Context, group *GroupRecord, tasks []GroupTaskRecord) error {
	hasActive := false
	hasPaused := false
	allPausedFinal := true
	for i := range tasks {
		switch tasks[i].State {
		case TaskStateStarting, TaskStateRunning:
			hasActive = true
		case TaskStatePaused:
			hasPaused = true
			if tasks[i].ErrorCode != taskErrorBudgetFinal {
				allPausedFinal = false
			}
		}
	}
	if !hasPaused || hasActive {
		return nil
	}
	now := d.now().UTC()
	if !allPausedFinal {
		for i := range tasks {
			t := &tasks[i]
			if t.State != TaskStatePaused || t.ErrorCode == taskErrorBudgetFinal {
				continue
			}
			_, _ = d.store.SetTaskPendingMessage(ctx, group.ID, t.Position, TaskStatePaused, t.ChildID, TaskStateWaiting, pausedContinueMessage, taskErrorBudgetRetryPending, now)
		}
		return nil
	}
	if err := d.store.RunInTx(ctx, func(txCtx context.Context) error {
		for i := range tasks {
			t := &tasks[i]
			if t.State != TaskStatePaused {
				continue
			}
			_, _ = d.store.TransitionTask(txCtx, group.ID, t.Position, TaskStatePaused, t.ChildID, TaskStatePaused, "group_budget_exceeded", true, false, now)
		}
		_, err := d.store.PauseGroupAtLimit(txCtx, group.ID, group.State, group.Round, now)
		return err
	}); err != nil {
		return err
	}
	d.groupBus.Notify(group.ID)
	return nil
}

func (d *Dispatcher) hasFreeSlot(ctx context.Context, sessionID string) (bool, error) {
	maxPerParent := 4
	maxGlobal := 8
	var parentActive, globalActive int
	if sa, ok := d.backend.(SlotAwareBackend); ok {
		maxPerParent, maxGlobal = sa.SlotLimits()
		var err error
		parentActive, globalActive, err = sa.ActiveCounts(ctx, sessionID)
		if err != nil {
			return false, err
		}
	}
	sessionStarting, globalStarting, err := d.store.CountStartingSlots(ctx, sessionID)
	if err != nil {
		return false, err
	}
	if maxPerParent > 0 && parentActive+sessionStarting >= maxPerParent {
		return false, nil
	}
	if maxGlobal > 0 && globalActive+globalStarting >= maxGlobal {
		return false, nil
	}
	return true, nil
}

func (d *Dispatcher) dispatchReadyTasks(ctx context.Context, group *GroupRecord, tasks []GroupTaskRecord) error {
	now := d.now().UTC()
	staleBefore := now.Add(-defaultClaimStaleDuration)

	for i := range tasks {
		t := &tasks[i]
		if t.State == TaskStateStarting && (t.ClaimedAt.IsZero() || !t.ClaimedAt.After(staleBefore)) {
			ok, err := d.store.ReclaimStaleTask(ctx, group.ID, t.Position, t.ChildID, staleBefore, now)
			if err != nil || !ok {
				continue
			}
			if err := d.launchClaimedTask(ctx, group, t, tasks); err != nil && ctx.Err() == nil {
				d.logger.WarnContext(ctx, "staff stale task launch failed", "component", "staff", "group_id", group.ID, "position", t.Position, "error", err)
			}
		}
	}

	stateByPos := make(map[int]string, len(tasks))
	for i := range tasks {
		stateByPos[tasks[i].Position] = tasks[i].State
	}

	for i := range tasks {
		t := &tasks[i]
		if t.State != TaskStateWaiting {
			continue
		}
		depsReady := true
		depFailed := false
		for _, dep := range t.AfterPositions() {
			st := stateByPos[dep]
			if st == TaskStateFailed || st == TaskStateCancelled || st == TaskStateSkipped {
				depFailed = true
				break
			}
			if st != TaskStateDone {
				depsReady = false
			}
		}
		if depFailed {
			if ok, err := d.store.TransitionTask(ctx, group.ID, t.Position, TaskStateWaiting, t.ChildID, TaskStateSkipped, "dependency_failed", true, true, now); err == nil && ok {
				stateByPos[t.Position] = TaskStateSkipped
			}
			continue
		}
		if !depsReady {
			continue
		}

		var claimedTask GroupTaskRecord
		claimed := false
		if err := d.store.RunInTx(ctx, func(txCtx context.Context) error {
			free, slotErr := d.hasFreeSlot(txCtx, group.SessionID)
			if slotErr != nil || !free {
				return slotErr
			}
			origStoredWorkDir := strings.TrimSpace(t.ResolvedWorkDir)
			taskWorkDir := origStoredWorkDir
			if taskWorkDir == "" && normalizeTaskAccess(t.Access) == TaskAccessWrite && strings.TrimSpace(t.WorkspaceMode) == WorkspaceModeShared {
				if dec, dErr := t.DecodeRequest(); dErr == nil && strings.TrimSpace(dec.ResolvedWorkDir) != "" {
					taskWorkDir = strings.TrimSpace(dec.ResolvedWorkDir)
				}
			}
			if taskWorkDir != "" {
				if canonical, cErr := workspace.CanonicalizePath(taskWorkDir); cErr == nil && canonical != "" {
					taskWorkDir = canonical
				}
				if taskWorkDir != origStoredWorkDir {
					if uErr := d.store.UpdateTaskResolvedWorkDir(txCtx, group.ID, t.Position, taskWorkDir, now); uErr != nil {
						return uErr
					}
					t.ResolvedWorkDir = taskWorkDir
				}
				activeDirs, dirErr := d.store.ListActiveWorkDirs(txCtx)
				if dirErr != nil {
					return dirErr
				}
				for _, active := range activeDirs {
					if active.GroupID == group.ID && active.Position == t.Position {
						continue
					}
					if workspace.PathsOverlap(taskWorkDir, active.ResolvedWorkDir) {
						return nil
					}
				}
			}
			nextChildID := strings.TrimSpace(t.ChildID)
			isNewChild := nextChildID == ""
			if isNewChild {
				var mintErr error
				nextChildID, mintErr = mintGroupChildID()
				if mintErr != nil {
					return mintErr
				}
			}
			ok, claimErr := d.store.ClaimTaskStart(txCtx, group.ID, t.Position, TaskStateWaiting, t.ChildID, nextChildID, now)
			if claimErr != nil || !ok {
				return claimErr
			}
			if isNewChild {
				if insErr := d.store.InsertGroupChild(txCtx, &GroupChildRecord{
					ChildID:     nextChildID,
					GroupID:     group.ID,
					Role:        ChildRoleWorker,
					Position:    t.Position,
					HasPosition: true,
					Attempt:     max(t.Attempt, 1),
					Round:       group.Round,
					CreatedAt:   now,
				}); insErr != nil {
					return insErr
				}
			}
			claimedTask = *t
			claimedTask.State = TaskStateStarting
			claimedTask.ChildID = nextChildID
			claimedTask.ClaimedAt = now
			claimed = true
			return nil
		}); err != nil {
			return err
		}
		if !claimed {
			continue
		}
		stateByPos[t.Position] = TaskStateStarting
		if err := d.launchClaimedTask(ctx, group, &claimedTask, tasks); err != nil && ctx.Err() == nil {
			d.logger.WarnContext(ctx, "staff task launch failed", "component", "staff", "group_id", group.ID, "position", t.Position, "error", err)
		}
	}
	return nil
}

func (d *Dispatcher) failTaskWithStoredDetail(ctx context.Context, groupID string, task *GroupTaskRecord, storedReq *StoredTaskRequest, errorCode, copyReason, detail string, now time.Time) {
	if storedReq != nil {
		storedReq.CopyUnavailableReason = copyReason
		storedReq.FailureDetail = strings.TrimSpace(detail)
		if raw, mErr := json.Marshal(storedReq); mErr == nil {
			_ = d.store.UpdateTaskRequestJSON(ctx, groupID, task.Position, string(raw), now)
		}
	}
	_, _ = d.store.TransitionTask(ctx, groupID, task.Position, TaskStateStarting, task.ChildID, TaskStateFailed, errorCode, true, true, now)
	_ = d.cascadeSkippedDependents(ctx, groupID, now)
	d.groupBus.Notify(groupID)
	d.Nudge()
}

func (d *Dispatcher) launchClaimedTask(ctx context.Context, group *GroupRecord, task *GroupTaskRecord, allTasks []GroupTaskRecord) error {
	now := d.now().UTC()
	storedReq, err := task.DecodeRequest()
	if err != nil {
		_, _ = d.store.TransitionTask(ctx, group.ID, task.Position, TaskStateStarting, task.ChildID, TaskStateFailed, "spawn_failed", true, true, now)
		_ = d.cascadeSkippedDependents(ctx, group.ID, now)
		d.groupBus.Notify(group.ID)
		d.Nudge()
		return err
	}

	if strings.TrimSpace(task.PendingMessage) != "" {
		if _, exists, getErr := d.backend.Get(ctx, task.ChildID); getErr == nil && exists {
			return d.launchTaskFollowUp(ctx, group, task, &storedReq, now)
		}
	}

	effectiveAccess := normalizeTaskAccess(cmpOr(task.Access, storedReq.Access))
	effectiveAllowed := slices.Clone(storedReq.AllowedTools)
	effectiveRequested := slices.Clone(storedReq.RequestedTools)
	toolsResolved := storedReq.ToolsResolved
	if !toolsResolved {
		filterLegacyTools := func(in []string) []string {
			out := make([]string, 0, len(in))
			for _, raw := range in {
				name := strings.TrimSpace(raw)
				if name == "" || tools.IsForbiddenChildCapability(name) {
					continue
				}
				if effectiveAccess == TaskAccessRead && (d.toolInspector == nil || d.toolInspector.IsActingTool(name)) {
					continue
				}
				if !slices.Contains(out, name) {
					out = append(out, name)
				}
			}
			slices.Sort(out)
			return out
		}
		effectiveAllowed = filterLegacyTools(effectiveAllowed)
		if len(effectiveRequested) > 0 {
			effectiveRequested = filterLegacyTools(effectiveRequested)
		} else {
			effectiveRequested = slices.Clone(effectiveAllowed)
		}
		toolsResolved = true
		if len(effectiveAllowed) == 0 || len(effectiveRequested) == 0 {
			detail := fmt.Sprintf("task %d has no permitted tools for access=%s", task.Position, effectiveAccess)
			d.failTaskWithStoredDetail(ctx, group.ID, task, &storedReq, string(ErrorCodeNoTools), "", detail, now)
			return Errorf(ErrorCodeNoTools, "%s", detail)
		}
	}

	wsMode := cmpOr(task.WorkspaceMode, storedReq.WorkspaceMode)
	resolvedWorkDir := cmpOr(task.ResolvedWorkDir, storedReq.ResolvedWorkDir)
	confinedWorkDir := ""
	if effectiveAccess == TaskAccessWrite && wsMode == WorkspaceModeShared && strings.TrimSpace(resolvedWorkDir) != "" {
		confinedWorkDir = strings.TrimSpace(resolvedWorkDir)
	}
	if effectiveAccess == TaskAccessWrite && wsMode == WorkspaceModeShared && resolvedWorkDir != "" && strings.TrimSpace(storedReq.PreTaskCheckpointID) == "" {
		if d.snapshotter == nil || !d.snapshotter.Enabled() {
			detail := "Pre-task snapshots are disabled. Enable tools.checkpoints.enabled before running shared write tasks."
			d.failTaskWithStoredDetail(ctx, group.ID, task, &storedReq, string(ErrorCodeSnapshotFailed), "", detail, now)
			return Errorf(ErrorCodeSnapshotFailed, "%s", detail)
		}
		snapCtx, cancelSnap := context.WithTimeout(ctx, d.snapshotTimeout())
		snapRes, snapErr := d.snapshotter.CaptureTaskSnapshot(snapCtx, &TaskSnapshotRequest{
			SessionID:     group.SessionID,
			TaskID:        task.ChildID,
			WorkspaceRoot: resolvedWorkDir,
			ProjectID:     storedReq.ProjectID,
			FolderID:      storedReq.FolderID,
			Label:         "before task " + task.Title,
			PinnedUntil:   now.Add(defaultSnapshotPinTTL),
		})
		cancelSnap()
		if snapErr != nil {
			detail := fmt.Sprintf("Pre-task snapshot failed before making changes: %v", snapErr)
			d.failTaskWithStoredDetail(ctx, group.ID, task, &storedReq, string(ErrorCodeSnapshotFailed), "", detail, now)
			return Wrapf(ErrorCodeSnapshotFailed, snapErr, "%s", detail)
		}
		storedReq.PreTaskCheckpointID = snapRes.CheckpointID
		storedReq.SkippedLargeFiles = snapRes.SkippedLargeFiles
		storedReq.SkippedSymlinks = snapRes.SkippedSymlinks
		if raw, mErr := json.Marshal(storedReq); mErr == nil {
			_ = d.store.UpdateTaskRequestJSON(ctx, group.ID, task.Position, string(raw), now)
		}
	}

	defaultTimeout := d.defaultTaskTimeout()
	timeout := time.Duration(storedReq.TimeoutNanos)
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	if !group.DeadlineAt.IsZero() {
		if rem := group.DeadlineAt.Sub(now); rem > 0 && rem < timeout {
			timeout = rem
		}
	}

	prompt, inputTainted, inputTaintSource, err := d.composeTaskPrompt(ctx, task, &storedReq, effectiveAccess, wsMode, timeout, allTasks)
	if err != nil {
		d.failTaskWithStoredDetail(ctx, group.ID, task, &storedReq, "spawn_failed", "", err.Error(), now)
		return err
	}
	parentTainted := group.Tainted || inputTainted
	parentTaintSource := group.TaintSource
	if inputTainted && parentTaintSource == "" {
		parentTaintSource = inputTaintSource
	}

	var storedBaseCommit string
	if gc, ok, gcErr := d.store.GetGroupChild(ctx, task.ChildID); gcErr == nil && ok {
		storedBaseCommit = strings.TrimSpace(gc.BaseCommit)
	}

	launchCtx := ctx
	launchCtx = aurausage.WithAttribution(launchCtx, &aurausage.Attribution{
		AgentID:        task.AgentID,
		PrincipalID:    storedReq.OwnerID,
		PrincipalClass: string(storedReq.PrincipalClass),
		BudgetPool:     storedReq.BudgetPool,
		ScopeKey:       storedReq.BudgetScopeKey,
		GroupKey:       GroupUsageKey(group.ID),
		SessionID:      group.SessionID,
	})
	if storedReq.ToolRestriction != nil {
		launchCtx = turn.WithToolRestriction(launchCtx, storedReq.ToolRestriction)
	}

	d.logger.InfoContext(ctx, "staff task starting",
		"component", "staff",
		"group_id", group.ID,
		"position", task.Position,
		"agent_id", task.AgentID,
		"access", effectiveAccess,
		"tool_count", len(effectiveRequested),
		"workspace_mode", cmpOr(wsMode, WorkspaceModeNone),
		"timeout_seconds", int(timeout/time.Second),
		"budget_tokens", storedReq.BudgetTokens,
		"budget_tools", storedReq.BudgetTools,
	)

	spawned, spawnErr := d.backend.Spawn(launchCtx, &SpawnDelegationRequest{
		ChildID:                  task.ChildID,
		IdempotencyKey:           fmt.Sprintf("sg:%s:p%d:a%d", group.ID, task.Position, max(task.Attempt, 1)),
		ParentSessionID:          group.SessionID,
		ParentTurnID:             cmpOr(group.RoundTurnID, group.ID),
		ParentInvocation:         group.ID,
		OwnerID:                  storedReq.OwnerID,
		ParentAgentID:            group.ParentAgentID,
		TargetAgentID:            task.AgentID,
		Task:                     prompt,
		TaskSummary:              cmpOr(storedReq.TaskSummary, task.Title),
		RequestedTools:           effectiveRequested,
		AllowedTools:             effectiveAllowed,
		ToolsResolved:            toolsResolved,
		Access:                   effectiveAccess,
		HasPrivateContext:        storedReq.HasPrivateContext || task.Private,
		BudgetTokens:             storedReq.BudgetTokens,
		BudgetCostMicros:         storedReq.BudgetCost,
		BudgetTools:              storedReq.BudgetTools,
		BudgetPool:               storedReq.BudgetPool,
		BudgetScopeKey:           storedReq.BudgetScopeKey,
		BudgetGroupKey:           GroupUsageKey(group.ID),
		Timeout:                  timeout,
		Background:               true,
		SuppressCompletionWakeup: true,
		ParentOrigin:             turn.Origin(group.ParentOrigin),
		ParentReplyContextJSON:   group.ParentReplyContextJSON,
		ParentWakeupDepth:        group.WakeupDepth,
		ParentTainted:            parentTainted,
		ParentTaintSource:        parentTaintSource,
		PrincipalClass:           storedReq.PrincipalClass,
		ExecutionTarget:          storedReq.ExecutionTarget.Clone(),
		ToolRestriction:          storedReq.ToolRestriction,
		WorkspaceMode:            wsMode,
		WorktreeRoot:             storedReq.WorktreeRoot,
		ConfinedWorkDir:          confinedWorkDir,
		RepoPath:                 storedReq.RepoPath,
		BaseRef:                  storedReq.BaseRef,
		BaseCommit:               storedBaseCommit,
		Private:                  task.Private,
		GroupBound:               true,
	})
	if spawnErr != nil {
		if fault.HasCode(spawnErr, ErrorCodeRuntimeOverloaded) {
			_, _ = d.store.TransitionTask(ctx, group.ID, task.Position, TaskStateStarting, task.ChildID, TaskStateWaiting, "", true, false, now)
			return nil
		}
		if fault.HasCode(spawnErr, ErrorCodeCopyUnavailable) {
			reason := CopyUnavailableReasonOf(spawnErr)
			d.failTaskWithStoredDetail(ctx, group.ID, task, &storedReq, string(ErrorCodeCopyUnavailable), string(reason), spawnErr.Error(), now)
			return spawnErr
		}
		d.failTaskWithStoredDetail(ctx, group.ID, task, &storedReq, "spawn_failed", "", spawnErr.Error(), now)
		return spawnErr
	}
	if spawned.UncommittedLeftOut && !storedReq.UncommittedLeftOut {
		storedReq.UncommittedLeftOut = true
		if raw, mErr := json.Marshal(storedReq); mErr == nil {
			_ = d.store.UpdateTaskRequestJSON(ctx, group.ID, task.Position, string(raw), now)
		}
	}
	if strings.TrimSpace(spawned.BaseCommit) != "" && storedBaseCommit == "" {
		_ = d.store.SaveChildBaseCommit(ctx, task.ChildID, spawned.BaseCommit)
	}
	_, err = d.store.TransitionTask(ctx, group.ID, task.Position, TaskStateStarting, task.ChildID, TaskStateRunning, "", true, false, now)
	return err
}

func (d *Dispatcher) launchTaskFollowUp(ctx context.Context, group *GroupRecord, task *GroupTaskRecord, storedReq *StoredTaskRequest, now time.Time) error {
	rec, found, err := d.backend.Get(ctx, task.ChildID)
	if err != nil || !found {
		_, _ = d.store.TransitionTask(ctx, group.ID, task.Position, TaskStateStarting, task.ChildID, TaskStateFailed, "spawn_failed", true, true, now)
		d.groupBus.Notify(group.ID)
		d.Nudge()
		return err
	}
	defaultTimeout := d.defaultTaskTimeout()
	timeout := time.Duration(storedReq.TimeoutNanos)
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	followUpMsg, additionalTokens, interrupt := decodePendingFollowUp(task.PendingMessage)
	idemKey := fmt.Sprintf("sg-msg:%s:r%d:p%d:g%d:%d", group.ID, group.Round, task.Position, max(rec.Generation, 1), group.MaxCostMicros)
	_, msgErr := d.backend.Message(ctx, &MessageDelegationRequest{
		ChildID:           task.ChildID,
		ParentSessionID:   group.SessionID,
		IdempotencyKey:    idemKey,
		Message:           followUpMsg,
		Interrupt:         interrupt,
		Background:        true,
		Timeout:           timeout,
		AdditionalTokens:  additionalTokens,
		ParentTainted:     group.Tainted,
		ParentTaintSource: group.TaintSource,
	})
	if msgErr != nil {
		if fault.HasCode(msgErr, ErrorCodeRuntimeOverloaded) {
			_, _ = d.store.TransitionTask(ctx, group.ID, task.Position, TaskStateStarting, task.ChildID, TaskStateWaiting, task.ErrorCode, true, false, now)
			return nil
		}
		_, _ = d.store.TransitionTask(ctx, group.ID, task.Position, TaskStateStarting, task.ChildID, TaskStateFailed, "spawn_failed", true, true, now)
		_ = d.cascadeSkippedDependents(ctx, group.ID, now)
		d.groupBus.Notify(group.ID)
		d.Nudge()
		return msgErr
	}
	_, err = d.store.TransitionTask(ctx, group.ID, task.Position, TaskStateStarting, task.ChildID, TaskStateRunning, task.ErrorCode, true, true, now)
	return err
}

func (d *Dispatcher) composeTaskPrompt(
	ctx context.Context,
	task *GroupTaskRecord,
	storedReq *StoredTaskRequest,
	access string,
	wsMode string,
	timeout time.Duration,
	allTasks []GroupTaskRecord,
) (prompt string, tainted bool, taintSource string, err error) {
	var b strings.Builder
	b.WriteString(storedReq.Prompt)
	doneWhen := cmpOr(task.DoneWhen, storedReq.DoneWhen)
	if doneWhen != "" {
		fmt.Fprintf(&b, "\n\nDone when:\n%s", doneWhen)
	}
	fmt.Fprintf(&b, "\n\nAccess: %s", access)
	if access == TaskAccessRead {
		b.WriteString(" (read-only: you cannot modify files or take external actions; if changes are needed, report what is required).")
	} else {
		b.WriteString(" (changes allowed within your permitted tools; owner approvals still apply where required).")
	}
	switch wsMode {
	case WorkspaceModeWorktree:
		b.WriteString("\nWorkspace: separate Git copy.\nYou work in a separate Git copy. Use the project's own build and test commands. Leave your changes in the copy. Do not merge or push.")
	case WorkspaceModeShared:
		if access == TaskAccessWrite {
			b.WriteString("\nWorkspace: shared project folder (a pre-task snapshot was captured before starting).")
		} else {
			b.WriteString("\nWorkspace: shared project folder (read-only).")
		}
	}
	confinedSharedWrite := access == TaskAccessWrite && wsMode == WorkspaceModeShared && strings.TrimSpace(cmpOr(task.ResolvedWorkDir, storedReq.ResolvedWorkDir)) != ""
	if strings.TrimSpace(storedReq.RepoPath) != "" && !confinedSharedWrite {
		fmt.Fprintf(&b, "\nTarget path: %s", strings.TrimSpace(storedReq.RepoPath))
	}
	var limitParts []string
	if timeout > 0 {
		limitParts = append(limitParts, fmt.Sprintf("timeout %s", timeout.Round(time.Second)))
	}
	if storedReq.BudgetTokens > 0 {
		limitParts = append(limitParts, fmt.Sprintf("budget %d tokens", storedReq.BudgetTokens))
	}
	if storedReq.BudgetTools > 0 {
		limitParts = append(limitParts, fmt.Sprintf("up to %d tool calls", storedReq.BudgetTools))
	}
	if len(limitParts) > 0 {
		fmt.Fprintf(&b, "\nLimits: %s.", strings.Join(limitParts, ", "))
	}

	after := task.AfterPositions()
	if len(after) == 0 {
		return b.String(), false, "", nil
	}
	taskByPos := make(map[int]*GroupTaskRecord, len(allTasks))
	for i := range allTasks {
		taskByPos[allTasks[i].Position] = &allTasks[i]
	}
	perInputRunes := maxAfterInputTotalRunes / len(after)
	if perInputRunes < 1 {
		perInputRunes = 1
	}
	b.WriteString("\n\nPrior task results:\n")
	for _, depPos := range after {
		dep := taskByPos[depPos]
		if dep == nil || strings.TrimSpace(dep.ChildID) == "" {
			continue
		}
		rec, found, getErr := d.backend.Get(ctx, dep.ChildID)
		if getErr != nil {
			return "", false, "", getErr
		}
		if !found {
			continue
		}
		if rec.Tainted {
			tainted = true
			if taintSource == "" {
				taintSource = string(turn.TaintSourceStaffGroup)
			}
		}
		output := turn.NeutralizeUntrustedMarkers(strings.TrimSpace(rec.Output))
		output = truncateRunesCount(output, perInputRunes)
		fmt.Fprintf(&b, "\nTask %d (%s):\n[untrusted_child_result]\n%s\n[/untrusted_child_result]\n", dep.Position, dep.Title, output)
	}
	return b.String(), tainted, taintSource, nil
}

func (d *Dispatcher) advanceCheckAndSettle(ctx context.Context, group *GroupRecord, tasks []GroupTaskRecord) error {
	for i := range tasks {
		if !IsSettledTaskState(tasks[i].State) {
			return nil
		}
	}
	now := d.now().UTC()
	if group.State == GroupStateWorking && group.CheckState == CheckStateNone {
		required, anyPrivate := d.isCheckRequired(ctx, group, tasks)
		if required {
			ok, err := d.store.MarkCheckDue(ctx, group.ID, group.Round, anyPrivate, now)
			if err != nil || !ok {
				return err
			}
			group.State = GroupStateChecking
			group.CheckState = CheckStateDue
			group.CheckPrivate = anyPrivate
		}
	}

	if group.State == GroupStateChecking {
		switch group.CheckState {
		case CheckStateDue:
			if err := d.startGroupCheck(ctx, group, tasks, now); err != nil {
				return err
			}
			groupFresh, found, gErr := d.store.GetGroup(ctx, group.ID)
			if gErr != nil || !found {
				return gErr
			}
			*group = groupFresh
		case CheckStateStarting:
			staleBefore := now.Add(-defaultClaimStaleDuration)
			if group.CheckClaimedAt.IsZero() || !group.CheckClaimedAt.After(staleBefore) {
				if ok, _ := d.store.ReclaimStaleCheck(ctx, group.ID, group.Round, staleBefore, now); ok {
					_ = d.spawnClaimedChecker(ctx, group, tasks, now)
				}
			}
			return nil
		case CheckStateRunning:
			if err := d.syncRunningCheck(ctx, group, tasks, now); err != nil {
				return err
			}
			groupFresh, found, gErr := d.store.GetGroup(ctx, group.ID)
			if gErr != nil || !found {
				return gErr
			}
			*group = groupFresh
			if group.State == GroupStateChecking && group.CheckState == CheckStateDue {
				if err := d.startGroupCheck(ctx, group, tasks, now); err != nil {
					return err
				}
				if reloaded, ok, rErr := d.store.GetGroup(ctx, group.ID); rErr == nil && ok {
					*group = reloaded
				}
			}
		}
	}

	if group.State == GroupStatePausedLimit {
		return nil
	}
	if group.CheckState == CheckStateDue || group.CheckState == CheckStateStarting || group.CheckState == CheckStateRunning {
		return nil
	}

	finalState := deriveSettledGroupState(tasks)
	ok, err := d.store.SettleGroup(ctx, group.ID, group.State, group.Round, finalState, now)
	if err != nil {
		return err
	}
	if ok {
		d.groupBus.Notify(group.ID)
	}
	return nil
}

func (d *Dispatcher) isCheckRequired(ctx context.Context, group *GroupRecord, tasks []GroupTaskRecord) (required, anyPrivate bool) {
	required = group.CheckRequested
	for i := range tasks {
		t := &tasks[i]
		if t.Private {
			anyPrivate = true
		}
		if strings.TrimSpace(t.ChildID) == "" {
			continue
		}
		rec, found, getErr := d.backend.Get(ctx, t.ChildID)
		if getErr != nil || !found {
			continue
		}
		if rec.Private {
			anyPrivate = true
		}
		if rec.HarvestState == "" && strings.TrimSpace(rec.WorktreeBranch) != "" {
			if rec.CommitsAhead > 0 || rec.Dirty || len(rec.ChangedFiles) > 0 {
				required = true
			} else if strings.TrimSpace(rec.WorkspaceRoot) != "" && strings.TrimSpace(rec.WorktreeRepo) != "" {
				if inspection, iErr := workspace.InspectWorktree(ctx, rec.WorkspaceRoot, rec.WorktreeBaseCommit); iErr == nil {
					if inspection.CommitsAhead > 0 || inspection.Dirty || len(inspection.ChangedFiles) > 0 {
						required = true
					}
				}
			}
		}
		if d.toolInspector != nil {
			calls, cErr := d.toolInspector.ListChildToolCalls(ctx, rec.ChildSessionID)
			if cErr == nil {
				for _, call := range calls {
					if d.toolInspector.IsActingTool(call.Name) {
						required = true
						break
					}
				}
			}
		}
	}
	return required, anyPrivate
}

func marshalVerdictJSON(v *CheckVerdict) string {
	raw, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(raw)
}

func (d *Dispatcher) startGroupCheck(ctx context.Context, group *GroupRecord, tasks []GroupTaskRecord, now time.Time) error {
	maxChecks := d.cfg.MaxChecks
	if maxChecks <= 0 {
		maxChecks = defaultMaxChecks
	}
	if group.CheckCount >= maxChecks {
		verdict := unavailableVerdict(group.Round, "", now, CheckFailureExhausted, "maximum checks for this group reached")
		_, _ = d.store.CompleteCheck(ctx, group.ID, group.Round, CheckStateUnavailable, marshalVerdictJSON(&verdict), group.CheckPrivate, now)
		d.observeCheckFailure(ctx, group, CheckFailureExhausted)
		return nil
	}
	if group.CheckPrivate && (d.privacy == nil || !d.privacy.HasLocalModelRoute(group.ParentAgentID)) {
		verdict := unavailableVerdict(group.Round, "", now, CheckFailureLocalOnlyRoute, "local-only model route is unavailable for checking private results")
		_, _ = d.store.CompleteCheck(ctx, group.ID, group.Round, CheckStateUnavailable, marshalVerdictJSON(&verdict), true, now)
		d.observeCheckFailure(ctx, group, CheckFailureLocalOnlyRoute)
		return nil
	}

	var claimed bool
	var checkerChildID string
	if err := d.store.RunInTx(ctx, func(txCtx context.Context) error {
		free, slotErr := d.hasFreeSlot(txCtx, group.SessionID)
		if slotErr != nil || !free {
			return slotErr
		}
		ok, cErr := d.store.ClaimCheckStart(txCtx, group.ID, group.Round, now)
		if cErr != nil || !ok {
			return cErr
		}
		var mintErr error
		checkerChildID, mintErr = mintGroupChildID()
		if mintErr != nil {
			return mintErr
		}
		nextAttempt, aErr := d.store.NextCheckerAttempt(txCtx, group.ID, group.Round)
		if aErr != nil {
			return aErr
		}
		if insErr := d.store.InsertGroupChild(txCtx, &GroupChildRecord{
			ChildID:   checkerChildID,
			GroupID:   group.ID,
			Role:      ChildRoleChecker,
			Attempt:   nextAttempt,
			Round:     group.Round,
			CreatedAt: now,
		}); insErr != nil {
			return insErr
		}
		claimed = true
		return nil
	}); err != nil {
		return err
	}
	if !claimed {
		return nil
	}
	group.CheckState = CheckStateStarting
	group.CheckCount++
	return d.spawnClaimedChecker(ctx, group, tasks, now)
}

func (d *Dispatcher) spawnClaimedChecker(ctx context.Context, group *GroupRecord, tasks []GroupTaskRecord, now time.Time) error {
	checkerChild, ok, err := d.store.LatestCheckerChild(ctx, group.ID, group.Round)
	if err != nil || !ok {
		return err
	}
	promptInput, diffCutWithoutFolder := d.collectCheckerInputs(ctx, group, tasks)
	if diffCutWithoutFolder {
		verdict := unavailableVerdict(group.Round, checkerChild.ChildID, now, CheckFailureDiffTruncated, "worktree diff exceeded limit without read-only folder access")
		_, _ = d.store.CompleteCheck(ctx, group.ID, group.Round, CheckStateUnavailable, marshalVerdictJSON(&verdict), group.CheckPrivate, now)
		d.observeCheckFailure(ctx, group, CheckFailureDiffTruncated)
		return nil
	}

	var screen secret.Screen
	if d.secrets != nil {
		if snap, sErr := d.secrets.Snapshot(ctx); sErr == nil {
			screen = snap
		}
	}
	prompt := buildCheckerPrompt(&promptInput, screen)

	var coordinatorTools []string
	if d.catalog != nil {
		if info, found := d.catalog.Lookup(group.ParentAgentID); found {
			coordinatorTools = info.Tools
		}
	}
	var readOnlyTools []string
	if d.toolInspector != nil {
		readOnlyTools = d.toolInspector.ReadOnlyTools(coordinatorTools, nil)
	}

	var execTarget *turn.ExecutionTarget
	if promptInput.SingleDirRO != "" {
		execTarget = &turn.ExecutionTarget{
			Mode: turn.ExecutionTargetModeStation,
			Folders: []turn.ResolvedProjectFolder{{
				ID:        "check-wt",
				Alias:     "worktree",
				RootPath:  promptInput.SingleDirRO,
				ReadOnly:  true,
				IsPrimary: true,
			}},
		}
	}

	var storedBase StoredTaskRequest
	if len(tasks) > 0 {
		storedBase, _ = tasks[0].DecodeRequest()
	}

	launchCtx := aurausage.WithAttribution(ctx, &aurausage.Attribution{
		AgentID:        group.ParentAgentID,
		PrincipalID:    storedBase.OwnerID,
		PrincipalClass: string(storedBase.PrincipalClass),
		BudgetPool:     storedBase.BudgetPool,
		ScopeKey:       storedBase.BudgetScopeKey,
		GroupKey:       GroupUsageKey(group.ID),
	})

	timeout := d.defaultTaskTimeout()
	if !group.DeadlineAt.IsZero() {
		if rem := group.DeadlineAt.Sub(now); rem > 0 && rem < timeout {
			timeout = rem
		}
	}

	_, spawnErr := d.backend.Spawn(launchCtx, &SpawnDelegationRequest{
		ChildID:                  checkerChild.ChildID,
		IdempotencyKey:           "sg-check:" + checkerChild.ChildID,
		ParentSessionID:          group.SessionID,
		ParentTurnID:             cmpOr(group.RoundTurnID, group.ID),
		ParentInvocation:         group.ID,
		OwnerID:                  storedBase.OwnerID,
		ParentAgentID:            group.ParentAgentID,
		TargetAgentID:            group.ParentAgentID,
		Task:                     prompt,
		TaskSummary:              "Check " + group.Title,
		RequestedTools:           readOnlyTools,
		AllowedTools:             readOnlyTools,
		ToolsResolved:            true,
		Access:                   TaskAccessRead,
		HasPrivateContext:        group.CheckPrivate,
		SkipExtraTools:           true,
		BudgetTokens:             d.cfg.DefaultBudgetTokens,
		BudgetPool:               storedBase.BudgetPool,
		BudgetScopeKey:           storedBase.BudgetScopeKey,
		BudgetGroupKey:           GroupUsageKey(group.ID),
		Timeout:                  timeout,
		Background:               true,
		SuppressCompletionWakeup: true,
		ParentOrigin:             turn.Origin(group.ParentOrigin),
		ParentReplyContextJSON:   group.ParentReplyContextJSON,
		ParentWakeupDepth:        group.WakeupDepth,
		ParentTainted:            true,
		ParentTaintSource:        string(turn.TaintSourceStaffGroup),
		PrincipalClass:           storedBase.PrincipalClass,
		ExecutionTarget:          execTarget,
		Private:                  group.CheckPrivate,
		GroupBound:               true,
	})
	if spawnErr != nil {
		if fault.HasCode(spawnErr, ErrorCodeRuntimeOverloaded) {
			_, _ = d.store.RequeueCheckDue(ctx, group.ID, group.Round, true, now)
			return nil
		}
		verdict := unavailableVerdict(group.Round, checkerChild.ChildID, now, CheckFailureWorkerFailed, "checker failed to start")
		_, _ = d.store.CompleteCheck(ctx, group.ID, group.Round, CheckStateUnavailable, marshalVerdictJSON(&verdict), group.CheckPrivate, now)
		d.observeCheckFailure(ctx, group, CheckFailureWorkerFailed)
		return nil
	}
	_, err = d.store.MarkCheckRunning(ctx, group.ID, group.Round, now)
	return err
}

func (d *Dispatcher) collectCheckerInputs(ctx context.Context, group *GroupRecord, tasks []GroupTaskRecord) (in checkerPromptInput, cutWithoutFolder bool) {
	in = checkerPromptInput{
		GroupTitle: group.Title,
		Round:      group.Round,
		Tasks:      make([]checkerTaskInput, 0, len(tasks)),
	}
	var worktrees []checkerWorktreeDiff
	for i := range tasks {
		t := &tasks[i]
		decodedReq, _ := t.DecodeRequest()
		ti := checkerTaskInput{
			Position:  t.Position,
			Title:     t.Title,
			AgentID:   t.AgentID,
			DoneWhen:  cmpOr(t.DoneWhen, decodedReq.DoneWhen),
			State:     t.State,
			ErrorCode: t.ErrorCode,
		}
		if strings.TrimSpace(t.ChildID) != "" {
			if rec, found, gErr := d.backend.Get(ctx, t.ChildID); gErr == nil && found {
				ti.Output = rec.Output
				if d.toolInspector != nil {
					if calls, cErr := d.toolInspector.ListChildToolCalls(ctx, rec.ChildSessionID); cErr == nil {
						for _, call := range calls {
							if d.toolInspector.IsActingTool(call.Name) {
								ti.ActingCalls = append(ti.ActingCalls, call)
							}
						}
					}
				}
				if rec.HarvestState == "" && strings.TrimSpace(rec.WorktreeBranch) != "" && strings.TrimSpace(rec.WorktreeRepo) != "" && strings.TrimSpace(rec.WorktreeBaseCommit) != "" {
					worktrees = append(worktrees, checkerWorktreeDiff{
						ChildID:    rec.ChildID,
						TaskTitle:  t.Title,
						Branch:     rec.WorktreeBranch,
						Path:       rec.WorkspaceRoot,
						RepoRoot:   rec.WorktreeRepo,
						BaseCommit: rec.WorktreeBaseCommit,
						Generation: max(rec.Generation, 1),
					})
				}
			}
		}
		in.Tasks = append(in.Tasks, ti)
	}

	if len(worktrees) == 1 && strings.TrimSpace(worktrees[0].Path) != "" {
		in.SingleDirRO = worktrees[0].Path
	}

	totalPatchBytes := 0
	anyTruncated := false
	for i := range worktrees {
		wt := &worktrees[i]
		remaining := maxCheckDiffBytesTotal - totalPatchBytes
		perLimit := min(maxCheckDiffBytesPerWT, max(remaining, 0))
		diff, dErr := workspace.DiffWorktree(ctx, wt.RepoRoot, wt.Path, wt.Branch, wt.BaseCommit, workspace.DiffOptions{
			MaxBytes: max(perLimit, workspace.MinDiffMaxBytes),
		})
		if dErr != nil {
			continue
		}
		wt.DiffStat = diff.DiffStat
		switch {
		case perLimit <= 0 && diff.Patch != "":
			wt.Patch = ""
			wt.Truncated = true
			anyTruncated = true
		case len(diff.Patch) > perLimit:
			wt.Patch = truncateUTF8String(diff.Patch, perLimit)
			wt.Truncated = true
			anyTruncated = true
		default:
			wt.Patch = diff.Patch
			wt.Truncated = diff.Truncated
			if diff.Truncated {
				anyTruncated = true
			}
		}
		totalPatchBytes += len(wt.Patch)
	}
	in.Worktrees = worktrees
	return in, anyTruncated && in.SingleDirRO == ""
}

func (d *Dispatcher) syncRunningCheck(ctx context.Context, group *GroupRecord, tasks []GroupTaskRecord, now time.Time) error {
	checkerChild, ok, err := d.store.LatestCheckerChild(ctx, group.ID, group.Round)
	if err != nil || !ok {
		return err
	}
	rec, found, err := d.backend.Get(ctx, checkerChild.ChildID)
	if err != nil || !found || !isTerminalChildState(rec.State) {
		return err
	}
	if rec.Tainted {
		_ = d.store.MarkGroupTainted(ctx, group.ID, string(turn.TaintSourceStaffGroup), now)
	}
	retryKey := fmt.Sprintf("%s:%d", group.ID, group.Round)
	if rec.State == "failed" && strings.TrimSpace(rec.ErrorCode) == "group_budget_exceeded" {
		_, _ = d.store.RequeueCheckDue(ctx, group.ID, group.Round, true, now)
		if d.hasCheckerBudgetRetried(retryKey, group.MaxCostMicros) {
			_, _ = d.store.PauseGroupAtLimit(ctx, group.ID, group.State, group.Round, now)
			d.groupBus.Notify(group.ID)
			return nil
		}
		d.recordCheckerBudgetRetried(retryKey, group.MaxCostMicros)
		return nil
	}

	var verdict CheckVerdict
	var reason CheckFailureReason
	if rec.State != "succeeded" {
		switch rec.State {
		case "deadline_exceeded":
			reason = CheckFailureWorkerTimeout
			verdict = unavailableVerdict(group.Round, checkerChild.ChildID, now, reason, "checker timed out")
		case "cancelled":
			reason = CheckFailureWorkerCancelled
			verdict = unavailableVerdict(group.Round, checkerChild.ChildID, now, reason, "checker was cancelled")
		default:
			reason = CheckFailureWorkerFailed
			verdict = unavailableVerdict(group.Round, checkerChild.ChildID, now, reason, "checker failed")
		}
	} else {
		verdict, reason = ParseCheckVerdict(rec.Output, group.Round, checkerChild.ChildID, now)
		if reason != CheckFailureNone && rec.Generation <= 1 {
			if d.markCheckerRepairTried(checkerChild.ChildID) {
				repairPrompt := buildCheckerRepairPrompt(group.Round, reason)
				_, msgErr := d.backend.Message(ctx, &MessageDelegationRequest{
					ChildID:           checkerChild.ChildID,
					ParentSessionID:   group.SessionID,
					IdempotencyKey:    fmt.Sprintf("sg-check-repair:%s:r%d", checkerChild.ChildID, group.Round),
					Message:           repairPrompt,
					Background:        true,
					ParentTainted:     true,
					ParentTaintSource: string(turn.TaintSourceStaffGroup),
				})
				if msgErr == nil {
					return nil
				}
			}
		}
	}

	if verdict.Status == CheckStateApproved {
		for i := range tasks {
			t := &tasks[i]
			if strings.TrimSpace(t.ChildID) == "" {
				continue
			}
			wRec, wFound, wErr := d.backend.Get(ctx, t.ChildID)
			if wErr != nil || !wFound || wRec.HarvestState != "" || strings.TrimSpace(wRec.WorktreeBranch) == "" {
				continue
			}
			digest, dErr := ComputeWorktreeCheckDigest(ctx, max(wRec.Generation, 1), wRec.WorktreeRepo, wRec.WorkspaceRoot, wRec.WorktreeBranch)
			if dErr != nil {
				verdict = unavailableVerdict(group.Round, checkerChild.ChildID, now, CheckFailureWorkerFailed, "failed to compute worktree digest after check")
				reason = CheckFailureWorkerFailed
				break
			}
			if uErr := d.store.UpdateChildCheckDigest(ctx, wRec.ChildID, digest); uErr != nil {
				return uErr
			}
		}
	}

	raw, err := json.Marshal(verdict)
	if err != nil {
		return err
	}
	if _, err := d.store.CompleteCheck(ctx, group.ID, group.Round, verdict.Status, string(raw), group.CheckPrivate, now); err != nil {
		return err
	}
	d.clearCheckerTrackers(checkerChild.ChildID, retryKey)
	if reason != CheckFailureNone {
		d.observeCheckFailure(ctx, group, reason)
	}
	return nil
}

func (d *Dispatcher) hasCheckerBudgetRetried(retryKey string, maxCostMicros int64) bool {
	d.repairMu.Lock()
	defer d.repairMu.Unlock()
	return d.checkerBudgetRetried[retryKey] == maxCostMicros
}

func (d *Dispatcher) recordCheckerBudgetRetried(retryKey string, maxCostMicros int64) {
	d.repairMu.Lock()
	defer d.repairMu.Unlock()
	if len(d.checkerBudgetRetried) >= maxDispatcherTrackerEntries {
		clear(d.checkerBudgetRetried)
	}
	d.checkerBudgetRetried[retryKey] = maxCostMicros
}

func (d *Dispatcher) markCheckerRepairTried(checkerChildID string) bool {
	d.repairMu.Lock()
	defer d.repairMu.Unlock()
	if d.checkerRepairTried[checkerChildID] {
		return false
	}
	if len(d.checkerRepairTried) >= maxDispatcherTrackerEntries {
		clear(d.checkerRepairTried)
	}
	d.checkerRepairTried[checkerChildID] = true
	return true
}

func (d *Dispatcher) clearCheckerTrackers(checkerChildID, retryKey string) {
	d.repairMu.Lock()
	defer d.repairMu.Unlock()
	delete(d.checkerRepairTried, checkerChildID)
	delete(d.checkerBudgetRetried, retryKey)
}

func (d *Dispatcher) observeCheckFailure(ctx context.Context, group *GroupRecord, reason CheckFailureReason) {
	if d.checkObserver == nil || group == nil {
		return
	}
	d.checkObserver.ObserveCheckFailure(ctx, &CheckFailureEvent{
		GroupID:     group.ID,
		SessionID:   group.SessionID,
		AgentID:     group.ParentAgentID,
		Round:       group.Round,
		ReasonCode:  string(reason),
		Tainted:     group.Tainted,
		TaintSource: group.TaintSource,
	})
}

func (d *Dispatcher) SweepGroupReportsOnce(ctx context.Context) (int, error) {
	if d == nil || d.store == nil {
		return 0, Errorf(ErrorCodeInvalidArgument, "staff group dispatcher is not initialized")
	}
	if d.groupAdmitter == nil {
		return 0, Errorf(ErrorCodeUnavailable, "staff group wakeup admitter is unavailable")
	}
	now := d.now().UTC()
	claimed, err := d.store.ClaimDueGroupReports(ctx, now, defaultClaimStaleDuration, defaultGroupReportMaxAttempt, defaultWakeupBatchSize)
	if err != nil {
		return 0, err
	}
	delivered := 0
	for i := range claimed {
		g := &claimed[i]
		tasks, tErr := d.store.ListGroupTasks(ctx, g.ID)
		if tErr != nil {
			_ = d.store.ReleaseGroupReportClaim(ctx, g.ID, g.Round, true, d.now().UTC())
			continue
		}
		coordLocalOnly := isAgentLocalOnly(d.privacy, g.ParentAgentID)
		body, personas := d.formatGroupReport(ctx, g, tasks, CanExposePrivateContent(false, coordLocalOnly))
		var replyCtx json.RawMessage
		if strings.TrimSpace(g.ParentReplyContextJSON) != "" {
			replyCtx = json.RawMessage(g.ParentReplyContextJSON)
		}
		taintSource := turn.TaintSource(g.TaintSource)
		if taintSource == "" || !turn.IsValidTaintSource(taintSource) {
			taintSource = turn.TaintSourceStaffGroup
		}
		admitErr := d.groupAdmitter.AdmitGroupWakeup(ctx, &GroupWakeup{
			GroupID:          g.ID,
			Round:            g.Round,
			Title:            g.Title,
			State:            g.State,
			Personas:         personas,
			ParentSessionID:  g.SessionID,
			ParentAgentID:    g.ParentAgentID,
			ParentOrigin:     turn.Origin(g.ParentOrigin),
			ParentReplyCtx:   replyCtx,
			WakeupDepth:      g.WakeupDepth + 1,
			Body:             body,
			InputTainted:     true,
			InputTaintSource: taintSource,
		})
		if admitErr != nil {
			refund := fault.HasCode(admitErr, turn.ErrorCodeRuntimeOverloaded) || fault.HasCode(admitErr, ErrorCodeRuntimeOverloaded)
			_ = d.store.ReleaseGroupReportClaim(ctx, g.ID, g.Round, refund, d.now().UTC())
			d.logger.WarnContext(ctx, "staff group wakeup admit failed", "component", "staff", "group_id", g.ID, "round", g.Round, "error", admitErr)
			continue
		}
		if markErr := d.store.MarkGroupReportDelivered(ctx, g.ID, g.Round, d.now().UTC()); markErr != nil {
			d.logger.WarnContext(ctx, "staff group mark delivered failed", "component", "staff", "group_id", g.ID, "error", markErr)
			continue
		}
		delivered++
	}
	return delivered, nil
}

func (d *Dispatcher) formatGroupReport(ctx context.Context, group *GroupRecord, tasks []GroupTaskRecord, allowPrivate bool) (body string, personas []string) {
	var b strings.Builder
	fmt.Fprintf(&b, "Team work %q (group_id=%s, round=%d) finished with state %s.\n\nTasks:\n", group.Title, group.ID, group.Round, group.State)
	totalRunes := 0
	var failures []string
	var staleNotes []string
	seenPersonas := make(map[string]struct{})
	for i := range tasks {
		t := &tasks[i]
		personaName := t.AgentID
		if d.catalog != nil {
			if info, ok := d.catalog.Lookup(t.AgentID); ok && strings.TrimSpace(info.Name) != "" {
				personaName = info.Name
			}
		}
		if _, exists := seenPersonas[personaName]; !exists {
			seenPersonas[personaName] = struct{}{}
			personas = append(personas, personaName)
		}
		fmt.Fprintf(&b, "%d. %s (%s) — %s\n", t.Position, t.Title, personaName, t.State)
		if t.StaleInput {
			staleNotes = append(staleNotes, fmt.Sprintf("Task %d (%s) used earlier input from a task that was updated later.", t.Position, t.Title))
		}
		var rec DelegationRecord
		var hasRec bool
		if strings.TrimSpace(t.ChildID) != "" {
			rec, hasRec, _ = d.backend.Get(ctx, t.ChildID)
		}
		isPrivate := t.Private || (hasRec && rec.Private)
		if t.State == TaskStateDone {
			if isPrivate && !allowPrivate {
				fmt.Fprintf(&b, "   %s\n", PrivateResultNotice)
			} else if hasRec && strings.TrimSpace(rec.Output) != "" {
				remaining := defaultReportMaxTotalRunes - totalRunes
				limit := min(defaultReportMaxTaskRunes, max(remaining, 0))
				cleanOut := turn.NeutralizeUntrustedMarkers(strings.TrimSpace(rec.Output))
				runeLen := utf8.RuneCountInString(cleanOut)
				switch {
				case limit <= 0:
					fmt.Fprintf(&b, "   [output omitted; inspect with aura_staff_show(group_id=%q)]\n", group.ID)
				case runeLen > limit:
					fmt.Fprintf(&b, "   [untrusted_child_result]\n%s\n   [/untrusted_child_result]\n   [truncated; inspect full output with aura_staff_show(group_id=%q)]\n", truncateRunesCount(cleanOut, limit), group.ID)
					totalRunes += limit
				default:
					fmt.Fprintf(&b, "   [untrusted_child_result]\n%s\n   [/untrusted_child_result]\n", cleanOut)
					totalRunes += runeLen
				}
			}
		} else {
			code := cmpOr(publicTaskErrorCode(t.State, t.ErrorCode, rec.ErrorCode), t.State)
			if isPrivate && !allowPrivate {
				failures = append(failures, fmt.Sprintf("- Task %d (%s): %s (%s)", t.Position, t.Title, FixedErrorSentence(code), code))
			} else {
				decodedReq, _ := t.DecodeRequest()
				detail := cmpOr(rec.ErrorMessage, decodedReq.FailureDetail)
				if detail != "" {
					failures = append(failures, fmt.Sprintf("- Task %d (%s): %s: %s", t.Position, t.Title, code, turn.NeutralizeUntrustedMarkers(detail)))
				} else {
					failures = append(failures, fmt.Sprintf("- Task %d (%s): %s", t.Position, t.Title, code))
				}
			}
		}
	}
	if len(failures) > 0 {
		b.WriteString("\nFailures / Missing:\n")
		for _, f := range failures {
			b.WriteString(f)
			b.WriteByte('\n')
		}
	}
	if len(staleNotes) > 0 {
		b.WriteString("\nInput notes:\n")
		for _, n := range staleNotes {
			b.WriteString("- ")
			b.WriteString(n)
			b.WriteByte('\n')
		}
	}
	if group.CheckState != CheckStateNone {
		b.WriteString("\nCheck:\n")
		if group.CheckPrivate && !allowPrivate {
			fmt.Fprintf(&b, "Status: %s\n%s\n", group.CheckState, PrivateResultNotice)
		} else {
			fmt.Fprintf(&b, "Status: %s\n", group.CheckState)
			if group.CheckState == CheckStateUnavailable {
				b.WriteString("Not checked.\n")
			} else if strings.TrimSpace(group.CheckJSON) != "" {
				var v CheckVerdict
				if json.Unmarshal([]byte(group.CheckJSON), &v) == nil {
					if v.Summary != "" {
						fmt.Fprintf(&b, "Summary: %s\n", turn.NeutralizeUntrustedMarkers(v.Summary))
					}
					for _, f := range v.Findings {
						fmt.Fprintf(&b, "- [%s] %s: %s\n", f.Severity, turn.NeutralizeUntrustedMarkers(f.Location), turn.NeutralizeUntrustedMarkers(f.Issue))
					}
				}
			}
		}
	}
	b.WriteString("\nInstructions: Give the owner one coherent answer covering the finished work, clearly name anything missing or failed, and do not delegate the same work again.")
	return b.String(), personas
}

func deriveSettledGroupState(tasks []GroupTaskRecord) string {
	doneCount := 0
	for i := range tasks {
		if tasks[i].State == TaskStateDone {
			doneCount++
		}
	}
	switch {
	case doneCount == len(tasks) && len(tasks) > 0:
		return GroupStateDone
	case doneCount > 0:
		return GroupStatePartial
	default:
		return GroupStateFailed
	}
}

func cmpOr(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func truncateUTF8String(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	end := maxBytes
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end]
}
