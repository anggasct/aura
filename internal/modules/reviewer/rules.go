package reviewer

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/tools"
)

type RuleEffect string

const (
	RuleEffectAllow    RuleEffect = "allow"
	RuleEffectEscalate RuleEffect = "escalate"
	RuleEffectDeny     RuleEffect = "deny"
)

type RuleOrigin string

const (
	RuleOriginOwner              RuleOrigin = "owner"
	RuleOriginSuggestionAccepted RuleOrigin = "suggestion_accepted"
)

const (
	maxRuleNameLen        = 120
	maxRuleDescLen        = 1000
	maxRuleTargets        = 16
	maxRuleKeywords       = 16
	maxRuleConstraints    = 32
	maxSemanticCondition  = 500
	maxRegexPatternBytes  = 256
	maxApprovalsPerDay    = 200
	maxApprovalsPerSess   = 50
	constraintOpEquals    = "equals"
	constraintOpIn        = "in"
	constraintOpPrefix    = "prefix"
	constraintOpNotCont   = "not_contains"
	constraintOpRegex     = "regex"
	constraintOpMaxLength = "max_length"
	constraintOpMaxNum    = "max_numeric"
)

type ArgumentConstraint struct {
	Field  string   `json:"field"`
	Op     string   `json:"op"`
	Value  string   `json:"value,omitempty"`
	Values []string `json:"values,omitempty"`
	Number *float64 `json:"number,omitempty"`
}

type RuleScope struct {
	Targets             []string             `json:"targets,omitempty"`
	ArgumentConstraints []ArgumentConstraint `json:"argument_constraints,omitempty"`
	DomainKeywords      []string             `json:"domain_keywords,omitempty"`
	SemanticCondition   string               `json:"semantic_condition,omitempty"`
	AllowWhenTainted    bool                 `json:"allow_when_tainted,omitempty"`
}

type RuleLimits struct {
	MaxApprovalsPerDay     int      `json:"max_approvals_per_day,omitempty"`
	MaxApprovalsPerSession int      `json:"max_approvals_per_session,omitempty"`
	AllowedOrigins         []string `json:"allowed_origins,omitempty"`
	ExpiresAt              string   `json:"expires_at,omitempty"`
}

type Rule struct {
	ID             string     `json:"id"`
	OwnerID        string     `json:"owner_id"`
	Version        int        `json:"version"`
	Name           string     `json:"name"`
	Description    string     `json:"description"`
	Effect         RuleEffect `json:"effect"`
	Enabled        bool       `json:"enabled"`
	Scope          RuleScope  `json:"scope"`
	Limits         RuleLimits `json:"limits"`
	RuleSHA256     string     `json:"rule_sha256"`
	Origin         RuleOrigin `json:"origin"`
	ApprovedCardID string     `json:"approved_card_id,omitempty"`
	ExpiresAt      string     `json:"expires_at,omitempty"`
	RevokedAt      string     `json:"revoked_at,omitempty"`
	RevokedReason  string     `json:"revoked_reason,omitempty"`
	Sentence       string     `json:"sentence,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
}

type RuleRevision struct {
	RuleID         string     `json:"rule_id"`
	Version        int        `json:"version"`
	Effect         RuleEffect `json:"effect"`
	ScopeJSON      string     `json:"scope_json"`
	LimitsJSON     string     `json:"limits_json"`
	RuleSHA256     string     `json:"rule_sha256"`
	ChangeKind     string     `json:"change_kind"`
	Actor          string     `json:"actor"`
	ApprovedCardID string     `json:"approved_card_id,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
}

type TargetInfo struct {
	Found         bool
	Eligible      bool
	HasParameters bool
}

type TargetCatalog interface {
	LookupTarget(target string) TargetInfo
}

func ComputeRuleSHA256(effect RuleEffect, scope *RuleScope, limits *RuleLimits) (string, error) {
	if scope == nil || limits == nil {
		return "", errf(ErrorCodeInvalidArgument, "reviewer: scope and limits must not be nil")
	}
	payload, err := json.Marshal(struct {
		Effect RuleEffect `json:"effect"`
		Scope  RuleScope  `json:"scope"`
		Limits RuleLimits `json:"limits"`
	}{
		Effect: effect,
		Scope:  *scope,
		Limits: *limits,
	})
	if err != nil {
		return "", fmt.Errorf("reviewer: marshal rule digest payload: %w", err)
	}
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:]), nil
}

func isStaticL0Target(target string) bool {
	trimmed := strings.TrimSpace(target)
	if trimmed == "" {
		return true
	}
	return tools.IsPermanentL0Target(trimmed)
}

func RenderRuleSentence(r *Rule) string {
	if r == nil {
		return ""
	}
	var verb string
	switch r.Effect {
	case RuleEffectAllow:
		verb = "Auto-approve"
	case RuleEffectEscalate:
		verb = "Always ask me before"
	case RuleEffectDeny:
		verb = "Never allow"
	default:
		verb = "Handle"
	}
	targets := "matching actions"
	if len(r.Scope.Targets) > 0 {
		targets = strings.Join(r.Scope.Targets, ", ")
	}
	parts := []string{fmt.Sprintf("%s %s", verb, targets)}
	if len(r.Scope.ArgumentConstraints) > 0 {
		cParts := make([]string, 0, len(r.Scope.ArgumentConstraints))
		for i := range r.Scope.ArgumentConstraints {
			c := &r.Scope.ArgumentConstraints[i]
			switch c.Op {
			case constraintOpEquals:
				cParts = append(cParts, fmt.Sprintf("%s is %q", c.Field, c.Value))
			case constraintOpIn:
				cParts = append(cParts, fmt.Sprintf("%s in [%s]", c.Field, strings.Join(c.Values, ", ")))
			case constraintOpPrefix:
				cParts = append(cParts, fmt.Sprintf("%s starts with %q", c.Field, c.Value))
			case constraintOpNotCont:
				cParts = append(cParts, fmt.Sprintf("%s does not contain %q", c.Field, c.Value))
			case constraintOpRegex:
				cParts = append(cParts, fmt.Sprintf("%s matches %q", c.Field, c.Value))
			case constraintOpMaxLength:
				if c.Number != nil {
					cParts = append(cParts, fmt.Sprintf("%s length <= %.0f", c.Field, *c.Number))
				}
			case constraintOpMaxNum:
				if c.Number != nil {
					cParts = append(cParts, fmt.Sprintf("%s <= %g", c.Field, *c.Number))
				}
			}
		}
		if len(cParts) > 0 {
			parts = append(parts, "when "+strings.Join(cParts, " and "))
		}
	}
	if r.Effect == RuleEffectAllow {
		if r.Limits.MaxApprovalsPerDay > 0 {
			parts = append(parts, fmt.Sprintf("up to %d/day", r.Limits.MaxApprovalsPerDay))
		}
		if r.Limits.MaxApprovalsPerSession > 0 {
			parts = append(parts, fmt.Sprintf("up to %d/session", r.Limits.MaxApprovalsPerSession))
		}
	}
	exp := strings.TrimSpace(r.ExpiresAt)
	if exp == "" {
		exp = strings.TrimSpace(r.Limits.ExpiresAt)
	}
	if exp != "" {
		parts = append(parts, "until "+exp)
	}
	return strings.Join(parts, ", ") + "."
}

func ruleEffectStrictness(e RuleEffect) int {
	switch e {
	case RuleEffectDeny:
		return 3
	case RuleEffectEscalate:
		return 2
	case RuleEffectAllow:
		return 1
	default:
		return 0
	}
}

func effectiveRuleExpiry(r *Rule) string {
	if r == nil {
		return ""
	}
	if s := strings.TrimSpace(r.ExpiresAt); s != "" {
		return s
	}
	return strings.TrimSpace(r.Limits.ExpiresAt)
}

func constraintEqual(a, b *ArgumentConstraint) bool {
	if a.Field != b.Field || a.Op != b.Op || a.Value != b.Value || !slices.Equal(a.Values, b.Values) {
		return false
	}
	if (a.Number == nil) != (b.Number == nil) {
		return false
	}
	if a.Number != nil && *a.Number != *b.Number {
		return false
	}
	return true
}

func normalizeKeywordSet(keywords []string) []string {
	out := make([]string, 0, len(keywords))
	for _, kw := range keywords {
		norm := strings.ToLower(strings.TrimSpace(kw))
		if norm != "" && !slices.Contains(out, norm) {
			out = append(out, norm)
		}
	}
	slices.Sort(out)
	return out
}

func IsRuleLoosening(existing, next *Rule) bool {
	if existing == nil || next == nil {
		return true
	}
	if ruleEffectStrictness(next.Effect) < ruleEffectStrictness(existing.Effect) {
		return true
	}
	if existing.Effect == RuleEffectAllow && next.Effect == RuleEffectAllow {
		if !existing.Enabled && next.Enabled {
			return true
		}
		for _, t := range next.Scope.Targets {
			if !slices.Contains(existing.Scope.Targets, t) {
				return true
			}
		}
		for _, o := range next.Limits.AllowedOrigins {
			if !slices.Contains(existing.Limits.AllowedOrigins, o) {
				return true
			}
		}
		if next.Limits.MaxApprovalsPerDay > existing.Limits.MaxApprovalsPerDay {
			return true
		}
		if next.Limits.MaxApprovalsPerSession > existing.Limits.MaxApprovalsPerSession {
			return true
		}
		if !existing.Scope.AllowWhenTainted && next.Scope.AllowWhenTainted {
			return true
		}
		oldKWs := normalizeKeywordSet(existing.Scope.DomainKeywords)
		newKWs := normalizeKeywordSet(next.Scope.DomainKeywords)
		if len(oldKWs) > 0 {
			if len(newKWs) == 0 || !slices.Equal(oldKWs, newKWs) {
				return true
			}
		}
		for i := range existing.Scope.ArgumentConstraints {
			found := false
			for j := range next.Scope.ArgumentConstraints {
				if constraintEqual(&existing.Scope.ArgumentConstraints[i], &next.Scope.ArgumentConstraints[j]) {
					found = true
					break
				}
			}
			if !found {
				return true
			}
		}
		if strings.TrimSpace(existing.Scope.SemanticCondition) != "" &&
			strings.TrimSpace(existing.Scope.SemanticCondition) != strings.TrimSpace(next.Scope.SemanticCondition) {
			return true
		}
		oldExp := effectiveRuleExpiry(existing)
		newExp := effectiveRuleExpiry(next)
		if oldExp != "" {
			if newExp == "" {
				return true
			}
			oldT, oldErr := time.Parse(time.RFC3339Nano, oldExp)
			newT, newErr := time.Parse(time.RFC3339Nano, newExp)
			if oldErr != nil || newErr != nil || newT.After(oldT) {
				return true
			}
		}
		return false
	}
	if existing.Effect != RuleEffectAllow && next.Effect == existing.Effect {
		if existing.Enabled && !next.Enabled {
			return true
		}
		if existing.Scope.AllowWhenTainted && !next.Scope.AllowWhenTainted {
			return true
		}
		for _, t := range existing.Scope.Targets {
			if len(next.Scope.Targets) > 0 && !slices.Contains(next.Scope.Targets, t) {
				return true
			}
		}
		if len(existing.Scope.Targets) == 0 && len(next.Scope.Targets) > 0 {
			return true
		}
		oldKWs := normalizeKeywordSet(existing.Scope.DomainKeywords)
		newKWs := normalizeKeywordSet(next.Scope.DomainKeywords)
		if !slices.Equal(oldKWs, newKWs) {
			return true
		}
		if strings.TrimSpace(existing.Scope.SemanticCondition) != strings.TrimSpace(next.Scope.SemanticCondition) {
			return true
		}
		for i := range next.Scope.ArgumentConstraints {
			found := false
			for j := range existing.Scope.ArgumentConstraints {
				if constraintEqual(&next.Scope.ArgumentConstraints[i], &existing.Scope.ArgumentConstraints[j]) {
					found = true
					break
				}
			}
			if !found {
				return true
			}
		}
		oldExp := effectiveRuleExpiry(existing)
		newExp := effectiveRuleExpiry(next)
		if newExp != "" {
			if oldExp == "" {
				return true
			}
			oldT, oldErr := time.Parse(time.RFC3339Nano, oldExp)
			newT, newErr := time.Parse(time.RFC3339Nano, newExp)
			if oldErr != nil || newErr != nil || newT.Before(oldT) {
				return true
			}
		}
		return false
	}
	return false
}

func ValidateRule(rule *Rule, catalog TargetCatalog) error {
	if rule == nil {
		return errf(ErrorCodeInvalidArgument, "reviewer: rule must not be nil")
	}
	name := strings.TrimSpace(rule.Name)
	if name == "" || len(name) > maxRuleNameLen {
		return errf(ErrorCodeInvalidArgument, "reviewer: rule name must be 1..%d chars", maxRuleNameLen)
	}
	desc := strings.TrimSpace(rule.Description)
	if desc == "" || len(desc) > maxRuleDescLen {
		return errf(ErrorCodeInvalidArgument, "reviewer: rule description must be 1..%d chars", maxRuleDescLen)
	}
	switch rule.Effect {
	case RuleEffectAllow, RuleEffectEscalate, RuleEffectDeny:
	default:
		return errf(ErrorCodeInvalidArgument, "reviewer: invalid rule effect %q", rule.Effect)
	}
	if len(rule.Scope.Targets) > maxRuleTargets {
		return errf(ErrorCodeRuleTooBroad, "reviewer: rule targets must be at most %d", maxRuleTargets)
	}
	if len(rule.Scope.ArgumentConstraints) > maxRuleConstraints {
		return errf(ErrorCodeInvalidArgument, "reviewer: rule argument_constraints must be at most %d", maxRuleConstraints)
	}
	if len(rule.Scope.DomainKeywords) > maxRuleKeywords {
		return errf(ErrorCodeInvalidArgument, "reviewer: rule domain_keywords must be at most %d", maxRuleKeywords)
	}
	if len(rule.Scope.SemanticCondition) > maxSemanticCondition {
		return errf(ErrorCodeInvalidArgument, "reviewer: semantic_condition exceeds %d chars", maxSemanticCondition)
	}
	if rule.Limits.ExpiresAt != "" {
		if _, err := time.Parse(time.RFC3339Nano, rule.Limits.ExpiresAt); err != nil {
			return errf(ErrorCodeInvalidArgument, "reviewer: limits.expires_at must be RFC3339")
		}
	}

	allZeroParamTargets := len(rule.Scope.Targets) > 0
	for _, rawTarget := range rule.Scope.Targets {
		target := strings.TrimSpace(rawTarget)
		if target == "" || strings.Contains(target, "*") {
			return errf(ErrorCodeRuleTooBroad, "reviewer: wildcard or empty target %q is forbidden", rawTarget)
		}
		if rule.Effect == RuleEffectAllow {
			if isStaticL0Target(target) {
				return errf(ErrorCodeRuleIneligible, "reviewer: target %q is permanently owner-only", target)
			}
			if catalog != nil {
				info := catalog.LookupTarget(target)
				if !info.Found {
					return errf(ErrorCodeRuleIneligible, "reviewer: target %q is not a registered operation or tool", target)
				}
				if !info.Eligible {
					return errf(ErrorCodeRuleIneligible, "reviewer: target %q is not eligible for reviewer approval", target)
				}
				if info.HasParameters {
					allZeroParamTargets = false
				}
			} else {
				allZeroParamTargets = false
			}
		}
	}

	for i := range rule.Scope.ArgumentConstraints {
		if err := validateConstraint(&rule.Scope.ArgumentConstraints[i]); err != nil {
			return err
		}
	}
	for _, kw := range rule.Scope.DomainKeywords {
		if strings.TrimSpace(kw) == "" {
			return errf(ErrorCodeInvalidArgument, "reviewer: domain_keywords must not contain blank entries")
		}
	}

	if rule.Effect == RuleEffectAllow {
		if len(rule.Scope.Targets) == 0 {
			return errf(ErrorCodeRuleTooBroad, "reviewer: allow rule must specify 1..%d concrete targets", maxRuleTargets)
		}
		if len(rule.Scope.ArgumentConstraints) == 0 && !allZeroParamTargets {
			return errf(ErrorCodeRuleTooBroad, "reviewer: allow rule must specify at least one argument constraint")
		}
		if rule.Limits.MaxApprovalsPerDay < 1 || rule.Limits.MaxApprovalsPerDay > maxApprovalsPerDay {
			return errf(ErrorCodeRuleTooBroad, "reviewer: allow rule max_approvals_per_day must be in 1..%d", maxApprovalsPerDay)
		}
		if rule.Limits.MaxApprovalsPerSession < 1 || rule.Limits.MaxApprovalsPerSession > maxApprovalsPerSess {
			return errf(ErrorCodeRuleTooBroad, "reviewer: allow rule max_approvals_per_session must be in 1..%d", maxApprovalsPerSess)
		}
		if len(rule.Limits.AllowedOrigins) == 0 {
			return errf(ErrorCodeRuleTooBroad, "reviewer: allow rule must specify allowed_origins")
		}
		for _, origin := range rule.Limits.AllowedOrigins {
			if strings.TrimSpace(origin) == "" || strings.Contains(origin, "*") {
				return errf(ErrorCodeRuleTooBroad, "reviewer: invalid allowed_origin %q", origin)
			}
		}
	} else if len(rule.Scope.Targets) == 0 && len(rule.Scope.ArgumentConstraints) == 0 && len(rule.Scope.DomainKeywords) == 0 {
		return errf(ErrorCodeRuleTooBroad, "reviewer: global %s rule must specify argument_constraints or domain_keywords", rule.Effect)
	}

	return nil
}

func validateConstraint(c *ArgumentConstraint) error {
	if strings.TrimSpace(c.Field) == "" {
		return errf(ErrorCodeInvalidArgument, "reviewer: argument constraint field must not be empty")
	}
	switch c.Op {
	case constraintOpEquals, constraintOpPrefix, constraintOpNotCont:
		if c.Value == "" {
			return errf(ErrorCodeInvalidArgument, "reviewer: constraint %q requires non-empty value", c.Op)
		}
	case constraintOpIn:
		if len(c.Values) == 0 {
			return errf(ErrorCodeInvalidArgument, "reviewer: constraint in requires non-empty values")
		}
	case constraintOpRegex:
		if c.Value == "" || len(c.Value) > maxRegexPatternBytes {
			return errf(ErrorCodeInvalidArgument, "reviewer: regex constraint must be 1..%d bytes", maxRegexPatternBytes)
		}
		if _, err := regexp.Compile(c.Value); err != nil {
			return errf(ErrorCodeInvalidArgument, "reviewer: invalid RE2 regex constraint")
		}
	case constraintOpMaxLength, constraintOpMaxNum:
		if c.Number == nil || *c.Number < 0 {
			return errf(ErrorCodeInvalidArgument, "reviewer: constraint %q requires non-negative number", c.Op)
		}
	default:
		return errf(ErrorCodeInvalidArgument, "reviewer: unknown argument constraint op %q", c.Op)
	}
	return nil
}

type MatchInput struct {
	ToolName    string
	OperationID string
	Origin      string
	Tainted     bool
	Arguments   json.RawMessage
	Now         time.Time
}

type MatchOutcome struct {
	Effect              RuleEffect
	WinningRule         *Rule
	CandidateAllowRules []Rule
	MatchedRuleIDs      []string
}

func MatchRules(rules []Rule, input *MatchInput) MatchOutcome {
	if input == nil {
		return MatchOutcome{}
	}
	var argsMap map[string]any
	if len(input.Arguments) > 0 {
		_ = json.Unmarshal(input.Arguments, &argsMap)
	}
	argsLower := strings.ToLower(string(input.Arguments))

	var matchedDeny []Rule
	var matchedEscalate []Rule
	var matchedAllow []Rule
	var matchedIDs []string

	for i := range rules {
		r := rules[i]
		if !r.Enabled {
			continue
		}
		if isRuleExpired(&r, input.Now) {
			continue
		}
		if !ruleMatchesInput(&r, input, argsMap, argsLower) {
			continue
		}
		matchedIDs = append(matchedIDs, r.ID)
		switch r.Effect {
		case RuleEffectDeny:
			matchedDeny = append(matchedDeny, r)
		case RuleEffectEscalate:
			matchedEscalate = append(matchedEscalate, r)
		case RuleEffectAllow:
			matchedAllow = append(matchedAllow, r)
		}
	}

	if len(matchedDeny) > 0 {
		win := matchedDeny[0]
		return MatchOutcome{
			Effect:         RuleEffectDeny,
			WinningRule:    &win,
			MatchedRuleIDs: matchedIDs,
		}
	}
	if len(matchedEscalate) > 0 {
		win := matchedEscalate[0]
		return MatchOutcome{
			Effect:         RuleEffectEscalate,
			WinningRule:    &win,
			MatchedRuleIDs: matchedIDs,
		}
	}
	if len(matchedAllow) > 0 {
		win := matchedAllow[0]
		return MatchOutcome{
			Effect:              RuleEffectAllow,
			WinningRule:         &win,
			CandidateAllowRules: matchedAllow,
			MatchedRuleIDs:      matchedIDs,
		}
	}
	return MatchOutcome{MatchedRuleIDs: matchedIDs}
}

func isRuleExpired(r *Rule, now time.Time) bool {
	for _, raw := range []string{r.ExpiresAt, r.Limits.ExpiresAt} {
		if raw == "" {
			continue
		}
		exp, err := time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			return true
		}
		if !now.Before(exp) {
			return true
		}
	}
	return false
}

func ruleMatchesInput(r *Rule, input *MatchInput, argsMap map[string]any, argsLower string) bool {
	if len(r.Scope.Targets) > 0 {
		if !targetMatches(r.Scope.Targets, input.ToolName, input.OperationID) {
			return false
		}
	}
	if r.Effect == RuleEffectAllow {
		if input.Tainted && !r.Scope.AllowWhenTainted {
			return false
		}
		if !originMatches(r.Limits.AllowedOrigins, input.Origin) {
			return false
		}
	}
	if len(r.Scope.DomainKeywords) > 0 {
		kwMatched := false
		for _, kw := range r.Scope.DomainKeywords {
			if strings.Contains(argsLower, strings.ToLower(strings.TrimSpace(kw))) {
				kwMatched = true
				break
			}
		}
		if !kwMatched {
			return false
		}
	}
	for i := range r.Scope.ArgumentConstraints {
		if !constraintMatches(&r.Scope.ArgumentConstraints[i], argsMap) {
			return false
		}
	}
	return true
}

func targetMatches(targets []string, toolName, operationID string) bool {
	for _, t := range targets {
		if t == toolName || (operationID != "" && t == operationID) {
			return true
		}
	}
	return false
}

func originMatches(allowed []string, origin string) bool {
	if len(allowed) == 0 {
		return false
	}
	if slices.Contains(allowed, origin) {
		return true
	}
	prefix, _, hasColon := strings.Cut(origin, ":")
	if hasColon && slices.Contains(allowed, prefix) {
		return true
	}
	return false
}

func constraintMatches(c *ArgumentConstraint, argsMap map[string]any) bool {
	val, exists := lookupNestedField(argsMap, c.Field)
	if !exists {
		return false
	}
	switch c.Op {
	case constraintOpEquals:
		return fmt.Sprint(val) == c.Value
	case constraintOpIn:
		return slices.Contains(c.Values, fmt.Sprint(val))
	case constraintOpPrefix:
		return strings.HasPrefix(fmt.Sprint(val), c.Value)
	case constraintOpNotCont:
		return !strings.Contains(strings.ToLower(fmt.Sprint(val)), strings.ToLower(c.Value))
	case constraintOpRegex:
		re, err := regexp.Compile(c.Value)
		if err != nil {
			return false
		}
		return re.MatchString(fmt.Sprint(val))
	case constraintOpMaxLength:
		if c.Number == nil {
			return false
		}
		return float64(len(fmt.Sprint(val))) <= *c.Number
	case constraintOpMaxNum:
		if c.Number == nil {
			return false
		}
		num, ok := toFloat64(val)
		return ok && num <= *c.Number
	default:
		return false
	}
}

func lookupNestedField(m map[string]any, path string) (any, bool) {
	if m == nil {
		return nil, false
	}
	parts := strings.Split(path, ".")
	var cur any = m
	for _, part := range parts {
		obj, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		next, exists := obj[part]
		if !exists {
			return nil, false
		}
		cur = next
	}
	return cur, true
}

func toFloat64(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	default:
		return 0, false
	}
}

func DefinitionTargetInfo(def *tools.Definition) TargetInfo {
	if def == nil {
		return TargetInfo{}
	}
	eligible := !tools.IsPermanentL0Definition(def)
	hasParams := schemaHasParameters(def.Schema)
	return TargetInfo{
		Found:         true,
		Eligible:      eligible,
		HasParameters: hasParams,
	}
}

func schemaHasParameters(schema json.RawMessage) bool {
	if len(schema) == 0 {
		return false
	}
	var parsed struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(schema, &parsed); err != nil {
		return true
	}
	return len(parsed.Properties) > 0
}
