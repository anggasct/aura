package federation_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/federation"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
)

type stubDelegationPort struct {
	mu              sync.Mutex
	mintReqs        []federation.PeerTokenMintRequest
	revokedGrantIDs []string
	revokedPeerIDs  []string
	seq             int
}

func (p *stubDelegationPort) IssueAndMintPeerToken(_ context.Context, req *federation.PeerTokenMintRequest) (federation.PeerMintedToken, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.seq++
	p.mintReqs = append(p.mintReqs, *req)
	return federation.PeerMintedToken{
		Token:     "tok_" + req.PeerGrantID,
		JTI:       "jti_minted",
		GrantID:   "dgr_minted",
		Audience:  req.Audience,
		Scopes:    req.Scopes,
		ExpiresAt: time.Now().UTC().Add(req.TTL),
	}, nil
}

func (p *stubDelegationPort) RevokeByPeerGrant(_ context.Context, _, peerGrantID string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.revokedGrantIDs = append(p.revokedGrantIDs, peerGrantID)
	return nil
}

func (p *stubDelegationPort) RevokeByPeer(_ context.Context, _, peerID string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.revokedPeerIDs = append(p.revokedPeerIDs, peerID)
	return nil
}

func signEd25519Assertion(t *testing.T, priv ed25519.PrivateKey, claims map[string]any) string {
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

func signES256Assertion(t *testing.T, priv *ecdsa.PrivateKey, claims map[string]any) string {
	t.Helper()
	hdrBytes, err := json.Marshal(map[string]string{"alg": "ES256", "typ": "JWT"})
	if err != nil {
		t.Fatalf("marshal header: %v", err)
	}
	claimsBytes, err := json.Marshal(claims)
	if err != nil {
		t.Fatalf("marshal claims: %v", err)
	}
	input := base64.RawURLEncoding.EncodeToString(hdrBytes) + "." + base64.RawURLEncoding.EncodeToString(claimsBytes)
	digest := sha256.Sum256([]byte(input))
	r, s, err := ecdsa.Sign(rand.Reader, priv, digest[:])
	if err != nil {
		t.Fatalf("ecdsa.Sign: %v", err)
	}
	raw := make([]byte, 64)
	r.FillBytes(raw[:32])
	s.FillBytes(raw[32:])
	return input + "." + base64.RawURLEncoding.EncodeToString(raw)
}

func TestPeerGrantLifecycleEd25519AndECDSAAndRevocationCascade(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := sqlitetest.OpenMigrated(t, federation.Schema())
	store, err := federation.NewStore(db)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	edPub, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}
	ecPriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("ecdsa.GenerateKey: %v", err)
	}
	ecPubDER, err := x509.MarshalPKIXPublicKey(&ecPriv.PublicKey)
	if err != nil {
		t.Fatalf("MarshalPKIXPublicKey: %v", err)
	}

	cardSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"name":"Partner Agent","url":"` + "http://" + r.Host + `"}`))
	}))
	t.Cleanup(cardSrv.Close)

	now := time.Date(2026, 8, 1, 12, 0, 0, 0, time.UTC)
	delPort := &stubDelegationPort{}
	svc, err := federation.NewPeerGrantService(&federation.PeerGrantServiceOptions{
		Store:      store,
		Delegation: delPort,
		Now:        func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewPeerGrantService: %v", err)
	}

	edPeer := federation.Peer{
		ID:              "peer_ed",
		OwnerID:         "owner",
		Name:            "Research Partner",
		CardURL:         cardSrv.URL + "/.well-known/agent-card.json",
		CardDigest:      "sha256:" + strings.Repeat("a", 64),
		CardJSON:        json.RawMessage(`{"name":"Research Partner"}`),
		Status:          federation.PeerStatusApproved,
		AllowedScopes:   []string{"a2a:project:read:proj_alpha"},
		AuthType:        federation.AuthTypeNone,
		MaxCallsPerHour: 30,
		VerifiedOrigin:  cardSrv.URL,
		PinnedPubKeyAlg: "ed25519",
		PinnedPubKeyB64: base64.StdEncoding.EncodeToString(edPub),
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if err := store.CreatePeer(ctx, &edPeer); err != nil {
		t.Fatalf("CreatePeer(ed): %v", err)
	}

	ecPeer := edPeer
	ecPeer.ID = "peer_ec"
	ecPeer.Name = "Calendar Partner"
	ecPeer.PinnedPubKeyAlg = "ecdsa_p256"
	ecPeer.PinnedPubKeyB64 = base64.StdEncoding.EncodeToString(ecPubDER)
	if err := store.CreatePeer(ctx, &ecPeer); err != nil {
		t.Fatalf("CreatePeer(ec): %v", err)
	}

	if _, err := svc.CreateGrant(ctx, "owner", &federation.CreatePeerGrantRequest{
		PeerID:   edPeer.ID,
		Scopes:   []string{"a2a:project:read:*"},
		TTLHours: 48,
	}); err == nil {
		t.Fatal("wildcard scope should be rejected")
	}

	if _, err := svc.CreateGrant(ctx, "owner", &federation.CreatePeerGrantRequest{
		PeerID:   edPeer.ID,
		Scopes:   []string{"a2a:project:read:proj_alpha"},
		TTLHours: 12,
	}); err == nil {
		t.Fatal("TTL < 24h should be rejected")
	}

	if _, err := svc.CreateGrant(ctx, "owner", &federation.CreatePeerGrantRequest{
		PeerID:   edPeer.ID,
		Scopes:   []string{"a2a:project:read:proj_alpha"},
		TTLHours: 31 * 24,
	}); err == nil {
		t.Fatal("TTL > 30d should be rejected")
	}

	edGrant, err := svc.CreateGrant(ctx, "owner", &federation.CreatePeerGrantRequest{
		PeerID:   edPeer.ID,
		Scopes:   []string{"a2a:project:read:proj_alpha", "a2a:message:leave"},
		TTLHours: 72,
	})
	if err != nil {
		t.Fatalf("CreateGrant(ed): %v", err)
	}
	if edGrant.Depth != 0 || !strings.Contains(edGrant.Sentence, "Research Partner") {
		t.Fatalf("edGrant = %+v, want depth=0 and rendered sentence", edGrant)
	}

	ecGrant, err := svc.CreateGrant(ctx, "owner", &federation.CreatePeerGrantRequest{
		PeerID:   ecPeer.ID,
		Scopes:   []string{"a2a:calendar:freebusy", "a2a:view:read:view_1"},
		TTLHours: 48,
	})
	if err != nil {
		t.Fatalf("CreateGrant(ec): %v", err)
	}

	edAssertion := signEd25519Assertion(t, edPriv, map[string]any{
		"iss":      edPeer.ID,
		"aud":      federation.AssertionAudience,
		"grant_id": edGrant.ID,
		"jti":      "jti-ed-1",
		"iat":      now.Unix(),
		"exp":      now.Add(45 * time.Second).Unix(),
		"scopes":   []string{"a2a:project:read:proj_alpha"},
	})
	minted, err := svc.ExchangePeerAssertion(ctx, &federation.PeerTokenExchangeRequest{
		Assertion:  edAssertion,
		TTLSeconds: 3600,
	})
	if err != nil {
		t.Fatalf("ExchangePeerAssertion(ed): %v", err)
	}
	if len(minted.Scopes) != 1 || minted.Scopes[0] != "a2a:project:read:proj_alpha" {
		t.Fatalf("minted scopes = %v, want narrowed scope", minted.Scopes)
	}
	if delPort.mintReqs[0].TTL > federation.MaxExchangedTokenTTL {
		t.Fatalf("minted TTL = %v, want <= %v", delPort.mintReqs[0].TTL, federation.MaxExchangedTokenTTL)
	}

	if _, replayErr := svc.ExchangePeerAssertion(ctx, &federation.PeerTokenExchangeRequest{
		Assertion: edAssertion,
	}); !fault.HasCode(replayErr, federation.ErrorCodeAssertionInvalid) {
		t.Fatalf("replayed assertion = %v, want %s", replayErr, federation.ErrorCodeAssertionInvalid)
	}

	tooLongAssertion := signEd25519Assertion(t, edPriv, map[string]any{
		"iss":      edPeer.ID,
		"aud":      federation.AssertionAudience,
		"grant_id": edGrant.ID,
		"jti":      "jti-ed-2",
		"iat":      now.Unix(),
		"exp":      now.Add(120 * time.Second).Unix(),
	})
	if _, err := svc.ExchangePeerAssertion(ctx, &federation.PeerTokenExchangeRequest{
		Assertion: tooLongAssertion,
	}); !fault.HasCode(err, federation.ErrorCodeAssertionInvalid) {
		t.Fatalf("assertion > 60s = %v, want %s", err, federation.ErrorCodeAssertionInvalid)
	}

	ecAssertion := signES256Assertion(t, ecPriv, map[string]any{
		"iss":      ecPeer.ID,
		"aud":      federation.AssertionAudience,
		"grant_id": ecGrant.ID,
		"jti":      "jti-ec-1",
		"iat":      now.Unix(),
		"exp":      now.Add(30 * time.Second).Unix(),
	})
	if _, err := svc.ExchangePeerAssertion(ctx, &federation.PeerTokenExchangeRequest{
		Assertion: ecAssertion,
	}); err != nil {
		t.Fatalf("ExchangePeerAssertion(ec): %v", err)
	}

	if _, err := svc.RevokeGrant(ctx, "owner", edGrant.ID, "owner"); err != nil {
		t.Fatalf("RevokeGrant: %v", err)
	}
	if len(delPort.revokedGrantIDs) != 1 || delPort.revokedGrantIDs[0] != edGrant.ID {
		t.Fatalf("revokedGrantIDs = %v, want [%s]", delPort.revokedGrantIDs, edGrant.ID)
	}

	afterRevokeAssertion := signEd25519Assertion(t, edPriv, map[string]any{
		"iss":      edPeer.ID,
		"aud":      federation.AssertionAudience,
		"grant_id": edGrant.ID,
		"jti":      "jti-ed-3",
		"iat":      now.Unix(),
		"exp":      now.Add(30 * time.Second).Unix(),
	})
	if _, err := svc.ExchangePeerAssertion(ctx, &federation.PeerTokenExchangeRequest{
		Assertion: afterRevokeAssertion,
	}); !fault.HasCode(err, federation.ErrorCodeGrantRevoked) {
		t.Fatalf("exchanging assertion against revoked grant = %v, want %s", err, federation.ErrorCodeGrantRevoked)
	}

	if ecGrant.VerifiedOrigin != ecPeer.VerifiedOrigin ||
		ecGrant.PinnedPubKeyAlg != ecPeer.PinnedPubKeyAlg ||
		ecGrant.PinnedPubKeyB64 != ecPeer.PinnedPubKeyB64 {
		t.Fatalf("grant did not pin peer origin/key: grant=%+v peer=%+v", ecGrant, ecPeer)
	}
	if _, err := db.ExecContext(ctx, `UPDATE a2a_peer SET verified_origin = 'https://evil.example' WHERE id = ?`, ecPeer.ID); err != nil {
		t.Fatalf("tamper peer origin: %v", err)
	}
	ecMismatchAssertion := signES256Assertion(t, ecPriv, map[string]any{
		"iss":      ecPeer.ID,
		"aud":      federation.AssertionAudience,
		"grant_id": ecGrant.ID,
		"jti":      "jti-ec-2",
		"iat":      now.Unix(),
		"exp":      now.Add(30 * time.Second).Unix(),
	})
	if _, err := svc.ExchangePeerAssertion(ctx, &federation.PeerTokenExchangeRequest{
		Assertion: ecMismatchAssertion,
	}); !fault.HasCode(err, federation.ErrorCodeAssertionInvalid) {
		t.Fatalf("exchanging assertion after peer origin change = %v, want %s", err, federation.ErrorCodeAssertionInvalid)
	}

	if _, err := svc.RevokePeer(ctx, "owner", ecPeer.ID, "owner"); err != nil {
		t.Fatalf("RevokePeer: %v", err)
	}
	if len(delPort.revokedPeerIDs) != 1 || delPort.revokedPeerIDs[0] != ecPeer.ID {
		t.Fatalf("revokedPeerIDs = %v, want [%s]", delPort.revokedPeerIDs, ecPeer.ID)
	}
}
