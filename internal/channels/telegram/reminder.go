package telegram

import (
	"context"
	"strconv"
	"strings"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
)

type ReminderAnswerer func(ctx context.Context, occurrenceID, answer string) (string, error)

const reminderCallbackPrefix = "rmd:"

func reminderCallbackData(occurrenceID, answer string) string {
	code := "d"
	if answer == "later" {
		code = "l"
	}
	return reminderCallbackPrefix + occurrenceID + ":" + code
}

func parseReminderCallbackData(data string) (occurrenceID, answer string, ok bool) {
	if !strings.HasPrefix(data, reminderCallbackPrefix) {
		return "", "", false
	}
	rest := strings.TrimPrefix(data, reminderCallbackPrefix)
	idx := strings.LastIndexByte(rest, ':')
	if idx <= 0 || idx+1 >= len(rest) {
		return "", "", false
	}
	occurrenceID = strings.TrimSpace(rest[:idx])
	switch rest[idx+1:] {
	case "d", "done":
		return occurrenceID, "done", occurrenceID != ""
	case "l", "later":
		return occurrenceID, "later", occurrenceID != ""
	default:
		return "", "", false
	}
}

func (a *Adapter) SendReminder(ctx context.Context, targetChatID, text, occurrenceID string, canSnooze bool) (chatRef, messageRef string, err error) {
	if a == nil || a.account == nil {
		return "", "", fault.New(ErrorCodeDeliveryFailed, "telegram adapter is not configured")
	}
	var chatID int64
	if trimmed := strings.TrimSpace(targetChatID); trimmed != "" {
		if parsed, pErr := strconv.ParseInt(trimmed, 10, 64); pErr == nil && parsed != 0 {
			chatID = parsed
		}
	}
	if chatID == 0 {
		ownerChat, ok := a.ownerChatID()
		if !ok {
			return "", "", fault.New(ErrorCodeDeliveryFailed, "owner has no telegram identity")
		}
		chatID = ownerChat
	}
	token, ok := a.botToken()
	if !ok {
		return "", "", fault.New(ErrorCodeConnectionFailed, "telegram bot token is unavailable")
	}
	doneData := reminderCallbackData(occurrenceID, "done")
	if len(doneData) > 64 {
		return "", "", fault.New(ErrorCodeInvalidArgument, "reminder callback data exceeds telegram 64-byte limit")
	}
	row := []inlineButton{
		{Text: "Done", CallbackData: doneData},
	}
	if canSnooze {
		laterData := reminderCallbackData(occurrenceID, "later")
		if len(laterData) > 64 {
			return "", "", fault.New(ErrorCodeInvalidArgument, "reminder callback data exceeds telegram 64-byte limit")
		}
		row = append(row, inlineButton{Text: "10 more minutes", CallbackData: laterData})
	}
	call, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	sent, sendErr := a.bot.sendMessage(call, token, &sendMessageRequest{
		ChatID:             chatID,
		Text:               strings.TrimSpace(text),
		ReplyMarkup:        &inlineKeyboard{Rows: [][]inlineButton{row}},
		LinkPreviewOptions: previewsDisabled(),
	})
	if sendErr != nil {
		return "", "", sendErr
	}
	return strconv.FormatInt(chatID, 10), strconv.FormatInt(sent.MessageID, 10), nil
}

func (a *Adapter) ClearReminderButtons(ctx context.Context, chatRef, messageRef string) error {
	if a == nil || a.account == nil {
		return fault.New(ErrorCodeDeliveryFailed, "telegram adapter is not configured")
	}
	chatID, err := strconv.ParseInt(strings.TrimSpace(chatRef), 10, 64)
	if err != nil || chatID == 0 {
		return nil
	}
	msgID, err := strconv.ParseInt(strings.TrimSpace(messageRef), 10, 64)
	if err != nil || msgID <= 0 {
		return nil
	}
	token, ok := a.botToken()
	if !ok {
		return nil
	}
	call, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	return a.bot.clearKeyboard(call, token, chatID, msgID)
}

func (a *Adapter) handleReminderCallback(ctx context.Context, query *callbackQuery) (handled bool, reply string) {
	if query == nil {
		return false, ""
	}
	occID, answer, ok := parseReminderCallbackData(query.Data)
	if !ok {
		return false, ""
	}
	if a.reminderAnswer == nil || query.From == nil || query.From.ID <= 0 || query.From.IsBot {
		a.drop(ctx, callbackScope(query), dropCallbackRejected, true)
		return true, "Reminder action is unavailable."
	}
	actorID := strconv.FormatInt(query.From.ID, 10)
	isOwner := false
	if a.owners != nil {
		for _, id := range a.owners.OwnerExternalIDs(principal.ChannelTelegram) {
			if id == actorID {
				isOwner = true
				break
			}
		}
	}
	if !isOwner {
		if ownerChat, ok := a.ownerChatID(); ok && ownerChat == query.From.ID {
			isOwner = true
		}
	}
	if !isOwner {
		a.drop(ctx, callbackScope(query), dropCallbackRejected, true)
		return true, "Only the owner can answer reminders."
	}
	notice, err := a.reminderAnswer(ctx, occID, answer)
	shouldClear := err == nil
	if err != nil {
		if code, ok := fault.CodeString(err); ok && (code == "reminder_answered" || code == "reminder_expired") {
			shouldClear = true
		}
	}
	if shouldClear && query.Message != nil && query.Message.Chat.ID != 0 && query.Message.MessageID > 0 {
		_ = a.ClearReminderButtons(ctx, strconv.FormatInt(query.Message.Chat.ID, 10), strconv.FormatInt(query.Message.MessageID, 10))
	}
	if err != nil {
		if strings.TrimSpace(notice) != "" {
			return true, notice
		}
		return true, "Already handled."
	}
	if strings.TrimSpace(notice) != "" {
		return true, notice
	}
	if answer == "later" {
		return true, "I'll remind you again in 10 minutes."
	}
	return true, "Done."
}
