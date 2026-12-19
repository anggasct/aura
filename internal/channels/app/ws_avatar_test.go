package appchannel_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/turn"
)

type stubAvatarService struct {
	mu       sync.Mutex
	hub      *turn.SessionHub
	profiles map[string]appchannel.AvatarSummary
}

func (s *stubAvatarService) ListPresets() ([]json.RawMessage, error) {
	return []json.RawMessage{
		json.RawMessage(`{"id":"obsidian_orb","name":"Obsidian Orb","kind":"builtin_preset"}`),
		json.RawMessage(`{"id":"cyan_prism","name":"Cyan Prism","kind":"builtin_preset"}`),
	}, nil
}

func (s *stubAvatarService) ListProfiles(_ context.Context, _ string) ([]json.RawMessage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]json.RawMessage, 0, len(s.profiles))
	for agentID, sum := range s.profiles {
		raw, err := json.Marshal(map[string]any{
			"agent_id":      agentID,
			"preset_id":     sum.PresetID,
			"display_scope": sum.DisplayScope,
			"accent_token":  sum.AccentToken,
			"version":       sum.Version,
		})
		if err != nil {
			return nil, err
		}
		out = append(out, raw)
	}
	return out, nil
}

func (s *stubAvatarService) SummariesByAgent(_ context.Context, _ string) (map[string]appchannel.AvatarSummary, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]appchannel.AvatarSummary, len(s.profiles))
	for k, v := range s.profiles {
		out[k] = v
	}
	return out, nil
}

func (s *stubAvatarService) SetProfile(_ context.Context, ownerID, agentID string, req *appchannel.AvatarSetInput) (json.RawMessage, error) {
	if req.LikenessClass != nil && *req.LikenessClass == "real_person" && (req.ConsentID == nil || *req.ConsentID == "") {
		return nil, fault.New(appchannel.ErrorCode("avatar_likeness_consent_required"), "active consent required")
	}
	s.mu.Lock()
	cur := s.profiles[agentID]
	if cur.PresetID == "" {
		cur = appchannel.AvatarSummary{PresetID: "obsidian_orb", DisplayScope: "talk_and_home", AccentToken: "electric_cyan"}
	}
	if req.PresetID != nil {
		cur.PresetID = *req.PresetID
	}
	if req.DisplayScope != nil {
		cur.DisplayScope = *req.DisplayScope
	}
	if req.AccentToken != nil {
		cur.AccentToken = *req.AccentToken
	}
	cur.Version++
	s.profiles[agentID] = cur
	s.mu.Unlock()

	raw, err := json.Marshal(map[string]any{
		"agent_id":      agentID,
		"preset_id":     cur.PresetID,
		"display_scope": cur.DisplayScope,
		"accent_token":  cur.AccentToken,
		"version":       cur.Version,
	})
	if err != nil {
		return nil, err
	}
	if s.hub != nil {
		payload, pErr := json.Marshal(map[string]any{"profile": json.RawMessage(raw)})
		if pErr != nil {
			return nil, pErr
		}
		s.hub.Publish(ownerID, &turn.HubFrame{
			Stream:  turn.HubStreamActivity,
			Type:    "avatar.profile.updated",
			Payload: payload,
		})
	}
	return raw, nil
}

func (s *stubAvatarService) StylizeImage(_ context.Context, _, agentID string, req *appchannel.AvatarStylizeInput) (json.RawMessage, error) {
	if req.ContainsRealPerson && strings.TrimSpace(req.ConsentID) == "" {
		return nil, fault.New(appchannel.ErrorCode("avatar_likeness_consent_required"), "active consent required")
	}
	return json.Marshal(map[string]any{
		"agent_id":  agentID,
		"preset_id": "custom_stylized",
		"version":   2,
	})
}

func (s *stubAvatarService) IssueConsentChallenge(_, deviceID string) (json.RawMessage, error) {
	return json.Marshal(map[string]any{
		"device_id":  deviceID,
		"nonce":      strings.Repeat("a", 48),
		"expires_at": "2026-12-19T20:01:00Z",
	})
}

func (s *stubAvatarService) RecordConsent(_ context.Context, _ string, req *appchannel.AvatarConsentInput) (json.RawMessage, error) {
	if !req.BiometricVerified || strings.TrimSpace(req.ChallengeNonce) == "" {
		return nil, fault.New(appchannel.ErrorCode("avatar_likeness_consent_required"), "biometric challenge required")
	}
	return json.Marshal(map[string]any{
		"id":                 "avc_123",
		"subject_type":       req.SubjectType,
		"biometric_verified": true,
	})
}

func (s *stubAvatarService) RevokeConsent(_ context.Context, _, consentID string) (appchannel.AvatarRevokeResult, error) {
	return appchannel.AvatarRevokeResult{
		Consent:       json.RawMessage(`{"id":"` + consentID + `","revoked_at":"2026-12-19T20:00:00Z"}`),
		ResetAgentIDs: []string{"main"},
	}, nil
}

func TestAppAvatarEndpointsAndPersonaHydration(t *testing.T) {
	t.Parallel()
	rig := newTestRigWithPersonas(t, stubPersonaLookup{
		defaultID: "main",
		personas: []appchannel.PersonaSummary{
			{ID: "main", Name: "Aura", IsDefault: true},
		},
	})
	avatarStub := &stubAvatarService{
		hub: rig.hub,
		profiles: map[string]appchannel.AvatarSummary{
			"main": {
				PresetID:     "cyan_prism",
				DisplayScope: "talk_and_home",
				AccentToken:  "electric_cyan",
				Version:      3,
			},
		},
	}

	cfg := appchannel.Default()
	cfg.Enabled = true
	h, err := appchannel.NewHandler(&appchannel.HandlerOptions{
		Config:   &cfg,
		Identity: rig.identity,
		Store:    rig.store,
		Personas: stubPersonaLookup{
			defaultID: "main",
			personas: []appchannel.PersonaSummary{
				{ID: "main", Name: "Aura", IsDefault: true},
			},
		},
		Hub:    rig.hub,
		Avatar: avatarStub,
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)

	_, cred, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat, appdevice.CapabilityConfigAdmin})
	client := srv.Client()

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/v1/app/personas", http.NoBody)
	if err != nil {
		t.Fatalf("NewRequest personas: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+cred)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("GET personas: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET personas status=%d body=%s", resp.StatusCode, string(body))
	}
	var personasResp struct {
		Personas []appchannel.PersonaSummary `json:"personas"`
	}
	if err := json.Unmarshal(body, &personasResp); err != nil {
		t.Fatalf("unmarshal personas: %v", err)
	}
	if len(personasResp.Personas) != 1 || personasResp.Personas[0].Avatar == nil || personasResp.Personas[0].Avatar.PresetID != "cyan_prism" {
		t.Fatalf("expected hydrated avatar summary on persona, got %+v", personasResp.Personas)
	}

	presetsReq, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/v1/app/avatars/presets", http.NoBody)
	presetsReq.Header.Set("Authorization", "Bearer "+cred)
	presetsResp, err := client.Do(presetsReq)
	if err != nil {
		t.Fatalf("GET presets: %v", err)
	}
	_ = presetsResp.Body.Close()
	if presetsResp.StatusCode != http.StatusOK {
		t.Fatalf("GET presets status=%d, want 200", presetsResp.StatusCode)
	}

	denyReq, _ := http.NewRequestWithContext(t.Context(), http.MethodPut, srv.URL+"/v1/app/avatars/profiles/main", strings.NewReader(`{"likeness_class":"real_person"}`))
	denyReq.Header.Set("Authorization", "Bearer "+cred)
	denyReq.Header.Set("Content-Type", "application/json")
	denyResp, err := client.Do(denyReq)
	if err != nil {
		t.Fatalf("PUT real_person without consent: %v", err)
	}
	_ = denyResp.Body.Close()
	if denyResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for real_person without consent, got %d", denyResp.StatusCode)
	}

	stylizeBody := `{"image_b64":"` + base64.StdEncoding.EncodeToString([]byte("png-stub")) + `","contains_real_person":true}`
	stylizeReq, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/v1/app/avatars/profiles/main/stylize-image", bytes.NewBufferString(stylizeBody))
	stylizeReq.Header.Set("Authorization", "Bearer "+cred)
	stylizeReq.Header.Set("Content-Type", "application/json")
	stylizeResp, err := client.Do(stylizeReq)
	if err != nil {
		t.Fatalf("POST stylize-image: %v", err)
	}
	_ = stylizeResp.Body.Close()
	if stylizeResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for unconsented stylize-image, got %d", stylizeResp.StatusCode)
	}

	challengeReq, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/v1/app/avatars/consents/challenge", http.NoBody)
	challengeReq.Header.Set("Authorization", "Bearer "+cred)
	challengeResp, err := client.Do(challengeReq)
	if err != nil {
		t.Fatalf("POST consents/challenge: %v", err)
	}
	_ = challengeResp.Body.Close()
	if challengeResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for consent challenge, got %d", challengeResp.StatusCode)
	}

	badMultipartReq, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/v1/app/avatars/profiles/main/stylize-image", strings.NewReader("not-a-multipart-body"))
	badMultipartReq.Header.Set("Authorization", "Bearer "+cred)
	badMultipartReq.Header.Set("Content-Type", "multipart/form-data; boundary=abc")
	badMultipartResp, err := client.Do(badMultipartReq)
	if err != nil {
		t.Fatalf("POST bad multipart: %v", err)
	}
	_ = badMultipartResp.Body.Close()
	if badMultipartResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for malformed multipart, got %d", badMultipartResp.StatusCode)
	}

	consentReq, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/v1/app/avatars/consents", strings.NewReader(`{"subject_type":"self_owner","subject_label":"Me","challenge_nonce":"`+strings.Repeat("a", 48)+`","signed_at":"2026-12-19T20:00:00Z","biometric_verified":true}`))
	consentReq.Header.Set("Authorization", "Bearer "+cred)
	consentReq.Header.Set("Content-Type", "application/json")
	consentResp, err := client.Do(consentReq)
	if err != nil {
		t.Fatalf("POST consents: %v", err)
	}
	_ = consentResp.Body.Close()
	if consentResp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 for valid consent, got %d", consentResp.StatusCode)
	}

	revokeReq, _ := http.NewRequestWithContext(t.Context(), http.MethodDelete, srv.URL+"/v1/app/avatars/consents/avc_123", http.NoBody)
	revokeReq.Header.Set("Authorization", "Bearer "+cred)
	revokeResp, err := client.Do(revokeReq)
	if err != nil {
		t.Fatalf("DELETE consents: %v", err)
	}
	_ = revokeResp.Body.Close()
	if revokeResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for revoke consent, got %d", revokeResp.StatusCode)
	}
}
