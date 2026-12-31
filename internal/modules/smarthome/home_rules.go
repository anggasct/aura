package smarthome

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/trigger"
)

const (
	maxHomeRuleActions      = 5
	minDurationHoldSeconds  = 5
	maxDurationHoldSeconds  = 86400
	maxSolarOffsetMinutes   = 120
	scheduleWindowSeconds   = 60
	loopBreakerMaxHopDepth  = 3
	loopBreakerMaxFirings   = 5
	loopBreakerWindow       = 60 * time.Second
	defaultOverrideCooldown = 1800
)

func ValidateHomeRule(ctx context.Context, rule *HomeRule, store *SQLiteStore, comfortMinC, comfortMaxC float64) error {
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
	if rule.OverrideCooldownSeconds < 0 || rule.OverrideCooldownSeconds > 86400 {
		return errorf(ErrorCodeInvalidArgument, "override_cooldown_seconds must be between 0 and 86400")
	}

	if err := validateHomeRuleTrigger(rule); err != nil {
		return err
	}
	if err := validateHomeRuleConditions(&rule.Conditions); err != nil {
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
	if len(rule.Actions) == 0 || len(rule.Actions) > maxHomeRuleActions {
		return errorf(ErrorCodeInvalidArgument, "rule must specify between 1 and %d actions", maxHomeRuleActions)
	}
	for i := range rule.Actions {
		if err := validateHomeRuleAction(ctx, &rule.Actions[i], store, comfortMinC, comfortMaxC); err != nil {
			return err
		}
	}
	if rule.UrgentNightRing {
		if err := validateUrgentNightRing(ctx, rule, store); err != nil {
			return err
		}
	}
	return nil
}

func validateHomeRuleTrigger(rule *HomeRule) error {
	switch rule.TriggerKind {
	case TriggerKindStateChanged, TriggerKindAmbientEvent:
		return nil
	case TriggerKindDurationHold:
		if !IsValidEntityID(rule.TriggerConfig.EntityID) {
			return errorf(ErrorCodeInvalidArgument, "duration_hold trigger requires a valid entity_id")
		}
		if rule.TriggerConfig.DurationSeconds < minDurationHoldSeconds || rule.TriggerConfig.DurationSeconds > maxDurationHoldSeconds {
			return errorf(ErrorCodeInvalidArgument, "duration_seconds must be between 5 and 86400")
		}
		op := strings.TrimSpace(rule.TriggerConfig.Op)
		if op == "" {
			op = "eq"
		}
		switch op {
		case "eq", "neq", "contains", "exists", "lt", "lte", "gt", "gte":
		default:
			return errorf(ErrorCodeInvalidArgument, "unsupported duration_hold operator %q", op)
		}
		return nil
	case TriggerKindSolar:
		ev := strings.ToLower(strings.TrimSpace(rule.TriggerConfig.SolarEvent))
		if ev != "sunrise" && ev != "sunset" {
			return errorf(ErrorCodeInvalidArgument, "solar_event must be sunrise or sunset")
		}
		if rule.TriggerConfig.OffsetMinutes < -maxSolarOffsetMinutes || rule.TriggerConfig.OffsetMinutes > maxSolarOffsetMinutes {
			return errorf(ErrorCodeInvalidArgument, "solar offset_minutes must be between -120 and 120")
		}
		if tz := strings.TrimSpace(rule.TriggerConfig.Timezone); tz != "" {
			if _, err := time.LoadLocation(tz); err != nil {
				return errorf(ErrorCodeInvalidArgument, "invalid timezone in solar trigger")
			}
		}
		return nil
	case TriggerKindSchedule:
		if _, err := parseHHMM(rule.TriggerConfig.TimeOfDay); err != nil {
			return errorf(ErrorCodeInvalidArgument, "schedule time_of_day must use HH:MM format")
		}
		for _, day := range rule.TriggerConfig.DaysOfWeek {
			if day < 0 || day > 6 {
				return errorf(ErrorCodeInvalidArgument, "days_of_week entries must be between 0 (Sunday) and 6 (Saturday)")
			}
		}
		if tz := strings.TrimSpace(rule.TriggerConfig.Timezone); tz != "" {
			if _, err := time.LoadLocation(tz); err != nil {
				return errorf(ErrorCodeInvalidArgument, "invalid timezone in schedule trigger")
			}
		}
		return nil
	default:
		return errorf(ErrorCodeInvalidArgument, "unsupported trigger_kind %q", rule.TriggerKind)
	}
}

func validateHomeRuleConditions(cond *HomeRuleConditions) error {
	if cond == nil {
		return nil
	}
	base := &RuleCondition{
		Match:            cond.Match,
		Predicates:       cond.Predicates,
		Presence:         cond.Presence,
		LocalTimeBetween: cond.LocalTimeBetween,
		Timezone:         cond.Timezone,
	}
	if err := validateRuleCondition(base); err != nil {
		return err
	}
	if len(cond.CrossEntities) > maxRulePredicates {
		return errorf(ErrorCodeInvalidArgument, "too many cross-entity conditions")
	}
	for i := range cond.CrossEntities {
		ce := &cond.CrossEntities[i]
		if !IsValidEntityID(ce.EntityID) {
			return errorf(ErrorCodeInvalidArgument, "cross-entity condition requires valid entity_id")
		}
		switch ce.Op {
		case "eq", "neq", "contains", "exists", "lt", "lte", "gt", "gte":
		default:
			return errorf(ErrorCodeInvalidArgument, "unsupported cross-entity operator %q", ce.Op)
		}
	}
	return nil
}

func validateHomeRuleAction(ctx context.Context, act *HomeRuleAction, store *SQLiteStore, comfortMinC, comfortMaxC float64) error {
	switch act.ActionKind {
	case ActionKindNoop:
		return nil
	case ActionKindDirectNotify:
		if len([]rune(act.ActionConfig.Message)) > maxRuleMsgRunes {
			return errorf(ErrorCodeInvalidArgument, "notification message exceeds maximum length")
		}
		if p := strings.TrimSpace(act.ActionConfig.Priority); p != "" && p != PriorityInfo && p != PriorityWarning && p != PriorityUrgent {
			return errorf(ErrorCodeInvalidArgument, "priority must be info, warning, or urgent")
		}
		return nil
	case ActionKindEscalateTurn:
		if len([]rune(act.ActionConfig.JudgePrompt)) > 2048 {
			return errorf(ErrorCodeInvalidArgument, "judge_prompt exceeds maximum length")
		}
		return nil
	case ActionKindDirectActuate:
		if strings.EqualFold(strings.TrimSpace(act.TargetSource), "ambient") || strings.TrimSpace(act.TargetNodeID) != "" {
			if strings.TrimSpace(act.TargetNodeID) == "" || strings.TrimSpace(act.ActuatorID) == "" || strings.TrimSpace(act.ActuatorAction) == "" {
				return errorf(ErrorCodeInvalidArgument, "ambient direct_actuate requires target_node_id, actuator_id, and actuator_action")
			}
			return nil
		}
		return validateDirectActuateTarget(ctx, &act.ActionConfig, store, comfortMinC, comfortMaxC)
	default:
		return errorf(ErrorCodeInvalidArgument, "action_kind must be noop, direct_notify, direct_actuate, or escalate_turn")
	}
}

func validateUrgentNightRing(ctx context.Context, rule *HomeRule, store *SQLiteStore) error {
	checkEntity := func(entityID string) bool {
		if !IsValidEntityID(entityID) || store == nil {
			return false
		}
		ent, err := store.GetEntity(ctx, entityID)
		if err != nil {
			return false
		}
		switch strings.ToLower(ent.Domain) {
		case "alarm_control_panel", "lock":
			return true
		case "cover":
			return IsHighHazard(ent.HazardFloor)
		case "binary_sensor":
			switch strings.ToLower(ent.DeviceClass) {
			case "moisture", "smoke", "gas", "safety", "tamper":
				return true
			}
			return false
		default:
			return false
		}
	}

	if rule.TriggerKind == TriggerKindDurationHold {
		if checkEntity(rule.TriggerConfig.EntityID) {
			return nil
		}
		return errorf(ErrorCodeInvalidArgument, "urgent_night_ring is permitted only for safety sensor, alarm, lock, or security cover triggers")
	}
	if len(rule.TriggerConfig.EntityFilter.EntityIDs) > 0 {
		for _, eid := range rule.TriggerConfig.EntityFilter.EntityIDs {
			if !checkEntity(eid) {
				return errorf(ErrorCodeInvalidArgument, "urgent_night_ring is permitted only for safety sensor, alarm, lock, or security cover triggers")
			}
		}
		return nil
	}
	if len(rule.TriggerConfig.EntityFilter.Domains) > 0 {
		for _, dom := range rule.TriggerConfig.EntityFilter.Domains {
			switch strings.ToLower(strings.TrimSpace(dom)) {
			case "alarm_control_panel", "lock":
			default:
				return errorf(ErrorCodeInvalidArgument, "urgent_night_ring is permitted only for safety sensor, alarm, lock, or security cover triggers")
			}
		}
		return nil
	}
	if rule.TriggerConfig.EventKind == EventKindLeak {
		return nil
	}
	return errorf(ErrorCodeInvalidArgument, "urgent_night_ring is permitted only for safety sensor, alarm, lock, or security cover triggers")
}

func (s *Service) UpsertHomeRule(ctx context.Context, rule *HomeRule) (HomeRule, error) {
	if s == nil || s.store == nil {
		return HomeRule{}, errorf(ErrorCodeUnavailable, "smarthome service is unavailable")
	}
	if rule == nil {
		return HomeRule{}, errorf(ErrorCodeInvalidArgument, "rule must not be nil")
	}
	cfg := s.Config()
	if err := ValidateHomeRule(ctx, rule, s.store, cfg.ComfortTempMinC, cfg.ComfortTempMaxC); err != nil {
		return HomeRule{}, err
	}
	saved, err := s.store.UpsertHomeRule(ctx, rule, s.now().UTC())
	if err != nil {
		return HomeRule{}, err
	}
	s.emitHomeEvent(&HomeEvent{Kind: "rule_updated", RuleID: saved.ID})
	return saved, nil
}

func (s *Service) ResumeHomeRule(ctx context.Context, ruleID string) (HomeRule, error) {
	if s == nil || s.store == nil {
		return HomeRule{}, errorf(ErrorCodeUnavailable, "smarthome service is unavailable")
	}
	saved, err := s.store.ResumeHomeRule(ctx, ruleID, s.now().UTC())
	if err != nil {
		return HomeRule{}, err
	}
	s.loopMu.Lock()
	delete(s.loopFirings, saved.ID)
	s.loopMu.Unlock()
	s.emitHomeEvent(&HomeEvent{Kind: "rule_updated", RuleID: saved.ID})
	return saved, nil
}

func (s *Service) evaluateHomeRulesForStateChange(ctx context.Context, ent *EntityRecord, frame *AmbientEventFrame, presence PresenceKind, hopDepth int, now time.Time) (outcome EventOutcome, firedRuleID string, matched bool, err error) {
	rules, err := s.store.ListHomeRules(ctx, true, "")
	if err != nil {
		return OutcomeDropped, "", false, err
	}

	s.updateDurationHoldTimers(ctx, rules, ent, frame, now)

	bestOutcome := OutcomeNoop
	firedRuleID = ""
	matchedAny := false
	for i := range rules {
		rule := &rules[i]
		if rule.TriggerKind != TriggerKindStateChanged {
			continue
		}
		if !matchHomeRuleStateTrigger(rule, frame) {
			continue
		}
		condOK, skipReason := s.evalHomeRuleConditions(ctx, &rule.Conditions, frame, presence, now)
		if !condOK {
			if skipReason != "" {
				_ = s.store.UpdateHomeRuleSkipReason(ctx, rule.ID, skipReason, now)
			}
			continue
		}
		if strings.TrimSpace(rule.ScriptSkillRef) != "" {
			triggered, scriptErr := s.evalHomeRuleScript(ctx, rule, frame, now)
			if scriptErr != nil {
				return OutcomeDropped, rule.ID, true, scriptErr
			}
			if !triggered {
				continue
			}
		}
		matchedAny = true
		if rule.DebounceSeconds > 0 && !s.passDebounce(rule.ID, time.Duration(rule.DebounceSeconds)*time.Second, now) {
			if rule.StopOnMatch {
				return OutcomeNoop, rule.ID, true, nil
			}
			continue
		}

		if s.checkAndTripLoopBreaker(ctx, rule, hopDepth, now) {
			if rule.StopOnMatch {
				return OutcomeNoop, rule.ID, true, nil
			}
			continue
		}

		claimed, claimErr := s.store.ClaimHomeRuleCooldown(ctx, rule.ID, time.Duration(rule.CooldownSeconds)*time.Second, now)
		if claimErr != nil {
			return OutcomeDropped, rule.ID, true, claimErr
		}
		if !claimed {
			if rule.StopOnMatch {
				return OutcomeNoop, rule.ID, true, nil
			}
			continue
		}

		outcome, skipReason, execErr := s.executeHomeRuleActions(ctx, rule, frame, presence, hopDepth, now)
		if execErr != nil {
			_ = s.store.UpdateHomeRuleOutcome(ctx, rule.ID, string(OutcomeDropped), skipReason, now)
			return OutcomeDropped, rule.ID, true, execErr
		}
		_ = s.store.UpdateHomeRuleOutcome(ctx, rule.ID, string(outcome), skipReason, now)
		if outcomeRank(outcome) > outcomeRank(bestOutcome) {
			bestOutcome = outcome
		}
		firedRuleID = rule.ID
		if rule.StopOnMatch {
			return bestOutcome, firedRuleID, true, nil
		}
	}
	return bestOutcome, firedRuleID, matchedAny, nil
}

func (s *Service) updateDurationHoldTimers(ctx context.Context, rules []HomeRule, ent *EntityRecord, frame *AmbientEventFrame, now time.Time) {
	if ent == nil || frame == nil {
		return
	}
	for i := range rules {
		rule := &rules[i]
		if rule.TriggerKind != TriggerKindDurationHold || rule.TriggerConfig.EntityID != ent.EntityID {
			continue
		}
		matched := evalDurationHoldPredicate(&rule.TriggerConfig, frame.NewState)
		if !matched {
			_ = s.store.DeletePendingTimer(ctx, rule.ID, ent.EntityID)
			continue
		}
		condHash := durationHoldConditionHash(rule.ID, ent.EntityID, &rule.TriggerConfig)
		due := now.UTC().Add(time.Duration(rule.TriggerConfig.DurationSeconds) * time.Second)
		_ = s.store.UpsertPendingTimer(ctx, &PendingTimer{
			RuleID:        rule.ID,
			EntityID:      ent.EntityID,
			ConditionHash: condHash,
			StartedAt:     now.UTC(),
			DueAt:         due,
		})
	}
}

func evalDurationHoldPredicate(cfg *HomeRuleTriggerConfig, stateVal string) bool {
	op := strings.TrimSpace(cfg.Op)
	if op == "" {
		op = "eq"
	}
	return evalValueOp(op, stateVal, cfg.Value)
}

func evalValueOp(op, actual, expected string) bool {
	switch op {
	case "exists":
		return actual != ""
	case "eq":
		return actual == expected
	case "neq":
		return actual != expected
	case "contains":
		return strings.Contains(strings.ToLower(actual), strings.ToLower(expected))
	case "lt", "lte", "gt", "gte":
		lhs, err1 := strconv.ParseFloat(strings.TrimSpace(actual), 64)
		rhs, err2 := strconv.ParseFloat(strings.TrimSpace(expected), 64)
		if err1 != nil || err2 != nil || math.IsNaN(lhs) || math.IsNaN(rhs) {
			return false
		}
		switch op {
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

func durationHoldConditionHash(ruleID, entityID string, cfg *HomeRuleTriggerConfig) string {
	raw := fmt.Sprintf("%s|%s|%s|%s|%d", ruleID, entityID, cfg.Op, cfg.Value, cfg.DurationSeconds)
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func matchHomeRuleStateTrigger(rule *HomeRule, frame *AmbientEventFrame) bool {
	if rule == nil || frame == nil || !rule.Enabled {
		return false
	}
	ek := strings.TrimSpace(rule.TriggerConfig.EventKind)
	if ek != "" && ek != "*" && ek != frame.EventKind {
		return false
	}
	return matchEntityFilter(&rule.TriggerConfig.EntityFilter, frame)
}

func (s *Service) evalHomeRuleConditions(ctx context.Context, cond *HomeRuleConditions, frame *AmbientEventFrame, presence PresenceKind, now time.Time) (ok bool, skipReason string) {
	if cond == nil {
		return true, ""
	}
	if cond.Presence != "" && cond.Presence != presence {
		return false, "presence_mismatch"
	}
	if strings.TrimSpace(cond.LocalTimeBetween) != "" {
		if !inLocalTimeWindow(cond.LocalTimeBetween, cond.Timezone, now) {
			return false, "outside_time_window"
		}
	}
	for i := range cond.CrossEntities {
		ce := &cond.CrossEntities[i]
		ent, err := s.store.GetEntity(ctx, ce.EntityID)
		if err != nil || ent.Status != EntityStatusAllowed || !ent.Available || !ent.MissingSince.IsZero() {
			return false, "condition_entity_unavailable"
		}
		if !evalValueOp(ce.Op, ent.LastState, ce.Value) {
			return false, "cross_entity_mismatch"
		}
	}
	if len(cond.Predicates) == 0 || frame == nil {
		return true, ""
	}
	matchAny := cond.Match == "any"
	for i := range cond.Predicates {
		ok := evalPredicate(&cond.Predicates[i], frame, presence)
		if matchAny && ok {
			return true, ""
		}
		if !matchAny && !ok {
			return false, ""
		}
	}
	return !matchAny, ""
}

func (s *Service) evalHomeRuleScript(ctx context.Context, rule *HomeRule, frame *AmbientEventFrame, now time.Time) (bool, error) {
	if !s.scriptSandboxEnabled() {
		return false, errorf(ErrorCodeCapabilityUnavailable, "sandboxed trigger scripts are unavailable on this platform")
	}
	if s.scripts == nil {
		return false, errorf(ErrorCodeCapabilityUnavailable, "trigger script runner is not configured")
	}
	scriptIn, marshalErr := json.Marshal(frame)
	if marshalErr != nil {
		return false, marshalErr
	}
	outcome := s.scripts.Evaluate(ctx, &trigger.Spec{
		SkillID:      rule.ScriptSkillRef,
		Script:       rule.ScriptRelPath,
		ScriptSHA256: rule.ScriptSHA256,
		Mode:         trigger.ModeDirectBroadcast,
	}, &trigger.Input{
		Source:    "smart_home",
		ID:        rule.ID,
		EventID:   frame.DedupeKey,
		EventType: frame.EventKind,
		Timestamp: now,
		Body:      scriptIn,
	})
	if outcome.Status == trigger.StatusScriptFailed {
		return false, errorf(ErrorCodeUnavailable, "trigger script failed: %s", outcome.ErrorCode)
	}
	return outcome.Status == trigger.StatusTriggered, nil
}

func (s *Service) checkAndTripLoopBreaker(ctx context.Context, rule *HomeRule, hopDepth int, now time.Time) bool {
	tripped := hopDepth > loopBreakerMaxHopDepth
	if !tripped {
		s.loopMu.Lock()
		cutoff := now.Add(-loopBreakerWindow)
		times := s.loopFirings[rule.ID]
		kept := times[:0]
		for _, ts := range times {
			if ts.After(cutoff) {
				kept = append(kept, ts)
			}
		}
		kept = append(kept, now)
		s.loopFirings[rule.ID] = kept
		if len(kept) > loopBreakerMaxFirings {
			tripped = true
		}
		s.loopMu.Unlock()
	}
	if !tripped {
		return false
	}

	pausedNow, err := s.store.PauseHomeRule(ctx, rule.ID, "loop_detected", now)
	if err != nil || !pausedNow {
		return true
	}
	s.emitHomeEvent(&HomeEvent{Kind: "rule_updated", RuleID: rule.ID})
	if s.notifier != nil {
		dest := s.resolveDestination(ctx, "")
		if dest != "" {
			tripEpoch := now.UTC().Truncate(loopBreakerWindow).Unix()
			_, _ = s.notifier.Notify(ctx, &NotifyRequest{
				IdempotencyKey:   fmt.Sprintf("smarthome:loop_detected:%s:%d", rule.ID, tripEpoch),
				Priority:         PriorityWarning,
				DestinationAlias: dest,
				Title:            "Smart home rule paused to stop a loop",
				Body:             fmt.Sprintf("Rule %q was paused automatically after triggering too many times in a row. Review and resume it on the Smart Home page.", SanitizeUntrustedText(rule.Name, 80)),
				Tainted:          false,
			})
		}
	}
	return true
}

func (s *Service) executeHomeRuleActions(ctx context.Context, rule *HomeRule, frame *AmbientEventFrame, presence PresenceKind, hopDepth int, now time.Time) (EventOutcome, string, error) {
	bestOutcome := OutcomeNoop
	skipReason := ""
	for idx := range rule.Actions {
		act := &rule.Actions[idx]
		out, reason, err := s.executeSingleHomeRuleAction(ctx, rule, idx, act, frame, presence, hopDepth, now, false)
		if err != nil {
			return OutcomeDropped, reason, err
		}
		if reason != "" {
			skipReason = reason
		}
		if outcomeRank(out) > outcomeRank(bestOutcome) {
			bestOutcome = out
		}
	}
	return bestOutcome, skipReason, nil
}

func (s *Service) executeSingleHomeRuleAction(ctx context.Context, rule *HomeRule, actionIdx int, act *HomeRuleAction, frame *AmbientEventFrame, presence PresenceKind, hopDepth int, now time.Time, bypassOverride bool) (EventOutcome, string, error) {
	switch act.ActionKind {
	case ActionKindNoop:
		return OutcomeNoop, "", nil
	case ActionKindDirectNotify:
		priority := strings.TrimSpace(act.ActionConfig.Priority)
		if priority == "" {
			priority = PriorityInfo
		}
		if rule.UrgentNightRing || (frame != nil && IsHighHazard(frame.HazardClass) && presence == PresenceAway) {
			priority = PriorityUrgent
		}
		title := SanitizeUntrustedText(act.ActionConfig.Title, 128)
		if title == "" {
			if frame != nil && frame.EntityID != "" {
				title = "Home alert: " + frame.EntityID
			} else {
				title = "Home alert: " + SanitizeUntrustedText(rule.Name, 80)
			}
		}
		body := SanitizeUntrustedText(act.ActionConfig.Message, 512)
		if body == "" && frame != nil {
			body = fmt.Sprintf("%s changed from %s to %s", frame.EntityID, frame.OldState, frame.NewState)
		}
		dedupeSuffix := now.UTC().Format("20060102150405")
		if frame != nil && frame.DedupeKey != "" {
			dedupeSuffix = frame.DedupeKey
		}
		if s.notifier != nil {
			dest := s.resolveDestination(ctx, act.ActionConfig.DestinationAlias)
			if dest != "" {
				_, err := s.notifier.Notify(ctx, &NotifyRequest{
					IdempotencyKey:   fmt.Sprintf("smarthome:rule:%s:%d:%s", rule.ID, actionIdx, dedupeSuffix),
					Priority:         priority,
					DestinationAlias: dest,
					Title:            title,
					Body:             body,
					Tainted:          true,
				})
				if err != nil {
					return OutcomeDropped, "", err
				}
			}
		}
		return OutcomeNotified, "", nil
	case ActionKindDirectActuate:
		if strings.EqualFold(strings.TrimSpace(act.TargetSource), "ambient") || strings.TrimSpace(act.TargetNodeID) != "" {
			return s.executeAmbientDirectActuate(ctx, rule, actionIdx, act, frame, now)
		}
		return s.executeHomeDirectActuate(ctx, rule, actionIdx, act, frame, hopDepth, now, bypassOverride)
	case ActionKindEscalateTurn:
		isUrgent := rule.UrgentNightRing || act.ActionConfig.Priority == PriorityUrgent
		if frame != nil && IsHighHazard(frame.HazardClass) {
			isUrgent = true
		}
		legacyRule := legacyFromHomeRule(rule)
		legacyRule.ActionConfig = act.ActionConfig
		if frame == nil {
			frame = &AmbientEventFrame{
				NodeID:      DefaultNodeID,
				EntityID:    rule.TriggerConfig.EntityID,
				EventKind:   string(rule.TriggerKind),
				DedupeKey:   fmt.Sprintf("%s:%d:%d", rule.ID, actionIdx, now.UTC().Unix()),
				OccurredAt:  now.UTC(),
				Untrusted:   true,
				HazardClass: HazardReversibleEnv,
			}
		}
		if err := s.runEscalation(ctx, &legacyRule, frame, presence, isUrgent, now); err != nil {
			return OutcomeEscalated, "", err
		}
		return OutcomeEscalated, "", nil
	default:
		return OutcomeDropped, "", errorf(ErrorCodeInvalidArgument, "unsupported rule action %q", act.ActionKind)
	}
}

func (s *Service) executeAmbientDirectActuate(ctx context.Context, rule *HomeRule, actionIdx int, act *HomeRuleAction, frame *AmbientEventFrame, now time.Time) (EventOutcome, string, error) {
	if s.haltGate != nil {
		halted, err := s.haltGate.IsHalted(ctx, rule.OwnerID)
		if err != nil || halted {
			return OutcomeDropped, "constitution_halted", errorf(ErrorCodeConstitutionHalted, "smart home direct_actuate blocked: owner constitution is halted")
		}
	}
	if s.ambientActuator == nil {
		return OutcomeDropped, "ambient_unavailable", errorf(ErrorCodeUnavailable, "ambient actuator port is not wired")
	}
	dedupeSuffix := strconv.FormatInt(now.UTC().UnixNano(), 10)
	if frame != nil && frame.DedupeKey != "" {
		dedupeSuffix = frame.DedupeKey
	}
	idemKey := fmt.Sprintf("home_rule:ambient:%s:%d:%s", rule.ID, actionIdx, dedupeSuffix)
	_, err := s.ambientActuator.DirectActuate(ctx, rule.OwnerID, act.TargetNodeID, act.ActuatorID, act.ActuatorAction, act.ActuatorParams, idemKey)
	if err != nil {
		return OutcomeDropped, "", err
	}
	return OutcomeActuated, "", nil
}

func (s *Service) executeHomeDirectActuate(ctx context.Context, rule *HomeRule, actionIdx int, act *HomeRuleAction, frame *AmbientEventFrame, hopDepth int, now time.Time, bypassOverride bool) (EventOutcome, string, error) {
	if s.haltGate != nil {
		halted, err := s.haltGate.IsHalted(ctx, principal.OwnerID)
		// Only reversible comfort devices get past the hazard check below.
		if err != nil || (halted && (s.keepRulesWhilePaused == nil || !s.keepRulesWhilePaused(ctx))) {
			return OutcomeDropped, "constitution_halted", errorf(ErrorCodeConstitutionHalted, "smart home direct_actuate blocked: Aura is stopped")
		}
	}
	cfg := s.Config()
	targetID := act.ActionConfig.TargetEntityID
	target, err := s.store.GetEntity(ctx, targetID)
	if err != nil {
		return OutcomeDropped, "", err
	}
	if target.Status != EntityStatusAllowed || target.AccessMode != AccessModeControl {
		return OutcomeDropped, "", errorf(ErrorCodeEntityNotAllowed, "target entity %q is not allowed for control", targetID)
	}
	dom := strings.ToLower(strings.TrimSpace(act.ActionConfig.Domain))
	if dom == "" {
		dom = target.Domain
	} else if dom != target.Domain {
		return OutcomeDropped, "", errorf(ErrorCodeInvalidArgument, "domain %q does not match entity %q", dom, target.EntityID)
	}
	svc := strings.ToLower(strings.TrimSpace(act.ActionConfig.Service))
	effHazard := EffectiveActuationHazard(&target, svc, act.ActionConfig.Data, cfg.ComfortTempMinC, cfg.ComfortTempMaxC)
	if IsHighHazard(effHazard) {
		return OutcomeDropped, "", errorf(ErrorCodeSecurityControlRequired, "direct_actuate cannot actuate %s entity %q", effHazard, targetID)
	}
	if effHazard != HazardReversibleEnv {
		return OutcomeDropped, "", errorf(ErrorCodeReadOnlyEntity, "direct_actuate requires reversible_env entity %q", targetID)
	}

	if !bypassOverride {
		if ov, overridden, ovErr := s.store.GetActiveOverride(ctx, targetID, now); ovErr == nil && overridden {
			return OutcomeNoop, "manual_override_until:" + ov.OverrideUntil.UTC().Format(time.RFC3339), nil
		}
	}

	call := &ServiceCall{
		Domain:   dom,
		Service:  svc,
		EntityID: targetID,
		Data:     act.ActionConfig.Data,
	}
	dedupeSuffix := strconv.FormatInt(now.UTC().UnixNano(), 10)
	if frame != nil && frame.DedupeKey != "" {
		dedupeSuffix = frame.DedupeKey
	}
	idemKey := fmt.Sprintf("smarthome:direct_actuate:%s:%d:%s", rule.ID, actionIdx, dedupeSuffix)

	bridge := s.Bridge()
	if bridge == nil {
		return OutcomeDropped, "bridge_offline", errorf(ErrorCodeBridgeOffline, "home assistant bridge is unavailable")
	}

	if s.effects != nil {
		sessionID := "smarthome:direct_actuate"
		if s.sessions != nil {
			if err := s.sessions.EnsureSession(ctx, sessionID); err != nil {
				return OutcomeDropped, "", err
			}
		}
		reqRaw, marshalErr := json.Marshal(call)
		if marshalErr != nil {
			return OutcomeDropped, "", marshalErr
		}
		provider := &directActuateProvider{service: s, call: call, ruleID: rule.ID, hopDepth: hopDepth + 1}
		intent, execErr := s.effects.Execute(ctx, &effect.PrepareRequest{
			SessionID:      sessionID,
			IdempotencyKey: idemKey,
			Provider:       ProviderNameDirectActuate,
			Operation:      OperationNameDirectActuate,
			Classification: effect.ClassificationEffectful,
			Request:        reqRaw,
			EventKind:      effect.EventKindChannelRequested,
		}, provider)
		if execErr != nil {
			s.metrics.IncActuation(OperationNameDirectActuate, effHazard, "error")
			return OutcomeDropped, "", execErr
		}
		if intent.State == effect.StateFailed {
			s.metrics.IncActuation(OperationNameDirectActuate, effHazard, "failed")
			return OutcomeDropped, "", errorf(ErrorCodePreEffectRefused, "direct_actuate failed: %s", intent.SafeErrorCode)
		}
		if intent.State == effect.StateUnknown {
			s.metrics.IncActuation(OperationNameDirectActuate, effHazard, "unknown")
			return OutcomeActuated, "", nil
		}
		s.metrics.IncActuation(OperationNameDirectActuate, effHazard, "succeeded")
		return OutcomeActuated, "", nil
	}

	if err := s.recordPreCallReceipt(ctx, idemKey, OperationNameDirectActuate, call, now); err != nil {
		return OutcomeDropped, "", err
	}
	states, err := bridge.CallService(ctx, call)
	if err != nil {
		s.metrics.IncActuation(OperationNameDirectActuate, effHazard, "error")
		return OutcomeDropped, "", err
	}
	s.recordAuraContextFromStates(states, call.EntityID, contextOriginAuraRule, rule.ID, hopDepth+1, now)
	s.metrics.IncActuation(OperationNameDirectActuate, effHazard, "succeeded")
	return OutcomeActuated, "", nil
}

func (s *Service) TickRules(ctx context.Context, now time.Time) error {
	if s == nil || s.store == nil {
		return errorf(ErrorCodeUnavailable, "smarthome service is unavailable")
	}
	nowUTC := now.UTC()
	presence := s.CurrentPresence(ctx).Status
	online := s.BridgeStatus().Online

	if online {
		dueTimers, err := s.store.ListDuePendingTimers(ctx, nowUTC)
		if err == nil {
			for i := range dueTimers {
				pt := &dueTimers[i]
				s.firePendingTimer(ctx, pt, presence, nowUTC)
			}
		}
	}

	meta, _, _ := s.store.GetConnectionMeta(ctx)
	solarRules, err := s.store.ListHomeRules(ctx, true, TriggerKindSolar)
	if err == nil {
		for i := range solarRules {
			s.evaluateClockRule(ctx, &solarRules[i], &meta, presence, online, nowUTC)
		}
	}
	schedRules, err := s.store.ListHomeRules(ctx, true, TriggerKindSchedule)
	if err == nil {
		for i := range schedRules {
			s.evaluateClockRule(ctx, &schedRules[i], &meta, presence, online, nowUTC)
		}
	}
	return nil
}

func (s *Service) firePendingTimer(ctx context.Context, pt *PendingTimer, presence PresenceKind, now time.Time) {
	rule, err := s.store.GetHomeRule(ctx, pt.RuleID)
	if err != nil || !rule.Enabled {
		_ = s.store.DeletePendingTimer(ctx, pt.RuleID, pt.EntityID)
		return
	}
	ent, err := s.store.GetEntity(ctx, pt.EntityID)
	if err != nil || ent.Status != EntityStatusAllowed || !ent.Available || !ent.MissingSince.IsZero() {
		_ = s.store.DeletePendingTimer(ctx, pt.RuleID, pt.EntityID)
		return
	}
	if !evalDurationHoldPredicate(&rule.TriggerConfig, ent.LastState) {
		_ = s.store.DeletePendingTimer(ctx, pt.RuleID, pt.EntityID)
		return
	}
	_ = s.store.DeletePendingTimer(ctx, pt.RuleID, pt.EntityID)

	frame := &AmbientEventFrame{
		NodeID:      DefaultNodeID,
		EntityID:    ent.EntityID,
		AreaID:      ent.AreaID,
		Domain:      ent.Domain,
		HazardClass: ent.HazardClass,
		EventKind:   string(TriggerKindDurationHold),
		NewState:    ent.LastState,
		DedupeKey:   fmt.Sprintf("timer:%s:%s:%d", rule.ID, ent.EntityID, pt.DueAt.UTC().Unix()),
		OccurredAt:  now,
		Untrusted:   true,
	}
	condOK, skipReason := s.evalHomeRuleConditions(ctx, &rule.Conditions, frame, presence, now)
	if !condOK {
		if skipReason != "" {
			_ = s.store.UpdateHomeRuleSkipReason(ctx, rule.ID, skipReason, now)
		}
		return
	}
	if s.checkAndTripLoopBreaker(ctx, &rule, 0, now) {
		return
	}
	claimed, claimErr := s.store.ClaimHomeRuleCooldown(ctx, rule.ID, time.Duration(rule.CooldownSeconds)*time.Second, now)
	if claimErr != nil || !claimed {
		return
	}
	outcome, skip, execErr := s.executeHomeRuleActions(ctx, &rule, frame, presence, 0, now)
	if execErr != nil {
		_ = s.store.UpdateHomeRuleOutcome(ctx, rule.ID, string(OutcomeDropped), skip, now)
		return
	}
	_ = s.store.UpdateHomeRuleOutcome(ctx, rule.ID, string(outcome), skip, now)
}

func (s *Service) evaluateClockRule(ctx context.Context, rule *HomeRule, meta *ConnectionMeta, presence PresenceKind, online bool, now time.Time) {
	loc := resolveRuleLocation(rule.TriggerConfig.Timezone, meta)
	localNow := now.In(loc)

	var targetTime time.Time
	switch rule.TriggerKind {
	case TriggerKindSolar:
		if meta == nil || meta.HALatitude == nil || meta.HALongitude == nil {
			return
		}
		var best time.Time
		var bestAbs time.Duration
		found := false
		for _, dayOffset := range []int{-1, 0, 1} {
			cand, ok := ComputeSolarTime(localNow.AddDate(0, 0, dayOffset), *meta.HALatitude, *meta.HALongitude, loc, rule.TriggerConfig.SolarEvent)
			if !ok {
				continue
			}
			cand = cand.Add(time.Duration(rule.TriggerConfig.OffsetMinutes) * time.Minute)
			d := now.Sub(cand)
			if d < 0 {
				d = -d
			}
			if !found || d < bestAbs {
				best = cand
				bestAbs = d
				found = true
			}
		}
		if !found {
			return
		}
		targetTime = best
	case TriggerKindSchedule:
		if len(rule.TriggerConfig.DaysOfWeek) > 0 && !slices.Contains(rule.TriggerConfig.DaysOfWeek, int(localNow.Weekday())) {
			return
		}
		mins, err := parseHHMM(rule.TriggerConfig.TimeOfDay)
		if err != nil {
			return
		}
		y, m, d := localNow.Date()
		targetTime = time.Date(y, m, d, mins/60, mins%60, 0, 0, loc)
	default:
		return
	}

	diff := now.Sub(targetTime)
	if diff > scheduleWindowSeconds*time.Second {
		if rule.LastRunAt.IsZero() || rule.LastRunAt.Before(targetTime.Add(-scheduleWindowSeconds*time.Second)) {
			if rule.LastSkipReason != "missed_while_offline" {
				_ = s.store.UpdateHomeRuleSkipReason(ctx, rule.ID, "missed_while_offline", now)
			}
		}
		return
	}
	if diff < -scheduleWindowSeconds*time.Second {
		return
	}
	if !rule.LastRunAt.IsZero() && rule.LastRunAt.After(targetTime.Add(-2*scheduleWindowSeconds*time.Second)) {
		return
	}
	if !online && ruleNeedsHABridge(rule) {
		_ = s.store.UpdateHomeRuleSkipReason(ctx, rule.ID, "missed_while_offline", now)
		return
	}

	frame := &AmbientEventFrame{
		NodeID:      DefaultNodeID,
		EntityID:    rule.TriggerConfig.EntityID,
		EventKind:   string(rule.TriggerKind),
		DedupeKey:   fmt.Sprintf("clock:%s:%s", rule.ID, targetTime.UTC().Format("200601021504")),
		OccurredAt:  now,
		Untrusted:   false,
		HazardClass: HazardReversibleEnv,
	}
	condOK, skipReason := s.evalHomeRuleConditions(ctx, &rule.Conditions, frame, presence, now)
	if !condOK {
		if skipReason != "" {
			_ = s.store.UpdateHomeRuleSkipReason(ctx, rule.ID, skipReason, now)
		}
		return
	}
	if s.checkAndTripLoopBreaker(ctx, rule, 0, now) {
		return
	}
	claimed, claimErr := s.store.ClaimHomeRuleCooldown(ctx, rule.ID, time.Duration(rule.CooldownSeconds)*time.Second, now)
	if claimErr != nil || !claimed {
		return
	}
	outcome, skip, execErr := s.executeHomeRuleActions(ctx, rule, frame, presence, 0, now)
	if execErr != nil {
		_ = s.store.UpdateHomeRuleOutcome(ctx, rule.ID, string(OutcomeDropped), skip, now)
		return
	}
	_ = s.store.UpdateHomeRuleOutcome(ctx, rule.ID, string(outcome), skip, now)
}

func ruleNeedsHABridge(rule *HomeRule) bool {
	for i := range rule.Actions {
		a := &rule.Actions[i]
		if a.ActionKind == ActionKindDirectActuate && strings.TrimSpace(a.TargetNodeID) == "" && !strings.EqualFold(a.TargetSource, "ambient") {
			return true
		}
	}
	return false
}

func resolveRuleLocation(ruleTZ string, meta *ConnectionMeta) *time.Location {
	for _, candidate := range []string{strings.TrimSpace(ruleTZ), func() string {
		if meta != nil {
			return strings.TrimSpace(meta.HATimezone)
		}
		return ""
	}()} {
		if candidate != "" {
			if loc, err := time.LoadLocation(candidate); err == nil {
				return loc
			}
		}
	}
	return time.UTC
}

func (s *Service) TryHomeRule(ctx context.Context, ruleID, actorID string) ([]RuleTryOutcome, error) {
	if s == nil || s.store == nil {
		return nil, errorf(ErrorCodeUnavailable, "smarthome service is unavailable")
	}
	rule, err := s.store.GetHomeRule(ctx, ruleID)
	if err != nil {
		return nil, err
	}
	now := s.now().UTC()
	presence := s.CurrentPresence(ctx).Status
	frame := &AmbientEventFrame{
		NodeID:      DefaultNodeID,
		EntityID:    rule.TriggerConfig.EntityID,
		EventKind:   "manual_try",
		DedupeKey:   fmt.Sprintf("try:%s:%s:%d", rule.ID, actorID, now.UnixNano()),
		OccurredAt:  now,
		Untrusted:   false,
		HazardClass: HazardReversibleEnv,
	}
	outcomes := make([]RuleTryOutcome, 0, len(rule.Actions))
	for i := range rule.Actions {
		act := &rule.Actions[i]
		out, _, execErr := s.executeSingleHomeRuleAction(ctx, &rule, i, act, frame, presence, 0, now, true)
		item := RuleTryOutcome{
			ActionIndex: i,
			ActionKind:  string(act.ActionKind),
			Outcome:     string(out),
		}
		if execErr != nil {
			item.Outcome = "error"
			item.Error = execErr.Error()
		}
		outcomes = append(outcomes, item)
	}
	return outcomes, nil
}

func (s *Service) DraftHomeRule(ctx context.Context, sentence string) (RuleDraftResult, error) {
	if s == nil || s.store == nil {
		return RuleDraftResult{}, errorf(ErrorCodeUnavailable, "smarthome service is unavailable")
	}
	trimmed := strings.TrimSpace(sentence)
	if trimmed == "" || len([]rune(trimmed)) > 512 {
		return RuleDraftResult{}, errorf(ErrorCodeInvalidArgument, "sentence must be between 1 and 512 characters")
	}
	if s.ruleDrafter == nil {
		return RuleDraftResult{}, errorf(ErrorCodeAIOffline, "AI drafting is currently unavailable; create the rule manually")
	}
	entities, err := s.store.ListEntities(ctx, &EntityListFilter{Limit: 200})
	if err != nil {
		return RuleDraftResult{}, err
	}
	type draftEntitySummary struct {
		EntityID string       `json:"entity_id"`
		Name     string       `json:"name"`
		Domain   string       `json:"domain"`
		Choice   AccessChoice `json:"choice"`
	}
	allowedList := make([]draftEntitySummary, 0, len(entities))
	for i := range entities {
		ent := &entities[i]
		allowedList = append(allowedList, draftEntitySummary{
			EntityID: ent.EntityID,
			Name:     ent.DisplayName(),
			Domain:   ent.Domain,
			Choice:   ChoiceFromEntity(ent),
		})
	}
	entitiesJSON, marshalErr := json.Marshal(allowedList)
	if marshalErr != nil {
		return RuleDraftResult{}, wrapError(ErrorCodeInvalidArgument, "encode allowed entities for drafting", marshalErr)
	}
	prompt := fmt.Sprintf("Convert this home rule request into a single JSON object matching HomeRule (name, trigger_kind, trigger_config, conditions, actions, cooldown_seconds, override_cooldown_seconds, urgent_night_ring). Only reference allowed entities: %s\nRequest: %s", string(entitiesJSON), trimmed)
	raw, err := s.ruleDrafter.DraftHomeRule(ctx, prompt)
	if err != nil {
		if fault.HasCode(err, ErrorCodeAIOffline) {
			return RuleDraftResult{}, err
		}
		return RuleDraftResult{}, wrapError(ErrorCodeAIOffline, "AI drafting is currently unavailable", err)
	}
	var draft HomeRule
	if err := json.Unmarshal([]byte(strings.TrimSpace(raw)), &draft); err != nil {
		return RuleDraftResult{}, errorf(ErrorCodeInvalidArgument, "draft response could not be parsed as a home rule")
	}
	draft.ID = ""
	draft.SourceOrigin = RuleSourceUnified
	if draft.OverrideCooldownSeconds == 0 {
		draft.OverrideCooldownSeconds = defaultOverrideCooldown
	}
	cfg := s.Config()
	warnings := make([]string, 0)
	if valErr := ValidateHomeRule(ctx, &draft, s.store, cfg.ComfortTempMinC, cfg.ComfortTempMaxC); valErr != nil {
		warnings = append(warnings, valErr.Error())
	}
	return RuleDraftResult{Draft: draft, Warnings: warnings}, nil
}

func (s *Service) EvaluateAmbientEventForUnifiedRules(ctx context.Context, ownerID, nodeID, nodeClass, deviceID, eventKind string, payload map[string]any, eventID string, now time.Time) (matched int, fired []string, best EventOutcome, err error) {
	if s == nil || s.store == nil {
		return 0, nil, OutcomeDropped, errorf(ErrorCodeUnavailable, "smarthome service is unavailable")
	}
	rules, listErr := s.store.ListHomeRules(ctx, true, TriggerKindAmbientEvent)
	if listErr != nil {
		return 0, nil, OutcomeDropped, listErr
	}
	best = OutcomeNoop
	presence := s.CurrentPresence(ctx).Status
	for i := range rules {
		rule := &rules[i]
		if ownerID != "" && rule.OwnerID != "" && rule.OwnerID != ownerID {
			continue
		}
		ek := strings.TrimSpace(rule.TriggerConfig.EventKind)
		if ek != "" && ek != "*" && ek != eventKind {
			continue
		}
		if !matchAmbientNodeFilterJSON(rule.TriggerConfig.NodeFilter, nodeID, nodeClass, deviceID) {
			continue
		}
		frame := &AmbientEventFrame{
			NodeID:      nodeID,
			EntityID:    nodeID,
			Domain:      nodeClass,
			HazardClass: HazardReversibleEnv,
			EventKind:   eventKind,
			DedupeKey:   eventID,
			Attributes:  payload,
			OccurredAt:  now,
			Untrusted:   true,
		}
		condOK, skipReason := s.evalHomeRuleConditions(ctx, &rule.Conditions, frame, presence, now)
		if !condOK {
			if skipReason != "" {
				_ = s.store.UpdateHomeRuleSkipReason(ctx, rule.ID, skipReason, now)
			}
			continue
		}
		if strings.TrimSpace(rule.ScriptSkillRef) != "" {
			triggered, scriptErr := s.evalHomeRuleScript(ctx, rule, frame, now)
			if scriptErr != nil {
				_ = s.store.UpdateHomeRuleOutcome(ctx, rule.ID, string(OutcomeDropped), "script_error", now)
				if rule.StopOnMatch {
					return matched, fired, OutcomeDropped, scriptErr
				}
				continue
			}
			if !triggered {
				continue
			}
		}
		matched++
		if s.checkAndTripLoopBreaker(ctx, rule, 0, now) {
			continue
		}
		claimed, claimErr := s.store.ClaimHomeRuleCooldown(ctx, rule.ID, time.Duration(rule.CooldownSeconds)*time.Second, now)
		if claimErr != nil {
			return matched, fired, OutcomeDropped, claimErr
		}
		if !claimed {
			continue
		}
		outcome, skip, execErr := s.executeHomeRuleActions(ctx, rule, frame, presence, 0, now)
		if execErr != nil {
			_ = s.store.UpdateHomeRuleOutcome(ctx, rule.ID, string(OutcomeDropped), skip, now)
			if rule.StopOnMatch {
				return matched, fired, OutcomeDropped, execErr
			}
			continue
		}
		_ = s.store.UpdateHomeRuleOutcome(ctx, rule.ID, string(outcome), skip, now)
		fired = append(fired, rule.ID)
		if outcomeRank(outcome) > outcomeRank(best) {
			best = outcome
		}
		if rule.StopOnMatch {
			break
		}
	}
	return matched, fired, best, nil
}

func matchAmbientNodeFilterJSON(raw json.RawMessage, nodeID, nodeClass, deviceID string) bool {
	if len(raw) == 0 || string(raw) == "{}" || string(raw) == "null" {
		return true
	}
	var nf struct {
		NodeIDs     []string `json:"node_ids"`
		NodeClasses []string `json:"node_classes"`
		DeviceIDs   []string `json:"device_ids"`
	}
	if err := json.Unmarshal(raw, &nf); err != nil {
		return true
	}
	if len(nf.NodeIDs) > 0 && !slices.Contains(nf.NodeIDs, nodeID) {
		return false
	}
	if len(nf.NodeClasses) > 0 && !slices.Contains(nf.NodeClasses, nodeClass) {
		return false
	}
	if len(nf.DeviceIDs) > 0 && !slices.Contains(nf.DeviceIDs, deviceID) {
		return false
	}
	return true
}

func outcomeRank(o EventOutcome) int {
	switch o {
	case OutcomeDropped:
		return 0
	case OutcomeNoop:
		return 1
	case OutcomeNotified:
		return 2
	case OutcomeActuated:
		return 3
	case OutcomeEscalated:
		return 4
	default:
		return 0
	}
}
