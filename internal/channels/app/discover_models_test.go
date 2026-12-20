package appchannel_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/appdevice"
)

func TestDiscoverModelsAuthCapabilityHeadersAndWebCSRF(t *testing.T) {
	const httpsOrigin = "https://aura.example"
	_, devStore, identity := openWebAdminTestDB(t)
	_, chatCred := registerTestWebDevice(t, devStore, appdevice.PlatformIOS, []string{
		appdevice.CapabilityChat,
	})
	_, webAdminCred := registerTestWebDevice(t, devStore, appdevice.PlatformWeb, []string{
		appdevice.CapabilityChat,
		appdevice.CapabilityConfigAdmin,
	})

	ctrl := &testConfigControl{
		discoverResp: &appchannel.DiscoverModelsResponse{
			OK: true,
			Models: []appchannel.DiscoveredModel{
				{ID: "claude-sonnet-4-5", DisplayName: "Claude Sonnet 4.5", ContextTokens: 200000},
			},
			LatencyMS: 25,
			Status:    200,
		},
	}

	cfg := appchannel.Default()
	cfg.Enabled = true
	cfg.PublicBaseURL = httpsOrigin
	h, err := appchannel.NewHandler(&appchannel.HandlerOptions{
		Config:        &cfg,
		Identity:      identity,
		Store:         devStore,
		ConfigControl: ctrl,
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	reqChat := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/app/config/discover-models", bytes.NewBufferString(`{"provider":"anthropic"}`))
	reqChat.Header.Set("Authorization", "Bearer "+chatCred)
	recChat := httptest.NewRecorder()
	h.ServeHTTP(recChat, reqChat)
	if recChat.Code != http.StatusForbidden {
		t.Fatalf("chat-only device POST /v1/app/config/discover-models = %d, want 403", recChat.Code)
	}

	reqAdmin := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/app/config/discover-models", bytes.NewBufferString(`{"provider":"anthropic"}`))
	reqAdmin.Header.Set("Authorization", "Bearer "+webAdminCred)
	recAdmin := httptest.NewRecorder()
	h.ServeHTTP(recAdmin, reqAdmin)
	if recAdmin.Code != http.StatusOK {
		t.Fatalf("admin bearer POST /v1/app/config/discover-models = %d, want 200 (body=%s)", recAdmin.Code, recAdmin.Body.String())
	}
	if got := recAdmin.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
	if got := recAdmin.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q, want nosniff", got)
	}
	var gotResp appchannel.DiscoverModelsResponse
	if err := json.Unmarshal(recAdmin.Body.Bytes(), &gotResp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if !gotResp.OK || len(gotResp.Models) != 1 || gotResp.Models[0].ID != "claude-sonnet-4-5" {
		t.Fatalf("unexpected response: %+v", gotResp)
	}

	exchReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/app/web/session", http.NoBody)
	exchReq.Header.Set("Authorization", "Bearer "+webAdminCred)
	exchReq.Header.Set("Origin", httpsOrigin)
	exchRec := httptest.NewRecorder()
	h.ServeHTTP(exchRec, exchReq)
	if exchRec.Code != http.StatusOK {
		t.Fatalf("POST /v1/app/web/session = %d body=%s", exchRec.Code, exchRec.Body.String())
	}
	var sessPayload struct {
		CSRFToken string `json:"csrf_token"`
	}
	if err := json.Unmarshal(exchRec.Body.Bytes(), &sessPayload); err != nil {
		t.Fatalf("decode session payload: %v", err)
	}
	cookies := exchRec.Result().Cookies()
	if len(cookies) == 0 || sessPayload.CSRFToken == "" {
		t.Fatalf("expected cookie + csrf token, got cookies=%d csrf=%q", len(cookies), sessPayload.CSRFToken)
	}

	reqBadOrigin := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/app/config/discover-models", bytes.NewBufferString(`{"provider":"openai"}`))
	reqBadOrigin.AddCookie(cookies[0])
	reqBadOrigin.Header.Set("Origin", "https://evil.example")
	reqBadOrigin.Header.Set("X-Aura-CSRF", sessPayload.CSRFToken)
	recBadOrigin := httptest.NewRecorder()
	h.ServeHTTP(recBadOrigin, reqBadOrigin)
	if recBadOrigin.Code != http.StatusForbidden {
		t.Fatalf("bad origin cookie POST = %d, want 403", recBadOrigin.Code)
	}

	reqNoCSRF := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/app/config/discover-models", bytes.NewBufferString(`{"provider":"openai"}`))
	reqNoCSRF.AddCookie(cookies[0])
	reqNoCSRF.Header.Set("Origin", httpsOrigin)
	recNoCSRF := httptest.NewRecorder()
	h.ServeHTTP(recNoCSRF, reqNoCSRF)
	if recNoCSRF.Code != http.StatusForbidden {
		t.Fatalf("missing CSRF cookie POST = %d, want 403", recNoCSRF.Code)
	}

	reqValidCookie := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/app/config/discover-models", bytes.NewBufferString(`{"provider":"openai"}`))
	reqValidCookie.AddCookie(cookies[0])
	reqValidCookie.Header.Set("Origin", httpsOrigin)
	reqValidCookie.Header.Set("X-Aura-CSRF", sessPayload.CSRFToken)
	recValidCookie := httptest.NewRecorder()
	h.ServeHTTP(recValidCookie, reqValidCookie)
	if recValidCookie.Code != http.StatusOK {
		t.Fatalf("valid cookie+CSRF POST = %d, want 200 (body=%s)", recValidCookie.Code, recValidCookie.Body.String())
	}
}
