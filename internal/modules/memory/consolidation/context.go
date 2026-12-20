package consolidation

import (
	"context"
	"fmt"
	"strings"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	approxCharsPerToken = 4
	maxContextRelations = 12
	maxContextPlaybooks = 5
)

func (s *Service) BuildTurnContext(ctx context.Context, req *turn.TurnRequest, agentIDs []string) ([]turn.ContextBlock, error) {
	if s == nil || s.store == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "consolidation service must not be nil")
	}
	if req == nil || !s.cfg.Enabled {
		return nil, nil
	}
	if req.PrincipalClass != principal.ClassOwner {
		return nil, nil
	}
	ownerID := strings.TrimSpace(req.PrincipalID)
	if ownerID == "" {
		ownerID = principal.OwnerID
	}
	var blocks []turn.ContextBlock

	if s.cfg.MaxGraphContextTokens > 0 {
		rels, err := s.store.ListRelations(ctx, &RelationFilter{
			OwnerID:           ownerID,
			AgentIDs:          agentIDs,
			IncludeHistorical: false,
			CleanOnly:         true,
			Limit:             maxContextRelations,
		})
		if err != nil {
			return nil, err
		}
		if len(rels) > 0 {
			content := formatGraphContext(rels, s.cfg.MaxGraphContextTokens*approxCharsPerToken)
			if content != "" {
				blocks = append(blocks, turn.ContextBlock{
					Order:     turn.ContextOrderRecall + 1,
					Placement: turn.ContextPlacementEphemeral,
					Content:   content,
					Caveat:    turn.RecallEvidenceCaveat,
				})
			}
		}
	}

	if s.cfg.MaxPlaybookContextTokens > 0 {
		playbooks, err := s.store.ListPlaybooks(ctx, &PlaybookFilter{
			OwnerID:   ownerID,
			AgentIDs:  agentIDs,
			Status:    PlaybookStatusActive,
			CleanOnly: true,
			Limit:     maxContextPlaybooks,
		})
		if err != nil {
			return nil, err
		}
		if len(playbooks) > 0 {
			content := formatPlaybookContext(playbooks, s.cfg.MaxPlaybookContextTokens*approxCharsPerToken)
			if content != "" {
				blocks = append(blocks, turn.ContextBlock{
					Order:     turn.ContextOrderRecall + 2,
					Placement: turn.ContextPlacementEphemeral,
					Content:   content,
					Caveat:    turn.RecallEvidenceCaveat,
				})
			}
		}
	}

	return blocks, nil
}

func formatGraphContext(rels []Relation, maxBytes int) string {
	if len(rels) == 0 || maxBytes <= 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("Consolidated temporal memory relations (advisory, derived):\n")
	written := 0
	for i := range rels {
		r := rels[i]
		target := r.ObjectLiteral
		if target == "" {
			target = r.ObjectEntityID
		}
		line := fmt.Sprintf("- [%s] %s -> %s (confidence=%.2f)\n", r.SubjectEntityID, r.Predicate, target, r.Confidence)
		if b.Len()+len(line) > maxBytes {
			break
		}
		b.WriteString(line)
		written++
	}
	if written == 0 {
		return ""
	}
	return strings.TrimSpace(b.String())
}

func formatPlaybookContext(playbooks []Playbook, maxBytes int) string {
	if len(playbooks) == 0 || maxBytes <= 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("Approved procedural playbooks (advisory guidance only; all tool approvals and sandbox policies still apply):\n")
	written := 0
	for i := range playbooks {
		pb := playbooks[i]
		var entry strings.Builder
		fmt.Fprintf(&entry, "- %s (%s) [trigger: %s]: ", pb.Title, pb.Slug, pb.TriggerPattern)
		for j, st := range pb.Steps {
			if j > 0 {
				entry.WriteString(" -> ")
			}
			fmt.Fprintf(&entry, "%s(%s)", st.Tool, st.Summary)
		}
		entry.WriteByte('\n')
		if b.Len()+entry.Len() > maxBytes {
			break
		}
		b.WriteString(entry.String())
		written++
	}
	if written == 0 {
		return ""
	}
	return strings.TrimSpace(b.String())
}
