package discord

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/anggasct/aura/internal/channels/kit/access"
	"github.com/anggasct/aura/internal/channels/kit/approval"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/command"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
)

const (
	DeniedReasonAudience    = access.DeniedReasonAudience
	DeniedReasonEvalMissing = access.DeniedReasonEvalMissing

	ApprovalRoutedApproved    = approval.RoutedApproved
	ApprovalRoutedStanding    = approval.RoutedStanding
	ApprovalRoutedRejected    = approval.RoutedRejected
	ApprovalRoutedTimeout     = approval.RoutedTimeout
	ApprovalRoutedUnavailable = approval.RoutedUnavailable
)

type (
	StandingGrantRecorder = approval.StandingGrantRecorder
	StandingGrantRequest  = approval.StandingGrantRequest
)

const (
	PairingOutcomeIssued  = access.PairingOutcomeIssued
	PairingOutcomePending = access.PairingOutcomePending
	PairingOutcomeLocked  = access.PairingOutcomeLocked
)

type (
	PairingResult  = access.PairingResult
	PairingService = access.PairingService
)

type AccessSettings = access.Settings

const (
	BudgetRefusalRateLimited = access.BudgetRefusalRateLimited
	BudgetRefusalExhausted   = access.BudgetRefusalExhausted
)

type (
	PrincipalEraser = access.PrincipalEraser
	EvalGate        = access.EvalGate
	BudgetGate      = access.BudgetGate
)

func (a *Adapter) servesPublic() bool {
	return a.router != nil && a.router.ServesPublic(auraagent.BindingChannelDiscord, a.account.Name)
}

func (a *Adapter) authorAccess(ctx context.Context) authorAccess {
	reach := authorAccess{servesPublic: a.servesPublic()}
	if a.access.Pairing == nil {
		return reach
	}
	granted := map[string]bool{}
	reach.granted = func(authorID string) bool {
		if cached, ok := granted[authorID]; ok {
			return cached
		}
		active, err := a.access.Pairing.Granted(ctx, principal.Namespaced(principal.ChannelDiscord, authorID), a.account.Name)
		if err != nil {
			a.logger.WarnContext(ctx, "principal grant lookup failed", "component", "discord")
			active = false
		}
		granted[authorID] = active
		return active
	}
	return reach
}

func discordSenderNames(msg *messagePayload) (displayName, username string) {
	if msg == nil {
		return "", ""
	}
	nick := ""
	if msg.Member != nil {
		nick = msg.Member.Nick
	} else if msg.Author.Member != nil {
		nick = msg.Author.Member.Nick
	}
	return principal.FormatDiscordDisplayName(msg.Author.GlobalName, nick, msg.Author.Username), principal.SanitizeUsername(msg.Author.Username)
}

func (a *Adapter) isBlockedOnBot(ctx context.Context, botID, principalID string) bool {
	if a.access.Bots == nil || principalID == "" {
		return false
	}
	blocked, err := a.access.Bots.IsBlocked(ctx, botID, principalID)
	if err != nil {
		a.logger.WarnContext(ctx, "bot block check failed", "component", "discord", "error", err)
		return true
	}
	return blocked
}

func (a *Adapter) tryPairing(ctx context.Context, msg *messagePayload) bool {
	if a.access.Pairing == nil || msg.GuildID != "" || !a.account.AcceptDMs {
		return false
	}
	if msg.Author.Bot || msg.Author.ID == "" || msg.Author.ID == a.selfID || msg.Content == "" || (msg.Type != 0 && msg.Type != 19) {
		return false
	}
	if _, class, admitted := resolveAuthor(a.account, a.owners, msg.Author.ID, a.authorAccess(ctx)); admitted && class != principal.ClassPublic {
		return false
	}
	persona, routed := a.routePersona(ctx, &auraagent.RouteScope{ChannelID: msg.ChannelID, UserID: msg.Author.ID})
	if !routed {
		return false
	}
	principalID := principal.Namespaced(principal.ChannelDiscord, msg.Author.ID)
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
		displayName, username := discordSenderNames(msg)
		var replyContext string
		if replyRef, mErr := json.Marshal(replyReference{
			ChannelID: msg.ChannelID,
			MessageID: msg.ID,
			GuildID:   msg.GuildID,
		}); mErr == nil {
			replyContext = string(replyRef)
		}
		result, err = detailed.RequestWithDetails(ctx, &access.PairingRequestInput{
			PrincipalID:  principalID,
			Account:      a.account.Name,
			BotID:        persona,
			DisplayName:  displayName,
			Username:     username,
			FirstMessage: msg.Content,
			ReplyContext: replyContext,
		})
	} else {
		result, err = a.access.Pairing.Request(ctx, principalID, a.account.Name)
	}
	if err != nil {
		a.logger.WarnContext(ctx, "pairing request failed", "component", "discord")
		return true
	}
	var reply string
	switch result.Outcome {
	case PairingOutcomeIssued:
		if (usedDetailed || definition.Bot != nil || a.access.Bots != nil) && strings.TrimSpace(definition.Messages[auraagent.MessagePairingCode]) == "" {
			reply = definition.Message(auraagent.MessagePairingAskedOwner)
		} else {
			reply = definition.FormatMessage(auraagent.MessagePairingCode, auraagent.PairingCodePlaceholder, result.Code)
		}
	case PairingOutcomeLocked:
		reply = definition.Message(auraagent.MessagePairingLocked)
	default:
		reply = definition.Message(auraagent.MessagePairingPending)
	}
	token, err := a.tokenRef.Resolve()
	if err != nil {
		a.logger.WarnContext(ctx, "pairing reply token unavailable", "component", "discord")
		return true
	}
	a.postNotice(ctx, token, msg.ChannelID, reply)
	return true
}

func (a *Adapter) admitBotTurn(ctx context.Context, msg *messagePayload, envelope *runtimeingress.IngressEnvelope) dropReason {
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
			if token, tErr := a.tokenRef.Resolve(); tErr == nil {
				a.postNotice(ctx, token, msg.ChannelID, notice)
			}
		}
		return dropBotDisabled
	}
	if botVersionID != "" {
		envelope.BotVersionID = botVersionID
	}
	displayName, username := discordSenderNames(msg)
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
		a.logger.WarnContext(ctx, "bot admission check failed", "component", "discord", "error", err)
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
			if token, tErr := a.tokenRef.Resolve(); tErr == nil {
				a.postNotice(ctx, token, msg.ChannelID, res.ReplyText)
			}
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
			if token, tErr := a.tokenRef.Resolve(); tErr == nil {
				a.postNotice(ctx, token, msg.ChannelID, res.DisclosureText)
			}
		}
		envelope.BudgetScopeKey = res.BudgetScopeKey
		envelope.BudgetScopeCapMicros = res.BudgetScopeCapMicros
		return ""
	}
}

func (a *Adapter) flushCoalescedBotMessage(coalesceKey string, envelope *runtimeingress.IngressEnvelope, combinedText string) {
	sink := a.ingressSink()
	if a == nil || sink == nil || envelope == nil || strings.TrimSpace(combinedText) == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), restTimeout)
	defer cancel()

	var ref replyReference
	if len(envelope.ReplyContext) > 0 {
		_ = json.Unmarshal(envelope.ReplyContext, &ref)
	}
	channelID := cmp.Or(ref.ThreadID, ref.ChannelID)
	envelope.Parts = []runtimeingress.InputPart{{Text: combinedText}}
	envelope.ExternalID += ":coalesced"

	syntheticMsg := &messagePayload{
		ID:        ref.MessageID,
		ChannelID: channelID,
		GuildID:   ref.GuildID,
		Content:   combinedText,
	}
	held, handoffErr := a.handoffHeld(ctx, syntheticMsg, envelope)
	if handoffErr != nil {
		a.logger.WarnContext(ctx, "coalesced discord handoff check failed", "component", "discord", "error", handoffErr)
		return
	}
	if held {
		return
	}
	if a.haltGate != nil {
		if halted, hErr := a.haltGate.IsHalted(ctx, principal.OwnerID); hErr != nil || halted {
			if channelID != "" {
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
					if token, tErr := a.tokenRef.Resolve(); tErr == nil {
						a.postNotice(ctx, token, channelID, reply)
					}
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
			if channelID != "" {
				reply := a.resolveBotAwayNotice(ctx, envelope.AgentID, envelope.PrincipalID, definition.Message(auraagent.MessageUnavailable))
				if reply != "" {
					if token, tErr := a.tokenRef.Resolve(); tErr == nil {
						a.postNotice(ctx, token, channelID, reply)
					}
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
			a.logger.WarnContext(ctx, "coalesced discord bot admission failed", "component", "discord", "error", err)
			return
		}
		switch res.Outcome {
		case access.BotOutcomeBlocked, access.BotOutcomeSilent:
			return
		case access.BotOutcomeDailyLimit:
			if res.ReplyText != "" && channelID != "" {
				if token, tErr := a.tokenRef.Resolve(); tErr == nil {
					a.postNotice(ctx, token, channelID, res.ReplyText)
				}
			}
			return
		case access.BotOutcomeRateLimited:
			a.botCoalescer.Add(coalesceKey, envelope, combinedText, res.RetryAfter)
			return
		case access.BotOutcomeAllowed:
			if res.DisclosureText != "" && channelID != "" {
				if token, tErr := a.tokenRef.Resolve(); tErr == nil {
					a.postNotice(ctx, token, channelID, res.DisclosureText)
				}
			}
			envelope.BudgetScopeKey = res.BudgetScopeKey
			envelope.BudgetScopeCapMicros = res.BudgetScopeCapMicros
		}
	}
	if err := a.sessions.EnsureSession(ctx, envelope.ConversationID, envelope.PrincipalID, envelope.AgentID); err != nil {
		a.logger.WarnContext(ctx, "coalesced discord session ensure failed", "component", "discord", "error", err)
		return
	}
	if _, err := sink.Accept(ctx, envelope); err != nil {
		a.logger.WarnContext(ctx, "coalesced discord message delivery failed", "component", "discord", "error", err)
	}
}

func (a *Adapter) budgetDrop(ctx context.Context, msg *messagePayload, envelope *runtimeingress.IngressEnvelope) dropReason {
	class := principal.ParseClass(envelope.PrincipalClass)
	if a.access.Budgets == nil || class == principal.ClassOwner {
		return ""
	}
	refusal, err := a.access.Budgets.Admit(ctx, envelope.PrincipalID, class)
	if err != nil {
		a.logger.WarnContext(ctx, "principal budget check failed", "component", "discord")
		return dropBudgetCheckFailed
	}
	if refusal == "" {
		return ""
	}
	reason := dropBudgetExhausted
	if refusal == BudgetRefusalRateLimited {
		reason = dropRateLimited
	}
	definition, _ := a.personaDefinition(envelope.AgentID)
	token, err := a.tokenRef.Resolve()
	if err != nil {
		a.logger.WarnContext(ctx, "budget reply token unavailable", "component", "discord")
		return reason
	}
	a.postNotice(ctx, token, msg.ChannelID, definition.Message(refusal))
	return reason
}

func (a *Adapter) forgetMe(ctx context.Context, msg *messagePayload, inv *command.Invocation, envelope *runtimeingress.IngressEnvelope) {
	definition, _ := a.personaDefinition(envelope.AgentID)
	token, err := a.tokenRef.Resolve()
	if err != nil {
		a.logger.WarnContext(ctx, "forgetme reply token unavailable", "component", "discord")
		return
	}
	if principal.ParseClass(envelope.PrincipalClass) == principal.ClassOwner || a.access.Erasure == nil {
		a.postNotice(ctx, token, msg.ChannelID, definition.Message(auraagent.MessageNotPermitted))
		return
	}
	if len(inv.Args) != 1 || !strings.EqualFold(inv.Args[0], command.ArgConfirm) {
		a.postNotice(ctx, token, msg.ChannelID, definition.Message(auraagent.MessageForgetmeConfirm))
		return
	}
	if err := a.access.Erasure.Forget(ctx, envelope.PrincipalID); err != nil {
		a.logger.WarnContext(ctx, "forgetme erasure failed", "component", "discord")
		if errors.Is(err, access.ErrForgetRunsStopping) {
			a.postNotice(ctx, token, msg.ChannelID, definition.Message(auraagent.MessageForgetmeStopping))
		}
		return
	}
	a.postNotice(ctx, token, msg.ChannelID, definition.Message(auraagent.MessageForgetmeDone))
}

func (a *Adapter) channelConversation(persona, channelID, principalID string, class principal.Class) string {
	conversation := "channel:" + channelID
	if class == principal.ClassOwner {
		return conversation
	}
	if definition, ok := a.personaDefinition(persona); ok && definition.GroupContext == auraagent.GroupContextShared {
		return conversation
	}
	return conversation + "/principal:" + principalID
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
			a.logger.WarnContext(ctx, "serving persona lookup failed", "component", "discord", "error", err)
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
	if a.access.Denied != nil {
		a.access.Denied(ctx, DeniedReasonAudience)
	}
	return false
}

func (a *Adapter) botDisabled(ctx context.Context, msg *messagePayload, persona, principalID string, class principal.Class) bool {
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
		if token, tErr := a.tokenRef.Resolve(); tErr == nil {
			a.postNotice(ctx, token, msg.ChannelID, notice)
		}
	}
	return true
}

func (a *Adapter) personaEvaluated(ctx context.Context, msg *messagePayload, persona, principalID string, class principal.Class) bool {
	if class == principal.ClassOwner || a.access.Evals == nil {
		return true
	}
	definition, ok := a.personaDefinition(persona)
	if ok && definition.Audience == auraagent.AudienceOwner {
		return true
	}
	evaluated, err := a.access.Evals.Evaluated(ctx, persona)
	if err != nil {
		a.logger.WarnContext(ctx, "persona eval lookup failed", "component", "discord")
	}
	if err == nil && evaluated {
		return true
	}
	if a.access.Denied != nil {
		a.access.Denied(ctx, DeniedReasonEvalMissing)
	}
	notice := definition.Message(auraagent.MessageUnavailable)
	if a.access.Bots != nil && definition.IsBot() && principalID != "" {
		away, awayErr := a.access.Bots.HandleAwayNotice(ctx, persona, principalID, notice)
		if awayErr != nil {
			a.logger.WarnContext(ctx, "bot away notice check failed", "component", "discord", "error", awayErr)
			return false
		}
		notice = away
	}
	if notice != "" {
		if token, tokenErr := a.tokenRef.Resolve(); tokenErr == nil {
			a.postNotice(ctx, token, msg.ChannelID, notice)
		}
	}
	return false
}

func (a *Adapter) observeRouted(ctx context.Context, result string) {
	if a.access.ApprovalRouted != nil {
		a.access.ApprovalRouted(ctx, result)
	}
}

func (a *Adapter) offersStandingGrant(prompt *approval.Prompt, class principal.Class) bool {
	return approval.OffersStandingGrant(prompt, class, approval.StandingOffer{Grants: a.access.Grants, TTL: a.access.StandingGrantTTL})
}

func personaLabel(definition *auraagent.Definition) string {
	return approval.PersonaLabel(definition.ID, definition.Name)
}

func (a *Adapter) ownerDMChannel(ctx context.Context, token, ownerID string) (string, error) {
	a.ownerDMsMu.Lock()
	cached, ok := a.ownerDMs[ownerID]
	a.ownerDMsMu.Unlock()
	if ok {
		return cached, nil
	}
	payload, err := json.Marshal(map[string]string{"recipient_id": ownerID})
	if err != nil {
		return "", fault.New(ErrorCodeProtocolInvalid, "owner dm request is not serializable")
	}
	call, cancel := context.WithTimeout(ctx, restTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(call, http.MethodPost, a.restBase+"/users/@me/channels", bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bot "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, approvalHTTPBytes))
	if err != nil {
		return "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", approvalUnavailable("owner dm channel could not be opened")
	}
	var channel struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(body, &channel); err != nil || !isChannelID(channel.ID) {
		return "", approvalUnavailable("owner dm channel has no id")
	}
	a.ownerDMsMu.Lock()
	a.ownerDMs[ownerID] = channel.ID
	a.ownerDMsMu.Unlock()
	return channel.ID, nil
}

func (a *Adapter) postNotice(ctx context.Context, token, channelID, text string) {
	if err := sendText(ctx, a.httpClient, a.restBase, token, channelID, text); err != nil {
		a.logger.WarnContext(ctx, "access notice delivery failed", "component", "discord")
	}
}

func sendText(ctx context.Context, client *http.Client, base, token, channelID, text string) error {
	if channelID == "" || text == "" {
		return nil
	}
	for _, chunk := range splitMessage(neutralizeMentions(text)) {
		if err := sendChunk(ctx, client, base, token, channelID, chunk); err != nil {
			return err
		}
	}
	return nil
}

func sendChunk(ctx context.Context, client *http.Client, base, token, channelID, content string) error {
	payload, err := json.Marshal(map[string]any{
		"content":          content,
		"flags":            suppressEmbedsFlags,
		"allowed_mentions": map[string]any{"parse": []string{}},
	})
	if err != nil {
		return fault.New(ErrorCodeProtocolInvalid, "notice is not serializable")
	}
	call, cancel := context.WithTimeout(ctx, restTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(call, http.MethodPost, base+"/channels/"+channelID+"/messages", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bot "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, approvalHTTPBytes))
	_ = resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fault.New(ErrorCodeConnectionFailed, fmt.Sprintf("notice delivery returned status %d", resp.StatusCode))
	}
	return nil
}
