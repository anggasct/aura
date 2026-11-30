package runtimeadk

import (
	"context"
	"iter"
	"testing"

	adkmodel "google.golang.org/adk/v2/model"

	auramodel "github.com/anggasct/aura/internal/platform/model"
)

type capsOverrideModel struct {
	caps auramodel.Capabilities
}

func (m *capsOverrideModel) Name() string { return "adaptive-deep" }

func (m *capsOverrideModel) GenerateContent(_ context.Context, _ *adkmodel.LLMRequest, _ bool) iter.Seq2[*adkmodel.LLMResponse, error] {
	return func(func(*adkmodel.LLMResponse, error) bool) {}
}

func (m *capsOverrideModel) Capabilities() (auramodel.Capabilities, bool) {
	return m.caps, true
}

type staticModelCapsLookup struct {
	caps ModelCapabilities
}

func (s staticModelCapsLookup) ModelCapabilities(string) (ModelCapabilities, bool) {
	return s.caps, true
}

func TestLookupCapabilitiesPrefersResolvedLLMDeepCaps(t *testing.T) {
	exec := &ADKExecutor{
		capabilities: staticModelCapsLookup{
			caps: ModelCapabilities{ID: "persona-default", ContextTokens: 32000, Tokenizer: "o200k"},
		},
	}
	llm := &capsOverrideModel{
		caps: auramodel.Capabilities{ContextTokens: 200000, Tokenizer: "cl100k"},
	}
	got := exec.lookupCapabilities("persona-default", llm)
	if got.ContextTokens != 200000 || got.Tokenizer != "cl100k" {
		t.Fatalf("lookupCapabilities = %+v, want deep ContextTokens=200000 Tokenizer=cl100k", got)
	}
}
