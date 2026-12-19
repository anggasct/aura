package archive

import (
	"archive/tar"
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	maxManifestBytes = 32 * 1024 * 1024
	maxEnvelopeBytes = 1 * 1024 * 1024
	maxStreamBytes   = 256 * 1024 * 1024
	maxBlobBytes     = 128 * 1024 * 1024
	maxTarEntryCount = 100_000
	maxJSONLLineSize = 8 * 1024 * 1024
)

type bundlePayload struct {
	ManifestBytes []byte
	Manifest      Manifest
	Streams       map[string][]byte
	Blobs         map[string][]byte
}

type openedBundle struct {
	Encrypted           bool
	Envelope            *Envelope
	InnerManifestSHA256 string
	Payload             bundlePayload
}

type KeyResolver interface {
	Load(keyID string) (DecodedKey, error)
}

type compositeKeyResolver struct {
	store   *KeyStore
	retired map[string]RetiredPublicKey
}

func newCompositeKeyResolver(store *KeyStore, retired []RetiredPublicKey) *compositeKeyResolver {
	m := make(map[string]RetiredPublicKey, len(retired))
	for i := range retired {
		m[retired[i].KeyID] = retired[i]
	}
	return &compositeKeyResolver{store: store, retired: m}
}

func (r *compositeKeyResolver) Load(keyID string) (DecodedKey, error) {
	if rk, ok := r.retired[keyID]; ok {
		if rk.Status == KeyStatusRevoked {
			return DecodedKey{}, errorf(ErrorCodeVerificationFailed, "archive signing key %q is revoked", keyID)
		}
		pub, err := base64.StdEncoding.DecodeString(rk.PublicKeyB64)
		if err != nil {
			return DecodedKey{}, wrapError(ErrorCodeVerificationFailed, "invalid retired public key encoding", err)
		}
		return DecodedKey{
			KeyID:      rk.KeyID,
			SigAlg:     rk.SigAlg,
			SignPublic: pub,
		}, nil
	}
	return r.store.Load(keyID)
}

func isTarPath(p string) bool {
	return strings.HasSuffix(strings.ToLower(p), ".tar")
}

func encodeTarPayload(payload *bundlePayload, modTime time.Time) ([]byte, error) {
	if payload == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "bundle payload must not be nil")
	}
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)

	if err := writeTarEntry(tw, ManifestFileName, payload.ManifestBytes, modTime); err != nil {
		return nil, err
	}

	streamNames := make([]string, 0, len(payload.Streams))
	for name := range payload.Streams {
		streamNames = append(streamNames, name)
	}
	slices.Sort(streamNames)
	for _, name := range streamNames {
		if err := writeTarEntry(tw, name, payload.Streams[name], modTime); err != nil {
			return nil, err
		}
	}

	blobDigests := make([]string, 0, len(payload.Blobs))
	for digest := range payload.Blobs {
		blobDigests = append(blobDigests, digest)
	}
	slices.Sort(blobDigests)
	for _, digest := range blobDigests {
		entryName := path.Join(BlobsDirName, digest)
		if err := writeTarEntry(tw, entryName, payload.Blobs[digest], modTime); err != nil {
			return nil, err
		}
	}

	if err := tw.Close(); err != nil {
		return nil, wrapError(ErrorCodeIOFailed, "failed to finalize archive tar", err)
	}
	return buf.Bytes(), nil
}

func writeTarEntry(tw *tar.Writer, name string, data []byte, modTime time.Time) error {
	hdr := &tar.Header{
		Name:     name,
		Mode:     0o600,
		Size:     int64(len(data)),
		ModTime:  modTime.UTC(),
		Typeflag: tar.TypeReg,
		Format:   tar.FormatPAX,
	}
	if err := tw.WriteHeader(hdr); err != nil {
		return wrapError(ErrorCodeIOFailed, "failed to write archive tar header", err)
	}
	if _, err := tw.Write(data); err != nil {
		return wrapError(ErrorCodeIOFailed, "failed to write archive tar body", err)
	}
	return nil
}

func decodeTarEntries(raw []byte) (map[string][]byte, error) {
	tr := tar.NewReader(bytes.NewReader(raw))
	entries := make(map[string][]byte)
	for range maxTarEntryCount {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return entries, nil
		}
		if err != nil {
			return nil, wrapError(ErrorCodeVerificationFailed, "corrupt archive tar stream", err)
		}
		if hdr.Typeflag == tar.TypeDir {
			continue
		}
		if hdr.Typeflag != tar.TypeReg {
			return nil, errorf(ErrorCodeVerificationFailed, "unsupported archive tar entry type")
		}
		cleanName := path.Clean(hdr.Name)
		if cleanName == "." || strings.HasPrefix(cleanName, "/") || strings.HasPrefix(cleanName, "..") || strings.Contains(cleanName, "/../") {
			return nil, errorf(ErrorCodeVerificationFailed, "unsafe archive entry path")
		}
		limit := int64(maxStreamBytes)
		switch {
		case strings.HasPrefix(cleanName, BlobsDirName+"/"):
			limit = int64(maxBlobBytes)
		case cleanName == ManifestFileName:
			limit = int64(maxManifestBytes)
		case cleanName == EnvelopeFileName:
			limit = int64(maxEnvelopeBytes)
		}
		if hdr.Size < 0 || hdr.Size > limit {
			return nil, errorf(ErrorCodeVerificationFailed, "archive entry %q exceeds size limit", cleanName)
		}
		data, err := io.ReadAll(io.LimitReader(tr, limit+1))
		if err != nil {
			return nil, wrapError(ErrorCodeVerificationFailed, "failed to read archive entry", err)
		}
		if int64(len(data)) > limit {
			return nil, errorf(ErrorCodeVerificationFailed, "archive entry %q exceeds size limit", cleanName)
		}
		entries[cleanName] = data
	}
	return nil, errorf(ErrorCodeVerificationFailed, "archive exceeds maximum entry count")
}

func writePlaintextBundle(outputPath string, payload *bundlePayload, modTime time.Time) error {
	if isTarPath(outputPath) {
		tarBytes, err := encodeTarPayload(payload, modTime)
		if err != nil {
			return err
		}
		return atomicWriteFile(outputPath, tarBytes)
	}
	if err := os.MkdirAll(outputPath, os.FileMode(keyDirMode)); err != nil {
		return wrapError(ErrorCodeIOFailed, "failed to create archive output directory", err)
	}
	root, err := os.OpenRoot(outputPath)
	if err != nil {
		return wrapError(ErrorCodeIOFailed, "failed to open archive output directory", err)
	}
	defer func() { _ = root.Close() }()

	if err := atomicWriteInRoot(outputPath, root, ManifestFileName, payload.ManifestBytes); err != nil {
		return err
	}
	streamNames := make([]string, 0, len(payload.Streams))
	for name := range payload.Streams {
		streamNames = append(streamNames, name)
	}
	slices.Sort(streamNames)
	for _, name := range streamNames {
		if err := atomicWriteInRoot(outputPath, root, name, payload.Streams[name]); err != nil {
			return err
		}
	}
	if len(payload.Blobs) > 0 {
		blobsDir := filepath.Join(outputPath, BlobsDirName)
		if err := os.MkdirAll(blobsDir, os.FileMode(keyDirMode)); err != nil {
			return wrapError(ErrorCodeIOFailed, "failed to create archive blobs directory", err)
		}
		blobsRoot, err := os.OpenRoot(blobsDir)
		if err != nil {
			return wrapError(ErrorCodeIOFailed, "failed to open archive blobs directory", err)
		}
		defer func() { _ = blobsRoot.Close() }()
		digests := make([]string, 0, len(payload.Blobs))
		for digest := range payload.Blobs {
			digests = append(digests, digest)
		}
		slices.Sort(digests)
		for _, digest := range digests {
			if err := atomicWriteInRoot(blobsDir, blobsRoot, digest, payload.Blobs[digest]); err != nil {
				return err
			}
		}
	}
	return nil
}

func writeEncryptedBundle(outputPath string, envBytes, ciphertext []byte, modTime time.Time) error {
	if isTarPath(outputPath) {
		var buf bytes.Buffer
		tw := tar.NewWriter(&buf)
		if err := writeTarEntry(tw, EnvelopeFileName, envBytes, modTime); err != nil {
			return err
		}
		if err := writeTarEntry(tw, PayloadFileName, ciphertext, modTime); err != nil {
			return err
		}
		if err := tw.Close(); err != nil {
			return wrapError(ErrorCodeIOFailed, "failed to finalize encrypted archive tar", err)
		}
		return atomicWriteFile(outputPath, buf.Bytes())
	}
	if err := os.MkdirAll(outputPath, os.FileMode(keyDirMode)); err != nil {
		return wrapError(ErrorCodeIOFailed, "failed to create archive output directory", err)
	}
	root, err := os.OpenRoot(outputPath)
	if err != nil {
		return wrapError(ErrorCodeIOFailed, "failed to open archive output directory", err)
	}
	defer func() { _ = root.Close() }()
	if err := atomicWriteInRoot(outputPath, root, EnvelopeFileName, envBytes); err != nil {
		return err
	}
	return atomicWriteInRoot(outputPath, root, PayloadFileName, ciphertext)
}

func readBundleEntries(inputPath string) (map[string][]byte, error) {
	info, err := os.Stat(inputPath)
	if err != nil {
		return nil, wrapError(ErrorCodeIOFailed, "archive path does not exist", err)
	}
	if !info.IsDir() {
		dir := filepath.Dir(inputPath)
		base := filepath.Base(inputPath)
		root, err := os.OpenRoot(dir)
		if err != nil {
			return nil, wrapError(ErrorCodeIOFailed, "failed to open archive parent directory", err)
		}
		defer func() { _ = root.Close() }()
		f, err := root.Open(base)
		if err != nil {
			return nil, wrapError(ErrorCodeIOFailed, "failed to open archive file", err)
		}
		defer func() { _ = f.Close() }()
		raw, err := io.ReadAll(io.LimitReader(f, maxStreamBytes+1))
		if err != nil {
			return nil, wrapError(ErrorCodeIOFailed, "failed to read archive file", err)
		}
		if len(raw) > maxStreamBytes {
			return nil, errorf(ErrorCodeVerificationFailed, "archive file exceeds size limit")
		}
		return decodeTarEntries(raw)
	}

	root, err := os.OpenRoot(inputPath)
	if err != nil {
		return nil, wrapError(ErrorCodeIOFailed, "failed to open archive directory", err)
	}
	defer func() { _ = root.Close() }()

	entries := make(map[string][]byte)
	dirEntries, err := os.ReadDir(inputPath)
	if err != nil {
		return nil, wrapError(ErrorCodeIOFailed, "failed to list archive directory", err)
	}
	for _, de := range dirEntries {
		name := de.Name()
		if de.IsDir() {
			if name != BlobsDirName {
				continue
			}
			blobsDir := filepath.Join(inputPath, BlobsDirName)
			blobsRoot, bErr := os.OpenRoot(blobsDir)
			if bErr != nil {
				return nil, wrapError(ErrorCodeIOFailed, "failed to open archive blobs directory", bErr)
			}
			blobEntries, rErr := os.ReadDir(blobsDir)
			if rErr != nil {
				_ = blobsRoot.Close()
				return nil, wrapError(ErrorCodeIOFailed, "failed to list archive blobs", rErr)
			}
			for _, be := range blobEntries {
				if be.IsDir() {
					continue
				}
				data, fErr := readFileFromRoot(blobsRoot, be.Name(), maxBlobBytes)
				if fErr != nil {
					_ = blobsRoot.Close()
					return nil, fErr
				}
				entries[path.Join(BlobsDirName, be.Name())] = data
			}
			_ = blobsRoot.Close()
			continue
		}
		limit := maxStreamBytes
		switch name {
		case ManifestFileName:
			limit = maxManifestBytes
		case EnvelopeFileName:
			limit = maxEnvelopeBytes
		}
		data, fErr := readFileFromRoot(root, name, limit)
		if fErr != nil {
			return nil, fErr
		}
		entries[name] = data
	}
	return entries, nil
}

func readFileFromRoot(root *os.Root, name string, limit int) ([]byte, error) {
	f, err := root.Open(name)
	if err != nil {
		return nil, wrapError(ErrorCodeIOFailed, "failed to open archive file", err)
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil {
		return nil, wrapError(ErrorCodeIOFailed, "failed to read archive file", err)
	}
	if len(data) > limit {
		return nil, errorf(ErrorCodeVerificationFailed, "archive file %q exceeds size limit", name)
	}
	return data, nil
}

func decodeEnvelopeWrappedDEK(env *Envelope) (WrappedDEK, error) {
	var out WrappedDEK
	var err error
	if env.KEMEphemeralPubB64 != "" {
		out.KEMEphemeralPub, err = base64.StdEncoding.DecodeString(env.KEMEphemeralPubB64)
		if err != nil {
			return WrappedDEK{}, wrapError(ErrorCodeVerificationFailed, "invalid kem_ephemeral_pub_b64 encoding", err)
		}
	}
	if env.KEMCiphertextB64 != "" {
		out.KEMCiphertext, err = base64.StdEncoding.DecodeString(env.KEMCiphertextB64)
		if err != nil {
			return WrappedDEK{}, wrapError(ErrorCodeVerificationFailed, "invalid kem_ciphertext_b64 encoding", err)
		}
	}
	out.KDFSalt, err = base64.StdEncoding.DecodeString(env.KDFSaltB64)
	if err != nil {
		return WrappedDEK{}, wrapError(ErrorCodeVerificationFailed, "invalid kdf_salt_b64 encoding", err)
	}
	out.WrapNonce, err = base64.StdEncoding.DecodeString(env.WrapNonceB64)
	if err != nil {
		return WrappedDEK{}, wrapError(ErrorCodeVerificationFailed, "invalid wrap_nonce_b64 encoding", err)
	}
	out.Ciphertext, err = base64.StdEncoding.DecodeString(env.WrappedDEKB64)
	if err != nil {
		return WrappedDEK{}, wrapError(ErrorCodeVerificationFailed, "invalid wrapped_dek_b64 encoding", err)
	}
	return out, nil
}

func sealArchiveEnvelope(
	reg *CryptoRegistry,
	payload *bundlePayload,
	key *DecodedKey,
	chunkSize int,
	modTime time.Time,
) (env Envelope, envBytes, ciphertext []byte, err error) {
	if chunkSize <= 0 {
		chunkSize = DefaultConfigChunkSize
	}
	tarBytes, err := encodeTarPayload(payload, modTime)
	if err != nil {
		return Envelope{}, nil, nil, err
	}
	encSuite, err := reg.EncryptionSuite(key.EncAlg)
	if err != nil {
		return Envelope{}, nil, nil, err
	}
	sigSuite, err := reg.SigningSuite(key.SigAlg)
	if err != nil {
		return Envelope{}, nil, nil, err
	}
	dek := make([]byte, dekSizeBytes)
	if _, err := io.ReadFull(rand.Reader, dek); err != nil {
		return Envelope{}, nil, nil, wrapError(ErrorCodeCryptoFailed, "failed to generate DEK", err)
	}
	wrapped, err := encSuite.WrapDEK(key.EncPublic, dek)
	if err != nil {
		return Envelope{}, nil, nil, err
	}
	baseNonce := make([]byte, gcmNonceSize)
	if _, err := io.ReadFull(rand.Reader, baseNonce); err != nil {
		return Envelope{}, nil, nil, wrapError(ErrorCodeCryptoFailed, "failed to generate payload base nonce", err)
	}
	innerManifestSHA := sha256Hex(payload.ManifestBytes)
	env = Envelope{
		EnvelopeVersion:     EnvelopeVersion,
		EncAlg:              encSuite.Algorithm(),
		KDFAlg:              encSuite.KDFAlgorithm(),
		KeyID:               key.KeyID,
		KEMEphemeralPubB64:  base64.StdEncoding.EncodeToString(wrapped.KEMEphemeralPub),
		KEMCiphertextB64:    base64.StdEncoding.EncodeToString(wrapped.KEMCiphertext),
		KDFSaltB64:          base64.StdEncoding.EncodeToString(wrapped.KDFSalt),
		WrapNonceB64:        base64.StdEncoding.EncodeToString(wrapped.WrapNonce),
		WrappedDEKB64:       base64.StdEncoding.EncodeToString(wrapped.Ciphertext),
		NonceB64:            base64.StdEncoding.EncodeToString(baseNonce),
		ChunkSize:           chunkSize,
		InnerManifestSHA256: innerManifestSHA,
		SigAlg:              sigSuite.Algorithm(),
		SignerKeyID:         key.KeyID,
	}
	headerAAD, err := EnvelopeHeaderAADBytes(&env)
	if err != nil {
		return Envelope{}, nil, nil, err
	}
	ciphertext, err = encSuite.SealChunks(dek, headerAAD, baseNonce, env.ChunkSize, tarBytes)
	if err != nil {
		return Envelope{}, nil, nil, err
	}
	env.CiphertextSHA256 = sha256Hex(ciphertext)
	signBytes, err := EnvelopeSigningBytes(&env)
	if err != nil {
		return Envelope{}, nil, nil, err
	}
	sig, err := sigSuite.Sign(key.SignPrivate, signBytes)
	if err != nil {
		return Envelope{}, nil, nil, err
	}
	env.SignatureB64 = base64.StdEncoding.EncodeToString(sig)
	envBytes, err = CanonicalJSON(env)
	if err != nil {
		return Envelope{}, nil, nil, err
	}
	return env, envBytes, ciphertext, nil
}

func openAndVerifyBundle(
	inputPath string,
	reg *CryptoRegistry,
	keys KeyResolver,
) (*openedBundle, error) {
	if reg == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "crypto registry must not be nil")
	}
	if keys == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "key resolver must not be nil")
	}
	entries, err := readBundleEntries(inputPath)
	if err != nil {
		return nil, err
	}

	result := &openedBundle{}
	innerEntries := entries

	if envBytes, encrypted := entries[EnvelopeFileName]; encrypted {
		payloadCiphertext, hasPayload := entries[PayloadFileName]
		if !hasPayload {
			return nil, errorf(ErrorCodeVerificationFailed, "encrypted archive missing payload")
		}
		var env Envelope
		if err := json.Unmarshal(envBytes, &env); err != nil {
			return nil, wrapError(ErrorCodeVerificationFailed, "invalid archive envelope JSON", err)
		}
		if env.EnvelopeVersion != EnvelopeVersion {
			return nil, errorf(ErrorCodeVerificationFailed, "unsupported envelope version %q", env.EnvelopeVersion)
		}
		if sha256Hex(payloadCiphertext) != env.CiphertextSHA256 {
			return nil, errorf(ErrorCodeVerificationFailed, "encrypted payload SHA-256 mismatch")
		}
		sigSuite, err := reg.SigningSuite(env.SigAlg)
		if err != nil {
			return nil, err
		}
		outerSignerKey, err := keys.Load(env.SignerKeyID)
		if err != nil {
			return nil, err
		}
		sigBytes, err := base64.StdEncoding.DecodeString(env.SignatureB64)
		if err != nil {
			return nil, wrapError(ErrorCodeVerificationFailed, "invalid envelope signature encoding", err)
		}
		envSignBytes, err := EnvelopeSigningBytes(&env)
		if err != nil {
			return nil, err
		}
		if err := sigSuite.Verify(outerSignerKey.SignPublic, envSignBytes, sigBytes); err != nil {
			return nil, err
		}

		encSuite, err := reg.EncryptionSuite(env.EncAlg)
		if err != nil {
			return nil, err
		}
		encKey, err := keys.Load(env.KeyID)
		if err != nil {
			return nil, err
		}
		wrappedDEK, err := decodeEnvelopeWrappedDEK(&env)
		if err != nil {
			return nil, err
		}
		dek, err := encSuite.UnwrapDEK(encKey.EncPrivate, &wrappedDEK)
		if err != nil {
			return nil, err
		}
		baseNonce, err := base64.StdEncoding.DecodeString(env.NonceB64)
		if err != nil {
			return nil, wrapError(ErrorCodeVerificationFailed, "invalid envelope nonce encoding", err)
		}
		headerAAD, err := EnvelopeHeaderAADBytes(&env)
		if err != nil {
			return nil, err
		}
		tarPlaintext, err := encSuite.OpenChunks(dek, headerAAD, baseNonce, env.ChunkSize, payloadCiphertext)
		if err != nil {
			return nil, err
		}
		innerEntries, err = decodeTarEntries(tarPlaintext)
		if err != nil {
			return nil, err
		}
		result.Encrypted = true
		envCopy := env
		result.Envelope = &envCopy
	}

	manifestBytes, ok := innerEntries[ManifestFileName]
	if !ok {
		return nil, errorf(ErrorCodeVerificationFailed, "archive missing manifest.json")
	}
	manifestSHA := sha256Hex(manifestBytes)
	if result.Envelope != nil && result.Envelope.InnerManifestSHA256 != manifestSHA {
		return nil, errorf(ErrorCodeVerificationFailed, "inner manifest SHA-256 does not match envelope")
	}
	result.InnerManifestSHA256 = manifestSHA

	var manifest Manifest
	if err := json.Unmarshal(manifestBytes, &manifest); err != nil {
		return nil, wrapError(ErrorCodeVerificationFailed, "invalid archive manifest JSON", err)
	}
	if manifest.FormatVersion != FormatVersion {
		return nil, errorf(ErrorCodeVerificationFailed, "unsupported archive format version %q", manifest.FormatVersion)
	}
	if manifest.HashAlg != HashAlgSHA256 {
		return nil, errorf(ErrorCodeVerificationFailed, "unsupported archive hash algorithm %q", manifest.HashAlg)
	}
	innerSigSuite, err := reg.SigningSuite(manifest.SigAlg)
	if err != nil {
		return nil, err
	}
	innerSignerKey, err := keys.Load(manifest.SignerKeyID)
	if err != nil {
		return nil, err
	}
	manifestSig, err := base64.StdEncoding.DecodeString(manifest.ManifestSignatureB64)
	if err != nil {
		return nil, wrapError(ErrorCodeVerificationFailed, "invalid manifest signature encoding", err)
	}
	manifestSignBytes, err := ManifestSigningBytes(&manifest)
	if err != nil {
		return nil, err
	}
	if err := innerSigSuite.Verify(innerSignerKey.SignPublic, manifestSignBytes, manifestSig); err != nil {
		return nil, err
	}

	streams := make(map[string][]byte, len(manifest.Streams))
	for _, st := range manifest.Streams {
		raw, exists := innerEntries[st.Name]
		if !exists {
			return nil, errorf(ErrorCodeVerificationFailed, "archive missing stream %q", st.Name)
		}
		if int64(len(raw)) != st.ByteSize {
			return nil, errorf(ErrorCodeVerificationFailed, "stream %q byte size mismatch", st.Name)
		}
		if sha256Hex(raw) != st.SHA256 {
			return nil, errorf(ErrorCodeVerificationFailed, "stream %q SHA-256 mismatch", st.Name)
		}
		count, err := countJSONLLines(raw)
		if err != nil {
			return nil, err
		}
		if count != st.RecordCount {
			return nil, errorf(ErrorCodeVerificationFailed, "stream %q record count mismatch", st.Name)
		}
		streams[st.Name] = raw
	}

	blobs := make(map[string][]byte, len(manifest.Artifacts))
	for _, art := range manifest.Artifacts {
		blobPath := path.Join(BlobsDirName, art.SHA256)
		raw, exists := innerEntries[blobPath]
		if !exists {
			return nil, errorf(ErrorCodeVerificationFailed, "archive missing artifact blob %q", art.SHA256)
		}
		if int64(len(raw)) != art.ByteSize {
			return nil, errorf(ErrorCodeVerificationFailed, "artifact blob %q byte size mismatch", art.SHA256)
		}
		if sha256Hex(raw) != art.SHA256 {
			return nil, errorf(ErrorCodeVerificationFailed, "artifact blob %q SHA-256 mismatch", art.SHA256)
		}
		blobs[art.SHA256] = raw
	}

	if err := verifyTombstoneStream(streams[StreamTombstones], manifest.TombstoneChainHeadSHA256, reg, keys); err != nil {
		return nil, err
	}

	result.Payload = bundlePayload{
		ManifestBytes: manifestBytes,
		Manifest:      manifest,
		Streams:       streams,
		Blobs:         blobs,
	}
	return result, nil
}

func countJSONLLines(raw []byte) (int64, error) {
	if len(raw) == 0 {
		return 0, nil
	}
	scanner := bufio.NewScanner(bytes.NewReader(raw))
	scanner.Buffer(make([]byte, 64*1024), maxJSONLLineSize)
	var count int64
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		if !json.Valid(line) {
			return 0, errorf(ErrorCodeVerificationFailed, "invalid JSONL record in stream")
		}
		count++
	}
	if err := scanner.Err(); err != nil {
		return 0, wrapError(ErrorCodeVerificationFailed, "failed to scan JSONL stream", err)
	}
	return count, nil
}

func decodeJSONLStream[T any](raw []byte) ([]T, error) {
	if len(raw) == 0 {
		return []T{}, nil
	}
	scanner := bufio.NewScanner(bytes.NewReader(raw))
	scanner.Buffer(make([]byte, 64*1024), maxJSONLLineSize)
	out := make([]T, 0)
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var item T
		if err := json.Unmarshal(line, &item); err != nil {
			return nil, wrapError(ErrorCodeVerificationFailed, "failed to decode JSONL record", err)
		}
		out = append(out, item)
	}
	if err := scanner.Err(); err != nil {
		return nil, wrapError(ErrorCodeVerificationFailed, "failed to scan JSONL stream", err)
	}
	return out, nil
}

func encodeJSONLStream[T any](items []T) ([]byte, error) {
	var buf bytes.Buffer
	for i := range items {
		line, err := CanonicalJSON(items[i])
		if err != nil {
			return nil, err
		}
		buf.Write(line)
		buf.WriteByte('\n')
	}
	return buf.Bytes(), nil
}

func verifyTombstoneStream(raw []byte, expectedHead string, reg *CryptoRegistry, keys KeyResolver) error {
	tombstones, err := decodeJSONLStream[Tombstone](raw)
	if err != nil {
		return err
	}
	if len(tombstones) == 0 {
		if expectedHead != "" && expectedHead != genesisTombstoneHash {
			return errorf(ErrorCodeVerificationFailed, "tombstone chain head mismatch on empty stream")
		}
		return nil
	}
	prev := genesisTombstoneHash
	for i := range tombstones {
		t := &tombstones[i]
		expectedSeq := int64(i + 1)
		if t.Seq != expectedSeq {
			return errorf(ErrorCodeVerificationFailed, "tombstone sequence gap or reorder at %q", t.ID)
		}
		if t.PrevTombstoneSHA256 != prev {
			return errorf(ErrorCodeVerificationFailed, "tombstone chain link broken at %q", t.ID)
		}
		expectedHash, err := ComputeTombstoneHash(prev, t)
		if err != nil {
			return err
		}
		if t.EntrySHA256 != expectedHash {
			return errorf(ErrorCodeVerificationFailed, "tombstone entry hash mismatch at %q", t.ID)
		}
		sigSuite, err := reg.SigningSuite(t.SigAlg)
		if err != nil {
			return err
		}
		signerKey, err := keys.Load(t.SignerKeyID)
		if err != nil {
			return err
		}
		sigBytes, err := base64.StdEncoding.DecodeString(t.SignatureB64)
		if err != nil {
			return wrapError(ErrorCodeVerificationFailed, "invalid tombstone signature encoding", err)
		}
		if err := sigSuite.Verify(signerKey.SignPublic, []byte(t.EntrySHA256), sigBytes); err != nil {
			return err
		}
		prev = t.EntrySHA256
	}
	if expectedHead != prev {
		return errorf(ErrorCodeVerificationFailed, "tombstone chain head does not match manifest")
	}
	return nil
}
