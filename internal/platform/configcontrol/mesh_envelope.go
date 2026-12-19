package configcontrol

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
)

const (
	StreamKindConfigGlobal = "config_global"
	GlobalEnvelopeDomain   = "aura-config-global-v1"
)

var hlcPattern = regexp.MustCompile(`^[0-9a-f]{16}-[0-9a-f]{4}-[a-zA-Z0-9._-]{1,64}$`)

type GlobalRevisionEnvelope struct {
	StreamKind     string `json:"stream_kind"`
	Revision       int64  `json:"revision"`
	ParentRevision int64  `json:"parent_revision"`
	MeshScope      string `json:"mesh_scope"`
	HLCTS          string `json:"hlc_ts"`
	PatchJSON      string `json:"patch_json"`
	SnapshotSHA256 string `json:"snapshot_sha256"`
	ActorPrincipal string `json:"actor_principal_id"`
	ActorDeviceID  string `json:"actor_device_id"`
	OwnerSigAlg    string `json:"owner_sig_alg"`
	OwnerSigB64    string `json:"owner_sig_b64"`
}

type HLCGenerator struct {
	mu      sync.Mutex
	nodeID  string
	lastMS  uint64
	logical uint16
}

func NewHLCGenerator(nodeID string) *HLCGenerator {
	var b strings.Builder
	for _, r := range strings.TrimSpace(nodeID) {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-' {
			b.WriteRune(r)
			if b.Len() == 64 {
				break
			}
		}
	}
	cleaned := b.String()
	if cleaned == "" {
		cleaned = "local"
	}
	return &HLCGenerator{nodeID: cleaned}
}

func (g *HLCGenerator) Next(now time.Time) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	var ms uint64
	if raw := now.UTC().UnixMilli(); raw > 0 {
		ms = uint64(raw)
	}
	switch {
	case ms > g.lastMS:
		g.lastMS = ms
		g.logical = 0
	case g.logical == math.MaxUint16:
		g.lastMS++
		g.logical = 0
	default:
		g.logical++
	}
	return fmt.Sprintf("%016x-%04x-%s", g.lastMS, g.logical, g.nodeID)
}

func ValidateHLCTS(ts string) error {
	if !hlcPattern.MatchString(strings.TrimSpace(ts)) {
		return errorf(ErrorCodeEnvelopeInvalid, "invalid canonical hlc_ts %q", ts)
	}
	return nil
}

func EnvelopeFromRevision(rev *Revision) *GlobalRevisionEnvelope {
	if rev == nil {
		return nil
	}
	return &GlobalRevisionEnvelope{
		StreamKind:     StreamKindConfigGlobal,
		Revision:       rev.Revision,
		ParentRevision: rev.ParentRevision,
		MeshScope:      rev.MeshScope,
		HLCTS:          rev.HLCTS,
		PatchJSON:      rev.PatchJSON,
		SnapshotSHA256: rev.SnapshotSHA256,
		ActorPrincipal: rev.ActorPrincipalID,
		ActorDeviceID:  rev.ActorDeviceID,
		OwnerSigAlg:    rev.OwnerSigAlg,
		OwnerSigB64:    rev.OwnerSigB64,
	}
}

func BuildGlobalEnvelopeSigningPayload(env *GlobalRevisionEnvelope) ([]byte, error) {
	if env == nil {
		return nil, errorf(ErrorCodeEnvelopeInvalid, "global revision envelope is required")
	}
	if env.StreamKind != StreamKindConfigGlobal {
		return nil, errorf(ErrorCodeEnvelopeInvalid, "unexpected stream_kind %q", env.StreamKind)
	}
	if env.MeshScope != MeshScopeGlobal {
		return nil, errorf(ErrorCodeMeshScopeViolation, "global envelope must have mesh_scope global")
	}
	if env.Revision <= 0 {
		return nil, errorf(ErrorCodeEnvelopeInvalid, "global envelope revision must be positive")
	}
	if env.ParentRevision < 0 {
		return nil, errorf(ErrorCodeEnvelopeInvalid, "global envelope parent_revision must be non-negative")
	}
	if strings.TrimSpace(env.ActorPrincipal) == "" {
		return nil, errorf(ErrorCodeEnvelopeInvalid, "global envelope actor_principal_id is required")
	}
	snapSHA := strings.ToLower(strings.TrimSpace(env.SnapshotSHA256))
	if len(snapSHA) != 64 {
		return nil, errorf(ErrorCodeEnvelopeInvalid, "global envelope snapshot_sha256 must be 64 hex characters")
	}
	if _, err := hex.DecodeString(snapSHA); err != nil {
		return nil, errorf(ErrorCodeEnvelopeInvalid, "global envelope snapshot_sha256 must be valid hex")
	}
	if err := ValidateHLCTS(env.HLCTS); err != nil {
		return nil, err
	}
	patchSum := sha256.Sum256([]byte(env.PatchJSON))
	patchSHA := hex.EncodeToString(patchSum[:])
	fields := []string{
		env.StreamKind,
		strconv.FormatInt(env.Revision, 10),
		strconv.FormatInt(env.ParentRevision, 10),
		env.MeshScope,
		env.HLCTS,
		patchSHA,
		snapSHA,
		env.ActorPrincipal,
		env.ActorDeviceID,
	}
	for _, f := range fields {
		if strings.ContainsRune(f, 0) {
			return nil, errorf(ErrorCodeEnvelopeInvalid, "envelope fields must not contain NUL bytes")
		}
	}
	var b bytes.Buffer
	b.WriteString(GlobalEnvelopeDomain)
	for _, f := range fields {
		b.WriteByte(0)
		b.WriteString(f)
	}
	return b.Bytes(), nil
}

type EnvelopeSigner interface {
	Algorithm() string
	Sign(payload []byte) ([]byte, error)
}

type Ed25519EnvelopeSigner struct {
	Priv ed25519.PrivateKey
}

func (s Ed25519EnvelopeSigner) Algorithm() string {
	return appdevice.KeyAlgEd25519
}

func (s Ed25519EnvelopeSigner) Sign(payload []byte) ([]byte, error) {
	if len(s.Priv) != ed25519.PrivateKeySize {
		return nil, errorf(ErrorCodeEnvelopeInvalid, "invalid ed25519 signing key")
	}
	return ed25519.Sign(s.Priv, payload), nil
}

func SignGlobalEnvelope(env *GlobalRevisionEnvelope, signer EnvelopeSigner) error {
	if signer == nil {
		return errorf(ErrorCodeEnvelopeInvalid, "envelope signer is required")
	}
	payload, err := BuildGlobalEnvelopeSigningPayload(env)
	if err != nil {
		return err
	}
	sig, err := signer.Sign(payload)
	if err != nil {
		return wrapError(ErrorCodeEnvelopeInvalid, "sign global revision envelope", err)
	}
	env.OwnerSigAlg = signer.Algorithm()
	env.OwnerSigB64 = base64.StdEncoding.EncodeToString(sig)
	return nil
}

func VerifyGlobalEnvelope(
	env *GlobalRevisionEnvelope,
	ownerPubAlg string,
	ownerPubB64 string,
	partitionCheck func(patchJSON string) error,
) error {
	if env == nil {
		return errorf(ErrorCodeEnvelopeInvalid, "global revision envelope is required")
	}
	if env.StreamKind != StreamKindConfigGlobal {
		return errorf(ErrorCodeEnvelopeInvalid, "global envelope stream_kind must be %q", StreamKindConfigGlobal)
	}
	if env.MeshScope != MeshScopeGlobal {
		return errorf(ErrorCodeMeshScopeViolation, "global envelope mesh_scope must be global")
	}
	if err := ValidateHLCTS(env.HLCTS); err != nil {
		return err
	}
	if strings.TrimSpace(env.OwnerSigAlg) == "" || strings.TrimSpace(env.OwnerSigB64) == "" {
		return errorf(ErrorCodeEnvelopeInvalid, "global revision envelope is unsigned")
	}
	if strings.TrimSpace(ownerPubAlg) == "" || strings.TrimSpace(ownerPubB64) == "" {
		return errorf(ErrorCodeEnvelopeInvalid, "owner public key algorithm and material are required")
	}
	if env.OwnerSigAlg != ownerPubAlg {
		return errorf(ErrorCodeEnvelopeInvalid, "envelope signature algorithm %q does not match owner key algorithm %q", env.OwnerSigAlg, ownerPubAlg)
	}
	if partitionCheck != nil {
		if err := partitionCheck(env.PatchJSON); err != nil {
			return err
		}
	}
	payload, err := BuildGlobalEnvelopeSigningPayload(env)
	if err != nil {
		return err
	}
	sigFormat := appdevice.SigFormatEd25519
	if env.OwnerSigAlg == appdevice.KeyAlgECDSAP256 {
		sigFormat = appdevice.SigFormatASN1DER
	}
	if err := appdevice.VerifyDeviceUnlockSignature(env.OwnerSigAlg, ownerPubB64, payload, sigFormat, env.OwnerSigB64); err != nil {
		return wrapError(ErrorCodeEnvelopeInvalid, "global revision envelope signature verification failed", err)
	}
	return nil
}

func (s *Store) GetGlobalEnvelope(ctx context.Context, revision int64) (*GlobalRevisionEnvelope, error) {
	rev, err := s.GetRevision(ctx, revision)
	if err != nil {
		return nil, err
	}
	if rev.MeshScope != MeshScopeGlobal {
		return nil, errorf(ErrorCodeMeshScopeViolation, "revision %d has mesh_scope %q and cannot be exported as a global envelope", rev.Revision, rev.MeshScope)
	}
	return EnvelopeFromRevision(rev), nil
}
