package appchannel_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/capability/capabilitytest"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/turn"
	"github.com/coder/websocket"
)

type contractManifestFixture struct {
	SchemaVersion int                               `json:"schema_version"`
	RESTEndpoints []appchannel.RESTEndpointContract `json:"rest_endpoints"`
	WSFrames      appchannel.WSFramesContract       `json:"ws_frames"`
	ErrorCodes    []string                          `json:"error_codes"`
}

func loadGoldenContractManifest(t *testing.T) contractManifestFixture {
	t.Helper()
	path := filepath.Join("..", "..", "..", "testdata", "golden", "app-contracts.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden contract manifest: %v", err)
	}
	var m contractManifestFixture
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("decode golden contract manifest: %v", err)
	}
	if m.SchemaVersion != 1 {
		t.Fatalf("schema_version = %d, want 1", m.SchemaVersion)
	}
	return m
}

func assertResponseFieldsMatchManifest(t *testing.T, manifest *contractManifestFixture, method, contractPath string, body []byte) map[string]any {
	t.Helper()
	var ep *appchannel.RESTEndpointContract
	for i := range manifest.RESTEndpoints {
		if manifest.RESTEndpoints[i].Method == method && manifest.RESTEndpoints[i].Path == contractPath {
			ep = &manifest.RESTEndpoints[i]
			break
		}
	}
	if ep == nil {
		t.Fatalf("endpoint %s %s not found in app-contracts.json", method, contractPath)
	}
	var decoded map[string]any
	if err := json.Unmarshal(body, &decoded); err != nil {
		t.Fatalf("decode JSON for %s %s: %v\nbody: %s", method, contractPath, err, string(body))
	}
	if len(ep.ResponseFields) > 0 {
		for k := range decoded {
			if !slices.Contains(ep.ResponseFields, k) {
				t.Errorf("%s %s returned undeclared JSON key %q (declared: %v)", method, contractPath, k, ep.ResponseFields)
			}
		}
	}
	return decoded
}

func doLiveRequest(t *testing.T, method, url, bearer string, body any) (status int, headers http.Header, raw []byte) {
	t.Helper()
	var reader io.Reader = http.NoBody
	if body != nil {
		enc, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal request body: %v", err)
		}
		reader = bytes.NewReader(enc)
	}
	req, err := http.NewRequestWithContext(t.Context(), method, url, reader)
	if err != nil {
		t.Fatalf("new request %s %s: %v", method, url, err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("http %s %s: %v", method, url, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err = io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		t.Fatalf("read response body: %v", err)
	}
	return resp.StatusCode, resp.Header, raw
}

func assertStructuredError(t *testing.T, manifest *contractManifestFixture, status int, headers http.Header, body []byte, wantStatus int) {
	t.Helper()
	if status != wantStatus {
		t.Fatalf("status = %d, want %d; body = %s", status, wantStatus, string(body))
	}
	if got := headers.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("X-Content-Type-Options = %q, want nosniff", got)
	}
	trimmed := strings.TrimSpace(string(body))
	if strings.HasPrefix(trimmed, "<") {
		t.Fatalf("expected structured JSON error, got HTML: %s", trimmed)
	}
	var env struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		t.Fatalf("decode structured error: %v\nbody: %s", err, trimmed)
	}
	if env.Error.Code == "" || env.Error.Message == "" {
		t.Fatalf("incomplete error envelope: %+v", env)
	}
	if !slices.Contains(manifest.ErrorCodes, env.Error.Code) {
		t.Errorf("error code %q is not registered in app-contracts.json", env.Error.Code)
	}
}

type liveContractConfigControl struct{}

func (liveContractConfigControl) Schema(context.Context) ([]byte, error) {
	return []byte(`{"$schema":"https://json-schema.org/draft/2020-12/schema","type":"object"}`), nil
}

func (liveContractConfigControl) GetConfig(context.Context, string) (*appchannel.ConfigDocumentResponse, error) {
	return &appchannel.ConfigDocumentResponse{
		ActiveRevision:       1,
		GlobalRevision:       1,
		ConfigMode:           "db_authoritative",
		PendingRestartFields: []string{},
		ETag:                 `"rev-1"`,
		Config:               map[string]any{},
		Provenance:           map[string]any{},
	}, nil
}

func (liveContractConfigControl) GetSettings(_ context.Context, canEdit bool) (*appchannel.SettingsReadModelResponse, error) {
	return &appchannel.SettingsReadModelResponse{
		ActiveRevision:       1,
		GlobalRevision:       1,
		ConfigMode:           "db_authoritative",
		CanEdit:              canEdit,
		PendingRestartFields: []string{},
		ETag:                 `"rev-1"`,
		Config:               map[string]any{},
		Provenance:           map[string]any{},
		SettingsPages:        []appchannel.SettingsPage{},
		StatusBadges:         []appchannel.SettingsRuntimeBadge{},
	}, nil
}

func (liveContractConfigControl) SurfaceIA(context.Context) (any, error) {
	return map[string]any{"version": 1}, nil
}

func (liveContractConfigControl) ListChanges(context.Context, int, int64) (*appchannel.ConfigChangesResponse, error) {
	return &appchannel.ConfigChangesResponse{ActiveRevision: 1, Changes: []appchannel.ConfigChangeEntry{}}, nil
}

func (liveContractConfigControl) UndoChange(context.Context, *appdevice.Device, int64, appchannel.ConfigUndoRequest) (*appchannel.ConfigApplyResponse, error) {
	return &appchannel.ConfigApplyResponse{Revision: 3, ActiveRevision: 3, PendingRestartFields: []string{}}, nil
}

func (liveContractConfigControl) Validate(context.Context, appchannel.ConfigValidateRequest) (any, error) {
	return map[string]any{"valid": true, "tier": 1, "issues": []any{}}, nil
}

func (liveContractConfigControl) IssueChallenge(context.Context, *appdevice.Device, appchannel.ConfigChallengeRequest) (*configcontrol.Challenge, error) {
	return &configcontrol.Challenge{Nonce: "n1"}, nil
}

func (liveContractConfigControl) Apply(context.Context, *appdevice.Device, appchannel.ConfigApplyRequest) (*appchannel.ConfigApplyResponse, error) {
	return &appchannel.ConfigApplyResponse{Revision: 2, ActiveRevision: 2, PendingRestartFields: []string{}}, nil
}

func (liveContractConfigControl) ListRevisions(context.Context, int, int64) ([]configcontrol.Revision, error) {
	return []configcontrol.Revision{}, nil
}

func (liveContractConfigControl) Rollback(context.Context, *appdevice.Device, appchannel.ConfigRollbackRequest) (*appchannel.ConfigApplyResponse, error) {
	return &appchannel.ConfigApplyResponse{Revision: 3, ActiveRevision: 3, PendingRestartFields: []string{}}, nil
}

func (liveContractConfigControl) ExportYAML(context.Context) (yamlBytes []byte, revision int64, err error) {
	return []byte("server:\n  port: 8280\n"), 1, nil
}

func (liveContractConfigControl) ImportYAML(context.Context, *appdevice.Device, appchannel.ConfigImportRequest) (*appchannel.ConfigApplyResponse, error) {
	return &appchannel.ConfigApplyResponse{Revision: 4, ActiveRevision: 4, PendingRestartFields: []string{}}, nil
}

func (liveContractConfigControl) ListSecrets(context.Context) ([]configcontrol.SecretMeta, error) {
	return []configcontrol.SecretMeta{}, nil
}

func (liveContractConfigControl) PutSecret(context.Context, *appdevice.Device, appchannel.SecretWriteRequest) (configcontrol.SecretMeta, error) {
	return configcontrol.SecretMeta{Name: "test_key", Configured: true, KeyVersion: 1, MeshScope: configcontrol.MeshScopeGlobal}, nil
}

func (liveContractConfigControl) DeleteSecret(context.Context, *appdevice.Device, string, appchannel.SecretDeleteRequest) error {
	return nil
}

func (liveContractConfigControl) ListLegacySecrets(context.Context) (*appchannel.LegacySecretsResponse, error) {
	return &appchannel.LegacySecretsResponse{}, nil
}

func (liveContractConfigControl) MigrateLegacySecrets(context.Context, *appdevice.Device, *appchannel.SecretMigrateRequest) (*appchannel.SecretMigrateResponse, error) {
	return &appchannel.SecretMigrateResponse{}, nil
}

func (liveContractConfigControl) TestConnection(context.Context, *appdevice.Device, *appchannel.TestConnectionRequest) (*appchannel.TestConnectionResponse, error) {
	return &appchannel.TestConnectionResponse{OK: true, Status: http.StatusOK, LatencyMS: 5}, nil
}

func (liveContractConfigControl) DiscoverModels(context.Context, *appdevice.Device, *appchannel.DiscoverModelsRequest) (*appchannel.DiscoverModelsResponse, error) {
	return &appchannel.DiscoverModelsResponse{OK: true, Models: []appchannel.DiscoveredModel{}, LatencyMS: 4, Status: http.StatusOK}, nil
}

func (liveContractConfigControl) Restart(context.Context, *appdevice.Device, appchannel.SystemRestartRequest) (*appchannel.SystemRestartResponse, error) {
	return &appchannel.SystemRestartResponse{Restarting: true, ScheduledAt: time.Now().UTC()}, nil
}

func (liveContractConfigControl) PreflightRelayPatch(context.Context, *appdevice.Device, int64, map[string]any, string, *configcontrol.UnlockProof) error {
	return nil
}

func (liveContractConfigControl) CommitRelayPatch(context.Context, *appdevice.Device, int64, map[string]any, string, *configcontrol.UnlockProof) (*appchannel.ConfigApplyResponse, error) {
	return &appchannel.ConfigApplyResponse{Revision: 2, ActiveRevision: 2, PendingRestartFields: []string{}}, nil
}

func (liveContractConfigControl) SetupProgress(context.Context) (*appchannel.SetupProgressResponse, error) {
	return &appchannel.SetupProgressResponse{NeedsAI: true, ApprovalMode: "auto_safe", Locked: []string{}}, nil
}

func (liveContractConfigControl) AILocal(context.Context) (*appchannel.AILocalResponse, error) {
	return &appchannel.AILocalResponse{State: "absent", Models: []appchannel.AILocalModel{}}, nil
}

func (liveContractConfigControl) AICheck(context.Context, *appdevice.Device, *appchannel.AICheckRequest) (*appchannel.AICheckResponse, error) {
	return &appchannel.AICheckResponse{OK: true, Models: []appchannel.AICheckModelItem{}}, nil
}

func (liveContractConfigControl) SetupFinish(context.Context, *appdevice.Device, *appchannel.SetupFinishRequest) (*appchannel.SetupFinishResponse, error) {
	return &appchannel.SetupFinishResponse{Revision: 2, Model: "gpt-5-mini", Restarting: true}, nil
}

func TestLiveAppContractHTTPAndWS(t *testing.T) {
	t.Parallel()
	manifest := loadGoldenContractManifest(t)
	ops := operationtest.NewRig(t, nil)
	chatProj, err := operation.NewChat(&operation.ChatDeps{
		Registry:     ops.Registry,
		Capabilities: capabilitytest.Host(t),
	})
	if err != nil {
		t.Fatalf("NewChat: %v", err)
	}

	rig := newTestRigWithOptions(t, nil, func(opts *appchannel.HandlerOptions) {
		opts.Operations = chatProj
		opts.ConfigControl = liveContractConfigControl{}
	})
	deviceID, token, priv := rig.pairDevice(t, []string{
		appdevice.CapabilityChat,
		appdevice.CapabilityApprovals,
		appdevice.CapabilityConfigAdmin,
		appdevice.CapabilityNotifications,
		appdevice.CapabilityCanvas,
	})

	t.Run("identity and security headers", func(t *testing.T) {
		status, headers, raw := doLiveRequest(t, http.MethodGet, rig.server.URL+"/v1/app/identity?nonce=0123456789abcdef0123456789abcdef", "", nil)
		if status != http.StatusOK {
			t.Fatalf("identity status = %d, body = %s", status, string(raw))
		}
		if got := headers.Get("X-Content-Type-Options"); got != "nosniff" {
			t.Errorf("X-Content-Type-Options = %q, want nosniff", got)
		}
		assertResponseFieldsMatchManifest(t, &manifest, http.MethodGet, "/v1/app/identity", raw)
	})

	t.Run("structured error envelopes and no-store auth headers", func(t *testing.T) {
		status, headers, raw := doLiveRequest(t, http.MethodGet, rig.server.URL+"/v1/app/sessions?token=forbidden", "", nil)
		assertStructuredError(t, &manifest, status, headers, raw, http.StatusUnauthorized)

		status, headers, raw = doLiveRequest(t, http.MethodGet, rig.server.URL+"/v1/app/sessions", "", nil)
		assertStructuredError(t, &manifest, status, headers, raw, http.StatusUnauthorized)
		if got := headers.Get("Cache-Control"); got != "no-store" {
			t.Errorf("Cache-Control = %q, want no-store", got)
		}

		status, headers, raw = doLiveRequest(t, http.MethodGet, rig.server.URL+"/v1/app/does-not-exist", token, nil)
		assertStructuredError(t, &manifest, status, headers, raw, http.StatusNotFound)
		if got := headers.Get("Cache-Control"); got != "no-store" {
			t.Errorf("Cache-Control = %q, want no-store", got)
		}
	})

	t.Run("sessions lifecycle contract", func(t *testing.T) {
		status, headers, raw := doLiveRequest(t, http.MethodGet, rig.server.URL+"/v1/app/sessions", token, nil)
		if status != http.StatusOK {
			t.Fatalf("list sessions status = %d, body = %s", status, string(raw))
		}
		if got := headers.Get("Cache-Control"); got != "no-store" {
			t.Errorf("Cache-Control = %q, want no-store", got)
		}
		assertResponseFieldsMatchManifest(t, &manifest, http.MethodGet, "/v1/app/sessions", raw)

		status, _, raw = doLiveRequest(t, http.MethodPost, rig.server.URL+"/v1/app/sessions/main/app/abcdefghijklmnopqrstuvwxyz/messages", token, map[string]any{
			"text": "hello contract gate",
		})
		if status != http.StatusAccepted {
			t.Fatalf("send message status = %d, body = %s", status, string(raw))
		}
		sent := assertResponseFieldsMatchManifest(t, &manifest, http.MethodPost, "/v1/app/sessions/:session_id/messages", raw)
		sessID, _ := sent["session_id"].(string)
		if sessID == "" {
			t.Fatalf("missing session_id in %+v", sent)
		}

		status, _, raw = doLiveRequest(t, http.MethodPatch, rig.server.URL+"/v1/app/sessions/"+sessID+"/title", token, map[string]any{
			"title": "Contract Session",
		})
		if status != http.StatusOK {
			t.Fatalf("patch title status = %d, body = %s", status, string(raw))
		}
		assertResponseFieldsMatchManifest(t, &manifest, http.MethodPatch, "/v1/app/sessions/:session_id/title", raw)

		status, _, raw = doLiveRequest(t, http.MethodPatch, rig.server.URL+"/v1/app/sessions/"+sessID+"/mode", token, map[string]any{
			"mode": "queue",
		})
		if status != http.StatusOK {
			t.Fatalf("patch mode status = %d, body = %s", status, string(raw))
		}
		assertResponseFieldsMatchManifest(t, &manifest, http.MethodPatch, "/v1/app/sessions/:session_id/mode", raw)

		status, _, raw = doLiveRequest(t, http.MethodGet, rig.server.URL+"/v1/app/sessions/"+sessID+"/events", token, nil)
		if status != http.StatusOK {
			t.Fatalf("list events status = %d, body = %s", status, string(raw))
		}
		assertResponseFieldsMatchManifest(t, &manifest, http.MethodGet, "/v1/app/sessions/:session_id/events", raw)

		status, _, raw = doLiveRequest(t, http.MethodDelete, rig.server.URL+"/v1/app/sessions/"+sessID, token, nil)
		if status != http.StatusOK {
			t.Fatalf("delete session status = %d, body = %s", status, string(raw))
		}
		assertResponseFieldsMatchManifest(t, &manifest, http.MethodDelete, "/v1/app/sessions/:session_id", raw)
	})

	t.Run("operations preview challenge execute contract", func(t *testing.T) {
		opInput := map[string]any{"subject": "staging"}
		status, _, raw := doLiveRequest(t, http.MethodPost, rig.server.URL+"/v1/app/operations/"+operationtest.Delete+"/preview", token, map[string]any{
			"input": opInput,
		})
		if status != http.StatusOK {
			t.Fatalf("preview status = %d, body = %s", status, string(raw))
		}
		preview := assertResponseFieldsMatchManifest(t, &manifest, http.MethodPost, "/v1/app/operations/:operation_id/preview", raw)
		reqDigest, _ := preview["request_digest"].(string)
		prevDigest, _ := preview["preview_digest"].(string)

		status, _, raw = doLiveRequest(t, http.MethodPost, rig.server.URL+"/v1/app/operations/"+operationtest.Delete+"/challenge", token, map[string]any{
			"request_digest": reqDigest,
			"preview_digest": prevDigest,
		})
		if status != http.StatusOK {
			t.Fatalf("challenge status = %d, body = %s", status, string(raw))
		}
		chal := assertResponseFieldsMatchManifest(t, &manifest, http.MethodPost, "/v1/app/operations/:operation_id/challenge", raw)
		nonce, _ := chal["nonce"].(string)

		msg, err := appdevice.BuildOperationUnlockMessage(operationtest.Delete, deviceID, reqDigest, prevDigest, nonce)
		if err != nil {
			t.Fatalf("BuildOperationUnlockMessage: %v", err)
		}
		sig := ed25519.Sign(priv, msg)

		status, _, raw = doLiveRequest(t, http.MethodPost, rig.server.URL+"/v1/app/operations/"+operationtest.Delete, token, map[string]any{
			"input":          opInput,
			"preview_digest": prevDigest,
			"unlock_proof": durable.ApprovalUnlockProof{
				Nonce:        nonce,
				SigFormat:    appdevice.SigFormatEd25519,
				SignatureB64: base64.StdEncoding.EncodeToString(sig),
			},
		})
		if status != http.StatusOK {
			t.Fatalf("execute status = %d, body = %s", status, string(raw))
		}
		assertResponseFieldsMatchManifest(t, &manifest, http.MethodPost, "/v1/app/operations/:operation_id", raw)
	})

	t.Run("approvals and config control plane contract", func(t *testing.T) {
		status, _, raw := doLiveRequest(t, http.MethodGet, rig.server.URL+"/v1/app/approvals", token, nil)
		if status != http.StatusOK {
			t.Fatalf("list approvals status = %d, body = %s", status, string(raw))
		}
		assertResponseFieldsMatchManifest(t, &manifest, http.MethodGet, "/v1/app/approvals", raw)

		status, _, raw = doLiveRequest(t, http.MethodGet, rig.server.URL+"/v1/app/config", token, nil)
		if status != http.StatusOK {
			t.Fatalf("get config status = %d, body = %s", status, string(raw))
		}
		assertResponseFieldsMatchManifest(t, &manifest, http.MethodGet, "/v1/app/config", raw)

		status, _, raw = doLiveRequest(t, http.MethodGet, rig.server.URL+"/v1/app/config/schema", token, nil)
		if status != http.StatusOK {
			t.Fatalf("get config schema status = %d, body = %s", status, string(raw))
		}

		status, _, raw = doLiveRequest(t, http.MethodGet, rig.server.URL+"/v1/app/secrets", token, nil)
		if status != http.StatusOK {
			t.Fatalf("list secrets status = %d, body = %s", status, string(raw))
		}
		assertResponseFieldsMatchManifest(t, &manifest, http.MethodGet, "/v1/app/secrets", raw)
	})

	t.Run("realtime websocket frame contract", func(t *testing.T) {
		wsURL := "ws" + strings.TrimPrefix(rig.server.URL, "http") + "/v1/app/realtime"
		wsCtx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		conn, resp, err := websocket.Dial(wsCtx, wsURL, &websocket.DialOptions{
			HTTPHeader: http.Header{"Authorization": {"Bearer " + token}},
		})
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		if err != nil {
			t.Fatalf("websocket dial: %v", err)
		}
		defer func() { _ = conn.Close(websocket.StatusNormalClosure, "done") }()

		pingPayload, err := json.Marshal(turn.HubFrame{
			Stream: turn.HubStreamSystem,
			Type:   "ping",
		})
		if err != nil {
			t.Fatalf("marshal ping: %v", err)
		}
		if err := conn.Write(wsCtx, websocket.MessageText, pingPayload); err != nil {
			t.Fatalf("write ping: %v", err)
		}

		sawPong := false
		for range 4 {
			_, data, readErr := conn.Read(wsCtx)
			if readErr != nil {
				t.Fatalf("read ws frame: %v", readErr)
			}
			var frame turn.HubFrame
			if err := json.Unmarshal(data, &frame); err != nil {
				t.Fatalf("decode ws frame: %v", err)
			}
			if !slices.Contains(manifest.WSFrames.Streams, frame.Stream) {
				t.Errorf("ws frame stream %q not declared in app-contracts.json", frame.Stream)
			}
			if frame.Type == "pong" {
				if !slices.Contains(manifest.WSFrames.ServerTypes, frame.Type) {
					t.Errorf("ws frame type %q not declared in app-contracts.json", frame.Type)
				}
				sawPong = true
				break
			}
		}
		if !sawPong {
			t.Fatal("did not receive pong frame over /v1/app/realtime")
		}
	})
}
