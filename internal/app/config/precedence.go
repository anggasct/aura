package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"os"
	"slices"
	"strings"

	"github.com/knadh/koanf/parsers/yaml"
	"github.com/knadh/koanf/providers/rawbytes"
	yamlv3 "gopkg.in/yaml.v3"

	"github.com/anggasct/aura/internal/platform/capability"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/fault"
)

const (
	SourceDefault     = "default"
	SourceYAML        = "yaml"
	SourceSQLite      = "sqlite"
	SourceDomainTable = "domain_table"
	SourceEnv         = "env"
)

type FieldLockInfo struct {
	Kind   string `json:"kind"`
	File   string `json:"file,omitempty"`
	Line   int    `json:"line,omitempty"`
	EnvVar string `json:"env_var,omitempty"`
}

type FieldProvenance struct {
	Source         string         `json:"source"`
	Locked         bool           `json:"locked"`
	LockedBy       *FieldLockInfo `json:"locked_by,omitempty"`
	PendingRestart bool           `json:"pending_restart"`
	Tier           int            `json:"tier"`
	MeshScope      string         `json:"mesh_scope"`
	NodeOverride   bool           `json:"node_override"`
}

type EffectiveOptions struct {
	BaseYAMLPath           string
	BaseYAMLBytes          []byte
	OverlayMap             map[string]any
	DomainTableOverrides   map[string]any
	NodeLocalOverridePaths map[string]bool
	SafeMode               bool
	PendingRestartFields   []string
	Build                  capability.Build
}

type EffectiveConfig struct {
	Config         *Config
	ConfigMode     string
	SafeMode       bool
	YAMLMap        map[string]any
	YAMLPaths      map[string]bool
	YAMLLines      map[string]int
	OverlayMap     map[string]any
	EffectiveMap   map[string]any
	EnvPaths       map[string]bool
	EnvVars        map[string]string
	Provenance     map[string]FieldProvenance
	BaseConfigPath string
	Retired        []configcontrol.RetiredSetting
}

func LoadEffective(opts *EffectiveOptions) (*EffectiveConfig, error) {
	if opts == nil {
		opts = &EffectiveOptions{}
	}
	defaultCfg := Default()
	defaultBytes, err := Marshal(&defaultCfg)
	if err != nil {
		return nil, fmt.Errorf("marshal default config: %w", err)
	}
	defaultMap, err := readLayer(rawbytes.Provider(defaultBytes), yaml.Parser())
	if err != nil {
		return nil, fmt.Errorf("parse default config: %w", err)
	}

	yamlBytes := opts.BaseYAMLBytes
	if len(yamlBytes) == 0 && strings.TrimSpace(opts.BaseYAMLPath) != "" {
		if data, readErr := os.ReadFile(opts.BaseYAMLPath); readErr == nil {
			yamlBytes = data
		}
	}

	yamlMap := map[string]any{}
	var yamlLines map[string]int
	if len(yamlBytes) > 0 {
		parsed, parseErr := readLayer(rawbytes.Provider(yamlBytes), yaml.Parser())
		if parseErr != nil {
			return nil, malformedDocument(fault.Wrap(configkit.ErrorCodeMalformed, "invalid base config YAML", parseErr))
		}
		yamlMap = parsed
		yamlLines = collectYAMLLineNumbers(yamlBytes)
	}
	retired := configcontrol.StripDeprecatedConfigFields(yamlMap)
	yamlPaths := collectLeafPaths(yamlMap)

	configMode := ConfigModeUI
	if rawMode, ok := yamlMap["config_mode"].(string); ok && strings.TrimSpace(rawMode) != "" {
		configMode = strings.TrimSpace(rawMode)
	}
	if envMode := strings.TrimSpace(os.Getenv("AURA_CONFIG_MODE")); envMode != "" {
		configMode = envMode
	}

	overlayMap := cloneAnyMap(opts.OverlayMap)
	if overlayMap == nil {
		overlayMap = map[string]any{}
	}
	overlayRetired := configcontrol.StripDeprecatedConfigFields(overlayMap)
	if !opts.SafeMode {
		retired = append(retired, overlayRetired...)
	}

	merged := cloneAnyMap(defaultMap)
	switch {
	case opts.SafeMode:
		merged = mergeFile(merged, yamlMap, "")
	case configMode == ConfigModeGitOpsLocked:
		merged = mergeFile(merged, overlayMap, "")
		merged = mergeFile(merged, yamlMap, "")
	default:
		merged = mergeFile(merged, yamlMap, "")
		merged = mergeFile(merged, overlayMap, "")
	}

	domainPaths := map[string]bool{}
	if len(opts.DomainTableOverrides) > 0 {
		domainPaths = collectLeafPaths(opts.DomainTableOverrides)
		merged = mergeFile(merged, opts.DomainTableOverrides, "")
	}

	mergedBytes, err := yamlv3.Marshal(merged)
	if err != nil {
		return nil, fault.Wrap(configkit.ErrorCodeInvalid, "encode effective config YAML", err)
	}
	doc, err := parseDocument(mergedBytes)
	if err != nil {
		return nil, err
	}
	sqlitePaths := map[string]bool{}
	if !opts.SafeMode {
		sqlitePaths = collectLeafPaths(overlayMap)
	}
	explicitPaths := make(map[string]bool, len(yamlPaths)+len(sqlitePaths)+len(domainPaths))
	for p := range yamlPaths {
		explicitPaths[p] = true
	}
	for p := range sqlitePaths {
		explicitPaths[p] = true
	}
	for p := range domainPaths {
		explicitPaths[p] = true
	}
	doc.explicitPaths = explicitPaths
	if version, vErr := doc.version(); vErr != nil {
		return nil, vErr
	} else if err := checkVersion(version); err != nil {
		return nil, positionProblems(doc, err)
	}

	cfg, err := decode(doc)
	if err != nil {
		return nil, err
	}
	if err := checkVersion(cfg.Version); err != nil {
		return nil, positionProblems(doc, err)
	}
	deriveDefaults(cfg, doc)
	if !doc.setByFileOrEnvironment("replay.max_transcript_bytes") && cfg.Storage.ArtifactQuota > 0 && cfg.Replay.MaxTranscriptBytes > cfg.Storage.ArtifactQuota {
		cfg.Replay.MaxTranscriptBytes = cfg.Storage.ArtifactQuota
	}

	build := opts.Build
	if build.Profile() == "" {
		if currentBuild, bErr := capability.CurrentBuild(); bErr == nil {
			build = currentBuild
		}
	}
	if !doc.setByFileOrEnvironment("capabilities.enabled") {
		reg, regErr := capability.BuiltinRegistry()
		if regErr != nil {
			return nil, fmt.Errorf("config: %w", regErr)
		}
		cfg.Capabilities.Enabled = defaultEnabledCapabilities(cfg, LoadOptions{
			Build:        build,
			Registry:     reg,
			Dependencies: maps.Clone(probeHostDependenciesOnce()),
		})
	}
	if err := validateLoaded(cfg, doc, build); err != nil {
		return nil, positionProblems(doc, err)
	}
	effectiveMap, err := configToMap(cfg)
	if err != nil {
		return nil, err
	}
	if err := loadPersonaSouls(cfg, opts.BaseYAMLPath); err != nil {
		return nil, positionProblems(doc, err)
	}

	if cfg.ConfigMode != "" {
		configMode = cfg.ConfigMode
	}

	envPaths := map[string]bool{}
	envVars := map[string]string{}
	for _, name := range environmentNames() {
		if match := environment.resolve(name); match.outcome == envSet {
			envPaths[match.path] = true
			envVars[match.path] = name
		}
	}

	pendingSet := make(map[string]bool, len(opts.PendingRestartFields))
	for _, f := range opts.PendingRestartFields {
		pendingSet[f] = true
		pendingSet[dotPathToJSONPointer(f)] = true
	}

	allPaths := collectLeafPaths(effectiveMap)
	for p := range yamlPaths {
		allPaths[p] = true
	}
	for p := range sqlitePaths {
		allPaths[p] = true
	}
	for p := range domainPaths {
		allPaths[p] = true
	}
	for p := range envPaths {
		allPaths[p] = true
	}

	provenance := make(map[string]FieldProvenance, len(allPaths))
	for dotPath := range allPaths {
		meta := FieldMetaForPath(dotPath)
		ptr := dotPathToJSONPointer(dotPath)
		src := SourceDefault
		locked := meta.Tier == TierBootstrap
		var lockedBy *FieldLockInfo

		switch {
		case hasOverlappingPath(envPaths, dotPath):
			src = SourceEnv
			locked = true
		case domainPaths[dotPath]:
			src = SourceDomainTable
		case configMode == ConfigModeGitOpsLocked && hasOverlappingPath(yamlPaths, dotPath):
			src = SourceYAML
			locked = true
		case sqlitePaths[dotPath]:
			src = SourceSQLite
		case hasOverlappingPath(yamlPaths, dotPath):
			src = SourceYAML
		}

		switch {
		case meta.Tier == TierBootstrap:
			locked = true
			lockedBy = &FieldLockInfo{Kind: "bootstrap"}
		case src == SourceEnv:
			lockedBy = &FieldLockInfo{
				Kind:   "env",
				EnvVar: lookupEnvVarForPath(envVars, dotPath),
			}
		case locked && src == SourceYAML:
			lockedBy = &FieldLockInfo{
				Kind: "file",
				File: strings.TrimSpace(opts.BaseYAMLPath),
				Line: lookupYAMLLine(yamlLines, dotPath),
			}
		}

		nodeOverride := (meta.MeshScope == MeshScopeNodeLocal && src != SourceDefault) ||
			opts.NodeLocalOverridePaths[dotPath] ||
			src == SourceEnv

		provenance[ptr] = FieldProvenance{
			Source:         src,
			Locked:         locked,
			LockedBy:       lockedBy,
			PendingRestart: pendingSet[dotPath] || pendingSet[ptr],
			Tier:           meta.Tier,
			MeshScope:      meta.MeshScope,
			NodeOverride:   nodeOverride,
		}
	}

	return &EffectiveConfig{
		Config:         cfg,
		ConfigMode:     configMode,
		SafeMode:       opts.SafeMode,
		YAMLMap:        yamlMap,
		YAMLPaths:      yamlPaths,
		YAMLLines:      yamlLines,
		OverlayMap:     overlayMap,
		EffectiveMap:   effectiveMap,
		EnvPaths:       envPaths,
		EnvVars:        envVars,
		Provenance:     provenance,
		BaseConfigPath: opts.BaseYAMLPath,
		Retired:        retired,
	}, nil
}

func collectYAMLLineNumbers(raw []byte) map[string]int {
	if len(bytes.TrimSpace(raw)) == 0 {
		return map[string]int{}
	}
	var doc yamlv3.Node
	if err := yamlv3.Unmarshal(raw, &doc); err != nil {
		return map[string]int{}
	}
	return collectYAMLLineNumbersFromNode(&doc)
}

func collectYAMLLineNumbersFromNode(root *yamlv3.Node) map[string]int {
	lines := map[string]int{}
	if root == nil {
		return lines
	}
	recordLine := func(path string, line int, overwrite bool) {
		if path == "" || line <= 0 {
			return
		}
		if overwrite {
			lines[path] = line
			return
		}
		if _, exists := lines[path]; !exists {
			lines[path] = line
		}
	}
	visiting := map[*yamlv3.Node]bool{}
	var walk func(node *yamlv3.Node, prefix string, overwrite bool)
	walk = func(node *yamlv3.Node, prefix string, overwrite bool) {
		if node == nil || visiting[node] {
			return
		}
		visiting[node] = true
		defer delete(visiting, node)

		if node.Kind == yamlv3.AliasNode {
			if node.Alias != nil {
				walk(node.Alias, prefix, overwrite)
			}
			return
		}
		switch node.Kind {
		case yamlv3.DocumentNode:
			for _, child := range node.Content {
				walk(child, prefix, overwrite)
			}
		case yamlv3.MappingNode:
			var mergeVals []*yamlv3.Node
			for i := 0; i+1 < len(node.Content); i += 2 {
				keyNode := node.Content[i]
				valNode := node.Content[i+1]
				if keyNode.Tag == "!!merge" || (keyNode.Value == "<<" && keyNode.Style == 0) {
					mergeVals = append(mergeVals, valNode)
					continue
				}
				key := strings.TrimSpace(keyNode.Value)
				if key == "" {
					continue
				}
				next := key
				if prefix != "" {
					next = prefix + "." + key
				}
				recordLine(next, keyNode.Line, overwrite)
				walk(valNode, next, overwrite)
			}
			for _, mv := range mergeVals {
				walkMergeTarget := func(target *yamlv3.Node) {
					if target == nil {
						return
					}
					if target.Kind == yamlv3.AliasNode {
						target = target.Alias
					}
					if target != nil && target.Kind == yamlv3.MappingNode {
						walk(target, prefix, false)
					}
				}
				if mv.Kind == yamlv3.SequenceNode {
					for _, elem := range mv.Content {
						walkMergeTarget(elem)
					}
				} else {
					walkMergeTarget(mv)
				}
			}
		case yamlv3.SequenceNode:
			recordLine(prefix, node.Line, false)
		case yamlv3.ScalarNode, yamlv3.AliasNode:
		}
	}
	walk(root, "", true)
	return lines
}

func lookupYAMLLine(lines map[string]int, dotPath string) int {
	if len(lines) == 0 || dotPath == "" {
		return 0
	}
	cur := dotPath
	for cur != "" {
		if line, ok := lines[cur]; ok && line > 0 {
			return line
		}
		idx := strings.LastIndexByte(cur, '.')
		if idx < 0 {
			break
		}
		cur = cur[:idx]
	}
	return 0
}

func lookupEnvVarForPath(envVars map[string]string, dotPath string) string {
	if len(envVars) == 0 || dotPath == "" {
		return ""
	}
	if name, ok := envVars[dotPath]; ok {
		return name
	}
	cur := dotPath
	for cur != "" {
		if name, ok := envVars[cur]; ok {
			return name
		}
		idx := strings.LastIndexByte(cur, '.')
		if idx < 0 {
			break
		}
		cur = cur[:idx]
	}
	return ""
}

func unmarshalJSONMapPreserveInts(raw []byte) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var out map[string]any
	if err := dec.Decode(&out); err != nil {
		return nil, err
	}
	return cloneAnyMap(out), nil
}

func configToMap(cfg *Config) (map[string]any, error) {
	raw, err := json.Marshal(cfg)
	if err != nil {
		return nil, fmt.Errorf("marshal config to map: %w", err)
	}
	out, err := unmarshalJSONMapPreserveInts(raw)
	if err != nil {
		return nil, fmt.Errorf("unmarshal config map: %w", err)
	}
	return out, nil
}

func collectLeafPaths(m map[string]any) map[string]bool {
	out := map[string]bool{}
	var walk func(v any, p string)
	walk = func(v any, p string) {
		switch node := v.(type) {
		case map[string]any:
			if len(node) == 0 && p != "" {
				out[p] = true
				return
			}
			for k, child := range node {
				next := k
				if p != "" {
					next = p + "." + k
				}
				walk(child, next)
			}
		default:
			if p != "" {
				out[p] = true
			}
		}
	}
	walk(m, "")
	return out
}

func dotPathToJSONPointer(dotPath string) string {
	if dotPath == "" {
		return ""
	}
	parts := strings.Split(dotPath, ".")
	var b strings.Builder
	for _, part := range parts {
		b.WriteByte('/')
		escaped := strings.ReplaceAll(part, "~", "~0")
		escaped = strings.ReplaceAll(escaped, "/", "~1")
		b.WriteString(escaped)
	}
	return b.String()
}

func cloneAnyMap(src map[string]any) map[string]any {
	if src == nil {
		return nil
	}
	out := make(map[string]any, len(src))
	for k, v := range src {
		out[k] = cloneAnyValue(v)
	}
	return out
}

func cloneAnyValue(v any) any {
	switch val := v.(type) {
	case map[string]any:
		return cloneAnyMap(val)
	case []any:
		cp := make([]any, len(val))
		for i, item := range val {
			cp[i] = cloneAnyValue(item)
		}
		return cp
	case json.Number:
		if i, err := val.Int64(); err == nil {
			return i
		}
		if f, err := val.Float64(); err == nil {
			return f
		}
		return val.String()
	case float64:
		if !math.IsNaN(val) && !math.IsInf(val, 0) && math.Trunc(val) == val && val >= -9007199254740992 && val <= 9007199254740992 {
			return int64(val)
		}
		return val
	default:
		return v
	}
}

func SortedProvenanceKeys(prov map[string]FieldProvenance) []string {
	keys := slices.Collect(maps.Keys(prov))
	slices.Sort(keys)
	return keys
}
