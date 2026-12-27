package appdevice_test

import (
	"context"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/durable"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/egress"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/relayproto"
)

type staticResolver struct {
	ip net.IP
}

func (r staticResolver) LookupIP(_ context.Context, _ string) ([]net.IP, error) {
	return []net.IP{r.ip}, nil
}

type stubQuietHours struct {
	quiet    bool
	resumeAt time.Time
}

func (q stubQuietHours) InQuietHours(_ time.Time) (bool, time.Time) {
	return q.quiet, q.resumeAt
}

type recordingFallback struct {
	mu     sync.Mutex
	events []string
}

func (f *recordingFallback) NotifyOwnerFallback(_ context.Context, msg *appdevice.FallbackMessage) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if msg != nil {
		f.events = append(f.events, msg.EventType+":"+msg.RefID+":"+msg.Priority)
	}
	return nil
}

func seedActiveDevice(t *testing.T, store *appdevice.Store, resolver *durablesqlite.ApprovalResolver, name string) *appdevice.Device {
	t.Helper()
	ctx := t.Context()
	code, _, err := store.CreatePairingCode(ctx, principal.OwnerID, "cli:owner")
	if err != nil {
		t.Fatalf("CreatePairingCode: %v", err)
	}
	edPub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	red, err := store.RedeemPairingCode(ctx, &appdevice.RedeemPairingRequest{
		SetupCode:             code,
		DeviceName:            name,
		Platform:              appdevice.PlatformIOS,
		PublicKeyAlg:          appdevice.KeyAlgEd25519,
		PublicKeyB64:          base64.StdEncoding.EncodeToString(edPub),
		RequestedCapabilities: []string{appdevice.CapabilityChat, appdevice.CapabilityNotifications},
	})
	if err != nil {
		t.Fatalf("RedeemPairingCode: %v", err)
	}
	if _, err := resolver.Resolve(ctx, &durable.ResolveApprovalCardRequest{
		TokenID:         red.ApprovalCard.TokenID,
		Action:          durable.ApprovalActionApprove,
		Channel:         durable.ApprovalChannelDiscord,
		Actor:           principal.OwnerID,
		ArgumentsDigest: red.ApprovalCard.ArgumentsDigest,
		CheckDigest:     true,
	}); err != nil {
		t.Fatalf("Resolve pairing: %v", err)
	}
	claimed, err := store.ClaimPairingStatus(ctx, red.Request.ID, red.PollToken)
	if err != nil {
		t.Fatalf("ClaimPairingStatus: %v", err)
	}
	dev, _, err := store.GetDevice(ctx, claimed.DeviceID)
	if err != nil {
		t.Fatalf("GetDevice: %v", err)
	}
	return dev
}

func TestPushSenders_APNsFCMUnifiedPushContentFreeAndHardened(t *testing.T) {
	ctx := t.Context()
	const secretCanary = "TOP_SECRET_PROMPT_AND_TOOL_ARGS_CANARY_999"

	var apnsBody string
	var apnsAuth string
	apnsSrv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apnsAuth = r.Header.Get("authorization")
		raw, _ := io.ReadAll(r.Body)
		apnsBody = string(raw)
		w.WriteHeader(http.StatusOK)
	}))
	apnsSrv.EnableHTTP2 = true
	apnsSrv.StartTLS()
	defer apnsSrv.Close()

	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("ecdsa.GenerateKey: %v", err)
	}
	ecPKCS8, err := x509.MarshalPKCS8PrivateKey(ecKey)
	if err != nil {
		t.Fatalf("MarshalPKCS8PrivateKey: %v", err)
	}
	ecPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: ecPKCS8}))

	apnsSender := appdevice.NewAPNsSender(&appdevice.APNsSenderOptions{
		KeyID:         "KEY1234567",
		TeamID:        "TEAM123456",
		BundleID:      "com.aura.app",
		PrivateKeyPEM: func() (string, error) { return ecPEM, nil },
		ProdBaseURL:   apnsSrv.URL,
		HTTPClient:    apnsSrv.Client(),
	})
	payload := &appdevice.PushWakeupPayload{
		V:           1,
		EventType:   appdevice.PushEventApproval,
		RefID:       "tok-123",
		Priority:    appdevice.PushPriorityUrgent,
		CollapseKey: "approval:tok-123",
		SentAt:      "2026-12-09T04:00:00Z",
	}
	if err := apnsSender.Send(ctx, &appdevice.Device{
		ID:              "dev123456789",
		PushProvider:    appdevice.PushProviderAPNs,
		PushTarget:      "apns-device-token",
		PushEnvironment: appdevice.PushEnvProduction,
	}, payload); err != nil {
		t.Fatalf("APNs Send: %v", err)
	}
	if !strings.HasPrefix(apnsAuth, "bearer ") || strings.Count(apnsAuth, ".") != 2 {
		t.Fatalf("unexpected APNs JWT auth header: %q", apnsAuth)
	}
	if strings.Contains(apnsBody, secretCanary) || !strings.Contains(apnsBody, `"ref_id":"tok-123"`) {
		t.Fatalf("unexpected APNs payload: %s", apnsBody)
	}

	var fcmBody string
	var oauthCalls int
	fcmSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			oauthCalls++
			w.Header().Set("content-type", "application/json")
			_, _ = w.Write([]byte(`{"access_token":"ya29.test-token","expires_in":3600}`))
		default:
			raw, _ := io.ReadAll(r.Body)
			fcmBody = string(raw)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"name":"projects/p/messages/1"}`))
		}
	}))
	defer fcmSrv.Close()

	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa.GenerateKey: %v", err)
	}
	rsaPKCS8, err := x509.MarshalPKCS8PrivateKey(rsaKey)
	if err != nil {
		t.Fatalf("MarshalPKCS8PrivateKey rsa: %v", err)
	}
	rsaPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: rsaPKCS8}))
	saJSON, err := json.Marshal(map[string]string{
		"client_email": "push@example.iam.gserviceaccount.com",
		"private_key":  rsaPEM,
		"token_uri":    fcmSrv.URL + "/token",
	})
	if err != nil {
		t.Fatalf("json.Marshal saJSON: %v", err)
	}
	fcmSender := appdevice.NewFCMSender(&appdevice.FCMSenderOptions{
		ProjectID:          "aura-proj",
		ServiceAccountJSON: func() (string, error) { return string(saJSON), nil },
		BaseURL:            fcmSrv.URL,
		TokenURI:           fcmSrv.URL + "/token",
		HTTPClient:         fcmSrv.Client(),
	})
	uaPriv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate p256 key: %v", err)
	}
	uaAuth := make([]byte, relayproto.PushAuthSecretBytes)
	if _, err := rand.Read(uaAuth); err != nil {
		t.Fatalf("generate auth secret: %v", err)
	}
	ciphertext, err := relayproto.EncryptWebPush(uaPriv.PublicKey().Bytes(), uaAuth, []byte(`{"v":1,"delivery_id":"del_1","event":"approval","ref":"tok-123","title":"Aura needs your OK","text":"Run a command","sent_at":"2026-12-09T04:00:00Z"}`))
	if err != nil {
		t.Fatalf("EncryptWebPush: %v", err)
	}
	encPayload := *payload
	encPayload.Ciphertext = ciphertext

	if err := fcmSender.Send(ctx, &appdevice.Device{
		ID:           "dev123456789",
		PushProvider: appdevice.PushProviderFCM,
		PushTarget:   "fcm-token",
	}, payload); err == nil {
		t.Fatal("expected unencrypted FCM send to be rejected")
	}

	for range 2 {
		if err := fcmSender.Send(ctx, &appdevice.Device{
			ID:           "dev123456789",
			PushProvider: appdevice.PushProviderFCM,
			PushTarget:   "fcm-token",
		}, &encPayload); err != nil {
			t.Fatalf("FCM Send: %v", err)
		}
	}
	if oauthCalls != 1 {
		t.Fatalf("expected cached FCM OAuth2 token, got %d token exchanges", oauthCalls)
	}
	if strings.Contains(fcmBody, secretCanary) || strings.Contains(fcmBody, "tok-123") || !strings.Contains(fcmBody, `"e":`) {
		t.Fatalf("unexpected FCM payload: %s", fcmBody)
	}

	redirectSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://example.com/other", http.StatusFound)
	}))
	defer redirectSrv.Close()
	upSenderLoopback := appdevice.NewUnifiedPushSender(&appdevice.UnifiedPushSenderOptions{
		Resolver:   staticResolver{ip: net.ParseIP("127.0.0.1")},
		HTTPClient: redirectSrv.Client(),
	})
	if err := upSenderLoopback.Send(ctx, &appdevice.Device{
		PushProvider: appdevice.PushProviderUnifiedPush,
		PushTarget:   "https://push.local/up123",
	}, &encPayload); err == nil {
		t.Fatal("expected UnifiedPush to reject loopback IP via egress.Validate")
	}
	upSenderRedirect := appdevice.NewUnifiedPushSender(&appdevice.UnifiedPushSenderOptions{
		Resolver:   staticResolver{ip: net.ParseIP("93.184.216.34")},
		HTTPClient: redirectSrv.Client(),
	})
	if err := upSenderRedirect.Send(ctx, &appdevice.Device{
		PushProvider: appdevice.PushProviderUnifiedPush,
		PushTarget:   redirectSrv.URL + "/up123",
	}, payload); err == nil {
		t.Fatal("expected UnifiedPush to reject unencrypted payload")
	}
	if err := upSenderRedirect.Send(ctx, &appdevice.Device{
		PushProvider: appdevice.PushProviderUnifiedPush,
		PushTarget:   redirectSrv.URL + "/up123",
	}, &encPayload); err == nil {
		t.Fatal("expected UnifiedPush to reject redirect")
	}
}

func TestPushDispatcher_QuietHoursSupersedeUnregisteredAndFallback(t *testing.T) {
	ctx := t.Context()
	db := openAppDeviceDB(t)
	identity, err := appdevice.LoadOrCreateIdentity(t.TempDir())
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	clk := &stepClock{now: time.Date(2026, 12, 9, 23, 0, 0, 0, time.UTC)}
	approvalStore := durablesqlite.NewApprovalCardStore(db)
	store := appdevice.NewStore(&appdevice.StoreOptions{
		DB:            db,
		Identity:      identity,
		ApprovalCards: approvalStore,
		Clock:         clk.Now,
	})
	resolver := durablesqlite.NewApprovalResolverWithOptions(&durablesqlite.ApprovalResolverOptions{
		DB:             db,
		Clock:          clk,
		UnlockVerifier: store,
		SettlementHook: store,
	})

	dev := seedActiveDevice(t, store, resolver, "Pixel 9")
	uaPriv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate p256 key: %v", err)
	}
	uaAuth := make([]byte, relayproto.PushAuthSecretBytes)
	if _, err := rand.Read(uaAuth); err != nil {
		t.Fatalf("generate auth secret: %v", err)
	}
	pubB64 := base64.RawURLEncoding.EncodeToString(uaPriv.PublicKey().Bytes())
	authB64 := base64.RawURLEncoding.EncodeToString(uaAuth)

	if _, err := store.UpdateDevicePush(ctx, dev.ID, appdevice.PushProviderUnifiedPush, "https://push.example.com/topic1", "", staticResolver{ip: net.ParseIP("93.184.216.34")}); err == nil {
		t.Fatal("expected key-less UnifiedPush registration to be rejected")
	}
	if _, err := store.UpdateDevicePush(ctx, dev.ID, appdevice.PushProviderFCM, "fcm-tok-1", "", nil); err == nil {
		t.Fatal("expected key-less FCM registration to be rejected")
	}
	if _, err := store.UpsertDevicePush(ctx, &appdevice.UpsertDevicePushRequest{
		DeviceID: dev.ID,
		Provider: appdevice.PushProviderUnifiedPush,
		Target:   "https://push.example.com/topic1",
		P256DH:   pubB64,
		Auth:     authB64,
	}, staticResolver{ip: net.ParseIP("93.184.216.34")}); err != nil {
		t.Fatalf("UpsertDevicePush: %v", err)
	}
	if _, err := store.UpdateDeviceNotificationTier(ctx, dev.ID, appdevice.NotificationTierAllFinished); err != nil {
		t.Fatalf("UpdateDeviceNotificationTier: %v", err)
	}
	if _, err := store.UpsertDevicePush(ctx, &appdevice.UpsertDevicePushRequest{
		DeviceID: dev.ID,
		Provider: appdevice.PushProviderUnifiedPush,
		Target:   "http://push.example.com/topic1",
		P256DH:   pubB64,
		Auth:     authB64,
	}, staticResolver{ip: net.ParseIP("93.184.216.34")}); err == nil {
		t.Fatal("expected http:// UnifiedPush target to be rejected")
	}
	if _, err := store.UpsertDevicePush(ctx, &appdevice.UpsertDevicePushRequest{
		DeviceID: dev.ID,
		Provider: appdevice.PushProviderUnifiedPush,
		Target:   "https://127.0.0.1/topic1",
		P256DH:   pubB64,
		Auth:     authB64,
	}, egress.Resolver(nil)); err == nil {
		t.Fatal("expected loopback UnifiedPush target to be rejected")
	}

	var sent []*appdevice.PushWakeupPayload
	var nextErr error
	sender := pushSenderFunc(func(_ context.Context, _ *appdevice.Device, payload *appdevice.PushWakeupPayload) error {
		if nextErr != nil {
			return nextErr
		}
		cp := *payload
		sent = append(sent, &cp)
		return nil
	})
	quiet := stubQuietHours{quiet: true, resumeAt: clk.Now().Add(2 * time.Hour)}
	fb := &recordingFallback{}
	dispatcher := appdevice.NewPushDispatcher(&appdevice.PushDispatcherOptions{
		DB:         db,
		Store:      store,
		Sender:     sender,
		QuietHours: quiet,
		Fallback:   fb,
		Clock:      clk.Now,
	})

	if err := dispatcher.EnqueueForOwner(ctx, principal.OwnerID, appdevice.PushEventTurnCompleted, "turn-1", appdevice.PushPriorityNormal, "session:s1"); err != nil {
		t.Fatalf("Enqueue normal during quiet hours: %v", err)
	}
	if err := dispatcher.ProcessOnce(ctx); err != nil {
		t.Fatalf("ProcessOnce quiet: %v", err)
	}
	if len(sent) != 0 {
		t.Fatalf("normal push should be held during quiet hours, sent=%d", len(sent))
	}

	if err := dispatcher.EnqueueForOwner(ctx, principal.OwnerID, appdevice.PushEventApproval, "apr-urgent", appdevice.PushPriorityUrgent, "approval:apr-urgent"); err != nil {
		t.Fatalf("Enqueue urgent during quiet hours: %v", err)
	}
	if err := dispatcher.ProcessOnce(ctx); err != nil {
		t.Fatalf("ProcessOnce urgent: %v", err)
	}
	if len(sent) != 1 || sent[0].RefID != "apr-urgent" {
		t.Fatalf("urgent push must bypass quiet hours, sent=%+v", sent)
	}
	if _, err := dispatcher.AckDelivery(ctx, dev.ID, sent[0].DeliveryID, true); err != nil {
		t.Fatalf("AckDelivery urgent: %v", err)
	}

	if err := dispatcher.SupersedeByRef(ctx, appdevice.PushEventTurnCompleted, "turn-1"); err != nil {
		t.Fatalf("SupersedeByRef: %v", err)
	}
	clk.Advance(3 * time.Hour)
	if err := dispatcher.ProcessOnce(ctx); err != nil {
		t.Fatalf("ProcessOnce after quiet hours: %v", err)
	}
	if len(sent) != 1 {
		t.Fatalf("superseded push must not send, sent=%d", len(sent))
	}

	nextErr = &appdevice.PushSendError{Kind: appdevice.PushErrorUnregistered, StatusCode: 410, Code: "apns_unregistered"}
	if err := dispatcher.EnqueueForOwner(ctx, principal.OwnerID, appdevice.PushEventApproval, "apr-410", appdevice.PushPriorityUrgent, "approval:apr-410"); err != nil {
		t.Fatalf("Enqueue 410: %v", err)
	}
	if err := dispatcher.ProcessOnce(ctx); err != nil {
		t.Fatalf("ProcessOnce 410: %v", err)
	}
	after410, _, err := store.GetDevice(ctx, dev.ID)
	if err != nil {
		t.Fatalf("GetDevice after 410: %v", err)
	}
	if after410.PushProvider != "" || after410.PushTarget != "" || after410.PushEnvironment != "" {
		t.Fatalf("expected all 3 push columns cleared on 410, got (%q,%q,%q)", after410.PushProvider, after410.PushTarget, after410.PushEnvironment)
	}
	if len(fb.events) != 1 || fb.events[0] != "approval:apr-410:urgent" {
		t.Fatalf("expected fallback after 410, got %v", fb.events)
	}
}

func TestPushDispatcherEnqueueForOwnerDirectSkipsFallbackWhenNoPushDevices(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := openAppDeviceDB(t)
	id, err := appdevice.LoadOrCreateIdentity(t.TempDir())
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	now := time.Date(2026, 9, 20, 12, 0, 0, 0, time.UTC)
	store := appdevice.NewStore(&appdevice.StoreOptions{
		DB:       db,
		Identity: id,
		Clock:    func() time.Time { return now },
	})
	fb := &recordingFallback{}
	dispatcher := appdevice.NewPushDispatcher(&appdevice.PushDispatcherOptions{
		DB:       db,
		Store:    store,
		Fallback: fb,
		Clock:    func() time.Time { return now },
	})

	if err := dispatcher.EnqueueForOwnerDirect(ctx, principal.OwnerID, appdevice.PushEventProactiveAlert, "bcst_1", appdevice.PushPriorityNormal, "broadcast:bcst_1"); err != nil {
		t.Fatalf("EnqueueForOwnerDirect: %v", err)
	}
	if len(fb.events) != 0 {
		t.Fatalf("EnqueueForOwnerDirect triggered fallback = %v, want none", fb.events)
	}
}

type pushSenderFunc func(ctx context.Context, dev *appdevice.Device, payload *appdevice.PushWakeupPayload) error

func (f pushSenderFunc) Send(ctx context.Context, dev *appdevice.Device, payload *appdevice.PushWakeupPayload) error {
	return f(ctx, dev, payload)
}
