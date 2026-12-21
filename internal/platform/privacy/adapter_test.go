package privacy

import (
	"context"
	"iter"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/llm"
	"github.com/anggasct/aura/internal/platform/model"
)

func TestScrubbingAdapter_SessionScopedNoncePreservesPromptCache(t *testing.T) {
	t.Parallel()

	extractPlaceholder := func(t *testing.T, text string) string {
		t.Helper()
		start := strings.Index(text, "<<PII:")
		if start < 0 {
			t.Fatalf("missing PII placeholder in %q", text)
		}
		end := strings.Index(text[start:], ">>")
		if end < 0 {
			t.Fatalf("unterminated PII placeholder in %q", text)
		}
		return text[start : start+end+2]
	}

	var seenSystem []string
	var seenUser []string
	inner := &stubLLM{
		name: "cloud-model",
		fn: func(_ context.Context, req *llm.LLMRequest, _ bool) iter.Seq2[*llm.LLMResponse, error] {
			return func(yield func(*llm.LLMResponse, error) bool) {
				sys := req.Config.SystemInstruction.Parts[0].Text
				usr := req.Contents[0].Parts[0].Text
				seenSystem = append(seenSystem, sys)
				seenUser = append(seenUser, usr)
				ph := extractPlaceholder(t, sys)
				yield(&llm.LLMResponse{
					Content:      llm.NewContentFromText("Sent to "+ph, llm.RoleModel),
					TurnComplete: true,
				}, nil)
			}
		},
	}

	cfg := Default()
	cfg.EgressScrub = true
	adapter, err := NewScrubbingAdapter(&ScrubbingAdapterOptions{
		Inner:      inner,
		Config:     cfg,
		EgressZone: model.EgressZoneCloud,
	})
	if err != nil {
		t.Fatalf("NewScrubbingAdapter: %v", err)
	}

	step1Req := &llm.LLMRequest{
		Config: &llm.GenerateContentConfig{
			SystemInstruction: llm.NewContentFromText("Owner is alice@example.com", llm.RoleUser),
		},
		Contents: []*llm.Content{
			llm.NewContentFromText("Email alice@example.com about status", llm.RoleUser),
		},
	}
	step2Req := &llm.LLMRequest{
		Config: &llm.GenerateContentConfig{
			SystemInstruction: llm.NewContentFromText("Owner is alice@example.com", llm.RoleUser),
		},
		Contents: []*llm.Content{
			llm.NewContentFromText("Email alice@example.com about status", llm.RoleUser),
			llm.NewContentFromText("Checking now", llm.RoleModel),
			llm.NewContentFromText("Also copy bob@example.org", llm.RoleUser),
		},
	}

	sess1Ctx := model.WithSessionID(t.Context(), "sess-cache-1")
	for _, req := range []*llm.LLMRequest{step1Req, step2Req} {
		var reply string
		for resp, genErr := range adapter.GenerateContent(sess1Ctx, req, false) {
			if genErr != nil {
				t.Fatalf("GenerateContent: %v", genErr)
			}
			reply = resp.Content.Parts[0].Text
		}
		if reply != "Sent to alice@example.com" {
			t.Fatalf("rehydrated reply = %q, want %q", reply, "Sent to alice@example.com")
		}
	}

	if seenSystem[0] != seenSystem[1] {
		t.Fatalf("system prompt drifted across steps in same session:\nstep1=%q\nstep2=%q", seenSystem[0], seenSystem[1])
	}
	if seenUser[0] != seenUser[1] {
		t.Fatalf("user prefix drifted across steps in same session:\nstep1=%q\nstep2=%q", seenUser[0], seenUser[1])
	}
	if strings.Contains(seenSystem[0], "alice@example.com") {
		t.Fatalf("raw PII leaked in scrubbed system prompt: %q", seenSystem[0])
	}

	sess2Ctx := model.WithSessionID(t.Context(), "sess-cache-2")
	for _, genErr := range adapter.GenerateContent(sess2Ctx, step1Req, false) {
		if genErr != nil {
			t.Fatalf("GenerateContent sess2: %v", genErr)
		}
	}
	if seenSystem[2] == seenSystem[0] {
		t.Fatalf("distinct sessions must not share scrub nonce: %q", seenSystem[2])
	}

	cacheKeyReq := &llm.LLMRequest{
		Config: &llm.GenerateContentConfig{
			SystemInstruction: llm.NewContentFromText("Owner is alice@example.com", llm.RoleUser),
			PromptCacheKey:    "aura-v1-cache-key",
		},
		Contents: []*llm.Content{
			llm.NewContentFromText("Email alice@example.com", llm.RoleUser),
		},
	}
	for range 2 {
		for _, genErr := range adapter.GenerateContent(t.Context(), cacheKeyReq, false) {
			if genErr != nil {
				t.Fatalf("GenerateContent cache key: %v", genErr)
			}
		}
	}
	if seenSystem[3] != seenSystem[4] {
		t.Fatalf("same PromptCacheKey drifted across calls:\n1=%q\n2=%q", seenSystem[3], seenSystem[4])
	}
}

func TestNewScrubMapWithNonceValidation(t *testing.T) {
	t.Parallel()

	for _, bad := range []string{"", "DEADBEEF", "dead:beef", "dead>beef", "0123456789abcdef0"} {
		t.Run("reject_"+bad, func(t *testing.T) {
			t.Parallel()
			if _, err := NewScrubMapWithNonce(bad); !fault.HasCode(err, ErrorCodeInvalidArgument) {
				t.Fatalf("NewScrubMapWithNonce(%q) err = %v, want %s", bad, err, ErrorCodeInvalidArgument)
			}
		})
	}

	m, err := NewScrubMapWithNonce("deadbeef")
	if err != nil {
		t.Fatalf("NewScrubMapWithNonce valid: %v", err)
	}
	if m.Nonce() != "deadbeef" {
		t.Fatalf("Nonce() = %q, want deadbeef", m.Nonce())
	}
}
