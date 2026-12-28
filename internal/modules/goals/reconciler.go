package goals

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
	auratools "github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/usage"
)

const (
	handoffBatchLimit = 50
)

type HaltGate interface {
	IsHalted(ctx context.Context, ownerID string) (bool, error)
}

type ReconcilerDeps struct {
	Service  *Service
	Planner  Planner
	HaltGate HaltGate
	Now      func() time.Time
	Logger   *slog.Logger
}

type Reconciler struct {
	service     *Service
	planner     Planner
	haltGate    HaltGate
	now         func() time.Time
	logger      *slog.Logger
	inFlightMu  sync.Mutex
	inFlight    map[string]bool
	inFlightAll bool
}

var _ CheckRunner = (*Reconciler)(nil)

func NewReconciler(deps *ReconcilerDeps) (*Reconciler, error) {
	if deps == nil || deps.Service == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "goals reconciler requires a service")
	}
	now := deps.Now
	if now == nil {
		now = deps.Service.now
	}
	logger := deps.Logger
	if logger == nil {
		logger = deps.Service.logger
	}
	return &Reconciler{
		service:  deps.Service,
		planner:  deps.Planner,
		haltGate: deps.HaltGate,
		now:      now,
		logger:   logger,
		inFlight: map[string]bool{},
	}, nil
}

func (r *Reconciler) Run(ctx context.Context) {
	if r == nil || r.service == nil {
		return
	}
	cfg := r.service.Config()
	if !cfg.Enabled {
		<-ctx.Done()
		return
	}
	interval := time.Duration(cfg.CheckInterval)
	if interval <= 0 {
		interval = time.Duration(Default().CheckInterval)
	}
	if _, err := r.Tick(ctx); err != nil && ctx.Err() == nil {
		r.logger.WarnContext(ctx, "goals reconciler initial tick failed", "component", "goals", "error", err)
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if _, err := r.Tick(ctx); err != nil && ctx.Err() == nil {
				r.logger.WarnContext(ctx, "goals reconciler tick failed", "component", "goals", "error", err)
			}
		}
	}
}

func (r *Reconciler) Tick(ctx context.Context) (*CheckOutcome, error) {
	return r.RunCheck(ctx, "", false)
}

func (r *Reconciler) RunCheck(ctx context.Context, goalID string, deterministicOnly bool) (*CheckOutcome, error) {
	if r == nil || r.service == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "goals reconciler is not configured")
	}
	if r.haltGate != nil {
		if halted, err := r.haltGate.IsHalted(ctx, principal.OwnerID); err != nil || halted {
			return &CheckOutcome{GoalID: strings.TrimSpace(goalID)}, nil
		}
	}
	targetID := strings.TrimSpace(goalID)
	if !r.acquireInFlight(targetID) {
		return &CheckOutcome{GoalID: targetID}, nil
	}
	defer r.releaseInFlight(targetID)

	now := r.now()
	outcome := &CheckOutcome{GoalID: targetID}

	if r.service.triggers != nil {
		evaluated, err := r.service.triggers.EvaluateGoalTriggers(ctx, now)
		if err != nil {
			r.logger.WarnContext(ctx, "evaluate goal triggers failed", "component", "goals", "error", err)
		} else {
			outcome.EvaluatedTriggers = evaluated
		}
	}

	if cleaned, cerr := r.sweepOrphanedTerminalRuns(ctx, targetID, now); cerr != nil {
		r.logger.WarnContext(ctx, "sweep orphaned terminal runs failed", "component", "goals", "error", cerr)
	} else {
		outcome.ReconciledRuns += cleaned
	}

	targetGoals, err := r.loadTargetGoals(ctx, targetID)
	if err != nil {
		return nil, err
	}
	outcome.CheckedGoals = len(targetGoals)

	for i := range targetGoals {
		if ctx.Err() != nil {
			return outcome, ctx.Err()
		}
		g := &targetGoals[i]
		reconciled, transitions, rerr := r.reconcileGoalRuns(ctx, g, now)
		outcome.ReconciledRuns += reconciled
		outcome.TransitionsApplied += transitions
		if rerr != nil {
			r.logger.WarnContext(ctx, "reconcile goal runs failed", "component", "goals", "goal_id", g.ID, "error", rerr)
		}
	}

	if r.service.triggers != nil {
		processed, replanned, transitions, herr := r.processPendingHandoffs(ctx, targetID, deterministicOnly, now)
		outcome.ProcessedHandoffs += processed
		outcome.ReplannedGoals += replanned
		outcome.TransitionsApplied += transitions
		if herr != nil {
			r.logger.WarnContext(ctx, "process goal handoffs failed", "component", "goals", "error", herr)
		}
	}

	targetGoals, err = r.loadTargetGoals(ctx, targetID)
	if err != nil {
		return nil, err
	}
	for i := range targetGoals {
		if ctx.Err() != nil {
			return outcome, ctx.Err()
		}
		g := &targetGoals[i]
		transitions, replanned := r.sweepGoal(ctx, g, deterministicOnly, now)
		outcome.TransitionsApplied += transitions
		outcome.ReplannedGoals += replanned
	}

	reminded, remErr := r.sweepPendingApprovalReminders(ctx, targetID, now)
	if remErr != nil {
		r.logger.WarnContext(ctx, "sweep pending approval reminders failed", "component", "goals", "error", remErr)
	}
	outcome.TransitionsApplied += reminded

	conflictTransitions, confErr := r.sweepCrossGoalConflicts(ctx, targetID, now)
	if confErr != nil {
		r.logger.WarnContext(ctx, "sweep cross-goal conflicts failed", "component", "goals", "error", confErr)
	}
	outcome.TransitionsApplied += conflictTransitions

	return outcome, nil
}

func (r *Reconciler) OnWorkflowCompleted(ctx context.Context, workflowRunID, wfStatus, summary, errorCode string, tainted bool) error {
	if r == nil || r.service == nil {
		return errorf(ErrorCodeInvalidArgument, "goals reconciler is not initialized")
	}
	if strings.TrimSpace(workflowRunID) == "" {
		return nil
	}
	now := r.now()
	run, found, err := r.service.store.GetGoalRunByWorkflowRunID(ctx, strings.TrimSpace(workflowRunID))
	if err != nil || !found {
		return err
	}
	mapped := mapWorkflowTerminalStatus(wfStatus)
	if mapped == "" {
		return nil
	}
	if run.Status == RunSucceeded || run.Status == RunFailed || run.Status == RunCancelled {
		return nil
	}

	var notifyReq *NotifyRequest

	if err := sqlite.RunInTx(ctx, r.service.store.DB(), func(txCtx context.Context) error {
		curRun, ok, rerr := r.service.store.GetGoalRunByWorkflowRunID(txCtx, run.WorkflowRunID)
		if rerr != nil || !ok {
			return rerr
		}
		if curRun.Status == RunSucceeded || curRun.Status == RunFailed || curRun.Status == RunCancelled {
			return nil
		}
		if err := r.service.store.UpdateGoalRunStatus(txCtx, curRun.ID, mapped, errorCode, summary, tainted, now); err != nil {
			return err
		}
		goal, gerr := r.service.store.GetGoal(txCtx, curRun.GoalID)
		if gerr != nil {
			return gerr
		}
		if IsTerminalStatus(goal.Status) {
			return nil
		}
		if tainted && !goal.TaintedExternal {
			if err := r.service.store.MarkGoalTainted(txCtx, goal.ID, now); err != nil {
				return err
			}
			goal.TaintedExternal = true
		}

		evKind := EventRunFailed
		switch mapped {
		case RunSucceeded:
			evKind = EventRunSucceeded
		case RunCancelled:
			evKind = EventRunCancelled
		}
		evSummary := fmt.Sprintf("Workflow slot %q %s", curRun.SlotName, mapped)
		if trimmed := strings.TrimSpace(summary); trimmed != "" {
			evSummary += ": " + truncateRunes(trimmed, 240)
		} else if strings.TrimSpace(errorCode) != "" {
			evSummary += " (" + strings.TrimSpace(errorCode) + ")"
		}
		if err := r.service.store.RecordEvent(txCtx, &GoalEvent{
			GoalID:    goal.ID,
			Kind:      evKind,
			Summary:   evSummary,
			Tainted:   tainted || curRun.Tainted,
			CreatedAt: now,
		}); err != nil {
			return err
		}

		if isBudgetErrorCode(errorCode) {
			reason := "budget exhausted (" + strings.TrimSpace(errorCode) + ")"
			req, perr := r.pauseGoalTx(txCtx, goal, StatusPausedBudget, reason, EventBudgetPaused, now)
			if perr != nil {
				return perr
			}
			notifyReq = req
			return nil
		}

		if mapped == RunSucceeded &&
			curRun.PlanRevision == goal.ActivePlanRevision &&
			(goal.Status == StatusActive || goal.Status == StatusWatching) {
			if err := r.markSlotStepDoneTx(txCtx, goal, curRun.SlotName, summary, now); err != nil {
				return err
			}
			runs, lerr := r.service.store.ListGoalRuns(txCtx, goal.ID)
			if lerr != nil {
				return lerr
			}
			triggers, terr := r.service.store.ListGoalTriggers(txCtx, goal.ID)
			if terr != nil {
				return terr
			}
			_, hasPending, perr := r.service.store.PendingApprovalPlan(txCtx, goal.ID)
			if perr != nil {
				return perr
			}
			if !hasPending && allPlanRunsSucceeded(runs, goal.ActivePlanRevision) && countOpenTriggers(triggers) == 0 {
				doneReason := cmp.Or(strings.TrimSpace(summary), "all planned workflows completed")
				if _, cerr := r.service.TerminateGoal(txCtx, goal.ID, StatusCompleted, doneReason); cerr != nil {
					return cerr
				}
				notifyReq = &NotifyRequest{
					IdempotencyKey: fmt.Sprintf("goal:%s:completed:%d", goal.ID, goal.ActivePlanRevision),
					Priority:       "info",
					Title:          "Goal completed: " + goal.Title,
					Body:           doneReason,
					Tainted:        goal.TaintedExternal || tainted,
					GoalID:         goal.ID,
					SessionID:      goal.OriginSessionID,
					Outcome:        StatusCompleted,
				}
			}
		}
		return nil
	}); err != nil {
		return err
	}

	if notifyReq != nil {
		r.sendNotification(ctx, notifyReq)
	}
	return nil
}

func (r *Reconciler) sweepOrphanedTerminalRuns(ctx context.Context, goalIDFilter string, now time.Time) (int, error) {
	orphans, err := r.service.store.ListOpenRunsForTerminalGoals(ctx)
	if err != nil {
		return 0, err
	}
	cleaned := 0
	for i := range orphans {
		or := &orphans[i]
		if goalIDFilter != "" && or.GoalID != goalIDFilter {
			continue
		}
		if r.service.workflows != nil && or.WorkflowRunID != "" {
			if cerr := r.service.workflows.CancelWorkflowRun(ctx, or.WorkflowRunID); cerr != nil {
				r.logger.WarnContext(ctx, "cancel orphaned terminal goal workflow run failed", "component", "goals", "goal_id", or.GoalID, "workflow_run_id", or.WorkflowRunID, "error", cerr)
			}
		}
		if err := r.service.store.UpdateGoalRunStatus(ctx, or.ID, RunCancelled, "", "cleaned up after goal termination", or.Tainted, now); err != nil {
			return cleaned, err
		}
		cleaned++
	}
	return cleaned, nil
}

func (r *Reconciler) loadTargetGoals(ctx context.Context, goalID string) ([]Goal, error) {
	if goalID != "" {
		g, err := r.service.store.GetGoal(ctx, goalID)
		if err != nil {
			return nil, err
		}
		if IsTerminalStatus(g.Status) {
			return nil, nil
		}
		return []Goal{*g}, nil
	}
	return r.service.store.ListNonTerminalGoals(ctx, principal.OwnerID)
}

func (r *Reconciler) reconcileGoalRuns(ctx context.Context, goal *Goal, now time.Time) (reconciled, transitions int, err error) {
	if r.service.workflows == nil {
		return 0, 0, nil
	}
	runs, err := r.service.store.ListGoalRuns(ctx, goal.ID)
	if err != nil {
		return 0, 0, err
	}
	for i := range runs {
		gr := &runs[i]
		if gr.Status != RunPending && gr.Status != RunRunning {
			continue
		}
		if gr.WorkflowRunID == "" {
			if (goal.Status == StatusActive || goal.Status == StatusWatching) && goal.ActiveEnvelopeID != "" {
				if err := r.relaunchPendingRun(ctx, goal, gr, now); err != nil {
					r.logger.WarnContext(ctx, "relaunch pending goal run failed", "component", "goals", "goal_id", goal.ID, "durable_key", gr.DurableKey, "error", err)
				} else {
					reconciled++
				}
			}
			continue
		}
		info, gerr := r.service.workflows.GetWorkflowRun(ctx, gr.WorkflowRunID)
		if gerr != nil {
			r.logger.WarnContext(ctx, "poll goal workflow run failed", "component", "goals", "goal_id", goal.ID, "workflow_run_id", gr.WorkflowRunID, "error", gerr)
			continue
		}
		if mapWorkflowTerminalStatus(info.Status) == "" {
			if gr.Status == RunPending && strings.EqualFold(info.Status, "running") {
				if uerr := r.service.store.UpdateGoalRunStatus(ctx, gr.ID, RunRunning, "", "", info.Tainted, now); uerr == nil {
					reconciled++
				}
			}
			continue
		}
		if cerr := r.OnWorkflowCompleted(ctx, gr.WorkflowRunID, info.Status, info.Summary, info.ErrorCode, info.Tainted); cerr != nil {
			r.logger.WarnContext(ctx, "apply polled workflow completion failed", "component", "goals", "goal_id", goal.ID, "workflow_run_id", gr.WorkflowRunID, "error", cerr)
			continue
		}
		reconciled++
		transitions++
	}
	return reconciled, transitions, nil
}

func (r *Reconciler) relaunchPendingRun(ctx context.Context, goal *Goal, gr *GoalRun, now time.Time) error {
	return sqlite.RunInTx(ctx, r.service.store.DB(), func(txCtx context.Context) error {
		curGoal, err := r.service.store.GetGoal(txCtx, goal.ID)
		if err != nil {
			return err
		}
		if (curGoal.Status != StatusActive && curGoal.Status != StatusWatching) || curGoal.ActiveEnvelopeID == "" {
			return nil
		}
		runs, err := r.service.store.ListGoalRuns(txCtx, curGoal.ID)
		if err != nil {
			return err
		}
		var target *GoalRun
		for i := range runs {
			if runs[i].ID == gr.ID {
				target = &runs[i]
				break
			}
		}
		if target == nil || target.Status != RunPending || target.WorkflowRunID != "" {
			return nil
		}
		plan, err := r.service.store.GetPlan(txCtx, curGoal.ID, target.PlanRevision)
		if err != nil {
			return err
		}
		env, err := r.service.store.GetEnvelope(txCtx, curGoal.ActiveEnvelopeID)
		if err != nil {
			return err
		}
		if !env.ActiveAt(now) {
			return nil
		}
		var specRef *WorkflowSpecRef
		for i := range plan.Workflows {
			if plan.Workflows[i].SlotName == target.SlotName {
				specRef = &plan.Workflows[i]
				break
			}
		}
		if specRef == nil {
			return nil
		}
		runID, defID, err := r.service.workflows.LaunchGoalWorkflow(txCtx, &GoalWorkflowLaunch{
			GoalID:          curGoal.ID,
			PlanRevision:    target.PlanRevision,
			SlotName:        target.SlotName,
			DurableKey:      target.DurableKey,
			AgentID:         curGoal.AgentID,
			SessionID:       curGoal.OriginSessionID,
			Reply:           curGoal.Reply,
			Tainted:         curGoal.TaintedExternal || plan.TaintedSource,
			Objective:       cmp.Or(strings.TrimSpace(specRef.Objective), curGoal.Intent),
			SpecJSON:        specRef.SpecJSON,
			ToolConstraints: env.ToToolRestriction(),
		})
		if err != nil {
			return err
		}
		target.WorkflowRunID = runID
		target.WorkflowDefID = defID
		target.Status = RunRunning
		target.UpdatedAt = now
		return r.service.store.UpsertGoalRun(txCtx, target)
	})
}

func (r *Reconciler) processPendingHandoffs(ctx context.Context, goalIDFilter string, deterministicOnly bool, now time.Time) (processed, replanned, transitions int, err error) {
	events, err := r.service.triggers.ListPendingGoalHandoffs(ctx, handoffBatchLimit)
	if err != nil {
		return 0, 0, 0, err
	}
	for i := range events {
		if ctx.Err() != nil {
			return processed, replanned, transitions, ctx.Err()
		}
		ev := &events[i]
		gid, ok := parseGoalIDFromConsumerRef(ev.ConsumerRef)
		if !ok {
			continue
		}
		if goalIDFilter != "" && gid != goalIDFilter {
			continue
		}
		goal, gerr := r.service.store.GetGoal(ctx, gid)
		if gerr != nil {
			if fault.HasCode(gerr, ErrorCodeGoalNotFound) {
				_ = r.service.triggers.AckGoalHandoff(ctx, ev.ID, now)
				processed++
			}
			continue
		}
		if IsTerminalStatus(goal.Status) {
			if aerr := r.service.triggers.AckGoalHandoff(ctx, ev.ID, now); aerr == nil {
				processed++
			}
			continue
		}
		switch goal.Status {
		case StatusPaused, StatusPausedBudget, StatusPausedDependency, StatusWaitingAnswer:
			continue
		}

		var decision *PlanDecision
		var budgetPauseReason string
		expectStatus := goal.Status
		expectPlanRev := goal.ActivePlanRevision

		if !deterministicOnly && r.planner != nil && (goal.Status == StatusActive || goal.Status == StatusWatching) {
			planReq, perr := r.buildPlanNextRequest(ctx, goal, ev, "watcher condition fired", ev.Untrusted || goal.TaintedExternal)
			if perr != nil {
				r.logger.WarnContext(ctx, "build plan request for handoff failed", "component", "goals", "goal_id", goal.ID, "error", perr)
				continue
			}
			dec, derr := r.planner.PlanNext(ctx, planReq)
			if derr != nil {
				if isBudgetExceededError(derr) {
					budgetPauseReason = derr.Error()
				} else {
					r.logger.WarnContext(ctx, "planner failed for handoff", "component", "goals", "goal_id", goal.ID, "handoff_id", ev.ID, "error", derr)
					continue
				}
			} else {
				decision = dec
			}
		}

		var notifyReq *NotifyRequest
		var applyErr error
		if budgetPauseReason != "" {
			if err := sqlite.RunInTx(ctx, r.service.store.DB(), func(txCtx context.Context) error {
				if err := r.recordTriggerFiredTx(txCtx, goal.ID, ev, now); err != nil {
					return err
				}
				curGoal, gerr := r.service.store.GetGoal(txCtx, goal.ID)
				if gerr != nil {
					return gerr
				}
				if curGoal.Status == expectStatus && curGoal.ActivePlanRevision == expectPlanRev {
					req, perr := r.pauseGoalTx(txCtx, curGoal, StatusPausedBudget, budgetPauseReason, EventBudgetPaused, now)
					if perr != nil {
						return perr
					}
					notifyReq = req
				}
				return r.service.triggers.AckGoalHandoff(txCtx, ev.ID, now)
			}); err != nil {
				applyErr = err
			} else {
				processed++
				transitions++
			}
		} else {
			appliedTransition, appliedReplan, nreq, aerr := r.commitHandoffAndDecision(ctx, goal.ID, expectStatus, expectPlanRev, ev, decision, now)
			if aerr != nil {
				applyErr = aerr
			} else {
				processed++
				if appliedTransition {
					transitions++
				}
				if appliedReplan {
					replanned++
				}
				notifyReq = nreq
			}
		}
		if applyErr != nil {
			r.logger.WarnContext(ctx, "commit handoff decision failed", "component", "goals", "goal_id", goal.ID, "handoff_id", ev.ID, "error", applyErr)
			continue
		}
		if notifyReq != nil {
			r.sendNotification(ctx, notifyReq)
		}
	}
	return processed, replanned, transitions, nil
}

func (r *Reconciler) commitHandoffAndDecision(
	ctx context.Context,
	goalID, expectStatus string,
	expectPlanRev int,
	ev *TriggerHandoffEvent,
	decision *PlanDecision,
	now time.Time,
) (transitionApplied, replanApplied bool, notify *NotifyRequest, err error) {
	if decision != nil && decision.Action == PlanActionReplan && decision.Plan != nil {
		planIn := *decision.Plan
		planIn.GoalID = goalID
		planIn.TaintedSource = planIn.TaintedSource || ev.Untrusted
		planIn.RequireCAS = true
		planIn.ExpectStatus = expectStatus
		planIn.ExpectPlanRevision = expectPlanRev

		var planRes *PlanGoalResult
		txErr := sqlite.RunInTx(ctx, r.service.store.DB(), func(txCtx context.Context) error {
			if err := r.recordTriggerFiredTx(txCtx, goalID, ev, now); err != nil {
				return err
			}
			res, perr := r.service.PlanGoal(txCtx, internalOwnerCaller(goalID), &planIn)
			if perr != nil {
				return perr
			}
			if aerr := r.service.triggers.AckGoalHandoff(txCtx, ev.ID, now); aerr != nil {
				return aerr
			}
			planRes = res
			return nil
		})
		if txErr != nil {
			if fault.HasCode(txErr, ErrorCodeGoalConflict) ||
				fault.HasCode(txErr, ErrorCodeGoalInvalid) ||
				fault.HasCode(txErr, ErrorCodeEnvelopeForbidden) ||
				fault.HasCode(txErr, ErrorCodeBudgetInvalid) {
				ackErr := sqlite.RunInTx(ctx, r.service.store.DB(), func(txCtx context.Context) error {
					if err := r.recordTriggerFiredTx(txCtx, goalID, ev, now); err != nil {
						return err
					}
					if !fault.HasCode(txErr, ErrorCodeGoalConflict) {
						if err := r.service.store.RecordEvent(txCtx, &GoalEvent{
							GoalID:    goalID,
							Kind:      EventEdited,
							Summary:   "Rejected replan from watcher handoff: " + truncateRunes(txErr.Error(), 240),
							Tainted:   ev.Untrusted,
							CreatedAt: now,
						}); err != nil {
							return err
						}
					}
					return r.service.triggers.AckGoalHandoff(txCtx, ev.ID, now)
				})
				if ackErr != nil {
					return false, false, nil, ackErr
				}
				return false, false, nil, nil
			}
			return false, false, nil, txErr
		}
		if planRes != nil && planRes.NeedsApproval {
			notify = approvalNeededNotice(planRes.Goal, planRes.Plan)
		}
		return true, true, notify, nil
	}

	err = sqlite.RunInTx(ctx, r.service.store.DB(), func(txCtx context.Context) error {
		if err := r.recordTriggerFiredTx(txCtx, goalID, ev, now); err != nil {
			return err
		}
		if decision != nil {
			if len(decision.StepUpdates) > 0 {
				if curGoal, gerr := r.service.store.GetGoal(txCtx, goalID); gerr == nil && !IsTerminalStatus(curGoal.Status) {
					if serr := r.applyStepUpdatesTx(txCtx, curGoal, decision.StepUpdates, ev.TriggerID, now); serr != nil {
						return serr
					}
				}
			}
			switch decision.Action {
			case PlanActionNoop:
				noopSummary := cmp.Or(strings.TrimSpace(decision.Summary), "Checked, nothing new")
				if err := r.service.store.RecordEvent(txCtx, &GoalEvent{
					GoalID:    goalID,
					Kind:      EventCheckNoop,
					Summary:   noopSummary,
					Tainted:   ev.Untrusted,
					CreatedAt: now,
				}); err != nil {
					return err
				}
			case PlanActionAsk:
				curGoal, gerr := r.service.store.GetGoal(txCtx, goalID)
				if gerr != nil {
					return gerr
				}
				if curGoal.Status == expectStatus && curGoal.ActivePlanRevision == expectPlanRev && decision.Ask != nil {
					asked, aerr := r.applyAskDecisionTx(txCtx, curGoal, decision.Ask, ev.Untrusted, now)
					if aerr != nil {
						return aerr
					}
					if asked {
						transitionApplied = true
					}
				}
			case PlanActionComplete:
				curGoal, gerr := r.service.store.GetGoal(txCtx, goalID)
				if gerr != nil {
					return gerr
				}
				if curGoal.Status == expectStatus && curGoal.ActivePlanRevision == expectPlanRev {
					summary := cmp.Or(decision.Summary, "goal completed after watcher trigger")
					if _, terr := r.service.TerminateGoal(txCtx, goalID, StatusCompleted, summary); terr != nil {
						return terr
					}
					transitionApplied = true
					notify = &NotifyRequest{
						IdempotencyKey: fmt.Sprintf("goal:%s:completed:%d", goalID, expectPlanRev),
						Priority:       "info",
						Title:          "Goal completed: " + curGoal.Title,
						Body:           summary,
						Tainted:        curGoal.TaintedExternal || ev.Untrusted,
						GoalID:         curGoal.ID,
						SessionID:      curGoal.OriginSessionID,
						Outcome:        StatusCompleted,
					}
				}
			case PlanActionFail:
				curGoal, gerr := r.service.store.GetGoal(txCtx, goalID)
				if gerr != nil {
					return gerr
				}
				if curGoal.Status == expectStatus && curGoal.ActivePlanRevision == expectPlanRev {
					reason := cmp.Or(decision.Reason, decision.Summary, "goal failed after watcher trigger")
					if _, terr := r.service.TerminateGoal(txCtx, goalID, StatusFailed, reason); terr != nil {
						return terr
					}
					transitionApplied = true
					notify = &NotifyRequest{
						IdempotencyKey: fmt.Sprintf("goal:%s:failed:%d", goalID, expectPlanRev),
						Priority:       "warning",
						Title:          "Goal failed: " + curGoal.Title,
						Body:           reason,
						Tainted:        curGoal.TaintedExternal || ev.Untrusted,
						GoalID:         curGoal.ID,
						SessionID:      curGoal.OriginSessionID,
						Outcome:        StatusFailed,
					}
				}
			}
		}
		return r.service.triggers.AckGoalHandoff(txCtx, ev.ID, now)
	})
	return transitionApplied, replanApplied, notify, err
}

func (r *Reconciler) recordTriggerFiredTx(txCtx context.Context, goalID string, ev *TriggerHandoffEvent, now time.Time) error {
	if ev.Untrusted {
		if err := r.service.store.MarkGoalTainted(txCtx, goalID, now); err != nil {
			return err
		}
	}
	if strings.EqualFold(strings.TrimSpace(ev.TriggerState), TriggerFired) {
		if err := r.service.store.UpdateGoalTriggerStateByProactiveID(txCtx, ev.TriggerID, TriggerFired, now); err != nil {
			return err
		}
	}
	return r.service.store.RecordEvent(txCtx, &GoalEvent{
		GoalID:     goalID,
		Kind:       EventTriggerFired,
		Summary:    fmt.Sprintf("Watcher trigger %s fired (#%d)", ev.TriggerID, ev.FireCount),
		DetailJSON: ev.Payload,
		Tainted:    ev.Untrusted,
		CreatedAt:  now,
	})
}

func (r *Reconciler) sweepGoal(ctx context.Context, goal *Goal, deterministicOnly bool, now time.Time) (transitions, replanned int) {
	if !goal.DeadlineAt.IsZero() && !now.Before(goal.DeadlineAt) {
		ok, err := r.terminateGoalCAS(ctx, goal.ID, goal.Status, goal.ActivePlanRevision, StatusExpired, "goal deadline reached")
		if err != nil {
			r.logger.WarnContext(ctx, "expire goal failed", "component", "goals", "goal_id", goal.ID, "error", err)
			return 0, 0
		}
		if ok {
			r.sendNotification(ctx, &NotifyRequest{
				IdempotencyKey: "goal:" + goal.ID + ":expired",
				Priority:       "warning",
				Title:          "Goal expired: " + goal.Title,
				Body:           fmt.Sprintf("Goal %s reached its deadline (%s) and was closed. Active runs were cancelled, watchers deleted, and its budget cap disabled.", goal.ID, goal.DeadlineAt.UTC().Format(time.RFC3339)),
				Tainted:        goal.TaintedExternal,
			})
			return 1, 0
		}
		return 0, 0
	}

	if r.checkDeadlineAtRisk(ctx, goal, now) {
		transitions++
	}

	if goal.Status == StatusActive || goal.Status == StatusWatching || goal.Status == StatusWaitingAnswer || goal.Status == StatusPendingApproval {
		if paused, err := r.checkGoalDependencies(ctx, goal, now); err != nil {
			r.logger.WarnContext(ctx, "check goal dependencies failed", "component", "goals", "goal_id", goal.ID, "error", err)
		} else if paused {
			return transitions + 1, 0
		}
	}

	if goal.Status == StatusActive || goal.Status == StatusWatching || goal.Status == StatusWaitingAnswer {
		if paused, err := r.checkGoalBudget(ctx, goal, now); err != nil {
			r.logger.WarnContext(ctx, "check goal budget failed", "component", "goals", "goal_id", goal.ID, "error", err)
		} else if paused {
			return transitions + 1, 0
		}
	}

	if goal.Status == StatusActive && goal.ActivePlanRevision > 0 {
		if completed := r.maybeCompleteGoal(ctx, goal); completed {
			return transitions + 1, 0
		}
	}

	if !deterministicOnly && r.planner != nil && goal.Status == StatusActive && goal.ActivePlanRevision > 0 {
		didTransition, didReplan := r.maybeReplanAfterFailure(ctx, goal, now)
		if didTransition {
			transitions++
		}
		if didReplan {
			replanned++
		}
	}

	if !deterministicOnly && r.planner != nil && (goal.Status == StatusActive || goal.Status == StatusWatching) && goal.ActivePlanRevision > 0 {
		didTransition, didReplan := r.maybeEvaluateAnsweredQuestion(ctx, goal, now)
		if didTransition {
			transitions++
		}
		if didReplan {
			replanned++
		}
	}

	return transitions, replanned
}

func (r *Reconciler) checkDeadlineAtRisk(ctx context.Context, goal *Goal, now time.Time) bool {
	if goal.DeadlineAt.IsZero() || !goal.DeadlineRiskAlertedAt.IsZero() {
		return false
	}
	cfg := r.service.Config()
	remaining := goal.DeadlineAt.Sub(now)
	total := goal.DeadlineAt.Sub(goal.CreatedAt)
	ratioRisk := total > 0 && float64(remaining) <= cfg.DeadlineRiskRatio*float64(total)
	leadRisk := goal.LeadTimeSeconds > 0 && now.Add(time.Duration(goal.LeadTimeSeconds)*time.Second).After(goal.DeadlineAt)
	if !ratioRisk && !leadRisk {
		return false
	}
	var marked bool
	if err := sqlite.RunInTx(ctx, r.service.store.DB(), func(txCtx context.Context) error {
		ok, err := r.service.store.MarkDeadlineRiskAlertedCAS(txCtx, goal.ID, now)
		if err != nil || !ok {
			return err
		}
		marked = true
		return r.service.store.RecordEvent(txCtx, &GoalEvent{
			GoalID:    goal.ID,
			Kind:      EventDeadlineAtRisk,
			Summary:   fmt.Sprintf("Goal deadline at risk (%s remaining before %s)", remaining.Round(time.Minute), goal.DeadlineAt.UTC().Format(time.RFC3339)),
			CreatedAt: now,
		})
	}); err != nil {
		r.logger.WarnContext(ctx, "mark deadline risk alerted failed", "component", "goals", "goal_id", goal.ID, "error", err)
		return false
	}
	if marked {
		r.sendNotification(ctx, &NotifyRequest{
			IdempotencyKey: "goal:" + goal.ID + ":deadline_risk:" + goal.DeadlineAt.UTC().Format(time.RFC3339),
			Priority:       "warning",
			Title:          "Goal deadline at risk: " + goal.Title,
			Body:           fmt.Sprintf("Goal %s has %s remaining before %s. Options: extend deadline (`goals edit`), pause (`goals pause`), or cancel (`goals cancel`).", goal.ID, remaining.Round(time.Minute), goal.DeadlineAt.UTC().Format(time.RFC3339)),
			Tainted:        goal.TaintedExternal,
		})
	}
	return marked
}

func (r *Reconciler) checkGoalDependencies(ctx context.Context, goal *Goal, now time.Time) (bool, error) {
	if r.service.dependencies == nil || len(goal.RequiredDependencies) == 0 {
		return false, nil
	}
	for _, dep := range goal.RequiredDependencies {
		st, err := r.service.dependencies.CheckDependency(ctx, dep)
		if err == nil && st.Healthy {
			continue
		}
		reason := strings.TrimSpace(st.Reason)
		if reason == "" && err != nil {
			reason = err.Error()
		}
		if reason == "" {
			reason = "unavailable"
		}
		fullReason := fmt.Sprintf("required dependency %s is unhealthy: %s", dep, reason)
		var notifyReq *NotifyRequest
		paused := false
		if txErr := sqlite.RunInTx(ctx, r.service.store.DB(), func(txCtx context.Context) error {
			req, perr := r.pauseGoalTx(txCtx, goal, StatusPausedDependency, fullReason, EventDependencyPaused, now)
			if perr != nil {
				return perr
			}
			notifyReq = req
			paused = req != nil
			return nil
		}); txErr != nil {
			return false, txErr
		}
		if notifyReq != nil {
			r.sendNotification(ctx, notifyReq)
		}
		return paused, nil
	}
	return false, nil
}

func (r *Reconciler) checkGoalBudget(ctx context.Context, goal *Goal, now time.Time) (bool, error) {
	if r.service.budget == nil || goal.ActiveEnvelopeID == "" {
		return false, nil
	}
	var exhaustedReason string
	if st, err := r.service.budget.ScopeStatus(ctx, ScopeKeyForGoal(goal.ID)); err != nil {
		return false, err
	} else if st != nil {
		if rem := st.RemainingMicros(); rem != nil && *rem <= 0 {
			exhaustedReason = fmt.Sprintf("goal scope budget exhausted (%s / %s)", formatUSD(st.UsedMicros()), formatUSD(st.CapMicros))
		}
	}
	if exhaustedReason == "" {
		if poolSt, err := r.service.budget.PoolStatus(ctx, usage.PoolProactive); err != nil {
			return false, err
		} else if poolSt != nil {
			if rem := poolSt.DayRemainingMicros(); rem != nil && *rem <= 0 {
				exhaustedReason = "proactive daily budget pool exhausted"
			} else if rem := poolSt.MonthRemainingMicros(); rem != nil && *rem <= 0 {
				exhaustedReason = "proactive monthly budget pool exhausted"
			}
		}
	}
	if exhaustedReason == "" {
		return false, nil
	}
	var notifyReq *NotifyRequest
	paused := false
	if err := sqlite.RunInTx(ctx, r.service.store.DB(), func(txCtx context.Context) error {
		req, perr := r.pauseGoalTx(txCtx, goal, StatusPausedBudget, exhaustedReason, EventBudgetPaused, now)
		if perr != nil {
			return perr
		}
		notifyReq = req
		paused = req != nil
		return nil
	}); err != nil {
		return false, err
	}
	if notifyReq != nil {
		r.sendNotification(ctx, notifyReq)
	}
	return paused, nil
}

func (r *Reconciler) maybeReplanAfterFailure(ctx context.Context, goal *Goal, now time.Time) (transitionApplied, replanApplied bool) {
	runs, err := r.service.store.ListGoalRuns(ctx, goal.ID)
	if err != nil {
		return false, false
	}
	hasFailed := false
	for i := range runs {
		if runs[i].PlanRevision != goal.ActivePlanRevision {
			continue
		}
		if runs[i].Status == RunPending || runs[i].Status == RunRunning {
			return false, false
		}
		if runs[i].Status == RunFailed && !isBudgetErrorCode(runs[i].ErrorCode) {
			hasFailed = true
		}
	}
	if !hasFailed {
		return false, false
	}
	if _, hasPending, perr := r.service.store.PendingApprovalPlan(ctx, goal.ID); perr != nil || hasPending {
		return false, false
	}
	planReq, err := r.buildPlanNextRequest(ctx, goal, nil, "workflow run failed; evaluate recovery plan", goal.TaintedExternal)
	if err != nil {
		return false, false
	}
	expectStatus := goal.Status
	expectPlanRev := goal.ActivePlanRevision
	decision, err := r.planner.PlanNext(ctx, planReq)
	if err != nil {
		if isBudgetExceededError(err) {
			var notifyReq *NotifyRequest
			if txErr := sqlite.RunInTx(ctx, r.service.store.DB(), func(txCtx context.Context) error {
				curGoal, gerr := r.service.store.GetGoal(txCtx, goal.ID)
				if gerr != nil || curGoal.Status != expectStatus || curGoal.ActivePlanRevision != expectPlanRev {
					return gerr
				}
				req, perr := r.pauseGoalTx(txCtx, curGoal, StatusPausedBudget, err.Error(), EventBudgetPaused, now)
				if perr != nil {
					return perr
				}
				notifyReq = req
				return nil
			}); txErr == nil && notifyReq != nil {
				r.sendNotification(ctx, notifyReq)
				return true, false
			}
		} else {
			r.logger.WarnContext(ctx, "replan after workflow failure failed", "component", "goals", "goal_id", goal.ID, "error", err)
		}
		return false, false
	}
	switch decision.Action {
	case PlanActionNoop:
		_ = sqlite.RunInTx(ctx, r.service.store.DB(), func(txCtx context.Context) error {
			if len(decision.StepUpdates) > 0 {
				if serr := r.applyStepUpdatesTx(txCtx, goal, decision.StepUpdates, "", now); serr != nil {
					return serr
				}
			}
			return r.service.store.RecordEvent(txCtx, &GoalEvent{
				GoalID:    goal.ID,
				Kind:      EventCheckNoop,
				Summary:   cmp.Or(strings.TrimSpace(decision.Summary), "Checked, nothing new"),
				Tainted:   goal.TaintedExternal,
				CreatedAt: now,
			})
		})
		return false, false
	case PlanActionAsk:
		if decision.Ask == nil {
			return false, false
		}
		asked := false
		if txErr := sqlite.RunInTx(ctx, r.service.store.DB(), func(txCtx context.Context) error {
			curGoal, gerr := r.service.store.GetGoal(txCtx, goal.ID)
			if gerr != nil || curGoal.Status != expectStatus || curGoal.ActivePlanRevision != expectPlanRev {
				return gerr
			}
			if len(decision.StepUpdates) > 0 {
				if serr := r.applyStepUpdatesTx(txCtx, curGoal, decision.StepUpdates, "", now); serr != nil {
					return serr
				}
			}
			var aerr error
			asked, aerr = r.applyAskDecisionTx(txCtx, curGoal, decision.Ask, goal.TaintedExternal, now)
			return aerr
		}); txErr == nil && asked {
			return true, false
		}
		return false, false
	case PlanActionReplan:
		if decision.Plan == nil {
			return false, false
		}
		planIn := *decision.Plan
		planIn.GoalID = goal.ID
		planIn.TaintedSource = planIn.TaintedSource || goal.TaintedExternal
		planIn.RequireCAS = true
		planIn.ExpectStatus = expectStatus
		planIn.ExpectPlanRevision = expectPlanRev
		res, perr := r.service.PlanGoal(ctx, internalOwnerCaller(goal.ID), &planIn)
		if perr != nil {
			if !fault.HasCode(perr, ErrorCodeGoalConflict) {
				r.logger.WarnContext(ctx, "apply recovery replan failed", "component", "goals", "goal_id", goal.ID, "error", perr)
			}
			return false, false
		}
		if res.NeedsApproval {
			r.sendNotification(ctx, approvalNeededNotice(res.Goal, res.Plan))
		}
		return true, true
	case PlanActionComplete:
		summary := cmp.Or(decision.Summary, "goal completed")
		if ok, cerr := r.terminateGoalCAS(ctx, goal.ID, expectStatus, expectPlanRev, StatusCompleted, summary); cerr == nil && ok {
			r.sendNotification(ctx, &NotifyRequest{
				IdempotencyKey: fmt.Sprintf("goal:%s:completed:%d", goal.ID, expectPlanRev),
				Priority:       "info",
				Title:          "Goal completed: " + goal.Title,
				Body:           summary,
				Tainted:        goal.TaintedExternal,
				GoalID:         goal.ID,
				SessionID:      goal.OriginSessionID,
				Outcome:        StatusCompleted,
			})
			return true, false
		}
	case PlanActionFail:
		reason := cmp.Or(decision.Reason, decision.Summary, "unrecoverable workflow failure")
		if ok, cerr := r.terminateGoalCAS(ctx, goal.ID, expectStatus, expectPlanRev, StatusFailed, reason); cerr == nil && ok {
			r.sendNotification(ctx, &NotifyRequest{
				IdempotencyKey: fmt.Sprintf("goal:%s:failed:%d", goal.ID, expectPlanRev),
				Priority:       "warning",
				Title:          "Goal failed: " + goal.Title,
				Body:           reason,
				Tainted:        goal.TaintedExternal,
				GoalID:         goal.ID,
				SessionID:      goal.OriginSessionID,
				Outcome:        StatusFailed,
			})
			return true, false
		}
	}
	return false, false
}

func (r *Reconciler) maybeEvaluateAnsweredQuestion(ctx context.Context, goal *Goal, now time.Time) (transitionApplied, replanApplied bool) {
	questions, err := r.service.store.ListQuestions(ctx, goal.ID)
	if err != nil || len(questions) == 0 {
		return false, false
	}
	var latestAnswered *GoalQuestion
	for i := range questions {
		q := &questions[i]
		if q.State != QuestionAnswered || q.AnsweredAt.IsZero() {
			continue
		}
		if latestAnswered == nil || q.AnsweredAt.After(latestAnswered.AnsweredAt) || (q.AnsweredAt.Equal(latestAnswered.AnsweredAt) && q.ID > latestAnswered.ID) {
			latestAnswered = q
		}
	}
	if latestAnswered == nil {
		return false, false
	}
	events, err := r.service.store.ListEvents(ctx, goal.ID, 32)
	if err != nil {
		return false, false
	}
	for i := range events {
		ev := &events[i]
		if len(ev.DetailJSON) > 0 && strings.Contains(string(ev.DetailJSON), latestAnswered.ID) && ev.Kind != EventQuestionAnswered {
			return false, false
		}
		if ev.CreatedAt.After(latestAnswered.AnsweredAt) {
			switch ev.Kind {
			case EventCheckNoop, EventQuestionAsked, EventAutoReplanned, EventPlanned, EventApproved, EventCompleted, EventFailed:
				return false, false
			}
		}
	}
	if _, hasPending, perr := r.service.store.PendingApprovalPlan(ctx, goal.ID); perr != nil || hasPending {
		return false, false
	}
	planReq, err := r.buildPlanNextRequest(ctx, goal, nil, "owner answered goal question", goal.TaintedExternal)
	if err != nil {
		return false, false
	}
	expectStatus := goal.Status
	expectPlanRev := goal.ActivePlanRevision
	decision, err := r.planner.PlanNext(ctx, planReq)
	if err != nil {
		if isBudgetExceededError(err) {
			var notifyReq *NotifyRequest
			if txErr := sqlite.RunInTx(ctx, r.service.store.DB(), func(txCtx context.Context) error {
				curGoal, gerr := r.service.store.GetGoal(txCtx, goal.ID)
				if gerr != nil || curGoal.Status != expectStatus || curGoal.ActivePlanRevision != expectPlanRev {
					return gerr
				}
				req, perr := r.pauseGoalTx(txCtx, curGoal, StatusPausedBudget, err.Error(), EventBudgetPaused, now)
				if perr != nil {
					return perr
				}
				notifyReq = req
				return nil
			}); txErr == nil && notifyReq != nil {
				r.sendNotification(ctx, notifyReq)
				return true, false
			}
		} else {
			r.logger.WarnContext(ctx, "evaluate answered goal question failed", "component", "goals", "goal_id", goal.ID, "error", err)
		}
		return false, false
	}
	switch decision.Action {
	case PlanActionNoop:
		detailRaw, merr := json.Marshal(struct {
			AnsweredQuestionID string `json:"answered_question_id"`
		}{AnsweredQuestionID: latestAnswered.ID})
		if merr != nil {
			detailRaw = json.RawMessage(`{}`)
		}
		_ = sqlite.RunInTx(ctx, r.service.store.DB(), func(txCtx context.Context) error {
			if len(decision.StepUpdates) > 0 {
				if serr := r.applyStepUpdatesTx(txCtx, goal, decision.StepUpdates, "", now); serr != nil {
					return serr
				}
			}
			return r.service.store.RecordEvent(txCtx, &GoalEvent{
				GoalID:     goal.ID,
				Kind:       EventCheckNoop,
				Summary:    cmp.Or(strings.TrimSpace(decision.Summary), "Checked after answer, nothing new"),
				DetailJSON: detailRaw,
				Tainted:    goal.TaintedExternal,
				CreatedAt:  now,
			})
		})
		return false, false
	case PlanActionAsk:
		if decision.Ask == nil {
			return false, false
		}
		asked := false
		if txErr := sqlite.RunInTx(ctx, r.service.store.DB(), func(txCtx context.Context) error {
			curGoal, gerr := r.service.store.GetGoal(txCtx, goal.ID)
			if gerr != nil || curGoal.Status != expectStatus || curGoal.ActivePlanRevision != expectPlanRev {
				return gerr
			}
			if len(decision.StepUpdates) > 0 {
				if serr := r.applyStepUpdatesTx(txCtx, curGoal, decision.StepUpdates, "", now); serr != nil {
					return serr
				}
			}
			var aerr error
			asked, aerr = r.applyAskDecisionTx(txCtx, curGoal, decision.Ask, goal.TaintedExternal, now)
			return aerr
		}); txErr == nil && asked {
			return true, false
		}
		return false, false
	case PlanActionReplan:
		if decision.Plan == nil {
			return false, false
		}
		planIn := *decision.Plan
		planIn.GoalID = goal.ID
		planIn.TaintedSource = planIn.TaintedSource || goal.TaintedExternal
		planIn.RequireCAS = true
		planIn.ExpectStatus = expectStatus
		planIn.ExpectPlanRevision = expectPlanRev
		res, perr := r.service.PlanGoal(ctx, internalOwnerCaller(goal.ID), &planIn)
		if perr != nil {
			if !fault.HasCode(perr, ErrorCodeGoalConflict) {
				r.logger.WarnContext(ctx, "apply post-answer replan failed", "component", "goals", "goal_id", goal.ID, "error", perr)
			}
			return false, false
		}
		if res.NeedsApproval {
			r.sendNotification(ctx, approvalNeededNotice(res.Goal, res.Plan))
		}
		return true, true
	case PlanActionComplete:
		summary := cmp.Or(decision.Summary, "goal completed")
		if ok, cerr := r.terminateGoalCAS(ctx, goal.ID, expectStatus, expectPlanRev, StatusCompleted, summary); cerr == nil && ok {
			r.sendNotification(ctx, &NotifyRequest{
				IdempotencyKey: fmt.Sprintf("goal:%s:completed:%d", goal.ID, expectPlanRev),
				Priority:       "info",
				Title:          "Goal completed: " + goal.Title,
				Body:           summary,
				Tainted:        goal.TaintedExternal,
				GoalID:         goal.ID,
				SessionID:      goal.OriginSessionID,
				Outcome:        StatusCompleted,
			})
			return true, false
		}
	case PlanActionFail:
		reason := cmp.Or(decision.Reason, decision.Summary, "goal cannot be reached")
		if ok, cerr := r.terminateGoalCAS(ctx, goal.ID, expectStatus, expectPlanRev, StatusFailed, reason); cerr == nil && ok {
			r.sendNotification(ctx, &NotifyRequest{
				IdempotencyKey: fmt.Sprintf("goal:%s:failed:%d", goal.ID, expectPlanRev),
				Priority:       "warning",
				Title:          "Goal failed: " + goal.Title,
				Body:           reason,
				Tainted:        goal.TaintedExternal,
				GoalID:         goal.ID,
				SessionID:      goal.OriginSessionID,
				Outcome:        StatusFailed,
			})
			return true, false
		}
	}
	return false, false
}

func (r *Reconciler) sweepPendingApprovalReminders(ctx context.Context, goalIDFilter string, now time.Time) (int, error) {
	cfg := r.service.Config()
	cutoff := now.Add(-time.Duration(cfg.ApprovalReminderAfter))
	plans, err := r.service.store.ListPlansAwaitingReminder(ctx, cutoff)
	if err != nil {
		return 0, err
	}
	reminded := 0
	for i := range plans {
		plan := &plans[i]
		if goalIDFilter != "" && plan.GoalID != goalIDFilter {
			continue
		}
		goal, gerr := r.service.store.GetGoal(ctx, plan.GoalID)
		if gerr != nil || IsTerminalStatus(goal.Status) {
			continue
		}
		var marked bool
		if err := sqlite.RunInTx(ctx, r.service.store.DB(), func(txCtx context.Context) error {
			ok, merr := r.service.store.MarkPlanRemindedCAS(txCtx, plan.ID, now)
			if merr != nil || !ok {
				return merr
			}
			marked = true
			return r.service.store.RecordEvent(txCtx, &GoalEvent{
				GoalID:    goal.ID,
				Kind:      EventApprovalReminded,
				Summary:   fmt.Sprintf("Sent approval reminder for plan revision %d", plan.Revision),
				Tainted:   plan.TaintedSource || goal.TaintedExternal,
				CreatedAt: now,
			})
		}); err != nil {
			r.logger.WarnContext(ctx, "mark approval reminder failed", "component", "goals", "goal_id", goal.ID, "error", err)
			continue
		}
		if marked {
			reminded++
			r.sendNotification(ctx, &NotifyRequest{
				IdempotencyKey: fmt.Sprintf("goal:%s:plan:%d:reminder", goal.ID, plan.Revision),
				Priority:       "info",
				Title:          "Reminder: goal plan awaiting approval — " + goal.Title,
				Body:           fmt.Sprintf("Plan rev %d for goal %s (digest %s) is still waiting for owner approval. Aura will not act until approved.", plan.Revision, goal.ID, plan.PlanDigest[:min(12, len(plan.PlanDigest))]),
				Tainted:        plan.TaintedSource || goal.TaintedExternal,
			})
		}
	}
	return reminded, nil
}

func (r *Reconciler) sweepCrossGoalConflicts(ctx context.Context, goalIDFilter string, now time.Time) (int, error) {
	allNonTerminal, err := r.service.store.ListNonTerminalGoals(ctx, principal.OwnerID)
	if err != nil {
		return 0, err
	}
	var activeGoals []Goal
	for i := range allNonTerminal {
		if allNonTerminal[i].Status == StatusActive || allNonTerminal[i].Status == StatusWatching {
			activeGoals = append(activeGoals, allNonTerminal[i])
		}
	}

	resourceHolders := make(map[string][]string)
	for i := range activeGoals {
		g := &activeGoals[i]
		for _, key := range g.ResourceKeys {
			norm := strings.ToLower(strings.TrimSpace(key))
			if norm != "" {
				resourceHolders[norm] = append(resourceHolders[norm], g.ID)
			}
		}
	}

	var budgetOverDaily, budgetOverMonthly string
	if r.service.budget != nil && len(activeGoals) >= 2 {
		poolSt, perr := r.service.budget.PoolStatus(ctx, usage.PoolProactive)
		if perr != nil {
			return 0, perr
		}
		if poolSt != nil {
			var totalRemaining int64
			for i := range activeGoals {
				g := &activeGoals[i]
				used := int64(0)
				if sc, serr := r.service.budget.ScopeStatus(ctx, ScopeKeyForGoal(g.ID)); serr == nil && sc != nil {
					used = sc.UsedMicros()
				}
				rem := max(g.BudgetMicros-used, int64(0))
				totalRemaining += rem
			}
			if rem := poolSt.DayRemainingMicros(); rem != nil {
				poolDailyRem := max(*rem, int64(0))
				if totalRemaining > poolDailyRem {
					budgetOverDaily = fmt.Sprintf("combined remaining goal budgets (%s) exceed remaining proactive daily pool cap (%s)", formatUSD(totalRemaining), formatUSD(poolDailyRem))
				}
			}
			if rem := poolSt.MonthRemainingMicros(); rem != nil {
				poolMonthlyRem := max(*rem, int64(0))
				if totalRemaining > poolMonthlyRem {
					budgetOverMonthly = fmt.Sprintf("combined remaining goal budgets (%s) exceed remaining proactive monthly pool cap (%s)", formatUSD(totalRemaining), formatUSD(poolMonthlyRem))
				}
			}
		}
	}

	transitions := 0
	for i := range activeGoals {
		g := &activeGoals[i]
		if goalIDFilter != "" && g.ID != goalIDFilter {
			continue
		}
		var reasons []string
		var conflictKeys []string
		for _, key := range g.ResourceKeys {
			norm := strings.ToLower(strings.TrimSpace(key))
			holders := resourceHolders[norm]
			if len(holders) >= 2 {
				var peers []string
				for _, h := range holders {
					if h != g.ID {
						peers = append(peers, h)
					}
				}
				slices.Sort(peers)
				reasons = append(reasons, fmt.Sprintf("resource %q overlaps with goal(s) %s", norm, strings.Join(peers, ", ")))
				conflictKeys = append(conflictKeys, "resource:"+norm+":"+strings.Join(peers, ","))
			}
		}
		if budgetOverDaily != "" {
			reasons = append(reasons, budgetOverDaily)
			conflictKeys = append(conflictKeys, "pool:proactive:daily_overcommit")
		}
		if budgetOverMonthly != "" {
			reasons = append(reasons, budgetOverMonthly)
			conflictKeys = append(conflictKeys, "pool:proactive:monthly_overcommit")
		}
		slices.Sort(reasons)
		reasons = slices.Compact(reasons)
		slices.Sort(conflictKeys)
		conflictKeys = slices.Compact(conflictKeys)

		nextDigest := ""
		if len(conflictKeys) > 0 {
			sum := sha256.Sum256([]byte(strings.Join(conflictKeys, "\x00")))
			nextDigest = hex.EncodeToString(sum[:])
		}
		if nextDigest == g.ConflictAlertedDigest {
			continue
		}
		if nextDigest == "" {
			if _, err := r.service.store.UpdateConflictAlertDigestCAS(ctx, g.ID, g.ConflictAlertedDigest, "", now); err != nil {
				return transitions, err
			}
			continue
		}
		var updated bool
		if err := sqlite.RunInTx(ctx, r.service.store.DB(), func(txCtx context.Context) error {
			ok, uerr := r.service.store.UpdateConflictAlertDigestCAS(txCtx, g.ID, g.ConflictAlertedDigest, nextDigest, now)
			if uerr != nil || !ok {
				return uerr
			}
			updated = true
			return r.service.store.RecordEvent(txCtx, &GoalEvent{
				GoalID:    g.ID,
				Kind:      EventConflictDetected,
				Summary:   strings.Join(reasons, "; "),
				CreatedAt: now,
			})
		}); err != nil {
			return transitions, err
		}
		if updated {
			transitions++
			r.sendNotification(ctx, &NotifyRequest{
				IdempotencyKey: fmt.Sprintf("goal:%s:conflict:%s", g.ID, nextDigest[:16]),
				Priority:       "warning",
				Title:          "Cross-goal conflict detected: " + g.Title,
				Body:           strings.Join(reasons, "\n"),
				Tainted:        g.TaintedExternal,
			})
		}
	}
	return transitions, nil
}

func (r *Reconciler) maybeCompleteGoal(ctx context.Context, goal *Goal) bool {
	runs, err := r.service.store.ListGoalRuns(ctx, goal.ID)
	if err != nil || !allPlanRunsSucceeded(runs, goal.ActivePlanRevision) {
		return false
	}
	triggers, err := r.service.store.ListGoalTriggers(ctx, goal.ID)
	if err != nil || countOpenTriggers(triggers) > 0 {
		return false
	}
	if _, hasPending, err := r.service.store.PendingApprovalPlan(ctx, goal.ID); err != nil || hasPending {
		return false
	}
	ok, err := r.terminateGoalCAS(ctx, goal.ID, goal.Status, goal.ActivePlanRevision, StatusCompleted, "all planned workflows completed")
	if err != nil || !ok {
		return false
	}
	r.sendNotification(ctx, &NotifyRequest{
		IdempotencyKey: fmt.Sprintf("goal:%s:completed:%d", goal.ID, goal.ActivePlanRevision),
		Priority:       "info",
		Title:          "Goal completed: " + goal.Title,
		Body:           "all planned workflows completed",
		Tainted:        goal.TaintedExternal,
		GoalID:         goal.ID,
		SessionID:      goal.OriginSessionID,
		Outcome:        StatusCompleted,
	})
	return true
}

func (r *Reconciler) pauseGoalTx(
	txCtx context.Context,
	goal *Goal,
	nextStatus, reason, eventKind string,
	now time.Time,
) (*NotifyRequest, error) {
	ok, err := r.service.store.UpdateGoalStatusCAS(txCtx, goal.ID, goal.Status, goal.ActivePlanRevision, nextStatus, reason, "", goal.TaintedExternal, now)
	if err != nil || !ok {
		return nil, err
	}
	if r.service.triggers != nil {
		if perr := r.service.triggers.PauseGoalTriggers(txCtx, goal.ID); perr != nil {
			return nil, wrapError(ErrorCodeStorageFailed, "pause goal triggers", perr)
		}
	}
	if err := r.service.store.UpdateGoalTriggersState(txCtx, goal.ID, TriggerActive, TriggerPaused, now); err != nil {
		return nil, err
	}
	evID, idErr := newID("gev")
	if idErr != nil {
		return nil, idErr
	}
	if err := r.service.store.RecordEvent(txCtx, &GoalEvent{
		ID:        evID,
		GoalID:    goal.ID,
		Kind:      eventKind,
		Summary:   reason,
		CreatedAt: now,
	}); err != nil {
		return nil, err
	}
	return &NotifyRequest{
		IdempotencyKey: fmt.Sprintf("goal:%s:%s:%s", goal.ID, nextStatus, evID),
		Priority:       "warning",
		Title:          fmt.Sprintf("Goal paused (%s): %s", nextStatus, goal.Title),
		Body:           reason,
		Tainted:        goal.TaintedExternal,
	}, nil
}

func (r *Reconciler) terminateGoalCAS(ctx context.Context, goalID, expectStatus string, expectPlanRev int, terminalStatus, reason string) (bool, error) {
	applied := false
	err := sqlite.RunInTx(ctx, r.service.store.DB(), func(txCtx context.Context) error {
		curGoal, gerr := r.service.store.GetGoal(txCtx, goalID)
		if gerr != nil {
			return gerr
		}
		if curGoal.Status != expectStatus || curGoal.ActivePlanRevision != expectPlanRev || IsTerminalStatus(curGoal.Status) {
			return nil
		}
		if _, terr := r.service.TerminateGoal(txCtx, goalID, terminalStatus, reason); terr != nil {
			return terr
		}
		applied = true
		return nil
	})
	return applied, err
}

func (r *Reconciler) buildPlanNextRequest(ctx context.Context, goal *Goal, handoff *TriggerHandoffEvent, reason string, tainted bool) (*PlanNextRequest, error) {
	req := &PlanNextRequest{
		Goal:         goal,
		TriggerEvent: handoff,
		Reason:       reason,
		Tainted:      tainted,
	}
	if goal.ActiveEnvelopeID != "" {
		env, err := r.service.store.GetEnvelope(ctx, goal.ActiveEnvelopeID)
		if err != nil {
			return nil, err
		}
		req.ActiveEnvelope = env
	}
	if latest, ok, err := r.service.store.LatestPlan(ctx, goal.ID); err != nil {
		return nil, err
	} else if ok {
		req.LatestPlan = latest
	}
	runs, err := r.service.store.ListGoalRuns(ctx, goal.ID)
	if err != nil {
		return nil, err
	}
	req.Runs = runs
	triggers, err := r.service.store.ListGoalTriggers(ctx, goal.ID)
	if err != nil {
		return nil, err
	}
	req.Triggers = triggers
	events, err := r.service.store.ListEvents(ctx, goal.ID, maxPlannerEvents)
	if err != nil {
		return nil, err
	}
	req.RecentEvents = events
	if openQ, ok, qerr := r.service.store.GetOpenQuestion(ctx, goal.ID); qerr == nil && ok {
		req.OpenQuestion = openQ
	}
	if qs, qerr := r.service.store.ListQuestions(ctx, goal.ID); qerr == nil {
		req.Questions = qs
	}
	return req, nil
}

func (r *Reconciler) acquireInFlight(goalID string) bool {
	r.inFlightMu.Lock()
	defer r.inFlightMu.Unlock()
	if r.inFlight == nil {
		r.inFlight = map[string]bool{}
	}
	if goalID == "" {
		if r.inFlightAll || len(r.inFlight) > 0 {
			return false
		}
		r.inFlightAll = true
		return true
	}
	if r.inFlightAll || r.inFlight[goalID] {
		return false
	}
	r.inFlight[goalID] = true
	return true
}

func (r *Reconciler) releaseInFlight(goalID string) {
	r.inFlightMu.Lock()
	defer r.inFlightMu.Unlock()
	if goalID == "" {
		r.inFlightAll = false
		return
	}
	delete(r.inFlight, goalID)
}

func (r *Reconciler) markSlotStepDoneTx(txCtx context.Context, goal *Goal, slotName, summary string, now time.Time) error {
	if goal == nil || goal.ActivePlanRevision <= 0 || strings.TrimSpace(slotName) == "" {
		return nil
	}
	plan, err := r.service.store.GetPlan(txCtx, goal.ID, goal.ActivePlanRevision)
	if err != nil {
		if fault.HasCode(err, ErrorCodePlanNotFound) {
			return nil
		}
		return err
	}
	if len(plan.Steps) == 0 {
		return nil
	}
	changed := false
	for i := range plan.Steps {
		if plan.Steps[i].Slot == slotName && plan.Steps[i].State != StepStateDone {
			plan.Steps[i].State = StepStateDone
			if trimmed := strings.TrimSpace(summary); trimmed != "" {
				plan.Steps[i].Result = truncateRunes(trimmed, maxStepResultRunes)
			}
			changed = true
		}
	}
	if !changed {
		return nil
	}
	if err := r.service.store.UpdatePlanSteps(txCtx, goal.ID, goal.ActivePlanRevision, plan.Steps, now); err != nil {
		return err
	}
	return r.service.store.RecordEvent(txCtx, &GoalEvent{
		GoalID:    goal.ID,
		Kind:      EventCheckStepDone,
		Summary:   fmt.Sprintf("Step for slot %q completed", slotName),
		Tainted:   goal.TaintedExternal,
		CreatedAt: now,
	})
}

func (r *Reconciler) applyStepUpdatesTx(txCtx context.Context, goal *Goal, updates []PlanStep, firedTriggerID string, now time.Time) error {
	if goal == nil || goal.ActivePlanRevision <= 0 || len(updates) == 0 {
		return nil
	}
	plan, err := r.service.store.GetPlan(txCtx, goal.ID, goal.ActivePlanRevision)
	if err != nil {
		if fault.HasCode(err, ErrorCodePlanNotFound) {
			return nil
		}
		return err
	}
	if len(plan.Steps) == 0 {
		return nil
	}
	runs, err := r.service.store.ListGoalRuns(txCtx, goal.ID)
	if err != nil {
		return err
	}
	triggers, err := r.service.store.ListGoalTriggers(txCtx, goal.ID)
	if err != nil {
		return err
	}
	questions, err := r.service.store.ListQuestions(txCtx, goal.ID)
	if err != nil {
		return err
	}
	prevStates := make(map[string]string, len(plan.Steps))
	for i := range plan.Steps {
		prevStates[plan.Steps[i].ID] = plan.Steps[i].State
	}
	changed := false
	for _, upd := range updates {
		for i := range plan.Steps {
			st := &plan.Steps[i]
			matched := (upd.ID != "" && st.ID == upd.ID) || (upd.ID == "" && upd.Title != "" && st.Title == upd.Title)
			if !matched {
				continue
			}
			nextState := st.State
			switch upd.State {
			case StepStateWaiting, StepStateActive, StepStateDone, StepStateSkipped:
				nextState = upd.State
			}
			if nextState == StepStateDone && !hasDoneEvidence(st, runs, triggers, questions, firedTriggerID) {
				if hasActiveWork(st, runs, triggers, questions) {
					nextState = StepStateActive
				} else {
					nextState = StepStateWaiting
				}
			}
			nextResult := st.Result
			if trimmed := strings.TrimSpace(upd.Result); trimmed != "" {
				nextResult = truncateRunes(trimmed, maxStepResultRunes)
			}
			if st.State != nextState || st.Result != nextResult {
				st.State = nextState
				st.Result = nextResult
				changed = true
			}
		}
	}
	if !changed {
		return nil
	}
	if err := r.service.store.UpdatePlanSteps(txCtx, goal.ID, goal.ActivePlanRevision, plan.Steps, now); err != nil {
		return err
	}
	for i := range plan.Steps {
		st := &plan.Steps[i]
		if st.State == StepStateDone && prevStates[st.ID] != StepStateDone {
			if err := r.service.store.RecordEvent(txCtx, &GoalEvent{
				GoalID:    goal.ID,
				Kind:      EventCheckStepDone,
				Summary:   fmt.Sprintf("Step %q completed", st.Title),
				Tainted:   goal.TaintedExternal,
				CreatedAt: now,
			}); err != nil {
				return err
			}
		}
	}
	return nil
}

func (r *Reconciler) applyAskDecisionTx(txCtx context.Context, goal *Goal, ask *PlannerAsk, tainted bool, now time.Time) (bool, error) {
	if goal == nil || ask == nil || strings.TrimSpace(ask.Question) == "" {
		return false, nil
	}
	if _, alreadyOpen, err := r.service.store.GetOpenQuestion(txCtx, goal.ID); err != nil {
		return false, err
	} else if alreadyOpen {
		return false, nil
	}
	runs, err := r.service.store.ListGoalRuns(txCtx, goal.ID)
	if err != nil {
		return false, err
	}
	var about *QuestionAbout
	if ask.About != nil && strings.TrimSpace(ask.About.RunID) != "" {
		wantRunID := strings.TrimSpace(ask.About.RunID)
		owned := false
		for i := range runs {
			if runs[i].ID == wantRunID || (runs[i].WorkflowRunID != "" && runs[i].WorkflowRunID == wantRunID) {
				owned = true
				break
			}
		}
		if !owned {
			return false, errorf(ErrorCodeGoalInvalid, "question about.run_id %q does not belong to goal %q", wantRunID, goal.ID)
		}
		kind := cmp.Or(strings.TrimSpace(ask.About.Kind), "goal_run")
		about = &QuestionAbout{
			Kind:    kind,
			RunID:   wantRunID,
			Title:   strings.TrimSpace(ask.About.Title),
			Outside: ask.About.Outside || tainted || goal.TaintedExternal,
		}
	}
	outside := tainted || goal.TaintedExternal
	text := strings.TrimSpace(ask.Question)
	options := make([]string, 0, len(ask.Options))
	for _, opt := range ask.Options {
		trimmed := strings.TrimSpace(opt)
		if trimmed == "" {
			continue
		}
		if outside {
			trimmed = auratools.EscapeDisplayText(trimmed)
		}
		options = append(options, truncateRunes(trimmed, 160))
	}
	if outside {
		text = auratools.EscapeDisplayText(text)
		if about != nil {
			about.Title = auratools.EscapeDisplayText(about.Title)
			about.Outside = true
		}
	}
	q := &GoalQuestion{
		GoalID: goal.ID,
		StepID: strings.TrimSpace(ask.StepID),
		Payload: QuestionPayload{
			Text:    truncateRunes(text, 1000),
			Options: options,
			Outside: outside,
			About:   about,
		},
		State:     QuestionOpen,
		CreatedAt: now,
	}
	if err := r.service.store.CreateQuestion(txCtx, q); err != nil {
		return false, err
	}
	if err := r.service.store.RecordEvent(txCtx, &GoalEvent{
		GoalID:    goal.ID,
		Kind:      EventQuestionAsked,
		Summary:   "Asked owner: " + truncateRunes(q.Payload.Text, 160),
		Tainted:   outside,
		CreatedAt: now,
	}); err != nil {
		return false, err
	}
	hasOtherWork := false
	for i := range runs {
		if runs[i].PlanRevision == goal.ActivePlanRevision && (runs[i].Status == RunPending || runs[i].Status == RunRunning) {
			hasOtherWork = true
			break
		}
	}
	if ask.Blocked || !hasOtherWork {
		expectStatus := goal.Status
		expectRev := goal.ActivePlanRevision
		goal.Status = StatusWaitingAnswer
		goal.UpdatedAt = now
		if err := r.service.store.UpdateGoalCAS(txCtx, goal, expectStatus, expectRev); err != nil {
			return false, err
		}
	}
	return true, nil
}

func (r *Reconciler) sendNotification(ctx context.Context, req *NotifyRequest) {
	if r == nil || r.service == nil || r.service.notifier == nil || req == nil {
		return
	}
	copyReq := *req
	if copyReq.DestinationAlias == "" {
		copyReq.DestinationAlias = strings.TrimSpace(r.service.Config().DestinationAlias)
	}
	if _, err := r.service.notifier.Notify(ctx, &copyReq); err != nil {
		r.logger.WarnContext(ctx, "goal notification failed", "component", "goals", "idempotency_key", copyReq.IdempotencyKey, "error", err)
	}
}

func approvalNeededNotice(goal *Goal, plan *Plan) *NotifyRequest {
	body := fmt.Sprintf("Plan revision %d for goal %s requires owner approval (digest %s).", plan.Revision, goal.ID, plan.PlanDigest[:min(12, len(plan.PlanDigest))])
	if len(plan.ExpansionReasons) > 0 {
		body += "\nReasons: " + strings.Join(plan.ExpansionReasons, "; ")
	}
	return &NotifyRequest{
		IdempotencyKey: fmt.Sprintf("goal:%s:plan:%d:approval_needed", goal.ID, plan.Revision),
		Priority:       "info",
		Title:          "Approval needed for goal: " + goal.Title,
		Body:           body,
		Tainted:        plan.TaintedSource || goal.TaintedExternal,
	}
}

func internalOwnerCaller(goalID string) *Caller {
	return &Caller{
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		AgentID:        "main",
		SessionID:      "goal-reconciler:" + goalID,
	}
}

func parseGoalIDFromConsumerRef(ref string) (string, bool) {
	id, ok := strings.CutPrefix(strings.TrimSpace(ref), "goal:")
	if !ok || strings.TrimSpace(id) == "" {
		return "", false
	}
	return strings.TrimSpace(id), true
}

func mapWorkflowTerminalStatus(wfStatus string) string {
	switch strings.ToLower(strings.TrimSpace(wfStatus)) {
	case "succeeded", "completed":
		return RunSucceeded
	case "failed", "errored", "timed_out":
		return RunFailed
	case "cancelled", "canceled":
		return RunCancelled
	default:
		return ""
	}
}

func isBudgetErrorCode(code string) bool {
	switch strings.TrimSpace(code) {
	case "workflow_scope_budget_exhausted", "workflow_pool_budget_exhausted",
		string(usage.ErrorCodeScopeBudgetExceeded), string(usage.ErrorCodePoolBudgetExceeded):
		return true
	default:
		return false
	}
}

func isBudgetExceededError(err error) bool {
	return fault.HasCode(err, usage.ErrorCodeScopeBudgetExceeded) ||
		fault.HasCode(err, usage.ErrorCodePoolBudgetExceeded) ||
		fault.HasCode(err, usage.ErrorCodeBudgetExceeded)
}

func allPlanRunsSucceeded(runs []GoalRun, planRev int) bool {
	foundAny := false
	for i := range runs {
		if runs[i].PlanRevision != planRev {
			continue
		}
		foundAny = true
		if runs[i].Status != RunSucceeded {
			return false
		}
	}
	return foundAny
}

func countOpenTriggers(triggers []GoalTrigger) int {
	n := 0
	for i := range triggers {
		if triggers[i].State == TriggerActive || triggers[i].State == TriggerPaused {
			n++
		}
	}
	return n
}
