package telegram

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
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

const maxTelegramOwnerQuestions = 256

type telegramOwnerQuestion struct {
	prompt    kitclarify.OwnerQuestionPrompt
	chatID    int64
	threadID  int64
	messageID int64
	createdAt time.Time
}

func (a *Adapter) BindOwnerQuestions(resolver kitclarify.OwnerQuestionResolver) {
	a.ownerQuestionResolver = resolver
}

func (a *Adapter) isOwnerActorID(actorID int64) bool {
	if actorID <= 0 {
		return false
	}
	idStr := strconv.FormatInt(actorID, 10)
	if a.owners != nil && slices.Contains(a.owners.OwnerExternalIDs(principal.ChannelTelegram), idStr) {
		return true
	}
	ownerChat, ok := a.ownerChatID()
	return ok && ownerChat == actorID
}

func (a *Adapter) resolveOwnerQuestionTarget(p *kitclarify.OwnerQuestionPrompt) (chatID, threadID int64, ok bool) {
	if p != nil && strings.TrimSpace(p.ReplyContextJSON) != "" {
		var ref replyReference
		if json.Unmarshal([]byte(p.ReplyContextJSON), &ref) == nil && ref.ChatID != 0 {
			return ref.ChatID, ref.ThreadID, true
		}
	}
	if p != nil {
		parts := strings.Split(strings.TrimSpace(p.ParentSessionID), ":")
		if len(parts) >= 3 && parts[0] == "telegram" {
			if cid, err := strconv.ParseInt(parts[2], 10, 64); err == nil && cid != 0 {
				var tid int64
				if len(parts) >= 4 {
					tid, _ = strconv.ParseInt(parts[3], 10, 64)
				}
				return cid, tid, true
			}
		}
	}
	if ownerChat, hasOwner := a.ownerChatID(); hasOwner {
		return ownerChat, 0, true
	}
	return 0, 0, false
}

func ownerQuestionKeyboard(tokenID string) *inlineKeyboard {
	ansCB, err1 := kitclarify.FormatOwnerQuestionCallback(tokenID, kitclarify.OwnerQuestionOpAnswer)
	canCB, err2 := kitclarify.FormatOwnerQuestionCallback(tokenID, kitclarify.OwnerQuestionOpCancel)
	if err1 != nil || err2 != nil {
		return nil
	}
	return &inlineKeyboard{
		Rows: [][]inlineButton{{{
			Text:         "Answer",
			CallbackData: ansCB,
		}, {
			Text:         "Cancel",
			CallbackData: canCB,
		}}},
	}
}

func (a *Adapter) OpenOwnerQuestion(ctx context.Context, prompt *kitclarify.OwnerQuestionPrompt) error {
	if a == nil {
		return fault.New(ErrorCodeDeliveryUnavailable, "telegram adapter is unavailable")
	}
	if prompt == nil || strings.TrimSpace(prompt.TokenID) == "" {
		return nil
	}
	token, ok := a.botToken()
	if !ok {
		return fault.New(ErrorCodeDeliveryUnavailable, "telegram bot token is unavailable")
	}
	chatID, threadID, hasTarget := a.resolveOwnerQuestionTarget(prompt)
	if !hasTarget {
		return fault.New(ErrorCodeDeliveryUnavailable, "telegram owner question destination is unavailable")
	}
	a.ownerQuestionsMu.Lock()
	if _, exists := a.ownerQuestions[prompt.TokenID]; exists {
		a.ownerQuestionsMu.Unlock()
		return nil
	}
	a.ownerQuestionsMu.Unlock()

	call, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	sent, err := a.bot.sendMessage(call, token, &sendMessageRequest{
		ChatID:             chatID,
		MessageThreadID:    threadID,
		Text:               kitclarify.RenderOwnerQuestionText(prompt),
		ReplyMarkup:        ownerQuestionKeyboard(prompt.TokenID),
		LinkPreviewOptions: previewsDisabled(),
	})
	if err != nil {
		return err
	}
	if sent.MessageID == 0 {
		return fault.New(ErrorCodeProtocolInvalid, "telegram sendMessage returned no message id")
	}
	a.ownerQuestionsMu.Lock()
	if a.ownerQuestions == nil {
		a.ownerQuestions = make(map[string]*telegramOwnerQuestion)
	}
	if a.ownerQuestionByMsg == nil {
		a.ownerQuestionByMsg = make(map[int64]string)
	}
	if len(a.ownerQuestions) >= maxTelegramOwnerQuestions {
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
	a.ownerQuestions[prompt.TokenID] = &telegramOwnerQuestion{
		prompt:    *prompt,
		chatID:    chatID,
		threadID:  threadID,
		messageID: sent.MessageID,
		createdAt: a.clockNow().UTC(),
	}
	a.ownerQuestionByMsg[sent.MessageID] = prompt.TokenID
	a.ownerQuestionsMu.Unlock()
	return nil
}

func (a *Adapter) CloseOwnerQuestion(ctx context.Context, prompt *kitclarify.OwnerQuestionPrompt) error {
	if a == nil {
		return fault.New(ErrorCodeDeliveryUnavailable, "telegram adapter is unavailable")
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
	if entry == nil || entry.messageID == 0 {
		return nil
	}
	token, ok := a.botToken()
	if !ok {
		return nil
	}
	call, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	_, err := a.bot.editMessageText(call, token, &editMessageTextRequest{
		ChatID:             entry.chatID,
		MessageID:          entry.messageID,
		Text:               kitclarify.RenderOwnerQuestionClosedText(prompt),
		ReplyMarkup:        &inlineKeyboard{Rows: [][]inlineButton{}},
		LinkPreviewOptions: previewsDisabled(),
	})
	if err != nil && isTelegramEditPermanentOrNoop(err) {
		return nil
	}
	return err
}

func (a *Adapter) handleOwnerQuestionCallback(ctx context.Context, query *callbackQuery) (handled bool, toast string) {
	if query == nil || query.ID == "" || query.From == nil || query.From.ID <= 0 || query.From.IsBot || query.Message == nil || query.Message.Chat.ID == 0 {
		return false, ""
	}
	cb, ok := kitclarify.ParseOwnerQuestionCallback(query.Data)
	if !ok {
		return false, ""
	}
	if !a.isOwnerActorID(query.From.ID) {
		return true, ""
	}
	a.ownerQuestionsMu.Lock()
	entry := a.ownerQuestions[cb.TokenID]
	if entry != nil && entry.chatID == query.Message.Chat.ID {
		if cb.Op == kitclarify.OwnerQuestionOpAnswer {
			if a.ownerQuestionAwait == nil {
				a.ownerQuestionAwait = make(map[string]string)
			}
			awaitKey := strconv.FormatInt(query.Message.Chat.ID, 10) + ":" + strconv.FormatInt(query.From.ID, 10)
			a.ownerQuestionAwait[awaitKey] = cb.TokenID
		}
	}
	a.ownerQuestionsMu.Unlock()
	if entry == nil {
		a.clearStaleClarificationKeyboard(ctx, query.Message.Chat.ID, query.Message.MessageID)
		return true, "This question is no longer open"
	}
	if cb.Op == kitclarify.OwnerQuestionOpCancel {
		if a.ownerQuestionResolver != nil {
			if err := a.ownerQuestionResolver.CancelOwnerQuestion(ctx, cb.TokenID); err != nil {
				if a.logger != nil {
					a.logger.WarnContext(ctx, "cancel owner question failed", "component", "telegram", "token_id", cb.TokenID, "error", err)
				}
				return true, "Could not cancel that question"
			}
		}
		return true, "Question cancelled"
	}
	persona := strings.TrimSpace(entry.prompt.PersonaName)
	if persona == "" {
		persona = "worker"
	}
	return true, "Send your answer for " + persona
}

func (a *Adapter) ownerQuestionHeld(ctx context.Context, msg *message, text string, envelope *runtimeingress.IngressEnvelope) bool {
	if a.ownerQuestionResolver == nil || msg == nil || msg.From == nil || envelope == nil {
		return false
	}
	if msg.relayed() || principal.ParseClass(envelope.PrincipalClass) != principal.ClassOwner {
		return false
	}
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return false
	}
	actorKey := strconv.FormatInt(msg.Chat.ID, 10) + ":" + strconv.FormatInt(msg.From.ID, 10)
	var targetToken string
	var sessionMatches []string
	var multiWarning bool

	a.ownerQuestionsMu.Lock()
	if msg.ReplyTo != nil && msg.ReplyTo.MessageID != 0 {
		if tok, ok := a.ownerQuestionByMsg[msg.ReplyTo.MessageID]; ok {
			if entry := a.ownerQuestions[tok]; entry != nil && entry.chatID == msg.Chat.ID {
				targetToken = tok
			}
		}
	}
	if targetToken == "" {
		if tok, ok := a.ownerQuestionAwait[actorKey]; ok {
			if entry := a.ownerQuestions[tok]; entry != nil && entry.chatID == msg.Chat.ID {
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
			if entry.prompt.ParentSessionID == envelope.ConversationID || (entry.chatID == msg.Chat.ID && entry.threadID == msg.ThreadID) {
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
		if token, ok := a.botToken(); ok {
			call, cancel := context.WithTimeout(ctx, noticeTimeout)
			defer cancel()
			_, _ = a.bot.sendMessage(call, token, &sendMessageRequest{
				ChatID:          msg.Chat.ID,
				MessageThreadID: msg.ThreadID,
				Text:            "Multiple worker questions are open. Reply directly to the specific question card or tap Answer first.",
			})
		}
		return true
	}
	if targetToken == "" {
		return false
	}
	resolvedBy := principal.Namespaced(principal.ChannelTelegram, strconv.FormatInt(msg.From.ID, 10))
	if err := a.ownerQuestionResolver.AnswerOwnerQuestion(ctx, targetToken, trimmed, resolvedBy); err != nil {
		return false
	}
	a.ownerQuestionsMu.Lock()
	delete(a.ownerQuestionAwait, actorKey)
	a.ownerQuestionsMu.Unlock()
	return true
}
