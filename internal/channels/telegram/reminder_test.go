package telegram

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/platform/fault"
)

type haltedTelegramGate struct{}

func (haltedTelegramGate) IsHalted(context.Context, string) (bool, error) { return true, nil }

func TestTelegramReminderButtonsCallbackUnderHaltAndClear(t *testing.T) {
	h := newHarness(t)
	adapter := h.adapter(t, h.cursors)
	adapter.haltGate = haltedTelegramGate{}

	var gotOcc, gotAnswer string
	adapter.reminderAnswer = func(_ context.Context, occID, answer string) (string, error) {
		gotOcc = occID
		gotAnswer = answer
		return "Done.", nil
	}

	occID := "cron-job_1234567890abcdef-20261226T170000"
	if got := len(reminderCallbackData(occID, "later")); got > 64 {
		t.Fatalf("telegram reminder callback_data len = %d > 64", got)
	}

	chatRef, msgRef, err := adapter.SendReminder(t.Context(), "1001", "Take medicine", occID, true)
	if err != nil {
		t.Fatalf("SendReminder: %v", err)
	}
	if chatRef != "1001" || msgRef == "" {
		t.Fatalf("SendReminder refs = (%q, %q)", chatRef, msgRef)
	}
	sentBodies := h.api.bodies("sendMessage")
	if len(sentBodies) == 0 {
		t.Fatalf("expected sendMessage call")
	}
	rawMarkup, err := json.Marshal(sentBodies[len(sentBodies)-1]["reply_markup"])
	if err != nil {
		t.Fatalf("marshal reply_markup: %v", err)
	}
	if !strings.Contains(string(rawMarkup), "Done") || !strings.Contains(string(rawMarkup), "10 more minutes") {
		t.Fatalf("SendReminder reply_markup = %s, want Done and 10 more minutes buttons", string(rawMarkup))
	}

	ownerID, ok := adapter.ownerChatID()
	if !ok {
		t.Fatalf("expected ownerChatID in harness")
	}
	adapter.handleCallback(t.Context(), &callbackQuery{
		ID:   "cb-1",
		From: &user{ID: ownerID},
		Data: reminderCallbackData(occID, "done"),
		Message: &message{
			MessageID: 42,
			Chat:      chat{ID: ownerID},
		},
	})
	if gotOcc != occID || gotAnswer != "done" {
		t.Fatalf("owner callback under halt got (%q, %q), want (%q, done)", gotOcc, gotAnswer, occID)
	}
	if h.api.count("editMessageReplyMarkup") == 0 {
		t.Errorf("expected editMessageReplyMarkup to clear buttons")
	}

	gotOcc, gotAnswer = "", ""
	adapter.handleCallback(t.Context(), &callbackQuery{
		ID:   "cb-2",
		From: &user{ID: ownerID + 999},
		Data: reminderCallbackData(occID, "later"),
	})
	if gotOcc != "" || gotAnswer != "" {
		t.Errorf("non-owner callback must be rejected, got (%q, %q)", gotOcc, gotAnswer)
	}

	if _, _, err := adapter.SendReminder(t.Context(), "", "Too long", strings.Repeat("x", 65), true); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Errorf("oversized callback_data SendReminder err = %v, want %s", err, ErrorCodeInvalidArgument)
	}

	beforeClear := h.api.count("editMessageReplyMarkup")
	type snoozeErrCode string
	adapter.reminderAnswer = func(context.Context, string, string) (string, error) {
		return "Limit reached.", fault.New(snoozeErrCode("snooze_limit_reached"), "limit reached")
	}
	adapter.handleCallback(t.Context(), &callbackQuery{
		ID:   "cb-3",
		From: &user{ID: ownerID},
		Data: reminderCallbackData(occID, "later"),
		Message: &message{
			MessageID: 43,
			Chat:      chat{ID: ownerID},
		},
	})
	if h.api.count("editMessageReplyMarkup") != beforeClear {
		t.Errorf("snooze_limit_reached must keep Done button intact, editMessageReplyMarkup count increased from %d to %d", beforeClear, h.api.count("editMessageReplyMarkup"))
	}
}
