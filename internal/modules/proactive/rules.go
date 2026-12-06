package proactive

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const (
	maxPredicates      = 16
	maxRegexBytes      = 256
	maxFieldRunes      = 128
	maxValueRunes      = 512
	maxJudgePromptSize = 2048
	maxMessageSize     = 1024
)

var numberExtractRe = regexp.MustCompile(`-?\d+(?:\.\d+)?`)

func validateCondition(source, kind string, cond *Condition) error {
	if cond == nil {
		return errorf(ErrorCodeInvalidCondition, "condition must not be nil")
	}
	if cond.Match != "" && cond.Match != "all" && cond.Match != "any" {
		return errorf(ErrorCodeInvalidCondition, "condition match must be all or any")
	}
	if len(cond.Predicates) > maxPredicates {
		return errorf(ErrorCodeInvalidCondition, "condition has too many predicates")
	}
	if len(cond.JudgePrompt) > maxJudgePromptSize {
		return errorf(ErrorCodeInvalidCondition, "judge_prompt exceeds maximum length")
	}
	if len(cond.Message) > maxMessageSize {
		return errorf(ErrorCodeInvalidCondition, "message exceeds maximum length")
	}
	for i := range cond.Predicates {
		if err := validatePredicate(&cond.Predicates[i]); err != nil {
			return err
		}
	}
	if source == SourceWeb {
		parsed, err := url.Parse(strings.TrimSpace(cond.URL))
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || parsed.User != nil {
			return errorf(ErrorCodeInvalidCondition, "web trigger requires a valid http or https url without embedded credentials")
		}
	}
	if source == SourceMCP {
		if strings.TrimSpace(cond.MCPServer) == "" || strings.TrimSpace(cond.MCPTool) == "" {
			return errorf(ErrorCodeInvalidCondition, "mcp trigger requires mcp_server and mcp_tool")
		}
	}
	if kind == TriggerKindConditional && len(cond.Predicates) == 0 && strings.TrimSpace(cond.JudgePrompt) == "" {
		return errorf(ErrorCodeInvalidCondition, "conditional trigger requires at least one predicate or judge_prompt")
	}
	return nil
}

func validatePredicate(p *Predicate) error {
	field := strings.TrimSpace(p.Field)
	if field == "" || len([]rune(field)) > maxFieldRunes {
		return errorf(ErrorCodeInvalidCondition, "predicate field must be non-empty and at most 128 characters")
	}
	if len([]rune(p.Value)) > maxValueRunes {
		return errorf(ErrorCodeInvalidCondition, "predicate value exceeds maximum length")
	}
	switch p.Op {
	case "eq", "neq", "contains", "exists":
		return nil
	case "regex":
		if p.Value == "" || len(p.Value) > maxRegexBytes {
			return errorf(ErrorCodeInvalidCondition, "regex value must be between 1 and 256 bytes")
		}
		if _, err := regexp.Compile(p.Value); err != nil {
			return wrapError(ErrorCodeInvalidCondition, "invalid regex predicate", err)
		}
		return nil
	case "lt", "lte", "gt", "gte":
		n, err := strconv.ParseFloat(strings.TrimSpace(p.Value), 64)
		if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
			return wrapError(ErrorCodeInvalidCondition, "numeric predicate value must be a finite number", err)
		}
		return nil
	default:
		return errorf(ErrorCodeInvalidCondition, "unsupported predicate operator")
	}
}

func evaluatePredicates(cond *Condition, obs *Observation) (bool, error) {
	if cond == nil || obs == nil {
		return false, errorf(ErrorCodeInvalidArgument, "condition and observation must not be nil")
	}
	if len(cond.Predicates) == 0 {
		return true, nil
	}
	matchAny := cond.Match == "any"
	for i := range cond.Predicates {
		ok, err := evaluatePredicate(&cond.Predicates[i], obs)
		if err != nil {
			return false, err
		}
		if matchAny && ok {
			return true, nil
		}
		if !matchAny && !ok {
			return false, nil
		}
	}
	return !matchAny, nil
}

func evaluatePredicate(p *Predicate, obs *Observation) (bool, error) {
	raw, exists := lookupObservationField(obs, p.Field)
	if p.Op == "exists" {
		want := strings.ToLower(strings.TrimSpace(p.Value))
		if want == "false" {
			return !exists || strings.TrimSpace(raw) == "", nil
		}
		return exists && strings.TrimSpace(raw) != "", nil
	}
	if !exists {
		return p.Op == "neq", nil
	}
	switch p.Op {
	case "eq":
		return strings.EqualFold(strings.TrimSpace(raw), strings.TrimSpace(p.Value)), nil
	case "neq":
		return !strings.EqualFold(strings.TrimSpace(raw), strings.TrimSpace(p.Value)), nil
	case "contains":
		return strings.Contains(strings.ToLower(raw), strings.ToLower(p.Value)), nil
	case "regex":
		re, err := regexp.Compile(p.Value)
		if err != nil {
			return false, wrapError(ErrorCodeInvalidCondition, "compile regex predicate", err)
		}
		return re.MatchString(raw), nil
	case "lt", "lte", "gt", "gte":
		actual, ok := parseNumber(raw)
		if !ok {
			return false, nil
		}
		target, err := strconv.ParseFloat(strings.TrimSpace(p.Value), 64)
		if err != nil {
			return false, wrapError(ErrorCodeInvalidCondition, "parse numeric target", err)
		}
		switch p.Op {
		case "lt":
			return actual < target, nil
		case "lte":
			return actual <= target, nil
		case "gt":
			return actual > target, nil
		case "gte":
			return actual >= target, nil
		}
	}
	return false, errorf(ErrorCodeInvalidCondition, "unsupported predicate operator")
}

func lookupObservationField(obs *Observation, field string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(field)) {
	case "source":
		return obs.Source, obs.Source != ""
	case "external_id":
		return obs.ExternalID, obs.ExternalID != ""
	case "category":
		return obs.Category, obs.Category != ""
	case "state_key":
		return obs.StateKey, obs.StateKey != ""
	case "priority":
		return obs.Priority, obs.Priority != ""
	case "title":
		return obs.Title, obs.Title != ""
	case "summary", "text", "body":
		if v, ok := lookupAttributePath(obs.Attributes, field); ok {
			return v, true
		}
		return obs.Summary, obs.Summary != ""
	default:
		return lookupAttributePath(obs.Attributes, field)
	}
}

func lookupAttributePath(attrs map[string]any, path string) (string, bool) {
	if len(attrs) == 0 {
		return "", false
	}
	if direct, ok := attrs[path]; ok {
		return formatAttrValue(direct), true
	}
	parts := strings.Split(path, ".")
	var current any = attrs
	for _, part := range parts {
		m, ok := current.(map[string]any)
		if !ok {
			return "", false
		}
		next, exists := m[part]
		if !exists {
			return "", false
		}
		current = next
	}
	return formatAttrValue(current), true
}

func formatAttrValue(v any) string {
	if v == nil {
		return ""
	}
	switch typed := v.(type) {
	case string:
		return typed
	case int:
		return strconv.Itoa(typed)
	case int64:
		return strconv.FormatInt(typed, 10)
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(typed)
	default:
		return fmt.Sprint(typed)
	}
}

func parseNumber(raw string) (float64, bool) {
	cleaned := strings.ReplaceAll(strings.TrimSpace(raw), ",", "")
	if n, err := strconv.ParseFloat(cleaned, 64); err == nil && !math.IsNaN(n) && !math.IsInf(n, 0) {
		return n, true
	}
	match := numberExtractRe.FindString(cleaned)
	if match == "" {
		return 0, false
	}
	n, err := strconv.ParseFloat(match, 64)
	if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
		return 0, false
	}
	return n, true
}

func findingFingerprint(obs *Observation) string {
	stateKey := strings.TrimSpace(obs.StateKey)
	if stateKey == "" {
		stateKey = strings.TrimSpace(obs.Title)
	}
	sum := sha256.Sum256([]byte(obs.Source + "\x00" + obs.ExternalID + "\x00" + obs.Category + "\x00" + stateKey))
	return hex.EncodeToString(sum[:])
}

func matchesUrgentRules(rules []UrgentRule, obs *Observation) bool {
	if obs == nil || len(rules) == 0 {
		return false
	}
	haystack := strings.ToLower(obs.Title + "\n" + obs.Summary)
	for i := range rules {
		r := &rules[i]
		if r.Source != "" && r.Source != obs.Source {
			continue
		}
		if r.Category != "" && r.Category != obs.Category {
			continue
		}
		needle := strings.ToLower(strings.TrimSpace(r.Contains))
		if needle != "" && strings.Contains(haystack, needle) {
			return true
		}
	}
	return false
}

func matchesSuppression(rules []Suppression, fingerprint string, obs *Observation) bool {
	if obs == nil || len(rules) == 0 {
		return false
	}
	haystack := strings.ToLower(obs.Title + "\n" + obs.Summary)
	for i := range rules {
		r := &rules[i]
		if r.Source != "" && r.Source != obs.Source {
			continue
		}
		if r.Category != "" && r.Category != obs.Category {
			continue
		}
		switch r.MatchType {
		case MatchTypeFingerprint:
			if r.Pattern == fingerprint {
				return true
			}
		case MatchTypeExact:
			if strings.EqualFold(strings.TrimSpace(obs.Title), strings.TrimSpace(r.Pattern)) ||
				strings.EqualFold(strings.TrimSpace(obs.ExternalID), strings.TrimSpace(r.Pattern)) {
				return true
			}
		case MatchTypeContains:
			if strings.Contains(haystack, strings.ToLower(r.Pattern)) {
				return true
			}
		}
	}
	return false
}

func normalizePriority(priority string) string {
	switch priority {
	case PriorityUrgent, PriorityWarning, PriorityInfo:
		return priority
	default:
		return PriorityInfo
	}
}

func priorityRank(priority string) int {
	switch priority {
	case PriorityUrgent:
		return 0
	case PriorityWarning:
		return 1
	default:
		return 2
	}
}

func higherPriority(a, b string) string {
	if priorityRank(a) <= priorityRank(b) {
		return normalizePriority(a)
	}
	return normalizePriority(b)
}

func isValidTriggerSource(source string) bool {
	return source == SourceAny || isKnownSourceName(source)
}

func isValidTriggerKind(kind string) bool {
	return slices.Contains([]string{TriggerKindConditional, TriggerKindOneOff, TriggerKindRecurring}, kind)
}

func isValidPriority(priority string) bool {
	return slices.Contains([]string{PriorityInfo, PriorityWarning, PriorityUrgent}, priority)
}
