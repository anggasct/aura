package appdevice_test

import (
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/durable"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
)

type capturePushSender struct {
	mu     sync.Mutex
	events []string
}

func (s *capturePushSender) Send(_ context.Context, _ *appdevice.Device, payload *appdevice.PushWakeupPayload) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, payload.EventType+":"+payload.RefID)
	return nil
}

func (s *capturePushSender) drain() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := append([]string(nil), s.events...)
	s.events = nil
	return out
}

func TestNotificationTierDefaultPersistenceAndDispatcherFiltering(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "push_tier.db")
	sqlitetest.Seed(t, dbPath, durablesqlite.Schema(), appdevice.Schema())
	db, err := dbsqlite.Open(ctx, dbPath, dbsqlite.Options{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	identity, err := appdevice.LoadOrCreateIdentity(tmpDir)
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	approvals := durablesqlite.NewApprovalCardStore(db)
	store := appdevice.NewStore(&appdevice.StoreOptions{
		DB:            db,
		Identity:      identity,
		ApprovalCards: approvals,
	})

	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	phone, _, err := store.CreateBootstrapOwnerDevice(ctx, &appdevice.BootstrapOwnerDeviceRequest{
		OwnerID:      principal.OwnerID,
		DeviceName:   "Pixel Phone",
		Platform:     appdevice.PlatformAndroid,
		PublicKeyAlg: appdevice.KeyAlgEd25519,
		PublicKeyB64: base64.StdEncoding.EncodeToString(pub),
	})
	if err != nil {
		t.Fatalf("CreateBootstrapOwnerDevice: %v", err)
	}

	p256Key, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey P256: %v", err)
	}
	authSecret := make([]byte, 16)
	if _, err := rand.Read(authSecret); err != nil {
		t.Fatalf("read auth secret: %v", err)
	}
	p256B64 := base64.RawURLEncoding.EncodeToString(p256Key.PublicKey().Bytes())
	authB64 := base64.RawURLEncoding.EncodeToString(authSecret)

	updated, err := store.UpsertDevicePush(ctx, &appdevice.UpsertDevicePushRequest{
		DeviceID: phone.ID,
		Provider: appdevice.PushProviderGateway,
		Target:   "gw-token-1",
		P256DH:   p256B64,
		Auth:     authB64,
	}, nil)
	if err != nil {
		t.Fatalf("UpsertDevicePush: %v", err)
	}
	if updated.NotificationTier != appdevice.NotificationTierNeedsMe {
		t.Fatalf("default NotificationTier = %q, want %q", updated.NotificationTier, appdevice.NotificationTierNeedsMe)
	}

	sender := &capturePushSender{}
	now := time.Date(2026, 12, 20, 14, 0, 0, 0, time.UTC)
	disp := appdevice.NewPushDispatcher(&appdevice.PushDispatcherOptions{
		DB:     db,
		Store:  store,
		Sender: sender,
		Clock:  func() time.Time { return now },
	})

	for _, ev := range []appdevice.NotifyRequest{
		{OwnerID: principal.OwnerID, EventType: appdevice.PushEventTurnCompleted, RefID: "done-1", Priority: appdevice.PushPriorityNormal},
		{OwnerID: principal.OwnerID, EventType: appdevice.PushEventJobFailed, RefID: "fail-1", Priority: appdevice.PushPriorityNormal},
		{OwnerID: principal.OwnerID, EventType: appdevice.PushEventProactiveAlert, RefID: "brief-1", Priority: appdevice.PushPriorityNormal},
		{OwnerID: principal.OwnerID, EventType: appdevice.PushEventApproval, RefID: "appr-1", Priority: appdevice.PushPriorityNormal},
		{OwnerID: principal.OwnerID, EventType: appdevice.PushEventClarification, RefID: "clar-1", Priority: appdevice.PushPriorityNormal},
		{OwnerID: principal.OwnerID, EventType: appdevice.PushEventIncomingCall, RefID: "call-1", Priority: appdevice.PushPriorityUrgent},
		{OwnerID: principal.OwnerID, EventType: appdevice.PushEventProactiveAlert, RefID: "crit-1", Priority: appdevice.PushPriorityTimeSensitive},
	} {
		req := ev
		if err := disp.Notify(ctx, &req); err != nil {
			t.Fatalf("Notify(%s/%s): %v", ev.EventType, ev.RefID, err)
		}
	}
	if err := disp.ProcessOnce(ctx); err != nil {
		t.Fatalf("ProcessOnce needs_me: %v", err)
	}
	gotNeedsMe := sender.drain()
	wantNeedsMe := map[string]bool{
		"approval:appr-1":        true,
		"clarification:clar-1":   true,
		"incoming_call:call-1":   true,
		"proactive_alert:crit-1": true,
	}
	if len(gotNeedsMe) != len(wantNeedsMe) {
		t.Fatalf("needs_me delivered = %v, want %v", gotNeedsMe, wantNeedsMe)
	}
	for _, item := range gotNeedsMe {
		if !wantNeedsMe[item] {
			t.Fatalf("unexpected needs_me delivery: %s", item)
		}
	}

	tierUpdated, err := store.UpdateDeviceNotificationTier(ctx, phone.ID, appdevice.NotificationTierAllFinished)
	if err != nil || tierUpdated.NotificationTier != appdevice.NotificationTierAllFinished {
		t.Fatalf("UpdateDeviceNotificationTier = (%+v, %v)", tierUpdated, err)
	}

	reregistered, err := store.UpsertDevicePush(ctx, &appdevice.UpsertDevicePushRequest{
		DeviceID: phone.ID,
		Provider: appdevice.PushProviderGateway,
		Target:   "gw-token-2",
		P256DH:   p256B64,
		Auth:     authB64,
	}, nil)
	if err != nil || reregistered.NotificationTier != appdevice.NotificationTierAllFinished {
		t.Fatalf("re-registering push must preserve notification_tier: (%+v, %v)", reregistered, err)
	}

	for _, ev := range []appdevice.NotifyRequest{
		{OwnerID: principal.OwnerID, EventType: appdevice.PushEventTurnCompleted, RefID: "done-2", Priority: appdevice.PushPriorityNormal},
		{OwnerID: principal.OwnerID, EventType: appdevice.PushEventJobFailed, RefID: "fail-2", Priority: appdevice.PushPriorityNormal},
		{OwnerID: principal.OwnerID, EventType: appdevice.PushEventProactiveAlert, RefID: "brief-2", Priority: appdevice.PushPriorityNormal},
	} {
		req := ev
		if err := disp.Notify(ctx, &req); err != nil {
			t.Fatalf("Notify all_finished (%s/%s): %v", ev.EventType, ev.RefID, err)
		}
	}
	if err := disp.ProcessOnce(ctx); err != nil {
		t.Fatalf("ProcessOnce all_finished: %v", err)
	}
	gotAll := sender.drain()
	if len(gotAll) != 3 {
		t.Fatalf("all_finished delivered = %v, want 3 events", gotAll)
	}
}

func TestMobileRevocationSymmetricLockoutGuardAndCLIForceOverride(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "lockout.db")
	sqlitetest.Seed(t, dbPath, durablesqlite.Schema(), appdevice.Schema())
	db, err := dbsqlite.Open(ctx, dbPath, dbsqlite.Options{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	identity, err := appdevice.LoadOrCreateIdentity(tmpDir)
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	approvals := durablesqlite.NewApprovalCardStore(db)
	passkeyCount := 0
	store := appdevice.NewStore(&appdevice.StoreOptions{
		DB:            db,
		Identity:      identity,
		ApprovalCards: approvals,
		CountOwnerPasskeys: func(context.Context, string) (int, error) {
			return passkeyCount, nil
		},
	})

	pairPhone := func(name, platform string) *appdevice.Device {
		t.Helper()
		code, _, pErr := store.CreatePairingCode(ctx, principal.OwnerID, "cli:owner")
		if pErr != nil {
			t.Fatalf("CreatePairingCode: %v", pErr)
		}
		pub, _, kErr := ed25519.GenerateKey(rand.Reader)
		if kErr != nil {
			t.Fatalf("GenerateKey: %v", kErr)
		}
		red, rErr := store.RedeemPairingCode(ctx, &appdevice.RedeemPairingRequest{
			SetupCode:             code,
			DeviceName:            name,
			Platform:              platform,
			PublicKeyAlg:          appdevice.KeyAlgEd25519,
			PublicKeyB64:          base64.StdEncoding.EncodeToString(pub),
			RequestedCapabilities: []string{appdevice.CapabilityChat, appdevice.CapabilityConfigAdmin},
		})
		if rErr != nil {
			t.Fatalf("RedeemPairingCode: %v", rErr)
		}
		if oErr := store.OnResolved(ctx, red.ApprovalCard, durable.ApprovalDecisionApproved); oErr != nil {
			t.Fatalf("OnResolved: %v", oErr)
		}
		st, cErr := store.ClaimPairingStatus(ctx, red.Request.ID, red.PollToken)
		if cErr != nil {
			t.Fatalf("ClaimPairingStatus: %v", cErr)
		}
		dev, _, gErr := store.GetDevice(ctx, st.DeviceID)
		if gErr != nil {
			t.Fatalf("GetDevice: %v", gErr)
		}
		return dev
	}

	phone1 := pairPhone("Phone 1", appdevice.PlatformAndroid)

	if _, err := store.RevokeDeviceWithOptions(ctx, phone1.ID, "owner", false); !fault.HasCode(err, appdevice.ErrorCodeLastSignInMethod) {
		t.Fatalf("revoke sole mobile device with 0 passkeys = %v, want %s", err, appdevice.ErrorCodeLastSignInMethod)
	}
	stillActive, _, err := store.GetDevice(ctx, phone1.ID)
	if err != nil || !stillActive.Active() {
		t.Fatalf("device should remain active after lockout refusal: dev=%+v err=%v", stillActive, err)
	}

	phone2 := pairPhone("Phone 2", appdevice.PlatformIOS)
	if _, err := store.RevokeDeviceWithOptions(ctx, phone1.ID, "owner", false); err != nil {
		t.Fatalf("revoke phone1 with phone2 active should succeed: %v", err)
	}

	if _, err := store.RevokeDeviceWithOptions(ctx, phone2.ID, "owner", false); !fault.HasCode(err, appdevice.ErrorCodeLastSignInMethod) {
		t.Fatalf("revoke remaining phone2 with 0 passkeys = %v, want %s", err, appdevice.ErrorCodeLastSignInMethod)
	}

	passkeyCount = 1
	if _, err := store.RevokeDeviceWithOptions(ctx, phone2.ID, "owner", false); err != nil {
		t.Fatalf("revoke last phone with 1 passkey should succeed: %v", err)
	}

	passkeyCount = 0
	phone3 := pairPhone("Phone 3", appdevice.PlatformAndroid)
	if _, err := store.RevokeDeviceWithOptions(ctx, phone3.ID, "cli:owner", true); err != nil {
		t.Fatalf("CLI force=true revoke must override lockout guard: %v", err)
	}
	revoked, _, err := store.GetDevice(ctx, phone3.ID)
	if err != nil || revoked.Active() {
		t.Fatalf("phone3 should be revoked after force=true: dev=%+v err=%v", revoked, err)
	}
}

func TestMobileRevocationFailsClosedWhenPasskeyCounterNil(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "nil_counter.db")
	sqlitetest.Seed(t, dbPath, durablesqlite.Schema(), appdevice.Schema())
	db, err := dbsqlite.Open(ctx, dbPath, dbsqlite.Options{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	identity, err := appdevice.LoadOrCreateIdentity(tmpDir)
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	store := appdevice.NewStore(&appdevice.StoreOptions{
		DB:            db,
		Identity:      identity,
		ApprovalCards: durablesqlite.NewApprovalCardStore(db),
	})

	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	phone, _, err := store.CreateBootstrapOwnerDevice(ctx, &appdevice.BootstrapOwnerDeviceRequest{
		OwnerID:      principal.OwnerID,
		DeviceName:   "Sole Phone",
		Platform:     appdevice.PlatformIOS,
		PublicKeyAlg: appdevice.KeyAlgEd25519,
		PublicKeyB64: base64.StdEncoding.EncodeToString(pub),
	})
	if err != nil {
		t.Fatalf("CreateBootstrapOwnerDevice: %v", err)
	}

	if _, err := store.RevokeDeviceWithOptions(ctx, phone.ID, "owner", false); !fault.HasCode(err, appdevice.ErrorCodeLastSignInMethod) {
		t.Fatalf("revoke sole phone with nil passkey counter = %v, want %s", err, appdevice.ErrorCodeLastSignInMethod)
	}
	if _, err := store.RevokeDeviceWithOptions(ctx, phone.ID, "cli:owner", true); err != nil {
		t.Fatalf("force=true with nil passkey counter must succeed: %v", err)
	}
}

type recordingInboxUpdateSink struct {
	mu      sync.Mutex
	records []*appdevice.InboxUpdateInput
}

func (s *recordingInboxUpdateSink) RecordInboxUpdate(_ context.Context, input *appdevice.InboxUpdateInput) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := *input
	s.records = append(s.records, &cp)
	return nil
}

func TestNeedsMeNotificationTierStillRecordsInboxUpdate(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "needs_me_inbox.db")
	sqlitetest.Seed(t, dbPath, durablesqlite.Schema(), appdevice.Schema())
	db, err := dbsqlite.Open(ctx, dbPath, dbsqlite.Options{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	identity, err := appdevice.LoadOrCreateIdentity(tmpDir)
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	store := appdevice.NewStore(&appdevice.StoreOptions{
		DB:            db,
		Identity:      identity,
		ApprovalCards: durablesqlite.NewApprovalCardStore(db),
	})

	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	phone, _, err := store.CreateBootstrapOwnerDevice(ctx, &appdevice.BootstrapOwnerDeviceRequest{
		OwnerID:      principal.OwnerID,
		DeviceName:   "Quiet Phone",
		Platform:     appdevice.PlatformAndroid,
		PublicKeyAlg: appdevice.KeyAlgEd25519,
		PublicKeyB64: base64.StdEncoding.EncodeToString(pub),
	})
	if err != nil {
		t.Fatalf("CreateBootstrapOwnerDevice: %v", err)
	}
	p256Key, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey P256: %v", err)
	}
	authSecret := make([]byte, 16)
	if _, err := rand.Read(authSecret); err != nil {
		t.Fatalf("read auth secret: %v", err)
	}
	if _, err := store.UpsertDevicePush(ctx, &appdevice.UpsertDevicePushRequest{
		DeviceID:         phone.ID,
		Provider:         appdevice.PushProviderGateway,
		Target:           "gw-quiet",
		P256DH:           base64.RawURLEncoding.EncodeToString(p256Key.PublicKey().Bytes()),
		Auth:             base64.RawURLEncoding.EncodeToString(authSecret),
		NotificationTier: appdevice.NotificationTierNeedsMe,
	}, nil); err != nil {
		t.Fatalf("UpsertDevicePush: %v", err)
	}

	sender := &capturePushSender{}
	sink := &recordingInboxUpdateSink{}
	now := time.Date(2026, 12, 20, 15, 0, 0, 0, time.UTC)
	disp := appdevice.NewPushDispatcher(&appdevice.PushDispatcherOptions{
		DB:        db,
		Store:     store,
		Sender:    sender,
		InboxSink: sink,
		Clock:     func() time.Time { return now },
	})

	if err := disp.Notify(ctx, &appdevice.NotifyRequest{
		OwnerID:   principal.OwnerID,
		EventType: appdevice.PushEventTurnCompleted,
		RefID:     "job-finished-1",
		Title:     "Done",
		Text:      "Finished report",
		Priority:  appdevice.PushPriorityNormal,
	}); err != nil {
		t.Fatalf("Notify: %v", err)
	}
	if err := disp.ProcessOnce(ctx); err != nil {
		t.Fatalf("ProcessOnce: %v", err)
	}
	if pushes := sender.drain(); len(pushes) != 0 {
		t.Fatalf("needs_me phone should suppress turn_completed push, got %v", pushes)
	}
	if len(sink.records) != 1 || sink.records[0].Ref != "job-finished-1" {
		t.Fatalf("InboxSink must still persist update under needs_me, got %+v", sink.records)
	}
}
