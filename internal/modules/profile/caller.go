package profile

import (
	"cmp"
	"context"
	"fmt"
	aurallm "github.com/anggasct/aura/internal/platform/llm"
	"regexp"
	"strings"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	existingFactsBlockHeader = "\n---\n[existing_facts]\n"
	existingFactsBlockFooter = "[/existing_facts]"
)

var existingFactMarkerPattern = regexp.MustCompile(`(?i)\[\s*/?\s*(existing_facts|sequence\s*=)`)

func isDisallowedExistingFactRune(r rune) bool {
	return (r >= 0x202A && r <= 0x202E) ||
		(r >= 0x2066 && r <= 0x2069) ||
		r == 0x200E || r == 0x200F || r == 0x061C ||
		(r >= 0x007F && r <= 0x009F)
}

func neutralizeExistingFactText(text string) string {
	stripped := strings.Map(func(r rune) rune {
		if isDisallowedExistingFactRune(r) {
			return -1
		}
		return r
	}, text)
	return existingFactMarkerPattern.ReplaceAllStringFunc(stripped, func(match string) string {
		return "(" + match[1:]
	})
}

func sanitizeExistingFactField(text string) string {
	return turn.QuoteUntrusted(neutralizeExistingFactText(text))
}

func formatExistingFactLine(fact *ExistingFact) string {
	if fact == nil {
		return ""
	}
	var suffix strings.Builder
	if fact.ValidFrom != "" {
		suffix.WriteString(" valid_from=")
		suffix.WriteString(sanitizeExistingFactField(fact.ValidFrom))
	}
	if fact.ValidUntil != "" {
		suffix.WriteString(" valid_until=")
		suffix.WriteString(sanitizeExistingFactField(fact.ValidUntil))
	}
	return fmt.Sprintf("- category=%s status=%s key=%s value=%s%s\n",
		sanitizeExistingFactField(fact.Category),
		sanitizeExistingFactField(fact.Status),
		sanitizeExistingFactField(fact.Key),
		sanitizeExistingFactField(fact.Value),
		suffix.String(),
	)
}

type ModelSource interface {
	LLM(ctx context.Context, name string) (aurallm.LLM, error)
}

func ProfilingRole(models model.Config) string {
	if role := strings.TrimSpace(models.Routing["profiling"]); role != "" {
		return role
	}
	return "auxiliary"
}

func ResolveProducer(models model.Config, routes model.Routes) (ModelProducer, error) {
	producer, _, err := ResolveProducerAndDefinition(models, routes)
	return producer, err
}

func ResolveProducerAndDefinition(models model.Config, routes model.Routes) (ModelProducer, string, error) {
	role := ProfilingRole(models)
	route, ok := routes[role]
	if !ok {
		return ModelProducer{}, "", fault.New(ErrorCodeProfileUnavailable, fmt.Sprintf("profiling route %q is not configured", role))
	}
	if len(route.Candidates) == 0 {
		return ModelProducer{}, "", fault.New(ErrorCodeProfileUnavailable, fmt.Sprintf("profiling route %q names no candidate", role))
	}
	defID := route.Candidates[0]
	definition, ok := models.Definitions[defID]
	if !ok {
		return ModelProducer{}, "", fault.New(ErrorCodeProfileUnavailable, fmt.Sprintf("profiling candidate %q is not defined", defID))
	}
	resolved, err := models.ResolveDefinition(&definition)
	if err != nil {
		return ModelProducer{}, "", fault.Wrap(ErrorCodeProfileUnavailable, fmt.Sprintf("profiling candidate %q cannot be resolved", defID), err)
	}
	if strings.TrimSpace(resolved.Protocol) == "" || strings.TrimSpace(definition.Model) == "" {
		return ModelProducer{}, "", fault.New(ErrorCodeProfileUnavailable, fmt.Sprintf("profiling candidate %q carries no identity", defID))
	}
	return ModelProducer{Provider: resolved.Protocol, Model: definition.Model}, defID, nil
}

type llmCaller struct {
	llm      aurallm.LLM
	producer ModelProducer
	bound    int
}

func NewModelCaller(llm aurallm.LLM, producer ModelProducer, maxOutputTokens int) ModelCaller {
	return &llmCaller{
		llm:      llm,
		producer: producer,
		bound:    maxOutputTokens*4 + 1,
	}
}

func (c *llmCaller) Extract(ctx context.Context, req *ExtractRequest) (*ExtractResult, error) {
	if ctx == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "context must not be nil")
	}
	if req == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "extraction request must not be nil")
	}
	if c.llm == nil {
		return nil, fault.New(ErrorCodeProfileUnavailable, "extractor has no model")
	}
	if req.MaxOutputTokens <= 0 || req.MaxOutputTokens > 1<<20 {
		return nil, fault.New(ErrorCodeInvalidArgument, "extraction request carries an invalid output bound")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var message strings.Builder
	message.WriteString(req.Prompt)
	if !req.ReferenceDate.IsZero() {
		fmt.Fprintf(&message, "\n---\n[reference_date=%s]", req.ReferenceDate.UTC().Format("2006-01-02"))
	}
	if len(req.ExistingFacts) > 0 {
		message.WriteString(existingFactsBlockHeader)
		for i := range req.ExistingFacts {
			message.WriteString(formatExistingFactLine(&req.ExistingFacts[i]))
		}
		message.WriteString(existingFactsBlockFooter)
	}
	for _, source := range req.Sources {
		fmt.Fprintf(&message, "\n---\n[sequence=%d]\n", source.Sequence)
		message.WriteString(source.Text)
	}
	ctx = model.EnsureSessionID(ctx, cmp.Or(req.SessionID, "bg:profile-extract"))
	var collected strings.Builder
	oversized := false
	for response, err := range c.llm.GenerateContent(ctx, &aurallm.LLMRequest{
		Contents: []*aurallm.Content{{Role: "user", Parts: []*aurallm.Part{{Text: message.String()}}}},
		Config:   &aurallm.GenerateContentConfig{MaxOutputTokens: int32(req.MaxOutputTokens)},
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
			if collected.Len()+len(part.Text) > c.bound {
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
		return nil, fault.New(ErrorCodeProfileInvalid, "profiling output exceeds the configured bound")
	}
	producer := c.producer
	if producer.Model == "" {
		producer.Model = "unknown"
	}
	return &ExtractResult{Text: collected.String(), Producer: producer}, nil
}
