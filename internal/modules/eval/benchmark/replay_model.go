package benchmark

import (
	"context"
	"fmt"
	"iter"
	"slices"
	"sync"

	"github.com/anggasct/aura/internal/platform/llm"
)

type RecordedModel struct {
	mu    sync.Mutex
	name  string
	steps []RecordedModelStep
	index int
}

func NewRecordedModel(name string, steps []RecordedModelStep) *RecordedModel {
	if name == "" {
		name = "benchmark-recorded-model"
	}
	return &RecordedModel{
		name:  name,
		steps: slices.Clone(steps),
	}
}

func (m *RecordedModel) Name() string {
	return m.name
}

func (m *RecordedModel) LLM(_ context.Context, _ string) (llm.LLM, error) {
	return m, nil
}

func (m *RecordedModel) GenerateContent(_ context.Context, _ *llm.LLMRequest, _ bool) iter.Seq2[*llm.LLMResponse, error] {
	return func(yield func(*llm.LLMResponse, error) bool) {
		m.mu.Lock()
		if len(m.steps) == 0 {
			m.mu.Unlock()
			yield(&llm.LLMResponse{
				Content: &llm.Content{
					Role:  "model",
					Parts: []*llm.Part{{Text: "ok"}},
				},
				FinishReason: llm.FinishReasonStop,
			}, nil)
			return
		}
		idx := m.index
		if idx >= len(m.steps) {
			idx = len(m.steps) - 1
		}
		step := m.steps[idx]
		m.index++
		m.mu.Unlock()

		parts := make([]*llm.Part, 0, len(step.ToolCalls)+1)
		if step.Text != "" {
			parts = append(parts, &llm.Part{Text: step.Text})
		}
		for i, tc := range step.ToolCalls {
			callID := tc.ID
			if callID == "" {
				callID = fmt.Sprintf("replay-call-%d-%d", idx+1, i+1)
			}
			parts = append(parts, &llm.Part{
				FunctionCall: &llm.FunctionCall{
					ID:   callID,
					Name: tc.Name,
					Args: tc.Args,
				},
			})
		}
		if len(parts) == 0 {
			parts = append(parts, &llm.Part{Text: "ok"})
		}
		finishReason := step.FinishReason
		if finishReason == "" {
			finishReason = llm.FinishReasonStop
		}
		resp := &llm.LLMResponse{
			Content: &llm.Content{
				Role:  "model",
				Parts: parts,
			},
			UsageMetadata: step.Usage,
			FinishReason:  finishReason,
		}
		yield(resp, nil)
	}
}
