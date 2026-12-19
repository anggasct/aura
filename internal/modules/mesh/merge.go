package mesh

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"maps"
	"strconv"
	"strings"
	"sync"
)

const (
	StreamEvent            = "event"
	StreamSession          = "session"
	StreamMemory           = "memory"
	StreamProfile          = "profile"
	StreamGoal             = "goal"
	StreamTombstone        = "tombstone"
	StreamConstitution     = "constitution"
	StreamDelegation       = "delegation"
	StreamEstatePolicy     = "estate_policy"
	StreamTrustLadderState = "trust_ladder_state"
	StreamAccessCircle     = "access_circle"
)

func ValidStreamKind(kind string) bool {
	switch kind {
	case StreamEvent, StreamSession, StreamMemory, StreamProfile, StreamGoal,
		StreamTombstone, StreamConstitution, StreamDelegation,
		StreamEstatePolicy, StreamTrustLadderState, StreamAccessCircle:
		return true
	default:
		return false
	}
}

type MutationPayload struct {
	TargetID          string          `json:"target_id"`
	TargetKind        string          `json:"target_kind,omitempty"`
	BlobSHA256        string          `json:"blob_sha256,omitempty"`
	Version           int64           `json:"version,omitempty"`
	PrevVersionSHA256 string          `json:"prev_version_sha256,omitempty"`
	VersionSHA256     string          `json:"version_sha256,omitempty"`
	OwnerSigAlg       string          `json:"owner_sig_alg,omitempty"`
	OwnerSigB64       string          `json:"owner_sig_b64,omitempty"`
	Revoked           bool            `json:"revoked,omitempty"`
	Deleted           bool            `json:"deleted,omitempty"`
	Data              json.RawMessage `json:"data,omitempty"`
}

func CanonicalVersionChainPayload(streamKind, ownerID, targetID string, version int64, prevVersionSHA256, versionSHA256 string) []byte {
	return lengthPrefixedBytes(
		"mesh.version-chain.v1",
		streamKind,
		ownerID,
		targetID,
		strconv.FormatInt(version, 10),
		prevVersionSHA256,
		versionSHA256,
	)
}

type AppendOnlyRecord struct {
	EntryID    string          `json:"entry_id"`
	StreamKind string          `json:"stream_kind"`
	TargetID   string          `json:"target_id"`
	Data       json.RawMessage `json:"data"`
}

type LWWRecord struct {
	TargetID     string          `json:"target_id"`
	StreamKind   string          `json:"stream_kind"`
	HLCTS        string          `json:"hlc_ts"`
	OriginNodeID string          `json:"origin_node_id"`
	Data         json.RawMessage `json:"data"`
}

type VersionedRecord struct {
	TargetID      string          `json:"target_id"`
	StreamKind    string          `json:"stream_kind"`
	Version       int64           `json:"version"`
	VersionSHA256 string          `json:"version_sha256"`
	Data          json.RawMessage `json:"data"`
}

type DerivedIndexRefresher interface {
	RefreshDerivedIndices(ctx context.Context, ownerID, streamKind, targetID string) error
}

type StateApplier interface {
	ApplyCausalMutation(ctx context.Context, entry *CausalEntry, payload *MutationPayload) error
}

type MergeState struct {
	mu          sync.RWMutex
	crypto      *CryptoRegistry
	ownerSigAlg string
	ownerPubKey []byte

	appendOnly  map[string]AppendOnlyRecord
	lww         map[string]LWWRecord
	versioned   map[string]VersionedRecord
	tombstones  map[string]bool
	revocations map[string]bool
}

func NewMergeState(crypto *CryptoRegistry, ownerSigAlg string, ownerPubKey []byte) *MergeState {
	if crypto == nil {
		crypto = NewDefaultCryptoRegistry()
	}
	return &MergeState{
		crypto:      crypto,
		ownerSigAlg: ownerSigAlg,
		ownerPubKey: append([]byte(nil), ownerPubKey...),
		appendOnly:  make(map[string]AppendOnlyRecord),
		lww:         make(map[string]LWWRecord),
		versioned:   make(map[string]VersionedRecord),
		tombstones:  make(map[string]bool),
		revocations: make(map[string]bool),
	}
}

func (m *MergeState) ApplyCausalMutation(_ context.Context, entry *CausalEntry, payload *MutationPayload) error {
	if entry == nil || payload == nil {
		return errorf(ErrorCodeInvalidArgument, "causal entry and payload are required")
	}
	if !ValidStreamKind(entry.StreamKind) {
		return errorf(ErrorCodeInvalidArgument, "unsupported stream_kind %q", entry.StreamKind)
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	switch entry.StreamKind {
	case StreamConstitution, StreamEstatePolicy, StreamTrustLadderState:
		return m.applyVersionChainLocked(entry, payload)
	case StreamTombstone:
		return m.applyTombstoneLocked(payload)
	case StreamDelegation:
		return m.applyDelegationLocked(entry, payload)
	case StreamEvent, StreamSession:
		m.applyAppendOnlyLocked(entry, payload)
		return nil
	case StreamMemory, StreamProfile, StreamGoal, StreamAccessCircle:
		return m.applyLWWLocked(entry, payload)
	default:
		return errorf(ErrorCodeInvalidArgument, "unsupported stream_kind %q", entry.StreamKind)
	}
}

func (m *MergeState) applyVersionChainLocked(entry *CausalEntry, payload *MutationPayload) error {
	if strings.TrimSpace(payload.TargetID) == "" {
		return errorf(ErrorCodeVersionChainInvalid, "%s update requires non-empty target_id", entry.StreamKind)
	}
	if payload.Version < 1 || strings.TrimSpace(payload.VersionSHA256) == "" {
		return errorf(ErrorCodeVersionChainInvalid, "%s update requires version >= 1 and version_sha256", entry.StreamKind)
	}
	expectedDigest := sha256Hex(payload.Data)
	if payload.VersionSHA256 != expectedDigest {
		return errorf(ErrorCodeVersionChainInvalid, "%s version_sha256 does not match payload data", entry.StreamKind)
	}
	if len(m.ownerPubKey) == 0 {
		return errorf(ErrorCodeVerificationFailed, "owner public key is required to verify %s updates", entry.StreamKind)
	}
	sigAlg := payload.OwnerSigAlg
	if sigAlg == "" {
		sigAlg = m.ownerSigAlg
	}
	suite, err := m.crypto.SigningSuite(sigAlg)
	if err != nil {
		return err
	}
	sigBytes, err := base64.StdEncoding.DecodeString(payload.OwnerSigB64)
	if err != nil {
		return wrapError(ErrorCodeVerificationFailed, "invalid owner signature encoding", err)
	}
	msg := CanonicalVersionChainPayload(entry.StreamKind, entry.OwnerID, payload.TargetID, payload.Version, payload.PrevVersionSHA256, payload.VersionSHA256)
	if err := suite.Verify(m.ownerPubKey, msg, sigBytes); err != nil {
		return wrapError(ErrorCodeVerificationFailed, "owner signature verification failed on "+entry.StreamKind, err)
	}

	key := entry.StreamKind + ":" + payload.TargetID
	cur, exists := m.versioned[key]
	if !exists {
		if payload.Version != 1 || payload.PrevVersionSHA256 != "" {
			return errorf(ErrorCodeVersionChainInvalid, "%s genesis requires version=1 and empty prev_version_sha256 (got version=%d)", entry.StreamKind, payload.Version)
		}
	} else {
		if payload.Version == cur.Version && payload.VersionSHA256 == cur.VersionSHA256 {
			return nil
		}
		if payload.Version != cur.Version+1 {
			return errorf(ErrorCodeVersionChainInvalid, "%s version %d must be strictly next version %d", entry.StreamKind, payload.Version, cur.Version+1)
		}
		if payload.PrevVersionSHA256 != cur.VersionSHA256 {
			return errorf(ErrorCodeVersionChainInvalid, "%s prev_version_sha256 mismatch (got %s, want %s)", entry.StreamKind, payload.PrevVersionSHA256, cur.VersionSHA256)
		}
	}
	m.versioned[key] = VersionedRecord{
		TargetID:      payload.TargetID,
		StreamKind:    entry.StreamKind,
		Version:       payload.Version,
		VersionSHA256: payload.VersionSHA256,
		Data:          append(json.RawMessage(nil), payload.Data...),
	}
	return nil
}

func normalizeTombstoneStream(targetKind string) string {
	switch strings.TrimSpace(targetKind) {
	case "memory_document":
		return StreamMemory
	case "profile_fact":
		return StreamProfile
	default:
		return strings.TrimSpace(targetKind)
	}
}

func (m *MergeState) applyTombstoneLocked(payload *MutationPayload) error {
	targetID := strings.TrimSpace(payload.TargetID)
	stream := normalizeTombstoneStream(payload.TargetKind)
	if targetID == "" || stream == "" {
		return errorf(ErrorCodeInvalidArgument, "tombstone requires both target_kind and target_id")
	}
	tombKey := stream + ":" + targetID
	m.tombstones[tombKey] = true

	delete(m.lww, tombKey)
	for k, rec := range m.appendOnly {
		if rec.StreamKind == stream && rec.TargetID == targetID {
			delete(m.appendOnly, k)
		}
	}
	return nil
}

func (m *MergeState) applyDelegationLocked(entry *CausalEntry, payload *MutationPayload) error {
	if strings.TrimSpace(payload.TargetID) == "" {
		return errorf(ErrorCodeInvalidArgument, "delegation target_id must not be empty")
	}
	if payload.Revoked {
		m.revocations[payload.TargetID] = true
		delete(m.lww, StreamDelegation+":"+payload.TargetID)
		return nil
	}
	if m.revocations[payload.TargetID] {
		return nil
	}
	return m.applyLWWLocked(entry, payload)
}

func (m *MergeState) applyAppendOnlyLocked(entry *CausalEntry, payload *MutationPayload) {
	targetKey := entry.StreamKind + ":" + payload.TargetID
	if m.tombstones[targetKey] {
		return
	}
	key := entry.StreamKind + ":" + entry.EntryID
	if _, exists := m.appendOnly[key]; !exists {
		m.appendOnly[key] = AppendOnlyRecord{
			EntryID:    entry.EntryID,
			StreamKind: entry.StreamKind,
			TargetID:   payload.TargetID,
			Data:       append(json.RawMessage(nil), payload.Data...),
		}
	}
}

func (m *MergeState) applyLWWLocked(entry *CausalEntry, payload *MutationPayload) error {
	if strings.TrimSpace(payload.TargetID) == "" {
		return errorf(ErrorCodeInvalidArgument, "LWW target_id must not be empty")
	}
	key := entry.StreamKind + ":" + payload.TargetID
	if m.tombstones[key] {
		return nil
	}
	cur, exists := m.lww[key]
	if exists {
		cmp := CompareHLC(entry.HLCTS, cur.HLCTS)
		if cmp < 0 || (cmp == 0 && entry.OriginNodeID <= cur.OriginNodeID) {
			return nil
		}
	}
	m.lww[key] = LWWRecord{
		TargetID:     payload.TargetID,
		StreamKind:   entry.StreamKind,
		HLCTS:        entry.HLCTS,
		OriginNodeID: entry.OriginNodeID,
		Data:         append(json.RawMessage(nil), payload.Data...),
	}
	return nil
}

type MergeSnapshot struct {
	AppendOnly  map[string]AppendOnlyRecord `json:"append_only"`
	LWW         map[string]LWWRecord        `json:"lww"`
	Versioned   map[string]VersionedRecord  `json:"versioned"`
	Tombstones  map[string]bool             `json:"tombstones"`
	Revocations map[string]bool             `json:"revocations"`
}

func (m *MergeState) Snapshot() MergeSnapshot {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return MergeSnapshot{
		AppendOnly:  maps.Clone(m.appendOnly),
		LWW:         maps.Clone(m.lww),
		Versioned:   maps.Clone(m.versioned),
		Tombstones:  maps.Clone(m.tombstones),
		Revocations: maps.Clone(m.revocations),
	}
}
