package selfimprove

import (
	"fmt"

	"github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/durable"
)

func IsValidFreedomLevel(level string) bool {
	switch level {
	case LevelOff, LevelProposeOnly, LevelBuildAndApprove, LevelAutoIfProven:
		return true
	default:
		return false
	}
}

func IsConfigurableZone(zone string) bool {
	switch zone {
	case ZoneSkills, ZoneRoutines, ZoneInstructions, ZoneCuration, ZoneConfiguration:
		return true
	default:
		return false
	}
}

func ValidateZoneLevelChange(zone, level string) error {
	if !IsConfigurableZone(zone) {
		return errf(ErrorCodeInvalidArgument, "unknown configurable zone %q", zone)
	}
	if !IsValidFreedomLevel(level) {
		return errf(ErrorCodeInvalidArgument, "unknown freedom level %q", level)
	}
	if zone == ZoneConfiguration && (level == LevelBuildAndApprove || level == LevelAutoIfProven) {
		return errf(ErrorCodeProtectedCore, "zone %q is hard-capped at %q", ZoneConfiguration, LevelProposeOnly)
	}
	return nil
}

type ApprovalPolicyInput struct {
	Zone                      string
	Kind                      string
	HasActiveTargetEvalCase   bool
	SkillHasScripts           bool
	SkillRequestedCaps        bool
	SkillTaintedOrigin        bool
	RoutineHasSideEffects     bool
	TargetPersonaAudience     string
	CurationHasActiveSchedule bool
}

type ApprovalPolicyDecision struct {
	RequiresApproval bool
	RiskClass        string
	Reason           string
}

func EvaluateApprovalPolicy(zoneLevel string, in *ApprovalPolicyInput) (ApprovalPolicyDecision, error) {
	if in == nil {
		return ApprovalPolicyDecision{}, errf(ErrorCodeInvalidArgument, "approval policy input must not be nil")
	}
	if in.Zone == ZoneConfiguration {
		return ApprovalPolicyDecision{
			RequiresApproval: true,
			RiskClass:        durable.ApprovalRiskChange,
			Reason:           "configuration patches are proposal-only and never applied automatically",
		}, nil
	}
	if in.Zone == ZoneUpstream {
		return ApprovalPolicyDecision{
			RequiresApproval: true,
			RiskClass:        durable.ApprovalRiskChange,
			Reason:           "upstream drafts are never auto-published",
		}, nil
	}
	if !IsValidFreedomLevel(zoneLevel) {
		return ApprovalPolicyDecision{}, errf(ErrorCodeInvalidArgument, "invalid zone level %q", zoneLevel)
	}

	if in.SkillHasScripts {
		return ApprovalPolicyDecision{
			RequiresApproval: true,
			RiskClass:        durable.ApprovalRiskTrustGrant,
			Reason:           "skill includes executable scripts",
		}, nil
	}
	if in.SkillRequestedCaps {
		return ApprovalPolicyDecision{
			RequiresApproval: true,
			RiskClass:        durable.ApprovalRiskTrustGrant,
			Reason:           "skill requests additional capabilities",
		}, nil
	}
	if in.SkillTaintedOrigin {
		return ApprovalPolicyDecision{
			RequiresApproval: true,
			RiskClass:        durable.ApprovalRiskTrustGrant,
			Reason:           "skill carries tainted origin",
		}, nil
	}
	if in.RoutineHasSideEffects {
		return ApprovalPolicyDecision{
			RequiresApproval: true,
			RiskClass:        durable.ApprovalRiskTrustGrant,
			Reason:           "routine includes non-read-only or network steps",
		}, nil
	}
	if in.Zone == ZoneInstructions && in.TargetPersonaAudience != "" && in.TargetPersonaAudience != agent.AudienceOwner {
		return ApprovalPolicyDecision{
			RequiresApproval: true,
			RiskClass:        durable.ApprovalRiskTrustGrant,
			Reason:           fmt.Sprintf("target persona audience %q is non-owner", in.TargetPersonaAudience),
		}, nil
	}
	if in.Zone == ZoneCuration && in.CurationHasActiveSchedule {
		return ApprovalPolicyDecision{
			RequiresApproval: true,
			RiskClass:        durable.ApprovalRiskTrustGrant,
			Reason:           "retiring a routine referenced by an active scheduled job requires owner approval",
		}, nil
	}
	if !in.HasActiveTargetEvalCase && in.Zone != ZoneCuration {
		return ApprovalPolicyDecision{
			RequiresApproval: true,
			RiskClass:        durable.ApprovalRiskTrustGrant,
			Reason:           "no already-active target capability eval case covers this proposal",
		}, nil
	}

	switch zoneLevel {
	case LevelAutoIfProven:
		return ApprovalPolicyDecision{
			RequiresApproval: false,
			RiskClass:        durable.ApprovalRiskChange,
			Reason:           "auto_if_proven satisfied with active eval coverage and zero hard overrides",
		}, nil
	case LevelBuildAndApprove:
		return ApprovalPolicyDecision{
			RequiresApproval: true,
			RiskClass:        durable.ApprovalRiskChange,
			Reason:           "zone freedom level is build_and_approve",
		}, nil
	case LevelProposeOnly:
		return ApprovalPolicyDecision{
			RequiresApproval: true,
			RiskClass:        durable.ApprovalRiskChange,
			Reason:           "zone freedom level is propose_only",
		}, nil
	default:
		return ApprovalPolicyDecision{}, errf(ErrorCodeDisabled, "zone %q is disabled", in.Zone)
	}
}
