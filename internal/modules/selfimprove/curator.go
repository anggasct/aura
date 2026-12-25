package selfimprove

import (
	"context"
	"fmt"
	"time"

	"github.com/anggasct/aura/internal/platform/usage"
)

func (m *Module) RunCurationCycle(ctx context.Context, origin, actor, surface string) (*CycleRunResult, error) {
	m.cycleMu.Lock()
	defer m.cycleMu.Unlock()

	st, err := m.store.GetState(ctx)
	if err != nil {
		return nil, err
	}
	if origin == OriginScheduled && (!st.Enabled || st.Paused) {
		return m.recordCycle(ctx, CycleKindCurate, CycleOutcomePaused, 0, nil, 0, 0, "loop disabled or paused")
	}
	if origin == OriginScheduled && st.BudgetPausedWindow == usage.DayWindow(m.now(), m.loc) {
		return &CycleRunResult{
			Mode:    CycleKindCurate,
			Outcome: CycleOutcomeBudgetPaused,
			Reason:  "budget paused for current day",
		}, nil
	}
	if st.ZoneLevels[ZoneCuration] == LevelOff {
		return m.recordCycle(ctx, CycleKindCurate, CycleOutcomeSilent, 0, nil, 0, 0, "curation zone is off")
	}

	cfg := m.Config()
	now := m.now().UTC()
	skillCutoff := now.Add(-time.Duration(cfg.StaleSkillDays) * 24 * time.Hour)
	routineCutoff := now.Add(-time.Duration(cfg.StaleRoutineDays) * 24 * time.Hour)

	var createdIDs []string
	var promotedCount int
	var totalCost int64
	inspected := 0

	if m.skills != nil {
		stats, serr := m.skills.ListActiveStats(ctx)
		if serr != nil {
			return m.recordCycle(ctx, CycleKindCurate, CycleOutcomeFailed, inspected, createdIDs, promotedCount, totalCost, sanitizeNonEmptyError(serr))
		}
		for _, sk := range stats {
			if len(createdIDs) >= cfg.MaxProposalsPerCycle {
				break
			}
			inspected++
			lastActivity := sk.LastActivatedAt
			if lastActivity.IsZero() {
				lastActivity = sk.CreatedAt
			}
			if lastActivity.After(skillCutoff) {
				continue
			}
			p, cost, promoted, budgetHit, cerr := m.processStaleSkill(ctx, &sk, &st, origin, actor, surface)
			totalCost += cost
			if budgetHit {
				return m.handleBudgetExhaustedCycle(ctx, CycleKindCurate, inspected, createdIDs, promotedCount, totalCost, cerr)
			}
			if cerr != nil {
				if isConflictErr(cerr) {
					continue
				}
				continue
			}
			if p != nil {
				createdIDs = append(createdIDs, p.ID)
				if promoted {
					promotedCount++
				}
			}
		}
	}

	if m.workflows != nil && len(createdIDs) < cfg.MaxProposalsPerCycle {
		routines, rerr := m.workflows.ListActiveRoutines(ctx)
		if rerr != nil {
			return m.recordCycle(ctx, CycleKindCurate, CycleOutcomeFailed, inspected, createdIDs, promotedCount, totalCost, sanitizeNonEmptyError(rerr))
		}
		for _, rt := range routines {
			if len(createdIDs) >= cfg.MaxProposalsPerCycle {
				break
			}
			inspected++
			lastActivity := rt.LastRunAt
			if lastActivity.IsZero() {
				lastActivity = rt.CreatedAt
			}
			if lastActivity.After(routineCutoff) {
				continue
			}
			p, cost, promoted, budgetHit, cerr := m.processStaleRoutine(ctx, &rt, &st, origin, actor, surface)
			totalCost += cost
			if budgetHit {
				return m.handleBudgetExhaustedCycle(ctx, CycleKindCurate, inspected, createdIDs, promotedCount, totalCost, cerr)
			}
			if cerr != nil {
				if isConflictErr(cerr) {
					continue
				}
				continue
			}
			if p != nil {
				createdIDs = append(createdIDs, p.ID)
				if promoted {
					promotedCount++
				}
			}
		}
	}

	_, _ = m.store.UpdateState(ctx, func(cur *State) error {
		cur.LastCurationAt = now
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
	return m.recordCycle(ctx, CycleKindCurate, outcome, inspected, createdIDs, promotedCount, totalCost, "")
}

func (m *Module) processStaleSkill(
	ctx context.Context,
	sk *SkillStats,
	st *State,
	origin, actor, surface string,
) (prop *Proposal, costMicros int64, promoted, budgetHit bool, err error) {
	title := "Retire stale skill " + sk.Name
	fp := IdeaFingerprint(ZoneCuration, KindCurationRetireSkill, sk.Name, title)
	if origin == OriginScheduled {
		if _, found, err := m.store.LatestRejectedOrRolledBackByFingerprint(ctx, fp); err != nil {
			return nil, 0, false, false, err
		} else if found {
			return nil, 0, false, false, nil
		}
	}
	art := CurationArtifact{
		TargetID:     sk.ID,
		TargetDigest: sk.Digest,
		TargetName:   sk.Name,
		Reason:       fmt.Sprintf("skill %q has not been activated in at least %d days", sk.Name, m.Config().StaleSkillDays),
	}
	artRaw, err := marshalJSONRaw(&art)
	if err != nil {
		return nil, 0, false, false, err
	}
	prop, err = m.store.CreateProposal(ctx, &Proposal{
		Kind:             KindCurationRetireSkill,
		Zone:             ZoneCuration,
		Status:           StatusProposed,
		Origin:           origin,
		TargetKey:        sk.Name,
		TargetBaseDigest: sk.Digest,
		IdeaFingerprint:  fp,
		Title:            title,
		Rationale:        art.Reason,
		ArtifactJSON:     artRaw,
		ArtifactDigest:   SHA256Hex(artRaw),
	}, actor, surface, "created stale skill curation proposal")
	if err != nil {
		return nil, 0, false, false, err
	}
	return m.advanceProposalPipeline(ctx, prop, st, actor, surface)
}

func (m *Module) processStaleRoutine(
	ctx context.Context,
	rt *RoutineStats,
	st *State,
	origin, actor, surface string,
) (prop *Proposal, costMicros int64, promoted, budgetHit bool, err error) {
	title := "Retire stale routine " + rt.Name
	fp := IdeaFingerprint(ZoneCuration, KindCurationRetireRout, rt.ID, title)
	if origin == OriginScheduled {
		if _, found, err := m.store.LatestRejectedOrRolledBackByFingerprint(ctx, fp); err != nil {
			return nil, 0, false, false, err
		} else if found {
			return nil, 0, false, false, nil
		}
	}
	hasSched := false
	if m.schedules != nil {
		s, err := m.schedules.HasActiveScheduleForWorkflow(ctx, rt.ID)
		if err != nil {
			return nil, 0, false, false, err
		}
		hasSched = s
	}
	art := CurationArtifact{
		TargetID:       rt.ID,
		TargetVersion:  rt.Version,
		TargetDigest:   rt.SpecDigest,
		TargetName:     rt.Name,
		Reason:         fmt.Sprintf("routine %q has not run in at least %d days", rt.Name, m.Config().StaleRoutineDays),
		HasActiveSched: hasSched,
	}
	artRaw, err := marshalJSONRaw(&art)
	if err != nil {
		return nil, 0, false, false, err
	}
	prop, err = m.store.CreateProposal(ctx, &Proposal{
		Kind:             KindCurationRetireRout,
		Zone:             ZoneCuration,
		Status:           StatusProposed,
		Origin:           origin,
		TargetKey:        rt.ID,
		TargetBaseDigest: rt.SpecDigest,
		IdeaFingerprint:  fp,
		Title:            title,
		Rationale:        art.Reason,
		ArtifactJSON:     artRaw,
		ArtifactDigest:   SHA256Hex(artRaw),
	}, actor, surface, "created stale routine curation proposal")
	if err != nil {
		return nil, 0, false, false, err
	}
	return m.advanceProposalPipeline(ctx, prop, st, actor, surface)
}
