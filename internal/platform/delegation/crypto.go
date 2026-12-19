package delegation

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
)

type KeyEpoch struct {
	KeyID      string     `json:"key_id"`
	SigAlg     string     `json:"sig_alg"`
	PubKeyB64  string     `json:"pubkey_b64"`
	ValidFrom  *time.Time `json:"valid_from,omitempty"`
	ValidUntil *time.Time `json:"valid_until,omitempty"`
}

type KeyRing struct {
	Keys map[string]KeyEpoch `json:"keys"`
}

func NewKeyRing(epochs ...KeyEpoch) *KeyRing {
	ring := &KeyRing{Keys: make(map[string]KeyEpoch, len(epochs))}
	for _, epoch := range epochs {
		if epoch.KeyID != "" {
			ring.Keys[epoch.KeyID] = epoch
		}
	}
	return ring
}

func (r *KeyRing) Add(epoch KeyEpoch) error {
	if r == nil {
		return errorf(ErrorCodeInvalidArgument, "key ring must not be nil")
	}
	if strings.TrimSpace(epoch.KeyID) == "" {
		return errorf(ErrorCodeInvalidArgument, "key id must not be empty")
	}
	if !slices.Contains(validSigAlgs(), epoch.SigAlg) {
		return errorf(ErrorCodeInvalidArgument, "unsupported signing algorithm %q", epoch.SigAlg)
	}
	if strings.TrimSpace(epoch.PubKeyB64) == "" {
		return errorf(ErrorCodeInvalidArgument, "public key must not be empty")
	}
	if r.Keys == nil {
		r.Keys = make(map[string]KeyEpoch)
	}
	r.Keys[epoch.KeyID] = epoch
	return nil
}

func (r *KeyRing) Lookup(keyID string) (KeyEpoch, bool) {
	if r == nil || r.Keys == nil {
		return KeyEpoch{}, false
	}
	ep, ok := r.Keys[keyID]
	return ep, ok
}

func (r *KeyRing) Clone() *KeyRing {
	if r == nil {
		return NewKeyRing()
	}
	out := &KeyRing{Keys: make(map[string]KeyEpoch, len(r.Keys))}
	maps.Copy(out.Keys, r.Keys)
	return out
}

type CustomAlgorithm interface {
	Sign(payload []byte) ([]byte, error)
	Verify(pubKey, payload, sig []byte) error
	PublicKeyBytes() []byte
}

type Signer struct {
	mu        sync.RWMutex
	keyID     string
	alg       string
	pubB64    string
	priv      crypto.Signer
	custom    CustomAlgorithm
	ring      *KeyRing
	verifiers map[string]func(pubKey, payload, sig []byte) error
}

func NewSigner(alg string, now time.Time) (*Signer, error) {
	if alg == "" {
		alg = SigAlgEd25519
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	s := &Signer{
		ring:      NewKeyRing(),
		verifiers: make(map[string]func(pubKey, payload, sig []byte) error),
	}
	if err := s.Rotate(alg, now); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Signer) RegisterCustomVerifier(alg string, fn func(pubKey, payload, sig []byte) error) error {
	if s == nil || fn == nil || !slices.Contains(validSigAlgs(), alg) {
		return errorf(ErrorCodeInvalidArgument, "invalid custom verifier registration")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.verifiers[alg] = fn
	return nil
}

func (s *Signer) Rotate(alg string, now time.Time) error {
	if s == nil {
		return errorf(ErrorCodeInvalidArgument, "signer must not be nil")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	var (
		priv     crypto.Signer
		pubBytes []byte
		err      error
	)
	switch alg {
	case SigAlgEd25519:
		var pub ed25519.PublicKey
		pub, priv, err = ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return wrapError(ErrorCodeSignatureInvalid, "failed to generate ed25519 key", err)
		}
		pubBytes = pub
	case SigAlgECDSAP256:
		var ecPriv *ecdsa.PrivateKey
		ecPriv, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return wrapError(ErrorCodeSignatureInvalid, "failed to generate ecdsa_p256 key", err)
		}
		priv = ecPriv
		pubBytes, err = x509.MarshalPKIXPublicKey(&ecPriv.PublicKey)
		if err != nil {
			return wrapError(ErrorCodeSignatureInvalid, "failed to marshal ecdsa_p256 public key", err)
		}
	case SigAlgMLDSA65:
		return errorf(ErrorCodeInvalidArgument, "ml_dsa_65 requires an external post-quantum signing provider")
	default:
		return errorf(ErrorCodeInvalidArgument, "unsupported signing algorithm %q", alg)
	}
	sum := sha256.Sum256(pubBytes)
	keyID := "kid_" + hex.EncodeToString(sum[:8])
	pubB64 := base64.RawURLEncoding.EncodeToString(pubBytes)
	validFrom := now.UTC()

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.keyID != "" {
		if prev, ok := s.ring.Lookup(s.keyID); ok && prev.ValidUntil == nil {
			until := validFrom
			prev.ValidUntil = &until
			s.ring.Keys[s.keyID] = prev
		}
	}
	s.keyID = keyID
	s.alg = alg
	s.pubB64 = pubB64
	s.priv = priv
	s.custom = nil
	s.ring.Keys[keyID] = KeyEpoch{
		KeyID:     keyID,
		SigAlg:    alg,
		PubKeyB64: pubB64,
		ValidFrom: &validFrom,
	}
	return nil
}

func (s *Signer) RotateCustom(alg string, custom CustomAlgorithm, now time.Time) error {
	if s == nil || custom == nil || !slices.Contains(validSigAlgs(), alg) {
		return errorf(ErrorCodeInvalidArgument, "invalid custom signer rotation")
	}
	pubBytes := custom.PublicKeyBytes()
	if len(pubBytes) == 0 {
		return errorf(ErrorCodeInvalidArgument, "custom signer public key must not be empty")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	sum := sha256.Sum256(pubBytes)
	keyID := "kid_" + hex.EncodeToString(sum[:8])
	pubB64 := base64.RawURLEncoding.EncodeToString(pubBytes)
	validFrom := now.UTC()

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.keyID != "" {
		if prev, ok := s.ring.Lookup(s.keyID); ok && prev.ValidUntil == nil {
			until := validFrom
			prev.ValidUntil = &until
			s.ring.Keys[s.keyID] = prev
		}
	}
	s.keyID = keyID
	s.alg = alg
	s.pubB64 = pubB64
	s.priv = nil
	s.custom = custom
	s.verifiers[alg] = custom.Verify
	s.ring.Keys[keyID] = KeyEpoch{
		KeyID:     keyID,
		SigAlg:    alg,
		PubKeyB64: pubB64,
		ValidFrom: &validFrom,
	}
	return nil
}

func (s *Signer) ActiveKey() (keyID, alg, pubB64 string) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.keyID, s.alg, s.pubB64
}

func (s *Signer) ExportKeyRing() *KeyRing {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.ring.Clone()
}

func (s *Signer) Sign(payload []byte) (sig []byte, keyID, alg, pubB64 string, err error) {
	if s == nil {
		return nil, "", "", "", errorf(ErrorCodeInvalidArgument, "signer must not be nil")
	}
	s.mu.RLock()
	keyID = s.keyID
	alg = s.alg
	pubB64 = s.pubB64
	priv := s.priv
	custom := s.custom
	s.mu.RUnlock()

	if custom != nil {
		sig, err = custom.Sign(payload)
		if err != nil {
			return nil, "", "", "", wrapError(ErrorCodeSignatureInvalid, "custom sign failed", err)
		}
		return sig, keyID, alg, pubB64, nil
	}

	switch alg {
	case SigAlgEd25519:
		edPriv, ok := priv.(ed25519.PrivateKey)
		if !ok {
			return nil, "", "", "", errorf(ErrorCodeSignatureInvalid, "invalid ed25519 private key")
		}
		return ed25519.Sign(edPriv, payload), keyID, alg, pubB64, nil
	case SigAlgECDSAP256:
		ecPriv, ok := priv.(*ecdsa.PrivateKey)
		if !ok {
			return nil, "", "", "", errorf(ErrorCodeSignatureInvalid, "invalid ecdsa_p256 private key")
		}
		digest := sha256.Sum256(payload)
		sig, err = ecdsa.SignASN1(rand.Reader, ecPriv, digest[:])
		if err != nil {
			return nil, "", "", "", wrapError(ErrorCodeSignatureInvalid, "ecdsa_p256 sign failed", err)
		}
		return sig, keyID, alg, pubB64, nil
	default:
		return nil, "", "", "", errorf(ErrorCodeSignatureInvalid, "unsupported signing algorithm %q", alg)
	}
}

func (s *Signer) VerifyWithRing(keyID, alg string, payload, sig []byte, at *time.Time) error {
	if s == nil {
		return errorf(ErrorCodeInvalidArgument, "signer must not be nil")
	}
	s.mu.RLock()
	ring := s.ring.Clone()
	customVerifier := s.verifiers[alg]
	s.mu.RUnlock()
	return verifyWithRing(ring, keyID, alg, payload, sig, at, customVerifier)
}

func VerifyWithKeyRing(ring *KeyRing, keyID, alg string, payload, sig []byte, at *time.Time) error {
	return verifyWithRing(ring, keyID, alg, payload, sig, at, nil)
}

func verifyWithRing(ring *KeyRing, keyID, alg string, payload, sig []byte, at *time.Time, customVerifier func(pubKey, payload, sig []byte) error) error {
	if ring == nil {
		return errorf(ErrorCodeSignatureInvalid, "key ring must not be nil")
	}
	epoch, ok := ring.Lookup(keyID)
	if !ok {
		return errorf(ErrorCodeSignatureInvalid, "unknown signer key %q", keyID)
	}
	if epoch.SigAlg != alg {
		return errorf(ErrorCodeSignatureInvalid, "algorithm mismatch for key %q", keyID)
	}
	if at != nil && !at.IsZero() {
		ts := at.UTC()
		if epoch.ValidFrom != nil && ts.Before(epoch.ValidFrom.UTC()) {
			return errorf(ErrorCodeSignatureInvalid, "key %q was not yet valid at timestamp", keyID)
		}
		if epoch.ValidUntil != nil && ts.After(epoch.ValidUntil.UTC()) {
			return errorf(ErrorCodeSignatureInvalid, "key %q had expired at timestamp", keyID)
		}
	}
	pubBytes, err := base64.RawURLEncoding.DecodeString(epoch.PubKeyB64)
	if err != nil {
		return wrapError(ErrorCodeSignatureInvalid, "invalid public key encoding", err)
	}
	switch alg {
	case SigAlgEd25519:
		if len(pubBytes) != ed25519.PublicKeySize {
			return errorf(ErrorCodeSignatureInvalid, "invalid ed25519 public key length")
		}
		if !ed25519.Verify(ed25519.PublicKey(pubBytes), payload, sig) {
			return errorf(ErrorCodeSignatureInvalid, "ed25519 signature verification failed")
		}
		return nil
	case SigAlgECDSAP256:
		parsed, parseErr := x509.ParsePKIXPublicKey(pubBytes)
		if parseErr != nil {
			return wrapError(ErrorCodeSignatureInvalid, "invalid ecdsa_p256 public key", parseErr)
		}
		ecPub, ok := parsed.(*ecdsa.PublicKey)
		if !ok || ecPub.Curve != elliptic.P256() {
			return errorf(ErrorCodeSignatureInvalid, "public key is not P-256")
		}
		digest := sha256.Sum256(payload)
		if !ecdsa.VerifyASN1(ecPub, digest[:], sig) {
			return errorf(ErrorCodeSignatureInvalid, "ecdsa_p256 signature verification failed")
		}
		return nil
	case SigAlgMLDSA65:
		if customVerifier == nil {
			return errorf(ErrorCodeSignatureInvalid, "no ml_dsa_65 verifier registered")
		}
		if err := customVerifier(pubBytes, payload, sig); err != nil {
			return wrapError(ErrorCodeSignatureInvalid, "ml_dsa_65 signature verification failed", err)
		}
		return nil
	default:
		return errorf(ErrorCodeSignatureInvalid, "unsupported signing algorithm %q", alg)
	}
}

func CanonicalizeJCS(v any) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, wrapError(ErrorCodeInvalidArgument, "cannot marshal value for JCS", err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var parsed any
	if err := dec.Decode(&parsed); err != nil {
		return nil, wrapError(ErrorCodeInvalidArgument, "cannot decode value for JCS", err)
	}
	var buf bytes.Buffer
	if err := writeJCSValue(&buf, parsed); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func writeJCSValue(buf *bytes.Buffer, v any) error {
	switch val := v.(type) {
	case nil:
		buf.WriteString("null")
	case bool:
		if val {
			buf.WriteString("true")
		} else {
			buf.WriteString("false")
		}
	case json.Number:
		f, err := strconv.ParseFloat(val.String(), 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return errorf(ErrorCodeInvalidArgument, "invalid JCS number %q", val.String())
		}
		if f == 0 {
			buf.WriteByte('0')
			return nil
		}
		buf.WriteString(strconv.FormatFloat(f, 'f', -1, 64))
	case string:
		if err := writeJCSString(buf, val); err != nil {
			return err
		}
	case []any:
		buf.WriteByte('[')
		for i, elem := range val {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := writeJCSValue(buf, elem); err != nil {
				return err
			}
		}
		buf.WriteByte(']')
	case map[string]any:
		keys := slices.Collect(maps.Keys(val))
		slices.SortFunc(keys, compareUTF16)
		buf.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := writeJCSString(buf, k); err != nil {
				return err
			}
			buf.WriteByte(':')
			if err := writeJCSValue(buf, val[k]); err != nil {
				return err
			}
		}
		buf.WriteByte('}')
	default:
		return errorf(ErrorCodeInvalidArgument, "unsupported JCS type %T", v)
	}
	return nil
}

func writeJCSString(buf *bytes.Buffer, s string) error {
	var tmp bytes.Buffer
	enc := json.NewEncoder(&tmp)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(s); err != nil {
		return wrapError(ErrorCodeInvalidArgument, "cannot encode JCS string", err)
	}
	out := bytes.TrimSuffix(tmp.Bytes(), []byte("\n"))
	buf.Write(out)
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
	switch {
	case len(ua) < len(ub):
		return -1
	case len(ua) > len(ub):
		return 1
	default:
		return 0
	}
}

func newRandomID(prefix string) string {
	var raw [16]byte
	_, _ = rand.Read(raw[:])
	return fmt.Sprintf("%s_%s", prefix, hex.EncodeToString(raw[:]))
}
