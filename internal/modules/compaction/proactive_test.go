package compaction

import (
	"context"
	"encoding/json"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type countingSummarizer struct {
	calls atomic.Int32
}

func (s *countingSummarizer) Summarize(_ context.Context, _ *SummarizeRequest) (*SummarizeResult, error) {
	s.calls.Add(1)
	return &SummarizeResult{
		Text:     `{"goals":["Keep context concise"],"decisions":["Summarize older turns"],"constraints":[],"open_work":[],"facts":["Earlier turns compacted"]}`,
		Producer: Producer{Provider: "test", Model: "stub-summarizer"},
	}, nil
}

func seedProactiveSession(t *testing.T, sessionID string, turns int, includeTaint bool) (turnstore.SessionService, turnstore.EventStore, *EventSummaryStore) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "proactive.db")
	sqlitetest.Seed(t, dbPath, turnstore.Schema())
	db, err := sqlite.Open(t.Context(), dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	sessions := turnstore.NewSessionService(db)
	events := turnstore.NewEventStore(db)
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	if err := sessions.Create(t.Context(), &turn.Session{
		ID:        sessionID,
		OwnerID:   "owner-1",
		AgentID:   "main",
		Metadata:  json.RawMessage(`{}`),
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("sessions.Create: %v", err)
	}
	for i := 1; i <= turns; i++ {
		turnID := "t" + string(rune('0'+i))
		userPayload, err := json.Marshal(map[string]any{
			"content": map[string]any{
				"role":  "user",
				"parts": []map[string]any{{"text": strings.Repeat("user-turn-detail ", 20) + turnID}},
			},
		})
		if err != nil {
			t.Fatalf("marshal user payload: %v", err)
		}
		if _, err := events.AppendSequenced(t.Context(), sessionID, &turn.Event{
			ID:            turnID + "-u",
			SessionID:     sessionID,
			TurnID:        turnID,
			InvocationID:  "inv-" + turnID,
			Author:        "user",
			Kind:          turnstore.EventKindMessage,
			SchemaVersion: 1,
			Payload:       userPayload,
			CreatedAt:     now.Add(time.Duration(i*2) * time.Second),
		}); err != nil {
			t.Fatalf("append user event: %v", err)
		}
		modelPayload, err := json.Marshal(map[string]any{
			"content": map[string]any{
				"role":  "model",
				"parts": []map[string]any{{"text": strings.Repeat("assistant-reply ", 20) + turnID}},
			},
		})
		if err != nil {
			t.Fatalf("marshal model payload: %v", err)
		}
		if _, err := events.AppendSequenced(t.Context(), sessionID, &turn.Event{
			ID:            turnID + "-a",
			SessionID:     sessionID,
			TurnID:        turnID,
			InvocationID:  "inv-" + turnID,
			Author:        "aura",
			Kind:          turnstore.EventKindMessage,
			SchemaVersion: 1,
			Payload:       modelPayload,
			CreatedAt:     now.Add(time.Duration(i*2+1) * time.Second),
		}); err != nil {
			t.Fatalf("append model event: %v", err)
		}
		if includeTaint && i == 2 {
			markPayload, err := turn.EncodeTaintMark(turn.TaintMark{Source: turn.TaintSourceRelayedInput})
			if err != nil {
				t.Fatalf("EncodeTaintMark: %v", err)
			}
			if _, err := events.AppendSequenced(t.Context(), sessionID, &turn.Event{
				ID:            "taint-mark-2",
				SessionID:     sessionID,
				TurnID:        turnID,
				InvocationID:  "inv-" + turnID,
				Author:        turn.AuthorSystem,
				Kind:          turn.EventKindSessionTainted,
				SchemaVersion: 1,
				Payload:       markPayload,
				CreatedAt:     now.Add(time.Duration(i*2+1) * time.Second),
			}); err != nil {
				t.Fatalf("append taint event: %v", err)
			}
		}
	}

	summaryStore, err := NewIndexedEventSummaryStore(turnstore.NewEventKindReader(db), events)
	if err != nil {
		t.Fatalf("NewIndexedEventSummaryStore: %v", err)
	}
	return sessions, events, summaryStore
}

func TestCompactSessionCompactsOlderTurnsExcludesActiveAndIsIdempotent(t *testing.T) {
	sessions, _, summaryStore := seedProactiveSession(t, "sess-proactive", 6, true)
	summarizer := &countingSummarizer{}

	cfg := Default()
	cfg.RecentCompleteTurns = 4
	mod, err := New(t.Context(), &ModuleDeps{
		Config:     cfg,
		Store:      summaryStore,
		Events:     sessions,
		Summarizer: summarizer,
		Logger:     slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("compaction.New: %v", err)
	}

	res1, err := mod.CompactSession(t.Context(), ProactiveCompactRequest{
		SessionID:       "sess-proactive",
		ExcludeTurnID:   "t6",
		KeepRecentTurns: 2,
	})
	if err != nil {
		t.Fatalf("CompactSession 1: %v", err)
	}
	if !res1.Compacted || res1.Degraded || res1.Reason != "compacted" {
		t.Fatalf("res1 = %+v, want compacted non-degraded", res1)
	}
	if res1.SummariesWritten != 1 {
		t.Fatalf("res1.SummariesWritten = %d, want 1", res1.SummariesWritten)
	}
	if res1.BeforeTokens <= res1.AfterTokens {
		t.Fatalf("expected token reduction: before=%d after=%d", res1.BeforeTokens, res1.AfterTokens)
	}
	if res1.CoveredThroughSequence == 0 {
		t.Fatalf("expected non-zero covered sequence")
	}
	if summarizer.calls.Load() != 1 {
		t.Fatalf("summarizer calls = %d, want 1", summarizer.calls.Load())
	}

	allEvents, err := sessions.ListEvents(t.Context(), "sess-proactive", 0, 200)
	if err != nil {
		t.Fatalf("ListEvents: %v", err)
	}
	messageCount := 0
	taintCount := 0
	summaryCount := 0
	for i := range allEvents {
		switch allEvents[i].Kind {
		case turnstore.EventKindMessage:
			messageCount++
		case turn.EventKindSessionTainted:
			taintCount++
		case SummaryKind:
			summaryCount++
		}
	}
	if messageCount != 12 {
		t.Fatalf("original message event count = %d, want 12 (immutable)", messageCount)
	}
	if taintCount != 1 {
		t.Fatalf("session taint count = %d, want 1 (preserved)", taintCount)
	}
	if summaryCount != 1 {
		t.Fatalf("summary event count = %d, want 1", summaryCount)
	}

	res2, err := mod.CompactSession(t.Context(), ProactiveCompactRequest{
		SessionID:       "sess-proactive",
		ExcludeTurnID:   "t6",
		KeepRecentTurns: 2,
	})
	if err != nil {
		t.Fatalf("CompactSession 2: %v", err)
	}
	if !res2.Compacted || res2.SummariesWritten != 0 || res2.Reason != "already_compacted" {
		t.Fatalf("res2 = %+v, want idempotent already_compacted", res2)
	}
	if res2.BeforeTokens != res1.BeforeTokens || res2.AfterTokens != res1.AfterTokens || res2.CoveredThroughSequence != res1.CoveredThroughSequence {
		t.Fatalf("res2 metrics drifted: res2=%+v vs res1=%+v", res2, res1)
	}
	if summarizer.calls.Load() != 1 {
		t.Fatalf("summarizer called again on idempotent repeat: calls=%d", summarizer.calls.Load())
	}
	summaries, err := summaryStore.ListSummaries(t.Context(), "sess-proactive")
	if err != nil {
		t.Fatalf("ListSummaries: %v", err)
	}
	if len(summaries) != 1 {
		t.Fatalf("summaries count = %d, want 1", len(summaries))
	}
}

func TestCompactSessionNothingToCompactDisabledDegradedAndNotFound(t *testing.T) {
	t.Run("nothing to compact makes zero LLM calls", func(t *testing.T) {
		sessions, _, summaryStore := seedProactiveSession(t, "sess-small", 2, false)
		summarizer := &countingSummarizer{}
		mod, err := New(t.Context(), &ModuleDeps{
			Config:     Default(),
			Store:      summaryStore,
			Events:     sessions,
			Summarizer: summarizer,
			Logger:     slog.New(slog.DiscardHandler),
		})
		if err != nil {
			t.Fatalf("compaction.New: %v", err)
		}
		res, err := mod.CompactSession(t.Context(), ProactiveCompactRequest{
			SessionID:       "sess-small",
			KeepRecentTurns: 4,
		})
		if err != nil {
			t.Fatalf("CompactSession: %v", err)
		}
		if res.Compacted || res.Reason != "nothing_to_compact" || res.BeforeTokens != res.AfterTokens || res.SummariesWritten != 0 {
			t.Fatalf("res = %+v, want nothing_to_compact", res)
		}
		if summarizer.calls.Load() != 0 {
			t.Fatalf("summarizer calls = %d, want 0", summarizer.calls.Load())
		}
	})

	t.Run("disabled module returns compaction_disabled", func(t *testing.T) {
		sessions, _, summaryStore := seedProactiveSession(t, "sess-disabled", 5, false)
		cfg := Default()
		cfg.Enabled = false
		mod, err := New(t.Context(), &ModuleDeps{
			Config: cfg,
			Store:  summaryStore,
			Events: sessions,
			Logger: slog.New(slog.DiscardHandler),
		})
		if err != nil {
			t.Fatalf("compaction.New: %v", err)
		}
		res, err := mod.CompactSession(t.Context(), ProactiveCompactRequest{SessionID: "sess-disabled"})
		if err != nil {
			t.Fatalf("CompactSession: %v", err)
		}
		if res.Compacted || res.Reason != "compaction_disabled" {
			t.Fatalf("res = %+v, want compaction_disabled", res)
		}
	})

	t.Run("degraded without summarizer", func(t *testing.T) {
		sessions, _, summaryStore := seedProactiveSession(t, "sess-degraded", 5, false)
		mod, err := New(t.Context(), &ModuleDeps{
			Config: Default(),
			Store:  summaryStore,
			Events: sessions,
			Logger: slog.New(slog.DiscardHandler),
		})
		if err != nil {
			t.Fatalf("compaction.New: %v", err)
		}
		res, err := mod.CompactSession(t.Context(), ProactiveCompactRequest{
			SessionID:       "sess-degraded",
			KeepRecentTurns: 2,
		})
		if err != nil {
			t.Fatalf("CompactSession: %v", err)
		}
		if res.Compacted || !res.Degraded || res.SummariesWritten != 0 || res.CoveredThroughSequence != 0 || res.AfterTokens != res.BeforeTokens || res.Reason != "degraded" {
			t.Fatalf("res = %+v, want uncompacted degraded with zero covered sequence and unchanged tokens", res)
		}
	})

	t.Run("missing session returns session_not_found", func(t *testing.T) {
		sessions, _, summaryStore := seedProactiveSession(t, "sess-existing", 1, false)
		mod, err := New(t.Context(), &ModuleDeps{
			Config: Default(),
			Store:  summaryStore,
			Events: sessions,
			Logger: slog.New(slog.DiscardHandler),
		})
		if err != nil {
			t.Fatalf("compaction.New: %v", err)
		}
		_, err = mod.CompactSession(t.Context(), ProactiveCompactRequest{SessionID: "sess-missing"})
		if !fault.HasCode(err, ErrorCodeSessionNotFound) {
			t.Fatalf("err = %v, want %s", err, ErrorCodeSessionNotFound)
		}
	})
}

func TestCompactSessionOversizedToolResultReusesEmergencyCompactionCache(t *testing.T) {
	sessions, events, summaryStore := seedProactiveSession(t, "sess-oversized", 1, false)
	now := time.Date(2026, 12, 1, 13, 0, 0, 0, time.UTC)
	oversizedResp, err := json.Marshal(map[string]any{
		"content": map[string]any{
			"role": "user",
			"parts": []map[string]any{{
				"functionResponse": map[string]any{
					"id":       "call-1",
					"name":     "read_file",
					"response": map[string]any{"output": strings.Repeat("Z", 5000)},
				},
			}},
		},
	})
	if err != nil {
		t.Fatalf("marshal oversized tool response: %v", err)
	}
	if _, err := events.AppendSequenced(t.Context(), "sess-oversized", &turn.Event{
		ID:            "t1-tool-resp",
		SessionID:     "sess-oversized",
		TurnID:        "t1",
		InvocationID:  "inv-t1",
		Author:        "user",
		Kind:          turnstore.EventKindMessage,
		SchemaVersion: 1,
		Payload:       oversizedResp,
		CreatedAt:     now,
	}); err != nil {
		t.Fatalf("append oversized tool event: %v", err)
	}
	for i := 2; i <= 3; i++ {
		turnID := "t" + string(rune('0'+i))
		userPayload, err := json.Marshal(map[string]any{
			"content": map[string]any{
				"role":  "user",
				"parts": []map[string]any{{"text": strings.Repeat("recent-turn ", 10) + turnID}},
			},
		})
		if err != nil {
			t.Fatalf("marshal recent user payload: %v", err)
		}
		if _, err := events.AppendSequenced(t.Context(), "sess-oversized", &turn.Event{
			ID:            turnID + "-u",
			SessionID:     "sess-oversized",
			TurnID:        turnID,
			InvocationID:  "inv-" + turnID,
			Author:        "user",
			Kind:          turnstore.EventKindMessage,
			SchemaVersion: 1,
			Payload:       userPayload,
			CreatedAt:     now.Add(time.Duration(i*2) * time.Second),
		}); err != nil {
			t.Fatalf("append recent user event: %v", err)
		}
		modelPayload, err := json.Marshal(map[string]any{
			"content": map[string]any{
				"role":  "model",
				"parts": []map[string]any{{"text": strings.Repeat("recent-reply ", 10) + turnID}},
			},
		})
		if err != nil {
			t.Fatalf("marshal recent model payload: %v", err)
		}
		if _, err := events.AppendSequenced(t.Context(), "sess-oversized", &turn.Event{
			ID:            turnID + "-a",
			SessionID:     "sess-oversized",
			TurnID:        turnID,
			InvocationID:  "inv-" + turnID,
			Author:        "aura",
			Kind:          turnstore.EventKindMessage,
			SchemaVersion: 1,
			Payload:       modelPayload,
			CreatedAt:     now.Add(time.Duration(i*2+1) * time.Second),
		}); err != nil {
			t.Fatalf("append recent model event: %v", err)
		}
	}

	summarizer := &countingSummarizer{}
	cfg := Default()
	cfg.RecentCompleteTurns = 2
	cfg.SafetyMarginTokens = 64
	cfg.Summary.MaxOutputTokens = 256
	mod, err := New(t.Context(), &ModuleDeps{
		Config:     cfg,
		Store:      summaryStore,
		Events:     sessions,
		Summarizer: summarizer,
		Logger:     slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("compaction.New: %v", err)
	}

	proactiveRes, err := mod.CompactSession(t.Context(), ProactiveCompactRequest{
		SessionID:       "sess-oversized",
		KeepRecentTurns: 2,
	})
	if err != nil {
		t.Fatalf("CompactSession: %v", err)
	}
	if !proactiveRes.Compacted || proactiveRes.SummariesWritten != 1 {
		t.Fatalf("proactiveRes = %+v, want compacted with 1 summary", proactiveRes)
	}
	if summarizer.calls.Load() != 1 {
		t.Fatalf("summarizer calls after proactive = %d, want 1", summarizer.calls.Load())
	}

	stored, err := sessions.ListEvents(t.Context(), "sess-oversized", 0, 100)
	if err != nil {
		t.Fatalf("ListEvents: %v", err)
	}
	var prior []turn.Event
	for i := range stored {
		if stored[i].Kind == turnstore.EventKindMessage {
			prior = append(prior, stored[i])
		}
	}
	emergRes, err := mod.Compact(t.Context(), &CompactInput{
		SessionID:   "sess-oversized",
		TurnID:      "t-live",
		Capability:  Capability{ID: "small-window", ContextTokens: 900},
		PriorEvents: prior,
	})
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if !emergRes.Compacted {
		t.Fatalf("expected emergency compaction to compact")
	}
	if summarizer.calls.Load() != 1 {
		t.Fatalf("emergency compaction missed proactive summary cache: summarizer calls = %d, want 1", summarizer.calls.Load())
	}
}

func TestCompactSessionConcurrentIdempotent(t *testing.T) {
	sessions, _, summaryStore := seedProactiveSession(t, "sess-concurrent", 6, false)
	summarizer := &countingSummarizer{}
	cfg := Default()
	cfg.RecentCompleteTurns = 2
	mod, err := New(t.Context(), &ModuleDeps{
		Config:     cfg,
		Store:      summaryStore,
		Events:     sessions,
		Summarizer: summarizer,
		Logger:     slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("compaction.New: %v", err)
	}

	const workers = 4
	results := make([]*ProactiveCompactResult, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := range workers {
		go func(idx int) {
			defer wg.Done()
			results[idx], errs[idx] = mod.CompactSession(t.Context(), ProactiveCompactRequest{
				SessionID:       "sess-concurrent",
				ExcludeTurnID:   "t6",
				KeepRecentTurns: 2,
			})
		}(i)
	}
	wg.Wait()

	for i := range workers {
		if errs[i] != nil {
			t.Fatalf("worker %d error: %v", i, errs[i])
		}
		if results[i] == nil || !results[i].Compacted || results[i].Degraded {
			t.Fatalf("worker %d result = %+v, want compacted non-degraded", i, results[i])
		}
		if results[i].CoveredThroughSequence != results[0].CoveredThroughSequence {
			t.Fatalf("worker %d covered=%d != worker 0 covered=%d", i, results[i].CoveredThroughSequence, results[0].CoveredThroughSequence)
		}
	}
	summaries, err := summaryStore.ListSummaries(t.Context(), "sess-concurrent")
	if err != nil {
		t.Fatalf("ListSummaries: %v", err)
	}
	if len(summaries) != 1 {
		t.Fatalf("persisted summaries = %d, want 1", len(summaries))
	}
}
