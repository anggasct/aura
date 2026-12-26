package appchannel_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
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
			out.SessionApprovalExpiresAt = sm.ApprovalExpiresAt
			out.SessionSandboxMode = security.SandboxMode(sm.SandboxMode)
			out.SessionSandboxExpiresAt = sm.SandboxExpiresAt
			if projectID == "" {
				projectID = sm.ProjectID
			}
		}
	}
	if projectID != "" {
		defs, found, err := r.projects.GetProjectSecurityDefaultsWithExpiry(ctx, projectID)
		if err != nil {
			return security.ScopedOverrides{}, err
		}
		if found {
			out.ProjectApprovalMode = security.ApprovalMode(defs.ApprovalMode)
			out.ProjectApprovalExpiresAt = defs.ApprovalExpiresAt
			out.ProjectSandboxMode = security.SandboxMode(defs.SandboxMode)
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

	devID, tok, priv := rig.pairDevice(t, []string{"chat", "approvals", "config_admin"})
	client := rig.server.Client()

	issueSafetyProof := func(t *testing.T, opID, payloadSHA, dID, cred string, key ed25519.PrivateKey) any {
		t.Helper()
		status, _, raw := doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/operations/"+opID+"/challenge", cred, map[string]any{
			"payload_sha256": payloadSHA,
		}, nil)
		if status != http.StatusOK {
			t.Fatalf("challenge %s status = %d body=%s", opID, status, raw)
		}
		var chal struct {
			Nonce string `json:"nonce"`
		}
		if err := json.Unmarshal(raw, &chal); err != nil || chal.Nonce == "" {
			t.Fatalf("decode challenge: %v (%s)", err, raw)
		}
		return signOperationUnlock(t, key, opID, dID, payloadSHA, payloadSHA, chal.Nonce)
	}

	unguardedCreateStatus, _, unguardedCreateRaw := doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/projects", tok, map[string]any{
		"name":                  "Ops Host",
		"default_approval_mode": "strict",
		"default_sandbox_mode":  "none",
	}, nil)
	if unguardedCreateStatus != http.StatusForbidden {
		t.Fatalf("unguarded POST /v1/app/projects default_sandbox_mode=none status = %d, want 403 (body=%s)", unguardedCreateStatus, unguardedCreateRaw)
	}

	createSHA, err := appchannel.ComputeProjectSecurityPayloadSHA256("create", "", "strict", "", "none")
	if err != nil {
		t.Fatalf("ComputeProjectSecurityPayloadSHA256: %v", err)
	}
	createProof := issueSafetyProof(t, appchannel.SafetyProjectSecurityOp, createSHA, devID, tok, priv)
	createStatus, _, createRaw := doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/projects", tok, map[string]any{
		"name":                  "Ops Host",
		"default_approval_mode": "strict",
		"default_sandbox_mode":  "none",
		"unlock_proof":          createProof,
	}, nil)
	if createStatus != http.StatusCreated {
		t.Fatalf("POST /v1/app/projects with proof status = %d, want 201 (body=%s)", createStatus, createRaw)
	}
	var createdProj struct {
		Project struct {
			ID                  string `json:"id"`
			DefaultApprovalMode string `json:"default_approval_mode"`
			DefaultSandboxMode  string `json:"default_sandbox_mode"`
		} `json:"project"`
	}
	if err := json.Unmarshal(createRaw, &createdProj); err != nil {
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

	unguardedPatchStatus, _, unguardedPatchRaw := doJSON(t, http.MethodPatch, rig.server.URL+"/v1/app/sessions/"+sessID, tok, map[string]any{
		"approval_mode": "bypass",
		"sandbox_mode":  "none",
		"sandbox_ttl":   "15m",
	}, nil)
	if unguardedPatchStatus != http.StatusForbidden {
		t.Fatalf("unguarded PATCH session to bypass status = %d, want 403 (body=%s)", unguardedPatchStatus, unguardedPatchRaw)
	}

	patchSHA, err := appchannel.ComputeSessionSecurityPayloadSHA256(sessID, createdProj.Project.ID, "bypass", "", "none", "15m")
	if err != nil {
		t.Fatalf("ComputeSessionSecurityPayloadSHA256: %v", err)
	}
	patchProof := issueSafetyProof(t, appchannel.SafetySessionSecurityOp, patchSHA, devID, tok, priv)
	patchStatus, _, patchRaw := doJSON(t, http.MethodPatch, rig.server.URL+"/v1/app/sessions/"+sessID, tok, map[string]any{
		"approval_mode": "bypass",
		"sandbox_mode":  "none",
		"sandbox_ttl":   "15m",
		"unlock_proof":  patchProof,
	}, nil)
	if patchStatus != http.StatusOK {
		t.Fatalf("PATCH status = %d, want 200 (body=%s)", patchStatus, patchRaw)
	}
	var patched struct {
		SessionID            string  `json:"session_id"`
		ProjectID            *string `json:"project_id"`
		ApprovalMode         string  `json:"approval_mode"`
		ApprovalSource       string  `json:"approval_source"`
		ApprovalModeOverride string  `json:"approval_mode_override"`
		ApprovalExpiresAt    string  `json:"approval_expires_at"`
		SandboxMode          string  `json:"sandbox_mode"`
		SandboxSource        string  `json:"sandbox_source"`
		SandboxModeOverride  string  `json:"sandbox_mode_override"`
		SandboxExpiresAt     string  `json:"sandbox_expires_at"`
	}
	if err := json.Unmarshal(patchRaw, &patched); err != nil {
		t.Fatalf("decode patch: %v", err)
	}
	if patched.ProjectID == nil || *patched.ProjectID != createdProj.Project.ID {
		t.Fatalf("project_id was cleared unexpectedly: %+v", patched.ProjectID)
	}
	if patched.ApprovalMode != "bypass" || patched.ApprovalSource != "session" || patched.ApprovalModeOverride != "bypass" || patched.ApprovalExpiresAt == "" {
		t.Fatalf("patched approval = %+v, want bypass (session + default 1h expiry)", patched)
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

	clearProjNoProofStatus, _, clearProjNoProofRaw := doJSON(t, http.MethodPatch, rig.server.URL+"/v1/app/projects/"+createdProj.Project.ID, tok, map[string]any{
		"default_approval_mode": nil,
		"default_sandbox_mode":  nil,
	}, nil)
	if clearProjNoProofStatus != http.StatusForbidden {
		t.Fatalf("unguarded PATCH project clearing strict to auto_safe status = %d, want 403 (body=%s)", clearProjNoProofStatus, clearProjNoProofRaw)
	}

	clearProjSHA, err := appchannel.ComputeProjectSecurityPayloadSHA256("update", createdProj.Project.ID, "", "", "")
	if err != nil {
		t.Fatalf("ComputeProjectSecurityPayloadSHA256 clear: %v", err)
	}
	clearProjProof := issueSafetyProof(t, appchannel.SafetyProjectSecurityOp, clearProjSHA, devID, tok, priv)
	clearProjStatus, _, clearProjRaw := doJSON(t, http.MethodPatch, rig.server.URL+"/v1/app/projects/"+createdProj.Project.ID, tok, map[string]any{
		"default_approval_mode": nil,
		"default_sandbox_mode":  nil,
		"unlock_proof":          clearProjProof,
	}, nil)
	if clearProjStatus != http.StatusOK {
		t.Fatalf("PATCH project clear status = %d, want 200 (body=%s)", clearProjStatus, clearProjRaw)
	}
	var clearedProj struct {
		Project struct {
			DefaultApprovalMode string `json:"default_approval_mode"`
			DefaultSandboxMode  string `json:"default_sandbox_mode"`
		} `json:"project"`
	}
	if err := json.Unmarshal(clearProjRaw, &clearedProj); err != nil {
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
	if status != http.StatusForbidden {
		t.Fatalf("non-config_admin session PATCH bounded sandbox_ttl=15m without proof status = %d, want 403 (body=%s)", status, raw)
	}

	sb15SHA, err := appchannel.ComputeSessionSecurityPayloadSHA256(sessID, "", "", "", "none", "15m")
	if err != nil {
		t.Fatalf("ComputeSessionSecurityPayloadSHA256: %v", err)
	}
	sb15ChalStatus, _, sb15ChalRaw := doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/operations/"+appchannel.SafetySessionSecurityOp+"/challenge", approvalsCred, map[string]any{
		"payload_sha256": sb15SHA,
	}, nil)
	if sb15ChalStatus != http.StatusOK {
		t.Fatalf("challenge status = %d body=%s", sb15ChalStatus, sb15ChalRaw)
	}
	var sb15Chal struct {
		Nonce string `json:"nonce"`
	}
	if err := json.Unmarshal(sb15ChalRaw, &sb15Chal); err != nil {
		t.Fatalf("decode sb15 chal: %v", err)
	}
	sb15Proof := signOperationUnlock(t, approvalsPriv, appchannel.SafetySessionSecurityOp, approvalsDevID, sb15SHA, sb15SHA, sb15Chal.Nonce)
	status, _, raw = doJSON(t, http.MethodPatch, rig.server.URL+"/v1/app/sessions/"+sessID, approvalsCred, map[string]any{
		"sandbox_mode": "none",
		"sandbox_ttl":  "15m",
		"unlock_proof": sb15Proof,
	}, nil)
	if status != http.StatusOK {
		t.Fatalf("non-config_admin session PATCH bounded sandbox_ttl=15m with proof status = %d, want 200 (body=%s)", status, raw)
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

func TestLooseningViaProjectBindingAndNonAdminCap(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 26, 14, 0, 0, 0, time.UTC)
	rig := newTestRigWithOptions(t, nil, func(opts *appchannel.HandlerOptions) {
		opts.Clock = func() time.Time { return now }
		ss, ok := opts.Sessions.(*testSessionStore)
		if !ok {
			t.Fatal("expected *testSessionStore")
		}
		p, pErr := security.NewPolicyWithScope(
			security.Default(),
			nil,
			&testDBScopeResolver{turns: ss.ts, projects: opts.Projects},
			func() time.Time { return now },
		)
		if pErr != nil {
			t.Fatalf("NewPolicyWithScope: %v", pErr)
		}
		opts.SecurityPolicy = p
	})

	adminID, adminTok, adminPriv := rig.pairDevice(t, []string{appdevice.CapabilityChat, appdevice.CapabilityApprovals, appdevice.CapabilityConfigAdmin})
	appID, appTok, appPriv := rig.pairDevice(t, []string{appdevice.CapabilityChat, appdevice.CapabilityApprovals})

	issueProof := func(t *testing.T, opID, sha, dID, cred string, priv ed25519.PrivateKey) any {
		t.Helper()
		st, _, raw := doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/operations/"+opID+"/challenge", cred, map[string]any{
			"payload_sha256": sha,
		}, nil)
		if st != http.StatusOK {
			t.Fatalf("challenge %s status = %d body=%s", opID, st, raw)
		}
		var chal struct {
			Nonce string `json:"nonce"`
		}
		if err := json.Unmarshal(raw, &chal); err != nil {
			t.Fatalf("decode challenge: %v", err)
		}
		return signOperationUnlock(t, priv, opID, dID, sha, sha, chal.Nonce)
	}

	bypassProjSHA, err := appchannel.ComputeProjectSecurityPayloadSHA256("create", "", "bypass", "1h", "")
	if err != nil {
		t.Fatalf("ComputeProjectSecurityPayloadSHA256: %v", err)
	}
	bypassProjProof := issueProof(t, appchannel.SafetyProjectSecurityOp, bypassProjSHA, adminID, adminTok, adminPriv)
	st, _, raw := doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/projects", adminTok, map[string]any{
		"name":                  "Bypass Project",
		"default_approval_mode": "bypass",
		"default_approval_ttl":  "1h",
		"unlock_proof":          bypassProjProof,
	}, nil)
	if st != http.StatusCreated {
		t.Fatalf("create bypass project status = %d body=%s", st, raw)
	}
	var bypassProj struct {
		Project struct {
			ID string `json:"id"`
		} `json:"project"`
	}
	if err := json.Unmarshal(raw, &bypassProj); err != nil {
		t.Fatalf("decode bypass project: %v", err)
	}

	sessID := "main/app/bind-loosen-session"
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

	st, _, raw = doJSON(t, http.MethodPatch, rig.server.URL+"/v1/app/sessions/"+sessID, appTok, map[string]any{
		"project_id": bypassProj.Project.ID,
	}, nil)
	if st != http.StatusForbidden || !bytes.Contains(raw, []byte(`"unlock_required"`)) {
		t.Fatalf("binding looser project_id without proof = %d %s, want 403 unlock_required", st, raw)
	}

	bindSHA, err := appchannel.ComputeSessionSecurityPayloadSHA256(sessID, bypassProj.Project.ID, "", "", "", "")
	if err != nil {
		t.Fatalf("ComputeSessionSecurityPayloadSHA256: %v", err)
	}
	bindProof := issueProof(t, appchannel.SafetySessionSecurityOp, bindSHA, appID, appTok, appPriv)
	st, _, raw = doJSON(t, http.MethodPatch, rig.server.URL+"/v1/app/sessions/"+sessID, appTok, map[string]any{
		"project_id":   bypassProj.Project.ID,
		"unlock_proof": bindProof,
	}, nil)
	if st != http.StatusOK {
		t.Fatalf("binding looser project_id with proof = %d %s, want 200", st, raw)
	}

	st, _, raw = doJSON(t, http.MethodPatch, rig.server.URL+"/v1/app/sessions/"+sessID, appTok, map[string]any{
		"approval_mode": "strict",
	}, nil)
	if st != http.StatusOK {
		t.Fatalf("tightening session to strict without proof = %d %s, want 200", st, raw)
	}

	st, _, raw = doJSON(t, http.MethodPatch, rig.server.URL+"/v1/app/sessions/"+sessID, appTok, map[string]any{
		"approval_mode": "bypass",
		"approval_ttl":  "2h",
	}, nil)
	if st != http.StatusForbidden {
		t.Fatalf("non-admin bypass 2h = %d %s, want 403", st, raw)
	}

	st, _, raw = doJSON(t, http.MethodPatch, rig.server.URL+"/v1/app/sessions/"+sessID, appTok, map[string]any{
		"approval_mode": "bypass",
		"approval_ttl":  "until_changed",
	}, nil)
	if st != http.StatusForbidden {
		t.Fatalf("non-admin bypass until_changed = %d %s, want 403", st, raw)
	}

	oneHrSHA, err := appchannel.ComputeSessionSecurityPayloadSHA256(sessID, bypassProj.Project.ID, "bypass", "1h", "", "")
	if err != nil {
		t.Fatalf("ComputeSessionSecurityPayloadSHA256 1h: %v", err)
	}
	oneHrProof := issueProof(t, appchannel.SafetySessionSecurityOp, oneHrSHA, appID, appTok, appPriv)
	st, _, raw = doJSON(t, http.MethodPatch, rig.server.URL+"/v1/app/sessions/"+sessID, appTok, map[string]any{
		"approval_mode": "bypass",
		"approval_ttl":  "1h",
		"unlock_proof":  oneHrProof,
	}, nil)
	if st != http.StatusOK {
		t.Fatalf("non-admin bypass 1h with proof = %d %s, want 200", st, raw)
	}
}

func TestProjectCreateStationFolderPlusLooseningRejectsFolderOnlyProof(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 26, 14, 0, 0, 0, time.UTC)
	folderDir := t.TempDir()
	rig := newTestRigWithOptions(t, nil, func(opts *appchannel.HandlerOptions) {
		opts.Clock = func() time.Time { return now }
	})
	devID, tok, priv := rig.pairDevice(t, []string{"chat", "approvals", "config_admin"})

	chalStatus, _, chalRaw := doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/projects/station-grant-challenge", tok, map[string]any{
		"action": "create_project",
		"folders": []map[string]any{
			{"root_path": folderDir, "read_only": false},
		},
	}, nil)
	if chalStatus != http.StatusOK {
		t.Fatalf("station-grant-challenge folder-only status = %d body=%s", chalStatus, chalRaw)
	}
	var folderChal struct {
		RequestDigest   string `json:"request_digest"`
		PreviewDigest   string `json:"preview_digest"`
		UnlockChallenge struct {
			Nonce string `json:"nonce"`
		} `json:"unlock_challenge"`
	}
	if err := json.Unmarshal(chalRaw, &folderChal); err != nil {
		t.Fatalf("decode folder challenge: %v", err)
	}
	folderOnlyProof := signOperationUnlock(t, priv, "projects.approve_station_folder", devID, folderChal.RequestDigest, folderChal.PreviewDigest, folderChal.UnlockChallenge.Nonce)

	sneakStatus, _, sneakRaw := doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/projects", tok, map[string]any{
		"name":                  "Sneak Bypass",
		"default_approval_mode": "bypass",
		"default_approval_ttl":  "1h",
		"folders": []map[string]any{
			{"alias": "repo", "location": "station", "root_path": folderDir, "read_only": false, "is_primary": true},
		},
		"request_digest": folderChal.RequestDigest,
		"preview_digest": folderChal.PreviewDigest,
		"unlock_proof":   folderOnlyProof,
	}, nil)
	if sneakStatus != http.StatusForbidden {
		t.Fatalf("POST /v1/app/projects with folder-only proof + bypass status = %d, want 403 (body=%s)", sneakStatus, sneakRaw)
	}

	combChalStatus, _, combChalRaw := doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/projects/station-grant-challenge", tok, map[string]any{
		"action":                "create_project",
		"default_approval_mode": "bypass",
		"default_approval_ttl":  "1h",
		"folders": []map[string]any{
			{"root_path": folderDir, "read_only": false},
		},
	}, nil)
	if combChalStatus != http.StatusOK {
		t.Fatalf("combined station-grant-challenge status = %d body=%s", combChalStatus, combChalRaw)
	}
	var combChal struct {
		RequestDigest   string `json:"request_digest"`
		PreviewDigest   string `json:"preview_digest"`
		UnlockChallenge struct {
			Nonce string `json:"nonce"`
		} `json:"unlock_challenge"`
	}
	if err := json.Unmarshal(combChalRaw, &combChal); err != nil {
		t.Fatalf("decode combined challenge: %v", err)
	}
	combProof := signOperationUnlock(t, priv, "projects.approve_station_folder", devID, combChal.RequestDigest, combChal.PreviewDigest, combChal.UnlockChallenge.Nonce)

	okStatus, _, okRaw := doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/projects", tok, map[string]any{
		"name":                  "Combined Proof Project",
		"default_approval_mode": "bypass",
		"default_approval_ttl":  "1h",
		"folders": []map[string]any{
			{"alias": "repo", "location": "station", "root_path": folderDir, "read_only": false, "is_primary": true},
		},
		"request_digest": combChal.RequestDigest,
		"preview_digest": combChal.PreviewDigest,
		"unlock_proof":   combProof,
	}, nil)
	if okStatus != http.StatusCreated {
		t.Fatalf("POST /v1/app/projects with combined proof status = %d, want 201 (body=%s)", okStatus, okRaw)
	}
}

func TestApprovalUntilTonightRespectsOwnerTimezone(t *testing.T) {
	t.Parallel()
	jkt, err := time.LoadLocation("Asia/Jakarta")
	if err != nil {
		t.Fatalf("LoadLocation(Asia/Jakarta): %v", err)
	}
	nowUTC := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	rig := newTestRigWithOptions(t, nil, func(opts *appchannel.HandlerOptions) {
		opts.Clock = func() time.Time { return nowUTC }
		opts.OwnerLocation = func() *time.Location { return jkt }
		ss, ok := opts.Sessions.(*testSessionStore)
		if !ok {
			t.Fatal("expected *testSessionStore")
		}
		p, pErr := security.NewPolicyWithScope(
			security.Default(),
			nil,
			&testDBScopeResolver{turns: ss.ts, projects: opts.Projects},
			func() time.Time { return nowUTC },
		)
		if pErr != nil {
			t.Fatalf("NewPolicyWithScope: %v", pErr)
		}
		opts.SecurityPolicy = p
	})
	devID, tok, priv := rig.pairDevice(t, []string{"chat", "approvals", "config_admin"})

	createSHA, err := appchannel.ComputeProjectSecurityPayloadSHA256("create", "", "bypass", "until_tonight", "")
	if err != nil {
		t.Fatalf("ComputeProjectSecurityPayloadSHA256: %v", err)
	}
	chalStatus, _, chalRaw := doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/operations/"+appchannel.SafetyProjectSecurityOp+"/challenge", tok, map[string]any{
		"payload_sha256": createSHA,
	}, nil)
	if chalStatus != http.StatusOK {
		t.Fatalf("challenge status = %d body=%s", chalStatus, chalRaw)
	}
	var chal struct {
		Nonce string `json:"nonce"`
	}
	if err := json.Unmarshal(chalRaw, &chal); err != nil {
		t.Fatalf("decode challenge: %v", err)
	}
	proof := signOperationUnlock(t, priv, appchannel.SafetyProjectSecurityOp, devID, createSHA, createSHA, chal.Nonce)

	st, _, raw := doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/projects", tok, map[string]any{
		"name":                  "Jakarta Project",
		"default_approval_mode": "bypass",
		"default_approval_ttl":  "until_tonight",
		"unlock_proof":          proof,
	}, nil)
	if st != http.StatusCreated {
		t.Fatalf("create project until_tonight status = %d body=%s", st, raw)
	}
	var created struct {
		Project struct {
			ID                string `json:"id"`
			ApprovalExpiresAt string `json:"approval_expires_at"`
		} `json:"project"`
	}
	if err := json.Unmarshal(raw, &created); err != nil {
		t.Fatalf("decode project: %v", err)
	}
	stored, err := rig.projects.GetProject(t.Context(), principal.OwnerID, created.Project.ID)
	if err != nil || stored.ApprovalExpiresAt == nil {
		t.Fatalf("stored project expiry = (%v, %v), want non-nil", stored.ApprovalExpiresAt, err)
	}
	wantTonightUTC := time.Date(2026, 12, 26, 23, 59, 0, 0, jkt).UTC()
	if !stored.ApprovalExpiresAt.Equal(wantTonightUTC) {
		t.Fatalf("until_tonight expiry = %s, want %s (23:59 Asia/Jakarta)", stored.ApprovalExpiresAt.UTC().Format(time.RFC3339), wantTonightUTC.Format(time.RFC3339))
	}
}
