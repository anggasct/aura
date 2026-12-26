package appchannel_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
)

type testConfigControl struct {
	schema          []byte
	applyErr        error
	applyResp       *appchannel.ConfigApplyResponse
	discoverErr     error
	discoverResp    *appchannel.DiscoverModelsResponse
	lastDiscoverReq *appchannel.DiscoverModelsRequest
	secretErr       error
	legacyResp      *appchannel.LegacySecretsResponse
	legacyErr       error
	migrateResp     *appchannel.SecretMigrateResponse
	migrateErr      error
	lastMigrateReq  *appchannel.SecretMigrateRequest
	restartErr      error
	restartCalled   bool
	lastApplyDevID  string
	lastSecretName  string
}

func (c *testConfigControl) Schema(context.Context) ([]byte, error) {
	if len(c.schema) == 0 {
		return []byte(`{"type":"object","properties":{}}`), nil
	}
	return c.schema, nil
}

func (c *testConfigControl) GetConfig(context.Context, string) (*appchannel.ConfigDocumentResponse, error) {
	return &appchannel.ConfigDocumentResponse{
		ActiveRevision:       1,
		ConfigMode:           "ui",
		PendingRestartFields: []string{},
		ETag:                 `"rev1"`,
		Config:               map[string]any{"version": 1},
		Provenance:           map[string]any{},
	}, nil
}

func (c *testConfigControl) GetSettings(_ context.Context, canEdit bool) (*appchannel.SettingsReadModelResponse, error) {
	return &appchannel.SettingsReadModelResponse{
		ActiveRevision:       1,
		ConfigMode:           "ui",
		CanEdit:              canEdit,
		PendingRestartFields: []string{},
		ETag:                 `"rev1"`,
		Config:               map[string]any{"version": 1},
		Provenance:           map[string]any{},
		SettingsPages:        []appchannel.SettingsPage{},
		StatusBadges:         []appchannel.SettingsRuntimeBadge{},
	}, nil
}

func (c *testConfigControl) SurfaceIA(context.Context) (any, error) {
	return map[string]any{"version": 1}, nil
}

func (c *testConfigControl) ListChanges(context.Context, int, int64) (*appchannel.ConfigChangesResponse, error) {
	return &appchannel.ConfigChangesResponse{ActiveRevision: 1, Changes: []appchannel.ConfigChangeEntry{}}, nil
}

func (c *testConfigControl) UndoChange(context.Context, *appdevice.Device, int64, appchannel.ConfigUndoRequest) (*appchannel.ConfigApplyResponse, error) {
	return &appchannel.ConfigApplyResponse{Revision: 3, ActiveRevision: 3, PendingRestartFields: []string{}}, nil
}

func (c *testConfigControl) Validate(context.Context, appchannel.ConfigValidateRequest) (any, error) {
	return map[string]any{"valid": true}, nil
}

func (c *testConfigControl) IssueChallenge(_ context.Context, dev *appdevice.Device, req appchannel.ConfigChallengeRequest) (*configcontrol.Challenge, error) {
	return &configcontrol.Challenge{
		Nonce:         "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		Domain:        configcontrol.ConfigApplyDomain,
		DeviceID:      dev.ID,
		ActionKind:    req.ActionKind,
		BaseRevision:  req.BaseRevision,
		PayloadSHA256: req.PayloadSHA256,
		ExpiresAt:     time.Now().UTC().Add(time.Minute),
	}, nil
}

func (c *testConfigControl) Apply(_ context.Context, dev *appdevice.Device, _ appchannel.ConfigApplyRequest) (*appchannel.ConfigApplyResponse, error) {
	c.lastApplyDevID = dev.ID
	if c.applyErr != nil {
		return nil, c.applyErr
	}
	if c.applyResp != nil {
		return c.applyResp, nil
	}
	return &appchannel.ConfigApplyResponse{
		Revision:             2,
		ActiveRevision:       2,
		GlobalRevision:       2,
		TierApplied:          1,
		PendingRestartFields: []string{},
		ReloadedSubsystems:   []string{"logging"},
	}, nil
}

func (c *testConfigControl) ListRevisions(context.Context, int, int64) ([]configcontrol.Revision, error) {
	return []configcontrol.Revision{}, nil
}

func (c *testConfigControl) Rollback(_ context.Context, _ *appdevice.Device, _ appchannel.ConfigRollbackRequest) (*appchannel.ConfigApplyResponse, error) {
	return &appchannel.ConfigApplyResponse{Revision: 3, ActiveRevision: 3, PendingRestartFields: []string{}}, nil
}

func (c *testConfigControl) ExportYAML(context.Context) (yamlBytes []byte, revision int64, err error) {
	return []byte("version: 1\n"), 1, nil
}

func (c *testConfigControl) ImportYAML(context.Context, *appdevice.Device, appchannel.ConfigImportRequest) (*appchannel.ConfigApplyResponse, error) {
	return &appchannel.ConfigApplyResponse{Revision: 4, ActiveRevision: 4, PendingRestartFields: []string{}}, nil
}

func (c *testConfigControl) ListSecrets(context.Context) ([]configcontrol.SecretMeta, error) {
	return []configcontrol.SecretMeta{}, nil
}

func (c *testConfigControl) PutSecret(_ context.Context, _ *appdevice.Device, req appchannel.SecretWriteRequest) (configcontrol.SecretMeta, error) {
	c.lastSecretName = req.Name
	if c.secretErr != nil {
		return configcontrol.SecretMeta{}, c.secretErr
	}
	return configcontrol.SecretMeta{Name: req.Name, Configured: true, Fingerprint: "sha256:deadbeef", KeyVersion: 1}, nil
}

func (c *testConfigControl) DeleteSecret(_ context.Context, _ *appdevice.Device, name string, _ appchannel.SecretDeleteRequest) error {
	c.lastSecretName = name
	return c.secretErr
}

func (c *testConfigControl) ListLegacySecrets(context.Context) (*appchannel.LegacySecretsResponse, error) {
	if c.legacyErr != nil {
		return nil, c.legacyErr
	}
	if c.legacyResp != nil {
		return c.legacyResp, nil
	}
	return &appchannel.LegacySecretsResponse{Count: 0, Items: []appchannel.LegacyFileSecretItem{}}, nil
}

func (c *testConfigControl) MigrateLegacySecrets(_ context.Context, _ *appdevice.Device, req *appchannel.SecretMigrateRequest) (*appchannel.SecretMigrateResponse, error) {
	c.lastMigrateReq = req
	if c.migrateErr != nil {
		return nil, c.migrateErr
	}
	if c.migrateResp != nil {
		return c.migrateResp, nil
	}
	return &appchannel.SecretMigrateResponse{
		Revision:       2,
		ActiveRevision: 2,
		GlobalRevision: 2,
		Migrated:       []appchannel.SecretMigrateItemResult{},
	}, nil
}

func (c *testConfigControl) TestConnection(context.Context, *appdevice.Device, *appchannel.TestConnectionRequest) (*appchannel.TestConnectionResponse, error) {
	return &appchannel.TestConnectionResponse{OK: true, Status: 200, LatencyMS: 5}, nil
}

func (c *testConfigControl) DiscoverModels(_ context.Context, _ *appdevice.Device, req *appchannel.DiscoverModelsRequest) (*appchannel.DiscoverModelsResponse, error) {
	c.lastDiscoverReq = req
	if c.discoverErr != nil {
		return nil, c.discoverErr
	}
	if c.discoverResp != nil {
		return c.discoverResp, nil
	}
	return &appchannel.DiscoverModelsResponse{
		OK:        true,
		Models:    []appchannel.DiscoveredModel{{ID: "gpt-4.1", DisplayName: "GPT-4.1", ContextTokens: 128000}},
		LatencyMS: 12,
		Status:    200,
	}, nil
}

func (c *testConfigControl) Restart(_ context.Context, _ *appdevice.Device, _ appchannel.SystemRestartRequest) (*appchannel.SystemRestartResponse, error) {
	c.restartCalled = true
	if c.restartErr != nil {
		return nil, c.restartErr
	}
	return &appchannel.SystemRestartResponse{Restarting: true, ScheduledAt: time.Now().UTC()}, nil
}

func (c *testConfigControl) PreflightRelayPatch(context.Context, *appdevice.Device, int64, map[string]any, string, *configcontrol.UnlockProof) error {
	return c.applyErr
}

func (c *testConfigControl) CommitRelayPatch(context.Context, *appdevice.Device, int64, map[string]any, string, *configcontrol.UnlockProof) (*appchannel.ConfigApplyResponse, error) {
	if c.applyErr != nil {
		return nil, c.applyErr
	}
	return &appchannel.ConfigApplyResponse{Revision: 2, ActiveRevision: 2, PendingRestartFields: []string{}}, nil
}

func (c *testConfigControl) SetupProgress(context.Context) (*appchannel.SetupProgressResponse, error) {
	return &appchannel.SetupProgressResponse{NeedsAI: true, ApprovalMode: "auto_safe", Locked: []string{}}, nil
}

func (c *testConfigControl) AILocal(context.Context) (*appchannel.AILocalResponse, error) {
	return &appchannel.AILocalResponse{State: "absent", Models: []appchannel.AILocalModel{}}, nil
}

func (c *testConfigControl) AICheck(context.Context, *appdevice.Device, *appchannel.AICheckRequest) (*appchannel.AICheckResponse, error) {
	return &appchannel.AICheckResponse{OK: true, Models: []appchannel.AICheckModelItem{}}, nil
}

func (c *testConfigControl) SetupFinish(context.Context, *appdevice.Device, *appchannel.SetupFinishRequest) (*appchannel.SetupFinishResponse, error) {
	return &appchannel.SetupFinishResponse{Revision: 2, Model: "gpt-5-mini", Restarting: true}, nil
}

func TestConfigCapabilityAdminRequiredAndExcludedFromChatDefault(t *testing.T) {
	rig := newTestRig(t)
	ctrl := &testConfigControl{}
	h, err := appchannel.NewHandler(&appchannel.HandlerOptions{
		Config:        &appchannel.Config{Enabled: true, PublicBaseURL: "https://aura.example"},
		Identity:      rig.identity,
		Store:         rig.store,
		Hub:           rig.hub,
		ConfigControl: ctrl,
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	_, chatCred, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat, appdevice.CapabilityApprovals})
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/app/config", http.NoBody)
	req.Header.Set("Authorization", "Bearer "+chatCred)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("chat-only device GET /v1/app/config status = %d, want 403 (body=%s)", rec.Code, rec.Body.String())
	}

	_, adminCred, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat, appdevice.CapabilityConfigAdmin})
	req2 := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/app/config", http.NoBody)
	req2.Header.Set("Authorization", "Bearer "+adminCred)
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("admin device GET /v1/app/config status = %d, want 200 (body=%s)", rec2.Code, rec2.Body.String())
	}

	reqSchema := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/app/config/schema", http.NoBody)
	reqSchema.Header.Set("Authorization", "Bearer "+adminCred)
	recSchema := httptest.NewRecorder()
	h.ServeHTTP(recSchema, reqSchema)
	if recSchema.Code != http.StatusOK {
		t.Fatalf("GET /v1/app/config/schema status = %d, want 200", recSchema.Code)
	}
	etag := recSchema.Header().Get("ETag")
	if etag == "" {
		t.Fatal("GET /v1/app/config/schema missing ETag")
	}
	req304 := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/app/config/schema", http.NoBody)
	req304.Header.Set("Authorization", "Bearer "+adminCred)
	req304.Header.Set("If-None-Match", etag)
	rec304 := httptest.NewRecorder()
	h.ServeHTTP(rec304, req304)
	if rec304.Code != http.StatusNotModified {
		t.Fatalf("GET /v1/app/config/schema If-None-Match status = %d, want 304", rec304.Code)
	}
}

func TestConfigTier3BootstrapHardRejectAndWSBroadcast(t *testing.T) {
	rig := newTestRig(t)
	ctrl := &testConfigControl{
		applyErr: fault.New(configcontrol.ErrorCodeTier3Bootstrap, "tier 3 bootstrap field"),
	}
	h, err := appchannel.NewHandler(&appchannel.HandlerOptions{
		Config:        &appchannel.Config{Enabled: true, PublicBaseURL: "https://aura.example"},
		Identity:      rig.identity,
		Store:         rig.store,
		Hub:           rig.hub,
		ConfigControl: ctrl,
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	_, adminCred, _ := rig.pairDevice(t, []string{appdevice.CapabilityConfigAdmin})

	body := bytes.NewBufferString(`{"base_revision":0,"patch":{"storage":{"path":"/tmp/x"}}}`)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/app/config/apply", body)
	req.Header.Set("Authorization", "Bearer "+adminCred)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("Tier 3 apply status = %d, want 403", rec.Code)
	}
	var errResp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &errResp); err != nil {
		t.Fatalf("decode error: %v", err)
	}
	if errObj, _ := errResp["error"].(map[string]any); errObj["code"] != string(configcontrol.ErrorCodeTier3Bootstrap) {
		t.Fatalf("error code = %v, want tier3_bootstrap_only", errResp)
	}

	sub := rig.hub.Subscribe(t.Context(), principal.OwnerID, "", 0)
	defer sub.Close()

	ctrl.applyErr = nil
	ctrl.applyResp = &appchannel.ConfigApplyResponse{
		Revision:             2,
		ActiveRevision:       2,
		TierApplied:          2,
		RestartRequired:      true,
		PendingRestart:       true,
		PendingRestartFields: []string{"server.port"},
		ReloadedSubsystems:   []string{"logging"},
	}
	req2 := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/app/config/apply", bytes.NewBufferString(`{"base_revision":1,"patch":{"server":{"port":8281}}}`))
	req2.Header.Set("Authorization", "Bearer "+adminCred)
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("apply status = %d, want 200", rec2.Code)
	}

	gotTypes := map[string]bool{}
	deadline := time.After(2 * time.Second)
	for !gotTypes["config.updated"] || !gotTypes["config.restart_required"] {
		select {
		case frame := <-sub.Frames():
			if frame.Stream == turn.HubStreamSystem {
				gotTypes[frame.Type] = true
			}
		case <-deadline:
			t.Fatalf("timed out waiting for WS config frames, got %+v", gotTypes)
		}
	}
}
