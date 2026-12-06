package profile

import (
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"

	stdcontext "context"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/turn"
)

type fakeCaller struct {
	mu      sync.Mutex
	results []*ExtractResult
	errs    []error
	calls   int
	last    *ExtractRequest
}

func (f *fakeCaller) Extract(_ stdcontext.Context, req *ExtractRequest) (*ExtractResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.last = req
	if len(f.errs) > 0 {
		err := f.errs[0]
		f.errs = f.errs[1:]
		return nil, err
	}
	if len(f.results) == 0 {
		return nil, errors.New("no scripted result")
	}
	result := f.results[0]
	f.results = f.results[1:]
	return result, nil
}

func testExtractor(t *testing.T, caller ModelCaller, capacity int) (*Extractor, *fakeRegistry) {
	t.Helper()
	registry := newFakeRegistry()
	service, err := NewService(registry, ServiceOptions{MinConfidence: 0.70})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	extractor, err := NewExtractor(service, caller, &stubScanner{}, "profiling", CurrentPromptVersion, 2048, capacity, nil)
	if err != nil {
		t.Fatalf("NewExtractor: %v", err)
	}
	return extractor, registry
}

func runExtractor(t *testing.T, extractor *Extractor, registry *fakeRegistry, job Job) {
	t.Helper()
	ctx, cancel := stdcontext.WithCancel(stdcontext.Background())
	defer cancel()
	go extractor.Run(ctx)
	if err := extractor.Enqueue(t.Context(), job); err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		registry.mu.Lock()
		count := len(registry.facts)
		registry.mu.Unlock()
		if count > 0 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("extraction produced no facts")
}

func TestExtractorEndToEnd(t *testing.T) {
	caller := &fakeCaller{results: []*ExtractResult{{
		Text:     `[{"category":"communication","key":"backend","value":"Go","sources":[3]}]`,
		Producer: ModelProducer{Provider: "p", Model: "m", ModelVersion: "v1"},
	}}}
	extractor, registry := testExtractor(t, caller, 64)
	runExtractor(t, extractor, registry, Job{
		OwnerID: "owner-1", SessionID: "sess-1",
		Events: []JobEvent{
			{ID: "evt-1", Sequence: 1, Text: "hello"},
			{ID: "evt-2", Sequence: 3, Text: "i write all backends in Go"},
		},
	})
	stored, found, err := registry.Get(stdcontext.Background(), FactID("owner-1", "communication", "backend", ValueDigest("Go")))
	if err != nil || !found {
		t.Fatalf("Get: %v, %v", err, found)
	}
	if stored.Value != "Go" || stored.Origin != OriginDerived {
		t.Errorf("fact = %+v", stored)
	}
	evidence, err := registry.Evidence(stdcontext.Background(), stored.ID)
	if err != nil || len(evidence) != 1 || evidence[0].SourceEventID != "evt-2" {
		t.Errorf("evidence = %+v, %v", evidence, err)
	}
	if caller.last.Task != "profiling" || len(caller.last.Sources) != 2 {
		t.Errorf("request = %+v", caller.last)
	} else {
		first, second := caller.last.Sources[0], caller.last.Sources[1]
		if first.Sequence != 1 || first.EventID != "evt-1" || first.Text != "hello" {
			t.Errorf("first source = %+v", first)
		}
		if second.Sequence != 3 || second.EventID != "evt-2" || second.Text != "i write all backends in Go" {
			t.Errorf("second source = %+v", second)
		}
	}
}

func TestExtractRequestCarriesSourceIdentity(t *testing.T) {
	caller := &fakeCaller{results: []*ExtractResult{{
		Text:     `[{"category":"communication","key":"backend","value":"Go","sources":[2]}]`,
		Producer: ModelProducer{Provider: "p", Model: "m"},
	}}}
	extractor, registry := testExtractor(t, caller, 64)
	runExtractor(t, extractor, registry, Job{
		OwnerID: "owner-1", SessionID: "sess-1",
		Events: []JobEvent{
			{ID: "evt-1", Sequence: 1, Text: "hello"},
			{ID: "evt-2", Sequence: 2, Text: "i write all backends in Go"},
		},
	})
	if caller.last == nil || len(caller.last.Sources) != 2 {
		t.Fatalf("request = %+v", caller.last)
	}
	got := map[uint64]ExtractSource{}
	for _, source := range caller.last.Sources {
		got[source.Sequence] = source
	}
	if got[1].EventID != "evt-1" || got[1].Text != "hello" {
		t.Errorf("sequence 1 = %+v", got[1])
	}
	if got[2].EventID != "evt-2" || got[2].Text != "i write all backends in Go" {
		t.Errorf("sequence 2 = %+v", got[2])
	}
}

func TestExtractorDropsHallucinatedCitation(t *testing.T) {
	caller := &fakeCaller{results: []*ExtractResult{{
		Text:     `[{"category":"communication","key":"backend","value":"Go","sources":[1,99]}]`,
		Producer: ModelProducer{Provider: "p", Model: "m"},
	}}}
	extractor, registry := testExtractor(t, caller, 64)
	runExtractor(t, extractor, registry, Job{
		OwnerID: "owner-1", SessionID: "sess-1",
		Events: []JobEvent{{ID: "evt-1", Sequence: 1, Text: "i write all backends in Go"}},
	})
	evidence, err := registry.Evidence(stdcontext.Background(), FactID("owner-1", "communication", "backend", ValueDigest("Go")))
	if err != nil {
		t.Fatalf("Evidence: %v", err)
	}
	if len(evidence) != 1 || evidence[0].SourceEventID != "evt-1" {
		t.Errorf("evidence = %+v", evidence)
	}
}

func TestExtractorScreensSensitive(t *testing.T) {
	caller := &fakeCaller{results: []*ExtractResult{{
		Text:     `[{"category":"workflow","key":"db password","value":"hunter2","sources":[1]},{"category":"communication","key":"backend","value":"Go","sources":[1]}]`,
		Producer: ModelProducer{Provider: "p", Model: "m"},
	}}}
	extractor, registry := testExtractor(t, caller, 64)
	runExtractor(t, extractor, registry, Job{
		OwnerID: "owner-1", SessionID: "sess-1",
		Events: []JobEvent{{ID: "evt-1", Sequence: 1, Text: "my db password is hunter2 but i write Go"}},
	})
	registry.mu.Lock()
	count := len(registry.facts)
	registry.mu.Unlock()
	if count != 1 {
		t.Errorf("facts = %d, want only the clean candidate", count)
	}
}

func TestExtractorRejectsUnknownSources(t *testing.T) {
	caller := &fakeCaller{results: []*ExtractResult{{
		Text:     `[{"category":"communication","key":"backend","value":"Go","sources":[99]}]`,
		Producer: ModelProducer{Provider: "p", Model: "m"},
	}}}
	extractor, registry := testExtractor(t, caller, 64)
	ctx, cancel := stdcontext.WithCancel(stdcontext.Background())
	defer cancel()
	go extractor.Run(ctx)
	if err := extractor.Enqueue(t.Context(), Job{
		OwnerID: "owner-1", SessionID: "sess-1",
		Events: []JobEvent{{ID: "evt-1", Sequence: 1, Text: "hello"}},
	}); err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		caller.mu.Lock()
		calls := caller.calls
		caller.mu.Unlock()
		if calls > 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)
	registry.mu.Lock()
	count := len(registry.facts)
	registry.mu.Unlock()
	if count != 0 {
		t.Errorf("facts = %d, want none for unknown sources", count)
	}
}

func TestExtractorRetriesThenDeadLetters(t *testing.T) {
	caller := &fakeCaller{errs: []error{errors.New("boom"), errors.New("boom"), errors.New("boom")}}
	extractor, _ := testExtractor(t, caller, 64)
	ctx, cancel := stdcontext.WithCancel(stdcontext.Background())
	defer cancel()
	go extractor.Run(ctx)
	if err := extractor.Enqueue(t.Context(), Job{
		OwnerID: "owner-1", SessionID: "sess-1",
		Events: []JobEvent{{ID: "evt-1", Sequence: 1, Text: "hello"}},
	}); err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		caller.mu.Lock()
		calls := caller.calls
		caller.mu.Unlock()
		if calls == extractorMaxAttempts {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("retry did not stop at the bound")
}

func TestExtractorRecoversAfterTransient(t *testing.T) {
	caller := &fakeCaller{
		errs:    []error{errors.New("boom")},
		results: []*ExtractResult{{Text: `[{"category":"communication","key":"backend","value":"Go","sources":[1]}]`, Producer: ModelProducer{Provider: "p", Model: "m"}}},
	}
	extractor, registry := testExtractor(t, caller, 64)
	runExtractor(t, extractor, registry, Job{
		OwnerID: "owner-1", SessionID: "sess-1",
		Events: []JobEvent{{ID: "evt-1", Sequence: 1, Text: "go please"}},
	})
	caller.mu.Lock()
	calls := caller.calls
	caller.mu.Unlock()
	if calls != 2 {
		t.Errorf("calls = %d, want one retry", calls)
	}
	registry.mu.Lock()
	count := len(registry.facts)
	registry.mu.Unlock()
	if count != 1 {
		t.Errorf("facts = %d", count)
	}
}

func TestExtractorReprocessingIdempotent(t *testing.T) {
	caller := &fakeCaller{results: []*ExtractResult{
		{Text: `[{"category":"communication","key":"backend","value":"Go","sources":[1]}]`, Producer: ModelProducer{Provider: "p", Model: "m"}},
		{Text: `[{"category":"communication","key":"backend","value":"Go","sources":[1]}]`, Producer: ModelProducer{Provider: "p", Model: "m"}},
	}}
	extractor, registry := testExtractor(t, caller, 64)
	job := Job{
		OwnerID: "owner-1", SessionID: "sess-1",
		Events: []JobEvent{{ID: "evt-1", Sequence: 1, Text: "go please"}},
	}
	ctx, cancel := stdcontext.WithCancel(stdcontext.Background())
	defer cancel()
	go extractor.Run(ctx)
	for range 2 {
		if err := extractor.Enqueue(t.Context(), job); err != nil {
			t.Fatalf("Enqueue: %v", err)
		}
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		caller.mu.Lock()
		calls := caller.calls
		caller.mu.Unlock()
		if calls == 2 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	evidence, err := registry.Evidence(stdcontext.Background(), FactID("owner-1", "communication", "backend", ValueDigest("Go")))
	if err != nil || len(evidence) != 1 {
		t.Errorf("evidence = %+v, %v", evidence, err)
	}
}

func TestEnqueueBackpressure(t *testing.T) {
	caller := &fakeCaller{}
	extractor, _ := testExtractor(t, caller, 1)
	if err := extractor.Enqueue(t.Context(), Job{OwnerID: "o", SessionID: "s", Events: []JobEvent{{ID: "e1", Sequence: 1, Text: "a"}}}); err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	err := extractor.Enqueue(t.Context(), Job{OwnerID: "o", SessionID: "s", Events: []JobEvent{{ID: "e2", Sequence: 2, Text: "b"}}})
	if err == nil {
		t.Fatalf("expected queue-full rejection")
	} else if code, ok := fault.CodeOf[ErrorCode](err); !ok || code != ErrorCodeProfileUnavailable {
		t.Fatalf("code = %v, %v (%v)", code, ok, err)
	}
	if extractor.dropped.Load() != 1 {
		t.Errorf("dropped = %d", extractor.dropped.Load())
	}
}

func TestEnqueueValidation(t *testing.T) {
	caller := &fakeCaller{}
	extractor, _ := testExtractor(t, caller, 64)
	cases := map[string]Job{
		"empty owner":   {SessionID: "s", Events: []JobEvent{{ID: "e", Sequence: 1}}},
		"empty session": {OwnerID: "o", Events: []JobEvent{{ID: "e", Sequence: 1}}},
		"no events":     {OwnerID: "o", SessionID: "s"},
		"empty id":      {OwnerID: "o", SessionID: "s", Events: []JobEvent{{Sequence: 1}}},
		"zero sequence": {OwnerID: "o", SessionID: "s", Events: []JobEvent{{ID: "e"}}},
		"duplicate":     {OwnerID: "o", SessionID: "s", Events: []JobEvent{{ID: "a", Sequence: 1}, {ID: "b", Sequence: 1}}},
	}
	for name, job := range cases {
		t.Run(name, func(t *testing.T) {
			if err := extractor.Enqueue(t.Context(), job); err == nil {
				t.Errorf("expected rejection")
			}
		})
	}
}

func TestNewExtractorRejects(t *testing.T) {
	service, err := NewService(newFakeRegistry(), ServiceOptions{MinConfidence: 0.70})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	caller := &fakeCaller{}
	if _, err := NewExtractor(nil, caller, &stubScanner{}, "profiling", CurrentPromptVersion, 2048, 64, nil); err == nil {
		t.Errorf("expected nil service rejection")
	}
	if _, err := NewExtractor(service, nil, &stubScanner{}, "profiling", CurrentPromptVersion, 2048, 64, nil); err == nil {
		t.Errorf("expected nil caller rejection")
	}
	if _, err := NewExtractor(service, caller, nil, "profiling", CurrentPromptVersion, 2048, 64, nil); err == nil {
		t.Errorf("expected nil scanner rejection")
	}
	if _, err := NewExtractor(service, caller, &stubScanner{}, "", CurrentPromptVersion, 2048, 64, nil); err == nil {
		t.Errorf("expected empty task rejection")
	}
	if _, err := NewExtractor(service, caller, &stubScanner{}, "profiling", "v9", 2048, 64, nil); err == nil {
		t.Errorf("expected prompt rejection")
	}
	if _, err := NewExtractor(service, caller, &stubScanner{}, "profiling", CurrentPromptVersion, 0, 64, nil); err == nil {
		t.Errorf("expected bound rejection")
	}
	if _, err := NewExtractor(service, caller, &stubScanner{}, "profiling", CurrentPromptVersion, 2048, 0, nil); err == nil {
		t.Errorf("expected capacity rejection")
	}
}

func TestExtractorStopsOnCancel(t *testing.T) {
	blocking := &blockingCaller{release: make(chan struct{})}
	extractor, registry := testExtractor(t, blocking, 64)
	ctx, cancel := stdcontext.WithCancel(stdcontext.Background())
	go extractor.Run(ctx)
	if err := extractor.Enqueue(t.Context(), Job{
		OwnerID: "owner-1", SessionID: "sess-1",
		Events: []JobEvent{{ID: "evt-1", Sequence: 1, Text: "hello"}},
	}); err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	time.Sleep(50 * time.Millisecond)
	cancel()
	time.Sleep(100 * time.Millisecond)
	registry.mu.Lock()
	count := len(registry.facts)
	registry.mu.Unlock()
	if count != 0 {
		t.Errorf("facts = %d, want none after cancel", count)
	}
}

type blockingCaller struct {
	release chan struct{}
}

func (b *blockingCaller) Extract(ctx stdcontext.Context, _ *ExtractRequest) (*ExtractResult, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-b.release:
		return &ExtractResult{}, nil
	}
}

func TestExtractorRunReturnsWhenCancelled(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		extractor, _ := testExtractor(t, &fakeCaller{}, 4)
		ctx, cancel := stdcontext.WithCancel(t.Context())
		returned := make(chan struct{})
		go func() {
			defer close(returned)
			extractor.Run(ctx)
		}()
		synctest.Wait()

		cancel()
		<-returned
	})
}

type capturedLogRecord struct {
	level   slog.Level
	message string
	attrs   map[string]string
}

type capturingLogHandler struct {
	mu      *sync.Mutex
	records *[]capturedLogRecord
	prefix  []slog.Attr
}

func newCapturingLogHandler() *capturingLogHandler {
	var records []capturedLogRecord
	return &capturingLogHandler{
		mu:      &sync.Mutex{},
		records: &records,
	}
}

func (h *capturingLogHandler) Enabled(_ stdcontext.Context, _ slog.Level) bool {
	return true
}

func (h *capturingLogHandler) Handle(_ stdcontext.Context, record slog.Record) error {
	attrs := make(map[string]string, len(h.prefix)+record.NumAttrs())
	for _, attr := range h.prefix {
		attrs[attr.Key] = attr.Value.String()
	}
	record.Attrs(func(attr slog.Attr) bool {
		attrs[attr.Key] = attr.Value.String()
		return true
	})
	h.mu.Lock()
	*h.records = append(*h.records, capturedLogRecord{
		level:   record.Level,
		message: record.Message,
		attrs:   attrs,
	})
	h.mu.Unlock()
	return nil
}

func (h *capturingLogHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	combined := append([]slog.Attr(nil), h.prefix...)
	combined = append(combined, attrs...)
	return &capturingLogHandler{
		mu:      h.mu,
		records: h.records,
		prefix:  combined,
	}
}

func (h *capturingLogHandler) WithGroup(_ string) slog.Handler {
	return h
}

func (h *capturingLogHandler) snapshot() []capturedLogRecord {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]capturedLogRecord(nil), (*h.records)...)
}

func TestExtractorLogsWarnOnParseFailureWithoutLeakingContent(t *testing.T) {
	t.Parallel()

	rawModelOutput := "UNPARSEABLE_MODEL_OUTPUT_SENTINEL not valid json"
	userText := "SENSITIVE_USER_TURN_TEXT_SENTINEL"

	caller := &fakeCaller{results: []*ExtractResult{{
		Text:     rawModelOutput,
		Producer: ModelProducer{Provider: "openai", Model: "gpt-4o-mini"},
	}}}
	observer := &recordingObserver{}
	logHandler := newCapturingLogHandler()
	registry := newFakeRegistry()
	service, err := NewService(registry, ServiceOptions{MinConfidence: 0.70})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	extractor, err := NewExtractor(
		service,
		caller,
		&stubScanner{},
		"profiling",
		CurrentPromptVersion,
		2048,
		8,
		slog.New(logHandler),
		WithObserver(observer.observe),
	)
	if err != nil {
		t.Fatalf("NewExtractor: %v", err)
	}

	ctx, cancel := stdcontext.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		extractor.Run(ctx)
	}()
	defer func() {
		cancel()
		<-done
	}()

	if err := extractor.Enqueue(t.Context(), Job{
		OwnerID:   "owner-1",
		SessionID: "sess-1",
		Events:    []JobEvent{{ID: "evt-47", Sequence: 47, Text: userText}},
	}); err != nil {
		t.Fatalf("Enqueue: %v", err)
	}

	observed := observer.waitForResult(t, ResultParseFailed)
	if observed.Kind != ObserveExtraction || observed.Accepted != 0 {
		t.Fatalf("observed = %+v", observed)
	}

	records := logHandler.snapshot()
	warnMatches := 0
	for _, rec := range records {
		if strings.Contains(rec.message, rawModelOutput) || strings.Contains(rec.message, userText) {
			t.Fatalf("log message leaked content: %+v", rec)
		}
		for k, v := range rec.attrs {
			if strings.Contains(k, rawModelOutput) || strings.Contains(k, userText) ||
				strings.Contains(v, rawModelOutput) || strings.Contains(v, userText) {
				t.Fatalf("log attribute leaked content: %s=%q", k, v)
			}
		}
		if rec.level == slog.LevelWarn && rec.message == "profile extraction parse failed" && rec.attrs["component"] == "profile" {
			warnMatches++
		}
	}
	if warnMatches != 1 {
		t.Fatalf("warn log matches = %d, want 1; records = %+v", warnMatches, records)
	}

	registry.mu.Lock()
	factCount := len(registry.facts)
	registry.mu.Unlock()
	if factCount != 0 {
		t.Fatalf("facts = %d, want 0 on parse failure", factCount)
	}
}

type failingListRegistry struct {
	*fakeRegistry
	listErr       error
	failOnlyState string
}

func (r *failingListRegistry) List(ctx stdcontext.Context, ownerID, status, category string, limit int) ([]Fact, error) {
	if r.failOnlyState == "" || status == r.failOnlyState {
		return nil, r.listErr
	}
	return r.fakeRegistry.List(ctx, ownerID, status, category, limit)
}

func TestExtractorIncludesBoundedExistingFacts(t *testing.T) {
	t.Parallel()

	t.Run("orders verified active then active then candidates by confidence desc and id asc", func(t *testing.T) {
		t.Parallel()
		registry := newFakeRegistry()
		now := time.Now().UTC()
		seed := []Fact{
			{ID: "pf-cand-low", OwnerID: "owner-1", Category: "workflow", Key: "shell", Value: "zsh", Status: StatusCandidate, Confidence: 0.60},
			{ID: "pf-cand-high-b", OwnerID: "owner-1", Category: "workflow", Key: "mux", Value: "tmux", Status: StatusCandidate, Confidence: 0.85},
			{ID: "pf-cand-high-a", OwnerID: "owner-1", Category: "workflow", Key: "vcs", Value: "git", Status: StatusCandidate, Confidence: 0.85},
			{ID: "pf-active-unv", OwnerID: "owner-1", Category: "communication", Key: "backend", Value: "Go", Status: StatusActive, OwnerVerified: false, Confidence: 0.90},
			{ID: "pf-active-ver", OwnerID: "owner-1", Category: "identity", Key: "home", Value: "Asia/Jakarta", Status: StatusActive, OwnerVerified: true, Confidence: 0.50},
			{ID: "pf-rejected", OwnerID: "owner-1", Category: "workflow", Key: "ignored", Value: "emacs", Status: StatusRejected, Confidence: 0.95},
			{ID: "pf-other-owner", OwnerID: "owner-2", Category: "communication", Key: "other", Value: "Rust", Status: StatusActive, OwnerVerified: true, Confidence: 1.0},
		}
		for i := range seed {
			f := seed[i]
			f.ValueDigest = ValueDigest(f.Value)
			f.Origin = OriginDerived
			f.ConfidencePolicy = ConfidencePolicyV1
			f.CreatedAt = now
			f.UpdatedAt = now
			registry.facts[f.ID] = &f
		}

		llm := &capturingExtractLLM{
			reply: func(_ string) string {
				return `[{"category":"communication","key":"backend","value":"Go","sources":[1]}]`
			},
		}
		caller := NewModelCaller(llm, ModelProducer{Provider: model.ProtocolOpenAIResponses, Model: "gpt-4o-mini"}, 2048)
		observer := &recordingObserver{}
		service, err := NewService(registry, ServiceOptions{MinConfidence: 0.70})
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		extractor, err := NewExtractor(service, caller, &stubScanner{}, "profiling", CurrentPromptVersion, 2048, 8, slog.New(slog.DiscardHandler), WithObserver(observer.observe))
		if err != nil {
			t.Fatalf("NewExtractor: %v", err)
		}
		ctx, cancel := stdcontext.WithCancel(t.Context())
		done := make(chan struct{})
		go func() {
			defer close(done)
			extractor.Run(ctx)
		}()
		defer func() {
			cancel()
			<-done
		}()

		if err := extractor.Enqueue(t.Context(), Job{
			OwnerID:   "owner-1",
			SessionID: "sess-1",
			Events:    []JobEvent{{ID: "evt-1", Sequence: 1, Text: "still using Go"}},
		}); err != nil {
			t.Fatalf("Enqueue: %v", err)
		}
		observer.waitForResult(t, ResultCompleted)

		prompts := llm.snapshotPrompts()
		if len(prompts) != 1 {
			t.Fatalf("prompts = %d, want 1", len(prompts))
		}
		prompt := prompts[0]
		blockStart := strings.Index(prompt, "\n---\n[existing_facts]\n")
		blockEnd := strings.Index(prompt, "[/existing_facts]")
		seqStart := strings.Index(prompt, "\n---\n[sequence=1]\n")
		if blockStart < 0 || blockEnd < 0 || seqStart < 0 || blockStart >= blockEnd || blockEnd >= seqStart {
			t.Fatalf("existing_facts block framing invalid in prompt: %q", prompt)
		}
		wantLines := []string{
			fmt.Sprintf("- category=%s status=%s key=%s value=%s", turn.QuoteUntrusted("identity"), turn.QuoteUntrusted("active"), turn.QuoteUntrusted("home"), turn.QuoteUntrusted("Asia/Jakarta")),
			fmt.Sprintf("- category=%s status=%s key=%s value=%s", turn.QuoteUntrusted("communication"), turn.QuoteUntrusted("active"), turn.QuoteUntrusted("backend"), turn.QuoteUntrusted("Go")),
			fmt.Sprintf("- category=%s status=%s key=%s value=%s", turn.QuoteUntrusted("workflow"), turn.QuoteUntrusted("candidate"), turn.QuoteUntrusted("vcs"), turn.QuoteUntrusted("git")),
			fmt.Sprintf("- category=%s status=%s key=%s value=%s", turn.QuoteUntrusted("workflow"), turn.QuoteUntrusted("candidate"), turn.QuoteUntrusted("mux"), turn.QuoteUntrusted("tmux")),
			fmt.Sprintf("- category=%s status=%s key=%s value=%s", turn.QuoteUntrusted("workflow"), turn.QuoteUntrusted("candidate"), turn.QuoteUntrusted("shell"), turn.QuoteUntrusted("zsh")),
		}
		lastIdx := blockStart
		for _, wantLine := range wantLines {
			idx := strings.Index(prompt[blockStart:blockEnd], wantLine)
			if idx < 0 {
				t.Fatalf("missing expected existing fact line %q in %q", wantLine, prompt[blockStart:blockEnd])
			}
			absIdx := blockStart + idx
			if absIdx < lastIdx {
				t.Fatalf("line %q appeared out of priority order in %q", wantLine, prompt[blockStart:blockEnd])
			}
			lastIdx = absIdx
		}
		if strings.Contains(prompt, "emacs") || strings.Contains(prompt, "Rust") {
			t.Fatalf("excluded fact leaked into prompt: %q", prompt)
		}
	})

	t.Run("caps existing facts by count and rune budget", func(t *testing.T) {
		t.Parallel()
		registry := newFakeRegistry()
		now := time.Now().UTC()
		for i := range 100 {
			id := fmt.Sprintf("pf-%03d", i)
			registry.facts[id] = &Fact{
				ID: id, OwnerID: "owner-1", Category: "preference",
				Key: fmt.Sprintf("key-%03d", i), Value: fmt.Sprintf("value-%03d", i),
				ValueDigest: ValueDigest(id), Status: StatusActive, OwnerVerified: true,
				Origin: OriginOwner, Confidence: 1.0, ConfidencePolicy: ConfidencePolicyV1,
				CreatedAt: now, UpdatedAt: now,
			}
		}
		caller := &fakeCaller{results: []*ExtractResult{{
			Text:     `[]`,
			Producer: ModelProducer{Provider: "p", Model: "m"},
		}}}
		service, err := NewService(registry, ServiceOptions{MinConfidence: 0.70})
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		observer := &recordingObserver{}
		extractor, err := NewExtractor(service, caller, &stubScanner{}, "profiling", CurrentPromptVersion, 2048, 8, slog.New(slog.DiscardHandler), WithObserver(observer.observe))
		if err != nil {
			t.Fatalf("NewExtractor: %v", err)
		}
		ctx, cancel := stdcontext.WithCancel(t.Context())
		done := make(chan struct{})
		go func() {
			defer close(done)
			extractor.Run(ctx)
		}()
		defer func() {
			cancel()
			<-done
		}()

		if err := extractor.Enqueue(t.Context(), Job{
			OwnerID: "owner-1", SessionID: "sess-count",
			Events: []JobEvent{{ID: "evt-1", Sequence: 1, Text: "hello"}},
		}); err != nil {
			t.Fatalf("Enqueue: %v", err)
		}
		observer.waitForResult(t, ResultCompleted)

		caller.mu.Lock()
		gotCount := len(caller.last.ExistingFacts)
		caller.mu.Unlock()
		if gotCount != maxExistingContextFacts {
			t.Fatalf("existing facts count = %d, want %d", gotCount, maxExistingContextFacts)
		}

		runeRegistry := newFakeRegistry()
		longValue := strings.Repeat("a", 1000)
		for i := range 10 {
			id := fmt.Sprintf("pf-long-%02d", i)
			runeRegistry.facts[id] = &Fact{
				ID: id, OwnerID: "owner-1", Category: "preference",
				Key: fmt.Sprintf("k-%02d", i), Value: longValue,
				ValueDigest: ValueDigest(id), Status: StatusActive, OwnerVerified: true,
				Origin: OriginOwner, Confidence: 1.0, ConfidencePolicy: ConfidencePolicyV1,
				CreatedAt: now, UpdatedAt: now,
			}
		}
		runeCaller := &fakeCaller{results: []*ExtractResult{{
			Text:     `[]`,
			Producer: ModelProducer{Provider: "p", Model: "m"},
		}}}
		runeService, err := NewService(runeRegistry, ServiceOptions{MinConfidence: 0.70})
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		runeObserver := &recordingObserver{}
		runeExtractor, err := NewExtractor(runeService, runeCaller, &stubScanner{}, "profiling", CurrentPromptVersion, 2048, 8, slog.New(slog.DiscardHandler), WithObserver(runeObserver.observe))
		if err != nil {
			t.Fatalf("NewExtractor: %v", err)
		}
		runeCtx, runeCancel := stdcontext.WithCancel(t.Context())
		runeDone := make(chan struct{})
		go func() {
			defer close(runeDone)
			runeExtractor.Run(runeCtx)
		}()
		defer func() {
			runeCancel()
			<-runeDone
		}()

		if err := runeExtractor.Enqueue(t.Context(), Job{
			OwnerID: "owner-1", SessionID: "sess-runes",
			Events: []JobEvent{{ID: "evt-1", Sequence: 1, Text: "hello"}},
		}); err != nil {
			t.Fatalf("Enqueue: %v", err)
		}
		runeObserver.waitForResult(t, ResultCompleted)

		runeCaller.mu.Lock()
		gotFacts := runeCaller.last.ExistingFacts
		runeCaller.mu.Unlock()
		if len(gotFacts) == 0 || len(gotFacts) >= 10 {
			t.Fatalf("rune-capped facts = %d, want between 1 and 9", len(gotFacts))
		}
		totalRunes := utf8.RuneCountInString(existingFactsBlockHeader) + utf8.RuneCountInString(existingFactsBlockFooter)
		for i := range gotFacts {
			totalRunes += existingFactRunes(&gotFacts[i])
		}
		if totalRunes > maxExistingContextRunes {
			t.Fatalf("total rendered runes = %d, exceeds cap %d", totalRunes, maxExistingContextRunes)
		}
	})

	t.Run("screens sensitive secret and expired facts from existing context", func(t *testing.T) {
		t.Parallel()
		registry := newFakeRegistry()
		now := time.Now().UTC()
		past := now.Add(-time.Hour)
		future := now.Add(time.Hour)
		seed := []Fact{
			{ID: "pf-clean", OwnerID: "owner-1", Category: "communication", Key: "backend", Value: "Go", Status: StatusActive, OwnerVerified: true, Confidence: 1.0, ValidUntil: &future},
			{ID: "pf-expired", OwnerID: "owner-1", Category: "identity", Key: "trip", Value: "Asia/Tokyo", Status: StatusActive, OwnerVerified: true, Confidence: 1.0, ValidUntil: &past},
			{ID: "pf-secret", OwnerID: "owner-1", Category: "preference", Key: "api", Value: "uses sk-live-secret-999", Status: StatusActive, OwnerVerified: true, Confidence: 1.0},
			{ID: "pf-sensitive", OwnerID: "owner-1", Category: "routine", Key: "doctor", Value: "clinic every friday", Status: StatusCandidate, Confidence: 0.9},
		}
		for i := range seed {
			f := seed[i]
			f.ValueDigest = ValueDigest(f.Value)
			f.Origin = OriginDerived
			f.ConfidencePolicy = ConfidencePolicyV1
			f.CreatedAt = now
			f.UpdatedAt = now
			registry.facts[f.ID] = &f
		}
		scanner := &stubScanner{secrets: []string{"sk-live-secret-999"}}
		service, err := NewService(registry, ServiceOptions{MinConfidence: 0.70, Scanner: scanner})
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		caller := &fakeCaller{results: []*ExtractResult{{
			Text:     `[]`,
			Producer: ModelProducer{Provider: "p", Model: "m"},
		}}}
		observer := &recordingObserver{}
		extractor, err := NewExtractor(service, caller, scanner, "profiling", CurrentPromptVersion, 2048, 8, slog.New(slog.DiscardHandler), WithObserver(observer.observe))
		if err != nil {
			t.Fatalf("NewExtractor: %v", err)
		}
		ctx, cancel := stdcontext.WithCancel(t.Context())
		done := make(chan struct{})
		go func() {
			defer close(done)
			extractor.Run(ctx)
		}()
		defer func() {
			cancel()
			<-done
		}()

		if err := extractor.Enqueue(t.Context(), Job{
			OwnerID: "owner-1", SessionID: "sess-screen",
			Events: []JobEvent{{ID: "evt-1", Sequence: 1, Text: "hello"}},
		}); err != nil {
			t.Fatalf("Enqueue: %v", err)
		}
		observer.waitForResult(t, ResultCompleted)

		caller.mu.Lock()
		gotFacts := caller.last.ExistingFacts
		caller.mu.Unlock()
		if len(gotFacts) != 1 || gotFacts[0].Key != "backend" || gotFacts[0].Value != "Go" {
			t.Fatalf("existing facts = %+v, want only clean non-expired fact", gotFacts)
		}
	})

	t.Run("retains active facts when candidate list fails", func(t *testing.T) {
		t.Parallel()
		base := newFakeRegistry()
		now := time.Now().UTC()
		base.facts["pf-active"] = &Fact{
			ID: "pf-active", OwnerID: "owner-1", Category: "communication", Key: "backend", Value: "Go",
			ValueDigest: ValueDigest("Go"), Status: StatusActive, OwnerVerified: true, Origin: OriginOwner,
			Confidence: 1.0, ConfidencePolicy: ConfidencePolicyV1, CreatedAt: now, UpdatedAt: now,
		}
		partialFail := &failingListRegistry{fakeRegistry: base, listErr: errors.New("candidate query failed"), failOnlyState: StatusCandidate}
		service, err := NewService(partialFail, ServiceOptions{MinConfidence: 0.70})
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		caller := &fakeCaller{results: []*ExtractResult{{
			Text:     `[]`,
			Producer: ModelProducer{Provider: "p", Model: "m"},
		}}}
		observer := &recordingObserver{}
		extractor, err := NewExtractor(service, caller, &stubScanner{}, "profiling", CurrentPromptVersion, 2048, 8, slog.New(slog.DiscardHandler), WithObserver(observer.observe))
		if err != nil {
			t.Fatalf("NewExtractor: %v", err)
		}
		ctx, cancel := stdcontext.WithCancel(t.Context())
		done := make(chan struct{})
		go func() {
			defer close(done)
			extractor.Run(ctx)
		}()
		defer func() {
			cancel()
			<-done
		}()

		if err := extractor.Enqueue(t.Context(), Job{
			OwnerID: "owner-1", SessionID: "sess-partial",
			Events: []JobEvent{{ID: "evt-1", Sequence: 1, Text: "hello"}},
		}); err != nil {
			t.Fatalf("Enqueue: %v", err)
		}
		observer.waitForResult(t, ResultCompleted)

		caller.mu.Lock()
		gotFacts := caller.last.ExistingFacts
		caller.mu.Unlock()
		if len(gotFacts) != 1 || gotFacts[0].Key != "backend" || gotFacts[0].Value != "Go" {
			t.Fatalf("existing facts = %+v, want active fact preserved on candidate list error", gotFacts)
		}
	})

	t.Run("fails open when listing existing facts returns error and omits block when empty", func(t *testing.T) {
		t.Parallel()
		base := newFakeRegistry()
		failing := &failingListRegistry{fakeRegistry: base, listErr: errors.New("db busy")}
		service, err := NewService(failing, ServiceOptions{MinConfidence: 0.70})
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		llm := &capturingExtractLLM{
			reply: func(_ string) string { return `[]` },
		}
		caller := NewModelCaller(llm, ModelProducer{Provider: model.ProtocolOpenAIResponses, Model: "gpt-4o-mini"}, 2048)
		observer := &recordingObserver{}
		extractor, err := NewExtractor(service, caller, &stubScanner{}, "profiling", CurrentPromptVersion, 2048, 8, slog.New(slog.DiscardHandler), WithObserver(observer.observe))
		if err != nil {
			t.Fatalf("NewExtractor: %v", err)
		}
		ctx, cancel := stdcontext.WithCancel(t.Context())
		done := make(chan struct{})
		go func() {
			defer close(done)
			extractor.Run(ctx)
		}()
		defer func() {
			cancel()
			<-done
		}()

		if err := extractor.Enqueue(t.Context(), Job{
			OwnerID: "owner-1", SessionID: "sess-failopen",
			Events: []JobEvent{{ID: "evt-1", Sequence: 1, Text: "hello"}},
		}); err != nil {
			t.Fatalf("Enqueue: %v", err)
		}
		observer.waitForResult(t, ResultCompleted)

		prompts := llm.snapshotPrompts()
		if len(prompts) != 1 {
			t.Fatalf("prompts = %d, want 1", len(prompts))
		}
		if strings.Contains(prompts[0], "\n---\n[existing_facts]\n") || strings.Contains(prompts[0], "[/existing_facts]") {
			t.Fatalf("unexpected [existing_facts] block when existing facts are empty: %q", prompts[0])
		}
	})
}
