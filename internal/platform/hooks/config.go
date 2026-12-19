package hooks

import (
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/trigger"
)

type ErrorCode string

const (
	ErrorCodeInvalidArgument   ErrorCode = "invalid_argument"
	ErrorCodeInvalidConfig     ErrorCode = "invalid_config"
	ErrorCodeNotFound          ErrorCode = "not_found"
	ErrorCodeDigestMismatch    ErrorCode = "digest_mismatch"
	ErrorCodeScriptUnavailable ErrorCode = "script_unavailable"
	ErrorCodeSandboxFailed     ErrorCode = "sandbox_failed"
	ErrorCodeHookFailedClosed  ErrorCode = "hook_failed_closed"
)

type EventKind string

const (
	EventPreToolUse  EventKind = "pre_tool_use"
	EventPostToolUse EventKind = "post_tool_use"
	EventStop        EventKind = "stop"
)

type RuleMode string

const (
	ModeBuiltinGuard RuleMode = "builtin_guard"
	ModeScript       RuleMode = "script"
)

type FailurePolicy string

const (
	FailureClosed FailurePolicy = "fail_closed"
	FailureOpen   FailurePolicy = "fail_open"
)

const (
	DefaultMaxStopRetries = 2
	MaxAllowedStopRetries = 5
	DefaultTimeout        = 10 * time.Second
	MinTimeout            = 500 * time.Millisecond
	MaxTimeout            = 60 * time.Second
	maxRuleReasonBytes    = 256
	maxRegexPatternBytes  = 256
)

var ruleIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

type Config struct {
	Enabled        bool               `json:"enabled"`
	MaxStopRetries int                `json:"max_stop_retries"`
	DefaultTimeout configkit.Duration `json:"default_timeout"`
	StagingRoot    string             `json:"staging_root,omitempty"`
	Rules          []Rule             `json:"rules,omitempty"`
}

type Rule struct {
	ID                string             `json:"id"`
	Event             EventKind          `json:"event"`
	Mode              RuleMode           `json:"mode"`
	Match             Matcher            `json:"match"`
	FailurePolicy     FailurePolicy      `json:"failure_policy,omitempty"`
	Timeout           configkit.Duration `json:"timeout,omitempty"`
	WorkspaceReadOnly bool               `json:"workspace_read_only,omitempty"`
	OnlyIfMutated     *bool              `json:"only_if_mutated,omitempty"`
	Guard             *BuiltinGuard      `json:"guard,omitempty"`
	Script            *ScriptSpec        `json:"script,omitempty"`
}

type Matcher struct {
	Tools        []string `json:"tools,omitempty"`
	PathGlobs    []string `json:"path_globs,omitempty"`
	Agents       []string `json:"agents,omitempty"`
	Origins      []string `json:"origins,omitempty"`
	MutatingOnly bool     `json:"mutating_only,omitempty"`
}

type BuiltinGuard struct {
	Action          string   `json:"action"`
	DenyPathGlobs   []string `json:"deny_path_globs,omitempty"`
	DenyArgPatterns []string `json:"deny_arg_patterns,omitempty"`
	Reason          string   `json:"reason"`
}

type ScriptSpec struct {
	SkillID string `json:"skill_id,omitempty"`
	Path    string `json:"path"`
	SHA256  string `json:"sha256"`
}

func Default() Config {
	return Config{
		Enabled:        false,
		MaxStopRetries: DefaultMaxStopRetries,
		DefaultTimeout: configkit.Duration(DefaultTimeout),
	}
}

func (r *Rule) EffectiveFailurePolicy() FailurePolicy {
	if r.FailurePolicy != "" {
		return r.FailurePolicy
	}
	if r.Event == EventPostToolUse {
		return FailureOpen
	}
	return FailureClosed
}

func (r *Rule) EffectiveTimeout(defaultTimeout time.Duration) time.Duration {
	d := time.Duration(r.Timeout)
	if d <= 0 {
		d = defaultTimeout
	}
	if d <= 0 {
		d = DefaultTimeout
	}
	if d < MinTimeout {
		return MinTimeout
	}
	if d > MaxTimeout {
		return MaxTimeout
	}
	return d
}

func (r *Rule) EffectiveOnlyIfMutated() bool {
	if r.OnlyIfMutated != nil {
		return *r.OnlyIfMutated
	}
	return r.Event == EventStop
}

func (c Config) Validate() error {
	var problems []error
	if c.MaxStopRetries < 0 || c.MaxStopRetries > MaxAllowedStopRetries {
		problems = append(problems, configkit.Invalid("max_stop_retries", fmt.Sprintf("must be between 0 and %d", MaxAllowedStopRetries)))
	}
	defaultTimeout := time.Duration(c.DefaultTimeout)
	if defaultTimeout < MinTimeout || defaultTimeout > MaxTimeout {
		problems = append(problems, configkit.Invalid("default_timeout", fmt.Sprintf("must be between %s and %s", MinTimeout, MaxTimeout)))
	}
	if strings.ContainsRune(c.StagingRoot, '\x00') {
		problems = append(problems, configkit.Invalid("staging_root", "must not contain NUL bytes"))
	}

	seen := make(map[string]struct{}, len(c.Rules))
	for i := range c.Rules {
		problems = append(problems, validateRule(i, &c.Rules[i], seen)...)
	}
	return errors.Join(problems...)
}

func validateRule(index int, rule *Rule, seen map[string]struct{}) []error {
	prefix := fmt.Sprintf("rules[%d]", index)
	var problems []error

	if !ruleIDPattern.MatchString(rule.ID) {
		problems = append(problems, configkit.Invalid(prefix+".id", "must match ^[a-z0-9][a-z0-9_-]{0,63}$"))
	} else if _, exists := seen[rule.ID]; exists {
		problems = append(problems, configkit.Invalid(prefix+".id", "must be unique"))
	} else {
		seen[rule.ID] = struct{}{}
	}

	switch rule.Event {
	case EventPreToolUse, EventPostToolUse, EventStop:
	default:
		problems = append(problems, configkit.Invalid(prefix+".event", "must be one of pre_tool_use, post_tool_use, stop"))
	}

	if rule.FailurePolicy != "" && rule.FailurePolicy != FailureClosed && rule.FailurePolicy != FailureOpen {
		problems = append(problems, configkit.Invalid(prefix+".failure_policy", "must be fail_closed or fail_open"))
	}

	if rule.Timeout != 0 {
		d := time.Duration(rule.Timeout)
		if d < MinTimeout || d > MaxTimeout {
			problems = append(problems, configkit.Invalid(prefix+".timeout", fmt.Sprintf("must be between %s and %s", MinTimeout, MaxTimeout)))
		}
	}

	if rule.OnlyIfMutated != nil && rule.Event != EventStop {
		problems = append(problems, configkit.Invalid(prefix+".only_if_mutated", "is only valid for stop hooks"))
	}

	for j, toolPat := range rule.Match.Tools {
		if strings.TrimSpace(toolPat) == "" {
			problems = append(problems, configkit.Invalid(fmt.Sprintf("%s.match.tools[%d]", prefix, j), "must not be empty"))
			continue
		}
		if _, err := path.Match(toolPat, ""); err != nil {
			problems = append(problems, configkit.Invalid(fmt.Sprintf("%s.match.tools[%d]", prefix, j), "must be a valid glob pattern"))
		}
	}
	for j, glob := range rule.Match.PathGlobs {
		if err := validateGlobPattern(glob); err != nil {
			problems = append(problems, configkit.Invalid(fmt.Sprintf("%s.match.path_globs[%d]", prefix, j), err.Error()))
		}
	}

	switch rule.Mode {
	case ModeBuiltinGuard:
		problems = append(problems, validateBuiltinGuardRule(prefix, rule)...)
	case ModeScript:
		problems = append(problems, validateScriptRule(prefix, rule)...)
	default:
		problems = append(problems, configkit.Invalid(prefix+".mode", "must be builtin_guard or script"))
	}

	return problems
}

func validateBuiltinGuardRule(prefix string, rule *Rule) []error {
	var problems []error
	if rule.Event != EventPreToolUse {
		problems = append(problems, configkit.Invalid(prefix+".mode", "builtin_guard is only permitted on pre_tool_use"))
	}
	if rule.WorkspaceReadOnly {
		problems = append(problems, configkit.Invalid(prefix+".workspace_read_only", "is only valid when mode is script"))
	}
	if rule.Script != nil {
		problems = append(problems, configkit.Invalid(prefix+".script", "must not be set when mode is builtin_guard"))
	}
	if rule.Guard == nil {
		problems = append(problems, configkit.Invalid(prefix+".guard", "is required when mode is builtin_guard"))
		return problems
	}
	if rule.Guard.Action != DecisionDeny && rule.Guard.Action != DecisionRequireApproval {
		problems = append(problems, configkit.Invalid(prefix+".guard.action", "must be deny or require_approval"))
	}
	reason := strings.TrimSpace(rule.Guard.Reason)
	if reason == "" || len(reason) > maxRuleReasonBytes {
		problems = append(problems, configkit.Invalid(prefix+".guard.reason", fmt.Sprintf("must be between 1 and %d bytes", maxRuleReasonBytes)))
	}
	for j, glob := range rule.Guard.DenyPathGlobs {
		if err := validateGlobPattern(glob); err != nil {
			problems = append(problems, configkit.Invalid(fmt.Sprintf("%s.guard.deny_path_globs[%d]", prefix, j), err.Error()))
		}
	}
	for j, pattern := range rule.Guard.DenyArgPatterns {
		if pattern == "" || len(pattern) > maxRegexPatternBytes {
			problems = append(problems, configkit.Invalid(fmt.Sprintf("%s.guard.deny_arg_patterns[%d]", prefix, j), fmt.Sprintf("must be between 1 and %d bytes", maxRegexPatternBytes)))
			continue
		}
		if _, err := regexp.Compile(pattern); err != nil {
			problems = append(problems, configkit.Invalid(fmt.Sprintf("%s.guard.deny_arg_patterns[%d]", prefix, j), "must be a valid RE2 regular expression"))
		}
	}
	return problems
}

func validateScriptRule(prefix string, rule *Rule) []error {
	var problems []error
	if rule.Guard != nil {
		problems = append(problems, configkit.Invalid(prefix+".guard", "must not be set when mode is script"))
	}
	if rule.Script == nil {
		problems = append(problems, configkit.Invalid(prefix+".script", "is required when mode is script"))
		return problems
	}
	if !trigger.ValidSHA256(rule.Script.SHA256) {
		problems = append(problems, configkit.Invalid(prefix+".script.sha256", "must be a 64-character lowercase hex SHA-256 digest"))
	}
	if strings.TrimSpace(rule.Script.SkillID) != "" {
		if err := trigger.ValidateScriptPath(rule.Script.Path); err != nil {
			problems = append(problems, configkit.Invalid(prefix+".script.path", "must be a clean relative path under scripts/"))
		}
		return problems
	}
	if err := validateHostScriptPath(rule.Script.Path); err != nil {
		problems = append(problems, configkit.Invalid(prefix+".script.path", err.Error()))
	}
	return problems
}

func validateHostScriptPath(raw string) error {
	if raw == "" || strings.ContainsRune(raw, '\x00') {
		return fault.New(ErrorCodeInvalidConfig, "must be a clean absolute path")
	}
	if !filepath.IsAbs(raw) {
		return fault.New(ErrorCodeInvalidConfig, "must be an absolute host file path")
	}
	if filepath.Clean(raw) != raw {
		return fault.New(ErrorCodeInvalidConfig, "must be a clean absolute path without traversal segments")
	}
	for _, seg := range strings.Split(filepath.ToSlash(raw), "/") {
		if seg == ".." {
			return fault.New(ErrorCodeInvalidConfig, "must not contain .. segments")
		}
	}
	return nil
}

func validateGlobPattern(raw string) error {
	if strings.TrimSpace(raw) == "" || strings.ContainsRune(raw, '\x00') {
		return errors.New("must be a non-empty glob pattern")
	}
	normalized := normalizeGlob(raw)
	for _, seg := range strings.Split(normalized, "/") {
		if seg == "**" {
			continue
		}
		if _, err := path.Match(seg, ""); err != nil {
			return errors.New("must be a valid glob pattern")
		}
	}
	return nil
}
