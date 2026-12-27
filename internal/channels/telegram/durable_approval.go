package telegram

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/anggasct/aura/internal/channels/kit/approval"
	"github.com/anggasct/aura/internal/platform/durable"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/turn"
)

func (a *Adapter) SetDurableApproval(store durable.ApprovalCardStore, resolver durable.ApprovalResolver) {
	if a == nil {
		return
	}
	a.durableStore = store
	a.durableResolver = resolver
}

func (a *Adapter) clockNow() time.Time {
	if a != nil && a.now != nil {
		return a.now()
	}
	return time.Now()
}

func (a *Adapter) HasOwnerApprovalRoute() bool {
	if a == nil {
		return false
	}
	_, ok := a.ownerChatID()
	return ok
}

func (a *Adapter) CanOpenDurableApproval(origin turn.Origin, replyContext json.RawMessage, class principal.Class) bool {
	if a == nil || a.account == nil {
		return false
	}
	if origin == turn.Origin("telegram:"+a.account.Name) && class == principal.ClassOwner {
		var ref replyReference
		if len(replyContext) > 0 && json.Unmarshal(replyContext, &ref) == nil && ref.ChatID != 0 {
			return true
		}
	}
	return a.HasOwnerApprovalRoute()
}

func (a *Adapter) OpenDurableApprovalCard(ctx context.Context, req *toolbroker.DurableApprovalOpenRequest, tokenID string) (*durable.ApprovalCard, error) {
	if a == nil || a.account == nil || req == nil || req.Prompt == nil {
		return nil, approvalUnavailable("telegram durable approval adapter is not configured")
	}
	token, ok := a.botToken()
	if !ok {
		return nil, approvalUnavailable("approval token is unavailable")
	}

	inOriginChat := req.Origin == turn.Origin("telegram:"+a.account.Name) && req.RequesterClass == principal.ClassOwner
	var dest destination
	var ownerActor string
	if inOriginChat {
		var ref replyReference
		if len(req.ReplyContext) > 0 && json.Unmarshal(req.ReplyContext, &ref) == nil && ref.ChatID != 0 {
			dest = destination{chatID: ref.ChatID, threadID: ref.ThreadID}
			if ref.FromID != 0 {
				ownerActor = strconv.FormatInt(ref.FromID, 10)
			}
		}
	}
	if dest.chatID == 0 || ownerActor == "" {
		ownerChat, hasOwner := a.ownerChatID()
		if !hasOwner {
			return nil, approvalUnavailable("owner has no telegram identity")
		}
		if ownerActor == "" {
			ownerActor = strconv.FormatInt(ownerChat, 10)
		}
		if dest.chatID == 0 {
			dest = destination{chatID: ownerChat}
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
	} else if !inOriginChat && approval.OffersStandingGrant(prompt, req.RequesterClass, approval.StandingOffer{Grants: a.access.Grants, TTL: a.access.StandingGrantTTL}) {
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

	var entitiesJSON string
	if len(built.entities) > 0 {
		if encoded, mErr := json.Marshal(built.entities); mErr == nil {
			entitiesJSON = string(encoded)
		}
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

	scope := scopeOf(dest)
	isDoc := len(built.fileBody) > 0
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
		Channel:                durable.ApprovalChannelTelegram,
		AccountName:            a.account.Name,
		OwnerActor:             ownerActor,
		ScopeA:                 scope[0],
		ScopeB:                 scope[1],
		RequesterDestJSON:      string(req.ReplyContext),
		DeliveryChannel:        strconv.FormatInt(dest.chatID, 10),
		IsDocument:             isDoc,
		CardText:               built.text,
		CardEntitiesJSON:       entitiesJSON,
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

	rows := durableTelegramButtons(card.TokenID, built.buttons, scoped || standing, fullView)
	call, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	var sent sentMessage
	if isDoc {
		sent, err = a.bot.sendDocument(call, token, &sendDocumentRequest{
			ChatID:          dest.chatID,
			MessageThreadID: dest.threadID,
			Caption:         built.text,
			CaptionEntities: built.entities,
			ReplyMarkup:     &inlineKeyboard{Rows: rows},
			FileName:        built.fileName,
			FileBody:        built.fileBody,
		})
	} else {
		sent, err = a.bot.sendMessage(call, token, &sendMessageRequest{
			ChatID:             dest.chatID,
			MessageThreadID:    dest.threadID,
			Text:               built.text,
			Entities:           built.entities,
			ReplyMarkup:        &inlineKeyboard{Rows: rows},
			LinkPreviewOptions: previewsDisabled(),
		})
	}
	if err != nil {
		sendErr := cardSendError(err)
		if a.durableStore != nil && !fault.HasCode(sendErr, ErrorCodeDeliveryAmbiguous) {
			_ = a.durableStore.DeleteOpeningCard(ctx, card.TokenID)
		}
		return nil, sendErr
	}
	if sent.MessageID == 0 {
		return nil, deliveryAmbiguous("approval card post has no message id")
	}
	msgID := strconv.FormatInt(sent.MessageID, 10)
	card.DeliveryMessageID = msgID
	card.State = durable.ApprovalCardStatePending
	if a.durableStore != nil {
		if err := a.durableStore.MarkCardPending(ctx, card.TokenID, card.DeliveryChannel, msgID); err != nil {
			return nil, err
		}
	}
	return card, nil
}

func durableTelegramButtons(tokenID string, buttons approval.CardButtons, hasStanding, fullView bool) [][]inlineButton {
	if buttons.Approve == "" || buttons.Reject == "" {
		buttons = approval.RenderButtons(nil, 0)
	}
	row := []inlineButton{{
		Text:         buttons.Approve,
		CallbackData: approval.DurableCallbackData(tokenID, approval.ActionApprove),
	}}
	if hasStanding && buttons.Standing != "" {
		row = append(row, inlineButton{
			Text:         buttons.Standing,
			CallbackData: approval.DurableCallbackData(tokenID, approval.ActionStanding),
		})
	}
	row = append(row, inlineButton{
		Text:         buttons.Reject,
		CallbackData: approval.DurableCallbackData(tokenID, approval.ActionReject),
	})
	rows := [][]inlineButton{row}
	if fullView {
		rows = append(rows, []inlineButton{{
			Text:         approval.FullViewButtonLabel,
			CallbackData: approval.DurableCallbackData(tokenID, approval.ActionFullView),
		}})
	}
	return rows
}

func (a *Adapter) OpenSiblingApprovalCard(ctx context.Context, card *durable.ApprovalCard) (*durable.ApprovalDelivery, error) {
	if a == nil || a.account == nil || card == nil || card.TokenID == "" {
		return nil, approvalUnavailable("telegram durable approval adapter is not configured")
	}
	token, ok := a.botToken()
	if !ok {
		return nil, approvalUnavailable("approval token is unavailable")
	}
	ownerChat, hasOwner := a.ownerChatID()
	if !hasOwner {
		return nil, approvalUnavailable("owner has no telegram identity")
	}
	persona := a.cardPersona(card.PersonaID)
	buttons := approval.RenderButtons(&persona, card.StandingTTL)
	hasStanding := card.StandingAllowed || card.ScopedGrantKey != ""
	if card.ScopedGrantLabel != "" {
		buttons.Standing = card.ScopedGrantLabel
	}
	rows := durableTelegramButtons(card.TokenID, buttons, hasStanding, card.FullArgumentsText != nil)
	text := card.CardText
	if text == "" {
		text = card.ToolName
	}
	call, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	sent, err := a.bot.sendMessage(call, token, &sendMessageRequest{
		ChatID:             ownerChat,
		Text:               text,
		ReplyMarkup:        &inlineKeyboard{Rows: rows},
		LinkPreviewOptions: previewsDisabled(),
	})
	if err != nil {
		return nil, cardSendError(err)
	}
	if sent.MessageID == 0 {
		return nil, deliveryAmbiguous("approval card post has no message id")
	}
	chatStr := strconv.FormatInt(ownerChat, 10)
	return &durable.ApprovalDelivery{
		ID:          "sibling:telegram:" + a.account.Name + ":" + card.TokenID,
		TokenID:     card.TokenID,
		Surface:     durable.ApprovalChannelTelegram,
		AccountName: a.account.Name,
		OwnerActor:  chatStr,
		ScopeA:      chatStr,
		ScopeB:      "",
		MessageID:   strconv.FormatInt(sent.MessageID, 10),
		CreatedAt:   a.clockNow().UTC(),
	}, nil
}

func (a *Adapter) CloseDurableApprovalCard(ctx context.Context, card *durable.ApprovalCard) error {
	if a == nil {
		return fault.New(ErrorCodeInvalidArgument, "telegram adapter is not initialized")
	}
	if card == nil || card.DeliveryChannel == "" || card.DeliveryMessageID == "" {
		return nil
	}
	token, ok := a.botToken()
	if !ok {
		return approvalUnavailable("approval token is unavailable")
	}
	chatID, err := strconv.ParseInt(card.DeliveryChannel, 10, 64)
	if err != nil {
		return err
	}
	msgID, err := strconv.ParseInt(card.DeliveryMessageID, 10, 64)
	if err != nil {
		return err
	}
	var entities []messageEntity
	if card.CardEntitiesJSON != "" {
		_ = json.Unmarshal([]byte(card.CardEntitiesJSON), &entities)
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
	})
	call, cancel := context.WithTimeout(ctx, noticeTimeout)
	defer cancel()
	if card.IsDocument {
		err = a.bot.editMessageCaption(call, token, &editMessageCaptionRequest{
			ChatID:          chatID,
			MessageID:       msgID,
			Caption:         card.CardText + "\n" + line,
			CaptionEntities: entities,
			ReplyMarkup:     &inlineKeyboard{Rows: [][]inlineButton{}},
		})
	} else {
		_, err = a.bot.editMessageText(call, token, &editMessageTextRequest{
			ChatID:             chatID,
			MessageID:          msgID,
			Text:               card.CardText + "\n" + line,
			Entities:           entities,
			ReplyMarkup:        &inlineKeyboard{Rows: [][]inlineButton{}},
			LinkPreviewOptions: previewsDisabled(),
		})
	}
	if isPermanentTelegramCloseError(err) {
		return nil
	}
	return err
}

func isPermanentTelegramCloseError(err error) bool {
	if err == nil {
		return false
	}
	apiErr, ok := apiErrorOf(err)
	if !ok {
		return false
	}
	return apiErr.Status == http.StatusNotFound || apiErr.EditNotFound || apiErr.EditNotModified
}

func (a *Adapter) resolveDurableCallback(ctx context.Context, query *callbackQuery, tokenID, action string) (resolved bool, notice string) {
	if query == nil || query.ID == "" || query.From == nil || query.From.ID <= 0 || query.From.IsBot || query.Message == nil || query.Message.Chat.ID == 0 {
		return false, ""
	}
	if a.durableStore == nil || a.durableResolver == nil {
		return false, ""
	}
	if !a.approvals.NoteSeen(query.ID) {
		return false, ""
	}
	actor := strconv.FormatInt(query.From.ID, 10)
	dest := query.Message.destination()
	scope := scopeOf(dest)

	if action == approval.ActionFullView {
		return a.handleDurableFullViewCallback(ctx, tokenID, actor, dest, scope)
	}

	card, found, err := a.durableStore.GetCardByToken(ctx, tokenID)
	if err != nil || !found {
		return false, ""
	}
	durableAction, ok := approval.DurableActionForCallback(action, card)
	if !ok {
		return false, ""
	}
	msgID := ""
	if query.Message.MessageID != 0 {
		msgID = strconv.FormatInt(query.Message.MessageID, 10)
	}
	_, resolveErr := a.durableResolver.Resolve(ctx, &durable.ResolveApprovalCardRequest{
		TokenID:           tokenID,
		Action:            durableAction,
		Channel:           durable.ApprovalChannelTelegram,
		AccountName:       a.AccountName(),
		Actor:             actor,
		Scope:             scope,
		DeliveryMessageID: msgID,
		ResolvedBy:        principal.Namespaced(principal.ChannelTelegram, actor),
		CheckChannelAuth:  true,
	})
	if resolveErr == nil {
		return true, ""
	}
	switch {
	case fault.HasCode(resolveErr, durablesqlite.ErrorCodeApprovalConsumed):
		notice = "This approval was already resolved."
	case fault.HasCode(resolveErr, durablesqlite.ErrorCodeApprovalExpired):
		notice = "This approval has expired."
	case fault.HasCode(resolveErr, durablesqlite.ErrorCodeRunTerminal):
		notice = "This request was cancelled."
	default:
		return false, ""
	}
	if latest, found, getErr := a.durableStore.GetCardByToken(ctx, tokenID); getErr == nil && found && !latest.DeliveryClosed {
		if latest.DeliveryChannel == "" {
			latest.DeliveryChannel = strconv.FormatInt(query.Message.Chat.ID, 10)
		}
		if latest.DeliveryMessageID == "" && msgID != "" {
			latest.DeliveryMessageID = msgID
		}
		if latest.DeliveryMessageID != "" {
			if closeErr := a.CloseDurableApprovalCard(ctx, latest); closeErr == nil {
				_ = a.durableStore.MarkDeliveryClosed(ctx, tokenID)
			}
		}
	}
	return true, notice
}

func (a *Adapter) isAuthorizedFullViewCard(ctx context.Context, card *durable.ApprovalCard, actor string, scope [2]string) bool {
	if card.Channel == durable.ApprovalChannelTelegram &&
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
		if d.Surface == durable.ApprovalChannelTelegram &&
			d.AccountName == a.AccountName() &&
			d.OwnerActor == actor &&
			d.ScopeA == scope[0] &&
			d.ScopeB == scope[1] {
			return true
		}
	}
	return false
}

func (a *Adapter) handleDurableFullViewCallback(ctx context.Context, tokenID, actor string, dest destination, scope [2]string) (resolved bool, notice string) {
	card, found, err := a.durableStore.GetCardByToken(ctx, tokenID)
	if err != nil || !found {
		return false, ""
	}
	if !a.isAuthorizedFullViewCard(ctx, card, actor, scope) {
		return false, ""
	}
	if (card.State != durable.ApprovalCardStateOpening && card.State != durable.ApprovalCardStatePending) ||
		!a.clockNow().UTC().Before(card.ExpiresAt) ||
		card.FullArgumentsText == nil {
		return false, ""
	}
	token, ok := a.botToken()
	if !ok {
		return false, ""
	}
	fileName, fileBody, ok := approval.FullArgumentsAttachment(card.ToolName, card.ToolVersion, card.ArgumentsDigest, card.PreviewDigest, *card.FullArgumentsText)
	if !ok {
		return false, ""
	}
	caption := approval.FullViewNotice(fileName, card.ArgumentsDigest)
	call, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	_, err = a.bot.sendDocument(call, token, &sendDocumentRequest{
		ChatID:          dest.chatID,
		MessageThreadID: dest.threadID,
		Caption:         caption,
		FileName:        fileName,
		FileBody:        fileBody,
	})
	return err == nil, ""
}

func (a *Adapter) answerCallbackWithText(ctx context.Context, query *callbackQuery, text string) {
	if query == nil || query.ID == "" {
		return
	}
	if text == "" {
		a.answerCallback(ctx, query)
		return
	}
	token, ok := a.botToken()
	if !ok {
		return
	}
	call, cancel := context.WithTimeout(ctx, noticeTimeout)
	defer cancel()
	if err := a.bot.answerCallbackQueryWithText(call, token, query.ID, text); err != nil {
		a.logger.WarnContext(ctx, "callback answer with text failed", "component", "telegram", "account", a.account.Name)
	}
}

func (a *Adapter) SendDigestMessage(ctx context.Context, text string, buttons []approval.InlineButton) error {
	if a == nil || a.bot == nil {
		return fault.New(ErrorCodeInvalidArgument, "telegram adapter is not initialized")
	}
	chatID, ok := a.ownerChatID()
	if !ok || chatID == 0 {
		return nil
	}
	token, ok := a.botToken()
	if !ok {
		return approvalUnavailable("telegram bot token is unavailable")
	}
	var markup *inlineKeyboard
	if len(buttons) > 0 {
		rows := make([][]inlineButton, 0, len(buttons))
		for _, btn := range buttons {
			if btn.Label == "" || btn.CallbackData == "" {
				continue
			}
			rows = append(rows, []inlineButton{{Text: btn.Label, CallbackData: btn.CallbackData}})
		}
		if len(rows) > 0 {
			markup = &inlineKeyboard{Rows: rows}
		}
	}
	_, err := a.bot.sendMessage(ctx, token, &sendMessageRequest{
		ChatID:             chatID,
		Text:               text,
		ReplyMarkup:        markup,
		LinkPreviewOptions: previewsDisabled(),
	})
	return err
}

func approvalPromptFromToolBroker(p *toolbroker.ApprovalPrompt) *approval.Prompt {
	if p == nil {
		return nil
	}
	return &approval.Prompt{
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
