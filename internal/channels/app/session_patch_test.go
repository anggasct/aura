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

func TestAppPatchSessionSlashedAndNewSessions(t *testing.T) {
	t.Parallel()
	rig := newTestRig(t)
	_, tok, _ := rig.pairDevice(t, []string{"chat"})

	existingSlashed := "main/app/aaaaaaaaaaaaaaaaaaaaaaaaaa"
	newSlashed := "main/app/bbbbbbbbbbbbbbbbbbbbbbbbbb"
	otherOwnerSlashed := "main/app/cccccccccccccccccccccccccc"
	invalidPayloadSlashed := "main/app/dddddddddddddddddddddddddd"
	legacyID := "legacy-session-1"

	now := time.Now().UTC().Truncate(time.Millisecond)
	svc := turnstore.NewSessionService(rig.db)
	for _, sess := range []*turn.Session{
		{
			ID:        existingSlashed,
			OwnerID:   principal.OwnerID,
			AgentID:   "main",
			Origin:    "app",
			CreatedAt: now,
			UpdatedAt: now,
		},
		{
			ID:        otherOwnerSlashed,
			OwnerID:   "other-owner",
			AgentID:   "main",
			Origin:    "app",
			CreatedAt: now,
			UpdatedAt: now,
		},
		{
			ID:        legacyID,
			OwnerID:   principal.OwnerID,
			AgentID:   "main",
			Origin:    "app",
			CreatedAt: now,
			UpdatedAt: now,
		},
	} {
		if err := svc.Create(t.Context(), sess); err != nil {
			t.Fatalf("Create session %s: %v", sess.ID, err)
		}
	}

	client := rig.server.Client()

	doPatch := func(t *testing.T, urlPath, body string) (int, []byte) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPatch, rig.server.URL+urlPath, bytes.NewBufferString(body))
		if err != nil {
			t.Fatalf("NewRequest %s: %v", urlPath, err)
		}
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("PATCH %s: %v", urlPath, err)
		}
		defer func() { _ = resp.Body.Close() }()
		var buf bytes.Buffer
		if _, err := buf.ReadFrom(resp.Body); err != nil {
			t.Fatalf("read body %s: %v", urlPath, err)
		}
		return resp.StatusCode, buf.Bytes()
	}

	t.Run("existing slashed session sets node target and resets to station", func(t *testing.T) {
		status, raw := doPatch(t, "/v1/app/sessions/"+existingSlashed, `{"execution_target":{"mode":"node","device_id":"dev_mac_1","workspace_alias":"repo"}}`)
		if status != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", status, string(raw))
		}
		var out struct {
			SessionID       string                `json:"session_id"`
			ExecutionTarget *turn.ExecutionTarget `json:"execution_target"`
		}
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		if out.SessionID != existingSlashed || out.ExecutionTarget == nil || out.ExecutionTarget.Mode != turn.ExecutionTargetModeNode || out.ExecutionTarget.DeviceID != "dev_mac_1" || out.ExecutionTarget.WorkspaceAlias != "repo" {
			t.Fatalf("unexpected response: %+v", out)
		}
		stored, err := svc.Get(t.Context(), existingSlashed)
		if err != nil {
			t.Fatalf("Get session: %v", err)
		}
		storedTarget := turnstore.GetSessionExecutionTarget(&stored)
		if storedTarget == nil || storedTarget.Mode != turn.ExecutionTargetModeNode || storedTarget.DeviceID != "dev_mac_1" {
			t.Fatalf("stored execution_target = %+v, want node/dev_mac_1", storedTarget)
		}

		status, raw = doPatch(t, "/v1/app/sessions/"+existingSlashed, `{"execution_target":{"mode":"station"}}`)
		if status != http.StatusOK {
			t.Fatalf("reset status = %d, want 200; body=%s", status, string(raw))
		}
		stored, err = svc.Get(t.Context(), existingSlashed)
		if err != nil {
			t.Fatalf("Get session after reset: %v", err)
		}
		resetTarget := turnstore.GetSessionExecutionTarget(&stored)
		if resetTarget != nil && resetTarget.Mode != turn.ExecutionTargetModeStation {
			t.Fatalf("stored execution_target after reset = %+v, want station/nil", resetTarget)
		}
	})

	t.Run("brand new native slashed session is created for owner", func(t *testing.T) {
		status, raw := doPatch(t, "/v1/app/sessions/"+newSlashed, `{"execution_target":{"mode":"node","device_id":"dev_win_2"}}`)
		if status != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", status, string(raw))
		}
		stored, err := svc.Get(t.Context(), newSlashed)
		if err != nil {
			t.Fatalf("Get newly created session: %v", err)
		}
		if stored.OwnerID != principal.OwnerID || stored.AgentID != "main" {
			t.Fatalf("stored owner/agent = %q/%q", stored.OwnerID, stored.AgentID)
		}
		storedTarget := turnstore.GetSessionExecutionTarget(&stored)
		if storedTarget == nil || storedTarget.Mode != turn.ExecutionTargetModeNode || storedTarget.DeviceID != "dev_win_2" {
			t.Fatalf("stored execution_target = %+v, want node/dev_win_2", storedTarget)
		}
	})

	t.Run("existing legacy non-slashed session still patches", func(t *testing.T) {
		status, raw := doPatch(t, "/v1/app/sessions/"+legacyID, `{"execution_target":{"mode":"node","device_id":"dev_legacy"}}`)
		if status != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", status, string(raw))
		}
	})

	t.Run("cross-owner slashed session is forbidden", func(t *testing.T) {
		status, _ := doPatch(t, "/v1/app/sessions/"+otherOwnerSlashed, `{"execution_target":{"mode":"node","device_id":"dev_mac_1"}}`)
		if status != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", status)
		}
	})

	t.Run("reserved internal session is forbidden", func(t *testing.T) {
		status, _ := doPatch(t, "/v1/app/sessions/wf-run-1", `{"execution_target":{"mode":"node","device_id":"dev_mac_1"}}`)
		if status != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", status)
		}
	})

	t.Run("non-native missing session returns not found", func(t *testing.T) {
		for _, id := range []string{"missing-session", "main/app/too-short", existingSlashed + "/extra"} {
			status, _ := doPatch(t, "/v1/app/sessions/"+id, `{"execution_target":{"mode":"node","device_id":"dev_mac_1"}}`)
			if status != http.StatusNotFound {
				t.Fatalf("id=%q status = %d, want 404", id, status)
			}
		}
	})

	t.Run("invalid execution_target fails before creating brand-new session", func(t *testing.T) {
		status, _ := doPatch(t, "/v1/app/sessions/"+invalidPayloadSlashed, `{"execution_target":{"mode":"node"}}`)
		if status != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", status)
		}
		if _, err := svc.Get(t.Context(), invalidPayloadSlashed); err == nil {
			t.Fatalf("session %s should not have been created on invalid payload", invalidPayloadSlashed)
		}
	})

	t.Run("subroute suffixes do not conflict with session patch", func(t *testing.T) {
		modeStatus, modeRaw := doPatch(t, "/v1/app/sessions/"+existingSlashed+"/mode", `{"mode":"steer"}`)
		if modeStatus != http.StatusOK {
			t.Fatalf("PATCH /mode status = %d, want 200; body=%s", modeStatus, string(modeRaw))
		}
		titleStatus, titleRaw := doPatch(t, "/v1/app/sessions/"+existingSlashed+"/title", `{"title":"Remote Build"}`)
		if titleStatus != http.StatusOK {
			t.Fatalf("PATCH /title status = %d, want 200; body=%s", titleStatus, string(titleRaw))
		}
		eventsStatus, _ := doPatch(t, "/v1/app/sessions/"+existingSlashed+"/events", `{"execution_target":{"mode":"station"}}`)
		if eventsStatus != http.StatusNotFound {
			t.Fatalf("PATCH /events status = %d, want 404", eventsStatus)
		}
	})
}
