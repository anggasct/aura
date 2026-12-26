package app

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	appconfig "github.com/anggasct/aura/internal/app/config"
	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/modules/inbox"
	"github.com/anggasct/aura/internal/modules/meetings"
	"github.com/anggasct/aura/internal/modules/nodes"
	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/capability/capabilitytest"
	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/durable"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/privacy"
	"github.com/anggasct/aura/internal/platform/speech"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type stubSpeechPort struct {
	text string
}

func (s *stubSpeechPort) Transcribe(_ context.Context, _ *speech.AudioSource, opts *speech.TranscribeOptions) (*speech.Transcript, error) {
	conf := 0.95
	prov := ""
	if opts != nil {
		prov = opts.ProviderID
	}
	return &speech.Transcript{Text: s.text, Confidence: &conf, ProviderID: prov}, nil
}

func TestMeetingsProductionPortsApprovalCardHotReloadUsageLogAndInboxUpdate(t *testing.T) {
	db := sqlitetest.OpenMigrated(t, Schemas()...)
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	cfg := appconfig.Default()
	cfg.Meetings.Enabled = false
	cfg.Meetings.LocalSTTProvider = "whisper-local"
	cfg.Meetings.DefaultRetention = configkit.Duration(5 * 24 * time.Hour)
	cfg.Speech.Providers["whisper-local"] = speech.ProviderConfig{
		Protocol:             speech.ProtocolOpenAIAudioCompat,
		BaseURL:              "http://127.0.0.1:8080/v1",
		STTModel:             "whisper-1",
		Auth:                 speech.AuthNone,
		AllowPrivateEndpoint: true,
	}
	var liveCfg atomic.Pointer[appconfig.Config]
	liveCfg.Store(&cfg)

	nodesStore, err := nodes.NewStore(db, nodes.StoreOptions{Clock: clock})
	if err != nil {
		t.Fatalf("nodes.NewStore: %v", err)
	}
	nodesSvc, err := nodes.NewService(&nodes.ServiceOptions{
		Config: nodes.Default(),
		Store:  nodesStore,
		Clock:  clock,
		Logger: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("nodes.NewService: %v", err)
	}
	approvalCards := durablesqlite.NewApprovalCardStore(db)
	hub := turn.NewSessionHub(turn.SessionHubOptions{})

	mod, err := buildMeetingsModule(&meetingsModuleWiring{
		cfg:           &cfg,
		liveCfg:       &liveCfg,
		db:            db,
		stt:           &stubSpeechPort{text: "hello"},
		hub:           hub,
		nodesSvc:      nodesSvc,
		approvalCards: approvalCards,
		now:           clock,
		logger:        slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("buildMeetingsModule: %v", err)
	}

	svc := mod.Service()
	disc := svc.GetDisclosure(t.Context(), false, "en")
	if _, err := svc.StartMeeting(t.Context(), &meetings.StartMeetingRequest{
		OwnerID:          principal.OwnerID,
		Title:            "Disabled Start",
		CaptureMode:      meetings.CaptureModeLocalDevice,
		ListenerKind:     meetings.ListenerKindBrowser,
		ListenerDeviceID: "dev-browser-1",
		Consent: meetings.ConsentAttestation{
			JurisdictionMode:     meetings.JurisdictionAllParty,
			ParticipantsNotified: true,
			AllPartyConfirmed:    true,
			DisclosureMethod:     meetings.DisclosureVerbalRoom,
			DisclosureHash:       disc.DisclosureHash,
			DisclosureLocale:     "en",
		},
	}); !fault.HasCode(err, meetings.ErrorCodeDisabled) {
		t.Fatalf("expected ErrorCodeDisabled before hot reload, got %v", err)
	}

	cfgEnabled := cfg
	cfgEnabled.Meetings.Enabled = true
	liveCfg.Store(&cfgEnabled)
	reloadHook := meetingsReloadHook{mod: mod, stt: &stubSpeechPort{text: "hello"}}
	if err := reloadHook.ApplyConfig(t.Context(), &cfgEnabled); err != nil {
		t.Fatalf("meetingsReloadHook.ApplyConfig: %v", err)
	}

	m, err := svc.StartMeeting(t.Context(), &meetings.StartMeetingRequest{
		OwnerID:          principal.OwnerID,
		Title:            "Hot Enabled Sync",
		CaptureMode:      meetings.CaptureModeLocalDevice,
		ListenerKind:     meetings.ListenerKindBrowser,
		ListenerDeviceID: "dev-browser-1",
		Consent: meetings.ConsentAttestation{
			JurisdictionMode:     meetings.JurisdictionAllParty,
			ParticipantsNotified: true,
			AllPartyConfirmed:    true,
			DisclosureMethod:     meetings.DisclosureVerbalRoom,
			DisclosureHash:       disc.DisclosureHash,
			DisclosureLocale:     "en",
		},
	})
	if err != nil {
		t.Fatalf("StartMeeting after hot reload: %v", err)
	}

	draft := &meetings.FollowUpDraft{
		ID:             "mfd_prod_1",
		MeetingID:      m.ID,
		Kind:           meetings.FollowUpEmail,
		IsExternalSink: true,
		Status:         meetings.FollowUpStatusDraft,
		Title:          "Send Recap",
		Recipients:     []string{"bob@example.com"},
		Payload:        json.RawMessage(`{"subject":"Recap","body":"Exact body text"}`),
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	if err := mod.Store().InsertFollowUpDraft(t.Context(), draft); err != nil {
		t.Fatalf("InsertFollowUpDraft: %v", err)
	}
	receipt, err := svc.RequestFollowUpSendApproval(t.Context(), principal.OwnerID, m.ID, draft.ID)
	if err != nil {
		t.Fatalf("RequestFollowUpSendApproval: %v", err)
	}
	card, ok, err := approvalCards.GetCardByToken(t.Context(), receipt.TokenID)
	if err != nil || !ok || card == nil {
		t.Fatalf("expected durable_approval_card created, ok=%v err=%v", ok, err)
	}
	if !card.FreshApproval || card.StandingAllowed || !card.RequiresAppUnlock() || card.ArgumentsDigest != receipt.PayloadSHA256 {
		t.Fatalf("approval card missing FreshApproval/NoStandingGrant/RequiresAppUnlock/ArgumentsDigest: %+v", card)
	}

	newBody := "Changed body text"
	if _, err := svc.UpdateFollowUpDraft(t.Context(), principal.OwnerID, m.ID, draft.ID, &meetings.UpdateFollowUpDraftRequest{
		Body: &newBody,
	}); err != nil {
		t.Fatalf("UpdateFollowUpDraft: %v", err)
	}
	cancelledCard, ok, err := approvalCards.GetCardByToken(t.Context(), receipt.TokenID)
	if err != nil || !ok || cancelledCard.State != durable.ApprovalCardStateCancelled {
		t.Fatalf("expected prior durable_approval_card cancelled after draft edit, got state=%q err=%v", cancelledCard.State, err)
	}

	now = now.Add(3 * 24 * time.Hour)
	notified, err := svc.NotifyExpiringMeetings(t.Context())
	if err != nil || notified != 1 {
		t.Fatalf("expected 1 expiry notification, got %d err=%v", notified, err)
	}
	inboxSvc, _, inboxCleanup, err := buildAppInbox(&inboxWiringDeps{
		db:    db,
		hub:   hub,
		clock: clock,
	})
	if err != nil {
		t.Fatalf("buildAppInbox: %v", err)
	}
	defer inboxCleanup()

	updatesResp, err := inboxSvc.Open(t.Context(), appchannel.InboxListRequest{
		OwnerID: principal.OwnerID,
		View:    inbox.ViewUpdates,
		Limit:   20,
	})
	if err != nil {
		t.Fatalf("inboxSvc.Open(updates): %v", err)
	}
	if len(updatesResp.Items) != 1 || updatesResp.Items[0].Kind != inbox.KindMeetingExpiring || updatesResp.Items[0].MeetingExpiring == nil || updatesResp.Items[0].MeetingExpiring.MeetingID != m.ID {
		t.Fatalf("expected meeting_expiring update in Inbox, got %+v", updatesResp.Items)
	}

	ts := now.Format(time.RFC3339Nano)
	expTS := now.Add(30 * 24 * time.Hour).Format(time.RFC3339Nano)
	if _, err := db.ExecContext(t.Context(), `
		INSERT INTO app_device (
			id, owner_id, principal_id, principal_class, name, platform,
			public_key_alg, public_key_b64, capabilities_json, secret_sha256,
			paired_at, last_seen_at, idle_expires_at
		) VALUES ('devnode00009', ?, ?, 'owner', 'Phone', 'android',
		          'ed25519', 'AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=', '["nodes"]', ?, ?, ?, ?)`,
		principal.OwnerID, principal.OwnerID, strings.Repeat("a", 64), ts, ts, expTS); err != nil {
		t.Fatalf("seed app_device: %v", err)
	}
	if err := nodesStore.SeedPairedNode(t.Context(), "devnode00009", principal.OwnerID, "android", nodes.RoleCompanion, ""); err != nil {
		t.Fatalf("SeedPairedNode: %v", err)
	}
	if _, err := nodesStore.RecordUsageLog(t.Context(), &nodes.UsageLogRecord{
		OwnerID:         principal.OwnerID,
		DeviceID:        "devnode00009",
		CapabilityID:    nodes.CapAudioMeetingCapture,
		Action:          "start",
		SessionID:       "meeting:" + m.ID,
		Status:          "succeeded",
		SummaryRedacted: "started " + m.ID,
	}); err != nil {
		t.Fatalf("seed device_node_usage_log: %v", err)
	}

	if _, err := svc.EraseMeetingWithResult(t.Context(), principal.OwnerID, m.ID); err != nil {
		t.Fatalf("EraseMeetingWithResult: %v", err)
	}
	logs, err := nodesStore.ListUsageLogs(t.Context(), nodes.UsageLogFilter{OwnerID: principal.OwnerID, Limit: 10})
	if err != nil || len(logs) != 1 {
		t.Fatalf("ListUsageLogs after erase: logs=%+v err=%v", logs, err)
	}
	if logs[0].SessionID != "" || strings.Contains(logs[0].SummaryRedacted, m.ID) || logs[0].SummaryRedacted != "erased" {
		t.Fatalf("expected device_node_usage_log anonymized after erase, got %+v", logs[0])
	}
}

type testUnlockVerifier struct{}

func (testUnlockVerifier) VerifyAndConsume(context.Context, *durable.ApprovalUnlockVerifyRequest) error {
	return nil
}

type testDurableClock func() time.Time

func (f testDurableClock) Now() time.Time { return f() }

func (f testDurableClock) Timer(d time.Duration) <-chan time.Time { return time.NewTimer(d).C }

func TestMeetingsFollowUpApprovalOutsideTxRealToolBrokerAndInboxDoneKind(t *testing.T) {
	db := sqlitetest.OpenMigrated(t, Schemas()...)
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	cfg := appconfig.Default()
	cfg.Meetings.Enabled = true
	cfg.Meetings.LocalSTTProvider = "whisper-local"
	cfg.Speech.Providers["whisper-local"] = speech.ProviderConfig{
		Protocol:             speech.ProtocolOpenAIAudioCompat,
		BaseURL:              "http://127.0.0.1:8080/v1",
		STTModel:             "whisper-1",
		Auth:                 speech.AuthNone,
		AllowPrivateEndpoint: true,
	}
	var liveCfg atomic.Pointer[appconfig.Config]
	liveCfg.Store(&cfg)

	journal, err := effect.NewJournal(db, effect.Options{Turns: turnstore.NewTurnStore(db)})
	if err != nil {
		t.Fatalf("effect.NewJournal: %v", err)
	}
	effects, err := effect.NewExecutor(journal)
	if err != nil {
		t.Fatalf("effect.NewExecutor: %v", err)
	}
	broker, err := toolbroker.New(&toolbroker.Options{
		HostCapabilities: capabilitytest.Host(t),
		Effects:          effects,
		ApprovalDecider: func(context.Context, *toolbroker.ApprovalPrompt) (bool, error) {
			t.Error("pre-approved meeting follow-up must not trigger a second approval prompt")
			return false, nil
		},
	})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}

	var inApprovalTx atomic.Bool
	var emailCalls atomic.Int32
	var calledInsideTx atomic.Bool
	if err := broker.RegisterTool(&tools.Definition{
		Name:             "email_send",
		Version:          tools.Version,
		Effectful:        true,
		RequiresApproval: true,
		Schema:           json.RawMessage(`{"type":"object"}`),
		Validator:        func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil },
	}, func(_ context.Context, _ *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
		if inApprovalTx.Load() {
			calledInsideTx.Store(true)
		}
		emailCalls.Add(1)
		return toolbroker.ToolResult{Output: json.RawMessage(`{"sent":true}`)}, nil
	}, &approval.Rule{
		ToolName:         "email_send",
		ToolVersion:      tools.Version,
		RequiresApproval: true,
	}); err != nil {
		t.Fatalf("broker.RegisterTool: %v", err)
	}

	rtOpts := durablesqlite.HostOptions(db, slog.New(slog.DiscardHandler), 20*time.Millisecond)
	rt, err := durablesqlite.New(rtOpts)
	if err != nil {
		t.Fatalf("durablesqlite.New: %v", err)
	}
	approvalCards := durablesqlite.NewApprovalCardStore(db)
	hub := turn.NewSessionHub(turn.SessionHubOptions{})

	mod, err := buildMeetingsModule(&meetingsModuleWiring{
		cfg:            &cfg,
		liveCfg:        &liveCfg,
		db:             db,
		stt:            &stubSpeechPort{text: "hello"},
		hub:            hub,
		broker:         broker,
		approvalCards:  approvalCards,
		durableRuntime: rt,
		now:            clock,
		logger:         slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("buildMeetingsModule: %v", err)
	}

	dispatchDone := make(chan error, 1)
	rt.RegisterHandler(meetings.FollowUpDispatchHandlerName, func(ctx context.Context, inv durable.Invocation) error {
		err := mod.HandleFollowUpDispatch(ctx, inv)
		select {
		case dispatchDone <- err:
		default:
		}
		return err
	})

	svc := mod.Service()
	disc := svc.GetDisclosure(t.Context(), false, "en")
	m, err := svc.StartMeeting(t.Context(), &meetings.StartMeetingRequest{
		OwnerID:          principal.OwnerID,
		Title:            "Approval Dispatch Flow",
		CaptureMode:      meetings.CaptureModeLocalDevice,
		ListenerKind:     meetings.ListenerKindBrowser,
		ListenerDeviceID: "dev-browser-1",
		Consent: meetings.ConsentAttestation{
			JurisdictionMode:     meetings.JurisdictionAllParty,
			ParticipantsNotified: true,
			AllPartyConfirmed:    true,
			DisclosureMethod:     meetings.DisclosureVerbalRoom,
			DisclosureHash:       disc.DisclosureHash,
			DisclosureLocale:     "en",
		},
	})
	if err != nil {
		t.Fatalf("StartMeeting: %v", err)
	}

	draft := &meetings.FollowUpDraft{
		ID:             "mfd_broker_1",
		MeetingID:      m.ID,
		Kind:           meetings.FollowUpEmail,
		IsExternalSink: true,
		Status:         meetings.FollowUpStatusDraft,
		Title:          "Send Recap",
		Recipients:     []string{"bob@example.com"},
		Payload:        json.RawMessage(`{"subject":"Recap","body":"Approved email body"}`),
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	if err := mod.Store().InsertFollowUpDraft(t.Context(), draft); err != nil {
		t.Fatalf("InsertFollowUpDraft: %v", err)
	}

	adapter := &appMeetingsServiceAdapter{svc: svc}
	rawReceipt, err := adapter.RequestFollowUpSend(t.Context(), principal.OwnerID, m.ID, draft.ID)
	if err != nil {
		t.Fatalf("adapter.RequestFollowUpSend: %v", err)
	}
	encoded, err := json.Marshal(rawReceipt)
	if err != nil {
		t.Fatalf("json.Marshal receipt: %v", err)
	}
	var wire map[string]any
	if err := json.Unmarshal(encoded, &wire); err != nil {
		t.Fatalf("json.Unmarshal receipt: %v", err)
	}
	tokenID, _ := wire["approval_token_id"].(string)
	payloadSHA, _ := wire["payload_sha256"].(string)
	if tokenID == "" || len(payloadSHA) != 64 {
		t.Fatalf("expected approval_token_id and 64-hex payload_sha256 on wire, got %s", string(encoded))
	}
	if _, legacyKey := wire["token_id"]; legacyKey {
		t.Fatalf("legacy token_id key must not appear on wire: %s", string(encoded))
	}

	resolver := durablesqlite.NewApprovalResolverWithOptions(&durablesqlite.ApprovalResolverOptions{
		DB:             db,
		Runtime:        rt,
		Clock:          testDurableClock(clock),
		UnlockVerifier: testUnlockVerifier{},
		SettlementHook: &meetingsApprovalHook{mod: mod},
	})

	inApprovalTx.Store(true)
	if _, err := resolver.Resolve(t.Context(), &durable.ResolveApprovalCardRequest{
		TokenID:     tokenID,
		Action:      durable.ApprovalActionApprove,
		Channel:     durable.ApprovalChannelApp,
		Actor:       principal.OwnerID,
		ResolvedBy:  principal.OwnerID,
		DeviceID:    "dev-browser-1",
		UnlockProof: &durable.ApprovalUnlockProof{},
	}); err != nil {
		t.Fatalf("resolver.Resolve: %v", err)
	}
	inApprovalTx.Store(false)

	if emailCalls.Load() != 0 || calledInsideTx.Load() {
		t.Fatalf("external tool must never execute inside approval SQLite tx: calls=%d insideTx=%v", emailCalls.Load(), calledInsideTx.Load())
	}
	storedAfterApprove, err := mod.Store().GetFollowUpDraft(t.Context(), principal.OwnerID, m.ID, draft.ID)
	if err != nil || storedAfterApprove.Status != meetings.FollowUpStatusApproved {
		t.Fatalf("expected draft status=approved immediately after tx commit, got %+v err=%v", storedAfterApprove, err)
	}

	hostCtx, hostCancel := context.WithCancel(t.Context())
	hostDone := make(chan struct{})
	go func() {
		defer close(hostDone)
		_ = rt.Run(hostCtx)
	}()
	defer func() {
		hostCancel()
		<-hostDone
	}()

	select {
	case dErr := <-dispatchDone:
		if dErr != nil {
			t.Fatalf("HandleFollowUpDispatch: %v", dErr)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for durable follow-up dispatch")
	}

	if emailCalls.Load() != 1 || calledInsideTx.Load() {
		t.Fatalf("expected email_send to execute exactly once outside tx, calls=%d insideTx=%v", emailCalls.Load(), calledInsideTx.Load())
	}
	storedAfterDispatch, err := mod.Store().GetFollowUpDraft(t.Context(), principal.OwnerID, m.ID, draft.ID)
	if err != nil || storedAfterDispatch.Status != meetings.FollowUpStatusApplied {
		t.Fatalf("expected draft status=applied after durable dispatch, got %+v err=%v", storedAfterDispatch, err)
	}

	inboxSvc, _, inboxCleanup, err := buildAppInbox(&inboxWiringDeps{
		db:    db,
		hub:   hub,
		clock: clock,
	})
	if err != nil {
		t.Fatalf("buildAppInbox: %v", err)
	}
	defer inboxCleanup()

	doneResp, err := inboxSvc.Open(t.Context(), appchannel.InboxListRequest{
		OwnerID: principal.OwnerID,
		View:    inbox.ViewDone,
		Limit:   20,
	})
	if err != nil {
		t.Fatalf("inboxSvc.Open(done): %v", err)
	}
	foundPermission := false
	for _, it := range doneResp.Items {
		if it.Kind == inbox.KindPermission && strings.Contains(it.ID, tokenID) {
			foundPermission = true
		}
	}
	if !foundPermission {
		t.Fatalf("expected settled meetings.followup-send card in inbox done view as KindPermission, got %+v", doneResp.Items)
	}
}

func TestMeetingsOperationsUnconditionallyBoundAndHotEnabled(t *testing.T) {
	db := sqlitetest.OpenMigrated(t, Schemas()...)
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	cfg := appconfig.Default()
	cfg.Meetings.Enabled = false
	cfg.Meetings.LocalSTTProvider = "whisper-local"
	cfg.Speech.Providers["whisper-local"] = speech.ProviderConfig{
		Protocol:             speech.ProtocolOpenAIAudioCompat,
		BaseURL:              "http://127.0.0.1:8080/v1",
		STTModel:             "whisper-1",
		Auth:                 speech.AuthNone,
		AllowPrivateEndpoint: true,
	}
	if !operationGroupEnabled(&cfg, meetings.GroupName) {
		t.Fatalf("operationGroupEnabled must return true for meetings even when meetings.enabled=false")
	}

	var liveCfg atomic.Pointer[appconfig.Config]
	liveCfg.Store(&cfg)
	mod, err := buildMeetingsModule(&meetingsModuleWiring{
		cfg:     &cfg,
		liveCfg: &liveCfg,
		db:      db,
		stt:     &stubSpeechPort{text: "hello"},
		now:     clock,
		logger:  slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("buildMeetingsModule: %v", err)
	}
	journal, err := effect.NewJournal(db, effect.Options{Turns: turnstore.NewTurnStore(db)})
	if err != nil {
		t.Fatalf("effect.NewJournal: %v", err)
	}
	effects, err := effect.NewExecutor(journal)
	if err != nil {
		t.Fatalf("effect.NewExecutor: %v", err)
	}
	broker, err := toolbroker.New(&toolbroker.Options{
		HostCapabilities: capabilitytest.Host(t),
		Effects:          effects,
	})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	reg, err := operation.NewRegistry([]operation.Catalog{meetings.Catalog()}, mod.Bindings(), &operation.Deps{
		DB:      db,
		Effects: effects,
		Tools:   broker,
	})
	if err != nil {
		t.Fatalf("operation.NewRegistry: %v", err)
	}

	caller := operation.Caller{
		Surface:     operation.SurfaceCLI,
		PrincipalID: principal.OwnerID,
		Class:       principal.ClassOwner,
		Direct:      true,
	}
	if _, err := reg.Invoke(t.Context(), "meetings.list", &operation.Call{
		Caller: caller,
		Input:  json.RawMessage(`{}`),
	}); err != nil {
		t.Fatalf("meetings.list must remain callable while meetings.enabled=false, got %v", err)
	}

	disc := mod.Service().GetDisclosure(t.Context(), false, "en")
	startParams, err := json.Marshal(map[string]any{
		"title":                 "Hot Enable Op",
		"capture_mode":          "local_device",
		"listener_kind":         "browser",
		"listener_device_id":    "dev-1",
		"jurisdiction_mode":     "all_party",
		"participants_notified": true,
		"all_party_confirmed":   true,
		"disclosure_method":     "verbal_room",
		"disclosure_hash":       disc.DisclosureHash,
		"disclosure_locale":     "en",
	})
	if err != nil {
		t.Fatalf("json.Marshal startParams: %v", err)
	}
	if _, err := reg.Invoke(t.Context(), "meetings.start", &operation.Call{
		Caller: caller,
		Input:  startParams,
	}); !fault.HasCode(err, meetings.ErrorCodeDisabled) {
		t.Fatalf("meetings.start must fail with ErrorCodeDisabled while disabled, got %v", err)
	}

	cfgEnabled := cfg
	cfgEnabled.Meetings.Enabled = true
	liveCfg.Store(&cfgEnabled)
	reloadHook := meetingsReloadHook{mod: mod, stt: &stubSpeechPort{text: "hello"}}
	if err := reloadHook.ApplyConfig(t.Context(), &cfgEnabled); err != nil {
		t.Fatalf("reloadHook.ApplyConfig: %v", err)
	}

	if _, err := reg.Invoke(t.Context(), "meetings.start", &operation.Call{
		Caller: caller,
		Input:  startParams,
	}); err != nil {
		t.Fatalf("meetings.start must succeed immediately after hot-enable with zero restart, got %v", err)
	}

	cfgLocalOnly := cfgEnabled
	cfgLocalOnly.Privacy.Mode = privacy.ModeLocalOnly
	liveCfg.Store(&cfgLocalOnly)
	if err := reloadHook.ApplyConfig(t.Context(), &cfgLocalOnly); err != nil {
		t.Fatalf("reloadHook.ApplyConfig local_only: %v", err)
	}
	if _, err := reg.Invoke(t.Context(), "meetings.start", &operation.Call{
		Caller: caller,
		Input:  startParams,
	}); !fault.HasCode(err, meetings.ErrorCodeLocalLLMMissing) {
		t.Fatalf("meetings.start must fail closed with ErrorCodeLocalLLMMissing after hot-switching privacy.mode=local_only, got %v", err)
	}
}
