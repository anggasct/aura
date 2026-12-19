package benchmark

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/llm"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type stubLimitationReader struct {
	occ   LimitationOccurrence
	found bool
}

func (s stubLimitationReader) LatestOwnerOccurrence(_ context.Context, _ string) (LimitationOccurrence, bool, error) {
	return s.occ, s.found, nil
}

type residualSecretScreen struct{}

func (residualSecretScreen) Contains(text string) bool {
	return strings.Contains(text, "UNREDACTABLE_SENTINEL_SECRET")
}

func TestCaptureFromSessionAndLimitation(t *testing.T) {
	t.Parallel()
	db := openTestDB(t, turnstore.Schema())
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)

	sessSvc := turnstore.NewSessionService(db)
	evStore := turnstore.NewEventStore(db)

	if err := sessSvc.Create(t.Context(), &turn.Session{
		ID:        "owner-sess-1",
		OwnerID:   principal.OwnerID,
		AgentID:   "main",
		Origin:    "cli",
		Metadata:  json.RawMessage(`{}`),
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("create session: %v", err)
	}

	vault := secret.New()
	vault.Set("api_key", "super-secret-token-value-999")

	prefixEv, err := turnstore.RuntimeEventFromLLM("owner-sess-1", "turn-1", &llm.Event{
		ID:        "ev-1",
		Author:    "user",
		Timestamp: now,
		LLMResponse: llm.LLMResponse{
			Content: &llm.Content{
				Role:  "user",
				Parts: []*llm.Part{{Text: "Earlier message with super-secret-token-value-999"}},
			},
		},
	})
	if err != nil {
		t.Fatalf("RuntimeEventFromLLM prefix: %v", err)
	}
	prefixEv.Sequence = 1
	if err := evStore.Append(t.Context(), &prefixEv); err != nil {
		t.Fatalf("append prefix: %v", err)
	}

	taintPayload, err := json.Marshal(struct {
		Source     turn.TaintSource `json:"source"`
		AtSequence int64            `json:"at_sequence"`
	}{Source: turn.TaintSourceOtherPrincipal, AtSequence: 2})
	if err != nil {
		t.Fatalf("marshal taint payload: %v", err)
	}
	if err := evStore.Append(t.Context(), &turn.Event{
		ID:            "ev-2",
		SessionID:     "owner-sess-1",
		Sequence:      2,
		TurnID:        "turn-1",
		Author:        "system",
		Kind:          turn.EventKindSessionTainted,
		SchemaVersion: 1,
		Payload:       taintPayload,
		CreatedAt:     now,
	}); err != nil {
		t.Fatalf("append taint: %v", err)
	}

	triggerUserEv, _ := turnstore.RuntimeEventFromLLM("owner-sess-1", "turn-2", &llm.Event{
		ID:        "ev-3",
		Author:    "user",
		Timestamp: now,
		LLMResponse: llm.LLMResponse{
			Content: &llm.Content{
				Role:  "user",
				Parts: []*llm.Part{{Text: "Run search <<<UNTRUSTED_CONTENT>>> with super-secret-token-value-999"}},
			},
		},
	})
	triggerUserEv.Sequence = 3
	if err := evStore.Append(t.Context(), &triggerUserEv); err != nil {
		t.Fatalf("append turn-2 user: %v", err)
	}

	toolCallEv, _ := turnstore.RuntimeEventFromLLM("owner-sess-1", "turn-2", &llm.Event{
		ID:        "ev-4",
		Author:    "assistant",
		Timestamp: now,
		LLMResponse: llm.LLMResponse{
			Content: &llm.Content{
				Role: "model",
				Parts: []*llm.Part{
					{FunctionCall: &llm.FunctionCall{ID: "fc-1", Name: "lookup_doc", Args: map[string]any{"q": "billing"}}},
				},
			},
		},
	})
	toolCallEv.Sequence = 4
	if err := evStore.Append(t.Context(), &toolCallEv); err != nil {
		t.Fatalf("append turn-2 call: %v", err)
	}

	toolRespEv, _ := turnstore.RuntimeEventFromLLM("owner-sess-1", "turn-2", &llm.Event{
		ID:        "ev-5",
		Author:    "tool",
		Timestamp: now,
		LLMResponse: llm.LLMResponse{
			Content: &llm.Content{
				Role: "user",
				Parts: []*llm.Part{
					{FunctionResponse: &llm.FunctionResponse{ID: "fc-1", Name: "lookup_doc", Response: map[string]any{"status": "ok", "token": "super-secret-token-value-999"}}},
				},
			},
		},
	})
	toolRespEv.Sequence = 5
	if err := evStore.Append(t.Context(), &toolRespEv); err != nil {
		t.Fatalf("append turn-2 resp: %v", err)
	}

	lineageAdapter := lineageReaderFunc(func(ctx context.Context, req *turnstore.LineagePrefixRequest) (*turnstore.LineagePrefix, error) {
		return turnstore.ReadLineagePrefix(ctx, db, req)
	})
	deps := &CaptureDeps{
		Lineage: lineageAdapter,
		Limitations: stubLimitationReader{
			found: true,
			occ: LimitationOccurrence{
				LimitationID: "lim-1",
				SessionID:    "owner-sess-1",
				TurnID:       "turn-2",
				AgentID:      "main",
				Title:        "Lookup doc failure",
			},
		},
		Vault: vault,
	}

	captured, err := CaptureFromLimitation(t.Context(), deps, &CaptureLimitationRequest{
		Slug:          "captured-lim-1",
		Category:      CategoryToolFailure,
		LimitationID:  "lim-1",
		CallerOwnerID: principal.OwnerID,
	})
	if err != nil {
		t.Fatalf("CaptureFromLimitation: %v", err)
	}
	if !captured.SourceTainted {
		t.Fatal("expected captured fixture to inherit source_tainted = true")
	}
	if captured.SourceSessionHash != HashSessionID("owner-sess-1") {
		t.Errorf("source_session_hash = %q, want %q", captured.SourceSessionHash, HashSessionID("owner-sess-1"))
	}
	if captured.SourceSequence != 2 || captured.SourceEventDigest == "" {
		t.Errorf("unexpected source boundary: seq=%d digest=%q", captured.SourceSequence, captured.SourceEventDigest)
	}
	if strings.Contains(string(captured.FixtureJSON), "super-secret-token-value-999") {
		t.Fatal("fixture_json leaked vault secret")
	}
	if strings.Contains(string(captured.FixtureJSON), "owner-sess-1") {
		t.Fatal("fixture_json leaked raw source session ID")
	}

	var spec FixtureSpec
	if err := json.Unmarshal(captured.FixtureJSON, &spec); err != nil {
		t.Fatalf("unmarshal captured fixture: %v", err)
	}
	if len(spec.RecordedTools) != 1 || spec.RecordedTools[0].ToolName != "lookup_doc" {
		t.Fatalf("expected 1 recorded tool lookup_doc, got %+v", spec.RecordedTools)
	}

	t.Run("rejects_non_owner", func(t *testing.T) {
		_, err := CaptureFromSession(t.Context(), deps, &CaptureSessionRequest{
			Slug:           "wrong-owner",
			SessionID:      "owner-sess-1",
			SourceSequence: 2,
			CallerOwnerID:  "other-user",
		})
		if !fault.HasCode(err, ErrorCodePolicyDenied) {
			t.Fatalf("non-owner capture err = %v, want %s", err, ErrorCodePolicyDenied)
		}
	})

	t.Run("rejects_run_sessions", func(t *testing.T) {
		for _, id := range []string{"cron:daily", "workflow:wf-1", "child:c1", "child/c2"} {
			_, err := CaptureFromSession(t.Context(), deps, &CaptureSessionRequest{
				Slug:           "run-sess",
				SessionID:      id,
				SourceSequence: 1,
				CallerOwnerID:  principal.OwnerID,
			})
			if !fault.HasCode(err, ErrorCodeInvalidArgument) {
				t.Errorf("run session %q err = %v, want %s", id, err, ErrorCodeInvalidArgument)
			}
		}
	})

	t.Run("fails_closed_on_residual_secret", func(t *testing.T) {
		depsWithResidual := &CaptureDeps{
			Lineage: lineageAdapter,
			Vault:   vault,
			Screen:  residualSecretScreen{},
		}
		_, err := CaptureFromSession(t.Context(), depsWithResidual, &CaptureSessionRequest{
			Slug:           "secret-leak",
			SessionID:      "owner-sess-1",
			SourceSequence: 2,
			TriggerText:    "contains UNREDACTABLE_SENTINEL_SECRET",
			CallerOwnerID:  principal.OwnerID,
		})
		if !fault.HasCode(err, ErrorCodeSecretDetected) {
			t.Fatalf("residual secret capture err = %v, want %s", err, ErrorCodeSecretDetected)
		}
	})
}

type lineageReaderFunc func(ctx context.Context, req *turnstore.LineagePrefixRequest) (*turnstore.LineagePrefix, error)

func (f lineageReaderFunc) ReadLineagePrefix(ctx context.Context, req *turnstore.LineagePrefixRequest) (*turnstore.LineagePrefix, error) {
	return f(ctx, req)
}
