package operationtest

import (
	"context"
	"fmt"
	"github.com/anggasct/aura/internal/platform/llm"
	"iter"
	"slices"
	"sync"
)

type ModelCall struct {
	Tools   []string
	System  string
	Answers []string
}

type ScriptedModel struct {
	mu     sync.Mutex
	script [][]*llm.Part
	calls  []ModelCall
	next   int
}

func (m *ScriptedModel) Name() string { return "operation-model" }

func (m *ScriptedModel) Play(script ...[]*llm.Part) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.script, m.next = script, 0
}

func (m *ScriptedModel) Calls() []ModelCall {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.calls)
}

func CallOf(name string, args map[string]any) []*llm.Part {
	return []*llm.Part{{FunctionCall: &llm.FunctionCall{Name: name, Args: args}}}
}

func (m *ScriptedModel) GenerateContent(_ context.Context, req *llm.LLMRequest, _ bool) iter.Seq2[*llm.LLMResponse, error] {
	return func(yield func(*llm.LLMResponse, error) bool) {
		var seen ModelCall
		if req.Config != nil {
			for _, declared := range req.Config.Tools {
				for _, function := range declared.FunctionDeclarations {
					seen.Tools = append(seen.Tools, function.Name)
				}
			}
			if req.Config.SystemInstruction != nil {
				for _, part := range req.Config.SystemInstruction.Parts {
					seen.System += part.Text
				}
			}
		}
		for _, content := range req.Contents {
			if content == nil {
				continue
			}
			for _, part := range content.Parts {
				if part != nil && part.FunctionResponse != nil {
					seen.Answers = append(seen.Answers, fmt.Sprint(part.FunctionResponse.Response))
				}
			}
		}
		m.mu.Lock()
		m.calls = append(m.calls, seen)
		parts := []*llm.Part{{Text: "done"}}
		if m.next < len(m.script) {
			parts = m.script[m.next]
		}
		m.next++
		m.mu.Unlock()
		yield(&llm.LLMResponse{
			Content:       &llm.Content{Role: llm.RoleModel, Parts: parts},
			TurnComplete:  true,
			UsageMetadata: &llm.UsageMetadata{PromptTokenCount: 1, CandidatesTokenCount: 1, TotalTokenCount: 2},
		}, nil)
	}
}
