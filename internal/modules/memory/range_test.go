package memory

import (
	"context"
	"github.com/anggasct/aura/internal/platform/fault"
	"testing"
	"time"
)

func rangeServiceWithStore(store *fakeDocumentStore) *Service {
	service, err := NewService(store, &fakeSecrets{known: map[string]bool{}}, &ServiceOptions{RangeThreshold: 6, RangeLiveWindow: 2})
	if err != nil {
		panic(err)
	}
	return service
}

func seedRangeSession(t *testing.T, service *Service, session string, count int) {
	t.Helper()
	now := time.Now().UTC()
	topics := []string{"primary cluster snapshot", "offsite vault replication", "ledger integrity audit", "cold storage rotation", "replica failover verification", "checksum manifest upload"}
	for i := 1; i <= count; i++ {
		prefix := "archive backup"
		if i > 4 {
			prefix = "live backup"
		}
		topic := topics[(i-1)%len(topics)]
		event := batchEvent(t, session, uint64(i), "user", "turn.message", prefix+" "+topic+" "+string(rune('a'+i)))
		event.CreatedAt = now
		if _, _, err := service.ProjectEvent(t.Context(), "owner-1", event); err != nil {
			t.Fatalf("seed %d: %v", i, err)
		}
	}
}

func TestRangeSummaryCreatesOneLinkedDoc(t *testing.T) {
	store := newFakeDocumentStore()
	service := rangeServiceWithStore(store)
	seedRangeSession(t, service, "sess-range", 6)
	summarizer := &fakeSummarizer{text: "archive backup digest"}
	result, summarized, err := service.SummarizeClosedRange(t.Context(), "owner-1", "sess-range", capableModel(), summarizer)
	if err != nil {
		t.Fatalf("SummarizeClosedRange(): %v", err)
	}
	if !summarized || result.Summary == "" {
		t.Fatalf("summarized = %v, result = %+v", summarized, result)
	}
	if summarizer.calls != 1 {
		t.Fatalf("calls = %d, want 1", summarizer.calls)
	}
	for _, document := range summarizer.last.Documents {
		if document.PromptVersion != "" {
			t.Errorf("summary input includes derived doc %+v, want raw only", document)
		}
	}
	summaries, err := store.ListSessionDocumentsByKind(t.Context(), "owner-1", "sess-range", KindSummary, 10)
	if err != nil {
		t.Fatalf("list summaries: %v", err)
	}
	if len(summaries) != 1 {
		t.Fatalf("summaries = %d, want 1", len(summaries))
	}
	summary := summaries[0]
	if summary.SessionID != "sess-range" || summary.FromSequence != 1 || summary.ToSequence != 4 {
		t.Errorf("range = %s %d-%d, want sess-range 1-4", summary.SessionID, summary.FromSequence, summary.ToSequence)
	}
	if summary.PromptVersion == "" || summary.ExpiresAt == nil {
		t.Errorf("provenance missing: %+v", summary)
	}
	again, resummarized, err := service.SummarizeClosedRange(t.Context(), "owner-1", "sess-range", capableModel(), summarizer)
	if err != nil {
		t.Fatalf("second pass: %v", err)
	}
	if resummarized || again.Summary != "" {
		t.Errorf("second pass summarized = %v, want idempotent skip", resummarized)
	}
	if summarizer.calls != 1 {
		t.Errorf("calls = %d, want still 1", summarizer.calls)
	}
	summaries, err = store.ListSessionDocumentsByKind(t.Context(), "owner-1", "sess-range", KindSummary, 10)
	if err != nil || len(summaries) != 1 {
		t.Errorf("summaries after replay = %d, %v; want still 1", len(summaries), err)
	}
}

func TestRangeSummaryBelowThresholdStaysRaw(t *testing.T) {
	store := newFakeDocumentStore()
	service := rangeServiceWithStore(store)
	seedRangeSession(t, service, "sess-tiny", 2)
	summarizer := &fakeSummarizer{text: "archive backup digest"}
	_, summarized, err := service.SummarizeClosedRange(t.Context(), "owner-1", "sess-tiny", capableModel(), summarizer)
	if err != nil {
		t.Fatalf("SummarizeClosedRange(): %v", err)
	}
	if summarized || summarizer.calls != 0 {
		t.Errorf("summarized = %v, calls = %d; want raw-only", summarized, summarizer.calls)
	}
	summaries, err := store.ListSessionDocumentsByKind(t.Context(), "owner-1", "sess-tiny", KindSummary, 10)
	if err != nil || len(summaries) != 0 {
		t.Errorf("summaries = %d, %v; want none", len(summaries), err)
	}
}

func TestRangeRecallOrdersSummaryFirstForOldLiveRawFirst(t *testing.T) {
	store := newFakeDocumentStore()
	service := rangeServiceWithStore(store)
	seedRangeSession(t, service, "sess-range", 6)
	summarizer := &fakeSummarizer{text: "archive backup digest"}
	if _, _, err := service.SummarizeClosedRange(t.Context(), "owner-1", "sess-range", capableModel(), summarizer); err != nil {
		t.Fatalf("summarize: %v", err)
	}
	old, err := service.Recall(t.Context(), &RecallRequest{AgentIDs: mainPersona, OwnerID: "owner-1", SessionID: "sess-range", Query: "backup archive"})
	if err != nil {
		t.Fatalf("Recall(): %v", err)
	}
	if len(old) == 0 || old[0].PromptVersion == "" {
		t.Fatalf("old-range recall first = %+v, want summary first", old)
	}
	for _, document := range old[1:] {
		if document.PromptVersion != "" {
			t.Errorf("multiple summaries in old recall: %+v", old)
			break
		}
	}
	all, err := service.Recall(t.Context(), &RecallRequest{AgentIDs: mainPersona, OwnerID: "owner-1", SessionID: "sess-range", Query: "backup"})
	if err != nil {
		t.Fatalf("Recall(): %v", err)
	}
	if len(all) != 3 {
		t.Fatalf("documents = %d, want 3 (2 live + 1 summary, covered raw deduplicated)", len(all))
	}
	if all[0].PromptVersion != "" || all[1].PromptVersion != "" {
		t.Errorf("first two must be live raw, got %+v", all[:2])
	}
	if all[0].FromSequence <= 4 || all[1].FromSequence <= 4 {
		t.Errorf("live docs must be seq > 4, got %+v", all[:2])
	}
	if all[2].PromptVersion == "" || all[2].FromSequence != 1 || all[2].ToSequence != 4 {
		t.Errorf("third must be summary covering 1-4, got %+v", all[2])
	}
}

func TestRangeReopenMarksStaleUntilRebuild(t *testing.T) {
	store := newFakeDocumentStore()
	service := rangeServiceWithStore(store)
	seedRangeSessionWithGap(t, service, "sess-range", 6, 3)
	summarizer := &fakeSummarizer{text: "archive backup digest"}
	if _, _, err := service.SummarizeClosedRange(t.Context(), "owner-1", "sess-range", capableModel(), summarizer); err != nil {
		t.Fatalf("summarize: %v", err)
	}
	event := batchEvent(t, "sess-range", 3, "user", "turn.message", "gap fill note c")
	if _, _, err := service.ProjectEvent(t.Context(), "owner-1", event); err != nil {
		t.Fatalf("reopen: %v", err)
	}
	summaries, err := store.ListSessionDocumentsByKind(t.Context(), "owner-1", "sess-range", KindSummary, 10)
	if err != nil || len(summaries) != 0 {
		t.Fatalf("summaries after reopen = %d, %v; want stale-removed", len(summaries), err)
	}
	fallback, err := service.Recall(t.Context(), &RecallRequest{AgentIDs: mainPersona, OwnerID: "owner-1", SessionID: "sess-range", Query: "backup archive"})
	if err != nil {
		t.Fatalf("Recall(): %v", err)
	}
	for _, document := range fallback {
		if document.PromptVersion != "" {
			t.Fatalf("stale summary served: %+v", fallback)
		}
	}
	if _, resummarized, err := service.SummarizeClosedRange(t.Context(), "owner-1", "sess-range", capableModel(), summarizer); err != nil {
		t.Fatalf("rebuild: %v", err)
	} else if !resummarized {
		t.Fatal("rebuild skipped")
	}
	summaries, err = store.ListSessionDocumentsByKind(t.Context(), "owner-1", "sess-range", KindSummary, 10)
	if err != nil || len(summaries) != 1 {
		t.Fatalf("summaries after rebuild = %d, %v; want 1", len(summaries), err)
	}
	if summaries[0].FromSequence != 1 || summaries[0].ToSequence != 5 {
		t.Errorf("rebuilt range = %d-%d, want 1-5", summaries[0].FromSequence, summaries[0].ToSequence)
	}
}

func TestRangeReopenMarksStaleBeyondTenChunks(t *testing.T) {
	store := newFakeDocumentStore()
	service := rangeServiceWithStore(store)
	summarizer := &fakeSummarizer{text: "archive backup digest"}
	project := func(sequence uint64) {
		t.Helper()
		event := batchEvent(t, "sess-range", sequence, "user", "turn.message", "archive backup old note")
		event.CreatedAt = time.Now().UTC()
		if _, _, err := service.ProjectEvent(t.Context(), "owner-1", event); err != nil {
			t.Fatalf("project %d: %v", sequence, err)
		}
	}
	summarize := func() {
		t.Helper()
		if _, _, err := service.SummarizeClosedRange(t.Context(), "owner-1", "sess-range", capableModel(), summarizer); err != nil {
			t.Fatalf("summarize: %v", err)
		}
	}

	for sequence := uint64(1); sequence <= 6; sequence++ {
		project(sequence)
	}
	summarize()
	for sequence := uint64(7); sequence <= 24; sequence++ {
		project(sequence)
		if sequence%2 == 0 {
			summarize()
		}
	}

	project(25)
	project(27)
	project(28)
	project(29)
	summarize()

	summaries, err := store.ListSessionDocumentsByKind(t.Context(), "owner-1", "sess-range", KindSummary, maxRangeSummaries)
	if err != nil {
		t.Fatalf("list summaries: %v", err)
	}
	if len(summaries) != 11 {
		t.Fatalf("summaries = %d, want 11 before reopen", len(summaries))
	}
	newest := summaries[len(summaries)-1]
	if newest.FromSequence > 26 || newest.ToSequence < 26 {
		t.Fatalf("newest summary = %d-%d, want it to span the skipped sequence 26", newest.FromSequence, newest.ToSequence)
	}

	project(26)

	summaries, err = store.ListSessionDocumentsByKind(t.Context(), "owner-1", "sess-range", KindSummary, maxRangeSummaries)
	if err != nil {
		t.Fatalf("list summaries after reopen: %v", err)
	}
	if len(summaries) != 0 {
		t.Fatalf("summaries after reopen = %d, want stale-removed", len(summaries))
	}
	fallback, err := service.Recall(t.Context(), &RecallRequest{AgentIDs: mainPersona, OwnerID: "owner-1", SessionID: "sess-range", Query: "backup archive"})
	if err != nil {
		t.Fatalf("Recall(): %v", err)
	}
	for _, document := range fallback {
		if document.PromptVersion != "" {
			t.Fatalf("stale summary served after reopen: %+v", document)
		}
	}

	if _, resummarized, err := service.SummarizeClosedRange(t.Context(), "owner-1", "sess-range", capableModel(), summarizer); err != nil {
		t.Fatalf("rebuild: %v", err)
	} else if !resummarized {
		t.Fatal("rebuild skipped")
	}
	summaries, err = store.ListSessionDocumentsByKind(t.Context(), "owner-1", "sess-range", KindSummary, maxRangeSummaries)
	if err != nil || len(summaries) == 0 {
		t.Fatalf("summaries after rebuild = %d, %v; want rebuilt", len(summaries), err)
	}
	covered := false
	for _, summary := range summaries {
		if summary.FromSequence <= 26 && summary.ToSequence >= 26 {
			covered = true
		}
	}
	if !covered {
		t.Fatalf("rebuilt summaries %+v do not cover reopened sequence 26", summaries)
	}
}

func TestRangeSummaryCoversNewlyClosedTurnsWithoutPerTurnReSummarizing(t *testing.T) {
	store := newFakeDocumentStore()
	service := rangeServiceWithStore(store)
	seedRangeSession(t, service, "sess-range", 6)
	summarizer := &fakeSummarizer{text: "archive backup digest"}
	if _, _, err := service.SummarizeClosedRange(t.Context(), "owner-1", "sess-range", capableModel(), summarizer); err != nil {
		t.Fatalf("summarize: %v", err)
	}
	if summarizer.calls != 1 {
		t.Fatalf("calls = %d, want 1", summarizer.calls)
	}
	for i := 7; i <= 10; i++ {
		event := batchEvent(t, "sess-range", uint64(i), "user", "turn.message", "live backup recent note "+string(rune('a'+i)))
		if _, _, err := service.ProjectEvent(t.Context(), "owner-1", event); err != nil {
			t.Fatalf("project %d: %v", i, err)
		}
		if _, _, err := service.SummarizeClosedRange(t.Context(), "owner-1", "sess-range", capableModel(), summarizer); err != nil {
			t.Fatalf("pass %d: %v", i, err)
		}
	}
	if summarizer.calls != 3 {
		t.Errorf("calls = %d, want 3 bounded growth passes across ten turns", summarizer.calls)
	}
	summaries, err := store.ListSessionDocumentsByKind(t.Context(), "owner-1", "sess-range", KindSummary, 10)
	if err != nil {
		t.Fatalf("list summaries: %v", err)
	}
	if len(summaries) != 3 {
		t.Fatalf("summaries = %d, want 3 contiguous chunks", len(summaries))
	}
	if summaries[0].FromSequence != 1 || summaries[0].ToSequence != 4 {
		t.Errorf("first summary = %d-%d, want 1-4", summaries[0].FromSequence, summaries[0].ToSequence)
	}
	if summaries[1].FromSequence != 5 || summaries[1].ToSequence != 6 {
		t.Errorf("second summary = %d-%d, want 5-6", summaries[1].FromSequence, summaries[1].ToSequence)
	}
	if summaries[2].FromSequence != 7 || summaries[2].ToSequence != 8 {
		t.Errorf("third summary = %d-%d, want 7-8", summaries[2].FromSequence, summaries[2].ToSequence)
	}
	recalled, err := service.Recall(t.Context(), &RecallRequest{AgentIDs: mainPersona, OwnerID: "owner-1", SessionID: "sess-range", Query: "backup archive"})
	if err != nil {
		t.Fatalf("Recall(): %v", err)
	}
	if len(recalled) == 0 || recalled[0].PromptVersion == "" {
		t.Fatalf("old-range recall first = %+v, want summary first", recalled)
	}
}

func TestRangeSummaryCoversClosedRangeBeyondFetchLimit(t *testing.T) {
	store := newFakeDocumentStore()
	service := rangeServiceWithStore(store)
	seedRangeSession(t, service, "sess-range", 260)
	summarizer := &fakeSummarizer{text: "archive backup digest"}
	if _, _, err := service.SummarizeClosedRange(t.Context(), "owner-1", "sess-range", capableModel(), summarizer); err != nil {
		t.Fatalf("summarize: %v", err)
	}
	summaries, err := store.ListSessionDocumentsByKind(t.Context(), "owner-1", "sess-range", KindSummary, 10)
	if err != nil {
		t.Fatalf("list summaries: %v", err)
	}
	if len(summaries) != 2 {
		t.Fatalf("summaries = %d, want 2 chunks beyond the fetch limit", len(summaries))
	}
	if summaries[0].FromSequence != 1 || summaries[0].ToSequence != 200 {
		t.Errorf("first summary = %d-%d, want 1-200", summaries[0].FromSequence, summaries[0].ToSequence)
	}
	if summaries[1].FromSequence != 201 || summaries[1].ToSequence != 258 {
		t.Errorf("second summary = %d-%d, want 201-258", summaries[1].FromSequence, summaries[1].ToSequence)
	}
	covered := summaries[0].FromSequence
	for i := range summaries {
		if summaries[i].FromSequence > covered+1 {
			t.Fatalf("gap before summary %d-%d, covered through %d", summaries[i].FromSequence, summaries[i].ToSequence, covered)
		}
		if summaries[i].ToSequence > covered {
			covered = summaries[i].ToSequence
		}
	}
	if covered != 258 {
		t.Errorf("covered through %d, want the full closed range through 258", covered)
	}
}

func seedRangeSessionWithGap(t *testing.T, service *Service, session string, count int, gap uint64) {
	t.Helper()
	now := time.Now().UTC()
	seeded := 0
	for i := uint64(1); seeded < count; i++ {
		if i == gap {
			continue
		}
		content := "archive backup old note"
		if i > 4 {
			content = "live backup recent note"
		}
		event := batchEvent(t, session, i, "user", "turn.message", content+" "+string(rune('a'+i)))
		event.CreatedAt = now
		if _, _, err := service.ProjectEvent(t.Context(), "owner-1", event); err != nil {
			t.Fatalf("seed %d: %v", i, err)
		}
		seeded++
	}
}

func TestRangeCapabilitySkipLeavesZeroDocs(t *testing.T) {
	store := newFakeDocumentStore()
	sink := &observationSink{}
	service, err := NewService(store, &fakeSecrets{known: map[string]bool{}}, &ServiceOptions{
		RangeThreshold:  6,
		RangeLiveWindow: 2,
		Observer:        sink.observe,
	})
	if err != nil {
		t.Fatalf("NewService(): %v", err)
	}
	seedRangeSession(t, service, "sess-range", 6)
	incapable := capableModel()
	incapable.StructuredOutput = false
	summarizer := &fakeSummarizer{text: "unused"}
	_, summarized, err := service.SummarizeClosedRange(t.Context(), "owner-1", "sess-range", incapable, summarizer)
	if err != nil {
		t.Fatalf("SummarizeClosedRange(): %v", err)
	}
	if summarized {
		t.Error("incapable model summarized")
	}
	if summarizer.calls != 0 {
		t.Errorf("model called %d times, want 0", summarizer.calls)
	}
	if len(sink.observations) != 1 {
		t.Fatalf("observations = %d, want 1", len(sink.observations))
	}
	observation := sink.observations[0]
	if observation.Outcome != string(ErrorCodeModelCapabilityUnsupported) || observation.Summarized {
		t.Errorf("observation = %+v, want capability skip", observation)
	}
	summaries, err := store.ListSessionDocumentsByKind(t.Context(), "owner-1", "sess-range", KindSummary, 10)
	if err != nil || len(summaries) != 0 {
		t.Errorf("summaries = %d, %v; want zero", len(summaries), err)
	}
}

func TestRangeValidation(t *testing.T) {
	store := newFakeDocumentStore()
	service := rangeServiceWithStore(store)
	summarizer := &fakeSummarizer{text: "x"}
	if _, _, err := service.SummarizeClosedRange(t.Context(), "", "sess-1", capableModel(), summarizer); err == nil {
		t.Error("empty owner accepted")
	}
	if _, _, err := service.SummarizeClosedRange(t.Context(), "owner-1", "", capableModel(), summarizer); err == nil {
		t.Error("empty session accepted")
	}
	if _, _, err := service.SummarizeClosedRange(t.Context(), "owner-1", "sess-1", nil, summarizer); err == nil {
		t.Error("nil model accepted")
	}
	if _, _, err := service.SummarizeClosedRange(t.Context(), "owner-1", "sess-1", capableModel(), nil); err == nil {
		t.Error("nil summarizer accepted")
	}
	var nilCtx context.Context
	if _, _, err := service.SummarizeClosedRange(nilCtx, "owner-1", "sess-1", capableModel(), summarizer); err == nil {
		t.Error("nil context accepted")
	}
	var nilService *Service
	if _, _, err := nilService.SummarizeClosedRange(t.Context(), "owner-1", "sess-1", capableModel(), summarizer); err == nil {
		t.Error("nil service accepted")
	}
	for _, config := range []ServiceOptions{{RangeThreshold: -1}, {RangeThreshold: maxRangeThreshold + 1}, {RangeLiveWindow: -1}, {RangeLiveWindow: maxRangeLiveWindow + 1}} {
		if _, err := NewService(newFakeDocumentStore(), nil, &config); err == nil {
			t.Errorf("invalid range config accepted: %+v", config)
		} else if code, ok := fault.CodeOf[ErrorCode](err); !ok || code != ErrorCodeBudgetInvalid {
			t.Errorf("code = %v, %v; want budget invalid", code, ok)
		}
	}
}
