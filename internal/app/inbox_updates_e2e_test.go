package app

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	appconfig "github.com/anggasct/aura/internal/app/config"
	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/modules/broadcast"
	"github.com/anggasct/aura/internal/modules/child"
	"github.com/anggasct/aura/internal/modules/goals"
	"github.com/anggasct/aura/internal/modules/inbox"
	"github.com/anggasct/aura/internal/modules/schedule"
	"github.com/anggasct/aura/internal/modules/selfimprove"
	"github.com/anggasct/aura/internal/modules/telephony"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/privacy"
	"github.com/anggasct/aura/internal/platform/secret"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type captureAppTurns struct {
	mu   sync.Mutex
	reqs []*turn.TurnRequest
}

func (c *captureAppTurns) Submit(_ context.Context, req *turn.TurnRequest) (appchannel.SubmitResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	cp := *req
	c.reqs = append(c.reqs, &cp)
	return appchannel.SubmitResult{TurnID: req.TurnID}, nil
}

func (c *captureAppTurns) Cancel(_ context.Context, _ string) (bool, error) { return false, nil }

func (c *captureAppTurns) HasActiveTurn(_ context.Context, _ string) (bool, error) {
	return false, nil
}

func TestAppInboxUpdatesNotifySeenAndAboutE2E(t *testing.T) {
	ctx := t.Context()
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "inbox_updates_e2e.db")
	sqlitetest.Seed(t, dbPath, Schemas()...)
	db, err := dbsqlite.Open(ctx, dbPath, dbsqlite.Options{})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	now := time.Date(2026, 12, 26, 15, 0, 0, 0, time.UTC)
	var clockMu sync.Mutex
	clock := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	advanceClock := func(d time.Duration) {
		clockMu.Lock()
		now = now.Add(d)
		clockMu.Unlock()
	}

	ss := turnstore.NewSessionService(db)
	ts := turnstore.NewTurnStore(db)
	ownerSess := &turn.Session{
		ID:      "main/app/e2e-updates-1",
		OwnerID: principal.OwnerID,
		AgentID: "main",
		Origin:  string(turn.OriginApp),
		Title:   "Quarterly Plan",
	}
	if err := ss.Create(ctx, ownerSess); err != nil {
		t.Fatalf("create owner session: %v", err)
	}

	vault := secret.New()
	vault.Set("api_token", "top-secret-api-token-999999")

	updateStore, err := inbox.NewUpdateStore(db, clock)
	if err != nil {
		t.Fatalf("NewUpdateStore: %v", err)
	}
	hooks := inbox.NewSourceHooks()
	sink := &inboxUpdateSinkAdapter{store: updateStore, hooks: hooks}

	devStore := appdevice.NewStore(&appdevice.StoreOptions{DB: db})
	disp := appdevice.NewPushDispatcher(&appdevice.PushDispatcherOptions{
		DB:        db,
		Store:     devStore,
		InboxSink: sink,
		Clock:     clock,
	})

	cfg := appconfig.Default()
	cfg.Privacy.Mode = privacy.ModeLocalOnly
	notifier := &ownerNotifier{
		db:        db,
		cfg:       &cfg,
		vault:     vault,
		sessions:  ss,
		inboxSink: sink,
		clock:     clock,
	}
	notifier.pushRef.Store(disp)

	if err := notifier.NotifyLongJobDone(ctx, &turn.TurnRequest{
		TurnID:         "turn-long-1",
		SessionID:      ownerSess.ID,
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginApp,
		AgentID:        "main",
	}, turn.Outcome{TerminalKind: turn.EventKindTurnCompleted}, []turn.Event{
		{
			Kind:      turn.EventKindTurnAccepted,
			CreatedAt: now.Add(-3 * time.Minute),
		},
		{
			Kind:      turn.EventKindMessageCompleted,
			CreatedAt: now,
			Payload:   json.RawMessage(`{"role":"assistant","text":"Finished analysis using top-secret-api-token-999999.\nSecond private detail line."}`),
		},
	}); err != nil {
		t.Fatalf("NotifyLongJobDone: %v", err)
	}

	advanceClock(time.Second)
	if err := notifier.NotifyTeamGroupChangesReady(ctx, principal.OwnerID, &appchannel.TeamGroup{
		ID:        "grp-1",
		SessionID: ownerSess.ID,
		Title:     "Refactored login flow",
		Round:     1,
	}); err != nil {
		t.Fatalf("NotifyTeamGroupChangesReady: %v", err)
	}

	advanceClock(time.Second)
	if err := notifier.NotifyTeamGroupPausedAtLimit(ctx, principal.OwnerID, &appchannel.TeamGroup{
		ID:        "grp-2",
		SessionID: ownerSess.ID,
		Title:     "Should stay out of updates",
		Round:     1,
	}); err != nil {
		t.Fatalf("NotifyTeamGroupPausedAtLimit: %v", err)
	}

	advanceClock(time.Second)
	if err := notifier.NotifyBackgroundWorkFailed(ctx, principal.OwnerID, &child.Run{
		ID:              "ch-fail-1",
		ParentSessionID: ownerSess.ID,
		TaskSummary:     "Build container image",
		ParentTainted:   true,
	}, "worker"); err != nil {
		t.Fatalf("NotifyBackgroundWorkFailed: %v", err)
	}

	advanceClock(time.Second)
	if err := notifier.NotifyBroadcastNotice(ctx, &broadcast.SendRequest{
		Producer:       "proactive",
		IdempotencyKey: "morning_brief:2026-12-26",
		Text:           "Good morning.\nCalendar: 2 meetings.\nTasks: 3 due.",
		Tainted:        true,
	}, "bcst-brief-1"); err != nil {
		t.Fatalf("NotifyBroadcastNotice brief: %v", err)
	}
	if err := notifier.NotifyBroadcastNotice(ctx, &broadcast.SendRequest{
		Producer:       "proactive",
		IdempotencyKey: "morning_brief:2026-12-26",
		Text:           "Duplicate brief should be ignored",
	}, "bcst-brief-1"); err != nil {
		t.Fatalf("NotifyBroadcastNotice duplicate: %v", err)
	}

	advanceClock(time.Second)
	if err := notifier.NotifyFailedUpdate(ctx, "upd-job-1"); err != nil {
		t.Fatalf("NotifyFailedUpdate: %v", err)
	}

	advanceClock(time.Second)
	goalNotifier := &broadcastGoalNotifier{appNotifier: notifier}
	if _, err := goalNotifier.Notify(ctx, &goals.NotifyRequest{
		IdempotencyKey: "goal:g1:completed:1",
		Title:          "Goal completed: Weekly report",
		Body:           "All milestones shipped cleanly.",
		GoalID:         "g1",
		SessionID:      ownerSess.ID,
		Outcome:        goals.StatusCompleted,
	}); err != nil {
		t.Fatalf("goalNotifier completed: %v", err)
	}
	advanceClock(time.Second)
	if _, err := goalNotifier.Notify(ctx, &goals.NotifyRequest{
		IdempotencyKey: "goal:g2:failed:1",
		Title:          "Goal failed: Sync invoices",
		Body:           "Upstream returned an error.",
		GoalID:         "g2",
		SessionID:      ownerSess.ID,
		Outcome:        goals.StatusFailed,
		Tainted:        true,
	}); err != nil {
		t.Fatalf("goalNotifier failed: %v", err)
	}

	advanceClock(time.Second)
	if err := notifier.NotifyImprovementFinished(ctx, &selfimprove.Proposal{
		ID:        "sip-1",
		Title:     "Faster calendar summaries",
		Rationale: "Reduced unnecessary lookups.",
		Status:    selfimprove.StatusPromoted,
	}); err != nil {
		t.Fatalf("NotifyImprovementFinished: %v", err)
	}

	if err := notifier.NotifyApprovalCard(ctx, &durable.ApprovalCard{
		TokenID:  "apr-excluded",
		ToolName: "exec",
		State:    durable.ApprovalCardStatePending,
	}, ""); err != nil {
		t.Fatalf("NotifyApprovalCard: %v", err)
	}
	if err := notifier.NotifyClarification(ctx, &durable.PendingClarification{
		TokenID: "clar-excluded",
		State:   durable.ClarificationStatePending,
	}, ""); err != nil {
		t.Fatalf("NotifyClarification: %v", err)
	}
	if err := notifier.NotifyIncomingCall(ctx, principal.OwnerID, &telephony.IncomingCallPush{
		CallID:      "call-excluded",
		CallerLabel: "Aura",
	}); err != nil {
		t.Fatalf("NotifyIncomingCall: %v", err)
	}

	schedStore, err := schedule.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("schedule.NewSQLiteStore: %v", err)
	}
	if err := schedStore.InsertJob(ctx, &schedule.Job{
		ID:                "sched-clean-1",
		Name:              "Clean nightly check",
		CronExpression:    "0 2 * * *",
		Timezone:          "UTC",
		Prompt:            "Check disk usage",
		Context:           "full",
		OriginChannel:     "app",
		OriginDestination: principal.OwnerID,
		OverlapPolicy:     schedule.OverlapSkip,
		State:             schedule.JobActive,
		Version:           1,
		CreatedAt:         now,
		UpdatedAt:         now,
		Tainted:           false,
	}); err != nil {
		t.Fatalf("insert clean job: %v", err)
	}
	if err := schedStore.InsertJob(ctx, &schedule.Job{
		ID:                "sched-tainted-1",
		Name:              "External feed digest",
		CronExpression:    "0 8 * * *",
		Timezone:          "UTC",
		Prompt:            "Read feed",
		Context:           "full",
		OriginChannel:     "app",
		OriginDestination: principal.OwnerID,
		OverlapPolicy:     schedule.OverlapSkip,
		State:             schedule.JobActive,
		Version:           1,
		CreatedAt:         now,
		UpdatedAt:         now,
		Tainted:           true,
		TaintSource:       "web",
	}); err != nil {
		t.Fatalf("insert tainted job: %v", err)
	}

	hub := turn.NewSessionHub(turn.SessionHubOptions{})
	inboxSvc, inboxEffects, cleanup, err := buildAppInbox(&inboxWiringDeps{
		db:          db,
		hub:         hub,
		updateStore: updateStore,
		hooks:       hooks,
		clock:       clock,
	})
	if err != nil {
		t.Fatalf("buildAppInbox: %v", err)
	}
	t.Cleanup(cleanup)

	webPriv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	webDER, _ := x509.MarshalPKIXPublicKey(&webPriv.PublicKey)
	_, webTok, err := devStore.CreateBootstrapOwnerDevice(ctx, &appdevice.BootstrapOwnerDeviceRequest{
		OwnerID:      principal.OwnerID,
		DeviceName:   "Web Workspace",
		Platform:     appdevice.PlatformWeb,
		PublicKeyAlg: appdevice.KeyAlgECDSAP256,
		PublicKeyB64: base64.StdEncoding.EncodeToString(webDER),
		Capabilities: []string{appdevice.CapabilityChat, appdevice.CapabilityApprovals},
	})
	if err != nil {
		t.Fatalf("create web device: %v", err)
	}

	turns := &captureAppTurns{}
	appCfg := appchannel.Default()
	appCfg.Enabled = true
	h, err := appchannel.NewHandler(&appchannel.HandlerOptions{
		Config:       &appCfg,
		Store:        devStore,
		Hub:          hub,
		Sessions:     &appSessionStoreAdapter{db: db, ss: ss, ts: ts},
		Turns:        turns,
		Inbox:        inboxSvc,
		InboxEffects: inboxEffects,
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	t.Cleanup(func() { h.Close() })

	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/v1/app/inbox?view=updates&limit=50", http.NoBody)
	req.Header.Set("Authorization", "Bearer "+webTok)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET updates status = %d body=%s", rec.Code, rec.Body.String())
	}
	var list appchannel.InboxListResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatalf("unmarshal updates: %v", err)
	}
	if len(list.Items) != 8 || list.UpdatesUnseen != 8 {
		t.Fatalf("expected 8 qualifying updates (excluding paused_limit/approval/clarification/call), got len=%d unseen=%d", len(list.Items), list.UpdatesUnseen)
	}

	var longJobID, briefID string
	for _, it := range list.Items {
		if it.Update == nil {
			t.Fatalf("expected Update detail on %+v", it)
		}
		if it.Update.Kind == inbox.UpdateKindLongJob {
			longJobID = it.ID
			if strings.Contains(it.Update.Text, "top-secret-api-token-999999") {
				t.Fatalf("vault secret leaked into inbox_update text: %q", it.Update.Text)
			}
			if !strings.Contains(it.Update.Text, "Second private detail line.") || !it.Update.Private {
				t.Fatalf("private long job lost full text on server: %+v", it.Update)
			}
		}
		if it.Update.Kind == inbox.UpdateKindBrief {
			briefID = it.ID
			if !it.OutsideContent || !strings.Contains(it.Update.Text, "Calendar: 2 meetings.") {
				t.Fatalf("brief item unexpected: %+v", it)
			}
		}
	}
	if longJobID == "" || briefID == "" {
		t.Fatalf("missing expected longJobID=%q briefID=%q", longJobID, briefID)
	}

	seenBody, err := json.Marshal(map[string]any{"ids": []string{longJobID, briefID}})
	if err != nil {
		t.Fatalf("marshal seen body: %v", err)
	}
	seenReq := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/app/inbox/seen", bytes.NewReader(seenBody))
	seenReq.Header.Set("Authorization", "Bearer "+webTok)
	seenRec := httptest.NewRecorder()
	h.ServeHTTP(seenRec, seenReq)
	if seenRec.Code != http.StatusNoContent {
		t.Fatalf("POST /v1/app/inbox/seen status = %d body=%s", seenRec.Code, seenRec.Body.String())
	}

	afterSeenReq := httptest.NewRequestWithContext(ctx, http.MethodGet, "/v1/app/inbox?view=updates&limit=50", http.NoBody)
	afterSeenReq.Header.Set("Authorization", "Bearer "+webTok)
	afterSeenRec := httptest.NewRecorder()
	h.ServeHTTP(afterSeenRec, afterSeenReq)
	var afterList appchannel.InboxListResponse
	_ = json.Unmarshal(afterSeenRec.Body.Bytes(), &afterList)
	if afterList.UpdatesUnseen != 6 {
		t.Fatalf("updates_unseen after marking 2 seen = %d, want 6", afterList.UpdatesUnseen)
	}

	postAbout := func(payload map[string]any) *httptest.ResponseRecorder {
		t.Helper()
		raw, mErr := json.Marshal(payload)
		if mErr != nil {
			t.Fatalf("marshal about body: %v", mErr)
		}
		r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/app/sessions/"+ownerSess.ID+"/messages", bytes.NewReader(raw))
		r.Header.Set("Authorization", "Bearer "+webTok)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	if w := postAbout(map[string]any{"text": "Tell me more", "about": map[string]any{"inbox_update": longJobID}}); w.Code != http.StatusAccepted {
		t.Fatalf("clean inbox_update about status = %d body=%s", w.Code, w.Body.String())
	}
	if w := postAbout(map[string]any{"text": "Summarize brief", "about": map[string]any{"inbox_update": briefID}}); w.Code != http.StatusAccepted {
		t.Fatalf("outside inbox_update about status = %d body=%s", w.Code, w.Body.String())
	}
	if w := postAbout(map[string]any{"text": "Inspect clean job", "about": map[string]any{"automation": "sched-clean-1"}}); w.Code != http.StatusAccepted {
		t.Fatalf("clean automation about status = %d body=%s", w.Code, w.Body.String())
	}
	if w := postAbout(map[string]any{"text": "Inspect tainted job", "about": map[string]any{"automation": "sched-tainted-1"}}); w.Code != http.StatusAccepted {
		t.Fatalf("tainted automation about status = %d body=%s", w.Code, w.Body.String())
	}

	turns.mu.Lock()
	defer turns.mu.Unlock()
	if len(turns.reqs) != 4 {
		t.Fatalf("captured turns = %d, want 4", len(turns.reqs))
	}
	if turns.reqs[0].InputTainted || turns.reqs[0].Parts[1].Source != runtimeingress.PartSourceInboxContext {
		t.Fatalf("clean update turn mismatch: %+v", turns.reqs[0])
	}
	if !turns.reqs[1].InputTainted || turns.reqs[1].InputTaintSource != turn.TaintSourceInboxUpdate {
		t.Fatalf("outside brief turn taint mismatch: %+v", turns.reqs[1])
	}
	if turns.reqs[2].InputTainted || turns.reqs[2].Parts[1].Source != runtimeingress.PartSourceInboxContext {
		t.Fatalf("clean automation turn mismatch: %+v", turns.reqs[2])
	}
	if !turns.reqs[3].InputTainted || turns.reqs[3].InputTaintSource != turn.TaintSourceScheduleOrigin {
		t.Fatalf("tainted automation turn taint mismatch: %+v", turns.reqs[3])
	}
}
