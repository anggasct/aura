package appchannel_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func TestAppSessionTitlePatchAndList(t *testing.T) {
	t.Parallel()
	rig := newTestRig(t)
	_, cred, _ := rig.pairDevice(t, []string{"chat"})

	sessID := "main/app/titlesess1234567890123456"
	now := time.Now().UTC().Truncate(time.Millisecond)
	if err := turnstore.NewSessionService(rig.db).Create(t.Context(), &turn.Session{
		ID: sessID, OwnerID: principal.OwnerID, AgentID: "main", Origin: "app", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("Create session: %v", err)
	}

	sub := rig.hub.Subscribe(t.Context(), principal.OwnerID, rig.hub.Epoch(), 0)
	defer sub.Close()
	client := rig.server.Client()

	req, err := http.NewRequestWithContext(t.Context(), http.MethodPatch, rig.server.URL+"/v1/app/sessions/"+sessID+"/title", bytes.NewBufferString(`{"title":"  Mobile Chat UX Polish  "}`))
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+cred)
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("PATCH title: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH title status = %d, want 200", resp.StatusCode)
	}
	var out struct {
		SessionID   string `json:"session_id"`
		Title       string `json:"title"`
		TitleLocked bool   `json:"title_locked"`
		Updated     bool   `json:"updated"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if out.SessionID != sessID || out.Title != "Mobile Chat UX Polish" || !out.TitleLocked || !out.Updated {
		t.Fatalf("PATCH title out = %+v", out)
	}

	deadline := time.After(2 * time.Second)
	for {
		select {
		case frame := <-sub.Frames():
			if frame.Stream == turn.HubStreamSystem {
				continue
			}
			if frame.Type != "session.updated" || frame.SessionID != sessID {
				t.Fatalf("hub frame = %+v, want session.updated for %s", frame, sessID)
			}
			goto frameReceived
		case <-deadline:
			t.Fatal("timed out waiting for session.updated frame")
		}
	}
frameReceived:

	listReq, err := http.NewRequestWithContext(t.Context(), http.MethodGet, rig.server.URL+"/v1/app/sessions", http.NoBody)
	if err != nil {
		t.Fatalf("NewRequest list: %v", err)
	}
	listReq.Header.Set("Authorization", "Bearer "+cred)
	listResp, err := client.Do(listReq)
	if err != nil {
		t.Fatalf("GET sessions: %v", err)
	}
	defer func() { _ = listResp.Body.Close() }()
	var listOut struct {
		Sessions []struct {
			ID          string `json:"id"`
			Title       string `json:"title"`
			TitleLocked bool   `json:"title_locked"`
		} `json:"sessions"`
	}
	if err := json.NewDecoder(listResp.Body).Decode(&listOut); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if len(listOut.Sessions) != 1 || listOut.Sessions[0].Title != "Mobile Chat UX Polish" || !listOut.Sessions[0].TitleLocked {
		t.Fatalf("GET sessions = %+v", listOut.Sessions)
	}

	badReq, err := http.NewRequestWithContext(t.Context(), http.MethodPatch, rig.server.URL+"/v1/app/sessions/"+sessID+"/title", bytes.NewBufferString(`{"title":"   "}`))
	if err != nil {
		t.Fatalf("NewRequest bad: %v", err)
	}
	badReq.Header.Set("Authorization", "Bearer "+cred)
	badReq.Header.Set("Content-Type", "application/json")
	badResp, err := client.Do(badReq)
	if err != nil {
		t.Fatalf("PATCH blank title: %v", err)
	}
	_ = badResp.Body.Close()
	if badResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("blank title status = %d, want 400", badResp.StatusCode)
	}
}
