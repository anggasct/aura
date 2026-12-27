package app

import (
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
	"time"

	appconfig "github.com/anggasct/aura/internal/app/config"
	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/modules/broadcast"
	"github.com/anggasct/aura/internal/modules/schedule"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/durable"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/relayproto"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func seedPairedPushDevice(t *testing.T, db *sql.DB, store *appdevice.Store, clock durable.Clock) string {
	t.Helper()
	ctx := t.Context()
	setupCode, _, err := store.CreatePairingCode(ctx, principal.OwnerID, "cli:owner")
	if err != nil {
		t.Fatalf("CreatePairingCode: %v", err)
	}
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	redeemed, err := store.RedeemPairingCode(ctx, &appdevice.RedeemPairingRequest{
		SetupCode:             setupCode,
		DeviceName:            "Phone",
		Platform:              appdevice.PlatformAndroid,
		PublicKeyAlg:          appdevice.KeyAlgEd25519,
		PublicKeyB64:          base64.StdEncoding.EncodeToString(pub),
		RequestedCapabilities: []string{appdevice.CapabilityChat, appdevice.CapabilityNotifications},
	})
	if err != nil {
		t.Fatalf("RedeemPairingCode: %v", err)
	}
	resolver := durablesqlite.NewApprovalResolverWithOptions(&durablesqlite.ApprovalResolverOptions{
		DB:             db,
		Clock:          clock,
		UnlockVerifier: store,
		SettlementHook: store,
	})
	if _, err := resolver.Resolve(ctx, &durable.ResolveApprovalCardRequest{
		TokenID:         redeemed.ApprovalCard.TokenID,
		Action:          durable.ApprovalActionApprove,
		Channel:         durable.ApprovalChannelDiscord,
		Actor:           principal.OwnerID,
		ArgumentsDigest: redeemed.ApprovalCard.ArgumentsDigest,
		CheckDigest:     true,
	}); err != nil {
		t.Fatalf("Resolve pairing approval: %v", err)
	}
	claimed, err := store.ClaimPairingStatus(ctx, redeemed.Request.ID, redeemed.PollToken)
	if err != nil {
		t.Fatalf("ClaimPairingStatus: %v", err)
	}
	pushPriv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate p256 key: %v", err)
	}
	pushAuth := make([]byte, relayproto.PushAuthSecretBytes)
	if _, err := rand.Read(pushAuth); err != nil {
		t.Fatalf("generate auth secret: %v", err)
	}
	if _, err := store.UpsertDevicePush(ctx, &appdevice.UpsertDevicePushRequest{
		DeviceID: claimed.DeviceID,
		Provider: appdevice.PushProviderFCM,
		Target:   "fcm-tok-app-bcst",
		P256DH:   base64.RawURLEncoding.EncodeToString(pushPriv.PublicKey().Bytes()),
		Auth:     base64.RawURLEncoding.EncodeToString(pushAuth),
	}, nil); err != nil {
		t.Fatalf("UpsertDevicePush: %v", err)
	}
	return claimed.DeviceID
}

func TestAppBroadcastSenderDeliversWSFrameAndEnqueuesPush(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := sqlitetest.OpenMigrated(t, Schemas()...)
	identity, err := appdevice.LoadOrCreateIdentity(t.TempDir())
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	clk := durable.RealClock()
	store := appdevice.NewStore(&appdevice.StoreOptions{
		DB:            db,
		Identity:      identity,
		ApprovalCards: durablesqlite.NewApprovalCardStore(db),
		Clock:         clk.Now,
	})
	deviceID := seedPairedPushDevice(t, db, store, clk)
	pushDispatcher := appdevice.NewPushDispatcher(&appdevice.PushDispatcherOptions{
		DB:    db,
		Store: store,
		Clock: clk.Now,
	})
	hub := turn.NewSessionHub(turn.SessionHubOptions{})
	sub := hub.Subscribe(ctx, principal.OwnerID, "", 0)
	t.Cleanup(sub.Close)
	<-sub.Frames()

	cfg := &appconfig.Config{}
	cfg.Channels.App.Enabled = true
	senders := buildBroadcastSenders(cfg, nil, nil, nil, &appBroadcastDeps{
		hub:    hub,
		push:   func() *appdevice.PushDispatcher { return pushDispatcher },
		now:    clk.Now,
		logger: slog.New(slog.DiscardHandler),
	})
	sender, ok := senders[appchannel.CommandChannel]
	if !ok {
		t.Fatal("buildBroadcastSenders did not register app sender")
	}

	outcome, err := sender.Send(ctx, &broadcast.SendRequest{
		Route:            broadcast.Route{Source: appchannel.CommandChannel, Instance: "owner"},
		Text:             "Morning cron summary: all checks green.",
		SessionID:        "broadcast:default",
		IdempotencyKey:   "bcst:bcst_app_1:a1",
		Tainted:          true,
		ItemID:           "bcst_app_1",
		Producer:         "cron",
		Priority:         broadcast.PriorityWarning,
		DestinationAlias: "default",
		OriginKey:        "cron:occ_1",
	})
	if err != nil || !outcome.Succeeded || outcome.Ambiguous {
		t.Fatalf("Send = (%+v, %v), want succeeded", outcome, err)
	}

	select {
	case frame := <-sub.Frames():
		if frame.Stream != turn.HubStreamActivity || frame.Type != appchannel.ActivityFrameBroadcastDelivered {
			t.Fatalf("frame = %s/%s, want activity/%s", frame.Stream, frame.Type, appchannel.ActivityFrameBroadcastDelivered)
		}
		var payload appchannel.BroadcastDeliveredPayload
		if err := json.Unmarshal(frame.Payload, &payload); err != nil {
			t.Fatalf("unmarshal payload: %v", err)
		}
		if payload.ID != "bcst_app_1" || payload.Producer != "cron" || payload.Priority != broadcast.PriorityWarning ||
			payload.DestinationAlias != "default" || payload.OriginKey != "cron:occ_1" ||
			payload.Text != "Morning cron summary: all checks green." || !payload.Tainted {
			t.Fatalf("unexpected payload: %+v", payload)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for broadcast.delivered frame")
	}

	var eventType, refID, priority, collapseKey, gotDeviceID string
	if err := db.QueryRowContext(ctx,
		`SELECT device_id, event_type, ref_id, priority, collapse_key FROM app_push_delivery LIMIT 1`,
	).Scan(&gotDeviceID, &eventType, &refID, &priority, &collapseKey); err != nil {
		t.Fatalf("query app_push_delivery: %v", err)
	}
	if gotDeviceID != deviceID || eventType != appdevice.PushEventProactiveAlert || refID != "bcst_app_1" ||
		priority != appdevice.PushPriorityTimeSensitive || collapseKey != "broadcast:bcst_app_1" {
		t.Fatalf("push row = (%q,%q,%q,%q,%q), want (%q,%q,bcst_app_1,%q,broadcast:bcst_app_1)",
			gotDeviceID, eventType, refID, priority, collapseKey, deviceID, appdevice.PushEventProactiveAlert, appdevice.PushPriorityTimeSensitive)
	}
}

func TestAppBroadcastSenderRejectsInvalidInputsAndFallbackSkipsAppSelfLoop(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	hub := turn.NewSessionHub(turn.SessionHubOptions{})
	sender := &appBroadcastSender{hub: hub}

	cases := []struct {
		name string
		req  *broadcast.SendRequest
		code broadcast.ErrorCode
	}{
		{
			name: "nil request",
			req:  nil,
			code: broadcast.ErrorCodeInvalidArgument,
		},
		{
			name: "blank text",
			req:  &broadcast.SendRequest{Route: broadcast.Route{Source: "app"}, Text: "   "},
			code: broadcast.ErrorCodeInvalidArgument,
		},
		{
			name: "unsupported instance",
			req:  &broadcast.SendRequest{Route: broadcast.Route{Source: "app", Instance: "other"}, Text: "hi"},
			code: broadcast.ErrorCodeInvalidArgument,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := sender.Send(ctx, tc.req)
			if !fault.HasCode(err, tc.code) {
				t.Fatalf("Send err = %v, want code %s", err, tc.code)
			}
		})
	}

	if _, err := (&appBroadcastSender{}).Send(ctx, &broadcast.SendRequest{Route: broadcast.Route{Source: "app"}, Text: "hi"}); !fault.HasCode(err, broadcast.ErrorCodeChannelUnknown) {
		t.Fatalf("nil hub Send err = %v, want channel_unknown", err)
	}

	db := sqlitetest.OpenMigrated(t, Schemas()...)
	bStore, err := broadcast.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	bcaster, err := broadcast.NewBroadcaster(
		broadcast.Policy{
			Destinations:   map[string]string{"default": "app"},
			MaxDigestItems: 10,
			MaxDigestBytes: 4096,
		},
		fixedBroadcastChannels{"app": true},
		bStore,
		nil,
		nil,
	)
	if err != nil {
		t.Fatalf("NewBroadcaster: %v", err)
	}
	fb := &broadcastFallbackNotifier{broadcaster: bcaster, ownerDestination: "default"}
	if err := fb.NotifyOwnerFallback(ctx, &appdevice.FallbackMessage{EventType: appdevice.PushEventApproval, RefID: "apr_1", Priority: appdevice.PushPriorityUrgent, Title: "Aura needs your OK"}); err != nil {
		t.Fatalf("NotifyOwnerFallback: %v", err)
	}
	items, err := bStore.ListItems(ctx, nil, 10)
	if err != nil {
		t.Fatalf("ListItems: %v", err)
	}
	if len(items) != 0 {
		t.Fatalf("fallback submitted %d items back to app channel, want 0", len(items))
	}

	var chs appconfig.Channels
	if (cliBroadcastChannels{channels: &chs}).Registered(appchannel.CommandChannel) {
		t.Fatal("disabled app channel reported registered")
	}
	chs.App.Enabled = true
	if !(cliBroadcastChannels{channels: &chs}).Registered(appchannel.CommandChannel) {
		t.Fatal("enabled app channel not reported registered")
	}
}

func TestCronRunsIncludesSummaryForOwnerAndHidesForAgent(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := sqlitetest.OpenMigrated(t, Schemas()...)
	schedStore, err := schedule.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("schedule.NewSQLiteStore: %v", err)
	}
	schedSvc, err := schedule.NewService(schedStore)
	if err != nil {
		t.Fatalf("schedule.NewService: %v", err)
	}
	bStore, err := broadcast.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("broadcast.NewSQLiteStore: %v", err)
	}
	sessions := turnstore.NewSessionService(db)
	ops, err := schedule.NewOperations(&schedule.OperationDeps{
		Config:     schedule.Default(),
		Store:      schedStore,
		Service:    schedSvc,
		RunOutputs: &cronRunOutputReader{broadcasts: bStore, sessions: sessions},
	})
	if err != nil {
		t.Fatalf("schedule.NewOperations: %v", err)
	}
	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: []operation.Catalog{schedule.Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding {
			return ops.Bindings()
		},
	})
	reg := rig.Registry

	job, err := schedSvc.Create(ctx, &schedule.JobSpec{
		Name: "morning-brief", CronExpression: "0 8 * * *", Timezone: "UTC", Prompt: "summarize",
		Context: schedule.ContextFull, OriginChannel: "app", OriginDestination: "default", OverlapPolicy: schedule.OverlapSkip,
	})
	if err != nil {
		t.Fatalf("Create job: %v", err)
	}
	t1 := time.Date(2026, 9, 20, 8, 0, 0, 0, time.UTC)
	occ := schedule.Occurrence{
		ID: "occ-brief-1", JobID: job.ID, JobVersion: job.Version,
		ScheduledForUTC: t1, State: schedule.OccurrenceFired, CreatedAt: t1, UpdatedAt: t1,
	}
	if err := schedStore.RecordFire(ctx, &occ); err != nil {
		t.Fatalf("RecordFire: %v", err)
	}
	if err := schedStore.SettleOccurrence(ctx, occ.ID, schedule.OccurrenceCompleted, "turn-brief-1", "", "", t1.Add(12*time.Second)); err != nil {
		t.Fatalf("SettleOccurrence: %v", err)
	}
	if _, _, err := bStore.Insert(ctx, &broadcast.ItemRecord{
		ID:               "bcst_cron_1",
		Producer:         "cron",
		IdempotencyKey:   "cron:" + occ.ID,
		ContentDigest:    "dig1",
		Priority:         broadcast.PriorityInfo,
		DestinationAlias: "default",
		ContentJSON:      `{"text":"Morning brief: 2 PRs ready for review."}`,
		State:            broadcast.StateSucceeded,
		NotBefore:        t1,
		CreatedAt:        t1,
		UpdatedAt:        t1,
	}); err != nil {
		t.Fatalf("Insert broadcast_item: %v", err)
	}

	input := json.RawMessage(`{"id":"` + job.ID + `"}`)
	ownerRes, err := reg.Invoke(ctx, "cron.runs", &operation.Call{
		Caller: operation.Caller{Surface: operation.SurfaceChat, PrincipalID: principal.OwnerID, Class: principal.ClassOwner, Direct: true},
		Input:  input,
	})
	if err != nil {
		t.Fatalf("cron.runs owner: %v", err)
	}
	var ownerPayload struct {
		Rows []struct {
			ID         string `json:"id"`
			State      string `json:"state"`
			Summary    string `json:"summary"`
			FinishedAt string `json:"finished_at"`
		} `json:"rows"`
	}
	if err := json.Unmarshal(ownerRes.Data, &ownerPayload); err != nil {
		t.Fatalf("decode owner runs: %v", err)
	}
	if len(ownerPayload.Rows) != 1 || ownerPayload.Rows[0].Summary != "Morning brief: 2 PRs ready for review." || ownerPayload.Rows[0].FinishedAt == "" {
		t.Fatalf("owner runs = %+v, want summary and finished_at", ownerPayload.Rows)
	}

	agentOutcome := rig.Execute(ctx, operationtest.RequestFor("aura_cron_runs", input, "runs-agent-1"))
	if agentOutcome.Class != "ok" {
		t.Fatalf("aura_cron_runs agent outcome = %+v, want ok", agentOutcome)
	}
	if strings.Contains(agentOutcome.Output, "Morning brief: 2 PRs ready for review.") {
		t.Fatalf("agent aura_cron_runs output leaked summary: %s", agentOutcome.Output)
	}
}
