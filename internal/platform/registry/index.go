package registry

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/egress"
)

const (
	IndexSchemaVersion     = "aura.registry/v1"
	SignatureSchemaVersion = "aura.registry.sig/v1"
	indexSignatureDomain   = "aura.registry.index.v1\n"
	MaxSignatureBytes      = 4096
)

var sha256HexPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

type SignatureEnvelope struct {
	SchemaVersion   string `json:"schema_version"`
	Algorithm       string `json:"algorithm"`
	KeyID           string `json:"key_id"`
	IndexSHA256     string `json:"index_sha256"`
	SignatureBase64 string `json:"signature_base64"`
}

type Index struct {
	SchemaVersion string        `json:"schema_version"`
	RegistryID    string        `json:"registry_id"`
	Serial        uint64        `json:"serial"`
	GeneratedAt   time.Time     `json:"generated_at"`
	ExpiresAt     time.Time     `json:"expires_at"`
	Plugins       []PluginEntry `json:"plugins"`
	Skills        []SkillEntry  `json:"skills"`
}

type PluginToolSummary struct {
	Name string `json:"name"`
	Tier string `json:"tier"`
}

type PluginEntry struct {
	ID           string              `json:"id"`
	Name         string              `json:"name"`
	Description  string              `json:"description"`
	TrustTier    string              `json:"trust_tier"`
	Homepage     string              `json:"homepage,omitempty"`
	License      string              `json:"license,omitempty"`
	BackendKind  string              `json:"backend_kind"`
	AuthKind     string              `json:"auth_kind,omitempty"`
	Egress       []string            `json:"egress,omitempty"`
	Capabilities []string            `json:"capabilities,omitempty"`
	Tools        []PluginToolSummary `json:"tools,omitempty"`
	Versions     []VersionEntry      `json:"versions"`
}

type SkillEntry struct {
	ID                    string         `json:"id"`
	Name                  string         `json:"name"`
	Description           string         `json:"description"`
	TrustTier             string         `json:"trust_tier"`
	License               string         `json:"license,omitempty"`
	RequestedCapabilities []string       `json:"requested_capabilities,omitempty"`
	HasScripts            bool           `json:"has_scripts,omitempty"`
	Versions              []VersionEntry `json:"versions"`
}

type VersionEntry struct {
	Version        string              `json:"version"`
	ReleasedAt     time.Time           `json:"released_at"`
	MinAuraVersion string              `json:"min_aura_version,omitempty"`
	Yanked         bool                `json:"yanked,omitempty"`
	ContentDigest  string              `json:"content_digest"`
	Artifacts      map[string]Artifact `json:"artifacts"`
}

type Artifact struct {
	URL           string `json:"url"`
	SHA256        string `json:"sha256"`
	SizeBytes     int64  `json:"size_bytes"`
	ContentDigest string `json:"content_digest,omitempty"`
}

type ResolvedPlugin struct {
	Entry    PluginEntry
	Version  VersionEntry
	Artifact Artifact
	Platform string
}

func (r *ResolvedPlugin) ExpectedContentDigest() string {
	if r == nil {
		return ""
	}
	if r.Artifact.ContentDigest != "" {
		return r.Artifact.ContentDigest
	}
	return r.Version.ContentDigest
}

type ResolvedSkill struct {
	Entry    SkillEntry
	Version  VersionEntry
	Artifact Artifact
	Platform string
}

func (r *ResolvedSkill) ExpectedContentDigest() string {
	if r == nil {
		return ""
	}
	if r.Artifact.ContentDigest != "" {
		return r.Artifact.ContentDigest
	}
	return r.Version.ContentDigest
}

func SignIndex(rawIndex []byte, keyID string, priv ed25519.PrivateKey) ([]byte, error) {
	if !keyIDPattern.MatchString(keyID) {
		return nil, errorf(ErrorCodeInvalidConfig, "invalid key_id %q", keyID)
	}
	if len(priv) != ed25519.PrivateKeySize {
		return nil, errorf(ErrorCodeInvalidConfig, "invalid ed25519 private key size")
	}
	sum := sha256.Sum256(rawIndex)
	msg := make([]byte, len(indexSignatureDomain)+len(rawIndex))
	copy(msg, indexSignatureDomain)
	copy(msg[len(indexSignatureDomain):], rawIndex)
	sig := ed25519.Sign(priv, msg)
	env := SignatureEnvelope{
		SchemaVersion:   SignatureSchemaVersion,
		Algorithm:       AlgorithmEd25519,
		KeyID:           keyID,
		IndexSHA256:     hex.EncodeToString(sum[:]),
		SignatureBase64: base64.StdEncoding.EncodeToString(sig),
	}
	encoded, err := json.Marshal(env)
	if err != nil {
		return nil, errorf(ErrorCodeSignatureInvalid, "marshal signature envelope: %v", err)
	}
	return encoded, nil
}

func VerifyAndParseIndex(rawIndex, rawSig []byte, keys map[string]ed25519.PublicKey, allowedHosts []string, maxArchiveBytes int64, now time.Time) (*Index, error) {
	if len(rawSig) == 0 || len(rawSig) > MaxSignatureBytes {
		return nil, errorf(ErrorCodeSignatureInvalid, "signature envelope is empty or exceeds %d bytes", MaxSignatureBytes)
	}
	var env SignatureEnvelope
	if err := decodeStrictJSON(rawSig, &env); err != nil {
		return nil, errorf(ErrorCodeSignatureInvalid, "invalid signature envelope JSON")
	}
	if env.SchemaVersion != SignatureSchemaVersion {
		return nil, errorf(ErrorCodeSignatureInvalid, "unsupported signature schema_version %q", env.SchemaVersion)
	}
	if env.Algorithm != AlgorithmEd25519 {
		return nil, errorf(ErrorCodeSignatureInvalid, "unsupported signature algorithm %q", env.Algorithm)
	}
	if !sha256HexPattern.MatchString(env.IndexSHA256) {
		return nil, errorf(ErrorCodeSignatureInvalid, "invalid index_sha256 in signature envelope")
	}
	sum := sha256.Sum256(rawIndex)
	gotHex := hex.EncodeToString(sum[:])
	if subtle.ConstantTimeCompare([]byte(gotHex), []byte(env.IndexSHA256)) != 1 {
		return nil, errorf(ErrorCodeSignatureInvalid, "index_sha256 does not match raw index bytes")
	}
	pub, ok := keys[env.KeyID]
	if !ok {
		return nil, errorf(ErrorCodeKeyUnknown, "unknown registry signing key %q", env.KeyID)
	}
	sigBytes, err := base64.StdEncoding.DecodeString(env.SignatureBase64)
	if err != nil || len(sigBytes) != ed25519.SignatureSize {
		return nil, errorf(ErrorCodeSignatureInvalid, "malformed ed25519 signature bytes")
	}
	msg := make([]byte, len(indexSignatureDomain)+len(rawIndex))
	copy(msg, indexSignatureDomain)
	copy(msg[len(indexSignatureDomain):], rawIndex)
	if !ed25519.Verify(pub, msg, sigBytes) {
		return nil, errorf(ErrorCodeSignatureInvalid, "ed25519 signature verification failed")
	}

	var idx Index
	if err := decodeStrictJSON(rawIndex, &idx); err != nil {
		return nil, errorf(ErrorCodeIndexInvalid, "invalid registry index JSON")
	}
	if err := validateIndex(&idx, allowedHosts, maxArchiveBytes, now); err != nil {
		return nil, err
	}
	return &idx, nil
}

func decodeStrictJSON(raw []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return errors.New("unexpected trailing tokens")
	}
	return nil
}

func validateIndex(idx *Index, allowedHosts []string, maxArchiveBytes int64, now time.Time) error {
	if idx.SchemaVersion != IndexSchemaVersion {
		return errorf(ErrorCodeIndexInvalid, "unsupported index schema_version %q", idx.SchemaVersion)
	}
	if strings.TrimSpace(idx.RegistryID) == "" {
		return errorf(ErrorCodeIndexInvalid, "registry_id must not be empty")
	}
	if idx.Serial < 1 {
		return errorf(ErrorCodeIndexInvalid, "serial must be >= 1")
	}
	if idx.GeneratedAt.IsZero() || idx.ExpiresAt.IsZero() || !idx.ExpiresAt.After(idx.GeneratedAt) {
		return errorf(ErrorCodeIndexInvalid, "expires_at must be strictly after generated_at")
	}
	if !now.Before(idx.ExpiresAt) {
		return errorf(ErrorCodeIndexExpired, "registry index expired at %s", idx.ExpiresAt.UTC().Format(time.RFC3339))
	}

	allowed := make(map[string]struct{}, len(allowedHosts))
	for _, h := range allowedHosts {
		allowed[strings.ToLower(strings.TrimSpace(h))] = struct{}{}
	}
	if maxArchiveBytes <= 0 {
		maxArchiveBytes = DefaultMaxArchiveBytes
	}

	seenPlugins := make(map[string]struct{}, len(idx.Plugins))
	for i := range idx.Plugins {
		p := &idx.Plugins[i]
		if !ValidPluginID(p.ID) {
			return errorf(ErrorCodeIndexInvalid, "invalid plugin id %q", p.ID)
		}
		if _, dup := seenPlugins[p.ID]; dup {
			return errorf(ErrorCodeIndexInvalid, "duplicate plugin id %q", p.ID)
		}
		seenPlugins[p.ID] = struct{}{}
		if !validTrustTier(p.TrustTier) {
			return errorf(ErrorCodeIndexInvalid, "invalid trust_tier %q for plugin %q", p.TrustTier, p.ID)
		}
		if err := validateVersions(p.ID, p.Versions, allowed, maxArchiveBytes); err != nil {
			return err
		}
	}

	seenSkills := make(map[string]struct{}, len(idx.Skills))
	for i := range idx.Skills {
		s := &idx.Skills[i]
		if !ValidSkillID(s.ID) {
			return errorf(ErrorCodeIndexInvalid, "invalid skill id %q", s.ID)
		}
		if _, dup := seenSkills[s.ID]; dup {
			return errorf(ErrorCodeIndexInvalid, "duplicate skill id %q", s.ID)
		}
		seenSkills[s.ID] = struct{}{}
		if !validTrustTier(s.TrustTier) {
			return errorf(ErrorCodeIndexInvalid, "invalid trust_tier %q for skill %q", s.TrustTier, s.ID)
		}
		if err := validateVersions(s.ID, s.Versions, allowed, maxArchiveBytes); err != nil {
			return err
		}
	}
	return nil
}

func validTrustTier(tier string) bool {
	return tier == "official" || tier == "verified"
}

func validateVersions(id string, versions []VersionEntry, allowed map[string]struct{}, maxArchiveBytes int64) error {
	if len(versions) == 0 {
		return errorf(ErrorCodeIndexInvalid, "entry %q must list at least one version", id)
	}
	seenVer := make(map[string]struct{}, len(versions))
	for i := range versions {
		v := &versions[i]
		if !ValidSemVer(v.Version) {
			return errorf(ErrorCodeIndexInvalid, "invalid version %q for %q", v.Version, id)
		}
		if _, dup := seenVer[v.Version]; dup {
			return errorf(ErrorCodeIndexInvalid, "duplicate version %q for %q", v.Version, id)
		}
		seenVer[v.Version] = struct{}{}
		if !sha256HexPattern.MatchString(v.ContentDigest) {
			return errorf(ErrorCodeIndexInvalid, "invalid content_digest for %s@%s", id, v.Version)
		}
		if len(v.Artifacts) == 0 {
			return errorf(ErrorCodeIndexInvalid, "version %s@%s has no artifacts", id, v.Version)
		}
		for platform, art := range v.Artifacts {
			if strings.TrimSpace(platform) == "" {
				return errorf(ErrorCodeIndexInvalid, "empty platform key for %s@%s", id, v.Version)
			}
			if err := egress.ValidateDestinationShape(art.URL); err != nil {
				return errorf(ErrorCodeIndexInvalid, "invalid artifact url for %s@%s (%s)", id, v.Version, platform)
			}
			u, err := url.Parse(art.URL)
			if err != nil {
				return errorf(ErrorCodeIndexInvalid, "invalid artifact url for %s@%s (%s)", id, v.Version, platform)
			}
			if _, ok := allowed[strings.ToLower(u.Hostname())]; !ok {
				return errorf(ErrorCodeIndexInvalid, "artifact host %q not in allowed_download_hosts for %s@%s", u.Hostname(), id, v.Version)
			}
			if !sha256HexPattern.MatchString(art.SHA256) {
				return errorf(ErrorCodeIndexInvalid, "invalid artifact sha256 for %s@%s (%s)", id, v.Version, platform)
			}
			if art.ContentDigest != "" && !sha256HexPattern.MatchString(art.ContentDigest) {
				return errorf(ErrorCodeIndexInvalid, "invalid artifact content_digest for %s@%s (%s)", id, v.Version, platform)
			}
			if art.SizeBytes < 1 || art.SizeBytes > maxArchiveBytes {
				return errorf(ErrorCodeIndexInvalid, "artifact size_bytes out of range for %s@%s (%s)", id, v.Version, platform)
			}
		}
	}
	return nil
}

func ResolvePlugin(idx *Index, rawRef, goos, goarch string) (*ResolvedPlugin, error) {
	if idx == nil {
		return nil, errorf(ErrorCodeIndexInvalid, "registry index is nil")
	}
	id, wantVer, err := ParseRef(rawRef, KindPlugin)
	if err != nil {
		return nil, err
	}
	for i := range idx.Plugins {
		if idx.Plugins[i].ID == id {
			ver, art, plat, err := resolveVersion(id, idx.Plugins[i].Versions, wantVer, goos, goarch)
			if err != nil {
				return nil, err
			}
			return &ResolvedPlugin{Entry: idx.Plugins[i], Version: ver, Artifact: art, Platform: plat}, nil
		}
	}
	return nil, errorf(ErrorCodeArtifactNotFound, "plugin %q not found in registry", id)
}

func ResolveSkill(idx *Index, rawRef, goos, goarch string) (*ResolvedSkill, error) {
	if idx == nil {
		return nil, errorf(ErrorCodeIndexInvalid, "registry index is nil")
	}
	id, wantVer, err := ParseRef(rawRef, KindSkill)
	if err != nil {
		return nil, err
	}
	for i := range idx.Skills {
		if idx.Skills[i].ID == id {
			ver, art, plat, err := resolveVersion(id, idx.Skills[i].Versions, wantVer, goos, goarch)
			if err != nil {
				return nil, err
			}
			return &ResolvedSkill{Entry: idx.Skills[i], Version: ver, Artifact: art, Platform: plat}, nil
		}
	}
	return nil, errorf(ErrorCodeArtifactNotFound, "skill %q not found in registry", id)
}

func resolveVersion(id string, versions []VersionEntry, wantVer, goos, goarch string) (VersionEntry, Artifact, string, error) {
	platformKey := goos + "-" + goarch
	if wantVer != "" {
		for i := range versions {
			if versions[i].Version != wantVer {
				continue
			}
			if versions[i].Yanked {
				return VersionEntry{}, Artifact{}, "", errorf(ErrorCodeArtifactYanked, "version %s of %s is yanked and cannot be installed from the registry", wantVer, id)
			}
			art, plat, ok := selectPlatformArtifact(versions[i].Artifacts, platformKey)
			if !ok {
				return VersionEntry{}, Artifact{}, "", errorf(ErrorCodePlatformUnsupported, "%s@%s has no artifact for %s", id, wantVer, platformKey)
			}
			return versions[i], art, plat, nil
		}
		return VersionEntry{}, Artifact{}, "", errorf(ErrorCodeArtifactNotFound, "version %s of %s not found in registry", wantVer, id)
	}

	var best *VersionEntry
	var bestArt Artifact
	var bestPlat string
	hasNonYanked := false

	for i := range versions {
		v := &versions[i]
		if v.Yanked {
			continue
		}
		hasNonYanked = true
		art, plat, ok := selectPlatformArtifact(v.Artifacts, platformKey)
		if !ok {
			continue
		}
		if best == nil {
			best, bestArt, bestPlat = v, art, plat
			continue
		}
		cmp, err := CompareSemVer(v.Version, best.Version)
		if err != nil {
			return VersionEntry{}, Artifact{}, "", err
		}
		if cmp > 0 {
			best, bestArt, bestPlat = v, art, plat
		}
	}
	if best != nil {
		return *best, bestArt, bestPlat, nil
	}
	if hasNonYanked {
		return VersionEntry{}, Artifact{}, "", errorf(ErrorCodePlatformUnsupported, "%s has no compatible artifact for %s", id, platformKey)
	}
	return VersionEntry{}, Artifact{}, "", errorf(ErrorCodeArtifactNotFound, "no installable non-yanked versions of %s found in registry", id)
}

func selectPlatformArtifact(artifacts map[string]Artifact, platformKey string) (Artifact, string, bool) {
	if art, ok := artifacts[platformKey]; ok {
		return art, platformKey, true
	}
	if art, ok := artifacts["any"]; ok {
		return art, "any", true
	}
	return Artifact{}, "", false
}
