package httpchat

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	auramodel "github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/principal"
)

func TestChatCompletionTierHeaderOwnerOnly(t *testing.T) {
	fixture := newChatFixture(t, chatFixtureOptions{})
	ownerKey := fixture.keys.add(t, principal.ClassOwner, testPersona)
	guestKey := fixture.keys.add(t, principal.ClassPublic, testPersona)

	postWithTier := func(token, tier string) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", strings.NewReader(chatBody(userMessage("hello"))))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		if tier != "" {
			req.Header.Set(TierHeader, tier)
		}
		rec := httptest.NewRecorder()
		fixture.handler.ServeHTTP(rec, req)
		return rec
	}

	if rec := postWithTier(ownerKey.Plaintext, "fast"); rec.Code != http.StatusOK {
		t.Fatalf("owner fast status = %d, want 200", rec.Code)
	}
	if rec := postWithTier(ownerKey.Plaintext, "deep"); rec.Code != http.StatusOK {
		t.Fatalf("owner deep status = %d, want 200", rec.Code)
	}
	if rec := postWithTier(ownerKey.Plaintext, "turbo"); rec.Code != http.StatusBadRequest {
		t.Fatalf("owner invalid tier status = %d, want 400", rec.Code)
	}
	if created := fixture.sessions.createdSessions(); len(created) != 2 {
		t.Fatalf("created sessions after invalid tier = %d, want 2 (zero session created on 400)", len(created))
	}
	if rec := postWithTier(guestKey.Plaintext, "deep"); rec.Code != http.StatusOK {
		t.Fatalf("guest deep tier status = %d, want 200 (silently ignored)", rec.Code)
	}
	if rec := postWithTier(guestKey.Plaintext, "turbo"); rec.Code != http.StatusOK {
		t.Fatalf("guest invalid tier status = %d, want 200 (silently ignored)", rec.Code)
	}

	turns := fixture.runtime.requests()
	if len(turns) != 4 {
		t.Fatalf("turns = %d, want 4", len(turns))
	}
	if turns[0].TierHint != auramodel.TierHintFast {
		t.Errorf("turns[0].TierHint = %q, want fast", turns[0].TierHint)
	}
	if turns[1].TierHint != auramodel.TierHintDeep {
		t.Errorf("turns[1].TierHint = %q, want deep", turns[1].TierHint)
	}
	if turns[2].TierHint != auramodel.TierHintAuto {
		t.Errorf("guest deep turns[2].TierHint = %q, want empty", turns[2].TierHint)
	}
	if turns[3].TierHint != auramodel.TierHintAuto {
		t.Errorf("guest invalid turns[3].TierHint = %q, want empty", turns[3].TierHint)
	}
}

func TestChatCompletionEffortHintValidationAndForwarding(t *testing.T) {
	fixture := newChatFixture(t, chatFixtureOptions{})
	ownerKey := fixture.keys.add(t, principal.ClassOwner, testPersona)
	guestKey := fixture.keys.add(t, principal.ClassPublic, testPersona)

	postWithEffort := func(token, effort string) *httptest.ResponseRecorder {
		body := `{"messages":[{"role":"user","content":"hello"}],"effort_hint":"` + effort + `"}`
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		fixture.handler.ServeHTTP(rec, req)
		return rec
	}

	if rec := postWithEffort(ownerKey.Plaintext, "high"); rec.Code != http.StatusOK {
		t.Fatalf("owner high status = %d, want 200", rec.Code)
	}
	if rec := postWithEffort(ownerKey.Plaintext, "off"); rec.Code != http.StatusOK {
		t.Fatalf("owner off status = %d, want 200", rec.Code)
	}
	if rec := postWithEffort(ownerKey.Plaintext, "turbo"); rec.Code != http.StatusBadRequest {
		t.Fatalf("owner invalid effort status = %d, want 400", rec.Code)
	}
	if created := fixture.sessions.createdSessions(); len(created) != 2 {
		t.Fatalf("created sessions after invalid effort = %d, want 2", len(created))
	}
	if rec := postWithEffort(guestKey.Plaintext, "high"); rec.Code != http.StatusOK {
		t.Fatalf("guest valid effort status = %d, want 200", rec.Code)
	}
	if rec := postWithEffort(guestKey.Plaintext, "turbo"); rec.Code != http.StatusBadRequest {
		t.Fatalf("guest invalid effort status = %d, want 400", rec.Code)
	}

	turns := fixture.runtime.requests()
	if len(turns) != 3 {
		t.Fatalf("turns = %d, want 3", len(turns))
	}
	if turns[0].EffortHint != auramodel.EffortHigh {
		t.Errorf("turns[0].EffortHint = %q, want high", turns[0].EffortHint)
	}
	if turns[1].EffortHint != auramodel.EffortOff {
		t.Errorf("turns[1].EffortHint = %q, want off", turns[1].EffortHint)
	}
	if turns[2].EffortHint != auramodel.EffortAuto {
		t.Errorf("guest turns[2].EffortHint = %q, want empty", turns[2].EffortHint)
	}
}
