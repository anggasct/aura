package relayproto

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"math"
	"strings"
	"unicode/utf8"
)

const (
	PushAuthSecretBytes       = 16
	PushP256PublicKeyBytes    = 65
	PushSaltBytes             = 16
	PushHeaderBaseBytes       = 21
	PushHeaderTotalBytes      = PushHeaderBaseBytes + PushP256PublicKeyBytes
	PushAEADTagBytes          = 16
	PushMinRecordSize         = 18
	PushDefaultRecordSize     = 4096
	PushMaxCiphertextBytes    = 2048
	PushMaxCiphertextB64Len   = 2732
	PushTargetCiphertextBytes = 1500
	PushPayloadVersion        = 1
	PushMaxTitleBytes         = 120
	PushMaxTextBytes          = 240

	webPushInfoPrefix  = "WebPush: info\x00"
	aes128GCMCEKInfo   = "Content-Encoding: aes128gcm\x00"
	aes128GCMNonceInfo = "Content-Encoding: nonce\x00"
)

type PushPayload struct {
	V          int    `json:"v"`
	DeliveryID string `json:"delivery_id"`
	Event      string `json:"event"`
	Ref        string `json:"ref"`
	Title      string `json:"title"`
	Text       string `json:"text"`
	SentAt     string `json:"sent_at"`
}

func TruncateJSONString(s string, maxBytes int) string {
	if maxBytes <= 0 || s == "" {
		return ""
	}
	clean := strings.ToValidUTF8(s, "\ufffd")
	var used int
	var cutIdx int
	for idx, r := range clean {
		n := jsonEncodedRuneBytes(r)
		if used+n > maxBytes {
			return clean[:cutIdx]
		}
		used += n
		cutIdx = idx + utf8.RuneLen(r)
	}
	return clean
}

func jsonEncodedRuneBytes(r rune) int {
	switch r {
	case '"', '\\', '\n', '\r', '\t':
		return 2
	case '\u2028', '\u2029':
		return 6
	}
	if r < 0x20 {
		return 6
	}
	n := utf8.RuneLen(r)
	if n < 0 {
		return 3
	}
	return n
}

func EncodePushPayload(p *PushPayload) ([]byte, error) {
	if p == nil {
		return nil, errNew(ErrorCodeInvalidArgument, "push payload must not be nil")
	}
	normalized := *p
	if normalized.V == 0 {
		normalized.V = PushPayloadVersion
	}
	if normalized.V != PushPayloadVersion {
		return nil, errNew(ErrorCodeInvalidArgument, "unsupported push payload version")
	}
	if strings.TrimSpace(normalized.DeliveryID) == "" {
		return nil, errNew(ErrorCodeInvalidArgument, "push payload delivery_id is required")
	}
	if strings.TrimSpace(normalized.Event) == "" {
		return nil, errNew(ErrorCodeInvalidArgument, "push payload event is required")
	}
	normalized.Title = TruncateJSONString(normalized.Title, PushMaxTitleBytes)
	normalized.Text = TruncateJSONString(normalized.Text, PushMaxTextBytes)

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(normalized); err != nil {
		return nil, errWrap(ErrorCodeInvalidArgument, "encode push payload", err)
	}
	raw := bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
	if len(raw)+PushHeaderTotalBytes+1+PushAEADTagBytes > PushMaxCiphertextBytes {
		return nil, errNew(ErrorCodePayloadTooLarge, "push payload exceeds maximum encrypted size")
	}
	return raw, nil
}

func EncryptWebPush(uaPubKey, authSecret, plaintext []byte) ([]byte, error) {
	asPriv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, errWrap(ErrorCodeInvalidArgument, "generate ephemeral p256 key", err)
	}
	salt := make([]byte, PushSaltBytes)
	if _, err := rand.Read(salt); err != nil {
		return nil, errWrap(ErrorCodeInvalidArgument, "generate web push salt", err)
	}
	return EncryptWebPushDeterministic(uaPubKey, authSecret, plaintext, asPriv, salt, PushDefaultRecordSize)
}

func EncryptWebPushDeterministic(uaPubKey, authSecret, plaintext []byte, asPriv *ecdh.PrivateKey, salt []byte, recordSize uint32) ([]byte, error) {
	if len(uaPubKey) != PushP256PublicKeyBytes || uaPubKey[0] != 0x04 {
		return nil, errNew(ErrorCodeInvalidArgument, "user agent p256 public key must be 65 uncompressed bytes")
	}
	uaPub, err := ecdh.P256().NewPublicKey(uaPubKey)
	if err != nil {
		return nil, errWrap(ErrorCodeInvalidArgument, "invalid user agent p256 public key", err)
	}
	if len(authSecret) != PushAuthSecretBytes {
		return nil, errNew(ErrorCodeInvalidArgument, "auth secret must be 16 bytes")
	}
	if asPriv == nil || asPriv.Curve() != ecdh.P256() {
		return nil, errNew(ErrorCodeInvalidArgument, "application server private key must be p256")
	}
	if len(salt) != PushSaltBytes {
		return nil, errNew(ErrorCodeInvalidArgument, "salt must be 16 bytes")
	}
	if recordSize < PushMinRecordSize || recordSize > math.MaxInt32 {
		return nil, errNew(ErrorCodeInvalidArgument, "record size must be between 18 and 2147483647 bytes")
	}

	asPubBytes := asPriv.PublicKey().Bytes()
	if len(asPubBytes) != PushP256PublicKeyBytes {
		return nil, errNew(ErrorCodeInvalidArgument, "unexpected ephemeral p256 public key length")
	}
	ecdhSecret, err := asPriv.ECDH(uaPub)
	if err != nil {
		return nil, errWrap(ErrorCodeInvalidArgument, "compute web push ecdh secret", err)
	}
	cek, baseNonce, err := deriveWebPushContentKeys(ecdhSecret, authSecret, uaPubKey, asPubBytes, salt)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(cek)
	if err != nil {
		return nil, errWrap(ErrorCodeInvalidArgument, "init aes128 cipher", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, errWrap(ErrorCodeInvalidArgument, "init aes128gcm", err)
	}

	maxChunk := int(recordSize) - 1 - PushAEADTagBytes
	out := make([]byte, 0, PushHeaderTotalBytes+len(plaintext)+1+PushAEADTagBytes)
	out = append(out, salt...)
	var rsBuf [4]byte
	binary.BigEndian.PutUint32(rsBuf[:], recordSize)
	out = append(out, rsBuf[:]...)
	out = append(out, byte(PushP256PublicKeyBytes))
	out = append(out, asPubBytes...)

	if len(plaintext) == 0 {
		nonce := xorRecordNonce(baseNonce, 0)
		out = aead.Seal(out, nonce[:], []byte{0x02}, nil)
		return out, nil
	}

	var seq uint64
	for offset := 0; offset < len(plaintext); {
		end := min(offset+maxChunk, len(plaintext))
		isLast := end == len(plaintext)
		recPlain := make([]byte, (end-offset)+1)
		copy(recPlain, plaintext[offset:end])
		if isLast {
			recPlain[len(recPlain)-1] = 0x02
		} else {
			recPlain[len(recPlain)-1] = 0x01
		}
		nonce := xorRecordNonce(baseNonce, seq)
		out = aead.Seal(out, nonce[:], recPlain, nil)
		offset = end
		seq++
	}
	return out, nil
}

func DecryptWebPush(uaPriv *ecdh.PrivateKey, authSecret, ciphertext []byte) ([]byte, error) {
	if uaPriv == nil || uaPriv.Curve() != ecdh.P256() {
		return nil, errNew(ErrorCodeInvalidArgument, "user agent private key must be p256")
	}
	if len(authSecret) != PushAuthSecretBytes {
		return nil, errNew(ErrorCodeInvalidArgument, "auth secret must be 16 bytes")
	}
	if len(ciphertext) < PushHeaderTotalBytes+1+PushAEADTagBytes {
		return nil, errNew(ErrorCodeDecryptFailed, "web push ciphertext is too short")
	}
	salt := ciphertext[:PushSaltBytes]
	recordSize := binary.BigEndian.Uint32(ciphertext[PushSaltBytes : PushSaltBytes+4])
	if recordSize < PushMinRecordSize || recordSize > math.MaxInt32 {
		return nil, errNew(ErrorCodeDecryptFailed, "invalid web push record size")
	}
	idLen := int(ciphertext[PushSaltBytes+4])
	if idLen != PushP256PublicKeyBytes {
		return nil, errNew(ErrorCodeDecryptFailed, "invalid web push keyid length")
	}
	asPubBytes := ciphertext[PushHeaderBaseBytes:PushHeaderTotalBytes]
	if asPubBytes[0] != 0x04 {
		return nil, errNew(ErrorCodeDecryptFailed, "invalid web push ephemeral key format")
	}
	asPub, err := ecdh.P256().NewPublicKey(asPubBytes)
	if err != nil {
		return nil, errWrap(ErrorCodeDecryptFailed, "invalid web push ephemeral public key", err)
	}
	ecdhSecret, err := uaPriv.ECDH(asPub)
	if err != nil {
		return nil, errWrap(ErrorCodeDecryptFailed, "compute web push ecdh secret", err)
	}
	uaPubBytes := uaPriv.PublicKey().Bytes()
	cek, baseNonce, err := deriveWebPushContentKeys(ecdhSecret, authSecret, uaPubBytes, asPubBytes, salt)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(cek)
	if err != nil {
		return nil, errWrap(ErrorCodeDecryptFailed, "init aes128 cipher", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, errWrap(ErrorCodeDecryptFailed, "init aes128gcm", err)
	}

	body := ciphertext[PushHeaderTotalBytes:]
	if len(body) == 0 {
		return nil, errNew(ErrorCodeDecryptFailed, "web push ciphertext has no records")
	}
	rs := int(recordSize)
	plaintext := make([]byte, 0, len(body))
	var seq uint64
	sawFinal := false
	for offset := 0; offset < len(body); {
		if sawFinal {
			return nil, errNew(ErrorCodeDecryptFailed, "trailing data after final web push record")
		}
		end := min(offset+rs, len(body))
		isLastChunk := end == len(body)
		chunk := body[offset:end]
		if len(chunk) < 1+PushAEADTagBytes {
			return nil, errNew(ErrorCodeDecryptFailed, "web push record shorter than minimum size")
		}
		nonce := xorRecordNonce(baseNonce, seq)
		decrypted, err := aead.Open(nil, nonce[:], chunk, nil)
		if err != nil {
			return nil, errWrap(ErrorCodeDecryptFailed, "web push aes128gcm authentication failed", err)
		}
		delimIdx := len(decrypted) - 1
		for delimIdx >= 0 && decrypted[delimIdx] == 0x00 {
			delimIdx--
		}
		if delimIdx < 0 {
			return nil, errNew(ErrorCodeDecryptFailed, "web push record missing delimiter")
		}
		delim := decrypted[delimIdx]
		if isLastChunk {
			if delim != 0x02 {
				return nil, errNew(ErrorCodeDecryptFailed, "final web push record must end with delimiter 0x02")
			}
			sawFinal = true
		} else if delim != 0x01 || len(chunk) != rs {
			return nil, errNew(ErrorCodeDecryptFailed, "non-final web push record must use delimiter 0x01 and full record size")
		}
		plaintext = append(plaintext, decrypted[:delimIdx]...)
		offset = end
		seq++
	}
	if !sawFinal {
		return nil, errNew(ErrorCodeDecryptFailed, "web push message missing final record")
	}
	return plaintext, nil
}

func deriveWebPushContentKeys(ecdhSecret, authSecret, uaPubBytes, asPubBytes, salt []byte) (cek, nonce []byte, err error) {
	keyInfo := make([]byte, 0, len(webPushInfoPrefix)+len(uaPubBytes)+len(asPubBytes))
	keyInfo = append(keyInfo, webPushInfoPrefix...)
	keyInfo = append(keyInfo, uaPubBytes...)
	keyInfo = append(keyInfo, asPubBytes...)
	ikm, err := hkdf.Key(sha256.New, ecdhSecret, authSecret, string(keyInfo), 32)
	if err != nil {
		return nil, nil, errWrap(ErrorCodeDecryptFailed, "derive web push ikm", err)
	}
	cek, err = hkdf.Key(sha256.New, ikm, salt, aes128GCMCEKInfo, 16)
	if err != nil {
		return nil, nil, errWrap(ErrorCodeDecryptFailed, "derive web push cek", err)
	}
	nonce, err = hkdf.Key(sha256.New, ikm, salt, aes128GCMNonceInfo, 12)
	if err != nil {
		return nil, nil, errWrap(ErrorCodeDecryptFailed, "derive web push nonce", err)
	}
	return cek, nonce, nil
}

func xorRecordNonce(baseNonce []byte, seq uint64) [12]byte {
	var out [12]byte
	copy(out[:], baseNonce)
	var seqBuf [8]byte
	binary.BigEndian.PutUint64(seqBuf[:], seq)
	for i := range 8 {
		out[4+i] ^= seqBuf[i]
	}
	return out
}

func EncodeWebPushGatewayBody(ciphertext []byte) (string, error) {
	if len(ciphertext) == 0 {
		return "", errNew(ErrorCodeInvalidArgument, "web push ciphertext must not be empty")
	}
	if len(ciphertext) > PushMaxCiphertextBytes {
		return "", errNew(ErrorCodePayloadTooLarge, "web push ciphertext exceeds 2048 bytes")
	}
	return base64.RawURLEncoding.EncodeToString(ciphertext), nil
}

func DecodeWebPushGatewayBody(encoded string) ([]byte, error) {
	if encoded == "" {
		return nil, errNew(ErrorCodeInvalidArgument, "web push body must not be empty")
	}
	if len(encoded) > PushMaxCiphertextB64Len {
		return nil, errNew(ErrorCodePayloadTooLarge, "web push body exceeds maximum encoded length")
	}
	if strings.ContainsAny(encoded, "=\r\n \t+/") {
		return nil, errNew(ErrorCodeInvalidArgument, "web push body must be unpadded base64url")
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
	if err != nil || len(raw) == 0 {
		return nil, errNew(ErrorCodeInvalidArgument, "web push body is not valid unpadded base64url")
	}
	if len(raw) > PushMaxCiphertextBytes {
		return nil, errNew(ErrorCodePayloadTooLarge, "web push body exceeds 2048 raw bytes")
	}
	return raw, nil
}
