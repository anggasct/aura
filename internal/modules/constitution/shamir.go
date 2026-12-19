package constitution

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"hash/crc32"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

const (
	ShareFormatVersion = "aura-share.v1"
	EstateKEKBytes     = 32
	CircleDEKBytes     = 32
)

var crc32cTable = crc32.MakeTable(crc32.Castagnoli)

// gfMul performs constant-time multiplication in GF(2^8) modulo the AES
// irreducible polynomial x^8 + x^4 + x^3 + x + 1 (0x11b) without lookup tables.
func gfMul(a, b byte) byte {
	var p byte
	for range 8 {
		mask := byte(0) - (b & 1)
		p ^= a & mask
		hi := byte(0) - ((a >> 7) & 1)
		a = (a << 1) ^ (0x1b & hi)
		b >>= 1
	}
	return p
}

// gfInv computes a^(-1) = a^254 in GF(2^8) in constant time using a fixed
// square-and-multiply chain (gfInv(0) == 0).
func gfInv(a byte) byte {
	a2 := gfMul(a, a)
	a3 := gfMul(a2, a)
	a6 := gfMul(a3, a3)
	a12 := gfMul(a6, a6)
	a15 := gfMul(a12, a3)
	a30 := gfMul(a15, a15)
	a60 := gfMul(a30, a30)
	a120 := gfMul(a60, a60)
	a240 := gfMul(a120, a120)
	a252 := gfMul(a240, a12)
	a254 := gfMul(a252, a2)
	return a254
}

type RawShare struct {
	Index byte
	Data  []byte
}

func ShamirSplit(secret []byte, k, n int) ([]RawShare, error) {
	if len(secret) == 0 {
		return nil, errorf(ErrorCodeInvalidArgument, "secret must not be empty")
	}
	if k < 2 {
		return nil, errorf(ErrorCodeInvalidArgument, "threshold k must be >= 2")
	}
	if n < k || n > 10 {
		return nil, errorf(ErrorCodeInvalidArgument, "total n must be between k and 10")
	}

	coeffs := make([]byte, len(secret)*(k-1))
	defer clear(coeffs)
	if _, err := rand.Read(coeffs); err != nil {
		return nil, wrapError(ErrorCodeInternal, "generate shamir polynomial coefficients", err)
	}

	shares := make([]RawShare, n)
	for i := range n {
		x := byte(i + 1)
		out := make([]byte, len(secret))
		for byteIdx := range secret {
			// Evaluate polynomial via Horner's method in GF(2^8).
			y := byte(0)
			base := byteIdx * (k - 1)
			for deg := k - 2; deg >= 0; deg-- {
				y = gfMul(y, x) ^ coeffs[base+deg]
			}
			y = gfMul(y, x) ^ secret[byteIdx]
			out[byteIdx] = y
		}
		shares[i] = RawShare{Index: x, Data: out}
	}
	return shares, nil
}

func ShamirCombine(shares []RawShare, k int) ([]byte, error) {
	if k < 2 {
		return nil, errorf(ErrorCodeInvalidArgument, "threshold k must be >= 2")
	}
	if len(shares) < k {
		return nil, errorf(ErrorCodeEstateQuorumError, "need at least %d shares, got %d", k, len(shares))
	}
	secretLen := len(shares[0].Data)
	if secretLen == 0 {
		return nil, errorf(ErrorCodeEstateQuorumError, "share data must not be empty")
	}
	seen := make(map[byte]struct{}, len(shares))
	for _, s := range shares {
		if s.Index == 0 {
			return nil, errorf(ErrorCodeEstateQuorumError, "share index must be non-zero")
		}
		if len(s.Data) != secretLen {
			return nil, errorf(ErrorCodeEstateQuorumError, "mismatched share lengths")
		}
		if _, dup := seen[s.Index]; dup {
			return nil, errorf(ErrorCodeEstateQuorumError, "duplicate share index %d", s.Index)
		}
		seen[s.Index] = struct{}{}
	}
	used := shares[:k]

	// Precompute Lagrange basis coefficients L_i(0) = prod_{j!=i} x_j / (x_j ^ x_i).
	lagrange := make([]byte, k)
	defer clear(lagrange)
	for i := range k {
		num := byte(1)
		den := byte(1)
		xi := used[i].Index
		for j := range k {
			if i == j {
				continue
			}
			xj := used[j].Index
			num = gfMul(num, xj)
			den = gfMul(den, xj^xi)
		}
		lagrange[i] = gfMul(num, gfInv(den))
	}

	secret := make([]byte, secretLen)
	for byteIdx := range secretLen {
		var acc byte
		for i := range k {
			acc ^= gfMul(used[i].Data[byteIdx], lagrange[i])
		}
		secret[byteIdx] = acc
	}

	// Verify any extra shares beyond k lie on the same degree-(k-1) polynomial.
	for extraIdx := k; extraIdx < len(shares); extraIdx++ {
		x := shares[extraIdx].Index
		basis := make([]byte, k)
		for i := range k {
			num := byte(1)
			den := byte(1)
			xi := used[i].Index
			for j := range k {
				if i == j {
					continue
				}
				xj := used[j].Index
				num = gfMul(num, x^xj)
				den = gfMul(den, xi^xj)
			}
			basis[i] = gfMul(num, gfInv(den))
		}
		var diff byte
		for byteIdx := range secretLen {
			var expected byte
			for i := range k {
				expected ^= gfMul(used[i].Data[byteIdx], basis[i])
			}
			diff |= expected ^ shares[extraIdx].Data[byteIdx]
		}
		clear(basis)
		if diff != 0 {
			clear(secret)
			return nil, errorf(ErrorCodeEstateQuorumError, "extra share index %d is inconsistent with threshold polynomial", x)
		}
	}

	return secret, nil
}

type ShareEnvelope struct {
	Version          string `json:"version"`
	PolicySHA256     string `json:"policy_sha256"`
	ShareIndex       int    `json:"share_index"`
	ThresholdK       int    `json:"threshold_k"`
	TotalN           int    `json:"total_n"`
	ShareB64         string `json:"share_b64"`
	CommitmentSHA256 string `json:"commitment_sha256"`
	ChecksumCRC32C   string `json:"checksum_crc32c"`
}

func EncodeShareEnvelope(policySHA256 string, share RawShare, k, n int) (ShareEnvelope, error) {
	if len(share.Data) == 0 || share.Index == 0 {
		return ShareEnvelope{}, errorf(ErrorCodeInvalidArgument, "invalid raw share")
	}
	shareB64 := base64.StdEncoding.EncodeToString(share.Data)
	commitInput, err := CanonicalJSON(map[string]any{
		"version":       ShareFormatVersion,
		"policy_sha256": policySHA256,
		"share_index":   int(share.Index),
		"threshold_k":   k,
		"total_n":       n,
		"share_b64":     shareB64,
	})
	if err != nil {
		return ShareEnvelope{}, err
	}
	commitment := sha256Hex(commitInput)
	crcVal := crc32.Checksum(commitInput, crc32cTable)
	var crcBytes [4]byte
	binary.BigEndian.PutUint32(crcBytes[:], crcVal)
	return ShareEnvelope{
		Version:          ShareFormatVersion,
		PolicySHA256:     policySHA256,
		ShareIndex:       int(share.Index),
		ThresholdK:       k,
		TotalN:           n,
		ShareB64:         shareB64,
		CommitmentSHA256: commitment,
		ChecksumCRC32C:   hex.EncodeToString(crcBytes[:]),
	}, nil
}

func DecodeAndVerifyShareEnvelope(env *ShareEnvelope, expectedPolicySHA256 string, expectedK, expectedN int) (RawShare, error) {
	if env == nil {
		return RawShare{}, errorf(ErrorCodeEstateQuorumError, "share envelope must not be nil")
	}
	if env.Version != ShareFormatVersion {
		return RawShare{}, errorf(ErrorCodeEstateQuorumError, "unsupported share version %q", env.Version)
	}
	if env.PolicySHA256 != expectedPolicySHA256 {
		return RawShare{}, errorf(ErrorCodeEstateQuorumError, "share policy_sha256 mismatch")
	}
	if env.ThresholdK != expectedK || env.TotalN != expectedN {
		return RawShare{}, errorf(ErrorCodeEstateQuorumError, "share threshold/total mismatch")
	}
	if env.ShareIndex < 1 || env.ShareIndex > expectedN {
		return RawShare{}, errorf(ErrorCodeEstateQuorumError, "share index %d out of range", env.ShareIndex)
	}
	commitInput, err := CanonicalJSON(map[string]any{
		"version":       env.Version,
		"policy_sha256": env.PolicySHA256,
		"share_index":   env.ShareIndex,
		"threshold_k":   env.ThresholdK,
		"total_n":       env.TotalN,
		"share_b64":     env.ShareB64,
	})
	if err != nil {
		return RawShare{}, err
	}
	expectedCommit := sha256Hex(commitInput)
	if subtle.ConstantTimeCompare([]byte(env.CommitmentSHA256), []byte(expectedCommit)) != 1 {
		return RawShare{}, errorf(ErrorCodeEstateQuorumError, "share commitment_sha256 mismatch")
	}
	crcVal := crc32.Checksum(commitInput, crc32cTable)
	var crcBytes [4]byte
	binary.BigEndian.PutUint32(crcBytes[:], crcVal)
	expectedCRC := hex.EncodeToString(crcBytes[:])
	if subtle.ConstantTimeCompare([]byte(strings.ToLower(env.ChecksumCRC32C)), []byte(expectedCRC)) != 1 {
		return RawShare{}, errorf(ErrorCodeEstateQuorumError, "share checksum_crc32c mismatch")
	}
	raw, err := base64.StdEncoding.DecodeString(env.ShareB64)
	if err != nil || len(raw) != EstateKEKBytes {
		return RawShare{}, errorf(ErrorCodeEstateQuorumError, "invalid share_b64 payload")
	}
	return RawShare{Index: byte(env.ShareIndex), Data: raw}, nil //nolint:gosec // ShareIndex validated in [1, expectedN<=10]
}

// ComputeKeyCheckTag computes an AES-256-GCM AEAD authentication tag over empty
// plaintext with fixed AAD (owner_id, policy_sha256, "estate-key-check").
func ComputeKeyCheckTag(kek []byte, ownerID, policySHA256 string) (string, error) {
	if len(kek) != EstateKEKBytes {
		return "", errorf(ErrorCodeInvalidArgument, "estate KEK must be 32 bytes")
	}
	block, err := aes.NewCipher(kek)
	if err != nil {
		return "", wrapError(ErrorCodeInternal, "init aes for key check tag", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", wrapError(ErrorCodeInternal, "init gcm for key check tag", err)
	}
	nonce := make([]byte, gcm.NonceSize())
	aad := []byte(ownerID + "\x00" + policySHA256 + "\x00estate-key-check")
	tag := gcm.Seal(nil, nonce, nil, aad)
	return base64.StdEncoding.EncodeToString(tag), nil
}

func VerifyKeyCheckTag(kek []byte, ownerID, policySHA256, tagB64 string) error {
	if len(kek) != EstateKEKBytes {
		return errorf(ErrorCodeEstateQuorumError, "reconstructed estate KEK has invalid length")
	}
	tag, err := base64.StdEncoding.DecodeString(strings.TrimSpace(tagB64))
	if err != nil || len(tag) == 0 {
		return errorf(ErrorCodeEstateQuorumError, "invalid key_check_tag_b64")
	}
	block, err := aes.NewCipher(kek)
	if err != nil {
		return wrapError(ErrorCodeInternal, "init aes for key check verify", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return wrapError(ErrorCodeInternal, "init gcm for key check verify", err)
	}
	nonce := make([]byte, gcm.NonceSize())
	aad := []byte(ownerID + "\x00" + policySHA256 + "\x00estate-key-check")
	if _, err := gcm.Open(nil, nonce, tag, aad); err != nil {
		return errorf(ErrorCodeEstateQuorumError, "reconstructed KEK failed key_check_tag verification")
	}
	return nil
}

type WrappedCircleDEK struct {
	Circle        string `json:"circle"`
	NonceB64      string `json:"nonce_b64"`
	CiphertextB64 string `json:"ciphertext_b64"`
}

type circleKeyFile struct {
	OwnerDEKs           map[string]map[string]string           `json:"owner_deks"`
	WrappedPreserveDEKs map[string]map[string]WrappedCircleDEK `json:"wrapped_preserve_deks"`
}

// CircleKeyRing manages isolated per-circle DEKs. Only preserve_circles DEKs
// are ever wrapped under estate_preserve_kek; shred_circles DEKs remain strictly
// under owner-only control and are wiped upon verified estate recovery.
type CircleKeyRing struct {
	mu                  sync.RWMutex
	path                string
	ownerDEKs           map[string]map[string][]byte
	wrappedPreserveDEKs map[string]map[string]WrappedCircleDEK
}

func NewCircleKeyRing(dir string) (*CircleKeyRing, error) {
	ring := &CircleKeyRing{
		ownerDEKs:           make(map[string]map[string][]byte),
		wrappedPreserveDEKs: make(map[string]map[string]WrappedCircleDEK),
	}
	if strings.TrimSpace(dir) != "" {
		ring.path = filepath.Join(strings.TrimSpace(dir), "circle-keys.json")
		if err := ring.loadFromDisk(); err != nil {
			return nil, err
		}
	}
	return ring, nil
}

func (r *CircleKeyRing) loadFromDisk() error {
	data, err := os.ReadFile(r.path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return wrapError(ErrorCodeInternal, "read circle keyring", err)
	}
	var kf circleKeyFile
	if err := json.Unmarshal(data, &kf); err != nil {
		return wrapError(ErrorCodeInternal, "decode circle keyring", err)
	}
	for ownerID, circles := range kf.OwnerDEKs {
		r.ownerDEKs[ownerID] = make(map[string][]byte, len(circles))
		for circle, b64 := range circles {
			raw, decErr := base64.StdEncoding.DecodeString(b64)
			if decErr == nil && len(raw) == CircleDEKBytes {
				r.ownerDEKs[ownerID][circle] = raw
			}
		}
	}
	for ownerID, wrapped := range kf.WrappedPreserveDEKs {
		r.wrappedPreserveDEKs[ownerID] = wrapped
	}
	return nil
}

func (r *CircleKeyRing) saveLocked() error {
	if r.path == "" {
		return nil
	}
	kf := circleKeyFile{
		OwnerDEKs:           make(map[string]map[string]string, len(r.ownerDEKs)),
		WrappedPreserveDEKs: r.wrappedPreserveDEKs,
	}
	for ownerID, circles := range r.ownerDEKs {
		kf.OwnerDEKs[ownerID] = make(map[string]string, len(circles))
		for circle, raw := range circles {
			kf.OwnerDEKs[ownerID][circle] = base64.StdEncoding.EncodeToString(raw)
		}
	}
	raw, err := json.MarshalIndent(kf, "", "  ")
	if err != nil {
		return wrapError(ErrorCodeInternal, "encode circle keyring", err)
	}
	return writeFileAtomic0600(r.path, raw)
}

func (r *CircleKeyRing) EnsureCircleDEK(ownerID, circle string) ([]byte, error) {
	if !ValidCircle(circle) {
		return nil, errorf(ErrorCodeInvalidArgument, "invalid circle %q", circle)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.ownerDEKs[ownerID] == nil {
		r.ownerDEKs[ownerID] = make(map[string][]byte)
	}
	if dek, ok := r.ownerDEKs[ownerID][circle]; ok && len(dek) == CircleDEKBytes {
		return slices.Clone(dek), nil
	}
	dek := make([]byte, CircleDEKBytes)
	if _, err := rand.Read(dek); err != nil {
		return nil, wrapError(ErrorCodeInternal, "generate circle DEK", err)
	}
	r.ownerDEKs[ownerID][circle] = dek
	if err := r.saveLocked(); err != nil {
		return nil, err
	}
	return slices.Clone(dek), nil
}

func (r *CircleKeyRing) WrapPreserveCircles(ownerID string, preserveKEK []byte, preserveCircles []string) error {
	if len(preserveKEK) != EstateKEKBytes {
		return errorf(ErrorCodeInvalidArgument, "estate preserve KEK must be 32 bytes")
	}
	block, err := aes.NewCipher(preserveKEK)
	if err != nil {
		return wrapError(ErrorCodeInternal, "init aes for circle DEK wrap", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return wrapError(ErrorCodeInternal, "init gcm for circle DEK wrap", err)
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.ownerDEKs[ownerID] == nil {
		r.ownerDEKs[ownerID] = make(map[string][]byte)
	}
	wrapped := make(map[string]WrappedCircleDEK, len(preserveCircles))
	for _, circle := range preserveCircles {
		if !ValidCircle(circle) {
			return errorf(ErrorCodeInvalidArgument, "invalid preserve circle %q", circle)
		}
		dek, ok := r.ownerDEKs[ownerID][circle]
		if !ok || len(dek) != CircleDEKBytes {
			dek = make([]byte, CircleDEKBytes)
			if _, err := rand.Read(dek); err != nil {
				return wrapError(ErrorCodeInternal, "generate preserve circle DEK", err)
			}
			r.ownerDEKs[ownerID][circle] = dek
		}
		nonce := make([]byte, gcm.NonceSize())
		if _, err := rand.Read(nonce); err != nil {
			return wrapError(ErrorCodeInternal, "generate wrap nonce", err)
		}
		ct := gcm.Seal(nil, nonce, dek, []byte(ownerID+"\x00"+circle))
		wrapped[circle] = WrappedCircleDEK{
			Circle:        circle,
			NonceB64:      base64.StdEncoding.EncodeToString(nonce),
			CiphertextB64: base64.StdEncoding.EncodeToString(ct),
		}
	}
	r.wrappedPreserveDEKs[ownerID] = wrapped
	return r.saveLocked()
}

func (r *CircleKeyRing) UnwrapCircleDEK(ownerID, circle string, preserveKEK []byte) ([]byte, error) {
	if len(preserveKEK) != EstateKEKBytes {
		return nil, errorf(ErrorCodeEstateQuorumError, "invalid preserve KEK length")
	}
	r.mu.RLock()
	wrappedMap := r.wrappedPreserveDEKs[ownerID]
	entry, ok := wrappedMap[circle]
	r.mu.RUnlock()
	if !ok {
		return nil, errorf(ErrorCodeForbidden, "circle %q DEK is not wrapped under estate_preserve_kek", circle)
	}
	nonce, err := base64.StdEncoding.DecodeString(entry.NonceB64)
	if err != nil {
		return nil, wrapError(ErrorCodeEstateQuorumError, "decode wrap nonce", err)
	}
	ct, err := base64.StdEncoding.DecodeString(entry.CiphertextB64)
	if err != nil {
		return nil, wrapError(ErrorCodeEstateQuorumError, "decode wrapped DEK", err)
	}
	block, err := aes.NewCipher(preserveKEK)
	if err != nil {
		return nil, wrapError(ErrorCodeInternal, "init aes for circle DEK unwrap", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, wrapError(ErrorCodeInternal, "init gcm for circle DEK unwrap", err)
	}
	plain, err := gcm.Open(nil, nonce, ct, []byte(ownerID+"\x00"+circle))
	if err != nil {
		return nil, errorf(ErrorCodeEstateQuorumError, "failed to unwrap DEK for circle %q", circle)
	}
	return plain, nil
}

func (r *CircleKeyRing) ShredCircles(ownerID string, shredCircles []string) ([]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	destroyed := make([]string, 0, len(shredCircles))
	for _, circle := range shredCircles {
		if m := r.ownerDEKs[ownerID]; m != nil {
			if dek, ok := m[circle]; ok {
				clear(dek)
				delete(m, circle)
				destroyed = append(destroyed, circle)
			}
		}
		if wm := r.wrappedPreserveDEKs[ownerID]; wm != nil {
			delete(wm, circle)
		}
	}
	if err := r.saveLocked(); err != nil {
		return nil, err
	}
	return destroyed, nil
}

func (r *CircleKeyRing) HasOwnerDEK(ownerID, circle string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	m := r.ownerDEKs[ownerID]
	if m == nil {
		return false
	}
	_, ok := m[circle]
	return ok
}

func EncryptWithCircleDEK(dek, plaintext, aad []byte) (nonceB64, ciphertextB64 string, err error) {
	if len(dek) != CircleDEKBytes {
		return "", "", errorf(ErrorCodeInvalidArgument, "circle DEK must be 32 bytes")
	}
	block, err := aes.NewCipher(dek)
	if err != nil {
		return "", "", wrapError(ErrorCodeInternal, "init aes for circle encrypt", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", "", wrapError(ErrorCodeInternal, "init gcm for circle encrypt", err)
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", "", wrapError(ErrorCodeInternal, "generate nonce", err)
	}
	ct := gcm.Seal(nil, nonce, plaintext, aad)
	return base64.StdEncoding.EncodeToString(nonce), base64.StdEncoding.EncodeToString(ct), nil
}

func DecryptWithCircleDEK(dek []byte, nonceB64, ciphertextB64 string, aad []byte) ([]byte, error) {
	if len(dek) != CircleDEKBytes {
		return nil, errorf(ErrorCodeInvalidArgument, "circle DEK must be 32 bytes")
	}
	nonce, err := base64.StdEncoding.DecodeString(nonceB64)
	if err != nil {
		return nil, wrapError(ErrorCodeInvalidArgument, "decode nonce", err)
	}
	ct, err := base64.StdEncoding.DecodeString(ciphertextB64)
	if err != nil {
		return nil, wrapError(ErrorCodeInvalidArgument, "decode ciphertext", err)
	}
	block, err := aes.NewCipher(dek)
	if err != nil {
		return nil, wrapError(ErrorCodeInternal, "init aes for circle decrypt", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, wrapError(ErrorCodeInternal, "init gcm for circle decrypt", err)
	}
	plain, err := gcm.Open(nil, nonce, ct, aad)
	if err != nil {
		return nil, errorf(ErrorCodeForbidden, "circle decryption failed")
	}
	return plain, nil
}
