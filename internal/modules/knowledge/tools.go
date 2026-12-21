package knowledge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
)

const (
	MaxSearchQueryRunes  = 500
	MaxSearchResultLimit = 10
	MaxLabelPrefixRunes  = 256

	DefaultReadBefore     = 1
	DefaultReadAfter      = 1
	MaxReadWindow         = 10
	MaxReadChunkIDBytes   = 128
	DefaultReadRangeLimit = 10
	MaxReadRangeLimit     = 40
	MaxReadLabelBytes     = 256
	MaxReadHeadingRunes   = 256
	MaxReadStartOrdinal   = MaxChunksPerSource - 1

	ReadModeChunks  = "chunks"
	ReadModeOutline = "outline"
)

var (
	emptyKnowledgeSearchSnippet = json.RawMessage(`{"results":[],"truncated":false,"mode":"lexical","detail":"snippet"}`)
	emptyKnowledgeSearchFull    = json.RawMessage(`{"results":[],"truncated":false,"mode":"lexical","detail":"full"}`)
	emptyKnowledgeRead          = json.RawMessage(`{"chunks":[],"truncated":false}`)
	emptyKnowledgeOutline       = json.RawMessage(`{"mode":"outline","outline":[],"truncated":false}`)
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
		Description: "Search attached knowledge collections by query, with optional collection and label_prefix filters, limit (1-10), and detail (snippet or full).",
		Schema:      []byte(`{"$schema":"https://json-schema.org/draft/2020-12/schema","$id":"aura://tools/kb_search/v1","type":"object","properties":{"query":{"type":"string","minLength":1,"maxLength":500},"limit":{"type":"integer","minimum":1,"maximum":10},"detail":{"type":"string","enum":["snippet","full"]},"collection":{"type":"string","minLength":2,"maxLength":48,"pattern":"^[a-z][a-z0-9-]{1,47}$"},"label_prefix":{"type":"string","minLength":1,"maxLength":256}},"required":["query"],"additionalProperties":false}`),
		OutputTaint: searchOutputTaints,
		ReadCache:   &tools.ReadCachePolicy{Cacheable: true, Domain: "kb", DefaultTTL: 30 * time.Second},
		Validator:   validateSearchArguments,
	}
}

func ReadToolDefinition() tools.Definition {
	return tools.Definition{
		Name:        tools.KBReadToolName,
		Version:     tools.Version,
		Description: "Read knowledge chunks using either chunk_id (with optional before/after up to 10) or collection and label (with optional mode chunks/outline, heading filter, start_ordinal, and limit up to 40). Follow has_more to paginate.",
		Schema:      []byte(`{"$schema":"https://json-schema.org/draft/2020-12/schema","$id":"aura://tools/kb_read/v1","type":"object","properties":{"chunk_id":{"type":"string","minLength":1,"maxLength":128},"before":{"type":"integer","minimum":0,"maximum":10},"after":{"type":"integer","minimum":0,"maximum":10},"collection":{"type":"string","minLength":2,"maxLength":48,"pattern":"^[a-z][a-z0-9-]{1,47}$"},"label":{"type":"string","minLength":1,"maxLength":256},"start_ordinal":{"type":"integer","minimum":0,"maximum":7999},"limit":{"type":"integer","minimum":1,"maximum":40},"mode":{"type":"string","enum":["chunks","outline"]},"heading":{"type":"string","minLength":1,"maxLength":256}},"additionalProperties":false}`),
		OutputTaint: readOutputTaints,
		ReadCache:   &tools.ReadCachePolicy{Cacheable: true, Domain: "kb", DefaultTTL: 30 * time.Second},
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
		Mode   string `json:"mode"`
		Chunks []struct {
			Trusted *bool `json:"trusted"`
		} `json:"chunks"`
		Outline []struct {
			Trusted *bool `json:"trusted"`
		} `json:"outline"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return true
	}
	if parsed.Mode == ReadModeOutline {
		if parsed.Outline == nil {
			return true
		}
		for i := range parsed.Outline {
			if parsed.Outline[i].Trusted == nil || !*parsed.Outline[i].Trusted {
				return true
			}
		}
		return false
	}
	if parsed.Mode != "" && parsed.Mode != ReadModeChunks {
		return true
	}
	if parsed.Chunks == nil {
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

func isBidiControlRune(r rune) bool {
	return r == 0x061C || r == 0x200E || r == 0x200F ||
		(r >= 0x202A && r <= 0x202E) ||
		(r >= 0x2066 && r <= 0x2069)
}

func normalizeLabelFilter(raw string, maxRunes, maxBytes int) (string, error) {
	if !utf8.ValidString(raw) {
		return "", errors.New("label filter must be valid UTF-8")
	}
	for _, r := range raw {
		if r < 0x20 || r == 0x7F || isBidiControlRune(r) {
			return "", errors.New("label filter must not contain control or bidi characters")
		}
	}
	normalized := strings.ReplaceAll(strings.TrimSpace(raw), `\`, `/`)
	for strings.HasPrefix(normalized, "./") {
		normalized = strings.TrimPrefix(normalized, "./")
	}
	if normalized == "" {
		return "", errors.New("label filter must not be empty")
	}
	if maxRunes > 0 && utf8.RuneCountInString(normalized) > maxRunes {
		return "", fmt.Errorf("label filter must be at most %d characters", maxRunes)
	}
	if maxBytes > 0 && len(normalized) > maxBytes {
		return "", fmt.Errorf("label filter must be at most %d bytes", maxBytes)
	}
	return normalized, nil
}

func NewToolAdapter(retriever *Retriever) toolbroker.Adapter {
	return func(ctx context.Context, request *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
		if request == nil {
			return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "request must not be nil")
		}
		var args struct {
			Query       string          `json:"query"`
			Limit       *int            `json:"limit"`
			Detail      json.RawMessage `json:"detail"`
			Collection  json.RawMessage `json:"collection"`
			LabelPrefix json.RawMessage `json:"label_prefix"`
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
		var collection string
		if len(args.Collection) > 0 {
			var parsed string
			if err := json.Unmarshal(args.Collection, &parsed); err != nil || !ValidCollectionID(parsed) {
				return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "collection must be a valid collection id")
			}
			collection = parsed
		}
		var labelPrefix string
		if len(args.LabelPrefix) > 0 {
			var parsed string
			if err := json.Unmarshal(args.LabelPrefix, &parsed); err != nil {
				return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "label_prefix must be a string")
			}
			normalized, err := normalizeLabelFilter(parsed, MaxLabelPrefixRunes, 0)
			if err != nil {
				return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "label_prefix: %v", err)
			}
			labelPrefix = normalized
		}
		if len(request.Knowledge) == 0 {
			return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: emptySearchOutput(detail)}, nil
		}
		scope := request.Knowledge
		if collection != "" {
			if !slices.Contains(request.Knowledge, collection) {
				return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: emptySearchOutput(detail)}, nil
			}
			scope = []string{collection}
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
			Scope:       scope,
			Query:       args.Query,
			LabelPrefix: labelPrefix,
			Depth:       SearchDepth,
			Class:       request.PrincipalClass,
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

type parsedReadArgs struct {
	chunkID      string
	before       int
	after        int
	collection   string
	label        string
	startOrdinal int
	limit        int
	hasLimit     bool
	mode         string
	heading      string
	rangeMode    bool
}

func normalizeHeadingFilter(raw string) (string, error) {
	if !utf8.ValidString(raw) {
		return "", errors.New("heading filter must be valid UTF-8")
	}
	for _, r := range raw {
		if r < 0x20 || r == 0x7F || isBidiControlRune(r) {
			return "", errors.New("heading filter must not contain control or bidi characters")
		}
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("heading filter must not be empty")
	}
	if utf8.RuneCountInString(trimmed) > MaxReadHeadingRunes {
		return "", fmt.Errorf("heading filter must be at most %d characters", MaxReadHeadingRunes)
	}
	return trimmed, nil
}

func parseReadArguments(raw json.RawMessage) (parsedReadArgs, map[string]any, error) {
	object, err := tools.DecodeObject(raw)
	if err != nil {
		return parsedReadArgs{}, nil, err
	}
	if err := tools.RejectUnknown(object, "chunk_id", "before", "after", "collection", "label", "start_ordinal", "limit", "mode", "heading"); err != nil {
		return parsedReadArgs{}, nil, err
	}
	_, hasChunkID := object["chunk_id"]
	_, hasBefore := object["before"]
	_, hasAfter := object["after"]
	_, hasCollection := object["collection"]
	_, hasLabel := object["label"]
	_, hasStart := object["start_ordinal"]
	_, hasLimit := object["limit"]
	_, hasMode := object["mode"]
	_, hasHeading := object["heading"]

	mode1 := hasChunkID || hasBefore || hasAfter
	mode2 := hasCollection || hasLabel || hasStart || hasLimit || hasMode || hasHeading
	if mode1 && mode2 {
		return parsedReadArgs{}, nil, errors.New("cannot mix chunk_id arguments with collection/label range arguments")
	}
	if !mode1 && !mode2 {
		return parsedReadArgs{}, nil, errors.New("either chunk_id or both collection and label are required")
	}

	if mode1 {
		if err := tools.ValidateString(object, "chunk_id"); err != nil {
			return parsedReadArgs{}, nil, err
		}
		chunkID, _ := object["chunk_id"].(string)
		if len(chunkID) > MaxReadChunkIDBytes {
			return parsedReadArgs{}, nil, fmt.Errorf("argument %q must be at most %d bytes", "chunk_id", MaxReadChunkIDBytes)
		}
		before, err := parseOptionalBoundedInt(object, "before", 0, MaxReadWindow, DefaultReadBefore)
		if err != nil {
			return parsedReadArgs{}, nil, err
		}
		after, err := parseOptionalBoundedInt(object, "after", 0, MaxReadWindow, DefaultReadAfter)
		if err != nil {
			return parsedReadArgs{}, nil, err
		}
		return parsedReadArgs{chunkID: chunkID, before: before, after: after}, object, nil
	}

	if !hasCollection || !hasLabel {
		return parsedReadArgs{}, nil, errors.New("both collection and label are required for range read")
	}
	if err := tools.ValidateString(object, "collection"); err != nil {
		return parsedReadArgs{}, nil, err
	}
	collection, _ := object["collection"].(string)
	if !ValidCollectionID(collection) {
		return parsedReadArgs{}, nil, fmt.Errorf("argument %q must be a valid collection id", "collection")
	}
	if err := tools.ValidateString(object, "label"); err != nil {
		return parsedReadArgs{}, nil, err
	}
	rawLabel, _ := object["label"].(string)
	label, err := normalizeLabelFilter(rawLabel, 0, MaxReadLabelBytes)
	if err != nil {
		return parsedReadArgs{}, nil, fmt.Errorf("argument %q: %w", "label", err)
	}
	object["label"] = label
	readMode := ReadModeChunks
	if hasMode {
		rawMode, ok := object["mode"].(string)
		if !ok || (rawMode != ReadModeChunks && rawMode != ReadModeOutline) {
			return parsedReadArgs{}, nil, fmt.Errorf("argument %q must be %q or %q", "mode", ReadModeChunks, ReadModeOutline)
		}
		readMode = rawMode
	}
	var heading string
	if hasHeading {
		rawHeading, ok := object["heading"].(string)
		if !ok {
			return parsedReadArgs{}, nil, fmt.Errorf("argument %q must be a string", "heading")
		}
		normalizedHeading, err := normalizeHeadingFilter(rawHeading)
		if err != nil {
			return parsedReadArgs{}, nil, fmt.Errorf("argument %q: %w", "heading", err)
		}
		heading = normalizedHeading
		object["heading"] = heading
	}
	startOrdinal, err := parseOptionalBoundedInt(object, "start_ordinal", 0, MaxReadStartOrdinal, 0)
	if err != nil {
		return parsedReadArgs{}, nil, err
	}
	defaultLimit := DefaultReadRangeLimit
	if readMode == ReadModeOutline {
		defaultLimit = 0
	}
	limit, err := parseOptionalBoundedInt(object, "limit", 1, MaxReadRangeLimit, defaultLimit)
	if err != nil {
		return parsedReadArgs{}, nil, err
	}
	return parsedReadArgs{
		collection:   collection,
		label:        label,
		startOrdinal: startOrdinal,
		limit:        limit,
		hasLimit:     hasLimit,
		mode:         readMode,
		heading:      heading,
		rangeMode:    true,
	}, object, nil
}

func emptyReadOutput(mode string) json.RawMessage {
	if mode == ReadModeOutline {
		return emptyKnowledgeOutline
	}
	return emptyKnowledgeRead
}

func NewReadToolAdapter(retriever *Retriever) toolbroker.Adapter {
	return func(ctx context.Context, request *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
		if request == nil {
			return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "request must not be nil")
		}
		args, _, err := parseReadArguments(request.Arguments)
		if err != nil {
			return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "%v", err)
		}
		if len(request.Knowledge) == 0 {
			return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: emptyReadOutput(args.mode)}, nil
		}
		if args.rangeMode && !slices.Contains(request.Knowledge, args.collection) {
			return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: emptyReadOutput(args.mode)}, nil
		}
		if retriever == nil {
			return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultCapabilityUnavailable, "knowledge read is not available")
		}
		budgeted, cancel := context.WithTimeout(ctx, RetrievalBudget)
		defer cancel()
		if args.rangeMode && args.mode == ReadModeOutline {
			outlineLimit := 0
			if args.hasLimit {
				outlineLimit = args.limit
			}
			entries, readErr := retriever.ReadSourceOutline(budgeted, &ReadOutlineRequest{
				Scope:        request.Knowledge,
				Collection:   args.collection,
				Label:        args.label,
				StartOrdinal: args.startOrdinal,
				Limit:        outlineLimit,
				Heading:      args.heading,
				Class:        request.PrincipalClass,
			})
			if readErr != nil {
				if fault.HasCode(readErr, ErrorCodeInvalidArgument) {
					return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "%v", readErr)
				}
				return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultCapabilityUnavailable, "knowledge read failed")
			}
			output := ShapeOutline(entries, outlineLimit)
			encoded, err := json.Marshal(output)
			if err != nil {
				return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultCapabilityUnavailable, "knowledge read failed")
			}
			return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: encoded}, nil
		}
		var output ReadOutput
		if args.rangeMode {
			hits, readErr := retriever.ReadSourceRange(budgeted, &ReadRangeRequest{
				Scope:        request.Knowledge,
				Collection:   args.collection,
				Label:        args.label,
				StartOrdinal: args.startOrdinal,
				Limit:        args.limit,
				Heading:      args.heading,
				Class:        request.PrincipalClass,
			})
			if readErr != nil {
				if fault.HasCode(readErr, ErrorCodeInvalidArgument) {
					return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "%v", readErr)
				}
				return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultCapabilityUnavailable, "knowledge read failed")
			}
			if args.heading != "" {
				output = ShapeReadRangeFiltered(hits, args.limit)
			} else {
				output = ShapeReadRange(hits, args.limit)
			}
		} else {
			hits, readErr := retriever.ReadNeighbors(budgeted, &ReadRequest{
				Scope:   request.Knowledge,
				ChunkID: args.chunkID,
				Before:  args.before,
				After:   args.after,
				Class:   request.PrincipalClass,
			})
			if readErr != nil {
				return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultCapabilityUnavailable, "knowledge read failed")
			}
			output = ShapeRead(hits, args.chunkID)
		}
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
	if err := tools.RejectUnknown(object, "query", "limit", "detail", "collection", "label_prefix"); err != nil {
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
	if rawCollection, ok := object["collection"]; ok {
		collection, ok := rawCollection.(string)
		if !ok || !ValidCollectionID(collection) {
			return nil, fmt.Errorf("argument %q must be a valid collection id", "collection")
		}
	}
	if rawPrefix, ok := object["label_prefix"]; ok {
		prefix, ok := rawPrefix.(string)
		if !ok {
			return nil, fmt.Errorf("argument %q must be a string", "label_prefix")
		}
		normalized, err := normalizeLabelFilter(prefix, MaxLabelPrefixRunes, 0)
		if err != nil {
			return nil, fmt.Errorf("argument %q: %w", "label_prefix", err)
		}
		object["label_prefix"] = normalized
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
	_, object, err := parseReadArguments(raw)
	if err != nil {
		return nil, err
	}
	return json.Marshal(object)
}

func parseOptionalBoundedInt(object map[string]any, key string, minimum, maximum, fallback int) (int, error) {
	raw, ok := object[key]
	if !ok {
		return fallback, nil
	}
	number, ok := raw.(json.Number)
	if !ok {
		return 0, fmt.Errorf("argument %q must be an integer", key)
	}
	n, err := number.Int64()
	if err != nil || n < int64(minimum) {
		return 0, fmt.Errorf("argument %q must be at least %d", key, minimum)
	}
	if n > int64(maximum) {
		return 0, fmt.Errorf("argument %q must be at most %d", key, maximum)
	}
	return int(n), nil
}

func validateOptionalBoundedInt(object map[string]any, key string, minimum, maximum int64) error {
	_, err := parseOptionalBoundedInt(object, key, int(minimum), int(maximum), 0)
	return err
}
