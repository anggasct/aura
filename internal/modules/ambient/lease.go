package ambient

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"strings"
	"sync"
	"time"
)

const (
	hardMaxLeaseTTL      = 60 * time.Second
	defaultMaxUsedLeases = 4096
)

type LeaseIssuer struct {
	priv   ed25519.PrivateKey
	pub    ed25519.PublicKey
	maxTTL time.Duration
	now    func() time.Time
}

func NewLeaseIssuer(priv ed25519.PrivateKey, maxTTL time.Duration, now func() time.Time) (*LeaseIssuer, error) {
	if len(priv) == 0 {
		pub, generated, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return nil, wrapError(ErrorCodeUnavailable, "generate ambient lease signing key", err)
		}
		priv = generated
		_ = pub
	}
	if len(priv) != ed25519.PrivateKeySize {
		return nil, errorf(ErrorCodeInvalidArgument, "lease issuer requires ed25519 private key")
	}
	pub, ok := priv.Public().(ed25519.PublicKey)
	if !ok {
		return nil, errorf(ErrorCodeUnavailable, "unexpected lease public key type")
	}
	if maxTTL <= 0 || maxTTL > hardMaxLeaseTTL {
		maxTTL = hardMaxLeaseTTL
	}
	if now == nil {
		now = time.Now
	}
	return &LeaseIssuer{
		priv:   append(ed25519.PrivateKey(nil), priv...),
		pub:    append(ed25519.PublicKey(nil), pub...),
		maxTTL: maxTTL,
		now:    now,
	}, nil
}

func (i *LeaseIssuer) PublicKeyBase64() string {
	if i == nil {
		return ""
	}
	return base64.StdEncoding.EncodeToString(i.pub)
}

func (i *LeaseIssuer) Issue(intentID, targetNodeID, actuatorID, actionSHA256 string, ttl time.Duration) (Lease, error) {
	if i == nil {
		return Lease{}, errorf(ErrorCodeUnavailable, "lease issuer is not configured")
	}
	if strings.TrimSpace(intentID) == "" || strings.TrimSpace(targetNodeID) == "" || strings.TrimSpace(actuatorID) == "" || len(actionSHA256) != 64 {
		return Lease{}, errorf(ErrorCodeInvalidArgument, "lease parameters are incomplete")
	}
	if ttl <= 0 {
		ttl = i.maxTTL
	}
	if ttl > i.maxTTL || ttl > hardMaxLeaseTTL {
		return Lease{}, errorf(ErrorCodeLeaseInvalid, "requested lease ttl %s exceeds maximum %s", ttl, i.maxTTL)
	}
	issuedAt := i.now().UTC()
	lease := Lease{
		LeaseID:      newID("amblease"),
		IntentID:     intentID,
		TargetNodeID: targetNodeID,
		ActuatorID:   actuatorID,
		ActionSHA256: actionSHA256,
		IssuedAt:     issuedAt,
		ExpiresAt:    issuedAt.Add(ttl),
		SigAlg:       PubKeyAlgEd25519,
	}
	msg, err := BuildLeaseSigningPayload(&lease)
	if err != nil {
		return Lease{}, err
	}
	lease.SignatureB64 = base64.StdEncoding.EncodeToString(ed25519.Sign(i.priv, msg))
	return lease, nil
}

type LeaseVerifier struct {
	mu         sync.Mutex
	hostPubB64 string
	hostAlg    PubKeyAlg
	clockSkew  time.Duration
	maxUsed    int
	consumed   map[string]time.Time
}

func NewLeaseVerifier(alg PubKeyAlg, hostPubB64 string, clockSkew time.Duration) (*LeaseVerifier, error) {
	normPub, err := NormalizePublicKey(alg, hostPubB64)
	if err != nil {
		return nil, err
	}
	if clockSkew < 0 {
		clockSkew = 0
	}
	return &LeaseVerifier{
		hostPubB64: normPub,
		hostAlg:    alg,
		clockSkew:  clockSkew,
		maxUsed:    defaultMaxUsedLeases,
		consumed:   make(map[string]time.Time),
	}, nil
}

func (v *LeaseVerifier) VerifyAndConsume(lease *Lease, expectedNodeID, expectedActuatorID, expectedActionSHA256 string, now time.Time) error {
	if v == nil || lease == nil {
		return errorf(ErrorCodeLeaseInvalid, "lease verifier and lease must not be nil")
	}
	if lease.LeaseID == "" || lease.IntentID == "" {
		return errorf(ErrorCodeLeaseInvalid, "lease_id and intent_id are required")
	}
	if lease.TargetNodeID != expectedNodeID || lease.ActuatorID != expectedActuatorID || lease.ActionSHA256 != expectedActionSHA256 {
		return errorf(ErrorCodeLeaseInvalid, "lease target or action digest mismatch")
	}
	if lease.IssuedAt.IsZero() || lease.ExpiresAt.IsZero() || !lease.ExpiresAt.After(lease.IssuedAt) {
		return errorf(ErrorCodeLeaseInvalid, "lease timestamps are invalid")
	}
	ttl := lease.ExpiresAt.Sub(lease.IssuedAt)
	if ttl > hardMaxLeaseTTL {
		return errorf(ErrorCodeLeaseExpired, "lease ttl %s exceeds 60s maximum", ttl)
	}
	nowUTC := now.UTC()
	if nowUTC.After(lease.ExpiresAt) {
		return errorf(ErrorCodeLeaseExpired, "lease %q has expired", lease.LeaseID)
	}
	if nowUTC.Add(v.clockSkew).Before(lease.IssuedAt) {
		return errorf(ErrorCodeLeaseInvalid, "lease %q is not yet valid", lease.LeaseID)
	}
	if lease.SigAlg != v.hostAlg {
		return errorf(ErrorCodeAuthFailed, "lease signature algorithm mismatch")
	}
	msg, err := BuildLeaseSigningPayload(lease)
	if err != nil {
		return err
	}
	if err := VerifySignature(v.hostAlg, v.hostPubB64, msg, lease.SignatureB64); err != nil {
		return err
	}

	v.mu.Lock()
	defer v.mu.Unlock()
	if _, exists := v.consumed[lease.LeaseID]; exists {
		return errorf(ErrorCodeLeaseReplayed, "lease %q has already been consumed", lease.LeaseID)
	}
	if len(v.consumed) >= v.maxUsed {
		for id, exp := range v.consumed {
			if nowUTC.After(exp) {
				delete(v.consumed, id)
			}
		}
		if len(v.consumed) >= v.maxUsed {
			return errorf(ErrorCodeRateLimited, "lease verifier replay table at capacity")
		}
	}
	v.consumed[lease.LeaseID] = lease.ExpiresAt
	return nil
}
