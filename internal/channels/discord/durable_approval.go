package discord

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"time"

	"github.com/anggasct/aura/internal/channels/kit/approval"
	"github.com/anggasct/aura/internal/platform/durable"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	callbackChannelMessage = 4
	ephemeralMessageFlag   = 1 << 6
)

func (a *Adapter) SetDurableApproval(store durable.ApprovalCardStore, resolver durable.ApprovalResolver) {
	if a == nil {
		return
	}
	a.durableStore = store
	a.durableResolver = resolver
}

func (a *Adapter) AccountName() string {
	if a == nil || a.account == nil {
		return ""
	}
	return a.account.Name
}

func (a *Adapter) HasOwnerApprovalRoute() bool {
	if a == nil || a.owners == nil {
		return false
	}
	return len(a.owners.OwnerExternalIDs(principal.ChannelDiscord)) > 0
}

func (a *Adapter) CanOpenDurableApproval(origin turn.Origin, replyContext json.RawMessage, class principal.Class) bool {
	if a == nil || a.account == nil {
		return false
	}
	if origin == turn.Origin("discord:"+a.account.Name) && class == principal.ClassOwner {
		var ref replyReference
		if len(replyContext) > 0 && json.Unmarshal(replyContext, &ref) == nil && ref.ChannelID != "" {
			return true
		}
	}
	return a.HasOwnerApprovalRoute()
}

func (a *Adapter) OpenDurableApprovalCard(ctx context.Context, req *toolbroker.DurableApprovalOpenRequest, tokenID string) (*durable.ApprovalCard, error) {
	if a == nil || a.account == nil || req == nil || req.Prompt == nil {
		return nil, approvalUnavailable("discord durable approval adapter is not configured")
	}
	token, err := a.tokenRef.Resolve()
	if err != nil {
		return nil, approvalUnavailable("approval token is unavailable")
	}

	inOriginChat := req.Origin == turn.Origin("discord:"+a.account.Name) && req.RequesterClass == principal.ClassOwner
	var channelID, guildID, ownerActor string
	if inOriginChat {
		var ref replyReference
		if len(req.ReplyContext) > 0 && json.Unmarshal(req.ReplyContext, &ref) == nil && ref.ChannelID != "" {
			channelID = ref.ChannelID
			guildID = ref.GuildID
			ownerActor = ref.AuthorID
		}
	}
	if channelID == "" || ownerActor == "" {
		owners := a.owners.OwnerExternalIDs(principal.ChannelDiscord)
		if len(owners) == 0 {
			return nil, approvalUnavailable("owner has no discord identity")
		}
		if ownerActor == "" {
			ownerActor = owners[0]
		}
		if channelID == "" {
			dmChannel, dmErr := a.ownerDMChannel(ctx, token, ownerActor)
			if dmErr != nil {
				return nil, approvalUnavailable("owner dm channel is unavailable")
			}
			channelID = dmChannel
			guildID = ""
		}
	}

	prompt := approvalPromptFromToolBroker(req.Prompt)
	definition := a.cardPersona(req.AgentID)

	scoped := inOriginChat && approval.OffersScopedGrant(prompt, a.access.ScopedGrants)
	standing := false
	var standingTTL time.Duration
	scopedKey := ""
	scopedLabel := ""
	if scoped {
		scopedKey = prompt.ScopedGrantKey
		scopedLabel = prompt.ScopedGrantLabel
	} else if !inOriginChat && a.offersStandingGrant(prompt, req.RequesterClass) {
		standing = true
		standingTTL = a.access.StandingGrantTTL
	}

	if prompt.Ask != nil && !standing {
		prompt.Ask.Every = ""
	}
	built, err := a.buildToolCard(prompt, &definition, scoped || standing, scopedLabel)
	if err != nil {
		return nil, err
	}

	fullView := prompt.FullViewRequired || len(built.fileBody) > 0
	var fullArgsPtr *string
	if fullView {
		if v := cmp.Or(prompt.FullArguments, prompt.Arguments); v != "" {
			fullArgsPtr = &v
		}
	}

	var assessmentJSON string
	if req.Prompt.ReviewerAssessment != nil {
		if encoded, mErr := json.Marshal(req.Prompt.ReviewerAssessment); mErr == nil {
			assessmentJSON = string(encoded)
		}
	}

	var askJSON string
	if prompt.Ask != nil {
		if encoded, mErr := json.Marshal(prompt.Ask); mErr == nil && len(encoded) <= durable.MaxApprovalAskJSONBytes {
			askJSON = string(encoded)
		}
	}

	card := &durable.ApprovalCard{
		TokenID:                tokenID,
		ApprovalID:             req.ApprovalID,
		RunKey:                 req.RunKey,
		SignalName:             req.SignalName,
		SessionID:              req.Prompt.SessionID,
		TurnID:                 req.Prompt.TurnID,
		ToolName:               req.Prompt.ToolName,
		ToolVersion:            req.Prompt.ToolVersion,
		ArgumentsDigest:        req.Prompt.ArgumentsDigest,
		PreviewDigest:          req.Prompt.PreviewDigest,
		Requester:              req.Prompt.PrincipalID,
		RequesterClass:         string(req.RequesterClass),
		PersonaID:              req.AgentID,
		Channel:                durable.ApprovalChannelDiscord,
		AccountName:            a.account.Name,
		OwnerActor:             ownerActor,
		ScopeA:                 guildID,
		ScopeB:                 channelID,
		RequesterDestJSON:      string(req.ReplyContext),
		DeliveryChannel:        channelID,
		CardText:               built.content,
		FullArgumentsText:      fullArgsPtr,
		ReasonCode:             req.Prompt.ReasonCode,
		RiskClass:              req.Prompt.RiskClass,
		FreshApproval:          req.Prompt.FreshApproval,
		TaintSource:            req.Prompt.TaintSource,
		StandingAllowed:        standing,
		StandingTTL:            standingTTL,
		ScopedGrantKey:         scopedKey,
		ScopedGrantLabel:       scopedLabel,
		State:                  durable.ApprovalCardStateOpening,
		ReviewerAssessmentJSON: assessmentJSON,
		AskJSON:                askJSON,
		CreatedAt:              req.OpenedAt.UTC(),
		ExpiresAt:              req.ExpiresAt.UTC(),
	}

	if a.durableStore != nil {
		existing, found, getErr := a.durableStore.GetCardByApprovalID(ctx, req.ApprovalID)
		if getErr != nil {
			return nil, getErr
		}
		if found {
			if existing.State != durable.ApprovalCardStateOpening {
				return existing, nil
			}
			card.TokenID = existing.TokenID
		} else {
			type parkedLimitedStore interface {
				CreateCardWithParkedLimit(ctx context.Context, card *durable.ApprovalCard, maxParked int) error
			}
			var createErr error
			if limited, ok := a.durableStore.(parkedLimitedStore); ok && req.MaxParkedRunsPerOwner > 0 {
				createErr = limited.CreateCardWithParkedLimit(ctx, card, req.MaxParkedRunsPerOwner)
			} else {
				createErr = a.durableStore.CreateCard(ctx, card)
			}
			if createErr != nil {
				return nil, createErr
			}
		}
	}

	components := durableDiscordButtons(card.TokenID, built.buttons, scoped || standing, fullView)
	msgID, postErr := a.postDurableApprovalCard(ctx, token, channelID, built.content, components, built.fileName, built.fileBody)
	if postErr != nil {
		if a.durableStore != nil && !fault.HasCode(postErr, ErrorCodeDeliveryAmbiguous) {
			_ = a.durableStore.DeleteOpeningCard(ctx, card.TokenID)
		}
		return nil, postErr
	}
	card.DeliveryMessageID = msgID
	card.State = durable.ApprovalCardStatePending
	if a.durableStore != nil {
		if err := a.durableStore.MarkCardPending(ctx, card.TokenID, channelID, msgID); err != nil {
			return nil, err
		}
	}
	return card, nil
}

func durableDiscordButtons(tokenID string, labels approval.CardButtons, hasStanding, fullView bool) []componentPayload {
	if labels.Approve == "" || labels.Reject == "" {
		labels = approval.RenderButtons(nil, 0)
	}
	buttons := []buttonPayload{{
		Type:     componentButton,
		Style:    buttonStyleDanger,
		Label:    labels.Approve,
		CustomID: approval.DurableCallbackData(tokenID, approval.ActionApprove),
	}}
	if hasStanding && labels.Standing != "" {
		buttons = append(buttons, buttonPayload{
			Type:     componentButton,
			Style:    buttonStyleDanger,
			Label:    labels.Standing,
			CustomID: approval.DurableCallbackData(tokenID, approval.ActionStanding),
		})
	}
	buttons = append(buttons, buttonPayload{
		Type:     componentButton,
		Style:    buttonStylePrimary,
		Label:    labels.Reject,
		CustomID: approval.DurableCallbackData(tokenID, approval.ActionReject),
	})
	if fullView {
		buttons = append(buttons, buttonPayload{
			Type:     componentButton,
			Style:    buttonStylePrimary,
			Label:    approval.FullViewButtonLabel,
			CustomID: approval.DurableCallbackData(tokenID, approval.ActionFullView),
		})
	}
	return []componentPayload{{Type: componentActionRow, Components: buttons}}
}

func (a *Adapter) postDurableApprovalCard(ctx context.Context, token, channelID, content string, components []componentPayload, fileName string, fileBody []byte) (string, error) {
	payload, err := json.Marshal(map[string]any{
		"content":          content,
		"flags":            suppressEmbedsFlags,
		"components":       components,
		"allowed_mentions": map[string]any{"parse": []string{}},
	})
	if err != nil {
		return "", fault.New(ErrorCodeProtocolInvalid, "approval card is not serializable")
	}
	bodyBytes := payload
	contentType := "application/json"
	if len(fileBody) > 0 {
		var upload bytes.Buffer
		writer := multipart.NewWriter(&upload)
		if err := writer.WriteField("payload_json", string(payload)); err != nil {
			return "", fault.New(ErrorCodeProtocolInvalid, "approval card is not serializable")
		}
		part, err := writer.CreateFormFile("files[0]", fileName)
		if err != nil {
			return "", fault.New(ErrorCodeProtocolInvalid, "approval upload part is not writable")
		}
		if _, err := part.Write(fileBody); err != nil {
			return "", fault.New(ErrorCodeProtocolInvalid, "approval upload part is not writable")
		}
		if err := writer.Close(); err != nil {
			return "", fault.New(ErrorCodeProtocolInvalid, "approval upload body is not serializable")
		}
		bodyBytes = upload.Bytes()
		contentType = writer.FormDataContentType()
	}
	endpoint := a.restBase + "/channels/" + channelID + "/messages"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bot "+token)
	req.Header.Set("Content-Type", contentType)
	resp, err := a.httpClient.Do(req)
	if err != nil {
		return "", deliveryAmbiguous("approval card post transport error")
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, approvalHTTPBytes))
	if err != nil {
		return "", deliveryAmbiguous("approval card post response unreadable")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fault.New(ErrorCodeDeliveryFailed, "approval card post did not succeed")
	}
	var message struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(body, &message); err != nil || message.ID == "" {
		return "", deliveryAmbiguous("approval card post has no message id")
	}
	return message.ID, nil
}

func (a *Adapter) OpenSiblingApprovalCard(ctx context.Context, card *durable.ApprovalCard) (*durable.ApprovalDelivery, error) {
	if a == nil || a.account == nil || card == nil || card.TokenID == "" {
		return nil, approvalUnavailable("discord durable approval adapter is not configured")
	}
	token, err := a.tokenRef.Resolve()
	if err != nil {
		return nil, approvalUnavailable("approval token is unavailable")
	}
	owners := a.owners.OwnerExternalIDs(principal.ChannelDiscord)
	if len(owners) == 0 {
		return nil, approvalUnavailable("owner has no discord identity")
	}
	ownerActor := owners[0]
	dmChannel, err := a.ownerDMChannel(ctx, token, ownerActor)
	if err != nil {
		return nil, approvalUnavailable("owner dm channel is unavailable")
	}
	persona := a.cardPersona(card.PersonaID)
	labels := approval.RenderButtons(&persona, card.StandingTTL)
	hasStanding := card.StandingAllowed || card.ScopedGrantKey != ""
	if card.ScopedGrantLabel != "" {
		labels.Standing = card.ScopedGrantLabel
	}
	components := durableDiscordButtons(card.TokenID, labels, hasStanding, card.FullArgumentsText != nil)
	content := neutralizeMentions(card.CardText)
	if content == "" {
		content = card.ToolName
	}
	msgID, err := a.postDurableApprovalCard(ctx, token, dmChannel, content, components, "", nil)
	if err != nil {
		return nil, err
	}
	return &durable.ApprovalDelivery{
		ID:          "sibling:discord:" + a.account.Name + ":" + card.TokenID,
		TokenID:     card.TokenID,
		Surface:     durable.ApprovalChannelDiscord,
		AccountName: a.account.Name,
		OwnerActor:  ownerActor,
		ScopeA:      "",
		ScopeB:      dmChannel,
		MessageID:   msgID,
		CreatedAt:   a.clockNow().UTC(),
	}, nil
}

func (a *Adapter) CloseDurableApprovalCard(ctx context.Context, card *durable.ApprovalCard) error {
	if a == nil {
		return fault.New(ErrorCodeInvalidArgument, "discord adapter is not initialized")
	}
	if card == nil || card.DeliveryChannel == "" || card.DeliveryMessageID == "" {
		return nil
	}
	token, err := a.tokenRef.Resolve()
	if err != nil {
		return err
	}
	persona := a.cardPersona(card.PersonaID)
	at := card.ResolvedAt
	if at.IsZero() {
		at = a.clockNow()
	}
	line := approval.RenderOutcomeLine(&approval.OutcomeLineInput{
		Persona:             &persona,
		Outcome:             approval.DurableCardOutcome(card.State, card.Decision),
		StandingTTL:         card.StandingTTL,
		ScopedGrantLabel:    card.ScopedGrantLabel,
		At:                  at,
		Location:            a.ownerLoc,
		ResolvedSurface:     card.ResolvedSurface,
		ResolvedDeviceLabel: card.ResolvedDeviceLabel,
		Clean:               neutralizeMentions,
	})
	return a.editDurableApprovalCard(ctx, token, card.DeliveryChannel, card.DeliveryMessageID, card.CardText+"\n"+line)
}

func (a *Adapter) editDurableApprovalCard(ctx context.Context, token, channelID, messageID, content string) error {
	payload, err := json.Marshal(map[string]any{
		"content":          content,
		"components":       []componentPayload{},
		"flags":            suppressEmbedsFlags,
		"allowed_mentions": map[string]any{"parse": []string{}},
	})
	if err != nil {
		return fault.New(ErrorCodeProtocolInvalid, "approval card edit is not serializable")
	}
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
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, approvalHTTPBytes))
	_ = resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fault.New(ErrorCodeDeliveryFailed, "approval card edit did not succeed")
	}
	return nil
}

func (a *Adapter) resolveDurableClick(ctx context.Context, interaction *interactionPayload, tokenID, action string) {
	if a.durableStore == nil || a.durableResolver == nil {
		a.ackInteraction(ctx, interaction)
		return
	}
	if !a.approvals.NoteSeen(interaction.ID) {
		a.ackInteraction(ctx, interaction)
		return
	}
	actor := interaction.actorID()
	scope := [2]string{interaction.GuildID, interaction.ChannelID}

	if action == approval.ActionFullView {
		a.handleDurableFullViewClick(ctx, interaction, tokenID, actor, scope)
		return
	}

	card, found, err := a.durableStore.GetCardByToken(ctx, tokenID)
	if err != nil || !found {
		a.ackInteraction(ctx, interaction)
		return
	}
	durableAction, ok := approval.DurableActionForCallback(action, card)
	if !ok {
		a.ackInteraction(ctx, interaction)
		return
	}
	msgID := ""
	if interaction.Message != nil {
		msgID = interaction.Message.ID
	}
	_, resolveErr := a.durableResolver.Resolve(ctx, &durable.ResolveApprovalCardRequest{
		TokenID:           tokenID,
		Action:            durableAction,
		Channel:           durable.ApprovalChannelDiscord,
		AccountName:       a.AccountName(),
		Actor:             actor,
		Scope:             scope,
		DeliveryMessageID: msgID,
		ResolvedBy:        principal.Namespaced(principal.ChannelDiscord, actor),
		CheckChannelAuth:  true,
	})
	if resolveErr == nil {
		a.ackInteraction(ctx, interaction)
		return
	}
	var notice string
	switch {
	case fault.HasCode(resolveErr, durablesqlite.ErrorCodeApprovalConsumed):
		notice = "This approval was already resolved."
	case fault.HasCode(resolveErr, durablesqlite.ErrorCodeApprovalExpired):
		notice = "This approval has expired."
	case fault.HasCode(resolveErr, durablesqlite.ErrorCodeRunTerminal):
		notice = "This request was cancelled."
	default:
		a.ackInteraction(ctx, interaction)
		return
	}
	a.respondInteractionEphemeral(ctx, interaction, notice, "", nil)
	if latest, found, getErr := a.durableStore.GetCardByToken(ctx, tokenID); getErr == nil && found && !latest.DeliveryClosed {
		if latest.DeliveryChannel == "" {
			latest.DeliveryChannel = interaction.ChannelID
		}
		if latest.DeliveryMessageID == "" {
			latest.DeliveryMessageID = msgID
		}
		if latest.DeliveryMessageID != "" {
			if closeErr := a.CloseDurableApprovalCard(ctx, latest); closeErr == nil {
				_ = a.durableStore.MarkDeliveryClosed(ctx, tokenID)
			}
		}
	}
}

func (a *Adapter) isAuthorizedFullViewCard(ctx context.Context, card *durable.ApprovalCard, actor string, scope [2]string) bool {
	if card.Channel == durable.ApprovalChannelDiscord &&
		card.AccountName == a.AccountName() &&
		card.OwnerActor == actor &&
		card.ScopeA == scope[0] &&
		card.ScopeB == scope[1] {
		return true
	}
	if a.durableStore == nil {
		return false
	}
	deliveries, err := a.durableStore.ListDeliveries(ctx, card.TokenID)
	if err != nil {
		return false
	}
	for i := range deliveries {
		d := &deliveries[i]
		if d.Surface == durable.ApprovalChannelDiscord &&
			d.AccountName == a.AccountName() &&
			d.OwnerActor == actor &&
			d.ScopeA == scope[0] &&
			d.ScopeB == scope[1] {
			return true
		}
	}
	return false
}

func (a *Adapter) handleDurableFullViewClick(ctx context.Context, interaction *interactionPayload, tokenID, actor string, scope [2]string) {
	card, found, err := a.durableStore.GetCardByToken(ctx, tokenID)
	if err != nil || !found {
		a.ackInteraction(ctx, interaction)
		return
	}
	if !a.isAuthorizedFullViewCard(ctx, card, actor, scope) {
		a.ackInteraction(ctx, interaction)
		return
	}
	if (card.State != durable.ApprovalCardStateOpening && card.State != durable.ApprovalCardStatePending) ||
		!a.clockNow().UTC().Before(card.ExpiresAt) ||
		card.FullArgumentsText == nil {
		a.ackInteraction(ctx, interaction)
		return
	}
	fileName, fileBody, ok := approval.FullArgumentsAttachment(card.ToolName, card.ToolVersion, card.ArgumentsDigest, card.PreviewDigest, *card.FullArgumentsText)
	if !ok {
		a.ackInteraction(ctx, interaction)
		return
	}
	notice := approval.FullViewNotice(fileName, card.ArgumentsDigest)
	a.respondInteractionEphemeral(ctx, interaction, notice, fileName, fileBody)
}

func (a *Adapter) respondInteractionEphemeral(ctx context.Context, interaction *interactionPayload, content, fileName string, fileBody []byte) {
	payload, err := json.Marshal(map[string]any{
		"type": callbackChannelMessage,
		"data": map[string]any{
			"content":          content,
			"flags":            ephemeralMessageFlag | suppressEmbedsFlags,
			"allowed_mentions": map[string]any{"parse": []string{}},
		},
	})
	if err != nil {
		return
	}
	bodyBytes := payload
	contentType := "application/json"
	if len(fileBody) > 0 && fileName != "" {
		var upload bytes.Buffer
		writer := multipart.NewWriter(&upload)
		if err := writer.WriteField("payload_json", string(payload)); err != nil {
			return
		}
		part, err := writer.CreateFormFile("files[0]", fileName)
		if err != nil {
			return
		}
		if _, err := part.Write(fileBody); err != nil {
			return
		}
		if err := writer.Close(); err != nil {
			return
		}
		bodyBytes = upload.Bytes()
		contentType = writer.FormDataContentType()
	}
	endpoint := a.restBase + "/interactions/" + interaction.ID + "/" + interaction.Token + "/callback"
	call, cancel := context.WithTimeout(ctx, restTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(call, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", contentType)
	resp, err := a.httpClient.Do(req)
	if err != nil {
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, approvalHTTPBytes))
	_ = resp.Body.Close()
}

func (a *Adapter) SendDigestMessage(ctx context.Context, text string, buttons []approval.InlineButton) error {
	if a == nil {
		return fault.New(ErrorCodeInvalidArgument, "discord adapter is not initialized")
	}
	if a.owners == nil {
		return nil
	}
	owners := a.owners.OwnerExternalIDs(principal.ChannelDiscord)
	if len(owners) == 0 {
		return nil
	}
	token, err := a.tokenRef.Resolve()
	if err != nil {
		return err
	}
	dmChannel, err := a.ownerDMChannel(ctx, token, owners[0])
	if err != nil {
		return err
	}
	var components []componentPayload
	if len(buttons) > 0 {
		var comps []buttonPayload
		for _, btn := range buttons {
			if btn.Label == "" || btn.CallbackData == "" || len(comps) >= 5 {
				continue
			}
			comps = append(comps, buttonPayload{
				Type:     componentButton,
				Style:    buttonStyleDanger,
				Label:    btn.Label,
				CustomID: btn.CallbackData,
			})
		}
		if len(comps) > 0 {
			components = []componentPayload{{Type: componentActionRow, Components: comps}}
		}
	}
	_, err = a.postDurableApprovalCard(ctx, token, dmChannel, neutralizeMentions(text), components, "", nil)
	return err
}

func approvalPromptFromToolBroker(p *toolbroker.ApprovalPrompt) *ApprovalPrompt {
	if p == nil {
		return nil
	}
	return &ApprovalPrompt{
		ToolName:             p.ToolName,
		ToolVersion:          p.ToolVersion,
		SessionID:            p.SessionID,
		TurnID:               p.TurnID,
		PrincipalID:          p.PrincipalID,
		Arguments:            p.Arguments,
		ArgumentsDigest:      p.ArgumentsDigest,
		PreviewDigest:        p.PreviewDigest,
		FullArguments:        p.FullArguments,
		FullViewRequired:     p.FullViewRequired,
		Network:              p.Network,
		Timeout:              p.Timeout,
		MaxOutputBytes:       p.MaxOutputBytes,
		PolicyVersion:        p.PolicyVersion,
		ReasonCode:           p.ReasonCode,
		TaintSource:          p.TaintSource,
		ExpiresAt:            p.ExpiresAt,
		StandingGrantAllowed: p.StandingGrantAllowed,
		ScopedGrantKey:       p.ScopedGrantKey,
		ScopedGrantLabel:     p.ScopedGrantLabel,
		Delegation:           p.Delegation.Clone(),
		ReviewerAssessment:   approval.FromToolBrokerAssessment(p.ReviewerAssessment),
		Ask:                  p.Ask.Clone(),
	}
}
