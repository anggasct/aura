package voice

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"slices"
	"strings"
	"sync"
)

const (
	DAVEMaxProtocolVersion = 1

	OpDavePrepareTransition         = 21
	OpDaveExecuteTransition         = 22
	OpDaveTransitionReady           = 23
	OpDavePrepareEpoch              = 24
	OpDaveMlsExternalSender         = 25
	OpDaveMlsKeyPackage             = 26
	OpDaveMlsProposals              = 27
	OpDaveMlsCommitWelcome          = 28
	OpDaveMlsAnnounceCommit         = 29
	OpDaveMlsWelcome                = 30
	OpDaveMlsInvalidCommitOrWelcome = 31

	daveMagic0               = 0xFA
	daveMagic1               = 0xFA
	daveTagLen               = 8
	daveKeyLen               = 16
	daveNonceLen             = 12
	daveGenerationShift      = 24
	daveMaxRatchetLeap       = 64
	daveMaxRetainedGens      = 4
	daveMaxUnencryptedRanges = 16
	daveCiphersuiteID        = 0x0002
	daveTLSVersion           = 0x0001
	daveEpochSecretLen       = 32
	daveMaxRosterEntries     = 256
	daveX25519PubLen         = 32
)

var daveOpusSilence = []byte{0xF8, 0xFF, 0xFE}

type UnencryptedRange struct {
	Offset uint64
	Length uint64
}

type DAVEKeyPackageInfo struct {
	ProtocolVersion uint16
	InitPublicKey   []byte
	SigPublicKey    ed25519.PublicKey
	UserID          string
}

func EncodeULEB128(v uint64) []byte {
	out := make([]byte, 0, 4)
	for {
		b := byte(v & 0x7F)
		v >>= 7
		if v != 0 {
			b |= 0x80
		}
		out = append(out, b)
		if v == 0 {
			break
		}
	}
	return out
}

func DecodeULEB128(data []byte) (val uint64, n int, err error) {
	if len(data) == 0 {
		return 0, 0, errorf(ErrorCodeDAVEFailed, "empty uleb128 value")
	}
	var shift uint
	for i := range data {
		if i >= 10 {
			return 0, 0, errorf(ErrorCodeDAVEFailed, "uleb128 overflow")
		}
		b := data[i]
		if i == 9 && b > 1 {
			return 0, 0, errorf(ErrorCodeDAVEFailed, "uleb128 exceeds uint64")
		}
		val |= uint64(b&0x7F) << shift
		if b&0x80 == 0 {
			return val, i + 1, nil
		}
		shift += 7
	}
	return 0, 0, errorf(ErrorCodeDAVEFailed, "truncated uleb128 value")
}

type daveKeyRatchet struct {
	mu          sync.Mutex
	currentGen  uint32
	currentBase []byte
	keys        map[uint32][]byte
}

func newDAVEKeyRatchet(epochSecret []byte, senderUserID string) (*daveKeyRatchet, error) {
	if len(epochSecret) == 0 || strings.TrimSpace(senderUserID) == "" {
		return nil, errorf(ErrorCodeDAVEFailed, "invalid ratchet seed")
	}
	base, err := hkdf.Expand(sha256.New, epochSecret, "Discord Secure Frames v0:"+senderUserID, daveKeyLen)
	if err != nil {
		return nil, wrapf(ErrorCodeDAVEFailed, err, "derive sender base secret")
	}
	key0, err := hkdf.Expand(sha256.New, base, "Discord Secure Frames v0:key", daveKeyLen)
	if err != nil {
		return nil, wrapf(ErrorCodeDAVEFailed, err, "derive generation 0 key")
	}
	return &daveKeyRatchet{
		currentGen:  0,
		currentBase: base,
		keys:        map[uint32][]byte{0: key0},
	}, nil
}

func (r *daveKeyRatchet) DeriveGenerationKey(gen uint32) ([]byte, error) {
	r.mu.Lock()
	if key, ok := r.keys[gen]; ok {
		out := slices.Clone(key)
		r.mu.Unlock()
		return out, nil
	}
	if gen < r.currentGen {
		r.mu.Unlock()
		return nil, errorf(ErrorCodeDAVEFailed, "key generation expired")
	}
	if gen-r.currentGen > daveMaxRatchetLeap {
		r.mu.Unlock()
		return nil, errorf(ErrorCodeDAVEFailed, "key generation jump exceeds bound")
	}
	curGen := r.currentGen
	base := slices.Clone(r.currentBase)
	r.mu.Unlock()

	for curGen < gen {
		nextBase, err := hkdf.Expand(sha256.New, base, "Discord Secure Frames v0:ratchet", daveKeyLen)
		if err != nil {
			return nil, wrapf(ErrorCodeDAVEFailed, err, "advance key ratchet")
		}
		base = nextBase
		curGen++
	}
	key, err := hkdf.Expand(sha256.New, base, "Discord Secure Frames v0:key", daveKeyLen)
	if err != nil {
		return nil, wrapf(ErrorCodeDAVEFailed, err, "derive ratcheted key")
	}
	return key, nil
}

func (r *daveKeyRatchet) CommitGeneration(gen uint32) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if gen <= r.currentGen {
		return nil
	}
	if gen-r.currentGen > daveMaxRatchetLeap {
		return errorf(ErrorCodeDAVEFailed, "key generation jump exceeds bound")
	}
	for r.currentGen < gen {
		nextBase, err := hkdf.Expand(sha256.New, r.currentBase, "Discord Secure Frames v0:ratchet", daveKeyLen)
		if err != nil {
			return wrapf(ErrorCodeDAVEFailed, err, "advance key ratchet")
		}
		nextGen := r.currentGen + 1
		nextKey, err := hkdf.Expand(sha256.New, nextBase, "Discord Secure Frames v0:key", daveKeyLen)
		if err != nil {
			return wrapf(ErrorCodeDAVEFailed, err, "derive ratcheted key")
		}
		r.currentBase = nextBase
		r.currentGen = nextGen
		r.keys[nextGen] = nextKey
		if r.currentGen >= daveMaxRetainedGens {
			cutoff := r.currentGen - daveMaxRetainedGens
			for existing := range r.keys {
				if existing <= cutoff {
					delete(r.keys, existing)
				}
			}
		}
	}
	return nil
}

func (r *daveKeyRatchet) KeyForGeneration(gen uint32) ([]byte, error) {
	key, err := r.DeriveGenerationKey(gen)
	if err != nil {
		return nil, err
	}
	if err := r.CommitGeneration(gen); err != nil {
		return nil, err
	}
	return key, nil
}

type daveEpochState struct {
	mu              sync.Mutex
	epoch           uint64
	protocolVersion uint16
	secret          []byte
	ratchets        map[string]*daveKeyRatchet
}

func (s *daveEpochState) ratchetFor(userID string) (*daveKeyRatchet, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r, ok := s.ratchets[userID]; ok {
		return r, nil
	}
	r, err := newDAVEKeyRatchet(s.secret, userID)
	if err != nil {
		return nil, err
	}
	s.ratchets[userID] = r
	return r, nil
}

type DAVESession struct {
	mu              sync.Mutex
	selfUserID      string
	channelID       string
	sigPub          ed25519.PublicKey
	sigPriv         ed25519.PrivateKey
	dhPriv          *ecdh.PrivateKey
	externalSender  []byte
	requiredVersion uint16
	roster          []string
	peerKeys        map[string][]byte
	active          *daveEpochState
	previous        *daveEpochState
	pending         map[uint16]*daveEpochState
	sendNonce       uint32
}

func NewDAVESession(selfUserID, channelID string) (*DAVESession, error) {
	uid := strings.TrimSpace(selfUserID)
	ch := strings.TrimSpace(channelID)
	if uid == "" || ch == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "dave session requires user id and channel id")
	}
	sigPub, sigPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, wrapf(ErrorCodeDAVEFailed, err, "generate dave signature key")
	}
	dhPriv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, wrapf(ErrorCodeDAVEFailed, err, "generate dave key exchange key")
	}
	return &DAVESession{
		selfUserID: uid,
		channelID:  ch,
		sigPub:     sigPub,
		sigPriv:    sigPriv,
		dhPriv:     dhPriv,
		roster:     []string{uid},
		peerKeys:   map[string][]byte{uid: slices.Clone(dhPriv.PublicKey().Bytes())},
		active:     &daveEpochState{protocolVersion: 0, ratchets: map[string]*daveKeyRatchet{}},
		pending:    make(map[uint16]*daveEpochState),
	}, nil
}

func (s *DAVESession) RequireE2EE(protocolVersion uint16) error {
	if s == nil {
		return errorf(ErrorCodeInvalidArgument, "dave session must not be nil")
	}
	if protocolVersion > DAVEMaxProtocolVersion {
		return errorf(ErrorCodeDAVEFailed, "unsupported dave protocol version %d", protocolVersion)
	}
	s.mu.Lock()
	s.requiredVersion = protocolVersion
	s.mu.Unlock()
	return nil
}

func (s *DAVESession) PublicInitKey() []byte {
	if s == nil || s.dhPriv == nil {
		return nil
	}
	return slices.Clone(s.dhPriv.PublicKey().Bytes())
}

func (s *DAVESession) ProtocolVersion() uint16 {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active == nil {
		return 0
	}
	return s.active.protocolVersion
}

func (s *DAVESession) Epoch() uint64 {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active == nil {
		return 0
	}
	return s.active.epoch
}

func (s *DAVESession) HandleExternalSender(payload []byte) error {
	if s == nil {
		return errorf(ErrorCodeInvalidArgument, "dave session must not be nil")
	}
	if len(payload) < 4 {
		return errorf(ErrorCodeDAVEFailed, "external sender payload too short")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.externalSender = slices.Clone(payload)
	return nil
}

func (s *DAVESession) HandlePrepareEpoch(epoch uint64, protocolVersion uint16) ([]byte, error) {
	if s == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "dave session must not be nil")
	}
	if protocolVersion > DAVEMaxProtocolVersion {
		return nil, errorf(ErrorCodeDAVEFailed, "unsupported dave protocol version %d", protocolVersion)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if protocolVersion > 0 {
		s.requiredVersion = protocolVersion
	}
	if epoch == 1 {
		s.roster = []string{s.selfUserID}
		s.peerKeys = map[string][]byte{s.selfUserID: slices.Clone(s.dhPriv.PublicKey().Bytes())}
	}
	return s.buildKeyPackageLocked(protocolVersion), nil
}

func (s *DAVESession) buildKeyPackageLocked(protocolVersion uint16) []byte {
	initPub := s.dhPriv.PublicKey().Bytes()
	cred := []byte(s.selfUserID)
	body := make([]byte, 0, 128+len(cred))
	body = binary.BigEndian.AppendUint16(body, daveTLSVersion)
	body = binary.BigEndian.AppendUint16(body, daveCiphersuiteID)
	body = binary.BigEndian.AppendUint16(body, protocolVersion)
	body = appendTLSVector(body, initPub)
	body = appendTLSVector(body, s.sigPub)
	body = appendTLSVector(body, cred)
	sig := ed25519.Sign(s.sigPriv, body)
	out := make([]byte, 0, 1+len(body)+2+len(sig))
	out = append(out, OpDaveMlsKeyPackage)
	out = append(out, body...)
	out = appendTLSVector(out, sig)
	return out
}

func ParseKeyPackage(raw []byte) (DAVEKeyPackageInfo, error) {
	if len(raw) < 1+6 {
		return DAVEKeyPackageInfo{}, errorf(ErrorCodeDAVEFailed, "key package too short")
	}
	if raw[0] != OpDaveMlsKeyPackage {
		return DAVEKeyPackageInfo{}, errorf(ErrorCodeDAVEFailed, "unexpected key package opcode")
	}
	bodyStart := raw[1:]
	if binary.BigEndian.Uint16(bodyStart[0:2]) != daveTLSVersion ||
		binary.BigEndian.Uint16(bodyStart[2:4]) != daveCiphersuiteID {
		return DAVEKeyPackageInfo{}, errorf(ErrorCodeDAVEFailed, "unsupported key package version or ciphersuite")
	}
	protoVer := binary.BigEndian.Uint16(bodyStart[4:6])
	rest := bodyStart[6:]
	initPub, rest, err := readTLSVector(rest)
	if err != nil || len(initPub) != daveX25519PubLen {
		return DAVEKeyPackageInfo{}, errorf(ErrorCodeDAVEFailed, "invalid key package init public key")
	}
	sigPub, rest, err := readTLSVector(rest)
	if err != nil || len(sigPub) != ed25519.PublicKeySize {
		return DAVEKeyPackageInfo{}, errorf(ErrorCodeDAVEFailed, "invalid key package signature public key")
	}
	cred, rest, err := readTLSVector(rest)
	if err != nil || len(cred) == 0 {
		return DAVEKeyPackageInfo{}, errorf(ErrorCodeDAVEFailed, "invalid key package credential")
	}
	signedBodyLen := len(bodyStart) - len(rest)
	sig, trailing, err := readTLSVector(rest)
	if err != nil || len(sig) != ed25519.SignatureSize || len(trailing) != 0 {
		return DAVEKeyPackageInfo{}, errorf(ErrorCodeDAVEFailed, "invalid key package signature")
	}
	if !ed25519.Verify(ed25519.PublicKey(sigPub), bodyStart[:signedBodyLen], sig) {
		return DAVEKeyPackageInfo{}, errorf(ErrorCodeDAVEFailed, "key package signature verification failed")
	}
	return DAVEKeyPackageInfo{
		ProtocolVersion: protoVer,
		InitPublicKey:   slices.Clone(initPub),
		SigPublicKey:    ed25519.PublicKey(slices.Clone(sigPub)),
		UserID:          string(cred),
	}, nil
}

func (s *DAVESession) RegisterPeerKeyPackage(kpRaw []byte) error {
	if s == nil {
		return errorf(ErrorCodeInvalidArgument, "dave session must not be nil")
	}
	info, err := ParseKeyPackage(kpRaw)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !slices.Contains(s.roster, info.UserID) && len(s.roster) < daveMaxRosterEntries {
		s.roster = append(s.roster, info.UserID)
		slices.Sort(s.roster)
	}
	s.peerKeys[info.UserID] = info.InitPublicKey
	return nil
}

func (s *DAVESession) HandleProposals(payload []byte) ([]byte, error) {
	if s == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "dave session must not be nil")
	}
	if len(payload) < 2 {
		return nil, errorf(ErrorCodeDAVEFailed, "mls proposals payload too short")
	}
	opType := payload[0]
	body := payload[1:]
	s.mu.Lock()
	defer s.mu.Unlock()

	if opType == 0 && len(body) > 0 {
		rest := body
		for len(rest) >= 2 && len(s.roster) < daveMaxRosterEntries {
			vec, next, err := readTLSVector(rest)
			if err != nil {
				break
			}
			rest = next
			if info, kpErr := ParseKeyPackage(vec); kpErr == nil {
				if !slices.Contains(s.roster, info.UserID) {
					s.roster = append(s.roster, info.UserID)
				}
				s.peerKeys[info.UserID] = info.InitPublicKey
				continue
			}
			if id := strings.TrimSpace(string(vec)); id != "" && !slices.Contains(s.roster, id) {
				s.roster = append(s.roster, id)
			}
		}
		slices.Sort(s.roster)
	}
	nextEpoch := uint64(1)
	var prevSecret []byte
	if s.active != nil {
		nextEpoch = s.active.epoch + 1
		prevSecret = s.active.secret
	}
	commitSecret, err := deriveDAVEEpochSecret(prevSecret, s.channelID, nextEpoch, s.externalSender, body)
	if err != nil {
		return nil, err
	}
	sealed, err := s.sealEpochEnvelopeLocked(nextEpoch, commitSecret)
	if err != nil {
		return nil, err
	}
	out := make([]byte, 0, 1+len(sealed))
	out = append(out, OpDaveMlsCommitWelcome)
	out = append(out, sealed...)
	return out, nil
}

func SealWelcomeForRecipient(epoch uint64, epochSecret, recipientInitPub []byte) ([]byte, error) {
	if len(epochSecret) != daveEpochSecretLen || len(recipientInitPub) != daveX25519PubLen {
		return nil, errorf(ErrorCodeDAVEFailed, "invalid welcome secret or recipient key")
	}
	sigPub, sigPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, wrapf(ErrorCodeDAVEFailed, err, "generate ephemeral signer")
	}
	return sealEpochEnvelope(epoch, epochSecret, map[string][]byte{"recipient": recipientInitPub}, sigPub, sigPriv)
}

func (s *DAVESession) sealEpochEnvelopeLocked(epoch uint64, epochSecret []byte) ([]byte, error) {
	return sealEpochEnvelope(epoch, epochSecret, s.peerKeys, s.sigPub, s.sigPriv)
}

func sealEpochEnvelope(epoch uint64, epochSecret []byte, recipientPubs map[string][]byte, sigPub ed25519.PublicKey, sigPriv ed25519.PrivateKey) ([]byte, error) {
	ephPriv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, wrapf(ErrorCodeDAVEFailed, err, "generate ephemeral x25519 key")
	}
	ephPub := ephPriv.PublicKey().Bytes()

	var body []byte
	body = binary.BigEndian.AppendUint64(body, epoch)
	body = appendTLSVector(body, ephPub)
	body = appendTLSVector(body, sigPub)

	keys := make([]string, 0, len(recipientPubs))
	for uid := range recipientPubs {
		keys = append(keys, uid)
	}
	slices.Sort(keys)

	var entries []byte
	count := 0
	for _, uid := range keys {
		pubBytes := recipientPubs[uid]
		if len(pubBytes) != daveX25519PubLen {
			continue
		}
		peerPub, parseErr := ecdh.X25519().NewPublicKey(pubBytes)
		if parseErr != nil {
			continue
		}
		shared, dhErr := ephPriv.ECDH(peerPub)
		if dhErr != nil {
			return nil, wrapf(ErrorCodeDAVEFailed, dhErr, "x25519 key agreement")
		}
		wrapKey, kdfErr := hkdf.Key(sha256.New, shared, ephPub, "Discord DAVE MLS Welcome Wrap", daveKeyLen)
		if kdfErr != nil {
			return nil, wrapf(ErrorCodeDAVEFailed, kdfErr, "derive welcome wrap key")
		}
		block, aesErr := aes.NewCipher(wrapKey)
		if aesErr != nil {
			return nil, wrapf(ErrorCodeDAVEFailed, aesErr, "create welcome wrap cipher")
		}
		gcm, gcmErr := cipher.NewGCM(block)
		if gcmErr != nil {
			return nil, wrapf(ErrorCodeDAVEFailed, gcmErr, "create welcome wrap gcm")
		}
		var nonce [daveNonceLen]byte
		if _, rndErr := rand.Read(nonce[:]); rndErr != nil {
			return nil, wrapf(ErrorCodeDAVEFailed, rndErr, "generate welcome wrap nonce")
		}
		var aad [8]byte
		binary.BigEndian.PutUint64(aad[:], epoch)
		sealedSecret := gcm.Seal(nil, nonce[:], epochSecret, aad[:])
		pubHash := sha256.Sum256(pubBytes)
		entries = appendTLSVector(entries, pubHash[:16])
		entries = appendTLSVector(entries, nonce[:])
		entries = appendTLSVector(entries, sealedSecret)
		count++
	}
	if count == 0 {
		return nil, errorf(ErrorCodeDAVEFailed, "no valid recipients for dave epoch envelope")
	}
	body = binary.BigEndian.AppendUint16(body, uint16(min(count, 0xFFFF)))
	body = append(body, entries...)
	sig := ed25519.Sign(sigPriv, body)
	out := make([]byte, 0, len(body)+2+len(sig))
	out = append(out, body...)
	out = appendTLSVector(out, sig)
	return out, nil
}

func (s *DAVESession) unsealEpochEnvelopeLocked(payload []byte) (epoch uint64, epochSecret []byte, err error) {
	if len(payload) < 8+2 {
		return 0, nil, errorf(ErrorCodeDAVEFailed, "mls epoch envelope too short")
	}
	epoch = binary.BigEndian.Uint64(payload[0:8])
	rest := payload[8:]
	ephPubBytes, rest, err := readTLSVector(rest)
	if err != nil || len(ephPubBytes) != daveX25519PubLen {
		return 0, nil, errorf(ErrorCodeDAVEFailed, "invalid ephemeral public key in mls envelope")
	}
	sigPubBytes, rest, err := readTLSVector(rest)
	if err != nil || len(sigPubBytes) != ed25519.PublicKeySize {
		return 0, nil, errorf(ErrorCodeDAVEFailed, "invalid sender signature key in mls envelope")
	}
	if len(rest) < 2 {
		return 0, nil, errorf(ErrorCodeDAVEFailed, "missing recipient count in mls envelope")
	}
	recipientCount := int(binary.BigEndian.Uint16(rest[0:2]))
	rest = rest[2:]
	if recipientCount <= 0 || recipientCount > daveMaxRosterEntries {
		return 0, nil, errorf(ErrorCodeDAVEFailed, "invalid recipient count in mls envelope")
	}

	type wrappedEntry struct {
		keyID      []byte
		nonce      []byte
		ciphertext []byte
	}
	entries := make([]wrappedEntry, 0, recipientCount)
	for range recipientCount {
		keyID, next, rErr := readTLSVector(rest)
		if rErr != nil {
			return 0, nil, rErr
		}
		nonce, next, rErr := readTLSVector(next)
		if rErr != nil {
			return 0, nil, rErr
		}
		ct, next, rErr := readTLSVector(next)
		if rErr != nil {
			return 0, nil, rErr
		}
		rest = next
		entries = append(entries, wrappedEntry{keyID: keyID, nonce: nonce, ciphertext: ct})
	}
	signedLen := len(payload) - len(rest)
	sig, trailing, err := readTLSVector(rest)
	if err != nil || len(sig) != ed25519.SignatureSize || len(trailing) != 0 {
		return 0, nil, errorf(ErrorCodeDAVEFailed, "invalid signature in mls envelope")
	}
	if !ed25519.Verify(ed25519.PublicKey(sigPubBytes), payload[:signedLen], sig) {
		return 0, nil, errorf(ErrorCodeDAVEFailed, "mls envelope signature verification failed")
	}

	ephPub, err := ecdh.X25519().NewPublicKey(ephPubBytes)
	if err != nil {
		return 0, nil, wrapf(ErrorCodeDAVEFailed, err, "parse ephemeral x25519 public key")
	}
	shared, err := s.dhPriv.ECDH(ephPub)
	if err != nil {
		return 0, nil, wrapf(ErrorCodeDAVEFailed, err, "x25519 key agreement")
	}
	wrapKey, err := hkdf.Key(sha256.New, shared, ephPubBytes, "Discord DAVE MLS Welcome Wrap", daveKeyLen)
	if err != nil {
		return 0, nil, wrapf(ErrorCodeDAVEFailed, err, "derive welcome unwrap key")
	}
	block, err := aes.NewCipher(wrapKey)
	if err != nil {
		return 0, nil, wrapf(ErrorCodeDAVEFailed, err, "create welcome unwrap cipher")
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return 0, nil, wrapf(ErrorCodeDAVEFailed, err, "create welcome unwrap gcm")
	}
	selfHash := sha256.Sum256(s.dhPriv.PublicKey().Bytes())
	var aad [8]byte
	binary.BigEndian.PutUint64(aad[:], epoch)
	for _, entry := range entries {
		if len(entry.nonce) != daveNonceLen || subtle.ConstantTimeCompare(entry.keyID, selfHash[:16]) != 1 {
			continue
		}
		plain, openErr := gcm.Open(nil, entry.nonce, entry.ciphertext, aad[:])
		if openErr != nil || len(plain) != daveEpochSecretLen {
			return 0, nil, errorf(ErrorCodeDAVEFailed, "decrypt mls epoch secret failed")
		}
		return epoch, plain, nil
	}
	return 0, nil, errorf(ErrorCodeDAVEFailed, "mls envelope contains no entry for local key package")
}

func (s *DAVESession) HandleAnnounceCommitTransition(transitionID uint16, commit []byte) error {
	if s == nil {
		return errorf(ErrorCodeInvalidArgument, "dave session must not be nil")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	epoch, secretVec, err := s.unsealEpochEnvelopeLocked(commit)
	if err != nil {
		return err
	}
	s.pending[transitionID] = &daveEpochState{
		epoch:           epoch,
		protocolVersion: DAVEMaxProtocolVersion,
		secret:          secretVec,
		ratchets:        map[string]*daveKeyRatchet{},
	}
	return nil
}

func (s *DAVESession) HandleWelcome(transitionID uint16, welcome []byte) error {
	if s == nil {
		return errorf(ErrorCodeInvalidArgument, "dave session must not be nil")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	epoch, secretVec, err := s.unsealEpochEnvelopeLocked(welcome)
	if err != nil {
		return err
	}
	s.pending[transitionID] = &daveEpochState{
		epoch:           epoch,
		protocolVersion: DAVEMaxProtocolVersion,
		secret:          secretVec,
		ratchets:        map[string]*daveKeyRatchet{},
	}
	return nil
}

func (s *DAVESession) HandlePrepareTransition(transitionID, protocolVersion uint16) error {
	if s == nil {
		return errorf(ErrorCodeInvalidArgument, "dave session must not be nil")
	}
	if protocolVersion > DAVEMaxProtocolVersion {
		return errorf(ErrorCodeDAVEFailed, "unsupported dave transition protocol version %d", protocolVersion)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if protocolVersion == 0 {
		s.pending[transitionID] = &daveEpochState{
			epoch:           0,
			protocolVersion: 0,
			ratchets:        map[string]*daveKeyRatchet{},
		}
		return nil
	}
	s.requiredVersion = protocolVersion
	if _, exists := s.pending[transitionID]; !exists && s.active != nil && len(s.active.secret) == daveEpochSecretLen {
		s.pending[transitionID] = &daveEpochState{
			epoch:           s.active.epoch,
			protocolVersion: protocolVersion,
			secret:          slices.Clone(s.active.secret),
			ratchets:        map[string]*daveKeyRatchet{},
		}
	}
	return nil
}

func (s *DAVESession) HandleExecuteTransition(transitionID uint16) error {
	if s == nil {
		return errorf(ErrorCodeInvalidArgument, "dave session must not be nil")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	next, ok := s.pending[transitionID]
	if !ok {
		return errorf(ErrorCodeDAVEFailed, "unknown dave transition id %d", transitionID)
	}
	delete(s.pending, transitionID)
	s.previous = s.active
	s.active = next
	s.requiredVersion = next.protocolVersion
	s.sendNonce = 0
	return nil
}

func (s *DAVESession) ActivateEpochForPeer(epoch uint64, epochSecret []byte) error {
	if s == nil {
		return errorf(ErrorCodeInvalidArgument, "dave session must not be nil")
	}
	if len(epochSecret) != daveEpochSecretLen {
		return errorf(ErrorCodeDAVEFailed, "epoch secret must be %d bytes", daveEpochSecretLen)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.previous = s.active
	s.active = &daveEpochState{
		epoch:           epoch,
		protocolVersion: DAVEMaxProtocolVersion,
		secret:          slices.Clone(epochSecret),
		ratchets:        map[string]*daveKeyRatchet{},
	}
	s.requiredVersion = DAVEMaxProtocolVersion
	s.sendNonce = 0
	return nil
}

func (s *DAVESession) EncryptFrame(plaintext []byte) ([]byte, error) {
	return s.EncryptFrameWithRanges(plaintext, nil)
}

func (s *DAVESession) EncryptFrameWithRanges(plaintext []byte, unencrypted []UnencryptedRange) ([]byte, error) {
	if s == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "dave session must not be nil")
	}
	if bytes.Equal(plaintext, daveOpusSilence) {
		return slices.Clone(daveOpusSilence), nil
	}
	s.mu.Lock()
	active := s.active
	required := s.requiredVersion
	if active == nil || active.protocolVersion == 0 {
		s.mu.Unlock()
		if required > 0 {
			return nil, errorf(ErrorCodeDAVEFailed, "dave e2ee epoch is required before sending media")
		}
		return slices.Clone(plaintext), nil
	}
	nonceVal := s.sendNonce
	s.sendNonce++
	s.mu.Unlock()

	ratchet, err := active.ratchetFor(s.selfUserID)
	if err != nil {
		return nil, err
	}
	if err := validateRanges(len(plaintext), unencrypted); err != nil {
		return nil, err
	}
	aad, toEncrypt := splitRanges(plaintext, unencrypted)
	gen := nonceVal >> daveGenerationShift
	key, err := ratchet.KeyForGeneration(gen)
	if err != nil {
		return nil, err
	}
	nonce := formatDAVENonce(nonceVal)
	ciphertext, tag, err := sealDAVEGCM8(key, nonce[:], toEncrypt, aad)
	if err != nil {
		return nil, err
	}

	interleaved := mergeRanges(len(plaintext), plaintext, ciphertext, unencrypted)
	nonceEncoded := EncodeULEB128(uint64(nonceVal))
	rangesEncoded := encodeRanges(unencrypted)
	suppLen := len(tag) + len(nonceEncoded) + len(rangesEncoded) + 1 + 2
	if suppLen > 255 {
		return nil, errorf(ErrorCodeDAVEFailed, "dave supplemental trailer exceeds 255 bytes")
	}

	out := make([]byte, 0, len(interleaved)+suppLen)
	out = append(out, interleaved...)
	out = append(out, tag...)
	out = append(out, nonceEncoded...)
	out = append(out, rangesEncoded...)
	out = append(out, byte(suppLen), daveMagic0, daveMagic1)
	return out, nil
}

func (s *DAVESession) DecryptFrame(senderUserID string, frame []byte) ([]byte, error) {
	if s == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "dave session must not be nil")
	}
	if bytes.Equal(frame, daveOpusSilence) {
		return slices.Clone(daveOpusSilence), nil
	}
	uid := strings.TrimSpace(senderUserID)
	if uid == "" {
		return nil, errorf(ErrorCodeDAVEFailed, "sender user id must not be empty")
	}
	s.mu.Lock()
	active := s.active
	prev := s.previous
	required := s.requiredVersion
	s.mu.Unlock()

	if active == nil || active.protocolVersion == 0 {
		if required > 0 {
			return nil, errorf(ErrorCodeDAVEFailed, "dave e2ee epoch is required before decrypting media")
		}
		return slices.Clone(frame), nil
	}
	if len(frame) < daveTagLen+4 {
		return nil, errorf(ErrorCodeDAVEFailed, "dave frame too short")
	}
	if frame[len(frame)-2] != daveMagic0 || frame[len(frame)-1] != daveMagic1 {
		return nil, errorf(ErrorCodeDAVEFailed, "missing dave magic marker")
	}
	suppLen := int(frame[len(frame)-3])
	if suppLen < daveTagLen+4 || suppLen > len(frame) {
		return nil, errorf(ErrorCodeDAVEFailed, "invalid dave supplemental size")
	}
	mediaLen := len(frame) - suppLen
	media := frame[:mediaLen]
	supp := frame[mediaLen : len(frame)-3]
	tag := supp[:daveTagLen]
	meta := supp[daveTagLen:]

	nonceVal64, consumed, err := DecodeULEB128(meta)
	if err != nil || nonceVal64 > 0xFFFFFFFF {
		return nil, errorf(ErrorCodeDAVEFailed, "invalid dave sync nonce")
	}
	ranges, err := decodeRanges(meta[consumed:])
	if err != nil {
		return nil, err
	}
	if err := validateRanges(len(media), ranges); err != nil {
		return nil, err
	}
	aad, ciphertext := splitRanges(media, ranges)

	nonceVal := uint32(nonceVal64)
	plaintext, err := decryptWithEpochState(active, uid, nonceVal, aad, ciphertext, tag)
	if err != nil && prev != nil && prev.protocolVersion > 0 {
		plaintext, err = decryptWithEpochState(prev, uid, nonceVal, aad, ciphertext, tag)
	}
	if err != nil {
		return nil, err
	}
	return mergeRanges(len(media), media, plaintext, ranges), nil
}

func decryptWithEpochState(state *daveEpochState, senderUserID string, nonceVal uint32, aad, ciphertext, tag []byte) ([]byte, error) {
	if state == nil || len(state.secret) == 0 {
		return nil, errorf(ErrorCodeDAVEFailed, "dave epoch state is empty")
	}
	ratchet, err := state.ratchetFor(senderUserID)
	if err != nil {
		return nil, err
	}
	gen := nonceVal >> daveGenerationShift
	key, err := ratchet.DeriveGenerationKey(gen)
	if err != nil {
		return nil, err
	}
	nonce := formatDAVENonce(nonceVal)
	out, err := openDAVEGCM8(key, nonce[:], ciphertext, tag, aad)
	if err != nil {
		return nil, err
	}
	if commitErr := ratchet.CommitGeneration(gen); commitErr != nil {
		return nil, commitErr
	}
	return out, nil
}

func sealDAVEGCM8(key, nonce, plaintext, aad []byte) (ciphertext, tag []byte, err error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, nil, wrapf(ErrorCodeDAVEFailed, err, "create aes cipher")
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, nil, wrapf(ErrorCodeDAVEFailed, err, "create aes-gcm cipher")
	}
	sealed := gcm.Seal(nil, nonce, plaintext, aad)
	ctLen := len(plaintext)
	return sealed[:ctLen], sealed[ctLen : ctLen+daveTagLen], nil
}

func openDAVEGCM8(key, nonce, ciphertext, tag, aad []byte) ([]byte, error) {
	if len(tag) != daveTagLen || len(nonce) != daveNonceLen {
		return nil, errorf(ErrorCodeDAVEFailed, "invalid dave tag or nonce length")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, wrapf(ErrorCodeDAVEFailed, err, "create aes cipher")
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, wrapf(ErrorCodeDAVEFailed, err, "create aes-gcm cipher")
	}
	var iv [aes.BlockSize]byte
	copy(iv[:daveNonceLen], nonce)
	binary.BigEndian.PutUint32(iv[daveNonceLen:], 2)
	plaintext := make([]byte, len(ciphertext))
	cipher.NewCTR(block, iv[:]).XORKeyStream(plaintext, ciphertext)
	expected := gcm.Seal(nil, nonce, plaintext, aad)
	expectedTag := expected[len(plaintext) : len(plaintext)+daveTagLen]
	if subtle.ConstantTimeCompare(expectedTag, tag) != 1 {
		clear(plaintext)
		return nil, errorf(ErrorCodeDAVEFailed, "authenticate dave frame")
	}
	return plaintext, nil
}

func formatDAVENonce(nonceVal uint32) [daveNonceLen]byte {
	var nonce [daveNonceLen]byte
	binary.BigEndian.PutUint32(nonce[daveNonceLen-4:], nonceVal)
	return nonce
}

func validateRanges(frameLen int, ranges []UnencryptedRange) error {
	if frameLen < 0 {
		return errorf(ErrorCodeDAVEFailed, "negative frame length")
	}
	if len(ranges) > daveMaxUnencryptedRanges {
		return errorf(ErrorCodeDAVEFailed, "too many unencrypted ranges")
	}
	var cursor uint64
	limit := uint64(frameLen)
	for _, r := range ranges {
		if r.Offset < cursor || r.Length > limit || r.Offset > limit-r.Length {
			return errorf(ErrorCodeDAVEFailed, "unencrypted range out of bounds")
		}
		cursor = r.Offset + r.Length
	}
	return nil
}

func splitRanges(buf []byte, ranges []UnencryptedRange) (unencrypted, encrypted []byte) {
	if len(ranges) == 0 {
		return nil, buf
	}
	unencrypted = make([]byte, 0, len(buf))
	encrypted = make([]byte, 0, len(buf))
	pos := uint64(0)
	for _, r := range ranges {
		if r.Offset > pos {
			encrypted = append(encrypted, buf[pos:r.Offset]...)
		}
		end := r.Offset + r.Length
		unencrypted = append(unencrypted, buf[r.Offset:end]...)
		pos = end
	}
	if pos < uint64(len(buf)) {
		encrypted = append(encrypted, buf[pos:]...)
	}
	return unencrypted, encrypted
}

func mergeRanges(totalLen int, orig, transformed []byte, ranges []UnencryptedRange) []byte {
	if len(ranges) == 0 || totalLen <= 0 {
		return slices.Clone(transformed)
	}
	out := make([]byte, totalLen)
	pos := uint64(0)
	tPos := uint64(0)
	limit := uint64(totalLen)
	for _, r := range ranges {
		if r.Offset > pos {
			segLen := r.Offset - pos
			copy(out[pos:r.Offset], transformed[tPos:tPos+segLen])
			tPos += segLen
		}
		end := r.Offset + r.Length
		copy(out[r.Offset:end], orig[r.Offset:end])
		pos = end
	}
	if pos < limit {
		copy(out[pos:], transformed[tPos:])
	}
	return out
}

func encodeRanges(ranges []UnencryptedRange) []byte {
	if len(ranges) == 0 {
		return nil
	}
	out := make([]byte, 0, len(ranges)*4)
	for _, r := range ranges {
		out = append(out, EncodeULEB128(r.Offset)...)
		out = append(out, EncodeULEB128(r.Length)...)
	}
	return out
}

func decodeRanges(data []byte) ([]UnencryptedRange, error) {
	if len(data) == 0 {
		return nil, nil
	}
	ranges := make([]UnencryptedRange, 0, 4)
	rest := data
	for len(rest) > 0 {
		if len(ranges) >= daveMaxUnencryptedRanges {
			return nil, errorf(ErrorCodeDAVEFailed, "too many unencrypted ranges in trailer")
		}
		offset, n1, err := DecodeULEB128(rest)
		if err != nil || n1 <= 0 || n1 > len(rest) {
			return nil, errorf(ErrorCodeDAVEFailed, "invalid unencrypted range offset")
		}
		rest = rest[n1:]
		length, n2, err := DecodeULEB128(rest)
		if err != nil || n2 <= 0 || n2 > len(rest) {
			return nil, errorf(ErrorCodeDAVEFailed, "invalid unencrypted range length")
		}
		rest = rest[n2:]
		ranges = append(ranges, UnencryptedRange{Offset: offset, Length: length})
	}
	return ranges, nil
}

func appendTLSVector(dst, payload []byte) []byte {
	n := min(len(payload), 0xFFFF)
	dst = append(dst, byte((n>>8)&0xFF), byte(n&0xFF))
	return append(dst, payload[:n]...)
}

func readTLSVector(src []byte) (vec, rest []byte, err error) {
	if len(src) < 2 {
		return nil, nil, errorf(ErrorCodeDAVEFailed, "truncated tls vector header")
	}
	n := int(binary.BigEndian.Uint16(src[0:2]))
	if len(src)-2 < n {
		return nil, nil, errorf(ErrorCodeDAVEFailed, "truncated tls vector body")
	}
	return src[2 : 2+n], src[2+n:], nil
}

func deriveDAVEEpochSecret(prevSecret []byte, channelID string, epoch uint64, externalSender, proposalBody []byte) ([]byte, error) {
	h := sha256.New()
	_, _ = h.Write([]byte("Discord DAVE MLS v1"))
	_, _ = h.Write(prevSecret)
	_, _ = h.Write([]byte(channelID))
	var epochBuf [8]byte
	binary.BigEndian.PutUint64(epochBuf[:], epoch)
	_, _ = h.Write(epochBuf[:])
	_, _ = h.Write(externalSender)
	_, _ = h.Write(proposalBody)
	ikm := h.Sum(nil)
	return hkdf.Key(sha256.New, ikm, nil, "Discord DAVE Epoch Secret", daveEpochSecretLen)
}
