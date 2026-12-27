package discord

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
)

type haltedDiscordGate struct{}

func (haltedDiscordGate) IsHalted(context.Context, string) (bool, error) { return true, nil }

func TestDiscordReminderButtonsComponentUnderHaltAndClear(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var calls []recordedDiscordCall
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		mu.Lock()
		calls = append(calls, recordedDiscordCall{method: r.Method, path: r.URL.Path, body: body})
		mu.Unlock()
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/messages") {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"id":"dmsg-rem-1"}`))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)

	adapter := newDiscordClarifyAdapter(t, srv.URL)
	adapter.haltGate = haltedDiscordGate{}
	resolver, err := principal.NewResolver([]string{"discord:123456789012345678"})
	if err != nil {
		t.Fatalf("NewResolver: %v", err)
	}
	adapter.owners = resolver

	var gotOcc, gotAnswer string
	adapter.reminderAnswer = func(_ context.Context, occID, answer string) (string, error) {
		gotOcc = occID
		gotAnswer = answer
		return "Done.", nil
	}

	occID := "cron-job_1234567890abcdef-20261226T170000"
	chanRef, msgRef, err := adapter.SendReminder(t.Context(), "chan-1", "Call dentist", occID, true)
	if err != nil {
		t.Fatalf("SendReminder: %v", err)
	}
	if chanRef != "chan-1" || msgRef != "dmsg-rem-1" {
		t.Fatalf("SendReminder refs = (%q, %q)", chanRef, msgRef)
	}

	adapter.resolveComponentClick(t.Context(), &interactionPayload{
		ID:        "int-1",
		Token:     "tok-1",
		Type:      interactionMessageComponent,
		ChannelID: "chan-1",
		User:      &userPayload{ID: "123456789012345678"},
		Message:   &interactionMessageRef{ID: "dmsg-rem-1"},
		Data:      interactionData{CustomID: reminderCustomID(occID, "later")},
	})
	if gotOcc != occID || gotAnswer != "later" {
		t.Fatalf("owner component click under halt got (%q, %q), want (%q, later)", gotOcc, gotAnswer, occID)
	}

	mu.Lock()
	foundPatch := false
	for _, c := range calls {
		if c.method == http.MethodPatch && strings.HasSuffix(c.path, "/channels/chan-1/messages/dmsg-rem-1") {
			foundPatch = true
		}
	}
	mu.Unlock()
	if !foundPatch {
		t.Errorf("expected PATCH clearing Discord reminder buttons")
	}

	gotOcc, gotAnswer = "", ""
	adapter.resolveComponentClick(t.Context(), &interactionPayload{
		ID:        "int-2",
		Token:     "tok-2",
		Type:      interactionMessageComponent,
		ChannelID: "chan-1",
		User:      &userPayload{ID: "999999999999999999"},
		Message:   &interactionMessageRef{ID: "dmsg-rem-1"},
		Data:      interactionData{CustomID: reminderCustomID(occID, "done")},
	})
	if gotOcc != "" || gotAnswer != "" {
		t.Errorf("non-owner Discord component click must be ignored, got (%q, %q)", gotOcc, gotAnswer)
	}

	mu.Lock()
	patchBefore := 0
	for _, c := range calls {
		if c.method == http.MethodPatch {
			patchBefore++
		}
	}
	mu.Unlock()
	type snoozeErrCode string
	adapter.reminderAnswer = func(context.Context, string, string) (string, error) {
		return "Snooze limit reached.", fault.New(snoozeErrCode("snooze_limit_reached"), "limit")
	}
	adapter.resolveComponentClick(t.Context(), &interactionPayload{
		ID:        "int-3",
		Token:     "tok-3",
		Type:      interactionMessageComponent,
		ChannelID: "chan-1",
		User:      &userPayload{ID: "123456789012345678"},
		Message:   &interactionMessageRef{ID: "dmsg-rem-2"},
		Data:      interactionData{CustomID: reminderCustomID(occID, "later")},
	})
	mu.Lock()
	patchAfter := 0
	for _, c := range calls {
		if c.method == http.MethodPatch {
			patchAfter++
		}
	}
	mu.Unlock()
	if patchAfter != patchBefore {
		t.Errorf("snooze_limit_reached cleared Discord buttons (PATCH count %d -> %d)", patchBefore, patchAfter)
	}
}
