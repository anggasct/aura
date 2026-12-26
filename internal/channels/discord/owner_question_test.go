package discord

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	kitclarify "github.com/anggasct/aura/internal/channels/kit/clarify"
	"github.com/anggasct/aura/internal/platform/principal"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
)

type stubDiscordOwnerQuestionResolver struct {
	mu        sync.Mutex
	answered  map[string]string
	cancelled []string
	cancelErr error
}

func (s *stubDiscordOwnerQuestionResolver) AnswerOwnerQuestion(_ context.Context, tokenID, answer, _ string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.answered == nil {
		s.answered = make(map[string]string)
	}
	s.answered[tokenID] = answer
	return nil
}

func (s *stubDiscordOwnerQuestionResolver) CancelOwnerQuestion(_ context.Context, tokenID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancelErr != nil {
		return s.cancelErr
	}
	s.cancelled = append(s.cancelled, tokenID)
	return nil
}

func TestDiscordOwnerQuestionConcurrentCardsReplyButtonCancelAndClose(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var calls []recordedDiscordCall
	var nextID atomic.Int64

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		mu.Lock()
		calls = append(calls, recordedDiscordCall{method: r.Method, path: r.URL.Path, body: body})
		mu.Unlock()
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/messages") {
			id := fmt.Sprintf("dmsg-%d", nextID.Add(1))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"id":"` + id + `"}`))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)

	adapter := newDiscordClarifyAdapter(t, srv.URL)
	owners, err := principal.NewResolver([]string{"discord:123456"})
	if err != nil {
		t.Fatalf("NewResolver: %v", err)
	}
	adapter.owners = owners
	resolver := &stubDiscordOwnerQuestionResolver{}
	adapter.BindOwnerQuestions(resolver)

	replyCtx, err := json.Marshal(map[string]any{"guild_id": "guild-1", "channel_id": "chan-1"})
	if err != nil {
		t.Fatalf("marshal replyCtx: %v", err)
	}
	p1 := &kitclarify.OwnerQuestionPrompt{
		TokenID:          "tok-dc-1",
		ChildID:          "ch-1",
		ParentSessionID:  "discord:main:chan-1",
		PersonaName:      "Reviewer",
		Question:         "Check API compatibility?",
		ReplyContextJSON: string(replyCtx),
		State:            "pending",
	}
	p2 := &kitclarify.OwnerQuestionPrompt{
		TokenID:          "tok-dc-2",
		ChildID:          "ch-2",
		ParentSessionID:  "discord:main:chan-1",
		PersonaName:      "Coder",
		Question:         "Update docs too?",
		ReplyContextJSON: string(replyCtx),
		State:            "pending",
	}
	if err := adapter.OpenOwnerQuestion(t.Context(), p1); err != nil {
		t.Fatalf("OpenOwnerQuestion p1: %v", err)
	}
	if err := adapter.OpenOwnerQuestion(t.Context(), p2); err != nil {
		t.Fatalf("OpenOwnerQuestion p2: %v", err)
	}

	ambiguousMsg := &messagePayload{GuildID: "guild-1", ChannelID: "chan-1", Author: userPayload{ID: "123456"}}
	plainEnv := &runtimeingress.IngressEnvelope{
		ConversationID: "discord:main:chan-1",
		PrincipalClass: string(principal.ClassOwner),
		Parts:          []runtimeingress.InputPart{{Text: "ambiguous"}},
	}
	if !adapter.ownerQuestionHeld(t.Context(), ambiguousMsg, plainEnv, "chan-1") {
		t.Fatalf("expected multi-open guard to intercept ambiguous plain reply")
	}

	replyMsg := &messagePayload{
		GuildID:          "guild-1",
		ChannelID:        "chan-1",
		Author:           userPayload{ID: "123456"},
		MessageReference: &messageReferencePayload{MessageID: "dmsg-1"},
	}
	replyEnv := &runtimeingress.IngressEnvelope{
		ConversationID: "discord:main:chan-1",
		PrincipalClass: string(principal.ClassOwner),
		Parts:          []runtimeingress.InputPart{{Text: "Yes, strict"}},
	}
	if !adapter.ownerQuestionHeld(t.Context(), replyMsg, replyEnv, "chan-1") {
		t.Fatalf("reply-to dmsg-1 should resolve p1")
	}

	canCB, _ := kitclarify.FormatOwnerQuestionCallback("tok-dc-2", kitclarify.OwnerQuestionOpCancel)
	handled := adapter.handleOwnerQuestionComponent(t.Context(), &interactionPayload{
		ID:        "int-cancel-2",
		Token:     "tok-int-2",
		Type:      interactionMessageComponent,
		GuildID:   "guild-1",
		ChannelID: "chan-1",
		User:      &userPayload{ID: "123456"},
		Data:      interactionData{CustomID: canCB},
	})
	if !handled {
		t.Fatalf("Cancel button should be handled")
	}

	p1Closed := *p1
	p1Closed.State = "answered"
	if err := adapter.CloseOwnerQuestion(t.Context(), &p1Closed); err != nil {
		t.Fatalf("CloseOwnerQuestion p1: %v", err)
	}

	resolver.mu.Lock()
	ans1 := resolver.answered["tok-dc-1"]
	canc := append([]string(nil), resolver.cancelled...)
	resolver.mu.Unlock()
	if ans1 != "Yes, strict" || len(canc) != 1 || canc[0] != "tok-dc-2" {
		t.Fatalf("resolver state = (ans1=%q, cancelled=%v)", ans1, canc)
	}

	resolver.mu.Lock()
	resolver.cancelErr = context.DeadlineExceeded
	resolver.mu.Unlock()
	pErr := &kitclarify.OwnerQuestionPrompt{
		TokenID:          "tok-dc-err",
		ChildID:          "ch-err",
		ParentSessionID:  "discord:main:chan-1",
		PersonaName:      "Reviewer",
		Question:         "Fail cancel?",
		ReplyContextJSON: string(replyCtx),
		State:            "pending",
	}
	if err := adapter.OpenOwnerQuestion(t.Context(), pErr); err != nil {
		t.Fatalf("OpenOwnerQuestion pErr: %v", err)
	}
	canErrCB, _ := kitclarify.FormatOwnerQuestionCallback("tok-dc-err", kitclarify.OwnerQuestionOpCancel)
	if !adapter.handleOwnerQuestionComponent(t.Context(), &interactionPayload{
		ID:        "int-cancel-err",
		Token:     "tok-int-err",
		Type:      interactionMessageComponent,
		GuildID:   "guild-1",
		ChannelID: "chan-1",
		User:      &userPayload{ID: "123456"},
		Data:      interactionData{CustomID: canErrCB},
	}) {
		t.Fatalf("Cancel error interaction should be handled")
	}
	mu.Lock()
	lastCall := calls[len(calls)-1]
	mu.Unlock()
	if data, _ := lastCall.body["data"].(map[string]any); !strings.Contains(fmt.Sprint(data["content"]), "Could not cancel") {
		t.Fatalf("expected failure ephemeral ack, got %+v", lastCall.body)
	}
}
