package appchannel_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/capability/capabilitytest"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/security"
	securityops "github.com/anggasct/aura/internal/platform/security/ops"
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

	_, tok, _ := rig.pairDevice(t, []string{"chat", "approvals", "config_admin"})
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

func TestAppSecurityOperationsRequireApprovalsUnlockAndBoundedTTL(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 21, 15, 0, 0, 0, time.UTC)
	secDB := operationtest.OpenDatabase(t, security.Schema())
	policy, err := security.NewPolicy(
		security.Default(),
		security.NewStore(secDB, func() time.Time { return now }),
		func() time.Time { return now },
	)
	if err != nil {
		t.Fatalf("NewPolicy: %v", err)
	}
	secOps := securityops.NewOperations(policy)
	opRig := operationtest.NewRig(t, &operationtest.Options{
		DB:       secDB,
		Catalogs: []operation.Catalog{securityops.Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return secOps.Bindings() },
	})
	chat, err := operation.NewChat(&operation.ChatDeps{
		Registry:     opRig.Registry,
		Capabilities: capabilitytest.Host(t),
	})
	if err != nil {
		t.Fatalf("NewChat: %v", err)
	}

	rig := newTestRigWithOptions(t, nil, func(opts *appchannel.HandlerOptions) {
		opts.Clock = func() time.Time { return now }
		opts.Operations = chat
		opts.SecurityPolicy = policy
	})

	_, chatOnlyCred, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat})
	approvalsDevID, approvalsCred, approvalsPriv := rig.pairDevice(t, []string{appdevice.CapabilityChat, appdevice.CapabilityApprovals})
	adminDevID, adminCred, adminPriv := rig.pairDevice(t, []string{appdevice.CapabilityChat, appdevice.CapabilityApprovals, appdevice.CapabilityConfigAdmin})
	base := rig.server.URL + "/v1/app/operations/"

	for _, tc := range []struct {
		name  string
		opID  string
		input map[string]any
	}{
		{name: "chat-only rejected on security.sandbox none", opID: "security.sandbox", input: map[string]any{"mode": "none"}},
		{name: "chat-only rejected on security.sandbox none with ttl", opID: "security.sandbox", input: map[string]any{"mode": "none", "ttl": "15m"}},
		{name: "chat-only rejected on security.approval bypass", opID: "security.approval", input: map[string]any{"mode": "bypass"}},
		{name: "chat-only rejected on security.reset", opID: "security.reset", input: map[string]any{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, _, raw := doJSON(t, http.MethodPost, base+tc.opID, chatOnlyCred, map[string]any{"input": tc.input}, nil)
			if status != http.StatusForbidden {
				t.Fatalf("%s status = %d, want 403 (body=%s)", tc.opID, status, raw)
			}
		})
	}

	for _, tc := range []struct {
		name  string
		opID  string
		input map[string]any
	}{
		{name: "missing unlock proof on security.sandbox", opID: "security.sandbox", input: map[string]any{"mode": "none", "ttl": "15m"}},
		{name: "missing unlock proof on security.approval", opID: "security.approval", input: map[string]any{"mode": "bypass"}},
		{name: "missing unlock proof on security.reset", opID: "security.reset", input: map[string]any{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, _, raw := doJSON(t, http.MethodPost, base+tc.opID, approvalsCred, map[string]any{"input": tc.input}, nil)
			if status != http.StatusForbidden {
				t.Fatalf("%s without unlock proof status = %d, want 403 (body=%s)", tc.opID, status, raw)
			}
		})
	}

	previewOp := func(t *testing.T, cred, opID string, input map[string]any) previewView {
		t.Helper()
		status, _, raw := doJSON(t, http.MethodPost, base+opID+"/preview", cred, map[string]any{"input": input}, nil)
		if status != http.StatusOK {
			t.Fatalf("POST %s/preview status = %d (body=%s)", opID, status, raw)
		}
		var pv previewView
		if err := json.Unmarshal(raw, &pv); err != nil {
			t.Fatalf("decode preview %s: %v", opID, err)
		}
		if !pv.UnlockRequired || pv.UnlockChallenge == nil || pv.PreviewDigest == "" {
			t.Fatalf("preview %s missing unlock challenge: %+v", opID, pv)
		}
		return pv
	}

	unboundedInput := map[string]any{"mode": "none"}
	unboundedPreview := previewOp(t, approvalsCred, "security.sandbox", unboundedInput)
	unboundedProof := signOperationUnlock(t, approvalsPriv, "security.sandbox", approvalsDevID, unboundedPreview.RequestDigest, unboundedPreview.PreviewDigest, unboundedPreview.UnlockChallenge.Nonce)
	status, _, raw := doJSON(t, http.MethodPost, base+"security.sandbox", approvalsCred, map[string]any{
		"input":          unboundedInput,
		"preview_digest": unboundedPreview.PreviewDigest,
		"unlock_proof":   unboundedProof,
	}, nil)
	if status != http.StatusForbidden {
		t.Fatalf("non-config_admin permanent sandbox_mode=none status = %d, want 403 (body=%s)", status, raw)
	}

	boundedInput := map[string]any{"mode": "none", "ttl": "15m"}
	boundedPreview := previewOp(t, approvalsCred, "security.sandbox", boundedInput)
	boundedProof := signOperationUnlock(t, approvalsPriv, "security.sandbox", approvalsDevID, boundedPreview.RequestDigest, boundedPreview.PreviewDigest, boundedPreview.UnlockChallenge.Nonce)
	status, _, raw = doJSON(t, http.MethodPost, base+"security.sandbox", approvalsCred, map[string]any{
		"input":          boundedInput,
		"preview_digest": boundedPreview.PreviewDigest,
		"unlock_proof":   boundedProof,
	}, nil)
	if status != http.StatusOK {
		t.Fatalf("approvals device bounded security.sandbox status = %d, want 200 (body=%s)", status, raw)
	}
	st, err := policy.Status(t.Context())
	if err != nil {
		t.Fatalf("policy.Status: %v", err)
	}
	if st.SandboxMode != security.SandboxModeNone || st.SandboxExpiresAt == "" {
		t.Fatalf("after bounded sandbox none: %+v", st)
	}

	approvalInput := map[string]any{"mode": "bypass"}
	approvalPreview := previewOp(t, approvalsCred, "security.approval", approvalInput)
	approvalProof := signOperationUnlock(t, approvalsPriv, "security.approval", approvalsDevID, approvalPreview.RequestDigest, approvalPreview.PreviewDigest, approvalPreview.UnlockChallenge.Nonce)
	status, _, raw = doJSON(t, http.MethodPost, base+"security.approval", approvalsCred, map[string]any{
		"input":          approvalInput,
		"preview_digest": approvalPreview.PreviewDigest,
		"unlock_proof":   approvalProof,
	}, nil)
	if status != http.StatusOK {
		t.Fatalf("approvals device security.approval bypass status = %d, want 200 (body=%s)", status, raw)
	}
	st, err = policy.Status(t.Context())
	if err != nil {
		t.Fatalf("policy.Status after bypass: %v", err)
	}
	if st.ApprovalMode != security.ApprovalModeBypass {
		t.Fatalf("after approval bypass: %+v", st)
	}

	adminPreview := previewOp(t, adminCred, "security.sandbox", unboundedInput)
	adminProof := signOperationUnlock(t, adminPriv, "security.sandbox", adminDevID, adminPreview.RequestDigest, adminPreview.PreviewDigest, adminPreview.UnlockChallenge.Nonce)
	status, _, raw = doJSON(t, http.MethodPost, base+"security.sandbox", adminCred, map[string]any{
		"input":          unboundedInput,
		"preview_digest": adminPreview.PreviewDigest,
		"unlock_proof":   adminProof,
	}, nil)
	if status != http.StatusOK {
		t.Fatalf("config_admin permanent security.sandbox status = %d, want 200 (body=%s)", status, raw)
	}
	st, err = policy.Status(t.Context())
	if err != nil {
		t.Fatalf("policy.Status after admin permanent none: %v", err)
	}
	if st.SandboxMode != security.SandboxModeNone || st.SandboxExpiresAt != "" {
		t.Fatalf("after config_admin permanent none: %+v", st)
	}

	resetPreview := previewOp(t, approvalsCred, "security.reset", map[string]any{})
	resetProof := signOperationUnlock(t, approvalsPriv, "security.reset", approvalsDevID, resetPreview.RequestDigest, resetPreview.PreviewDigest, resetPreview.UnlockChallenge.Nonce)
	status, _, raw = doJSON(t, http.MethodPost, base+"security.reset", approvalsCred, map[string]any{
		"input":          map[string]any{},
		"preview_digest": resetPreview.PreviewDigest,
		"unlock_proof":   resetProof,
	}, nil)
	if status != http.StatusOK {
		t.Fatalf("approvals device security.reset status = %d, want 200 (body=%s)", status, raw)
	}
	st, err = policy.Status(t.Context())
	if err != nil {
		t.Fatalf("policy.Status after reset: %v", err)
	}
	if st.ApprovalMode != security.ApprovalModeAutoSafe || st.SandboxMode != security.SandboxModeEnforce {
		t.Fatalf("after reset: %+v", st)
	}

	sessID := "main/app/sec-ttl-session"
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
	status, _, raw = doJSON(t, http.MethodPatch, rig.server.URL+"/v1/app/sessions/"+sessID, approvalsCred, map[string]any{
		"sandbox_mode": "none",
	}, nil)
	if status != http.StatusForbidden {
		t.Fatalf("non-config_admin session PATCH permanent sandbox_mode=none status = %d, want 403 (body=%s)", status, raw)
	}

	status, _, raw = doJSON(t, http.MethodPatch, rig.server.URL+"/v1/app/sessions/"+sessID, approvalsCred, map[string]any{
		"sandbox_mode": "none",
		"sandbox_ttl":  "0s",
	}, nil)
	if status != http.StatusForbidden {
		t.Fatalf("non-config_admin session PATCH sandbox_ttl=0s status = %d, want 403 (body=%s)", status, raw)
	}

	status, _, raw = doJSON(t, http.MethodPatch, rig.server.URL+"/v1/app/sessions/"+sessID, approvalsCred, map[string]any{
		"sandbox_mode": "none",
		"sandbox_ttl":  "15m",
	}, nil)
	if status != http.StatusOK {
		t.Fatalf("non-config_admin session PATCH bounded sandbox_ttl=15m status = %d, want 200 (body=%s)", status, raw)
	}

	status, _, raw = doJSON(t, http.MethodPatch, rig.server.URL+"/v1/app/sessions/"+sessID, approvalsCred, map[string]any{
		"sandbox_ttl": "0s",
	}, nil)
	if status != http.StatusForbidden {
		t.Fatalf("non-config_admin 2-step session PATCH clearing sandbox_ttl=0s status = %d, want 403 (body=%s)", status, raw)
	}
	sessAfterClearAttempt, err := turnstore.NewSessionService(rig.db).Get(t.Context(), sessID)
	if err != nil {
		t.Fatalf("Get session after refused ttl clear: %v", err)
	}
	if sessAfterClearAttempt.SandboxExpiresAt == nil {
		t.Fatal("sandbox expiry was cleared despite 403 refusal on sandbox_ttl=0s")
	}

	status, _, raw = doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/projects", approvalsCred, map[string]any{
		"name":                 "Unconfined Attempt",
		"default_sandbox_mode": "none",
	}, nil)
	if status != http.StatusForbidden {
		t.Fatalf("non-config_admin POST project default_sandbox_mode=none status = %d, want 403 (body=%s)", status, raw)
	}

	status, _, raw = doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/projects", approvalsCred, map[string]any{
		"name":                 "Confined Project",
		"default_sandbox_mode": "enforce",
	}, nil)
	if status != http.StatusCreated {
		t.Fatalf("approvals POST project enforce status = %d, want 201 (body=%s)", status, raw)
	}
	var createdConfined struct {
		Project struct {
			ID string `json:"id"`
		} `json:"project"`
	}
	if err := json.Unmarshal(raw, &createdConfined); err != nil || createdConfined.Project.ID == "" {
		t.Fatalf("decode confined project: %v (%s)", err, raw)
	}
	status, _, raw = doJSON(t, http.MethodPatch, rig.server.URL+"/v1/app/projects/"+createdConfined.Project.ID, approvalsCred, map[string]any{
		"default_sandbox_mode": "none",
	}, nil)
	if status != http.StatusForbidden {
		t.Fatalf("non-config_admin PATCH project default_sandbox_mode=none status = %d, want 403 (body=%s)", status, raw)
	}
}
