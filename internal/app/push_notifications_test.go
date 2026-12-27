package app

import (
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/modules/broadcast"
	"github.com/anggasct/aura/internal/modules/child"
	"github.com/anggasct/aura/internal/modules/desktop"
	"github.com/anggasct/aura/internal/modules/staff"
	"github.com/anggasct/aura/internal/modules/telephony"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/privacy"
	"github.com/anggasct/aura/internal/platform/relayproto"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type decryptedPushCapture struct {
	mu       sync.Mutex
	priv     *ecdh.PrivateKey
	auth     []byte
	received []capturedPush
}

type capturedPush struct {
	deviceID string
	priority string
	ttl      int
	payload  relayproto.PushPayload
}

func (c *decryptedPushCapture) Send(_ context.Context, dev *appdevice.Device, p *appdevice.PushWakeupPayload) error {
	plain, err := relayproto.DecryptWebPush(c.priv, c.auth, p.Ciphertext)
	if err != nil {
		return err
	}
	var decoded relayproto.PushPayload
	if err := json.Unmarshal(plain, &decoded); err != nil {
		return err
	}
	c.mu.Lock()
	c.received = append(c.received, capturedPush{
		deviceID: dev.ID,
		priority: p.Priority,
		ttl:      p.TTLSeconds,
		payload:  decoded,
	})
	c.mu.Unlock()
	return nil
}

func (c *decryptedPushCapture) drain() []capturedPush {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := append([]capturedPush(nil), c.received...)
	c.received = nil
	return out
}

type testForegroundSet struct {
	mu sync.Mutex
	fg map[string]bool
}

func (s *testForegroundSet) set(devID string, active bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fg == nil {
		s.fg = map[string]bool{}
	}
	s.fg[devID] = active
}

func (s *testForegroundSet) IsDeviceForeground(deviceID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.fg[deviceID]
}

func generateTestNotifyEd25519Pub(t *testing.T) string {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate ed25519: %v", err)
	}
	return base64.StdEncoding.EncodeToString(pub)
}

type unifiedNotifyRig struct {
	db        *sql.DB
	clk       *durabletest.ManualClock
	store     *appdevice.Store
	disp      *appdevice.PushDispatcher
	notifier  *ownerNotifier
	capSender *decryptedPushCapture
	quiet     *broadcastQuietHoursPolicy
	fg        *testForegroundSet
	fbMsgs    *[]*appdevice.FallbackMessage
	phoneA    *appdevice.Device
	phoneB    *appdevice.Device
}

func setupUnifiedNotifyRig(t *testing.T, now time.Time) *unifiedNotifyRig {
	t.Helper()
	ctx := t.Context()
	db := newFreshMigratedDB(t)
	clk := durabletest.NewManualClock(now)
	id, err := appdevice.LoadOrCreateIdentity(t.TempDir())
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	store := appdevice.NewStore(&appdevice.StoreOptions{
		DB:            db,
		Identity:      id,
		ApprovalCards: durablesqlite.NewApprovalCardStore(db),
		Clock:         clk.Now,
	})
	phonePriv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("gen p256: %v", err)
	}
	phoneAuth := make([]byte, relayproto.PushAuthSecretBytes)
	_, _ = rand.Read(phoneAuth)
	pubB64 := base64.RawURLEncoding.EncodeToString(phonePriv.PublicKey().Bytes())
	authB64 := base64.RawURLEncoding.EncodeToString(phoneAuth)

	capSender := &decryptedPushCapture{priv: phonePriv, auth: phoneAuth}
	fg := &testForegroundSet{}
	var fbMsgs []*appdevice.FallbackMessage
	fb := fallbackFunc(func(_ context.Context, msg *appdevice.FallbackMessage) error {
		cp := *msg
		fbMsgs = append(fbMsgs, &cp)
		return nil
	})
	quiet := newBroadcastQuietHoursPolicy(&broadcast.Config{
		Timezone:   "Asia/Jakarta",
		QuietHours: broadcast.QuietHours{Enabled: true, Start: "22:00", End: "07:00"},
	})
	disp := appdevice.NewPushDispatcher(&appdevice.PushDispatcherOptions{
		DB:            db,
		Store:         store,
		Sender:        capSender,
		QuietHours:    quiet,
		Fallback:      fb,
		FallbackGuard: &appPushFallbackGuard{db: db},
		Foreground:    fg,
		Clock:         clk.Now,
	})

	phoneA, _, err := store.CreateBootstrapOwnerDevice(ctx, &appdevice.BootstrapOwnerDeviceRequest{
		OwnerID:      principal.OwnerID,
		DeviceName:   "Phone A",
		Platform:     appdevice.PlatformAndroid,
		PublicKeyAlg: appdevice.KeyAlgEd25519,
		PublicKeyB64: generateTestNotifyEd25519Pub(t),
	})
	if err != nil {
		t.Fatalf("create phone A: %v", err)
	}
	if _, err := store.UpsertDevicePush(ctx, &appdevice.UpsertDevicePushRequest{
		DeviceID:         phoneA.ID,
		Provider:         appdevice.PushProviderGateway,
		Target:           "handle-a",
		P256DH:           pubB64,
		Auth:             authB64,
		NotificationTier: appdevice.NotificationTierAllFinished,
	}, nil); err != nil {
		t.Fatalf("upsert push A: %v", err)
	}

	phoneB, _, err := store.CreateBootstrapOwnerDevice(ctx, &appdevice.BootstrapOwnerDeviceRequest{
		OwnerID:      principal.OwnerID,
		DeviceName:   "Phone B",
		Platform:     appdevice.PlatformAndroid,
		PublicKeyAlg: appdevice.KeyAlgEd25519,
		PublicKeyB64: generateTestNotifyEd25519Pub(t),
	})
	if err != nil {
		t.Fatalf("create phone B: %v", err)
	}
	if _, err := store.UpsertDevicePush(ctx, &appdevice.UpsertDevicePushRequest{
		DeviceID:         phoneB.ID,
		Provider:         appdevice.PushProviderGateway,
		Target:           "handle-b",
		P256DH:           pubB64,
		Auth:             authB64,
		NotificationTier: appdevice.NotificationTierAllFinished,
	}, nil); err != nil {
		t.Fatalf("upsert push B: %v", err)
	}

	cfg := appconfig.Default()
	var liveCfg atomic.Pointer[appconfig.Config]
	liveCfg.Store(&cfg)
	reg, err := auraagent.Build([]auraagent.Persona{{
		ID:           "private_persona",
		Name:         "Private",
		Description:  "Private local-only persona",
		Instructions: "Private persona instructions.",
		PrivacyMode:  string(privacy.ModeLocalOnly),
	}}, nil, nil, nil, "")
	if err != nil {
		t.Fatalf("build agent registry: %v", err)
	}
	vault := secret.New()
	vault.Set("demo_secret", "super-secret-token-xyz-987654321")

	notifier := &ownerNotifier{
		db:            db,
		cfg:           &cfg,
		liveCfg:       &liveCfg,
		registry:      reg,
		vault:         vault,
		sessions:      turnstore.NewSessionService(db),
		approvalCards: durablesqlite.NewApprovalCardStore(db),
		clarStore:     durablesqlite.NewClarificationStore(db),
	}
	notifier.pushRef.Store(disp)
	return &unifiedNotifyRig{
		db:        db,
		clk:       clk,
		store:     store,
		disp:      disp,
		notifier:  notifier,
		capSender: capSender,
		quiet:     quiet,
		fg:        fg,
		fbMsgs:    &fbMsgs,
		phoneA:    phoneA,
		phoneB:    phoneB,
	}
}

func TestUnifiedNotifyAllEventsPrivacyQuietHoursAndForeground(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	nightJakarta := time.Date(2026, 12, 25, 16, 30, 0, 0, time.UTC)
	rig := setupUnifiedNotifyRig(t, nightJakarta)
	db, clk, disp, notifier, capSender, quiet, fg, phoneA, phoneB := rig.db, rig.clk, rig.disp, rig.notifier, rig.capSender, rig.quiet, rig.fg, rig.phoneA, rig.phoneB

	sessSvc := turnstore.NewSessionService(db)
	if err := sessSvc.Create(ctx, &turn.Session{
		ID:        "sess-backups",
		OwnerID:   principal.OwnerID,
		AgentID:   "main",
		Title:     "Move nightly backups",
		Origin:    string(turn.OriginApp),
		CreatedAt: nightJakarta,
		UpdatedAt: nightJakarta,
	}); err != nil {
		t.Fatalf("create session: %v", err)
	}

	fg.set(phoneA.ID, true)
	cardTool := &durable.ApprovalCard{
		TokenID:    "tok-tool-1",
		ApprovalID: "apr-tool-1",
		Kind:       durable.ApprovalKindTurn,
		SessionID:  "sess-backups",
		ToolName:   "shell_exec",
		CardText:   "rm -rf /tmp/super-secret-token-xyz-987654321",
		OwnerActor: principal.OwnerID,
		ExpiresAt:  nightJakarta.Add(15 * time.Minute),
	}
	if err := notifier.NotifyApprovalCard(ctx, cardTool, ""); err != nil {
		t.Fatalf("NotifyApprovalCard tool: %v", err)
	}
	if err := disp.ProcessOnce(ctx); err != nil {
		t.Fatalf("ProcessOnce tool: %v", err)
	}
	got := capSender.drain()
	if len(got) != 1 || got[0].deviceID != phoneB.ID {
		t.Fatalf("expected only background phone B notified, got %+v", got)
	}
	if got[0].payload.Title != "Aura needs your OK" || got[0].payload.Text != "Run a command, in Move nightly backups" {
		t.Fatalf("unexpected tool push payload: %+v", got[0].payload)
	}
	if strings.Contains(got[0].payload.Text, "rm -rf") || strings.Contains(got[0].payload.Text, "super-secret") {
		t.Fatal("tool push leaked raw args or secret")
	}

	fg.set(phoneA.ID, false)

	if err := notifier.NotifyApprovalCard(ctx, &durable.ApprovalCard{
		TokenID:            "tok-pair-1",
		Kind:               durable.ApprovalKindPairing,
		PairingPayloadJSON: `{"device_name":"Pixel 9","device_id":"` + phoneA.ID + `"}`,
		OwnerActor:         principal.OwnerID,
		ExpiresAt:          nightJakarta.Add(10 * time.Minute),
	}, ""); err != nil {
		t.Fatalf("NotifyApprovalCard pairing: %v", err)
	}
	if err := disp.ProcessOnce(ctx); err != nil {
		t.Fatalf("ProcessOnce pairing: %v", err)
	}
	got = capSender.drain()
	if len(got) != 1 || got[0].deviceID != phoneB.ID || got[0].payload.Title != "Is this your device?" || got[0].payload.Text != "Pixel 9" {
		t.Fatalf("unexpected pairing push: %+v", got)
	}

	if err := notifier.NotifyApprovalCard(ctx, &durable.ApprovalCard{
		TokenID:             "tok-buy-1",
		Kind:                durable.ApprovalKindPurchase,
		PurchasePayloadJSON: `{"merchant_name":"Bookshop","total_minor":2550,"currency":"USD"}`,
		OwnerActor:          principal.OwnerID,
		ExpiresAt:           nightJakarta.Add(10 * time.Minute),
	}, ""); err != nil {
		t.Fatalf("NotifyApprovalCard purchase: %v", err)
	}
	if err := notifier.NotifyIncomingCall(ctx, principal.OwnerID, &telephony.IncomingCallPush{
		CallID:      "call-1",
		CallerLabel: "Aura Voice",
		Urgent:      true,
	}); err != nil {
		t.Fatalf("NotifyIncomingCall: %v", err)
	}
	if err := notifier.NotifyClarification(ctx, &durable.PendingClarification{
		TokenID:       "clar-1",
		SessionID:     "sess-backups",
		QuestionsJSON: `[{"id":"q1","prompt":"Delete old snapshots?"}]`,
		OwnerActor:    principal.OwnerID,
		ExpiresAt:     nightJakarta.Add(15 * time.Minute),
	}, ""); err != nil {
		t.Fatalf("NotifyClarification: %v", err)
	}
	if err := notifier.NotifyStaffClarification(ctx, principal.OwnerID, &staff.ClarificationRecord{
		TokenID:         "staff-clar-1",
		ParentSessionID: "sess-backups",
		Question:        "Use token super-secret-token-xyz-987654321?",
		ExpiresAt:       nightJakarta.Add(15 * time.Minute),
	}, ""); err != nil {
		t.Fatalf("NotifyStaffClarification vault: %v", err)
	}
	if err := notifier.NotifyStaffClarification(ctx, principal.OwnerID, &staff.ClarificationRecord{
		TokenID:         "staff-clar-pattern",
		ParentSessionID: "sess-backups",
		Question:        "Rotate ghp_1234567890abcdef1234567890abcdef1234 now?",
		ExpiresAt:       nightJakarta.Add(15 * time.Minute),
	}, ""); err != nil {
		t.Fatalf("NotifyStaffClarification pattern: %v", err)
	}
	if err := notifier.NotifyApprovalCard(ctx, &durable.ApprovalCard{
		TokenID:    "tok-si-1",
		Kind:       durable.ApprovalKindSelfImprove,
		OwnerActor: principal.OwnerID,
		ExpiresAt:  nightJakarta.Add(24 * time.Hour),
	}, ""); err != nil {
		t.Fatalf("NotifyApprovalCard self_improve: %v", err)
	}
	if err := notifier.NotifyWorkChangesReady(ctx, principal.OwnerID, &child.Run{ID: "ch-1", TaskSummary: "Refactor auth"}, "worker"); err != nil {
		t.Fatalf("NotifyWorkChangesReady: %v", err)
	}
	if err := notifier.NotifyBackgroundWorkFailed(ctx, principal.OwnerID, &child.Run{ID: "ch-2", TaskSummary: "Run nightly tests"}, "worker"); err != nil {
		t.Fatalf("NotifyBackgroundWorkFailed: %v", err)
	}
	if err := notifier.NotifyBroadcastNotice(ctx, &broadcast.SendRequest{
		Producer:       "proactive",
		IdempotencyKey: "proactive:morning_brief:2026-12-25:1",
		Priority:       broadcast.PriorityInfo,
		Text:           "3 meetings today\nDetails below",
	}, "b-morning"); err != nil {
		t.Fatalf("NotifyBroadcastNotice morning: %v", err)
	}
	if err := notifier.NotifyBroadcastNotice(ctx, &broadcast.SendRequest{
		Producer:       "proactive",
		IdempotencyKey: "proactive:evening_brief:2026-12-25:1",
		Priority:       broadcast.PriorityUrgent,
		Text:           "Critical system notice",
	}, "b-urgent"); err != nil {
		t.Fatalf("NotifyBroadcastNotice urgent: %v", err)
	}
	if err := notifier.NotifyFailedUpdate(ctx, "upd-1"); err != nil {
		t.Fatalf("NotifyFailedUpdate: %v", err)
	}

	if err := disp.ProcessOnce(ctx); err != nil {
		t.Fatalf("ProcessOnce night Jakarta: %v", err)
	}
	nightSent := capSender.drain()
	byRef := map[string]capturedPush{}
	for _, c := range nightSent {
		byRef[c.payload.Ref] = c
	}
	if byRef["tok-buy-1"].payload.Title != "Aura wants to buy something" || !strings.Contains(byRef["tok-buy-1"].payload.Text, "Bookshop") {
		t.Fatalf("missing/wrong purchase push at night: %+v", byRef["tok-buy-1"])
	}
	if byRef["call-1"].payload.Title != "Aura is calling" || byRef["call-1"].priority != appdevice.PushPriorityUrgent || byRef["call-1"].ttl != 60 {
		t.Fatalf("missing/wrong call push: %+v", byRef["call-1"])
	}
	if byRef["clar-1"].payload.Title != "Aura has a question" || byRef["clar-1"].payload.Text != "Delete old snapshots?" {
		t.Fatalf("missing/wrong clarification push: %+v", byRef["clar-1"])
	}
	if strings.Contains(byRef["staff-clar-1"].payload.Text, "super-secret-token-xyz-987654321") {
		t.Fatalf("vault secret leaked in staff clarification text: %q", byRef["staff-clar-1"].payload.Text)
	}
	if byRef["staff-clar-pattern"].payload.Text != "" {
		t.Fatalf("expected credential pattern match to empty staff clarification text, got %q", byRef["staff-clar-pattern"].payload.Text)
	}
	if byRef["b-urgent"].payload.Title != "Your evening brief" {
		t.Fatalf("expected critical notice to bypass quiet hours, got %+v", byRef["b-urgent"])
	}
	for _, heldRef := range []string{"tok-si-1", "live_agents:worker:ch-1", "live_agents:worker:ch-2", "b-morning", "selfupdate:upd-1"} {
		if _, wasSent := byRef[heldRef]; wasSent {
			t.Fatalf("event %q should have been held during Asia/Jakarta quiet hours", heldRef)
		}
	}

	reloadHook := broadcastReloadHook{pushQuiet: quiet, push: disp}
	nextCfg := appconfig.Default()
	nextCfg.Broadcast.Timezone = "Asia/Jakarta"
	nextCfg.Broadcast.QuietHours.Enabled = false
	if err := reloadHook.ApplyConfig(ctx, &nextCfg); err != nil {
		t.Fatalf("broadcastReloadHook ApplyConfig: %v", err)
	}
	if err := disp.ProcessOnce(ctx); err != nil {
		t.Fatalf("ProcessOnce after live quiet reload: %v", err)
	}
	released := capSender.drain()
	relByRef := map[string]capturedPush{}
	for _, c := range released {
		relByRef[c.payload.Ref] = c
	}
	if relByRef["tok-si-1"].payload.Title != "Aura needs your OK" {
		t.Fatalf("expected self_improve released after live quiet toggle, got %+v", relByRef["tok-si-1"])
	}
	if relByRef["live_agents:worker:ch-1"].payload.Title != "Changes are ready" {
		t.Fatalf("expected changes ready released, got %+v", relByRef["live_agents:worker:ch-1"])
	}
	if relByRef["live_agents:worker:ch-2"].payload.Event != appdevice.PushEventJobFailed || relByRef["live_agents:worker:ch-2"].payload.Title != "Something didn't work" {
		t.Fatalf("expected job_failed released, got %+v", relByRef["live_agents:worker:ch-2"])
	}
	if relByRef["b-morning"].payload.Title != "Your morning brief" || relByRef["b-morning"].payload.Text != "3 meetings today" {
		t.Fatalf("expected morning brief released, got %+v", relByRef["b-morning"])
	}
	if relByRef["selfupdate:upd-1"].payload.Title != "The update didn't work" || relByRef["selfupdate:upd-1"].payload.Text != "Aura went back to the version before" {
		t.Fatalf("expected failed update released, got %+v", relByRef["selfupdate:upd-1"])
	}
	_ = clk
}

func TestPrivateWorkScrubsGatewayPhoneAndMessengerForAllSources(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	now := time.Date(2026, 12, 25, 6, 0, 0, 0, time.UTC)
	rig := setupUnifiedNotifyRig(t, now)
	db, disp, notifier, capSender := rig.db, rig.disp, rig.notifier, rig.capSender

	sessSvc := turnstore.NewSessionService(db)
	if err := sessSvc.Create(ctx, &turn.Session{
		ID:        "sess-priv-persona",
		OwnerID:   principal.OwnerID,
		AgentID:   "private_persona",
		Title:     "Secret Tax Docs",
		Origin:    string(turn.OriginApp),
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("create private persona session: %v", err)
	}
	if err := notifier.NotifyApprovalCard(ctx, &durable.ApprovalCard{
		TokenID:    "tok-priv-persona",
		Kind:       durable.ApprovalKindTurn,
		SessionID:  "sess-priv-persona",
		PersonaID:  "private_persona",
		ToolName:   "shell_exec",
		OwnerActor: principal.OwnerID,
		ExpiresAt:  now.Add(10 * time.Minute),
	}, ""); err != nil {
		t.Fatalf("NotifyApprovalCard private persona: %v", err)
	}

	globalPrivCfg := appconfig.Default()
	globalPrivCfg.Privacy.Mode = privacy.ModeLocalOnly
	notifier.liveCfg.Store(&globalPrivCfg)
	if err := notifier.NotifyBroadcastNotice(ctx, &broadcast.SendRequest{
		Producer:       "proactive",
		IdempotencyKey: "proactive:morning_brief:2026-12-25:priv",
		Priority:       broadcast.PriorityUrgent,
		Text:           "Sensitive financial brief",
	}, "b-priv"); err != nil {
		t.Fatalf("NotifyBroadcastNotice global local_only: %v", err)
	}

	normalCfg := appconfig.Default()
	normalCfg.Desktop.Grounding.Preset = desktop.GroundingPresetLocalOnly
	notifier.liveCfg.Store(&normalCfg)
	if _, err := db.ExecContext(ctx, `
		INSERT INTO desktop_session (
			id, owner_id, conversation_session_id, target_kind, device_id, state,
			step_count, max_steps, abort_reason, started_at, ended_at, updated_at, mode, talk_session_id, compiled_skill_id
		) VALUES ('ds-1', 'owner', 'sess-desk-priv', 'virtual', '', 'active', 0, 20, '', ?, '', ?, 'copilot', '', '')`,
		now.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano)); err != nil {
		t.Fatalf("insert desktop_session: %v", err)
	}
	if err := notifier.NotifyClarification(ctx, &durable.PendingClarification{
		TokenID:       "clar-desk-priv",
		SessionID:     "sess-desk-priv",
		QuestionsJSON: `[{"id":"q1","prompt":"Click Send on payroll?"}]`,
		OwnerActor:    principal.OwnerID,
		ExpiresAt:     now.Add(10 * time.Minute),
	}, ""); err != nil {
		t.Fatalf("NotifyClarification local_only desktop: %v", err)
	}

	if err := disp.ProcessOnce(ctx); err != nil {
		t.Fatalf("ProcessOnce private: %v", err)
	}
	got := capSender.drain()
	byRef := map[string]capturedPush{}
	for _, c := range got {
		byRef[c.payload.Ref] = c
	}
	if byRef["tok-priv-persona"].payload.Title != "Aura needs your OK" || byRef["tok-priv-persona"].payload.Text != "" {
		t.Fatalf("persona local_only did not scrub: %+v", byRef["tok-priv-persona"].payload)
	}
	if byRef["b-priv"].payload.Title != "Message from Aura" || byRef["b-priv"].payload.Text != "" {
		t.Fatalf("global local_only did not scrub: %+v", byRef["b-priv"].payload)
	}
	if byRef["clar-desk-priv"].payload.Title != "Aura has a question" || byRef["clar-desk-priv"].payload.Text != "" {
		t.Fatalf("local_only desktop did not scrub: %+v", byRef["clar-desk-priv"].payload)
	}
}

func TestLongJobDoneDeterministicDurationAndOpenQuestionSuppression(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	now := time.Date(2026, 12, 25, 6, 0, 0, 0, time.UTC)
	rig := setupUnifiedNotifyRig(t, now)
	db, disp, notifier, capSender := rig.db, rig.disp, rig.notifier, rig.capSender

	sessSvc := turnstore.NewSessionService(db)
	if err := sessSvc.Create(ctx, &turn.Session{
		ID:        "sess-jobs",
		OwnerID:   principal.OwnerID,
		AgentID:   "main",
		Title:     "Quarterly Report",
		Origin:    string(turn.OriginApp),
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("create session: %v", err)
	}
	hook := longJobPushOutcomeHook{notifier: notifier}

	tStart := now.Add(-2 * time.Hour)
	events59 := []turn.Event{
		{ID: "e1", SessionID: "sess-jobs", TurnID: "turn-59", Kind: turn.EventKindTurnAccepted, CreatedAt: tStart},
		{ID: "e2", SessionID: "sess-jobs", TurnID: "turn-59", Kind: turn.EventKindMessageCompleted, Payload: json.RawMessage(`{"text":"Short job done."}`), CreatedAt: tStart.Add(time.Hour + 59*time.Second)},
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO durable_run (key, handler, payload, state, created_at, updated_at) VALUES ('run-wait-59', 'turn', X'7B7D', 'running', ?, ?)`,
		tStart.Format(time.RFC3339Nano), tStart.Format(time.RFC3339Nano)); err != nil {
		t.Fatalf("insert durable_run: %v", err)
	}
	approvalCards := durablesqlite.NewApprovalCardStore(db)
	if err := approvalCards.CreateCard(ctx, &durable.ApprovalCard{
		TokenID:         "tok-wait-59",
		ApprovalID:      "apr-wait-59",
		Kind:            durable.ApprovalKindTurn,
		RiskClass:       durable.ApprovalRiskChange,
		RunKey:          "run-wait-59",
		SignalName:      "sig",
		SessionID:       "sess-jobs",
		TurnID:          "turn-59",
		ToolName:        "shell_exec",
		ToolVersion:     "1",
		ArgumentsDigest: strings.Repeat("b", 64),
		Requester:       principal.OwnerID,
		RequesterClass:  string(principal.ClassOwner),
		PersonaID:       "main",
		Channel:         "app",
		OwnerActor:      principal.OwnerID,
		DeliveryChannel: "app",
		CardText:        "x",
		State:           durable.ApprovalCardStateResolved,
		Decision:        durable.ApprovalDecisionApproved,
		ResolvedBy:      principal.OwnerID,
		CreatedAt:       tStart.Add(10 * time.Second),
		ExpiresAt:       tStart.Add(2 * time.Hour),
		ResolvedAt:      tStart.Add(time.Hour + 10*time.Second),
	}); err != nil {
		t.Fatalf("insert 1h wait approval: %v", err)
	}
	if err := hook.AfterTurnOutcome(ctx, &turn.TurnRequest{
		TurnID:         "turn-59",
		SessionID:      "sess-jobs",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginApp,
	}, turn.Outcome{TerminalKind: turn.EventKindTurnCompleted}, events59); err != nil {
		t.Fatalf("AfterTurnOutcome 59s: %v", err)
	}
	if err := disp.ProcessOnce(ctx); err != nil {
		t.Fatalf("ProcessOnce 59s: %v", err)
	}
	if got := capSender.drain(); len(got) != 0 {
		t.Fatalf("59s active work with 1h wait must not notify, got %+v", got)
	}

	events61 := []turn.Event{
		{ID: "e3", SessionID: "sess-jobs", TurnID: "turn-61", Kind: turn.EventKindTurnAccepted, CreatedAt: tStart},
		{ID: "e4", SessionID: "sess-jobs", TurnID: "turn-61", Kind: turn.EventKindMessageCompleted, Payload: json.RawMessage(`{"text":"All 14 tables are updated. More details in the doc."}`), CreatedAt: tStart.Add(61 * time.Second)},
	}
	if err := hook.AfterTurnOutcome(ctx, &turn.TurnRequest{
		TurnID:         "turn-61",
		SessionID:      "sess-jobs",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginApp,
	}, turn.Outcome{TerminalKind: turn.EventKindTurnCompleted}, events61); err != nil {
		t.Fatalf("AfterTurnOutcome 61s: %v", err)
	}
	if err := disp.ProcessOnce(ctx); err != nil {
		t.Fatalf("ProcessOnce 61s: %v", err)
	}
	got61 := capSender.drain()
	if len(got61) == 0 || got61[0].payload.Title != "Done: Quarterly Report" || got61[0].payload.Text != "All 14 tables are updated." {
		t.Fatalf("61s active work must notify with first sentence, got %+v", got61)
	}

	if _, err := db.ExecContext(ctx, `
		INSERT INTO pending_clarification (
			token_id, clarification_id, run_key, signal_name, session_id, turn_id, persona_id,
			channel, account_name, owner_actor, scope_a, scope_b, delivery_channel, delivery_message_id,
			delivery_closed, questions_json, draft_answers_json, current_index, awaiting_free_text,
			state, resolution_json, resolved_by, resolved_surface, resolved_device_label,
			created_at, expires_at, resolved_at
		) VALUES ('clar-open-end', 'cid-open-end', 'run-wait-59', 'sig', 'sess-jobs', 'turn-open-q', 'main',
		          'app', '', 'owner', '', '', 'app', '', 0, '[]', '[]', 0, 0,
		          'pending', '', '', '', '', ?, ?, '')`,
		tStart.Format(time.RFC3339Nano), now.Add(time.Hour).Format(time.RFC3339Nano)); err != nil {
		t.Fatalf("insert open clarification: %v", err)
	}
	eventsOpenQ := []turn.Event{
		{ID: "e5", SessionID: "sess-jobs", TurnID: "turn-open-q", Kind: turn.EventKindTurnAccepted, CreatedAt: tStart},
		{ID: "e6", SessionID: "sess-jobs", TurnID: "turn-open-q", Kind: turn.EventKindMessageCompleted, Payload: json.RawMessage(`{"text":"Waiting for your answer."}`), CreatedAt: tStart.Add(5 * time.Minute)},
	}
	if err := hook.AfterTurnOutcome(ctx, &turn.TurnRequest{
		TurnID:         "turn-open-q",
		SessionID:      "sess-jobs",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginApp,
	}, turn.Outcome{TerminalKind: turn.EventKindTurnCompleted}, eventsOpenQ); err != nil {
		t.Fatalf("AfterTurnOutcome open q: %v", err)
	}
	if err := disp.ProcessOnce(ctx); err != nil {
		t.Fatalf("ProcessOnce open q: %v", err)
	}
	if got := capSender.drain(); len(got) != 0 {
		t.Fatalf("turn ending with open clarification must not send Done, got %+v", got)
	}
}

func TestFallbackGuardSuppressesDuplicateWhenMessengerButtonDeliveryExists(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	now := time.Date(2026, 12, 25, 6, 0, 0, 0, time.UTC)
	db := newFreshMigratedDB(t)
	guard := &appPushFallbackGuard{db: db}

	if _, err := db.ExecContext(ctx, `INSERT INTO durable_run (key, handler, payload, state, created_at, updated_at) VALUES ('run-tg-1', 'turn', X'7B7D', 'running', ?, ?)`,
		now.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano)); err != nil {
		t.Fatalf("insert durable_run: %v", err)
	}
	cards := durablesqlite.NewApprovalCardStore(db)
	if err := cards.CreateCard(ctx, &durable.ApprovalCard{
		TokenID:         "tok-tg-1",
		ApprovalID:      "apr-tg-1",
		Kind:            durable.ApprovalKindTurn,
		RiskClass:       durable.ApprovalRiskChange,
		RunKey:          "run-tg-1",
		SignalName:      "sig",
		SessionID:       "s1",
		TurnID:          "t1",
		ToolName:        "shell_exec",
		ToolVersion:     "1",
		ArgumentsDigest: strings.Repeat("c", 64),
		Requester:       principal.OwnerID,
		RequesterClass:  string(principal.ClassOwner),
		PersonaID:       "main",
		Channel:         "app",
		OwnerActor:      principal.OwnerID,
		DeliveryChannel: "app",
		CardText:        "x",
		State:           durable.ApprovalCardStatePending,
		CreatedAt:       now,
		ExpiresAt:       now.Add(time.Hour),
	}); err != nil {
		t.Fatalf("create card: %v", err)
	}
	if !guard.ShouldSendFallback(ctx, appdevice.PushEventApproval, "tok-tg-1") {
		t.Fatal("expected fallback allowed when no messenger sibling delivery exists")
	}
	if err := cards.UpsertDelivery(ctx, &durable.ApprovalDelivery{
		ID:          "tg:tok-tg-1",
		TokenID:     "tok-tg-1",
		Surface:     "telegram",
		AccountName: "main",
		OwnerActor:  principal.OwnerID,
		ScopeA:      "123",
		MessageID:   "msg-1",
		CreatedAt:   now,
	}); err != nil {
		t.Fatalf("upsert telegram sibling delivery: %v", err)
	}
	if guard.ShouldSendFallback(ctx, appdevice.PushEventApproval, "tok-tg-1") {
		t.Fatal("expected fallback suppressed when unclosed telegram button delivery exists")
	}
}

func TestTransportOwnerActorStillDeliversAndCatchesUpOwnerPhone(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	now := time.Date(2026, 12, 25, 6, 0, 0, 0, time.UTC)
	rig := setupUnifiedNotifyRig(t, now)
	db, disp, notifier, capSender, fg, phoneA := rig.db, rig.disp, rig.notifier, rig.capSender, rig.fg, rig.phoneA

	if _, err := db.ExecContext(ctx, `INSERT INTO durable_run (key, handler, payload, state, created_at, updated_at) VALUES ('run-tg-actor', 'turn', X'7B7D', 'running', ?, ?)`,
		now.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano)); err != nil {
		t.Fatalf("insert durable_run: %v", err)
	}
	cards := durablesqlite.NewApprovalCardStore(db)
	card := &durable.ApprovalCard{
		TokenID:         "tok-tg-actor",
		ApprovalID:      "apr-tg-actor",
		Kind:            durable.ApprovalKindTurn,
		RiskClass:       durable.ApprovalRiskChange,
		RunKey:          "run-tg-actor",
		SignalName:      "sig",
		SessionID:       "sess-tg",
		TurnID:          "turn-tg",
		ToolName:        "shell_exec",
		ToolVersion:     "1",
		ArgumentsDigest: strings.Repeat("d", 64),
		Requester:       principal.OwnerID,
		RequesterClass:  string(principal.ClassOwner),
		PersonaID:       "main",
		Channel:         "telegram",
		OwnerActor:      "123456789",
		DeliveryChannel: "telegram",
		CardText:        "Run command",
		State:           durable.ApprovalCardStatePending,
		CreatedAt:       now,
		ExpiresAt:       now.Add(time.Hour),
	}
	if err := cards.CreateCard(ctx, card); err != nil {
		t.Fatalf("create card: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO pending_clarification (
			token_id, clarification_id, run_key, signal_name, session_id, turn_id, persona_id,
			channel, account_name, owner_actor, scope_a, scope_b, delivery_channel, delivery_message_id,
			delivery_closed, questions_json, draft_answers_json, current_index, awaiting_free_text,
			state, resolution_json, resolved_by, resolved_surface, resolved_device_label,
			created_at, expires_at, resolved_at
		) VALUES ('clar-tg-actor', 'cid-tg-actor', 'run-tg-actor', 'sig', 'sess-tg', 'turn-tg', 'main',
		          'telegram', '', '123456789', '', '', 'telegram', '', 0, '[{"id":"q1","prompt":"Pick region?"}]', '[]', 0, 0,
		          'pending', '', '', '', '', ?, ?, '')`,
		now.Format(time.RFC3339Nano), now.Add(time.Hour).Format(time.RFC3339Nano)); err != nil {
		t.Fatalf("insert clarification: %v", err)
	}

	fg.set(phoneA.ID, true)
	if err := notifier.NotifyApprovalCard(ctx, card, ""); err != nil {
		t.Fatalf("NotifyApprovalCard tg owner_actor: %v", err)
	}
	if err := notifier.NotifyClarification(ctx, &durable.PendingClarification{
		TokenID:       "clar-tg-actor",
		SessionID:     "sess-tg",
		OwnerActor:    "123456789",
		QuestionsJSON: `[{"id":"q1","prompt":"Pick region?"}]`,
		ExpiresAt:     now.Add(time.Hour),
	}, ""); err != nil {
		t.Fatalf("NotifyClarification tg owner_actor: %v", err)
	}
	if err := disp.ProcessOnce(ctx); err != nil {
		t.Fatalf("ProcessOnce initial: %v", err)
	}
	initial := capSender.drain()
	gotPhoneB := map[string]bool{}
	for _, c := range initial {
		if c.deviceID == rig.phoneB.ID {
			gotPhoneB[c.payload.Ref] = true
		}
		if c.deviceID == phoneA.ID {
			t.Fatalf("foreground phoneA must not receive initial push: %+v", c)
		}
	}
	if !gotPhoneB["tok-tg-actor"] || !gotPhoneB["clar-tg-actor"] {
		t.Fatalf("Telegram numeric owner_actor failed to deliver initial push to owner phoneB: %+v", initial)
	}

	fg.set(phoneA.ID, false)
	notifier.NotifyOpenItemsForBackgroundedPhone(ctx, principal.OwnerID, phoneA.ID)
	if err := disp.ProcessOnce(ctx); err != nil {
		t.Fatalf("ProcessOnce catchup: %v", err)
	}
	catchup := capSender.drain()
	gotPhoneA := map[string]bool{}
	for _, c := range catchup {
		if c.deviceID == phoneA.ID {
			gotPhoneA[c.payload.Ref] = true
		}
	}
	if !gotPhoneA["tok-tg-actor"] || !gotPhoneA["clar-tg-actor"] {
		t.Fatalf("backgrounded phoneA catch-up missed Telegram-origin open items: %+v", catchup)
	}
}

func TestDeviceGrantExcludesRequestingDeviceAndTitleSecretFallsBack(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	now := time.Date(2026, 12, 25, 6, 0, 0, 0, time.UTC)
	rig := setupUnifiedNotifyRig(t, now)
	db, disp, notifier, capSender, phoneA, phoneB := rig.db, rig.disp, rig.notifier, rig.capSender, rig.phoneA, rig.phoneB

	if err := rig.store.ClearDevicePush(ctx, phoneB.ID); err != nil {
		t.Fatalf("clear phoneB push: %v", err)
	}
	argsJSON := `{"device_id":"` + phoneA.ID + `","grant_request_id":"gr-1","requested_capabilities":["nodes"]}`
	if err := notifier.NotifyApprovalCard(ctx, &durable.ApprovalCard{
		TokenID:           "tok-grant-single",
		Kind:              durable.ApprovalKindDeviceGrant,
		FullArgumentsText: &argsJSON,
		OwnerActor:        principal.OwnerID,
		ExpiresAt:         now.Add(time.Hour),
	}, ""); err != nil {
		t.Fatalf("NotifyApprovalCard device_grant: %v", err)
	}
	if err := disp.ProcessOnce(ctx); err != nil {
		t.Fatalf("ProcessOnce device_grant: %v", err)
	}
	if got := capSender.drain(); len(got) != 0 {
		t.Fatalf("requesting phoneA must be excluded from its own device_grant push, got %+v", got)
	}
	if len(*rig.fbMsgs) != 1 || (*rig.fbMsgs)[0].RefID != "tok-grant-single" {
		t.Fatalf("expected immediate messenger fallback when only phone is excluded on device_grant, got %+v", *rig.fbMsgs)
	}

	sessSvc := turnstore.NewSessionService(db)
	if err := sessSvc.Create(ctx, &turn.Session{
		ID:        "sess-secret-title",
		OwnerID:   principal.OwnerID,
		AgentID:   "main",
		Title:     "ghp_1234567890abcdef1234567890abcdef1234",
		Origin:    string(turn.OriginApp),
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("create secret-title session: %v", err)
	}
	hook := longJobPushOutcomeHook{notifier: notifier}
	tStart := now.Add(-5 * time.Minute)
	if err := hook.AfterTurnOutcome(ctx, &turn.TurnRequest{
		TurnID:         "turn-secret-title",
		SessionID:      "sess-secret-title",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginApp,
	}, turn.Outcome{TerminalKind: turn.EventKindTurnCompleted}, []turn.Event{
		{ID: "es1", SessionID: "sess-secret-title", TurnID: "turn-secret-title", Kind: turn.EventKindTurnAccepted, CreatedAt: tStart},
		{ID: "es2", SessionID: "sess-secret-title", TurnID: "turn-secret-title", Kind: turn.EventKindMessageCompleted, Payload: json.RawMessage(`{"text":"All done."}`), CreatedAt: tStart.Add(2 * time.Minute)},
	}); err != nil {
		t.Fatalf("AfterTurnOutcome secret title: %v", err)
	}
	if err := disp.ProcessOnce(ctx); err != nil {
		t.Fatalf("ProcessOnce secret title: %v", err)
	}
	gotTitle := capSender.drain()
	if len(gotTitle) != 1 || gotTitle[0].payload.Title != "Aura is done" {
		t.Fatalf("secret-matching chat title must fall back to generic non-empty title, got %+v", gotTitle)
	}

	if err := sessSvc.Create(ctx, &turn.Session{
		ID:        "sess-ask-title",
		OwnerID:   principal.OwnerID,
		AgentID:   "main",
		Title:     "Deploy scripts",
		Origin:    string(turn.OriginApp),
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("create ask-title session: %v", err)
	}
	if err := notifier.NotifyApprovalCard(ctx, &durable.ApprovalCard{
		TokenID:    "tok-ask-title",
		Kind:       durable.ApprovalKindTurn,
		SessionID:  "sess-ask-title",
		ToolName:   "shell_exec",
		AskJSON:    `{"title":"Run a command on this computer?","detail":"ls -la"}`,
		OwnerActor: principal.OwnerID,
		ExpiresAt:  now.Add(time.Hour),
	}, ""); err != nil {
		t.Fatalf("NotifyApprovalCard ask.title: %v", err)
	}
	if err := disp.ProcessOnce(ctx); err != nil {
		t.Fatalf("ProcessOnce ask.title: %v", err)
	}
	gotAsk := capSender.drain()
	if len(gotAsk) != 1 || gotAsk[0].payload.Title != "Aura needs your OK" || gotAsk[0].payload.Text != "Run a command on this computer?, in Deploy scripts" {
		t.Fatalf("expected ask.title used in place of tool label, got %+v", gotAsk)
	}
}
