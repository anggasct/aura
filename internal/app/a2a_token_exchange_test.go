package app

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/channels/httpchat"
	"github.com/anggasct/aura/internal/modules/federation"
	"github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/delegation"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
)

type stubA2AKeyStore struct{}

func (stubA2AKeyStore) GetByID(context.Context, string) (httpchat.Key, bool, error) {
	return httpchat.Key{}, false, nil
}

type stubA2APersonaDirectory struct{}

func (stubA2APersonaDirectory) Lookup(id string) (agent.Definition, bool) {
	if id == "helper" {
		return agent.Definition{ID: "helper", Name: "Helper", Audience: agent.AudiencePublic, A2A: &agent.PersonaA2A{Expose: true}}, true
	}
	return agent.Definition{}, false
}

func (stubA2APersonaDirectory) ExposedA2APersonas() []agent.Definition {
	return []agent.Definition{{ID: "helper", Name: "Helper", Audience: agent.AudiencePublic, A2A: &agent.PersonaA2A{Expose: true}}}
}

func signAppTestPeerAssertion(t *testing.T, priv ed25519.PrivateKey, claims map[string]any) string {
	t.Helper()
	hdrBytes, err := json.Marshal(map[string]string{"alg": "EdDSA", "typ": "JWT"})
	if err != nil {
		t.Fatalf("marshal header: %v", err)
	}
	claimsBytes, err := json.Marshal(claims)
	if err != nil {
		t.Fatalf("marshal claims: %v", err)
	}
	input := base64.RawURLEncoding.EncodeToString(hdrBytes) + "." + base64.RawURLEncoding.EncodeToString(claimsBytes)
	sig := ed25519.Sign(priv, []byte(input))
	return input + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func TestA2ATokenExchangeForbiddenForQuarantinedPeerAndCalendarNotConfigured(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	now := time.Now().UTC()

	delDB := sqlitetest.OpenMigrated(t, delegation.Schema())
	fedDB := sqlitetest.OpenMigrated(t, federation.Schema())
	delStore, err := delegation.NewStore(&delegation.StoreOptions{
		DB:     delDB,
		Config: delegation.Default(),
		Clock:  func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("delegation.NewStore: %v", err)
	}
	fedStore, err := federation.NewStore(fedDB)
	if err != nil {
		t.Fatalf("federation.NewStore: %v", err)
	}
	grantSvc, err := federation.NewPeerGrantService(&federation.PeerGrantServiceOptions{
		Store:      fedStore,
		Delegation: &appFederationDelegationAdapter{store: delStore},
		Now:        func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewPeerGrantService: %v", err)
	}

	pubQ, privQ, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey(quarantined): %v", err)
	}
	if err := fedStore.CreatePeer(ctx, &federation.Peer{
		ID:              "peer_quarantined",
		OwnerID:         "owner",
		Name:            "Quarantined Peer",
		CardURL:         "https://q.example.com/.well-known/agent-card.json",
		CardDigest:      "sha256:" + strings.Repeat("a", 64),
		CardJSON:        json.RawMessage(`{"name":"Quarantined Peer"}`),
		Status:          federation.PeerStatusQuarantined,
		AllowedScopes:   []string{},
		AuthType:        federation.AuthTypeNone,
		MaxCallsPerHour: 30,
		VerifiedOrigin:  "https://q.example.com",
		PinnedPubKeyAlg: "ed25519",
		PinnedPubKeyB64: base64.StdEncoding.EncodeToString(pubQ),
		CreatedAt:       now,
		UpdatedAt:       now,
	}); err != nil {
		t.Fatalf("CreatePeer(quarantined): %v", err)
	}

	pubA, privA, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey(approved): %v", err)
	}
	if err := fedStore.CreatePeer(ctx, &federation.Peer{
		ID:              "peer_approved",
		OwnerID:         "owner",
		Name:            "Approved Peer",
		CardURL:         "https://a.example.com/.well-known/agent-card.json",
		CardDigest:      "sha256:" + strings.Repeat("b", 64),
		CardJSON:        json.RawMessage(`{"name":"Approved Peer"}`),
		Status:          federation.PeerStatusApproved,
		AllowedScopes:   []string{"a2a:calendar:freebusy"},
		AuthType:        federation.AuthTypeNone,
		MaxCallsPerHour: 60,
		VerifiedOrigin:  "https://a.example.com",
		PinnedPubKeyAlg: "ed25519",
		PinnedPubKeyB64: base64.StdEncoding.EncodeToString(pubA),
		CreatedAt:       now,
		UpdatedAt:       now,
	}); err != nil {
		t.Fatalf("CreatePeer(approved): %v", err)
	}
	grant, err := grantSvc.CreateGrant(ctx, "owner", &federation.CreatePeerGrantRequest{
		PeerID:   "peer_approved",
		Scopes:   []string{"a2a:calendar:freebusy"},
		TTLHours: 48,
	})
	if err != nil {
		t.Fatalf("CreateGrant: %v", err)
	}

	transport, err := httpchat.NewA2ATransport(&httpchat.A2ATransportOptions{
		Personas:   stubA2APersonaDirectory{},
		ScopedData: &appA2AScopedDataAdapter{},
		RPM:        200,
	})
	if err != nil {
		t.Fatalf("NewA2ATransport: %v", err)
	}
	handler, err := httpchat.NewHandler(&httpchat.Options{
		Keys:                stubA2AKeyStore{},
		Capabilities:        delStore,
		A2A:                 transport,
		A2ATokens:           &appA2ATokenExchangerAdapter{grants: grantSvc},
		MaxBodyBytes:        httpchat.DefaultMaxBodyBytes,
		RequestsPerMinute:   200,
		MaxConcurrentPerKey: 8,
		Logger:              slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	postToken := func(payload map[string]any) (int, string) {
		t.Helper()
		raw, mErr := json.Marshal(payload)
		if mErr != nil {
			t.Fatalf("marshal payload: %v", mErr)
		}
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/v1/a2a/token", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		resp, doErr := http.DefaultClient.Do(req)
		if doErr != nil {
			t.Fatalf("POST /v1/a2a/token: %v", doErr)
		}
		defer func() { _ = resp.Body.Close() }()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}

	qAssertion := signAppTestPeerAssertion(t, privQ, map[string]any{
		"iss":      "peer_quarantined",
		"aud":      federation.AssertionAudience,
		"grant_id": "apg_any",
		"jti":      "jti-q-1",
		"iat":      now.Unix(),
		"exp":      now.Add(45 * time.Second).Unix(),
	})
	st, body := postToken(map[string]any{"assertion": qAssertion})
	if st != http.StatusForbidden || !strings.Contains(body, "a2a_peer_not_approved") {
		t.Fatalf("quarantined peer token exchange = (%d, %s), want 403 a2a_peer_not_approved", st, body)
	}

	outOfScopeAssertion := signAppTestPeerAssertion(t, privA, map[string]any{
		"iss":      "peer_approved",
		"aud":      federation.AssertionAudience,
		"grant_id": grant.ID,
		"jti":      "jti-a-scope",
		"iat":      now.Unix(),
		"exp":      now.Add(45 * time.Second).Unix(),
		"scopes":   []string{"a2a:message:leave"},
	})
	st, body = postToken(map[string]any{"assertion": outOfScopeAssertion, "scopes": []string{"a2a:message:leave"}})
	if st != http.StatusForbidden || !strings.Contains(body, "scope_denied") {
		t.Fatalf("out-of-scope token exchange = (%d, %s), want 403 scope_denied", st, body)
	}

	okAssertion := signAppTestPeerAssertion(t, privA, map[string]any{
		"iss":      "peer_approved",
		"aud":      federation.AssertionAudience,
		"grant_id": grant.ID,
		"jti":      "jti-a-ok",
		"iat":      now.Unix(),
		"exp":      now.Add(45 * time.Second).Unix(),
		"scopes":   []string{"a2a:calendar:freebusy"},
	})
	st, body = postToken(map[string]any{"assertion": okAssertion, "scopes": []string{"a2a:calendar:freebusy"}})
	if st != http.StatusOK {
		t.Fatalf("approved peer token exchange = (%d, %s), want 200", st, body)
	}
	var tokResp httpchat.A2ATokenExchangeResponse
	if err := json.Unmarshal([]byte(body), &tokResp); err != nil {
		t.Fatalf("decode token response: %v", err)
	}

	rpcBody := `{"jsonrpc":"2.0","id":1,"method":"calendar/freebusy","params":{"from":"2026-08-01T00:00:00Z","to":"2026-08-02T00:00:00Z"}}`
	rpcReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/v1/a2a", strings.NewReader(rpcBody))
	rpcReq.Header.Set("Content-Type", "application/json")
	rpcReq.Header.Set("Authorization", "Bearer "+tokResp.Token)
	rpcResp, err := http.DefaultClient.Do(rpcReq)
	if err != nil {
		t.Fatalf("POST /v1/a2a calendar/freebusy: %v", err)
	}
	rpcRaw, _ := io.ReadAll(rpcResp.Body)
	_ = rpcResp.Body.Close()
	if rpcResp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(rpcRaw), "calendar_not_configured") {
		t.Fatalf("unconfigured calendar/freebusy = (%d, %s), want 503 calendar_not_configured", rpcResp.StatusCode, string(rpcRaw))
	}

	if _, err := grantSvc.RevokeGrant(ctx, "owner", grant.ID, "owner"); err != nil {
		t.Fatalf("RevokeGrant: %v", err)
	}
	revAssertion := signAppTestPeerAssertion(t, privA, map[string]any{
		"iss":      "peer_approved",
		"aud":      federation.AssertionAudience,
		"grant_id": grant.ID,
		"jti":      "jti-a-rev",
		"iat":      now.Unix(),
		"exp":      now.Add(45 * time.Second).Unix(),
	})
	st, body = postToken(map[string]any{"assertion": revAssertion})
	if st != http.StatusForbidden || !strings.Contains(body, "a2a_grant_revoked") {
		t.Fatalf("revoked grant token exchange = (%d, %s), want 403 a2a_grant_revoked", st, body)
	}
}
