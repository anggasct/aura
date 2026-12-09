package telegram

import (
	"context"
	"strconv"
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
	token, ok := a.botToken()
	if !ok {
		return "", "", fault.New(ErrorCodeDeliveryUnavailable, "telegram bot token is unavailable")
	}
	chatID, threadID, err := parseTelegramScope(rec.ScopeA, rec.ScopeB)
	if err != nil {
		return "", "", err
	}
	rendered, err := kitclarify.RenderPrompt(rec)
	if err != nil {
		return "", "", err
	}
	call, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	sent, err := a.bot.sendMessage(call, token, &sendMessageRequest{
		ChatID:             chatID,
		MessageThreadID:    threadID,
		Text:               rendered.Text,
		ReplyMarkup:        clarificationKeyboard(&rendered),
		LinkPreviewOptions: previewsDisabled(),
	})
	if err != nil {
		return "", "", err
	}
	if sent.MessageID == 0 {
		return "", "", fault.New(ErrorCodeProtocolInvalid, "telegram sendMessage returned no message id")
	}
	return durable.ClarificationChannelTelegram, strconv.FormatInt(sent.MessageID, 10), nil
}

func (a *Adapter) OpenSiblingPrompt(ctx context.Context, rec *durable.PendingClarification) (*durable.ClarificationDelivery, error) {
	if a == nil || a.account == nil || rec == nil || rec.TokenID == "" {
		return nil, fault.New(ErrorCodeDeliveryUnavailable, "telegram clarification adapter is not configured")
	}
	ownerChat, hasOwner := a.ownerChatID()
	if !hasOwner {
		return nil, fault.New(ErrorCodeDeliveryUnavailable, "owner has no telegram identity")
	}
	chatStr := strconv.FormatInt(ownerChat, 10)
	clone := *rec
	clone.ScopeA = chatStr
	clone.ScopeB = ""
	_, msgID, err := a.OpenPrompt(ctx, &clone)
	if err != nil {
		return nil, err
	}
	return &durable.ClarificationDelivery{
		ID:          "sibling:telegram:" + a.account.Name + ":" + rec.TokenID,
		TokenID:     rec.TokenID,
		Surface:     durable.ClarificationChannelTelegram,
		AccountName: a.account.Name,
		OwnerActor:  chatStr,
		ScopeA:      chatStr,
		ScopeB:      "",
		MessageID:   msgID,
		CreatedAt:   a.clockNow().UTC(),
	}, nil
}

func (a *Adapter) EditPrompt(ctx context.Context, rec *durable.PendingClarification) error {
	if rec == nil || rec.DeliveryMessageID == "" {
		return nil
	}
	token, ok := a.botToken()
	if !ok {
		return fault.New(ErrorCodeDeliveryUnavailable, "telegram bot token is unavailable")
	}
	chatID, _, err := parseTelegramScope(rec.ScopeA, rec.ScopeB)
	if err != nil {
		return err
	}
	msgID, err := strconv.ParseInt(rec.DeliveryMessageID, 10, 64)
	if err != nil || msgID <= 0 {
		return fault.New(ErrorCodeInvalidArgument, "invalid telegram delivery_message_id")
	}
	rendered, err := kitclarify.RenderPrompt(rec)
	if err != nil {
		return err
	}
	call, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	_, err = a.bot.editMessageText(call, token, &editMessageTextRequest{
		ChatID:             chatID,
		MessageID:          msgID,
		Text:               rendered.Text,
		ReplyMarkup:        clarificationKeyboard(&rendered),
		LinkPreviewOptions: previewsDisabled(),
	})
	if err != nil && isTelegramEditPermanentOrNoop(err) {
		return nil
	}
	return err
}

func (a *Adapter) ClosePrompt(ctx context.Context, rec *durable.PendingClarification) error {
	if rec == nil || rec.DeliveryMessageID == "" {
		return nil
	}
	token, ok := a.botToken()
	if !ok {
		return fault.New(ErrorCodeDeliveryUnavailable, "telegram bot token is unavailable")
	}
	chatID, _, err := parseTelegramScope(rec.ScopeA, rec.ScopeB)
	if err != nil {
		return err
	}
	msgID, err := strconv.ParseInt(rec.DeliveryMessageID, 10, 64)
	if err != nil || msgID <= 0 {
		return fault.New(ErrorCodeInvalidArgument, "invalid telegram delivery_message_id")
	}
	call, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	_, err = a.bot.editMessageText(call, token, &editMessageTextRequest{
		ChatID:             chatID,
		MessageID:          msgID,
		Text:               kitclarify.RenderClosedSummary(rec),
		ReplyMarkup:        &inlineKeyboard{Rows: [][]inlineButton{}},
		LinkPreviewOptions: previewsDisabled(),
	})
	if err != nil && isTelegramEditPermanentOrNoop(err) {
		return nil
	}
	return err
}

func (a *Adapter) handleClarificationCallback(ctx context.Context, query *callbackQuery) (handled bool, toast string) {
	if query == nil || query.ID == "" || query.From == nil || query.From.ID <= 0 || query.From.IsBot || query.Message == nil || query.Message.Chat.ID == 0 {
		return false, ""
	}
	cb, ok := kitclarify.ParseCallback(query.Data)
	if !ok {
		return false, ""
	}
	if a.clarificationResolver == nil {
		return true, ""
	}
	scope := scopeOf(query.Message.destination())
	actor := strconv.FormatInt(query.From.ID, 10)
	_, err := a.clarificationResolver.HandleCallback(ctx, &durable.HandleClarificationCallbackRequest{
		TokenID:           cb.TokenID,
		Op:                cb.Op,
		QuestionIndex:     cb.QuestionIndex,
		OptionIndex:       cb.OptionIndex,
		Channel:           durable.ClarificationChannelTelegram,
		AccountName:       a.account.Name,
		Actor:             actor,
		Scope:             scope,
		DeliveryMessageID: strconv.FormatInt(query.Message.MessageID, 10),
		ResolvedBy:        principal.Namespaced(principal.ChannelTelegram, actor),
		CheckChannelAuth:  true,
	})
	if err == nil {
		return true, ""
	}
	switch {
	case fault.HasCode(err, durablesqlite.ErrorCodeClarificationDenied),
		fault.HasCode(err, durablesqlite.ErrorCodeClarificationNotFound):
		return true, ""
	case fault.HasCode(err, durablesqlite.ErrorCodeClarificationConsumed):
		a.clearStaleClarificationKeyboard(ctx, query.Message.Chat.ID, query.Message.MessageID)
		return true, "This question was already answered"
	case fault.HasCode(err, durablesqlite.ErrorCodeClarificationExpired):
		a.clearStaleClarificationKeyboard(ctx, query.Message.Chat.ID, query.Message.MessageID)
		return true, "This question has expired"
	case fault.HasCode(err, durablesqlite.ErrorCodeRunTerminal):
		a.clearStaleClarificationKeyboard(ctx, query.Message.Chat.ID, query.Message.MessageID)
		return true, "This question was cancelled"
	case fault.HasCode(err, durablesqlite.ErrorCodeInvalidArgument):
		return true, "Please select an option before continuing"
	default:
		return true, "Could not process response; please try again"
	}
}

func (a *Adapter) clarificationHeld(ctx context.Context, msg *message, text string, envelope *runtimeingress.IngressEnvelope) bool {
	if a.clarificationResolver == nil || a.clarificationStore == nil || msg == nil || msg.From == nil || envelope == nil {
		return false
	}
	if msg.relayed() {
		return false
	}
	if principal.ParseClass(envelope.PrincipalClass) != principal.ClassOwner {
		return false
	}
	if strings.TrimSpace(text) == "" {
		return false
	}
	active, found, err := a.clarificationStore.GetActiveBySession(ctx, envelope.ConversationID)
	if err != nil || !found || active == nil {
		return false
	}
	actor := strconv.FormatInt(msg.From.ID, 10)
	_, err = a.clarificationResolver.AnswerFreeText(ctx, &durable.AnswerClarificationFreeTextRequest{
		SessionID:        envelope.ConversationID,
		Channel:          durable.ClarificationChannelTelegram,
		AccountName:      a.account.Name,
		Actor:            actor,
		Scope:            scopeOf(msg.destination()),
		Text:             text,
		ResolvedBy:       principal.Namespaced(principal.ChannelTelegram, actor),
		CheckChannelAuth: true,
	})
	return err == nil
}

func (a *Adapter) answerCallbackText(ctx context.Context, query *callbackQuery, text string) {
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
	_ = a.bot.answerCallbackQueryText(call, token, query.ID, text)
}

func (a *Adapter) clearStaleClarificationKeyboard(ctx context.Context, chatID, messageID int64) {
	if chatID == 0 || messageID == 0 {
		return
	}
	token, ok := a.botToken()
	if !ok {
		return
	}
	call, cancel := context.WithTimeout(ctx, noticeTimeout)
	defer cancel()
	_ = a.bot.clearKeyboard(call, token, chatID, messageID)
}

func clarificationKeyboard(rendered *kitclarify.RenderedPrompt) *inlineKeyboard {
	rows := make([][]inlineButton, 0, len(rendered.OptionButtons)+1)
	for _, btn := range rendered.OptionButtons {
		rows = append(rows, []inlineButton{{Text: btn.Label, CallbackData: btn.CallbackData}})
	}
	footer := make([]inlineButton, 0, 3)
	if rendered.ShowDone {
		footer = append(footer, inlineButton{Text: kitclarify.DoneButtonLabel, CallbackData: rendered.DoneCallback})
	}
	footer = append(footer,
		inlineButton{Text: kitclarify.OtherButtonLabel, CallbackData: rendered.OtherCallback},
		inlineButton{Text: kitclarify.CancelButtonLabel, CallbackData: rendered.CancelCallback},
	)
	rows = append(rows, footer)
	return &inlineKeyboard{Rows: rows}
}

func parseTelegramScope(scopeA, scopeB string) (chatID, threadID int64, err error) {
	chatID, err = strconv.ParseInt(scopeA, 10, 64)
	if err != nil || chatID == 0 {
		return 0, 0, fault.New(ErrorCodeInvalidArgument, "invalid telegram chat scope")
	}
	if scopeB != "" && scopeB != "0" {
		threadID, err = strconv.ParseInt(scopeB, 10, 64)
		if err != nil || threadID < 0 {
			return 0, 0, fault.New(ErrorCodeInvalidArgument, "invalid telegram thread scope")
		}
	}
	return chatID, threadID, nil
}

func isTelegramEditPermanentOrNoop(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "message to edit not found") || strings.Contains(msg, "message is not modified")
}
