package selfimprove

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/usage"
)

type CycleRunResult struct {
	CycleID           string   `json:"cycle_id"`
	Mode              string   `json:"mode"`
	Outcome           string   `json:"outcome"`
	ProposalsCreated  int      `json:"proposals_created"`
	ProposalsPromoted int      `json:"proposals_promoted"`
	ProposalIDs       []string `json:"proposal_ids"`
	CostMicros        int64    `json:"cost_micros"`
	Reason            string   `json:"reason,omitempty"`
}

func (m *Module) Run(ctx context.Context) error {
	currentPass := func() time.Duration {
		pass := time.Duration(m.Config().PassInterval)
		if pass <= 0 {
			return defaultPassInterval
		}
		return pass
	}
	pass := currentPass()
	ticker := time.NewTicker(pass)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-m.reloadWake:
			if nextPass := currentPass(); nextPass != pass {
				pass = nextPass
				ticker.Reset(pass)
			}
			if err := m.Tick(ctx); err != nil && ctx.Err() == nil {
				m.logger.WarnContext(ctx, "selfimprove scheduler reload tick failed", "error", err)
			}
		case <-ticker.C:
			if err := m.Tick(ctx); err != nil && ctx.Err() == nil {
				m.logger.WarnContext(ctx, "selfimprove scheduler tick failed", "error", err)
			}
		}
	}
}

func (m *Module) Tick(ctx context.Context) error {
	if m.haltGate != nil {
		halted, err := m.haltGate.IsHalted(ctx, principal.OwnerID)
		if err != nil {
			return err
		}
		if halted {
			return nil
		}
	}
	if err := m.expireOverdueApprovals(ctx); err != nil {
		m.logger.WarnContext(ctx, "selfimprove approval expiry sweep failed", "error", err)
	}
	if err := m.retryDeferredPins(ctx); err != nil {
		m.logger.WarnContext(ctx, "selfimprove deferred pin retry failed", "error", err)
	}
	st, err := m.store.GetState(ctx)
	if err != nil {
		return err
	}
	if !st.Enabled || st.Paused {
		return nil
	}
	now := m.now().UTC()
	today := usage.DayWindow(now, m.loc)
	if st.BudgetPausedWindow != "" {
		if st.BudgetPausedWindow == today {
			return nil
		}
		if _, uerr := m.store.UpdateState(ctx, func(cur *State) error {
			if cur.BudgetPausedWindow != "" && cur.BudgetPausedWindow != today {
				cur.BudgetPausedWindow = ""
			}
			return nil
		}); uerr != nil {
			m.logger.WarnContext(ctx, "selfimprove clear expired budget pause window failed", "error", uerr)
		}
	}
	cycleInterval := time.Duration(st.CycleIntervalSeconds) * time.Second
	if cycleInterval <= 0 {
		cycleInterval = defaultCycleInterval
	}
	if st.LastCycleAt.IsZero() || now.Sub(st.LastCycleAt) >= cycleInterval {
		if _, err := m.RunProposeCycle(ctx, "", false, OriginScheduled, "system", "scheduler"); err != nil {
			m.logger.WarnContext(ctx, "selfimprove scheduled propose cycle failed", "error", err)
		}
	}

	curationInterval := time.Duration(st.CurationIntervalSeconds) * time.Second
	if curationInterval <= 0 {
		curationInterval = defaultCurationInterval
	}
	if st.LastCurationAt.IsZero() || now.Sub(st.LastCurationAt) >= curationInterval {
		if _, err := m.RunCurationCycle(ctx, OriginScheduled, "system", "scheduler"); err != nil {
			m.logger.WarnContext(ctx, "selfimprove scheduled curation cycle failed", "error", err)
		}
	}
	return nil
}

func (m *Module) retryDeferredPins(ctx context.Context) error {
	proposals, err := m.store.ListDeferredPinProposals(ctx)
	if err != nil {
		return err
	}
	if len(proposals) == 0 {
		return nil
	}
	promoted := 0
	for _, p := range proposals {
		switch p.PendingPinAction {
		case PinActionPromote:
			updated, perr := m.promoteProposal(ctx, p, StatusDeferredPin, "system", "scheduler")
			if perr != nil {
				if isStaleTargetErr(perr) {
					_, _ = m.store.TransitionProposal(ctx, p.ID, StatusDeferredPin, func(cur *Proposal) error {
						cur.Status = StatusFailed
						cur.PendingPinAction = PinActionNone
						cur.OutcomeNote = sanitizeNonEmptyError(perr)
						return nil
					}, "system", "scheduler", "deferred promotion aborted due to stale target")
				}
				continue
			}
			if updated != nil && updated.Status == StatusPromoted {
				m.notifyPromoted(ctx, updated)
				promoted++
			}
		case PinActionRollback:
			reason := p.OutcomeNote
			if strings.TrimSpace(reason) == "" {
				reason = "completing deferred rollback after pinned workflow settled"
			}
			if _, uerr := m.UndoProposal(ctx, p.ID, reason, "system", "scheduler"); uerr != nil {
				if isStaleTargetErr(uerr) {
					_, _ = m.store.TransitionProposal(ctx, p.ID, StatusDeferredPin, func(cur *Proposal) error {
						cur.Status = StatusFailed
						cur.PendingPinAction = PinActionNone
						cur.OutcomeNote = sanitizeNonEmptyError(uerr)
						return nil
					}, "system", "scheduler", "deferred rollback aborted due to stale target")
					continue
				}
				m.logger.WarnContext(ctx, "selfimprove deferred rollback retry failed", "proposal_id", p.ID, "error", uerr)
			}
		}
	}
	if promoted > 0 {
		_, _ = m.recordCycle(ctx, CycleKindDeferredRetry, CycleOutcomePromoted, len(proposals), nil, promoted, 0, "")
	}
	return nil
}

func (m *Module) expireOverdueApprovals(ctx context.Context) error {
	ttl := time.Duration(m.Config().ApprovalTTL)
	if ttl <= 0 {
		ttl = defaultApprovalTTL
	}
	awaiting, err := m.store.ListProposals(ctx, ListProposalsFilter{Status: StatusAwaitingApproval, Limit: 100})
	if err != nil {
		return err
	}
	now := m.now().UTC()
	for _, p := range awaiting {
		if p.UpdatedAt.Add(ttl).After(now) {
			continue
		}
		if m.approvals != nil && p.ApprovalTokenID != "" {
			_ = m.approvals.CloseCard(ctx, p.ApprovalTokenID, "expired", now)
		}
		_, _ = m.store.TransitionProposal(ctx, p.ID, StatusAwaitingApproval, func(cur *Proposal) error {
			cur.Status = StatusExpired
			cur.OutcomeNote = "approval_ttl elapsed without owner approval"
			return nil
		}, "system", "scheduler", "approval expired after approval_ttl")
	}
	return nil
}

func (m *Module) RunProposeCycle(
	ctx context.Context,
	limitationID string,
	forceUpstream bool,
	origin, actor, surface string,
) (*CycleRunResult, error) {
	m.cycleMu.Lock()
	defer m.cycleMu.Unlock()

	st, err := m.store.GetState(ctx)
	if err != nil {
		return nil, err
	}
	if origin == OriginScheduled && (!st.Enabled || st.Paused) {
		return m.recordCycle(ctx, CycleKindPropose, CycleOutcomePaused, 0, nil, 0, 0, "loop disabled or paused")
	}
	if origin == OriginScheduled && st.BudgetPausedWindow == usage.DayWindow(m.now(), m.loc) {
		return &CycleRunResult{
			Mode:    CycleKindPropose,
			Outcome: CycleOutcomeBudgetPaused,
			Reason:  "budget paused for current day",
		}, nil
	}
	if m.limitations == nil {
		return m.recordCycle(ctx, CycleKindPropose, CycleOutcomeFailed, 0, nil, 0, 0, "limitation port unavailable")
	}

	var candidates []LimitationRecord
	if strings.TrimSpace(limitationID) != "" {
		rec, found, gerr := m.limitations.Get(ctx, limitationID)
		if gerr != nil {
			return nil, gerr
		}
		if !found {
			return nil, errf(ErrorCodeNotFound, "limitation %q not found", limitationID)
		}
		candidates = []LimitationRecord{rec}
	} else {
		maxProposals := m.Config().MaxProposalsPerCycle
		list, lerr := m.limitations.ListOpenRanked(ctx, maxProposals*3)
		if lerr != nil {
			return m.recordCycle(ctx, CycleKindPropose, CycleOutcomeFailed, 0, nil, 0, 0, sanitizeNonEmptyError(lerr))
		}
		candidates = list
	}

	var createdIDs []string
	var promotedCount int
	var totalCost int64
	inspected := 0
	maxProposals := m.Config().MaxProposalsPerCycle

	for i := range candidates {
		if len(createdIDs) >= maxProposals {
			break
		}
		inspected++
		lim := &candidates[i]
		prop, skipped, cost, perr := m.proposeForLimitation(ctx, lim, &st, origin, forceUpstream, actor, surface)
		totalCost += cost
		if perr != nil {
			if isBudgetExceededError(perr) {
				return m.handleBudgetExhaustedCycle(ctx, CycleKindPropose, inspected, createdIDs, promotedCount, totalCost, perr)
			}
			if isConflictErr(perr) {
				continue
			}
			if strings.TrimSpace(limitationID) != "" {
				_, _ = m.recordCycle(ctx, CycleKindPropose, CycleOutcomeFailed, inspected, createdIDs, promotedCount, totalCost, sanitizeNonEmptyError(perr))
				return nil, perr
			}
			continue
		}
		if skipped || prop == nil {
			continue
		}

		finalProp, pipeCost, promoted, budgetHit, pipeErr := m.advanceProposalPipeline(ctx, prop, &st, actor, surface)
		totalCost += pipeCost
		createdIDs = append(createdIDs, prop.ID)
		if promoted {
			promotedCount++
		}
		if budgetHit {
			return m.handleBudgetExhaustedCycle(ctx, CycleKindPropose, inspected, createdIDs, promotedCount, totalCost, pipeErr)
		}
		if pipeErr != nil && finalProp == nil {
			m.logger.WarnContext(ctx, "selfimprove proposal pipeline failed", "proposal_id", prop.ID, "error", pipeErr)
		}
	}

	now := m.now().UTC()
	_, _ = m.store.UpdateState(ctx, func(cur *State) error {
		cur.LastCycleAt = now
		if origin != OriginScheduled && cur.BudgetPausedWindow != "" {
			cur.BudgetPausedWindow = ""
		}
		return nil
	})
	outcome := CycleOutcomeSilent
	if promotedCount > 0 {
		outcome = CycleOutcomePromoted
	} else if len(createdIDs) > 0 {
		outcome = CycleOutcomeProposed
	}
	return m.recordCycle(ctx, CycleKindPropose, outcome, inspected, createdIDs, promotedCount, totalCost, "")
}

func (m *Module) RunProveProposal(ctx context.Context, proposalID, actor, surface string) (*CycleRunResult, error) {
	m.cycleMu.Lock()
	defer m.cycleMu.Unlock()

	st, err := m.store.GetState(ctx)
	if err != nil {
		return nil, err
	}
	p, err := m.store.GetProposal(ctx, proposalID)
	if err != nil {
		return nil, err
	}
	finalProp, cost, promoted, budgetHit, pipeErr := m.advanceProposalPipeline(ctx, p, &st, actor, surface)
	promotedCount := 0
	if promoted {
		promotedCount = 1
	}
	if budgetHit {
		return m.handleBudgetExhaustedCycle(ctx, CycleKindPropose, 1, []string{p.ID}, promotedCount, cost, pipeErr)
	}
	if pipeErr != nil {
		_, _ = m.recordCycle(ctx, CycleKindPropose, CycleOutcomeFailed, 1, []string{p.ID}, promotedCount, cost, sanitizeNonEmptyError(pipeErr))
		return nil, pipeErr
	}
	outcome := CycleOutcomeProposed
	if finalProp != nil && finalProp.Status == StatusPromoted {
		outcome = CycleOutcomePromoted
	}
	return m.recordCycle(ctx, CycleKindPropose, outcome, 1, []string{p.ID}, promotedCount, cost, "")
}

func (m *Module) advanceProposalPipeline(
	ctx context.Context,
	p *Proposal,
	st *State,
	actor, surface string,
) (finalProp *Proposal, costMicros int64, promoted, budgetHit bool, err error) {
	startCost := p.CostMicros
	proofOut, err := m.proveProposal(ctx, p.ID, actor, surface)
	if err != nil {
		return nil, 0, false, isBudgetExceededError(err), err
	}
	reviewed, rerr := m.reviewProposal(ctx, proofOut.Proposal, actor, surface)
	if rerr != nil {
		return reviewed, deltaCost(startCost, reviewed), false, isBudgetExceededError(rerr), rerr
	}
	proofOut.Proposal = reviewed
	finalProp, ferr := m.finalizeAfterReview(ctx, proofOut, st, actor, surface)
	if ferr != nil {
		return finalProp, deltaCost(startCost, finalProp), false, isBudgetExceededError(ferr), ferr
	}
	return finalProp, deltaCost(startCost, finalProp), finalProp != nil && finalProp.Status == StatusPromoted, false, nil
}

func deltaCost(start int64, p *Proposal) int64 {
	if p == nil || p.CostMicros <= start {
		return 0
	}
	return p.CostMicros - start
}

func (m *Module) handleBudgetExhaustedCycle(
	ctx context.Context,
	kind string,
	inspected int,
	proposalIDs []string,
	promotedCount int,
	costMicros int64,
	cause error,
) (*CycleRunResult, error) {
	window := usage.DayWindow(m.now(), m.loc)
	shouldNotify := false
	_, _ = m.store.UpdateState(ctx, func(cur *State) error {
		if cur.BudgetPausedWindow != window {
			cur.BudgetPausedWindow = window
			shouldNotify = true
		}
		return nil
	})
	if shouldNotify {
		m.notifyOwner(ctx, "Self-improvement budget paused", fmt.Sprintf("Self-improvement pool budget was exhausted for %s; loop cycles are paused until the next budget window. Chat and proactive pools remain unaffected.", window))
	}
	return m.recordCycle(ctx, kind, CycleOutcomeBudgetPaused, inspected, proposalIDs, promotedCount, costMicros, sanitizeNonEmptyError(cause))
}

func (m *Module) recordCycle(
	ctx context.Context,
	kind, outcome string,
	inspected int,
	proposalIDs []string,
	promotedCount int,
	costMicros int64,
	reason string,
) (*CycleRunResult, error) {
	logged, err := m.store.RecordCycleLog(ctx, &CycleLog{
		Kind:                 kind,
		Outcome:              outcome,
		LimitationsInspected: inspected,
		ProposalsCreated:     len(proposalIDs),
		ProposalsPromoted:    promotedCount,
		CostMicros:           costMicros,
		Reason:               reason,
	})
	if err != nil {
		return nil, err
	}
	ids := proposalIDs
	if ids == nil {
		ids = []string{}
	}
	return &CycleRunResult{
		CycleID:           logged.ID,
		Mode:              kind,
		Outcome:           outcome,
		ProposalsCreated:  len(ids),
		ProposalsPromoted: promotedCount,
		ProposalIDs:       ids,
		CostMicros:        costMicros,
		Reason:            reason,
	}, nil
}
