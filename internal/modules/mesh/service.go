package mesh

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
)

const (
	keyFileMode           = 0o600
	keyDirMode            = 0o700
	maxCycleDepth         = 1024
	revokeFreshnessWindow = 5 * time.Minute
)

type NodeIdentity struct {
	NodeID          string `json:"node_id"`
	OwnerID         string `json:"owner_id"`
	SigAlg          string `json:"sig_alg"`
	SigPubB64       string `json:"sig_pub_b64"`
	SigPrivB64      string `json:"sig_priv_b64"`
	KEMAlg          string `json:"kem_alg"`
	KEMPubB64       string `json:"kem_pub_b64"`
	KEMPrivB64      string `json:"kem_priv_b64"`
	OwnerSigAlg     string `json:"owner_sig_alg"`
	OwnerSigPubB64  string `json:"owner_sig_pub_b64"`
	OwnerSigPrivB64 string `json:"owner_sig_priv_b64,omitempty"`
	GroupRootB64    string `json:"group_root_b64"`
}

func GenerateNodeIdentity(ownerID, nodeName string, reg *CryptoRegistry) (*NodeIdentity, error) {
	if reg == nil {
		reg = NewDefaultCryptoRegistry()
	}
	if strings.TrimSpace(ownerID) == "" {
		ownerID = principal.OwnerID
	}
	sigSuite, err := reg.SigningSuite(SigAlgEd25519)
	if err != nil {
		return nil, err
	}
	kemSuite, err := reg.KEMSuite(KEMAlgX25519)
	if err != nil {
		return nil, err
	}
	sigPub, sigPriv, err := sigSuite.GenerateKey()
	if err != nil {
		return nil, err
	}
	kemPub, kemPriv, err := kemSuite.GenerateKey()
	if err != nil {
		return nil, err
	}
	ownerPub, ownerPriv, err := sigSuite.GenerateKey()
	if err != nil {
		return nil, err
	}
	groupRoot, err := GenerateRandomKey()
	if err != nil {
		return nil, err
	}
	idBytes := make([]byte, 8)
	if _, err := rand.Read(idBytes); err != nil {
		return nil, wrapError(ErrorCodeCryptoFailed, "failed to generate node id", err)
	}
	prefix := strings.TrimSpace(nodeName)
	if prefix == "" {
		prefix = "node"
	}
	return &NodeIdentity{
		NodeID:          prefix + "-" + hex.EncodeToString(idBytes),
		OwnerID:         ownerID,
		SigAlg:          SigAlgEd25519,
		SigPubB64:       base64.StdEncoding.EncodeToString(sigPub),
		SigPrivB64:      base64.StdEncoding.EncodeToString(sigPriv),
		KEMAlg:          KEMAlgX25519,
		KEMPubB64:       base64.StdEncoding.EncodeToString(kemPub),
		KEMPrivB64:      base64.StdEncoding.EncodeToString(kemPriv),
		OwnerSigAlg:     SigAlgEd25519,
		OwnerSigPubB64:  base64.StdEncoding.EncodeToString(ownerPub),
		OwnerSigPrivB64: base64.StdEncoding.EncodeToString(ownerPriv),
		GroupRootB64:    base64.StdEncoding.EncodeToString(groupRoot),
	}, nil
}

func LoadOrCreateIdentity(dir, ownerID, nodeName string, reg *CryptoRegistry) (*NodeIdentity, error) {
	if strings.TrimSpace(dir) == "" {
		return GenerateNodeIdentity(ownerID, nodeName, reg)
	}
	cleanDir := filepath.Clean(dir)
	if err := os.MkdirAll(cleanDir, keyDirMode); err != nil {
		return nil, wrapError(ErrorCodeCryptoFailed, "failed to create mesh key directory", err)
	}
	root, err := os.OpenRoot(cleanDir)
	if err != nil {
		return nil, wrapError(ErrorCodeCryptoFailed, "failed to open mesh key directory", err)
	}
	defer func() { _ = root.Close() }()
	raw, err := root.ReadFile("identity.json")
	if err == nil {
		var id NodeIdentity
		if unmarshalErr := json.Unmarshal(raw, &id); unmarshalErr != nil {
			return nil, wrapError(ErrorCodeCryptoFailed, "failed to parse mesh identity file", unmarshalErr)
		}
		return &id, nil
	}
	if !os.IsNotExist(err) {
		return nil, wrapError(ErrorCodeCryptoFailed, "failed to read mesh identity file", err)
	}
	id, err := GenerateNodeIdentity(ownerID, nodeName, reg)
	if err != nil {
		return nil, err
	}
	encoded, err := json.MarshalIndent(id, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := root.WriteFile("identity.json", encoded, keyFileMode); err != nil {
		return nil, wrapError(ErrorCodeCryptoFailed, "failed to write mesh identity file", err)
	}
	return id, nil
}

type CausalWireRecord struct {
	Entry   CausalEntry     `json:"entry"`
	Payload json.RawMessage `json:"payload"`
}

type AppendRequest struct {
	StreamKind string
	Payload    MutationPayload
	ParentIDs  []string
	BlobData   []byte
}

type ApprovePeerRequest struct {
	NodeID       string `json:"node_id"`
	Name         string `json:"name"`
	Role         string `json:"role"`
	SigAlg       string `json:"sig_alg"`
	PubKeySigB64 string `json:"pubkey_sig_b64"`
	KEMAlg       string `json:"kem_alg"`
	PubKeyKEMB64 string `json:"pubkey_kem_b64"`
	Endpoint     string `json:"endpoint"`
}

type RevokePeerRequest struct {
	NodeID      string `json:"node_id"`
	OwnerSigAlg string `json:"owner_sig_alg"`
	OwnerSigB64 string `json:"owner_sig_b64"`
	CreatedAt   string `json:"created_at"`
}

type RevokePeerResult struct {
	RevokedNodeID string `json:"revoked_node_id"`
	NewKeyEpoch   int64  `json:"new_key_epoch"`
	ActivePeers   int    `json:"active_peers"`
	RotatedAt     string `json:"rotated_at"`
}

type FailoverRequest struct {
	TargetNodeID string `json:"target_node_id"`
	FencingEpoch int64  `json:"fencing_epoch"`
	LeaseExpires string `json:"lease_expires_at"`
	OwnerSigAlg  string `json:"owner_sig_alg"`
	OwnerSigB64  string `json:"owner_sig_b64"`
}

type SyncResult struct {
	PulledFrames int   `json:"pulled_frames"`
	AppliedCount int   `json:"applied_count"`
	PendingCount int   `json:"pending_count"`
	Withholding  bool  `json:"withholding_suspected"`
	LastRelaySeq int64 `json:"last_relay_seq"`
}

type StatusSnapshot struct {
	Enabled              bool   `json:"enabled"`
	NodeID               string `json:"node_id"`
	NodeName             string `json:"node_name"`
	Role                 string `json:"role"`
	RelayGroupID         string `json:"relay_group_id"`
	ActivePeers          int    `json:"active_peers"`
	CurrentEpoch         int64  `json:"current_key_epoch"`
	CryptoSuite          string `json:"crypto_suite,omitempty"`
	LeaderNodeID         string `json:"leader_node_id"`
	FencingEpoch         int64  `json:"fencing_epoch"`
	LeaseExpiresAt       string `json:"lease_expires_at,omitempty"`
	IsActiveLeader       bool   `json:"is_active_leader"`
	CausalEntries        int    `json:"causal_entries"`
	PendingEntries       int    `json:"pending_entries"`
	RelayConfigured      bool   `json:"relay_configured"`
	RelayReachable       bool   `json:"relay_reachable"`
	WithholdingSuspected bool   `json:"withholding_suspected"`
}

type ServiceDeps struct {
	Config       Config
	Store        *SQLiteStore
	Identity     *NodeIdentity
	Crypto       *CryptoRegistry
	Relay        RelayClient
	Applier      StateApplier
	IndexRefresh DerivedIndexRefresher
	Now          func() time.Time
	NowMono      func() time.Duration
	Logger       *slog.Logger
}

type Service struct {
	cfg          Config
	store        *SQLiteStore
	identity     *NodeIdentity
	crypto       *CryptoRegistry
	relay        RelayClient
	applier      StateApplier
	mergeState   *MergeState
	indexRefresh DerivedIndexRefresher
	hlc          *HLCClock
	fencer       *LeaderFencer
	now          func() time.Time
	logger       *slog.Logger

	relayGroupID string
	relayAuthKey []byte
	sigPriv      []byte
	kemPriv      []byte
	ownerPub     []byte
	ownerPriv    []byte

	mu           sync.Mutex
	hydrated     bool
	epochKeys    map[int64][]byte
	lastRelaySeq int64
	gapFirstSeen map[string]time.Time
	seenMaxSeq   map[string]int64
	relayChecked bool
	relayLastOK  bool
}

var _ durable.LeaderGate = (*Service)(nil)

func NewService(deps *ServiceDeps) (*Service, error) {
	if deps == nil || deps.Store == nil || deps.Identity == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "mesh service requires store and identity")
	}
	cryptoReg := deps.Crypto
	if cryptoReg == nil {
		cryptoReg = NewDefaultCryptoRegistry()
	}
	now := deps.Now
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}

	groupRoot, err := base64.StdEncoding.DecodeString(deps.Identity.GroupRootB64)
	if err != nil {
		return nil, wrapError(ErrorCodeCryptoFailed, "invalid group root secret", err)
	}
	relayGroupID, err := DeriveRelayGroupID(groupRoot, deps.Identity.OwnerID)
	if err != nil {
		return nil, err
	}
	relayAuthKey, err := DeriveRelayAuthKey(groupRoot, deps.Identity.OwnerID)
	if err != nil {
		return nil, err
	}
	sigPriv, err := base64.StdEncoding.DecodeString(deps.Identity.SigPrivB64)
	if err != nil {
		return nil, wrapError(ErrorCodeCryptoFailed, "invalid node signing private key", err)
	}
	kemPriv, err := base64.StdEncoding.DecodeString(deps.Identity.KEMPrivB64)
	if err != nil {
		return nil, wrapError(ErrorCodeCryptoFailed, "invalid node KEM private key", err)
	}
	ownerPub, err := base64.StdEncoding.DecodeString(deps.Identity.OwnerSigPubB64)
	if err != nil {
		return nil, wrapError(ErrorCodeCryptoFailed, "invalid owner public key", err)
	}
	var ownerPriv []byte
	if deps.Identity.OwnerSigPrivB64 != "" {
		ownerPriv, err = base64.StdEncoding.DecodeString(deps.Identity.OwnerSigPrivB64)
		if err != nil {
			return nil, wrapError(ErrorCodeCryptoFailed, "invalid owner private key", err)
		}
	}

	mergeState := NewMergeState(cryptoReg, deps.Identity.OwnerSigAlg, ownerPub)
	applier := deps.Applier
	if applier == nil {
		applier = mergeState
	}

	fencer := NewLeaderFencer(&LeaderFencerDeps{
		NodeID:       deps.Identity.NodeID,
		OwnerID:      deps.Identity.OwnerID,
		Config:       deps.Config,
		Store:        deps.Store,
		Crypto:       cryptoReg,
		Relay:        deps.Relay,
		RelayGroupID: relayGroupID,
		RelayAuthKey: relayAuthKey,
		OwnerSigAlg:  deps.Identity.OwnerSigAlg,
		OwnerPubKey:  ownerPub,
		NowWall:      now,
		NowMono:      deps.NowMono,
	})

	return &Service{
		cfg:          deps.Config,
		store:        deps.Store,
		identity:     deps.Identity,
		crypto:       cryptoReg,
		relay:        deps.Relay,
		applier:      applier,
		mergeState:   mergeState,
		indexRefresh: deps.IndexRefresh,
		hlc:          NewHLCClock(deps.Identity.NodeID),
		fencer:       fencer,
		now:          now,
		logger:       logger,
		relayGroupID: relayGroupID,
		relayAuthKey: relayAuthKey,
		sigPriv:      sigPriv,
		kemPriv:      kemPriv,
		ownerPub:     ownerPub,
		ownerPriv:    ownerPriv,
		epochKeys:    make(map[int64][]byte),
		gapFirstSeen: make(map[string]time.Time),
		seenMaxSeq:   make(map[string]int64),
	}, nil
}

func (s *Service) Identity() *NodeIdentity     { return s.identity }
func (s *Service) Enabled() bool               { return s != nil && s.cfg.Enabled }
func (s *Service) RelayGroupID() string        { return s.relayGroupID }
func (s *Service) RelayAuthKey() []byte        { return append([]byte(nil), s.relayAuthKey...) }
func (s *Service) MergeState() *MergeState     { return s.mergeState }
func (s *Service) LeaderFencer() *LeaderFencer { return s.fencer }
func (s *Service) Store() *SQLiteStore         { return s.store }

func (s *Service) LeaderFencingEpoch(ctx context.Context) (epoch int64, active bool, err error) {
	return s.fencer.LeaderFencingEpoch(ctx)
}

func (s *Service) ensureHydrated(ctx context.Context) {
	_ = s.ensureHydratedWithError(ctx)
}

func (s *Service) ensureHydratedWithError(ctx context.Context) error {
	s.mu.Lock()
	if s.hydrated {
		s.mu.Unlock()
		return nil
	}
	s.mu.Unlock()
	if err := s.HydrateFromStore(ctx); err != nil {
		return err
	}
	s.mu.Lock()
	s.hydrated = true
	s.mu.Unlock()
	return nil
}

func (s *Service) HydrateFromStore(ctx context.Context) error {
	if cur, err := s.store.GetSyncCursor(ctx, s.identity.NodeID); err == nil && cur.LastRelaySeq > 0 {
		s.mu.Lock()
		if cur.LastRelaySeq > s.lastRelaySeq {
			s.lastRelaySeq = cur.LastRelaySeq
		}
		s.mu.Unlock()
	}
	entries, err := s.store.ListCausalEntries(ctx, s.identity.OwnerID)
	if err != nil {
		return err
	}
	for i := range entries {
		if parsed, parseErr := ParseHLC(entries[i].HLCTS); parseErr == nil {
			s.hlc.Hydrate(parsed)
		}
		if len(entries[i].PayloadEnc) == 0 {
			continue
		}
		epochKey, keyErr := s.resolveEpochKey(ctx, entries[i].KeyEpoch)
		if keyErr != nil {
			continue
		}
		rawPayload, openErr := OpenBlob(epochKey, entries[i].PayloadSHA256, entries[i].PayloadEnc)
		if openErr != nil {
			continue
		}
		var payload MutationPayload
		if unmarshalErr := json.Unmarshal(rawPayload, &payload); unmarshalErr != nil {
			continue
		}
		_ = s.applier.ApplyCausalMutation(ctx, &entries[i], &payload)
	}
	return nil
}

func (s *Service) EnsureLocalPeer(ctx context.Context) error {
	return s.store.UpsertPeer(ctx, &Peer{
		NodeID:       s.identity.NodeID,
		OwnerID:      s.identity.OwnerID,
		Name:         s.cfg.NodeName,
		Role:         s.cfg.Role,
		SigAlg:       s.identity.SigAlg,
		PubKeySigB64: s.identity.SigPubB64,
		KEMAlg:       s.identity.KEMAlg,
		PubKeyKEMB64: s.identity.KEMPubB64,
		Status:       PeerStatusActive,
	})
}

func (s *Service) EnsureInitialKeyEpoch(ctx context.Context) error {
	if !s.cfg.Enabled || s.cfg.Role != RolePrimary {
		return nil
	}
	if _, err := s.store.LatestKeyEpoch(ctx, s.identity.OwnerID); err == nil {
		return nil
	} else if !fault.HasCode(err, ErrorCodeNotFound) {
		return err
	}
	_, err := s.BootstrapKeyEpoch(ctx, 1, nil, "", "")
	return err
}

func (s *Service) EnsureLeaderLease(ctx context.Context) error {
	if !s.cfg.Enabled {
		return nil
	}
	if _, active, err := s.fencer.LeaderFencingEpoch(ctx); err == nil && active {
		return nil
	}
	existing, rehydrated, err := s.fencer.RehydrateLocalLease(ctx)
	if err != nil {
		return err
	}
	if rehydrated {
		return nil
	}
	if s.cfg.Role != RolePrimary {
		return nil
	}
	if existing != nil && existing.LeaderNodeID != s.identity.NodeID {
		return nil
	}
	nextEpoch := int64(1)
	if existing != nil && existing.FencingEpoch >= 1 {
		nextEpoch = existing.FencingEpoch + 1
	}
	expiresAt := s.now().UTC().Add(time.Duration(s.cfg.LeaderLeaseTTL)).Format(time.RFC3339Nano)
	lease := &LeaderLease{
		OwnerID:        s.identity.OwnerID,
		LeaderNodeID:   s.identity.NodeID,
		FencingEpoch:   nextEpoch,
		LeaseExpiresAt: expiresAt,
	}
	if len(s.ownerPriv) > 0 {
		payload := CanonicalLeasePayload(lease.OwnerID, lease.LeaderNodeID, lease.FencingEpoch, lease.LeaseExpiresAt)
		sigAlg, sigB64, signErr := s.signOwnerPayload("", payload)
		if signErr != nil {
			return signErr
		}
		return s.fencer.AcquireWithOwnerOverride(ctx, lease, sigAlg, sigB64)
	}
	vote, voteErr := s.SignLeaseVote(lease.OwnerID, lease.LeaderNodeID, lease.FencingEpoch, lease.LeaseExpiresAt)
	if voteErr != nil {
		return voteErr
	}
	lease.QuorumSignatures = []LeaderSignature{vote}
	return s.fencer.AcquireWithQuorum(ctx, lease)
}

func (s *Service) RenewLeaderLeaseIfHeld(ctx context.Context) error {
	if !s.cfg.Enabled {
		return nil
	}
	epoch, active, err := s.fencer.LeaderFencingEpoch(ctx)
	if err != nil || !active || epoch < 1 {
		return err
	}
	if s.cfg.RelayCASWitness && s.relay != nil {
		_, err = s.fencer.Renew(ctx, nil)
		return err
	}
	expiresAt := s.now().UTC().Add(time.Duration(s.cfg.LeaderLeaseTTL)).Format(time.RFC3339Nano)
	if len(s.ownerPriv) > 0 {
		payload := CanonicalLeasePayload(s.identity.OwnerID, s.identity.NodeID, epoch, expiresAt)
		sigAlg, sigB64, signErr := s.signOwnerPayload("", payload)
		if signErr != nil {
			return signErr
		}
		_, err = s.fencer.RenewWithOwnerOverride(ctx, expiresAt, sigAlg, sigB64)
		return err
	}
	vote, voteErr := s.SignLeaseVote(s.identity.OwnerID, s.identity.NodeID, epoch, expiresAt)
	if voteErr != nil {
		return voteErr
	}
	_, err = s.fencer.RenewWithExpiry(ctx, expiresAt, []LeaderSignature{vote})
	return err
}

func (s *Service) BootstrapKeyEpoch(ctx context.Context, epoch int64, rawEpochKey []byte, ownerSigAlg, ownerSigB64 string) (*KeyEpoch, error) {
	if epoch < 1 {
		return nil, errorf(ErrorCodeInvalidArgument, "key epoch must be >= 1")
	}
	if len(rawEpochKey) == 0 {
		var err error
		rawEpochKey, err = GenerateRandomKey()
		if err != nil {
			return nil, err
		}
	}
	activePeers, err := s.store.ListActivePeers(ctx, s.identity.OwnerID)
	if err != nil {
		return nil, err
	}
	wrapped := make(map[string]WrappedEpochKey, len(activePeers))
	for i := range activePeers {
		kemSuite, err := s.crypto.KEMSuite(activePeers[i].KEMAlg)
		if err != nil {
			return nil, err
		}
		pubBytes, err := base64.StdEncoding.DecodeString(activePeers[i].PubKeyKEMB64)
		if err != nil {
			return nil, wrapError(ErrorCodeCryptoFailed, "invalid peer KEM public key", err)
		}
		aad := canonicalEpochWrapAAD(s.identity.OwnerID, s.relayGroupID, activePeers[i].NodeID, epoch)
		wk, err := kemSuite.WrapKey(pubBytes, rawEpochKey, aad)
		if err != nil {
			return nil, err
		}
		wrapped[activePeers[i].NodeID] = wk
	}
	wrappedJSON, err := json.Marshal(wrapped)
	if err != nil {
		return nil, err
	}
	createdAt := s.now().UTC().Format(time.RFC3339Nano)
	if ownerSigAlg == "" {
		ownerSigAlg = s.identity.OwnerSigAlg
	}
	msg := CanonicalKeyEpochPayload(s.identity.OwnerID, epoch, CryptoSuiteX25519AES256GCM, s.identity.NodeID, string(wrappedJSON), createdAt)
	if ownerSigB64 == "" {
		if len(s.ownerPriv) == 0 {
			return nil, errorf(ErrorCodeVerificationFailed, "owner signature or owner private key is required to sign key epoch")
		}
		suite, err := s.crypto.SigningSuite(ownerSigAlg)
		if err != nil {
			return nil, err
		}
		sig, err := suite.Sign(s.ownerPriv, msg)
		if err != nil {
			return nil, err
		}
		ownerSigB64 = base64.StdEncoding.EncodeToString(sig)
	} else {
		suite, err := s.crypto.SigningSuite(ownerSigAlg)
		if err != nil {
			return nil, err
		}
		sigBytes, err := base64.StdEncoding.DecodeString(ownerSigB64)
		if err != nil {
			return nil, wrapError(ErrorCodeVerificationFailed, "invalid key epoch owner signature encoding", err)
		}
		if err := suite.Verify(s.ownerPub, msg, sigBytes); err != nil {
			return nil, wrapError(ErrorCodeVerificationFailed, "key epoch owner signature verification failed", err)
		}
	}
	ke := &KeyEpoch{
		Epoch:           epoch,
		OwnerID:         s.identity.OwnerID,
		CryptoSuite:     CryptoSuiteX25519AES256GCM,
		WrappedKeysJSON: string(wrappedJSON),
		RotatedByNodeID: s.identity.NodeID,
		OwnerSigAlg:     ownerSigAlg,
		OwnerSigB64:     ownerSigB64,
		CreatedAt:       createdAt,
	}
	if err := s.store.InsertKeyEpoch(ctx, ke); err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.epochKeys[epoch] = append([]byte(nil), rawEpochKey...)
	s.mu.Unlock()
	return ke, nil
}

func (s *Service) VerifyKeyEpochSignature(ke *KeyEpoch) error {
	if ke == nil || ke.Epoch < 1 {
		return errorf(ErrorCodeInvalidArgument, "valid key epoch is required")
	}
	if ke.OwnerID != s.identity.OwnerID {
		return errorf(ErrorCodeForbidden, "key epoch owner mismatch")
	}
	if len(s.ownerPub) == 0 {
		return errorf(ErrorCodeVerificationFailed, "owner public key is required to verify key epoch")
	}
	suite, err := s.crypto.SigningSuite(ke.OwnerSigAlg)
	if err != nil {
		return err
	}
	sigBytes, err := base64.StdEncoding.DecodeString(ke.OwnerSigB64)
	if err != nil {
		return wrapError(ErrorCodeVerificationFailed, "invalid key epoch signature encoding", err)
	}
	msg := CanonicalKeyEpochPayload(ke.OwnerID, ke.Epoch, ke.CryptoSuite, ke.RotatedByNodeID, ke.WrappedKeysJSON, ke.CreatedAt)
	if err := suite.Verify(s.ownerPub, msg, sigBytes); err != nil {
		return wrapError(ErrorCodeVerificationFailed, "key epoch owner signature verification failed", err)
	}
	return nil
}

func (s *Service) InstallKeyEpoch(ctx context.Context, ke *KeyEpoch) ([]byte, error) {
	if err := s.VerifyKeyEpochSignature(ke); err != nil {
		return nil, err
	}
	if _, err := s.store.GetKeyEpoch(ctx, s.identity.OwnerID, ke.Epoch); fault.HasCode(err, ErrorCodeNotFound) {
		if err := s.store.InsertKeyEpoch(ctx, ke); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	return s.resolveEpochKey(ctx, ke.Epoch)
}

func (s *Service) resolveEpochKey(ctx context.Context, epoch int64) ([]byte, error) {
	s.mu.Lock()
	if cached, ok := s.epochKeys[epoch]; ok {
		s.mu.Unlock()
		return append([]byte(nil), cached...), nil
	}
	s.mu.Unlock()

	ke, err := s.store.GetKeyEpoch(ctx, s.identity.OwnerID, epoch)
	if err != nil {
		return nil, err
	}
	var wrapped map[string]WrappedEpochKey
	if err := json.Unmarshal([]byte(ke.WrappedKeysJSON), &wrapped); err != nil {
		return nil, wrapError(ErrorCodeCryptoFailed, "failed to parse wrapped_keys_json", err)
	}
	wk, ok := wrapped[s.identity.NodeID]
	if !ok {
		return nil, errorf(ErrorCodePeerRevoked, "local node %q has no wrapped key in epoch %d", s.identity.NodeID, epoch)
	}
	kemSuite, err := s.crypto.KEMSuite(wk.KEMAlg)
	if err != nil {
		return nil, err
	}
	aad := canonicalEpochWrapAAD(s.identity.OwnerID, s.relayGroupID, s.identity.NodeID, epoch)
	raw, err := kemSuite.UnwrapKey(s.kemPriv, &wk, aad)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.epochKeys[epoch] = append([]byte(nil), raw...)
	s.mu.Unlock()
	return raw, nil
}

func (s *Service) ApprovePeer(ctx context.Context, ownerID string, req *ApprovePeerRequest) (*Peer, error) {
	if req == nil || strings.TrimSpace(req.NodeID) == "" || strings.TrimSpace(req.Name) == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "node_id and name are required")
	}
	role := req.Role
	if role == "" {
		role = RoleStandby
	}
	if !validRole(role) {
		return nil, errorf(ErrorCodeInvalidArgument, "invalid peer role %q", role)
	}
	sigAlg := req.SigAlg
	if sigAlg == "" {
		sigAlg = SigAlgEd25519
	}
	sigSuite, err := s.crypto.SigningSuite(sigAlg)
	if err != nil {
		return nil, err
	}
	kemAlg := req.KEMAlg
	if kemAlg == "" {
		kemAlg = KEMAlgX25519
	}
	kemSuite, err := s.crypto.KEMSuite(kemAlg)
	if err != nil {
		return nil, err
	}
	pubSigRaw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(req.PubKeySigB64))
	if err != nil || len(pubSigRaw) == 0 {
		return nil, errorf(ErrorCodeInvalidArgument, "pubkey_sig_b64 must be valid base64")
	}
	if err := sigSuite.ValidatePublicKey(pubSigRaw); err != nil {
		return nil, err
	}
	pubKEMRaw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(req.PubKeyKEMB64))
	if err != nil || len(pubKEMRaw) == 0 {
		return nil, errorf(ErrorCodeInvalidArgument, "pubkey_kem_b64 must be valid base64")
	}
	if err := kemSuite.ValidatePublicKey(pubKEMRaw); err != nil {
		return nil, err
	}
	peer := &Peer{
		NodeID:       strings.TrimSpace(req.NodeID),
		OwnerID:      ownerID,
		Name:         strings.TrimSpace(req.Name),
		Role:         role,
		SigAlg:       sigAlg,
		PubKeySigB64: strings.TrimSpace(req.PubKeySigB64),
		KEMAlg:       kemAlg,
		PubKeyKEMB64: strings.TrimSpace(req.PubKeyKEMB64),
		Endpoint:     strings.TrimSpace(req.Endpoint),
		Status:       PeerStatusActive,
	}
	if err := s.store.UpsertPeer(ctx, peer); err != nil {
		return nil, err
	}
	return peer, nil
}

type StandbyBootstrapBundle struct {
	RelayGroupID        string          `json:"relay_group_id"`
	RelayURL            string          `json:"relay_url,omitempty"`
	KeyEpoch            int64           `json:"key_epoch"`
	PrimaryNodeID       string          `json:"primary_node_id"`
	PrimarySigAlg       string          `json:"primary_sig_alg"`
	PrimaryPubKeySigB64 string          `json:"primary_pubkey_sig_b64"`
	PrimaryKEMAlg       string          `json:"primary_kem_alg"`
	PrimaryPubKeyKEMB64 string          `json:"primary_pubkey_kem_b64"`
	WrappedEpochKey     json.RawMessage `json:"wrapped_epoch_key,omitempty"`
}

func (s *Service) ValidateEnrollRequest(ctx context.Context, ownerID, nodeID, sigAlg, pubSigB64, kemAlg, pubKEMB64 string) error {
	if s == nil || s.crypto == nil || s.store == nil {
		return errorf(ErrorCodeUnavailable, "mesh crypto registry is unavailable")
	}
	if !s.cfg.Enabled {
		return errorf(ErrorCodeDisabled, "mesh is disabled on this station")
	}
	nodeID = strings.TrimSpace(nodeID)
	if nodeID == "" {
		return errorf(ErrorCodeInvalidArgument, "mesh node_id is required")
	}
	if s.identity != nil && nodeID == s.identity.NodeID {
		return errorf(ErrorCodeForbidden, "cannot enroll primary station node_id as standby peer")
	}
	if existing, err := s.store.GetPeer(ctx, ownerID, nodeID); err == nil && existing != nil {
		return errorf(ErrorCodeForbidden, "mesh peer %q already exists", nodeID)
	}
	sigSuite, err := s.crypto.SigningSuite(strings.ToLower(strings.TrimSpace(sigAlg)))
	if err != nil {
		return err
	}
	kemSuite, err := s.crypto.KEMSuite(strings.ToLower(strings.TrimSpace(kemAlg)))
	if err != nil {
		return err
	}
	pubSigRaw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(pubSigB64))
	if err != nil || len(pubSigRaw) == 0 {
		return errorf(ErrorCodeInvalidArgument, "pubkey_sig_b64 must be valid base64")
	}
	if err := sigSuite.ValidatePublicKey(pubSigRaw); err != nil {
		return err
	}
	pubKEMRaw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(pubKEMB64))
	if err != nil || len(pubKEMRaw) == 0 {
		return errorf(ErrorCodeInvalidArgument, "pubkey_kem_b64 must be valid base64")
	}
	return kemSuite.ValidatePublicKey(pubKEMRaw)
}

func (s *Service) EnrollStandbyPeerWithBootstrap(ctx context.Context, ownerID string, req *ApprovePeerRequest) (*StandbyBootstrapBundle, error) {
	if s == nil || s.store == nil {
		return nil, errorf(ErrorCodeUnavailable, "mesh service is unavailable")
	}
	if !s.cfg.Enabled {
		return nil, errorf(ErrorCodeDisabled, "mesh is disabled on this station")
	}
	if req == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "approve peer request is required")
	}
	if req.Role != "" && req.Role != RoleStandby {
		return nil, errorf(ErrorCodeForbidden, "pairing enrollment only permits standby mesh role")
	}
	nodeID := strings.TrimSpace(req.NodeID)
	if nodeID == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "node_id is required")
	}
	if s.identity != nil && nodeID == s.identity.NodeID {
		return nil, errorf(ErrorCodeForbidden, "cannot overwrite primary station mesh peer")
	}
	if existing, err := s.store.GetPeer(ctx, ownerID, nodeID); err == nil && existing != nil {
		return nil, errorf(ErrorCodeForbidden, "mesh peer %q already exists and cannot be overwritten via pairing", nodeID)
	}
	standbyReq := *req
	standbyReq.Role = RoleStandby
	peer, err := s.ApprovePeer(ctx, ownerID, &standbyReq)
	if err != nil {
		return nil, err
	}
	bundle := &StandbyBootstrapBundle{
		RelayGroupID: s.relayGroupID,
		RelayURL:     s.cfg.RelayURL,
	}
	if s.identity != nil {
		bundle.PrimaryNodeID = s.identity.NodeID
		bundle.PrimarySigAlg = s.identity.SigAlg
		bundle.PrimaryPubKeySigB64 = s.identity.SigPubB64
		bundle.PrimaryKEMAlg = s.identity.KEMAlg
		bundle.PrimaryPubKeyKEMB64 = s.identity.KEMPubB64
	}
	latest, latestErr := s.store.LatestKeyEpoch(ctx, ownerID)
	if latestErr == nil && latest != nil {
		bundle.KeyEpoch = latest.Epoch
		if rawKey, keyErr := s.resolveEpochKey(ctx, latest.Epoch); keyErr == nil && len(rawKey) > 0 {
			if kemSuite, kErr := s.crypto.KEMSuite(peer.KEMAlg); kErr == nil {
				if pubKEMRaw, dErr := base64.StdEncoding.DecodeString(peer.PubKeyKEMB64); dErr == nil {
					aad := canonicalEpochWrapAAD(ownerID, s.relayGroupID, peer.NodeID, latest.Epoch)
					if wk, wErr := kemSuite.WrapKey(pubKEMRaw, rawKey, aad); wErr == nil {
						if encodedWK, mErr := json.Marshal(wk); mErr == nil {
							bundle.WrappedEpochKey = encodedWK
						}
					}
				}
			}
		}
	}
	return bundle, nil
}

func (s *Service) PeerStatus(ctx context.Context, ownerID, nodeID string) string {
	if s == nil || s.store == nil || strings.TrimSpace(nodeID) == "" {
		return ""
	}
	peer, err := s.store.GetPeer(ctx, ownerID, strings.TrimSpace(nodeID))
	if err != nil || peer == nil {
		return ""
	}
	return peer.Status
}

func (s *Service) RevokePeer(ctx context.Context, ownerID string, req *RevokePeerRequest) (*RevokePeerResult, error) {
	if req == nil || strings.TrimSpace(req.NodeID) == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "node_id is required")
	}
	if strings.TrimSpace(req.OwnerSigB64) == "" {
		return nil, errorf(ErrorCodeVerificationFailed, "mesh.peers-revoke requires a fresh owner signature")
	}
	createdAtStr := strings.TrimSpace(req.CreatedAt)
	createdAt, parseErr := time.Parse(time.RFC3339Nano, createdAtStr)
	if parseErr != nil {
		return nil, errorf(ErrorCodeVerificationFailed, "created_at must be a valid RFC3339 timestamp")
	}
	skew := s.now().UTC().Sub(createdAt.UTC())
	if skew < 0 {
		skew = -skew
	}
	if skew > revokeFreshnessWindow {
		return nil, errorf(ErrorCodeVerificationFailed, "owner revocation signature timestamp is outside freshness window")
	}
	peer, err := s.store.GetPeer(ctx, ownerID, req.NodeID)
	if err != nil {
		return nil, err
	}
	if peer.Status == PeerStatusRevoked {
		return nil, errorf(ErrorCodePeerRevoked, "peer %q is already revoked", req.NodeID)
	}

	var nextEpoch int64 = 1
	if latest, err := s.store.LatestKeyEpoch(ctx, ownerID); err == nil {
		nextEpoch = latest.Epoch + 1
	} else if !fault.HasCode(err, ErrorCodeNotFound) {
		return nil, err
	}

	sigAlg := req.OwnerSigAlg
	if sigAlg == "" {
		sigAlg = s.identity.OwnerSigAlg
	}
	suite, err := s.crypto.SigningSuite(sigAlg)
	if err != nil {
		return nil, err
	}
	sigBytes, err := base64.StdEncoding.DecodeString(req.OwnerSigB64)
	if err != nil {
		return nil, wrapError(ErrorCodeVerificationFailed, "invalid owner signature encoding", err)
	}
	msg := CanonicalRevokePayload(ownerID, req.NodeID, nextEpoch, createdAtStr)
	if err := suite.Verify(s.ownerPub, msg, sigBytes); err != nil {
		return nil, wrapError(ErrorCodeVerificationFailed, "owner signature verification failed on peer revocation", err)
	}

	var newEpoch *KeyEpoch
	var activeCount int
	if err := s.store.RunInTx(ctx, func(txCtx context.Context) error {
		if err := s.store.UpdatePeerStatus(txCtx, ownerID, req.NodeID, PeerStatusRevoked); err != nil {
			return err
		}
		var rotErr error
		newEpoch, rotErr = s.BootstrapKeyEpoch(txCtx, nextEpoch, nil, sigAlg, "")
		if rotErr != nil {
			return rotErr
		}
		activePeers, listErr := s.store.ListActivePeers(txCtx, ownerID)
		if listErr != nil {
			return listErr
		}
		activeCount = len(activePeers)
		return nil
	}); err != nil {
		return nil, err
	}

	return &RevokePeerResult{
		RevokedNodeID: req.NodeID,
		NewKeyEpoch:   newEpoch.Epoch,
		ActivePeers:   activeCount,
		RotatedAt:     newEpoch.CreatedAt,
	}, nil
}

func (s *Service) AppendLocal(ctx context.Context, ownerID string, req *AppendRequest) (*CausalEntry, *Envelope, error) {
	s.ensureHydrated(ctx)
	if req == nil || !ValidStreamKind(req.StreamKind) {
		return nil, nil, errorf(ErrorCodeInvalidArgument, "valid stream_kind is required")
	}
	latestEpoch, err := s.store.LatestKeyEpoch(ctx, ownerID)
	if err != nil {
		return nil, nil, err
	}
	epochKey, err := s.resolveEpochKey(ctx, latestEpoch.Epoch)
	if err != nil {
		return nil, nil, err
	}
	maxSeq, err := s.store.MaxSenderSeq(ctx, ownerID, s.identity.NodeID)
	if err != nil {
		return nil, nil, err
	}
	nextSeq := maxSeq + 1
	hlcVal := s.hlc.Next(s.now())

	payloadCopy := req.Payload
	var payloadEnc []byte
	var blobRef string
	if len(req.BlobData) > 0 {
		blobSHA := sha256Hex(req.BlobData)
		payloadCopy.BlobSHA256 = blobSHA
		blobRef = DeriveBlobRelayAddress(s.relayAuthKey, blobSHA)
		sealedBlob, err := SealBlob(epochKey, blobSHA, req.BlobData, s.cfg.PadBucketBytes)
		if err != nil {
			return nil, nil, err
		}
		if s.relay == nil {
			return nil, nil, errorf(ErrorCodeUnavailable, "blob sync requires a configured relay")
		}
		if err := s.relay.PushBlob(ctx, s.relayGroupID, s.relayAuthKey, blobRef, sealedBlob); err != nil {
			return nil, nil, err
		}
	}

	payloadBytes, err := json.Marshal(&payloadCopy)
	if err != nil {
		return nil, nil, err
	}
	payloadSHA := sha256Hex(payloadBytes)
	if blobRef == "" {
		sealedInline, err := SealBlob(epochKey, payloadSHA, payloadBytes, s.cfg.PadBucketBytes)
		if err != nil {
			return nil, nil, err
		}
		payloadEnc = sealedInline
	}

	parents := slices.Clone(req.ParentIDs)
	if parents == nil {
		parents = []string{}
	}
	entryID := formatDigest(ownerID, s.identity.NodeID, hlcVal.String(), req.StreamKind, payloadSHA)
	entry := &CausalEntry{
		EntryID:        entryID,
		OwnerID:        ownerID,
		OriginNodeID:   s.identity.NodeID,
		SenderSeq:      nextSeq,
		KeyEpoch:       latestEpoch.Epoch,
		HLCTS:          hlcVal.String(),
		StreamKind:     req.StreamKind,
		PayloadEnc:     payloadEnc,
		PayloadBlobRef: blobRef,
		PayloadSHA256:  payloadSHA,
		ParentIDs:      parents,
		SigAlg:         s.identity.SigAlg,
	}
	signMsg, err := CanonicalCausalPayload(entry)
	if err != nil {
		return nil, nil, err
	}
	sigSuite, err := s.crypto.SigningSuite(s.identity.SigAlg)
	if err != nil {
		return nil, nil, err
	}
	sigBytes, err := sigSuite.Sign(s.sigPriv, signMsg)
	if err != nil {
		return nil, nil, err
	}
	entry.SignatureB64 = base64.StdEncoding.EncodeToString(sigBytes)

	if err := s.checkCausalCycle(ctx, entry); err != nil {
		return nil, nil, err
	}
	if err := s.applier.ApplyCausalMutation(ctx, entry, &payloadCopy); err != nil {
		return nil, nil, err
	}
	if err := s.store.InsertCausalEntry(ctx, entry); err != nil {
		return nil, nil, err
	}
	if s.indexRefresh != nil {
		_ = s.indexRefresh.RefreshDerivedIndices(ctx, ownerID, entry.StreamKind, payloadCopy.TargetID)
	}

	wireBytes, err := json.Marshal(&CausalWireRecord{Entry: *entry, Payload: payloadBytes})
	if err != nil {
		return nil, nil, err
	}
	env, err := SealEnvelope(epochKey, s.relayGroupID, s.identity.NodeID, entry.KeyEpoch, entry.SenderSeq, wireBytes, s.cfg.PadBucketBytes)
	if err != nil {
		return nil, nil, err
	}
	if s.relay != nil {
		_, pushErr := s.relay.Push(ctx, s.relayGroupID, s.relayAuthKey, env)
		s.recordRelayReachability(pushErr == nil)
		if pushErr != nil {
			return nil, nil, pushErr
		}
	}
	return entry, env, nil
}

func (s *Service) IngestEnvelope(ctx context.Context, env *Envelope) (applied bool, err error) {
	s.ensureHydrated(ctx)
	if env == nil {
		return false, errorf(ErrorCodeInvalidArgument, "envelope must not be nil")
	}
	if env.SenderNodeID == s.identity.NodeID {
		return false, nil
	}
	peer, err := s.store.GetPeer(ctx, s.identity.OwnerID, env.SenderNodeID)
	if err != nil {
		return false, err
	}
	if peer.Status != PeerStatusActive {
		return false, errorf(ErrorCodePeerRevoked, "peer %q is %s; rejecting envelope", peer.NodeID, peer.Status)
	}

	cursor, err := s.store.GetSyncCursor(ctx, peer.NodeID)
	if err != nil {
		return false, err
	}
	if env.SenderSeq <= cursor.LastSenderSeq {
		return false, errorf(ErrorCodeReplayDetected, "replayed sender_seq %d <= cursor %d from %q", env.SenderSeq, cursor.LastSenderSeq, peer.NodeID)
	}

	epochKey, err := s.resolveEpochKey(ctx, env.KeyEpoch)
	if err != nil {
		return false, err
	}
	plain, err := OpenEnvelope(epochKey, s.relayGroupID, env)
	if err != nil {
		return false, err
	}
	var rec CausalWireRecord
	if err := json.Unmarshal(plain, &rec); err != nil {
		return false, wrapError(ErrorCodeVerificationFailed, "invalid causal wire record JSON", err)
	}
	entry := &rec.Entry
	if entry.OwnerID != s.identity.OwnerID {
		return false, errorf(ErrorCodeForbidden, "causal entry owner_id mismatch")
	}
	if entry.OriginNodeID != env.SenderNodeID || entry.SenderSeq != env.SenderSeq || entry.KeyEpoch != env.KeyEpoch {
		return false, errorf(ErrorCodeVerificationFailed, "envelope metadata does not match inner causal entry")
	}
	if entry.SigAlg != peer.SigAlg {
		return false, errorf(ErrorCodeVerificationFailed, "causal entry sig_alg %q does not match peer %q", entry.SigAlg, peer.SigAlg)
	}
	if sha256Hex(rec.Payload) != entry.PayloadSHA256 {
		return false, errorf(ErrorCodeVerificationFailed, "payload digest does not match signed payload_sha256")
	}
	if len(entry.PayloadEnc) > 0 {
		decryptedInline, openErr := OpenBlob(epochKey, entry.PayloadSHA256, entry.PayloadEnc)
		if openErr != nil {
			return false, openErr
		}
		if !bytes.Equal(decryptedInline, rec.Payload) {
			return false, errorf(ErrorCodeVerificationFailed, "inline encrypted payload mismatch")
		}
	}
	var payload MutationPayload
	if err := json.Unmarshal(rec.Payload, &payload); err != nil {
		return false, wrapError(ErrorCodeVerificationFailed, "invalid mutation payload JSON", err)
	}

	exists, err := s.store.HasCausalEntry(ctx, s.identity.OwnerID, entry.EntryID)
	if err != nil {
		return false, err
	}
	if exists {
		return false, errorf(ErrorCodeReplayDetected, "duplicate causal entry_id %q", entry.EntryID)
	}

	sigSuite, err := s.crypto.SigningSuite(entry.SigAlg)
	if err != nil {
		return false, err
	}
	pubBytes, err := base64.StdEncoding.DecodeString(peer.PubKeySigB64)
	if err != nil {
		return false, wrapError(ErrorCodeVerificationFailed, "invalid peer signing public key", err)
	}
	sigBytes, err := base64.StdEncoding.DecodeString(entry.SignatureB64)
	if err != nil {
		return false, wrapError(ErrorCodeVerificationFailed, "invalid causal entry signature encoding", err)
	}
	signMsg, err := CanonicalCausalPayload(entry)
	if err != nil {
		return false, err
	}
	if err := sigSuite.Verify(pubBytes, signMsg, sigBytes); err != nil {
		return false, wrapError(ErrorCodeVerificationFailed, "causal entry signature verification failed", err)
	}

	remoteHLC, err := ParseHLC(entry.HLCTS)
	if err != nil {
		return false, err
	}
	if remoteHLC.NodeID != entry.OriginNodeID {
		return false, errorf(ErrorCodeVerificationFailed, "HLC origin node %q does not match entry origin %q", remoteHLC.NodeID, entry.OriginNodeID)
	}
	if err := s.hlc.CheckDrift(s.now(), remoteHLC, time.Duration(s.cfg.MaxHLCDrift)); err != nil {
		return false, err
	}
	if err := s.checkCausalCycle(ctx, entry); err != nil {
		return false, err
	}
	if _, err := s.hlc.Observe(s.now(), remoteHLC, time.Duration(s.cfg.MaxHLCDrift)); err != nil {
		return false, err
	}

	s.mu.Lock()
	if env.SenderSeq > s.seenMaxSeq[peer.NodeID] {
		s.seenMaxSeq[peer.NodeID] = env.SenderSeq
	}
	if env.SenderSeq > cursor.LastSenderSeq+1 {
		if _, exists := s.gapFirstSeen[peer.NodeID]; !exists {
			s.gapFirstSeen[peer.NodeID] = s.now().UTC()
		}
	}
	s.mu.Unlock()

	missing, err := s.findMissingParents(ctx, entry.OwnerID, entry.ParentIDs)
	if err != nil {
		return false, err
	}
	if len(missing) > 0 {
		rawEnv, err := json.Marshal(env)
		if err != nil {
			return false, err
		}
		if err := s.store.StagePendingCausal(ctx, &PendingCausal{
			EntryID:        entry.EntryID,
			OwnerID:        entry.OwnerID,
			OriginNodeID:   entry.OriginNodeID,
			SenderSeq:      entry.SenderSeq,
			KeyEpoch:       entry.KeyEpoch,
			HLCTS:          entry.HLCTS,
			MissingParents: missing,
			EnvelopeBlob:   rawEnv,
		}, s.cfg.MaxPendingEntries); err != nil {
			return false, err
		}
		return false, nil
	}

	if err := s.applyVerifiedEntry(ctx, epochKey, entry, &payload); err != nil {
		return false, err
	}
	if err := s.drainPendingCausal(ctx, entry.OwnerID); err != nil {
		return true, err
	}
	return true, nil
}

func (s *Service) applyVerifiedEntry(ctx context.Context, epochKey []byte, entry *CausalEntry, payload *MutationPayload) error {
	if entry.PayloadBlobRef != "" {
		if s.relay == nil {
			return errorf(ErrorCodeUnavailable, "cannot verify payload_blob_ref without a configured relay")
		}
		if strings.TrimSpace(payload.BlobSHA256) == "" {
			return errorf(ErrorCodeVerificationFailed, "blob causal entry missing blob_sha256")
		}
		expectedAddr := DeriveBlobRelayAddress(s.relayAuthKey, payload.BlobSHA256)
		if entry.PayloadBlobRef != expectedAddr {
			return errorf(ErrorCodeVerificationFailed, "payload_blob_ref does not match HMAC relay address")
		}
		ct, err := s.relay.PullBlob(ctx, s.relayGroupID, s.relayAuthKey, entry.PayloadBlobRef)
		if err != nil {
			return err
		}
		if _, err := OpenBlob(epochKey, payload.BlobSHA256, ct); err != nil {
			return err
		}
	}
	if err := s.applier.ApplyCausalMutation(ctx, entry, payload); err != nil {
		return err
	}
	if err := s.store.InsertCausalEntry(ctx, entry); err != nil {
		return err
	}
	cursor, err := s.store.GetSyncCursor(ctx, entry.OriginNodeID)
	if err != nil {
		return err
	}
	// Advance cursor contiguously across any already-applied out-of-order entries.
	for {
		hasNext, checkErr := s.store.HasSenderSeq(ctx, entry.OwnerID, entry.OriginNodeID, cursor.LastSenderSeq+1)
		if checkErr != nil {
			return checkErr
		}
		if !hasNext {
			break
		}
		cursor.LastSenderSeq++
	}
	if entry.SenderSeq > cursor.LastSenderSeq {
		s.mu.Lock()
		if _, exists := s.gapFirstSeen[entry.OriginNodeID]; !exists {
			s.gapFirstSeen[entry.OriginNodeID] = s.now().UTC()
		}
		s.mu.Unlock()
	}
	if CompareHLC(entry.HLCTS, cursor.LastAckedHLC) > 0 {
		cursor.LastAckedHLC = entry.HLCTS
	}
	if err := s.store.UpsertSyncCursor(ctx, cursor); err != nil {
		return err
	}
	_ = s.store.UpdatePeerLastSync(ctx, entry.OwnerID, entry.OriginNodeID, s.now().UTC().Format(time.RFC3339Nano))

	s.mu.Lock()
	if cursor.LastSenderSeq >= s.seenMaxSeq[entry.OriginNodeID] {
		delete(s.gapFirstSeen, entry.OriginNodeID)
	}
	s.mu.Unlock()

	if s.indexRefresh != nil {
		_ = s.indexRefresh.RefreshDerivedIndices(ctx, entry.OwnerID, entry.StreamKind, payload.TargetID)
	}
	return nil
}

func (s *Service) drainPendingCausal(ctx context.Context, ownerID string) error {
	for {
		pending, err := s.store.ListPendingCausal(ctx, ownerID)
		if err != nil {
			return err
		}
		progressed := false
		for i := range pending {
			peer, peerErr := s.store.GetPeer(ctx, ownerID, pending[i].OriginNodeID)
			if peerErr != nil || peer.Status != PeerStatusActive {
				_ = s.store.DeletePendingCausal(ctx, pending[i].EntryID)
				progressed = true
				continue
			}
			exists, existsErr := s.store.HasCausalEntry(ctx, ownerID, pending[i].EntryID)
			if existsErr == nil && exists {
				_ = s.store.DeletePendingCausal(ctx, pending[i].EntryID)
				progressed = true
				continue
			}
			var env Envelope
			if err := json.Unmarshal(pending[i].EnvelopeBlob, &env); err != nil {
				_ = s.store.DeletePendingCausal(ctx, pending[i].EntryID)
				progressed = true
				continue
			}
			epochKey, err := s.resolveEpochKey(ctx, env.KeyEpoch)
			if err != nil {
				continue
			}
			plain, err := OpenEnvelope(epochKey, s.relayGroupID, &env)
			if err != nil {
				_ = s.store.DeletePendingCausal(ctx, pending[i].EntryID)
				progressed = true
				continue
			}
			var rec CausalWireRecord
			if err := json.Unmarshal(plain, &rec); err != nil {
				_ = s.store.DeletePendingCausal(ctx, pending[i].EntryID)
				progressed = true
				continue
			}
			missing, err := s.findMissingParents(ctx, ownerID, rec.Entry.ParentIDs)
			if err != nil {
				return err
			}
			if len(missing) > 0 {
				continue
			}
			var payload MutationPayload
			if err := json.Unmarshal(rec.Payload, &payload); err != nil {
				_ = s.store.DeletePendingCausal(ctx, pending[i].EntryID)
				progressed = true
				continue
			}
			if err := s.applyVerifiedEntry(ctx, epochKey, &rec.Entry, &payload); err != nil {
				s.logger.WarnContext(ctx, "quarantining invalid pending causal entry", "entry_id", pending[i].EntryID, "error", err)
				_ = s.store.DeletePendingCausal(ctx, pending[i].EntryID)
				progressed = true
				continue
			}
			if err := s.store.DeletePendingCausal(ctx, pending[i].EntryID); err != nil {
				return err
			}
			progressed = true
		}
		if !progressed {
			return nil
		}
	}
}

func (s *Service) findMissingParents(ctx context.Context, ownerID string, parentIDs []string) ([]string, error) {
	var missing []string
	for _, pid := range parentIDs {
		exists, err := s.store.HasCausalEntry(ctx, ownerID, pid)
		if err != nil {
			return nil, err
		}
		if !exists {
			missing = append(missing, pid)
		}
	}
	return missing, nil
}

func (s *Service) checkCausalCycle(ctx context.Context, entry *CausalEntry) error {
	for _, pid := range entry.ParentIDs {
		if pid == entry.EntryID {
			return errorf(ErrorCodeCausalCycleDetected, "causal entry %q references itself", entry.EntryID)
		}
	}
	visited := map[string]bool{entry.EntryID: true}
	queue := append([]string(nil), entry.ParentIDs...)
	depth := 0
	for len(queue) > 0 {
		if depth >= maxCycleDepth {
			return errorf(ErrorCodeCausalCycleDetected, "causal ancestry depth exceeded %d for %q", maxCycleDepth, entry.EntryID)
		}
		cur := queue[0]
		queue = queue[1:]
		if visited[cur] {
			continue
		}
		visited[cur] = true
		depth++

		var grandParents []string
		if parent, err := s.store.GetCausalEntry(ctx, entry.OwnerID, cur); err == nil {
			grandParents = parent.ParentIDs
		} else if fault.HasCode(err, ErrorCodeNotFound) {
			if pending, pErr := s.store.GetPendingCausal(ctx, entry.OwnerID, cur); pErr == nil {
				grandParents = pending.MissingParents
			} else if !fault.HasCode(pErr, ErrorCodeNotFound) {
				return pErr
			}
		} else {
			return err
		}
		for _, gp := range grandParents {
			if gp == entry.EntryID {
				return errorf(ErrorCodeCausalCycleDetected, "causal DAG cycle detected involving %q", entry.EntryID)
			}
			if !visited[gp] {
				queue = append(queue, gp)
			}
		}
	}
	return nil
}

func (s *Service) DetectWithholding(ctx context.Context, ownerID string) error {
	grace := time.Duration(s.cfg.WithholdingGrace)
	now := s.now().UTC()

	s.mu.Lock()
	for peerID, firstSeen := range s.gapFirstSeen {
		if now.Sub(firstSeen) >= grace {
			s.mu.Unlock()
			return errorf(ErrorCodeRelayWithholding, "persistent sender_seq gap from peer %q exceeded withholding_grace %s", peerID, grace)
		}
	}
	s.mu.Unlock()

	pending, err := s.store.ListPendingCausal(ctx, ownerID)
	if err != nil {
		return err
	}
	for i := range pending {
		recv, parseErr := time.Parse(time.RFC3339Nano, pending[i].ReceivedAt)
		if parseErr == nil && now.Sub(recv) >= grace {
			return errorf(ErrorCodeRelayWithholding, "unresolved parents for entry %q exceeded withholding_grace %s", pending[i].EntryID, grace)
		}
	}
	return nil
}

func isPermanentFrameError(err error) bool {
	code, ok := fault.CodeOf[ErrorCode](err)
	if !ok {
		return false
	}
	switch code {
	case ErrorCodeVerificationFailed,
		ErrorCodeCausalCycleDetected,
		ErrorCodeHLCDriftExceeded,
		ErrorCodeInvalidArgument,
		ErrorCodeForbidden,
		ErrorCodeVersionChainInvalid,
		ErrorCodeUnsupportedSuite:
		return true
	default:
		return false
	}
}

func (s *Service) persistRelayProgress(ctx context.Context, since int64) {
	s.mu.Lock()
	if since > s.lastRelaySeq {
		s.lastRelaySeq = since
	}
	s.mu.Unlock()
	if localCur, curErr := s.store.GetSyncCursor(ctx, s.identity.NodeID); curErr == nil {
		localCur.LastRelaySeq = since
		_ = s.store.UpsertSyncCursor(ctx, localCur)
	}
}

func (s *Service) SyncNow(ctx context.Context, ownerID string) (*SyncResult, error) {
	s.ensureHydrated(ctx)
	res := &SyncResult{}
	if s.relay != nil {
		s.mu.Lock()
		initialSince := s.lastRelaySeq
		since := initialSince
		s.mu.Unlock()
		frames, err := s.relay.Pull(ctx, s.relayGroupID, s.relayAuthKey, since, 512)
		s.recordRelayReachability(err == nil)
		if err != nil {
			return nil, err
		}
		res.PulledFrames = len(frames)
		for i := range frames {
			applied, err := s.IngestEnvelope(ctx, frames[i].Envelope)
			if err != nil {
				if fault.HasCode(err, ErrorCodeReplayDetected) || fault.HasCode(err, ErrorCodePeerRevoked) {
					if frames[i].RelaySeq > since {
						since = frames[i].RelaySeq
					}
					continue
				}
				if isPermanentFrameError(err) {
					senderNodeID := ""
					var keyEpoch int64
					if frames[i].Envelope != nil {
						senderNodeID = frames[i].Envelope.SenderNodeID
						keyEpoch = frames[i].Envelope.KeyEpoch
					}
					s.logger.WarnContext(
						ctx,
						"quarantining invalid mesh relay frame",
						"component", "mesh",
						"relay_seq", frames[i].RelaySeq,
						"sender_node_id", senderNodeID,
						"key_epoch", keyEpoch,
						"error", err,
					)
					if frames[i].RelaySeq > since {
						since = frames[i].RelaySeq
					}
					continue
				}
				if since > initialSince {
					s.persistRelayProgress(ctx, since)
				}
				return nil, err
			}
			if applied {
				res.AppliedCount++
			}
			if frames[i].RelaySeq > since {
				since = frames[i].RelaySeq
			}
		}
		s.persistRelayProgress(ctx, since)
		res.LastRelaySeq = since
	}
	pendingCount, err := s.store.CountPendingCausal(ctx, ownerID)
	if err != nil {
		return nil, err
	}
	res.PendingCount = pendingCount
	if err := s.DetectWithholding(ctx, ownerID); fault.HasCode(err, ErrorCodeRelayWithholding) {
		res.Withholding = true
	}
	return res, nil
}

func (s *Service) SignLeaseVote(ownerID, leaderNodeID string, fencingEpoch int64, leaseExpiresAt string) (LeaderSignature, error) {
	suite, err := s.crypto.SigningSuite(s.identity.SigAlg)
	if err != nil {
		return LeaderSignature{}, err
	}
	msg := CanonicalLeasePayload(ownerID, leaderNodeID, fencingEpoch, leaseExpiresAt)
	sig, err := suite.Sign(s.sigPriv, msg)
	if err != nil {
		return LeaderSignature{}, err
	}
	return LeaderSignature{
		NodeID:       s.identity.NodeID,
		SigAlg:       s.identity.SigAlg,
		SignatureB64: base64.StdEncoding.EncodeToString(sig),
	}, nil
}

func (s *Service) ResolveFailoverEpoch(ctx context.Context, ownerID string, requested int64) (int64, error) {
	if requested >= 1 {
		return requested, nil
	}
	existing, err := s.store.GetLeaderLease(ctx, ownerID)
	if err != nil {
		if fault.HasCode(err, ErrorCodeNotFound) {
			return 1, nil
		}
		return 0, err
	}
	return existing.FencingEpoch + 1, nil
}

func (s *Service) Failover(ctx context.Context, ownerID string, req *FailoverRequest) (*LeaderLease, error) {
	if req == nil || strings.TrimSpace(req.TargetNodeID) == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "target_node_id is required")
	}
	target, err := s.store.GetPeer(ctx, ownerID, req.TargetNodeID)
	if err != nil {
		return nil, err
	}
	if target.Status != PeerStatusActive {
		return nil, errorf(ErrorCodePeerRevoked, "cannot failover to non-active peer %q", req.TargetNodeID)
	}
	epoch, err := s.ResolveFailoverEpoch(ctx, ownerID, req.FencingEpoch)
	if err != nil {
		return nil, err
	}
	expiresAt := strings.TrimSpace(req.LeaseExpires)
	if expiresAt == "" {
		expiresAt = s.now().UTC().Add(time.Duration(s.cfg.LeaderLeaseTTL)).Format(time.RFC3339Nano)
	}
	lease := &LeaderLease{
		OwnerID:        ownerID,
		LeaderNodeID:   req.TargetNodeID,
		FencingEpoch:   epoch,
		LeaseExpiresAt: expiresAt,
	}
	if err := s.fencer.AcquireWithOwnerOverride(ctx, lease, req.OwnerSigAlg, req.OwnerSigB64); err != nil {
		return nil, err
	}
	return lease, nil
}

func (s *Service) ListPeers(ctx context.Context, ownerID string) ([]Peer, error) {
	return s.store.ListPeers(ctx, ownerID)
}

func (s *Service) ActivePeerEndpoints(ctx context.Context) ([]string, error) {
	return s.store.ListAllActivePeerEndpoints(ctx)
}

func (s *Service) recordRelayReachability(ok bool) {
	s.mu.Lock()
	s.relayChecked = true
	s.relayLastOK = ok
	s.mu.Unlock()
}

func (s *Service) nextKeyEpoch(ctx context.Context, ownerID string) (int64, error) {
	latest, err := s.store.LatestKeyEpoch(ctx, ownerID)
	if err != nil {
		if fault.HasCode(err, ErrorCodeNotFound) {
			return 1, nil
		}
		return 0, err
	}
	return latest.Epoch + 1, nil
}

func (s *Service) signOwnerPayload(sigAlg string, payload []byte) (resolvedAlg, sigB64 string, err error) {
	if len(s.ownerPriv) == 0 {
		return "", "", errorf(ErrorCodeVerificationFailed, "owner root private key is not available on this node")
	}
	resolvedAlg = strings.TrimSpace(sigAlg)
	if resolvedAlg == "" {
		resolvedAlg = s.identity.OwnerSigAlg
	}
	suite, err := s.crypto.SigningSuite(resolvedAlg)
	if err != nil {
		return "", "", err
	}
	sig, err := suite.Sign(s.ownerPriv, payload)
	if err != nil {
		return "", "", err
	}
	return resolvedAlg, base64.StdEncoding.EncodeToString(sig), nil
}

func (s *Service) Status(ctx context.Context, ownerID string) (*StatusSnapshot, error) {
	activePeers, err := s.store.ListActivePeers(ctx, ownerID)
	if err != nil {
		return nil, err
	}
	var currentEpoch int64
	cryptoSuite := CryptoSuiteX25519AES256GCM
	if ke, err := s.store.LatestKeyEpoch(ctx, ownerID); err == nil {
		currentEpoch = ke.Epoch
		if strings.TrimSpace(ke.CryptoSuite) != "" {
			cryptoSuite = ke.CryptoSuite
		}
	}
	var leaderNodeID string
	var fencingEpoch int64
	var leaseExpiresAt string
	if lease, err := s.store.GetLeaderLease(ctx, ownerID); err == nil {
		leaderNodeID = lease.LeaderNodeID
		fencingEpoch = lease.FencingEpoch
		leaseExpiresAt = lease.LeaseExpiresAt
	}
	_, isActive, _ := s.LeaderFencingEpoch(ctx)
	entries, err := s.store.ListCausalEntries(ctx, ownerID)
	if err != nil {
		return nil, err
	}
	pending, err := s.store.CountPendingCausal(ctx, ownerID)
	if err != nil {
		return nil, err
	}
	relayConfigured := strings.TrimSpace(s.cfg.RelayURL) != "" || s.relay != nil
	s.mu.Lock()
	relayReachable := relayConfigured && s.relayChecked && s.relayLastOK
	s.mu.Unlock()
	withholdingSuspected := fault.HasCode(s.DetectWithholding(ctx, ownerID), ErrorCodeRelayWithholding)
	return &StatusSnapshot{
		Enabled:              s.cfg.Enabled,
		NodeID:               s.identity.NodeID,
		NodeName:             s.cfg.NodeName,
		Role:                 s.cfg.Role,
		RelayGroupID:         s.relayGroupID,
		ActivePeers:          len(activePeers),
		CurrentEpoch:         currentEpoch,
		CryptoSuite:          cryptoSuite,
		LeaderNodeID:         leaderNodeID,
		FencingEpoch:         fencingEpoch,
		LeaseExpiresAt:       leaseExpiresAt,
		IsActiveLeader:       isActive && s.cfg.Enabled,
		CausalEntries:        len(entries),
		PendingEntries:       pending,
		RelayConfigured:      relayConfigured,
		RelayReachable:       relayReachable,
		WithholdingSuspected: withholdingSuspected,
	}, nil
}
