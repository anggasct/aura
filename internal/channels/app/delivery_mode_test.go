package appchannel_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func TestAppSessionDeliveryModeEndpointAndSteeredMessageResponse(t *testing.T) {
	t.Parallel()
	rig := newTestRig(t)
	_, tok, _ := rig.pairDevice(t, []string{"chat"})

	sessID := "main/app/mode-test-1"
	now := time.Now().UTC().Truncate(time.Millisecond)
	if err := turnstore.NewSessionService(rig.db).Create(t.Context(), &turn.Session{
		ID:        sessID,
		OwnerID:   principal.OwnerID,
		AgentID:   "main",
		Origin:    "app",
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("Create session: %v", err)
	}

	client := rig.server.Client()

	listReq, err := http.NewRequestWithContext(t.Context(), http.MethodGet, rig.server.URL+"/v1/app/sessions", http.NoBody)
	if err != nil {
		t.Fatalf("NewRequest list: %v", err)
	}
	listReq.Header.Set("Authorization", "Bearer "+tok)
	listResp, err := client.Do(listReq)
	if err != nil {
		t.Fatalf("GET /v1/app/sessions: %v", err)
	}
	defer func() { _ = listResp.Body.Close() }()
	if listResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/app/sessions status = %d", listResp.StatusCode)
	}
	var listed struct {
		Sessions []struct {
			ID                   string `json:"id"`
			DeliveryMode         string `json:"delivery_mode"`
			DeliveryModeOverride string `json:"delivery_mode_override"`
		} `json:"sessions"`
	}
	if err := json.NewDecoder(listResp.Body).Decode(&listed); err != nil {
		t.Fatalf("decode sessions: %v", err)
	}
	if len(listed.Sessions) == 0 || listed.Sessions[0].DeliveryMode != string(turn.DeliveryModeQueue) {
		t.Fatalf("initial sessions = %+v, want delivery_mode=queue", listed.Sessions)
	}

	patchReq, err := http.NewRequestWithContext(t.Context(), http.MethodPatch, rig.server.URL+"/v1/app/sessions/"+sessID+"/mode", bytes.NewBufferString(`{"mode":"steer"}`))
	if err != nil {
		t.Fatalf("NewRequest patch: %v", err)
	}
	patchReq.Header.Set("Authorization", "Bearer "+tok)
	patchReq.Header.Set("Content-Type", "application/json")
	patchResp, err := client.Do(patchReq)
	if err != nil {
		t.Fatalf("PATCH /mode: %v", err)
	}
	defer func() { _ = patchResp.Body.Close() }()
	if patchResp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH /mode status = %d", patchResp.StatusCode)
	}
	var modeResp struct {
		SessionID       string `json:"session_id"`
		EffectiveMode   string `json:"effective_mode"`
		SessionOverride string `json:"session_override"`
		DefaultMode     string `json:"default_mode"`
		Updated         bool   `json:"updated"`
	}
	if err := json.NewDecoder(patchResp.Body).Decode(&modeResp); err != nil {
		t.Fatalf("decode mode resp: %v", err)
	}
	if modeResp.EffectiveMode != "steer" || modeResp.SessionOverride != "steer" || !modeResp.Updated {
		t.Fatalf("mode resp = %+v, want steer", modeResp)
	}

	badReq, err := http.NewRequestWithContext(t.Context(), http.MethodPatch, rig.server.URL+"/v1/app/sessions/wf-run-1/mode", bytes.NewBufferString(`{"mode":"steer"}`))
	if err != nil {
		t.Fatalf("NewRequest bad: %v", err)
	}
	badReq.Header.Set("Authorization", "Bearer "+tok)
	badReq.Header.Set("Content-Type", "application/json")
	badResp, err := client.Do(badReq)
	if err != nil {
		t.Fatalf("PATCH reserved: %v", err)
	}
	defer func() { _ = badResp.Body.Close() }()
	if badResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("reserved session PATCH status = %d, want 400", badResp.StatusCode)
	}

	rig.turns.nextRes = &appchannel.SubmitResult{
		TurnID:  "turn-active-1",
		Steered: true,
		SteerID: "steer-xyz",
	}
	msgReq, err := http.NewRequestWithContext(t.Context(), http.MethodPost, rig.server.URL+"/v1/app/sessions/"+sessID+"/messages", bytes.NewBufferString(`{"text":"pivot now"}`))
	if err != nil {
		t.Fatalf("NewRequest msg: %v", err)
	}
	msgReq.Header.Set("Authorization", "Bearer "+tok)
	msgReq.Header.Set("Content-Type", "application/json")
	msgResp, err := client.Do(msgReq)
	if err != nil {
		t.Fatalf("POST /messages: %v", err)
	}
	defer func() { _ = msgResp.Body.Close() }()
	if msgResp.StatusCode != http.StatusAccepted {
		t.Fatalf("POST /messages status = %d", msgResp.StatusCode)
	}
	var msgDecoded struct {
		TurnID  string `json:"turn_id"`
		Steered bool   `json:"steered"`
		SteerID string `json:"steer_id"`
	}
	if err := json.NewDecoder(msgResp.Body).Decode(&msgDecoded); err != nil {
		t.Fatalf("decode msg resp: %v", err)
	}
	if !msgDecoded.Steered || msgDecoded.TurnID != "turn-active-1" || msgDecoded.SteerID != "steer-xyz" {
		t.Fatalf("steered msg resp = %+v, want steered=true turn_id=turn-active-1 steer_id=steer-xyz", msgDecoded)
	}

	emptyReq, err := http.NewRequestWithContext(t.Context(), http.MethodPatch, rig.server.URL+"/v1/app/sessions/"+sessID+"/mode", bytes.NewBufferString(`{"mode":""}`))
	if err != nil {
		t.Fatalf("NewRequest empty mode: %v", err)
	}
	emptyReq.Header.Set("Authorization", "Bearer "+tok)
	emptyReq.Header.Set("Content-Type", "application/json")
	emptyResp, err := client.Do(emptyReq)
	if err != nil {
		t.Fatalf("PATCH empty mode: %v", err)
	}
	defer func() { _ = emptyResp.Body.Close() }()
	if emptyResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty mode PATCH status = %d, want 400", emptyResp.StatusCode)
	}

	uncreatedNativeID := "main/app/abcdefghijklmnopqrstuvwxyz"
	freshReq, err := http.NewRequestWithContext(t.Context(), http.MethodPatch, rig.server.URL+"/v1/app/sessions/"+uncreatedNativeID+"/mode", bytes.NewBufferString(`{"mode":"interrupt"}`))
	if err != nil {
		t.Fatalf("NewRequest uncreated native session: %v", err)
	}
	freshReq.Header.Set("Authorization", "Bearer "+tok)
	freshReq.Header.Set("Content-Type", "application/json")
	freshResp, err := client.Do(freshReq)
	if err != nil {
		t.Fatalf("PATCH uncreated native session: %v", err)
	}
	defer func() { _ = freshResp.Body.Close() }()
	if freshResp.StatusCode != http.StatusOK {
		t.Fatalf("uncreated native session PATCH status = %d, want 200", freshResp.StatusCode)
	}
}
