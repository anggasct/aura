package discord

import (
	"context"
	"net/http"
	"strings"

	"github.com/anggasct/aura/internal/channels/kit/access"
	"github.com/anggasct/aura/internal/channels/kit/approval"
	"github.com/anggasct/aura/internal/channels/kit/status"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
)

const (
	HandoffStateNone    = access.HandoffStateNone
	HandoffStateOpen    = access.HandoffStateOpen
	HandoffStateExpired = access.HandoffStateExpired
	handoffForwardRunes = 1500
)

type HandoffGate = access.HandoffGate

func (a *Adapter) NotifyHandoff(ctx context.Context, sessionID, reason string) (access.HandoffTarget, error) {
	binding, ok := a.lookupTarget(sessionID)
	if !ok {
		return access.HandoffTarget{}, access.ErrNoHandoffTarget
	}
	owner := approval.Requester{Principal: binding.principal, Class: binding.class, Persona: binding.persona}
	if err := a.NotifyOwnerHandoff(ctx, &owner, sessionID, reason); err != nil {
		return access.HandoffTarget{}, err
	}
	token, err := a.tokenRef.Resolve()
	if err != nil {
		return access.HandoffTarget{}, fault.New(ErrorCodeConnectionFailed, "bot token is unavailable")
	}
	definition, _ := a.personaDefinition(binding.persona)
	a.postNotice(ctx, token, binding.channelID, definition.Message(auraagent.MessageHandoffOpen))
	return access.HandoffTarget{Channel: principal.ChannelDiscord, Account: a.account.Name, ChannelID: binding.channelID}, nil
}

func (a *Adapter) NotifyOwnerHandoff(ctx context.Context, requester *approval.Requester, sessionID, reason string) error {
	if ctx == nil {
		return fault.New(ErrorCodeInvalidArgument, "context must not be nil")
	}
	if requester == nil || requester.Principal == "" || requester.Persona == "" || sessionID == "" {
		return fault.New(ErrorCodeInvalidArgument, "handoff requester or session is missing")
	}
	token, err := a.tokenRef.Resolve()
	if err != nil {
		return fault.New(ErrorCodeConnectionFailed, "bot token is unavailable")
	}
	dm, err := a.ownerDM(ctx, token)
	if err != nil {
		return err
	}
	definition, _ := a.personaDefinition(requester.Persona)
	if definition.ID == "" {
		definition.ID = requester.Persona
	}
	notice := access.HandoffOwnerNotice(personaLabel(&definition), sessionID, requester.Principal, reason)
	return sendText(ctx, a.httpClient, a.restBase, token, dm, notice)
}

func (a *Adapter) ownerDM(ctx context.Context, token string) (string, error) {
	owners := a.owners.OwnerExternalIDs(principal.ChannelDiscord)
	if len(owners) == 0 {
		return "", approvalUnavailable("owner has no discord identity")
	}
	return a.ownerDMChannel(ctx, token, owners[0])
}

func (a *Adapter) checkHandoffState(ctx context.Context, sessionID string) (string, bool) {
	state, err := a.access.Handoffs.Check(ctx, sessionID)
	if err != nil {
		a.logger.WarnContext(ctx, "handoff check failed", "component", "discord")
		return "", false
	}
	return state, true
}

func (a *Adapter) forwardHandoffNotice(ctx context.Context, msg *messagePayload, envelope *runtimeingress.IngressEnvelope) {
	token, tokenErr := a.tokenRef.Resolve()
	if tokenErr != nil {
		return
	}
	dm, err := a.ownerDM(ctx, token)
	if err != nil {
		a.logger.WarnContext(ctx, "handoff forward failed", "component", "discord")
		return
	}
	text := "handoff · session " + envelope.ConversationID + "\n" + envelope.PrincipalID + ": " + status.TruncateRunes(strings.TrimSpace(msg.Content), handoffForwardRunes)
	if err := sendText(ctx, a.httpClient, a.restBase, token, dm, text); err != nil {
		a.logger.WarnContext(ctx, "handoff forward failed", "component", "discord")
	}
}

func (a *Adapter) resolveBotAwayNotice(ctx context.Context, botID, principalID, reply string) string {
	away, err := a.access.Bots.HandleAwayNotice(ctx, botID, principalID, reply)
	if err != nil {
		a.logger.WarnContext(ctx, "bot away notice failed", "component", "discord", "error", err)
		return ""
	}
	return away
}

func (a *Adapter) handoffHeld(ctx context.Context, msg *messagePayload, envelope *runtimeingress.IngressEnvelope) (bool, error) {
	if a.access.Handoffs == nil || principal.ParseClass(envelope.PrincipalClass) == principal.ClassOwner {
		return false, nil
	}
	state, ok := a.checkHandoffState(ctx, envelope.ConversationID)
	if !ok {
		return true, nil
	}
	switch state {
	case HandoffStateOpen:
		if a.access.HandoffMessages != nil {
			if ensureErr := a.sessions.EnsureSession(ctx, envelope.ConversationID, envelope.PrincipalID, envelope.AgentID); ensureErr != nil {
				return true, ensureErr
			}
			displayName, _ := discordSenderNames(msg)
			_, hasApp, persistErr := a.access.HandoffMessages.RecordVisitorMessage(ctx, &access.HandoffVisitorMessage{
				SessionID:      envelope.ConversationID,
				PrincipalID:    envelope.PrincipalID,
				AgentID:        envelope.AgentID,
				Account:        a.account.Name,
				Channel:        principal.ChannelDiscord,
				DisplayName:    displayName,
				Text:           msg.Content,
				IdempotencyKey: envelope.Source + ":" + envelope.ExternalID,
				ReceivedAt:     envelope.ReceivedAt,
			})
			if persistErr != nil {
				a.logger.WarnContext(ctx, "handoff visitor message persistence failed", "component", "discord", "error", persistErr)
				return true, persistErr
			}
			if !hasApp {
				a.forwardHandoffNotice(ctx, msg, envelope)
			}
			return true, nil
		}
		a.forwardHandoffNotice(ctx, msg, envelope)
		return true, nil
	case HandoffStateExpired:
		if token, tokenErr := a.tokenRef.Resolve(); tokenErr == nil {
			definition, _ := a.personaDefinition(envelope.AgentID)
			noticeKey := auraagent.MessageHandoffClosed
			if a.access.HandoffMessages != nil || definition.Bot != nil {
				noticeKey = auraagent.MessageHandoffTimeoutClosed
			}
			a.postNotice(ctx, token, msg.ChannelID, definition.Message(noticeKey))
		}
		return false, nil
	default:
		return false, nil
	}
}

func DeliverText(ctx context.Context, account *Account, channelID, text string) error {
	if account == nil {
		return fault.New(ErrorCodeInvalidArgument, "discord account must not be nil")
	}
	tokenRef, err := parseTokenRef(account.BotTokenRef)
	if err != nil {
		return err
	}
	token, err := tokenRef.Resolve()
	if err != nil {
		return fault.New(ErrorCodeConnectionFailed, "bot token is unavailable")
	}
	return sendText(ctx, &http.Client{Timeout: restTimeout}, discordRestBase, token, channelID, text)
}

func (a *Adapter) ReplyTarget(sessionID string) (access.HandoffTarget, bool) {
	binding, ok := a.lookupTarget(sessionID)
	if !ok || binding.channelID == "" {
		return access.HandoffTarget{}, false
	}
	return access.HandoffTarget{Channel: principal.ChannelDiscord, Account: a.account.Name, ChannelID: binding.channelID}, true
}
