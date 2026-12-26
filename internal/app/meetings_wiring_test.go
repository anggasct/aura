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
	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/durable"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/speech"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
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
