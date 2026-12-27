package email

import (
	"context"
	"errors"
	"io"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/channels/kit/access"
	"github.com/anggasct/aura/internal/channels/kit/approval"
	"github.com/anggasct/aura/internal/channels/kit/media"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/command"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
)

type HandoffNotifier interface {
	NotifyOwner(ctx context.Context, requester *approval.Requester, sessionID, reason string) error
}

type MediaStore interface {
	Put(ctx context.Context, content io.Reader, meta *media.Meta) (media.Receipt, error)
}

func (a *Adapter) servesPublic() bool {
	return a.router != nil && a.router.ServesPublic(auraagent.BindingChannelEmail, a.account.Name)
}

func (a *Adapter) isBlockedOnBot(ctx context.Context, botID, principalID string) bool {
	if a.access.Bots == nil || principalID == "" {
		return false
	}
	blocked, err := a.access.Bots.IsBlocked(ctx, botID, principalID)
	if err != nil {
		a.logger.WarnContext(ctx, "bot block check failed", "component", "email", "account", a.account.Name, "error", err)
		return true
	}
	return blocked
}

func (a *Adapter) checkHandoffState(ctx context.Context, sessionID string) (string, bool) {
	state, err := a.access.Handoffs.Check(ctx, sessionID)
	if err != nil {
		a.logger.WarnContext(ctx, "handoff check failed", "component", "email", "account", a.account.Name)
		return "", false
	}
	return state, true
}

func (a *Adapter) handoffDrop(ctx context.Context, found *admission, body string) (dropReason, error) {
	if a.access.Handoffs == nil || found.class == principal.ClassOwner {
		return "", nil
	}
	state, ok := a.checkHandoffState(ctx, found.session)
	if !ok {
		return dropHandoffCheckFailed, nil
	}
	if state == access.HandoffStateOpen {
		if a.access.HandoffMessages != nil {
			if ensureErr := a.sessions.EnsureSession(ctx, found.session, found.principal, found.persona); ensureErr != nil {
				return dropHandoffPersistFailed, fault.Wrap(ErrorCodeIntakeFailed, "handoff session is not ensurable", ensureErr)
			}
			text := turnInput(found.subject, body)
			if strings.TrimSpace(text) == "" {
				text = attachmentOnlyText
			}
			_, _, persistErr := a.access.HandoffMessages.RecordVisitorMessage(ctx, &access.HandoffVisitorMessage{
				SessionID:      found.session,
				PrincipalID:    found.principal,
				AgentID:        found.persona,
				Account:        a.account.Name,
				Channel:        principal.ChannelEmail,
				DisplayName:    found.displayName,
				Text:           text,
				IdempotencyKey: a.source() + ":" + found.messageID,
				ReceivedAt:     time.Now().UTC(),
			})
			if persistErr != nil {
				a.logger.WarnContext(ctx, "handoff visitor message persistence failed", "component", "email", "account", a.account.Name, "error", persistErr)
				return dropHandoffPersistFailed, fault.Wrap(ErrorCodeIntakeFailed, "handoff visitor message persistence failed", persistErr)
			}
		}
		return dropHandoffHeld, nil
	}
	return "", nil
}

func (a *Adapter) forgetMeRequest(body string) (command.Invocation, bool) {
	if a.access.Erasure == nil {
		return command.Invocation{}, false
	}
	inv, ok := command.Parse(strings.TrimSpace(body))
	if !ok || inv.Name != command.NameForgetMe || strings.ContainsAny(strings.TrimSpace(body), "\r\n") {
		return command.Invocation{}, false
	}
	switch {
	case len(inv.Args) == 0:
		return inv, true
	case len(inv.Args) == 1 && strings.EqualFold(inv.Args[0], command.ArgConfirm):
		return inv, true
	default:
		return command.Invocation{}, false
	}
}

func (a *Adapter) forgetMe(ctx context.Context, inv *command.Invocation, found *admission) {
	definition, _ := a.personaDefinition(found.persona)
	switch {
	case found.class == principal.ClassOwner:
		a.noticeSender(ctx, found, definition.Message(auraagent.MessageNotPermitted))
	case len(inv.Args) == 0:
		a.noticeSender(ctx, found, definition.Message(auraagent.MessageForgetmeConfirm))
	default:
		if err := a.access.Erasure.Forget(ctx, found.principal); err != nil {
			a.logger.WarnContext(ctx, "forgetme erasure failed", "component", "email", "account", a.account.Name)
			if errors.Is(err, access.ErrForgetRunsStopping) {
				a.noticeSender(ctx, found, definition.Message(auraagent.MessageForgetmeStopping))
			}
			return
		}
		a.noticeSender(ctx, found, definition.Message(auraagent.MessageForgetmeDone))
	}
}
