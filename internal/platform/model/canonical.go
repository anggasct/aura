package model

import (
	"slices"

	"github.com/anggasct/aura/internal/platform/llm"
)

func CloneCanonicalRequest(req *llm.LLMRequest) *llm.LLMRequest {
	if req == nil {
		return nil
	}
	clone := &llm.LLMRequest{
		Model: req.Model,
	}

	if len(req.Contents) > 0 {
		clone.Contents = make([]*llm.Content, 0, len(req.Contents))
		for _, c := range req.Contents {
			if c == nil {
				continue
			}
			clone.Contents = append(clone.Contents, cloneContent(c))
		}
	}

	if req.Config != nil {
		clone.Config = cloneConfig(req.Config)
	}

	if len(req.Tools) > 0 {
		clone.Tools = make(map[string]any, len(req.Tools))
		for k, v := range req.Tools {
			clone.Tools[k] = v
		}
	}

	return clone
}

func cloneContent(c *llm.Content) *llm.Content {
	if c == nil {
		return nil
	}
	res := &llm.Content{
		Role: c.Role,
	}
	if len(c.Parts) > 0 {
		res.Parts = make([]*llm.Part, 0, len(c.Parts))
		for _, p := range c.Parts {
			if p == nil {
				continue
			}
			res.Parts = append(res.Parts, clonePart(p))
		}
	}
	return res
}

func clonePart(p *llm.Part) *llm.Part {
	if p == nil {
		return nil
	}
	cloned := &llm.Part{
		Text:             p.Text,
		Thought:          p.Thought,
		ThoughtSignature: slices.Clone(p.ThoughtSignature),
	}
	if p.InlineData != nil {
		blob := &llm.Blob{
			MIMEType: p.InlineData.MIMEType,
		}
		if len(p.InlineData.Data) > 0 {
			blob.Data = make([]byte, len(p.InlineData.Data))
			copy(blob.Data, p.InlineData.Data)
		}
		cloned.InlineData = blob
	}
	if p.FunctionCall != nil {
		fc := &llm.FunctionCall{
			ID:   p.FunctionCall.ID,
			Name: p.FunctionCall.Name,
		}
		if len(p.FunctionCall.Args) > 0 {
			fc.Args = make(map[string]any, len(p.FunctionCall.Args))
			for k, v := range p.FunctionCall.Args {
				fc.Args[k] = v
			}
		}
		cloned.FunctionCall = fc
	}
	if p.FunctionResponse != nil {
		fr := &llm.FunctionResponse{
			ID:   p.FunctionResponse.ID,
			Name: p.FunctionResponse.Name,
		}
		if len(p.FunctionResponse.Response) > 0 {
			fr.Response = make(map[string]any, len(p.FunctionResponse.Response))
			for k, v := range p.FunctionResponse.Response {
				fr.Response[k] = v
			}
		}
		cloned.FunctionResponse = fr
	}
	if p.FileData != nil {
		cloned.FileData = &llm.FileData{
			FileURI:  p.FileData.FileURI,
			MIMEType: p.FileData.MIMEType,
		}
	}
	if len(p.PartMetadata) > 0 {
		cloned.PartMetadata = make(map[string]any, len(p.PartMetadata))
		for k, v := range p.PartMetadata {
			cloned.PartMetadata[k] = v
		}
	}
	return cloned
}

func cloneConfig(cfg *llm.GenerateContentConfig) *llm.GenerateContentConfig {
	if cfg == nil {
		return nil
	}
	cloned := &llm.GenerateContentConfig{
		Temperature:        cfg.Temperature,
		TopP:               cfg.TopP,
		TopK:               cfg.TopK,
		CandidateCount:     cfg.CandidateCount,
		MaxOutputTokens:    cfg.MaxOutputTokens,
		ResponseLogprobs:   cfg.ResponseLogprobs,
		Logprobs:           cfg.Logprobs,
		PresencePenalty:    cfg.PresencePenalty,
		FrequencyPenalty:   cfg.FrequencyPenalty,
		Seed:               cfg.Seed,
		ResponseMIMEType:   cfg.ResponseMIMEType,
		ResponseSchema:     cfg.ResponseSchema,
		ResponseJsonSchema: cfg.ResponseJsonSchema,
		CachedContent:      cfg.CachedContent,
		PromptCacheKey:     cfg.PromptCacheKey,
	}
	if cfg.SystemInstruction != nil {
		cloned.SystemInstruction = cloneContent(cfg.SystemInstruction)
	}
	if len(cfg.StopSequences) > 0 {
		cloned.StopSequences = make([]string, len(cfg.StopSequences))
		copy(cloned.StopSequences, cfg.StopSequences)
	}
	if len(cfg.Tools) > 0 {
		cloned.Tools = make([]*llm.Tool, len(cfg.Tools))
		for i, t := range cfg.Tools {
			if t == nil {
				continue
			}
			ct := &llm.Tool{}
			if len(t.FunctionDeclarations) > 0 {
				ct.FunctionDeclarations = make([]*llm.FunctionDeclaration, len(t.FunctionDeclarations))
				for j, fd := range t.FunctionDeclarations {
					if fd == nil {
						continue
					}
					copied := *fd
					ct.FunctionDeclarations[j] = &copied
				}
			}
			cloned.Tools[i] = ct
		}
	}
	if len(cfg.Labels) > 0 {
		cloned.Labels = make(map[string]string, len(cfg.Labels))
		for k, v := range cfg.Labels {
			cloned.Labels[k] = v
		}
	}
	if cfg.ThinkingConfig != nil {
		tc := *cfg.ThinkingConfig
		if cfg.ThinkingConfig.ThinkingBudget != nil {
			budget := *cfg.ThinkingConfig.ThinkingBudget
			tc.ThinkingBudget = &budget
		}
		cloned.ThinkingConfig = &tc
	}
	if cfg.SpeechConfig != nil {
		sc := *cfg.SpeechConfig
		cloned.SpeechConfig = &sc
	}
	return cloned
}
