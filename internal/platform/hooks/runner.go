package hooks

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sandbox"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/trigger"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	DecisionAllow           = "allow"
	DecisionDeny            = "deny"
	DecisionRequireApproval = "require_approval"
	DecisionBlock           = "block"

	StatusOK    = "ok"
	StatusWarn  = "warn"
	StatusError = "error"

	defaultRunnerPath    = "/usr/bin:/bin"
	maxShebangBytes      = 256
	runnerMemoryBytes    = 128 << 20
	runnerMaxProcesses   = 16
	runnerFileBytes      = 4 << 20
	runnerMaxOpenFiles   = 128
	runnerRunDirBytes    = 8 << 20
	stagedScriptSubName  = "script"
	maxScriptFileBytes   = 256 * 1024
	maxStdinBytes        = 256 * 1024
	maxStdoutBytes       = 32 * 1024
	maxDiagnosticsBytes  = 4096
	maxDiagnosticEntries = 25
	maxReasonBytes       = 512
	maxFeedbackBytes     = 4096
)

type Diagnostic struct {
	Path     string `json:"path,omitempty"`
	Line     int    `json:"line,omitempty"`
	Severity string `json:"severity,omitempty"`
	Message  string `json:"message"`
}

type HookDiagnosticBundle struct {
	HookID      string       `json:"hook_id"`
	Status      string       `json:"status"`
	Summary     string       `json:"summary,omitempty"`
	Diagnostics []Diagnostic `json:"diagnostics,omitempty"`
	Truncated   bool         `json:"truncated,omitempty"`
}

type EvaluationRecord struct {
	HookID          string `json:"hook_id"`
	Event           string `json:"event"`
	Mode            string `json:"mode"`
	ToolName        string `json:"tool_name,omitempty"`
	Decision        string `json:"decision,omitempty"`
	Status          string `json:"status,omitempty"`
	Reason          string `json:"reason,omitempty"`
	ErrorCode       string `json:"error_code,omitempty"`
	FailurePolicy   string `json:"failure_policy,omitempty"`
	DurationMS      int64  `json:"duration_ms"`
	DiagnosticCount int    `json:"diagnostic_count,omitempty"`
	Exhausted       bool   `json:"exhausted,omitempty"`
}

type PreToolInput struct {
	SessionID     string         `json:"session_id,omitempty"`
	TurnID        string         `json:"turn_id,omitempty"`
	AgentID       string         `json:"agent_id,omitempty"`
	Origin        string         `json:"origin,omitempty"`
	ToolName      string         `json:"tool_name"`
	CallID        string         `json:"call_id,omitempty"`
	Arguments     map[string]any `json:"arguments,omitempty"`
	IsMutating    bool           `json:"is_mutating,omitempty"`
	WorkspaceRoot string         `json:"-"`
}

type PreToolDecision struct {
	Decision    string       `json:"decision"`
	HookID      string       `json:"hook_id,omitempty"`
	Reason      string       `json:"reason,omitempty"`
	Diagnostics []Diagnostic `json:"diagnostics,omitempty"`
}

type PostToolInput struct {
	SessionID     string         `json:"session_id,omitempty"`
	TurnID        string         `json:"turn_id,omitempty"`
	AgentID       string         `json:"agent_id,omitempty"`
	Origin        string         `json:"origin,omitempty"`
	ToolName      string         `json:"tool_name"`
	CallID        string         `json:"call_id,omitempty"`
	Arguments     map[string]any `json:"arguments,omitempty"`
	Result        map[string]any `json:"result,omitempty"`
	IsMutating    bool           `json:"is_mutating,omitempty"`
	WorkspaceRoot string         `json:"-"`
}

type PostToolDecision struct {
	Bundles []HookDiagnosticBundle `json:"bundles,omitempty"`
}

type StopInput struct {
	SessionID     string   `json:"session_id,omitempty"`
	TurnID        string   `json:"turn_id,omitempty"`
	AgentID       string   `json:"agent_id,omitempty"`
	Origin        string   `json:"origin,omitempty"`
	Attempt       int      `json:"attempt"`
	MaxRetries    int      `json:"max_retries"`
	Mutated       bool     `json:"mutated"`
	MutatedTools  []string `json:"mutated_tools,omitempty"`
	ChangedPaths  []string `json:"changed_paths,omitempty"`
	FinalText     string   `json:"final_text,omitempty"`
	WorkspaceRoot string   `json:"-"`
}

type StopDecision struct {
	Decision    string       `json:"decision"`
	HookID      string       `json:"hook_id,omitempty"`
	Reason      string       `json:"reason,omitempty"`
	Feedback    string       `json:"feedback,omitempty"`
	Diagnostics []Diagnostic `json:"diagnostics,omitempty"`
}

type RuleSummary struct {
	ID            string   `json:"id"`
	Event         string   `json:"event"`
	Mode          string   `json:"mode"`
	FailurePolicy string   `json:"failure_policy"`
	Timeout       string   `json:"timeout"`
	Tools         []string `json:"tools,omitempty"`
	PathGlobs     []string `json:"path_globs,omitempty"`
	SHA256Prefix  string   `json:"sha256_prefix,omitempty"`
}

type DryRunResult struct {
	ID          string       `json:"id"`
	Matched     bool         `json:"matched"`
	Decision    string       `json:"decision,omitempty"`
	Status      string       `json:"status,omitempty"`
	Reason      string       `json:"reason,omitempty"`
	Summary     string       `json:"summary,omitempty"`
	Feedback    string       `json:"feedback,omitempty"`
	DurationMS  int64        `json:"duration_ms"`
	ErrorCode   string       `json:"error_code,omitempty"`
	Diagnostics []Diagnostic `json:"diagnostics,omitempty"`
}

type Evaluator interface {
	MaxStopRetries() int
	HasMatchingPreTool(input *PreToolInput) bool
	HasMatchingPostTool(input *PostToolInput) bool
	HasMatchingStop(input *StopInput) bool
	EvaluatePreTool(ctx context.Context, input *PreToolInput) (PreToolDecision, []EvaluationRecord, error)
	EvaluatePostTool(ctx context.Context, input *PostToolInput) (PostToolDecision, []EvaluationRecord, error)
	EvaluateStop(ctx context.Context, input *StopInput) (StopDecision, []EvaluationRecord, error)
}

type EngineConfig struct {
	Config        Config
	Scripts       trigger.ScriptSource
	WorkspaceRoot string
	Vault         *secret.Vault
	Path          string
	Now           func() time.Time
	runCmd        func(context.Context, *sandbox.Spec, string, ...string) (sandbox.Result, error)
}

type compiledRule struct {
	rule        Rule
	argPatterns []*regexp.Regexp
}

type Engine struct {
	cfg           Config
	rules         []compiledRule
	scripts       trigger.ScriptSource
	workspaceRoot string
	stagingRoot   string
	path          string
	vault         *secret.Vault
	now           func() time.Time
	runCmd        func(context.Context, *sandbox.Spec, string, ...string) (sandbox.Result, error)
}

func NewEngine(cfg *EngineConfig) (*Engine, error) {
	if cfg == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "hooks engine config must not be nil")
	}
	if err := cfg.Config.Validate(); err != nil {
		return nil, fault.Wrap(ErrorCodeInvalidConfig, "invalid hooks config", err)
	}
	compiled := make([]compiledRule, 0, len(cfg.Config.Rules))
	for i := range cfg.Config.Rules {
		r := cfg.Config.Rules[i]
		var patterns []*regexp.Regexp
		if r.Mode == ModeBuiltinGuard && r.Guard != nil {
			patterns = make([]*regexp.Regexp, 0, len(r.Guard.DenyArgPatterns))
			for _, pat := range r.Guard.DenyArgPatterns {
				re, err := regexp.Compile(pat)
				if err != nil {
					return nil, fault.Wrap(ErrorCodeInvalidConfig, "compile guard pattern", err)
				}
				patterns = append(patterns, re)
			}
		}
		compiled = append(compiled, compiledRule{rule: r, argPatterns: patterns})
	}

	stagingRoot := strings.TrimSpace(cfg.Config.StagingRoot)
	if stagingRoot == "" {
		stagingRoot = filepath.Join(os.TempDir(), "aura-hook-runs")
	}
	if abs, err := filepath.Abs(stagingRoot); err == nil {
		stagingRoot = filepath.Clean(abs)
	} else {
		stagingRoot = filepath.Clean(stagingRoot)
	}

	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	runCmd := cfg.runCmd
	if runCmd == nil {
		runCmd = sandbox.Run
	}
	return &Engine{
		cfg:           cfg.Config,
		rules:         compiled,
		scripts:       cfg.Scripts,
		workspaceRoot: strings.TrimSpace(cfg.WorkspaceRoot),
		stagingRoot:   stagingRoot,
		path:          sanitizePath(cfg.Path),
		vault:         cfg.Vault,
		now:           now,
		runCmd:        runCmd,
	}, nil
}

func (e *Engine) MaxStopRetries() int {
	if e == nil || !e.cfg.Enabled {
		return 0
	}
	return min(max(e.cfg.MaxStopRetries, 0), MaxAllowedStopRetries)
}

func (e *Engine) Enabled() bool {
	return e != nil && e.cfg.Enabled
}

func (e *Engine) ListRules() []RuleSummary {
	if e == nil {
		return nil
	}
	out := make([]RuleSummary, 0, len(e.rules))
	for i := range e.rules {
		r := &e.rules[i].rule
		summary := RuleSummary{
			ID:            r.ID,
			Event:         string(r.Event),
			Mode:          string(r.Mode),
			FailurePolicy: string(r.EffectiveFailurePolicy()),
			Timeout:       r.EffectiveTimeout(time.Duration(e.cfg.DefaultTimeout)).String(),
			Tools:         slices.Clone(r.Match.Tools),
			PathGlobs:     slices.Clone(r.Match.PathGlobs),
		}
		if r.Script != nil && len(r.Script.SHA256) >= 12 {
			summary.SHA256Prefix = r.Script.SHA256[:12]
		}
		out = append(out, summary)
	}
	return out
}

func (e *Engine) HasMatchingPreTool(input *PreToolInput) bool {
	if e == nil || !e.cfg.Enabled || input == nil {
		return false
	}
	paths := ExtractArgumentPaths(input.Arguments)
	for i := range e.rules {
		r := &e.rules[i].rule
		if r.Event != EventPreToolUse {
			continue
		}
		if ruleMatchesTool(r, input.ToolName, paths, input.AgentID, input.Origin, input.IsMutating) {
			return true
		}
	}
	return false
}

func (e *Engine) HasMatchingPostTool(input *PostToolInput) bool {
	if e == nil || !e.cfg.Enabled || input == nil {
		return false
	}
	paths := ExtractArgumentPaths(input.Arguments)
	for i := range e.rules {
		r := &e.rules[i].rule
		if r.Event != EventPostToolUse {
			continue
		}
		if ruleMatchesTool(r, input.ToolName, paths, input.AgentID, input.Origin, input.IsMutating) {
			return true
		}
	}
	return false
}

func (e *Engine) HasMatchingStop(input *StopInput) bool {
	if e == nil || !e.cfg.Enabled || input == nil {
		return false
	}
	for i := range e.rules {
		r := &e.rules[i].rule
		if r.Event != EventStop {
			continue
		}
		if ruleMatchesStop(r, input) {
			return true
		}
	}
	return false
}

func (e *Engine) EvaluatePreTool(ctx context.Context, input *PreToolInput) (PreToolDecision, []EvaluationRecord, error) {
	if e == nil || !e.cfg.Enabled {
		return PreToolDecision{Decision: DecisionAllow}, nil, nil
	}
	if input == nil {
		return PreToolDecision{}, nil, fault.New(ErrorCodeInvalidArgument, "pre-tool input must not be nil")
	}
	paths := ExtractArgumentPaths(input.Arguments)
	var records []EvaluationRecord
	finalDecision := PreToolDecision{Decision: DecisionAllow}

	for i := range e.rules {
		cr := &e.rules[i]
		if cr.rule.Event != EventPreToolUse {
			continue
		}
		if !ruleMatchesTool(&cr.rule, input.ToolName, paths, input.AgentID, input.Origin, input.IsMutating) {
			continue
		}
		dec, rec := e.evalOnePreTool(ctx, cr, input, paths)
		records = append(records, rec)
		if dec.Decision == DecisionDeny {
			return dec, records, nil
		}
		if dec.Decision == DecisionRequireApproval && finalDecision.Decision == DecisionAllow {
			finalDecision = dec
		}
	}
	return finalDecision, records, nil
}

func (e *Engine) EvaluatePostTool(ctx context.Context, input *PostToolInput) (PostToolDecision, []EvaluationRecord, error) {
	if e == nil || !e.cfg.Enabled {
		return PostToolDecision{}, nil, nil
	}
	if input == nil {
		return PostToolDecision{}, nil, fault.New(ErrorCodeInvalidArgument, "post-tool input must not be nil")
	}
	paths := ExtractArgumentPaths(input.Arguments)
	var records []EvaluationRecord
	var bundles []HookDiagnosticBundle

	for i := range e.rules {
		cr := &e.rules[i]
		if cr.rule.Event != EventPostToolUse {
			continue
		}
		if !ruleMatchesTool(&cr.rule, input.ToolName, paths, input.AgentID, input.Origin, input.IsMutating) {
			continue
		}
		bundle, rec, err := e.evalOnePostTool(ctx, cr, input)
		records = append(records, rec)
		if err != nil {
			return PostToolDecision{Bundles: bundles}, records, err
		}
		if bundle != nil {
			bundles = append(bundles, *bundle)
		}
	}
	return PostToolDecision{Bundles: bundles}, records, nil
}

func (e *Engine) EvaluateStop(ctx context.Context, input *StopInput) (StopDecision, []EvaluationRecord, error) {
	if e == nil || !e.cfg.Enabled {
		return StopDecision{Decision: DecisionAllow}, nil, nil
	}
	if input == nil {
		return StopDecision{}, nil, fault.New(ErrorCodeInvalidArgument, "stop input must not be nil")
	}
	var records []EvaluationRecord
	for i := range e.rules {
		cr := &e.rules[i]
		if cr.rule.Event != EventStop {
			continue
		}
		if !ruleMatchesStop(&cr.rule, input) {
			continue
		}
		dec, rec := e.evalOneStop(ctx, cr, input)
		records = append(records, rec)
		if dec.Decision == DecisionBlock {
			return dec, records, nil
		}
	}
	return StopDecision{Decision: DecisionAllow}, records, nil
}

func (e *Engine) DryRunRule(ctx context.Context, ruleID, toolName string, rawArgs json.RawMessage) (DryRunResult, error) {
	if e == nil {
		return DryRunResult{}, fault.New(ErrorCodeInvalidArgument, "hooks engine must not be nil")
	}
	var target *compiledRule
	for i := range e.rules {
		if e.rules[i].rule.ID == ruleID {
			target = &e.rules[i]
			break
		}
	}
	if target == nil {
		return DryRunResult{}, fault.New(ErrorCodeNotFound, "hook rule not found")
	}

	var args map[string]any
	if trimmed := bytes.TrimSpace(rawArgs); len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
		if err := json.Unmarshal(trimmed, &args); err != nil {
			return DryRunResult{}, fault.Wrap(ErrorCodeInvalidArgument, "invalid arguments_json", err)
		}
	}
	paths := ExtractArgumentPaths(args)

	switch target.rule.Event {
	case EventPreToolUse:
		in := &PreToolInput{
			ToolName:      toolName,
			Arguments:     args,
			IsMutating:    true,
			WorkspaceRoot: e.workspaceRoot,
		}
		if !ruleMatchesTool(&target.rule, toolName, paths, "", "", true) {
			return DryRunResult{ID: ruleID, Matched: false, Decision: DecisionAllow}, nil
		}
		dec, rec := e.evalOnePreTool(ctx, target, in, paths)
		return DryRunResult{
			ID:          ruleID,
			Matched:     true,
			Decision:    dec.Decision,
			Reason:      dec.Reason,
			DurationMS:  rec.DurationMS,
			ErrorCode:   rec.ErrorCode,
			Diagnostics: dec.Diagnostics,
		}, nil

	case EventPostToolUse:
		in := &PostToolInput{
			ToolName:      toolName,
			Arguments:     args,
			Result:        map[string]any{},
			IsMutating:    true,
			WorkspaceRoot: e.workspaceRoot,
		}
		if !ruleMatchesTool(&target.rule, toolName, paths, "", "", true) {
			return DryRunResult{ID: ruleID, Matched: false, Status: StatusOK}, nil
		}
		bundle, rec, _ := e.evalOnePostTool(ctx, target, in)
		res := DryRunResult{
			ID:         ruleID,
			Matched:    true,
			Status:     rec.Status,
			DurationMS: rec.DurationMS,
			ErrorCode:  rec.ErrorCode,
		}
		if bundle != nil {
			res.Summary = bundle.Summary
			res.Diagnostics = bundle.Diagnostics
		}
		return res, nil

	case EventStop:
		in := &StopInput{
			Attempt:       1,
			MaxRetries:    e.MaxStopRetries(),
			Mutated:       true,
			MutatedTools:  nonEmptySlice(toolName),
			ChangedPaths:  paths,
			WorkspaceRoot: e.workspaceRoot,
		}
		if !ruleMatchesStop(&target.rule, in) {
			return DryRunResult{ID: ruleID, Matched: false, Decision: DecisionAllow}, nil
		}
		dec, rec := e.evalOneStop(ctx, target, in)
		return DryRunResult{
			ID:          ruleID,
			Matched:     true,
			Decision:    dec.Decision,
			Reason:      dec.Reason,
			Feedback:    dec.Feedback,
			DurationMS:  rec.DurationMS,
			ErrorCode:   rec.ErrorCode,
			Diagnostics: dec.Diagnostics,
		}, nil

	default:
		return DryRunResult{}, fault.New(ErrorCodeInvalidConfig, "unsupported hook event")
	}
}

func nonEmptySlice(v string) []string {
	if strings.TrimSpace(v) == "" {
		return nil
	}
	return []string{v}
}

func (e *Engine) evalOnePreTool(ctx context.Context, cr *compiledRule, input *PreToolInput, paths []string) (PreToolDecision, EvaluationRecord) {
	started := e.now()
	elapsed := func() int64 {
		return max(e.now().Sub(started).Milliseconds(), 0)
	}
	rule := &cr.rule
	policy := rule.EffectiveFailurePolicy()

	if rule.Mode == ModeBuiltinGuard {
		triggered := evalBuiltinGuard(cr, input.Arguments, paths)
		if !triggered {
			return PreToolDecision{Decision: DecisionAllow}, EvaluationRecord{
				HookID:        rule.ID,
				Event:         string(rule.Event),
				Mode:          string(rule.Mode),
				ToolName:      input.ToolName,
				Decision:      DecisionAllow,
				FailurePolicy: string(policy),
				DurationMS:    elapsed(),
			}
		}
		reason := e.sanitizeText(rule.Guard.Reason, maxReasonBytes)
		return PreToolDecision{
				Decision: rule.Guard.Action,
				HookID:   rule.ID,
				Reason:   reason,
			}, EvaluationRecord{
				HookID:        rule.ID,
				Event:         string(rule.Event),
				Mode:          string(rule.Mode),
				ToolName:      input.ToolName,
				Decision:      rule.Guard.Action,
				Reason:        reason,
				FailurePolicy: string(policy),
				DurationMS:    elapsed(),
			}
	}

	payload := struct {
		Event string        `json:"event"`
		Input *PreToolInput `json:"input"`
	}{
		Event: string(EventPreToolUse),
		Input: input,
	}
	stdout, errCode := e.execScript(ctx, rule, payload, input.WorkspaceRoot)
	if errCode != "" {
		return e.handlePreToolFailure(rule, input.ToolName, policy, errCode, elapsed())
	}

	var resp struct {
		Decision    string       `json:"decision"`
		Reason      string       `json:"reason,omitempty"`
		Diagnostics []Diagnostic `json:"diagnostics,omitempty"`
	}
	if err := decodeStrictJSON(stdout, &resp); err != nil {
		return e.handlePreToolFailure(rule, input.ToolName, policy, "invalid_output", elapsed())
	}
	switch resp.Decision {
	case DecisionAllow, DecisionDeny, DecisionRequireApproval:
	default:
		return e.handlePreToolFailure(rule, input.ToolName, policy, "invalid_output", elapsed())
	}

	reason := e.sanitizeText(resp.Reason, maxReasonBytes)
	diags, _ := e.sanitizeDiagnostics(resp.Diagnostics)
	return PreToolDecision{
			Decision:    resp.Decision,
			HookID:      rule.ID,
			Reason:      reason,
			Diagnostics: diags,
		}, EvaluationRecord{
			HookID:          rule.ID,
			Event:           string(rule.Event),
			Mode:            string(rule.Mode),
			ToolName:        input.ToolName,
			Decision:        resp.Decision,
			Reason:          reason,
			FailurePolicy:   string(policy),
			DurationMS:      elapsed(),
			DiagnosticCount: len(diags),
		}
}

func (e *Engine) handlePreToolFailure(rule *Rule, toolName string, policy FailurePolicy, errCode string, durationMS int64) (PreToolDecision, EvaluationRecord) {
	if policy == FailureOpen {
		return PreToolDecision{Decision: DecisionAllow}, EvaluationRecord{
			HookID:        rule.ID,
			Event:         string(rule.Event),
			Mode:          string(rule.Mode),
			ToolName:      toolName,
			Decision:      DecisionAllow,
			ErrorCode:     errCode,
			FailurePolicy: string(policy),
			DurationMS:    durationMS,
		}
	}
	reason := "hook failed closed: " + errCode
	return PreToolDecision{
			Decision: DecisionDeny,
			HookID:   rule.ID,
			Reason:   reason,
		}, EvaluationRecord{
			HookID:        rule.ID,
			Event:         string(rule.Event),
			Mode:          string(rule.Mode),
			ToolName:      toolName,
			Decision:      DecisionDeny,
			Reason:        reason,
			ErrorCode:     errCode,
			FailurePolicy: string(policy),
			DurationMS:    durationMS,
		}
}

func (e *Engine) evalOnePostTool(ctx context.Context, cr *compiledRule, input *PostToolInput) (*HookDiagnosticBundle, EvaluationRecord, error) {
	started := e.now()
	elapsed := func() int64 {
		return max(e.now().Sub(started).Milliseconds(), 0)
	}
	rule := &cr.rule
	policy := rule.EffectiveFailurePolicy()

	payload := struct {
		Event string         `json:"event"`
		Input *PostToolInput `json:"input"`
	}{
		Event: string(EventPostToolUse),
		Input: input,
	}
	stdout, errCode := e.execScript(ctx, rule, payload, input.WorkspaceRoot)
	if errCode != "" {
		rec := EvaluationRecord{
			HookID:        rule.ID,
			Event:         string(rule.Event),
			Mode:          string(rule.Mode),
			ToolName:      input.ToolName,
			Status:        StatusError,
			ErrorCode:     errCode,
			FailurePolicy: string(policy),
			DurationMS:    elapsed(),
		}
		if policy == FailureClosed {
			return nil, rec, fault.New(ErrorCodeHookFailedClosed, "post-tool hook failed closed: "+errCode)
		}
		return nil, rec, nil
	}

	var resp struct {
		Status      string       `json:"status"`
		Summary     string       `json:"summary,omitempty"`
		Diagnostics []Diagnostic `json:"diagnostics,omitempty"`
	}
	if err := decodeStrictJSON(stdout, &resp); err != nil {
		rec := EvaluationRecord{
			HookID:        rule.ID,
			Event:         string(rule.Event),
			Mode:          string(rule.Mode),
			ToolName:      input.ToolName,
			Status:        StatusError,
			ErrorCode:     "invalid_output",
			FailurePolicy: string(policy),
			DurationMS:    elapsed(),
		}
		if policy == FailureClosed {
			return nil, rec, fault.New(ErrorCodeHookFailedClosed, "post-tool hook returned invalid output")
		}
		return nil, rec, nil
	}
	switch resp.Status {
	case StatusOK, StatusWarn, StatusError:
	default:
		rec := EvaluationRecord{
			HookID:        rule.ID,
			Event:         string(rule.Event),
			Mode:          string(rule.Mode),
			ToolName:      input.ToolName,
			Status:        StatusError,
			ErrorCode:     "invalid_output",
			FailurePolicy: string(policy),
			DurationMS:    elapsed(),
		}
		if policy == FailureClosed {
			return nil, rec, fault.New(ErrorCodeHookFailedClosed, "post-tool hook returned invalid status")
		}
		return nil, rec, nil
	}

	summary := e.sanitizeText(resp.Summary, maxReasonBytes)
	diags, truncated := e.sanitizeDiagnostics(resp.Diagnostics)
	rec := EvaluationRecord{
		HookID:          rule.ID,
		Event:           string(rule.Event),
		Mode:            string(rule.Mode),
		ToolName:        input.ToolName,
		Status:          resp.Status,
		FailurePolicy:   string(policy),
		DurationMS:      elapsed(),
		DiagnosticCount: len(diags),
	}
	if summary == "" && len(diags) == 0 {
		return nil, rec, nil
	}
	return &HookDiagnosticBundle{
		HookID:      rule.ID,
		Status:      resp.Status,
		Summary:     summary,
		Diagnostics: diags,
		Truncated:   truncated,
	}, rec, nil
}

func (e *Engine) evalOneStop(ctx context.Context, cr *compiledRule, input *StopInput) (StopDecision, EvaluationRecord) {
	started := e.now()
	elapsed := func() int64 {
		return max(e.now().Sub(started).Milliseconds(), 0)
	}
	rule := &cr.rule
	policy := rule.EffectiveFailurePolicy()

	payload := struct {
		Event string     `json:"event"`
		Input *StopInput `json:"input"`
	}{
		Event: string(EventStop),
		Input: input,
	}
	stdout, errCode := e.execScript(ctx, rule, payload, input.WorkspaceRoot)
	if errCode != "" {
		return e.handleStopFailure(rule, policy, errCode, elapsed())
	}

	var resp struct {
		Decision    string       `json:"decision"`
		Reason      string       `json:"reason,omitempty"`
		Feedback    string       `json:"feedback,omitempty"`
		Diagnostics []Diagnostic `json:"diagnostics,omitempty"`
	}
	if err := decodeStrictJSON(stdout, &resp); err != nil {
		return e.handleStopFailure(rule, policy, "invalid_output", elapsed())
	}
	switch resp.Decision {
	case DecisionAllow, DecisionBlock:
	default:
		return e.handleStopFailure(rule, policy, "invalid_output", elapsed())
	}

	reason := e.sanitizeText(resp.Reason, maxReasonBytes)
	feedback := e.sanitizeText(resp.Feedback, maxFeedbackBytes)
	diags, _ := e.sanitizeDiagnostics(resp.Diagnostics)
	return StopDecision{
			Decision:    resp.Decision,
			HookID:      rule.ID,
			Reason:      reason,
			Feedback:    feedback,
			Diagnostics: diags,
		}, EvaluationRecord{
			HookID:          rule.ID,
			Event:           string(rule.Event),
			Mode:            string(rule.Mode),
			Decision:        resp.Decision,
			Reason:          reason,
			FailurePolicy:   string(policy),
			DurationMS:      elapsed(),
			DiagnosticCount: len(diags),
		}
}

func (e *Engine) handleStopFailure(rule *Rule, policy FailurePolicy, errCode string, durationMS int64) (StopDecision, EvaluationRecord) {
	if policy == FailureOpen {
		return StopDecision{Decision: DecisionAllow}, EvaluationRecord{
			HookID:        rule.ID,
			Event:         string(rule.Event),
			Mode:          string(rule.Mode),
			Decision:      DecisionAllow,
			ErrorCode:     errCode,
			FailurePolicy: string(policy),
			DurationMS:    durationMS,
		}
	}
	reason := "stop verifier failed closed: " + errCode
	return StopDecision{
			Decision: DecisionBlock,
			HookID:   rule.ID,
			Reason:   reason,
			Feedback: reason,
		}, EvaluationRecord{
			HookID:        rule.ID,
			Event:         string(rule.Event),
			Mode:          string(rule.Mode),
			Decision:      DecisionBlock,
			Reason:        reason,
			ErrorCode:     errCode,
			FailurePolicy: string(policy),
			DurationMS:    durationMS,
		}
}

func evalBuiltinGuard(cr *compiledRule, args map[string]any, paths []string) bool {
	guard := cr.rule.Guard
	if guard == nil {
		return false
	}
	hasPathRule := len(guard.DenyPathGlobs) > 0
	hasArgRule := len(cr.argPatterns) > 0
	if !hasPathRule && !hasArgRule {
		return true
	}
	if hasPathRule && matchAnyGlob(guard.DenyPathGlobs, paths) {
		return true
	}
	if hasArgRule {
		raw, err := json.Marshal(args)
		if err == nil {
			for _, re := range cr.argPatterns {
				if re.Match(raw) {
					return true
				}
			}
		}
	}
	return false
}

func (e *Engine) execScript(ctx context.Context, rule *Rule, payload any, workspaceRoot string) ([]byte, string) {
	if rule == nil || rule.Script == nil {
		return nil, "invalid_spec"
	}
	rawStdin, err := json.Marshal(payload)
	if err != nil {
		return nil, "invalid_input"
	}
	redactedStdin := []byte(secret.RedactSensitive(string(rawStdin), e.vault))
	if len(redactedStdin) > maxStdinBytes {
		return nil, "input_too_large"
	}

	content, errCode := e.resolveScriptBytes(ctx, rule.Script)
	if errCode != "" {
		return nil, errCode
	}

	interpreter := classifyInterpreter(rule.Script.Path, content)
	if interpreter == "unsupported" {
		return nil, "unsupported_interpreter"
	}

	stagingRoot, err := filepath.Abs(e.stagingRoot)
	if err != nil {
		return nil, "staging_failed"
	}
	if err := os.MkdirAll(stagingRoot, 0o700); err != nil {
		return nil, "staging_failed"
	}
	runDir, err := os.MkdirTemp(stagingRoot, "hook-*")
	if err != nil {
		return nil, "staging_failed"
	}
	roDir := filepath.Join(runDir, "ro")
	scratchDir := filepath.Join(runDir, "scratch")
	chmodRO := func(mode os.FileMode) error {
		root, openErr := os.OpenRoot(runDir)
		if openErr != nil {
			return openErr
		}
		defer func() { _ = root.Close() }()
		f, openErr := root.Open("ro")
		if openErr != nil {
			return openErr
		}
		defer func() { _ = f.Close() }()
		return f.Chmod(mode)
	}
	defer func() {
		_ = chmodRO(0o700)
		_ = os.RemoveAll(runDir)
	}()
	if err := os.Mkdir(roDir, 0o700); err != nil {
		return nil, "staging_failed"
	}
	if err := os.Mkdir(scratchDir, 0o700); err != nil {
		return nil, "staging_failed"
	}
	stagedPath := filepath.Join(roDir, stagedScriptSubName+path.Ext(rule.Script.Path))
	if err := os.WriteFile(stagedPath, content, 0o400); err != nil {
		return nil, "staging_failed"
	}
	if err := chmodRO(0o500); err != nil {
		return nil, "staging_failed"
	}

	cmd, argv := buildInterpreterCommand(interpreter, stagedPath)
	timeout := rule.EffectiveTimeout(time.Duration(e.cfg.DefaultTimeout))
	if deadline, ok := ctx.Deadline(); ok {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return nil, "timeout"
		}
		if remaining < timeout {
			timeout = remaining
		}
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	readOnly := make([]string, 0, 8)
	readOnly = append(readOnly, roDir)
	readOnly = append(readOnly, existingRuntimeRoots()...)

	workingDir := scratchDir
	if rule.WorkspaceReadOnly {
		effectiveWS := strings.TrimSpace(workspaceRoot)
		if effectiveWS == "" {
			effectiveWS = e.workspaceRoot
		}
		if effectiveWS != "" {
			canonicalWS := canonicalizeDir(effectiveWS)
			readOnly = append(readOnly, canonicalWS)
			workingDir = canonicalWS
		}
	}

	sbSpec := &sandbox.Spec{
		Profile:        sandbox.ProfileInterpreter,
		WorkingDir:     workingDir,
		ReadOnlyPaths:  readOnly,
		ReadWritePaths: nil,
		AllowNetwork:   false,
		AllowEnv: []string{
			"PATH=" + e.path,
			"HOME=" + scratchDir,
			"TMPDIR=" + scratchDir,
		},
		Stdin: redactedStdin,
		Limits: sandbox.Limits{
			Timeout:         timeout,
			CPUTime:         max(time.Second, timeout),
			MemoryBytes:     runnerMemoryBytes,
			MaxProcesses:    runnerMaxProcesses,
			NoProcessRlimit: true,
			FileBytes:       runnerFileBytes,
			MaxOpenFiles:    runnerMaxOpenFiles,
			MaxOutputBytes:  maxStdoutBytes,
			RunDirBytes:     runnerRunDirBytes,
			MaxCoreSize:     0,
		},
	}

	sbResult, err := e.runCmd(runCtx, sbSpec, cmd, argv...)
	if err != nil {
		if fault.HasCode(err, sandbox.ErrorCodeSandboxUnavailable) {
			return nil, "sandbox_unavailable"
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, "timeout"
		}
		return nil, "sandbox_failed"
	}
	if code := classifySandboxFailure(&sbResult); code != "" {
		return nil, code
	}
	if sbResult.StdoutTruncated || len(sbResult.Stdout) > maxStdoutBytes {
		return nil, "output_too_large"
	}
	return []byte(sbResult.Stdout), ""
}

func (e *Engine) resolveScriptBytes(ctx context.Context, spec *ScriptSpec) ([]byte, string) {
	if strings.TrimSpace(spec.SkillID) != "" {
		if e.scripts == nil {
			return nil, "skill_unavailable"
		}
		content, actualSHA256, err := e.scripts.ResolveAndVerify(ctx, spec.SkillID, spec.Path, spec.SHA256)
		if err != nil {
			if fault.HasCode(err, trigger.ErrorCodeDigestMismatch) {
				return nil, "digest_mismatch"
			}
			return nil, "skill_unavailable"
		}
		sum := sha256.Sum256(content)
		computed := hex.EncodeToString(sum[:])
		if computed != spec.SHA256 || (actualSHA256 != "" && actualSHA256 != spec.SHA256) {
			return nil, "digest_mismatch"
		}
		return content, ""
	}

	if err := validateHostScriptPath(spec.Path); err != nil {
		return nil, "invalid_spec"
	}
	root, err := os.OpenRoot(filepath.Dir(spec.Path))
	if err != nil {
		return nil, "script_unavailable"
	}
	defer func() { _ = root.Close() }()
	f, err := root.Open(filepath.Base(spec.Path))
	if err != nil {
		return nil, "script_unavailable"
	}
	defer func() { _ = f.Close() }()
	content, err := io.ReadAll(io.LimitReader(f, maxScriptFileBytes+1))
	if err != nil {
		return nil, "script_unavailable"
	}
	if len(content) > maxScriptFileBytes {
		return nil, "script_too_large"
	}
	sum := sha256.Sum256(content)
	if hex.EncodeToString(sum[:]) != spec.SHA256 {
		return nil, "digest_mismatch"
	}
	return content, ""
}

func decodeStrictJSON(raw []byte, dst any) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return errors.New("expected JSON object")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("unexpected trailing JSON token")
	}
	return nil
}

func (e *Engine) sanitizeText(raw string, maxBytes int) string {
	clean := turn.NeutralizeUntrustedMarkers(secret.RedactSensitive(strings.TrimSpace(raw), e.vault))
	capped, _ := capUTF8(clean, maxBytes)
	return capped
}

func (e *Engine) sanitizeDiagnostics(raw []Diagnostic) ([]Diagnostic, bool) {
	if len(raw) == 0 {
		return nil, false
	}
	truncated := false
	limit := len(raw)
	if limit > maxDiagnosticEntries {
		limit = maxDiagnosticEntries
		truncated = true
	}
	out := make([]Diagnostic, 0, limit)
	usedBytes := 0
	for i := range limit {
		d := raw[i]
		sev := strings.TrimSpace(d.Severity)
		if sev != "" && sev != "error" && sev != "warn" && sev != "info" {
			sev = "info"
		}
		cleanPath := e.sanitizeText(d.Path, 256)
		cleanMsg := e.sanitizeText(d.Message, maxDiagnosticsBytes)
		if cleanMsg == "" {
			continue
		}
		entryBytes := len(cleanPath) + len(cleanMsg) + len(sev)
		if usedBytes+entryBytes > maxDiagnosticsBytes {
			remaining := maxDiagnosticsBytes - usedBytes - len(cleanPath) - len(sev)
			if remaining <= 0 {
				truncated = true
				break
			}
			cleanMsg, _ = capUTF8(cleanMsg, remaining)
			truncated = true
			out = append(out, Diagnostic{
				Path:     cleanPath,
				Line:     max(d.Line, 0),
				Severity: sev,
				Message:  cleanMsg,
			})
			break
		}
		usedBytes += entryBytes
		out = append(out, Diagnostic{
			Path:     cleanPath,
			Line:     max(d.Line, 0),
			Severity: sev,
			Message:  cleanMsg,
		})
	}
	return out, truncated
}

func capUTF8(s string, maxBytes int) (string, bool) {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s, false
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return strings.ToValidUTF8(s[:cut], ""), true
}

func canonicalizeDir(raw string) string {
	cleaned := filepath.Clean(raw)
	if abs, err := filepath.Abs(cleaned); err == nil {
		cleaned = abs
	}
	if resolved, err := filepath.EvalSymlinks(cleaned); err == nil {
		return resolved
	}
	return cleaned
}

func classifySandboxFailure(r *sandbox.Result) string {
	switch {
	case r.TimedOut:
		return "timeout"
	case r.OOMKilled:
		return "oom_killed"
	case r.PidsLimited:
		return "pids_limited"
	case r.DiskLimited:
		return "disk_limited"
	case r.FileLimited:
		return "file_limited"
	case r.Terminated || r.Signal > 0:
		return "terminated"
	case r.ExitCode != 0:
		return "exit_nonzero"
	default:
		return ""
	}
}

func sanitizePath(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.ContainsAny(trimmed, "\r\n\x00") {
		return defaultRunnerPath
	}
	return trimmed
}

func existingRuntimeRoots() []string {
	candidates := []string{"/usr", "/bin", "/lib", "/lib64", "/sbin"}
	out := make([]string, 0, len(candidates))
	for _, root := range candidates {
		if _, err := os.Stat(root); err == nil {
			out = append(out, root)
		}
	}
	return out
}

func classifyInterpreter(relPath string, content []byte) string {
	if !utf8.Valid(content) {
		return "unsupported"
	}
	if len(content) >= 2 && content[0] == '#' && content[1] == '!' {
		firstLine := string(content)
		if idx := strings.IndexByte(firstLine, '\n'); idx >= 0 {
			firstLine = firstLine[:idx]
		}
		firstLine = strings.TrimRight(firstLine, "\r")
		if len(firstLine) > maxShebangBytes {
			return "unsupported"
		}
		for i := range len(firstLine) {
			if firstLine[i] < 0x20 || firstLine[i] > 0x7e {
				return "unsupported"
			}
		}
		switch firstLine {
		case "#!/bin/sh", "#!/usr/bin/env sh":
			return "sh"
		case "#!/bin/bash", "#!/usr/bin/env bash":
			return "bash"
		case "#!/usr/bin/env python3", "#!/usr/bin/python3":
			return "python3"
		case "#!/usr/bin/env node", "#!/usr/bin/node":
			return "node"
		default:
			return "unsupported"
		}
	}
	switch strings.ToLower(path.Ext(relPath)) {
	case ".sh":
		return "sh"
	case ".bash":
		return "bash"
	case ".py":
		return "python3"
	case ".js", ".mjs":
		return "node"
	default:
		return "unsupported"
	}
}

func buildInterpreterCommand(interpreter, stagedPath string) (cmd string, argv []string) {
	switch interpreter {
	case "sh":
		return "/bin/sh", []string{stagedPath}
	case "bash":
		return "bash", []string{stagedPath}
	case "python3":
		return "python3", []string{"-I", stagedPath}
	case "node":
		return "node", []string{stagedPath}
	default:
		return "", nil
	}
}
