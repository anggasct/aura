package benchmark

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
)

const (
	MaxVariantJSONBytes = 16384
	MaxVariantNameBytes = 64

	ThinkingModeDefault    = "default"
	ThinkingModeSuppressed = "suppressed"
	ThinkingModeEnabled    = "enabled"
)

type VariantConfig struct {
	Name                      string `json:"name"`
	ModelRoute                string `json:"model_route,omitempty"`
	ModelDefinitionID         string `json:"model_definition_id,omitempty"`
	PromptCachingEnabled      *bool  `json:"prompt_caching_enabled,omitempty"`
	ThinkingMode              string `json:"thinking_mode,omitempty"`
	CompactionEnabled         *bool  `json:"compaction_enabled,omitempty"`
	CompactionMaxSourceTokens *int   `json:"compaction_max_source_tokens,omitempty"`
	LoopBreakerEnabled        *bool  `json:"loop_breaker_enabled,omitempty"`
	LoopBreakerThreshold      *int   `json:"loop_breaker_threshold,omitempty"`
	MaxToolCalls              *int   `json:"max_tool_calls,omitempty"`
	InstructionOverlay        string `json:"instruction_overlay,omitempty"`
	SkillOverlayName          string `json:"skill_overlay_name,omitempty"`
	SkillOverlayInstructions  string `json:"skill_overlay_instructions,omitempty"`
}

func CanonicalizeVariant(v *VariantConfig) (VariantConfig, json.RawMessage, string, error) {
	if v == nil {
		return VariantConfig{}, nil, "", errorf(ErrorCodeInvalidArgument, "variant config must not be nil")
	}
	out := *v
	out.Name = strings.TrimSpace(out.Name)
	if out.Name == "" {
		out.Name = "default"
	}
	if len(out.Name) > MaxVariantNameBytes || containsForbiddenRune(out.Name, false) {
		return VariantConfig{}, nil, "", errorf(ErrorCodeInvalidArgument, "variant name is invalid")
	}
	out.ModelRoute = strings.TrimSpace(out.ModelRoute)
	out.ModelDefinitionID = strings.TrimSpace(out.ModelDefinitionID)
	out.ThinkingMode = strings.TrimSpace(out.ThinkingMode)
	switch out.ThinkingMode {
	case "", ThinkingModeDefault, ThinkingModeSuppressed, ThinkingModeEnabled:
	default:
		return VariantConfig{}, nil, "", errorf(ErrorCodeInvalidArgument, "unsupported thinking_mode %q", out.ThinkingMode)
	}
	if out.CompactionMaxSourceTokens != nil && *out.CompactionMaxSourceTokens <= 0 {
		return VariantConfig{}, nil, "", errorf(ErrorCodeInvalidArgument, "compaction_max_source_tokens must be positive")
	}
	if out.LoopBreakerThreshold != nil && *out.LoopBreakerThreshold < 2 {
		return VariantConfig{}, nil, "", errorf(ErrorCodeInvalidArgument, "loop_breaker_threshold must be at least 2")
	}
	if out.MaxToolCalls != nil && *out.MaxToolCalls < 1 {
		return VariantConfig{}, nil, "", errorf(ErrorCodeInvalidArgument, "max_tool_calls must be at least 1")
	}
	if containsForbiddenRune(out.InstructionOverlay, true) || containsForbiddenRune(out.SkillOverlayName, false) || containsForbiddenRune(out.SkillOverlayInstructions, true) {
		return VariantConfig{}, nil, "", errorf(ErrorCodeInvalidArgument, "variant overlay contains forbidden control characters")
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return VariantConfig{}, nil, "", wrapError(ErrorCodeInvalidArgument, "marshal variant config", err)
	}
	if len(raw) > MaxVariantJSONBytes {
		return VariantConfig{}, nil, "", errorf(ErrorCodeInvalidArgument, "variant config exceeds %d bytes", MaxVariantJSONBytes)
	}
	digest, err := VariantDigest(&out)
	if err != nil {
		return VariantConfig{}, nil, "", err
	}
	return out, raw, digest, nil
}

func VariantDigest(v *VariantConfig) (string, error) {
	if v == nil {
		return "", errorf(ErrorCodeInvalidArgument, "variant config must not be nil")
	}
	knobOnly := *v
	knobOnly.Name = ""
	raw, err := json.Marshal(knobOnly)
	if err != nil {
		return "", wrapError(ErrorCodeInvalidArgument, "marshal variant knobs", err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func SuiteDigest(fixtures []Fixture) string {
	entries := make([]string, len(fixtures))
	for i := range fixtures {
		entries[i] = fixtures[i].ID + ":" + fixtures[i].ContentDigest
	}
	slices.Sort(entries)
	sum := sha256.Sum256([]byte(strings.Join(entries, "\n")))
	return hex.EncodeToString(sum[:])
}
