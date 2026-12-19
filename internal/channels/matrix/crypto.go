//go:build matrix_native

package matrix

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"sync"
	"time"

	"golang.org/x/crypto/hkdf"

	"github.com/anggasct/aura/internal/platform/fault"
)

const (
	AlgorithmMegolm = "m.megolm.v1.aes-sha2"
	AlgorithmOlm    = "m.olm.v1.curve25519-aes-sha2"

	defaultRotationMaxMessages = 100
	defaultRotationMaxAge      = 7 * 24 * time.Hour
	maxRatchetAdvance          = 2000
	maxPendingVerifications    = 64
)

type accountIdentity struct {
	UserID            string `json:"user_id"`
	DeviceID          string `json:"device_id"`
	Curve25519Private []byte `json:"curve25519_private"`
	Curve25519Public  []byte `json:"curve25519_public"`
	Ed25519Private    []byte `json:"ed25519_private"`
	Ed25519Public     []byte `json:"ed25519_public"`
}

type megolmSessionState struct {
	SessionID      string `json:"session_id"`
	RoomID         string `json:"room_id"`
	ChainKey       []byte `json:"chain_key"`
	ChainIndex     int    `json:"chain_index"`
	MinIndex       int    `json:"min_index"`
	KeyShared      bool   `json:"key_shared,omitempty"`
	SigningPrivate []byte `json:"signing_private,omitempty"`
	SigningPublic  []byte `json:"signing_public"`
}

type olmSessionState struct {
	SessionID    string   `json:"session_id"`
	PeerKey      string   `json:"peer_key"`
	SendCounter  uint64   `json:"send_counter"`
	MinCounter   uint64   `json:"min_counter"`
	SeenCounters []uint64 `json:"seen_counters"`
}

type RoomKeyShare struct {
	Algorithm  string `json:"algorithm"`
	RoomID     string `json:"room_id"`
	SessionID  string `json:"session_id"`
	SessionKey string `json:"session_key"`
	SigningKey string `json:"signing_key"`
	ChainIndex int    `json:"chain_index"`
}

type EncryptedEventContent struct {
	Algorithm    string `json:"algorithm"`
	SenderKey    string `json:"sender_key"`
	DeviceID     string `json:"device_id"`
	SessionID    string `json:"session_id"`
	Ciphertext   string `json:"ciphertext"`
	Signature    string `json:"signature"`
	MessageIndex int    `json:"message_index"`
}

type DecryptedRoomEvent struct {
	RoomID  string          `json:"room_id"`
	Type    string          `json:"type"`
	Content json.RawMessage `json:"content"`
}

type InboundReplayCommit struct {
	RoomID         string
	SessionID      string
	MessageIndex   int
	NextChainKey   []byte
	NextChainIndex int
}

type OlmEncryptedContent struct {
	Algorithm    string `json:"algorithm"`
	SenderKey    string `json:"sender_key"`
	SenderDevice string `json:"sender_device"`
	SessionID    string `json:"session_id"`
	Counter      uint64 `json:"counter"`
	Ciphertext   string `json:"ciphertext"`
	Signature    string `json:"signature"`
}

type DecryptedToDeviceEvent struct {
	Sender       string          `json:"sender"`
	SenderDevice string          `json:"sender_device"`
	Recipient    string          `json:"recipient"`
	RecipientKey string          `json:"recipient_key"`
	Type         string          `json:"type"`
	Content      json.RawMessage `json:"content"`
}

type PendingVerification struct {
	UserID        string
	DeviceID      string
	TransactionID string
	LocalPubKey   string
	Commitment    string
	SASCode       string
	CreatedAt     time.Time
}

type CryptoMachine struct {
	store           *Store
	userID          string
	deviceID        string
	rotationMaxMsgs int64
	rotationMaxAge  time.Duration
	mu              sync.Mutex
	identity        *accountIdentity
	verifications   map[string]PendingVerification
}

func NewCryptoMachine(ctx context.Context, store *Store, userID, deviceID string, now time.Time) (*CryptoMachine, error) {
	if store == nil || userID == "" || deviceID == "" {
		return nil, fault.New(ErrorCodeInvalidArgument, "crypto store, user id, and device id are required")
	}
	cm := &CryptoMachine{
		store:           store,
		userID:          userID,
		deviceID:        deviceID,
		rotationMaxMsgs: defaultRotationMaxMessages,
		rotationMaxAge:  defaultRotationMaxAge,
		verifications:   make(map[string]PendingVerification),
	}
	if err := cm.loadOrInitIdentity(ctx, now); err != nil {
		return nil, err
	}
	return cm, nil
}

func (c *CryptoMachine) loadOrInitIdentity(ctx context.Context, now time.Time) error {
	meta, found, err := c.store.LoadAccountState(ctx)
	if err != nil {
		return err
	}
	if found {
		if meta.CryptoVersion != SupportedCryptoVersion {
			return fault.New(ErrorCodeCryptoUnsupported, "stored matrix crypto version is not supported")
		}
		if meta.ProtocolVersion != SupportedProtocolVersion {
			return fault.New(ErrorCodeProtocolUnsupported, "stored matrix protocol version is not supported")
		}
		if meta.UserID != c.userID || meta.DeviceID != c.deviceID {
			return fault.New(ErrorCodeConfigInvalid, "stored matrix account identity does not match configured user or device")
		}
		var id accountIdentity
		if err := json.Unmarshal(meta.Identity, &id); err != nil {
			return fault.Wrap(ErrorCodeCryptoIntegrity, "decode stored matrix identity", err)
		}
		if len(id.Curve25519Private) != 32 || len(id.Ed25519Private) != ed25519.PrivateKeySize {
			return fault.New(ErrorCodeCryptoIntegrity, "stored matrix identity keys are corrupted")
		}
		c.identity = &id
		return nil
	}
	curvePriv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return fault.Wrap(ErrorCodeCryptoIntegrity, "generate curve25519 identity key", err)
	}
	edPub, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return fault.Wrap(ErrorCodeCryptoIntegrity, "generate ed25519 identity key", err)
	}
	id := &accountIdentity{
		UserID:            c.userID,
		DeviceID:          c.deviceID,
		Curve25519Private: curvePriv.Bytes(),
		Curve25519Public:  curvePriv.PublicKey().Bytes(),
		Ed25519Private:    edPriv,
		Ed25519Public:     edPub,
	}
	encoded, err := json.Marshal(id)
	if err != nil {
		return fault.Wrap(ErrorCodeCryptoIntegrity, "encode matrix identity", err)
	}
	if err := c.store.SaveAccountState(ctx, &AccountMetadata{
		Instance:        c.store.instance,
		UserID:          c.userID,
		DeviceID:        c.deviceID,
		CryptoVersion:   SupportedCryptoVersion,
		ProtocolVersion: SupportedProtocolVersion,
		Identity:        encoded,
	}, now); err != nil {
		return err
	}
	c.identity = id
	return nil
}

func (c *CryptoMachine) IdentityKeys() (curve25519Key, ed25519Key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.identity == nil {
		return "", ""
	}
	return base64.RawStdEncoding.EncodeToString(c.identity.Curve25519Public),
		base64.RawStdEncoding.EncodeToString(c.identity.Ed25519Public)
}

func (c *CryptoMachine) SetRotationPolicy(maxMessages int64, maxAge time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if maxMessages > 0 {
		c.rotationMaxMsgs = maxMessages
	}
	if maxAge > 0 {
		c.rotationMaxAge = maxAge
	}
}

func (c *CryptoMachine) PendingOutboundKeyShare(ctx context.Context, roomID string, now time.Time) (share *RoomKeyShare, needed bool, err error) {
	if roomID == "" {
		return nil, false, fault.New(ErrorCodeInvalidArgument, "room id is required")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.store.IsLocked() {
		return nil, false, fault.New(ErrorCodeStoreLocked, "matrix crypto store is locked")
	}
	state, createdShare, err := c.ensureOutboundSessionLocked(ctx, roomID, now)
	if err != nil {
		return nil, false, err
	}
	if createdShare != nil {
		return createdShare, true, nil
	}
	if !state.KeyShared {
		return &RoomKeyShare{
			Algorithm:  AlgorithmMegolm,
			RoomID:     roomID,
			SessionID:  state.SessionID,
			SessionKey: base64.RawStdEncoding.EncodeToString(state.ChainKey),
			SigningKey: base64.RawStdEncoding.EncodeToString(state.SigningPublic),
			ChainIndex: state.ChainIndex,
		}, true, nil
	}
	return nil, false, nil
}

func (c *CryptoMachine) MarkOutboundSessionShared(ctx context.Context, roomID, sessionID string, now time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.store.IsLocked() {
		return fault.New(ErrorCodeStoreLocked, "matrix crypto store is locked")
	}
	stored, found, err := c.store.LoadOutboundSession(ctx, roomID)
	if err != nil {
		return err
	}
	if !found || stored.SessionID != sessionID {
		return nil
	}
	var state megolmSessionState
	if err := json.Unmarshal(stored.SessionData, &state); err != nil {
		return fault.Wrap(ErrorCodeCryptoIntegrity, "decode outbound megolm session", err)
	}
	if state.KeyShared {
		return nil
	}
	state.KeyShared = true
	encoded, err := json.Marshal(state)
	if err != nil {
		return fault.Wrap(ErrorCodeCryptoIntegrity, "encode outbound megolm session", err)
	}
	stored.SessionData = encoded
	stored.RotatedAt = now.UTC()
	return c.store.SaveOutboundSession(ctx, stored)
}

func (c *CryptoMachine) EncryptRoomEvent(ctx context.Context, roomID, eventType string, content any, now time.Time) (*EncryptedEventContent, *RoomKeyShare, error) {
	if roomID == "" || eventType == "" {
		return nil, nil, fault.New(ErrorCodeInvalidArgument, "room id and event type are required")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.store.IsLocked() {
		return nil, nil, fault.New(ErrorCodeStoreLocked, "matrix crypto store is locked")
	}
	sess, share, err := c.ensureOutboundSessionLocked(ctx, roomID, now)
	if err != nil {
		return nil, nil, err
	}
	rawContent, err := json.Marshal(content)
	if err != nil {
		return nil, nil, fault.Wrap(ErrorCodeCryptoIntegrity, "marshal room event content", err)
	}
	inner := DecryptedRoomEvent{
		RoomID:  roomID,
		Type:    eventType,
		Content: rawContent,
	}
	plaintext, err := json.Marshal(inner)
	if err != nil {
		return nil, nil, fault.Wrap(ErrorCodeCryptoIntegrity, "marshal decrypted room envelope", err)
	}
	msgIndex := sess.ChainIndex
	msgKey, nonce, err := deriveMegolmMessageKeys(sess.ChainKey, roomID, sess.SessionID, msgIndex)
	if err != nil {
		return nil, nil, err
	}
	senderKey := base64.RawStdEncoding.EncodeToString(c.identity.Curve25519Public)
	aad := megolmAAD(roomID, sess.SessionID, senderKey, c.deviceID, msgIndex)
	ciphertext, err := aeadSeal(msgKey, nonce, aad, plaintext)
	clear(msgKey)
	if err != nil {
		return nil, nil, err
	}
	sigInput := megolmSignatureInput(aad, ciphertext)
	sig := ed25519.Sign(ed25519.PrivateKey(sess.SigningPrivate), sigInput)

	sess.ChainKey = ratchetStep(sess.ChainKey)
	sess.ChainIndex++
	encodedSess, err := json.Marshal(sess)
	if err != nil {
		return nil, nil, fault.Wrap(ErrorCodeCryptoIntegrity, "encode outbound megolm session", err)
	}
	stored, found, err := c.store.LoadOutboundSession(ctx, roomID)
	createdAt := now.UTC()
	if err == nil && found && stored.SessionID == sess.SessionID {
		createdAt = stored.CreatedAt
	}
	if err := c.store.SaveOutboundSession(ctx, &StoredOutboundSession{
		RoomID:       roomID,
		SessionID:    sess.SessionID,
		SessionData:  encodedSess,
		MessageIndex: int64(sess.ChainIndex),
		CreatedAt:    createdAt,
		RotatedAt:    now.UTC(),
	}); err != nil {
		return nil, nil, err
	}
	return &EncryptedEventContent{
		Algorithm:    AlgorithmMegolm,
		SenderKey:    senderKey,
		DeviceID:     c.deviceID,
		SessionID:    sess.SessionID,
		Ciphertext:   base64.RawStdEncoding.EncodeToString(ciphertext),
		Signature:    base64.RawStdEncoding.EncodeToString(sig),
		MessageIndex: msgIndex,
	}, share, nil
}

func (c *CryptoMachine) ensureOutboundSessionLocked(ctx context.Context, roomID string, now time.Time) (*megolmSessionState, *RoomKeyShare, error) {
	stored, found, err := c.store.LoadOutboundSession(ctx, roomID)
	if err != nil {
		return nil, nil, err
	}
	if found && stored.MessageIndex < c.rotationMaxMsgs && now.UTC().Sub(stored.CreatedAt) < c.rotationMaxAge {
		var state megolmSessionState
		if err := json.Unmarshal(stored.SessionData, &state); err != nil {
			return nil, nil, fault.Wrap(ErrorCodeCryptoIntegrity, "decode outbound megolm session", err)
		}
		return &state, nil, nil
	}
	chainKey := make([]byte, 32)
	if _, err := rand.Read(chainKey); err != nil {
		return nil, nil, fault.Wrap(ErrorCodeCryptoIntegrity, "generate megolm chain key", err)
	}
	sessionIDRaw := make([]byte, 16)
	if _, err := rand.Read(sessionIDRaw); err != nil {
		return nil, nil, fault.Wrap(ErrorCodeCryptoIntegrity, "generate megolm session id", err)
	}
	edPub, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, fault.Wrap(ErrorCodeCryptoIntegrity, "generate megolm signing key", err)
	}
	sessionID := hex.EncodeToString(sessionIDRaw)
	state := &megolmSessionState{
		SessionID:      sessionID,
		RoomID:         roomID,
		ChainKey:       chainKey,
		ChainIndex:     0,
		KeyShared:      false,
		SigningPrivate: edPriv,
		SigningPublic:  edPub,
	}
	encoded, err := json.Marshal(state)
	if err != nil {
		return nil, nil, fault.Wrap(ErrorCodeCryptoIntegrity, "encode outbound megolm session", err)
	}
	if err := c.store.SaveOutboundSession(ctx, &StoredOutboundSession{
		RoomID:       roomID,
		SessionID:    sessionID,
		SessionData:  encoded,
		MessageIndex: 0,
		CreatedAt:    now.UTC(),
		RotatedAt:    now.UTC(),
	}); err != nil {
		return nil, nil, err
	}
	share := &RoomKeyShare{
		Algorithm:  AlgorithmMegolm,
		RoomID:     roomID,
		SessionID:  sessionID,
		SessionKey: base64.RawStdEncoding.EncodeToString(chainKey),
		SigningKey: base64.RawStdEncoding.EncodeToString(edPub),
		ChainIndex: 0,
	}
	return state, share, nil
}

func (c *CryptoMachine) ImportInboundRoomKey(ctx context.Context, senderUserID, senderDeviceID, senderCurveKey string, share *RoomKeyShare, now time.Time) error {
	if share == nil || senderUserID == "" || senderDeviceID == "" || senderCurveKey == "" {
		return fault.New(ErrorCodeInvalidArgument, "room key share metadata is incomplete")
	}
	if share.Algorithm != AlgorithmMegolm {
		return fault.New(ErrorCodeCryptoUnsupported, "unsupported room key algorithm")
	}
	if !IsMatrixRoomID(share.RoomID) || share.SessionID == "" || share.ChainIndex < 0 {
		return fault.New(ErrorCodeInvalidArgument, "invalid room key share fields")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.store.IsLocked() {
		return fault.New(ErrorCodeStoreLocked, "matrix crypto store is locked")
	}
	dev, found, err := c.store.GetDevice(ctx, senderUserID, senderDeviceID)
	if err != nil {
		return err
	}
	if !found || dev.TrustState != TrustVerified || dev.Curve25519Key != senderCurveKey {
		return fault.New(ErrorCodeUnverifiedDevice, "room key share from unverified or mismatched device rejected")
	}
	chainKey, err := base64.RawStdEncoding.DecodeString(share.SessionKey)
	if err != nil || len(chainKey) != 32 {
		return fault.New(ErrorCodeCryptoIntegrity, "invalid room key material")
	}
	signingPub, err := base64.RawStdEncoding.DecodeString(share.SigningKey)
	if err != nil || len(signingPub) != ed25519.PublicKeySize {
		return fault.New(ErrorCodeCryptoIntegrity, "invalid room key signing key")
	}

	existing, exists, err := c.store.LoadInboundSession(ctx, share.RoomID, share.SessionID)
	if err != nil {
		return err
	}
	if exists {
		if existing.SenderKey != senderCurveKey || existing.SenderDeviceID != senderDeviceID {
			return fault.New(ErrorCodeCryptoIntegrity, "conflicting room key share for existing session")
		}
		var existingState megolmSessionState
		if err := json.Unmarshal(existing.SessionData, &existingState); err != nil {
			return fault.Wrap(ErrorCodeCryptoIntegrity, "decode existing inbound megolm session", err)
		}
		if !bytes.Equal(existingState.SigningPublic, signingPub) {
			return fault.New(ErrorCodeCryptoIntegrity, "conflicting signing key for existing session")
		}
		return nil
	}

	state := megolmSessionState{
		SessionID:     share.SessionID,
		RoomID:        share.RoomID,
		ChainKey:      chainKey,
		ChainIndex:    share.ChainIndex,
		MinIndex:      share.ChainIndex,
		SigningPublic: signingPub,
	}
	encoded, err := json.Marshal(state)
	if err != nil {
		return fault.Wrap(ErrorCodeCryptoIntegrity, "encode inbound megolm session", err)
	}
	return c.store.SaveInboundSession(ctx, &StoredInboundSession{
		RoomID:         share.RoomID,
		SessionID:      share.SessionID,
		SenderKey:      senderCurveKey,
		SenderDeviceID: senderDeviceID,
		SessionData:    encoded,
		MaxSeenIndex:   -1,
		SeenIndices:    []int{},
	}, now)
}

func (c *CryptoMachine) DecryptRoomEventUncommitted(ctx context.Context, roomID, senderUserID string, enc *EncryptedEventContent) (*DecryptedRoomEvent, *InboundReplayCommit, error) {
	if enc == nil || roomID == "" || senderUserID == "" {
		return nil, nil, fault.New(ErrorCodeInvalidArgument, "encrypted event parameters are required")
	}
	if enc.Algorithm != AlgorithmMegolm {
		return nil, nil, fault.New(ErrorCodeCryptoUnsupported, "unsupported encryption algorithm")
	}
	if enc.MessageIndex < 0 {
		return nil, nil, fault.New(ErrorCodeCryptoIntegrity, "negative megolm message index")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.store.IsLocked() {
		return nil, nil, fault.New(ErrorCodeStoreLocked, "matrix crypto store is locked")
	}
	dev, found, err := c.store.GetDevice(ctx, senderUserID, enc.DeviceID)
	if err != nil {
		return nil, nil, err
	}
	if !found || dev.TrustState != TrustVerified || dev.Curve25519Key != enc.SenderKey {
		return nil, nil, fault.New(ErrorCodeUnverifiedDevice, "encrypted event sender device is not verified")
	}
	stored, found, err := c.store.LoadInboundSession(ctx, roomID, enc.SessionID)
	if err != nil {
		return nil, nil, err
	}
	if !found {
		return nil, nil, fault.New(ErrorCodeUndecryptable, "missing inbound megolm session")
	}
	if stored.SenderKey != enc.SenderKey || stored.SenderDeviceID != enc.DeviceID {
		return nil, nil, fault.New(ErrorCodeUnverifiedDevice, "megolm session sender mismatch")
	}
	if slices.Contains(stored.SeenIndices, enc.MessageIndex) {
		return nil, nil, fault.New(ErrorCodeReplayDetected, "replayed megolm message index")
	}
	var state megolmSessionState
	if err := json.Unmarshal(stored.SessionData, &state); err != nil {
		return nil, nil, fault.Wrap(ErrorCodeCryptoIntegrity, "decode inbound megolm session", err)
	}
	if enc.MessageIndex < state.MinIndex || enc.MessageIndex < state.ChainIndex {
		return nil, nil, fault.New(ErrorCodeReplayDetected, "megolm message index precedes replay watermark")
	}
	delta := enc.MessageIndex - state.ChainIndex
	if delta > maxRatchetAdvance {
		return nil, nil, fault.New(ErrorCodeCryptoIntegrity, "megolm ratchet jump exceeds safe bound")
	}
	ciphertext, err := base64.RawStdEncoding.DecodeString(enc.Ciphertext)
	if err != nil {
		return nil, nil, fault.Wrap(ErrorCodeCryptoIntegrity, "decode megolm ciphertext", err)
	}
	sig, err := base64.RawStdEncoding.DecodeString(enc.Signature)
	if err != nil || len(sig) != ed25519.SignatureSize {
		return nil, nil, fault.New(ErrorCodeCryptoIntegrity, "invalid megolm signature encoding")
	}
	aad := megolmAAD(roomID, enc.SessionID, enc.SenderKey, enc.DeviceID, enc.MessageIndex)
	sigInput := megolmSignatureInput(aad, ciphertext)
	if !ed25519.Verify(ed25519.PublicKey(state.SigningPublic), sigInput, sig) {
		return nil, nil, fault.New(ErrorCodeCryptoIntegrity, "megolm signature verification failed")
	}
	chainKey := slices.Clone(state.ChainKey)
	for range delta {
		chainKey = ratchetStep(chainKey)
	}
	msgKey, nonce, err := deriveMegolmMessageKeys(chainKey, roomID, enc.SessionID, enc.MessageIndex)
	if err != nil {
		return nil, nil, err
	}
	plaintext, err := aeadOpen(msgKey, nonce, aad, ciphertext)
	clear(msgKey)
	if err != nil {
		return nil, nil, fault.Wrap(ErrorCodeCryptoIntegrity, "megolm decryption failed", err)
	}
	var inner DecryptedRoomEvent
	if err := json.Unmarshal(plaintext, &inner); err != nil {
		return nil, nil, fault.Wrap(ErrorCodeCryptoIntegrity, "decode decrypted room event", err)
	}
	if inner.RoomID != roomID {
		return nil, nil, fault.New(ErrorCodeCryptoIntegrity, "decrypted event room binding mismatch")
	}
	commit := &InboundReplayCommit{
		RoomID:         roomID,
		SessionID:      enc.SessionID,
		MessageIndex:   enc.MessageIndex,
		NextChainKey:   ratchetStep(chainKey),
		NextChainIndex: enc.MessageIndex + 1,
	}
	return &inner, commit, nil
}

func (c *CryptoMachine) CommitInboundReplay(ctx context.Context, commit *InboundReplayCommit, now time.Time) error {
	if commit == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.store.IsLocked() {
		return fault.New(ErrorCodeStoreLocked, "matrix crypto store is locked")
	}
	stored, found, err := c.store.LoadInboundSession(ctx, commit.RoomID, commit.SessionID)
	if err != nil || !found {
		return err
	}
	var state megolmSessionState
	if err := json.Unmarshal(stored.SessionData, &state); err != nil {
		return fault.Wrap(ErrorCodeCryptoIntegrity, "decode inbound megolm session", err)
	}
	if !slices.Contains(stored.SeenIndices, commit.MessageIndex) {
		stored.SeenIndices = append(stored.SeenIndices, commit.MessageIndex)
	}
	slices.Sort(stored.SeenIndices)
	if len(stored.SeenIndices) > maxReplayWindowSize {
		dropCount := len(stored.SeenIndices) - maxReplayWindowSize
		evictedMax := stored.SeenIndices[dropCount-1]
		stored.SeenIndices = stored.SeenIndices[dropCount:]
		if evictedMax+1 > state.MinIndex {
			state.MinIndex = evictedMax + 1
		}
	}
	if commit.NextChainIndex > state.ChainIndex && len(commit.NextChainKey) == 32 {
		state.ChainKey = slices.Clone(commit.NextChainKey)
		state.ChainIndex = commit.NextChainIndex
		if state.ChainIndex > state.MinIndex {
			state.MinIndex = state.ChainIndex
		}
	}
	if int64(commit.MessageIndex) > stored.MaxSeenIndex {
		stored.MaxSeenIndex = int64(commit.MessageIndex)
	}
	encoded, err := json.Marshal(state)
	if err != nil {
		return fault.Wrap(ErrorCodeCryptoIntegrity, "encode inbound megolm session", err)
	}
	stored.SessionData = encoded
	return c.store.SaveInboundSession(ctx, stored, now)
}

func (c *CryptoMachine) DecryptRoomEvent(ctx context.Context, roomID, senderUserID string, enc *EncryptedEventContent, now time.Time) (*DecryptedRoomEvent, error) {
	inner, commit, err := c.DecryptRoomEventUncommitted(ctx, roomID, senderUserID, enc)
	if err != nil {
		return nil, err
	}
	if err := c.CommitInboundReplay(ctx, commit, now); err != nil {
		return nil, err
	}
	return inner, nil
}

func (c *CryptoMachine) EncryptToDevice(ctx context.Context, recipientUserID, recipientDeviceID, eventType string, content any, now time.Time) (*OlmEncryptedContent, error) {
	if recipientUserID == "" || recipientDeviceID == "" || eventType == "" {
		return nil, fault.New(ErrorCodeInvalidArgument, "to-device recipient and event type are required")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.store.IsLocked() {
		return nil, fault.New(ErrorCodeStoreLocked, "matrix crypto store is locked")
	}
	dev, found, err := c.store.GetDevice(ctx, recipientUserID, recipientDeviceID)
	if err != nil {
		return nil, err
	}
	if !found || dev.TrustState != TrustVerified {
		return nil, fault.New(ErrorCodeUnverifiedDevice, "to-device recipient device is not verified")
	}
	shared, err := c.ecdhWithPeerLocked(dev.Curve25519Key)
	if err != nil {
		return nil, err
	}
	defer clear(shared)

	senderKey := base64.RawStdEncoding.EncodeToString(c.identity.Curve25519Public)
	sessionID := olmSessionID(senderKey, dev.Curve25519Key)
	state, err := c.loadOrInitOlmSessionLocked(ctx, dev.Curve25519Key, sessionID)
	if err != nil {
		return nil, err
	}
	counter := state.SendCounter
	state.SendCounter++

	rawContent, err := json.Marshal(content)
	if err != nil {
		return nil, fault.Wrap(ErrorCodeCryptoIntegrity, "marshal to-device payload", err)
	}
	inner := DecryptedToDeviceEvent{
		Sender:       c.userID,
		SenderDevice: c.deviceID,
		Recipient:    recipientUserID,
		RecipientKey: dev.Curve25519Key,
		Type:         eventType,
		Content:      rawContent,
	}
	plaintext, err := json.Marshal(inner)
	if err != nil {
		return nil, fault.Wrap(ErrorCodeCryptoIntegrity, "marshal to-device envelope", err)
	}
	msgKey, nonce, err := deriveOlmMessageKeys(shared, sessionID, senderKey, dev.Curve25519Key, counter)
	if err != nil {
		return nil, err
	}
	aad := olmAAD(sessionID, senderKey, c.deviceID, dev.Curve25519Key, counter)
	ciphertext, err := aeadSeal(msgKey, nonce, aad, plaintext)
	clear(msgKey)
	if err != nil {
		return nil, err
	}
	sig := ed25519.Sign(ed25519.PrivateKey(c.identity.Ed25519Private), megolmSignatureInput(aad, ciphertext))
	encodedState, err := json.Marshal(state)
	if err != nil {
		return nil, fault.Wrap(ErrorCodeCryptoIntegrity, "encode olm session state", err)
	}
	if err := c.store.SaveOlmSession(ctx, dev.Curve25519Key, sessionID, encodedState, now); err != nil {
		return nil, err
	}
	return &OlmEncryptedContent{
		Algorithm:    AlgorithmOlm,
		SenderKey:    senderKey,
		SenderDevice: c.deviceID,
		SessionID:    sessionID,
		Counter:      counter,
		Ciphertext:   base64.RawStdEncoding.EncodeToString(ciphertext),
		Signature:    base64.RawStdEncoding.EncodeToString(sig),
	}, nil
}

func (c *CryptoMachine) DecryptToDevice(ctx context.Context, senderUserID string, env *OlmEncryptedContent, now time.Time) (*DecryptedToDeviceEvent, error) {
	if env == nil || senderUserID == "" {
		return nil, fault.New(ErrorCodeInvalidArgument, "to-device encrypted envelope is required")
	}
	if env.Algorithm != AlgorithmOlm {
		return nil, fault.New(ErrorCodeCryptoUnsupported, "unsupported to-device encryption algorithm")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.store.IsLocked() {
		return nil, fault.New(ErrorCodeStoreLocked, "matrix crypto store is locked")
	}
	dev, found, err := c.store.GetDevice(ctx, senderUserID, env.SenderDevice)
	if err != nil {
		return nil, err
	}
	if !found || dev.TrustState != TrustVerified || dev.Curve25519Key != env.SenderKey {
		return nil, fault.New(ErrorCodeUnverifiedDevice, "to-device sender device is not verified")
	}
	myCurve := base64.RawStdEncoding.EncodeToString(c.identity.Curve25519Public)
	expectedSessionID := olmSessionID(dev.Curve25519Key, myCurve)
	if env.SessionID != expectedSessionID {
		return nil, fault.New(ErrorCodeCryptoIntegrity, "olm session id mismatch")
	}
	state, err := c.loadOrInitOlmSessionLocked(ctx, dev.Curve25519Key, env.SessionID)
	if err != nil {
		return nil, err
	}
	if env.Counter < state.MinCounter || slices.Contains(state.SeenCounters, env.Counter) {
		return nil, fault.New(ErrorCodeReplayDetected, "replayed olm message counter")
	}
	ciphertext, err := base64.RawStdEncoding.DecodeString(env.Ciphertext)
	if err != nil {
		return nil, fault.Wrap(ErrorCodeCryptoIntegrity, "decode olm ciphertext", err)
	}
	sig, err := base64.RawStdEncoding.DecodeString(env.Signature)
	if err != nil || len(sig) != ed25519.SignatureSize {
		return nil, fault.New(ErrorCodeCryptoIntegrity, "invalid olm signature encoding")
	}
	peerEdPub, err := base64.RawStdEncoding.DecodeString(dev.Ed25519Key)
	if err != nil || len(peerEdPub) != ed25519.PublicKeySize {
		return nil, fault.New(ErrorCodeCryptoIntegrity, "invalid peer ed25519 key")
	}
	aad := olmAAD(env.SessionID, env.SenderKey, env.SenderDevice, myCurve, env.Counter)
	if !ed25519.Verify(ed25519.PublicKey(peerEdPub), megolmSignatureInput(aad, ciphertext), sig) {
		return nil, fault.New(ErrorCodeCryptoIntegrity, "olm signature verification failed")
	}
	shared, err := c.ecdhWithPeerLocked(dev.Curve25519Key)
	if err != nil {
		return nil, err
	}
	defer clear(shared)
	msgKey, nonce, err := deriveOlmMessageKeys(shared, env.SessionID, env.SenderKey, myCurve, env.Counter)
	if err != nil {
		return nil, err
	}
	plaintext, err := aeadOpen(msgKey, nonce, aad, ciphertext)
	clear(msgKey)
	if err != nil {
		return nil, fault.Wrap(ErrorCodeCryptoIntegrity, "olm decryption failed", err)
	}
	var inner DecryptedToDeviceEvent
	if err := json.Unmarshal(plaintext, &inner); err != nil {
		return nil, fault.Wrap(ErrorCodeCryptoIntegrity, "decode to-device event", err)
	}
	if inner.Sender != senderUserID || inner.SenderDevice != env.SenderDevice || inner.Recipient != c.userID || inner.RecipientKey != myCurve {
		return nil, fault.New(ErrorCodeCryptoIntegrity, "to-device sender or recipient binding mismatch")
	}
	state.SeenCounters = append(state.SeenCounters, env.Counter)
	slices.Sort(state.SeenCounters)
	if len(state.SeenCounters) > maxReplayWindowSize {
		dropCount := len(state.SeenCounters) - maxReplayWindowSize
		evictedMax := state.SeenCounters[dropCount-1]
		state.SeenCounters = state.SeenCounters[dropCount:]
		if evictedMax+1 > state.MinCounter {
			state.MinCounter = evictedMax + 1
		}
	}
	encodedState, err := json.Marshal(state)
	if err != nil {
		return nil, fault.Wrap(ErrorCodeCryptoIntegrity, "encode olm session state", err)
	}
	if err := c.store.SaveOlmSession(ctx, dev.Curve25519Key, env.SessionID, encodedState, now); err != nil {
		return nil, err
	}
	return &inner, nil
}

func (c *CryptoMachine) StartVerification(userID, deviceID, txID, peerEphemeralPub string, now time.Time) (PendingVerification, error) {
	if userID == "" || deviceID == "" || txID == "" || peerEphemeralPub == "" {
		return PendingVerification{}, fault.New(ErrorCodeInvalidArgument, "verification parameters are required")
	}
	peerRaw, err := base64.RawStdEncoding.DecodeString(peerEphemeralPub)
	if err != nil {
		return PendingVerification{}, fault.Wrap(ErrorCodeCryptoIntegrity, "decode peer ephemeral key", err)
	}
	peerPub, err := ecdh.X25519().NewPublicKey(peerRaw)
	if err != nil {
		return PendingVerification{}, fault.Wrap(ErrorCodeCryptoIntegrity, "invalid peer ephemeral key", err)
	}
	localPriv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return PendingVerification{}, fault.Wrap(ErrorCodeCryptoIntegrity, "generate verification ephemeral key", err)
	}
	shared, err := localPriv.ECDH(peerPub)
	if err != nil {
		return PendingVerification{}, fault.Wrap(ErrorCodeCryptoIntegrity, "compute verification shared secret", err)
	}
	defer clear(shared)

	localPubStr := base64.RawStdEncoding.EncodeToString(localPriv.PublicKey().Bytes())
	sasCode := computeSASCode(shared, txID, c.userID, c.deviceID, userID, deviceID)
	commitHash := sha256.Sum256([]byte(localPubStr + "|" + txID))

	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.verifications) >= maxPendingVerifications {
		return PendingVerification{}, fault.New(ErrorCodeQueueFull, "pending verification limit reached")
	}
	pv := PendingVerification{
		UserID:        userID,
		DeviceID:      deviceID,
		TransactionID: txID,
		LocalPubKey:   localPubStr,
		Commitment:    base64.RawStdEncoding.EncodeToString(commitHash[:]),
		SASCode:       sasCode,
		CreatedAt:     now.UTC(),
	}
	c.verifications[txID] = pv
	return pv, nil
}

func (c *CryptoMachine) ConfirmVerification(ctx context.Context, userID, deviceID, txID, expectedSAS, ownerActor string, now time.Time) error {
	if ownerActor == "" || txID == "" || expectedSAS == "" {
		return fault.New(ErrorCodeInvalidArgument, "owner confirmation requires transaction id, sas code, and actor")
	}
	c.mu.Lock()
	pv, ok := c.verifications[txID]
	if !ok || pv.UserID != userID || pv.DeviceID != deviceID || pv.SASCode != expectedSAS {
		c.mu.Unlock()
		return fault.New(ErrorCodeUnverifiedDevice, "verification transaction or sas code mismatch")
	}
	delete(c.verifications, txID)
	c.mu.Unlock()
	return c.store.SetDeviceTrust(ctx, userID, deviceID, TrustVerified, "m.sas.v1", "owner_sas_confirmed", ownerActor, now)
}

func (c *CryptoMachine) RevokeDevice(ctx context.Context, userID, deviceID, reason, actor string, now time.Time) error {
	if err := c.store.SetDeviceTrust(ctx, userID, deviceID, TrustBlacklisted, "", reason, actor, now); err != nil {
		return err
	}
	return c.store.DeleteOutboundSessions(ctx)
}

func computeSASCode(shared []byte, txID, userA, devA, userB, devB string) string {
	pair := []string{userA + "|" + devA, userB + "|" + devB}
	slices.Sort(pair)
	h := hkdf.New(sha256.New, shared, nil, []byte("MATRIX_KEY_VERIFICATION_SAS|"+pair[0]+"|"+pair[1]+"|"+txID))
	var raw [4]byte
	_, _ = io.ReadFull(h, raw[:])
	num := binary.BigEndian.Uint32(raw[:]) % 1000000
	return fmt.Sprintf("%06d", num)
}

func (c *CryptoMachine) ecdhWithPeerLocked(peerCurve25519 string) ([]byte, error) {
	priv, err := ecdh.X25519().NewPrivateKey(c.identity.Curve25519Private)
	if err != nil {
		return nil, fault.Wrap(ErrorCodeCryptoIntegrity, "load local curve25519 key", err)
	}
	peerRaw, err := base64.RawStdEncoding.DecodeString(peerCurve25519)
	if err != nil {
		return nil, fault.Wrap(ErrorCodeCryptoIntegrity, "decode peer curve25519 key", err)
	}
	peerPub, err := ecdh.X25519().NewPublicKey(peerRaw)
	if err != nil {
		return nil, fault.Wrap(ErrorCodeCryptoIntegrity, "invalid peer curve25519 key", err)
	}
	shared, err := priv.ECDH(peerPub)
	if err != nil {
		return nil, fault.Wrap(ErrorCodeCryptoIntegrity, "compute ecdh shared secret", err)
	}
	return shared, nil
}

func (c *CryptoMachine) loadOrInitOlmSessionLocked(ctx context.Context, peerKey, sessionID string) (*olmSessionState, error) {
	raw, found, err := c.store.LoadOlmSession(ctx, peerKey, sessionID)
	if err != nil {
		return nil, err
	}
	if !found {
		return &olmSessionState{
			SessionID:    sessionID,
			PeerKey:      peerKey,
			SeenCounters: []uint64{},
		}, nil
	}
	var state olmSessionState
	if err := json.Unmarshal(raw, &state); err != nil {
		return nil, fault.Wrap(ErrorCodeCryptoIntegrity, "decode olm session state", err)
	}
	return &state, nil
}

func olmSessionID(keyA, keyB string) string {
	pair := []string{keyA, keyB}
	slices.Sort(pair)
	sum := sha256.Sum256([]byte("olm-session|" + pair[0] + "|" + pair[1]))
	return hex.EncodeToString(sum[:16])
}

func ratchetStep(chainKey []byte) []byte {
	mac := hmac.New(sha256.New, chainKey)
	_, _ = mac.Write([]byte("megolm-ratchet-step-v1"))
	return mac.Sum(nil)
}

func deriveMegolmMessageKeys(chainKey []byte, roomID, sessionID string, index int) (key, nonce []byte, err error) {
	info := fmt.Sprintf("megolm-msg-v1|%s|%s|%d", roomID, sessionID, index)
	r := hkdf.New(sha256.New, chainKey, nil, []byte(info))
	buf := make([]byte, 32+12)
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil, nil, fault.Wrap(ErrorCodeCryptoIntegrity, "derive megolm message keys", err)
	}
	return buf[:32], buf[32:], nil
}

func deriveOlmMessageKeys(shared []byte, sessionID, senderKey, recipientKey string, counter uint64) (key, nonce []byte, err error) {
	info := fmt.Sprintf("olm-msg-v2|%s|%s->%s|%d", sessionID, senderKey, recipientKey, counter)
	r := hkdf.New(sha256.New, shared, nil, []byte(info))
	buf := make([]byte, 32+12)
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil, nil, fault.Wrap(ErrorCodeCryptoIntegrity, "derive olm message keys", err)
	}
	return buf[:32], buf[32:], nil
}

func megolmAAD(roomID, sessionID, senderKey, deviceID string, index int) []byte {
	return fmt.Appendf(nil, "megolm|%s|%s|%s|%s|%d", roomID, sessionID, senderKey, deviceID, index)
}

func olmAAD(sessionID, senderKey, senderDevice, recipientKey string, counter uint64) []byte {
	return fmt.Appendf(nil, "olm|%s|%s|%s|%s|%d", sessionID, senderKey, senderDevice, recipientKey, counter)
}

func megolmSignatureInput(aad, ciphertext []byte) []byte {
	out := make([]byte, 0, len(aad)+1+len(ciphertext))
	out = append(out, aad...)
	out = append(out, '|')
	out = append(out, ciphertext...)
	return out
}

func aeadSeal(key, nonce, aad, plaintext []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fault.Wrap(ErrorCodeCryptoIntegrity, "initialize aes cipher", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fault.Wrap(ErrorCodeCryptoIntegrity, "initialize gcm", err)
	}
	return gcm.Seal(nil, nonce, plaintext, aad), nil
}

func aeadOpen(key, nonce, aad, ciphertext []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fault.Wrap(ErrorCodeCryptoIntegrity, "initialize aes cipher", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fault.Wrap(ErrorCodeCryptoIntegrity, "initialize gcm", err)
	}
	return gcm.Open(nil, nonce, ciphertext, aad)
}
