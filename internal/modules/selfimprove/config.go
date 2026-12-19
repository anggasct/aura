package selfimprove

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/configkit"
)

const (
	defaultCycleInterval        = 6 * time.Hour
	minCycleInterval            = 5 * time.Minute
	maxCycleInterval            = 168 * time.Hour
	defaultCurationInterval     = 24 * time.Hour
	minCurationInterval         = time.Hour
	maxCurationInterval         = 720 * time.Hour
	defaultPassInterval         = 5 * time.Minute
	minPassInterval             = 30 * time.Second
	maxPassInterval             = time.Hour
	defaultApprovalTTL          = 168 * time.Hour
	minApprovalTTL              = time.Hour
	maxApprovalTTL              = 720 * time.Hour
	defaultPerProposalBudget    = int64(250000)
	minPerProposalBudget        = int64(50000)
	maxPerProposalBudget        = int64(5000000)
	defaultMaxProposalsPerCycle = 2
	minMaxProposalsPerCycle     = 1
	maxMaxProposalsPerCycle     = 5
	defaultStaleSkillDays       = 30
	defaultStaleRoutineDays     = 30
	minStaleDays                = 7
	maxStaleDays                = 365
	defaultRejectCooldownOccur  = 5
	minRejectCooldownOccur      = 1
	maxRejectCooldownOccur      = 1000
	defaultLogRetention         = 90 * 24 * time.Hour
	maxDestinationAliasBytes    = 64
	maxModelRouteNameBytes      = 64
)

type ZonesConfig struct {
	Skills        string `json:"skills"`
	Routines      string `json:"routines"`
	Instructions  string `json:"instructions"`
	Curation      string `json:"curation"`
	Configuration string `json:"configuration"`
}

func DefaultZones() ZonesConfig {
	return ZonesConfig{
		Skills:        LevelBuildAndApprove,
		Routines:      LevelBuildAndApprove,
		Instructions:  LevelBuildAndApprove,
		Curation:      LevelProposeOnly,
		Configuration: LevelProposeOnly,
	}
}

func (z *ZonesConfig) Map() map[string]string {
	return map[string]string{
		ZoneSkills:        z.Skills,
		ZoneRoutines:      z.Routines,
		ZoneInstructions:  z.Instructions,
		ZoneCuration:      z.Curation,
		ZoneConfiguration: z.Configuration,
	}
}

func (z *ZonesConfig) Validate() error {
	var problems []error
	for _, entry := range []struct {
		zone  string
		level string
	}{
		{ZoneSkills, z.Skills},
		{ZoneRoutines, z.Routines},
		{ZoneInstructions, z.Instructions},
		{ZoneCuration, z.Curation},
		{ZoneConfiguration, z.Configuration},
	} {
		if err := ValidateZoneLevelChange(entry.zone, entry.level); err != nil {
			problems = append(problems, configkit.Invalid(entry.zone, err.Error()))
		}
	}
	return errors.Join(problems...)
}

type Config struct {
	Enabled                   bool               `json:"enabled"`
	CycleInterval             configkit.Duration `json:"cycle_interval"`
	CurationInterval          configkit.Duration `json:"curation_interval"`
	PassInterval              configkit.Duration `json:"pass_interval"`
	ApprovalTTL               configkit.Duration `json:"approval_ttl"`
	ProposerModelRoute        string             `json:"proposer_model_route"`
	ReviewerModelRoute        string             `json:"reviewer_model_route"`
	PerProposalBudgetMicros   int64              `json:"per_proposal_budget_micros"`
	MaxProposalsPerCycle      int                `json:"max_proposals_per_cycle"`
	StaleSkillDays            int                `json:"stale_skill_days"`
	StaleRoutineDays          int                `json:"stale_routine_days"`
	RejectCooldownOccurrences int                `json:"reject_cooldown_occurrences"`
	LogRetention              configkit.Duration `json:"log_retention"`
	DestinationAlias          string             `json:"destination_alias"`
	BenchmarkGateEnabled      bool               `json:"benchmark_gate_enabled"`
	Zones                     ZonesConfig        `json:"zones"`
}

func Default() Config {
	return Config{
		Enabled:                   false,
		CycleInterval:             configkit.Duration(defaultCycleInterval),
		CurationInterval:          configkit.Duration(defaultCurationInterval),
		PassInterval:              configkit.Duration(defaultPassInterval),
		ApprovalTTL:               configkit.Duration(defaultApprovalTTL),
		PerProposalBudgetMicros:   defaultPerProposalBudget,
		MaxProposalsPerCycle:      defaultMaxProposalsPerCycle,
		StaleSkillDays:            defaultStaleSkillDays,
		StaleRoutineDays:          defaultStaleRoutineDays,
		RejectCooldownOccurrences: defaultRejectCooldownOccur,
		LogRetention:              configkit.Duration(defaultLogRetention),
		BenchmarkGateEnabled:      true,
		Zones:                     DefaultZones(),
	}
}

func (c *Config) Validate() error {
	var problems []error
	if d := time.Duration(c.CycleInterval); d < minCycleInterval || d > maxCycleInterval {
		problems = append(problems, configkit.Invalid("cycle_interval", fmt.Sprintf("must be between %s and %s", minCycleInterval, maxCycleInterval)))
	}
	if d := time.Duration(c.CurationInterval); d < minCurationInterval || d > maxCurationInterval {
		problems = append(problems, configkit.Invalid("curation_interval", fmt.Sprintf("must be between %s and %s", minCurationInterval, maxCurationInterval)))
	}
	if d := time.Duration(c.PassInterval); d < minPassInterval || d > maxPassInterval {
		problems = append(problems, configkit.Invalid("pass_interval", fmt.Sprintf("must be between %s and %s", minPassInterval, maxPassInterval)))
	}
	if d := time.Duration(c.ApprovalTTL); d < minApprovalTTL || d > maxApprovalTTL {
		problems = append(problems, configkit.Invalid("approval_ttl", fmt.Sprintf("must be between %s and %s", minApprovalTTL, maxApprovalTTL)))
	}
	if len(strings.TrimSpace(c.ProposerModelRoute)) > maxModelRouteNameBytes {
		problems = append(problems, configkit.Invalid("proposer_model_route", fmt.Sprintf("must be at most %d bytes", maxModelRouteNameBytes)))
	}
	if len(strings.TrimSpace(c.ReviewerModelRoute)) > maxModelRouteNameBytes {
		problems = append(problems, configkit.Invalid("reviewer_model_route", fmt.Sprintf("must be at most %d bytes", maxModelRouteNameBytes)))
	}
	if c.PerProposalBudgetMicros < minPerProposalBudget || c.PerProposalBudgetMicros > maxPerProposalBudget {
		problems = append(problems, configkit.Invalid("per_proposal_budget_micros", fmt.Sprintf("must be between %d and %d", minPerProposalBudget, maxPerProposalBudget)))
	}
	if c.MaxProposalsPerCycle < minMaxProposalsPerCycle || c.MaxProposalsPerCycle > maxMaxProposalsPerCycle {
		problems = append(problems, configkit.Invalid("max_proposals_per_cycle", fmt.Sprintf("must be between %d and %d", minMaxProposalsPerCycle, maxMaxProposalsPerCycle)))
	}
	if c.StaleSkillDays < minStaleDays || c.StaleSkillDays > maxStaleDays {
		problems = append(problems, configkit.Invalid("stale_skill_days", fmt.Sprintf("must be between %d and %d", minStaleDays, maxStaleDays)))
	}
	if c.StaleRoutineDays < minStaleDays || c.StaleRoutineDays > maxStaleDays {
		problems = append(problems, configkit.Invalid("stale_routine_days", fmt.Sprintf("must be between %d and %d", minStaleDays, maxStaleDays)))
	}
	if c.RejectCooldownOccurrences < minRejectCooldownOccur || c.RejectCooldownOccurrences > maxRejectCooldownOccur {
		problems = append(problems, configkit.Invalid("reject_cooldown_occurrences", fmt.Sprintf("must be between %d and %d", minRejectCooldownOccur, maxRejectCooldownOccur)))
	}
	if time.Duration(c.LogRetention) <= 0 {
		problems = append(problems, configkit.Invalid("log_retention", "must be positive"))
	}
	if len(strings.TrimSpace(c.DestinationAlias)) > maxDestinationAliasBytes {
		problems = append(problems, configkit.Invalid("destination_alias", fmt.Sprintf("must be at most %d bytes", maxDestinationAliasBytes)))
	}
	if err := configkit.Under("zones", c.Zones.Validate()); err != nil {
		problems = append(problems, err)
	}
	return errors.Join(problems...)
}
