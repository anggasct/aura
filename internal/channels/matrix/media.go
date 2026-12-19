//go:build matrix_native

package matrix

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/channels/kit/media"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/storage"
)

type EncryptedFile struct {
	URL    string            `json:"url"`
	Key    EncryptedFileJWK  `json:"key"`
	IV     string            `json:"iv"`
	Hashes map[string]string `json:"hashes"`
	V      string            `json:"v"`
}

type EncryptedFileJWK struct {
	Kty string `json:"kty"`
	Alg string `json:"alg"`
	K   string `json:"k"`
}

type MediaDownloadResult struct {
	ArtifactRefID string
	Digest        string
	SizeBytes     int64
	MIMEType      string
	Filename      string
	Deduplicated  bool
}

func ParseMXCURI(uri string) (serverName, mediaID string, err error) {
	rest, ok := strings.CutPrefix(uri, "mxc://")
	if !ok || rest == "" {
		return "", "", fault.New(ErrorCodeMediaIntegrity, "invalid mxc uri")
	}
	server, id, found := strings.Cut(rest, "/")
	if !found || server == "" || id == "" {
		return "", "", fault.New(ErrorCodeMediaIntegrity, "mxc uri missing server or media id")
	}
	if strings.Contains(id, "/") || strings.Contains(id, "..") || strings.ContainsAny(server, "?#@\\") || strings.ContainsAny(id, "?#@\\") {
		return "", "", fault.New(ErrorCodeMediaIntegrity, "mxc uri contains disallowed characters")
	}
	return server, id, nil
}

func isAllowedMediaMIME(mimeType string) bool {
	base := storage.BaseMediaType(mimeType)
	if media.Eligible(base) {
		return true
	}
	return base == "text/plain"
}

func (a *Adapter) downloadEncryptedMedia(ctx context.Context, sessionID, token string, ef *EncryptedFile, declaredMIME, filename string) (MediaDownloadResult, error) {
	if ef == nil {
		return MediaDownloadResult{}, fault.New(ErrorCodeInvalidArgument, "encrypted file descriptor must not be nil")
	}
	if a.media == nil {
		return MediaDownloadResult{}, fault.New(ErrorCodeMediaUnsupported, "artifact store is not configured")
	}
	if ef.V != "v2" || ef.Key.Kty != "oct" || ef.Key.Alg != "A256CTR" {
		return MediaDownloadResult{}, fault.New(ErrorCodeMediaUnsupported, "unsupported matrix encrypted media format")
	}
	serverName, mediaID, err := ParseMXCURI(ef.URL)
	if err != nil {
		return MediaDownloadResult{}, err
	}
	if !isAllowedMediaMIME(declaredMIME) {
		return MediaDownloadResult{}, fault.New(ErrorCodeMediaUnsupported, "media mime type is not permitted")
	}
	aesKey, err := decodeBase64Flexible(ef.Key.K)
	if err != nil || len(aesKey) != 32 {
		return MediaDownloadResult{}, fault.New(ErrorCodeMediaIntegrity, "invalid encrypted media key")
	}
	iv, err := decodeBase64Flexible(ef.IV)
	if err != nil || len(iv) != aes.BlockSize {
		return MediaDownloadResult{}, fault.New(ErrorCodeMediaIntegrity, "invalid encrypted media iv")
	}
	expectedHash, err := decodeBase64Flexible(ef.Hashes["sha256"])
	if err != nil || len(expectedHash) != sha256.Size {
		return MediaDownloadResult{}, fault.New(ErrorCodeMediaIntegrity, "invalid encrypted media sha256 hash")
	}
	expectedHashHex := hex.EncodeToString(expectedHash)
	safeFilename := media.SanitizeFilename(filename)

	if existing, found, err := a.store.LookupMedia(ctx, ef.URL, expectedHashHex); err != nil {
		return MediaDownloadResult{}, err
	} else if found {
		return MediaDownloadResult{
			ArtifactRefID: existing.ArtifactRefID,
			Digest:        existing.SHA256Hex,
			SizeBytes:     existing.SizeBytes,
			MIMEType:      existing.MIMEType,
			Filename:      safeFilename,
			Deduplicated:  true,
		}, nil
	}

	stream, contentLen, err := a.client.OpenMediaStream(ctx, token, serverName, mediaID)
	if err != nil {
		return MediaDownloadResult{}, err
	}
	defer func() { _ = stream.Close() }()

	if contentLen > a.cfg.MaxMediaBytes {
		return MediaDownloadResult{}, fault.New(ErrorCodeMediaSizeExceeded, "encrypted media content-length exceeds limit")
	}

	cipherTmp, err := os.CreateTemp(a.mediaTempDir, "matrix-enc-*")
	if err != nil {
		return MediaDownloadResult{}, fault.Wrap(ErrorCodeStorageFailed, "create encrypted media temp file", err)
	}
	defer func() {
		_ = cipherTmp.Close()
		_ = os.Remove(cipherTmp.Name())
	}()

	hasher := sha256.New()
	written, err := io.Copy(io.MultiWriter(cipherTmp, hasher), io.LimitReader(stream, a.cfg.MaxMediaBytes+1))
	if err != nil {
		return MediaDownloadResult{}, fault.Wrap(ErrorCodeTransportFailed, "stream encrypted media failed", err)
	}
	if written > a.cfg.MaxMediaBytes {
		return MediaDownloadResult{}, fault.New(ErrorCodeMediaSizeExceeded, "encrypted media stream exceeds configured bound")
	}
	actualHash := hasher.Sum(nil)
	if subtle.ConstantTimeCompare(actualHash, expectedHash) != 1 {
		return MediaDownloadResult{}, fault.New(ErrorCodeMediaIntegrity, "encrypted media sha256 hash mismatch")
	}
	if _, err := cipherTmp.Seek(0, io.SeekStart); err != nil {
		return MediaDownloadResult{}, fault.Wrap(ErrorCodeStorageFailed, "rewind encrypted media temp file", err)
	}

	plainTmp, err := os.CreateTemp(a.mediaTempDir, "matrix-dec-*")
	if err != nil {
		return MediaDownloadResult{}, fault.Wrap(ErrorCodeStorageFailed, "create decrypted media temp file", err)
	}
	defer func() {
		_ = plainTmp.Close()
		_ = os.Remove(plainTmp.Name())
	}()

	block, err := aes.NewCipher(aesKey)
	if err != nil {
		return MediaDownloadResult{}, fault.Wrap(ErrorCodeMediaIntegrity, "initialize media cipher", err)
	}
	ctrReader := cipher.StreamReader{S: cipher.NewCTR(block, iv), R: cipherTmp}
	plainBytes, err := io.Copy(plainTmp, io.LimitReader(ctrReader, a.cfg.MaxMediaBytes+1))
	if err != nil {
		return MediaDownloadResult{}, fault.Wrap(ErrorCodeMediaIntegrity, "decrypt media stream failed", err)
	}
	if plainBytes > a.cfg.MaxMediaBytes {
		return MediaDownloadResult{}, fault.New(ErrorCodeMediaSizeExceeded, "decrypted media exceeds configured bound")
	}
	if _, err := plainTmp.Seek(0, io.SeekStart); err != nil {
		return MediaDownloadResult{}, fault.Wrap(ErrorCodeStorageFailed, "rewind decrypted media temp file", err)
	}

	var header [512]byte
	n, _ := plainTmp.Read(header[:])
	sniffed := storage.BaseMediaType(http.DetectContentType(header[:n]))
	declaredBase := storage.BaseMediaType(declaredMIME)
	effectiveMIME, ok := resolveSafeMediaMIME(declaredBase, sniffed)
	if !ok {
		return MediaDownloadResult{}, fault.New(ErrorCodeMediaUnsupported, "decrypted media content type is not permitted or mismatches declared type")
	}
	if _, err := plainTmp.Seek(0, io.SeekStart); err != nil {
		return MediaDownloadResult{}, fault.Wrap(ErrorCodeStorageFailed, "rewind decrypted media temp file", err)
	}

	extra, err := json.Marshal(map[string]any{
		"source":    ProviderName,
		"encrypted": true,
	})
	if err != nil {
		return MediaDownloadResult{}, fault.Wrap(ErrorCodeStorageFailed, "encode media artifact metadata", err)
	}
	receipt, err := a.media.Put(ctx, plainTmp, &media.Meta{
		SessionID: sessionID,
		Filename:  safeFilename,
		MediaType: effectiveMIME,
		Extra:     extra,
	})
	if err != nil {
		if fault.HasCode(err, storage.ErrorCodeArtifactQuotaExceeded) {
			return MediaDownloadResult{}, fault.Wrap(ErrorCodeMediaQuotaExceeded, "artifact quota exceeded for matrix media", err)
		}
		return MediaDownloadResult{}, fault.Wrap(ErrorCodeStorageFailed, "store decrypted matrix media artifact", err)
	}

	if err := a.store.RecordMedia(ctx, &MediaDedupeRecord{
		MXCURI:        ef.URL,
		SHA256Hex:     expectedHashHex,
		ArtifactRefID: receipt.RefID,
		SizeBytes:     receipt.SizeBytes,
		MIMEType:      effectiveMIME,
		RecordedAt:    a.now().UTC().Format(time.RFC3339Nano),
	}); err != nil {
		return MediaDownloadResult{}, err
	}

	return MediaDownloadResult{
		ArtifactRefID: receipt.RefID,
		Digest:        receipt.Digest,
		SizeBytes:     receipt.SizeBytes,
		MIMEType:      effectiveMIME,
		Filename:      safeFilename,
	}, nil
}

func resolveSafeMediaMIME(declared, sniffed string) (string, bool) {
	if declared == "audio/ogg" && sniffed == "application/ogg" {
		return "audio/ogg", true
	}
	if !isAllowedMediaMIME(sniffed) {
		return "", false
	}
	if declared != "" && declared != "application/octet-stream" && declared != sniffed {
		return "", false
	}
	return sniffed, true
}

func decodeBase64Flexible(raw string) ([]byte, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, fault.New(ErrorCodeMediaIntegrity, "empty base64 value")
	}
	if b, err := base64.RawURLEncoding.DecodeString(trimmed); err == nil {
		return b, nil
	}
	if b, err := base64.RawStdEncoding.DecodeString(trimmed); err == nil {
		return b, nil
	}
	if b, err := base64.StdEncoding.DecodeString(trimmed); err == nil {
		return b, nil
	}
	return base64.URLEncoding.DecodeString(trimmed)
}
