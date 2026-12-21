package mesh

import (
	"context"
	"encoding/base64"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
)

// LeaderFencer tracks active single-leader leases using a monotonic clock
// so that a leader always self-fences at (lease_expires_at - clock_skew_margin)
// strictly before any challenger may begin epoch + 1.
type LeaderFencer struct {
	mu               sync.RWMutex
	nodeID           string
	ownerID          string
	cfg              Config
	store            *SQLiteStore
	crypto           *CryptoRegistry
	relay            RelayClient
	relayGroupID     string
	relayAuthKey     []byte
	ownerSigAlg      string
	ownerPubKey      []byte
	nowWall          func() time.Time
	nowMono          func() time.Duration
	heldEpoch        int64
	leaseExpiresMono time.Duration
}

type LeaderFencerDeps struct {
	NodeID       string
	OwnerID      string
	Config       Config
	Store        *SQLiteStore
	Crypto       *CryptoRegistry
	Relay        RelayClient
	RelayGroupID string
	RelayAuthKey []byte
	OwnerSigAlg  string
	OwnerPubKey  []byte
	NowWall      func() time.Time
	NowMono      func() time.Duration
}

func NewLeaderFencer(deps *LeaderFencerDeps) *LeaderFencer {
	nowWall := deps.NowWall
	if nowWall == nil {
		nowWall = func() time.Time { return time.Now().UTC() }
	}
	nowMono := deps.NowMono
	if nowMono == nil {
		start := time.Now()
		nowMono = func() time.Duration { return time.Since(start) }
	}
	cryptoReg := deps.Crypto
	if cryptoReg == nil {
		cryptoReg = NewDefaultCryptoRegistry()
	}
	return &LeaderFencer{
		nodeID:       deps.NodeID,
		ownerID:      deps.OwnerID,
		cfg:          deps.Config,
		store:        deps.Store,
		crypto:       cryptoReg,
		relay:        deps.Relay,
		relayGroupID: deps.RelayGroupID,
		relayAuthKey: append([]byte(nil), deps.RelayAuthKey...),
		ownerSigAlg:  deps.OwnerSigAlg,
		ownerPubKey:  append([]byte(nil), deps.OwnerPubKey...),
		nowWall:      nowWall,
		nowMono:      nowMono,
	}
}

func (f *LeaderFencer) Demote() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.heldEpoch = 0
	f.leaseExpiresMono = 0
}

func (f *LeaderFencer) LeaderFencingEpoch(ctx context.Context) (epoch int64, active bool, err error) {
	if !f.cfg.Enabled {
		return 0, true, nil
	}
	f.mu.RLock()
	heldEpoch := f.heldEpoch
	expiresMono := f.leaseExpiresMono
	f.mu.RUnlock()

	if heldEpoch < 1 {
		return 0, false, nil
	}
	margin := time.Duration(f.cfg.ClockSkewMargin)
	if f.nowMono() >= expiresMono-margin {
		f.Demote()
		return 0, false, nil
	}
	lease, err := f.store.GetLeaderLease(ctx, f.ownerID)
	if err != nil {
		if fault.HasCode(err, ErrorCodeNotFound) {
			f.Demote()
			return 0, false, nil
		}
		return 0, false, err
	}
	if lease.LeaderNodeID != f.nodeID || lease.FencingEpoch != heldEpoch {
		f.Demote()
		return 0, false, nil
	}
	return heldEpoch, true, nil
}

func (f *LeaderFencer) VerifyQuorumSignatures(ctx context.Context, lease *LeaderLease) error {
	if lease == nil || lease.FencingEpoch < 1 {
		return errorf(ErrorCodeInvalidArgument, "valid leader lease is required")
	}
	if lease.OwnerID != f.ownerID {
		return errorf(ErrorCodeForbidden, "leader lease owner mismatch")
	}
	activePeers, err := f.store.ListActivePeers(ctx, lease.OwnerID)
	if err != nil {
		return err
	}
	n := len(activePeers)
	if n == 2 && !f.cfg.RelayCASWitness {
		return errorf(ErrorCodeQuorumRequired, "automatic failover is disabled in 2-node meshes without a witness; use owner-signed mesh.failover")
	}
	if n == 0 {
		return errorf(ErrorCodeQuorumRequired, "no active peers available for quorum")
	}
	peerByID := make(map[string]Peer, n)
	for i := range activePeers {
		peerByID[activePeers[i].NodeID] = activePeers[i]
	}
	if _, leaderActive := peerByID[lease.LeaderNodeID]; !leaderActive {
		return errorf(ErrorCodePeerRevoked, "leader node %q is not an active non-revoked peer", lease.LeaderNodeID)
	}

	required := (n / 2) + 1
	payload := CanonicalLeasePayload(lease.OwnerID, lease.LeaderNodeID, lease.FencingEpoch, lease.LeaseExpiresAt)
	validSigners := make(map[string]struct{}, len(lease.QuorumSignatures))
	for _, sig := range lease.QuorumSignatures {
		peer, ok := peerByID[sig.NodeID]
		if !ok || peer.Status != PeerStatusActive {
			continue
		}
		if sig.SigAlg != peer.SigAlg {
			continue
		}
		suite, err := f.crypto.SigningSuite(sig.SigAlg)
		if err != nil {
			continue
		}
		pubBytes, err := base64.StdEncoding.DecodeString(peer.PubKeySigB64)
		if err != nil {
			continue
		}
		sigBytes, err := base64.StdEncoding.DecodeString(sig.SignatureB64)
		if err != nil {
			continue
		}
		if err := suite.Verify(pubBytes, payload, sigBytes); err != nil {
			continue
		}
		validSigners[sig.NodeID] = struct{}{}
	}
	if len(validSigners) < required {
		return errorf(ErrorCodeQuorumRequired, "leader lease quorum not met: got %d valid active-peer signatures, need %d of %d", len(validSigners), required, n)
	}
	return nil
}

func (f *LeaderFencer) verifyOwnerLeaseSignature(lease *LeaderLease, ownerSigAlg, ownerSigB64 string) error {
	if strings.TrimSpace(ownerSigB64) == "" {
		return errorf(ErrorCodeVerificationFailed, "owner signature is required")
	}
	if len(f.ownerPubKey) == 0 {
		return errorf(ErrorCodeVerificationFailed, "owner public key is not configured")
	}
	sigAlg := ownerSigAlg
	if sigAlg == "" {
		sigAlg = f.ownerSigAlg
	}
	suite, err := f.crypto.SigningSuite(sigAlg)
	if err != nil {
		return err
	}
	sigBytes, err := base64.StdEncoding.DecodeString(ownerSigB64)
	if err != nil {
		return wrapError(ErrorCodeVerificationFailed, "invalid owner signature encoding", err)
	}
	payload := CanonicalLeasePayload(lease.OwnerID, lease.LeaderNodeID, lease.FencingEpoch, lease.LeaseExpiresAt)
	if err := suite.Verify(f.ownerPubKey, payload, sigBytes); err != nil {
		return wrapError(ErrorCodeVerificationFailed, "owner signature verification failed on leader lease", err)
	}
	return nil
}

func (f *LeaderFencer) validateLeaseExpiry(lease *LeaderLease) (time.Duration, error) {
	exp, err := time.Parse(time.RFC3339Nano, lease.LeaseExpiresAt)
	if err != nil {
		return 0, wrapError(ErrorCodeInvalidArgument, "invalid lease_expires_at timestamp", err)
	}
	rem := exp.UTC().Sub(f.nowWall().UTC())
	if rem <= time.Duration(f.cfg.ClockSkewMargin) {
		return 0, errorf(ErrorCodeStaleFencingEpoch, "lease_expires_at is expired or within clock_skew_margin")
	}
	return rem, nil
}

func (f *LeaderFencer) AcquireWithQuorum(ctx context.Context, lease *LeaderLease) error {
	if lease == nil {
		return errorf(ErrorCodeInvalidArgument, "leader lease must not be nil")
	}
	if lease.OwnerID != f.ownerID {
		return errorf(ErrorCodeForbidden, "leader lease owner mismatch")
	}
	rem, err := f.validateLeaseExpiry(lease)
	if err != nil {
		return err
	}
	if err := f.checkOldLeaseExpiryForChallenger(ctx, lease); err != nil {
		return err
	}
	if f.cfg.RelayCASWitness && f.relay != nil {
		if err := f.relay.AcquireCASLease(ctx, f.relayGroupID, f.relayAuthKey, lease); err != nil {
			return err
		}
	} else {
		if err := f.VerifyQuorumSignatures(ctx, lease); err != nil {
			return err
		}
	}
	return f.commitLeaseLocally(ctx, lease, rem)
}

func (f *LeaderFencer) AcquireWithOwnerOverride(ctx context.Context, lease *LeaderLease, ownerSigAlg, ownerSigB64 string) error {
	if lease == nil || lease.FencingEpoch < 1 {
		return errorf(ErrorCodeInvalidArgument, "valid leader lease is required")
	}
	if lease.OwnerID != f.ownerID {
		return errorf(ErrorCodeForbidden, "leader lease owner mismatch")
	}
	rem, err := f.validateLeaseExpiry(lease)
	if err != nil {
		return err
	}
	if err := f.verifyOwnerLeaseSignature(lease, ownerSigAlg, ownerSigB64); err != nil {
		return err
	}
	if f.cfg.RelayCASWitness && f.relay != nil {
		if err := f.relay.AcquireCASLease(ctx, f.relayGroupID, f.relayAuthKey, lease); err != nil {
			return err
		}
	}
	return f.commitLeaseLocally(ctx, lease, rem)
}

func (f *LeaderFencer) ObserveRemoteLease(ctx context.Context, lease *LeaderLease, ownerSigAlg, ownerSigB64 string) error {
	if lease == nil || lease.FencingEpoch < 1 {
		return errorf(ErrorCodeInvalidArgument, "valid leader lease is required")
	}
	if lease.OwnerID != f.ownerID {
		return errorf(ErrorCodeForbidden, "leader lease owner mismatch")
	}
	if _, err := time.Parse(time.RFC3339Nano, lease.LeaseExpiresAt); err != nil {
		return wrapError(ErrorCodeInvalidArgument, "invalid remote lease_expires_at timestamp", err)
	}
	if strings.TrimSpace(ownerSigB64) != "" {
		if err := f.verifyOwnerLeaseSignature(lease, ownerSigAlg, ownerSigB64); err != nil {
			return err
		}
	} else {
		if err := f.VerifyQuorumSignatures(ctx, lease); err != nil {
			return err
		}
	}
	if err := f.store.AcquireOrAdvanceLeaderLease(ctx, lease); err != nil {
		if fault.HasCode(err, ErrorCodeStaleFencingEpoch) {
			return nil
		}
		return err
	}
	if lease.LeaderNodeID != f.nodeID {
		f.Demote()
	}
	return nil
}

func (f *LeaderFencer) RehydrateLocalLease(ctx context.Context) (*LeaderLease, bool, error) {
	if !f.cfg.Enabled {
		return nil, false, nil
	}
	lease, err := f.store.GetLeaderLease(ctx, f.ownerID)
	if err != nil {
		if fault.HasCode(err, ErrorCodeNotFound) {
			f.Demote()
			return nil, false, nil
		}
		return nil, false, err
	}
	if lease.LeaderNodeID != f.nodeID || lease.FencingEpoch < 1 {
		f.Demote()
		return lease, false, nil
	}
	rem, err := f.validateLeaseExpiry(lease)
	if err != nil {
		if fault.HasCode(err, ErrorCodeStaleFencingEpoch) {
			f.Demote()
			return lease, false, nil
		}
		return nil, false, err
	}
	rem = min(rem, time.Duration(f.cfg.LeaderLeaseTTL))
	f.mu.Lock()
	f.heldEpoch = lease.FencingEpoch
	f.leaseExpiresMono = f.nowMono() + rem
	f.mu.Unlock()
	return lease, true, nil
}

func (f *LeaderFencer) prepareRenewal(leaseExpiresAt string, quorumSigs []LeaderSignature) (*LeaderLease, time.Duration, error) {
	f.mu.RLock()
	heldEpoch := f.heldEpoch
	expiresMono := f.leaseExpiresMono
	f.mu.RUnlock()
	if heldEpoch < 1 {
		return nil, 0, errorf(ErrorCodeNotLeader, "node %q is not the active leader", f.nodeID)
	}
	margin := time.Duration(f.cfg.ClockSkewMargin)
	if f.nowMono() >= expiresMono-margin {
		f.Demote()
		return nil, 0, errorf(ErrorCodeStaleFencingEpoch, "local leader lease already self-fenced before renewal")
	}
	ttl := time.Duration(f.cfg.LeaderLeaseTTL)
	expiresStr := strings.TrimSpace(leaseExpiresAt)
	remaining := ttl
	if expiresStr == "" {
		expiresStr = f.nowWall().UTC().Add(ttl).Format(time.RFC3339Nano)
	} else {
		rem, err := f.validateLeaseExpiry(&LeaderLease{LeaseExpiresAt: expiresStr})
		if err != nil {
			return nil, 0, err
		}
		remaining = min(rem, ttl)
	}
	lease := &LeaderLease{
		OwnerID:          f.ownerID,
		LeaderNodeID:     f.nodeID,
		FencingEpoch:     heldEpoch,
		LeaseExpiresAt:   expiresStr,
		QuorumSignatures: quorumSigs,
	}
	return lease, remaining, nil
}

func (f *LeaderFencer) commitRenewal(ctx context.Context, lease *LeaderLease, remaining time.Duration) (*LeaderLease, error) {
	if err := f.store.RenewLeaderLease(ctx, lease); err != nil {
		f.Demote()
		return nil, err
	}
	f.mu.Lock()
	f.leaseExpiresMono = f.nowMono() + remaining
	f.mu.Unlock()
	return lease, nil
}

func (f *LeaderFencer) Renew(ctx context.Context, quorumSigs []LeaderSignature) (*LeaderLease, error) {
	return f.RenewWithExpiry(ctx, "", quorumSigs)
}

func (f *LeaderFencer) RenewWithExpiry(ctx context.Context, leaseExpiresAt string, quorumSigs []LeaderSignature) (*LeaderLease, error) {
	lease, remaining, err := f.prepareRenewal(leaseExpiresAt, quorumSigs)
	if err != nil {
		return nil, err
	}
	if f.cfg.RelayCASWitness && f.relay != nil {
		if err := f.relay.AcquireCASLease(ctx, f.relayGroupID, f.relayAuthKey, lease); err != nil {
			f.Demote()
			return nil, err
		}
	} else {
		if err := f.VerifyQuorumSignatures(ctx, lease); err != nil {
			f.Demote()
			return nil, err
		}
	}
	return f.commitRenewal(ctx, lease, remaining)
}

func (f *LeaderFencer) RenewWithOwnerOverride(ctx context.Context, leaseExpiresAt, ownerSigAlg, ownerSigB64 string) (*LeaderLease, error) {
	lease, remaining, err := f.prepareRenewal(leaseExpiresAt, nil)
	if err != nil {
		return nil, err
	}
	if err := f.verifyOwnerLeaseSignature(lease, ownerSigAlg, ownerSigB64); err != nil {
		f.Demote()
		return nil, err
	}
	if f.cfg.RelayCASWitness && f.relay != nil {
		if err := f.relay.AcquireCASLease(ctx, f.relayGroupID, f.relayAuthKey, lease); err != nil {
			f.Demote()
			return nil, err
		}
	}
	return f.commitRenewal(ctx, lease, remaining)
}

func (f *LeaderFencer) checkOldLeaseExpiryForChallenger(ctx context.Context, incoming *LeaderLease) error {
	existing, err := f.store.GetLeaderLease(ctx, incoming.OwnerID)
	if err != nil {
		if fault.HasCode(err, ErrorCodeNotFound) {
			return nil
		}
		return err
	}
	if incoming.FencingEpoch <= existing.FencingEpoch {
		return errorf(ErrorCodeStaleFencingEpoch, "challenger fencing_epoch %d must exceed current %d", incoming.FencingEpoch, existing.FencingEpoch)
	}
	if existing.LeaderNodeID == incoming.LeaderNodeID {
		return nil
	}
	oldExp, parseErr := time.Parse(time.RFC3339Nano, existing.LeaseExpiresAt)
	if parseErr != nil {
		return wrapError(ErrorCodeInvalidArgument, "invalid existing lease_expires_at timestamp", parseErr)
	}
	safeStart := oldExp.Add(time.Duration(f.cfg.MaxClockSkew))
	if f.nowWall().UTC().Before(safeStart) {
		return errorf(ErrorCodeStaleFencingEpoch, "challenger must wait until old_lease_expires_at + max_clock_skew (%s)", safeStart.Format(time.RFC3339Nano))
	}
	return nil
}

func (f *LeaderFencer) commitLeaseLocally(ctx context.Context, lease *LeaderLease, remaining time.Duration) error {
	if err := f.store.AcquireOrAdvanceLeaderLease(ctx, lease); err != nil {
		return err
	}
	if lease.LeaderNodeID == f.nodeID {
		f.mu.Lock()
		f.heldEpoch = lease.FencingEpoch
		f.leaseExpiresMono = f.nowMono() + remaining
		f.mu.Unlock()
	} else {
		f.Demote()
	}
	return nil
}
