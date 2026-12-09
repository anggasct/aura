package app

import (
	"context"
	"github.com/anggasct/aura/internal/platform/llm"
	"iter"
	"sync"
)

type fakeContextLLM struct {
	mu    sync.Mutex
	texts []string
	err   error
}

func (f *fakeContextLLM) Name() string { return "fake-compression" }

func (f *fakeContextLLM) GenerateContent(_ context.Context, _ *llm.LLMRequest, _ bool) iter.Seq2[*llm.LLMResponse, error] {
	return func(yield func(*llm.LLMResponse, error) bool) {
		if f.err != nil {
			yield(nil, f.err)
			return
		}
		f.mu.Lock()
		texts := f.texts
		f.mu.Unlock()
		for _, text := range texts {
			if !yield(&llm.LLMResponse{Content: &llm.Content{Parts: []*llm.Part{{Text: text}}}, TurnComplete: true}, nil) {
				return
			}
		}
	}
}
