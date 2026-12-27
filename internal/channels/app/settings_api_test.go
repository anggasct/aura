package appchannel_test

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
	"github.com/anggasct/aura/internal/platform/usage"
)

type settingsTestConfigControl struct {
	testConfigControl
	settingsPages []appchannel.SettingsPage
	changesResp   *appchannel.ConfigChangesResponse
	undoErr       error
	undoResp      *appchannel.ConfigApplyResponse
	applyErr      error
	applyResp     *appchannel.ConfigApplyResponse
}

func (s *settingsTestConfigControl) GetSettings(_ context.Context, canEdit bool) (*appchannel.SettingsReadModelResponse, error) {
	return &appchannel.SettingsReadModelResponse{
		ActiveRevision:       4,
		ConfigMode:           "ui",
		CanEdit:              canEdit,
		PendingRestartFields: []string{},
		ETag:                 `"rev4"`,
		Config:               map[string]any{"version": 1},
		Provenance: map[string]any{
			"logging.level": map[string]any{
				"source": "env",
				"locked": true,
				"locked_by": map[string]any{
					"kind":    "env",
					"env_var": "AURA_LOGGING_LEVEL",
				},
			},
		},
		SettingsPages: s.settingsPages,
		StatusBadges:  []appchannel.SettingsRuntimeBadge{{ID: "ai", Status: "ready", Label: "Connected"}},
	}, nil
}

func (s *settingsTestConfigControl) ListChanges(context.Context, int, int64) (*appchannel.ConfigChangesResponse, error) {
	if s.changesResp != nil {
		return s.changesResp, nil
	}
	return &appchannel.ConfigChangesResponse{ActiveRevision: 4, Changes: []appchannel.ConfigChangeEntry{}}, nil
}

func (s *settingsTestConfigControl) UndoChange(context.Context, *appdevice.Device, int64, appchannel.ConfigUndoRequest) (*appchannel.ConfigApplyResponse, error) {
	if s.undoErr != nil {
		return nil, s.undoErr
	}
	if s.undoResp != nil {
		return s.undoResp, nil
	}
	return &appchannel.ConfigApplyResponse{Revision: 5, ActiveRevision: 5, PendingRestartFields: []string{}}, nil
}

func (s *settingsTestConfigControl) Apply(context.Context, *appdevice.Device, appchannel.ConfigApplyRequest) (*appchannel.ConfigApplyResponse, error) {
	if s.applyErr != nil {
		return nil, s.applyErr
	}
	if s.applyResp != nil {
		return s.applyResp, nil
	}
	return &appchannel.ConfigApplyResponse{Revision: 5, ActiveRevision: 5, AutoRebased: true, PendingRestartFields: []string{}}, nil
}

type stubUsageSummaryService struct{}

func (stubUsageSummaryService) Summary(_ context.Context, month string) (*usage.CostSummary, error) {
	if month == "" {
		month = "2026-12"
	}
	return &usage.CostSummary{
		Day:                 "2026-12-20",
		Month:               month,
		Currency:            "USD",
		MonthSettledMicros:  3500000,
		MonthReservedMicros: 250000,
		Groups: []usage.CostGroupTotal{
			{Group: usage.CostGroupChats, Label: "Your chats", SettledMicros: 2000000, CallCount: 10},
			{Group: usage.CostGroupCalls, Label: "Calls and Talk", SettledMicros: 1500000, CallCount: 3},
		},
	}, nil
}

func (stubUsageSummaryService) SummaryTop(_ context.Context, group, _ string, _ int) ([]usage.CostTopItem, error) {
	if !usage.ValidCostGroup(group) {
		return nil, fault.New(usage.ErrorCodeInvalidArgument, "unknown cost group")
	}
	return []usage.CostTopItem{{Key: "sess:1", Group: group, Label: "Morning chat", SettledMicros: 1200000, CallCount: 4}}, nil
}

type stubAPIKeyManager struct {
	keys []appchannel.APIKeyView
}

func (m *stubAPIKeyManager) ListAPIKeys(context.Context) ([]appchannel.APIKeyView, error) {
	return m.keys, nil
}

func (m *stubAPIKeyManager) CreateAPIKey(_ context.Context, _ *appdevice.Device, req *appchannel.APIKeyCreateRequest) (*appchannel.APIKeyCreateResponse, error) {
	if req.UnlockProof == nil {
		return nil, appchannel.NewConfigUnlockRequiredError("proof required", []string{"api_key_manage"})
	}
	v := appchannel.APIKeyView{
		ID:             "ak_12345678",
		Name:           req.Name,
		Prefix:         "ak_12345678",
		PrincipalClass: "trusted",
		Scopes:         req.Scopes,
		CreatedAt:      time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC),
		Status:         "active",
	}
	m.keys = append(m.keys, v)
	return &appchannel.APIKeyCreateResponse{Key: v, Token: "aura_sk_once_only_token"}, nil
}

func (m *stubAPIKeyManager) DeleteAPIKey(_ context.Context, _ *appdevice.Device, _ string, proof *configcontrol.UnlockProof) error {
	if proof == nil {
		return appchannel.NewConfigUnlockRequiredError("proof required", []string{"api_key_manage"})
	}
	return nil
}

type stubWebAuthnDeleteService struct {
	deleteErr error
}

func (s *stubWebAuthnDeleteService) BeginWebAuthnRegistration(context.Context, *appdevice.Device) (*configcontrol.WebAuthnCreationOptions, error) {
	return nil, fault.New(configcontrol.ErrorCodeUnavailable, "unused")
}

func (s *stubWebAuthnDeleteService) FinishWebAuthnRegistration(context.Context, *appdevice.Device, *configcontrol.WebAuthnRegistrationFinishRequest) (*configcontrol.WebAuthnCredential, error) {
	return nil, fault.New(configcontrol.ErrorCodeUnavailable, "unused")
}

func (s *stubWebAuthnDeleteService) ListWebAuthnCredentials(context.Context, string) ([]configcontrol.WebAuthnCredential, error) {
	return []configcontrol.WebAuthnCredential{{CredentialIDB64: "pk-1", OwnerID: principal.OwnerID}}, nil
}

func (s *stubWebAuthnDeleteService) ListOwnerWebAuthnCredentials(context.Context, string) ([]configcontrol.WebAuthnCredential, error) {
	return []configcontrol.WebAuthnCredential{{CredentialIDB64: "pk-1", OwnerID: principal.OwnerID}}, nil
}

func (s *stubWebAuthnDeleteService) DeleteWebAuthnCredential(_ context.Context, _ *appdevice.Device, _ string, proof *configcontrol.UnlockProof) error {
	if proof == nil {
		return appchannel.NewConfigUnlockRequiredError("proof required", []string{"webauthn_delete"})
	}
	return s.deleteErr
}

func (s *stubWebAuthnDeleteService) BuildWebAuthnAssertionOptions(context.Context, string, string) (*configcontrol.WebAuthnRequestOptions, error) {
	return nil, fault.New(configcontrol.ErrorCodeUnavailable, "unused")
}

func (s *stubWebAuthnDeleteService) VerifyWebAuthnLoginAssertion(context.Context, string, string, *configcontrol.WebAuthnAssertion) (string, error) {
	return "", fault.New(configcontrol.ErrorCodeUnavailable, "unused")
}

func (s *stubWebAuthnDeleteService) VerifyApprovalWebAuthn(context.Context, *appdevice.Device, []byte, *durable.ApprovalWebAuthnAssertion) error {
	return fault.New(configcontrol.ErrorCodeUnavailable, "unused")
}

func TestSettingsEndpointsPermissionsErrorsAndWSBroadcast(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	db, devStore, identity := openWebAdminTestDB(t)
	_, adminToken := registerTestWebDevice(t, devStore, appdevice.PlatformAndroid, []string{
		appdevice.CapabilityChat,
		appdevice.CapabilityNotifications,
		appdevice.CapabilityConfigAdmin,
	})
	viewOnlyDev, viewOnlyToken := registerTestWebDevice(t, devStore, appdevice.PlatformIOS, []string{
		appdevice.CapabilityChat,
		appdevice.CapabilityNotifications,
	})
	p256Key, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey P256: %v", err)
	}
	authSecret := make([]byte, 16)
	if _, err := rand.Read(authSecret); err != nil {
		t.Fatalf("read auth secret: %v", err)
	}
	if _, err := devStore.UpsertDevicePush(ctx, &appdevice.UpsertDevicePushRequest{
		DeviceID: viewOnlyDev.ID,
		Provider: appdevice.PushProviderGateway,
		Target:   "gw-view-only",
		P256DH:   base64.RawURLEncoding.EncodeToString(p256Key.PublicKey().Bytes()),
		Auth:     base64.RawURLEncoding.EncodeToString(authSecret),
	}, nil); err != nil {
		t.Fatalf("UpsertDevicePush: %v", err)
	}

	ctrl := &settingsTestConfigControl{
		settingsPages: []appchannel.SettingsPage{
			{
				ID:    "general",
				Title: "General",
				Route: "/settings/general",
				Order: 1,
				Groups: []appchannel.SettingsPageGroup{
					{ID: "about", Title: "About", Rows: []appchannel.SettingsPageRow{{ID: "general.name", Title: "Your name", Kind: "text"}}},
				},
			},
			{
				ID:    "advanced",
				Title: "Advanced",
				Route: "/settings/advanced",
				Order: 7,
				Groups: []appchannel.SettingsPageGroup{
					{
						ID:    "admin",
						Title: "Admin",
						Rows: []appchannel.SettingsPageRow{
							{ID: "advanced.keys", Title: "Saved keys", Kind: "subpage", AdvancedSubpage: "keys"},
							{ID: "advanced.developers", Title: "Developers", Kind: "subpage", AdvancedSubpage: "developers"},
							{ID: "advanced.all", Title: "All settings", Kind: "subpage", AdvancedSubpage: "all"},
							{ID: "advanced.changes", Title: "Changes", Kind: "subpage", AdvancedSubpage: "changes"},
						},
					},
				},
			},
		},
		changesResp: &appchannel.ConfigChangesResponse{
			ActiveRevision: 4,
			Changes: []appchannel.ConfigChangeEntry{
				{Revision: 4, Summary: "Your name set to Ada", Undo: "yes"},
			},
		},
	}
	hub := turn.NewSessionHub(turn.SessionHubOptions{})
	sub := hub.Subscribe(ctx, principal.OwnerID, "", 0)
	t.Cleanup(sub.Close)
	<-sub.Frames()

	webAuthnStub := &stubWebAuthnDeleteService{}
	apiKeysStub := &stubAPIKeyManager{}

	cfg := appchannel.Default()
	h, err := appchannel.NewHandler(&appchannel.HandlerOptions{
		Config:        &cfg,
		Store:         devStore,
		Identity:      identity,
		Hub:           hub,
		ConfigControl: ctrl,
		UsageSummary:  stubUsageSummaryService{},
		APIKeys:       apiKeysStub,
		WebAuthn:      webAuthnStub,
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	doReq := func(method, path, token string, body any) *httptest.ResponseRecorder {
		var rdr bytes.Reader
		if body != nil {
			raw, mErr := json.Marshal(body)
			if mErr != nil {
				t.Fatalf("marshal body: %v", mErr)
			}
			rdr = *bytes.NewReader(raw)
		}
		req := httptest.NewRequestWithContext(ctx, method, path, &rdr)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	rec := doReq(http.MethodGet, "/v1/app/settings", adminToken, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/app/settings admin = %d: %s", rec.Code, rec.Body.String())
	}
	var adminSettings appchannel.SettingsReadModelResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &adminSettings); err != nil {
		t.Fatalf("unmarshal admin settings: %v", err)
	}
	if !adminSettings.CanEdit || len(adminSettings.SettingsPages) != 2 || len(adminSettings.SettingsPages[1].Groups[0].Rows) != 4 {
		t.Fatalf("unexpected admin settings pages: %+v", adminSettings)
	}

	rec = doReq(http.MethodGet, "/v1/app/settings", viewOnlyToken, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/app/settings view-only = %d: %s", rec.Code, rec.Body.String())
	}
	var viewSettings appchannel.SettingsReadModelResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &viewSettings); err != nil {
		t.Fatalf("unmarshal view-only settings: %v", err)
	}
	if viewSettings.CanEdit {
		t.Fatal("view-only device must receive can_edit=false")
	}
	if len(viewSettings.SettingsPages[1].Groups[0].Rows) != 1 || viewSettings.SettingsPages[1].Groups[0].Rows[0].AdvancedSubpage != "changes" {
		t.Fatalf("view-only device must hide keys/developers/all rows: %+v", viewSettings.SettingsPages[1].Groups[0].Rows)
	}

	rec = doReq(http.MethodGet, "/v1/app/device/push", viewOnlyToken, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/app/device/push view-only = %d: %s", rec.Code, rec.Body.String())
	}
	rec = doReq(http.MethodPut, "/v1/app/device/push", viewOnlyToken, map[string]any{
		"notification_tier": appdevice.NotificationTierAllFinished,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT /v1/app/device/push tier-only view-only = %d: %s", rec.Code, rec.Body.String())
	}
	var pushResp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &pushResp); err != nil {
		t.Fatalf("unmarshal push response: %v", err)
	}
	if pushResp["notification_tier"] != appdevice.NotificationTierAllFinished {
		t.Fatalf("notification_tier = %v, want %s", pushResp["notification_tier"], appdevice.NotificationTierAllFinished)
	}

	for _, forbidden := range []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodPost, "/v1/app/config/changes/4/undo", map[string]any{}},
		{http.MethodPost, "/v1/app/api-keys", map[string]any{"name": "ci"}},
		{http.MethodDelete, "/v1/app/api-keys/ak_1", map[string]any{}},
		{http.MethodDelete, "/v1/app/web/webauthn/credentials/pk-1", map[string]any{}},
	} {
		rec = doReq(forbidden.method, forbidden.path, viewOnlyToken, forbidden.body)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("view-only %s %s = %d, want 403 (%s)", forbidden.method, forbidden.path, rec.Code, rec.Body.String())
		}
	}

	rec = doReq(http.MethodGet, "/v1/app/usage/summary?month=2026-12", adminToken, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/app/usage/summary = %d: %s", rec.Code, rec.Body.String())
	}
	rec = doReq(http.MethodGet, "/v1/app/usage/summary/chats/top?limit=5", adminToken, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/app/usage/summary/chats/top = %d: %s", rec.Code, rec.Body.String())
	}
	rec = doReq(http.MethodGet, "/v1/app/usage/summary/invalid/top", adminToken, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("GET /v1/app/usage/summary/invalid/top = %d, want 400", rec.Code)
	}

	ctrl.applyErr = appchannel.NewConfigUnlockRequiredError("budget proof needed", []string{"budget_limit_increase:usage.daily_budget_micros"})
	rec = doReq(http.MethodPost, "/v1/app/config/apply", adminToken, map[string]any{"base_revision": 4, "patch": map[string]any{}})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("apply unlock_required status = %d, want 403", rec.Code)
	}
	var errBody map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &errBody); err != nil {
		t.Fatalf("unmarshal unlock_required: %v", err)
	}
	errObj, ok := errBody["error"].(map[string]any)
	if !ok || errObj["code"] != "unlock_required" {
		t.Fatalf("error.code = %v, want unlock_required", errBody["error"])
	}

	ctrl.applyErr = appchannel.NewConfigFieldChangedError(6, []appchannel.ConfigFieldConflict{{Path: "models.providers.p1.api_key_ref", Sensitive: true}}, "changed")
	rec = doReq(http.MethodPost, "/v1/app/config/apply", adminToken, map[string]any{"base_revision": 4, "patch": map[string]any{}})
	if rec.Code != http.StatusConflict {
		t.Fatalf("apply field_changed status = %d, want 409", rec.Code)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &errBody); err != nil {
		t.Fatalf("unmarshal field_changed: %v", err)
	}
	errObj, ok = errBody["error"].(map[string]any)
	if !ok || errObj["code"] != "field_changed" {
		t.Fatalf("error.code = %v, want field_changed", errBody["error"])
	}

	ctrl.applyErr = nil
	rec = doReq(http.MethodPost, "/v1/app/config/changes/4/undo", adminToken, map[string]any{})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /v1/app/config/changes/4/undo = %d: %s", rec.Code, rec.Body.String())
	}
	select {
	case fr := <-sub.Frames():
		if fr.Stream != turn.HubStreamSystem || fr.Type != "settings.changed" {
			t.Fatalf("unexpected WS frame after undo: %s/%s", fr.Stream, fr.Type)
		}
	case <-time.After(time.Second):
		t.Fatal("expected settings.changed WS broadcast after undo")
	}

	rec = doReq(http.MethodPost, "/v1/app/api-keys", adminToken, map[string]any{"name": "deploy", "scopes": []string{"chat:read"}})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("create api key without proof = %d, want 403", rec.Code)
	}
	rec = doReq(http.MethodPost, "/v1/app/api-keys", adminToken, map[string]any{
		"name":         "deploy",
		"scopes":       []string{"chat:read"},
		"unlock_proof": map[string]any{"nonce": "n", "sig_format": "ed25519", "signature": "sig"},
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create api key with proof = %d: %s", rec.Code, rec.Body.String())
	}
	rec = doReq(http.MethodGet, "/v1/app/api-keys", adminToken, nil)
	if rec.Code != http.StatusOK || bytes.Contains(rec.Body.Bytes(), []byte("aura_sk_once_only_token")) {
		t.Fatalf("GET /v1/app/api-keys must not leak plaintext token: %d %s", rec.Code, rec.Body.String())
	}

	webAuthnStub.deleteErr = fault.New(configcontrol.ErrorCodeLastSignInMethod, "last sign-in method")
	rec = doReq(http.MethodDelete, "/v1/app/web/webauthn/credentials/pk-1", adminToken, map[string]any{
		"unlock_proof": map[string]any{"nonce": "n", "sig_format": "ed25519", "signature": "sig"},
	})
	if rec.Code != http.StatusConflict {
		t.Fatalf("DELETE webauthn last_signin_method = %d, want 409 (%s)", rec.Code, rec.Body.String())
	}

	trustedDev, trustedToken := registerTestWebDevice(t, devStore, appdevice.PlatformAndroid, []string{
		appdevice.CapabilityChat,
		appdevice.CapabilityNotifications,
	})
	if _, err := db.ExecContext(ctx, `UPDATE app_device SET principal_class = 'trusted' WHERE id = ?`, trustedDev.ID); err != nil {
		t.Fatalf("downgrade trusted device: %v", err)
	}
	rec = doReq(http.MethodPut, "/v1/app/device/push", trustedToken, map[string]any{
		"notification_tier": appdevice.NotificationTierAllFinished,
	})
	if rec.Code != http.StatusUnauthorized && rec.Code != http.StatusForbidden {
		t.Fatalf("non-owner PUT /v1/app/device/push = %d, want 401 or 403 (%s)", rec.Code, rec.Body.String())
	}
}
