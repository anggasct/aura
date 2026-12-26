package telegram

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	kitclarify "github.com/anggasct/aura/internal/channels/kit/clarify"
	"github.com/anggasct/aura/internal/platform/principal"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
)

type stubTelegramOwnerQuestionResolver struct {
	mu        sync.Mutex
	answered  map[string]string
	actors    map[string]string
	cancelled []string
	cancelErr error
}

func (s *stubTelegramOwnerQuestionResolver) AnswerOwnerQuestion(_ context.Context, tokenID, answer, resolvedBy string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.answered == nil {
		s.answered = make(map[string]string)
	}
	if s.actors == nil {
		s.actors = make(map[string]string)
	}
	s.answered[tokenID] = answer
	s.actors[tokenID] = resolvedBy
	return nil
}

func (s *stubTelegramOwnerQuestionResolver) CancelOwnerQuestion(_ context.Context, tokenID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancelErr != nil {
		return s.cancelErr
	}
	s.cancelled = append(s.cancelled, tokenID)
	return nil
}

func TestTelegramOwnerQuestionConcurrentCardsReplyButtonAndClose(t *testing.T) {
	h := newHarness(t)
	adapter := h.adapter(t, h.cursors)
	resolver := &stubTelegramOwnerQuestionResolver{}
	adapter.BindOwnerQuestions(resolver)

	replyCtx, err := json.Marshal(map[string]any{"chat_id": 100, "thread_id": 0})
	if err != nil {
		t.Fatalf("marshal replyCtx: %v", err)
	}

	p1 := &kitclarify.OwnerQuestionPrompt{
		TokenID:          "tok-tg-1",
		ChildID:          "ch-1",
		ParentSessionID:  "telegram:main:100",
		PersonaName:      "Reviewer",
		Question:         "Check API compatibility?",
		ReplyContextJSON: string(replyCtx),
		State:            "pending",
	}
	p2 := &kitclarify.OwnerQuestionPrompt{
		TokenID:          "tok-tg-2",
		ChildID:          "ch-2",
		ParentSessionID:  "telegram:main:100",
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

	sends := h.api.bodies("sendMessage")
	if len(sends) != 2 {
		t.Fatalf("sendMessage count = %d, want 2", len(sends))
	}
	txt1, _ := sends[0]["text"].(string)
	txt2, _ := sends[1]["text"].(string)
	if !strings.Contains(txt1, "Reviewer") || !strings.Contains(txt2, "Coder") {
		t.Fatalf("cards missing persona headers: %q / %q", txt1, txt2)
	}

	env := &runtimeingress.IngressEnvelope{
		ConversationID: "telegram:main:100",
		PrincipalClass: string(principal.ClassOwner),
	}
	ambiguous := &message{From: &user{ID: 424242}, Chat: chat{ID: 100, Type: chatTypePrivate}}
	if !adapter.ownerQuestionHeld(t.Context(), ambiguous, "plain reply", env) {
		t.Fatalf("expected multi-open guard to intercept ambiguous plain reply")
	}
	sends = h.api.bodies("sendMessage")
	noticeText, _ := sends[len(sends)-1]["text"].(string)
	if !strings.Contains(noticeText, "Multiple worker questions") {
		t.Fatalf("multi-open notice = %q", noticeText)
	}

	replyToP1 := &message{
		From:    &user{ID: 424242},
		Chat:    chat{ID: 100, Type: chatTypePrivate},
		ReplyTo: &message{MessageID: 701},
	}
	if !adapter.ownerQuestionHeld(t.Context(), replyToP1, "Yes, strict check", env) {
		t.Fatalf("reply-to card 1 should answer p1")
	}

	ansCB, _ := kitclarify.FormatOwnerQuestionCallback("tok-tg-2", kitclarify.OwnerQuestionOpAnswer)
	handled, toast := adapter.handleOwnerQuestionCallback(t.Context(), &callbackQuery{
		ID:   "cb-ans-2",
		From: &user{ID: 424242},
		Data: ansCB,
		Message: &message{
			MessageID: 702,
			Chat:      chat{ID: 100, Type: chatTypePrivate},
		},
	})
	if !handled || !strings.Contains(toast, "Coder") {
		t.Fatalf("Answer button = (%v, %q), want handled with Coder toast", handled, toast)
	}

	if !adapter.ownerQuestionHeld(t.Context(), ambiguous, "Also update CLI doc", env) {
		t.Fatalf("plain text after tapping Answer should resolve p2")
	}

	resolver.mu.Lock()
	ans1 := resolver.answered["tok-tg-1"]
	ans2 := resolver.answered["tok-tg-2"]
	resolver.mu.Unlock()
	if ans1 != "Yes, strict check" || ans2 != "Also update CLI doc" {
		t.Fatalf("answered = (%q, %q)", ans1, ans2)
	}

	p1Closed := *p1
	p1Closed.State = "answered"
	if err := adapter.CloseOwnerQuestion(t.Context(), &p1Closed); err != nil {
		t.Fatalf("CloseOwnerQuestion p1: %v", err)
	}
	if h.api.count("editMessageText") == 0 {
		t.Fatalf("expected editMessageText when closing owner question card")
	}

	resolver.mu.Lock()
	resolver.cancelErr = context.DeadlineExceeded
	resolver.mu.Unlock()
	pErr := &kitclarify.OwnerQuestionPrompt{
		TokenID:          "tok-tg-err",
		ChildID:          "ch-err",
		ParentSessionID:  "telegram:main:100",
		PersonaName:      "Reviewer",
		Question:         "Fail cancel test?",
		ReplyContextJSON: string(replyCtx),
		State:            "pending",
	}
	if err := adapter.OpenOwnerQuestion(t.Context(), pErr); err != nil {
		t.Fatalf("OpenOwnerQuestion pErr: %v", err)
	}
	canErrCB, _ := kitclarify.FormatOwnerQuestionCallback("tok-tg-err", kitclarify.OwnerQuestionOpCancel)
	handledErr, toastErr := adapter.handleOwnerQuestionCallback(t.Context(), &callbackQuery{
		ID:   "cb-cancel-err",
		From: &user{ID: 424242},
		Data: canErrCB,
		Message: &message{
			MessageID: 703,
			Chat:      chat{ID: 100, Type: chatTypePrivate},
		},
	})
	if !handledErr || !strings.Contains(toastErr, "Could not cancel") {
		t.Fatalf("cancel error callback = (%v, %q), want Could not cancel", handledErr, toastErr)
	}
}
