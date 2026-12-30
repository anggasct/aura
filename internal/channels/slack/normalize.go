package slack

import (
	"cmp"
	"context"
	"encoding/json"
	"strings"
	"time"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
)

func (a *Adapter) handleEventCallback(ctx context.Context, cb *eventCallback) error {
	if cb == nil || cb.Event == nil {
		a.recordDrop(ctx, dropReasonMalformed)
		return nil
	}
	ev := cb.Event
	if allowed, reason := a.authorizeMessage(cb.TeamID, ev); !allowed {
		a.recordDrop(ctx, reason)
		return nil
	}
	if strings.TrimSpace(cb.EventID) == "" {
		a.recordDrop(ctx, dropReasonMalformed)
		return nil
	}
	text := sanitizeInboundText(ev.Text)
	if text == "" && len(ev.Files) == 0 {
		a.recordDrop(ctx, dropReasonEmpty)
		return nil
	}
	source := a.source()
	externalID := eventExternalID(cb.TeamID, a.cfg.Instance, cb.EventID)
	if a.dedupe != nil {
		claimed, err := a.dedupe.Claimed(ctx, source, externalID)
		if err != nil {
			return err
		}
		if claimed {
			return nil
		}
	}
	agentID := a.resolveAgentID(ev.User, ev.Channel)
	threadTS := cmp.Or(ev.ThreadTS, ev.TS)
	if router, ok := a.personaRouter.(switchedOffRouter); ok && router.SwitchedOff(agentID) {
		a.sayUnavailable(ctx, ev.Channel, threadTS)
		a.recordDrop(ctx, dropReasonPersonaRetired)
		return nil
	}
	conversationKey := conversationScopeKey(ev.Channel, threadTS)
	sessionID := runtimeingress.SessionKey(agentID, source, conversationKey)
	principalID := slackPrincipalID(cb.TeamID, ev.User)
	if a.sessions != nil {
		if err := a.sessions.EnsureSession(ctx, sessionID, principalID, agentID); err != nil {
			return err
		}
	}
	parts := make([]runtimeingress.InputPart, 0, 1+len(ev.Files))
	if text != "" {
		parts = append(parts, runtimeingress.InputPart{Text: text})
	}
	fileParts := a.ingestFiles(ctx, sessionID, ev.Files)
	parts = append(parts, fileParts...)
	if len(parts) == 0 {
		a.recordDrop(ctx, dropReasonEmpty)
		return nil
	}
	replyRef := replyReference{
		TeamID:    cb.TeamID,
		Channel:   ev.Channel,
		ThreadTS:  threadTS,
		MessageTS: ev.TS,
		UserID:    ev.User,
	}
	replyContext, err := json.Marshal(replyRef)
	if err != nil {
		return fault.New(ErrorCodeProtocolInvalid, "reply context is not serializable")
	}
	a.rememberTarget(sessionID, &replyRef)
	sink := a.currentSink()
	if sink == nil {
		return fault.New(ErrorCodeConnectionFailed, "ingress sink is not ready")
	}
	env := &runtimeingress.IngressEnvelope{
		Source:         source,
		AgentID:        agentID,
		ExternalID:     externalID,
		PrincipalID:    principalID,
		PrincipalClass: string(principal.ClassOwner),
		ConversationID: sessionID,
		ReplyContext:   replyContext,
		Parts:          parts,
		ReceivedAt:     a.now().UTC(),
	}
	if _, err := sink.Accept(ctx, env); err != nil {
		return err
	}
	if a.onAdmitted != nil {
		a.onAdmitted(ctx, principal.ClassOwner)
	}
	return nil
}

type switchedOffRouter interface {
	SwitchedOff(id string) bool
}

// sayUnavailable answers a message for a persona that no longer ships, so the
// owner is not left with silence. It never reaches another persona.
func (a *Adapter) sayUnavailable(ctx context.Context, channel, threadTS string) {
	token, ok := a.botToken()
	if !ok {
		return
	}
	if _, err := a.client.postMessage(ctx, token, &postMessageRequest{
		Channel: channel, Text: auraagent.DefaultMessage(auraagent.MessageUnavailable), ThreadTS: threadTS,
	}); err != nil {
		a.logger.WarnContext(ctx, "unavailable reply failed", "component", "slack", "error", err)
	}
}

func slackPrincipalID(teamID, userID string) string {
	return principal.Namespaced(ChannelNamePrefix, teamID+":"+userID)
}

func eventExternalID(teamID, instance, eventID string) string {
	return teamID + ":" + instance + ":" + eventID
}

func conversationScopeKey(channel, threadTS string) string {
	if threadTS == "" {
		return channel
	}
	return channel + ":" + threadTS
}

func (a *Adapter) resolveAgentID(userID, channelID string) string {
	if a.cfg.Persona != "" {
		return a.cfg.Persona
	}
	if a.personaRouter != nil {
		if match, ok := a.personaRouter.Resolve(&auraagent.RouteScope{
			Channel:   ChannelNamePrefix,
			Account:   a.cfg.Instance,
			ChannelID: channelID,
			UserID:    userID,
		}); ok && match.Persona != "" {
			return match.Persona
		}
	}
	return "main"
}

func (a *Adapter) recordDrop(ctx context.Context, reason string) {
	if a.onDropped != nil {
		a.onDropped(ctx, reason)
	}
}

func (a *Adapter) rememberTarget(sessionID string, ref *replyReference) {
	if ref == nil || sessionID == "" {
		return
	}
	a.targetsMu.Lock()
	defer a.targetsMu.Unlock()
	if len(a.targets) >= maxRememberedTargets {
		for k := range a.targets {
			delete(a.targets, k)
			break
		}
	}
	a.targets[sessionID] = *ref
}

func (a *Adapter) lookupTarget(sessionID string) (replyReference, bool) {
	a.targetsMu.RLock()
	defer a.targetsMu.RUnlock()
	ref, ok := a.targets[sessionID]
	return ref, ok
}

func (a *Adapter) latestTarget() (replyReference, bool) {
	a.targetsMu.RLock()
	defer a.targetsMu.RUnlock()
	for _, ref := range a.targets {
		return ref, true
	}
	return replyReference{}, false
}

func (a *Adapter) now() time.Time {
	if a.clock != nil {
		return a.clock()
	}
	return time.Now()
}
