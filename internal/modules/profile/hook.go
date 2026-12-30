package profile

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	userAuthor    = "user"
	userEventKind = "turn.message"
)

type SessionLearnChecker interface {
	IsSessionLearnEnabled(ctx context.Context, sessionID string) (bool, error)
}

func (m *Module) AfterTurn(ctx context.Context, req *turn.TurnRequest, events []turn.Event) error {
	if m == nil {
		return fault.New(ErrorCodeInvalidArgument, "profile module is not initialized")
	}
	if m.extractor == nil || req == nil {
		return nil
	}
	if req.PrincipalClass != principal.ClassOwner || req.AgentID == agent.GeneralID || !directOwnerOrigin(req.Origin) {
		return nil
	}
	if m.learnChecker != nil && strings.TrimSpace(req.SessionID) != "" {
		enabled, err := m.learnChecker.IsSessionLearnEnabled(ctx, req.SessionID)
		if err != nil {
			if m.logger != nil {
				m.logger.WarnContext(ctx, "profile session learn lookup failed", "component", "profile", "error", err)
			}
			return nil
		}
		if !enabled {
			return nil
		}
	}
	job, ok := profileJob(req.SessionID, req.AgentID, events)
	if !ok {
		return nil
	}
	if err := m.extractor.Enqueue(ctx, job); err != nil {
		if fault.HasCode(err, ErrorCodeProfileUnavailable) {
			return nil
		}
		return err
	}
	return nil
}

func directOwnerOrigin(origin turn.Origin) bool {
	channel, _, _ := strings.Cut(string(origin), ":")
	return origin == turn.OriginApp || origin == turn.OriginTerminal || channel == principal.ChannelDiscord || channel == principal.ChannelTelegram || channel == principal.ChannelEmail
}

func profileJob(sessionID, agentID string, events []turn.Event) (Job, bool) {
	job := Job{OwnerID: principal.OwnerID, AgentID: normalizeAgentID(agentID), SessionID: sessionID}
	for i := range events {
		event := &events[i]
		if event.Kind != userEventKind || event.Author != userAuthor || event.Sequence == 0 {
			continue
		}
		if text := ownerInputText(event.Payload); text != "" {
			job.Events = append(job.Events, JobEvent{ID: event.ID, Sequence: event.Sequence, Text: text})
		}
	}
	return job, strings.TrimSpace(sessionID) != "" && len(job.Events) > 0
}

func ownerInputText(payload json.RawMessage) string {
	var envelope struct {
		Content *struct {
			Parts []struct {
				Text string `json:"text"`
			} `json:"parts"`
		} `json:"content"`
		Partial bool `json:"partial"`
	}
	if err := json.Unmarshal(payload, &envelope); err != nil || envelope.Partial || envelope.Content == nil {
		return ""
	}
	var texts []string
	for _, part := range envelope.Content.Parts {
		text := strings.TrimSpace(part.Text)
		if text == "" || strings.HasPrefix(text, turn.RecallEvidenceStart) || strings.HasPrefix(text, turn.ProfileEvidenceStart) {
			continue
		}
		texts = append(texts, text)
	}
	return strings.Join(texts, "\n")
}
