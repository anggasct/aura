package smarthome

import (
	"context"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/trigger"
)

const (
	maxRulePredicates = 16
	maxRuleRegexBytes = 256
	maxRuleNameRunes  = 128
	maxRuleMsgRunes   = 1024
)

func ValidateRule(ctx context.Context, rule *RuleRecord, store *SQLiteStore, comfortMinC, comfortMaxC float64) error {
	if rule == nil {
		return errorf(ErrorCodeInvalidArgument, "rule must not be nil")
	}
	name := strings.TrimSpace(rule.Name)
	if name == "" || len([]rune(name)) > maxRuleNameRunes {
		return errorf(ErrorCodeInvalidArgument, "rule name must be between 1 and 128 characters")
	}
	if rule.Priority < 0 || rule.Priority > 10000 {
		return errorf(ErrorCodeInvalidArgument, "rule priority must be between 0 and 10000")
	}
	if rule.CooldownSeconds < 0 || rule.CooldownSeconds > 86400 {
		return errorf(ErrorCodeInvalidArgument, "cooldown_seconds must be between 0 and 86400")
	}
	if rule.DebounceSeconds < 0 || rule.DebounceSeconds > 3600 {
		return errorf(ErrorCodeInvalidArgument, "debounce_seconds must be between 0 and 3600")
	}
	if err := validateRuleCondition(&rule.Predicate); err != nil {
		return err
	}
	if strings.TrimSpace(rule.ScriptSkillRef) != "" {
		if err := trigger.ValidateScriptPath(rule.ScriptRelPath); err != nil {
			return wrapError(ErrorCodeInvalidArgument, "invalid script_rel_path", err)
		}
		if !trigger.ValidSHA256(rule.ScriptSHA256) {
			return errorf(ErrorCodeInvalidArgument, "script_sha256 must be a valid 64-character hex digest")
		}
	}

	switch rule.ActionKind {
	case ActionKindNoop:
		return nil
	case ActionKindDirectNotify:
		if len([]rune(rule.ActionConfig.Message)) > maxRuleMsgRunes {
			return errorf(ErrorCodeInvalidArgument, "notification message exceeds maximum length")
		}
		if p := strings.TrimSpace(rule.ActionConfig.Priority); p != "" && p != PriorityInfo && p != PriorityWarning && p != PriorityUrgent {
			return errorf(ErrorCodeInvalidArgument, "priority must be info, warning, or urgent")
		}
		return nil
	case ActionKindEscalateTurn:
		if len([]rune(rule.ActionConfig.JudgePrompt)) > 2048 {
			return errorf(ErrorCodeInvalidArgument, "judge_prompt exceeds maximum length")
		}
		return nil
	case ActionKindDirectActuate:
		return validateDirectActuateTarget(ctx, &rule.ActionConfig, store, comfortMinC, comfortMaxC)
	default:
		return errorf(ErrorCodeInvalidArgument, "action_kind must be noop, direct_notify, direct_actuate, or escalate_turn")
	}
}

func validateDirectActuateTarget(ctx context.Context, cfg *RuleActionConfig, store *SQLiteStore, comfortMinC, comfortMaxC float64) error {
	if !IsValidEntityID(cfg.TargetEntityID) {
		return errorf(ErrorCodeInvalidArgument, "direct_actuate requires a valid target_entity_id")
	}
	expectedDom := entityDomain(cfg.TargetEntityID)
	dom := strings.ToLower(strings.TrimSpace(cfg.Domain))
	if dom == "" {
		dom = expectedDom
	} else if dom != expectedDom {
		return errorf(ErrorCodeInvalidArgument, "domain %q does not match target entity %q", dom, cfg.TargetEntityID)
	}
	svc := strings.ToLower(strings.TrimSpace(cfg.Service))
	if !IsValidDomain(dom) || !IsValidService(svc) {
		return errorf(ErrorCodeInvalidArgument, "direct_actuate requires valid domain and service")
	}
	if store != nil {
		if ent, err := store.GetEntity(ctx, cfg.TargetEntityID); err == nil {
			eff := EffectiveActuationHazard(&ent, svc, cfg.Data, comfortMinC, comfortMaxC)
			if IsHighHazard(eff) {
				return errorf(ErrorCodeSecurityControlRequired, "direct_actuate cannot target %s entity %q", eff, ent.EntityID)
			}
			if eff == HazardInformational {
				return errorf(ErrorCodeReadOnlyEntity, "direct_actuate cannot target informational entity %q", ent.EntityID)
			}
			return nil
		}
	}
	floor := DefaultHazardClass(dom, "")
	if IsHighHazard(floor) {
		return errorf(ErrorCodeSecurityControlRequired, "direct_actuate cannot target %s domain %q", floor, dom)
	}
	if floor == HazardInformational {
		return errorf(ErrorCodeReadOnlyEntity, "direct_actuate cannot target informational domain %q", dom)
	}
	if dom == "climate" && climateExceedsComfortBounds(svc, cfg.Data, comfortMinC, comfortMaxC) {
		return errorf(ErrorCodeSecurityControlRequired, "direct_actuate climate target exceeds comfort bounds")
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
		return errorf(ErrorCodeInvalidArgument, "too many predicates in rule")
	}
	if cond.Presence != "" && cond.Presence != PresenceHome && cond.Presence != PresenceAway && cond.Presence != PresenceUnknown {
		return errorf(ErrorCodeInvalidArgument, "presence filter must be home, away, or unknown")
	}
	if strings.TrimSpace(cond.LocalTimeBetween) != "" {
		if _, _, err := parseTimeWindow(cond.LocalTimeBetween); err != nil {
			return err
		}
	}
	if strings.TrimSpace(cond.Timezone) != "" {
		if _, err := time.LoadLocation(strings.TrimSpace(cond.Timezone)); err != nil {
			return errorf(ErrorCodeInvalidArgument, "invalid timezone in rule predicate")
		}
	}
	for i := range cond.Predicates {
		p := &cond.Predicates[i]
		if strings.TrimSpace(p.Field) == "" || len([]rune(p.Field)) > 128 {
			return errorf(ErrorCodeInvalidArgument, "predicate field must be between 1 and 128 characters")
		}
		if len([]rune(p.Value)) > 512 {
			return errorf(ErrorCodeInvalidArgument, "predicate value exceeds maximum length")
		}
		switch p.Op {
		case "eq", "neq", "contains", "exists":
		case "regex":
			if p.Value == "" || len(p.Value) > maxRuleRegexBytes {
				return errorf(ErrorCodeInvalidArgument, "regex predicate must be between 1 and 256 bytes")
			}
			if _, err := regexp.Compile(p.Value); err != nil {
				return wrapError(ErrorCodeInvalidArgument, "invalid regex in predicate", err)
			}
		case "lt", "lte", "gt", "gte":
			n, err := strconv.ParseFloat(strings.TrimSpace(p.Value), 64)
			if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
				return errorf(ErrorCodeInvalidArgument, "numeric predicate value must be finite")
			}
		default:
			return errorf(ErrorCodeInvalidArgument, "unsupported predicate operator %q", p.Op)
		}
	}
	return nil
}

func MatchRule(rule *RuleRecord, frame *AmbientEventFrame, presence PresenceKind, now time.Time) bool {
	if rule == nil || frame == nil || !rule.Enabled {
		return false
	}
	if rule.EventKind != "" && rule.EventKind != "*" && rule.EventKind != frame.EventKind {
		return false
	}
	if !matchEntityFilter(&rule.EntityFilter, frame) {
		return false
	}
	if rule.Predicate.Presence != "" && rule.Predicate.Presence != presence {
		return false
	}
	if strings.TrimSpace(rule.Predicate.LocalTimeBetween) != "" {
		if !inLocalTimeWindow(rule.Predicate.LocalTimeBetween, rule.Predicate.Timezone, now) {
			return false
		}
	}
	if len(rule.Predicate.Predicates) == 0 {
		return true
	}
	matchAny := rule.Predicate.Match == "any"
	for i := range rule.Predicate.Predicates {
		ok := evalPredicate(&rule.Predicate.Predicates[i], frame, presence)
		if matchAny && ok {
			return true
		}
		if !matchAny && !ok {
			return false
		}
	}
	return !matchAny
}

func matchEntityFilter(filter *RuleEntityFilter, frame *AmbientEventFrame) bool {
	if len(filter.EntityIDs) > 0 && !slices.Contains(filter.EntityIDs, frame.EntityID) {
		return false
	}
	if len(filter.Areas) > 0 && !slices.Contains(filter.Areas, frame.AreaID) {
		return false
	}
	if len(filter.Domains) > 0 && !slices.Contains(filter.Domains, frame.Domain) {
		return false
	}
	if len(filter.HazardClass) > 0 && !slices.Contains(filter.HazardClass, frame.HazardClass) {
		return false
	}
	return true
}

func evalPredicate(p *RulePredicate, frame *AmbientEventFrame, presence PresenceKind) bool {
	val, exists := resolveFrameField(p.Field, frame, presence)
	switch p.Op {
	case "exists":
		return exists
	case "eq":
		return exists && val == p.Value
	case "neq":
		return !exists || val != p.Value
	case "contains":
		return exists && strings.Contains(strings.ToLower(val), strings.ToLower(p.Value))
	case "prefix":
		return exists && strings.HasPrefix(val, p.Value)
	case "suffix":
		return exists && strings.HasSuffix(val, p.Value)
	case "regex":
		if !exists {
			return false
		}
		re, err := regexp.Compile(p.Value)
		if err != nil {
			return false
		}
		return re.MatchString(val)
	case "lt", "lte", "gt", "gte":
		if !exists {
			return false
		}
		lhs, err1 := strconv.ParseFloat(strings.TrimSpace(val), 64)
		rhs, err2 := strconv.ParseFloat(strings.TrimSpace(p.Value), 64)
		if err1 != nil || err2 != nil || math.IsNaN(lhs) || math.IsNaN(rhs) {
			return false
		}
		switch p.Op {
		case "lt":
			return lhs < rhs
		case "lte":
			return lhs <= rhs
		case "gt":
			return lhs > rhs
		case "gte":
			return lhs >= rhs
		}
	}
	return false
}

func resolveFrameField(field string, frame *AmbientEventFrame, presence PresenceKind) (string, bool) {
	trimmed := strings.TrimSpace(field)
	switch trimmed {
	case "node_id":
		return frame.NodeID, frame.NodeID != ""
	case "dedupe_key":
		return frame.DedupeKey, frame.DedupeKey != ""
	case "entity_id":
		return frame.EntityID, frame.EntityID != ""
	case "area_id":
		return frame.AreaID, frame.AreaID != ""
	case "domain":
		return frame.Domain, frame.Domain != ""
	case "event_kind":
		return frame.EventKind, frame.EventKind != ""
	case "old_state":
		return frame.OldState, frame.OldState != ""
	case "new_state", "state":
		return frame.NewState, frame.NewState != ""
	case "hazard_class":
		return string(frame.HazardClass), frame.HazardClass != ""
	case "presence":
		return string(presence), presence != ""
	default:
		if frame.Attributes == nil || trimmed == "" {
			return "", false
		}
		path := trimmed
		if stripped, ok := strings.CutPrefix(trimmed, "attr."); ok {
			path = stripped
		} else if stripped, ok := strings.CutPrefix(trimmed, "payload."); ok {
			path = stripped
		}
		if path == "" {
			return "", false
		}
		var cur any = frame.Attributes
		for part := range strings.SplitSeq(path, ".") {
			m, ok := cur.(map[string]any)
			if !ok {
				return "", false
			}
			next, found := m[part]
			if !found || next == nil {
				return "", false
			}
			cur = next
		}
		return fmt.Sprint(cur), true
	}
}

func parseTimeWindow(raw string) (startMin, endMin int, err error) {
	left, right, ok := strings.Cut(strings.TrimSpace(raw), "-")
	if !ok {
		return 0, 0, errorf(ErrorCodeInvalidArgument, "local_time_between must use HH:MM-HH:MM format")
	}
	startMin, err = parseHHMM(left)
	if err != nil {
		return 0, 0, err
	}
	endMin, err = parseHHMM(right)
	if err != nil {
		return 0, 0, err
	}
	return startMin, endMin, nil
}

func parseHHMM(raw string) (int, error) {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) != 5 || trimmed[2] != ':' {
		return 0, errorf(ErrorCodeInvalidArgument, "time must use HH:MM format")
	}
	h, err1 := strconv.Atoi(trimmed[:2])
	m, err2 := strconv.Atoi(trimmed[3:])
	if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, errorf(ErrorCodeInvalidArgument, "time must be between 00:00 and 23:59")
	}
	return h*60 + m, nil
}

func inLocalTimeWindow(window, tz string, now time.Time) bool {
	startMin, endMin, err := parseTimeWindow(window)
	if err != nil {
		return false
	}
	loc := time.UTC
	if strings.TrimSpace(tz) != "" {
		if loaded, loadErr := time.LoadLocation(strings.TrimSpace(tz)); loadErr == nil {
			loc = loaded
		}
	}
	local := now.In(loc)
	cur := local.Hour()*60 + local.Minute()
	if startMin <= endMin {
		return cur >= startMin && cur <= endMin
	}
	return cur >= startMin || cur <= endMin
}
