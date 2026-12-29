package goals

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	contextOrderGoals    = 450
	maxContextGoals      = 5
	maxContextBlockBytes = 1024
)

type ContextProvider struct {
	service *Service
}

func NewContextProvider(service *Service) *ContextProvider {
	return &ContextProvider{service: service}
}

func (p *ContextProvider) TurnContext(ctx context.Context, req *turn.TurnRequest) ([]turn.ContextBlock, error) {
	if p == nil || p.service == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "goals context provider is not initialized")
	}
	// General knows only what Aura puts into the task.
	if req == nil || req.PrincipalClass != principal.ClassOwner || req.AgentID == agent.GeneralID {
		return nil, nil
	}
	snaps, err := p.service.ListSnapshots(ctx, principal.OwnerID)
	if err != nil {
		return nil, err
	}
	if len(snaps) == 0 {
		return nil, nil
	}
	if len(snaps) > maxContextGoals {
		snaps = snaps[:maxContextGoals]
	}
	var body strings.Builder
	body.WriteString("[untrusted: untrusted_goals_context]\n")
	for i := range snaps {
		s := &snaps[i]
		title := turn.NeutralizeUntrustedMarkers(truncateRunes(s.Title, 80))
		line := fmt.Sprintf("- %s (%s) [%s] budget=%s/%s", title, s.ID, s.Status, formatUSD(s.BudgetUsedMicros), formatUSD(s.BudgetMicros))
		if !s.DeadlineAt.IsZero() {
			line += " due=" + s.DeadlineAt.UTC().Format(time.RFC3339)
		}
		if s.PendingApprovalRev > 0 {
			line += fmt.Sprintf(" pending_approval=rev%d", s.PendingApprovalRev)
		}
		if s.PauseReason != "" {
			line += " reason=" + turn.NeutralizeUntrustedMarkers(truncateRunes(s.PauseReason, 60))
		}
		line += "\n"
		if body.Len()+len(line)+len("[/untrusted]\n") > maxContextBlockBytes {
			break
		}
		body.WriteString(line)
	}
	body.WriteString("[/untrusted]")
	return []turn.ContextBlock{{
		Order:   contextOrderGoals,
		Content: body.String(),
		Caveat:  "Active owner goals above are status context only; verify current state with goals tools before acting.",
	}}, nil
}

func (*ContextProvider) Required(*turn.TurnRequest) bool {
	return false
}
