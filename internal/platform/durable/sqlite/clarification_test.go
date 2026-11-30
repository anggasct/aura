package sqlite_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
)

type spyCloser struct {
	closed []string
	fail   bool
}

func (s *spyCloser) ClosePrompt(_ context.Context, rec *durable.PendingClarification) error {
	if s.fail {
		return errors.New("channel unreachable")
	}
	s.closed = append(s.closed, rec.TokenID)
	return nil
}

type spyEditor struct {
	edited []int
}

func (s *spyEditor) EditPrompt(_ context.Context, rec *durable.PendingClarification) error {
	s.edited = append(s.edited, rec.CurrentIndex)
	return nil
}

func openClarificationDB(t *testing.T) (*sql.DB, *durablesqlite.Runtime) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "clarify.db")
	sqlitetest.Seed(t, path, durablesqlite.Schema())
	db, err := sqlite.Open(t.Context(), path, sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	rt, err := durablesqlite.New(&durablesqlite.Options{DB: db})
	if err != nil {
		t.Fatalf("durablesqlite.New: %v", err)
	}
	return db, rt
}

func insertRunningDurableRun(t *testing.T, db *sql.DB, runKey string, now time.Time) {
	t.Helper()
	ts := now.UTC().Format(time.RFC3339Nano)
	_, err := db.ExecContext(t.Context(),
		`INSERT INTO durable_run (key, handler, payload, state, created_at, updated_at) VALUES (?, 'turn', X'7B7D', 'running', ?, ?)`,
		runKey, ts, ts)
	if err != nil {
		t.Fatalf("insert durable_run: %v", err)
	}
}

func sampleQuestionsJSON(t *testing.T) string {
	t.Helper()
	qs := []durable.ClarificationQuestion{
		{
			ID:     "q1",
			Prompt: "Which repo?",
			Options: []durable.ClarificationOption{
				{Label: "aura", Recommended: true},
				{Label: "vault"},
			},
		},
		{
			ID:          "q2",
			Prompt:      "Which checks?",
			MultiSelect: true,
			Options: []durable.ClarificationOption{
				{Label: "tests", Recommended: true},
				{Label: "lint"},
			},
		},
	}
	raw, err := json.Marshal(qs)
	if err != nil {
		t.Fatalf("marshal questions: %v", err)
	}
	return string(raw)
}

func TestClarificationSchemaConstraintsUniquenessAndCascade(t *testing.T) {
	t.Parallel()
	db, _ := openClarificationDB(t)
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	insertRunningDurableRun(t, db, "run-1", now)
	insertRunningDurableRun(t, db, "run-2", now)
	store := durablesqlite.NewClarificationStore(db)
	qJSON := sampleQuestionsJSON(t)

	rec1 := &durable.PendingClarification{
		TokenID:         "tok-1",
		ClarificationID: "run-1:clrf-0",
		RunKey:          "run-1",
		SignalName:      "clrf-0",
		SessionID:       "sess-1",
		TurnID:          "run-1",
		PersonaID:       "default",
		Channel:         durable.ClarificationChannelTelegram,
		QuestionsJSON:   qJSON,
		State:           durable.ClarificationStatePending,
		CreatedAt:       now,
		ExpiresAt:       now.Add(15 * time.Minute),
	}
	if err := store.Create(t.Context(), rec1); err != nil {
		t.Fatalf("Create rec1: %v", err)
	}

	rec2 := *rec1
	rec2.TokenID = "tok-2"
	rec2.ClarificationID = "run-2:clrf-0"
	rec2.RunKey = "run-2"
	if err := store.Create(t.Context(), &rec2); !fault.HasCode(err, durablesqlite.ErrorCodeClarificationAlreadyPending) {
		t.Fatalf("duplicate active session err = %v, want %s", err, durablesqlite.ErrorCodeClarificationAlreadyPending)
	}

	if _, _, err := store.TransitionTerminal(t.Context(), "tok-1", durable.ClarificationStateCancelled, "", now.Add(time.Minute)); err != nil {
		t.Fatalf("TransitionTerminal system cancel: %v", err)
	}

	if err := store.Create(t.Context(), &rec2); err != nil {
		t.Fatalf("Create rec2 after cancel: %v", err)
	}

	if _, err := db.ExecContext(t.Context(), `DELETE FROM durable_run WHERE key = 'run-2'`); err != nil {
		t.Fatalf("delete durable_run: %v", err)
	}
	if _, found, err := store.GetByToken(t.Context(), "tok-2"); err != nil || found {
		t.Fatalf("GetByToken after cascade = found:%v err:%v, want false, nil", found, err)
	}
}

func TestClarificationResolverMultiStepAndFreeText(t *testing.T) {
	t.Parallel()
	db, rt := openClarificationDB(t)
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	insertRunningDurableRun(t, db, "run-1", now)

	editor := &spyEditor{}
	closer := &spyCloser{}
	clock := durabletest.NewManualClock(now)
	resolver := durablesqlite.NewClarificationResolver(db, rt, clock, editor, closer)
	store := resolver.Store()

	rec := &durable.PendingClarification{
		TokenID:           "tok-step",
		ClarificationID:   "run-1:clrf-step",
		RunKey:            "run-1",
		SignalName:        "clrf-step",
		SessionID:         "sess-step",
		TurnID:            "run-1",
		PersonaID:         "default",
		Channel:           durable.ClarificationChannelTelegram,
		AccountName:       "bot1",
		OwnerActor:        "owner-tg",
		ScopeA:            "chat-1",
		ScopeB:            "0",
		DeliveryChannel:   "telegram",
		DeliveryMessageID: "msg-1",
		QuestionsJSON:     sampleQuestionsJSON(t),
		State:             durable.ClarificationStatePending,
		CreatedAt:         now,
		ExpiresAt:         now.Add(15 * time.Minute),
	}
	if err := store.Create(t.Context(), rec); err != nil {
		t.Fatalf("Create: %v", err)
	}

	if _, err := resolver.HandleCallback(t.Context(), &durable.HandleClarificationCallbackRequest{
		TokenID:          "tok-step",
		Op:               durable.ClarificationOpSelect,
		QuestionIndex:    0,
		OptionIndex:      0,
		Channel:          durable.ClarificationChannelTelegram,
		AccountName:      "bot1",
		Actor:            "intruder",
		Scope:            [2]string{"chat-1", "0"},
		CheckChannelAuth: true,
	}); !fault.HasCode(err, durablesqlite.ErrorCodeClarificationDenied) {
		t.Fatalf("wrong actor err = %v, want policy_denied", err)
	}

	step1, err := resolver.HandleCallback(t.Context(), &durable.HandleClarificationCallbackRequest{
		TokenID:          "tok-step",
		Op:               durable.ClarificationOpSelect,
		QuestionIndex:    0,
		OptionIndex:      0,
		Channel:          durable.ClarificationChannelTelegram,
		AccountName:      "bot1",
		Actor:            "owner-tg",
		Scope:            [2]string{"chat-1", "0"},
		CheckChannelAuth: true,
	})
	if err != nil || step1.Terminal || step1.Record.CurrentIndex != 1 {
		t.Fatalf("step1 = %+v, %v; want non-terminal index 1", step1, err)
	}

	if _, err := resolver.HandleCallback(t.Context(), &durable.HandleClarificationCallbackRequest{
		TokenID:          "tok-step",
		Op:               durable.ClarificationOpToggle,
		QuestionIndex:    1,
		OptionIndex:      0,
		Channel:          durable.ClarificationChannelTelegram,
		AccountName:      "bot1",
		Actor:            "owner-tg",
		Scope:            [2]string{"chat-1", "0"},
		CheckChannelAuth: true,
	}); err != nil {
		t.Fatalf("toggle 0: %v", err)
	}

	clock.Advance(2 * time.Minute)
	done, err := resolver.HandleCallback(t.Context(), &durable.HandleClarificationCallbackRequest{
		TokenID:          "tok-step",
		Op:               durable.ClarificationOpDone,
		QuestionIndex:    1,
		Channel:          durable.ClarificationChannelTelegram,
		AccountName:      "bot1",
		Actor:            "owner-tg",
		Scope:            [2]string{"chat-1", "0"},
		CheckChannelAuth: true,
	})
	if err != nil || !done.Terminal || done.Resolution == nil || done.Resolution.Status != durable.ClarificationStateAnswered {
		t.Fatalf("done = %+v, %v; want terminal answered", done, err)
	}
	if len(done.Resolution.Answers) != 2 || done.Resolution.Answers[0].Selected[0] != "aura" || done.Resolution.Answers[1].Selected[0] != "tests" {
		t.Fatalf("answers = %+v", done.Resolution.Answers)
	}
	if len(closer.closed) != 1 || closer.closed[0] != "tok-step" {
		t.Fatalf("closer.closed = %v, want [tok-step]", closer.closed)
	}
	reloaded, found, err := store.GetByToken(t.Context(), "tok-step")
	if err != nil || !found || !reloaded.DeliveryClosed {
		t.Fatalf("reloaded DeliveryClosed = %v (found=%v, err=%v), want true", reloaded, found, err)
	}

	if _, err := resolver.HandleCallback(t.Context(), &durable.HandleClarificationCallbackRequest{
		TokenID: "tok-step",
		Op:      durable.ClarificationOpCancel,
	}); !fault.HasCode(err, durablesqlite.ErrorCodeClarificationConsumed) {
		t.Fatalf("double-click err = %v, want %s", err, durablesqlite.ErrorCodeClarificationConsumed)
	}

	intervals, err := store.CompletedWaitIntervals(t.Context(), "run-1")
	if err != nil || len(intervals) != 1 || intervals[0].EndedAt.Sub(intervals[0].OpenedAt) != 2*time.Minute {
		t.Fatalf("CompletedWaitIntervals = %+v, %v", intervals, err)
	}
}

func TestClarificationReconcilerOrphansAndUnclosed(t *testing.T) {
	t.Parallel()
	db, _ := openClarificationDB(t)
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	insertRunningDurableRun(t, db, "run-expired", now)
	store := durablesqlite.NewClarificationStore(db)
	if err := store.Create(t.Context(), &durable.PendingClarification{
		TokenID:           "tok-exp",
		ClarificationID:   "run-expired:clrf-0",
		RunKey:            "run-expired",
		SignalName:        "clrf-0",
		SessionID:         "sess-exp",
		TurnID:            "run-expired",
		PersonaID:         "default",
		Channel:           durable.ClarificationChannelTelegram,
		DeliveryChannel:   "telegram",
		DeliveryMessageID: "msg-exp",
		QuestionsJSON:     sampleQuestionsJSON(t),
		State:             durable.ClarificationStatePending,
		CreatedAt:         now,
		ExpiresAt:         now.Add(time.Minute),
	}); err != nil {
		t.Fatalf("Create: %v", err)
	}

	failCloser := &spyCloser{fail: true}
	clock := durabletest.NewManualClock(now.Add(2 * time.Minute))
	rec1 := durablesqlite.NewClarificationReconciler(db, failCloser, clock)
	orphans, unclosed, err := rec1.ReconcileOnce(t.Context())
	if err != nil || orphans != 1 || unclosed != 0 {
		t.Fatalf("ReconcileOnce (fail closer) = %d, %d, %v; want 1, 0, nil", orphans, unclosed, err)
	}
	got, _, _ := store.GetByToken(t.Context(), "tok-exp")
	if got.State != durable.ClarificationStateExpired || got.DeliveryClosed {
		t.Fatalf("after failed close: state=%s closed=%v, want expired, false", got.State, got.DeliveryClosed)
	}

	okCloser := &spyCloser{}
	rec2 := durablesqlite.NewClarificationReconciler(db, okCloser, clock)
	orphans, unclosed, err = rec2.ReconcileOnce(t.Context())
	if err != nil || orphans != 0 || unclosed != 1 {
		t.Fatalf("ReconcileOnce (ok closer) = %d, %d, %v; want 0, 1, nil", orphans, unclosed, err)
	}
	got, _, _ = store.GetByToken(t.Context(), "tok-exp")
	if !got.DeliveryClosed {
		t.Fatalf("after ok close: DeliveryClosed = false, want true")
	}
}
