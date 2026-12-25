package appchannel_test

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/selfupdate"
	"github.com/coder/websocket"
)

type compatStubRuntimeMeta struct {
	meta appchannel.ServerRuntimeMeta
}

func (s *compatStubRuntimeMeta) RuntimeMeta(_ context.Context) appchannel.ServerRuntimeMeta {
	return s.meta
}

type compatStubSystemUpdate struct {
	hosting selfupdate.HostingStatus
}

func (s *compatStubSystemUpdate) HostingStatus(_ context.Context) selfupdate.HostingStatus {
	return s.hosting
}

func (s *compatStubSystemUpdate) Check(_ context.Context, _ *selfupdate.CheckRequest) (selfupdate.CheckResult, error) {
	return selfupdate.CheckResult{}, nil
}

func (s *compatStubSystemUpdate) AvailableBackups(_ context.Context) []selfupdate.BackupInfo {
	return nil
}

func (s *compatStubSystemUpdate) IssueChallenge(_ context.Context, _ *appdevice.Device, _, _, _ string) (*configcontrol.SystemUpdateChallenge, error) {
	return &configcontrol.SystemUpdateChallenge{}, nil
}

func (s *compatStubSystemUpdate) VerifyAndConsumeChallenge(_ context.Context, _ *appdevice.Device, _, _, _ string, _ *configcontrol.UnlockProof) error {
	return nil
}

func (s *compatStubSystemUpdate) StartApply(_ context.Context, _ *selfupdate.ApplyJobRequest) (selfupdate.JobState, error) {
	return selfupdate.JobState{}, nil
}

func (s *compatStubSystemUpdate) StartRollback(_ context.Context, _ *selfupdate.RollbackJobRequest) (selfupdate.JobState, error) {
	return selfupdate.JobState{}, nil
}

func (s *compatStubSystemUpdate) ReadStatus(_ context.Context) (selfupdate.JobState, error) {
	return selfupdate.JobState{State: selfupdate.JobPhaseIdle}, nil
}

func doCompatRequest(t *testing.T, method, targetURL, bearer string, headers map[string]string) (status int, respHeaders http.Header, body []byte) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, targetURL, http.NoBody)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do request %s %s: %v", method, targetURL, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	return resp.StatusCode, resp.Header, raw
}

func TestMinimalPublicIdentityVsAuthenticatedCapabilities(t *testing.T) {
	t.Parallel()
	rig := newTestRigWithOptions(t, nil, func(opts *appchannel.HandlerOptions) {
		opts.RuntimeMeta = &compatStubRuntimeMeta{
			meta: appchannel.ServerRuntimeMeta{
				Profile:       "native-linux",
				ServerVersion: "v0.4.2",
				ServerCommit:  "abc12345",
				ServerBuilt:   "2026-12-24T00:00:00Z",
			},
		}
		opts.SystemUpdate = &compatStubSystemUpdate{
			hosting: selfupdate.HostingStatus{
				Mode:            selfupdate.HostingModeSystemdBinary,
				UpdateSupported: true,
			},
		}
	})

	nonce := "0123456789abcdef0123456789abcdef"
	status, hdrs, raw := doCompatRequest(t, http.MethodGet, rig.server.URL+"/v1/app/identity?nonce="+nonce, "", nil)
	if status != http.StatusOK {
		t.Fatalf("identity status = %d, body = %s", status, string(raw))
	}
	if got := hdrs.Get(appchannel.HeaderServerVersion); got != "v0.4.2" {
		t.Fatalf("X-Aura-Server-Version = %q, want v0.4.2", got)
	}
	wantLevel := strconv.Itoa(appchannel.CurrentAPILevel)
	if got := hdrs.Get(appchannel.HeaderServerAPILevel); got != wantLevel {
		t.Fatalf("X-Aura-Api-Level = %q, want %s", got, wantLevel)
	}

	var idMap map[string]any
	if err := json.Unmarshal(raw, &idMap); err != nil {
		t.Fatalf("unmarshal identity map: %v", err)
	}
	for _, forbidden := range []string{"server_commit", "server_built", "server_profile", "update_mode", "update_supported", "update_guidance", "features"} {
		if _, exists := idMap[forbidden]; exists {
			t.Fatalf("public /v1/app/identity leaked field %q", forbidden)
		}
	}

	var proof appdevice.IdentityProof
	if err := json.Unmarshal(raw, &proof); err != nil {
		t.Fatalf("unmarshal IdentityProof: %v", err)
	}
	if proof.APILevel != appchannel.CurrentAPILevel || proof.ServerVersion != "v0.4.2" {
		t.Fatalf("unexpected identity compat fields: %+v", proof)
	}
	if proof.MinClientVersion["android"] == "" || proof.MinClientVersion["web"] == "" {
		t.Fatalf("expected min_client_version map on identity, got %+v", proof.MinClientVersion)
	}
	pubBytes, err := base64.StdEncoding.DecodeString(proof.PublicKeyEd25519)
	if err != nil {
		t.Fatalf("decode pubkey: %v", err)
	}
	if err := appdevice.VerifyIdentityChallenge(ed25519.PublicKey(pubBytes), nonce, proof.PublicBaseURL, proof.Signature); err != nil {
		t.Fatalf("VerifyIdentityChallenge failed: %v", err)
	}

	unauthStatus, unauthHdrs, _ := doCompatRequest(t, http.MethodGet, rig.server.URL+"/v1/app/system/capabilities", "", nil)
	if unauthStatus != http.StatusUnauthorized {
		t.Fatalf("unauthenticated capabilities status = %d, want 401", unauthStatus)
	}
	if got := unauthHdrs.Get(appchannel.HeaderServerVersion); got != "v0.4.2" {
		t.Fatalf("401 X-Aura-Server-Version = %q, want v0.4.2", got)
	}

	qTokStatus, qTokHdrs, _ := doCompatRequest(t, http.MethodGet, rig.server.URL+"/v1/app/sessions?access_token=forbidden", "", nil)
	if qTokStatus != http.StatusUnauthorized {
		t.Fatalf("query token rejection status = %d, want 401", qTokStatus)
	}
	if got := qTokHdrs.Get(appchannel.HeaderServerVersion); got != "v0.4.2" {
		t.Fatalf("query token 401 X-Aura-Server-Version = %q, want v0.4.2", got)
	}
	if got := qTokHdrs.Get(appchannel.HeaderServerAPILevel); got != wantLevel {
		t.Fatalf("query token 401 X-Aura-Api-Level = %q, want %s", got, wantLevel)
	}

	_, token, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat})
	capStatus, capHdrs, capRaw := doCompatRequest(t, http.MethodGet, rig.server.URL+"/v1/app/system/capabilities", token, map[string]string{
		appchannel.HeaderClientPlatform: "android",
		appchannel.HeaderClientVersion:  "0.2.0",
	})
	if capStatus != http.StatusOK {
		t.Fatalf("capabilities status = %d, body = %s", capStatus, string(capRaw))
	}
	if got := capHdrs.Get(appchannel.HeaderServerAPILevel); got != wantLevel {
		t.Fatalf("capabilities X-Aura-Api-Level = %q, want %s", got, wantLevel)
	}
	var caps appchannel.SystemCapabilitiesResponse
	if err := json.Unmarshal(capRaw, &caps); err != nil {
		t.Fatalf("unmarshal capabilities: %v", err)
	}
	if caps.ServerVersion != "v0.4.2" || caps.ServerCommit != "abc12345" || caps.ServerProfile != "native-linux" {
		t.Fatalf("unexpected capabilities metadata: %+v", caps)
	}
	if caps.APILevel != appchannel.CurrentAPILevel || caps.UpdateMode != string(selfupdate.HostingModeSystemdBinary) || !caps.UpdateSupported {
		t.Fatalf("unexpected capabilities update fields: %+v", caps)
	}
	if !slices.Contains(caps.Features, "selfupdate.v1") || !slices.Contains(caps.Features, "astral.v1") {
		t.Fatalf("missing expected features: %+v", caps.Features)
	}
	if caps.ClientCompat.Status != appchannel.ClientCompatStatusOK || caps.ClientCompat.Platform != "android" || caps.ClientCompat.CurrentVersion != "0.2.0" {
		t.Fatalf("unexpected client_compat: %+v", caps.ClientCompat)
	}
}

func TestClientCompat426EnforcementExemptionsAndPassThrough(t *testing.T) {
	prevHost := appchannel.OfficialServicesHost
	prevRelay := appchannel.DefaultPublicRelayURL
	appchannel.OfficialServicesHost = "aura-relay.kirana.dev"
	appchannel.DefaultPublicRelayURL = "wss://aura-relay.kirana.dev"
	t.Cleanup(func() {
		appchannel.OfficialServicesHost = prevHost
		appchannel.DefaultPublicRelayURL = prevRelay
	})

	rig := newTestRigWithOptions(t, nil, func(opts *appchannel.HandlerOptions) {
		opts.RuntimeMeta = &compatStubRuntimeMeta{
			meta: appchannel.ServerRuntimeMeta{
				Profile:       "native-linux",
				ServerVersion: "v1.0.0",
				ServerCommit:  "deadbeef",
			},
		}
		opts.MinClientVersions = map[string]string{
			"android": "0.5.0",
			"ios":     "0.5.0",
			"desktop": "0.4.0",
			"web":     "2.0.0",
		}
	})
	_, token, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat, appdevice.CapabilityConfigAdmin})

	outdatedAndroid := map[string]string{
		appchannel.HeaderClientPlatform: "android",
		appchannel.HeaderClientVersion:  "0.4.9",
	}

	status, hdrs, raw := doCompatRequest(t, http.MethodGet, rig.server.URL+"/v1/app/sessions", token, outdatedAndroid)
	if status != http.StatusUpgradeRequired {
		t.Fatalf("outdated android /v1/app/sessions status = %d, want 426; body = %s", status, string(raw))
	}
	if hdrs.Get(appchannel.HeaderServerVersion) != "v1.0.0" || hdrs.Get(appchannel.HeaderServerAPILevel) != strconv.Itoa(appchannel.CurrentAPILevel) {
		t.Fatalf("missing server headers on 426 response: %v", hdrs)
	}
	var env struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
		MinVersion     string `json:"min_version"`
		CurrentVersion string `json:"current_version"`
		Platform       string `json:"platform"`
		DownloadURL    string `json:"download_url"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatalf("decode 426 envelope: %v", err)
	}
	if env.Error.Code != string(appchannel.ErrorCodeClientUpgradeRequired) || env.MinVersion != "0.5.0" || env.CurrentVersion != "0.4.9" || env.Platform != "android" || env.DownloadURL == "" {
		t.Fatalf("unexpected 426 envelope: %+v", env)
	}

	webStatus, _, webRaw := doCompatRequest(t, http.MethodGet, rig.server.URL+"/v1/app/sessions", token, map[string]string{
		appchannel.HeaderClientPlatform: "web",
		appchannel.HeaderClientVersion:  "1.0.0",
	})
	if webStatus != http.StatusUpgradeRequired {
		t.Fatalf("outdated web /v1/app/sessions status = %d, want 426", webStatus)
	}
	var webEnv struct {
		DownloadURL string `json:"download_url"`
		Platform    string `json:"platform"`
	}
	if err := json.Unmarshal(webRaw, &webEnv); err != nil {
		t.Fatalf("decode web 426 envelope: %v", err)
	}
	if webEnv.Platform != "web" || webEnv.DownloadURL != "" {
		t.Fatalf("web 426 must have empty download_url, got %+v", webEnv)
	}

	wsURL := "ws" + strings.TrimPrefix(rig.server.URL, "http") + "/v1/app/realtime"
	wsCtx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	conn, wsResp, wsErr := websocket.Dial(wsCtx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{
			"Authorization":                 {"Bearer " + token},
			appchannel.HeaderClientPlatform: {"android"},
			appchannel.HeaderClientVersion:  {"0.4.9"},
		},
	})
	if conn != nil {
		_ = conn.Close(websocket.StatusNormalClosure, "")
	}
	if wsResp != nil && wsResp.Body != nil {
		_ = wsResp.Body.Close()
	}
	if wsErr == nil || wsResp == nil || wsResp.StatusCode != http.StatusUpgradeRequired {
		t.Fatalf("outdated WS dial got resp=%v err=%v, want HTTP 426", wsResp, wsErr)
	}

	exemptChecks := []struct {
		method     string
		path       string
		bearer     string
		wantStatus int
	}{
		{method: http.MethodGet, path: "/v1/app/identity?nonce=0123456789abcdef0123456789abcdef", wantStatus: http.StatusOK},
		{method: http.MethodGet, path: "/v1/app/system/capabilities", bearer: token, wantStatus: http.StatusOK},
		{method: http.MethodGet, path: "/v1/app/setup/status", wantStatus: http.StatusGone},
		{method: http.MethodGet, path: "/v1/app/web/me", bearer: token, wantStatus: http.StatusOK},
		{method: http.MethodPost, path: "/v1/app/web/logout", bearer: token, wantStatus: http.StatusForbidden},
	}
	for _, ex := range exemptChecks {
		st, _, body := doCompatRequest(t, ex.method, rig.server.URL+ex.path, ex.bearer, outdatedAndroid)
		if st == http.StatusUpgradeRequired {
			t.Fatalf("exempt route %s %s returned 426; body=%s", ex.method, ex.path, string(body))
		}
		if st != ex.wantStatus {
			t.Fatalf("exempt route %s %s status = %d, want %d; body=%s", ex.method, ex.path, st, ex.wantStatus, string(body))
		}
		if ex.path == "/v1/app/system/capabilities" {
			var caps appchannel.SystemCapabilitiesResponse
			if err := json.Unmarshal(body, &caps); err != nil {
				t.Fatalf("decode exempt capabilities: %v", err)
			}
			if caps.ClientCompat.Status != appchannel.ClientCompatStatusUpgradeRequired || caps.ClientCompat.MinVersion != "0.5.0" {
				t.Fatalf("expected client_upgrade_required status on capabilities, got %+v", caps.ClientCompat)
			}
		}
	}

	passThroughCases := []struct {
		name    string
		headers map[string]string
	}{
		{name: "no headers", headers: nil},
		{name: "missing version", headers: map[string]string{appchannel.HeaderClientPlatform: "android"}},
		{name: "missing platform", headers: map[string]string{appchannel.HeaderClientVersion: "0.0.1"}},
		{name: "dev version", headers: map[string]string{appchannel.HeaderClientPlatform: "android", appchannel.HeaderClientVersion: "dev"}},
		{name: "unknown platform", headers: map[string]string{appchannel.HeaderClientPlatform: "tvos", appchannel.HeaderClientVersion: "0.0.1"}},
	}
	for _, tc := range passThroughCases {
		t.Run(tc.name, func(t *testing.T) {
			st, _, body := doCompatRequest(t, http.MethodGet, rig.server.URL+"/v1/app/sessions", token, tc.headers)
			if st != http.StatusOK {
				t.Fatalf("pass-through %s /v1/app/sessions status = %d, want 200; body=%s", tc.name, st, string(body))
			}
			capSt, _, capBody := doCompatRequest(t, http.MethodGet, rig.server.URL+"/v1/app/system/capabilities", token, tc.headers)
			if capSt != http.StatusOK {
				t.Fatalf("pass-through %s capabilities status = %d", tc.name, capSt)
			}
			var caps appchannel.SystemCapabilitiesResponse
			if err := json.Unmarshal(capBody, &caps); err != nil {
				t.Fatalf("decode capabilities: %v", err)
			}
			if caps.ClientCompat.Status != appchannel.ClientCompatStatusUnknown {
				t.Fatalf("pass-through %s client_compat.status = %q, want unknown", tc.name, caps.ClientCompat.Status)
			}
		})
	}
}

func TestEvaluateClientCompatBuildMetadataVsPrerelease(t *testing.T) {
	t.Parallel()

	floors := map[string]string{"android": "0.1.0"}
	if got := appchannel.EvaluateClientCompat("android", "0.1.0+06232c89", floors); got.Status != appchannel.ClientCompatStatusOK {
		t.Fatalf("build metadata version got status %q, want ok (%+v)", got.Status, got)
	}
	if got := appchannel.EvaluateClientCompat("android", "0.1.0-06232c89", floors); got.Status != appchannel.ClientCompatStatusUpgradeRequired {
		t.Fatalf("prerelease version below floor got status %q, want client_upgrade_required (%+v)", got.Status, got)
	}
}
