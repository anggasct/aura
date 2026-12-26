package constitution

import (
	"bytes"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/anggasct/aura/internal/platform/storage"
)

const (
	SigAlgEd25519               = "ed25519"
	SigAlgECDSAP256             = "ecdsa_p256"
	SigAlgMLDSA65               = "ml_dsa_65"
	maxConstitutionKeyFileBytes = 4 << 20
	constitutionKeysLockFile    = "keys.json.lock"
)

type SignatureProvider interface {
	Algorithm() string
	Sign(privateKey, message []byte) ([]byte, error)
	Verify(publicKey, message, signature []byte) error
}

type CryptoRegistry struct {
	mu      sync.RWMutex
	signers map[string]SignatureProvider
}

func NewDefaultCryptoRegistry() *CryptoRegistry {
	r := &CryptoRegistry{
		signers: make(map[string]SignatureProvider, 2),
	}
	r.RegisterSigner(ed25519Provider{})
	r.RegisterSigner(ecdsaP256Provider{})
	return r
}

func (r *CryptoRegistry) RegisterSigner(p SignatureProvider) {
	if r == nil || p == nil || strings.TrimSpace(p.Algorithm()) == "" {
		return
	}
	r.mu.Lock()
	r.signers[p.Algorithm()] = p
	r.mu.Unlock()
}

func (r *CryptoRegistry) Signer(alg string) (SignatureProvider, error) {
	if r == nil {
		return nil, errorf(ErrorCodeUnavailable, "crypto registry is nil")
	}
	r.mu.RLock()
	p, ok := r.signers[alg]
	r.mu.RUnlock()
	if !ok {
		return nil, errorf(ErrorCodeInvalidArgument, "unsupported signature algorithm %q", alg)
	}
	return p, nil
}

func ValidSigAlg(alg string) bool {
	switch alg {
	case SigAlgEd25519, SigAlgECDSAP256, SigAlgMLDSA65:
		return true
	default:
		return false
	}
}

type ed25519Provider struct{}

func (ed25519Provider) Algorithm() string { return SigAlgEd25519 }

func (ed25519Provider) Sign(privateKey, message []byte) ([]byte, error) {
	if len(privateKey) != ed25519.PrivateKeySize {
		return nil, errorf(ErrorCodeInvalidArgument, "invalid ed25519 private key length %d", len(privateKey))
	}
	return ed25519.Sign(ed25519.PrivateKey(privateKey), message), nil
}

func (ed25519Provider) Verify(publicKey, message, signature []byte) error {
	if len(publicKey) != ed25519.PublicKeySize {
		return errorf(ErrorCodeSignatureInvalid, "invalid ed25519 public key length %d", len(publicKey))
	}
	if len(signature) != ed25519.SignatureSize {
		return errorf(ErrorCodeSignatureInvalid, "invalid ed25519 signature length %d", len(signature))
	}
	if !ed25519.Verify(ed25519.PublicKey(publicKey), message, signature) {
		return errorf(ErrorCodeSignatureInvalid, "ed25519 signature verification failed")
	}
	return nil
}

type ecdsaP256Provider struct{}

func (ecdsaP256Provider) Algorithm() string { return SigAlgECDSAP256 }

func (ecdsaP256Provider) Sign(privateKey, message []byte) ([]byte, error) {
	key, err := x509.ParseECPrivateKey(privateKey)
	if err != nil {
		raw, pkcs8Err := x509.ParsePKCS8PrivateKey(privateKey)
		if pkcs8Err != nil {
			return nil, wrapError(ErrorCodeInvalidArgument, "parse ecdsa_p256 private key", err)
		}
		var ok bool
		key, ok = raw.(*ecdsa.PrivateKey)
		if !ok || key.Curve != elliptic.P256() {
			return nil, errorf(ErrorCodeInvalidArgument, "private key is not ecdsa P-256")
		}
	}
	if key.Curve != elliptic.P256() {
		return nil, errorf(ErrorCodeInvalidArgument, "private key is not ecdsa P-256")
	}
	digest := sha256.Sum256(message)
	sig, err := ecdsa.SignASN1(rand.Reader, key, digest[:])
	if err != nil {
		return nil, wrapError(ErrorCodeInternal, "sign ecdsa_p256", err)
	}
	return sig, nil
}

func (ecdsaP256Provider) Verify(publicKey, message, signature []byte) error {
	pub, err := parseECDSAP256PublicKey(publicKey)
	if err != nil {
		return err
	}
	digest := sha256.Sum256(message)
	if ecdsa.VerifyASN1(pub, digest[:], signature) {
		return nil
	}
	// Support IEEE P1363 raw r||s 64-byte signatures from hardware enclaves.
	if len(signature) == 64 {
		r := new(big.Int).SetBytes(signature[:32])
		s := new(big.Int).SetBytes(signature[32:])
		if ecdsa.Verify(pub, digest[:], r, s) {
			return nil
		}
	}
	return errorf(ErrorCodeSignatureInvalid, "ecdsa_p256 signature verification failed")
}

func parseECDSAP256PublicKey(raw []byte) (*ecdsa.PublicKey, error) {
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
	return nil, errorf(ErrorCodeSignatureInvalid, "invalid ecdsa_p256 public key")
}

type SignerKey struct {
	KeyID         string `json:"key_id"`
	SigAlg        string `json:"sig_alg"`
	PublicKeyB64  string `json:"public_key_b64"`
	PrivateKeyB64 string `json:"private_key_b64,omitempty"`
	CreatedAt     string `json:"created_at"`
}

type KeyStore struct {
	mu   sync.RWMutex
	dir  string
	now  func() time.Time
	keys map[string]SignerKey
}

func NewKeyStore(dir string, now func() time.Time) (*KeyStore, error) {
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	ks := &KeyStore{
		dir:  strings.TrimSpace(dir),
		now:  now,
		keys: make(map[string]SignerKey),
	}
	if ks.dir != "" {
		if err := ks.loadFromDiskLocked(); err != nil {
			return nil, err
		}
	}
	return ks, nil
}

func (k *KeyStore) withFileLockLocked(fn func() error) error {
	if k.dir == "" {
		return fn()
	}
	lock, err := storage.AcquireFileLock(k.dir, constitutionKeysLockFile)
	if err != nil {
		return wrapError(ErrorCodeInternal, "acquire constitution key lock", err)
	}
	defer func() { _ = lock.Release() }()
	return fn()
}

func (k *KeyStore) loadFromDiskLocked() error {
	if k.dir == "" {
		return nil
	}
	root, err := os.OpenRoot(k.dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return wrapError(ErrorCodeInternal, "open constitution key dir", err)
	}
	defer func() { _ = root.Close() }()
	info, err := root.Lstat("keys.json")
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return wrapError(ErrorCodeInternal, "stat constitution keys", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return errorf(ErrorCodeInternal, "constitution keys.json is not a regular file")
	}
	if info.Size() > maxConstitutionKeyFileBytes {
		return errorf(ErrorCodeInternal, "constitution keys.json exceeds maximum size")
	}
	f, err := root.Open("keys.json")
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return wrapError(ErrorCodeInternal, "open constitution keys", err)
	}
	defer func() { _ = f.Close() }()
	fInfo, statErr := f.Stat()
	if statErr != nil {
		return wrapError(ErrorCodeInternal, "fstat constitution keys", statErr)
	}
	if !fInfo.Mode().IsRegular() || !os.SameFile(info, fInfo) {
		return errorf(ErrorCodeInternal, "constitution keys.json changed during read")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxConstitutionKeyFileBytes+1))
	defer clear(data)
	if err != nil {
		return wrapError(ErrorCodeInternal, "read constitution keys", err)
	}
	if len(data) > maxConstitutionKeyFileBytes {
		return errorf(ErrorCodeInternal, "constitution keys.json exceeds maximum size")
	}
	var loaded []SignerKey
	if err := json.Unmarshal(data, &loaded); err != nil {
		return wrapError(ErrorCodeInternal, "decode constitution keys", err)
	}
	for _, sk := range loaded {
		existing, exists := k.keys[sk.KeyID]
		if !exists || (existing.PrivateKeyB64 == "" && sk.PrivateKeyB64 != "") {
			k.keys[sk.KeyID] = sk
		}
	}
	return nil
}

func (k *KeyStore) saveToDiskLocked() error {
	if k.dir == "" {
		return nil
	}
	if err := os.MkdirAll(k.dir, 0o700); err != nil {
		return wrapError(ErrorCodeInternal, "create constitution key dir", err)
	}
	list := make([]SignerKey, 0, len(k.keys))
	for _, sk := range k.keys {
		list = append(list, sk)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].KeyID < list[j].KeyID })
	raw, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return wrapError(ErrorCodeInternal, "encode constitution keys", err)
	}
	defer clear(raw)
	return writeFileAtomic0600(filepath.Join(k.dir, "keys.json"), raw)
}

func generateSignerKey(keyID, sigAlg string, now time.Time) (SignerKey, error) {
	if strings.TrimSpace(keyID) == "" {
		keyID = "owner-" + randomHex(8)
	}
	var pubRaw, privRaw []byte
	switch sigAlg {
	case SigAlgEd25519:
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return SignerKey{}, wrapError(ErrorCodeInternal, "generate ed25519 key", err)
		}
		pubRaw = []byte(pub)
		privRaw = []byte(priv)
	case SigAlgECDSAP256:
		priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return SignerKey{}, wrapError(ErrorCodeInternal, "generate ecdsa_p256 key", err)
		}
		pubDER, err := x509.MarshalPKIXPublicKey(&priv.PublicKey)
		if err != nil {
			return SignerKey{}, wrapError(ErrorCodeInternal, "marshal ecdsa_p256 public key", err)
		}
		privDER, err := x509.MarshalECPrivateKey(priv)
		if err != nil {
			return SignerKey{}, wrapError(ErrorCodeInternal, "marshal ecdsa_p256 private key", err)
		}
		pubRaw = pubDER
		privRaw = privDER
	default:
		return SignerKey{}, errorf(ErrorCodeInvalidArgument, "cannot generate key for algorithm %q", sigAlg)
	}
	defer clear(privRaw)

	return SignerKey{
		KeyID:         keyID,
		SigAlg:        sigAlg,
		PublicKeyB64:  base64.StdEncoding.EncodeToString(pubRaw),
		PrivateKeyB64: base64.StdEncoding.EncodeToString(privRaw),
		CreatedAt:     now.UTC().Format(time.RFC3339Nano),
	}, nil
}

func (k *KeyStore) GenerateKey(keyID, sigAlg string) (SignerKey, error) {
	if k == nil {
		return SignerKey{}, errorf(ErrorCodeInvalidArgument, "key store must not be nil")
	}
	sk, err := generateSignerKey(keyID, sigAlg, k.now())
	if err != nil {
		return SignerKey{}, err
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if err := k.withFileLockLocked(func() error {
		if err := k.loadFromDiskLocked(); err != nil {
			return err
		}
		k.keys[sk.KeyID] = sk
		return k.saveToDiskLocked()
	}); err != nil {
		return SignerKey{}, err
	}
	return sk, nil
}

func (k *KeyStore) RegisterPublicKey(keyID, sigAlg string, publicKey []byte) error {
	if k == nil {
		return errorf(ErrorCodeInvalidArgument, "key store must not be nil")
	}
	if strings.TrimSpace(keyID) == "" {
		return errorf(ErrorCodeInvalidArgument, "key_id must not be empty")
	}
	if !ValidSigAlg(sigAlg) {
		return errorf(ErrorCodeInvalidArgument, "unsupported sig_alg %q", sigAlg)
	}
	if len(publicKey) == 0 {
		return errorf(ErrorCodeInvalidArgument, "public key must not be empty")
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.withFileLockLocked(func() error {
		if err := k.loadFromDiskLocked(); err != nil {
			return err
		}
		k.keys[keyID] = SignerKey{
			KeyID:        keyID,
			SigAlg:       sigAlg,
			PublicKeyB64: base64.StdEncoding.EncodeToString(publicKey),
			CreatedAt:    k.now().UTC().Format(time.RFC3339Nano),
		}
		return k.saveToDiskLocked()
	})
}

func (k *KeyStore) Lookup(keyID string) (SignerKey, bool) {
	if k == nil {
		return SignerKey{}, false
	}
	k.mu.RLock()
	sk, ok := k.keys[keyID]
	dir := k.dir
	k.mu.RUnlock()
	if ok || dir == "" {
		return sk, ok
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if sk, ok = k.keys[keyID]; ok {
		return sk, true
	}
	if err := k.loadFromDiskLocked(); err != nil {
		return SignerKey{}, false
	}
	sk, ok = k.keys[keyID]
	return sk, ok
}

func (k *KeyStore) findDefaultKeyLocked(sigAlg string) (SignerKey, bool) {
	canonicalID := "owner-" + sigAlg + "-1"
	if sk, ok := k.keys[canonicalID]; ok && sk.SigAlg == sigAlg && sk.PrivateKeyB64 != "" {
		return sk, true
	}
	for _, id := range slices.Sorted(maps.Keys(k.keys)) {
		sk := k.keys[id]
		if sk.SigAlg == sigAlg && sk.PrivateKeyB64 != "" {
			return sk, true
		}
	}
	return SignerKey{}, false
}

func (k *KeyStore) EnsureDefaultKey(sigAlg string) (SignerKey, error) {
	if k == nil {
		return SignerKey{}, errorf(ErrorCodeInvalidArgument, "key store must not be nil")
	}
	if sigAlg == "" {
		sigAlg = SigAlgEd25519
	}
	k.mu.RLock()
	if sk, ok := k.findDefaultKeyLocked(sigAlg); ok {
		k.mu.RUnlock()
		return sk, nil
	}
	k.mu.RUnlock()

	k.mu.Lock()
	defer k.mu.Unlock()
	var selected SignerKey
	if err := k.withFileLockLocked(func() error {
		if err := k.loadFromDiskLocked(); err != nil {
			return err
		}
		if sk, ok := k.findDefaultKeyLocked(sigAlg); ok {
			selected = sk
			return nil
		}
		sk, genErr := generateSignerKey("owner-"+sigAlg+"-1", sigAlg, k.now())
		if genErr != nil {
			return genErr
		}
		k.keys[sk.KeyID] = sk
		if err := k.saveToDiskLocked(); err != nil {
			delete(k.keys, sk.KeyID)
			return err
		}
		selected = sk
		return nil
	}); err != nil {
		return SignerKey{}, err
	}
	return selected, nil
}

func (k *KeyStore) AllKeyIDs() []string {
	if k == nil {
		return nil
	}
	k.mu.RLock()
	defer k.mu.RUnlock()
	ids := make([]string, 0, len(k.keys))
	for id := range k.keys {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// CanonicalJSON encodes v according to RFC 8785 (JCS): UTF-16 code-unit key
// ordering, minimal number formatting, and no insignificant whitespace.
func CanonicalJSON(v any) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, wrapError(ErrorCodeInvalidArgument, "marshal canonical json", err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var parsed any
	if err := dec.Decode(&parsed); err != nil {
		return nil, wrapError(ErrorCodeInvalidArgument, "decode canonical json", err)
	}
	var buf bytes.Buffer
	if err := writeCanonicalValue(&buf, parsed); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func writeCanonicalValue(buf *bytes.Buffer, v any) error {
	switch x := v.(type) {
	case nil:
		buf.WriteString("null")
	case bool:
		if x {
			buf.WriteString("true")
		} else {
			buf.WriteString("false")
		}
	case json.Number:
		if i, err := x.Int64(); err == nil {
			buf.WriteString(strconv.FormatInt(i, 10))
			return nil
		}
		f, err := strconv.ParseFloat(x.String(), 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return errorf(ErrorCodeInvalidArgument, "invalid json number %q", x.String())
		}
		buf.WriteString(formatJCSFloat(f))
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return errorf(ErrorCodeInvalidArgument, "invalid json float")
		}
		buf.WriteString(formatJCSFloat(x))
	case string:
		if err := writeJCSString(buf, x); err != nil {
			return err
		}
	case []any:
		buf.WriteByte('[')
		for i, elem := range x {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := writeCanonicalValue(buf, elem); err != nil {
				return err
			}
		}
		buf.WriteByte(']')
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool {
			return compareUTF16(keys[i], keys[j]) < 0
		})
		buf.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := writeJCSString(buf, k); err != nil {
				return err
			}
			buf.WriteByte(':')
			if err := writeCanonicalValue(buf, x[k]); err != nil {
				return err
			}
		}
		buf.WriteByte('}')
	default:
		return errorf(ErrorCodeInvalidArgument, "unsupported canonical json value %T", v)
	}
	return nil
}

func compareUTF16(a, b string) int {
	ua := utf16.Encode([]rune(a))
	ub := utf16.Encode([]rune(b))
	n := min(len(ua), len(ub))
	for i := range n {
		if ua[i] < ub[i] {
			return -1
		}
		if ua[i] > ub[i] {
			return 1
		}
	}
	if len(ua) < len(ub) {
		return -1
	}
	if len(ua) > len(ub) {
		return 1
	}
	return 0
}

func writeJCSString(buf *bytes.Buffer, s string) error {
	var tmp bytes.Buffer
	enc := json.NewEncoder(&tmp)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(s); err != nil {
		return err
	}
	b := tmp.Bytes()
	if len(b) > 0 && b[len(b)-1] == '\n' {
		b = b[:len(b)-1]
	}
	buf.Write(b)
	return nil
}

// formatJCSFloat formats IEEE-754 floats according to RFC 8785 §3.2.2.3
// (ECMAScript Number::toString).
func formatJCSFloat(f float64) string {
	if f == 0 {
		return "0"
	}
	abs := math.Abs(f)
	if abs >= 1e-6 && abs < 1e21 {
		return strconv.FormatFloat(f, 'f', -1, 64)
	}
	s := strconv.FormatFloat(f, 'e', -1, 64)
	// Strip leading zero from 2-digit exponent if RFC 8785 expects minimal exponent (e.g. e+07 -> e+7).
	if idx := strings.IndexByte(s, 'e'); idx != -1 && idx+2 < len(s) {
		sign := s[idx+1]
		expDigits := strings.TrimLeft(s[idx+2:], "0")
		if expDigits == "" {
			expDigits = "0"
		}
		return s[:idx+1] + string(sign) + expDigits
	}
	return s
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func randomHex(nBytes int) string {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		panic(fmt.Sprintf("constitution: crypto/rand failed: %v", err))
	}
	return hex.EncodeToString(b)
}

func writeFileAtomic0600(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return wrapError(ErrorCodeInternal, "mkdir for atomic file", err)
	}
	tmp, err := os.CreateTemp(dir, ".constitution-tmp-*")
	if err != nil {
		return wrapError(ErrorCodeInternal, "create temp file", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return wrapError(ErrorCodeInternal, "chmod temp file", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return wrapError(ErrorCodeInternal, "write temp file", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return wrapError(ErrorCodeInternal, "sync temp file", err)
	}
	if err := tmp.Close(); err != nil {
		return wrapError(ErrorCodeInternal, "close temp file", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return wrapError(ErrorCodeInternal, "rename temp file", err)
	}
	cleanup = false
	return nil
}

func ConstitutionSigningPayload(ownerID string, version int, prevSHA256, docSHA256 string) ([]byte, error) {
	return CanonicalJSON(map[string]any{
		"domain":              "constitution.v1",
		"owner_id":            ownerID,
		"version":             version,
		"prev_version_sha256": prevSHA256,
		"document_sha256":     docSHA256,
	})
}

func ResumeSigningPayload(ownerID, haltEventID, challengeNonce string) ([]byte, error) {
	return CanonicalJSON(map[string]any{
		"domain":          "constitution.resume.v1",
		"owner_id":        ownerID,
		"halt_event_id":   haltEventID,
		"challenge_nonce": challengeNonce,
	})
}

func HaltSigningPayload(ownerID, haltEventID string, seq int64, reason string) ([]byte, error) {
	return CanonicalJSON(map[string]any{
		"domain":        "constitution.halt.v1",
		"owner_id":      ownerID,
		"halt_event_id": haltEventID,
		"seq":           seq,
		"reason":        reason,
	})
}

func TrustPromotionSigningPayload(ownerID, opClass, level string, constitutionVersion int, promotedAt string) ([]byte, error) {
	return CanonicalJSON(map[string]any{
		"domain":               "constitution.trust.v1",
		"owner_id":             ownerID,
		"operation_class":      opClass,
		"level":                level,
		"constitution_version": constitutionVersion,
		"promoted_at":          promotedAt,
	})
}

func EstatePolicyCanonicalHash(ownerID string, constitutionVersion, thresholdK, totalN, deadManWindowDays int, preserveCircles, shredCircles []string, keyCheckTagB64, postMortemSimulation string) (string, error) {
	pCopy := append([]string(nil), preserveCircles...)
	sCopy := append([]string(nil), shredCircles...)
	sort.Strings(pCopy)
	sort.Strings(sCopy)
	raw, err := CanonicalJSON(map[string]any{
		"domain":                 "constitution.estate.policy.v1",
		"owner_id":               ownerID,
		"constitution_version":   constitutionVersion,
		"threshold_k":            thresholdK,
		"total_n":                totalN,
		"dead_man_window_days":   deadManWindowDays,
		"preserve_circles":       pCopy,
		"shred_circles":          sCopy,
		"key_check_tag_b64":      keyCheckTagB64,
		"post_mortem_simulation": postMortemSimulation,
	})
	if err != nil {
		return "", err
	}
	return sha256Hex(raw), nil
}

func EstatePolicySigningPayload(ownerID string, constitutionVersion int, policySHA256 string) ([]byte, error) {
	return CanonicalJSON(map[string]any{
		"domain":               "constitution.estate.v1",
		"owner_id":             ownerID,
		"constitution_version": constitutionVersion,
		"policy_sha256":        policySHA256,
	})
}
