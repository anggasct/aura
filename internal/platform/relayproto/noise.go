package relayproto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"math"
	"sync"
)

const (
	NoiseProtocolName        = "Noise_NK_25519_AESGCM_SHA256"
	NoiseMsg1Version    byte = 0x01
	NoiseMsg1Len             = 32 + 1 + 16
	NoiseMsg2Len             = 32 + 16
	NoiseRekeyThreshold      = uint64(1 << 20)
	noiseMaxRekeys           = uint64(1 << 20)
	noiseKeySize             = 32
	noiseNonceSize           = 12
)

var (
	rekeyNonceBytes = [noiseNonceSize]byte{0, 0, 0, 0, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff}
	rekeyZeroPlain  = [noiseKeySize]byte{}
)

type CipherState struct {
	mu     sync.Mutex
	key    [noiseKeySize]byte
	aead   cipher.AEAD
	hasKey bool
	nonce  uint64
	rekeys uint64
	closed bool
}

func newCipherState(key []byte) (*CipherState, error) {
	if len(key) != noiseKeySize {
		return nil, errNew(ErrorCodeInvalidArgument, "cipher state key must be 32 bytes")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, errWrap(ErrorCodeHandshakeFailed, "create aes cipher", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, errWrap(ErrorCodeHandshakeFailed, "create aes-gcm cipher", err)
	}
	cs := &CipherState{
		aead:   aead,
		hasKey: true,
	}
	copy(cs.key[:], key)
	return cs, nil
}

func (c *CipherState) initKey(key []byte) error {
	if len(key) != noiseKeySize {
		return errNew(ErrorCodeInvalidArgument, "cipher state key must be 32 bytes")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return errWrap(ErrorCodeHandshakeFailed, "create aes cipher", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return errWrap(ErrorCodeHandshakeFailed, "create aes-gcm cipher", err)
	}
	copy(c.key[:], key)
	c.aead = aead
	c.hasKey = true
	c.nonce = 0
	return nil
}

func (c *CipherState) encryptWithAD(ad, plaintext []byte) ([]byte, error) {
	if !c.hasKey || c.aead == nil {
		out := make([]byte, len(plaintext))
		copy(out, plaintext)
		return out, nil
	}
	if c.nonce == math.MaxUint64 {
		return nil, errNew(ErrorCodeCounterExhausted, "noise cipher nonce exhausted")
	}
	var nonce [noiseNonceSize]byte
	binary.BigEndian.PutUint64(nonce[4:12], c.nonce)
	out := c.aead.Seal(nil, nonce[:], plaintext, ad)
	c.nonce++
	return out, nil
}

func (c *CipherState) decryptWithAD(ad, ciphertext []byte) ([]byte, error) {
	if !c.hasKey || c.aead == nil {
		out := make([]byte, len(ciphertext))
		copy(out, ciphertext)
		return out, nil
	}
	if c.nonce == math.MaxUint64 {
		return nil, errNew(ErrorCodeCounterExhausted, "noise cipher nonce exhausted")
	}
	var nonce [noiseNonceSize]byte
	binary.BigEndian.PutUint64(nonce[4:12], c.nonce)
	out, err := c.aead.Open(nil, nonce[:], ciphertext, ad)
	if err != nil {
		return nil, errWrap(ErrorCodeDecryptFailed, "noise aead decryption failed", err)
	}
	c.nonce++
	return out, nil
}

func (c *CipherState) rekeyLocked() error {
	if !c.hasKey || c.aead == nil || c.closed {
		return errNew(ErrorCodeStreamClosed, "cipher state is closed")
	}
	if c.rekeys >= noiseMaxRekeys {
		c.zeroLocked()
		return errNew(ErrorCodeCounterExhausted, "noise rekey limit exceeded")
	}
	out := c.aead.Seal(nil, rekeyNonceBytes[:], rekeyZeroPlain[:], nil)
	nextKey := out[:noiseKeySize]
	block, err := aes.NewCipher(nextKey)
	if err != nil {
		c.zeroLocked()
		return errWrap(ErrorCodeHandshakeFailed, "rekey aes cipher", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		c.zeroLocked()
		return errWrap(ErrorCodeHandshakeFailed, "rekey aes-gcm cipher", err)
	}
	clear(c.key[:])
	copy(c.key[:], nextKey)
	clear(out)
	c.aead = aead
	c.nonce = 0
	c.rekeys++
	return nil
}

func (c *CipherState) Encrypt(plaintext []byte) ([]byte, error) {
	if c == nil {
		return nil, errNew(ErrorCodeStreamClosed, "cipher state is nil")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || !c.hasKey || c.aead == nil {
		return nil, errNew(ErrorCodeStreamClosed, "cipher state is closed")
	}
	if c.nonce == NoiseRekeyThreshold {
		if err := c.rekeyLocked(); err != nil {
			return nil, err
		}
	}
	if c.nonce > NoiseRekeyThreshold || c.nonce == math.MaxUint64 {
		c.zeroLocked()
		return nil, errNew(ErrorCodeCounterExhausted, "noise cipher nonce exhausted")
	}
	var nonce [noiseNonceSize]byte
	binary.BigEndian.PutUint64(nonce[4:12], c.nonce)
	ct := c.aead.Seal(nil, nonce[:], plaintext, nil)
	c.nonce++
	if c.nonce == NoiseRekeyThreshold {
		if err := c.rekeyLocked(); err != nil {
			return nil, err
		}
	}
	return ct, nil
}

func (c *CipherState) Decrypt(ciphertext []byte) ([]byte, error) {
	if c == nil {
		return nil, errNew(ErrorCodeStreamClosed, "cipher state is nil")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || !c.hasKey || c.aead == nil {
		return nil, errNew(ErrorCodeStreamClosed, "cipher state is closed")
	}
	if c.nonce == NoiseRekeyThreshold {
		if err := c.rekeyLocked(); err != nil {
			return nil, err
		}
	}
	if c.nonce > NoiseRekeyThreshold || c.nonce == math.MaxUint64 {
		c.zeroLocked()
		return nil, errNew(ErrorCodeCounterExhausted, "noise cipher nonce exhausted")
	}
	var nonce [noiseNonceSize]byte
	binary.BigEndian.PutUint64(nonce[4:12], c.nonce)
	pt, err := c.aead.Open(nil, nonce[:], ciphertext, nil)
	if err != nil {
		return nil, errWrap(ErrorCodeDecryptFailed, "noise transport decryption failed", err)
	}
	c.nonce++
	if c.nonce == NoiseRekeyThreshold {
		if err := c.rekeyLocked(); err != nil {
			return nil, err
		}
	}
	return pt, nil
}

func (c *CipherState) Nonce() uint64 {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.nonce
}

func (c *CipherState) RekeyCount() uint64 {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.rekeys
}

func (c *CipherState) KeyCopy() []byte {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || !c.hasKey {
		return nil
	}
	out := make([]byte, noiseKeySize)
	copy(out, c.key[:])
	return out
}

func (c *CipherState) IsZeroed() bool {
	if c == nil {
		return true
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closed && !c.hasKey && c.aead == nil && isAllZero(c.key[:])
}

func (c *CipherState) Zero() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.zeroLocked()
}

func (c *CipherState) zeroLocked() {
	clear(c.key[:])
	c.aead = nil
	c.hasKey = false
	c.nonce = 0
	c.closed = true
}

func (c *CipherState) advanceNonceForTest(n uint64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || !c.hasKey {
		return errNew(ErrorCodeStreamClosed, "cipher state is closed")
	}
	c.nonce = n
	return nil
}

type TransportSession struct {
	Send          *CipherState
	Recv          *CipherState
	HandshakeHash [sha256.Size]byte
}

func (s *TransportSession) Zero() {
	if s == nil {
		return
	}
	if s.Send != nil {
		s.Send.Zero()
	}
	if s.Recv != nil {
		s.Recv.Zero()
	}
	clear(s.HandshakeHash[:])
}

type symmetricState struct {
	cs CipherState
	ck [sha256.Size]byte
	h  [sha256.Size]byte
}

func newSymmetricState(routeID string, responderStaticPub []byte) (*symmetricState, error) {
	if err := ValidateRouteID(routeID); err != nil {
		return nil, err
	}
	if len(responderStaticPub) != 32 {
		return nil, errNew(ErrorCodeInvalidArgument, "responder static x25519 public key must be 32 bytes")
	}
	if _, err := ecdh.X25519().NewPublicKey(responderStaticPub); err != nil {
		return nil, errWrap(ErrorCodeInvalidArgument, "invalid responder static x25519 public key", err)
	}
	ss := &symmetricState{}
	copy(ss.h[:], NoiseProtocolName)
	ss.ck = ss.h

	prologue := make([]byte, 0, len(noiseProloguePrefix)+len(routeID))
	prologue = append(prologue, noiseProloguePrefix...)
	prologue = append(prologue, routeID...)
	ss.mixHash(prologue)
	ss.mixHash(responderStaticPub)
	return ss, nil
}

func (s *symmetricState) mixHash(data []byte) {
	h := sha256.New()
	_, _ = h.Write(s.h[:])
	_, _ = h.Write(data)
	h.Sum(s.h[:0])
}

func (s *symmetricState) mixKey(ikm []byte) error {
	nextCK, tempK := noiseHKDF2(s.ck[:], ikm)
	s.ck = nextCK
	err := s.cs.initKey(tempK[:])
	clear(tempK[:])
	return err
}

func (s *symmetricState) encryptAndHash(plaintext []byte) ([]byte, error) {
	ct, err := s.cs.encryptWithAD(s.h[:], plaintext)
	if err != nil {
		return nil, err
	}
	s.mixHash(ct)
	return ct, nil
}

func (s *symmetricState) decryptAndHash(ciphertext []byte) ([]byte, error) {
	pt, err := s.cs.decryptWithAD(s.h[:], ciphertext)
	if err != nil {
		return nil, err
	}
	s.mixHash(ciphertext)
	return pt, nil
}

func (s *symmetricState) split(initiator bool) (*TransportSession, error) {
	k1, k2 := noiseHKDF2(s.ck[:], nil)
	defer func() {
		clear(k1[:])
		clear(k2[:])
		s.zero()
	}()
	c1, err := newCipherState(k1[:])
	if err != nil {
		return nil, err
	}
	c2, err := newCipherState(k2[:])
	if err != nil {
		c1.Zero()
		return nil, err
	}
	sess := &TransportSession{
		HandshakeHash: s.h,
	}
	if initiator {
		sess.Send = c1
		sess.Recv = c2
	} else {
		sess.Send = c2
		sess.Recv = c1
	}
	return sess, nil
}

func (s *symmetricState) zero() {
	s.cs.Zero()
	clear(s.ck[:])
	clear(s.h[:])
}

func noiseHKDF2(ck, ikm []byte) (out1, out2 [sha256.Size]byte) {
	mac := hmac.New(sha256.New, ck)
	_, _ = mac.Write(ikm)
	var tempKey [sha256.Size]byte
	mac.Sum(tempKey[:0])

	mac1 := hmac.New(sha256.New, tempKey[:])
	_, _ = mac1.Write([]byte{0x01})
	mac1.Sum(out1[:0])

	mac2 := hmac.New(sha256.New, tempKey[:])
	_, _ = mac2.Write(out1[:])
	_, _ = mac2.Write([]byte{0x02})
	mac2.Sum(out2[:0])

	clear(tempKey[:])
	return out1, out2
}

func x25519DH(priv *ecdh.PrivateKey, peerPubRaw []byte) ([]byte, error) {
	if priv == nil {
		return nil, errNew(ErrorCodeHandshakeFailed, "x25519 private key is nil")
	}
	pub, err := ecdh.X25519().NewPublicKey(peerPubRaw)
	if err != nil {
		return nil, errWrap(ErrorCodeHandshakeFailed, "invalid x25519 peer public key", err)
	}
	shared, err := priv.ECDH(pub)
	if err != nil {
		return nil, errWrap(ErrorCodeHandshakeFailed, "x25519 key agreement failed", err)
	}
	if len(shared) != 32 || isAllZero(shared) {
		clear(shared)
		return nil, errNew(ErrorCodeHandshakeFailed, "x25519 shared secret is all-zero")
	}
	return shared, nil
}

func isAllZero(b []byte) bool {
	var acc byte
	for _, v := range b {
		acc |= v
	}
	return subtle.ConstantTimeByteEq(acc, 0) == 1
}

type NoiseNKInitiator struct {
	ss          *symmetricState
	rsPub       []byte
	localEphem  *ecdh.PrivateKey
	msg1Written bool
	finished    bool
}

func NewNoiseNKInitiator(routeID string, responderStaticPub []byte) (*NoiseNKInitiator, error) {
	return newNoiseNKInitiatorWithEphemeral(routeID, responderStaticPub, nil)
}

func newNoiseNKInitiatorWithEphemeral(routeID string, responderStaticPub []byte, ephem *ecdh.PrivateKey) (*NoiseNKInitiator, error) {
	ss, err := newSymmetricState(routeID, responderStaticPub)
	if err != nil {
		return nil, err
	}
	rsCopy := make([]byte, len(responderStaticPub))
	copy(rsCopy, responderStaticPub)
	return &NoiseNKInitiator{
		ss:         ss,
		rsPub:      rsCopy,
		localEphem: ephem,
	}, nil
}

func (n *NoiseNKInitiator) WriteMsg1() ([]byte, error) {
	if n == nil || n.ss == nil {
		return nil, errNew(ErrorCodeHandshakeFailed, "initiator handshake state is nil")
	}
	if n.msg1Written || n.finished {
		return nil, errNew(ErrorCodeProtocolViolation, "msg1 already written")
	}
	if n.localEphem == nil {
		ephem, err := ecdh.X25519().GenerateKey(rand.Reader)
		if err != nil {
			n.finished = true
			n.ss.zero()
			return nil, errWrap(ErrorCodeHandshakeFailed, "generate initiator ephemeral x25519 key", err)
		}
		n.localEphem = ephem
	}
	ePub := n.localEphem.PublicKey().Bytes()
	n.ss.mixHash(ePub)
	shared, err := x25519DH(n.localEphem, n.rsPub)
	if err != nil {
		n.finished = true
		n.localEphem = nil
		n.ss.zero()
		return nil, err
	}
	err = n.ss.mixKey(shared)
	clear(shared)
	if err != nil {
		n.finished = true
		n.localEphem = nil
		n.ss.zero()
		return nil, err
	}
	ct, err := n.ss.encryptAndHash([]byte{NoiseMsg1Version})
	if err != nil {
		n.finished = true
		n.localEphem = nil
		n.ss.zero()
		return nil, err
	}
	out := make([]byte, 0, len(ePub)+len(ct))
	out = append(out, ePub...)
	out = append(out, ct...)
	n.msg1Written = true
	return out, nil
}

func (n *NoiseNKInitiator) ReadMsg2(msg2 []byte) (*TransportSession, error) {
	if n == nil || n.ss == nil {
		return nil, errNew(ErrorCodeHandshakeFailed, "initiator handshake state is nil")
	}
	if !n.msg1Written || n.finished {
		return nil, errNew(ErrorCodeProtocolViolation, "invalid initiator handshake state for msg2")
	}
	defer func() {
		n.finished = true
		n.localEphem = nil
		if n.ss != nil {
			n.ss.zero()
		}
	}()
	if len(msg2) != NoiseMsg2Len {
		return nil, errNew(ErrorCodeHandshakeFailed, "msg2 has invalid length")
	}
	rePub := msg2[:32]
	n.ss.mixHash(rePub)
	shared, err := x25519DH(n.localEphem, rePub)
	if err != nil {
		return nil, err
	}
	err = n.ss.mixKey(shared)
	clear(shared)
	if err != nil {
		return nil, err
	}
	pt, err := n.ss.decryptAndHash(msg2[32:])
	if err != nil {
		return nil, err
	}
	if len(pt) != 0 {
		return nil, errNew(ErrorCodeProtocolViolation, "msg2 payload must be empty")
	}
	return n.ss.split(true)
}

type NoiseNKResponder struct {
	ss          *symmetricState
	staticPriv  *ecdh.PrivateKey
	localEphem  *ecdh.PrivateKey
	remoteEphem []byte
	msg1Read    bool
	finished    bool
}

func NewNoiseNKResponder(routeID string, staticPriv *ecdh.PrivateKey) (*NoiseNKResponder, error) {
	return newNoiseNKResponderWithEphemeral(routeID, staticPriv, nil)
}

func newNoiseNKResponderWithEphemeral(routeID string, staticPriv, ephem *ecdh.PrivateKey) (*NoiseNKResponder, error) {
	if staticPriv == nil {
		return nil, errNew(ErrorCodeInvalidArgument, "responder static x25519 private key is required")
	}
	ss, err := newSymmetricState(routeID, staticPriv.PublicKey().Bytes())
	if err != nil {
		return nil, err
	}
	return &NoiseNKResponder{
		ss:         ss,
		staticPriv: staticPriv,
		localEphem: ephem,
	}, nil
}

func (n *NoiseNKResponder) ReadMsg1(msg1 []byte) error {
	if n == nil || n.ss == nil {
		return errNew(ErrorCodeHandshakeFailed, "responder handshake state is nil")
	}
	if n.msg1Read || n.finished {
		return errNew(ErrorCodeProtocolViolation, "msg1 already processed")
	}
	if len(msg1) != NoiseMsg1Len {
		n.finished = true
		n.ss.zero()
		return errNew(ErrorCodeHandshakeFailed, "msg1 has invalid length")
	}
	rePub := make([]byte, 32)
	copy(rePub, msg1[:32])
	n.ss.mixHash(rePub)
	shared, err := x25519DH(n.staticPriv, rePub)
	if err != nil {
		n.finished = true
		n.ss.zero()
		return err
	}
	err = n.ss.mixKey(shared)
	clear(shared)
	if err != nil {
		n.finished = true
		n.ss.zero()
		return err
	}
	pt, err := n.ss.decryptAndHash(msg1[32:])
	if err != nil {
		n.finished = true
		n.ss.zero()
		return err
	}
	if len(pt) != 1 || pt[0] != NoiseMsg1Version {
		n.finished = true
		n.ss.zero()
		return errNew(ErrorCodeProtocolViolation, "msg1 payload must be single version byte 0x01")
	}
	n.remoteEphem = rePub
	n.msg1Read = true
	return nil
}

func (n *NoiseNKResponder) WriteMsg2() ([]byte, *TransportSession, error) {
	if n == nil || n.ss == nil {
		return nil, nil, errNew(ErrorCodeHandshakeFailed, "responder handshake state is nil")
	}
	if !n.msg1Read || n.finished {
		return nil, nil, errNew(ErrorCodeProtocolViolation, "invalid responder handshake state for msg2")
	}
	defer func() {
		n.finished = true
		n.localEphem = nil
		clear(n.remoteEphem)
		n.remoteEphem = nil
		if n.ss != nil {
			n.ss.zero()
		}
	}()
	if n.localEphem == nil {
		ephem, err := ecdh.X25519().GenerateKey(rand.Reader)
		if err != nil {
			return nil, nil, errWrap(ErrorCodeHandshakeFailed, "generate responder ephemeral x25519 key", err)
		}
		n.localEphem = ephem
	}
	ePub := n.localEphem.PublicKey().Bytes()
	n.ss.mixHash(ePub)
	shared, err := x25519DH(n.localEphem, n.remoteEphem)
	if err != nil {
		return nil, nil, err
	}
	err = n.ss.mixKey(shared)
	clear(shared)
	if err != nil {
		return nil, nil, err
	}
	ct, err := n.ss.encryptAndHash(nil)
	if err != nil {
		return nil, nil, err
	}
	out := make([]byte, 0, len(ePub)+len(ct))
	out = append(out, ePub...)
	out = append(out, ct...)
	sess, err := n.ss.split(false)
	if err != nil {
		return nil, nil, err
	}
	return out, sess, nil
}
