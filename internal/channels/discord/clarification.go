package discord

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	kitclarify "github.com/anggasct/aura/internal/channels/kit/clarify"
	"github.com/anggasct/aura/internal/platform/durable"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
)

func (a *Adapter) SetClarification(store durable.ClarificationStore, resolver durable.ClarificationResolver) {
	a.clarificationStore = store
	a.clarificationResolver = resolver
}

func (a *Adapter) OpenPrompt(ctx context.Context, rec *durable.PendingClarification) (deliveryChannel, deliveryMessageID string, err error) {
	if rec == nil || rec.ScopeB == "" {
		return "", "", fault.New(ErrorCodeInvalidArgument, "discord clarification requires channel scope")
	}
	token, err := a.tokenRef.Resolve()
	if err != nil {
		return "", "", fault.New(ErrorCodeDeliveryUnavailable, "discord bot token is unavailable")
	}
	rendered, err := kitclarify.RenderPrompt(rec)
	if err != nil {
		return "", "", err
	}
	payload, err := json.Marshal(map[string]any{
		"content":          rendered.Text,
		"flags":            suppressEmbedsFlags,
		"components":       discordClarificationComponents(&rendered),
		"allowed_mentions": map[string]any{"parse": []string{}},
	})
	if err != nil {
		return "", "", fault.New(ErrorCodeProtocolInvalid, "clarification prompt is not serializable")
	}
	call, cancel := context.WithTimeout(ctx, restTimeout)
	defer cancel()
	endpoint := a.restBase + "/channels/" + rec.ScopeB + "/messages"
	req, err := http.NewRequestWithContext(call, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Authorization", "Bot "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.httpClient.Do(req)
	if err != nil {
		return "", "", deliveryAmbiguous("discord clarification post failed")
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, approvalHTTPBytes))
	if err != nil {
		return "", "", deliveryAmbiguous("discord clarification response unreadable")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", "", fault.New(ErrorCodeDeliveryFailed, "discord clarification post did not succeed")
	}
	var message struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(body, &message); err != nil || message.ID == "" {
		return "", "", deliveryAmbiguous("discord clarification post has no message id")
	}
	return durable.ClarificationChannelDiscord, message.ID, nil
}

func (a *Adapter) OpenSiblingPrompt(ctx context.Context, rec *durable.PendingClarification) (*durable.ClarificationDelivery, error) {
	if a == nil || a.account == nil || rec == nil || rec.TokenID == "" {
		return nil, fault.New(ErrorCodeDeliveryUnavailable, "discord clarification adapter is not configured")
	}
	token, err := a.tokenRef.Resolve()
	if err != nil {
		return nil, fault.New(ErrorCodeDeliveryUnavailable, "discord bot token is unavailable")
	}
	owners := a.owners.OwnerExternalIDs(principal.ChannelDiscord)
	if len(owners) == 0 {
		return nil, fault.New(ErrorCodeDeliveryUnavailable, "owner has no discord identity")
	}
	ownerActor := owners[0]
	dmChannel, err := a.ownerDMChannel(ctx, token, ownerActor)
	if err != nil {
		return nil, fault.New(ErrorCodeDeliveryUnavailable, "owner dm channel is unavailable")
	}
	clone := *rec
	clone.ScopeA = ""
	clone.ScopeB = dmChannel
	_, msgID, err := a.OpenPrompt(ctx, &clone)
	if err != nil {
		return nil, err
	}
	return &durable.ClarificationDelivery{
		ID:          "sibling:discord:" + a.account.Name + ":" + rec.TokenID,
		TokenID:     rec.TokenID,
		Surface:     durable.ClarificationChannelDiscord,
		AccountName: a.account.Name,
		OwnerActor:  ownerActor,
		ScopeA:      "",
		ScopeB:      dmChannel,
		MessageID:   msgID,
		CreatedAt:   a.clockNow().UTC(),
	}, nil
}

func (a *Adapter) EditPrompt(ctx context.Context, rec *durable.PendingClarification) error {
	if rec == nil || rec.ScopeB == "" || rec.DeliveryMessageID == "" {
		return nil
	}
	token, err := a.tokenRef.Resolve()
	if err != nil {
		return fault.New(ErrorCodeDeliveryUnavailable, "discord bot token is unavailable")
	}
	rendered, err := kitclarify.RenderPrompt(rec)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(map[string]any{
		"content":          rendered.Text,
		"flags":            suppressEmbedsFlags,
		"components":       discordClarificationComponents(&rendered),
		"allowed_mentions": map[string]any{"parse": []string{}},
	})
	if err != nil {
		return fault.New(ErrorCodeProtocolInvalid, "clarification edit is not serializable")
	}
	return a.patchDiscordClarificationMessage(ctx, token, rec.ScopeB, rec.DeliveryMessageID, payload)
}

func (a *Adapter) ClosePrompt(ctx context.Context, rec *durable.PendingClarification) error {
	if rec == nil || rec.ScopeB == "" || rec.DeliveryMessageID == "" {
		return nil
	}
	token, err := a.tokenRef.Resolve()
	if err != nil {
		return fault.New(ErrorCodeDeliveryUnavailable, "discord bot token is unavailable")
	}
	payload, err := json.Marshal(map[string]any{
		"content":          kitclarify.RenderClosedSummary(rec),
		"flags":            suppressEmbedsFlags,
		"components":       []componentPayload{},
		"allowed_mentions": map[string]any{"parse": []string{}},
	})
	if err != nil {
		return fault.New(ErrorCodeProtocolInvalid, "clarification close is not serializable")
	}
	return a.patchDiscordClarificationMessage(ctx, token, rec.ScopeB, rec.DeliveryMessageID, payload)
}

func (a *Adapter) patchDiscordClarificationMessage(ctx context.Context, token, channelID, messageID string, payload []byte) error {
	call, cancel := context.WithTimeout(ctx, restTimeout)
	defer cancel()
	endpoint := a.restBase + "/channels/" + channelID + "/messages/" + messageID
	req, err := http.NewRequestWithContext(call, http.MethodPatch, endpoint, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bot "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, approvalHTTPBytes))
	if resp.StatusCode == http.StatusNotFound {
		return nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fault.New(ErrorCodeDeliveryFailed, "discord clarification edit did not succeed")
	}
	return nil
}

func (a *Adapter) handleClarificationComponent(ctx context.Context, interaction *interactionPayload) bool {
	cb, ok := kitclarify.ParseCallback(interaction.Data.CustomID)
	if !ok {
		return false
	}
	if a.clarificationResolver == nil {
		a.ackInteraction(ctx, interaction)
		return true
	}
	actor := interaction.actorID()
	var deliveryMsgID string
	var msgChannelID string
	if interaction.Message != nil {
		deliveryMsgID = interaction.Message.ID
		msgChannelID = interaction.Message.ChannelID
	}
	if msgChannelID == "" {
		msgChannelID = interaction.ChannelID
	}
	_, err := a.clarificationResolver.HandleCallback(ctx, &durable.HandleClarificationCallbackRequest{
		TokenID:           cb.TokenID,
		Op:                cb.Op,
		QuestionIndex:     cb.QuestionIndex,
		OptionIndex:       cb.OptionIndex,
		Channel:           durable.ClarificationChannelDiscord,
		AccountName:       a.account.Name,
		Actor:             actor,
		Scope:             [2]string{interaction.GuildID, interaction.ChannelID},
		DeliveryMessageID: deliveryMsgID,
		ResolvedBy:        principal.Namespaced(principal.ChannelDiscord, actor),
		CheckChannelAuth:  true,
	})
	if err == nil {
		a.ackInteraction(ctx, interaction)
		return true
	}
	switch {
	case fault.HasCode(err, durablesqlite.ErrorCodeClarificationDenied),
		fault.HasCode(err, durablesqlite.ErrorCodeClarificationNotFound):
		a.ackInteraction(ctx, interaction)
	case fault.HasCode(err, durablesqlite.ErrorCodeClarificationConsumed):
		a.clearStaleDiscordClarificationComponents(ctx, msgChannelID, deliveryMsgID)
		a.ackInteractionEphemeral(ctx, interaction, "This question was already answered")
	case fault.HasCode(err, durablesqlite.ErrorCodeClarificationExpired):
		a.clearStaleDiscordClarificationComponents(ctx, msgChannelID, deliveryMsgID)
		a.ackInteractionEphemeral(ctx, interaction, "This question has expired")
	case fault.HasCode(err, durablesqlite.ErrorCodeRunTerminal):
		a.clearStaleDiscordClarificationComponents(ctx, msgChannelID, deliveryMsgID)
		a.ackInteractionEphemeral(ctx, interaction, "This question was cancelled")
	case fault.HasCode(err, durablesqlite.ErrorCodeInvalidArgument):
		a.ackInteractionEphemeral(ctx, interaction, "Please select an option before continuing")
	default:
		a.ackInteractionEphemeral(ctx, interaction, "Could not process response; please try again")
	}
	return true
}

func (a *Adapter) clearStaleDiscordClarificationComponents(ctx context.Context, channelID, messageID string) {
	if channelID == "" || messageID == "" {
		return
	}
	token, err := a.tokenRef.Resolve()
	if err != nil {
		return
	}
	a.disableApprovalCard(ctx, token, channelID, messageID)
}

func (a *Adapter) clarificationHeld(ctx context.Context, msg *messagePayload, envelope *runtimeingress.IngressEnvelope, bindingChannel string) bool {
	if a.clarificationResolver == nil || a.clarificationStore == nil || msg == nil || envelope == nil {
		return false
	}
	if msg.isForward() {
		return false
	}
	if principal.ParseClass(envelope.PrincipalClass) != principal.ClassOwner {
		return false
	}
	text := ""
	if len(envelope.Parts) > 0 {
		if envelope.Parts[0].Source == runtimeingress.PartSourceRelayed {
			return false
		}
		text = envelope.Parts[0].Text
	}
	if strings.TrimSpace(text) == "" {
		return false
	}
	active, found, err := a.clarificationStore.GetActiveBySession(ctx, envelope.ConversationID)
	if err != nil || !found || active == nil {
		return false
	}
	actor := msg.Author.ID
	_, err = a.clarificationResolver.AnswerFreeText(ctx, &durable.AnswerClarificationFreeTextRequest{
		SessionID:        envelope.ConversationID,
		Channel:          durable.ClarificationChannelDiscord,
		AccountName:      a.account.Name,
		Actor:            actor,
		Scope:            [2]string{msg.GuildID, bindingChannel},
		Text:             text,
		ResolvedBy:       principal.Namespaced(principal.ChannelDiscord, actor),
		CheckChannelAuth: true,
	})
	return err == nil
}

func (a *Adapter) ackInteractionEphemeral(ctx context.Context, interaction *interactionPayload, text string) {
	payload, err := json.Marshal(map[string]any{
		"type": callbackChannelMessage,
		"data": map[string]any{
			"content": text,
			"flags":   ephemeralMessageFlag,
		},
	})
	if err != nil {
		return
	}
	endpoint := a.restBase + "/interactions/" + interaction.ID + "/" + interaction.Token + "/callback"
	call, cancel := context.WithTimeout(ctx, restTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(call, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.httpClient.Do(req)
	if err != nil {
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, approvalHTTPBytes))
	_ = resp.Body.Close()
}

func discordClarificationComponents(rendered *kitclarify.RenderedPrompt) []componentPayload {
	optionButtons := make([]buttonPayload, 0, len(rendered.OptionButtons))
	for _, btn := range rendered.OptionButtons {
		style := buttonStyleSecondary
		if btn.Recommended {
			style = buttonStylePrimary
		}
		optionButtons = append(optionButtons, buttonPayload{
			Type:     componentButton,
			Style:    style,
			Label:    btn.Label,
			CustomID: btn.CallbackData,
		})
	}
	footerButtons := make([]buttonPayload, 0, 3)
	if rendered.ShowDone {
		footerButtons = append(footerButtons, buttonPayload{
			Type:     componentButton,
			Style:    buttonStylePrimary,
			Label:    kitclarify.DoneButtonLabel,
			CustomID: rendered.DoneCallback,
		})
	}
	footerButtons = append(footerButtons,
		buttonPayload{
			Type:     componentButton,
			Style:    buttonStyleSecondary,
			Label:    kitclarify.OtherButtonLabel,
			CustomID: rendered.OtherCallback,
		},
		buttonPayload{
			Type:     componentButton,
			Style:    buttonStyleSecondary,
			Label:    kitclarify.CancelButtonLabel,
			CustomID: rendered.CancelCallback,
		},
	)
	return []componentPayload{
		{Type: componentActionRow, Components: optionButtons},
		{Type: componentActionRow, Components: footerButtons},
	}
}

const maxDiscordOwnerQuestions = 256

type discordOwnerQuestion struct {
	prompt    kitclarify.OwnerQuestionPrompt
	channelID string
	messageID string
	createdAt time.Time
}

func (a *Adapter) BindOwnerQuestions(resolver kitclarify.OwnerQuestionResolver) {
	a.ownerQuestionResolver = resolver
}

func (a *Adapter) isOwnerActorID(actorID string) bool {
	if actorID == "" {
		return false
	}
	return a.owners != nil && slices.Contains(a.owners.OwnerExternalIDs(principal.ChannelDiscord), actorID)
}

func (a *Adapter) resolveOwnerQuestionChannel(ctx context.Context, token string, p *kitclarify.OwnerQuestionPrompt) (string, bool) {
	if p != nil && strings.TrimSpace(p.ReplyContextJSON) != "" {
		var ref replyReference
		if json.Unmarshal([]byte(p.ReplyContextJSON), &ref) == nil {
			if strings.TrimSpace(ref.ThreadID) != "" {
				return strings.TrimSpace(ref.ThreadID), true
			}
			if strings.TrimSpace(ref.ChannelID) != "" {
				return strings.TrimSpace(ref.ChannelID), true
			}
		}
	}
	if p != nil {
		parts := strings.Split(strings.TrimSpace(p.ParentSessionID), ":")
		if len(parts) >= 3 && parts[0] == "discord" && strings.TrimSpace(parts[2]) != "" {
			if len(parts) >= 4 && strings.TrimSpace(parts[3]) != "" {
				return strings.TrimSpace(parts[3]), true
			}
			return strings.TrimSpace(parts[2]), true
		}
	}
	if a.owners != nil {
		owners := a.owners.OwnerExternalIDs(principal.ChannelDiscord)
		if len(owners) > 0 {
			if dmChannel, err := a.ownerDMChannel(ctx, token, owners[0]); err == nil && dmChannel != "" {
				return dmChannel, true
			}
		}
	}
	return "", false
}

func discordOwnerQuestionComponents(tokenID string) []componentPayload {
	ansCB, err1 := kitclarify.FormatOwnerQuestionCallback(tokenID, kitclarify.OwnerQuestionOpAnswer)
	canCB, err2 := kitclarify.FormatOwnerQuestionCallback(tokenID, kitclarify.OwnerQuestionOpCancel)
	if err1 != nil || err2 != nil {
		return nil
	}
	return []componentPayload{{
		Type: componentActionRow,
		Components: []buttonPayload{
			{
				Type:     componentButton,
				Style:    buttonStylePrimary,
				Label:    "Answer",
				CustomID: ansCB,
			},
			{
				Type:     componentButton,
				Style:    buttonStyleSecondary,
				Label:    "Cancel",
				CustomID: canCB,
			},
		},
	}}
}

func (a *Adapter) OpenOwnerQuestion(ctx context.Context, prompt *kitclarify.OwnerQuestionPrompt) error {
	if a == nil {
		return fault.New(ErrorCodeDeliveryUnavailable, "discord adapter is unavailable")
	}
	if prompt == nil || strings.TrimSpace(prompt.TokenID) == "" {
		return nil
	}
	token, err := a.tokenRef.Resolve()
	if err != nil {
		return fault.New(ErrorCodeDeliveryUnavailable, "discord bot token is unavailable")
	}
	channelID, ok := a.resolveOwnerQuestionChannel(ctx, token, prompt)
	if !ok {
		return fault.New(ErrorCodeDeliveryUnavailable, "discord owner question channel is unavailable")
	}
	a.ownerQuestionsMu.Lock()
	if _, exists := a.ownerQuestions[prompt.TokenID]; exists {
		a.ownerQuestionsMu.Unlock()
		return nil
	}
	a.ownerQuestionsMu.Unlock()

	payload, err := json.Marshal(map[string]any{
		"content":          kitclarify.RenderOwnerQuestionText(prompt),
		"flags":            suppressEmbedsFlags,
		"components":       discordOwnerQuestionComponents(prompt.TokenID),
		"allowed_mentions": map[string]any{"parse": []string{}},
	})
	if err != nil {
		return fault.New(ErrorCodeProtocolInvalid, "owner question prompt is not serializable")
	}
	call, cancel := context.WithTimeout(ctx, restTimeout)
	defer cancel()
	endpoint := a.restBase + "/channels/" + channelID + "/messages"
	req, err := http.NewRequestWithContext(call, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bot "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.httpClient.Do(req)
	if err != nil {
		return deliveryAmbiguous("discord owner question post failed")
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, approvalHTTPBytes))
	if err != nil {
		return deliveryAmbiguous("discord owner question response unreadable")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fault.New(ErrorCodeDeliveryFailed, "discord owner question post did not succeed")
	}
	var message struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(body, &message); err != nil || message.ID == "" {
		return deliveryAmbiguous("discord owner question post has no message id")
	}

	a.ownerQuestionsMu.Lock()
	if a.ownerQuestions == nil {
		a.ownerQuestions = make(map[string]*discordOwnerQuestion)
	}
	if a.ownerQuestionByMsg == nil {
		a.ownerQuestionByMsg = make(map[string]string)
	}
	if len(a.ownerQuestions) >= maxDiscordOwnerQuestions {
		var oldestID string
		var oldestAt time.Time
		for id, entry := range a.ownerQuestions {
			if oldestID == "" || entry.createdAt.Before(oldestAt) {
				oldestID = id
				oldestAt = entry.createdAt
			}
		}
		if oldestID != "" {
			if old := a.ownerQuestions[oldestID]; old != nil {
				delete(a.ownerQuestionByMsg, old.messageID)
			}
			delete(a.ownerQuestions, oldestID)
		}
	}
	a.ownerQuestions[prompt.TokenID] = &discordOwnerQuestion{
		prompt:    *prompt,
		channelID: channelID,
		messageID: message.ID,
		createdAt: a.clockNow().UTC(),
	}
	a.ownerQuestionByMsg[message.ID] = prompt.TokenID
	a.ownerQuestionsMu.Unlock()
	return nil
}

func (a *Adapter) CloseOwnerQuestion(ctx context.Context, prompt *kitclarify.OwnerQuestionPrompt) error {
	if a == nil {
		return fault.New(ErrorCodeDeliveryUnavailable, "discord adapter is unavailable")
	}
	if prompt == nil || strings.TrimSpace(prompt.TokenID) == "" {
		return nil
	}
	a.ownerQuestionsMu.Lock()
	entry := a.ownerQuestions[prompt.TokenID]
	if entry != nil {
		delete(a.ownerQuestions, prompt.TokenID)
		delete(a.ownerQuestionByMsg, entry.messageID)
		for k, v := range a.ownerQuestionAwait {
			if v == prompt.TokenID {
				delete(a.ownerQuestionAwait, k)
			}
		}
	}
	a.ownerQuestionsMu.Unlock()
	if entry == nil || entry.channelID == "" || entry.messageID == "" {
		return nil
	}
	token, err := a.tokenRef.Resolve()
	if err != nil {
		return err
	}
	payload, err := json.Marshal(map[string]any{
		"content":          kitclarify.RenderOwnerQuestionClosedText(prompt),
		"flags":            suppressEmbedsFlags,
		"components":       []componentPayload{},
		"allowed_mentions": map[string]any{"parse": []string{}},
	})
	if err != nil {
		return err
	}
	return a.patchDiscordClarificationMessage(ctx, token, entry.channelID, entry.messageID, payload)
}

func (a *Adapter) handleOwnerQuestionComponent(ctx context.Context, interaction *interactionPayload) bool {
	if interaction == nil {
		return false
	}
	cb, ok := kitclarify.ParseOwnerQuestionCallback(interaction.Data.CustomID)
	if !ok {
		return false
	}
	actor := interaction.actorID()
	if !a.isOwnerActorID(actor) {
		a.ackInteraction(ctx, interaction)
		return true
	}
	var msgChannelID, deliveryMsgID string
	if interaction.Message != nil {
		deliveryMsgID = interaction.Message.ID
		msgChannelID = interaction.Message.ChannelID
	}
	if msgChannelID == "" {
		msgChannelID = interaction.ChannelID
	}

	a.ownerQuestionsMu.Lock()
	entry := a.ownerQuestions[cb.TokenID]
	if entry != nil && cb.Op == kitclarify.OwnerQuestionOpAnswer {
		if a.ownerQuestionAwait == nil {
			a.ownerQuestionAwait = make(map[string]string)
		}
		a.ownerQuestionAwait[msgChannelID+":"+actor] = cb.TokenID
	}
	a.ownerQuestionsMu.Unlock()

	if entry == nil {
		a.clearStaleDiscordClarificationComponents(ctx, msgChannelID, deliveryMsgID)
		a.ackInteractionEphemeral(ctx, interaction, "This question is no longer open")
		return true
	}
	if cb.Op == kitclarify.OwnerQuestionOpCancel {
		if a.ownerQuestionResolver != nil {
			if err := a.ownerQuestionResolver.CancelOwnerQuestion(ctx, cb.TokenID); err != nil {
				if a.logger != nil {
					a.logger.WarnContext(ctx, "cancel owner question failed", "component", "discord", "token_id", cb.TokenID, "error", err)
				}
				a.ackInteractionEphemeral(ctx, interaction, "Could not cancel that question")
				return true
			}
		}
		a.ackInteractionEphemeral(ctx, interaction, "Question cancelled")
		return true
	}
	persona := strings.TrimSpace(entry.prompt.PersonaName)
	if persona == "" {
		persona = "worker"
	}
	a.ackInteractionEphemeral(ctx, interaction, "Send your answer for "+persona)
	return true
}

func (a *Adapter) ownerQuestionHeld(ctx context.Context, msg *messagePayload, envelope *runtimeingress.IngressEnvelope, bindingChannel string) bool {
	if a.ownerQuestionResolver == nil || msg == nil || envelope == nil {
		return false
	}
	if msg.isForward() || principal.ParseClass(envelope.PrincipalClass) != principal.ClassOwner {
		return false
	}
	text := ""
	if len(envelope.Parts) > 0 {
		if envelope.Parts[0].Source == runtimeingress.PartSourceRelayed {
			return false
		}
		text = envelope.Parts[0].Text
	}
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return false
	}
	actorKey := msg.ChannelID + ":" + msg.Author.ID
	var targetToken string
	var sessionMatches []string
	var multiWarning bool

	a.ownerQuestionsMu.Lock()
	if msg.MessageReference != nil && msg.MessageReference.MessageID != "" {
		if tok, ok := a.ownerQuestionByMsg[msg.MessageReference.MessageID]; ok {
			if entry := a.ownerQuestions[tok]; entry != nil && entry.channelID == msg.ChannelID {
				targetToken = tok
			}
		}
	}
	if targetToken == "" {
		if tok, ok := a.ownerQuestionAwait[actorKey]; ok {
			if entry := a.ownerQuestions[tok]; entry != nil && entry.channelID == msg.ChannelID {
				targetToken = tok
			} else {
				delete(a.ownerQuestionAwait, actorKey)
			}
		}
	}
	if targetToken == "" {
		for tok, entry := range a.ownerQuestions {
			if entry == nil {
				continue
			}
			if entry.prompt.ParentSessionID == envelope.ConversationID || entry.channelID == msg.ChannelID || entry.channelID == bindingChannel {
				sessionMatches = append(sessionMatches, tok)
			}
		}
		if len(sessionMatches) == 1 {
			targetToken = sessionMatches[0]
		} else if len(sessionMatches) > 1 {
			multiWarning = true
		}
	}
	a.ownerQuestionsMu.Unlock()

	if multiWarning {
		if token, err := a.tokenRef.Resolve(); err == nil {
			payload, mErr := json.Marshal(map[string]any{
				"content":          "Multiple worker questions are open. Reply directly to the specific question card or click Answer first.",
				"flags":            suppressEmbedsFlags,
				"allowed_mentions": map[string]any{"parse": []string{}},
			})
			if mErr == nil {
				call, cancel := context.WithTimeout(ctx, restTimeout)
				defer cancel()
				endpoint := a.restBase + "/channels/" + msg.ChannelID + "/messages"
				if req, rErr := http.NewRequestWithContext(call, http.MethodPost, endpoint, bytes.NewReader(payload)); rErr == nil {
					req.Header.Set("Authorization", "Bot "+token)
					req.Header.Set("Content-Type", "application/json")
					if resp, dErr := a.httpClient.Do(req); dErr == nil {
						_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, approvalHTTPBytes))
						_ = resp.Body.Close()
					}
				}
			}
		}
		return true
	}
	if targetToken == "" {
		return false
	}
	resolvedBy := principal.Namespaced(principal.ChannelDiscord, msg.Author.ID)
	if err := a.ownerQuestionResolver.AnswerOwnerQuestion(ctx, targetToken, trimmed, resolvedBy); err != nil {
		return false
	}
	a.ownerQuestionsMu.Lock()
	delete(a.ownerQuestionAwait, actorKey)
	a.ownerQuestionsMu.Unlock()
	return true
}
