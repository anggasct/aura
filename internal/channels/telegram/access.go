package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/channels/kit/access"
	"github.com/anggasct/aura/internal/channels/kit/status"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/command"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
)

const (
	noticeTimeout       = 15 * time.Second
	handoffForwardRunes = 1500
)

type authorAccess struct {
	servesPublic bool
	granted      func(userID string) bool
}

func (a *Adapter) authorAccess(ctx context.Context) authorAccess {
	result := authorAccess{servesPublic: a.router != nil && a.router.ServesPublic(auraagent.BindingChannelTelegram, a.account.Name)}
	if a.access.Pairing == nil {
		return result
	}
	granted := map[string]bool{}
	result.granted = func(userID string) bool {
		if cached, ok := granted[userID]; ok {
			return cached
		}
		active, err := a.access.Pairing.Granted(ctx, principal.Namespaced(principal.ChannelTelegram, userID), a.account.Name)
		if err != nil {
			a.logger.WarnContext(ctx, "principal grant lookup failed", "component", "telegram")
			active = false
		}
		granted[userID] = active
		return active
	}
	return result
}

func (a *Adapter) resolveAuthor(userID string, reach authorAccess) (string, principal.Class, bool) {
	allowlisted := slices.Contains(a.account.AllowedUserIDs, userID)
	if !allowlisted && reach.granted != nil && userID != "" && !a.owners.IsOwnerIdentity(principal.ChannelTelegram, userID) {
		allowlisted = reach.granted(userID)
	}
	return a.owners.Resolve(principal.ChannelTelegram, userID, allowlisted, reach.servesPublic)
}

func (a *Adapter) personaDefinition(persona string) (auraagent.Definition, bool) {
	if a.router == nil {
		return auraagent.Definition{}, false
	}
	return a.router.Persona(persona)
}

type switchedOffRouter interface {
	SwitchedOff(id string) bool
}

// switchedOffForOwner reports a binding of the owner's channel to a persona that
// no longer ships, so the owner is told instead of getting silence.
func (a *Adapter) switchedOffForOwner(persona string, class principal.Class) bool {
	router, ok := a.router.(switchedOffRouter)
	return ok && class == principal.ClassOwner && router.SwitchedOff(persona)
}

type servingPersonaRouter interface {
	PersonaForClass(ctx context.Context, id string, class principal.Class) (auraagent.Definition, string, bool, error)
}

func (a *Adapter) servingPersonaDefinition(ctx context.Context, persona string, class principal.Class) (def auraagent.Definition, versionID string, ok, fromServing bool) {
	if a.router == nil {
		return auraagent.Definition{}, "", false, false
	}
	if sr, srOK := a.router.(servingPersonaRouter); srOK && class != "" && class != principal.ClassOwner {
		foundDef, verID, found, err := sr.PersonaForClass(ctx, persona, class)
		if err != nil {
			a.logger.WarnContext(ctx, "serving persona lookup failed", "component", "telegram", "error", err)
			return auraagent.Definition{}, "", false, true
		}
		return foundDef, verID, found, true
	}
	def, ok = a.router.Persona(persona)
	return def, "", ok, false
}

func (a *Adapter) personaAdmits(ctx context.Context, persona string, class principal.Class) bool {
	definition, _, ok, _ := a.servingPersonaDefinition(ctx, persona, class)
	if ok && definition.Admits(class) {
		return true
	}
	a.deny(ctx, access.DeniedReasonAudience)
	return false
}

func (a *Adapter) botDisabled(ctx context.Context, target destination, persona, principalID string, class principal.Class) bool {
	if class == principal.ClassOwner {
		return false
	}
	definition, _, ok, fromServing := a.servingPersonaDefinition(ctx, persona, class)
	if !ok || !fromServing || !definition.IsBot() || definition.Enabled {
		return false
	}
	a.botCoalescer.Cancel(persona + "\x00" + principalID)
	notice := definition.Message(auraagent.MessageUnavailable)
	if a.access.Bots != nil && principalID != "" {
		notice = a.resolveBotAwayNotice(ctx, persona, principalID, notice)
	}
	if notice != "" {
		a.postNotice(ctx, target, notice)
	}
	return true
}

func telegramSenderNames(msg *message) (displayName, username string) {
	if msg == nil || msg.From == nil {
		return "", ""
	}
	return principal.FormatTelegramDisplayName(msg.From.FirstName, msg.From.LastName), principal.SanitizeUsername(msg.From.Username)
}

func (a *Adapter) isBlockedOnBot(ctx context.Context, botID, principalID string) bool {
	if a.access.Bots == nil || principalID == "" {
		return false
	}
	blocked, err := a.access.Bots.IsBlocked(ctx, botID, principalID)
	if err != nil {
		a.logger.WarnContext(ctx, "bot block check failed", "component", "telegram", "error", err)
		return true
	}
	return blocked
}

func (a *Adapter) personaEvaluated(ctx context.Context, target destination, persona, principalID string, class principal.Class) bool {
	if class == principal.ClassOwner || a.access.Evals == nil {
		return true
	}
	definition, ok := a.personaDefinition(persona)
	if ok && definition.Audience == auraagent.AudienceOwner {
		return true
	}
	evaluated, err := a.access.Evals.Evaluated(ctx, persona)
	if err != nil {
		a.logger.WarnContext(ctx, "persona eval lookup failed", "component", "telegram")
	}
	if err == nil && evaluated {
		return true
	}
	a.deny(ctx, access.DeniedReasonEvalMissing)
	notice := definition.Message(auraagent.MessageUnavailable)
	if a.access.Bots != nil && definition.IsBot() && principalID != "" {
		away, awayErr := a.access.Bots.HandleAwayNotice(ctx, persona, principalID, notice)
		if awayErr != nil {
			a.logger.WarnContext(ctx, "bot away notice check failed", "component", "telegram", "error", awayErr)
			return false
		}
		notice = away
	}
	if notice != "" {
		a.postNotice(ctx, target, notice)
	}
	return false
}

func (a *Adapter) deny(ctx context.Context, reason string) {
	if a.access.Denied != nil {
		a.access.Denied(ctx, reason)
	}
}

func (a *Adapter) tryPairing(ctx context.Context, msg *message, reach authorAccess) bool {
	if a.access.Pairing == nil || msg.Chat.Type != chatTypePrivate || !a.account.AcceptPrivateChats {
		return false
	}
	if msg.From == nil || msg.From.IsBot || msg.From.ID <= 0 || !msg.hasContent() {
		return false
	}
	userID := strconv.FormatInt(msg.From.ID, 10)
	if _, class, admitted := a.resolveAuthor(userID, reach); admitted && class != principal.ClassPublic {
		return false
	}
	persona, routed := a.routePersona(userID, msg)
	if !routed {
		return false
	}
	principalID := principal.Namespaced(principal.ChannelTelegram, userID)
	if a.isBlockedOnBot(ctx, persona, principalID) {
		return false
	}
	definition, _, ok, fromServing := a.servingPersonaDefinition(ctx, persona, principal.ClassTrusted)
	if !ok || (fromServing && !definition.Enabled) || !definition.Pairing || definition.Audience != auraagent.AudienceTrusted {
		return false
	}
	var (
		result       access.PairingResult
		err          error
		usedDetailed bool
	)
	if detailed, ok := a.access.Pairing.(access.DetailedPairingService); ok {
		usedDetailed = true
		displayName, username := telegramSenderNames(msg)
		var replyContext string
		if replyRef, mErr := json.Marshal(replyReference{
			ChatID:    msg.Chat.ID,
			MessageID: msg.MessageID,
			ChatType:  msg.Chat.Type,
			ThreadID:  msg.topicID(),
			FromID:    msg.From.ID,
		}); mErr == nil {
			replyContext = string(replyRef)
		}
		result, err = detailed.RequestWithDetails(ctx, &access.PairingRequestInput{
			PrincipalID:  principalID,
			Account:      a.account.Name,
			BotID:        persona,
			DisplayName:  displayName,
			Username:     username,
			FirstMessage: msg.body(),
			ReplyContext: replyContext,
		})
	} else {
		result, err = a.access.Pairing.Request(ctx, principalID, a.account.Name)
	}
	if err != nil {
		a.logger.WarnContext(ctx, "pairing request failed", "component", "telegram")
		return true
	}
	var reply string
	switch result.Outcome {
	case access.PairingOutcomeIssued:
		if (usedDetailed || definition.Bot != nil || a.access.Bots != nil) && strings.TrimSpace(definition.Messages[auraagent.MessagePairingCode]) == "" {
			reply = definition.Message(auraagent.MessagePairingAskedOwner)
		} else {
			reply = definition.FormatMessage(auraagent.MessagePairingCode, auraagent.PairingCodePlaceholder, result.Code)
		}
	case access.PairingOutcomeLocked:
		reply = definition.Message(auraagent.MessagePairingLocked)
	default:
		reply = definition.Message(auraagent.MessagePairingPending)
	}
	a.postNotice(ctx, msg.destination(), reply)
	return true
}

func (a *Adapter) admitBotTurn(ctx context.Context, msg *message, envelope *runtimeingress.IngressEnvelope) dropReason {
	class := principal.ParseClass(envelope.PrincipalClass)
	if a.access.Bots == nil || class == principal.ClassOwner {
		return ""
	}
	definition, botVersionID, ok, fromServing := a.servingPersonaDefinition(ctx, envelope.AgentID, class)
	if !ok || !definition.IsBot() {
		return ""
	}
	if fromServing && !definition.Enabled {
		a.botCoalescer.Cancel(envelope.AgentID + "\x00" + envelope.PrincipalID)
		notice := a.resolveBotAwayNotice(ctx, envelope.AgentID, envelope.PrincipalID, definition.Message(auraagent.MessageUnavailable))
		if notice != "" {
			a.postNotice(ctx, msg.destination(), notice)
		}
		return dropBotDisabled
	}
	if botVersionID != "" {
		envelope.BotVersionID = botVersionID
	}
	displayName, username := telegramSenderNames(msg)
	res, err := a.access.Bots.AdmitMessage(ctx, &access.BotAdmitRequest{
		BotID:             envelope.AgentID,
		PrincipalID:       envelope.PrincipalID,
		Account:           a.account.Name,
		DisplayName:       displayName,
		Username:          username,
		MessagesPerPerson: definition.BotMessagesPerPerson(),
		SpendPerDayMicros: definition.BotSpendPerDayMicros(),
		MaxPerMinute:      auraagent.DefaultBotPacePerMinute,
		FirstMessage:      definition.BotFirstMessage(),
	})
	if err != nil {
		a.logger.WarnContext(ctx, "bot admission check failed", "component", "telegram", "error", err)
		return dropBudgetCheckFailed
	}
	coalesceKey := envelope.AgentID + "\x00" + envelope.PrincipalID
	switch res.Outcome {
	case access.BotOutcomeBlocked:
		a.botCoalescer.Cancel(coalesceKey)
		return dropBlocked
	case access.BotOutcomeSilent:
		a.botCoalescer.Cancel(coalesceKey)
		return dropSilent
	case access.BotOutcomeDailyLimit:
		if res.ReplyText != "" {
			a.postNotice(ctx, msg.destination(), res.ReplyText)
		}
		return dropBudgetExhausted
	case access.BotOutcomeRateLimited:
		envCopy := *envelope
		envCopy.Parts = slices.Clone(envelope.Parts)
		text := ""
		if len(envelope.Parts) > 0 {
			text = envelope.Parts[0].Text
		}
		a.botCoalescer.Add(coalesceKey, &envCopy, text, res.RetryAfter)
		return dropRateLimited
	default:
		if res.DisclosureText != "" {
			a.postNotice(ctx, msg.destination(), res.DisclosureText)
		}
		envelope.BudgetScopeKey = res.BudgetScopeKey
		envelope.BudgetScopeCapMicros = res.BudgetScopeCapMicros
		return ""
	}
}

func (a *Adapter) flushCoalescedBotMessage(coalesceKey string, envelope *runtimeingress.IngressEnvelope, combinedText string) {
	if a == nil || a.sink == nil || envelope == nil || strings.TrimSpace(combinedText) == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), noticeTimeout)
	defer cancel()

	var dest destination
	if len(envelope.ReplyContext) > 0 {
		var ref replyReference
		if err := json.Unmarshal(envelope.ReplyContext, &ref); err == nil && ref.ChatID != 0 {
			dest = destination{chatID: ref.ChatID, threadID: ref.ThreadID}
		}
	}
	envelope.Parts = []runtimeingress.InputPart{{Text: combinedText}}
	envelope.ExternalID += ":coalesced"

	held, _, handoffErr := a.handoffHeld(ctx, dest, combinedText, "", envelope)
	if handoffErr != nil {
		a.logger.WarnContext(ctx, "coalesced telegram handoff check failed", "component", "telegram", "error", handoffErr)
		return
	}
	if held {
		return
	}
	if a.haltGate != nil {
		if halted, hErr := a.haltGate.IsHalted(ctx, principal.OwnerID); hErr != nil || halted {
			if dest.chatID != 0 {
				reply := auraagent.DefaultMessage(auraagent.MessageUnavailable)
				if def, ok := a.personaDefinition(envelope.AgentID); ok {
					if custom := def.Message(auraagent.MessageUnavailable); custom != "" {
						reply = custom
					}
				}
				if a.access.Bots != nil {
					reply = a.resolveBotAwayNotice(ctx, envelope.AgentID, envelope.PrincipalID, reply)
				}
				if reply != "" {
					a.postNotice(ctx, dest, reply)
				}
			}
			return
		}
	}
	if a.access.Bots != nil {
		definition, botVersionID, ok, fromServing := a.servingPersonaDefinition(ctx, envelope.AgentID, principal.ParseClass(envelope.PrincipalClass))
		if !ok || !definition.IsBot() {
			return
		}
		if fromServing && !definition.Enabled {
			if dest.chatID != 0 {
				reply := a.resolveBotAwayNotice(ctx, envelope.AgentID, envelope.PrincipalID, definition.Message(auraagent.MessageUnavailable))
				if reply != "" {
					a.postNotice(ctx, dest, reply)
				}
			}
			return
		}
		if botVersionID != "" {
			envelope.BotVersionID = botVersionID
		}
		res, err := a.access.Bots.AdmitMessage(ctx, &access.BotAdmitRequest{
			BotID:             envelope.AgentID,
			PrincipalID:       envelope.PrincipalID,
			Account:           a.account.Name,
			MessagesPerPerson: definition.BotMessagesPerPerson(),
			SpendPerDayMicros: definition.BotSpendPerDayMicros(),
			MaxPerMinute:      auraagent.DefaultBotPacePerMinute,
			FirstMessage:      definition.BotFirstMessage(),
		})
		if err != nil {
			a.logger.WarnContext(ctx, "coalesced telegram bot admission failed", "component", "telegram", "error", err)
			return
		}
		switch res.Outcome {
		case access.BotOutcomeBlocked, access.BotOutcomeSilent:
			return
		case access.BotOutcomeDailyLimit:
			if res.ReplyText != "" && dest.chatID != 0 {
				a.postNotice(ctx, dest, res.ReplyText)
			}
			return
		case access.BotOutcomeRateLimited:
			a.botCoalescer.Add(coalesceKey, envelope, combinedText, res.RetryAfter)
			return
		case access.BotOutcomeAllowed:
			if res.DisclosureText != "" && dest.chatID != 0 {
				a.postNotice(ctx, dest, res.DisclosureText)
			}
			envelope.BudgetScopeKey = res.BudgetScopeKey
			envelope.BudgetScopeCapMicros = res.BudgetScopeCapMicros
		}
	}
	if err := a.sessions.EnsureSession(ctx, envelope.ConversationID, envelope.PrincipalID, envelope.AgentID); err != nil {
		a.logger.WarnContext(ctx, "coalesced telegram session ensure failed", "component", "telegram", "error", err)
		return
	}
	if _, err := a.sink.Accept(ctx, envelope); err != nil {
		a.logger.WarnContext(ctx, "coalesced telegram message delivery failed", "component", "telegram", "error", err)
	}
}

func (a *Adapter) budgetDrop(ctx context.Context, target destination, envelope *runtimeingress.IngressEnvelope) dropReason {
	class := principal.ParseClass(envelope.PrincipalClass)
	if a.access.Budgets == nil || class == principal.ClassOwner {
		return ""
	}
	refusal, err := a.access.Budgets.Admit(ctx, envelope.PrincipalID, class)
	if err != nil {
		a.logger.WarnContext(ctx, "principal budget check failed", "component", "telegram")
		return dropBudgetCheckFailed
	}
	if refusal == "" {
		return ""
	}
	reason := dropReason(access.BudgetDropReason(refusal))
	definition, _ := a.personaDefinition(envelope.AgentID)
	a.postNotice(ctx, target, definition.Message(refusal))
	return reason
}

func (a *Adapter) forgetMe(ctx context.Context, target destination, inv *command.Invocation, envelope *runtimeingress.IngressEnvelope) {
	definition, _ := a.personaDefinition(envelope.AgentID)
	if principal.ParseClass(envelope.PrincipalClass) == principal.ClassOwner {
		a.postNotice(ctx, target, definition.Message(auraagent.MessageNotPermitted))
		return
	}
	if len(inv.Args) != 1 || !strings.EqualFold(inv.Args[0], command.ArgConfirm) {
		a.postNotice(ctx, target, definition.Message(auraagent.MessageForgetmeConfirm))
		return
	}
	if err := a.access.Erasure.Forget(ctx, envelope.PrincipalID); err != nil {
		a.logger.WarnContext(ctx, "forgetme erasure failed", "component", "telegram")
		if errors.Is(err, access.ErrForgetRunsStopping) {
			a.postNotice(ctx, target, definition.Message(auraagent.MessageForgetmeStopping))
		}
		return
	}
	a.postNotice(ctx, target, definition.Message(auraagent.MessageForgetmeDone))
}

func (a *Adapter) checkHandoffState(ctx context.Context, sessionID string) (string, bool) {
	state, err := a.access.Handoffs.Check(ctx, sessionID)
	if err != nil {
		a.logger.WarnContext(ctx, "handoff check failed", "component", "telegram")
		return "", false
	}
	return state, true
}

func (a *Adapter) resolveBotAwayNotice(ctx context.Context, botID, principalID, reply string) string {
	away, err := a.access.Bots.HandleAwayNotice(ctx, botID, principalID, reply)
	if err != nil {
		a.logger.WarnContext(ctx, "bot away notice failed", "component", "telegram", "error", err)
		return ""
	}
	return away
}

func (a *Adapter) handoffHeld(ctx context.Context, target destination, text, displayName string, envelope *runtimeingress.IngressEnvelope) (held bool, reason dropReason, err error) {
	if a.access.Handoffs == nil || principal.ParseClass(envelope.PrincipalClass) == principal.ClassOwner {
		return false, "", nil
	}
	state, ok := a.checkHandoffState(ctx, envelope.ConversationID)
	if !ok {
		return true, dropHandoffCheckFailed, nil
	}
	switch state {
	case access.HandoffStateOpen:
		if a.access.HandoffMessages != nil {
			if ensureErr := a.sessions.EnsureSession(ctx, envelope.ConversationID, envelope.PrincipalID, envelope.AgentID); ensureErr != nil {
				return true, dropHandoffPersistFailed, fault.Wrap(ErrorCodeIntakeFailed, "handoff session is not ensurable", ensureErr)
			}
			_, hasApp, persistErr := a.access.HandoffMessages.RecordVisitorMessage(ctx, &access.HandoffVisitorMessage{
				SessionID:      envelope.ConversationID,
				PrincipalID:    envelope.PrincipalID,
				AgentID:        envelope.AgentID,
				Account:        a.account.Name,
				Channel:        principal.ChannelTelegram,
				DisplayName:    displayName,
				Text:           text,
				IdempotencyKey: envelope.Source + ":" + envelope.ExternalID,
				ReceivedAt:     envelope.ReceivedAt,
			})
			if persistErr != nil {
				a.logger.WarnContext(ctx, "handoff visitor message persistence failed", "component", "telegram", "error", persistErr)
				return true, dropHandoffPersistFailed, fault.Wrap(ErrorCodeIntakeFailed, "handoff visitor message persistence failed", persistErr)
			}
			if !hasApp {
				if ownerChat, ok := a.ownerChatID(); ok {
					forward := "handoff · session " + envelope.ConversationID + "\n" + envelope.PrincipalID + ": " + status.TruncateRunes(strings.TrimSpace(text), handoffForwardRunes)
					a.postNotice(ctx, destination{chatID: ownerChat}, forward)
				}
			}
			return true, "", nil
		}
		ownerChat, ok := a.ownerChatID()
		if !ok {
			a.logger.WarnContext(ctx, "handoff forward failed", "component", "telegram")
			return true, dropHandoffForwardFailed, nil
		}
		forward := "handoff · session " + envelope.ConversationID + "\n" + envelope.PrincipalID + ": " + status.TruncateRunes(strings.TrimSpace(text), handoffForwardRunes)
		a.postNotice(ctx, destination{chatID: ownerChat}, forward)
		return true, "", nil
	case access.HandoffStateExpired:
		definition, _ := a.personaDefinition(envelope.AgentID)
		noticeKey := auraagent.MessageHandoffClosed
		if a.access.HandoffMessages != nil || definition.Bot != nil {
			noticeKey = auraagent.MessageHandoffTimeoutClosed
		}
		a.postNotice(ctx, target, definition.Message(noticeKey))
		return false, "", nil
	default:
		return false, "", nil
	}
}

func (a *Adapter) ownerChatID() (int64, bool) {
	for _, id := range a.owners.OwnerExternalIDs(principal.ChannelTelegram) {
		if chatID, err := strconv.ParseInt(id, 10, 64); err == nil && chatID > 0 {
			return chatID, true
		}
	}
	return 0, false
}

func (a *Adapter) postNotice(ctx context.Context, target destination, text string) {
	if target.chatID == 0 || strings.TrimSpace(text) == "" {
		return
	}
	token, ok := a.botToken()
	if !ok {
		a.logger.WarnContext(ctx, "access notice token unavailable", "component", "telegram")
		return
	}
	chunks := splitMessage(text)
	if len(chunks) == 0 {
		return
	}
	call, cancel := context.WithTimeout(ctx, noticeTimeout)
	defer cancel()
	if _, err := a.bot.sendMessage(call, token, &sendMessageRequest{ChatID: target.chatID, MessageThreadID: target.threadID, Text: chunks[0], LinkPreviewOptions: previewsDisabled()}); err != nil {
		a.logger.WarnContext(ctx, "access notice delivery failed", "component", "telegram")
	}
}
