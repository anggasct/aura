package goals

import (
	"context"
	"fmt"
	"time"

	"github.com/anggasct/aura/internal/platform/principal"
)

type BriefObservation struct {
	ExternalID string
	Category   string
	StateKey   string
	Priority   string
	Title      string
	Summary    string
	Attributes map[string]any
	OccurredAt time.Time
	Untrusted  bool
}

func BriefObservations(ctx context.Context, svc *Service, since time.Time) ([]BriefObservation, error) {
	if svc == nil || !svc.Config().Enabled {
		return nil, nil
	}
	snaps, err := svc.ListSnapshots(ctx, principal.OwnerID)
	if err != nil {
		return nil, err
	}
	out := make([]BriefObservation, 0, len(snaps))
	for i := range snaps {
		s := &snaps[i]
		if s.Status == StatusDraft {
			continue
		}
		priority := "info"
		category := "goal_" + s.Status
		summary := fmt.Sprintf("Status: %s | Budget: %s / %s | Running workflows: %d | Watchers: %d",
			s.Status, formatUSD(s.BudgetUsedMicros), formatUSD(s.BudgetMicros), s.RunningWorkflows, s.ActiveWatchers)
		switch s.Status {
		case StatusPendingApproval:
			priority = "warning"
			if s.PendingApprovalRev > 0 {
				summary = fmt.Sprintf("Awaiting owner approval for plan rev %d (digest %s). %s",
					s.PendingApprovalRev, s.PendingPlanDigest[:min(12, len(s.PendingPlanDigest))], summary)
			}
		case StatusPausedBudget, StatusPausedDependency:
			priority = "warning"
			if s.PauseReason != "" {
				summary = fmt.Sprintf("Blocked (%s): %s. %s", s.Status, s.PauseReason, summary)
			}
		}
		if !s.DeadlineAt.IsZero() {
			summary += " | Deadline: " + s.DeadlineAt.UTC().Format(time.RFC3339)
		}
		out = append(out, BriefObservation{
			ExternalID: s.ID,
			Category:   category,
			StateKey:   fmt.Sprintf("%s:%d:%s:%d", s.Status, s.ActivePlanRevision, s.PendingPlanDigest, s.UpdatedAt.UTC().Unix()),
			Priority:   priority,
			Title:      s.Title,
			Summary:    summary,
			Attributes: map[string]any{
				"goal_id":              s.ID,
				"status":               s.Status,
				"budget_micros":        s.BudgetMicros,
				"budget_used_micros":   s.BudgetUsedMicros,
				"active_plan_revision": s.ActivePlanRevision,
				"running_workflows":    s.RunningWorkflows,
				"active_watchers":      s.ActiveWatchers,
			},
			OccurredAt: s.UpdatedAt,
			Untrusted:  s.TaintedExternal,
		})
	}
	if !since.IsZero() && svc.Store() != nil {
		recent, rerr := svc.Store().ListRecentTerminalGoals(ctx, principal.OwnerID, since, 10)
		if rerr != nil {
			return nil, rerr
		}
		for i := range recent {
			g := &recent[i]
			priority := "info"
			if g.Status == StatusExpired || g.Status == StatusFailed {
				priority = "warning"
			}
			summary := "Goal " + g.Status
			if g.Summary != "" {
				summary += ": " + g.Summary
			} else if g.PauseReason != "" {
				summary += ": " + g.PauseReason
			}
			out = append(out, BriefObservation{
				ExternalID: g.ID + ":" + g.Status,
				Category:   "goal_" + g.Status,
				StateKey:   g.Status + ":" + formatOptionalTime(g.CompletedAt),
				Priority:   priority,
				Title:      g.Title,
				Summary:    summary,
				Attributes: map[string]any{
					"goal_id": g.ID,
					"status":  g.Status,
				},
				OccurredAt: g.CompletedAt,
				Untrusted:  g.TaintedExternal,
			})
		}
	}
	return out, nil
}
