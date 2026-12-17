package harness

import (
	"context"
	"github.com/anggasct/aura/internal/platform/llm"
	"iter"
	"slices"
	"strings"
	"sync"
	"testing"

	auramodel "github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/turn"
	"github.com/anggasct/aura/internal/platform/turn/ingress"
	"github.com/anggasct/aura/internal/platform/turn/store"
)

type streamingTurnModel struct {
	mu            sync.Mutex
	streams       []bool
	partialsSent  int
	chunks        []string
	finish        llm.FinishReason
	finalTokens   int32
	partialTokens int32
}

func (m *streamingTurnModel) Name() string { return "streaming-model" }

func (m *streamingTurnModel) GenerateContent(_ context.Context, _ *llm.LLMRequest, stream bool) iter.Seq2[*llm.LLMResponse, error] {
	m.mu.Lock()
	m.streams = append(m.streams, stream)
	m.mu.Unlock()
	return func(yield func(*llm.LLMResponse, error) bool) {
		if stream {
			for _, chunk := range m.chunks {
				m.mu.Lock()
				m.partialsSent++
				m.mu.Unlock()
				partial := &llm.LLMResponse{
					Content: &llm.Content{Role: llm.RoleModel, Parts: []*llm.Part{{Text: chunk}}},
					Partial: true,
					UsageMetadata: &llm.UsageMetadata{
						TotalTokenCount: m.partialTokens,
					},
				}
				if !yield(partial, nil) {
					return
				}
			}
		}
		yield(&llm.LLMResponse{
			Content:      &llm.Content{Role: llm.RoleModel, Parts: []*llm.Part{{Text: strings.Join(m.chunks, "")}}},
			TurnComplete: true,
			FinishReason: m.finish,
			UsageMetadata: &llm.UsageMetadata{
				TotalTokenCount: m.finalTokens,
			},
		}, nil)
	}
}

func streamingModelSet(model *streamingTurnModel) (name string, models auramodel.Set) {
	name = "streaming-model"
	return name, auramodel.Set{name: model}
}

func streamTurn(turnID string, streamPartial bool, budget int64) *turn.TurnRequest {
	return &turn.TurnRequest{
		TurnID: turnID, SessionID: "session-1", PrincipalID: "user-1", Origin: turn.OriginHTTP,
		Parts:         []runtimeingress.InputPart{{Text: "hello"}},
		StreamPartial: streamPartial,
		Budget:        turn.Budget{MaxTokens: budget},
	}
}

func runStreamTurn(t *testing.T, executor *Executor, req *turn.TurnRequest) ([]turn.Event, error) {
	t.Helper()
	var events []turn.Event
	for ev, err := range executor.Execute(context.Background(), req) {
		if err != nil {
			return events, err
		}
		events = append(events, ev)
	}
	return events, nil
}

func partialTexts(t *testing.T, events []turn.Event) (partials []string, finals int) {
	t.Helper()
	for i := range events {
		if events[i].Kind != turnstore.EventKindMessage {
			continue
		}
		msg, err := turnstore.RuntimeEventToLLM(&events[i])
		if err != nil {
			t.Fatalf("RuntimeEventToLLM: %v", err)
		}
		switch {
		case msg.Partial:
			partials = append(partials, msg.Content.Parts[0].Text)
		case msg.Content != nil && msg.Content.Role == llm.RoleModel:
			finals++
		}
	}
	return partials, finals
}

func TestExecutorStreamsOnlyWhenRequested(t *testing.T) {
	tests := []struct {
		name         string
		streamTurn   bool
		wantStream   bool
		wantPartials []string
	}{
		{name: "requested", streamTurn: true, wantStream: true, wantPartials: []string{"par", "tial", " text"}},
		{name: "not requested", streamTurn: false, wantStream: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			model := &streamingTurnModel{chunks: []string{"par", "tial", " text"}, finalTokens: 4, partialTokens: 4}
			modelName, models := streamingModelSet(model)
			executor, db, _ := newTestExecutor(t, modelName, models, &fakeBroker{})
			mustCreateSession(t, db, "session-1")

			events, err := runStreamTurn(t, executor, streamTurn("turn-1", tc.streamTurn, 0))
			if err != nil {
				t.Fatalf("Execute: %v", err)
			}

			partials, finals := partialTexts(t, events)
			if !slices.Equal(partials, tc.wantPartials) {
				t.Errorf("partials = %v, want %v", partials, tc.wantPartials)
			}
			if finals != 1 {
				t.Errorf("completed model messages = %d, want 1", finals)
			}
			model.mu.Lock()
			defer model.mu.Unlock()
			if !slices.Equal(model.streams, []bool{tc.wantStream}) {
				t.Errorf("model stream flags = %v, want [%v]", model.streams, tc.wantStream)
			}
		})
	}
}

func TestExecutorStreamingKeepsTurnBudgetTotals(t *testing.T) {
	tests := []struct {
		name       string
		streamTurn bool
	}{
		{name: "streaming", streamTurn: true},
		{name: "not streaming", streamTurn: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			model := &streamingTurnModel{chunks: []string{"a", "b", "c"}, finalTokens: 10, partialTokens: 9}
			modelName, models := streamingModelSet(model)
			executor, db, _ := newTestExecutor(t, modelName, models, &fakeBroker{})
			mustCreateSession(t, db, "session-1")

			events, err := runStreamTurn(t, executor, streamTurn("turn-1", tc.streamTurn, 12))
			if err != nil {
				t.Fatalf("Execute under a 12 token budget: %v", err)
			}

			var counted int64
			for i := range events {
				msg, err := turnstore.RuntimeEventToLLM(&events[i])
				if err != nil {
					t.Fatalf("RuntimeEventToLLM: %v", err)
				}
				if !msg.Partial && msg.UsageMetadata != nil {
					counted += int64(msg.UsageMetadata.TotalTokenCount)
				}
			}
			if counted != 10 {
				t.Errorf("settled tokens = %d, want 10", counted)
			}
		})
	}
}

func TestExecutorRecordsTheFinishReason(t *testing.T) {
	tests := []struct {
		name       string
		streamTurn bool
	}{
		{name: "streaming", streamTurn: true},
		{name: "not streaming", streamTurn: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			model := &streamingTurnModel{chunks: []string{"cut"}, finish: llm.FinishReasonMaxTokens, finalTokens: 4}
			modelName, models := streamingModelSet(model)
			executor, db, _ := newTestExecutor(t, modelName, models, &fakeBroker{})
			mustCreateSession(t, db, "session-1")

			events, err := runStreamTurn(t, executor, streamTurn("turn-1", tc.streamTurn, 0))
			if err != nil {
				t.Fatalf("Execute: %v", err)
			}

			var reasons []llm.FinishReason
			for i := range events {
				if events[i].Kind != turnstore.EventKindMessage {
					continue
				}
				msg, err := turnstore.RuntimeEventToLLM(&events[i])
				if err != nil {
					t.Fatalf("RuntimeEventToLLM: %v", err)
				}
				if !msg.Partial && msg.FinishReason != "" {
					reasons = append(reasons, msg.FinishReason)
				}
			}
			if !slices.Equal(reasons, []llm.FinishReason{llm.FinishReasonMaxTokens}) {
				t.Errorf("finish reasons = %v, want [MAX_TOKENS]", reasons)
			}
		})
	}
}
