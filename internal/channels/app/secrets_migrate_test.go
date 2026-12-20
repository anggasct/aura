package appchannel_test

import (
	"bytes"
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

func TestLegacySecretsHTTPRoutesErrorsAndWSBroadcast(t *testing.T) {
	rig := newTestRig(t)
	ctrl := &testConfigControl{
		legacyResp: &appchannel.LegacySecretsResponse{
			Count: 1,
			Items: []appchannel.LegacyFileSecretItem{
				{
					SourceID:           "leg_0123456789abcdef",
					DisplayPath:        ".../secrets/router9-api-key",
					Basename:           "router9-api-key",
					ConfigPaths:        []string{"models.providers.router9.api_key_ref"},
					SuggestedVaultName: "router9_api_key",
					Status:             "ready",
					FileFingerprint:    "sha256:deadbeef",
					ContentSHA256:      "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
					SourceLayer:        "yaml",
				},
			},
		},
		migrateResp: &appchannel.SecretMigrateResponse{
			Revision:           5,
			ActiveRevision:     5,
			GlobalRevision:     5,
			ReloadedSubsystems: []string{"models"},
			Migrated: []appchannel.SecretMigrateItemResult{
				{
					SourceID:        "leg_0123456789abcdef",
					TargetVaultName: "router9_api_key",
					Fingerprint:     "sha256:deadbeef",
					MeshScope:       configcontrol.MeshScopeGlobal,
					ConfigPaths:     []string{"models.providers.router9.api_key_ref"},
					ShredGuidance: appchannel.SecretShredGuidance{
						DisplayPath: ".../secrets/router9-api-key",
						CLICmd:      "aura secrets shred-legacy --apply",
					},
				},
			},
		},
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

	_, chatCred, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat})
	reqDenied := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/app/secrets/legacy", http.NoBody)
	reqDenied.Header.Set("Authorization", "Bearer "+chatCred)
	recDenied := httptest.NewRecorder()
	h.ServeHTTP(recDenied, reqDenied)
	if recDenied.Code != http.StatusForbidden {
		t.Fatalf("chat-only GET /v1/app/secrets/legacy status = %d, want 403", recDenied.Code)
	}

	_, adminCred, _ := rig.pairDevice(t, []string{appdevice.CapabilityConfigAdmin})
	reqLegacy := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/app/secrets/legacy", http.NoBody)
	reqLegacy.Header.Set("Authorization", "Bearer "+adminCred)
	recLegacy := httptest.NewRecorder()
	h.ServeHTTP(recLegacy, reqLegacy)
	if recLegacy.Code != http.StatusOK {
		t.Fatalf("GET /v1/app/secrets/legacy status = %d, want 200 (body=%s)", recLegacy.Code, recLegacy.Body.String())
	}
	var legacyOut appchannel.LegacySecretsResponse
	if err := json.Unmarshal(recLegacy.Body.Bytes(), &legacyOut); err != nil {
		t.Fatalf("decode legacy response: %v", err)
	}
	if legacyOut.Count != 1 || legacyOut.Items[0].SourceID != "leg_0123456789abcdef" {
		t.Fatalf("legacyOut = %+v", legacyOut)
	}

	sub := rig.hub.Subscribe(t.Context(), principal.OwnerID, "", 0)
	defer sub.Close()

	reqMig := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/app/secrets/migrate", bytes.NewBufferString(`{"base_revision":4,"items":[{"source_id":"leg_0123456789abcdef","target_vault_name":"router9_api_key","mesh_scope":"global","expected_content_sha256":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}]}`))
	reqMig.Header.Set("Authorization", "Bearer "+adminCred)
	recMig := httptest.NewRecorder()
	h.ServeHTTP(recMig, reqMig)
	if recMig.Code != http.StatusOK {
		t.Fatalf("POST /v1/app/secrets/migrate status = %d, want 200 (body=%s)", recMig.Code, recMig.Body.String())
	}
	deadline := time.After(2 * time.Second)
	gotConfigUpdated := false
	for !gotConfigUpdated {
		select {
		case frame := <-sub.Frames():
			if frame.Stream == turn.HubStreamSystem && frame.Type == "config.updated" {
				gotConfigUpdated = true
			}
		case <-deadline:
			t.Fatal("timed out waiting for config.updated WS frame broadcast after POST /v1/app/secrets/migrate")
		}
	}

	errorMappingCases := []struct {
		name       string
		err        error
		wantStatus int
		wantCode   string
	}{
		{"file_secret_ref_forbidden", fault.New(configcontrol.ErrorCodeFileSecretRefForbidden, "blocked"), http.StatusBadRequest, string(configcontrol.ErrorCodeFileSecretRefForbidden)},
		{"legacy_not_found", fault.New(configcontrol.ErrorCodeLegacySecretNotFound, "missing"), http.StatusNotFound, string(configcontrol.ErrorCodeLegacySecretNotFound)},
		{"legacy_changed", fault.New(configcontrol.ErrorCodeLegacySecretChanged, "drift"), http.StatusConflict, string(configcontrol.ErrorCodeLegacySecretChanged)},
		{"unlock_required", fault.New(configcontrol.ErrorCodeUnlockRequired, "unlock"), http.StatusForbidden, string(configcontrol.ErrorCodeUnlockRequired)},
	}
	for _, tc := range errorMappingCases {
		t.Run(tc.name, func(t *testing.T) {
			ctrl.migrateErr = tc.err
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/app/secrets/migrate", bytes.NewBufferString(`{"base_revision":5,"items":[]}`))
			req.Header.Set("Authorization", "Bearer "+adminCred)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body=%s)", rec.Code, tc.wantStatus, rec.Body.String())
			}
			var body map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("decode error body: %v", err)
			}
			if errObj, _ := body["error"].(map[string]any); errObj["code"] != tc.wantCode {
				t.Fatalf("error code = %v, want %s", errObj["code"], tc.wantCode)
			}
		})
	}
	ctrl.migrateErr = nil

	ctrl.discoverErr = fault.New(configcontrol.ErrorCodeUnlockRequired, "unlock required")
	reqDisc := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/app/config/discover-models", bytes.NewBufferString(`{"base_url":"https://custom.example/v1","credential_ref":"vault://key"}`))
	reqDisc.Header.Set("Authorization", "Bearer "+adminCred)
	recDisc := httptest.NewRecorder()
	h.ServeHTTP(recDisc, reqDisc)
	if recDisc.Code != http.StatusForbidden {
		t.Fatalf("POST /v1/app/config/discover-models unlock required status = %d, want 403", recDisc.Code)
	}
}
