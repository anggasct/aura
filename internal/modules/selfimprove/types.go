package selfimprove

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

const (
	GroupName = "improve"

	ZoneSkills        = "skills"
	ZoneRoutines      = "routines"
	ZoneInstructions  = "instructions"
	ZoneCuration      = "curation"
	ZoneConfiguration = "configuration"
	ZoneUpstream      = "upstream"

	LevelOff             = "off"
	LevelProposeOnly     = "propose_only"
	LevelBuildAndApprove = "build_and_approve"
	LevelAutoIfProven    = "auto_if_proven"

	KindSkillCreate         = "skill_create"
	KindSkillUpdate         = "skill_update"
	KindRoutineCreate       = "routine_create"
	KindRoutineUpdate       = "routine_update"
	KindInstructionOverlay  = "instruction_overlay"
	KindCurationRetireSkill = "curation_retire_skill"
	KindCurationRetireRout  = "curation_retire_routine"
	KindConfigPatch         = "config_patch"
	KindUpstreamDraft       = "upstream_draft"

	StatusProposed         = "proposed"
	StatusBuilding         = "building"
	StatusProving          = "proving"
	StatusReviewing        = "reviewing"
	StatusAwaitingApproval = "awaiting_approval"
	StatusDeferredPin      = "deferred_pin"
	StatusPromoted         = "promoted"
	StatusRejected         = "rejected"
	StatusFailed           = "failed"
	StatusExpired          = "expired"
	StatusRolledBack       = "rolled_back"

	PinActionNone     = ""
	PinActionPromote  = "promote"
	PinActionRollback = "rollback"

	OriginScheduled = "scheduled"
	OriginOwner     = "owner"
	OriginCuration  = "curation"

	VerdictNone    = ""
	VerdictApprove = "approve"
	VerdictReject  = "reject"

	CycleKindPropose       = "propose"
	CycleKindCurate        = "curate"
	CycleKindDeferredRetry = "deferred_retry"

	CycleOutcomeSilent       = "silent"
	CycleOutcomeProposed     = "proposed"
	CycleOutcomePromoted     = "promoted"
	CycleOutcomeBudgetPaused = "budget_paused"
	CycleOutcomePaused       = "paused"
	CycleOutcomeFailed       = "failed"

	ScopePrefix = "self_improve:"
)

type State struct {
	Enabled                 bool              `json:"enabled"`
	Paused                  bool              `json:"paused"`
	PauseReason             string            `json:"pause_reason"`
	ZoneLevels              map[string]string `json:"zone_levels"`
	CycleIntervalSeconds    int64             `json:"cycle_interval_seconds"`
	CurationIntervalSeconds int64             `json:"curation_interval_seconds"`
	LastCycleAt             time.Time         `json:"last_cycle_at,omitzero"`
	LastCurationAt          time.Time         `json:"last_curation_at,omitzero"`
	BudgetPausedWindow      string            `json:"budget_paused_window"`
	UpdatedAt               time.Time         `json:"updated_at"`
}

type Proposal struct {
	ID                           string          `json:"id"`
	Kind                         string          `json:"kind"`
	Zone                         string          `json:"zone"`
	Status                       string          `json:"status"`
	PendingPinAction             string          `json:"pending_pin_action,omitempty"`
	Origin                       string          `json:"origin"`
	LimitationID                 string          `json:"limitation_id,omitempty"`
	LimitationOccurrenceSnapshot int             `json:"limitation_occurrence_snapshot"`
	TargetKey                    string          `json:"target_key"`
	TargetBaseDigest             string          `json:"target_base_digest,omitempty"`
	IdeaFingerprint              string          `json:"idea_fingerprint"`
	Title                        string          `json:"title"`
	Rationale                    string          `json:"rationale"`
	ArtifactJSON                 json.RawMessage `json:"artifact"`
	ArtifactDigest               string          `json:"artifact_digest"`
	RollbackSnapshotJSON         json.RawMessage `json:"rollback_snapshot,omitempty"`
	RequiresOwnerApproval        bool            `json:"requires_owner_approval"`
	ApprovalReason               string          `json:"approval_reason,omitempty"`
	ApprovalTokenID              string          `json:"approval_token_id,omitempty"`
	BaselineEvalRunID            string          `json:"baseline_eval_run_id,omitempty"`
	CandidateEvalRunID           string          `json:"candidate_eval_run_id,omitempty"`
	EvalCompareJSON              json.RawMessage `json:"eval_compare,omitempty"`
	ProposedEvalCaseID           string          `json:"proposed_eval_case_id,omitempty"`
	ReviewerVerdict              string          `json:"reviewer_verdict,omitempty"`
	ReviewerRationale            string          `json:"reviewer_rationale,omitempty"`
	ReviewerModel                string          `json:"reviewer_model,omitempty"`
	CostMicros                   int64           `json:"cost_micros"`
	OutcomeNote                  string          `json:"outcome_note,omitempty"`
	PromotedAt                   time.Time       `json:"promoted_at,omitzero"`
	UndoneAt                     time.Time       `json:"undone_at,omitzero"`
	CreatedAt                    time.Time       `json:"created_at"`
	UpdatedAt                    time.Time       `json:"updated_at"`
}

type ProposalEvent struct {
	ID         string    `json:"id"`
	ProposalID string    `json:"proposal_id"`
	FromStatus string    `json:"from_status"`
	ToStatus   string    `json:"to_status"`
	Actor      string    `json:"actor"`
	Surface    string    `json:"surface"`
	Detail     string    `json:"detail,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
}

type PersonaOverlay struct {
	ID                  string    `json:"id"`
	AgentID             string    `json:"agent_id"`
	Revision            int       `json:"revision"`
	ProposalID          string    `json:"proposal_id"`
	OverlayText         string    `json:"overlay_text"`
	BaseSoulSHA256      string    `json:"base_soul_sha256"`
	EffectiveSoulSHA256 string    `json:"effective_soul_sha256"`
	Active              bool      `json:"active"`
	CreatedAt           time.Time `json:"created_at"`
	ActivatedAt         time.Time `json:"activated_at,omitzero"`
	DeactivatedAt       time.Time `json:"deactivated_at,omitzero"`
}

type CycleLog struct {
	ID                   string    `json:"id"`
	Kind                 string    `json:"kind"`
	Outcome              string    `json:"outcome"`
	LimitationsInspected int       `json:"limitations_inspected"`
	ProposalsCreated     int       `json:"proposals_created"`
	ProposalsPromoted    int       `json:"proposals_promoted"`
	CostMicros           int64     `json:"cost_micros"`
	Reason               string    `json:"reason,omitempty"`
	CreatedAt            time.Time `json:"created_at"`
}

type SkillDraftFile struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

type SkillArtifact struct {
	Name                  string           `json:"name"`
	Description           string           `json:"description"`
	Instructions          string           `json:"instructions"`
	RequestedCapabilities []string         `json:"requested_capabilities,omitempty"`
	Scripts               []SkillDraftFile `json:"scripts,omitempty"`
	References            []SkillDraftFile `json:"references,omitempty"`
	StagedSkillID         string           `json:"staged_skill_id,omitempty"`
	StagedDigest          string           `json:"staged_digest,omitempty"`
}

type RoutineArtifact struct {
	Name       string `json:"name"`
	RoutineID  string `json:"routine_id,omitempty"`
	SpecJSON   string `json:"spec_json"`
	HasSideEff bool   `json:"has_side_effects,omitempty"`
}

type InstructionOverlayArtifact struct {
	AgentID             string   `json:"agent_id"`
	OverlayText         string   `json:"overlay_text"`
	CandidateDigest     string   `json:"candidate_eval_digest,omitempty"`
	PolicyPassed        bool     `json:"policy_passed,omitempty"`
	PolicyCasesTotal    int      `json:"policy_cases_total,omitempty"`
	BehaviorPassed      bool     `json:"behavior_passed,omitempty"`
	BehaviorEvaluated   bool     `json:"behavior_evaluated,omitempty"`
	BehaviorCasesTotal  int      `json:"behavior_cases_total,omitempty"`
	BehaviorCasesFailed int      `json:"behavior_cases_failed,omitempty"`
	BehaviorScore       *float64 `json:"behavior_score,omitempty"`
}

type CurationArtifact struct {
	TargetID       string `json:"target_id"`
	TargetVersion  int    `json:"target_version,omitempty"`
	TargetDigest   string `json:"target_digest,omitempty"`
	TargetName     string `json:"target_name,omitempty"`
	Reason         string `json:"reason"`
	HasActiveSched bool   `json:"has_active_schedule,omitempty"`
}

type ConfigPatchArtifact struct {
	PatchJSON       json.RawMessage `json:"patch_json"`
	NormalizedPaths []string        `json:"normalized_paths,omitempty"`
}

type UpstreamDraftArtifact struct {
	Title          string `json:"title"`
	MarkdownBody   string `json:"markdown_body"`
	LimitationKind string `json:"limitation_kind,omitempty"`
}

type RollbackSnapshot struct {
	PromotedSkillID         string `json:"promoted_skill_id,omitempty"`
	PreviousSkillID         string `json:"previous_skill_id,omitempty"`
	PreviousSkillDigest     string `json:"previous_skill_digest,omitempty"`
	PromotedRoutineID       string `json:"promoted_routine_id,omitempty"`
	PromotedRoutineVersion  int    `json:"promoted_routine_version,omitempty"`
	PreviousRoutineVersion  int    `json:"previous_routine_version,omitempty"`
	RetiredRoutineID        string `json:"retired_routine_id,omitempty"`
	RetiredRoutineVersion   int    `json:"retired_routine_version,omitempty"`
	RetiredSkillID          string `json:"retired_skill_id,omitempty"`
	RetiredSkillDigest      string `json:"retired_skill_digest,omitempty"`
	AgentID                 string `json:"agent_id,omitempty"`
	PromotedOverlayID       string `json:"promoted_overlay_id,omitempty"`
	PromotedOverlayRevision int    `json:"promoted_overlay_revision,omitempty"`
	PreviousOverlayID       string `json:"previous_overlay_id,omitempty"`
	PreviousOverlayRevision int    `json:"previous_overlay_revision,omitempty"`
	PreviousOverlayText     string `json:"previous_overlay_text,omitempty"`
	BaseSoulSHA256          string `json:"base_soul_sha256,omitempty"`
}

type BenchmarkCompareSummary struct {
	ComparisonID       string   `json:"comparison_id,omitempty"`
	Verdict            string   `json:"verdict"`
	PassAt1Delta       float64  `json:"pass_at_1_delta"`
	PassPowKDelta      float64  `json:"pass_pow_k_delta"`
	LoopRateDelta      float64  `json:"loop_rate_delta"`
	CacheHitRatioDelta float64  `json:"cache_hit_ratio_delta"`
	CostIncreaseRatio  float64  `json:"cost_increase_ratio"`
	Violations         []string `json:"violations,omitempty"`
}

type EvalCompareSummary struct {
	Verdict        string                   `json:"verdict"`
	BaselineRunID  string                   `json:"baseline_run_id,omitempty"`
	CandidateRunID string                   `json:"candidate_run_id,omitempty"`
	Improved       []string                 `json:"improved,omitempty"`
	Regressed      []string                 `json:"regressed,omitempty"`
	MissingTargets []string                 `json:"missing_targets,omitempty"`
	Summary        string                   `json:"summary,omitempty"`
	Benchmark      *BenchmarkCompareSummary `json:"benchmark,omitempty"`
}

func ScopeKeyForProposal(proposalID string) string {
	return ScopePrefix + strings.TrimSpace(proposalID)
}

func SHA256Hex(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func IdeaFingerprint(zone, kind, targetKey, summary string) string {
	canonical := strings.Join([]string{
		strings.ToLower(strings.TrimSpace(zone)),
		strings.ToLower(strings.TrimSpace(kind)),
		strings.ToLower(strings.TrimSpace(targetKey)),
		strings.ToLower(strings.Join(strings.Fields(summary), " ")),
	}, "|")
	return SHA256Hex([]byte(canonical))
}

func NewID(prefix string) (string, error) {
	var raw [12]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", wrapErr(ErrorCodeStorageUnavailable, "generate identifier", err)
	}
	return fmt.Sprintf("%s_%s", prefix, hex.EncodeToString(raw[:])), nil
}

func IsActiveStatus(status string) bool {
	switch status {
	case StatusProposed, StatusBuilding, StatusProving, StatusReviewing, StatusAwaitingApproval, StatusDeferredPin:
		return true
	default:
		return false
	}
}

func IsValidZone(zone string) bool {
	switch zone {
	case ZoneSkills, ZoneRoutines, ZoneInstructions, ZoneCuration, ZoneConfiguration, ZoneUpstream:
		return true
	default:
		return false
	}
}

func IsValidProposalKind(kind string) bool {
	switch kind {
	case KindSkillCreate, KindSkillUpdate, KindRoutineCreate, KindRoutineUpdate,
		KindInstructionOverlay, KindCurationRetireSkill, KindCurationRetireRout,
		KindConfigPatch, KindUpstreamDraft:
		return true
	default:
		return false
	}
}

func IsValidStatus(status string) bool {
	switch status {
	case StatusProposed, StatusBuilding, StatusProving, StatusReviewing,
		StatusAwaitingApproval, StatusDeferredPin, StatusPromoted,
		StatusRejected, StatusFailed, StatusExpired, StatusRolledBack:
		return true
	default:
		return false
	}
}
