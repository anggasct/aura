package discord

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"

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
