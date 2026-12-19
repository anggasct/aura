package archive

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
)

const (
	FormatVersion   = "aura-archive.v1"
	EnvelopeVersion = "aura-envelope.v1"
	HashAlgSHA256   = "sha256"
	PayloadAEADAlg  = "aes-256-gcm-chunked"

	StreamSessions               = "sessions.jsonl"
	StreamEvents                 = "events.jsonl"
	StreamArtifactRefs           = "artifact_refs.jsonl"
	StreamMemoryDocuments        = "memory_documents.jsonl"
	StreamProfileFacts           = "profile_facts.jsonl"
	StreamProfileEvidence        = "profile_evidence.jsonl"
	StreamGoals                  = "goals.jsonl"
	StreamGoalEnvelopes          = "goal_envelopes.jsonl"
	StreamGoalPlans              = "goal_plans.jsonl"
	StreamTombstones             = "tombstones.jsonl"
	StreamProfileForgetTombstone = "profile_forget_tombstones.jsonl"
	StreamPlaybooks              = "playbooks.jsonl"

	ManifestFileName = "manifest.json"
	BlobsDirName     = "blobs"

	TargetKindSession        = "session"
	TargetKindMemoryDocument = "memory_document"
	TargetKindProfileFact    = "profile_fact"
	TargetKindArtifact       = "artifact"
	TargetKindEntity         = "entity"
	TargetKindPlaybook       = "playbook"

	ActionExport         = "export"
	ActionVerify         = "verify"
	ActionImport         = "import"
	ActionRewrap         = "rewrap"
	ActionForget         = "forget"
	ActionRebuildIndices = "rebuild_indices"
)

var genesisTombstoneHash = strings.Repeat("0", 64)

func mandatoryStreamNames() []string {
	return []string{
		StreamArtifactRefs,
		StreamEvents,
		StreamGoalEnvelopes,
		StreamGoalPlans,
		StreamGoals,
		StreamMemoryDocuments,
		StreamProfileEvidence,
		StreamProfileFacts,
		StreamSessions,
		StreamTombstones,
	}
}

func validTargetKind(kind string) bool {
	switch kind {
	case TargetKindSession, TargetKindMemoryDocument, TargetKindProfileFact,
		TargetKindArtifact, TargetKindEntity, TargetKindPlaybook:
		return true
	default:
		return false
	}
}

func validAuditAction(action string) bool {
	switch action {
	case ActionExport, ActionVerify, ActionImport, ActionRewrap, ActionForget, ActionRebuildIndices:
		return true
	default:
		return false
	}
}

type ManifestStream struct {
	Name        string `json:"name"`
	RecordCount int64  `json:"record_count"`
	SHA256      string `json:"sha256"`
	ByteSize    int64  `json:"byte_size"`
}

type ManifestArtifact struct {
	SHA256    string `json:"sha256"`
	MediaType string `json:"media_type"`
	ByteSize  int64  `json:"byte_size"`
}

type Manifest struct {
	FormatVersion            string             `json:"format_version"`
	ArchiveID                string             `json:"archive_id"`
	OwnerID                  string             `json:"owner_id"`
	CreatedAt                string             `json:"created_at"`
	HashAlg                  string             `json:"hash_alg"`
	SigAlg                   string             `json:"sig_alg"`
	SignerKeyID              string             `json:"signer_key_id"`
	Streams                  []ManifestStream   `json:"streams"`
	Artifacts                []ManifestArtifact `json:"artifacts"`
	TombstoneChainHeadSHA256 string             `json:"tombstone_chain_head_sha256"`
	ManifestSignatureB64     string             `json:"manifest_signature_b64,omitempty"`
}

type Envelope struct {
	EnvelopeVersion       string `json:"envelope_version"`
	EncAlg                string `json:"enc_alg"`
	KDFAlg                string `json:"kdf_alg"`
	KDFSaltB64            string `json:"kdf_salt_b64"`
	RecipientKeyID        string `json:"recipient_key_id"`
	KEMEphemeralPubB64    string `json:"kem_ephemeral_pub_b64,omitempty"`
	KEMCiphertextB64      string `json:"kem_ciphertext_b64,omitempty"`
	WrapNonceB64          string `json:"wrap_nonce_b64"`
	WrappedDEKB64         string `json:"wrapped_dek_b64"`
	PayloadAEADAlg        string `json:"payload_aead_alg"`
	ChunkSize             int    `json:"chunk_size"`
	PayloadNoncePrefixB64 string `json:"payload_nonce_prefix_b64"`
	CiphertextSHA256      string `json:"ciphertext_sha256"`
	InnerManifestSHA256   string `json:"inner_manifest_sha256"`
	SigAlg                string `json:"sig_alg"`
	SignerKeyID           string `json:"signer_key_id"`
	SignatureB64          string `json:"signature_b64,omitempty"`
}

type Tombstone struct {
	ID                  string `json:"id"`
	OwnerID             string `json:"owner_id"`
	Seq                 int64  `json:"seq"`
	TargetKind          string `json:"target_kind"`
	TargetID            string `json:"target_id"`
	Reason              string `json:"reason"`
	PrevTombstoneSHA256 string `json:"prev_tombstone_sha256"`
	EntrySHA256         string `json:"entry_sha256"`
	SigAlg              string `json:"sig_alg"`
	SignerKeyID         string `json:"signer_key_id"`
	SignatureB64        string `json:"signature_b64"`
	CreatedAt           string `json:"created_at"`
}

type tombstoneHashFields struct {
	CreatedAt  string `json:"created_at"`
	ID         string `json:"id"`
	OwnerID    string `json:"owner_id"`
	Reason     string `json:"reason"`
	Seq        int64  `json:"seq"`
	TargetID   string `json:"target_id"`
	TargetKind string `json:"target_kind"`
}

type AuditLogEntry struct {
	ID             string `json:"id"`
	OwnerID        string `json:"owner_id"`
	Action         string `json:"action"`
	ArchiveID      string `json:"archive_id"`
	ManifestSHA256 string `json:"manifest_sha256"`
	CryptoSuite    string `json:"crypto_suite"`
	RecordCount    int64  `json:"record_count"`
	ArtifactCount  int64  `json:"artifact_count"`
	CreatedAt      string `json:"created_at"`
}

func CanonicalJSON(v any) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, wrapError(ErrorCodeCryptoFailed, "failed to encode canonical JSON", err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var generic any
	if err := dec.Decode(&generic); err != nil {
		return nil, wrapError(ErrorCodeCryptoFailed, "failed to normalize canonical JSON", err)
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(generic); err != nil {
		return nil, wrapError(ErrorCodeCryptoFailed, "failed to serialize canonical JSON", err)
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

func ComputeTombstoneHash(prevHash string, t *Tombstone) (string, error) {
	if t == nil {
		return "", errorf(ErrorCodeInvalidArgument, "tombstone must not be nil")
	}
	fields := tombstoneHashFields{
		CreatedAt:  t.CreatedAt,
		ID:         t.ID,
		OwnerID:    t.OwnerID,
		Reason:     t.Reason,
		Seq:        t.Seq,
		TargetID:   t.TargetID,
		TargetKind: t.TargetKind,
	}
	canonical, err := CanonicalJSON(fields)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	_, _ = h.Write([]byte(prevHash))
	_, _ = h.Write(canonical)
	return hex.EncodeToString(h.Sum(nil)), nil
}

func ManifestSigningBytes(m *Manifest) ([]byte, error) {
	if m == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "manifest must not be nil")
	}
	unsigned := *m
	unsigned.ManifestSignatureB64 = ""
	return CanonicalJSON(unsigned)
}

func DEKWrapAAD(envelopeVersion, encAlg, recipientKeyID, innerManifestSHA256 string) []byte {
	return []byte(envelopeVersion + "|" + encAlg + "|" + recipientKeyID + "|" + innerManifestSHA256)
}

func EnvelopeHeaderPrefixSHA256(e *Envelope) ([32]byte, error) {
	if e == nil {
		return [32]byte{}, errorf(ErrorCodeInvalidArgument, "envelope must not be nil")
	}
	prefix := struct {
		ChunkSize             int    `json:"chunk_size"`
		EncAlg                string `json:"enc_alg"`
		EnvelopeVersion       string `json:"envelope_version"`
		InnerManifestSHA256   string `json:"inner_manifest_sha256"`
		KDFAlg                string `json:"kdf_alg"`
		PayloadAEADAlg        string `json:"payload_aead_alg"`
		PayloadNoncePrefixB64 string `json:"payload_nonce_prefix_b64"`
	}{
		ChunkSize:             e.ChunkSize,
		EncAlg:                e.EncAlg,
		EnvelopeVersion:       e.EnvelopeVersion,
		InnerManifestSHA256:   e.InnerManifestSHA256,
		KDFAlg:                e.KDFAlg,
		PayloadAEADAlg:        e.PayloadAEADAlg,
		PayloadNoncePrefixB64: e.PayloadNoncePrefixB64,
	}
	raw, err := CanonicalJSON(prefix)
	if err != nil {
		return [32]byte{}, err
	}
	return sha256.Sum256(raw), nil
}

func EnvelopeSigningBytes(e *Envelope) ([]byte, error) {
	if e == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "envelope must not be nil")
	}
	unsigned := *e
	unsigned.SignatureB64 = ""
	return CanonicalJSON(unsigned)
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
