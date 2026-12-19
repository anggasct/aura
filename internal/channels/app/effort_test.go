package appchannel_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/anggasct/aura/internal/platform/appdevice"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
)

func TestAppSendMessageEffortHintValidationAndForwarding(t *testing.T) {
	rig := newTestRig(t)
	_, cred, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat})

	send := func(effort string) int {
		t.Helper()
		payload := map[string]any{"text": "hello", "effort_hint": effort}
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, rig.server.URL+"/v1/app/sessions/main/app/abcdefghijklmnopqrstuvwxyz/messages", bytes.NewReader(raw))
		if err != nil {
			t.Fatalf("new request: %v", err)
		}
		req.Header.Set("Authorization", "Bearer "+cred)
		req.Header.Set("Content-Type", "application/json")
		resp, err := rig.server.Client().Do(req)
		if err != nil {
			t.Fatalf("Do: %v", err)
		}
		defer func() { _ = resp.Body.Close() }()
		return resp.StatusCode
	}

	if code := send("high"); code != http.StatusAccepted {
		t.Fatalf("valid effort_hint status = %d, want 202", code)
	}
	if code := send("turbo"); code != http.StatusBadRequest {
		t.Fatalf("invalid effort_hint status = %d, want 400", code)
	}

	rig.turns.mu.Lock()
	defer rig.turns.mu.Unlock()
	if len(rig.turns.submitted) != 1 || rig.turns.submitted[0].EffortHint != runtimeingress.EffortHigh {
		t.Fatalf("submitted turns = %+v, want 1 turn with EffortHint=high", rig.turns.submitted)
	}
}
