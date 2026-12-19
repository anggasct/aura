//go:build matrix_native

package matrix

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/channels/kit/media"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/secret/secrettest"
	"github.com/anggasct/aura/internal/platform/storage"
	runtimechannelhost "github.com/anggasct/aura/internal/platform/turn/channelhost"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func mustMarshalJSON(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	return raw
}

func jsonResponse(status int, body any, headers map[string]string) *http.Response {
	raw, err := json.Marshal(body)
	if err != nil {
		panic(err)
	}
	h := make(http.Header)
	h.Set("Content-Type", "application/json")
	for k, v := range headers {
		h.Set(k, v)
	}
	return &http.Response{
		StatusCode: status,
		Header:     h,
		Body:       io.NopCloser(bytes.NewReader(raw)),
	}
}

type recordingSink struct {
	mu       sync.Mutex
	accepted []*runtimeingress.IngressEnvelope
	failNext atomic.Bool
}

func (s *recordingSink) Accept(_ context.Context, env *runtimeingress.IngressEnvelope) (runtimeingress.TurnRef, error) {
	if s.failNext.Swap(false) {
		return runtimeingress.TurnRef{}, errors.New("simulated transient ingress failure")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	copied := *env
	s.accepted = append(s.accepted, &copied)
	return runtimeingress.TurnRef{TurnID: "turn-" + env.ExternalID, SessionID: env.ConversationID}, nil
}

func (s *recordingSink) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.accepted)
}

type memoryMediaStore struct {
	mu         sync.Mutex
	quotaBytes int64
	usedBytes  int64
	putCount   int
}

func (m *memoryMediaStore) Put(_ context.Context, content io.Reader, meta *media.Meta) (media.Receipt, error) {
	data, err := io.ReadAll(content)
	if err != nil {
		return media.Receipt{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.quotaBytes > 0 && m.usedBytes+int64(len(data)) > m.quotaBytes {
		return media.Receipt{}, fault.New(storage.ErrorCodeArtifactQuotaExceeded, "quota exceeded")
	}
	m.usedBytes += int64(len(data))
	m.putCount++
	sum := sha256.Sum256(data)
	return media.Receipt{
		RefID:     "art-matrix-" + meta.Filename,
		Digest:    base64.RawStdEncoding.EncodeToString(sum[:]),
		SizeBytes: int64(len(data)),
	}, nil
}

type memoryEffectRunner struct {
	mu      sync.Mutex
	intents map[string]*effect.Intent
	calls   int
}

func (r *memoryEffectRunner) Execute(ctx context.Context, req *effect.PrepareRequest, provider effect.Provider) (*effect.Intent, error) {
	r.mu.Lock()
	if r.intents == nil {
		r.intents = make(map[string]*effect.Intent)
	}
	if existing, ok := r.intents[req.IdempotencyKey]; ok && existing.State == effect.StateSucceeded {
		r.mu.Unlock()
		return existing, nil
	}
	r.calls++
	r.mu.Unlock()

	out, err := provider.Invoke(ctx, &effect.Invocation{
		IntentID:       "intent-" + req.IdempotencyKey,
		IdempotencyKey: req.IdempotencyKey,
		Provider:       req.Provider,
		Operation:      req.Operation,
		Classification: req.Classification,
		Request:        req.Request,
	})
	if err != nil {
		return nil, err
	}
	intent := &effect.Intent{
		ID:              "intent-" + req.IdempotencyKey,
		IdempotencyKey:  req.IdempotencyKey,
		Provider:        req.Provider,
		Operation:       req.Operation,
		RequestJSON:     req.Request,
		ProviderReceipt: out.Receipt,
		State:           effect.StateSucceeded,
	}
	if out.Ambiguous {
		intent.State = effect.StateUnknown
		r.mu.Lock()
		r.intents[req.IdempotencyKey] = intent
		r.mu.Unlock()
		return intent, runtimechannelhost.ErrDeliveryAmbiguous
	}
	r.mu.Lock()
	r.intents[req.IdempotencyKey] = intent
	r.mu.Unlock()
	return intent, nil
}

type captureLogHandler struct {
	mu      sync.Mutex
	records []string
}

func (h *captureLogHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h *captureLogHandler) Handle(_ context.Context, r slog.Record) error {
	var b strings.Builder
	b.WriteString(r.Message)
	r.Attrs(func(a slog.Attr) bool {
		b.WriteByte(' ')
		b.WriteString(a.Key)
		b.WriteByte('=')
		b.WriteString(a.Value.String())
		return true
	})
	h.mu.Lock()
	h.records = append(h.records, b.String())
	h.mu.Unlock()
	return nil
}

func (h *captureLogHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *captureLogHandler) WithGroup(string) slog.Handler      { return h }

func (h *captureLogHandler) joined() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return strings.Join(h.records, "\n")
}

func encryptTestMedia(t *testing.T, plaintext []byte, mxcURL string) (ciphertext []byte, ef *EncryptedFile) {
	t.Helper()
	key := make([]byte, 32)
	iv := make([]byte, aes.BlockSize)
	_, _ = rand.Read(key)
	_, _ = rand.Read(iv)

	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatalf("aes.NewCipher: %v", err)
	}
	ciphertext = make([]byte, len(plaintext))
	cipher.NewCTR(block, iv).XORKeyStream(ciphertext, plaintext)
	sum := sha256.Sum256(ciphertext)
	ef = &EncryptedFile{
		URL: mxcURL,
		Key: EncryptedFileJWK{
			Kty: "oct",
			Alg: "A256CTR",
			K:   base64.RawURLEncoding.EncodeToString(key),
		},
		IV:     base64.RawStdEncoding.EncodeToString(iv),
		Hashes: map[string]string{"sha256": base64.RawStdEncoding.EncodeToString(sum[:])},
		V:      "v2",
	}
	return ciphertext, ef
}

func newTestGateway(t *testing.T, rt http.RoundTripper, mediaStore MediaStore, effects EffectRunner, logHandler slog.Handler) (*Adapter, *CryptoMachine, time.Time) {
	t.Helper()
	tokenPath := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tokenPath, []byte("syt_super_secret_access_token_value"), 0o600); err != nil {
		t.Fatalf("WriteFile token: %v", err)
	}
	cfg := validEnabledConfig()
	cfg.AccessTokenRef = secrettest.Ref("file://" + tokenPath)
	cfg.SyncTimeout = 1 * 1e9
	cfg.SyncMaxBackoff = 5 * 1e9
	now := time.Date(2026, 8, 1, 12, 0, 0, 0, time.UTC)

	logger := slog.New(slog.DiscardHandler)
	if logHandler != nil {
		logger = slog.New(logHandler)
	}
	adapter, err := New(&Deps{
		Config:    &cfg,
		DataDir:   t.TempDir(),
		Effects:   effects,
		Media:     mediaStore,
		Logger:    logger,
		Transport: rt,
		Now:       func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("matrix.New: %v", err)
	}
	t.Cleanup(func() { _ = adapter.Close() })

	ownerStore, err := OpenStore(t.Context(), filepath.Join(t.TempDir(), "owner.db"), "owner-peer", []byte("owner-peer-store-key-1234567890"))
	if err != nil {
		t.Fatalf("OpenStore owner: %v", err)
	}
	t.Cleanup(func() { _ = ownerStore.Close() })
	ownerCrypto, err := NewCryptoMachine(t.Context(), ownerStore, "@owner:example.org", "OWNER01", now)
	if err != nil {
		t.Fatalf("NewCryptoMachine owner: %v", err)
	}

	botCurve, botEd := adapter.Crypto().IdentityKeys()
	ownerCurve, ownerEd := ownerCrypto.IdentityKeys()
	if _, err := adapter.Store().UpsertObservedDevice(t.Context(), "@owner:example.org", "OWNER01", ownerCurve, ownerEd, now); err != nil {
		t.Fatalf("UpsertObservedDevice owner: %v", err)
	}
	if err := adapter.Store().SetDeviceTrust(t.Context(), "@owner:example.org", "OWNER01", TrustVerified, "m.sas.v1", "test_verified", "local-owner", now); err != nil {
		t.Fatalf("SetDeviceTrust owner: %v", err)
	}
	if _, err := ownerStore.UpsertObservedDevice(t.Context(), "@aura:example.org", "AURA01", botCurve, botEd, now); err != nil {
		t.Fatalf("UpsertObservedDevice bot: %v", err)
	}
	if err := ownerStore.SetDeviceTrust(t.Context(), "@aura:example.org", "AURA01", TrustVerified, "m.sas.v1", "test_verified", "local-owner", now); err != nil {
		t.Fatalf("SetDeviceTrust bot: %v", err)
	}
	return adapter, ownerCrypto, now
}

func TestGatewayStartupRejectsBadVersionAuthAndRedirects(t *testing.T) {
	t.Parallel()
	t.Run("unsupported versions rejected", func(t *testing.T) {
		t.Parallel()
		rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == "/_matrix/client/versions" {
				return jsonResponse(http.StatusOK, VersionsResponse{Versions: []string{"r0.1.0"}}, nil), nil
			}
			return jsonResponse(http.StatusNotFound, nil, nil), nil
		})
		adapter, _, _ := newTestGateway(t, rt, nil, nil, nil)
		err := adapter.Start(t.Context(), &recordingSink{})
		if !fault.HasCode(err, ErrorCodeProtocolUnsupported) {
			t.Fatalf("Start err = %v, want %s", err, ErrorCodeProtocolUnsupported)
		}
	})

	t.Run("cross-origin redirect denied", func(t *testing.T) {
		t.Parallel()
		rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusFound,
				Header:     http.Header{"Location": []string{"https://evil.example.net/_matrix/client/versions"}},
				Body:       io.NopCloser(strings.NewReader("")),
				Request:    r,
			}, nil
		})
		adapter, _, _ := newTestGateway(t, rt, nil, nil, nil)
		err := adapter.Start(t.Context(), &recordingSink{})
		if !fault.HasCode(err, ErrorCodeOriginDenied) {
			t.Fatalf("Start err = %v, want %s", err, ErrorCodeOriginDenied)
		}
	})

	t.Run("whoami empty device id rejected", func(t *testing.T) {
		t.Parallel()
		rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
			switch r.URL.Path {
			case "/_matrix/client/versions":
				return jsonResponse(http.StatusOK, VersionsResponse{Versions: []string{SupportedProtocolVersion}}, nil), nil
			case "/_matrix/client/v3/account/whoami":
				return jsonResponse(http.StatusOK, WhoAmIResponse{UserID: "@aura:example.org", DeviceID: ""}, nil), nil
			default:
				return jsonResponse(http.StatusNotFound, nil, nil), nil
			}
		})
		adapter, _, _ := newTestGateway(t, rt, nil, nil, nil)
		err := adapter.Start(t.Context(), &recordingSink{})
		if !fault.HasCode(err, ErrorCodeAuthFailed) {
			t.Fatalf("Start with empty device id err = %v, want %s", err, ErrorCodeAuthFailed)
		}
	})

	t.Run("whoami identity mismatch rejected", func(t *testing.T) {
		t.Parallel()
		rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
			switch r.URL.Path {
			case "/_matrix/client/versions":
				return jsonResponse(http.StatusOK, VersionsResponse{Versions: []string{SupportedProtocolVersion}}, nil), nil
			case "/_matrix/client/v3/account/whoami":
				return jsonResponse(http.StatusOK, WhoAmIResponse{UserID: "@wrong:example.org", DeviceID: "AURA01"}, nil), nil
			default:
				return jsonResponse(http.StatusNotFound, nil, nil), nil
			}
		})
		adapter, _, _ := newTestGateway(t, rt, nil, nil, nil)
		err := adapter.Start(t.Context(), &recordingSink{})
		if !fault.HasCode(err, ErrorCodeAuthFailed) {
			t.Fatalf("Start err = %v, want %s", err, ErrorCodeAuthFailed)
		}
	})
}

func TestGatewaySyncAllowlistMandatoryE2EECrashReplayAndUndecryptableRecovery(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	mediaHits := atomic.Int32{}
	var syncBatch atomic.Pointer[SyncResponse]

	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if strings.HasPrefix(r.URL.Path, "/_matrix/client/v1/media/download/") {
			mediaHits.Add(1)
			return jsonResponse(http.StatusInternalServerError, nil, nil), nil
		}
		if r.URL.Path == "/_matrix/client/v3/sync" {
			return jsonResponse(http.StatusOK, syncBatch.Load(), nil), nil
		}
		return jsonResponse(http.StatusNotFound, nil, nil), nil
	})
	logs := &captureLogHandler{}
	adapter, ownerCrypto, now := newTestGateway(t, rt, &memoryMediaStore{}, nil, logs)
	sink := &recordingSink{}

	roomID := "!room1:example.org"
	enc1, share, err := ownerCrypto.EncryptRoomEvent(ctx, roomID, eventTypeMessage, map[string]any{
		"msgtype": "m.text",
		"body":    "sensitive-plaintext-body-1",
	}, now)
	if err != nil {
		t.Fatalf("EncryptRoomEvent 1: %v", err)
	}
	enc1Raw := mustMarshalJSON(t, enc1)

	plainUnencryptedRaw := mustMarshalJSON(t, map[string]string{"msgtype": "m.text", "body": "cleartext-attack"})

	syncBatch.Store(&SyncResponse{
		NextBatch: "batch-1",
		Rooms: SyncRooms{
			Join: map[string]JoinedRoomSync{
				"!unallowed:example.org": {
					Timeline: RoomTimeline{Events: []RoomEvent{
						{EventID: "$ev-badroom", Type: eventTypeMessage, Sender: "@owner:example.org", Content: plainUnencryptedRaw},
					}},
				},
				roomID: {
					Timeline: RoomTimeline{Events: []RoomEvent{
						{EventID: "$ev-baduser", Type: eventTypeMessage, Sender: "@stranger:example.org", Content: plainUnencryptedRaw},
						{EventID: "$ev-unencrypted", Type: eventTypeMessage, Sender: "@owner:example.org", Content: plainUnencryptedRaw},
						{EventID: "$ev-early-encrypted", Type: eventTypeEncrypted, Sender: "@owner:example.org", Content: enc1Raw},
					}},
				},
			},
		},
	})
	if err := adapter.SyncOnce(ctx, sink); err != nil {
		t.Fatalf("SyncOnce 1: %v", err)
	}
	if sink.count() != 0 {
		t.Fatalf("sink.count() = %d, want 0 before room key arrives", sink.count())
	}
	if mediaHits.Load() != 0 {
		t.Fatalf("rejected traffic triggered %d media downloads, want 0", mediaHits.Load())
	}

	olmKeyShare, err := ownerCrypto.EncryptToDevice(ctx, "@aura:example.org", "AURA01", eventTypeRoomKey, share, now)
	if err != nil {
		t.Fatalf("EncryptToDevice keyshare: %v", err)
	}
	olmKeyRaw := mustMarshalJSON(t, olmKeyShare)

	enc2, _, err := ownerCrypto.EncryptRoomEvent(ctx, roomID, eventTypeMessage, map[string]any{
		"msgtype": "m.text",
		"body":    "crash-replay-body-2",
	}, now)
	if err != nil {
		t.Fatalf("EncryptRoomEvent 2: %v", err)
	}
	enc2Raw := mustMarshalJSON(t, enc2)

	encEdit, _, err := ownerCrypto.EncryptRoomEvent(ctx, roomID, eventTypeMessage, map[string]any{
		"msgtype": "m.text",
		"body":    "* edited",
		"m.relates_to": map[string]any{
			"rel_type": "m.replace",
			"event_id": "$ev-2",
		},
		"m.new_content": map[string]any{
			"msgtype": "m.text",
			"body":    "edited-body-2",
		},
	}, now)
	if err != nil {
		t.Fatalf("EncryptRoomEvent edit: %v", err)
	}
	encEditRaw := mustMarshalJSON(t, encEdit)

	syncBatch.Store(&SyncResponse{
		NextBatch: "batch-2",
		ToDevice: SyncToDevice{
			Events: []ToDeviceEvent{
				{Type: eventTypeEncrypted, Sender: "@owner:example.org", Content: olmKeyRaw},
			},
		},
	})
	if err := adapter.SyncOnce(ctx, sink); err != nil {
		t.Fatalf("SyncOnce 2 (key share recovery): %v", err)
	}
	if sink.count() != 1 {
		t.Fatalf("sink.count() = %d, want 1 after undecryptable event recovery", sink.count())
	}

	syncBatch.Store(&SyncResponse{
		NextBatch: "batch-3",
		Rooms: SyncRooms{
			Join: map[string]JoinedRoomSync{
				roomID: {
					Timeline: RoomTimeline{Events: []RoomEvent{
						{EventID: "$ev-2", Type: eventTypeEncrypted, Sender: "@owner:example.org", Content: enc2Raw},
						{EventID: "$ev-redact", Type: eventTypeRedaction, Sender: "@owner:example.org", Redacts: "$ev-2"},
						{EventID: "$ev-edit", Type: eventTypeEncrypted, Sender: "@owner:example.org", Content: encEditRaw},
					}},
				},
			},
		},
	})

	sink.failNext.Store(true)
	if err := adapter.SyncOnce(ctx, sink); err == nil {
		t.Fatal("expected SyncOnce to fail on transient ingress error")
	}
	cp, _, err := adapter.Store().LoadCheckpoint(ctx)
	if err != nil {
		t.Fatalf("LoadCheckpoint: %v", err)
	}
	if cp != "batch-2" {
		t.Fatalf("checkpoint = %q after failed batch, want batch-2 (must not advance before durable accept)", cp)
	}

	if err := adapter.SyncOnce(ctx, sink); err != nil {
		t.Fatalf("SyncOnce replay: %v", err)
	}
	cp, _, err = adapter.Store().LoadCheckpoint(ctx)
	if err != nil || cp != "batch-3" {
		t.Fatalf("checkpoint = %q (err=%v), want batch-3", cp, err)
	}
	if err := adapter.SyncOnce(ctx, sink); err != nil {
		t.Fatalf("SyncOnce duplicate batch: %v", err)
	}
	if sink.count() != 2 {
		t.Fatalf("sink.count() = %d, want 2 (recovered ev-early-encrypted + replayed ev-2; m.replace edit, redaction, and duplicates must not create extra turns)", sink.count())
	}

	var telemetryBuf strings.Builder
	telemetryBuf.WriteString(logs.joined())
	for _, f := range adapter.Check(ctx) {
		telemetryBuf.WriteByte('\n')
		telemetryBuf.WriteString(f.Code)
		telemetryBuf.WriteByte(' ')
		telemetryBuf.WriteString(f.Detail)
	}
	allTelemetry := telemetryBuf.String()
	for _, secretOrID := range []string{
		"syt_super_secret_access_token_value",
		"sensitive-plaintext-body-1",
		"crash-replay-body-2",
		"!room1:example.org",
		"@owner:example.org",
		"OWNER01",
		"$ev-2",
	} {
		if strings.Contains(allTelemetry, secretOrID) {
			t.Fatalf("default telemetry/health leaked %q", secretOrID)
		}
	}
}

func TestEncryptedMediaIntegrityBoundsQuotaDedupeAndOrphanCleanup(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	plainImage := append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{0x42}, 128)...)
	mxc := "mxc://matrix.example.org/media123"
	ciphertext, validEF := encryptTestMedia(t, plainImage, mxc)

	var serveBytes atomic.Pointer[[]byte]
	serveBytes.Store(&ciphertext)
	downloadCalls := atomic.Int32{}

	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if strings.HasPrefix(r.URL.Path, "/_matrix/client/v1/media/download/") {
			downloadCalls.Add(1)
			data := *serveBytes.Load()
			return &http.Response{
				StatusCode:    http.StatusOK,
				ContentLength: int64(len(data)),
				Header:        http.Header{"Content-Type": []string{"application/octet-stream"}},
				Body:          io.NopCloser(bytes.NewReader(data)),
			}, nil
		}
		return jsonResponse(http.StatusNotFound, nil, nil), nil
	})
	mediaStore := &memoryMediaStore{quotaBytes: 1024}
	adapter, _, _ := newTestGateway(t, rt, mediaStore, nil, nil)

	assertNoOrphans := func(t *testing.T) {
		t.Helper()
		entries, err := os.ReadDir(adapter.mediaTempDir)
		if err != nil {
			t.Fatalf("ReadDir mediaTempDir: %v", err)
		}
		if len(entries) != 0 {
			t.Fatalf("found %d orphan temp files in mediaTempDir", len(entries))
		}
	}

	res, err := adapter.downloadEncryptedMedia(ctx, "sess-1", "tok", validEF, "image/png", "photo.png")
	if err != nil {
		t.Fatalf("downloadEncryptedMedia valid: %v", err)
	}
	if res.Deduplicated || res.SizeBytes != int64(len(plainImage)) {
		t.Fatalf("unexpected media result: %+v", res)
	}
	assertNoOrphans(t)

	dupRes, err := adapter.downloadEncryptedMedia(ctx, "sess-1", "tok", validEF, "image/png", "photo.png")
	if err != nil {
		t.Fatalf("downloadEncryptedMedia dedupe: %v", err)
	}
	if !dupRes.Deduplicated || downloadCalls.Load() != 1 {
		t.Fatalf("expected dedupe hit without second download: res=%+v calls=%d", dupRes, downloadCalls.Load())
	}

	corrupt := append([]byte(nil), ciphertext...)
	corrupt[0] ^= 0xFF
	serveBytes.Store(&corrupt)
	badHashEF := *validEF
	badHashEF.URL = "mxc://matrix.example.org/media-corrupt"
	if _, err := adapter.downloadEncryptedMedia(ctx, "sess-1", "tok", &badHashEF, "image/png", "bad.png"); !fault.HasCode(err, ErrorCodeMediaIntegrity) {
		t.Fatalf("corrupt media err = %v, want %s", err, ErrorCodeMediaIntegrity)
	}
	assertNoOrphans(t)

	oversized := bytes.Repeat([]byte{0x11}, int(adapter.cfg.MaxMediaBytes+10))
	serveBytes.Store(&oversized)
	bigEF := *validEF
	bigEF.URL = "mxc://matrix.example.org/media-big"
	if _, err := adapter.downloadEncryptedMedia(ctx, "sess-1", "tok", &bigEF, "image/png", "big.png"); !fault.HasCode(err, ErrorCodeMediaSizeExceeded) {
		t.Fatalf("oversized media err = %v, want %s", err, ErrorCodeMediaSizeExceeded)
	}
	assertNoOrphans(t)

	if _, err := adapter.downloadEncryptedMedia(ctx, "sess-1", "tok", validEF, "application/x-executable", "evil.bin"); !fault.HasCode(err, ErrorCodeMediaUnsupported) {
		t.Fatalf("disallowed MIME err = %v, want %s", err, ErrorCodeMediaUnsupported)
	}
	assertNoOrphans(t)

	largePlain := append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{0x33}, 1200)...)
	largeCipher, quotaEF := encryptTestMedia(t, largePlain, "mxc://matrix.example.org/media-quota")
	serveBytes.Store(&largeCipher)
	if _, err := adapter.downloadEncryptedMedia(ctx, "sess-1", "tok", quotaEF, "image/png", "quota.png"); !fault.HasCode(err, ErrorCodeMediaQuotaExceeded) {
		t.Fatalf("quota exceeded err = %v, want %s", err, ErrorCodeMediaQuotaExceeded)
	}
	assertNoOrphans(t)

	mismatchPlain := []byte("plain text pretending to be png")
	mismatchCipher, mismatchEF := encryptTestMedia(t, mismatchPlain, "mxc://matrix.example.org/media-mismatch")
	serveBytes.Store(&mismatchCipher)
	if _, err := adapter.downloadEncryptedMedia(ctx, "sess-1", "tok", mismatchEF, "image/png", "fake.png"); !fault.HasCode(err, ErrorCodeMediaUnsupported) {
		t.Fatalf("mime mismatch err = %v, want %s", err, ErrorCodeMediaUnsupported)
	}
	assertNoOrphans(t)

	untrustedOriginEF := *validEF
	untrustedOriginEF.URL = "mxc://untrusted-federated.example.net/media999"
	if _, err := adapter.downloadEncryptedMedia(ctx, "sess-1", "tok", &untrustedOriginEF, "image/png", "fed.png"); !fault.HasCode(err, ErrorCodeOriginDenied) {
		t.Fatalf("untrusted media origin err = %v, want %s", err, ErrorCodeOriginDenied)
	}
	assertNoOrphans(t)
}

func TestOutboundKeyShareRetryAndNonAmbiguousRateLimit(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	var mu sync.Mutex
	keyShareAttempts := 0
	sendMode := "ok"

	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case strings.HasPrefix(r.URL.Path, "/_matrix/client/v3/sendToDevice/"):
			keyShareAttempts++
			if keyShareAttempts == 1 {
				return jsonResponse(http.StatusServiceUnavailable, map[string]any{"errcode": "M_UNKNOWN"}, nil), nil
			}
			return jsonResponse(http.StatusOK, map[string]any{}, nil), nil
		case strings.HasPrefix(r.URL.Path, "/_matrix/client/v3/rooms/") && strings.Contains(r.URL.Path, "/send/m.room.encrypted/"):
			if sendMode == "ratelimit" {
				return jsonResponse(http.StatusTooManyRequests, matrixAPIError{ErrCode: "M_LIMIT_EXCEEDED", RetryAfterMS: 20}, nil), nil
			}
			return jsonResponse(http.StatusOK, SendEventResponse{EventID: "$evt-after-keyshare"}, nil), nil
		default:
			return jsonResponse(http.StatusNotFound, nil, nil), nil
		}
	})

	runner := &memoryEffectRunner{}
	adapter, _, _ := newTestGateway(t, rt, nil, runner, nil)
	replyRaw := mustMarshalJSON(t, replyContext{RoomID: "!room1:example.org", EventID: "$in-ks"})
	req := &runtimechannelhost.DeliveryRequest{
		EffectID:       "eff-ks-1",
		Channel:        ProviderName,
		ConversationID: "!room1:example.org",
		ReplyContext:   replyRaw,
		IdempotencyKey: "idemp-ks-1",
		Parts:          []runtimechannelhost.OutputPart{{Text: "hello"}},
	}

	if _, err := adapter.Deliver(ctx, req); err == nil {
		t.Fatal("expected first Deliver to fail when key share fails")
	}
	rec, err := adapter.Deliver(ctx, req)
	if err != nil {
		t.Fatalf("retry Deliver after key share failure: %v", err)
	}
	if rec.ExternalID != "$evt-after-keyshare" || keyShareAttempts != 2 {
		t.Fatalf("expected key share retry before send: receipt=%+v keyShareAttempts=%d", rec, keyShareAttempts)
	}

	mu.Lock()
	sendMode = "ratelimit"
	mu.Unlock()
	rlReq := *req
	rlReq.EffectID = "eff-rl-2"
	rlReq.IdempotencyKey = "idemp-rl-2"
	if _, err := adapter.Deliver(ctx, &rlReq); !fault.HasCode(err, ErrorCodeRateLimited) || errors.Is(err, runtimechannelhost.ErrDeliveryAmbiguous) {
		t.Fatalf("HTTP 429 Deliver err = %v, want non-ambiguous %s", err, ErrorCodeRateLimited)
	}
}

func TestOutboundDeliveryDeterministicTxnIDIdempotencyAndReconcile(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	var mu sync.Mutex
	seenTxns := make([]string, 0)
	keyShares := 0
	failSend := false
	sentEventID := "$evt-deterministic-1"

	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case strings.HasPrefix(r.URL.Path, "/_matrix/client/v3/sendToDevice/"):
			keyShares++
			return jsonResponse(http.StatusOK, map[string]any{}, nil), nil
		case strings.HasPrefix(r.URL.Path, "/_matrix/client/v3/rooms/") && strings.Contains(r.URL.Path, "/send/m.room.encrypted/"):
			parts := strings.Split(r.URL.Path, "/")
			txnID, _ := url.PathUnescape(parts[len(parts)-1])
			seenTxns = append(seenTxns, txnID)
			if failSend {
				return jsonResponse(http.StatusServiceUnavailable, map[string]any{"errcode": "M_UNKNOWN", "error": "temp"}, nil), nil
			}
			return jsonResponse(http.StatusOK, SendEventResponse{EventID: sentEventID}, nil), nil
		case strings.HasPrefix(r.URL.Path, "/_matrix/client/v3/rooms/") && strings.HasSuffix(r.URL.Path, "/messages"):
			lastTxn := ""
			if len(seenTxns) > 0 {
				lastTxn = seenTxns[len(seenTxns)-1]
			}
			return jsonResponse(http.StatusOK, RoomMessagesResponse{
				Chunk: []RoomEvent{
					{
						EventID:  "$evt-reconciled-99",
						Type:     eventTypeEncrypted,
						Unsigned: &EventUnsigned{TransactionID: lastTxn},
					},
				},
			}, nil), nil
		default:
			return jsonResponse(http.StatusNotFound, nil, nil), nil
		}
	})

	runner := &memoryEffectRunner{}
	adapter, _, _ := newTestGateway(t, rt, nil, runner, nil)

	replyRaw := mustMarshalJSON(t, replyContext{RoomID: "!room1:example.org", EventID: "$in-1"})
	req := &runtimechannelhost.DeliveryRequest{
		EffectID:       "eff-123",
		Channel:        ProviderName,
		ConversationID: "!room1:example.org",
		ReplyContext:   replyRaw,
		IdempotencyKey: "idemp-eff-123",
		Parts:          []runtimechannelhost.OutputPart{{Text: "Hello **owner** `<script>alert(1)</script>` [link](javascript:alert(1)) [safe](https://example.org)"}},
	}

	r1, err := adapter.Deliver(ctx, req)
	if err != nil {
		t.Fatalf("Deliver 1: %v", err)
	}
	r2, err := adapter.Deliver(ctx, req)
	if err != nil {
		t.Fatalf("Deliver 2 (idempotent): %v", err)
	}
	if r1.ExternalID != sentEventID || r2.ExternalID != sentEventID {
		t.Fatalf("receipts = (%q, %q), want %q", r1.ExternalID, r2.ExternalID, sentEventID)
	}
	if runner.calls != 1 || keyShares != 1 {
		t.Fatalf("expected 1 effect execution and 1 key share, got calls=%d keyShares=%d", runner.calls, keyShares)
	}

	mu.Lock()
	failSend = true
	mu.Unlock()
	ambigReq := *req
	ambigReq.EffectID = "eff-ambig-456"
	ambigReq.IdempotencyKey = "idemp-ambig-456"
	if _, err := adapter.Deliver(ctx, &ambigReq); !errors.Is(err, runtimechannelhost.ErrDeliveryAmbiguous) {
		t.Fatalf("ambiguous Deliver err = %v, want ErrDeliveryAmbiguous", err)
	}

	txnID := DeterministicTxnID("owner", "idemp-ambig-456", 0)
	intent := runner.intents[txnID]
	if intent == nil {
		t.Fatalf("missing recorded ambiguous intent for txnID %s", txnID)
	}
	ev, err := adapter.Reconcile(ctx, intent)
	if err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if !ev.Definitive || !ev.Succeeded {
		t.Fatalf("Reconcile evidence = %+v, want definitive succeeded", ev)
	}
	var rec SendReceipt
	if err := json.Unmarshal(ev.Receipt, &rec); err != nil || rec.EventID != "$evt-reconciled-99" || rec.TxnID != txnID {
		t.Fatalf("reconciled receipt = %+v (err=%v)", rec, err)
	}
}

func TestFormatMessageSanitizesHTMLAndSplitsLongMessages(t *testing.T) {
	t.Parallel()
	msg := FormatMessage("Hi <script>alert(1)</script> **bold** [bad](javascript:alert(1)) [ok](https://aura.example)")
	if strings.Contains(msg.FormattedBody, "<script>") || strings.Contains(msg.FormattedBody, "javascript:") {
		t.Fatalf("unsanitized HTML output: %s", msg.FormattedBody)
	}
	if !strings.Contains(msg.FormattedBody, "<strong>bold</strong>") || !strings.Contains(msg.FormattedBody, `href="https://aura.example"`) {
		t.Fatalf("expected safe formatting in %s", msg.FormattedBody)
	}
	if msg.Format != MatrixHTMLFormat {
		t.Fatalf("Format = %q, want %q", msg.Format, MatrixHTMLFormat)
	}

	longText := strings.Repeat("word ", 1200)
	chunks := SplitMessage(longText)
	if len(chunks) < 2 {
		t.Fatalf("SplitMessage produced %d chunks, want >= 2", len(chunks))
	}
}

func TestGatewayRateLimitBackoffAndGracefulShutdownLock(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	var syncCalls atomic.Int32
	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/_matrix/client/versions":
			return jsonResponse(http.StatusOK, VersionsResponse{Versions: []string{SupportedProtocolVersion}}, nil), nil
		case "/_matrix/client/v3/account/whoami":
			return jsonResponse(http.StatusOK, WhoAmIResponse{UserID: "@aura:example.org", DeviceID: "AURA01"}, nil), nil
		case "/_matrix/client/v3/sync":
			n := syncCalls.Add(1)
			if n == 1 {
				return jsonResponse(http.StatusTooManyRequests, matrixAPIError{ErrCode: "M_LIMIT_EXCEEDED", RetryAfterMS: 10}, nil), nil
			}
			cancel()
			return jsonResponse(http.StatusOK, SyncResponse{NextBatch: "batch-final"}, nil), nil
		default:
			return jsonResponse(http.StatusNotFound, nil, nil), nil
		}
	})
	adapter, _, _ := newTestGateway(t, rt, nil, nil, nil)
	adapter.retryBase = 5 * time.Millisecond

	err := adapter.Start(ctx, &recordingSink{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Start err = %v, want context.Canceled", err)
	}
	if !adapter.Store().IsLocked() {
		t.Fatal("crypto store must be locked after graceful shutdown")
	}
	if h := adapter.Health(t.Context()); h.Status != runtimechannelhost.ChannelDown {
		t.Fatalf("Health after shutdown = %+v, want down", h)
	}
}

func FuzzFormatMessage(f *testing.F) {
	f.Add("hello **world**")
	f.Add("<script>alert(1)</script>")
	f.Add("[x](javascript:alert(1))")
	f.Add("```\ncode\n```")
	f.Fuzz(func(t *testing.T, input string) {
		res := FormatMessage(input)
		if strings.Contains(strings.ToLower(res.FormattedBody), "<script") {
			t.Fatalf("script tag survived sanitization: %q", res.FormattedBody)
		}
		if strings.Contains(strings.ToLower(res.FormattedBody), "javascript:") {
			t.Fatalf("javascript URI survived sanitization: %q", res.FormattedBody)
		}
	})
}
