package compaction

import (
	"cmp"
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/anggasct/aura/internal/platform/fault"
	aurallm "github.com/anggasct/aura/internal/platform/llm"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/usage"
)

const maxSummarizerOutputTokens = 1 << 20

var transcriptDelimiterRe = regexp.MustCompile(`(?i)<\s*(/?\s*transcript_data_untrusted)`)

type ResolvedTarget struct {
	Producer          Producer
	TargetName        string
	DefinitionID      string
	Capabilities      model.Capabilities
	FellBackToPrimary bool
}

func ResolveProducer(models model.Config, routes model.Routes) (Producer, error) {
	producer, _, err := ResolveProducerForTask("compression", models, routes)
	return producer, err
}

func ResolveProducerForTask(task string, models model.Config, routes model.Routes) (Producer, string, error) {
	producer, targetName, _, err := ResolveProducerAndDefinitionForTask(task, models, routes)
	return producer, targetName, err
}

func ResolveProducerAndDefinitionForTask(task string, models model.Config, routes model.Routes) (producer Producer, targetName, definitionID string, err error) {
	resolved, err := ResolveTargetForTask(task, models, routes)
	if err != nil {
		return Producer{}, "", "", err
	}
	return resolved.Producer, resolved.TargetName, resolved.DefinitionID, nil
}

func ResolveTargetForTask(task string, models model.Config, routes model.Routes) (ResolvedTarget, error) {
	task = strings.TrimSpace(task)
	if task == "" {
		task = "compression"
	}
	role := strings.TrimSpace(models.Routing[task])
	implicitAuxiliary := false
	switch role {
	case "":
		if _, ok := routes[task]; ok {
			role = task
		} else if _, ok := models.Definitions[task]; ok {
			role = task
		} else {
			role = "auxiliary"
			implicitAuxiliary = true
		}
	case "auxiliary":
		implicitAuxiliary = true
	}
	fellBackToPrimary := false
	_, hasRoute := routes[role]
	_, hasDef := models.Definitions[role]
	if !hasRoute && !hasDef && implicitAuxiliary {
		if _, ok := routes["primary"]; ok {
			role = "primary"
			hasRoute = true
			fellBackToPrimary = true
		} else if _, ok := models.Definitions["primary"]; ok {
			role = "primary"
			hasDef = true
			fellBackToPrimary = true
		}
	}
	var (
		definition   model.Definition
		targetName   string
		definitionID string
		caps         model.Capabilities
	)
	switch {
	case hasRoute:
		route := routes[role]
		if len(route.Candidates) == 0 {
			return ResolvedTarget{}, fault.New(ErrorCodeInvalidArgument, fmt.Sprintf("compression route %q names no candidate", role))
		}
		candidate := route.Candidates[0]
		def, exists := models.Definitions[candidate]
		if !exists {
			return ResolvedTarget{}, fault.New(ErrorCodeInvalidArgument, fmt.Sprintf("compression candidate %q is not defined", candidate))
		}
		definition = def
		targetName = role
		definitionID = candidate
		caps = intersectRouteCapabilities(route.Candidates, models.Definitions)
	case hasDef:
		def := models.Definitions[role]
		definition = def
		targetName = def.Model
		definitionID = role
		caps = def.Capabilities
	default:
		return ResolvedTarget{}, fault.New(ErrorCodeInvalidArgument, fmt.Sprintf("compression route %q is not configured", role))
	}
	resolved, err := models.ResolveDefinition(&definition)
	if err != nil {
		return ResolvedTarget{}, fault.Wrap(ErrorCodeInvalidArgument, fmt.Sprintf("compression candidate %q cannot be resolved", role), err)
	}
	if strings.TrimSpace(resolved.Protocol) == "" || strings.TrimSpace(definition.Model) == "" {
		return ResolvedTarget{}, fault.New(ErrorCodeInvalidArgument, fmt.Sprintf("compression candidate %q carries no identity", role))
	}
	return ResolvedTarget{
		Producer:          Producer{Provider: resolved.Protocol, Model: definition.Model},
		TargetName:        targetName,
		DefinitionID:      definitionID,
		Capabilities:      caps,
		FellBackToPrimary: fellBackToPrimary,
	}, nil
}

func intersectRouteCapabilities(candidates []string, defs map[string]model.Definition) model.Capabilities {
	if len(candidates) == 0 {
		return model.Capabilities{}
	}
	structuredAll := true
	reasoningAny := false
	seenAny := false
	for _, name := range candidates {
		def, ok := defs[name]
		if !ok {
			structuredAll = false
			continue
		}
		seenAny = true
		if !def.Capabilities.StructuredOutput {
			structuredAll = false
		}
		if def.Capabilities.Reasoning {
			reasoningAny = true
		}
	}
	if !seenAny {
		return model.Capabilities{}
	}
	return model.Capabilities{
		StructuredOutput: structuredAll,
		Reasoning:        reasoningAny,
	}
}

type LLMSummarizerOptions struct {
	StructuredOutput bool
	Reasoning        bool
}

type LLMSummarizer struct {
	llm              aurallm.LLM
	producer         Producer
	bound            int
	structuredOutput bool
	reasoning        bool
}

func NewLLMSummarizer(llm aurallm.LLM, producer Producer, maxOutputTokens int) (*LLMSummarizer, error) {
	return NewLLMSummarizerWithOptions(llm, producer, maxOutputTokens, LLMSummarizerOptions{})
}

func NewLLMSummarizerWithOptions(llm aurallm.LLM, producer Producer, maxOutputTokens int, opts LLMSummarizerOptions) (*LLMSummarizer, error) {
	if llm == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "summarizer model must not be nil")
	}
	if maxOutputTokens <= 0 || maxOutputTokens > maxSummarizerOutputTokens {
		return nil, fault.New(ErrorCodeInvalidArgument, "summarizer output bound must be positive and within limit")
	}
	return &LLMSummarizer{
		llm:              llm,
		producer:         producer,
		bound:            OutputByteBound(maxOutputTokens) + 1,
		structuredOutput: opts.StructuredOutput,
		reasoning:        opts.Reasoning,
	}, nil
}

func (s *LLMSummarizer) Summarize(ctx context.Context, req *SummarizeRequest) (*SummarizeResult, error) {
	if s == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "summarizer must not be nil")
	}
	if ctx == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "context must not be nil")
	}
	if req == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "summarize request must not be nil")
	}
	if s.llm == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "summarizer has no model")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if req.MaxOutputTokens <= 0 || req.MaxOutputTokens > maxSummarizerOutputTokens {
		return nil, fault.New(ErrorCodeInvalidArgument, "summarize request carries an invalid output bound")
	}
	sanitized := make([]string, len(req.Sources))
	for i, src := range req.Sources {
		sanitized[i] = transcriptDelimiterRe.ReplaceAllString(src, "($1")
	}
	userMessage := "<transcript_data_untrusted>\n" + strings.Join(sanitized, "\n---\n") + "\n</transcript_data_untrusted>"
	genCfg := &aurallm.GenerateContentConfig{
		MaxOutputTokens: int32(req.MaxOutputTokens),
	}
	if strings.TrimSpace(req.Prompt) != "" {
		genCfg.SystemInstruction = aurallm.NewContentFromText(req.Prompt, aurallm.RoleUser)
	}
	if s.structuredOutput {
		genCfg.ResponseMIMEType = "application/json"
	}
	if s.reasoning {
		zero := int32(0)
		genCfg.ThinkingConfig = &aurallm.ThinkingConfig{
			IncludeThoughts: false,
			ThinkingBudget:  &zero,
		}
	}
	ctx = model.EnsureSessionID(ctx, cmp.Or(req.SessionID, "bg:compaction"))
	ctx = usage.WithAttribution(ctx, &usage.Attribution{
		SessionID: req.SessionID,
		ScopeKey:  "summary:" + cmp.Or(req.SessionID, "compaction"),
	})
	var collected strings.Builder
	oversized := false
	for response, err := range s.llm.GenerateContent(ctx, &aurallm.LLMRequest{
		Contents: []*aurallm.Content{{Role: "user", Parts: []*aurallm.Part{{Text: userMessage}}}},
		Config:   genCfg,
	}, false) {
		if err != nil {
			return nil, err
		}
		if response == nil || response.Content == nil {
			continue
		}
		for _, part := range response.Content.Parts {
			if part == nil || part.Thought || strings.TrimSpace(part.Text) == "" {
				continue
			}
			if collected.Len()+len(part.Text) > s.bound {
				oversized = true
				break
			}
			collected.WriteString(part.Text)
		}
		if oversized {
			break
		}
	}
	if oversized {
		return nil, fault.New(ErrorCodeSummaryInvalid, "summarizer output exceeds the output bound")
	}
	if strings.TrimSpace(collected.String()) == "" {
		return nil, fault.New(ErrorCodeSummaryUnavailable, "summarizer returned no text")
	}
	return &SummarizeResult{Text: collected.String(), Producer: s.producer}, nil
}
