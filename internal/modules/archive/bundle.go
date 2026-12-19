package archive

import (
	"archive/tar"
	"bufio"
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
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
	OuterSignerKeyID    string
	InnerSignerKeyID    string
	InnerKeyStatus      string
	Payload             bundlePayload
}

type KeyResolver interface {
	ResolveVerifyKey(keyID, sigAlg string) (pub []byte, status string, err error)
	ResolveDecryptKey(keyID string) (DecodedKey, error)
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

func (r *compositeKeyResolver) ResolveVerifyKey(keyID, sigAlg string) (pub []byte, status string, err error) {
	if rk, ok := r.retired[keyID]; ok {
		if rk.Status == KeyStatusRevoked {
			return nil, "", errorf(ErrorCodeVerificationFailed, "archive signing key %q is revoked", keyID)
		}
		if rk.SigAlg != sigAlg {
			return nil, "", errorf(ErrorCodeVerificationFailed, "signing algorithm mismatch for retired key %q", keyID)
		}
		decoded, decErr := base64.StdEncoding.DecodeString(strings.TrimSpace(rk.PublicKeyB64))
		if decErr != nil || len(decoded) == 0 {
			return nil, "", wrapError(ErrorCodeVerificationFailed, "invalid retired public key encoding", decErr)
		}
		return decoded, KeyStatusRetired, nil
	}
	if r.store == nil {
		return nil, "", errorf(ErrorCodeKeyNotFound, "archive key %q not found", keyID)
	}
	k, loadErr := r.store.Load(keyID)
	if loadErr != nil {
		return nil, "", loadErr
	}
	if k.SigAlg != sigAlg {
		return nil, "", errorf(ErrorCodeVerificationFailed, "signing algorithm mismatch for key %q", keyID)
	}
	return k.SignPublic, KeyStatusActive, nil
}

func (r *compositeKeyResolver) ResolveDecryptKey(keyID string) (DecodedKey, error) {
	if rk, ok := r.retired[keyID]; ok && rk.Status == KeyStatusRevoked {
		return DecodedKey{}, errorf(ErrorCodeVerificationFailed, "archive decryption key %q is revoked", keyID)
	}
	if r.store == nil {
		return DecodedKey{}, errorf(ErrorCodeKeyNotFound, "archive key %q not found", keyID)
	}
	return r.store.Load(keyID)
}

func isTarPath(p string) bool {
	return strings.HasSuffix(strings.ToLower(p), ".tar")
}

func writeTarPayload(w io.Writer, payload *bundlePayload) error {
	if payload == nil {
		return errorf(ErrorCodeInvalidArgument, "bundle payload must not be nil")
	}
	entries := make(map[string][]byte, 1+len(payload.Streams)+len(payload.Blobs))
	entries[ManifestFileName] = payload.ManifestBytes
	for name, data := range payload.Streams {
		entries[name] = data
	}
	for digest, data := range payload.Blobs {
		entries[path.Join(BlobsDirName, digest)] = data
	}
	names := make([]string, 0, len(entries))
	for name := range entries {
		names = append(names, name)
	}
	slices.Sort(names)

	tw := tar.NewWriter(w)
	zeroTime := time.Unix(0, 0).UTC()
	for _, name := range names {
		if err := writeTarEntry(tw, name, entries[name], zeroTime); err != nil {
			return err
		}
	}
	if err := tw.Close(); err != nil {
		return wrapError(ErrorCodeIOFailed, "failed to finalize archive tar", err)
	}
	return nil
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

func decodeTarEntriesFromReader(r io.Reader) (map[string][]byte, error) {
	tr := tar.NewReader(r)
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
		if _, dup := entries[cleanName]; dup {
			return nil, errorf(ErrorCodeVerificationFailed, "duplicate archive entry %q", cleanName)
		}
		limit := int64(maxStreamBytes)
		switch {
		case strings.HasPrefix(cleanName, BlobsDirName+"/"):
			limit = int64(maxBlobBytes)
		case cleanName == ManifestFileName:
			limit = int64(maxManifestBytes)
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

func writePlaintextBundle(outputPath string, payload *bundlePayload) error {
	if isTarPath(outputPath) {
		var buf bytes.Buffer
		if err := writeTarPayload(&buf, payload); err != nil {
			return err
		}
		return atomicWriteFile(outputPath, buf.Bytes())
	}
	parentDir := filepath.Dir(outputPath)
	if err := os.MkdirAll(parentDir, os.FileMode(keyDirMode)); err != nil {
		return wrapError(ErrorCodeIOFailed, "failed to create archive parent directory", err)
	}
	stageDir, err := os.MkdirTemp(parentDir, ".archive-stage-*")
	if err != nil {
		return wrapError(ErrorCodeIOFailed, "failed to create archive staging directory", err)
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(stageDir)
		}
	}()
	if err := os.Chmod(stageDir, os.FileMode(keyDirMode)); err != nil {
		return wrapError(ErrorCodeIOFailed, "failed to set archive staging permissions", err)
	}
	root, err := os.OpenRoot(stageDir)
	if err != nil {
		return wrapError(ErrorCodeIOFailed, "failed to open archive staging directory", err)
	}
	if err := atomicWriteInRoot(stageDir, root, ManifestFileName, payload.ManifestBytes); err != nil {
		_ = root.Close()
		return err
	}
	streamNames := make([]string, 0, len(payload.Streams))
	for name := range payload.Streams {
		streamNames = append(streamNames, name)
	}
	slices.Sort(streamNames)
	for _, name := range streamNames {
		if err := atomicWriteInRoot(stageDir, root, name, payload.Streams[name]); err != nil {
			_ = root.Close()
			return err
		}
	}
	if err := root.Close(); err != nil {
		return wrapError(ErrorCodeIOFailed, "failed to close archive staging root", err)
	}
	if len(payload.Blobs) > 0 {
		blobsDir := filepath.Join(stageDir, BlobsDirName)
		if err := os.MkdirAll(blobsDir, os.FileMode(keyDirMode)); err != nil {
			return wrapError(ErrorCodeIOFailed, "failed to create archive blobs directory", err)
		}
		blobsRoot, err := os.OpenRoot(blobsDir)
		if err != nil {
			return wrapError(ErrorCodeIOFailed, "failed to open archive blobs directory", err)
		}
		digests := make([]string, 0, len(payload.Blobs))
		for digest := range payload.Blobs {
			digests = append(digests, digest)
		}
		slices.Sort(digests)
		for _, digest := range digests {
			if err := atomicWriteInRoot(blobsDir, blobsRoot, digest, payload.Blobs[digest]); err != nil {
				_ = blobsRoot.Close()
				return err
			}
		}
		if err := blobsRoot.Close(); err != nil {
			return wrapError(ErrorCodeIOFailed, "failed to close archive blobs root", err)
		}
	}
	if err := os.RemoveAll(outputPath); err != nil {
		return wrapError(ErrorCodeIOFailed, "failed to clear existing archive destination", err)
	}
	if err := os.Rename(stageDir, outputPath); err != nil {
		return wrapError(ErrorCodeIOFailed, "failed to commit archive directory", err)
	}
	cleanup = false
	if err := syncDir(parentDir); err != nil {
		return wrapError(ErrorCodeIOFailed, "failed to sync archive parent directory", err)
	}
	return nil
}

func writeFramedEnvelopeFile(outputPath string, envBytes []byte, ciphertextSrc io.Reader) error {
	n := len(envBytes)
	if n == 0 || n > maxEnvelopeBytes {
		return errorf(ErrorCodeCryptoFailed, "envelope header size out of bounds")
	}
	parentDir := filepath.Dir(outputPath)
	baseName := filepath.Base(outputPath)
	if err := os.MkdirAll(parentDir, os.FileMode(keyDirMode)); err != nil {
		return wrapError(ErrorCodeIOFailed, "failed to create archive destination directory", err)
	}
	root, err := os.OpenRoot(parentDir)
	if err != nil {
		return wrapError(ErrorCodeIOFailed, "failed to open archive destination directory", err)
	}
	defer func() { _ = root.Close() }()

	tmpName := baseName + ".tmp." + randomHex(8)
	f, err := root.OpenFile(tmpName, os.O_CREATE|os.O_EXCL|os.O_WRONLY, os.FileMode(keyFileMode))
	if err != nil {
		return wrapError(ErrorCodeIOFailed, "failed to create temporary archive file", err)
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = root.Remove(tmpName)
		}
	}()

	lenBuf := [4]byte{byte((n >> 24) & 0xff), byte((n >> 16) & 0xff), byte((n >> 8) & 0xff), byte(n & 0xff)}
	if _, err := f.Write(lenBuf[:]); err != nil {
		_ = f.Close()
		return wrapError(ErrorCodeIOFailed, "failed to write envelope header length", err)
	}
	if _, err := f.Write(envBytes); err != nil {
		_ = f.Close()
		return wrapError(ErrorCodeIOFailed, "failed to write envelope header", err)
	}
	if _, err := io.Copy(f, ciphertextSrc); err != nil {
		_ = f.Close()
		return wrapError(ErrorCodeIOFailed, "failed to stream encrypted payload", err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return wrapError(ErrorCodeIOFailed, "failed to sync archive file", err)
	}
	if err := f.Close(); err != nil {
		return wrapError(ErrorCodeIOFailed, "failed to close archive file", err)
	}
	if err := root.Rename(tmpName, baseName); err != nil {
		return wrapError(ErrorCodeIOFailed, "failed to commit archive file", err)
	}
	cleanup = false
	if err := syncDir(parentDir); err != nil {
		return wrapError(ErrorCodeIOFailed, "failed to sync archive parent directory", err)
	}
	return nil
}

func readDirectoryBundleEntries(inputPath string) (map[string][]byte, error) {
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
				return nil, errorf(ErrorCodeVerificationFailed, "unexpected directory %q in archive", name)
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
					_ = blobsRoot.Close()
					return nil, errorf(ErrorCodeVerificationFailed, "unexpected subdirectory in blobs")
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
		if name == ManifestFileName {
			limit = maxManifestBytes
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

func readFramedEnvelopeHeader(r io.Reader) (env Envelope, isFramed bool, err error) {
	var lenBuf [4]byte
	if _, err = io.ReadFull(r, lenBuf[:]); err != nil {
		return Envelope{}, false, wrapError(ErrorCodeVerificationFailed, "failed to read archive file header", err)
	}
	hdrLen := binary.BigEndian.Uint32(lenBuf[:])
	if hdrLen == 0 || hdrLen > maxEnvelopeBytes {
		return Envelope{}, false, nil
	}
	hdrBytes := make([]byte, hdrLen)
	n, _ := io.ReadFull(r, hdrBytes)
	if n != int(hdrLen) || len(hdrBytes) == 0 || hdrBytes[0] != '{' {
		return Envelope{}, false, nil
	}
	if !json.Valid(hdrBytes) {
		return Envelope{}, false, nil
	}
	if err := json.Unmarshal(hdrBytes, &env); err != nil {
		return Envelope{}, false, err
	}
	if env.EnvelopeVersion == "" {
		return Envelope{}, false, nil
	}
	return env, true, nil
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

func sealArchiveEnvelopeToFile(
	outputPath string,
	reg *CryptoRegistry,
	payload *bundlePayload,
	key *DecodedKey,
	chunkSize int,
) (Envelope, error) {
	if chunkSize < MinChunkSize || chunkSize > MaxChunkSize {
		chunkSize = DefaultConfigChunkSize
	}
	encSuite, err := reg.EncryptionSuite(key.EncAlg)
	if err != nil {
		return Envelope{}, err
	}
	sigSuite, err := reg.SigningSuite(key.SigAlg)
	if err != nil {
		return Envelope{}, err
	}
	dek := make([]byte, dekSizeBytes)
	if _, err := io.ReadFull(rand.Reader, dek); err != nil {
		return Envelope{}, wrapError(ErrorCodeCryptoFailed, "failed to generate DEK", err)
	}
	innerManifestSHA := sha256Hex(payload.ManifestBytes)
	wrapAAD := DEKWrapAAD(EnvelopeVersion, encSuite.Algorithm(), key.KeyID, innerManifestSHA)
	wrapped, err := encSuite.WrapDEK(key.EncPublic, dek, wrapAAD)
	if err != nil {
		return Envelope{}, err
	}
	noncePrefix := make([]byte, payloadNoncePrefixSize)
	if _, err := io.ReadFull(rand.Reader, noncePrefix); err != nil {
		return Envelope{}, wrapError(ErrorCodeCryptoFailed, "failed to generate payload nonce prefix", err)
	}
	env := Envelope{
		EnvelopeVersion:       EnvelopeVersion,
		EncAlg:                encSuite.Algorithm(),
		KDFAlg:                encSuite.KDFAlgorithm(),
		KDFSaltB64:            base64.StdEncoding.EncodeToString(wrapped.KDFSalt),
		RecipientKeyID:        key.KeyID,
		KEMEphemeralPubB64:    base64.StdEncoding.EncodeToString(wrapped.KEMEphemeralPub),
		KEMCiphertextB64:      base64.StdEncoding.EncodeToString(wrapped.KEMCiphertext),
		WrapNonceB64:          base64.StdEncoding.EncodeToString(wrapped.WrapNonce),
		WrappedDEKB64:         base64.StdEncoding.EncodeToString(wrapped.Ciphertext),
		PayloadAEADAlg:        encSuite.PayloadAEADAlgorithm(),
		ChunkSize:             chunkSize,
		PayloadNoncePrefixB64: base64.StdEncoding.EncodeToString(noncePrefix),
		InnerManifestSHA256:   innerManifestSHA,
		SigAlg:                sigSuite.Algorithm(),
		SignerKeyID:           key.KeyID,
	}
	headerPrefixSHA, err := EnvelopeHeaderPrefixSHA256(&env)
	if err != nil {
		return Envelope{}, err
	}

	parentDir := filepath.Dir(outputPath)
	if err := os.MkdirAll(parentDir, os.FileMode(keyDirMode)); err != nil {
		return Envelope{}, wrapError(ErrorCodeIOFailed, "failed to create archive destination directory", err)
	}
	ctTmp, err := os.CreateTemp(parentDir, ".archive-ct-*")
	if err != nil {
		return Envelope{}, wrapError(ErrorCodeIOFailed, "failed to create ciphertext staging file", err)
	}
	ctPath := ctTmp.Name()
	defer func() { _ = os.Remove(ctPath) }()

	pr, pw := io.Pipe()
	tarErrCh := make(chan error, 1)
	go func() {
		wErr := writeTarPayload(pw, payload)
		_ = pw.CloseWithError(wErr)
		tarErrCh <- wErr
	}()

	ciphertextSHA, sealErr := encSuite.SealStream(dek, headerPrefixSHA, noncePrefix, chunkSize, pr, ctTmp)
	_ = pr.Close()
	tarErr := <-tarErrCh
	if sealErr != nil {
		_ = ctTmp.Close()
		return Envelope{}, sealErr
	}
	if tarErr != nil {
		_ = ctTmp.Close()
		return Envelope{}, tarErr
	}
	if _, err := ctTmp.Seek(0, io.SeekStart); err != nil {
		_ = ctTmp.Close()
		return Envelope{}, wrapError(ErrorCodeIOFailed, "failed to rewind ciphertext staging file", err)
	}

	env.CiphertextSHA256 = ciphertextSHA
	signBytes, err := EnvelopeSigningBytes(&env)
	if err != nil {
		_ = ctTmp.Close()
		return Envelope{}, err
	}
	sig, err := sigSuite.Sign(key.SignPrivate, signBytes)
	if err != nil {
		_ = ctTmp.Close()
		return Envelope{}, err
	}
	env.SignatureB64 = base64.StdEncoding.EncodeToString(sig)
	envBytes, err := CanonicalJSON(env)
	if err != nil {
		_ = ctTmp.Close()
		return Envelope{}, err
	}

	writeErr := writeFramedEnvelopeFile(outputPath, envBytes, ctTmp)
	closeErr := ctTmp.Close()
	if writeErr != nil {
		return Envelope{}, writeErr
	}
	if closeErr != nil {
		return Envelope{}, wrapError(ErrorCodeIOFailed, "failed to close ciphertext staging file", closeErr)
	}
	return env, nil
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
	info, err := os.Stat(inputPath)
	if err != nil {
		return nil, wrapError(ErrorCodeIOFailed, "archive path does not exist", err)
	}

	result := &openedBundle{}
	var innerEntries map[string][]byte

	if info.IsDir() {
		innerEntries, err = readDirectoryBundleEntries(inputPath)
		if err != nil {
			return nil, err
		}
	} else {
		dir := filepath.Dir(inputPath)
		base := filepath.Base(inputPath)
		root, openRootErr := os.OpenRoot(dir)
		if openRootErr != nil {
			return nil, wrapError(ErrorCodeIOFailed, "failed to open archive parent directory", openRootErr)
		}
		defer func() { _ = root.Close() }()

		f, openErr := root.Open(base)
		if openErr != nil {
			return nil, wrapError(ErrorCodeIOFailed, "failed to open archive file", openErr)
		}
		defer func() { _ = f.Close() }()

		env, isFramed, hdrErr := readFramedEnvelopeHeader(f)
		if hdrErr != nil {
			return nil, hdrErr
		}
		if isFramed {
			innerEntries, err = verifyAndDecryptFramedEnvelope(f, &env, reg, keys)
			if err != nil {
				return nil, err
			}
			result.Encrypted = true
			envCopy := env
			result.Envelope = &envCopy
			result.OuterSignerKeyID = env.SignerKeyID
		} else {
			if _, seekErr := f.Seek(0, io.SeekStart); seekErr != nil {
				return nil, wrapError(ErrorCodeIOFailed, "failed to rewind archive file", seekErr)
			}
			innerEntries, err = decodeTarEntriesFromReader(f)
			if err != nil {
				return nil, err
			}
		}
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
	innerPub, innerKeyStatus, err := keys.ResolveVerifyKey(manifest.SignerKeyID, manifest.SigAlg)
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
	if err := innerSigSuite.Verify(innerPub, manifestSignBytes, manifestSig); err != nil {
		return nil, err
	}
	result.InnerSignerKeyID = manifest.SignerKeyID
	result.InnerKeyStatus = innerKeyStatus
	if result.OuterSignerKeyID == "" {
		result.OuterSignerKeyID = manifest.SignerKeyID
	}

	declaredEntries := make(map[string]struct{}, 1+len(manifest.Streams)+len(manifest.Artifacts))
	declaredEntries[ManifestFileName] = struct{}{}

	streams := make(map[string][]byte, len(manifest.Streams))
	for _, st := range manifest.Streams {
		if _, dup := streams[st.Name]; dup {
			return nil, errorf(ErrorCodeVerificationFailed, "duplicate stream %q in manifest", st.Name)
		}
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
		declaredEntries[st.Name] = struct{}{}
	}

	for _, reqStream := range mandatoryStreamNames() {
		if _, exists := streams[reqStream]; !exists {
			return nil, errorf(ErrorCodeVerificationFailed, "archive manifest missing required stream %q", reqStream)
		}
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
		declaredEntries[blobPath] = struct{}{}
	}

	for entryName := range innerEntries {
		if _, allowed := declaredEntries[entryName]; !allowed {
			return nil, errorf(ErrorCodeVerificationFailed, "archive contains unsigned extra file %q", entryName)
		}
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

func verifyAndDecryptFramedEnvelope(
	ciphertextReader io.Reader,
	env *Envelope,
	reg *CryptoRegistry,
	keys KeyResolver,
) (map[string][]byte, error) {
	if env.EnvelopeVersion != EnvelopeVersion {
		return nil, errorf(ErrorCodeVerificationFailed, "unsupported envelope version %q", env.EnvelopeVersion)
	}
	if env.ChunkSize < MinChunkSize || env.ChunkSize > MaxChunkSize {
		return nil, errorf(ErrorCodeVerificationFailed, "envelope chunk_size %d out of bounds", env.ChunkSize)
	}
	sigSuite, err := reg.SigningSuite(env.SigAlg)
	if err != nil {
		return nil, err
	}
	outerPub, _, err := keys.ResolveVerifyKey(env.SignerKeyID, env.SigAlg)
	if err != nil {
		return nil, err
	}
	sigBytes, err := base64.StdEncoding.DecodeString(env.SignatureB64)
	if err != nil {
		return nil, wrapError(ErrorCodeVerificationFailed, "invalid envelope signature encoding", err)
	}
	envSignBytes, err := EnvelopeSigningBytes(env)
	if err != nil {
		return nil, err
	}
	if err := sigSuite.Verify(outerPub, envSignBytes, sigBytes); err != nil {
		return nil, err
	}

	encSuite, err := reg.EncryptionSuite(env.EncAlg)
	if err != nil {
		return nil, err
	}
	encKey, err := keys.ResolveDecryptKey(env.RecipientKeyID)
	if err != nil {
		return nil, err
	}
	wrappedDEK, err := decodeEnvelopeWrappedDEK(env)
	if err != nil {
		return nil, err
	}
	wrapAAD := DEKWrapAAD(env.EnvelopeVersion, env.EncAlg, env.RecipientKeyID, env.InnerManifestSHA256)
	dek, err := encSuite.UnwrapDEK(encKey.EncPrivate, &wrappedDEK, wrapAAD)
	if err != nil {
		return nil, err
	}
	noncePrefix, err := base64.StdEncoding.DecodeString(env.PayloadNoncePrefixB64)
	if err != nil {
		return nil, wrapError(ErrorCodeVerificationFailed, "invalid payload nonce prefix encoding", err)
	}
	headerPrefixSHA, err := EnvelopeHeaderPrefixSHA256(env)
	if err != nil {
		return nil, err
	}

	ctHasher := sha256.New()
	teeReader := io.TeeReader(ciphertextReader, ctHasher)

	pr, pw := io.Pipe()
	decErrCh := make(chan error, 1)
	go func() {
		decErr := encSuite.OpenStream(dek, headerPrefixSHA, noncePrefix, env.ChunkSize, teeReader, pw)
		_ = pw.CloseWithError(decErr)
		decErrCh <- decErr
	}()

	entries, tarErr := decodeTarEntriesFromReader(pr)
	_, _ = io.Copy(io.Discard, pr)
	_ = pr.Close()
	decErr := <-decErrCh
	if decErr != nil {
		return nil, decErr
	}
	if tarErr != nil {
		return nil, tarErr
	}
	if hex.EncodeToString(ctHasher.Sum(nil)) != env.CiphertextSHA256 {
		return nil, errorf(ErrorCodeVerificationFailed, "encrypted payload SHA-256 mismatch")
	}
	return entries, nil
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
		signerPub, _, err := keys.ResolveVerifyKey(t.SignerKeyID, t.SigAlg)
		if err != nil {
			return err
		}
		sigBytes, err := base64.StdEncoding.DecodeString(t.SignatureB64)
		if err != nil {
			return wrapError(ErrorCodeVerificationFailed, "invalid tombstone signature encoding", err)
		}
		if err := sigSuite.Verify(signerPub, []byte(t.EntrySHA256), sigBytes); err != nil {
			return err
		}
		prev = t.EntrySHA256
	}
	if expectedHead != prev {
		return errorf(ErrorCodeVerificationFailed, "tombstone chain head does not match manifest")
	}
	return nil
}
