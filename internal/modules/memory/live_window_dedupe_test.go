package memory

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
)

type staticLiveWindow struct {
	bySession map[string]struct {
		endSequence uint64
		compacted   bool
		err         error
	}
}

func (l *staticLiveWindow) CompactedUpTo(_ context.Context, sessionID string) (endSequence uint64, compacted bool, err error) {
	if l == nil {
		return 0, false, nil
	}
	entry, ok := l.bySession[sessionID]
	if !ok {
		return 0, false, nil
	}
	return entry.endSequence, entry.compacted, entry.err
}

func seedSQLiteMemoryDoc(
	t *testing.T,
	store *SQLiteStore,
	id, sessionID, kind string,
	fromSeq, toSeq int64,
	content, promptVersion string,
	createdAt time.Time,
) {
	t.Helper()
	clean := false
	doc := &StoredDocument{
		ID:            id,
		OwnerID:       principal.OwnerID,
		SessionID:     sessionID,
		Kind:          kind,
		FromSequence:  fromSeq,
		ToSequence:    toSeq,
		Content:       content,
		TrustLabel:    string(approval.TrustOwnerInput),
		Tainted:       &clean,
		PromptVersion: promptVersion,
		CreatedAt:     createdAt,
	}
	if kind == KindSummary {
		doc.TrustLabel = string(approval.TrustDerivedUntrusted)
	}
	if _, err := store.UpsertDocument(t.Context(), doc); err != nil {
		t.Fatalf("UpsertDocument(%s): %v", id, err)
	}
}

func TestRecallExcludesActiveSessionLiveWindow(t *testing.T) {
	now := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)

	t.Run("uncompacted active session skips live docs and uses full cross-session budget", func(t *testing.T) {
		db, store := newTestSQLiteStore(t)
		seedMemorySessionWithAgent(t, db, "sess-active", principal.OwnerID, "main")
		seedMemorySessionWithAgent(t, db, "sess-past", principal.OwnerID, "main")

		for seq := int64(1); seq <= 3; seq++ {
			seedSQLiteMemoryDoc(
				t, store,
				fmt.Sprintf("mem-active-%d", seq), "sess-active", KindEventText,
				seq, seq,
				fmt.Sprintf("release deployment checklist active item %d", seq),
				"", now.Add(-time.Duration(seq)*time.Minute),
			)
		}
		for seq := int64(1); seq <= 8; seq++ {
			seedSQLiteMemoryDoc(
				t, store,
				fmt.Sprintf("mem-past-%d", seq), "sess-past", KindEventText,
				seq, seq,
				fmt.Sprintf("release deployment note %c-%d", rune('a'+seq), seq),
				"", now.Add(-time.Duration(seq+10)*time.Minute),
			)
		}

		service, err := NewService(store, nil, &ServiceOptions{
			MaxDocuments:         8,
			TokenBudget:          2000,
			FallbackMaxDocuments: 2,
			FallbackTokenBudget:  200,
		})
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		provider, err := NewProvider(service, &ProviderConfig{
			Scopes:     testScopes,
			LiveWindow: &staticLiveWindow{},
			Now:        func() time.Time { return now },
		})
		if err != nil {
			t.Fatalf("NewProvider: %v", err)
		}

		evidence, err := provider.RecallTurn(t.Context(), turnRequest("sess-active", "release deployment"))
		if err != nil {
			t.Fatalf("RecallTurn: %v", err)
		}
		if evidence == nil {
			t.Fatal("evidence = nil, want cross-session documents")
		}
		if len(evidence.Documents) != 8 {
			t.Fatalf("documents = %d, want full maxDocs budget 8 (docs=%+v)", len(evidence.Documents), evidence.Documents)
		}
		for _, doc := range evidence.Documents {
			if doc.SessionID == "sess-active" {
				t.Errorf("uncompacted active session leaked into recall: %+v", doc)
			}
		}

		searchHits, _, err := service.SearchWithMode(t.Context(), &SearchRequest{
			OwnerID:   principal.OwnerID,
			AgentIDs:  mainPersona,
			SessionID: "sess-active",
			Query:     "release deployment",
			Now:       now,
			Limit:     10,
		})
		if err != nil {
			t.Fatalf("SearchWithMode: %v", err)
		}
		if len(searchHits) != 3 {
			t.Fatalf("SearchWithMode(sess-active) = %d hits, want 3 unfiltered active-session rows", len(searchHits))
		}
	})

	t.Run("compacted active session recalls up to watermark and excludes live tail", func(t *testing.T) {
		db, store := newTestSQLiteStore(t)
		seedMemorySessionWithAgent(t, db, "sess-active", principal.OwnerID, "main")
		seedMemorySessionWithAgent(t, db, "sess-other", principal.OwnerID, "main")

		seedSQLiteMemoryDoc(t, store, "mem-raw-2", "sess-active", KindEventText, 2, 2, "postgres failover raw step two", "", now.Add(-50*time.Minute))
		seedSQLiteMemoryDoc(t, store, "mem-raw-4", "sess-active", KindEventText, 4, 4, "postgres failover raw step four", "", now.Add(-45*time.Minute))
		seedSQLiteMemoryDoc(t, store, "mem-sum-1-5", "sess-active", KindSummary, 1, 5, "postgres failover compacted digest", "memory-summary-v1", now.Add(-40*time.Minute))
		seedSQLiteMemoryDoc(t, store, "mem-raw-9", "sess-active", KindEventText, 9, 9, "postgres failover rehearsal verified", "", now.Add(-30*time.Minute))
		seedSQLiteMemoryDoc(t, store, "mem-live-11", "sess-active", KindEventText, 11, 11, "postgres failover live turn eleven", "", now.Add(-2*time.Minute))
		seedSQLiteMemoryDoc(t, store, "mem-live-12", "sess-active", KindEventText, 12, 12, "postgres failover live turn twelve", "", now.Add(-time.Minute))
		seedSQLiteMemoryDoc(t, store, "mem-cross-1", "sess-other", KindEventText, 1, 1, "postgres failover runbook from previous quarter", "", now.Add(-24*time.Hour))

		service, err := NewService(store, nil, &ServiceOptions{MaxDocuments: 6, TokenBudget: 2000})
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		liveWindow := &staticLiveWindow{
			bySession: map[string]struct {
				endSequence uint64
				compacted   bool
				err         error
			}{
				"sess-active": {endSequence: 10, compacted: true},
			},
		}
		provider, err := NewProvider(service, &ProviderConfig{
			Scopes:     testScopes,
			LiveWindow: liveWindow,
			Now:        func() time.Time { return now },
		})
		if err != nil {
			t.Fatalf("NewProvider: %v", err)
		}

		evidence, err := provider.RecallTurn(t.Context(), turnRequest("sess-active", "postgres failover"))
		if err != nil {
			t.Fatalf("RecallTurn: %v", err)
		}
		if evidence == nil {
			t.Fatal("evidence = nil, want compacted active + cross-session docs")
		}
		ids := make([]string, 0, len(evidence.Documents))
		for _, doc := range evidence.Documents {
			ids = append(ids, doc.ID)
			if doc.SessionID == "sess-active" && doc.ToSequence > 10 {
				t.Errorf("live active-session doc beyond watermark 10 leaked: %+v", doc)
			}
		}
		if len(ids) == 0 || ids[0] != "mem-sum-1-5" {
			t.Errorf("first recalled doc = %v, want compacted summary mem-sum-1-5 first", ids)
		}
		if slices.Contains(ids, "mem-raw-2") || slices.Contains(ids, "mem-raw-4") {
			t.Errorf("covered raw events were not deduplicated behind summary: %v", ids)
		}
		if !slices.Contains(ids, "mem-raw-9") {
			t.Errorf("compacted active doc mem-raw-9 missing: %v", ids)
		}
		if !slices.Contains(ids, "mem-cross-1") {
			t.Errorf("cross-session doc mem-cross-1 missing: %v", ids)
		}
		if slices.Contains(ids, "mem-live-11") || slices.Contains(ids, "mem-live-12") {
			t.Errorf("live docs > 10 present in recall: %v", ids)
		}
	})

	t.Run("lookup error fails closed without breaking turn", func(t *testing.T) {
		db, store := newTestSQLiteStore(t)
		seedMemorySessionWithAgent(t, db, "sess-active", principal.OwnerID, "main")
		seedMemorySessionWithAgent(t, db, "sess-other", principal.OwnerID, "main")
		seedSQLiteMemoryDoc(t, store, "mem-active", "sess-active", KindEventText, 1, 1, "redis cluster maintenance tonight", "", now.Add(-time.Minute))
		seedSQLiteMemoryDoc(t, store, "mem-other", "sess-other", KindEventText, 1, 1, "redis cluster backup archived", "", now.Add(-time.Hour))

		service, err := NewService(store, nil, &ServiceOptions{})
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		var logBuf bytes.Buffer
		logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))
		provider, err := NewProvider(service, &ProviderConfig{
			Scopes: testScopes,
			Logger: logger,
			LiveWindow: &staticLiveWindow{
				bySession: map[string]struct {
					endSequence uint64
					compacted   bool
					err         error
				}{
					"sess-active": {endSequence: 5, compacted: true, err: errors.New("db busy")},
				},
			},
			Now: func() time.Time { return now },
		})
		if err != nil {
			t.Fatalf("NewProvider: %v", err)
		}
		evidence, err := provider.RecallTurn(t.Context(), turnRequest("sess-active", "redis cluster"))
		if err != nil {
			t.Fatalf("RecallTurn: %v", err)
		}
		if evidence == nil || len(evidence.Documents) != 1 || evidence.Documents[0].ID != "mem-other" {
			t.Fatalf("evidence = %+v, want only cross-session mem-other on lookup error", evidence)
		}
		if !strings.Contains(logBuf.String(), "memory live window lookup failed") {
			t.Errorf("debug log missing lookup failure record: %q", logBuf.String())
		}
	})

	t.Run("hybrid vector path enforces ExcludeSessionID and MaxToSequence", func(t *testing.T) {
		db, store := newTestSQLiteStore(t)
		seedMemorySessionWithAgent(t, db, "sess-active", principal.OwnerID, "main")
		seedMemorySessionWithAgent(t, db, "sess-past", principal.OwnerID, "main")

		embedder := &deterministicEmbedder{
			vectors: map[string][]float32{
				"tiket penerbangan jepang":            {1, 0, 0, 0},
				"rencana terbang tokyo sesi aktif 2":  {0.99, 0.14, 0, 0},
				"rencana terbang tokyo sesi aktif 12": {0.995, 0.1, 0, 0},
				"jadwal liburan kyoto sesi lama":      {0.97, 0.24, 0, 0},
			},
		}
		service, err := NewService(store, nil, &ServiceOptions{
			EmbeddingEnabled: true,
			Embedder:         embedder,
			Embedding: &EmbeddingSettings{
				Fingerprint: "fp-live-window",
				Dimensions:  4,
				BatchSize:   16,
			},
			Vectors: store,
		})
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}

		seedSQLiteMemoryDoc(t, store, "vec-active-2", "sess-active", KindEventText, 2, 2, "rencana terbang tokyo sesi aktif 2", "", now.Add(-2*time.Hour))
		seedSQLiteMemoryDoc(t, store, "vec-active-12", "sess-active", KindEventText, 12, 12, "rencana terbang tokyo sesi aktif 12", "", now.Add(-time.Minute))
		seedSQLiteMemoryDoc(t, store, "vec-past-1", "sess-past", KindEventText, 1, 1, "jadwal liburan kyoto sesi lama", "", now.Add(-3*time.Hour))
		if embedded, err := service.BackfillEmbeddingsOnce(t.Context(), 50); err != nil || embedded != 3 {
			t.Fatalf("BackfillEmbeddingsOnce = (%d, %v), want (3, nil)", embedded, err)
		}

		uncompactedProvider, err := NewProvider(service, &ProviderConfig{
			Scopes:     testScopes,
			LiveWindow: &staticLiveWindow{},
			Now:        func() time.Time { return now },
		})
		if err != nil {
			t.Fatalf("NewProvider(uncompacted): %v", err)
		}
		req := &turn.TurnRequest{
			TurnID:         "turn-vec-1",
			SessionID:      "sess-active",
			PrincipalID:    principal.OwnerID,
			PrincipalClass: principal.ClassOwner,
			AgentID:        "main",
			Parts:          []runtimeingress.InputPart{{Text: "tiket penerbangan jepang"}},
		}
		uncompacted, err := uncompactedProvider.RecallTurn(t.Context(), req)
		if err != nil {
			t.Fatalf("RecallTurn(uncompacted): %v", err)
		}
		if uncompacted == nil || len(uncompacted.Documents) != 1 || uncompacted.Documents[0].ID != "vec-past-1" {
			t.Fatalf("uncompacted hybrid recall = %+v, want only vec-past-1", uncompacted)
		}

		compactedProvider, err := NewProvider(service, &ProviderConfig{
			Scopes: testScopes,
			LiveWindow: &staticLiveWindow{
				bySession: map[string]struct {
					endSequence uint64
					compacted   bool
					err         error
				}{
					"sess-active": {endSequence: 5, compacted: true},
				},
			},
			Now: func() time.Time { return now },
		})
		if err != nil {
			t.Fatalf("NewProvider(compacted): %v", err)
		}
		compacted, err := compactedProvider.RecallTurn(t.Context(), req)
		if err != nil {
			t.Fatalf("RecallTurn(compacted): %v", err)
		}
		if compacted == nil {
			t.Fatal("compacted hybrid recall = nil")
		}
		gotIDs := make([]string, 0, len(compacted.Documents))
		for _, doc := range compacted.Documents {
			gotIDs = append(gotIDs, doc.ID)
		}
		if !slices.Contains(gotIDs, "vec-active-2") || !slices.Contains(gotIDs, "vec-past-1") {
			t.Errorf("compacted hybrid ids = %v, want vec-active-2 and vec-past-1", gotIDs)
		}
		if slices.Contains(gotIDs, "vec-active-12") {
			t.Errorf("live vector doc vec-active-12 leaked beyond MaxToSequence=5: %v", gotIDs)
		}

		vecExcluded, err := store.SearchVectors(t.Context(), &VectorQuery{
			OwnerID:          principal.OwnerID,
			AgentIDs:         mainPersona,
			ExcludeSessionID: "sess-active",
			Fingerprint:      "fp-live-window",
			Dimensions:       4,
			QueryVector:      []float32{1, 0, 0, 0},
			Limit:            10,
			Now:              now,
		})
		if err != nil {
			t.Fatalf("SearchVectors(ExcludeSessionID): %v", err)
		}
		if len(vecExcluded.Hits) != 1 || vecExcluded.Hits[0].ID != "vec-past-1" {
			t.Errorf("SearchVectors(ExcludeSessionID) = %+v, want only vec-past-1", vecExcluded.Hits)
		}

		vecCapped, err := store.SearchVectors(t.Context(), &VectorQuery{
			OwnerID:       principal.OwnerID,
			AgentIDs:      mainPersona,
			SessionID:     "sess-active",
			MaxToSequence: 5,
			Fingerprint:   "fp-live-window",
			Dimensions:    4,
			QueryVector:   []float32{1, 0, 0, 0},
			Limit:         10,
			Now:           now,
		})
		if err != nil {
			t.Fatalf("SearchVectors(MaxToSequence): %v", err)
		}
		if len(vecCapped.Hits) != 1 || vecCapped.Hits[0].ID != "vec-active-2" {
			t.Errorf("SearchVectors(MaxToSequence) = %+v, want only vec-active-2", vecCapped.Hits)
		}

		ftsHits, err := store.Search(t.Context(), &StoredQuery{
			OwnerID:       principal.OwnerID,
			AgentIDs:      mainPersona,
			SessionID:     "sess-active",
			MaxToSequence: 5,
			Terms:         "terbang tokyo",
			Mode:          MatchFallbackOR,
			Now:           now,
			Limit:         10,
		})
		if err != nil {
			t.Fatalf("Search(MaxToSequence): %v", err)
		}
		if len(ftsHits) != 1 || ftsHits[0].ID != "vec-active-2" {
			t.Errorf("Search(MaxToSequence) = %+v, want only vec-active-2", ftsHits)
		}

		explicitSearch, _, err := service.SearchWithMode(t.Context(), &SearchRequest{
			OwnerID:        principal.OwnerID,
			PrincipalClass: principal.ClassOwner,
			AgentIDs:       mainPersona,
			SessionID:      "sess-active",
			Query:          "tiket penerbangan jepang",
			Now:            now,
			Limit:          10,
		})
		if err != nil {
			t.Fatalf("SearchWithMode(hybrid): %v", err)
		}
		if len(explicitSearch) != 2 {
			t.Fatalf("SearchWithMode(sess-active) = %d hits, want both active docs unfiltered", len(explicitSearch))
		}
	})
}

func TestRecallDeduplicatesSummariesAndNearDuplicates(t *testing.T) {
	now := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)

	t.Run("summary suppresses covered raw events in same session only", func(t *testing.T) {
		db, store := newTestSQLiteStore(t)
		seedMemorySessionWithAgent(t, db, "sess-past", principal.OwnerID, "main")
		seedMemorySessionWithAgent(t, db, "sess-other", principal.OwnerID, "main")

		seedSQLiteMemoryDoc(t, store, "mem-raw-2", "sess-past", KindEventText, 2, 2, "kubernetes cluster upgrade blueprint alpha", "", now.Add(-10*time.Minute))
		seedSQLiteMemoryDoc(t, store, "mem-raw-4", "sess-past", KindEventText, 4, 4, "kubernetes cluster upgrade checklist bravo", "", now.Add(-11*time.Minute))
		seedSQLiteMemoryDoc(t, store, "mem-sum-1-5", "sess-past", KindSummary, 1, 5, "kubernetes cluster upgrade range digest", "memory-summary-v1", now.Add(-20*time.Minute))
		seedSQLiteMemoryDoc(t, store, "mem-raw-7", "sess-past", KindEventText, 7, 7, "kubernetes cluster upgrade postmortem gamma", "", now.Add(-30*time.Minute))
		seedSQLiteMemoryDoc(t, store, "mem-other-2", "sess-other", KindEventText, 2, 2, "kubernetes cluster upgrade staging delta", "", now.Add(-40*time.Minute))

		service, err := NewService(store, nil, &ServiceOptions{MaxDocuments: 10, TokenBudget: 2000})
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		docs, err := service.Recall(t.Context(), &RecallRequest{
			OwnerID:             principal.OwnerID,
			AgentIDs:            mainPersona,
			SessionID:           "sess-current",
			Query:               "kubernetes cluster upgrade",
			Now:                 now,
			ExcludeActiveWindow: true,
		})
		if err != nil {
			t.Fatalf("Recall: %v", err)
		}
		gotIDs := make([]string, 0, len(docs))
		for _, doc := range docs {
			gotIDs = append(gotIDs, doc.ID)
		}
		if !slices.Contains(gotIDs, "mem-sum-1-5") {
			t.Fatalf("summary mem-sum-1-5 missing: %v", gotIDs)
		}
		if slices.Contains(gotIDs, "mem-raw-2") || slices.Contains(gotIDs, "mem-raw-4") {
			t.Errorf("covered raw events were not suppressed by summary [1..5]: %v", gotIDs)
		}
		if !slices.Contains(gotIDs, "mem-raw-7") {
			t.Errorf("uncovered raw event mem-raw-7 suppressed: %v", gotIDs)
		}
		if !slices.Contains(gotIDs, "mem-other-2") {
			t.Errorf("different-session event mem-other-2 suppressed: %v", gotIDs)
		}
	})

	t.Run("exact, contained substring, and Jaccard near-duplicates are suppressed while distinct docs fill budget", func(t *testing.T) {
		db, store := newTestSQLiteStore(t)
		seedMemorySessionWithAgent(t, db, "sess-1", principal.OwnerID, "main")
		seedMemorySessionWithAgent(t, db, "sess-2", principal.OwnerID, "main")

		seedSQLiteMemoryDoc(
			t, store, "mem-primary", "sess-1", KindEventText, 1, 1,
			"database migration schedule finalized for production cluster europe west region tomorrow morning",
			"", now.Add(-time.Minute),
		)
		seedSQLiteMemoryDoc(
			t, store, "mem-exact-dup", "sess-2", KindEventText, 1, 1,
			"  DATABASE   migration schedule   finalized for production cluster europe west region tomorrow morning  ",
			"", now.Add(-2*time.Minute),
		)
		seedSQLiteMemoryDoc(
			t, store, "mem-substring-dup", "sess-2", KindEventText, 2, 2,
			"finalized for production cluster europe west region",
			"", now.Add(-3*time.Minute),
		)
		seedSQLiteMemoryDoc(
			t, store, "mem-jaccard-dup", "sess-2", KindEventText, 3, 3,
			"database migration schedule finalized for production cluster europe west region tomorrow evening",
			"", now.Add(-4*time.Minute),
		)
		seedSQLiteMemoryDoc(
			t, store, "mem-short-distinct", "sess-2", KindEventText, 4, 4,
			"database migration rollback",
			"", now.Add(-5*time.Minute),
		)
		seedSQLiteMemoryDoc(
			t, store, "mem-unique-2", "sess-2", KindEventText, 5, 5,
			"database migration checksum verification requires read replica pause and audit snapshot",
			"", now.Add(-6*time.Minute),
		)

		service, err := NewService(store, nil, &ServiceOptions{MaxDocuments: 3, TokenBudget: 2000})
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		docs, err := service.Recall(t.Context(), &RecallRequest{
			OwnerID:             principal.OwnerID,
			AgentIDs:            mainPersona,
			SessionID:           "sess-live",
			Query:               "database migration schedule production cluster europe",
			MaxDocuments:        3,
			Now:                 now,
			ExcludeActiveWindow: true,
		})
		if err != nil {
			t.Fatalf("Recall: %v", err)
		}
		gotIDs := make([]string, 0, len(docs))
		for _, doc := range docs {
			gotIDs = append(gotIDs, doc.ID)
		}
		if len(gotIDs) != 3 {
			t.Fatalf("recalled = %v, want 3 unique docs filling maxDocs budget", gotIDs)
		}
		for _, banned := range []string{"mem-exact-dup", "mem-substring-dup", "mem-jaccard-dup"} {
			if slices.Contains(gotIDs, banned) {
				t.Errorf("duplicate %s leaked into recall: %v", banned, gotIDs)
			}
		}
		for _, want := range []string{"mem-primary", "mem-short-distinct", "mem-unique-2"} {
			if !slices.Contains(gotIDs, want) {
				t.Errorf("distinct doc %s missing from recall: %v", want, gotIDs)
			}
		}
	})
}
