package talk_test

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/talk"
	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/multimodal"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/usage"
)

func TestTalkRealtimeUsageLedgerBudgetAndDurationCaps(t *testing.T) {
	t.Run("terminates session with budget_exceeded when usage.Ledger spend hits max_session_usd", func(t *testing.T) {
		ctx := t.Context()
		dbPath := filepath.Join(t.TempDir(), "talk_budget.db")
		sqlitetest.Seed(t, dbPath, talk.Schema(), usage.Schema())
		db, err := sqlite.Open(ctx, dbPath, sqlite.Options{})
		if err != nil {
			t.Fatalf("sqlite.Open: %v", err)
		}
		defer func() { _ = db.Close() }()

		prices := usage.NewPriceRegistry()
		if err := prices.Put(&usage.Price{
			ModelDefinitionID:    "omni-test",
			Currency:             "USD",
			MicrosPerAudioSecond: 5000,
			MicrosPerVisionFrame: 10000,
			EffectiveFrom:        time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
			MaxReservationRate:   100,
		}); err != nil {
			t.Fatalf("prices.Put: %v", err)
		}
		ledger, err := usage.NewLedger(db, &usage.LedgerOptions{
			Prices:           prices,
			Currency:         "USD",
			DailyCapMicros:   10_000_000,
			MonthlyCapMicros: 100_000_000,
		})
		if err != nil {
			t.Fatalf("NewLedger: %v", err)
		}

		store, err := talk.NewSQLiteStore(db, nil)
		if err != nil {
			t.Fatalf("NewSQLiteStore: %v", err)
		}
		live := newScriptableLiveSession()
		cfg := talk.Default()
		cfg.Realtime.MaxSessionUSD = 0.02
		cfg.Realtime.MaxSessionDuration = configkit.Duration(5 * time.Minute)

		mgr, err := talk.NewManager(&talk.ManagerDeps{
			Store:             store,
			Config:            cfg,
			RealtimePort:      &scriptablePort{sess: live},
			UsageLedger:       ledger,
			ModelDefinitionID: "omni-test",
		})
		if err != nil {
			t.Fatalf("NewManager: %v", err)
		}
		defer mgr.CloseAll()

		sink := newRealtimeSink()
		sess, err := mgr.StartSession(ctx, "owner-1", "dev-1", &talk.StartPayload{SessionID: "app/main/budget1"}, sink)
		if err != nil {
			t.Fatalf("StartSession: %v", err)
		}
		defer sess.Stop()

		live.events <- multimodal.LiveEvent{
			Kind:         multimodal.LiveEventUsageDelta,
			GenerationID: 1,
			Usage: &multimodal.UsageDeltaEvent{
				AudioSeconds: 2,
				VisionFrames: 1,
			},
		}

		termFrame := sink.waitForFrame(t, talk.FrameTypeTalkTerminated, 2*time.Second)
		var term talk.TerminatedPayload
		if err := json.Unmarshal(termFrame.Payload, &term); err != nil {
			t.Fatalf("unmarshal terminated: %v", err)
		}
		if term.Reason != talk.TerminateReasonBudgetExceeded {
			t.Fatalf("terminated reason = %q, want %q", term.Reason, talk.TerminateReasonBudgetExceeded)
		}
	})

	t.Run("terminates session with session_duration_exceeded when max_session_duration elapses", func(t *testing.T) {
		store := openTalkTestStore(t)
		live := newScriptableLiveSession()
		cfg := talk.Default()
		cfg.Realtime.MaxSessionDuration = configkit.Duration(40 * time.Millisecond)

		mgr, err := talk.NewManager(&talk.ManagerDeps{
			Store:        store,
			Config:       cfg,
			RealtimePort: &scriptablePort{sess: live},
		})
		if err != nil {
			t.Fatalf("NewManager: %v", err)
		}
		defer mgr.CloseAll()

		sink := newRealtimeSink()
		sess, err := mgr.StartSession(t.Context(), "owner-1", "dev-1", &talk.StartPayload{SessionID: "app/main/dur1"}, sink)
		if err != nil {
			t.Fatalf("StartSession: %v", err)
		}
		defer sess.Stop()

		termFrame := sink.waitForFrame(t, talk.FrameTypeTalkTerminated, 2*time.Second)
		var term talk.TerminatedPayload
		if err := json.Unmarshal(termFrame.Payload, &term); err != nil {
			t.Fatalf("unmarshal terminated: %v", err)
		}
		if term.Reason != talk.TerminateReasonDurationExceeded {
			t.Fatalf("terminated reason = %q, want %q", term.Reason, talk.TerminateReasonDurationExceeded)
		}
	})
}
