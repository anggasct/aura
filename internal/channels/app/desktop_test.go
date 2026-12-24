package appchannel

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/turn"
)

type spyDesktopService struct {
	abortedSession string
	abortReason    string
	pausedSession  string
	resumedSession string
	transitionedTo string
	compiledSlug   string
	compileErr     error
	compileAgain   bool
	profileCalled  bool
	probeCalls     int
	probeErr       error
	panicAllCalls  int
	listNodesCalls int
	relayedInputs  int
	rejectInputErr error
	revokedDevice  string
}

func (s *spyDesktopService) AbortSession(_ context.Context, _ *appdevice.Device, sessionID, _, reason string) (json.RawMessage, error) {
	s.abortedSession = sessionID
	s.abortReason = reason
	return json.RawMessage(`{"id":"` + sessionID + `","state":"aborted_panic"}`), nil
}

func (s *spyDesktopService) PauseSession(_ context.Context, _ *appdevice.Device, sessionID string) (json.RawMessage, error) {
	s.pausedSession = sessionID
	return json.RawMessage(`{"id":"` + sessionID + `","state":"paused_owner"}`), nil
}

func (s *spyDesktopService) ResumeSession(_ context.Context, _ *appdevice.Device, sessionID string) (json.RawMessage, error) {
	s.resumedSession = sessionID
	return json.RawMessage(`{"id":"` + sessionID + `","state":"active"}`), nil
}

func (s *spyDesktopService) TransitionSessionMode(_ context.Context, _ *appdevice.Device, sessionID, mode string) (status int, raw json.RawMessage, err error) {
	s.transitionedTo = mode
	if mode == "copilot" {
		return http.StatusAccepted, json.RawMessage(`{"session_id":"` + sessionID + `","approval_token_id":"dtok_esc","requested_mode":"copilot"}`), nil
	}
	return http.StatusOK, json.RawMessage(`{"session_id":"` + sessionID + `","mode":"` + mode + `","state":"active"}`), nil
}

func (s *spyDesktopService) CompileSessionSkill(_ context.Context, _ *appdevice.Device, _ string, req *DesktopCompileSkillRequest) (status int, raw json.RawMessage, err error) {
	if s.compileErr != nil {
		return 0, nil, s.compileErr
	}
	s.compiledSlug = req.SkillName
	if s.compileAgain {
		return http.StatusOK, json.RawMessage(`{"skill_id":"` + req.SkillName + `","quarantine_status":"quarantined","step_count":2,"parameterized_inputs":[],"requires_commit_steps":true,"already_compiled":true}`), nil
	}
	return http.StatusCreated, json.RawMessage(`{"skill_id":"` + req.SkillName + `","quarantine_status":"quarantined","step_count":2,"parameterized_inputs":[],"requires_commit_steps":true,"already_compiled":false}`), nil
}

func (s *spyDesktopService) ResolveAstralProfile(_ context.Context, _ *appdevice.Device) (json.RawMessage, error) {
	s.profileCalled = true
	return json.RawMessage(`{"transport":"gemini_live","voice_mode":"full_duplex","vision_mode":"native_live","display_label":"Gemini Live","zero_gpu_ready":true}`), nil
}

func (s *spyDesktopService) ProbeLocalGrounder(_ context.Context, _ *appdevice.Device, _ *DesktopGrounderProbeRequest) (json.RawMessage, error) {
	s.probeCalls++
	if s.probeErr != nil {
		return nil, s.probeErr
	}
	return json.RawMessage(`{"reachable":true,"latency_ms":18,"discovered_models":[{"id":"qwen3-vl:8b","label":"qwen3-vl:8b","vision_capable":true}],"egress_zone":"local"}`), nil
}

func (s *spyDesktopService) ListDesktopNodes(_ context.Context, _ *appdevice.Device) (json.RawMessage, error) {
	s.listNodesCalls++
	return json.RawMessage(`{"nodes":[{"device_id":"dev_win1","display_name":"Office Windows PC","os":"windows","online":true,"astral_enabled":true,"screen_unlocked":true,"active_session_id":"","active_mode":"","allowed_apps_count":4,"has_local_grounder":false}]}`), nil
}

func (s *spyDesktopService) ListDesktopSessions(_ context.Context, _ *appdevice.Device, _ int) (json.RawMessage, error) {
	return json.RawMessage(`{"sessions":[]}`), nil
}

func (s *spyDesktopService) PanicAllSessions(_ context.Context, _ *appdevice.Device, _ string) (json.RawMessage, error) {
	s.panicAllCalls++
	return json.RawMessage(`{"aborted_session_ids":["ds_1","ds_2"],"aborted_count":2}`), nil
}

func (s *spyDesktopService) RelayOwnerInput(_ context.Context, _ *appdevice.Device, _ string, _ *DesktopInputRelay) error {
	if s.rejectInputErr != nil {
		return s.rejectInputErr
	}
	s.relayedInputs++
	return nil
}

func (s *spyDesktopService) ListAudit(_ context.Context, _ *appdevice.Device, _ string, _ int) (json.RawMessage, error) {
	return json.RawMessage(`[{"step_seq":1,"operation_id":"desktop.commit"}]`), nil
}

func (s *spyDesktopService) RequestPolicyUpdate(_ context.Context, _ *appdevice.Device, deviceID string, _ *DesktopPolicyRequest) (json.RawMessage, error) {
	return json.RawMessage(`{"device_id":"` + deviceID + `","owner_enabled":true}`), nil
}

func (s *spyDesktopService) RevokePolicy(_ context.Context, _ *appdevice.Device, deviceID string) error {
	s.revokedDevice = deviceID
	return nil
}

func TestDesktopLivePreviewStreamAndTakeover(t *testing.T) {
	t.Parallel()

	desktopDev := &appdevice.Device{ID: "dev_desk", OwnerID: "owner-1", Capabilities: []string{appdevice.CapabilityDesktopUse}}
	approvalsDev := &appdevice.Device{ID: "dev_apv", OwnerID: "owner-1", Capabilities: []string{appdevice.CapabilityApprovals}}
	chatOnlyDev := &appdevice.Device{ID: "dev_chat", OwnerID: "owner-1", Capabilities: []string{appdevice.CapabilityChat}}

	if !allowedOutboundStream(desktopDev, turn.HubStreamDesktop) {
		t.Fatal("device with desktop-use capability must receive HubStreamDesktop")
	}
	if !allowedOutboundStream(approvalsDev, turn.HubStreamDesktop) {
		t.Fatal("device with approvals capability must receive HubStreamDesktop")
	}
	if allowedOutboundStream(chatOnlyDev, turn.HubStreamDesktop) {
		t.Fatal("chat-only device must not receive HubStreamDesktop")
	}

	spy := &spyDesktopService{}
	h := &Handler{
		desktop:              spy,
		grounderProbeLimiter: newFixedWindowLimiter(grounderProbeMaxPerMinute, nil),
	}

	reqForbidden := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/app/desktop/sessions/ds_1/abort", http.NoBody)
	wForbidden := httptest.NewRecorder()
	h.routeDesktop(wForbidden, reqForbidden, chatOnlyDev, "sessions/ds_1/abort")
	if wForbidden.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for chat-only device, got %d", wForbidden.Code)
	}

	reqAbort := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/app/desktop/sessions/ds_1/abort", http.NoBody)
	wAbort := httptest.NewRecorder()
	h.routeDesktop(wAbort, reqAbort, approvalsDev, "sessions/ds_1/abort")
	if wAbort.Code != http.StatusOK || spy.abortedSession != "ds_1" {
		t.Fatalf("abort failed: status=%d aborted=%q", wAbort.Code, spy.abortedSession)
	}

	reqPause := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/app/desktop/sessions/ds_1/pause", http.NoBody)
	wPause := httptest.NewRecorder()
	h.routeDesktop(wPause, reqPause, desktopDev, "sessions/ds_1/pause")
	if wPause.Code != http.StatusOK || spy.pausedSession != "ds_1" {
		t.Fatalf("pause failed: status=%d", wPause.Code)
	}

	reqInput := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/app/desktop/sessions/ds_1/input", bytes.NewBufferString(`{"action_kind":"click","x":10,"y":20}`))
	wInput := httptest.NewRecorder()
	h.routeDesktop(wInput, reqInput, desktopDev, "sessions/ds_1/input")
	if wInput.Code != http.StatusOK || spy.relayedInputs != 1 {
		t.Fatalf("virtual input relay failed: status=%d count=%d", wInput.Code, spy.relayedInputs)
	}

	spy.rejectInputErr = fault.New("desktop_policy_denied", "node input relay rejected")
	reqNodeInput := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/app/desktop/sessions/ds_node/input", bytes.NewBufferString(`{"action_kind":"click","x":10,"y":20}`))
	wNodeInput := httptest.NewRecorder()
	h.routeDesktop(wNodeInput, reqNodeInput, desktopDev, "sessions/ds_node/input")
	if wNodeInput.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when rejecting input relay on live node session, got %d", wNodeInput.Code)
	}

	reqResume := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/app/desktop/sessions/ds_1/resume", http.NoBody)
	wResume := httptest.NewRecorder()
	h.routeDesktop(wResume, reqResume, desktopDev, "sessions/ds_1/resume")
	if wResume.Code != http.StatusOK || spy.resumedSession != "ds_1" {
		t.Fatalf("resume failed: status=%d", wResume.Code)
	}

	reqAudit := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/app/desktop/sessions/ds_1/audit?limit=10", http.NoBody)
	wAudit := httptest.NewRecorder()
	h.routeDesktop(wAudit, reqAudit, desktopDev, "sessions/ds_1/audit")
	if wAudit.Code != http.StatusOK {
		t.Fatalf("audit failed: status=%d", wAudit.Code)
	}

	reqRevoke := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/app/desktop/nodes/dev_1/revoke", http.NoBody)
	wRevoke := httptest.NewRecorder()
	h.routeDesktop(wRevoke, reqRevoke, desktopDev, "nodes/dev_1/revoke")
	if wRevoke.Code != http.StatusOK || spy.revokedDevice != "dev_1" {
		t.Fatalf("revoke failed: status=%d revoked=%q", wRevoke.Code, spy.revokedDevice)
	}

	reqProfileChat := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/app/desktop/astral/profile", http.NoBody)
	wProfileChat := httptest.NewRecorder()
	h.routeDesktop(wProfileChat, reqProfileChat, chatOnlyDev, "astral/profile")
	if wProfileChat.Code != http.StatusOK || !spy.profileCalled {
		t.Fatalf("chat-only device must read astral/profile: status=%d called=%v", wProfileChat.Code, spy.profileCalled)
	}

	reqNodesChat := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/app/desktop/nodes", http.NoBody)
	wNodesChat := httptest.NewRecorder()
	h.routeDesktop(wNodesChat, reqNodesChat, chatOnlyDev, "nodes")
	if wNodesChat.Code != http.StatusOK || spy.listNodesCalls != 1 {
		t.Fatalf("chat-only device must read desktop/nodes: status=%d calls=%d", wNodesChat.Code, spy.listNodesCalls)
	}

	reqPanicChat := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/app/desktop/panic", http.NoBody)
	wPanicChat := httptest.NewRecorder()
	h.routeDesktop(wPanicChat, reqPanicChat, chatOnlyDev, "panic")
	if wPanicChat.Code != http.StatusForbidden {
		t.Fatalf("chat-only device must be forbidden on desktop/panic: status=%d", wPanicChat.Code)
	}

	reqPanic := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/app/desktop/panic", bytes.NewBufferString(`{"reason":"emergency"}`))
	wPanic := httptest.NewRecorder()
	h.routeDesktop(wPanic, reqPanic, approvalsDev, "panic")
	if wPanic.Code != http.StatusOK || spy.panicAllCalls != 1 {
		t.Fatalf("desktop/panic expected 200 OK: status=%d calls=%d", wPanic.Code, spy.panicAllCalls)
	}

	reqModeChat := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/app/desktop/sessions/ds_1/mode", bytes.NewBufferString(`{"mode":"copilot"}`))
	wModeChat := httptest.NewRecorder()
	h.routeDesktop(wModeChat, reqModeChat, chatOnlyDev, "sessions/ds_1/mode")
	if wModeChat.Code != http.StatusForbidden {
		t.Fatalf("chat-only device must be forbidden on sessions/mode: status=%d", wModeChat.Code)
	}

	reqModeEsc := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/app/desktop/sessions/ds_1/mode", bytes.NewBufferString(`{"mode":"copilot"}`))
	wModeEsc := httptest.NewRecorder()
	h.routeDesktop(wModeEsc, reqModeEsc, desktopDev, "sessions/ds_1/mode")
	if wModeEsc.Code != http.StatusAccepted || spy.transitionedTo != "copilot" {
		t.Fatalf("mode escalation expected 202 Accepted: status=%d mode=%q", wModeEsc.Code, spy.transitionedTo)
	}

	reqModeDeEsc := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/app/desktop/sessions/ds_1/mode", bytes.NewBufferString(`{"mode":"guide"}`))
	wModeDeEsc := httptest.NewRecorder()
	h.routeDesktop(wModeDeEsc, reqModeDeEsc, desktopDev, "sessions/ds_1/mode")
	if wModeDeEsc.Code != http.StatusOK || spy.transitionedTo != "guide" {
		t.Fatalf("mode de-escalation expected 200 OK: status=%d mode=%q", wModeDeEsc.Code, spy.transitionedTo)
	}

	reqCompile := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/app/desktop/sessions/ds_1/compile-skill", bytes.NewBufferString(`{"skill_name":"weekly-invoice-export"}`))
	wCompile := httptest.NewRecorder()
	h.routeDesktop(wCompile, reqCompile, desktopDev, "sessions/ds_1/compile-skill")
	if wCompile.Code != http.StatusCreated || spy.compiledSlug != "weekly-invoice-export" {
		t.Fatalf("compile-skill expected 201 Created: status=%d slug=%q", wCompile.Code, spy.compiledSlug)
	}
	spy.compileAgain = true
	reqCompileAgain := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/app/desktop/sessions/ds_1/compile-skill", bytes.NewBufferString(`{"skill_name":"weekly-invoice-export"}`))
	wCompileAgain := httptest.NewRecorder()
	h.routeDesktop(wCompileAgain, reqCompileAgain, desktopDev, "sessions/ds_1/compile-skill")
	if wCompileAgain.Code != http.StatusOK {
		t.Fatalf("idempotent compile-skill expected 200 OK: status=%d", wCompileAgain.Code)
	}
	spy.compileAgain = false
	spy.compileErr = fault.New("desktop_session_not_completed", "not completed")
	reqCompileConflict := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/app/desktop/sessions/ds_1/compile-skill", bytes.NewBufferString(`{"skill_name":"weekly-invoice-export"}`))
	wCompileConflict := httptest.NewRecorder()
	h.routeDesktop(wCompileConflict, reqCompileConflict, desktopDev, "sessions/ds_1/compile-skill")
	if wCompileConflict.Code != http.StatusConflict {
		t.Fatalf("non-completed compile-skill expected 409 Conflict: status=%d", wCompileConflict.Code)
	}
	spy.compileErr = nil

	adminDev := &appdevice.Device{ID: "dev_admin", OwnerID: "owner-1", Capabilities: []string{appdevice.CapabilityConfigAdmin}}
	reqProbeGet := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/app/desktop/astral/grounder/probe", http.NoBody)
	wProbeGet := httptest.NewRecorder()
	h.routeDesktop(wProbeGet, reqProbeGet, adminDev, "astral/grounder/probe")
	if wProbeGet.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET astral/grounder/probe expected 405, got %d", wProbeGet.Code)
	}

	reqProbeChat := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/app/desktop/astral/grounder/probe", bytes.NewBufferString(`{"endpoint_url":"http://127.0.0.1:11434/v1"}`))
	wProbeChat := httptest.NewRecorder()
	h.routeDesktop(wProbeChat, reqProbeChat, chatOnlyDev, "astral/grounder/probe")
	if wProbeChat.Code != http.StatusForbidden {
		t.Fatalf("chat-only device must be forbidden on astral/grounder/probe: status=%d", wProbeChat.Code)
	}

	reqProbeApv := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/app/desktop/astral/grounder/probe", bytes.NewBufferString(`{"endpoint_url":"http://127.0.0.1:11434/v1"}`))
	wProbeApv := httptest.NewRecorder()
	h.routeDesktop(wProbeApv, reqProbeApv, approvalsDev, "astral/grounder/probe")
	if wProbeApv.Code != http.StatusForbidden {
		t.Fatalf("approvals-only device must be forbidden on astral/grounder/probe: status=%d", wProbeApv.Code)
	}

	reqProbeBadJSON := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/app/desktop/astral/grounder/probe", bytes.NewBufferString(`{not-json`))
	wProbeBadJSON := httptest.NewRecorder()
	h.routeDesktop(wProbeBadJSON, reqProbeBadJSON, &appdevice.Device{ID: "dev_bad", OwnerID: "owner-bad", Capabilities: []string{appdevice.CapabilityConfigAdmin}}, "astral/grounder/probe")
	if wProbeBadJSON.Code != http.StatusBadRequest {
		t.Fatalf("malformed JSON on probe expected 400, got %d", wProbeBadJSON.Code)
	}

	errCases := []struct {
		code       string
		wantStatus int
		forbidSub  string
	}{
		{"egress_blocked", http.StatusBadRequest, "local_endpoint_url"},
		{"astral_local_grounder_unavailable", http.StatusBadGateway, "dial tcp"},
		{"invalid_argument", http.StatusBadRequest, "raw_internal"},
		{"desktop_capability_unavailable", http.StatusServiceUnavailable, "raw_internal"},
	}
	for _, tc := range errCases {
		spy.probeErr = fault.New(tc.code, "raw_internal dial tcp local_endpoint_url failure")
		reqErr := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/app/desktop/astral/grounder/probe", bytes.NewBufferString(`{"endpoint_url":"http://127.0.0.1:11434/v1"}`))
		wErr := httptest.NewRecorder()
		h.routeDesktop(wErr, reqErr, &appdevice.Device{ID: "dev_err_" + tc.code, OwnerID: "owner-err-" + tc.code, Capabilities: []string{appdevice.CapabilityConfigAdmin}}, "astral/grounder/probe")
		if wErr.Code != tc.wantStatus {
			t.Fatalf("probe error %s expected status %d, got %d", tc.code, tc.wantStatus, wErr.Code)
		}
		if strings.Contains(wErr.Body.String(), tc.forbidSub) {
			t.Fatalf("probe error %s leaked raw internal text %q: %s", tc.code, tc.forbidSub, wErr.Body.String())
		}
	}
	spy.probeErr = nil

	for i := range grounderProbeMaxPerMinute {
		reqProbe := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/app/desktop/astral/grounder/probe", bytes.NewBufferString(`{"endpoint_url":"http://127.0.0.1:11434/v1"}`))
		wProbe := httptest.NewRecorder()
		h.routeDesktop(wProbe, reqProbe, adminDev, "astral/grounder/probe")
		if wProbe.Code != http.StatusOK {
			t.Fatalf("probe #%d expected 200 OK, got %d", i, wProbe.Code)
		}
	}
	reqProbeLimited := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/app/desktop/astral/grounder/probe", bytes.NewBufferString(`{"endpoint_url":"http://127.0.0.1:11434/v1"}`))
	wProbeLimited := httptest.NewRecorder()
	h.routeDesktop(wProbeLimited, reqProbeLimited, adminDev, "astral/grounder/probe")
	if wProbeLimited.Code != http.StatusTooManyRequests {
		t.Fatalf("11th grounder probe within 1m must fail 429 rate_limited, got %d", wProbeLimited.Code)
	}
}

func TestToApprovalViewExtractsDesktopTargetMetadataAndStripsRawTag(t *testing.T) {
	t.Parallel()
	card := &durable.ApprovalCard{
		TokenID:  "tok_commit_1",
		ToolName: "aura_desktop_commit",
		State:    durable.ApprovalCardStatePending,
		CardText: "Execute desktop commit click on n_submit\ntarget_metadata:{\"preview_artifact_id\":\"art_99\",\"target_rect\":{\"x\":120,\"y\":80,\"width\":90,\"height\":32}}",
	}
	view := toApprovalView(card, false)
	if view.PreviewArtifactID != "art_99" {
		t.Fatalf("PreviewArtifactID = %q, want art_99", view.PreviewArtifactID)
	}
	if string(view.TargetRect) != `{"x":120,"y":80,"width":90,"height":32}` {
		t.Fatalf("TargetRect = %s", string(view.TargetRect))
	}
	if strings.Contains(view.CardText, "target_metadata:") {
		t.Fatalf("CardText must strip raw target_metadata line: %q", view.CardText)
	}

	nonDesktop := &durable.ApprovalCard{
		TokenID:  "tok_exec_1",
		ToolName: "aura_exec",
		State:    durable.ApprovalCardStatePending,
		CardText: "Run command\ntarget_metadata:{\"preview_artifact_id\":\"spoof\",\"target_rect\":{\"x\":1,\"y\":1,\"width\":10,\"height\":10}}",
	}
	nonView := toApprovalView(nonDesktop, false)
	if nonView.PreviewArtifactID != "" || len(nonView.TargetRect) > 0 {
		t.Fatalf("non-desktop card must ignore spoofed target_metadata: %+v", nonView)
	}
}
