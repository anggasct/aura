package slack

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
)

type switchedOff struct{ PersonaRouter }

func (switchedOff) SwitchedOff(id string) bool { return id == "engineer" }

func TestARetiredPersonaIsAnsweredAndNeverRouted(t *testing.T) {
	h := newSlackTestHarness(t, 0)
	t.Setenv("TEST_SLACK_BOT_GONE", "xoxb-test-token-gone-1234567890")

	var posted strings.Builder
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		posted.WriteString(r.URL.Path + " " + string(body))
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"ok":true,"channel":"C01234567","ts":"1.2"}`)
	}))
	t.Cleanup(server.Close)

	cfg := Default()
	cfg.Enabled = true
	cfg.TeamID = "T01234567"
	cfg.Persona = "engineer"
	cfg.BotTokenRef = mustRef(t, "env://TEST_SLACK_BOT_GONE")
	t.Setenv("TEST_SLACK_APP_GONE", "xapp-test-token-gone-1234567890")
	cfg.AppTokenRef = mustRef(t, "env://TEST_SLACK_APP_GONE")
	cfg.AllowedUserIDs = []string{"U01234567"}
	cfg.AllowedConversationIDs = []string{"C01234567"}
	adapter, err := New(&Deps{Config: &cfg, Effects: h.effects, Sessions: h.sessions, Logger: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	client, err := newAPIClient(server.URL, server.Client())
	if err != nil {
		t.Fatalf("newAPIClient: %v", err)
	}
	adapter.client = client
	adapter.personaRouter = switchedOff{}
	sink := &recordingSink{}
	adapter.setSink(sink)

	err = adapter.handleEventCallback(t.Context(), &eventCallback{TeamID: "T01234567", EventID: "Ev1", Event: &messageEvent{
		Type: "message", Channel: "C01234567", ChannelType: "channel", User: "U01234567", Text: "hi", TS: "1700000001.000100",
	}})
	if err != nil {
		t.Fatalf("handleEventCallback: %v", err)
	}
	if sink.count() != 0 {
		t.Fatalf("the message reached a persona: %+v", sink.first())
	}
	if !strings.Contains(posted.String(), "/chat.postMessage") || !strings.Contains(posted.String(), auraagent.DefaultMessage(auraagent.MessageUnavailable)) {
		t.Fatalf("reply = %q, want the not available answer", posted.String())
	}
}

func TestGeneralCannotAnswerOnSlack(t *testing.T) {
	cfg := Default()
	cfg.Persona = auraagent.GeneralID
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "persona") {
		t.Fatalf("Validate = %v, want General refused", err)
	}
}
