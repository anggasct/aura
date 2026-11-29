package knowledge

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
)

const (
	MaxSearchQueryRunes  = 500
	MaxSearchResultLimit = 10

	DefaultReadBefore   = 1
	DefaultReadAfter    = 1
	MaxReadWindow       = 2
	MaxReadChunkIDBytes = 128
)

var (
	emptyKnowledgeSearchSnippet = json.RawMessage(`{"results":[],"truncated":false,"mode":"lexical","detail":"snippet"}`)
	emptyKnowledgeSearchFull    = json.RawMessage(`{"results":[],"truncated":false,"mode":"lexical","detail":"full"}`)
	emptyKnowledgeRead          = json.RawMessage(`{"chunks":[],"truncated":false}`)
)

func emptySearchOutput(detail string) json.RawMessage {
	if detail == SearchDetailFull {
		return emptyKnowledgeSearchFull
	}
	return emptyKnowledgeSearchSnippet
}

func SearchToolDefinition() tools.Definition {
	return tools.Definition{
		Name:        tools.KBSearchToolName,
		Version:     tools.Version,
		Schema:      []byte(`{"$schema":"https://json-schema.org/draft/2020-12/schema","$id":"aura://tools/kb_search/v1","type":"object","properties":{"query":{"type":"string","minLength":1,"maxLength":500},"limit":{"type":"integer","minimum":1,"maximum":10},"detail":{"type":"string","enum":["snippet","full"]}},"required":["query"],"additionalProperties":false}`),
		OutputTaint: searchOutputTaints,
		Validator:   validateSearchArguments,
	}
}

func ReadToolDefinition() tools.Definition {
	return tools.Definition{
		Name:        tools.KBReadToolName,
		Version:     tools.Version,
		Schema:      []byte(`{"$schema":"https://json-schema.org/draft/2020-12/schema","$id":"aura://tools/kb_read/v1","type":"object","properties":{"chunk_id":{"type":"string","minLength":1,"maxLength":128},"before":{"type":"integer","minimum":0,"maximum":2},"after":{"type":"integer","minimum":0,"maximum":2}},"required":["chunk_id"],"additionalProperties":false}`),
		OutputTaint: readOutputTaints,
		Validator:   validateReadArguments,
	}
}

func searchOutputTaints(raw json.RawMessage) bool {
	var parsed struct {
		Results []struct {
			Trusted *bool `json:"trusted"`
		} `json:"results"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil || parsed.Results == nil {
		return true
	}
	for i := range parsed.Results {
		if parsed.Results[i].Trusted == nil || !*parsed.Results[i].Trusted {
			return true
		}
	}
	return false
}

func readOutputTaints(raw json.RawMessage) bool {
	var parsed struct {
		Chunks []struct {
			Trusted *bool `json:"trusted"`
		} `json:"chunks"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil || parsed.Chunks == nil {
		return true
	}
	for i := range parsed.Chunks {
		if parsed.Chunks[i].Trusted == nil || !*parsed.Chunks[i].Trusted {
			return true
		}
	}
	return false
}

func SearchToolRule() approval.Rule {
	return knowledgeToolRule(tools.KBSearchToolName)
}

func ReadToolRule() approval.Rule {
	return knowledgeToolRule(tools.KBReadToolName)
}

func knowledgeToolRule(name string) approval.Rule {
	return approval.Rule{
		ToolName:    name,
		ToolVersion: tools.Version,
		AllowedTrust: []approval.TrustLabel{
			approval.TrustOwnerInput,
			approval.TrustTrustedConfiguration,
			approval.TrustDerivedUntrusted,
		},
		Constraints: approval.Constraints{
			MaxOutputBytes: 64 * 1024,
			Timeout:        30 * time.Second,
		},
	}
}

func SearchToolRegistration(retriever *Retriever) toolbroker.ToolRegistration {
	return toolbroker.ToolRegistration{
		Definition: SearchToolDefinition(),
		Adapter:    NewToolAdapter(retriever),
		Rule:       SearchToolRule(),
	}
}

func ReadToolRegistration(retriever *Retriever) toolbroker.ToolRegistration {
	return toolbroker.ToolRegistration{
		Definition: ReadToolDefinition(),
		Adapter:    NewReadToolAdapter(retriever),
		Rule:       ReadToolRule(),
	}
}

type toolProvider struct {
	retriever *Retriever
}

func NewToolProvider(retriever *Retriever) toolbroker.ToolProvider {
	return &toolProvider{retriever: retriever}
}

func (p *toolProvider) Tools() []toolbroker.ToolRegistration {
	return []toolbroker.ToolRegistration{
		SearchToolRegistration(p.retriever),
		ReadToolRegistration(p.retriever),
	}
}

func NewToolAdapter(retriever *Retriever) toolbroker.Adapter {
	return func(ctx context.Context, request *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
		if request == nil {
			return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "request must not be nil")
		}
		var args struct {
			Query  string          `json:"query"`
			Limit  *int            `json:"limit"`
			Detail json.RawMessage `json:"detail"`
		}
		if err := json.Unmarshal(request.Arguments, &args); err != nil || args.Query == "" {
			return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "query must be a non-empty string")
		}
		detail := SearchDetailSnippet
		if len(args.Detail) > 0 {
			var parsed string
			if err := json.Unmarshal(args.Detail, &parsed); err != nil || (parsed != SearchDetailSnippet && parsed != SearchDetailFull) {
				return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "detail must be %q or %q", SearchDetailSnippet, SearchDetailFull)
			}
			detail = parsed
		}
		if len(request.Knowledge) == 0 {
			return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: emptySearchOutput(detail)}, nil
		}
		if retriever == nil {
			return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultCapabilityUnavailable, "knowledge search is not available")
		}
		limit := DefaultSearchLimit
		if args.Limit != nil {
			limit = min(max(*args.Limit, 1), MaxSearchResultLimit)
		}
		budgeted, cancel := context.WithTimeout(ctx, retriever.Budget())
		defer cancel()
		found, err := retriever.Search(budgeted, &SearchRequest{
			Scope: request.Knowledge,
			Query: args.Query,
			Depth: SearchDepth,
			Class: request.PrincipalClass,
		})
		if err != nil {
			return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultCapabilityUnavailable, "knowledge search failed")
		}
		output := ShapeSearch(found.Hits, limit, args.Query, detail)
		output.Mode = found.Mode
		encoded, err := json.Marshal(output)
		if err != nil {
			return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultCapabilityUnavailable, "knowledge search failed")
		}
		return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: encoded}, nil
	}
}

func NewReadToolAdapter(retriever *Retriever) toolbroker.Adapter {
	return func(ctx context.Context, request *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
		if request == nil {
			return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "request must not be nil")
		}
		var args struct {
			ChunkID string `json:"chunk_id"`
			Before  *int   `json:"before"`
			After   *int   `json:"after"`
		}
		if err := json.Unmarshal(request.Arguments, &args); err != nil || args.ChunkID == "" || len(args.ChunkID) > MaxReadChunkIDBytes {
			return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "chunk_id must be a non-empty string")
		}
		before := DefaultReadBefore
		if args.Before != nil {
			if *args.Before < 0 || *args.Before > MaxReadWindow {
				return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "before must be between 0 and %d", MaxReadWindow)
			}
			before = *args.Before
		}
		after := DefaultReadAfter
		if args.After != nil {
			if *args.After < 0 || *args.After > MaxReadWindow {
				return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "after must be between 0 and %d", MaxReadWindow)
			}
			after = *args.After
		}
		if len(request.Knowledge) == 0 {
			return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: emptyKnowledgeRead}, nil
		}
		if retriever == nil {
			return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultCapabilityUnavailable, "knowledge read is not available")
		}
		budgeted, cancel := context.WithTimeout(ctx, RetrievalBudget)
		defer cancel()
		hits, err := retriever.ReadNeighbors(budgeted, &ReadRequest{
			Scope:   request.Knowledge,
			ChunkID: args.ChunkID,
			Before:  before,
			After:   after,
			Class:   request.PrincipalClass,
		})
		if err != nil {
			return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultCapabilityUnavailable, "knowledge read failed")
		}
		output := ShapeRead(hits, args.ChunkID)
		encoded, err := json.Marshal(output)
		if err != nil {
			return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultCapabilityUnavailable, "knowledge read failed")
		}
		return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: encoded}, nil
	}
}

func validateSearchArguments(raw json.RawMessage) (json.RawMessage, error) {
	object, err := tools.DecodeObject(raw)
	if err != nil {
		return nil, err
	}
	if err := tools.RejectUnknown(object, "query", "limit", "detail"); err != nil {
		return nil, err
	}
	if err := tools.ValidateString(object, "query"); err != nil {
		return nil, err
	}
	query, _ := object["query"].(string)
	if utf8.RuneCountInString(query) > MaxSearchQueryRunes {
		return nil, fmt.Errorf("argument %q must be at most %d characters", "query", MaxSearchQueryRunes)
	}
	if err := validateOptionalBoundedInt(object, "limit", 1, MaxSearchResultLimit); err != nil {
		return nil, err
	}
	if err := validateOptionalSearchDetail(object); err != nil {
		return nil, err
	}
	return json.Marshal(object)
}

func validateOptionalSearchDetail(object map[string]any) error {
	raw, ok := object["detail"]
	if !ok {
		return nil
	}
	value, ok := raw.(string)
	if !ok {
		return fmt.Errorf("argument %q must be a string", "detail")
	}
	if value != SearchDetailSnippet && value != SearchDetailFull {
		return fmt.Errorf("argument %q must be %q or %q", "detail", SearchDetailSnippet, SearchDetailFull)
	}
	return nil
}

func validateReadArguments(raw json.RawMessage) (json.RawMessage, error) {
	object, err := tools.DecodeObject(raw)
	if err != nil {
		return nil, err
	}
	if err := tools.RejectUnknown(object, "chunk_id", "before", "after"); err != nil {
		return nil, err
	}
	if err := tools.ValidateString(object, "chunk_id"); err != nil {
		return nil, err
	}
	chunkID, _ := object["chunk_id"].(string)
	if len(chunkID) > MaxReadChunkIDBytes {
		return nil, fmt.Errorf("argument %q must be at most %d bytes", "chunk_id", MaxReadChunkIDBytes)
	}
	if err := validateOptionalBoundedInt(object, "before", 0, MaxReadWindow); err != nil {
		return nil, err
	}
	if err := validateOptionalBoundedInt(object, "after", 0, MaxReadWindow); err != nil {
		return nil, err
	}
	return json.Marshal(object)
}

func validateOptionalBoundedInt(object map[string]any, key string, minimum, maximum int64) error {
	raw, ok := object[key]
	if !ok {
		return nil
	}
	number, ok := raw.(json.Number)
	if !ok {
		return fmt.Errorf("argument %q must be an integer", key)
	}
	n, err := number.Int64()
	if err != nil || n < minimum {
		return fmt.Errorf("argument %q must be at least %d", key, minimum)
	}
	if n > maximum {
		return fmt.Errorf("argument %q must be at most %d", key, maximum)
	}
	return nil
}
