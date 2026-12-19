package appchannel_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func TestDeleteSessionEndpointContractAndBroadcast(t *testing.T) {
	ctx := t.Context()
	rig := newTestRig(t)

	_, chatCred, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat})
	_, noChatCred, _ := rig.pairDevice(t, []string{appdevice.CapabilityApprovals})

	ss := turnstore.NewSessionService(rig.db)
	es := turnstore.NewEventStore(rig.db)
	now := time.Now().UTC()

	leafID := "main/app/leafdelete1234567890123456"
	parentID := "main/app/parentdel1234567890123456"
	otherID := "main/app/otheruser1234567890123456"
	busyID := "main/app/busydelet1234567890123456"

	for _, s := range []*turn.Session{
		{ID: leafID, OwnerID: principal.OwnerID, AgentID: "main", Origin: string(turn.OriginApp), CreatedAt: now, UpdatedAt: now},
		{ID: parentID, OwnerID: principal.OwnerID, AgentID: "main", Origin: string(turn.OriginApp), CreatedAt: now, UpdatedAt: now},
		{ID: otherID, OwnerID: "other-principal", AgentID: "main", Origin: string(turn.OriginApp), CreatedAt: now, UpdatedAt: now},
		{ID: busyID, OwnerID: principal.OwnerID, AgentID: "main", Origin: string(turn.OriginApp), CreatedAt: now, UpdatedAt: now},
	} {
		if err := ss.Create(ctx, s); err != nil {
			t.Fatalf("Create(%s): %v", s.ID, err)
		}
	}
	if err := es.Append(ctx, &turn.Event{
		ID:            "ev_p_1",
		SessionID:     parentID,
		Sequence:      1,
		TurnID:        "t1",
		Author:        "user",
		Kind:          "message.completed",
		SchemaVersion: 1,
		Payload:       json.RawMessage(`{"text":"hi"}`),
		CreatedAt:     now,
	}); err != nil {
		t.Fatalf("Append: %v", err)
	}
	forkRes, err := turnstore.ForkSession(ctx, rig.db, &turnstore.ForkRequest{
		SourceSessionID: parentID,
		SourceSequence:  1,
		CallerOwnerID:   principal.OwnerID,
		ChildOrigin:     "app",
		Now:             now.Add(time.Second),
	})
	if err != nil {
		t.Fatalf("ForkSession: %v", err)
	}

	rig.turns.mu.Lock()
	rig.turns.active = map[string]bool{busyID: true}
	rig.turns.mu.Unlock()

	doDelete := func(cred, path string) (int, map[string]any) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodDelete, rig.server.URL+path, http.NoBody)
		if err != nil {
			t.Fatalf("NewRequestWithContext: %v", err)
		}
		req.Header.Set("Authorization", "Bearer "+cred)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("Do DELETE %s: %v", path, err)
		}
		defer func() { _ = resp.Body.Close() }()
		var body map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
			t.Fatalf("Decode body: %v", err)
		}
		return resp.StatusCode, body
	}

	errCodeOf := func(body map[string]any) string {
		e, _ := body["error"].(map[string]any)
		code, _ := e["code"].(string)
		return code
	}

	t.Run("missing chat capability returns 403 capability_denied", func(t *testing.T) {
		status, body := doDelete(noChatCred, "/v1/app/sessions/"+leafID)
		if status != http.StatusForbidden || errCodeOf(body) != "capability_denied" {
			t.Fatalf("got status=%d code=%q, want 403 capability_denied", status, errCodeOf(body))
		}
	})

	t.Run("non-owner session returns 403 forbidden", func(t *testing.T) {
		status, body := doDelete(chatCred, "/v1/app/sessions/"+otherID)
		if status != http.StatusForbidden || errCodeOf(body) != "forbidden" {
			t.Fatalf("got status=%d code=%q, want 403 forbidden", status, errCodeOf(body))
		}
	})

	t.Run("internal run session returns 400 invalid_argument", func(t *testing.T) {
		status, body := doDelete(chatCred, "/v1/app/sessions/wf-internal-1")
		if status != http.StatusBadRequest || errCodeOf(body) != "invalid_argument" {
			t.Fatalf("got status=%d code=%q, want 400 invalid_argument", status, errCodeOf(body))
		}
	})

	t.Run("session with active turn returns 409 session_busy", func(t *testing.T) {
		status, body := doDelete(chatCred, "/v1/app/sessions/"+busyID)
		if status != http.StatusConflict || errCodeOf(body) != "session_busy" {
			t.Fatalf("got status=%d code=%q, want 409 session_busy", status, errCodeOf(body))
		}
	})

	t.Run("owner leaf session deletes with 200 and broadcasts session.deleted", func(t *testing.T) {
		sub := rig.hub.Subscribe(t.Context(), principal.OwnerID, rig.hub.Epoch(), 0)
		defer sub.Close()

		status, body := doDelete(chatCred, "/v1/app/sessions/"+leafID)
		if status != http.StatusOK {
			t.Fatalf("got status=%d body=%v, want 200", status, body)
		}
		if deleted, _ := body["deleted"].(bool); !deleted {
			t.Fatalf("deleted = %v, want true", body["deleted"])
		}
		if sid, _ := body["session_id"].(string); sid != leafID {
			t.Fatalf("session_id = %q, want %q", sid, leafID)
		}

		deadline := time.After(2 * time.Second)
		for {
			select {
			case frame := <-sub.Frames():
				if frame.Stream == turn.HubStreamSystem {
					continue
				}
				if frame.Stream != turn.HubStreamChat || frame.Type != "session.deleted" || frame.SessionID != leafID {
					t.Fatalf("unexpected WS frame: %+v", frame)
				}
				return
			case <-deadline:
				t.Fatal("timed out waiting for session.deleted WS broadcast")
			}
		}
	})

	t.Run("parent session with fork returns 409 session_has_forks then deletes bottom-up with cascade_forks=true", func(t *testing.T) {
		status, body := doDelete(chatCred, "/v1/app/sessions/"+parentID)
		if status != http.StatusConflict || errCodeOf(body) != "session_has_forks" {
			t.Fatalf("got status=%d code=%q, want 409 session_has_forks", status, errCodeOf(body))
		}

		status, body = doDelete(chatCred, "/v1/app/sessions/"+parentID+"?cascade_forks=true")
		if status != http.StatusOK {
			t.Fatalf("cascade delete status=%d body=%v, want 200", status, body)
		}
		rawIDs, _ := body["deleted_session_ids"].([]any)
		gotIDs := make([]string, 0, len(rawIDs))
		for _, v := range rawIDs {
			if s, ok := v.(string); ok {
				gotIDs = append(gotIDs, s)
			}
		}
		wantIDs := []string{forkRes.ChildSessionID, parentID}
		if !slices.Equal(gotIDs, wantIDs) {
			t.Fatalf("deleted_session_ids = %v, want %v", gotIDs, wantIDs)
		}
	})
}
