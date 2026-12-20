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
	"github.com/anggasct/aura/internal/platform/workspace"
)

func TestAppPatchSessionSlashedAndNewSessions(t *testing.T) {
	t.Parallel()
	rig := newTestRig(t)
	projectStore := rig.projects
	_, tok, _ := rig.pairDevice(t, []string{"chat"})

	proj, err := projectStore.CreateProject(t.Context(), &workspace.CreateProjectRequest{
		OwnerID: principal.OwnerID,
		Name:    "Aura Core",
	})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	archivedProj, err := projectStore.CreateProject(t.Context(), &workspace.CreateProjectRequest{
		OwnerID: principal.OwnerID,
		Name:    "Old Archive",
	})
	if err != nil {
		t.Fatalf("CreateProject archived: %v", err)
	}
	if _, err := projectStore.SetProjectArchived(t.Context(), principal.OwnerID, archivedProj.ID, true); err != nil {
		t.Fatalf("SetProjectArchived: %v", err)
	}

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

	t.Run("existing slashed session sets project_id and resets to General", func(t *testing.T) {
		status, raw := doPatch(t, "/v1/app/sessions/"+existingSlashed, `{"project_id":"`+proj.ID+`"}`)
		if status != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", status, string(raw))
		}
		var out struct {
			SessionID string  `json:"session_id"`
			ProjectID *string `json:"project_id"`
		}
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		if out.SessionID != existingSlashed || out.ProjectID == nil || *out.ProjectID != proj.ID {
			t.Fatalf("unexpected response: %+v", out)
		}
		stored, err := svc.Get(t.Context(), existingSlashed)
		if err != nil {
			t.Fatalf("Get session: %v", err)
		}
		if stored.ProjectID != proj.ID {
			t.Fatalf("stored project_id = %q, want %q", stored.ProjectID, proj.ID)
		}

		status, raw = doPatch(t, "/v1/app/sessions/"+existingSlashed, `{"project_id":null}`)
		if status != http.StatusOK {
			t.Fatalf("reset status = %d, want 200; body=%s", status, string(raw))
		}
		stored, err = svc.Get(t.Context(), existingSlashed)
		if err != nil {
			t.Fatalf("Get session after reset: %v", err)
		}
		if stored.ProjectID != "" {
			t.Fatalf("stored project_id after reset = %q, want empty", stored.ProjectID)
		}
	})

	t.Run("brand new native slashed session is created for owner", func(t *testing.T) {
		status, raw := doPatch(t, "/v1/app/sessions/"+newSlashed, `{"project_id":"`+proj.ID+`"}`)
		if status != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", status, string(raw))
		}
		stored, err := svc.Get(t.Context(), newSlashed)
		if err != nil {
			t.Fatalf("Get newly created session: %v", err)
		}
		if stored.OwnerID != principal.OwnerID || stored.AgentID != "main" || stored.ProjectID != proj.ID {
			t.Fatalf("stored owner/agent/project = %q/%q/%q", stored.OwnerID, stored.AgentID, stored.ProjectID)
		}
	})

	t.Run("existing legacy non-slashed session still patches", func(t *testing.T) {
		status, raw := doPatch(t, "/v1/app/sessions/"+legacyID, `{"project_id":"`+proj.ID+`"}`)
		if status != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", status, string(raw))
		}
	})

	t.Run("cross-owner slashed session is forbidden", func(t *testing.T) {
		status, _ := doPatch(t, "/v1/app/sessions/"+otherOwnerSlashed, `{"project_id":"`+proj.ID+`"}`)
		if status != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", status)
		}
	})

	t.Run("reserved internal session is forbidden", func(t *testing.T) {
		status, _ := doPatch(t, "/v1/app/sessions/wf-run-1", `{"project_id":"`+proj.ID+`"}`)
		if status != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", status)
		}
	})

	t.Run("non-native missing session returns not found", func(t *testing.T) {
		for _, id := range []string{"missing-session", "main/app/too-short", existingSlashed + "/extra"} {
			status, _ := doPatch(t, "/v1/app/sessions/"+id, `{"project_id":"`+proj.ID+`"}`)
			if status != http.StatusNotFound {
				t.Fatalf("id=%q status = %d, want 404", id, status)
			}
		}
	})

	t.Run("archived or unknown project fails before creating brand-new session", func(t *testing.T) {
		status, _ := doPatch(t, "/v1/app/sessions/"+invalidPayloadSlashed, `{"project_id":"`+archivedProj.ID+`"}`)
		if status != http.StatusConflict {
			t.Fatalf("archived status = %d, want 409", status)
		}
		status, _ = doPatch(t, "/v1/app/sessions/"+invalidPayloadSlashed, `{"project_id":"proj_nonexistent"}`)
		if status != http.StatusNotFound {
			t.Fatalf("missing project status = %d, want 404", status)
		}
		if _, err := svc.Get(t.Context(), invalidPayloadSlashed); err == nil {
			t.Fatalf("session %s should not have been created on invalid project_id", invalidPayloadSlashed)
		}
	})

	t.Run("legacy execution_target payload is rejected", func(t *testing.T) {
		status, _ := doPatch(t, "/v1/app/sessions/"+existingSlashed, `{"execution_target":{"mode":"node","device_id":"dev_mac_1"}}`)
		if status != http.StatusBadRequest {
			t.Fatalf("legacy execution_target status = %d, want 400", status)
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
		eventsStatus, _ := doPatch(t, "/v1/app/sessions/"+existingSlashed+"/events", `{"project_id":null}`)
		if eventsStatus != http.StatusNotFound {
			t.Fatalf("PATCH /events status = %d, want 404", eventsStatus)
		}
	})
}
