package appdevice_test

import (
	"context"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/durable"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/relayproto"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func generateTestPhonePushKeys(t *testing.T) (priv *ecdh.PrivateKey, pubB64URL string, auth []byte, authB64URL string) {
	t.Helper()
	var err error
	priv, err = ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate phone p256 key: %v", err)
	}
	auth = make([]byte, relayproto.PushAuthSecretBytes)
	if _, err := rand.Read(auth); err != nil {
		t.Fatalf("generate auth secret: %v", err)
	}
	return priv, base64.RawURLEncoding.EncodeToString(priv.PublicKey().Bytes()), auth, base64.RawURLEncoding.EncodeToString(auth)
}

func TestVAPIDKeyPersistenceAndRFC8292JWT(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	identity, err := appdevice.LoadOrCreateIdentity(dir)
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	k1, err := appdevice.LoadOrCreateVAPIDKey(dir, identity)
	if err != nil {
		t.Fatalf("LoadOrCreateVAPIDKey create: %v", err)
	}
	info, err := os.Stat(filepath.Join(dir, appdevice.VAPIDKeyFileName))
	if err != nil {
		t.Fatalf("stat vapid file: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("vapid key mode = %04o, want 0600", info.Mode().Perm())
	}
	k2, err := appdevice.LoadOrCreateVAPIDKey(dir, identity)
	if err != nil {
		t.Fatalf("LoadOrCreateVAPIDKey reload: %v", err)
	}
	if k1.PublicKeyBase64URL() != k2.PublicKeyBase64URL() {
		t.Fatalf("reloaded vapid key mismatch: %q != %q", k1.PublicKeyBase64URL(), k2.PublicKeyBase64URL())
	}

	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	hdr, err := k1.SignAuthorizationHeader("https://ntfy.example.com/up/abc123", "https://aura.example.com", now)
	if err != nil {
		t.Fatalf("SignAuthorizationHeader: %v", err)
	}
	if !strings.HasPrefix(hdr, "vapid t=") || !strings.Contains(hdr, ", k="+k1.PublicKeyBase64URL()) {
		t.Fatalf("unexpected vapid header: %q", hdr)
	}
	tokPart := strings.TrimPrefix(strings.Split(hdr, ", k=")[0], "vapid t=")
	parts := strings.Split(tokPart, ".")
	if len(parts) != 3 {
		t.Fatalf("jwt parts = %d, want 3", len(parts))
	}
	claimsRaw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatalf("decode claims: %v", err)
	}
	var claims struct {
		Aud string `json:"aud"`
		Exp int64  `json:"exp"`
		Sub string `json:"sub"`
	}
	if err := json.Unmarshal(claimsRaw, &claims); err != nil {
		t.Fatalf("unmarshal claims: %v", err)
	}
	if claims.Aud != "https://ntfy.example.com" || claims.Sub != "https://aura.example.com" || claims.Exp <= now.Unix() {
		t.Fatalf("unexpected vapid claims: %+v", claims)
	}
	sigRaw, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(sigRaw) != 64 {
		t.Fatalf("invalid es256 signature len=%d err=%v", len(sigRaw), err)
	}
	pubBytes := k1.PublicKeyBytes()
	ecPub := &ecdsa.PublicKey{
		Curve: elliptic.P256(),
		X:     new(big.Int).SetBytes(pubBytes[1:33]),
		Y:     new(big.Int).SetBytes(pubBytes[33:65]),
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	rVal := new(big.Int).SetBytes(sigRaw[:32])
	sVal := new(big.Int).SetBytes(sigRaw[32:])
	if !ecdsa.Verify(ecPub, digest[:], rVal, sVal) {
		t.Fatal("vapid ES256 signature failed verification")
	}
}

func TestPushGatewayEncryptedDeliveryAndGatewayAllowedGate(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := openAppDeviceDB(t)
	clk := &stepClock{now: time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)}
	identity, err := appdevice.LoadOrCreateIdentity(t.TempDir())
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	store := appdevice.NewStore(&appdevice.StoreOptions{
		DB:            db,
		Identity:      identity,
		ApprovalCards: durablesqlite.NewApprovalCardStore(db),
		Clock:         clk.Now,
	})
	resolver := durablesqlite.NewApprovalResolverWithOptions(&durablesqlite.ApprovalResolverOptions{
		DB:             db,
		Clock:          clk,
		UnlockVerifier: store,
		SettlementHook: store,
	})
	dev := seedActiveDevice(t, store, resolver, "Pixel 9")
	phonePriv, pubB64, phoneAuth, authB64 := generateTestPhonePushKeys(t)

	if _, err := store.UpsertDevicePush(ctx, &appdevice.UpsertDevicePushRequest{
		DeviceID: dev.ID,
		Provider: appdevice.PushProviderGateway,
		Target:   "gw-handle-v1-test",
		P256DH:   pubB64,
		Auth:     authB64,
	}, nil); err != nil {
		t.Fatalf("UpsertDevicePush: %v", err)
	}

	var storedAuthEnc []byte
	if err := db.QueryRowContext(ctx, `SELECT auth_enc FROM app_device_push WHERE device_id = ?`, dev.ID).Scan(&storedAuthEnc); err != nil {
		t.Fatalf("query auth_enc: %v", err)
	}
	if _, err := store.DecryptPushAuth("other-device-id", storedAuthEnc); err == nil {
		t.Fatal("expected AAD mismatch to fail decrypting auth_enc")
	}

	var gwHits atomic.Int32
	var gotReqMu sync.Mutex
	var gotReq relayproto.PushSendRequest
	gwSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gwHits.Add(1)
		raw, _ := io.ReadAll(r.Body)
		var req relayproto.PushSendRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if err := relayproto.VerifyPushSendSignature(identity.PublicKey(), &req); err != nil {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		gotReqMu.Lock()
		gotReq = req
		gotReqMu.Unlock()
		w.WriteHeader(http.StatusAccepted)
	}))
	defer gwSrv.Close()

	var allowed atomic.Bool
	allowed.Store(false)
	sender := &appdevice.RouterPushSender{
		Gateway: appdevice.NewGatewayPushSender(&appdevice.GatewayPushSenderOptions{
			BaseURL:          func() string { return gwSrv.URL },
			GatewayAllowed:   allowed.Load,
			ServerPrivateKey: identity.PrivateKey(),
			HTTPClient:       gwSrv.Client(),
			Clock:            clk.Now,
		}),
	}
	disp := appdevice.NewPushDispatcher(&appdevice.PushDispatcherOptions{
		DB:     db,
		Store:  store,
		Sender: sender,
		Clock:  clk.Now,
	})

	if err := disp.Notify(ctx, &appdevice.NotifyRequest{
		OwnerID:          principal.OwnerID,
		EventType:        appdevice.PushEventApproval,
		RefID:            "apr-blocked",
		Title:            "Aura needs your OK",
		Text:             "Run a command",
		Priority:         appdevice.PushPriorityUrgent,
		BypassQuietHours: true,
		TTL:              10 * time.Minute,
	}); err != nil {
		t.Fatalf("Notify when gateway disabled: %v", err)
	}
	if err := disp.ProcessOnce(ctx); err != nil {
		t.Fatalf("ProcessOnce disabled: %v", err)
	}
	if gwHits.Load() != 0 {
		t.Fatalf("expected 0 requests when gateway_allowed=false, got %d", gwHits.Load())
	}

	allowed.Store(true)
	if err := disp.Notify(ctx, &appdevice.NotifyRequest{
		OwnerID:          principal.OwnerID,
		EventType:        appdevice.PushEventApproval,
		RefID:            "apr-live",
		Title:            "Aura needs your OK",
		Text:             "Run a command, in Nightly backups",
		Priority:         appdevice.PushPriorityUrgent,
		BypassQuietHours: true,
		TTL:              10 * time.Minute,
	}); err != nil {
		t.Fatalf("Notify when gateway enabled: %v", err)
	}
	if err := disp.ProcessOnce(ctx); err != nil {
		t.Fatalf("ProcessOnce enabled: %v", err)
	}
	if gwHits.Load() != 1 {
		t.Fatalf("gateway hits = %d, want 1", gwHits.Load())
	}

	gotReqMu.Lock()
	bodyB64 := gotReq.Body
	gotReqMu.Unlock()
	if strings.Contains(bodyB64, "Run a command") || strings.Contains(bodyB64, "Nightly backups") {
		t.Fatal("gateway received readable plaintext")
	}
	cipherBytes, err := relayproto.DecodeWebPushGatewayBody(bodyB64)
	if err != nil {
		t.Fatalf("DecodeWebPushGatewayBody: %v", err)
	}
	plain, err := relayproto.DecryptWebPush(phonePriv, phoneAuth, cipherBytes)
	if err != nil {
		t.Fatalf("DecryptWebPush: %v", err)
	}
	var decoded relayproto.PushPayload
	if err := json.Unmarshal(plain, &decoded); err != nil {
		t.Fatalf("unmarshal decrypted payload: %v", err)
	}
	if decoded.Event != appdevice.PushEventApproval || decoded.Ref != "apr-live" || decoded.Title != "Aura needs your OK" || decoded.Text != "Run a command, in Nightly backups" {
		t.Fatalf("unexpected decrypted payload: %+v", decoded)
	}
}

func TestUnifiedPushEncryptedWithVAPIDAndEightQueuedQuestionsPlusResolved(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := openAppDeviceDB(t)
	clk := &stepClock{now: time.Date(2026, 12, 25, 11, 0, 0, 0, time.UTC)}
	identity, err := appdevice.LoadOrCreateIdentity(t.TempDir())
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	vapidKey, err := appdevice.GenerateEphemeralVAPIDKey()
	if err != nil {
		t.Fatalf("GenerateEphemeralVAPIDKey: %v", err)
	}
	store := appdevice.NewStore(&appdevice.StoreOptions{
		DB:            db,
		Identity:      identity,
		ApprovalCards: durablesqlite.NewApprovalCardStore(db),
		Clock:         clk.Now,
	})
	resolver := durablesqlite.NewApprovalResolverWithOptions(&durablesqlite.ApprovalResolverOptions{
		DB:             db,
		Clock:          clk,
		UnlockVerifier: store,
		SettlementHook: store,
	})
	dev := seedActiveDevice(t, store, resolver, "GrapheneOS Phone")
	phonePriv, pubB64, phoneAuth, authB64 := generateTestPhonePushKeys(t)

	var mu sync.Mutex
	var received []relayproto.PushPayload
	var vapidHeaders []string
	var topics []string
	upSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		plain, decErr := relayproto.DecryptWebPush(phonePriv, phoneAuth, body)
		if decErr != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var payload relayproto.PushPayload
		if err := json.Unmarshal(plain, &payload); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		mu.Lock()
		received = append(received, payload)
		vapidHeaders = append(vapidHeaders, r.Header.Get("authorization"))
		topics = append(topics, r.Header.Get("topic"))
		mu.Unlock()
		w.WriteHeader(http.StatusCreated)
	}))
	defer upSrv.Close()

	pubResolver := staticResolver{ip: net.ParseIP("93.184.216.34")}
	endpoint := strings.Replace(upSrv.URL, "127.0.0.1", "up.example.com", 1) + "/topic"
	baseTransport, ok := upSrv.Client().Transport.(*http.Transport)
	if !ok {
		t.Fatal("expected *http.Transport")
	}
	transport := baseTransport.Clone()
	origDial := transport.DialContext
	upAddr := strings.TrimPrefix(upSrv.URL, "https://")
	transport.DialContext = func(dctx context.Context, network, _ string) (net.Conn, error) {
		return origDial(dctx, network, upAddr)
	}
	transport.TLSClientConfig.ServerName = "127.0.0.1"
	httpCli := &http.Client{Transport: transport}

	if _, err := store.UpsertDevicePush(ctx, &appdevice.UpsertDevicePushRequest{
		DeviceID: dev.ID,
		Provider: appdevice.PushProviderUnifiedPush,
		Target:   endpoint,
		P256DH:   pubB64,
		Auth:     authB64,
	}, pubResolver); err != nil {
		t.Fatalf("UpsertDevicePush unifiedpush: %v", err)
	}

	sender := &appdevice.RouterPushSender{
		UnifiedPush: appdevice.NewUnifiedPushSender(&appdevice.UnifiedPushSenderOptions{
			Resolver:   pubResolver,
			HTTPClient: httpCli,
			VAPID:      vapidKey,
			Clock:      clk.Now,
		}),
	}
	disp := appdevice.NewPushDispatcher(&appdevice.PushDispatcherOptions{
		DB:     db,
		Store:  store,
		Sender: sender,
		Clock:  clk.Now,
	})

	for i := range 8 {
		ref := "clar-" + string(rune('a'+i))
		if err := disp.Notify(ctx, &appdevice.NotifyRequest{
			OwnerID:          principal.OwnerID,
			EventType:        appdevice.PushEventClarification,
			RefID:            ref,
			Title:            "Aura has a question",
			Text:             "Question " + ref,
			Priority:         appdevice.PushPriorityUrgent,
			BypassQuietHours: true,
			TTL:              30 * time.Minute,
		}); err != nil {
			t.Fatalf("Notify %s: %v", ref, err)
		}
	}
	if err := disp.ProcessOnce(ctx); err != nil {
		t.Fatalf("ProcessOnce 8 questions: %v", err)
	}
	mu.Lock()
	gotCount := len(received)
	mu.Unlock()
	if gotCount != 8 {
		t.Fatalf("received = %d, want all 8 questions", gotCount)
	}
	for i, hdr := range vapidHeaders {
		if !strings.HasPrefix(hdr, "vapid t=") || !strings.Contains(hdr, vapidKey.PublicKeyBase64URL()) {
			t.Fatalf("request %d missing valid vapid header: %q", i, hdr)
		}
		if topics[i] != "" {
			t.Fatalf("request %d had collapse topic %q, want empty", i, topics[i])
		}
	}

	if err := disp.ResolveByRef(ctx, principal.OwnerID, appdevice.PushEventClarification, "clar-a"); err != nil {
		t.Fatalf("ResolveByRef: %v", err)
	}
	if err := disp.ProcessOnce(ctx); err != nil {
		t.Fatalf("ProcessOnce resolved: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(received) != 9 {
		t.Fatalf("received after resolve = %d, want 9", len(received))
	}
	last := received[8]
	if last.Event != appdevice.PushEventResolved || last.Ref != "clar-a" || last.Title != "" || last.Text != "" {
		t.Fatalf("unexpected resolved payload: %+v", last)
	}
}

func TestPushFallbackDelayCancelAndImmediateWhenZeroPhones(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := openAppDeviceDB(t)
	clk := &stepClock{now: time.Date(2026, 12, 25, 13, 0, 0, 0, time.UTC)}
	identity, err := appdevice.LoadOrCreateIdentity(t.TempDir())
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	store := appdevice.NewStore(&appdevice.StoreOptions{
		DB:            db,
		Identity:      identity,
		ApprovalCards: durablesqlite.NewApprovalCardStore(db),
		Clock:         clk.Now,
	})
	resolver := durablesqlite.NewApprovalResolverWithOptions(&durablesqlite.ApprovalResolverOptions{
		DB:             db,
		Clock:          clk,
		UnlockVerifier: store,
		SettlementHook: store,
	})

	var fbMsgs []*appdevice.FallbackMessage
	fb := fallbackCaptureFunc(func(_ context.Context, msg *appdevice.FallbackMessage) error {
		cp := *msg
		fbMsgs = append(fbMsgs, &cp)
		return nil
	})
	sender := pushSenderFunc(func(_ context.Context, _ *appdevice.Device, _ *appdevice.PushWakeupPayload) error {
		return nil
	})
	disp := appdevice.NewPushDispatcher(&appdevice.PushDispatcherOptions{
		DB:       db,
		Store:    store,
		Sender:   sender,
		Fallback: fb,
		Clock:    clk.Now,
	})

	if err := disp.Notify(ctx, &appdevice.NotifyRequest{
		OwnerID:          principal.OwnerID,
		EventType:        appdevice.PushEventApproval,
		RefID:            "apr-zero-phones",
		Title:            "Aura needs your OK",
		Text:             "Run a command",
		Priority:         appdevice.PushPriorityUrgent,
		BypassQuietHours: true,
	}); err != nil {
		t.Fatalf("Notify with 0 phones: %v", err)
	}
	if len(fbMsgs) != 1 || fbMsgs[0].Title != "Aura needs your OK" || fbMsgs[0].Text != "Run a command" {
		t.Fatalf("expected immediate readable fallback with 0 phones, got %+v", fbMsgs)
	}

	dev := seedActiveDevice(t, store, resolver, "Pixel 9")
	_, pubB64, _, authB64 := generateTestPhonePushKeys(t)
	if _, err := store.UpsertDevicePush(ctx, &appdevice.UpsertDevicePushRequest{
		DeviceID: dev.ID,
		Provider: appdevice.PushProviderGateway,
		Target:   "handle-1",
		P256DH:   pubB64,
		Auth:     authB64,
	}, nil); err != nil {
		t.Fatalf("UpsertDevicePush: %v", err)
	}

	if err := disp.Notify(ctx, &appdevice.NotifyRequest{
		OwnerID:          principal.OwnerID,
		EventType:        appdevice.PushEventClarification,
		RefID:            "clar-timeout",
		Title:            "Aura has a question",
		Text:             "Which branch?",
		Priority:         appdevice.PushPriorityUrgent,
		BypassQuietHours: true,
		TTL:              30 * time.Minute,
	}); err != nil {
		t.Fatalf("Notify clar-timeout: %v", err)
	}
	if err := disp.ProcessOnce(ctx); err != nil {
		t.Fatalf("ProcessOnce send: %v", err)
	}
	if len(fbMsgs) != 1 {
		t.Fatalf("fallback must not fire immediately when phone is registered, got %d", len(fbMsgs))
	}

	clk.Advance(119 * time.Second)
	if err := disp.ProcessOnce(ctx); err != nil {
		t.Fatalf("ProcessOnce 119s: %v", err)
	}
	if len(fbMsgs) != 1 {
		t.Fatalf("fallback fired early at 119s")
	}

	clk.Advance(2 * time.Second)
	if err := disp.ProcessOnce(ctx); err != nil {
		t.Fatalf("ProcessOnce 121s: %v", err)
	}
	if len(fbMsgs) != 2 || fbMsgs[1].Title != "Aura has a question" || fbMsgs[1].Text != "Which branch?" {
		t.Fatalf("expected readable fallback at 2m, got %+v", fbMsgs)
	}

	var storedTitle, storedText string
	if err := db.QueryRowContext(ctx, `SELECT title, text FROM app_push_delivery WHERE ref_id = 'clar-timeout'`).Scan(&storedTitle, &storedText); err != nil {
		t.Fatalf("query delivery text scrub: %v", err)
	}
	if storedTitle != "" || storedText != "" {
		t.Fatalf("expected title/text cleared after fallback_sent, got (%q, %q)", storedTitle, storedText)
	}

	clk.Advance(5 * time.Minute)
	if err := disp.ProcessOnce(ctx); err != nil {
		t.Fatalf("ProcessOnce repeat: %v", err)
	}
	if len(fbMsgs) != 2 {
		t.Fatalf("fallback must fire at most once, got %d", len(fbMsgs))
	}

	if err := disp.Notify(ctx, &appdevice.NotifyRequest{
		OwnerID:          principal.OwnerID,
		EventType:        appdevice.PushEventClarification,
		RefID:            "clar-acked",
		Title:            "Aura has a question",
		Text:             "Ship now?",
		Priority:         appdevice.PushPriorityUrgent,
		BypassQuietHours: true,
		TTL:              30 * time.Minute,
	}); err != nil {
		t.Fatalf("Notify clar-acked: %v", err)
	}
	if err := disp.ProcessOnce(ctx); err != nil {
		t.Fatalf("ProcessOnce send clar-acked: %v", err)
	}
	var ackDeliveryID string
	if err := db.QueryRowContext(ctx, `SELECT id FROM app_push_delivery WHERE ref_id = 'clar-acked'`).Scan(&ackDeliveryID); err != nil {
		t.Fatalf("query ack delivery id: %v", err)
	}
	if _, err := disp.AckDelivery(ctx, dev.ID, ackDeliveryID, true); err != nil {
		t.Fatalf("AckDelivery shown: %v", err)
	}
	clk.Advance(5 * time.Minute)
	if err := disp.ProcessOnce(ctx); err != nil {
		t.Fatalf("ProcessOnce after shown ack: %v", err)
	}
	if len(fbMsgs) != 2 {
		t.Fatalf("shown ack must cancel fallback, got %d", len(fbMsgs))
	}
}

func TestTokenGoneCASPreservesNewerRegistration(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := openAppDeviceDB(t)
	clk := &stepClock{now: time.Date(2026, 12, 25, 14, 0, 0, 0, time.UTC)}
	identity, err := appdevice.LoadOrCreateIdentity(t.TempDir())
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	store := appdevice.NewStore(&appdevice.StoreOptions{
		DB:            db,
		Identity:      identity,
		ApprovalCards: durablesqlite.NewApprovalCardStore(db),
		Clock:         clk.Now,
	})
	resolver := durablesqlite.NewApprovalResolverWithOptions(&durablesqlite.ApprovalResolverOptions{
		DB:             db,
		Clock:          clk,
		UnlockVerifier: store,
		SettlementHook: store,
	})
	dev := seedActiveDevice(t, store, resolver, "Pixel 9")
	_, pub1, _, auth1 := generateTestPhonePushKeys(t)
	_, pub2, _, auth2 := generateTestPhonePushKeys(t)

	if _, err := store.UpsertDevicePush(ctx, &appdevice.UpsertDevicePushRequest{
		DeviceID: dev.ID,
		Provider: appdevice.PushProviderGateway,
		Target:   "old-handle",
		P256DH:   pub1,
		Auth:     auth1,
	}, nil); err != nil {
		t.Fatalf("UpsertDevicePush old: %v", err)
	}

	sender := pushSenderFunc(func(sctx context.Context, _ *appdevice.Device, _ *appdevice.PushWakeupPayload) error {
		clk.Advance(10 * time.Second)
		if _, upErr := store.UpsertDevicePush(sctx, &appdevice.UpsertDevicePushRequest{
			DeviceID: dev.ID,
			Provider: appdevice.PushProviderGateway,
			Target:   "new-handle",
			P256DH:   pub2,
			Auth:     auth2,
		}, nil); upErr != nil {
			t.Errorf("concurrent UpsertDevicePush: %v", upErr)
		}
		return &appdevice.PushSendError{Kind: appdevice.PushErrorUnregistered, StatusCode: 404, Code: "token_gone"}
	})

	disp := appdevice.NewPushDispatcher(&appdevice.PushDispatcherOptions{
		DB:     db,
		Store:  store,
		Sender: sender,
		Clock:  clk.Now,
	})
	if err := disp.Notify(ctx, &appdevice.NotifyRequest{
		OwnerID:          principal.OwnerID,
		EventType:        appdevice.PushEventTurnCompleted,
		RefID:            "turn-cas",
		Title:            "Aura is done",
		Priority:         appdevice.PushPriorityNormal,
		BypassQuietHours: true,
	}); err != nil {
		t.Fatalf("Notify: %v", err)
	}
	if err := disp.ProcessOnce(ctx); err != nil {
		t.Fatalf("ProcessOnce: %v", err)
	}

	after, found, err := store.GetDevice(ctx, dev.ID)
	if err != nil || !found {
		t.Fatalf("GetDevice after CAS: found=%v err=%v", found, err)
	}
	if after.PushTarget != "new-handle" {
		t.Fatalf("newer registration was wrongly deleted, got target=%q", after.PushTarget)
	}
}

func TestMigrationV143PreservesDevicesAndDeliveries(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dbPath := filepath.Join(t.TempDir(), "upgrade.db")
	db, err := dbsqlite.Open(ctx, dbPath, dbsqlite.Options{})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer func() { _ = db.Close() }()

	allSteps, err := dbsqlite.History(
		turnstore.Schema(),
		durablesqlite.Schema(),
		appdevice.Schema(),
	)
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	var pre143 []dbsqlite.Migration
	var v143 []dbsqlite.Migration
	for _, m := range allSteps {
		if m.Version < 143 {
			pre143 = append(pre143, m)
		} else {
			v143 = append(v143, m)
		}
	}
	if err := dbsqlite.Migrate(ctx, db, pre143); err != nil {
		t.Fatalf("migrate pre-143: %v", err)
	}

	nowStr := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC).Format(time.RFC3339Nano)
	expStr := time.Date(2027, 1, 20, 0, 0, 0, 0, time.UTC).Format(time.RFC3339Nano)
	sha64 := strings.Repeat("a", 64)
	if _, err := db.ExecContext(ctx, `
		INSERT INTO app_device (
			id, owner_id, principal_id, principal_class, name, platform, via,
			public_key_alg, public_key_b64, capabilities_json,
			secret_sha256, prev_secret_sha256, prev_secret_expires_at, last_rotate_key,
			credential_version, push_provider, push_target, push_environment,
			paired_at, last_seen_at, idle_expires_at, revoked_at
		) VALUES ('dev123456789', 'owner', 'owner', 'owner', 'Phone', 'android', 'relay',
		          'ed25519', 'cHVi', '["chat","notifications"]',
		          ?, '', '', '', 1, 'unifiedpush', 'https://up.example.com/1', '',
		          ?, ?, ?, '')`, sha64, nowStr, nowStr, expStr); err != nil {
		t.Fatalf("insert legacy device: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO app_web_session (
			session_sha256, device_id, owner_id, csrf_sha256, user_agent_sha256,
			created_at, last_seen_at, idle_expires_at, expires_at, revoked_at,
			session_id, browser_label, client_ip_prefix, login_method
		) VALUES (?, 'dev123456789', 'owner', ?, '', ?, ?, ?, ?, '', 'ws-1', 'Chrome', '127.0.0.1', 'passkey')`,
		sha64, sha64, nowStr, nowStr, expStr, expStr); err != nil {
		t.Fatalf("insert web session: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO app_push_delivery (
			id, device_id, event_type, ref_id, priority, collapse_key,
			state, attempts, not_before, last_error_code, created_at, updated_at
		) VALUES ('push_legacy_1', 'dev123456789', 'approval', 'tok-1', 'urgent', '',
		          'delivered', 1, '', '', ?, ?)`, nowStr, nowStr); err != nil {
		t.Fatalf("insert legacy delivery: %v", err)
	}

	if err := dbsqlite.Migrate(ctx, db, append(pre143, v143...)); err != nil {
		t.Fatalf("migrate v143: %v", err)
	}

	var provider, target, p256dh string
	if err := db.QueryRowContext(ctx, `SELECT provider, target, p256dh FROM app_device_push WHERE device_id = 'dev123456789'`).Scan(&provider, &target, &p256dh); err != nil {
		t.Fatalf("app_device_push backfill missing: %v", err)
	}
	if provider != "unifiedpush" || target != "https://up.example.com/1" || p256dh != "" {
		t.Fatalf("unexpected migrated push row: (%q, %q, %q)", provider, target, p256dh)
	}

	var delState, sentAt string
	if err := db.QueryRowContext(ctx, `SELECT state, sent_at FROM app_push_delivery WHERE id = 'push_legacy_1'`).Scan(&delState, &sentAt); err != nil {
		t.Fatalf("migrated delivery missing: %v", err)
	}
	if delState != appdevice.PushStateSent || sentAt == "" {
		t.Fatalf("expected delivered->sent with sent_at, got (%q, %q)", delState, sentAt)
	}

	var webSessCount int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM app_web_session WHERE device_id = 'dev123456789'`).Scan(&webSessCount); err != nil || webSessCount != 1 {
		t.Fatalf("expected web_session preserved across v142, count=%d err=%v", webSessCount, err)
	}

	var idxCount int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND tbl_name = 'app_push_delivery' AND name IN ('app_push_delivery_pending_idx', 'app_push_delivery_collapse_idx')`).Scan(&idxCount); err != nil || idxCount != 2 {
		t.Fatalf("expected both app_push_delivery indexes preserved, got %d err=%v", idxCount, err)
	}
}

type fallbackCaptureFunc func(ctx context.Context, msg *appdevice.FallbackMessage) error

func (f fallbackCaptureFunc) NotifyOwnerFallback(ctx context.Context, msg *appdevice.FallbackMessage) error {
	return f(ctx, msg)
}

var _ *sql.DB
var _ *durable.ApprovalCard

type mutableQuietHours struct {
	mu      sync.Mutex
	inQuiet bool
	resume  time.Time
}

func (m *mutableQuietHours) Set(inQuiet bool, resume time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.inQuiet = inQuiet
	m.resume = resume
}

func (m *mutableQuietHours) InQuietHours(_ time.Time) (bool, time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.inQuiet, m.resume
}

func TestAckNotShownTriggersFallbackAndTerminalAckNeverRegresses(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := openAppDeviceDB(t)
	clk := &stepClock{now: time.Date(2026, 12, 25, 13, 0, 0, 0, time.UTC)}
	identity, err := appdevice.LoadOrCreateIdentity(t.TempDir())
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	store := appdevice.NewStore(&appdevice.StoreOptions{
		DB:            db,
		Identity:      identity,
		ApprovalCards: durablesqlite.NewApprovalCardStore(db),
		Clock:         clk.Now,
	})
	resolver := durablesqlite.NewApprovalResolverWithOptions(&durablesqlite.ApprovalResolverOptions{
		DB:             db,
		Clock:          clk,
		UnlockVerifier: store,
		SettlementHook: store,
	})
	dev := seedActiveDevice(t, store, resolver, "Pixel")
	_, pubB64, _, authB64 := generateTestPhonePushKeys(t)
	if _, err := store.UpsertDevicePush(ctx, &appdevice.UpsertDevicePushRequest{
		DeviceID: dev.ID,
		Provider: appdevice.PushProviderGateway,
		Target:   "gw-handle-not-shown",
		P256DH:   pubB64,
		Auth:     authB64,
	}, nil); err != nil {
		t.Fatalf("upsert push: %v", err)
	}

	var fbMsgs []*appdevice.FallbackMessage
	fb := fallbackCaptureFunc(func(_ context.Context, msg *appdevice.FallbackMessage) error {
		cp := *msg
		fbMsgs = append(fbMsgs, &cp)
		return nil
	})
	sender := pushSenderFunc(func(_ context.Context, _ *appdevice.Device, _ *appdevice.PushWakeupPayload) error {
		return nil
	})
	disp := appdevice.NewPushDispatcher(&appdevice.PushDispatcherOptions{
		DB:       db,
		Store:    store,
		Sender:   sender,
		Fallback: fb,
		Clock:    clk.Now,
	})

	if err := disp.Notify(ctx, &appdevice.NotifyRequest{
		OwnerID:          principal.OwnerID,
		EventType:        appdevice.PushEventClarification,
		RefID:            "clar-not-shown",
		Title:            "Aura has a question",
		Text:             "Deploy v2 now?",
		Priority:         appdevice.PushPriorityUrgent,
		BypassQuietHours: true,
		TTL:              30 * time.Minute,
	}); err != nil {
		t.Fatalf("Notify clar-not-shown: %v", err)
	}
	if err := disp.ProcessOnce(ctx); err != nil {
		t.Fatalf("ProcessOnce: %v", err)
	}
	var deliveryID string
	if err := db.QueryRowContext(ctx, `SELECT id FROM app_push_delivery WHERE ref_id = 'clar-not-shown'`).Scan(&deliveryID); err != nil {
		t.Fatalf("query delivery id: %v", err)
	}

	if _, err := disp.AckDelivery(ctx, dev.ID, deliveryID, false); err != nil {
		t.Fatalf("AckDelivery not_shown: %v", err)
	}
	if len(fbMsgs) != 1 || fbMsgs[0].Title != "Aura has a question" || fbMsgs[0].Text != "Deploy v2 now?" {
		t.Fatalf("expected immediate messenger fallback on not_shown ack, got %+v", fbMsgs)
	}
	var state, title, text string
	if err := db.QueryRowContext(ctx, `SELECT state, title, text FROM app_push_delivery WHERE id = ?`, deliveryID).Scan(&state, &title, &text); err != nil {
		t.Fatalf("query state: %v", err)
	}
	if state != appdevice.PushStateFallbackSent || title != "" || text != "" {
		t.Fatalf("expected state=fallback_sent with scrubbed content, got state=%q title=%q text=%q", state, title, text)
	}

	if _, err := disp.AckDelivery(ctx, dev.ID, deliveryID, false); err != nil {
		t.Fatalf("duplicate AckDelivery not_shown: %v", err)
	}
	if _, err := disp.AckDelivery(ctx, dev.ID, deliveryID, true); err != nil {
		t.Fatalf("late AckDelivery shown on fallback_sent: %v", err)
	}
	if len(fbMsgs) != 1 {
		t.Fatalf("late acks must not duplicate fallback, got %d", len(fbMsgs))
	}
	if err := db.QueryRowContext(ctx, `SELECT state FROM app_push_delivery WHERE id = ?`, deliveryID).Scan(&state); err != nil {
		t.Fatalf("query state after late ack: %v", err)
	}
	if state != appdevice.PushStateFallbackSent {
		t.Fatalf("terminal state must not regress on late ack, got %q", state)
	}
}

func TestTwoPhoneShownAckPreservesPendingSiblingTitleAndSkipsFallbackAfter(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := openAppDeviceDB(t)
	clk := &stepClock{now: time.Date(2026, 12, 25, 13, 0, 0, 0, time.UTC)}
	identity, err := appdevice.LoadOrCreateIdentity(t.TempDir())
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	store := appdevice.NewStore(&appdevice.StoreOptions{
		DB:            db,
		Identity:      identity,
		ApprovalCards: durablesqlite.NewApprovalCardStore(db),
		Clock:         clk.Now,
	})
	resolver := durablesqlite.NewApprovalResolverWithOptions(&durablesqlite.ApprovalResolverOptions{
		DB:             db,
		Clock:          clk,
		UnlockVerifier: store,
		SettlementHook: store,
	})
	priv, pubB64, authSecret, authB64 := generateTestPhonePushKeys(t)
	phoneA := seedActiveDevice(t, store, resolver, "Phone A")
	if _, err := store.UpsertDevicePush(ctx, &appdevice.UpsertDevicePushRequest{
		DeviceID: phoneA.ID,
		Provider: appdevice.PushProviderGateway,
		Target:   "handle-a",
		P256DH:   pubB64,
		Auth:     authB64,
	}, nil); err != nil {
		t.Fatalf("upsert Phone A: %v", err)
	}
	phoneB := seedActiveDevice(t, store, resolver, "Phone B")
	if _, err := store.UpsertDevicePush(ctx, &appdevice.UpsertDevicePushRequest{
		DeviceID: phoneB.ID,
		Provider: appdevice.PushProviderGateway,
		Target:   "handle-b",
		P256DH:   pubB64,
		Auth:     authB64,
	}, nil); err != nil {
		t.Fatalf("upsert Phone B: %v", err)
	}

	var mu sync.Mutex
	failPhoneBOnce := true
	decryptedByDevice := map[string]*relayproto.PushPayload{}
	sender := pushSenderFunc(func(_ context.Context, dev *appdevice.Device, payload *appdevice.PushWakeupPayload) error {
		mu.Lock()
		defer mu.Unlock()
		if dev.ID == phoneB.ID && failPhoneBOnce {
			failPhoneBOnce = false
			return &appdevice.PushSendError{Kind: appdevice.PushErrorTransient, Code: "temp_503", Message: "retry"}
		}
		plain, err := relayproto.DecryptWebPush(priv, authSecret, payload.Ciphertext)
		if err != nil {
			return err
		}
		var dec relayproto.PushPayload
		if err := json.Unmarshal(plain, &dec); err != nil {
			return err
		}
		decryptedByDevice[dev.ID] = &dec
		return nil
	})
	disp := appdevice.NewPushDispatcher(&appdevice.PushDispatcherOptions{
		DB:     db,
		Store:  store,
		Sender: sender,
		Clock:  clk.Now,
	})

	if err := disp.Notify(ctx, &appdevice.NotifyRequest{
		OwnerID:          principal.OwnerID,
		EventType:        appdevice.PushEventClarification,
		RefID:            "clar-two-phones",
		Title:            "Aura has a question",
		Text:             "Keep legacy backups?",
		Priority:         appdevice.PushPriorityUrgent,
		BypassQuietHours: true,
		TTL:              30 * time.Minute,
	}); err != nil {
		t.Fatalf("Notify: %v", err)
	}
	if err := disp.ProcessOnce(ctx); err != nil {
		t.Fatalf("ProcessOnce 1: %v", err)
	}

	var idA, idB string
	if err := db.QueryRowContext(ctx, `SELECT id FROM app_push_delivery WHERE ref_id = 'clar-two-phones' AND device_id = ?`, phoneA.ID).Scan(&idA); err != nil {
		t.Fatalf("query idA: %v", err)
	}
	if err := db.QueryRowContext(ctx, `SELECT id FROM app_push_delivery WHERE ref_id = 'clar-two-phones' AND device_id = ?`, phoneB.ID).Scan(&idB); err != nil {
		t.Fatalf("query idB: %v", err)
	}
	if _, err := disp.AckDelivery(ctx, phoneA.ID, idA, true); err != nil {
		t.Fatalf("AckDelivery phoneA: %v", err)
	}

	var pendingTitleB, pendingTextB string
	if err := db.QueryRowContext(ctx, `SELECT title, text FROM app_push_delivery WHERE id = ?`, idB).Scan(&pendingTitleB, &pendingTextB); err != nil {
		t.Fatalf("query pending B: %v", err)
	}
	if pendingTitleB != "Aura has a question" || pendingTextB != "Keep legacy backups?" {
		t.Fatalf("pending sibling on Phone B must preserve title/text, got (%q, %q)", pendingTitleB, pendingTextB)
	}

	clk.Advance(20 * time.Second)
	if err := disp.ProcessOnce(ctx); err != nil {
		t.Fatalf("ProcessOnce 2: %v", err)
	}
	decB := decryptedByDevice[phoneB.ID]
	if decB == nil || decB.Title != "Aura has a question" || decB.Text != "Keep legacy backups?" {
		t.Fatalf("Phone B dispatch lost title/text: %+v", decB)
	}
	var fbAfterB, titleB, textB string
	if err := db.QueryRowContext(ctx, `SELECT fallback_after, title, text FROM app_push_delivery WHERE id = ?`, idB).Scan(&fbAfterB, &titleB, &textB); err != nil {
		t.Fatalf("query sent B: %v", err)
	}
	if fbAfterB != "" || titleB != "" || textB != "" {
		t.Fatalf("Phone B sent after sibling shown must skip fallback_after and scrub content, got fb=%q title=%q text=%q", fbAfterB, titleB, textB)
	}
}

func TestExtendQuietHoursLiveKeepsHeldRowsHeldUntilNewResume(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := openAppDeviceDB(t)
	start := time.Date(2026, 12, 25, 5, 0, 0, 0, time.UTC)
	clk := &stepClock{now: start}
	identity, err := appdevice.LoadOrCreateIdentity(t.TempDir())
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	store := appdevice.NewStore(&appdevice.StoreOptions{
		DB:            db,
		Identity:      identity,
		ApprovalCards: durablesqlite.NewApprovalCardStore(db),
		Clock:         clk.Now,
	})
	resolver := durablesqlite.NewApprovalResolverWithOptions(&durablesqlite.ApprovalResolverOptions{
		DB:             db,
		Clock:          clk,
		UnlockVerifier: store,
		SettlementHook: store,
	})
	dev := seedActiveDevice(t, store, resolver, "Pixel")
	_, pubB64, _, authB64 := generateTestPhonePushKeys(t)
	if _, err := store.UpsertDevicePush(ctx, &appdevice.UpsertDevicePushRequest{
		DeviceID:         dev.ID,
		Provider:         appdevice.PushProviderGateway,
		Target:           "gw-quiet-extend",
		P256DH:           pubB64,
		Auth:             authB64,
		NotificationTier: appdevice.NotificationTierAllFinished,
	}, nil); err != nil {
		t.Fatalf("upsert push: %v", err)
	}

	quiet := &mutableQuietHours{}
	quiet.Set(true, time.Date(2026, 12, 25, 6, 0, 0, 0, time.UTC))
	var sentCount int
	sender := pushSenderFunc(func(_ context.Context, _ *appdevice.Device, _ *appdevice.PushWakeupPayload) error {
		sentCount++
		return nil
	})
	disp := appdevice.NewPushDispatcher(&appdevice.PushDispatcherOptions{
		DB:         db,
		Store:      store,
		Sender:     sender,
		QuietHours: quiet,
		Clock:      clk.Now,
	})

	if err := disp.Notify(ctx, &appdevice.NotifyRequest{
		OwnerID:   principal.OwnerID,
		EventType: appdevice.PushEventTurnCompleted,
		RefID:     "job-quiet-extend",
		Title:     "Done: Nightly build",
		Text:      "All checks passed.",
		Priority:  appdevice.PushPriorityNormal,
		TTL:       24 * time.Hour,
	}); err != nil {
		t.Fatalf("Notify: %v", err)
	}

	quiet.Set(true, time.Date(2026, 12, 25, 8, 0, 0, 0, time.UTC))
	clk.Advance(61 * time.Minute)
	if err := disp.ProcessOnce(ctx); err != nil {
		t.Fatalf("ProcessOnce at 06:01: %v", err)
	}
	if sentCount != 0 {
		t.Fatalf("extended quiet hours must keep held row held past 06:01, got sent=%d", sentCount)
	}
	var state, notBefore string
	if err := db.QueryRowContext(ctx, `SELECT state, not_before FROM app_push_delivery WHERE ref_id = 'job-quiet-extend'`).Scan(&state, &notBefore); err != nil {
		t.Fatalf("query held row: %v", err)
	}
	parsedNotBefore, parseErr := time.Parse(time.RFC3339Nano, notBefore)
	if state != appdevice.PushStateHeld || parseErr != nil || !parsedNotBefore.Equal(time.Date(2026, 12, 25, 8, 0, 0, 0, time.UTC)) {
		t.Fatalf("expected held with updated not_before=08:00, got state=%q not_before=%q err=%v", state, notBefore, parseErr)
	}

	quiet.Set(false, time.Time{})
	clk.Advance(119 * time.Minute)
	if err := disp.ProcessOnce(ctx); err != nil {
		t.Fatalf("ProcessOnce at 08:00: %v", err)
	}
	if sentCount != 1 {
		t.Fatalf("expected held row delivered at 08:00, got sent=%d", sentCount)
	}
}

func TestExcludeDeviceBeforeFallbackCountAndIdempotentResolveByRef(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := openAppDeviceDB(t)
	clk := &stepClock{now: time.Date(2026, 12, 25, 14, 0, 0, 0, time.UTC)}
	identity, err := appdevice.LoadOrCreateIdentity(t.TempDir())
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	store := appdevice.NewStore(&appdevice.StoreOptions{
		DB:            db,
		Identity:      identity,
		ApprovalCards: durablesqlite.NewApprovalCardStore(db),
		Clock:         clk.Now,
	})
	resolver := durablesqlite.NewApprovalResolverWithOptions(&durablesqlite.ApprovalResolverOptions{
		DB:             db,
		Clock:          clk,
		UnlockVerifier: store,
		SettlementHook: store,
	})
	dev := seedActiveDevice(t, store, resolver, "Only Phone")
	_, pubB64, _, authB64 := generateTestPhonePushKeys(t)
	if _, err := store.UpsertDevicePush(ctx, &appdevice.UpsertDevicePushRequest{
		DeviceID: dev.ID,
		Provider: appdevice.PushProviderGateway,
		Target:   "gw-only-phone",
		P256DH:   pubB64,
		Auth:     authB64,
	}, nil); err != nil {
		t.Fatalf("upsert push: %v", err)
	}

	var fbMsgs []*appdevice.FallbackMessage
	fb := fallbackCaptureFunc(func(_ context.Context, msg *appdevice.FallbackMessage) error {
		cp := *msg
		fbMsgs = append(fbMsgs, &cp)
		return nil
	})
	sender := pushSenderFunc(func(_ context.Context, _ *appdevice.Device, _ *appdevice.PushWakeupPayload) error {
		return nil
	})
	disp := appdevice.NewPushDispatcher(&appdevice.PushDispatcherOptions{
		DB:       db,
		Store:    store,
		Sender:   sender,
		Fallback: fb,
		Clock:    clk.Now,
	})

	if err := disp.Notify(ctx, &appdevice.NotifyRequest{
		OwnerID:          principal.OwnerID,
		EventType:        appdevice.PushEventApproval,
		RefID:            "grant-only-phone",
		Title:            "Aura needs your OK",
		Text:             "New ability for a device",
		Priority:         appdevice.PushPriorityNormal,
		ExcludeDeviceID:  dev.ID,
		BypassQuietHours: true,
		TTL:              15 * time.Minute,
	}); err != nil {
		t.Fatalf("Notify excluded single phone: %v", err)
	}
	if len(fbMsgs) != 1 || fbMsgs[0].RefID != "grant-only-phone" {
		t.Fatalf("excluding the only push phone must trigger immediate messenger fallback, got %+v", fbMsgs)
	}

	if err := disp.Notify(ctx, &appdevice.NotifyRequest{
		OwnerID:          principal.OwnerID,
		EventType:        appdevice.PushEventClarification,
		RefID:            "clar-idempotent-resolve",
		Title:            "Aura has a question",
		Text:             "Proceed?",
		Priority:         appdevice.PushPriorityUrgent,
		BypassQuietHours: true,
		TTL:              15 * time.Minute,
	}); err != nil {
		t.Fatalf("Notify clar-idempotent-resolve: %v", err)
	}
	if err := disp.ProcessOnce(ctx); err != nil {
		t.Fatalf("ProcessOnce: %v", err)
	}
	if err := disp.ResolveByRef(ctx, principal.OwnerID, appdevice.PushEventClarification, "clar-idempotent-resolve"); err != nil {
		t.Fatalf("ResolveByRef 1: %v", err)
	}
	if err := disp.ResolveByRef(ctx, principal.OwnerID, appdevice.PushEventClarification, "clar-idempotent-resolve"); err != nil {
		t.Fatalf("ResolveByRef 2: %v", err)
	}
	var resolvedCount int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM app_push_delivery WHERE event_type = 'resolved' AND ref_id = 'clar-idempotent-resolve'`).Scan(&resolvedCount); err != nil {
		t.Fatalf("count resolved rows: %v", err)
	}
	if resolvedCount != 1 {
		t.Fatalf("ResolveByRef must be idempotent, got %d resolved rows", resolvedCount)
	}
}
