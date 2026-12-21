package appchannel_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/security"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/workspace"
)

type testDBScopeResolver struct {
	turns    *turnstore.TurnStore
	projects *workspace.ProjectStore
}

func (r *testDBScopeResolver) LoadScopeOverrides(ctx context.Context, scope security.Scope) (security.ScopedOverrides, error) {
	var out security.ScopedOverrides
	projectID := scope.ProjectID
	if scope.SessionID != "" {
		sm, found, err := r.turns.GetSessionSecurityModes(ctx, scope.SessionID)
		if err != nil {
			return security.ScopedOverrides{}, err
		}
		if found {
			out.SessionApprovalMode = security.ApprovalMode(sm.ApprovalMode)
			out.SessionSandboxMode = security.SandboxMode(sm.SandboxMode)
			out.SessionSandboxExpiresAt = sm.SandboxExpiresAt
			if projectID == "" {
				projectID = sm.ProjectID
			}
		}
	}
	if projectID != "" {
		pa, ps, found, err := r.projects.GetProjectSecurityDefaults(ctx, projectID)
		if err != nil {
			return security.ScopedOverrides{}, err
		}
		if found {
			out.ProjectApprovalMode = security.ApprovalMode(pa)
			out.ProjectSandboxMode = security.SandboxMode(ps)
		}
	}
	return out, nil
}

func TestAppSessionAndProjectScopedSecurityEndpoints(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 21, 14, 0, 0, 0, time.UTC)
	rig := newTestRigWithOptions(t, nil, func(opts *appchannel.HandlerOptions) {
		opts.Clock = func() time.Time { return now }
		ss, ok := opts.Sessions.(*testSessionStore)
		if !ok {
			t.Fatal("expected *testSessionStore")
		}
		ts := ss.ts
		p, pErr := security.NewPolicyWithScope(
			security.Default(),
			nil,
			&testDBScopeResolver{turns: ts, projects: opts.Projects},
			func() time.Time { return now },
		)
		if pErr != nil {
			t.Fatalf("NewPolicyWithScope: %v", pErr)
		}
		opts.SecurityPolicy = p
	})

	_, tok, _ := rig.pairDevice(t, []string{"chat", "approvals"})
	client := rig.server.Client()

	createProjReq, _ := http.NewRequestWithContext(
		t.Context(),
		http.MethodPost,
		rig.server.URL+"/v1/app/projects",
		bytes.NewBufferString(`{"name":"Ops Host","default_approval_mode":"strict","default_sandbox_mode":"none"}`),
	)
	createProjReq.Header.Set("Authorization", "Bearer "+tok)
	createProjResp, err := client.Do(createProjReq)
	if err != nil {
		t.Fatalf("POST /v1/app/projects: %v", err)
	}
	defer func() { _ = createProjResp.Body.Close() }()
	if createProjResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/app/projects status = %d, want 201", createProjResp.StatusCode)
	}
	var createdProj struct {
		Project struct {
			ID                  string `json:"id"`
			DefaultApprovalMode string `json:"default_approval_mode"`
			DefaultSandboxMode  string `json:"default_sandbox_mode"`
		} `json:"project"`
	}
	if err := json.NewDecoder(createProjResp.Body).Decode(&createdProj); err != nil {
		t.Fatalf("decode project: %v", err)
	}
	if createdProj.Project.DefaultApprovalMode != "strict" || createdProj.Project.DefaultSandboxMode != "none" {
		t.Fatalf("created project modes = %+v, want strict/none", createdProj.Project)
	}

	sessID := "main/app/sec-scoped-session"
	if err := turnstore.NewSessionService(rig.db).Create(t.Context(), &turn.Session{
		ID:        sessID,
		OwnerID:   principal.OwnerID,
		AgentID:   "main",
		Origin:    "app",
		ProjectID: createdProj.Project.ID,
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("Create session: %v", err)
	}

	listReq, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, rig.server.URL+"/v1/app/sessions", http.NoBody)
	listReq.Header.Set("Authorization", "Bearer "+tok)
	listResp, err := client.Do(listReq)
	if err != nil {
		t.Fatalf("GET /v1/app/sessions: %v", err)
	}
	defer func() { _ = listResp.Body.Close() }()
	var listed struct {
		Sessions []struct {
			ID             string `json:"id"`
			ApprovalMode   string `json:"approval_mode"`
			ApprovalSource string `json:"approval_source"`
			SandboxMode    string `json:"sandbox_mode"`
			SandboxSource  string `json:"sandbox_source"`
		} `json:"sessions"`
	}
	if err := json.NewDecoder(listResp.Body).Decode(&listed); err != nil {
		t.Fatalf("decode sessions: %v", err)
	}
	if len(listed.Sessions) != 1 || listed.Sessions[0].ApprovalMode != "strict" || listed.Sessions[0].ApprovalSource != "project" || listed.Sessions[0].SandboxMode != "none" || listed.Sessions[0].SandboxSource != "project" {
		t.Fatalf("initial listed session = %+v, want project-inherited strict/none", listed.Sessions)
	}

	patchReq, _ := http.NewRequestWithContext(
		t.Context(),
		http.MethodPatch,
		rig.server.URL+"/v1/app/sessions/"+sessID,
		bytes.NewBufferString(`{"approval_mode":"bypass","sandbox_mode":"none","sandbox_ttl":"15m"}`),
	)
	patchReq.Header.Set("Authorization", "Bearer "+tok)
	patchResp, err := client.Do(patchReq)
	if err != nil {
		t.Fatalf("PATCH /v1/app/sessions: %v", err)
	}
	defer func() { _ = patchResp.Body.Close() }()
	if patchResp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH status = %d, want 200", patchResp.StatusCode)
	}
	var patched struct {
		SessionID            string  `json:"session_id"`
		ProjectID            *string `json:"project_id"`
		ApprovalMode         string  `json:"approval_mode"`
		ApprovalSource       string  `json:"approval_source"`
		ApprovalModeOverride string  `json:"approval_mode_override"`
		SandboxMode          string  `json:"sandbox_mode"`
		SandboxSource        string  `json:"sandbox_source"`
		SandboxModeOverride  string  `json:"sandbox_mode_override"`
		SandboxExpiresAt     string  `json:"sandbox_expires_at"`
	}
	if err := json.NewDecoder(patchResp.Body).Decode(&patched); err != nil {
		t.Fatalf("decode patch: %v", err)
	}
	if patched.ProjectID == nil || *patched.ProjectID != createdProj.Project.ID {
		t.Fatalf("project_id was cleared unexpectedly: %+v", patched.ProjectID)
	}
	if patched.ApprovalMode != "bypass" || patched.ApprovalSource != "session" || patched.ApprovalModeOverride != "bypass" {
		t.Fatalf("patched approval = %+v, want bypass (session)", patched)
	}
	if patched.SandboxMode != "none" || patched.SandboxSource != "session" || patched.SandboxModeOverride != "none" || patched.SandboxExpiresAt == "" {
		t.Fatalf("patched sandbox = %+v, want none (session + expiry)", patched)
	}

	badTTLReq, _ := http.NewRequestWithContext(
		t.Context(),
		http.MethodPatch,
		rig.server.URL+"/v1/app/sessions/"+sessID,
		bytes.NewBufferString(`{"sandbox_mode":"none","sandbox_ttl":"10s"}`),
	)
	badTTLReq.Header.Set("Authorization", "Bearer "+tok)
	badTTLResp, err := client.Do(badTTLReq)
	if err != nil {
		t.Fatalf("bad ttl PATCH: %v", err)
	}
	_ = badTTLResp.Body.Close()
	if badTTLResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad ttl status = %d, want 400", badTTLResp.StatusCode)
	}

	clearReq, _ := http.NewRequestWithContext(
		t.Context(),
		http.MethodPatch,
		rig.server.URL+"/v1/app/sessions/"+sessID,
		bytes.NewBufferString(`{"approval_mode":null,"sandbox_mode":"enforce"}`),
	)
	clearReq.Header.Set("Authorization", "Bearer "+tok)
	clearResp, err := client.Do(clearReq)
	if err != nil {
		t.Fatalf("clear PATCH: %v", err)
	}
	defer func() { _ = clearResp.Body.Close() }()
	if clearResp.StatusCode != http.StatusOK {
		t.Fatalf("clear PATCH status = %d, want 200", clearResp.StatusCode)
	}
	var cleared struct {
		ApprovalMode         string `json:"approval_mode"`
		ApprovalSource       string `json:"approval_source"`
		ApprovalModeOverride string `json:"approval_mode_override"`
		SandboxMode          string `json:"sandbox_mode"`
		SandboxSource        string `json:"sandbox_source"`
		SandboxExpiresAt     string `json:"sandbox_expires_at"`
	}
	if err := json.NewDecoder(clearResp.Body).Decode(&cleared); err != nil {
		t.Fatalf("decode clear: %v", err)
	}
	if cleared.ApprovalMode != "strict" || cleared.ApprovalSource != "project" || cleared.ApprovalModeOverride != "" {
		t.Fatalf("cleared approval = %+v, want fallback to project strict", cleared)
	}
	if cleared.SandboxMode != "enforce" || cleared.SandboxSource != "session" || cleared.SandboxExpiresAt != "" {
		t.Fatalf("cleared sandbox = %+v, want enforce (session) + empty expiry", cleared)
	}

	_, chatOnlyTok, _ := rig.pairDevice(t, []string{"chat"})
	chatOnlyReq, _ := http.NewRequestWithContext(
		t.Context(),
		http.MethodPatch,
		rig.server.URL+"/v1/app/sessions/"+sessID,
		bytes.NewBufferString(`{"approval_mode":"bypass","sandbox_mode":"none"}`),
	)
	chatOnlyReq.Header.Set("Authorization", "Bearer "+chatOnlyTok)
	chatOnlyResp, err := client.Do(chatOnlyReq)
	if err != nil {
		t.Fatalf("chat-only PATCH: %v", err)
	}
	_ = chatOnlyResp.Body.Close()
	if chatOnlyResp.StatusCode != http.StatusForbidden {
		t.Fatalf("chat-only security PATCH status = %d, want 403", chatOnlyResp.StatusCode)
	}

	partialReq, _ := http.NewRequestWithContext(
		t.Context(),
		http.MethodPatch,
		rig.server.URL+"/v1/app/sessions/"+sessID,
		bytes.NewBufferString(`{"project_id":null,"approval_mode":"invalid_mode"}`),
	)
	partialReq.Header.Set("Authorization", "Bearer "+tok)
	partialResp, err := client.Do(partialReq)
	if err != nil {
		t.Fatalf("partial invalid PATCH: %v", err)
	}
	_ = partialResp.Body.Close()
	if partialResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("partial invalid PATCH status = %d, want 400", partialResp.StatusCode)
	}
	afterPartial, err := turnstore.NewSessionService(rig.db).Get(t.Context(), sessID)
	if err != nil {
		t.Fatalf("Get session after failed PATCH: %v", err)
	}
	if afterPartial.ProjectID != createdProj.Project.ID {
		t.Fatalf("project_id mutated on failed PATCH: got %q, want %q", afterPartial.ProjectID, createdProj.Project.ID)
	}

	clearProjReq, _ := http.NewRequestWithContext(
		t.Context(),
		http.MethodPatch,
		rig.server.URL+"/v1/app/projects/"+createdProj.Project.ID,
		bytes.NewBufferString(`{"default_approval_mode":null,"default_sandbox_mode":null}`),
	)
	clearProjReq.Header.Set("Authorization", "Bearer "+tok)
	clearProjResp, err := client.Do(clearProjReq)
	if err != nil {
		t.Fatalf("PATCH project clear null: %v", err)
	}
	defer func() { _ = clearProjResp.Body.Close() }()
	if clearProjResp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH project clear status = %d, want 200", clearProjResp.StatusCode)
	}
	var clearedProj struct {
		Project struct {
			DefaultApprovalMode string `json:"default_approval_mode"`
			DefaultSandboxMode  string `json:"default_sandbox_mode"`
		} `json:"project"`
	}
	if err := json.NewDecoder(clearProjResp.Body).Decode(&clearedProj); err != nil {
		t.Fatalf("decode cleared project: %v", err)
	}
	if clearedProj.Project.DefaultApprovalMode != "" || clearedProj.Project.DefaultSandboxMode != "" {
		t.Fatalf("cleared project defaults = %+v, want both empty", clearedProj.Project)
	}
}
