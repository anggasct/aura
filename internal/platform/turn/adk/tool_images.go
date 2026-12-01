package runtimeadk

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"

	auramodel "github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/vision"

	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/agent/llmagent"
	adkmodel "google.golang.org/adk/v2/model"
	"google.golang.org/genai"
)

const inspectImageToolName = "inspect_image"

type toolImageRegistry struct {
	mu     sync.Mutex
	byCall map[string][]json.RawMessage
}

func newToolImageRegistry() *toolImageRegistry {
	return &toolImageRegistry{byCall: make(map[string][]json.RawMessage)}
}

func (r *toolImageRegistry) record(callID string, refs []json.RawMessage) {
	if r == nil || callID == "" || len(refs) == 0 {
		return
	}
	cloned := make([]json.RawMessage, 0, len(refs))
	for _, ref := range refs {
		if len(ref) == 0 {
			continue
		}
		cloned = append(cloned, slices.Clone(ref))
	}
	if len(cloned) == 0 {
		return
	}
	r.mu.Lock()
	r.byCall[callID] = cloned
	r.mu.Unlock()
}

func (r *toolImageRegistry) lookup(callID string) []json.RawMessage {
	if r == nil || callID == "" {
		return nil
	}
	r.mu.Lock()
	refs := r.byCall[callID]
	r.mu.Unlock()
	if len(refs) == 0 {
		return nil
	}
	out := make([]json.RawMessage, len(refs))
	for i := range refs {
		out[i] = slices.Clone(refs[i])
	}
	return out
}

type toolImageRegistryContextKey struct{}

func withToolImageRegistry(ctx context.Context, reg *toolImageRegistry) context.Context {
	return context.WithValue(ctx, toolImageRegistryContextKey{}, reg)
}

func toolImageRegistryFromContext(ctx context.Context) *toolImageRegistry {
	reg, _ := ctx.Value(toolImageRegistryContextKey{}).(*toolImageRegistry)
	return reg
}

func withToolImageAttachments(reg *toolImageRegistry) llmagent.BeforeModelCallback {
	return func(_ agent.Context, req *adkmodel.LLMRequest) (resp *adkmodel.LLMResponse, err error) {
		if req == nil || len(req.Contents) == 0 {
			return resp, err
		}
		start := latestUserTurnIndex(req.Contents)
		if start >= len(req.Contents) {
			return resp, err
		}
		var updated []*genai.Content
		for i := start; i < len(req.Contents); i++ {
			content := req.Contents[i]
			if content == nil || !hasFunctionResponse(content) {
				continue
			}
			var extraParts []*genai.Part
			for _, part := range content.Parts {
				if part == nil || part.FunctionResponse == nil {
					continue
				}
				refs := resolveToolImageRefs(reg, part.FunctionResponse)
				for _, env := range refs {
					imgParts, partErr := imageContentParts(env)
					if partErr != nil {
						return nil, partErr
					}
					extraParts = append(extraParts, imgParts...)
				}
			}
			if len(extraParts) == 0 {
				continue
			}
			if updated == nil {
				updated = slices.Clone(req.Contents)
			}
			clonedContent := &genai.Content{
				Role:  content.Role,
				Parts: make([]*genai.Part, 0, len(content.Parts)+len(extraParts)),
			}
			clonedContent.Parts = append(clonedContent.Parts, content.Parts...)
			clonedContent.Parts = append(clonedContent.Parts, extraParts...)
			updated[i] = clonedContent
		}
		if updated != nil {
			req.Contents = updated
		}
		return resp, err
	}
}

func resolveToolImageRefs(reg *toolImageRegistry, fr *genai.FunctionResponse) []json.RawMessage {
	if fr == nil {
		return nil
	}
	if refs := reg.lookup(fr.ID); len(refs) > 0 {
		return refs
	}
	if fr.Name != inspectImageToolName || !strings.HasPrefix(fr.ID, callIDPrefix) || len(fr.Response) == 0 {
		return nil
	}
	rawRef, ok := fr.Response["image_ref"]
	if !ok || rawRef == nil {
		return nil
	}
	encoded, err := json.Marshal(rawRef)
	if err != nil {
		return nil
	}
	part, err := vision.UnmarshalPart(encoded)
	if err != nil {
		return nil
	}
	canonical, err := vision.MarshalPart(&part)
	if err != nil {
		return nil
	}
	return []json.RawMessage{json.RawMessage(canonical)}
}

func (x *ADKExecutor) lookupVisionSupported(modelName string, llm adkmodel.LLM) bool {
	if llm != nil {
		if checker, ok := llm.(interface{ SupportsVision() bool }); ok {
			return checker.SupportsVision()
		}
	}
	if checker, ok := x.models.(interface{ SupportsVision(string) bool }); ok {
		return checker.SupportsVision(modelName)
	}
	if llm != nil {
		if provider, ok := llm.(interface {
			Capabilities() (auramodel.Capabilities, bool)
		}); ok {
			if caps, found := provider.Capabilities(); found {
				return caps.Vision
			}
		}
	}
	if provider, ok := x.models.(interface {
		Capabilities(string) (auramodel.Capabilities, bool)
	}); ok {
		if caps, found := provider.Capabilities(modelName); found {
			return caps.Vision
		}
	}
	return false
}
