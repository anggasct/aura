package harness

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/anggasct/aura/internal/platform/llm"
	"iter"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/turn"
)

type journalInvocation struct {
	mu      sync.Mutex
	journal map[string][]byte
}

func (j *journalInvocation) Run() durable.RunRef { return durable.RunRef{} }
func (j *journalInvocation) Payload() []byte     { return nil }
func (j *journalInvocation) Signal(context.Context, string) ([]byte, bool) {
	return nil, false
}
func (j *journalInvocation) Sleep(time.Duration) error            { return nil }
func (j *journalInvocation) Timer(time.Duration) <-chan time.Time { return nil }
func (j *journalInvocation) Wait(context.Context, string, time.Duration) (payload []byte, timedOut, ok bool) {
	return nil, false, false
}
func (j *journalInvocation) WaitUntil(context.Context, string, time.Time) (payload []byte, timedOut, ok bool) {
	return nil, false, false
}

func (j *journalInvocation) RunAction(ctx context.Context, key string, fn func(ctx context.Context) ([]byte, error)) ([]byte, error) {
	j.mu.Lock()
	if out, ok := j.journal[key]; ok {
		j.mu.Unlock()
		return out, nil
	}
	j.mu.Unlock()
	out, err := fn(ctx)
	if err != nil {
		return nil, err
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.journal == nil {
		j.journal = map[string][]byte{}
	}
	j.journal[key] = out
	return out, nil
}

func journaledRequest() *llm.LLMRequest {
	return &llm.LLMRequest{Contents: []*llm.Content{{Role: llm.RoleUser, Parts: []*llm.Part{{Text: "hi"}}}}}
}

func scopedContext(t *testing.T, inv durable.Invocation) context.Context {
	t.Helper()
	return durable.WithTurnScope(t.Context(), durable.NewTurnScope(inv))
}

func journaledKinds(ctx context.Context, t *testing.T, model llm.LLM, stream bool) (partials, finals int, err error) {
	t.Helper()
	for response, genErr := range model.GenerateContent(ctx, journaledRequest(), stream) {
		if genErr != nil {
			return partials, finals, genErr
		}
		if response.Partial {
			partials++
		} else {
			finals++
		}
	}
	return partials, finals, nil
}

func journalSnapshot(t *testing.T, inv *journalInvocation) map[string][]*llm.LLMResponse {
	t.Helper()
	inv.mu.Lock()
	defer inv.mu.Unlock()
	out := map[string][]*llm.LLMResponse{}
	for key, raw := range inv.journal {
		var chunks []*llm.LLMResponse
		if err := json.Unmarshal(raw, &chunks); err != nil {
			continue
		}
		out[key] = chunks
	}
	return out
}

func TestJournaledModelYieldsPartialsLiveAndJournalsOnlyTheFinalResponse(t *testing.T) {
	inner := &streamingTurnModel{chunks: []string{"par", "tial"}, finalTokens: 4}
	inv := &journalInvocation{}

	partials, finals, err := journaledKinds(scopedContext(t, inv), t, journalModel(inner), true)

	if err != nil {
		t.Fatalf("GenerateContent: %v", err)
	}
	if partials != 2 || finals != 1 {
		t.Errorf("responses = %d partial, %d final, want 2 and 1", partials, finals)
	}
	if !slices.Equal(inner.streams, []bool{true}) {
		t.Errorf("provider stream flags = %v, want [true]", inner.streams)
	}
	journal := journalSnapshot(t, inv)
	if len(journal) != 1 {
		t.Fatalf("journal entries = %d, want 1", len(journal))
	}
	for key, chunks := range journal {
		if len(chunks) != 1 || chunks[0].Partial || chunks[0].Content.Parts[0].Text != "partial" {
			t.Errorf("journal entry %q = %+v, want only the final response", key, chunks)
		}
	}
}

func TestJournaledModelReplayYieldsTheFinalResponseWithoutCallingTheProvider(t *testing.T) {
	inner := &streamingTurnModel{chunks: []string{"par", "tial"}, finalTokens: 4}
	inv := &journalInvocation{}
	if _, _, err := journaledKinds(scopedContext(t, inv), t, journalModel(inner), true); err != nil {
		t.Fatalf("first run: %v", err)
	}

	partials, finals, err := journaledKinds(scopedContext(t, inv), t, journalModel(inner), true)

	if err != nil {
		t.Fatalf("replay: %v", err)
	}
	if partials != 0 || finals != 1 {
		t.Errorf("replayed responses = %d partial, %d final, want 0 and 1", partials, finals)
	}
	if len(inner.streams) != 1 {
		t.Errorf("provider calls = %d, want the replay served from the journal", len(inner.streams))
	}
}

func TestJournaledModelCallsTheProviderWithTheCallersStreamFlag(t *testing.T) {
	tests := []struct {
		name         string
		stream       bool
		wantPartials int
	}{
		{name: "streaming", stream: true, wantPartials: 2},
		{name: "not streaming", stream: false, wantPartials: 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			inner := &streamingTurnModel{chunks: []string{"par", "tial"}, finalTokens: 4}

			partials, finals, err := journaledKinds(scopedContext(t, &journalInvocation{}), t, journalModel(inner), tc.stream)

			if err != nil {
				t.Fatalf("GenerateContent: %v", err)
			}
			if partials != tc.wantPartials || finals != 1 {
				t.Errorf("responses = %d partial, %d final, want %d and 1", partials, finals, tc.wantPartials)
			}
			if !slices.Equal(inner.streams, []bool{tc.stream}) {
				t.Errorf("provider stream flags = %v, want [%v]", inner.streams, tc.stream)
			}
		})
	}
}

func TestJournaledModelStopsCleanlyWhenTheConsumerStops(t *testing.T) {
	inner := &streamingTurnModel{chunks: []string{"a", "b", "c", "d"}, finalTokens: 4}
	inv := &journalInvocation{}

	var seen int
	for response, err := range journalModel(inner).GenerateContent(scopedContext(t, inv), journaledRequest(), true) {
		if err != nil {
			t.Fatalf("consumer saw an error after stopping: %v", err)
		}
		if response.Partial {
			seen++
			break
		}
	}

	if seen != 1 {
		t.Errorf("partials seen = %d, want 1", seen)
	}
	if inner.partialsSent != 1 {
		t.Errorf("provider kept streaming after the consumer stopped: %d partials produced", inner.partialsSent)
	}
	if journal := journalSnapshot(t, inv); len(journal) != 0 {
		t.Errorf("a stopped stream was journaled: %+v", journal)
	}
	if _, finals, err := journaledKinds(scopedContext(t, inv), t, journalModel(inner), true); err != nil || finals != 1 {
		t.Errorf("next call after a stop = %d finals, err %v, want a fresh provider call", finals, err)
	}
}

func TestDurableExecutorStreamsPartialsWithoutChangingTheJournal(t *testing.T) {
	run := func(t *testing.T, streamPartial bool, inv *journalInvocation, model *streamingTurnModel) []turn.Event {
		t.Helper()
		modelName, models := streamingModelSet(model)
		executor, db, _ := newTestExecutor(t, modelName, models, &fakeBroker{})
		mustCreateSession(t, db, "session-1")
		req := streamTurn("turn-1", streamPartial, 0)
		var events []turn.Event
		for ev, err := range executor.Execute(scopedContext(t, inv), req) {
			if err != nil {
				t.Fatalf("Execute: %v", err)
			}
			events = append(events, ev)
		}
		return events
	}
	keysOf := func(inv *journalInvocation) []string {
		inv.mu.Lock()
		defer inv.mu.Unlock()
		keys := make([]string, 0, len(inv.journal))
		for key := range inv.journal {
			keys = append(keys, key)
		}
		slices.Sort(keys)
		return keys
	}

	plainModel := &streamingTurnModel{chunks: []string{"par", "tial"}, finalTokens: 4}
	plainInv := &journalInvocation{}
	run(t, false, plainInv, plainModel)

	streamModel := &streamingTurnModel{chunks: []string{"par", "tial"}, finalTokens: 4}
	streamInv := &journalInvocation{}
	events := run(t, true, streamInv, streamModel)

	partials, finals := partialTexts(t, events)
	if !slices.Equal(partials, []string{"par", "tial"}) || finals != 1 {
		t.Errorf("events = %q partial, %d final, want two partials and one final", partials, finals)
	}
	if !slices.Equal(streamModel.streams, []bool{true}) || !slices.Equal(plainModel.streams, []bool{false}) {
		t.Errorf("provider stream flags: streaming %v, plain %v", streamModel.streams, plainModel.streams)
	}
	if got, want := keysOf(streamInv), keysOf(plainInv); !slices.Equal(got, want) {
		t.Errorf("journal keys with partials = %v, without = %v, want the same operations", got, want)
	}

	replayed := run(t, true, streamInv, streamModel)

	if partials, finals := partialTexts(t, replayed); len(partials) != 0 || finals != 1 {
		t.Errorf("replayed events = %q partial, %d final, want no partials", partials, finals)
	}
	if len(streamModel.streams) != 1 {
		t.Errorf("provider calls after replay = %d, want 1", len(streamModel.streams))
	}
}

type functionCallModel struct {
	mu    sync.Mutex
	calls int
}

func (m *functionCallModel) Name() string { return "function-call-model" }

func (m *functionCallModel) GenerateContent(context.Context, *llm.LLMRequest, bool) iter.Seq2[*llm.LLMResponse, error] {
	return func(yield func(*llm.LLMResponse, error) bool) {
		m.mu.Lock()
		m.calls++
		m.mu.Unlock()
		yield(&llm.LLMResponse{
			Content: &llm.Content{Role: llm.RoleModel, Parts: []*llm.Part{
				{FunctionCall: &llm.FunctionCall{Name: "lookup", Args: map[string]any{"q": "a"}}},
				{FunctionCall: &llm.FunctionCall{ID: "call-7", Name: "lookup", Args: map[string]any{"q": "b"}}},
				{FunctionCall: &llm.FunctionCall{Name: "lookup", Args: map[string]any{"q": "c"}}},
			}},
			TurnComplete: true,
		}, nil)
	}
}

func (m *functionCallModel) callCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.calls
}

func yieldedFunctionCallIDs(ctx context.Context, t *testing.T, model llm.LLM) []string {
	t.Helper()
	var ids []string
	for response, err := range model.GenerateContent(ctx, journaledRequest(), false) {
		if err != nil {
			t.Fatalf("GenerateContent: %v", err)
		}
		for _, part := range response.Content.Parts {
			if part.FunctionCall != nil {
				ids = append(ids, part.FunctionCall.ID)
			}
		}
	}
	return ids
}

func TestJournaledModelReplaysTheCallIDsItRecorded(t *testing.T) {
	inner := &functionCallModel{}
	inv := &journalInvocation{}
	named := journalModel(nameCalls(inner))

	first := yieldedFunctionCallIDs(scopedContext(t, inv), t, named)
	second := yieldedFunctionCallIDs(scopedContext(t, inv), t, named)

	if len(first) != 3 || !slices.Equal(first, second) {
		t.Fatalf("function call ids = %v then %v, want the same three both times", first, second)
	}
	for _, id := range first {
		requireAuraCallID(t, id)
	}
	if distinct := len(slices.Compact(slices.Sorted(slices.Values(first)))); distinct != 3 || slices.Contains(first, "call-7") {
		t.Errorf("function call ids = %v, want three distinct ids none of them call-7", first)
	}
	if calls := inner.callCount(); calls != 1 {
		t.Errorf("model calls = %d, want the second call served from the journal", calls)
	}
	recorded := journalSnapshot(t, inv)["model-1"]
	var recordedIDs []string
	for _, response := range recorded {
		for _, part := range response.Content.Parts {
			recordedIDs = append(recordedIDs, part.FunctionCall.ID)
		}
	}
	if !slices.Equal(recordedIDs, first) {
		t.Errorf("recorded function call ids = %v, want %v", recordedIDs, first)
	}

	bare := yieldedFunctionCallIDs(scopedContext(t, &journalInvocation{}), t, journalModel(inner))

	if !slices.Equal(bare, []string{"", "call-7", ""}) {
		t.Errorf("function call ids through the journal alone = %v, want the provider's ids untouched", bare)
	}
	if calls := inner.callCount(); calls != 2 {
		t.Errorf("model calls = %d, want the bare journal to reach the model", calls)
	}
}

func TestDurableModelReplayPreservesThinkingSignatureAndCacheUsage(t *testing.T) {
	sig := []byte("durable-thought-sig-bytes")
	inner := &scriptedLLM{
		responses: []*llm.LLMResponse{{
			Content: &llm.Content{
				Role: llm.RoleModel,
				Parts: []*llm.Part{
					{
						Text:             "deep plan",
						Thought:          true,
						ThoughtSignature: sig,
						PartMetadata: map[string]any{
							"provider_protocol":   "anthropic_messages",
							"provider_block_type": "thinking",
						},
					},
					{Text: "final answer"},
				},
			},
			UsageMetadata: &llm.UsageMetadata{
				PromptTokenCount:        100,
				CachedContentTokenCount: 400,
				CacheCreationTokenCount: 50,
				CandidatesTokenCount:    60,
				ThoughtsTokenCount:      25,
				TotalTokenCount:         635,
			},
			TurnComplete: true,
		}},
	}
	inv := &journalInvocation{}
	dm := journalModel(inner)

	var first, replayed *llm.LLMResponse
	for resp, err := range dm.GenerateContent(scopedContext(t, inv), journaledRequest(), false) {
		if err != nil {
			t.Fatalf("first GenerateContent: %v", err)
		}
		first = resp
	}
	for resp, err := range dm.GenerateContent(scopedContext(t, inv), journaledRequest(), false) {
		if err != nil {
			t.Fatalf("replay GenerateContent: %v", err)
		}
		replayed = resp
	}
	if inner.calls != 1 {
		t.Fatalf("inner calls = %d, want 1 (second served from journal)", inner.calls)
	}
	if first == nil || replayed == nil || len(replayed.Content.Parts) != 2 {
		t.Fatalf("replayed = %+v", replayed)
	}
	p0 := replayed.Content.Parts[0]
	if !p0.Thought || p0.Text != "deep plan" || !slices.Equal(p0.ThoughtSignature, sig) || p0.PartMetadata["provider_protocol"] != "anthropic_messages" {
		t.Fatalf("replayed thinking part = %+v", p0)
	}
	u := replayed.UsageMetadata
	if u == nil || u.PromptTokenCount != 100 || u.CachedContentTokenCount != 400 || u.CacheCreationTokenCount != 50 || u.CandidatesTokenCount != 60 || u.ThoughtsTokenCount != 25 || u.TotalTokenCount != 635 {
		t.Fatalf("replayed usage = %+v", u)
	}
}

type scriptedLLM struct {
	calls     int
	responses []*llm.LLMResponse
}

func (s *scriptedLLM) Name() string { return "scripted" }

func (s *scriptedLLM) GenerateContent(_ context.Context, _ *llm.LLMRequest, _ bool) iter.Seq2[*llm.LLMResponse, error] {
	return func(yield func(*llm.LLMResponse, error) bool) {
		s.calls++
		for _, r := range s.responses {
			if !yield(r, nil) {
				return
			}
		}
	}
}

type failingMetadataLLM struct {
	resp *llm.LLMResponse
	err  error
}

func (f *failingMetadataLLM) Name() string { return "failing-meta" }

func (f *failingMetadataLLM) GenerateContent(context.Context, *llm.LLMRequest, bool) iter.Seq2[*llm.LLMResponse, error] {
	return func(yield func(*llm.LLMResponse, error) bool) {
		yield(f.resp, f.err)
	}
}

func TestJournaledModelPreservesErrorResponseMetadata(t *testing.T) {
	wantErr := errors.New("provider failed after partial usage")
	inner := &failingMetadataLLM{
		resp: &llm.LLMResponse{
			ModelVersion:   "claude-sonnet-4-6",
			CustomMetadata: map[string]any{"model_definition_id": "primary"},
			UsageMetadata:  &llm.UsageMetadata{PromptTokenCount: 120, CandidatesTokenCount: 15, TotalTokenCount: 135},
		},
		err: wantErr,
	}
	inv := &journalInvocation{}

	var gotResp *llm.LLMResponse
	var gotErr error
	for resp, err := range journalModel(inner).GenerateContent(scopedContext(t, inv), journaledRequest(), true) {
		gotResp = resp
		gotErr = err
	}
	if !errors.Is(gotErr, wantErr) {
		t.Fatalf("err = %v, want %v", gotErr, wantErr)
	}
	if gotResp == nil {
		t.Fatal("expected non-nil error response metadata from journaledModel")
	}
	if gotResp.ModelVersion != "claude-sonnet-4-6" || gotResp.CustomMetadata["model_definition_id"] != "primary" {
		t.Fatalf("metadata = (%q, %v), want (claude-sonnet-4-6, primary)", gotResp.ModelVersion, gotResp.CustomMetadata)
	}
	if gotResp.UsageMetadata == nil || gotResp.UsageMetadata.TotalTokenCount != 135 {
		t.Fatalf("UsageMetadata = %+v, want TotalTokenCount=135", gotResp.UsageMetadata)
	}
}
