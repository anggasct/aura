package federation

import (
	"context"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/anggasct/aura/internal/platform/fault"
)

const (
	ScopeProjectReadPrefix = "a2a:project:read:"
	ScopeViewReadPrefix    = "a2a:view:read:"
	ScopeCalendarFreeBusy  = "a2a:calendar:freebusy"
	ScopeMessageLeave      = "a2a:message:leave"

	MinPeerGrantTTL      = 24 * time.Hour
	MaxPeerGrantTTL      = 30 * 24 * time.Hour
	MaxExchangedTokenTTL = 15 * time.Minute
	MaxAssertionLifetime = 60 * time.Second
	MaxAssertionSkew     = 30 * time.Second
	maxTrackedJTIs       = 4096

	PeerTokenAudience = "/v1/a2a"
	AssertionAudience = "/v1/a2a/token"
)

type PeerTokenMintRequest struct {
	OwnerID     string
	PeerID      string
	PeerGrantID string
	Audience    string
	Scopes      []string
	TTL         time.Duration
	MaxUses     int
}

type PeerMintedToken struct {
	Token     string    `json:"token"`
	JTI       string    `json:"jti"`
	GrantID   string    `json:"grant_id"`
	Audience  string    `json:"audience"`
	Scopes    []string  `json:"scopes"`
	ExpiresAt time.Time `json:"expires_at"`
}

type DelegationPort interface {
	IssueAndMintPeerToken(ctx context.Context, req *PeerTokenMintRequest) (PeerMintedToken, error)
	RevokeByPeerGrant(ctx context.Context, ownerID, peerGrantID string) error
	RevokeByPeer(ctx context.Context, ownerID, peerID string) error
}

type PeerGrantServiceOptions struct {
	Store      *Store
	Client     *Client
	Delegation DelegationPort
	OnChange   func(ctx context.Context)
	Now        func() time.Time
}

type PeerGrantService struct {
	store      *Store
	client     *Client
	delegation DelegationPort
	onChange   func(ctx context.Context)
	now        func() time.Time

	jtiMu    sync.Mutex
	usedJTIs map[string]time.Time
}

func NewPeerGrantService(opts *PeerGrantServiceOptions) (*PeerGrantService, error) {
	if opts == nil || opts.Store == nil {
		return nil, errInvalidArgument("peer grant service requires a store")
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	return &PeerGrantService{
		store:      opts.Store,
		client:     opts.Client,
		delegation: opts.Delegation,
		onChange:   opts.OnChange,
		now:        nowFn,
		usedJTIs:   make(map[string]time.Time),
	}, nil
}

func ValidatePeerGrantScope(scope string) error {
	s := strings.TrimSpace(scope)
	if s == "" || len(s) > 160 || strings.Contains(s, "*") {
		return errInvalidArgument("invalid peer grant scope")
	}
	for _, r := range s {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return errInvalidArgument("peer grant scope contains whitespace or control characters")
		}
	}
	switch {
	case s == ScopeCalendarFreeBusy || s == ScopeMessageLeave:
		return nil
	case strings.HasPrefix(s, ScopeProjectReadPrefix):
		id := strings.TrimPrefix(s, ScopeProjectReadPrefix)
		if id == "" || strings.ContainsAny(id, ":/") {
			return errInvalidArgument("a2a:project:read scope requires a concrete project id")
		}
		return nil
	case strings.HasPrefix(s, ScopeViewReadPrefix):
		id := strings.TrimPrefix(s, ScopeViewReadPrefix)
		if id == "" || strings.ContainsAny(id, ":/") {
			return errInvalidArgument("a2a:view:read scope requires a concrete view id")
		}
		return nil
	default:
		return fault.New(ErrorCodeScopeDenied, fmt.Sprintf("scope %q is not an allowed external agent grant scope", s))
	}
}

func NormalizePeerGrantScopes(scopes []string) ([]string, error) {
	if len(scopes) == 0 {
		return nil, errInvalidArgument("at least one external agent scope is required")
	}
	seen := make(map[string]struct{}, len(scopes))
	out := make([]string, 0, len(scopes))
	for _, raw := range scopes {
		s := strings.TrimSpace(raw)
		if err := ValidatePeerGrantScope(s); err != nil {
			return nil, err
		}
		if _, dup := seen[s]; !dup {
			seen[s] = struct{}{}
			out = append(out, s)
		}
	}
	slices.Sort(out)
	return out, nil
}

func RenderPeerGrantSentence(peerName string, scopes []string, expiresAt time.Time) string {
	name := strings.TrimSpace(peerName)
	if name == "" {
		name = "This external agent"
	}
	parts := make([]string, 0, len(scopes))
	for _, s := range scopes {
		switch {
		case s == ScopeCalendarFreeBusy:
			parts = append(parts, "check your free/busy calendar windows")
		case s == ScopeMessageLeave:
			parts = append(parts, "leave messages in your Inbox")
		case strings.HasPrefix(s, ScopeProjectReadPrefix):
			parts = append(parts, "read project "+strings.TrimPrefix(s, ScopeProjectReadPrefix))
		case strings.HasPrefix(s, ScopeViewReadPrefix):
			parts = append(parts, "read view "+strings.TrimPrefix(s, ScopeViewReadPrefix))
		}
	}
	if len(parts) == 0 {
		parts = append(parts, "access scoped items")
	}
	return fmt.Sprintf("%s can %s until %s (cannot pass access on).", name, strings.Join(parts, ", "), expiresAt.UTC().Format("2006-01-02"))
}

func ValidatePeerPublicKey(alg, pubB64 string) error {
	alg = strings.ToLower(strings.TrimSpace(alg))
	pubB64 = strings.TrimSpace(pubB64)
	if alg == "" && pubB64 == "" {
		return nil
	}
	raw, err := decodeBase64Flexible(pubB64)
	if err != nil {
		return errInvalidArgument("pinned_pubkey_b64 must be valid base64")
	}
	switch alg {
	case "ed25519":
		if len(raw) != ed25519.PublicKeySize {
			return errInvalidArgument("ed25519 public key must be 32 bytes")
		}
		return nil
	case "ecdsa_p256":
		if _, err := parsePeerECDSAP256PublicKey(raw); err != nil {
			return err
		}
		return nil
	default:
		return errInvalidArgument("pinned_pubkey_alg must be ed25519 or ecdsa_p256")
	}
}

func (s *PeerGrantService) notifyChange(ctx context.Context) {
	if s != nil && s.onChange != nil {
		s.onChange(ctx)
	}
}

type AddPeerRequest struct {
	Name            string `json:"name"`
	CardURL         string `json:"card_url"`
	PinnedPubKeyAlg string `json:"pinned_pubkey_alg,omitempty"`
	PinnedPubKeyB64 string `json:"pinned_pubkey_b64,omitempty"`
}

func (s *PeerGrantService) AddPeer(ctx context.Context, ownerID string, req *AddPeerRequest) (Peer, error) {
	if req == nil || strings.TrimSpace(req.Name) == "" || strings.TrimSpace(req.CardURL) == "" {
		return Peer{}, errInvalidArgument("name and card_url are required")
	}
	if s.client == nil {
		return Peer{}, errInvalidArgument("federation client is not configured")
	}
	card, rawCard, digest, err := s.client.FetchCard(ctx, strings.TrimSpace(req.CardURL))
	if err != nil {
		return Peer{}, err
	}
	alg, pubB64 := card.PinnedPublicKey()
	if strings.TrimSpace(req.PinnedPubKeyAlg) != "" || strings.TrimSpace(req.PinnedPubKeyB64) != "" {
		alg = strings.ToLower(strings.TrimSpace(req.PinnedPubKeyAlg))
		pubB64 = strings.TrimSpace(req.PinnedPubKeyB64)
	}
	if err := ValidatePeerPublicKey(alg, pubB64); err != nil {
		return Peer{}, err
	}
	now := s.now().UTC()
	peer := Peer{
		ID:              "peer_" + strings.ToLower(rand.Text()),
		OwnerID:         ownerID,
		Name:            strings.TrimSpace(req.Name),
		CardURL:         strings.TrimSpace(req.CardURL),
		CardDigest:      digest,
		CardJSON:        rawCard,
		Status:          PeerStatusQuarantined,
		AllowedScopes:   []string{},
		AuthType:        AuthTypeNone,
		MaxCallsPerHour: 30,
		VerifiedOrigin:  ExtractVerifiedOrigin(req.CardURL),
		PinnedPubKeyAlg: alg,
		PinnedPubKeyB64: pubB64,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if err := s.store.CreatePeer(ctx, &peer); err != nil {
		return Peer{}, err
	}
	s.notifyChange(ctx)
	return peer, nil
}

type CreatePeerGrantRequest struct {
	PeerID   string        `json:"peer_id"`
	Scopes   []string      `json:"scopes"`
	TTL      time.Duration `json:"ttl"`
	TTLHours int           `json:"ttl_hours,omitempty"`
}

func (s *PeerGrantService) CreateGrant(ctx context.Context, ownerID string, req *CreatePeerGrantRequest) (PeerGrant, error) {
	if req == nil || strings.TrimSpace(req.PeerID) == "" {
		return PeerGrant{}, errInvalidArgument("peer_id is required")
	}
	scopes, err := NormalizePeerGrantScopes(req.Scopes)
	if err != nil {
		return PeerGrant{}, err
	}
	ttl := req.TTL
	if ttl <= 0 && req.TTLHours > 0 {
		ttl = time.Duration(req.TTLHours) * time.Hour
	}
	if ttl < MinPeerGrantTTL || ttl > MaxPeerGrantTTL {
		return PeerGrant{}, errInvalidArgument("grant duration must be between 24 hours and 30 days")
	}
	peer, err := s.store.GetPeerByID(ctx, strings.TrimSpace(req.PeerID))
	if err != nil {
		return PeerGrant{}, err
	}
	if peer.OwnerID != ownerID {
		return PeerGrant{}, fault.New(ErrorCodeNotFound, "a2a peer not found")
	}
	if peer.Status == PeerStatusRevoked {
		return PeerGrant{}, fault.New(ErrorCodePeerNotApproved, "revoked peer cannot receive new grants")
	}
	if strings.TrimSpace(peer.VerifiedOrigin) == "" || strings.TrimSpace(peer.PinnedPubKeyAlg) == "" || strings.TrimSpace(peer.PinnedPubKeyB64) == "" {
		return PeerGrant{}, errInvalidArgument("peer must have verified_origin and pinned public key before granting rights")
	}
	now := s.now().UTC()
	if peer.Status == PeerStatusQuarantined {
		if err := s.store.ApprovePeer(ctx, peer.ID, scopes, now); err != nil {
			return PeerGrant{}, err
		}
	}
	expiresAt := now.Add(ttl)
	grant := PeerGrant{
		ID:              "apg_" + strings.ToLower(rand.Text()),
		OwnerID:         ownerID,
		PeerID:          peer.ID,
		VerifiedOrigin:  peer.VerifiedOrigin,
		PinnedPubKeyAlg: peer.PinnedPubKeyAlg,
		PinnedPubKeyB64: peer.PinnedPubKeyB64,
		Scopes:          scopes,
		Sentence:        RenderPeerGrantSentence(peer.Name, scopes, expiresAt),
		Depth:           0,
		ExpiresAt:       expiresAt,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if err := s.store.CreatePeerGrant(ctx, &grant); err != nil {
		return PeerGrant{}, err
	}
	s.notifyChange(ctx)
	return grant, nil
}

func (s *PeerGrantService) RevokeGrant(ctx context.Context, ownerID, grantID, actor string) (PeerGrant, error) {
	existing, err := s.store.GetPeerGrant(ctx, strings.TrimSpace(grantID))
	if err != nil {
		return PeerGrant{}, err
	}
	if existing.OwnerID != ownerID {
		return PeerGrant{}, fault.New(ErrorCodeNotFound, "a2a peer grant not found")
	}
	now := s.now().UTC()
	revoked, err := s.store.RevokePeerGrant(ctx, existing.ID, actor, now)
	if err != nil {
		return PeerGrant{}, err
	}
	if s.delegation != nil {
		_ = s.delegation.RevokeByPeerGrant(ctx, ownerID, existing.ID)
	}
	s.notifyChange(ctx)
	return revoked, nil
}

func (s *PeerGrantService) RevokePeer(ctx context.Context, ownerID, peerID, actor string) (Peer, error) {
	peer, err := s.store.GetPeerByID(ctx, strings.TrimSpace(peerID))
	if err != nil {
		return Peer{}, err
	}
	if peer.OwnerID != ownerID {
		return Peer{}, fault.New(ErrorCodeNotFound, "a2a peer not found")
	}
	now := s.now().UTC()
	if err := s.store.UpdatePeerStatus(ctx, peer.ID, PeerStatusRevoked, now); err != nil {
		return Peer{}, err
	}
	if err := s.store.RevokeAllPeerGrants(ctx, peer.ID, actor, now); err != nil {
		return Peer{}, err
	}
	if s.delegation != nil {
		_ = s.delegation.RevokeByPeer(ctx, ownerID, peer.ID)
	}
	peer.Status = PeerStatusRevoked
	peer.UpdatedAt = now
	s.notifyChange(ctx)
	return peer, nil
}

type PeerTokenExchangeRequest struct {
	Assertion  string   `json:"assertion"`
	GrantID    string   `json:"grant_id,omitempty"`
	Scopes     []string `json:"scopes,omitempty"`
	TTLSeconds int      `json:"ttl_seconds,omitempty"`
}

type peerAssertionHeader struct {
	Alg string `json:"alg"`
	Typ string `json:"typ"`
}

type peerAssertionClaims struct {
	Iss     string   `json:"iss"`
	Aud     string   `json:"aud"`
	GrantID string   `json:"grant_id"`
	JTI     string   `json:"jti"`
	IAT     int64    `json:"iat"`
	EXP     int64    `json:"exp"`
	Scopes  []string `json:"scopes,omitempty"`
}

func (s *PeerGrantService) ExchangePeerAssertion(ctx context.Context, req *PeerTokenExchangeRequest) (PeerMintedToken, error) {
	if req == nil || strings.TrimSpace(req.Assertion) == "" {
		return PeerMintedToken{}, fault.New(ErrorCodeAssertionInvalid, "signed peer assertion is required")
	}
	if s.delegation == nil {
		return PeerMintedToken{}, fault.New(ErrorCodePeerCallFailed, "delegation minter is unavailable")
	}
	parts := strings.Split(strings.TrimSpace(req.Assertion), ".")
	if len(parts) != 3 {
		return PeerMintedToken{}, fault.New(ErrorCodeAssertionInvalid, "malformed peer assertion")
	}
	hdrBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return PeerMintedToken{}, fault.Wrap(ErrorCodeAssertionInvalid, "decode assertion header", err)
	}
	var hdr peerAssertionHeader
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil {
		return PeerMintedToken{}, fault.Wrap(ErrorCodeAssertionInvalid, "parse assertion header", err)
	}
	claimsBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return PeerMintedToken{}, fault.Wrap(ErrorCodeAssertionInvalid, "decode assertion claims", err)
	}
	var claims peerAssertionClaims
	if err := json.Unmarshal(claimsBytes, &claims); err != nil {
		return PeerMintedToken{}, fault.Wrap(ErrorCodeAssertionInvalid, "parse assertion claims", err)
	}
	if strings.TrimSpace(claims.Iss) == "" || strings.TrimSpace(claims.JTI) == "" || claims.Aud != AssertionAudience {
		return PeerMintedToken{}, fault.New(ErrorCodeAssertionInvalid, "assertion missing required iss, jti, or aud")
	}
	now := s.now().UTC()
	iat := time.Unix(claims.IAT, 0).UTC()
	exp := time.Unix(claims.EXP, 0).UTC()
	if exp.Sub(iat) <= 0 || exp.Sub(iat) > MaxAssertionLifetime {
		return PeerMintedToken{}, fault.New(ErrorCodeAssertionInvalid, "assertion lifetime must be between 1s and 60s")
	}
	if now.After(exp) || iat.After(now.Add(MaxAssertionSkew)) {
		return PeerMintedToken{}, fault.New(ErrorCodeAssertionInvalid, "assertion is expired or not yet valid")
	}

	grantID := strings.TrimSpace(claims.GrantID)
	if reqGrant := strings.TrimSpace(req.GrantID); reqGrant != "" && reqGrant != grantID {
		return PeerMintedToken{}, fault.New(ErrorCodeAssertionInvalid, "grant_id does not match assertion")
	}
	if grantID == "" {
		return PeerMintedToken{}, fault.New(ErrorCodeAssertionInvalid, "assertion grant_id is required")
	}

	peer, err := s.store.GetPeerByID(ctx, strings.TrimSpace(claims.Iss))
	if err != nil {
		return PeerMintedToken{}, fault.New(ErrorCodeAssertionInvalid, "unknown peer")
	}
	if peer.Status != PeerStatusApproved {
		return PeerMintedToken{}, fault.New(ErrorCodePeerNotApproved, "peer is not approved")
	}
	if peer.PinnedPubKeyAlg == "" || peer.PinnedPubKeyB64 == "" {
		return PeerMintedToken{}, fault.New(ErrorCodeAssertionInvalid, "peer has no pinned public key")
	}
	if hdr.Alg != "" && !assertionAlgMatchesPinned(hdr.Alg, peer.PinnedPubKeyAlg) {
		return PeerMintedToken{}, fault.New(ErrorCodeAssertionInvalid, "assertion algorithm does not match pinned key")
	}
	sigBytes, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return PeerMintedToken{}, fault.Wrap(ErrorCodeAssertionInvalid, "decode assertion signature", err)
	}
	signingInput := []byte(parts[0] + "." + parts[1])
	if err := verifyPeerSignature(peer.PinnedPubKeyAlg, peer.PinnedPubKeyB64, signingInput, sigBytes); err != nil {
		return PeerMintedToken{}, err
	}

	if !s.consumeAssertionJTI(peer.ID+":"+claims.JTI, exp, now) {
		return PeerMintedToken{}, fault.New(ErrorCodeAssertionInvalid, "assertion jti already used")
	}

	grant, err := s.store.GetPeerGrant(ctx, grantID)
	if err != nil {
		return PeerMintedToken{}, err
	}
	if grant.PeerID != peer.ID || grant.OwnerID != peer.OwnerID {
		return PeerMintedToken{}, fault.New(ErrorCodeScopeDenied, "grant does not belong to peer")
	}
	if grant.VerifiedOrigin != peer.VerifiedOrigin ||
		grant.PinnedPubKeyAlg != peer.PinnedPubKeyAlg ||
		grant.PinnedPubKeyB64 != peer.PinnedPubKeyB64 {
		return PeerMintedToken{}, fault.New(ErrorCodeAssertionInvalid, "peer identity or pinned public key no longer matches grant")
	}
	if grant.RevokedAt != "" {
		return PeerMintedToken{}, fault.New(ErrorCodeGrantRevoked, "peer grant has been revoked")
	}
	if !grant.ExpiresAt.After(now) {
		return PeerMintedToken{}, fault.New(ErrorCodeGrantExpired, "peer grant has expired")
	}

	requestedScopes := req.Scopes
	if len(requestedScopes) == 0 {
		requestedScopes = claims.Scopes
	}
	if len(requestedScopes) == 0 {
		requestedScopes = grant.Scopes
	}
	normScopes, err := NormalizePeerGrantScopes(requestedScopes)
	if err != nil {
		return PeerMintedToken{}, err
	}
	for _, sc := range normScopes {
		if !slices.Contains(grant.Scopes, sc) {
			return PeerMintedToken{}, fault.New(ErrorCodeScopeDenied, fmt.Sprintf("requested scope %q is not granted", sc))
		}
	}

	ttl := MaxExchangedTokenTTL
	if req.TTLSeconds > 0 {
		reqTTL := time.Duration(req.TTLSeconds) * time.Second
		if reqTTL < ttl {
			ttl = reqTTL
		}
	}
	remaining := grant.ExpiresAt.Sub(now)
	if remaining < ttl {
		ttl = remaining
	}
	if ttl <= 0 {
		return PeerMintedToken{}, fault.New(ErrorCodeGrantExpired, "peer grant has expired")
	}

	return s.delegation.IssueAndMintPeerToken(ctx, &PeerTokenMintRequest{
		OwnerID:     grant.OwnerID,
		PeerID:      peer.ID,
		PeerGrantID: grant.ID,
		Audience:    PeerTokenAudience,
		Scopes:      normScopes,
		TTL:         ttl,
		MaxUses:     32,
	})
}

func (s *PeerGrantService) consumeAssertionJTI(key string, exp, now time.Time) bool {
	s.jtiMu.Lock()
	defer s.jtiMu.Unlock()
	for k, v := range s.usedJTIs {
		if !v.After(now) {
			delete(s.usedJTIs, k)
		}
	}
	if _, exists := s.usedJTIs[key]; exists {
		return false
	}
	if len(s.usedJTIs) >= maxTrackedJTIs {
		clear(s.usedJTIs)
	}
	s.usedJTIs[key] = exp
	return true
}

func decodeBase64Flexible(s string) ([]byte, error) {
	trimmed := strings.TrimSpace(s)
	if raw, err := base64.StdEncoding.DecodeString(trimmed); err == nil {
		return raw, nil
	}
	if raw, err := base64.RawStdEncoding.DecodeString(trimmed); err == nil {
		return raw, nil
	}
	return base64.RawURLEncoding.DecodeString(trimmed)
}

func parsePeerECDSAP256PublicKey(raw []byte) (*ecdsa.PublicKey, error) {
	if anyPub, err := x509.ParsePKIXPublicKey(raw); err == nil {
		if pub, ok := anyPub.(*ecdsa.PublicKey); ok && pub.Curve == elliptic.P256() {
			return pub, nil
		}
	}
	if len(raw) == 65 && raw[0] == 0x04 {
		if _, err := ecdh.P256().NewPublicKey(raw); err == nil {
			x := new(big.Int).SetBytes(raw[1:33])
			y := new(big.Int).SetBytes(raw[33:65])
			return &ecdsa.PublicKey{Curve: elliptic.P256(), X: x, Y: y}, nil
		}
	}
	return nil, fault.New(ErrorCodeAssertionInvalid, "invalid ecdsa_p256 public key")
}

func assertionAlgMatchesPinned(hdrAlg, pinnedAlg string) bool {
	h := strings.ToLower(strings.TrimSpace(hdrAlg))
	p := strings.ToLower(strings.TrimSpace(pinnedAlg))
	if h == p {
		return true
	}
	switch p {
	case "ed25519":
		return h == "eddsa"
	case "ecdsa_p256", "es256":
		return h == "es256" || h == "ecdsa_p256"
	default:
		return false
	}
}

func verifyPeerSignature(alg, pubB64 string, message, sig []byte) error {
	pubRaw, err := decodeBase64Flexible(pubB64)
	if err != nil {
		return fault.Wrap(ErrorCodeAssertionInvalid, "decode pinned public key", err)
	}
	switch strings.ToLower(strings.TrimSpace(alg)) {
	case "ed25519":
		if len(pubRaw) != ed25519.PublicKeySize || len(sig) != ed25519.SignatureSize {
			return fault.New(ErrorCodeAssertionInvalid, "invalid ed25519 key or signature length")
		}
		if !ed25519.Verify(ed25519.PublicKey(pubRaw), message, sig) {
			return fault.New(ErrorCodeAssertionInvalid, "ed25519 peer assertion verification failed")
		}
		return nil
	case "ecdsa_p256":
		pub, err := parsePeerECDSAP256PublicKey(pubRaw)
		if err != nil {
			return err
		}
		digest := sha256.Sum256(message)
		if ecdsa.VerifyASN1(pub, digest[:], sig) {
			return nil
		}
		if len(sig) == 64 {
			r := new(big.Int).SetBytes(sig[:32])
			s := new(big.Int).SetBytes(sig[32:])
			if ecdsa.Verify(pub, digest[:], r, s) {
				return nil
			}
		}
		return fault.New(ErrorCodeAssertionInvalid, "ecdsa_p256 peer assertion verification failed")
	default:
		return fault.New(ErrorCodeAssertionInvalid, "unsupported peer public key algorithm")
	}
}
