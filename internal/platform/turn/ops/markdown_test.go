package turnops

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func TestMarkdownTranscriptKeepsWhatWasSaidAndRedactsIt(t *testing.T) {
	db := openOpsTestDB(t)
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	vault := secret.New()
	vault.Set("api_key", "super-secret-vault-value-99")
	seedOpsSession(t, db, "sess-md", "owner-1")
	for i, event := range []struct{ kind, payload string }{
		{turnstore.EventKindMessage, `{"content":{"role":"user","parts":[{"text":"my key is super-secret-vault-value-99"}]}}`},
		{turnstore.EventKindMessage, `{"content":{"role":"model","parts":[{"text":"secret thought","thought":true},{"text":"Noted."}]}}`},
		{turnstore.EventKindMessage, `{"partial":true,"content":{"role":"model","parts":[{"text":"half a sen"}]}}`},
		{turnstore.EventKindMessage, `{"wakeup":{"kind":"team"},"content":{"role":"user","parts":[{"text":"worker report"}]}}`},
		{"tool.result", `{"output":"tool noise"}`},
	} {
		appendOpsEvent(t, db, &turn.Event{
			ID: "md-" + string(rune('a'+i)), SessionID: "sess-md", TurnID: "turn-1", InvocationID: "inv-1", Author: "user",
			Kind: event.kind, SchemaVersion: 1, Payload: json.RawMessage(event.payload), CreatedAt: now.Add(time.Duration(i) * time.Second),
		})
	}

	got, err := MarkdownTranscript(t.Context(), db, vault, "sess-md", "owner-1")
	if err != nil {
		t.Fatalf("MarkdownTranscript: %v", err)
	}
	for _, want := range []string{"# ", "**You** · 2026-11-30 12:00 UTC", "**Aura**", "Noted."} {
		if !strings.Contains(got.Markdown, want) {
			t.Errorf("markdown lacks %q:\n%s", want, got.Markdown)
		}
	}
	for _, forbidden := range []string{"super-secret-vault-value-99", "secret thought", "half a sen", "worker report", "tool noise"} {
		if strings.Contains(got.Markdown, forbidden) {
			t.Errorf("markdown holds %q:\n%s", forbidden, got.Markdown)
		}
	}
	if got.Truncated {
		t.Error("truncated = true")
	}

	if _, err := MarkdownTranscript(t.Context(), db, vault, "sess-md", "someone-else"); !fault.HasCode(err, turnstore.ErrorCodePolicyDenied) {
		t.Errorf("another owner = %v", err)
	}
	if _, err := MarkdownTranscript(t.Context(), db, vault, "sess-none", "owner-1"); !fault.HasCode(err, turnstore.ErrorCodeSessionNotFound) {
		t.Errorf("unknown session = %v", err)
	}
}
