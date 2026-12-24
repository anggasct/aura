package selfupdate

import (
	"crypto/ed25519"
	"crypto/subtle"
	"encoding/base64"
	"math/big"
	"strconv"
	"strings"

	"golang.org/x/crypto/blake2b"

	"github.com/anggasct/aura/internal/platform/fault"
)

var pinnedReleasePubKeyB64 = ""

const (
	minisignPubKeyLen        = 42
	minisignPrimarySigLen    = 74
	minisignGlobalSigLen     = 64
	minisignKeyIDLen         = 8
	minisignTrustedPrefix    = "trusted comment: "
	minisignUntrustedPrefix  = "untrusted comment: "
	minisignReleaseCommentID = "aura-release-v1"
)

type MinisignPublicKey struct {
	KeyID [minisignKeyIDLen]byte
	Key   ed25519.PublicKey
}

type TrustedComment struct {
	Repo      string `json:"repo"`
	Tag       string `json:"tag"`
	Version   string `json:"version"`
	Commit    string `json:"commit"`
	Profile   string `json:"profile"`
	Timestamp int64  `json:"timestamp"`
}

type TrustedCommentExpectation struct {
	Repo    string
	Tag     string
	Commit  string
	Profile string
}

func PinnedReleasePublicKey() string {
	return strings.TrimSpace(pinnedReleasePubKeyB64)
}

func ParseMinisignPublicKey(raw string) (MinisignPublicKey, error) {
	encoded := extractMinisignKeyLine(raw)
	if encoded == "" {
		return MinisignPublicKey{}, fault.New(ErrorCodeSignatureInvalid, "pinned release public key is not configured")
	}
	decoded, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return MinisignPublicKey{}, fault.Wrap(ErrorCodeSignatureInvalid, "pinned release public key is not valid base64", err)
	}
	if len(decoded) != minisignPubKeyLen {
		return MinisignPublicKey{}, fault.New(ErrorCodeSignatureInvalid, "pinned release public key has invalid length")
	}
	if decoded[0] != 'E' || decoded[1] != 'd' {
		return MinisignPublicKey{}, fault.New(ErrorCodeSignatureInvalid, "pinned release public key uses unsupported algorithm")
	}
	pubBytes := make([]byte, ed25519.PublicKeySize)
	copy(pubBytes, decoded[10:42])
	if err := validateEd25519PublicKey(pubBytes); err != nil {
		return MinisignPublicKey{}, err
	}
	var pk MinisignPublicKey
	copy(pk.KeyID[:], decoded[2:10])
	pk.Key = ed25519.PublicKey(pubBytes)
	return pk, nil
}

func VerifyMinisignRelease(pubKeyRaw string, sigData, payload []byte, expect TrustedCommentExpectation) (TrustedComment, error) {
	pk, err := ParseMinisignPublicKey(pubKeyRaw)
	if err != nil {
		return TrustedComment{}, err
	}
	sig, err := parseMinisignSignature(sigData)
	if err != nil {
		return TrustedComment{}, err
	}
	if subtle.ConstantTimeCompare(pk.KeyID[:], sig.keyID[:]) != 1 {
		return TrustedComment{}, fault.New(ErrorCodeSignatureInvalid, "release signature key ID does not match pinned key")
	}
	var primaryMessage []byte
	switch sig.algo {
	case "Ed":
		primaryMessage = payload
	case "ED":
		digest := blake2b.Sum512(payload)
		primaryMessage = digest[:]
	default:
		return TrustedComment{}, fault.New(ErrorCodeSignatureInvalid, "release signature uses unsupported algorithm")
	}
	if !ed25519.Verify(pk.Key, primaryMessage, sig.primarySig[:]) {
		return TrustedComment{}, fault.New(ErrorCodeSignatureInvalid, "release payload signature verification failed")
	}
	globalMessage := make([]byte, 0, len(sig.primarySig)+len(sig.trustedComment))
	globalMessage = append(globalMessage, sig.primarySig[:]...)
	globalMessage = append(globalMessage, sig.trustedComment...)
	if !ed25519.Verify(pk.Key, globalMessage, sig.globalSig[:]) {
		return TrustedComment{}, fault.New(ErrorCodeSignatureInvalid, "release trusted comment signature verification failed")
	}
	comment, err := ParseTrustedComment(sig.trustedComment)
	if err != nil {
		return TrustedComment{}, err
	}
	if err := verifyTrustedCommentExpectation(&comment, expect); err != nil {
		return TrustedComment{}, err
	}
	return comment, nil
}

func ParseTrustedComment(raw string) (TrustedComment, error) {
	if containsASCIIControl(raw) {
		return TrustedComment{}, fault.New(ErrorCodeSignatureInvalid, "release trusted comment contains control characters")
	}
	fields := strings.Fields(strings.TrimSpace(raw))
	if len(fields) < 2 || fields[0] != minisignReleaseCommentID {
		return TrustedComment{}, fault.New(ErrorCodeSignatureInvalid, "release trusted comment header is invalid")
	}
	kv := make(map[string]string, len(fields)-1)
	for _, token := range fields[1:] {
		key, val, ok := strings.Cut(token, "=")
		if !ok || key == "" || val == "" {
			return TrustedComment{}, fault.New(ErrorCodeSignatureInvalid, "release trusted comment contains malformed field")
		}
		switch key {
		case "repo", "tag", "version", "commit", "profile", "timestamp":
		default:
			return TrustedComment{}, fault.New(ErrorCodeSignatureInvalid, "release trusted comment contains unknown field")
		}
		if _, dup := kv[key]; dup {
			return TrustedComment{}, fault.New(ErrorCodeSignatureInvalid, "release trusted comment contains duplicate field")
		}
		kv[key] = val
	}
	repo := kv["repo"]
	tag := kv["tag"]
	ver := kv["version"]
	commit := strings.ToLower(kv["commit"])
	profile := kv["profile"]
	rawTS := kv["timestamp"]
	if repo == "" || tag == "" || ver == "" || commit == "" || profile == "" || rawTS == "" {
		return TrustedComment{}, fault.New(ErrorCodeSignatureInvalid, "release trusted comment is missing required fields")
	}
	if !validRepoPattern.MatchString(repo) {
		return TrustedComment{}, fault.New(ErrorCodeSignatureInvalid, "release trusted comment repo is invalid")
	}
	if !validVersionPattern.MatchString(tag) || !validVersionPattern.MatchString(ver) {
		return TrustedComment{}, fault.New(ErrorCodeSignatureInvalid, "release trusted comment tag or version is invalid")
	}
	if !validHexCommit.MatchString(commit) {
		return TrustedComment{}, fault.New(ErrorCodeSignatureInvalid, "release trusted comment commit is invalid")
	}
	ts, err := strconv.ParseInt(rawTS, 10, 64)
	if err != nil || ts <= 0 {
		return TrustedComment{}, fault.New(ErrorCodeSignatureInvalid, "release trusted comment timestamp is invalid")
	}
	return TrustedComment{
		Repo:      repo,
		Tag:       tag,
		Version:   ver,
		Commit:    commit,
		Profile:   profile,
		Timestamp: ts,
	}, nil
}

func verifyTrustedCommentExpectation(tc *TrustedComment, expect TrustedCommentExpectation) error {
	if expect.Repo != "" && !strings.EqualFold(tc.Repo, expect.Repo) {
		return fault.New(ErrorCodeSignatureInvalid, "release signature repo does not match requested repository")
	}
	if expect.Tag != "" && tc.Tag != expect.Tag {
		return fault.New(ErrorCodeSignatureInvalid, "release signature tag does not match requested release")
	}
	if expect.Commit != "" && !commitsMatch(tc.Commit, expect.Commit) {
		return fault.New(ErrorCodeSignatureInvalid, "release signature commit does not match release metadata")
	}
	if expect.Profile != "" && tc.Profile != expect.Profile {
		return fault.New(ErrorCodeSignatureInvalid, "release signature profile does not match running server profile")
	}
	return nil
}

func commitsMatch(a, b string) bool {
	la := strings.ToLower(strings.TrimSpace(a))
	lb := strings.ToLower(strings.TrimSpace(b))
	if !validHexCommit.MatchString(la) || !validHexCommit.MatchString(lb) {
		return false
	}
	return strings.HasPrefix(la, lb) || strings.HasPrefix(lb, la)
}

type parsedMinisignSig struct {
	algo           string
	keyID          [minisignKeyIDLen]byte
	primarySig     [ed25519.SignatureSize]byte
	trustedComment string
	globalSig      [ed25519.SignatureSize]byte
}

func parseMinisignSignature(raw []byte) (parsedMinisignSig, error) {
	normalized := strings.ReplaceAll(string(raw), "\r\n", "\n")
	if strings.ContainsRune(normalized, '\r') {
		return parsedMinisignSig{}, fault.New(ErrorCodeSignatureInvalid, "release signature file contains bare carriage return")
	}
	trimmed := strings.TrimRight(normalized, "\n")
	lines := strings.Split(trimmed, "\n")
	if len(lines) != 4 {
		return parsedMinisignSig{}, fault.New(ErrorCodeSignatureInvalid, "release signature file format is invalid")
	}
	if !strings.HasPrefix(lines[0], minisignUntrustedPrefix) {
		return parsedMinisignSig{}, fault.New(ErrorCodeSignatureInvalid, "release signature untrusted comment header is missing")
	}
	if !strings.HasPrefix(lines[2], minisignTrustedPrefix) {
		return parsedMinisignSig{}, fault.New(ErrorCodeSignatureInvalid, "release signature trusted comment header is missing")
	}
	primaryBytes, err := base64.StdEncoding.DecodeString(strings.TrimSpace(lines[1]))
	if err != nil || len(primaryBytes) != minisignPrimarySigLen {
		return parsedMinisignSig{}, fault.New(ErrorCodeSignatureInvalid, "release primary signature encoding is invalid")
	}
	algo := string(primaryBytes[0:2])
	if algo != "Ed" && algo != "ED" {
		return parsedMinisignSig{}, fault.New(ErrorCodeSignatureInvalid, "release signature algorithm is unsupported")
	}
	globalBytes, err := base64.StdEncoding.DecodeString(strings.TrimSpace(lines[3]))
	if err != nil || len(globalBytes) != minisignGlobalSigLen {
		return parsedMinisignSig{}, fault.New(ErrorCodeSignatureInvalid, "release global signature encoding is invalid")
	}
	out := parsedMinisignSig{
		algo:           algo,
		trustedComment: strings.TrimPrefix(lines[2], minisignTrustedPrefix),
	}
	copy(out.keyID[:], primaryBytes[2:10])
	copy(out.primarySig[:], primaryBytes[10:74])
	copy(out.globalSig[:], globalBytes)
	return out, nil
}

func containsASCIIControl(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

func extractMinisignKeyLine(raw string) string {
	normalized := strings.ReplaceAll(strings.TrimSpace(raw), "\r\n", "\n")
	if normalized == "" {
		return ""
	}
	lines := strings.Split(normalized, "\n")
	if len(lines) == 1 {
		return strings.TrimSpace(lines[0])
	}
	if len(lines) == 2 && strings.HasPrefix(lines[0], minisignUntrustedPrefix) {
		return strings.TrimSpace(lines[1])
	}
	return ""
}

func ed25519FieldPrime() *big.Int {
	p := new(big.Int).Lsh(big.NewInt(1), 255)
	return p.Sub(p, big.NewInt(19))
}

func ed25519CurveD(p *big.Int) *big.Int {
	num := big.NewInt(-121665)
	num.Mod(num, p)
	den := big.NewInt(121666)
	denInv := new(big.Int).ModInverse(den, p)
	return new(big.Int).Mod(new(big.Int).Mul(num, denInv), p)
}

func validateEd25519PublicKey(pub []byte) error {
	if len(pub) != ed25519.PublicKeySize {
		return fault.New(ErrorCodeSignatureInvalid, "Ed25519 public key length is invalid")
	}
	p := ed25519FieldPrime()
	d := ed25519CurveD(p)

	signBit := pub[31] >> 7
	var le [32]byte
	copy(le[:], pub)
	le[31] &= 0x7f
	var be [32]byte
	for i := range 32 {
		be[i] = le[31-i]
	}
	y := new(big.Int).SetBytes(be[:])
	if y.Cmp(p) >= 0 {
		return fault.New(ErrorCodeSignatureInvalid, "Ed25519 public key encoding is non-canonical")
	}

	y2 := new(big.Int).Mod(new(big.Int).Mul(y, y), p)
	u := new(big.Int).Sub(y2, big.NewInt(1))
	u.Mod(u, p)
	v := new(big.Int).Mul(d, y2)
	v.Add(v, big.NewInt(1))
	v.Mod(v, p)
	vInv := new(big.Int).ModInverse(v, p)
	if vInv == nil {
		return fault.New(ErrorCodeSignatureInvalid, "Ed25519 public key is not on curve")
	}
	x2 := new(big.Int).Mod(new(big.Int).Mul(u, vInv), p)
	x := new(big.Int).ModSqrt(x2, p)
	if x == nil {
		return fault.New(ErrorCodeSignatureInvalid, "Ed25519 public key is not on curve")
	}
	if x.Sign() == 0 && signBit == 1 {
		return fault.New(ErrorCodeSignatureInvalid, "Ed25519 public key zero coordinate has invalid sign bit")
	}
	if x.Bit(0) != uint(signBit) {
		x.Sub(p, x)
		x.Mod(x, p)
	}

	px := new(big.Int).Set(x)
	py := new(big.Int).Set(y)
	pz := big.NewInt(1)
	for range 3 {
		px, py, pz = edwardsDouble(px, py, pz, p)
	}
	if pz.Sign() == 0 {
		return fault.New(ErrorCodeSignatureInvalid, "Ed25519 public key is invalid")
	}
	if px.Sign() == 0 && py.Cmp(pz) == 0 {
		return fault.New(ErrorCodeSignatureInvalid, "Ed25519 public key has small order")
	}
	return nil
}

func edwardsDouble(x1, y1, z1, p *big.Int) (x3, y3, z3 *big.Int) {
	xy := new(big.Int).Add(x1, y1)
	b := new(big.Int).Mod(new(big.Int).Mul(xy, xy), p)
	c := new(big.Int).Mod(new(big.Int).Mul(x1, x1), p)
	d := new(big.Int).Mod(new(big.Int).Mul(y1, y1), p)
	e := new(big.Int).Neg(c)
	e.Mod(e, p)
	f := new(big.Int).Add(e, d)
	f.Mod(f, p)
	h := new(big.Int).Mod(new(big.Int).Mul(z1, z1), p)
	twoH := new(big.Int).Lsh(h, 1)
	j := new(big.Int).Sub(f, twoH)
	j.Mod(j, p)

	x3 = new(big.Int).Sub(b, c)
	x3.Sub(x3, d)
	x3.Mul(x3, j)
	x3.Mod(x3, p)

	eMinusD := new(big.Int).Sub(e, d)
	y3 = new(big.Int).Mul(f, eMinusD)
	y3.Mod(y3, p)

	z3 = new(big.Int).Mul(f, j)
	z3.Mod(z3, p)
	return x3, y3, z3
}
