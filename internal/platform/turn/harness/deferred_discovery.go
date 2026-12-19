package harness

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/google/jsonschema-go/jsonschema"

	"github.com/anggasct/aura/internal/platform/textsearch"
	auratools "github.com/anggasct/aura/internal/platform/tools"
)

const (
	DefaultDeferredDiscoveryEnabled = true
	DefaultDeferredThreshold        = 24
	DefaultMaxHydratedPerTurn       = 32
	DefaultAutoHydrateLimit         = 5

	toolSearchMaxQueryBytes     = 256
	toolSearchMaxNamespaceBytes = 64
	toolSearchMaxHydrateItems   = 8
	toolSearchDefaultLimit      = 8
	toolSearchMaxLimit          = 20
	toolSearchMaxDescRunes      = 240
	toolSearchMaxToolNameBytes  = 128

	toolSearchDescription = "Search deferred tools authorized for this turn by keyword or namespace and hydrate their JSON schemas for subsequent steps."
	toolSearchSchemaJSON  = `{"$schema":"https://json-schema.org/draft/2020-12/schema","$id":"aura://tools/tool_search/v1","type":"object","properties":{"query":{"type":"string","maxLength":256},"namespace":{"type":"string","maxLength":64},"hydrate":{"type":"array","maxItems":8,"items":{"type":"string","maxLength":128}},"limit":{"type":"integer","minimum":1,"maximum":20},"hydrate_matches":{"type":"boolean"}},"additionalProperties":false}`
)

type DeferredDiscoveryConfig struct {
	Enabled            bool
	Threshold          int
	MaxHydratedPerTurn int
	AutoHydrateLimit   int
}

func DefaultDeferredDiscoveryConfig() DeferredDiscoveryConfig {
	return DeferredDiscoveryConfig{
		Enabled:            DefaultDeferredDiscoveryEnabled,
		Threshold:          DefaultDeferredThreshold,
		MaxHydratedPerTurn: DefaultMaxHydratedPerTurn,
		AutoHydrateLimit:   DefaultAutoHydrateLimit,
	}
}

func WithDeferredDiscovery(cfg DeferredDiscoveryConfig) ExecutorOption {
	return func(e *Executor) error {
		if cfg.Threshold < 1 || cfg.Threshold > 1000 {
			return invalidArgument("deferred discovery threshold must be between 1 and 1000")
		}
		if cfg.MaxHydratedPerTurn < 1 || cfg.MaxHydratedPerTurn > 256 {
			return invalidArgument("deferred discovery max hydrated per turn must be between 1 and 256")
		}
		if cfg.AutoHydrateLimit < 0 || cfg.AutoHydrateLimit > 20 {
			return invalidArgument("deferred discovery auto hydrate limit must be between 0 and 20")
		}
		if cfg.AutoHydrateLimit > cfg.MaxHydratedPerTurn {
			return invalidArgument("deferred discovery auto hydrate limit must not exceed max hydrated per turn")
		}
		e.deferredDiscovery = cfg
		e.deferredDiscoverySet = true
		return nil
	}
}

func (x *Executor) effectiveDeferredDiscovery() DeferredDiscoveryConfig {
	if x != nil && x.deferredDiscoverySet {
		return x.deferredDiscovery
	}
	return DefaultDeferredDiscoveryConfig()
}

type deferredToolMeta struct {
	Name        string
	Namespace   string
	Risk        string
	Description string
	SearchTags  []string
}

func deferredToolMetaFromDefinition(def *BuiltinToolDefinition) deferredToolMeta {
	if def == nil {
		return deferredToolMeta{}
	}
	risk := string(def.Risk)
	if risk == "" {
		risk = string(auratools.RiskRead)
	}
	return deferredToolMeta{
		Name:        def.Name,
		Namespace:   deferredNamespace(def),
		Risk:        risk,
		Description: def.Description,
		SearchTags:  slices.Clone(def.SearchTags),
	}
}

func deferredNamespace(def *BuiltinToolDefinition) string {
	if def == nil {
		return "builtin"
	}
	if def.Server != "" {
		return def.Server
	}
	if def.Plugin != "" {
		return def.Plugin
	}
	if def.Operation != "" {
		if group, _, ok := strings.Cut(def.Operation, "."); ok && group != "" {
			return group
		}
		return def.Operation
	}
	if strings.HasPrefix(def.Name, auratools.OperationToolPrefix) {
		rest := strings.TrimPrefix(def.Name, auratools.OperationToolPrefix)
		if group, _, ok := strings.Cut(rest, "_"); ok && group != "" {
			return group
		}
	}
	return "builtin"
}

func isDefaultCoreTool(name string) bool {
	switch name {
	case "read_file",
		"write_file",
		"edit_file",
		"multi_edit",
		"delete_file",
		"move_file",
		"list_dir",
		"grep_search",
		"find_files",
		"inspect_image",
		"exec",
		"aura_memory_search",
		"ask_question",
		"code_mode_run":
		return true
	default:
		return false
	}
}

func isToolDeferred(t Tool) bool {
	if dt, ok := t.(deferredTool); ok {
		return dt.IsDeferred()
	}
	return false
}

var parsedToolSearchSchema = sync.OnceValue(func() *jsonschema.Schema {
	var schema jsonschema.Schema
	if err := json.Unmarshal([]byte(toolSearchSchemaJSON), &schema); err != nil {
		panic("invalid tool_search schema: " + err.Error())
	}
	return &schema
})

func newToolSearchTool(plan *operationPlan) (Tool, error) {
	docs := make([]textsearch.BM25Document, 0, len(plan.authorizedDeferred))
	for _, name := range slices.Sorted(maps.Keys(plan.authorizedDeferred)) {
		meta := plan.metaFor(name)
		docs = append(docs, textsearch.BM25Document{
			ID:          name,
			Name:        name,
			Namespace:   meta.Namespace,
			Tags:        meta.SearchTags,
			Description: meta.Description,
		})
	}
	index := textsearch.NewBM25Index(docs)

	return NewFunctionTool(
		auratools.ToolSearchToolName,
		toolSearchDescription,
		parsedToolSearchSchema(),
		func(_ context.Context, meta *CallMeta, args map[string]any) (map[string]any, error) {
			return executeToolSearch(plan, index, meta, args)
		},
	)
}

func executeToolSearch(plan *operationPlan, index *textsearch.BM25Index, meta *CallMeta, args map[string]any) (map[string]any, error) {
	parsed, err := parseToolSearchArgs(args)
	if err != nil {
		return nil, err
	}

	var alreadyHydrated []string
	if meta != nil && meta.SessionID != "" {
		alreadyHydrated, err = plan.loadedNow(meta.SessionID)
		if err != nil {
			return nil, fmt.Errorf("read hydrated tools: %w", err)
		}
	}
	alreadySet := make(map[string]bool, len(alreadyHydrated))
	for _, name := range alreadyHydrated {
		alreadySet[name] = true
	}

	var matchedNames []string
	totalMatching := 0
	if parsed.query != "" {
		hits := index.Search(parsed.query, len(plan.authorizedDeferred))
		for _, hit := range hits {
			if parsed.namespace != "" && plan.metaFor(hit.ID).Namespace != parsed.namespace {
				continue
			}
			totalMatching++
			if len(matchedNames) < parsed.limit {
				matchedNames = append(matchedNames, hit.ID)
			}
		}
	} else if parsed.namespace != "" {
		for _, name := range slices.Sorted(maps.Keys(plan.authorizedDeferred)) {
			if plan.metaFor(name).Namespace != parsed.namespace {
				continue
			}
			totalMatching++
			if len(matchedNames) < parsed.limit {
				matchedNames = append(matchedNames, name)
			}
		}
	}

	remaining := max(0, plan.maxHydrated-len(alreadyHydrated))
	loaded := make([]string, 0, min(remaining, len(parsed.hydrate)+plan.autoHydrateLimit))
	loadedSet := make(map[string]bool)
	capHit := false

	tryLoad := func(name string) {
		if _, ok := plan.authorizedDeferred[name]; !ok {
			return
		}
		if plan.coreNames[name] || alreadySet[name] || loadedSet[name] {
			return
		}
		if len(loaded) >= remaining {
			capHit = true
			return
		}
		loaded = append(loaded, name)
		loadedSet[name] = true
	}

	for _, name := range parsed.hydrate {
		tryLoad(name)
	}
	if parsed.hydrateMatches && plan.autoHydrateLimit > 0 {
		autoCount := 0
		for _, name := range matchedNames {
			if autoCount >= plan.autoHydrateLimit {
				break
			}
			if _, ok := plan.authorizedDeferred[name]; !ok || plan.coreNames[name] || alreadySet[name] || loadedSet[name] {
				continue
			}
			if len(loaded) >= remaining {
				capHit = true
				break
			}
			loaded = append(loaded, name)
			loadedSet[name] = true
			autoCount++
		}
	}

	matchesOut := make([]any, 0, len(matchedNames))
	for _, name := range matchedNames {
		m := plan.metaFor(name)
		matchesOut = append(matchesOut, map[string]any{
			"name":        name,
			"namespace":   m.Namespace,
			"risk":        m.Risk,
			"description": truncateRunes(m.Description, toolSearchMaxDescRunes),
			"hydrated":    alreadySet[name] || loadedSet[name],
		})
	}

	loadedAny := make([]any, len(loaded))
	for i, name := range loaded {
		loadedAny[i] = name
	}

	return map[string]any{
		"matches":        matchesOut,
		"loaded":         loadedAny,
		"total_deferred": len(plan.authorizedDeferred),
		"hydrated_count": len(alreadyHydrated) + len(loaded),
		"truncated":      totalMatching > parsed.limit || capHit,
	}, nil
}

type parsedToolSearchArgs struct {
	query          string
	namespace      string
	hydrate        []string
	limit          int
	hydrateMatches bool
}

func parseToolSearchArgs(args map[string]any) (parsedToolSearchArgs, error) {
	out := parsedToolSearchArgs{
		limit:          toolSearchDefaultLimit,
		hydrateMatches: true,
	}
	for k := range args {
		switch k {
		case "query", "namespace", "hydrate", "limit", "hydrate_matches":
		default:
			return parsedToolSearchArgs{}, invalidArgument(fmt.Sprintf("unknown argument %q", k))
		}
	}
	if raw, ok := args["query"]; ok && raw != nil {
		s, ok := raw.(string)
		if !ok {
			return parsedToolSearchArgs{}, invalidArgument("query must be a string")
		}
		if len(s) > toolSearchMaxQueryBytes {
			return parsedToolSearchArgs{}, invalidArgument(fmt.Sprintf("query exceeds %d bytes", toolSearchMaxQueryBytes))
		}
		out.query = strings.TrimSpace(s)
	}
	if raw, ok := args["namespace"]; ok && raw != nil {
		s, ok := raw.(string)
		if !ok {
			return parsedToolSearchArgs{}, invalidArgument("namespace must be a string")
		}
		if len(s) > toolSearchMaxNamespaceBytes {
			return parsedToolSearchArgs{}, invalidArgument(fmt.Sprintf("namespace exceeds %d bytes", toolSearchMaxNamespaceBytes))
		}
		out.namespace = strings.TrimSpace(s)
	}
	if raw, ok := args["hydrate"]; ok && raw != nil {
		names, err := parseStringSliceArg(raw, "hydrate", toolSearchMaxHydrateItems)
		if err != nil {
			return parsedToolSearchArgs{}, err
		}
		out.hydrate = names
	}
	if raw, ok := args["limit"]; ok && raw != nil {
		v, err := parseIntArg(raw, "limit")
		if err != nil {
			return parsedToolSearchArgs{}, err
		}
		if v < 1 || v > toolSearchMaxLimit {
			return parsedToolSearchArgs{}, invalidArgument(fmt.Sprintf("limit must be between 1 and %d", toolSearchMaxLimit))
		}
		out.limit = v
	}
	if raw, ok := args["hydrate_matches"]; ok && raw != nil {
		b, ok := raw.(bool)
		if !ok {
			return parsedToolSearchArgs{}, invalidArgument("hydrate_matches must be a boolean")
		}
		out.hydrateMatches = b
	}
	if out.query == "" && out.namespace == "" && len(out.hydrate) == 0 {
		return parsedToolSearchArgs{}, invalidArgument("tool_search requires query, namespace, or hydrate")
	}
	return out, nil
}

func parseStringSliceArg(raw any, field string, maxItems int) ([]string, error) {
	switch v := raw.(type) {
	case []string:
		if len(v) > maxItems {
			return nil, invalidArgument(fmt.Sprintf("%s exceeds %d items", field, maxItems))
		}
		out := make([]string, 0, len(v))
		for _, item := range v {
			trimmed := strings.TrimSpace(item)
			if trimmed == "" || len(trimmed) > toolSearchMaxToolNameBytes {
				return nil, invalidArgument(field + " entries must be non-empty tool names")
			}
			out = append(out, trimmed)
		}
		return out, nil
	case []any:
		if len(v) > maxItems {
			return nil, invalidArgument(fmt.Sprintf("%s exceeds %d items", field, maxItems))
		}
		out := make([]string, 0, len(v))
		for _, entry := range v {
			s, ok := entry.(string)
			if !ok {
				return nil, invalidArgument(field + " entries must be strings")
			}
			trimmed := strings.TrimSpace(s)
			if trimmed == "" || len(trimmed) > toolSearchMaxToolNameBytes {
				return nil, invalidArgument(field + " entries must be non-empty tool names")
			}
			out = append(out, trimmed)
		}
		return out, nil
	default:
		return nil, invalidArgument(field + " must be a list of strings")
	}
}

func parseIntArg(raw any, field string) (int, error) {
	switch v := raw.(type) {
	case int:
		return v, nil
	case int64:
		return int(v), nil
	case float64:
		if float64(int(v)) != v {
			return 0, invalidArgument(field + " must be an integer")
		}
		return int(v), nil
	case json.Number:
		n, err := v.Int64()
		if err != nil {
			return 0, invalidArgument(field + " must be an integer")
		}
		return int(n), nil
	default:
		return 0, invalidArgument(field + " must be an integer")
	}
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	var b strings.Builder
	b.Grow(maxRunes)
	count := 0
	for _, r := range s {
		if count >= maxRunes {
			break
		}
		b.WriteRune(r)
		count++
	}
	return b.String()
}

func recordedToolSearchLoads(response map[string]any, maxPerCall int) []string {
	if response == nil {
		return nil
	}
	switch raw := response["loaded"].(type) {
	case []any:
		if maxPerCall > 0 && len(raw) > maxPerCall {
			return nil
		}
		names := make([]string, 0, len(raw))
		for _, entry := range raw {
			name, ok := entry.(string)
			if !ok || !validHydratedToolName(name) {
				return nil
			}
			if !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
		return names
	case []string:
		if maxPerCall > 0 && len(raw) > maxPerCall {
			return nil
		}
		names := make([]string, 0, len(raw))
		for _, name := range raw {
			if !validHydratedToolName(name) {
				return nil
			}
			if !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
		return names
	default:
		return nil
	}
}

func validHydratedToolName(name string) bool {
	if name == "" || len(name) > toolSearchMaxToolNameBytes {
		return false
	}
	return name != auratools.ToolSearchToolName && name != auratools.OperationSearchToolName
}

type unifiedDeferredToolset struct {
	plan   *operationPlan
	logger *slog.Logger
	turnID string
}

func (s *unifiedDeferredToolset) Name() string { return "aura_deferred_tools" }

func (s *unifiedDeferredToolset) Tools(ctx context.Context, sessionID string) ([]Tool, error) {
	names, err := s.plan.loadedNow(sessionID)
	if err != nil {
		if s.logger != nil {
			s.logger.WarnContext(ctx, "deferred toolset unavailable", "component", "turn", "turn_id", s.turnID, "error", fmt.Errorf("read the session history: %w", err))
		}
		return nil, nil
	}
	loaded := make([]Tool, 0, len(names))
	for _, name := range names {
		if s.plan.coreNames[name] {
			continue
		}
		if found, ok := s.plan.authorizedDeferred[name]; ok {
			loaded = append(loaded, found)
		}
	}
	return loaded, nil
}

func (p *operationPlan) metaFor(name string) deferredToolMeta {
	if p != nil {
		if m, ok := p.deferredMeta[name]; ok {
			return m
		}
		if t, ok := p.authorizedDeferred[name]; ok && t != nil {
			return deferredToolMeta{
				Name:        name,
				Namespace:   "builtin",
				Risk:        string(auratools.RiskRead),
				Description: t.Description(),
			}
		}
	}
	return deferredToolMeta{Name: name, Namespace: "builtin", Risk: string(auratools.RiskRead)}
}

func sortToolsByName(tools []Tool) {
	slices.SortFunc(tools, func(a, b Tool) int {
		return cmp.Compare(a.Name(), b.Name())
	})
}
