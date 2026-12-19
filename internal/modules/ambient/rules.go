package ambient

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/anggasct/aura/internal/platform/trigger"
)

const (
	maxRulePredicates = 16
	maxRuleRegexBytes = 256
	maxRuleNameRunes  = 128
)

func ValidateRule(ctx context.Context, rule *RuleRecord, store *SQLiteStore) error {
	if rule == nil {
		return errorf(ErrorCodeInvalidArgument, "rule must not be nil")
	}
	name := strings.TrimSpace(rule.Name)
	if name == "" || len([]rune(name)) > maxRuleNameRunes {
		return errorf(ErrorCodeInvalidArgument, "rule name must be between 1 and 128 characters")
	}
	if strings.TrimSpace(rule.EventKind) == "" {
		return errorf(ErrorCodeInvalidArgument, "event_kind is required")
	}
	if rule.CooldownSeconds < 0 || rule.CooldownSeconds > maxRuleCooldownSeconds {
		return errorf(ErrorCodeInvalidArgument, "cooldown_seconds must be between 0 and %d", maxRuleCooldownSeconds)
	}
	if !ValidActionKind(rule.ActionKind) {
		return errorf(ErrorCodeInvalidArgument, "action_kind must be noop, direct_notify, direct_actuate, or escalate_turn")
	}
	if err := validateRuleCondition(&rule.Predicate); err != nil {
		return err
	}
	for _, nc := range rule.NodeFilter.NodeClasses {
		if !ValidNodeClass(nc) {
			return errorf(ErrorCodeInvalidArgument, "invalid node_class %q in node_filter", nc)
		}
	}
	if strings.TrimSpace(rule.ScriptSkillRef) != "" {
		if strings.TrimSpace(rule.ActionConfig.ScriptRelPath) == "" {
			return errorf(ErrorCodeInvalidArgument, "script_rel_path is required when script_skill_ref is set")
		}
		if err := trigger.ValidateScriptPath(rule.ActionConfig.ScriptRelPath); err != nil {
			return wrapError(ErrorCodeInvalidArgument, "invalid script_rel_path", err)
		}
		if rule.ActionConfig.ScriptSHA256 != "" && !trigger.ValidSHA256(rule.ActionConfig.ScriptSHA256) {
			return errorf(ErrorCodeInvalidArgument, "script_sha256 must be a valid 64-character hex digest")
		}
	}
	if rule.ActionKind == ActionKindDirectActuate {
		if strings.TrimSpace(rule.ActionConfig.TargetNodeID) == "" || strings.TrimSpace(rule.ActionConfig.ActuatorID) == "" || strings.TrimSpace(rule.ActionConfig.Action) == "" {
			return errorf(ErrorCodeInvalidArgument, "direct_actuate requires target_node_id, actuator_id, and action")
		}
		if store != nil {
			if node, err := store.GetNode(ctx, rule.ActionConfig.TargetNodeID); err == nil {
				for i := range node.Capabilities.Actuators {
					act := &node.Capabilities.Actuators[i]
					if act.ID == rule.ActionConfig.ActuatorID && IsCriticalHazard(act.HazardClass) {
						return errorf(ErrorCodeHazardClassMismatch, "direct_actuate rule cannot target %s actuator %q", act.HazardClass, act.ID)
					}
				}
			}
		}
	}
	return nil
}

func validateRuleCondition(cond *RuleCondition) error {
	if cond == nil {
		return nil
	}
	if cond.Match != "" && cond.Match != "all" && cond.Match != "any" {
		return errorf(ErrorCodeInvalidArgument, "predicate match must be all or any")
	}
	if len(cond.Predicates) > maxRulePredicates {
		return errorf(ErrorCodeInvalidArgument, "predicate count exceeds maximum of %d", maxRulePredicates)
	}
	for i := range cond.Predicates {
		p := &cond.Predicates[i]
		if strings.TrimSpace(p.Field) == "" {
			return errorf(ErrorCodeInvalidArgument, "predicate field is required")
		}
		switch p.Op {
		case "eq", "neq", "contains", "prefix", "suffix", "exists", "gt", "gte", "lt", "lte":
		case "regex":
			if len(p.Value) > maxRuleRegexBytes {
				return errorf(ErrorCodeInvalidArgument, "regex predicate exceeds %d bytes", maxRuleRegexBytes)
			}
			if _, err := regexp.Compile(p.Value); err != nil {
				return wrapError(ErrorCodeInvalidArgument, "invalid regex predicate", err)
			}
		default:
			return errorf(ErrorCodeInvalidArgument, "unsupported predicate operator %q", p.Op)
		}
	}
	return nil
}

func MatchesNodeFilter(filter *NodeFilter, node *NodeRecord) bool {
	if filter == nil || node == nil {
		return true
	}
	if len(filter.NodeIDs) > 0 && !slices.Contains(filter.NodeIDs, node.ID) {
		return false
	}
	if len(filter.NodeClasses) > 0 && !slices.Contains(filter.NodeClasses, node.NodeClass) {
		return false
	}
	if len(filter.DeviceIDs) > 0 && !slices.Contains(filter.DeviceIDs, node.DeviceID) {
		return false
	}
	return true
}

func EvaluateCondition(cond *RuleCondition, env *EventEnvelope, payload map[string]any) bool {
	if cond == nil || len(cond.Predicates) == 0 {
		return true
	}
	matchAny := cond.Match == "any"
	for i := range cond.Predicates {
		matched := evaluatePredicate(&cond.Predicates[i], env, payload)
		if matchAny && matched {
			return true
		}
		if !matchAny && !matched {
			return false
		}
	}
	return !matchAny
}

func evaluatePredicate(p *RulePredicate, env *EventEnvelope, payload map[string]any) bool {
	val, exists := extractEventField(p.Field, env, payload)
	if p.Op == "exists" {
		want := !strings.EqualFold(strings.TrimSpace(p.Value), "false")
		return exists == want
	}
	if !exists {
		return false
	}
	strVal := formatScalar(val)
	switch p.Op {
	case "eq":
		return strVal == p.Value
	case "neq":
		return strVal != p.Value
	case "contains":
		return strings.Contains(strVal, p.Value)
	case "prefix":
		return strings.HasPrefix(strVal, p.Value)
	case "suffix":
		return strings.HasSuffix(strVal, p.Value)
	case "regex":
		re, err := regexp.Compile(p.Value)
		if err != nil {
			return false
		}
		return re.MatchString(strVal)
	case "gt", "gte", "lt", "lte":
		lhs, okL := toFloat64(val)
		rhs, errR := strconv.ParseFloat(strings.TrimSpace(p.Value), 64)
		if !okL || errR != nil {
			return false
		}
		switch p.Op {
		case "gt":
			return lhs > rhs
		case "gte":
			return lhs >= rhs
		case "lt":
			return lhs < rhs
		case "lte":
			return lhs <= rhs
		}
	}
	return false
}

func extractEventField(field string, env *EventEnvelope, payload map[string]any) (any, bool) {
	switch field {
	case "node_id":
		if env == nil {
			return nil, false
		}
		return env.NodeID, true
	case "event_kind":
		if env == nil {
			return nil, false
		}
		return env.EventKind, true
	case "dedupe_key":
		if env == nil {
			return nil, false
		}
		return env.DedupeKey, true
	}
	path := strings.TrimPrefix(field, "payload.")
	parts := strings.Split(path, ".")
	var cur any = payload
	for _, part := range parts {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		next, exists := m[part]
		if !exists {
			return nil, false
		}
		cur = next
	}
	return cur, true
}

func formatScalar(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case bool:
		return strconv.FormatBool(x)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case json.Number:
		return x.String()
	default:
		return fmt.Sprint(x)
	}
}

func toFloat64(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
		return f, err == nil
	default:
		return 0, false
	}
}
