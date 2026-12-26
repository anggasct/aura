package backupcrypto

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	EnvelopeVersion        = "backup_envelope_v1"
	EnvelopeAEAD           = "aes-256-gcm-chunked"
	DefaultChunkSize       = 65536
	minChunkSize           = 1024
	maxChunkSize           = 4 * 1024 * 1024
	maxHeaderBytes         = 1024 * 1024
	aesKeySize             = 32
	gcmNonceSize           = 12
	payloadNoncePrefixSize = 4
	gcmTagSize             = 16
	envelopeMagic          = "AUB1"
)

type EnvelopeHeader struct {
	Version               string       `json:"version"`
	KDF                   string       `json:"kdf"`
	SaltB64               string       `json:"salt_b64"`
	Argon2Params          Argon2Params `json:"argon2_params"`
	RecipientX25519PubB64 string       `json:"recipient_x25519_pub_b64"`
	EphemeralX25519PubB64 string       `json:"ephemeral_x25519_pub_b64"`
	WrapNonceB64          string       `json:"wrap_nonce_b64"`
	WrappedSetDEKB64      string       `json:"wrapped_set_dek_b64"`
	AEAD                  string       `json:"aead"`
	ChunkSize             int          `json:"chunk_size"`
	PayloadNoncePrefixB64 string       `json:"payload_nonce_prefix_b64"`
	CiphertextSHA256      string       `json:"ciphertext_sha256"`
}

type EncryptedBlobEntry struct {
	EncName               string `json:"enc_name"`
	BlobDEKB64            string `json:"blob_dek_b64"`
	PayloadNoncePrefixB64 string `json:"payload_nonce_prefix_b64"`
	ChunkSize             int    `json:"chunk_size"`
	CiphertextSHA256      string `json:"ciphertext_sha256"`
	PlaintextSHA256       string `json:"plaintext_sha256"`
	SizeBytes             int64  `json:"size_bytes"`
}

type SealOptions struct {
	RecipientX25519Pub []byte
	Salt               []byte
	Params             Argon2Params
	ChunkSize          int
}

func SealEnvelope(src io.Reader, opts SealOptions) ([]byte, EnvelopeHeader, error) {
	if src == nil {
		return nil, EnvelopeHeader{}, errorf(ErrorCodeInvalidArgument, "plaintext reader is required")
	}
	var ctBuf bytes.Buffer
	header, err := encryptEnvelopePayload(src, &ctBuf, opts)
	if err != nil {
		return nil, EnvelopeHeader{}, err
	}
	var out bytes.Buffer
	if err := writeEnvelopeFrame(&out, &header, &ctBuf); err != nil {
		return nil, EnvelopeHeader{}, err
	}
	return out.Bytes(), header, nil
}

func SealEnvelopeToFile(destPath string, src io.Reader, opts SealOptions) (EnvelopeHeader, error) {
	if strings.TrimSpace(destPath) == "" {
		return EnvelopeHeader{}, errorf(ErrorCodeInvalidArgument, "destination path is required")
	}
	if src == nil {
		return EnvelopeHeader{}, errorf(ErrorCodeInvalidArgument, "plaintext reader is required")
	}
	dir := filepath.Dir(destPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return EnvelopeHeader{}, wrapError(ErrorCodeInvalidEnvelope, "create envelope directory", err)
	}
	ctTmp, err := os.CreateTemp(dir, ".envelope-ct-*")
	if err != nil {
		return EnvelopeHeader{}, wrapError(ErrorCodeInvalidEnvelope, "create ciphertext staging file", err)
	}
	ctTmpPath := ctTmp.Name()
	defer func() {
		_ = ctTmp.Close()
		_ = os.Remove(ctTmpPath)
	}()

	header, err := encryptEnvelopePayload(src, ctTmp, opts)
	if err != nil {
		return EnvelopeHeader{}, err
	}
	if _, err := ctTmp.Seek(0, io.SeekStart); err != nil {
		return EnvelopeHeader{}, wrapError(ErrorCodeInvalidEnvelope, "rewind ciphertext staging file", err)
	}

	outTmp, err := os.CreateTemp(dir, ".envelope-out-*")
	if err != nil {
		return EnvelopeHeader{}, wrapError(ErrorCodeInvalidEnvelope, "create output staging file", err)
	}
	outTmpPath := outTmp.Name()
	keepOut := false
	defer func() {
		if !keepOut {
			_ = outTmp.Close()
			_ = os.Remove(outTmpPath)
		}
	}()

	if err := writeEnvelopeFrame(outTmp, &header, ctTmp); err != nil {
		return EnvelopeHeader{}, err
	}
	if err := outTmp.Chmod(0o600); err != nil {
		return EnvelopeHeader{}, wrapError(ErrorCodeInvalidEnvelope, "chmod envelope file", err)
	}
	if err := outTmp.Sync(); err != nil {
		return EnvelopeHeader{}, wrapError(ErrorCodeInvalidEnvelope, "fsync envelope file", err)
	}
	if err := outTmp.Close(); err != nil {
		return EnvelopeHeader{}, wrapError(ErrorCodeInvalidEnvelope, "close envelope file", err)
	}
	if err := os.Rename(outTmpPath, destPath); err != nil {
		return EnvelopeHeader{}, wrapError(ErrorCodeInvalidEnvelope, "rename envelope file", err)
	}
	keepOut = true
	if root, rErr := os.OpenRoot(dir); rErr == nil {
		if dirF, dErr := root.Open("."); dErr == nil {
			_ = dirF.Sync()
			_ = dirF.Close()
		}
		_ = root.Close()
	}
	return header, nil
}

func ReadEnvelopeHeader(src io.Reader) (EnvelopeHeader, error) {
	header, _, err := readEnvelopeHeaderAndPrefix(src)
	return header, err
}

func OpenEnvelopeWithWords(ctx context.Context, src io.Reader, dst io.Writer, words []string) (EnvelopeHeader, error) {
	return OpenEnvelopeWithWordsAndLimiter(ctx, defaultDerivationLimiter, src, dst, words)
}

func OpenEnvelopeWithWordsAndLimiter(ctx context.Context, limiter *DerivationLimiter, src io.Reader, dst io.Writer, words []string) (EnvelopeHeader, error) {
	if src == nil || dst == nil {
		return EnvelopeHeader{}, errorf(ErrorCodeInvalidArgument, "reader and writer are required")
	}
	header, err := ReadEnvelopeHeader(src)
	if err != nil {
		return EnvelopeHeader{}, err
	}
	salt, err := base64.StdEncoding.DecodeString(header.SaltB64)
	if err != nil || len(salt) != SaltSize {
		return EnvelopeHeader{}, errorf(ErrorCodeInvalidEnvelope, "invalid envelope salt")
	}
	derived, err := DeriveFromWordsWithLimiter(ctx, limiter, words, salt, header.Argon2Params)
	if err != nil {
		return EnvelopeHeader{}, err
	}
	defer derived.Zero()

	expectedPub, err := base64.StdEncoding.DecodeString(header.RecipientX25519PubB64)
	if err != nil || len(expectedPub) != X25519KeySize {
		return EnvelopeHeader{}, errorf(ErrorCodeInvalidEnvelope, "invalid recipient public key")
	}
	if subtle.ConstantTimeCompare(derived.X25519Pub, expectedPub) != 1 {
		return EnvelopeHeader{}, errorf(ErrorCodeDecryptFailed, "recovery words do not match this backup")
	}
	if err := decryptEnvelopeBody(src, dst, &header, derived.X25519Priv); err != nil {
		return EnvelopeHeader{}, err
	}
	return header, nil
}

func OpenEnvelopeWithPrivateKey(src io.Reader, dst io.Writer, recipientX25519Priv []byte) (EnvelopeHeader, error) {
	if src == nil || dst == nil {
		return EnvelopeHeader{}, errorf(ErrorCodeInvalidArgument, "reader and writer are required")
	}
	header, err := ReadEnvelopeHeader(src)
	if err != nil {
		return EnvelopeHeader{}, err
	}
	if err := decryptEnvelopeBody(src, dst, &header, recipientX25519Priv); err != nil {
		return EnvelopeHeader{}, err
	}
	return header, nil
}

func EncryptBlob(src io.Reader, dst io.Writer, blobNameKey []byte, plaintextSHA256 string) (EncryptedBlobEntry, error) {
	if src == nil || dst == nil {
		return EncryptedBlobEntry{}, errorf(ErrorCodeInvalidArgument, "reader and writer are required")
	}
	encName, err := EncryptedBlobName(blobNameKey, plaintextSHA256)
	if err != nil {
		return EncryptedBlobEntry{}, err
	}
	dek := make([]byte, aesKeySize)
	if _, err := rand.Read(dek); err != nil {
		return EncryptedBlobEntry{}, wrapError(ErrorCodeInvalidArgument, "generate blob DEK", err)
	}
	defer clear(dek)

	noncePrefix := make([]byte, payloadNoncePrefixSize)
	if _, err := rand.Read(noncePrefix); err != nil {
		return EncryptedBlobEntry{}, wrapError(ErrorCodeInvalidArgument, "generate blob nonce prefix", err)
	}

	plainHasher := sha256.New()
	ctHasher := sha256.New()
	countingSrc := &countingHashReader{r: src, h: plainHasher}
	teeDst := io.MultiWriter(dst, ctHasher)

	if err := encryptChunkedStream(countingSrc, teeDst, dek, noncePrefix, DefaultChunkSize, "blob:"+encName); err != nil {
		return EncryptedBlobEntry{}, err
	}
	computedPlain := hex.EncodeToString(plainHasher.Sum(nil))
	if !strings.EqualFold(computedPlain, strings.TrimSpace(plaintextSHA256)) {
		return EncryptedBlobEntry{}, errorf(ErrorCodeTampered, "plaintext digest mismatch while encrypting blob")
	}
	return EncryptedBlobEntry{
		EncName:               encName,
		BlobDEKB64:            base64.StdEncoding.EncodeToString(dek),
		PayloadNoncePrefixB64: base64.StdEncoding.EncodeToString(noncePrefix),
		ChunkSize:             DefaultChunkSize,
		CiphertextSHA256:      hex.EncodeToString(ctHasher.Sum(nil)),
		PlaintextSHA256:       strings.ToLower(strings.TrimSpace(plaintextSHA256)),
		SizeBytes:             countingSrc.n,
	}, nil
}

func DecryptBlob(src io.Reader, dst io.Writer, entry *EncryptedBlobEntry) error {
	if src == nil || dst == nil || entry == nil {
		return errorf(ErrorCodeInvalidArgument, "reader, writer, and entry are required")
	}
	dek, err := base64.StdEncoding.DecodeString(entry.BlobDEKB64)
	if err != nil || len(dek) != aesKeySize {
		return errorf(ErrorCodeInvalidEnvelope, "invalid blob DEK")
	}
	defer clear(dek)

	noncePrefix, err := base64.StdEncoding.DecodeString(entry.PayloadNoncePrefixB64)
	if err != nil || len(noncePrefix) != payloadNoncePrefixSize {
		return errorf(ErrorCodeInvalidEnvelope, "invalid blob nonce prefix")
	}
	chunkSize := entry.ChunkSize
	if chunkSize == 0 {
		chunkSize = DefaultChunkSize
	}
	if chunkSize < minChunkSize || chunkSize > maxChunkSize {
		return errorf(ErrorCodeInvalidEnvelope, "invalid blob chunk size")
	}

	ctHasher := sha256.New()
	plainHasher := sha256.New()
	if err := decryptChunkedStream(io.TeeReader(src, ctHasher), io.MultiWriter(dst, plainHasher), dek, noncePrefix, chunkSize, "blob:"+entry.EncName); err != nil {
		return err
	}
	if !strings.EqualFold(hex.EncodeToString(ctHasher.Sum(nil)), strings.TrimSpace(entry.CiphertextSHA256)) {
		return errorf(ErrorCodeTampered, "encrypted blob ciphertext digest mismatch")
	}
	if !strings.EqualFold(hex.EncodeToString(plainHasher.Sum(nil)), strings.TrimSpace(entry.PlaintextSHA256)) {
		return errorf(ErrorCodeTampered, "decrypted blob plaintext digest mismatch")
	}
	return nil
}

func encryptEnvelopePayload(src io.Reader, ctDst io.Writer, opts SealOptions) (EnvelopeHeader, error) {
	if len(opts.RecipientX25519Pub) != X25519KeySize {
		return EnvelopeHeader{}, errorf(ErrorCodeInvalidArgument, "recipient public key must be %d bytes", X25519KeySize)
	}
	if len(opts.Salt) != SaltSize {
		return EnvelopeHeader{}, errorf(ErrorCodeInvalidArgument, "salt must be %d bytes", SaltSize)
	}
	params := opts.Params
	if params.MemoryKiB == 0 && params.Time == 0 && params.Threads == 0 {
		params = DefaultArgon2Params()
	}
	if err := params.Validate(); err != nil {
		return EnvelopeHeader{}, err
	}
	chunkSize := opts.ChunkSize
	if chunkSize == 0 {
		chunkSize = DefaultChunkSize
	}
	if chunkSize < minChunkSize || chunkSize > maxChunkSize {
		return EnvelopeHeader{}, errorf(ErrorCodeInvalidArgument, "chunk size %d out of range", chunkSize)
	}

	recipientPub, err := ecdh.X25519().NewPublicKey(opts.RecipientX25519Pub)
	if err != nil {
		return EnvelopeHeader{}, wrapError(ErrorCodeInvalidArgument, "invalid recipient x25519 public key", err)
	}
	ephemeralPriv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return EnvelopeHeader{}, wrapError(ErrorCodeInvalidArgument, "generate ephemeral x25519 key", err)
	}
	ephemeralPubBytes := ephemeralPriv.PublicKey().Bytes()

	sharedSecret, err := ephemeralPriv.ECDH(recipientPub)
	if err != nil {
		return EnvelopeHeader{}, wrapError(ErrorCodeInvalidArgument, "compute x25519 shared secret", err)
	}
	defer clear(sharedSecret)

	wrapKey, err := hkdf.Key(sha256.New, sharedSecret, opts.Salt, WrapKeyInfo, aesKeySize)
	if err != nil {
		return EnvelopeHeader{}, wrapError(ErrorCodeInvalidArgument, "derive wrap key", err)
	}
	defer clear(wrapKey)

	setDEK := make([]byte, aesKeySize)
	if _, err := rand.Read(setDEK); err != nil {
		return EnvelopeHeader{}, wrapError(ErrorCodeInvalidArgument, "generate set DEK", err)
	}
	defer clear(setDEK)

	wrapNonce := make([]byte, gcmNonceSize)
	if _, err := rand.Read(wrapNonce); err != nil {
		return EnvelopeHeader{}, wrapError(ErrorCodeInvalidArgument, "generate wrap nonce", err)
	}

	noncePrefix := make([]byte, payloadNoncePrefixSize)
	if _, err := rand.Read(noncePrefix); err != nil {
		return EnvelopeHeader{}, wrapError(ErrorCodeInvalidArgument, "generate payload nonce prefix", err)
	}

	wrapBlock, err := aes.NewCipher(wrapKey)
	if err != nil {
		return EnvelopeHeader{}, wrapError(ErrorCodeInvalidArgument, "create wrap cipher", err)
	}
	wrapGCM, err := cipher.NewGCM(wrapBlock)
	if err != nil {
		return EnvelopeHeader{}, wrapError(ErrorCodeInvalidArgument, "create wrap AEAD", err)
	}
	wrapAAD := buildWrapAAD(opts.RecipientX25519Pub, ephemeralPubBytes, params, chunkSize, noncePrefix)
	wrappedDEK := wrapGCM.Seal(nil, wrapNonce, setDEK, wrapAAD)

	ctHasher := sha256.New()
	if err := encryptChunkedStream(src, io.MultiWriter(ctDst, ctHasher), setDEK, noncePrefix, chunkSize, EnvelopeVersion); err != nil {
		return EnvelopeHeader{}, err
	}

	return EnvelopeHeader{
		Version:               EnvelopeVersion,
		KDF:                   KDFName,
		SaltB64:               base64.StdEncoding.EncodeToString(opts.Salt),
		Argon2Params:          params,
		RecipientX25519PubB64: base64.StdEncoding.EncodeToString(opts.RecipientX25519Pub),
		EphemeralX25519PubB64: base64.StdEncoding.EncodeToString(ephemeralPubBytes),
		WrapNonceB64:          base64.StdEncoding.EncodeToString(wrapNonce),
		WrappedSetDEKB64:      base64.StdEncoding.EncodeToString(wrappedDEK),
		AEAD:                  EnvelopeAEAD,
		ChunkSize:             chunkSize,
		PayloadNoncePrefixB64: base64.StdEncoding.EncodeToString(noncePrefix),
		CiphertextSHA256:      hex.EncodeToString(ctHasher.Sum(nil)),
	}, nil
}

func decryptEnvelopeBody(src io.Reader, dst io.Writer, header *EnvelopeHeader, recipientX25519Priv []byte) error {
	if len(recipientX25519Priv) != X25519KeySize {
		return errorf(ErrorCodeInvalidArgument, "recipient private key must be %d bytes", X25519KeySize)
	}
	privKey, err := ecdh.X25519().NewPrivateKey(recipientX25519Priv)
	if err != nil {
		return wrapError(ErrorCodeInvalidArgument, "invalid recipient private key", err)
	}
	recipientPubBytes := privKey.PublicKey().Bytes()

	headerRecPub, err := base64.StdEncoding.DecodeString(header.RecipientX25519PubB64)
	if err != nil || len(headerRecPub) != X25519KeySize {
		return errorf(ErrorCodeInvalidEnvelope, "invalid recipient public key in header")
	}
	if subtle.ConstantTimeCompare(recipientPubBytes, headerRecPub) != 1 {
		return errorf(ErrorCodeDecryptFailed, "recipient key does not match envelope header")
	}

	ephemeralPubBytes, err := base64.StdEncoding.DecodeString(header.EphemeralX25519PubB64)
	if err != nil || len(ephemeralPubBytes) != X25519KeySize {
		return errorf(ErrorCodeInvalidEnvelope, "invalid ephemeral public key in header")
	}
	ephemeralPub, err := ecdh.X25519().NewPublicKey(ephemeralPubBytes)
	if err != nil {
		return wrapError(ErrorCodeInvalidEnvelope, "parse ephemeral public key", err)
	}
	salt, err := base64.StdEncoding.DecodeString(header.SaltB64)
	if err != nil || len(salt) != SaltSize {
		return errorf(ErrorCodeInvalidEnvelope, "invalid salt in header")
	}
	wrapNonce, err := base64.StdEncoding.DecodeString(header.WrapNonceB64)
	if err != nil || len(wrapNonce) != gcmNonceSize {
		return errorf(ErrorCodeInvalidEnvelope, "invalid wrap nonce in header")
	}
	wrappedDEK, err := base64.StdEncoding.DecodeString(header.WrappedSetDEKB64)
	if err != nil || len(wrappedDEK) < aesKeySize+gcmTagSize {
		return errorf(ErrorCodeInvalidEnvelope, "invalid wrapped set DEK in header")
	}
	noncePrefix, err := base64.StdEncoding.DecodeString(header.PayloadNoncePrefixB64)
	if err != nil || len(noncePrefix) != payloadNoncePrefixSize {
		return errorf(ErrorCodeInvalidEnvelope, "invalid payload nonce prefix in header")
	}

	sharedSecret, err := privKey.ECDH(ephemeralPub)
	if err != nil {
		return wrapError(ErrorCodeDecryptFailed, "compute x25519 shared secret", err)
	}
	defer clear(sharedSecret)

	wrapKey, err := hkdf.Key(sha256.New, sharedSecret, salt, WrapKeyInfo, aesKeySize)
	if err != nil {
		return wrapError(ErrorCodeDecryptFailed, "derive wrap key", err)
	}
	defer clear(wrapKey)

	wrapBlock, err := aes.NewCipher(wrapKey)
	if err != nil {
		return wrapError(ErrorCodeDecryptFailed, "create wrap cipher", err)
	}
	wrapGCM, err := cipher.NewGCM(wrapBlock)
	if err != nil {
		return wrapError(ErrorCodeDecryptFailed, "create wrap AEAD", err)
	}
	wrapAAD := buildWrapAAD(headerRecPub, ephemeralPubBytes, header.Argon2Params, header.ChunkSize, noncePrefix)
	setDEK, err := wrapGCM.Open(nil, wrapNonce, wrappedDEK, wrapAAD)
	if err != nil || len(setDEK) != aesKeySize {
		return errorf(ErrorCodeTampered, "unwrap set DEK failed")
	}
	defer clear(setDEK)

	ctHasher := sha256.New()
	if err := decryptChunkedStream(io.TeeReader(src, ctHasher), dst, setDEK, noncePrefix, header.ChunkSize, EnvelopeVersion); err != nil {
		return err
	}
	if !strings.EqualFold(hex.EncodeToString(ctHasher.Sum(nil)), strings.TrimSpace(header.CiphertextSHA256)) {
		return errorf(ErrorCodeTampered, "envelope ciphertext digest mismatch")
	}
	return nil
}

func checkedUint32(n int) (uint32, error) {
	if n < 0 || int64(n) > math.MaxUint32 {
		return 0, errorf(ErrorCodeInvalidEnvelope, "length %d out of uint32 range", n)
	}
	return uint32(n), nil
}

func writeEnvelopeFrame(dst io.Writer, header *EnvelopeHeader, ctSrc io.Reader) error {
	headerBytes, err := json.Marshal(header)
	if err != nil {
		return wrapError(ErrorCodeInvalidEnvelope, "marshal envelope header", err)
	}
	if len(headerBytes) > maxHeaderBytes {
		return errorf(ErrorCodeInvalidEnvelope, "envelope header exceeds maximum size")
	}
	hdrLen, err := checkedUint32(len(headerBytes))
	if err != nil {
		return err
	}
	var prefix [8]byte
	copy(prefix[:4], envelopeMagic)
	binary.BigEndian.PutUint32(prefix[4:8], hdrLen)
	if _, err := dst.Write(prefix[:]); err != nil {
		return wrapError(ErrorCodeInvalidEnvelope, "write envelope header prefix", err)
	}
	if _, err := dst.Write(headerBytes); err != nil {
		return wrapError(ErrorCodeInvalidEnvelope, "write envelope header", err)
	}
	if _, err := io.Copy(dst, ctSrc); err != nil {
		return wrapError(ErrorCodeInvalidEnvelope, "write envelope ciphertext", err)
	}
	return nil
}

func readEnvelopeHeaderAndPrefix(src io.Reader) (EnvelopeHeader, []byte, error) {
	var prefix [8]byte
	if _, err := io.ReadFull(src, prefix[:]); err != nil {
		return EnvelopeHeader{}, nil, wrapError(ErrorCodeInvalidEnvelope, "read envelope prefix", err)
	}
	if string(prefix[:4]) != envelopeMagic {
		return EnvelopeHeader{}, nil, errorf(ErrorCodeInvalidEnvelope, "unexpected envelope magic")
	}
	headerLen := binary.BigEndian.Uint32(prefix[4:8])
	if headerLen == 0 || headerLen > maxHeaderBytes {
		return EnvelopeHeader{}, nil, errorf(ErrorCodeInvalidEnvelope, "invalid envelope header length")
	}
	headerBytes := make([]byte, headerLen)
	if _, err := io.ReadFull(src, headerBytes); err != nil {
		return EnvelopeHeader{}, nil, wrapError(ErrorCodeInvalidEnvelope, "read envelope header", err)
	}
	var header EnvelopeHeader
	if err := json.Unmarshal(headerBytes, &header); err != nil {
		return EnvelopeHeader{}, nil, wrapError(ErrorCodeInvalidEnvelope, "parse envelope header", err)
	}
	if err := validateEnvelopeHeader(&header); err != nil {
		return EnvelopeHeader{}, nil, err
	}
	return header, headerBytes, nil
}

func validateEnvelopeHeader(h *EnvelopeHeader) error {
	if h == nil {
		return errorf(ErrorCodeInvalidEnvelope, "envelope header is nil")
	}
	if h.Version != EnvelopeVersion {
		return errorf(ErrorCodeInvalidEnvelope, "unsupported envelope version %q", h.Version)
	}
	if h.KDF != KDFName {
		return errorf(ErrorCodeInvalidEnvelope, "unsupported envelope kdf %q", h.KDF)
	}
	if err := h.Argon2Params.Validate(); err != nil {
		return wrapError(ErrorCodeInvalidEnvelope, "invalid envelope argon2 params", err)
	}
	if h.AEAD != EnvelopeAEAD {
		return errorf(ErrorCodeInvalidEnvelope, "unsupported envelope aead %q", h.AEAD)
	}
	if h.ChunkSize < minChunkSize || h.ChunkSize > maxChunkSize {
		return errorf(ErrorCodeInvalidEnvelope, "invalid envelope chunk size %d", h.ChunkSize)
	}
	if len(h.CiphertextSHA256) != 64 {
		return errorf(ErrorCodeInvalidEnvelope, "invalid envelope ciphertext sha256")
	}
	if _, err := hex.DecodeString(h.CiphertextSHA256); err != nil {
		return wrapError(ErrorCodeInvalidEnvelope, "invalid envelope ciphertext sha256 hex", err)
	}
	return nil
}

func encryptChunkedStream(src io.Reader, dst io.Writer, key, noncePrefix []byte, chunkSize int, aadContext string) error {
	block, err := aes.NewCipher(key)
	if err != nil {
		return wrapError(ErrorCodeInvalidArgument, "create chunk cipher", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return wrapError(ErrorCodeInvalidArgument, "create chunk AEAD", err)
	}
	buf := make([]byte, chunkSize+1)
	defer clear(buf)
	var chunkIndex uint64
	var lenBuf [5]byte
	for {
		n, readErr := readUpTo(src, buf)
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return wrapError(ErrorCodeInvalidEnvelope, "read plaintext chunk", readErr)
		}
		isFinal := false
		chunkLen := n
		if n > chunkSize {
			chunkLen = chunkSize
		} else {
			isFinal = true
		}
		nonce := buildChunkNonce(noncePrefix, chunkIndex)
		aad := buildChunkAAD(aadContext, chunkIndex, isFinal)
		ct := gcm.Seal(nil, nonce, buf[:chunkLen], aad)
		lenBuf[0] = 0
		if isFinal {
			lenBuf[0] = 1
		}
		if len(ct) > maxChunkSize+gcmTagSize {
			return errorf(ErrorCodeInvalidEnvelope, "encrypted chunk exceeds maximum length")
		}
		ctLenU32, err := checkedUint32(len(ct))
		if err != nil {
			return err
		}
		binary.BigEndian.PutUint32(lenBuf[1:5], ctLenU32)
		if _, err := dst.Write(lenBuf[:]); err != nil {
			return wrapError(ErrorCodeInvalidEnvelope, "write chunk header", err)
		}
		if _, err := dst.Write(ct); err != nil {
			return wrapError(ErrorCodeInvalidEnvelope, "write chunk ciphertext", err)
		}
		chunkIndex++
		if n > chunkSize {
			buf[0] = buf[chunkSize]
			rest, nextErr := readUpTo(src, buf[1:])
			if nextErr != nil && !errors.Is(nextErr, io.EOF) {
				return wrapError(ErrorCodeInvalidEnvelope, "read trailing chunk", nextErr)
			}
			total := 1 + rest
			for {
				subFinal := total <= chunkSize
				subLen := min(total, chunkSize)
				subNonce := buildChunkNonce(noncePrefix, chunkIndex)
				subAAD := buildChunkAAD(aadContext, chunkIndex, subFinal)
				subCT := gcm.Seal(nil, subNonce, buf[:subLen], subAAD)
				lenBuf[0] = 0
				if subFinal {
					lenBuf[0] = 1
				}
				subLenU32, err := checkedUint32(len(subCT))
				if err != nil {
					return err
				}
				binary.BigEndian.PutUint32(lenBuf[1:5], subLenU32)
				if _, err := dst.Write(lenBuf[:]); err != nil {
					return wrapError(ErrorCodeInvalidEnvelope, "write chunk header", err)
				}
				if _, err := dst.Write(subCT); err != nil {
					return wrapError(ErrorCodeInvalidEnvelope, "write chunk ciphertext", err)
				}
				chunkIndex++
				if subFinal {
					return nil
				}
				buf[0] = buf[chunkSize]
				more, moreErr := readUpTo(src, buf[1:])
				if moreErr != nil && !errors.Is(moreErr, io.EOF) {
					return wrapError(ErrorCodeInvalidEnvelope, "read next chunk", moreErr)
				}
				total = 1 + more
			}
		}
		if isFinal {
			return nil
		}
	}
}

func decryptChunkedStream(src io.Reader, dst io.Writer, key, noncePrefix []byte, chunkSize int, aadContext string) error {
	block, err := aes.NewCipher(key)
	if err != nil {
		return wrapError(ErrorCodeDecryptFailed, "create chunk cipher", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return wrapError(ErrorCodeDecryptFailed, "create chunk AEAD", err)
	}
	maxCTLen, err := checkedUint32(chunkSize + gcmTagSize)
	if err != nil {
		return err
	}
	var chunkIndex uint64
	var lenBuf [5]byte
	for {
		if _, err := io.ReadFull(src, lenBuf[:]); err != nil {
			return errorf(ErrorCodeTampered, "truncated encrypted stream at chunk %d", chunkIndex)
		}
		finalFlag := lenBuf[0]
		if finalFlag != 0 && finalFlag != 1 {
			return errorf(ErrorCodeTampered, "invalid chunk final flag %d", finalFlag)
		}
		isFinal := finalFlag == 1
		ctLen := binary.BigEndian.Uint32(lenBuf[1:5])
		if ctLen < gcmTagSize || ctLen > maxCTLen {
			return errorf(ErrorCodeTampered, "invalid encrypted chunk length %d", ctLen)
		}
		ct := make([]byte, ctLen)
		if _, err := io.ReadFull(src, ct); err != nil {
			return errorf(ErrorCodeTampered, "truncated chunk payload at chunk %d", chunkIndex)
		}
		nonce := buildChunkNonce(noncePrefix, chunkIndex)
		aad := buildChunkAAD(aadContext, chunkIndex, isFinal)
		plain, err := gcm.Open(nil, nonce, ct, aad)
		if err != nil {
			return errorf(ErrorCodeTampered, "chunk %d authentication failed", chunkIndex)
		}
		if len(plain) > 0 {
			if _, err := dst.Write(plain); err != nil {
				clear(plain)
				return wrapError(ErrorCodeDecryptFailed, "write decrypted chunk", err)
			}
		}
		clear(plain)
		chunkIndex++
		if isFinal {
			var extra [1]byte
			n, err := src.Read(extra[:])
			if n > 0 || (err != nil && !errors.Is(err, io.EOF)) {
				return errorf(ErrorCodeTampered, "unexpected trailing bytes after final chunk")
			}
			return nil
		}
	}
}

func readUpTo(r io.Reader, buf []byte) (int, error) {
	total := 0
	for total < len(buf) {
		n, err := r.Read(buf[total:])
		total += n
		if err != nil {
			return total, err
		}
	}
	return total, nil
}

func buildWrapAAD(recipientPub, ephemeralPub []byte, params Argon2Params, chunkSize int, noncePrefix []byte) []byte {
	return fmt.Appendf(nil, "%s\x00wrap\x00%s\x00%s\x00%d:%d:%d\x00%d\x00%s",
		EnvelopeVersion,
		hex.EncodeToString(recipientPub),
		hex.EncodeToString(ephemeralPub),
		params.MemoryKiB,
		params.Time,
		params.Threads,
		chunkSize,
		hex.EncodeToString(noncePrefix),
	)
}

func buildChunkNonce(prefix []byte, index uint64) []byte {
	var nonce [gcmNonceSize]byte
	copy(nonce[:payloadNoncePrefixSize], prefix)
	binary.BigEndian.PutUint64(nonce[payloadNoncePrefixSize:], index)
	return nonce[:]
}

func buildChunkAAD(aadContext string, index uint64, isFinal bool) []byte {
	finalStr := "0"
	if isFinal {
		finalStr = "1"
	}
	return []byte(aadContext + "\x00chunk\x00" + strconv.FormatUint(index, 10) + "\x00" + finalStr)
}

type countingHashReader struct {
	r io.Reader
	h hash.Hash
	n int64
}

func (c *countingHashReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	if n > 0 {
		c.n += int64(n)
		_, _ = c.h.Write(p[:n])
	}
	return n, err
}
