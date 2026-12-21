package harness

import (
	"context"
	"encoding/json"
	"github.com/anggasct/aura/internal/platform/llm"
	"iter"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/turn"
)

type journaledModel struct {
	inner llm.LLM
}

func journalModel(inner llm.LLM) llm.LLM {
	return &journaledModel{inner: inner}
}

func (m *journaledModel) Name() string { return m.inner.Name() }

func (m *journaledModel) GenerateContent(ctx context.Context, req *llm.LLMRequest, stream bool) iter.Seq2[*llm.LLMResponse, error] {
	scope, ok := durable.TurnScopeFrom(ctx)
	if !ok {
		return m.inner.GenerateContent(ctx, req, stream)
	}
	return func(yield func(*llm.LLMResponse, error) bool) {
		stopped := false
		var runErr error
		defer func() {
			if recovered := durable.RecoveredPanic(); recovered != nil {
				runErr = recovered
			}
			if runErr != nil && !stopped {
				yield(nil, runErr)
			}
		}()
		key := scope.NextModelCall()
		var errResp *llm.LLMResponse
		raw, err := scope.Invocation().RunAction(ctx, key, func(ctx context.Context) ([]byte, error) {
			var chunks []*llm.LLMResponse
			for response, err := range m.inner.GenerateContent(ctx, req, stream) {
				if err != nil {
					if response != nil {
						copied := *response
						errResp = &copied
					}
					return nil, err
				}
				if response == nil || !response.Partial {
					chunks = append(chunks, response)
					continue
				}
				if !yield(response, nil) {
					stopped = true
					return nil, codedError(turn.ErrorCodeTurnCancelled, "model stream consumer stopped", nil)
				}
			}
			return json.Marshal(chunks)
		})
		if stopped {
			return
		}
		if err != nil {
			yield(errResp, err)
			return
		}
		var chunks []*llm.LLMResponse
		if err := json.Unmarshal(raw, &chunks); err != nil {
			yield(nil, err)
			return
		}
		for _, chunk := range chunks {
			if !yield(chunk, nil) {
				return
			}
		}
	}
}
