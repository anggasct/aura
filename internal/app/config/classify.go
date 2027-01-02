package config

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strings"
	"sync"

	yamlv3 "gopkg.in/yaml.v3"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/modules/selfimprove"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/security"
	"github.com/anggasct/aura/internal/platform/tools"
)

type FieldDiff struct {
	Path      string `json:"path"`
	Pointer   string `json:"pointer"`
	Before    any    `json:"before,omitempty"`
	After     any    `json:"after,omitempty"`
	Tier      int    `json:"tier"`
	Biometric string `json:"biometric"`
	Reload    string `json:"reload"`
}

type ValidationFieldError struct {
	Path    string `json:"path"`
	Message string `json:"message"`
	Code    string `json:"code,omitempty"`
}

type PatchPlan struct {
	Valid                bool                   `json:"valid"`
	Errors               []ValidationFieldError `json:"errors,omitempty"`
	TierRequired         int                    `json:"tier_required"`
	Tier3Fields          []string               `json:"tier3_fields,omitempty"`
	LockedFields         []string               `json:"locked_fields,omitempty"`
	BiometricRequired    bool                   `json:"biometric_required"`
	BiometricReasons     []string               `json:"biometric_reasons,omitempty"`
	RestartRequired      bool                   `json:"restart_required"`
	RestartFields        []string               `json:"restart_fields,omitempty"`
	AffectedSubsystems   []string               `json:"affected_subsystems,omitempty"`
	CanonicalPatchSHA256 string                 `json:"canonical_patch_sha256"`
	Diff                 []FieldDiff            `json:"diff"`

	MergedOverlayMap map[string]any   `json:"-"`
	ResultEffective  *EffectiveConfig `json:"-"`
}

func ApplyMergePatch(target, patch map[string]any) map[string]any {
	res := cloneAnyMap(target)
	if res == nil {
		res = map[string]any{}
	}
	for k, v := range patch {
		if v == nil {
			delete(res, k)
			continue
		}
		patchObj, isPatchObj := v.(map[string]any)
		if isPatchObj {
			existingObj, isExistingObj := res[k].(map[string]any)
			if !isExistingObj {
				existingObj = map[string]any{}
			}
			res[k] = ApplyMergePatch(existingObj, patchObj)
		} else {
			res[k] = cloneAnyValue(v)
		}
	}
	return res
}

func ValidateAndClassifyPatch(current *EffectiveConfig, patch, domainOverrides map[string]any) (*PatchPlan, error) {
	return ValidateAndClassifyPatchWithBaselines(current, patch, domainOverrides, nil)
}

func ValidateAndClassifyPatchWithBaselines(current *EffectiveConfig, patch, domainOverrides map[string]any, budgetBaselines map[string]int64) (*PatchPlan, error) {
	if current == nil {
		return nil, errors.New("current effective config is required")
	}
	if patch == nil {
		patch = map[string]any{}
	}
	patchSHA, err := configcontrol.CanonicalSHA256(patch)
	if err != nil {
		return nil, err
	}
	sanitizedPatch := cloneAnyMap(patch)
	_ = configcontrol.StripDeprecatedConfigFields(sanitizedPatch)

	plan := &PatchPlan{
		Valid:                true,
		TierRequired:         TierHot,
		CanonicalPatchSHA256: patchSHA,
		Diff:                 []FieldDiff{},
	}

	touchedPaths := collectPatchLeafPaths(sanitizedPatch, "")
	slices.Sort(touchedPaths)

	tier3Paths := []string{"version", "storage.path", "master_key_ref", "bootstrap_listen", "config_mode", "safe_mode"}

	for _, dotPath := range touchedPaths {
		meta := FieldMetaForPath(dotPath)
		isTier3 := meta.Tier == TierBootstrap
		if !isTier3 {
			for _, t3 := range tier3Paths {
				if pathsOverlap(dotPath, t3) {
					isTier3 = true
					break
				}
			}
		}
		if isTier3 {
			plan.Tier3Fields = append(plan.Tier3Fields, dotPath)
			plan.Valid = false
			plan.Errors = append(plan.Errors, ValidationFieldError{
				Path:    dotPath,
				Message: "field is Tier 3 bootstrap-only and cannot be modified via the control plane",
				Code:    string(configcontrol.ErrorCodeTier3Bootstrap),
			})
			continue
		}
		if hasOverlappingPath(current.EnvPaths, dotPath) {
			plan.LockedFields = append(plan.LockedFields, dotPath)
			plan.Valid = false
			plan.Errors = append(plan.Errors, ValidationFieldError{
				Path:    dotPath,
				Message: "field is locked by environment variable override",
				Code:    string(configcontrol.ErrorCodeFieldLocked),
			})
			continue
		}
		if current.ConfigMode == ConfigModeGitOpsLocked && hasOverlappingPath(current.YAMLPaths, dotPath) {
			plan.LockedFields = append(plan.LockedFields, dotPath)
			plan.Valid = false
			plan.Errors = append(plan.Errors, ValidationFieldError{
				Path:    dotPath,
				Message: "field is pinned in aura.yaml under gitops_locked mode",
				Code:    string(configcontrol.ErrorCodeFieldLocked),
			})
			continue
		}
	}

	if fileErrs := detectForbiddenNewFileSecretRefs(current, sanitizedPatch, nil); len(fileErrs) > 0 {
		plan.Valid = false
		plan.Errors = append(plan.Errors, fileErrs...)
	}

	mergedOverlay := ApplyMergePatch(current.OverlayMap, sanitizedPatch)
	plan.MergedOverlayMap = mergedOverlay

	if !plan.Valid {
		return plan, nil
	}

	yamlBytes, err := yamlv3.Marshal(current.YAMLMap)
	if err != nil {
		return nil, fmt.Errorf("marshal base yaml map: %w", err)
	}
	if len(current.YAMLMap) == 0 {
		yamlBytes = nil
	}

	proposed, valErr := LoadEffective(&EffectiveOptions{
		BaseYAMLPath:         current.BaseConfigPath,
		BaseYAMLBytes:        yamlBytes,
		OverlayMap:           mergedOverlay,
		DomainTableOverrides: domainOverrides,
		SafeMode:             false,
	})
	if valErr != nil {
		plan.Valid = false
		plan.Errors = append(plan.Errors, extractValidationErrors(valErr)...)
		return plan, nil
	}
	plan.ResultEffective = proposed

	if policyErrs := detectMissingToolsPolicy(current.Config, proposed.Config); len(policyErrs) > 0 {
		plan.Valid = false
		plan.Errors = append(plan.Errors, policyErrs...)
		return plan, nil
	}

	if fileErrs := detectForbiddenNewFileSecretRefs(current, sanitizedPatch, proposed); len(fileErrs) > 0 {
		plan.Valid = false
		plan.Errors = append(plan.Errors, fileErrs...)
		return plan, nil
	}

	diffs := computeMapDiffs(current.EffectiveMap, proposed.EffectiveMap, "")
	plan.Diff = diffs

	subsystems := map[string]bool{}
	reasons := map[string]bool{}
	restartFields := map[string]bool{}

	for _, d := range diffs {
		section := d.Path
		if head, _, found := strings.Cut(d.Path, "."); found {
			section = head
		}
		subsystems[section] = true

		meta := FieldMetaForPath(d.Path)
		if meta.Tier > plan.TierRequired {
			plan.TierRequired = meta.Tier
		}
		if meta.Reload == ReloadRestart {
			plan.RestartRequired = true
			restartFields[d.Path] = true
		}
		if meta.Tier == TierRestart {
			plan.BiometricRequired = true
			reasons["tier2_mutation"] = true
		} else if meta.Biometric == BiometricAlways {
			plan.BiometricRequired = true
			reasons["biometric_always:"+d.Path] = true
		}
		if meta.Biometric == BiometricSensitive {
			plan.BiometricRequired = true
			reasons["sensitive_tier1_field:"+d.Path] = true
		}
	}

	if loweringReasons := detectGuardrailLowering(current.Config, proposed.Config); len(loweringReasons) > 0 {
		plan.BiometricRequired = true
		for _, r := range loweringReasons {
			reasons["guardrail_lowering:"+r] = true
		}
	}

	if budgetReasons := detectBudgetLimitIncreases(current.Config, proposed.Config, budgetBaselines); len(budgetReasons) > 0 {
		plan.BiometricRequired = true
		for _, r := range budgetReasons {
			reasons["budget_limit_increase:"+r] = true
		}
	}

	if sensitiveAgentReasons := detectSensitiveAgentChanges(current.Config, proposed.Config); len(sensitiveAgentReasons) > 0 {
		plan.BiometricRequired = true
		for _, r := range sensitiveAgentReasons {
			reasons["sensitive_tier1_field:"+r] = true
		}
	}

	if sensitiveModelReasons := detectSensitiveModelBaseURLChanges(current.Config, proposed.Config); len(sensitiveModelReasons) > 0 {
		plan.BiometricRequired = true
		for _, r := range sensitiveModelReasons {
			reasons["sensitive_tier1_field:"+r] = true
		}
	}

	plan.AffectedSubsystems = sortedKeys(subsystems)
	plan.BiometricReasons = sortedKeys(reasons)
	plan.RestartFields = sortedKeys(restartFields)

	return plan, nil
}

func detectGuardrailLowering(before, after *Config) []string {
	if before == nil || after == nil {
		return nil
	}
	var reasons []string
	if approvalRank(after.Security.ApprovalMode) < approvalRank(before.Security.ApprovalMode) {
		reasons = append(reasons, "security.approval_mode")
	}
	if sandboxRank(after.Security.SandboxMode) < sandboxRank(before.Security.SandboxMode) {
		reasons = append(reasons, "security.sandbox_mode")
	}
	if before.Reviewer.Enabled && !after.Reviewer.Enabled {
		reasons = append(reasons, "reviewer.enabled")
	}
	if before.Reviewer.AdvisoryOnEscalated && !after.Reviewer.AdvisoryOnEscalated {
		reasons = append(reasons, "reviewer.advisory_on_escalated")
	}
	if before.Reviewer.Budget.DailyCapMicros > 0 && after.Reviewer.Budget.DailyCapMicros < before.Reviewer.Budget.DailyCapMicros {
		reasons = append(reasons, "reviewer.budget.daily_cap_micros")
	}
	if before.Reviewer.Budget.MonthlyCapMicros > 0 && after.Reviewer.Budget.MonthlyCapMicros < before.Reviewer.Budget.MonthlyCapMicros {
		reasons = append(reasons, "reviewer.budget.monthly_cap_micros")
	}
	if after.Access != nil {
		if before.Access == nil {
			if after.Access.StandingGrantTTL > 0 ||
				after.Access.Budgets.Trusted.MaxTokensPerDay > 0 ||
				after.Access.Budgets.Public.MaxTokensPerDay > 0 {
				reasons = append(reasons, "access")
			}
		} else {
			if after.Access.StandingGrantTTL > before.Access.StandingGrantTTL {
				reasons = append(reasons, "access.standing_grant_ttl")
			}
			if after.Access.Budgets.Trusted.MaxTokensPerDay > before.Access.Budgets.Trusted.MaxTokensPerDay {
				reasons = append(reasons, "access.budgets.trusted.max_tokens_per_day")
			}
			if after.Access.Budgets.Trusted.MaxTurnsPerMinute > before.Access.Budgets.Trusted.MaxTurnsPerMinute {
				reasons = append(reasons, "access.budgets.trusted.max_turns_per_minute")
			}
			if after.Access.Budgets.Public.MaxTokensPerDay > before.Access.Budgets.Public.MaxTokensPerDay {
				reasons = append(reasons, "access.budgets.public.max_tokens_per_day")
			}
			if after.Access.Budgets.Public.MaxTurnsPerMinute > before.Access.Budgets.Public.MaxTurnsPerMinute {
				reasons = append(reasons, "access.budgets.public.max_turns_per_minute")
			}
		}
	}
	beforeSI := selfimprove.Default()
	if before.SelfImprovement != nil {
		beforeSI = *before.SelfImprovement
	}
	afterSI := selfimprove.Default()
	if after.SelfImprovement != nil {
		afterSI = *after.SelfImprovement
	}
	if !beforeSI.Enabled && afterSI.Enabled {
		reasons = append(reasons, "self_improvement.enabled")
	}
	if beforeSI.BenchmarkGateEnabled && !afterSI.BenchmarkGateEnabled {
		reasons = append(reasons, "self_improvement.benchmark_gate_enabled")
	}
	if afterSI.MaxProposalsPerCycle > beforeSI.MaxProposalsPerCycle {
		reasons = append(reasons, "self_improvement.max_proposals_per_cycle")
	}
	if afterSI.PerProposalBudgetMicros > beforeSI.PerProposalBudgetMicros {
		reasons = append(reasons, "self_improvement.per_proposal_budget_micros")
	}
	for _, zone := range []struct {
		name   string
		before string
		after  string
	}{
		{selfimprove.ZoneSkills, beforeSI.Zones.Skills, afterSI.Zones.Skills},
		{selfimprove.ZoneRoutines, beforeSI.Zones.Routines, afterSI.Zones.Routines},
		{selfimprove.ZoneInstructions, beforeSI.Zones.Instructions, afterSI.Zones.Instructions},
		{selfimprove.ZoneCuration, beforeSI.Zones.Curation, afterSI.Zones.Curation},
		{selfimprove.ZoneConfiguration, beforeSI.Zones.Configuration, afterSI.Zones.Configuration},
	} {
		if selfImproveZoneRank(zone.after) > selfImproveZoneRank(zone.before) {
			reasons = append(reasons, "self_improvement.zones."+zone.name)
		}
	}
	if before.Privacy.EgressScrub && !after.Privacy.EgressScrub {
		reasons = append(reasons, "privacy.egress_scrub")
	}
	if before.Privacy.LocalNEREnabled && !after.Privacy.LocalNEREnabled {
		reasons = append(reasons, "privacy.local_ner_enabled")
	}
	beforeClasses := before.Privacy.EffectiveClasses()
	afterClasses := after.Privacy.EffectiveClasses()
	for _, cls := range beforeClasses {
		if !slices.Contains(afterClasses, cls) {
			reasons = append(reasons, "privacy.classes")
			break
		}
	}
	beforeWebStay := before.Channels.App.Web.StayDays
	if beforeWebStay <= 0 {
		beforeWebStay = appchannel.DefaultWebStayDays
	}
	afterWebStay := after.Channels.App.Web.StayDays
	if afterWebStay <= 0 {
		afterWebStay = appchannel.DefaultWebStayDays
	}
	if afterWebStay > beforeWebStay {
		reasons = append(reasons, "channels.app.web.stay_days")
	}
	beforeWebMax := before.Channels.App.Web.MaxDays
	if beforeWebMax <= 0 {
		beforeWebMax = appchannel.DefaultWebMaxDays
	}
	afterWebMax := after.Channels.App.Web.MaxDays
	if afterWebMax <= 0 {
		afterWebMax = appchannel.DefaultWebMaxDays
	}
	if afterWebMax > beforeWebMax {
		reasons = append(reasons, "channels.app.web.max_days")
	}
	return reasons
}

func extractBudgetCapsMicros(cfg *Config) map[string]int64 {
	if cfg == nil {
		return nil
	}
	si := selfimprove.Default()
	if cfg.SelfImprovement != nil {
		si = *cfg.SelfImprovement
	}
	usdToMicros := func(usd float64) int64 {
		if usd <= 0 || math.IsNaN(usd) || math.IsInf(usd, 0) {
			return 0
		}
		return int64(math.Round(usd * 1_000_000))
	}
	return map[string]int64{
		"usage.daily_budget_micros":                    cfg.Usage.DailyBudgetMicros,
		"usage.monthly_budget_micros":                  cfg.Usage.MonthlyBudgetMicros,
		"usage.proactive_daily_budget_micros":          cfg.Usage.ProactiveDailyBudgetMicros,
		"usage.proactive_monthly_budget_micros":        cfg.Usage.ProactiveMonthlyBudgetMicros,
		"usage.self_improvement_daily_budget_micros":   cfg.Usage.SelfImprovementDailyBudgetMicros,
		"usage.self_improvement_monthly_budget_micros": cfg.Usage.SelfImprovementMonthlyBudgetMicros,
		"usage.consolidation_daily_budget_micros":      cfg.Usage.ConsolidationDailyBudgetMicros,
		"usage.consolidation_monthly_budget_micros":    cfg.Usage.ConsolidationMonthlyBudgetMicros,
		"image_generation.daily_budget_micros":         cfg.ImageGeneration.DailyBudgetMicros,
		"image_generation.monthly_budget_micros":       cfg.ImageGeneration.MonthlyBudgetMicros,
		"reviewer.budget.daily_cap_micros":             cfg.Reviewer.Budget.DailyCapMicros,
		"reviewer.budget.monthly_cap_micros":           cfg.Reviewer.Budget.MonthlyCapMicros,
		"self_improvement.per_proposal_budget_micros":  si.PerProposalBudgetMicros,
		"talk.realtime.max_session_usd":                usdToMicros(cfg.Talk.Realtime.MaxSessionUSD),
		"telephony.max_call_usd":                       usdToMicros(cfg.Telephony.MaxCallUSD),
		"telephony.monthly_budget_usd":                 usdToMicros(cfg.Telephony.MonthlyBudgetUSD),
	}
}

func extractBudgetCapValueFromMap(m map[string]any, field string) (int64, bool) {
	if len(m) == 0 {
		return 0, false
	}
	raw, ok := getNestedMapPath(m, field)
	if !ok || raw == nil {
		return 0, false
	}
	if strings.HasSuffix(field, "_usd") {
		var usd float64
		switch v := raw.(type) {
		case float64:
			usd = v
		case int64:
			usd = float64(v)
		case int:
			usd = float64(v)
		default:
			return 0, false
		}
		if usd <= 0 || math.IsNaN(usd) || math.IsInf(usd, 0) {
			return 0, true
		}
		return int64(math.Round(usd * 1_000_000)), true
	}
	v, ok := asInt64(raw)
	if !ok {
		return 0, false
	}
	if v < 0 {
		return 0, true
	}
	return v, true
}

func extractBudgetCapsForOverlay(currentEff *EffectiveConfig, defaultCaps, currentCaps map[string]int64, overlay, domainOverrides map[string]any) map[string]int64 {
	out := make(map[string]int64, len(currentCaps))
	for field := range currentCaps {
		if currentEff != nil {
			if hasOverlappingPath(currentEff.EnvPaths, field) {
				out[field] = currentCaps[field]
				continue
			}
			if currentEff.ConfigMode == ConfigModeGitOpsLocked && hasOverlappingPath(currentEff.YAMLPaths, field) {
				out[field] = currentCaps[field]
				continue
			}
		}
		if v, ok := extractBudgetCapValueFromMap(domainOverrides, field); ok {
			out[field] = v
			continue
		}
		if v, ok := extractBudgetCapValueFromMap(overlay, field); ok {
			out[field] = v
			continue
		}
		if currentEff != nil {
			if v, ok := extractBudgetCapValueFromMap(currentEff.YAMLMap, field); ok {
				out[field] = v
				continue
			}
		}
		out[field] = defaultCaps[field]
	}
	return out
}

func detectBudgetLimitIncreases(before, after *Config, baselines map[string]int64) []string {
	if before == nil || after == nil {
		return nil
	}
	beforeCaps := extractBudgetCapsMicros(before)
	afterCaps := extractBudgetCapsMicros(after)
	fields := make([]string, 0, len(afterCaps))
	for field := range afterCaps {
		fields = append(fields, field)
	}
	slices.Sort(fields)

	var reasons []string
	for _, field := range fields {
		cur := beforeCaps[field]
		prop := afterCaps[field]
		if cur == prop {
			continue
		}
		if cur > 0 && prop == 0 {
			reasons = append(reasons, field)
			continue
		}
		if cur == 0 {
			continue
		}
		if prop <= cur {
			continue
		}
		base := cur
		if baselines != nil {
			base = baselines[field]
		}
		if base > 0 && base <= math.MaxInt64/2 && prop > base*2 {
			reasons = append(reasons, field)
		}
	}
	return reasons
}

func selfImproveZoneRank(level string) int {
	switch level {
	case selfimprove.LevelOff:
		return 0
	case selfimprove.LevelProposeOnly:
		return 1
	case selfimprove.LevelBuildAndApprove:
		return 2
	case selfimprove.LevelAutoIfProven:
		return 3
	default:
		return 4
	}
}

func detectMissingToolsPolicy(before, after *Config) []ValidationFieldError {
	if after == nil || after.Agents == nil {
		return nil
	}
	beforeByID := map[string]*auraagent.Persona{}
	if before != nil && before.Agents != nil {
		for i := range before.Agents.Definitions {
			d := &before.Agents.Definitions[i]
			beforeByID[d.ID] = d
		}
	}
	var errs []ValidationFieldError
	for i := range after.Agents.Definitions {
		d := &after.Agents.Definitions[i]
		if d.ToolsPolicy != "" || len(d.Tools) > 0 {
			continue
		}
		path := fmt.Sprintf("agents.definitions[%d].tools_policy", i)
		b, existed := beforeByID[d.ID]
		if !existed {
			if !auraagent.IsBuiltinID(d.ID) && !auraagent.IsRetiredBuiltinID(d.ID) {
				errs = append(errs, ValidationFieldError{
					Path:    path,
					Message: "tools_policy is required when adding a persona with an empty tools list",
					Code:    string(configcontrol.ErrorCodePersonaToolsPolicyRequired),
				})
			}
			continue
		}
		if len(b.Tools) > 0 || (b.ToolsPolicy != "" && b.ToolsPolicy != auraagent.ToolsPolicyAll) {
			errs = append(errs, ValidationFieldError{
				Path:    path,
				Message: "tools_policy is required when emptying or clearing a persona's tools policy",
				Code:    string(configcontrol.ErrorCodePersonaToolsPolicyRequired),
			})
		}
	}
	return errs
}

type agentToolCatalogIndex struct {
	builtinDefs     []tools.Definition
	builtinNames    []string
	builtinByName   map[string]tools.Definition
	plainBuiltinSet map[string]bool
	opByToolName    map[string]operation.Descriptor
}

var cachedAgentToolCatalog = sync.OnceValue(func() agentToolCatalogIndex {
	builtinDefs := BuiltinToolDefinitions()
	builtinNames := make([]string, 0, len(builtinDefs))
	builtinByName := make(map[string]tools.Definition, len(builtinDefs))
	plainBuiltinSet := make(map[string]bool, len(builtinDefs))
	for i := range builtinDefs {
		d := builtinDefs[i]
		builtinNames = append(builtinNames, d.Name)
		builtinByName[d.Name] = d
		if d.Server == "" && !d.OptIn {
			plainBuiltinSet[d.Name] = true
		}
	}
	opDescs := OperationDescriptors()
	opByToolName := make(map[string]operation.Descriptor, len(opDescs))
	for _, desc := range opDescs {
		opByToolName[operation.ToolName(desc.ID)] = desc
	}
	return agentToolCatalogIndex{
		builtinDefs:     builtinDefs,
		builtinNames:    builtinNames,
		builtinByName:   builtinByName,
		plainBuiltinSet: plainBuiltinSet,
		opByToolName:    opByToolName,
	}
})

func detectSensitiveAgentChanges(before, after *Config) []string {
	if before == nil || after == nil {
		return nil
	}
	hasBefore := before.Agents != nil && len(before.Agents.Definitions) > 0
	hasAfter := after.Agents != nil && len(after.Agents.Definitions) > 0
	if !hasBefore && !hasAfter {
		return nil
	}
	cat := cachedAgentToolCatalog()
	builtinDefs := cat.builtinDefs
	builtinNames := cat.builtinNames
	builtinByName := cat.builtinByName
	plainBuiltinSet := cat.plainBuiltinSet
	opByToolName := cat.opByToolName
	isActingTool := func(name string) bool {
		if name == tools.OperationSearchToolName {
			return true
		}
		if tools.IsMCPEntry(name) || tools.IsPluginEntry(name) {
			return true
		}
		if tools.IsOperationEntry(name) {
			if desc, ok := opByToolName[name]; ok {
				return desc.Risk != operation.RiskRead
			}
			return true
		}
		def, ok := builtinByName[name]
		if !ok {
			return true
		}
		return def.Effectful || def.StateChanging || def.RequiresApproval || def.ExternalDispatch || def.NoStandingGrant || def.FreshApproval || def.PreviewUntilApply || def.Orchestration
	}

	type agentSnap struct {
		effPolicy      string
		toolsPolicy    string
		tools          []string
		plugins        []string
		delegatesTo    []string
		principalTools []string
		publicTools    []string
		audience       string
		a2aExpose      bool
	}
	indexAgents := func(cfg *Config) map[string]agentSnap {
		out := map[string]agentSnap{}
		if cfg.Agents == nil {
			return out
		}
		for i := range cfg.Agents.Definitions {
			adopted, keep := auraagent.AdoptRetired(&cfg.Agents.Definitions[i], builtinNames)
			if !keep {
				continue
			}
			d := &adopted
			isBuiltin := auraagent.IsBuiltinID(d.ID)
			effPolicy := d.EffectiveToolsPolicy(isBuiltin && d.ID != auraagent.GeneralID)
			effTools := slices.Clone(d.Tools)
			if isBuiltin && d.ToolsPolicy == "" && len(effTools) == 0 {
				if bt, ok := auraagent.BuiltinToolsFor(d.ID, cmp.Or(d.Audience, auraagent.AudienceOwner), builtinNames, builtinDefs); ok {
					effTools = bt
				}
			}
			effPlugins := slices.Clone(d.Plugins)
			if effPolicy == auraagent.ToolsPolicyNone {
				effPlugins = nil
			}
			expose := d.A2A != nil && d.A2A.Expose
			out[d.ID] = agentSnap{
				effPolicy:      effPolicy,
				toolsPolicy:    d.ToolsPolicy,
				tools:          effTools,
				plugins:        effPlugins,
				delegatesTo:    slices.Clone(d.DelegatesTo),
				principalTools: d.PrincipalTools,
				publicTools:    d.PublicTools,
				audience:       cmp.Or(d.Audience, auraagent.AudienceOwner),
				a2aExpose:      expose,
			}
		}
		return out
	}
	compareAgentActingRights := func(id string, b, a *agentSnap) []string {
		var out []string
		if b.effPolicy != auraagent.ToolsPolicyAll && a.effPolicy == auraagent.ToolsPolicyAll {
			out = append(out, "agents.definitions."+id+".tools_policy")
		} else if a.effPolicy == auraagent.ToolsPolicyListed {
			beforeSet := map[string]bool{}
			switch b.effPolicy {
			case auraagent.ToolsPolicyAll:
				beforeSet = plainBuiltinSet
			case auraagent.ToolsPolicyListed:
				for _, t := range b.tools {
					beforeSet[t] = true
				}
			}
			for _, t := range a.tools {
				if !beforeSet[t] && isActingTool(t) {
					out = append(out, "agents.definitions."+id+".tools")
					break
				}
			}
		}
		for _, p := range a.plugins {
			if !slices.Contains(b.plugins, p) {
				out = append(out, "agents.definitions."+id+".plugins")
				break
			}
		}
		if !slices.Contains(b.delegatesTo, "*") {
			for _, d := range a.delegatesTo {
				if !slices.Contains(b.delegatesTo, d) {
					out = append(out, "agents.definitions."+id+".delegates_to")
					break
				}
			}
		}
		if !slices.Equal(b.principalTools, a.principalTools) {
			out = append(out, "agents.definitions."+id+".principal_tools")
		}
		if !slices.Equal(b.publicTools, a.publicTools) {
			out = append(out, "agents.definitions."+id+".public_tools")
		}
		if b.audience != a.audience {
			out = append(out, "agents.definitions."+id+".audience")
		}
		if b.a2aExpose != a.a2aExpose {
			out = append(out, "agents.definitions."+id+".a2a.expose")
		}
		return out
	}
	builtinSnap := func(id, audience string) (agentSnap, bool) {
		if id == auraagent.GeneralID {
			return agentSnap{effPolicy: auraagent.ToolsPolicyAll, audience: auraagent.AudienceOwner}, true
		}
		bt, ok := auraagent.BuiltinToolsFor(id, audience, builtinNames, builtinDefs)
		return agentSnap{effPolicy: auraagent.ToolsPolicyListed, tools: bt, audience: auraagent.AudienceOwner}, ok
	}
	bMap := indexAgents(before)
	aMap := indexAgents(after)
	var reasons []string
	for id := range aMap {
		a := aMap[id]
		b, existed := bMap[id]
		if !existed {
			b, existed = builtinSnap(id, cmp.Or(a.audience, auraagent.AudienceOwner))
		}
		if !existed {
			if a.effPolicy == auraagent.ToolsPolicyAll {
				reasons = append(reasons, "agents.definitions."+id+".tools_policy")
			} else if a.effPolicy == auraagent.ToolsPolicyListed {
				for _, t := range a.tools {
					if isActingTool(t) {
						reasons = append(reasons, "agents.definitions."+id+".tools")
						break
					}
				}
			}
			if len(a.plugins) > 0 {
				reasons = append(reasons, "agents.definitions."+id+".plugins")
			}
			if len(a.delegatesTo) > 0 {
				reasons = append(reasons, "agents.definitions."+id+".delegates_to")
			}
			if len(a.principalTools) > 0 {
				reasons = append(reasons, "agents.definitions."+id+".principal_tools")
			}
			if len(a.publicTools) > 0 {
				reasons = append(reasons, "agents.definitions."+id+".public_tools")
			}
			if a.audience != "" && a.audience != auraagent.AudienceOwner {
				reasons = append(reasons, "agents.definitions."+id+".audience")
			}
			if a.a2aExpose {
				reasons = append(reasons, "agents.definitions."+id+".a2a.expose")
			}
			continue
		}
		reasons = append(reasons, compareAgentActingRights(id, &b, &a)...)
	}
	for id := range bMap {
		if _, stillPresent := aMap[id]; stillPresent {
			continue
		}
		a, isBuiltin := builtinSnap(id, auraagent.AudienceOwner)
		if !isBuiltin {
			continue
		}
		b := bMap[id]
		reasons = append(reasons, compareAgentActingRights(id, &b, &a)...)
	}
	slices.Sort(reasons)
	return reasons
}

func detectSensitiveModelBaseURLChanges(before, after *Config) []string {
	if before == nil || after == nil {
		return nil
	}
	var reasons []string
	for name := range after.Models.Definitions {
		afterDef := after.Models.Definitions[name]
		beforeDef, existed := before.Models.Definitions[name]
		if !existed {
			if strings.TrimSpace(afterDef.BaseURL) != "" {
				reasons = append(reasons, "models.definitions."+name+".base_url")
			}
			continue
		}
		if beforeDef.BaseURL != afterDef.BaseURL {
			reasons = append(reasons, "models.definitions."+name+".base_url")
		}
	}
	for name, afterProv := range after.Models.Providers {
		beforeProv, existed := before.Models.Providers[name]
		if !existed {
			if strings.TrimSpace(afterProv.BaseURL) != "" {
				reasons = append(reasons, "models.providers."+name+".base_url")
			}
			continue
		}
		if beforeProv.BaseURL != afterProv.BaseURL {
			reasons = append(reasons, "models.providers."+name+".base_url")
		}
	}
	slices.Sort(reasons)
	return reasons
}

func pathsOverlap(a, b string) bool {
	return a == b || strings.HasPrefix(a, b+".") || strings.HasPrefix(b, a+".")
}

func hasOverlappingPath(set map[string]bool, dotPath string) bool {
	if set[dotPath] {
		return true
	}
	for k := range set {
		if pathsOverlap(k, dotPath) {
			return true
		}
	}
	return false
}

func approvalRank(mode security.ApprovalMode) int {
	switch mode {
	case security.ApprovalModeStrict:
		return 3
	case security.ApprovalModeAutoSafe, "":
		return 2
	case security.ApprovalModeBypass:
		return 1
	default:
		return 0
	}
}

func sandboxRank(mode security.SandboxMode) int {
	switch mode {
	case security.SandboxModeEnforce, "":
		return 2
	case security.SandboxModeNone:
		return 1
	default:
		return 0
	}
}

func collectPatchLeafPaths(m map[string]any, prefix string) []string {
	var paths []string
	var walk func(v any, p string)
	walk = func(v any, p string) {
		switch node := v.(type) {
		case map[string]any:
			if len(node) == 0 && p != "" {
				paths = append(paths, p)
				return
			}
			for k, child := range node {
				next := k
				if p != "" {
					next = p + "." + k
				}
				walk(child, next)
			}
		default:
			if p != "" {
				paths = append(paths, p)
			}
		}
	}
	walk(m, prefix)
	return paths
}

func computeMapDiffs(before, after map[string]any, prefix string) []FieldDiff {
	keys := map[string]bool{}
	for k := range before {
		keys[k] = true
	}
	for k := range after {
		keys[k] = true
	}
	sorted := sortedKeys(keys)
	var diffs []FieldDiff
	for _, k := range sorted {
		next := k
		if prefix != "" {
			next = prefix + "." + k
		}
		bVal, bOk := before[k]
		aVal, aOk := after[k]
		if !bOk && !aOk {
			continue
		}
		bMap, bIsMap := bVal.(map[string]any)
		aMap, aIsMap := aVal.(map[string]any)
		if bIsMap || aIsMap {
			if !bIsMap {
				bMap = map[string]any{}
			}
			if !aIsMap {
				aMap = map[string]any{}
			}
			diffs = append(diffs, computeMapDiffs(bMap, aMap, next)...)
			continue
		}
		if reflect.DeepEqual(bVal, aVal) {
			continue
		}
		meta := FieldMetaForPath(next)
		diffs = append(diffs, FieldDiff{
			Path:      next,
			Pointer:   dotPathToJSONPointer(next),
			Before:    bVal,
			After:     aVal,
			Tier:      meta.Tier,
			Biometric: meta.Biometric,
			Reload:    meta.Reload,
		})
	}
	return diffs
}

func extractValidationErrors(err error) []ValidationFieldError {
	if err == nil {
		return nil
	}
	var out []ValidationFieldError
	var walk func(e error)
	walk = func(e error) {
		if e == nil {
			return
		}
		var fieldErr *configkit.FieldError
		if errors.As(e, &fieldErr) {
			out = append(out, ValidationFieldError{
				Path:    fieldErr.Path,
				Message: fieldErr.Error(),
			})
			return
		}
		if multi, ok := e.(interface{ Unwrap() []error }); ok {
			for _, sub := range multi.Unwrap() {
				walk(sub)
			}
			return
		}
		out = append(out, ValidationFieldError{
			Path:    "",
			Message: e.Error(),
		})
	}
	walk(err)
	return out
}

func sortedKeys(m map[string]bool) []string {
	if len(m) == 0 {
		return nil
	}
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func ExportDeterministicYAML(cfg *Config) ([]byte, error) {
	return exportDeterministicYAML(cfg, nil)
}

func ExportEffectiveYAML(eff *EffectiveConfig) ([]byte, error) {
	if eff == nil || eff.Config == nil {
		return nil, errors.New("effective config must not be nil")
	}
	return exportDeterministicYAML(eff.Config, eff)
}

func exportDeterministicYAML(cfg *Config, eff *EffectiveConfig) ([]byte, error) {
	if cfg == nil {
		return nil, errors.New("config must not be nil")
	}
	marshaled, err := Marshal(cfg)
	if err != nil {
		return nil, fmt.Errorf("marshal config yaml: %w", err)
	}
	var tree map[string]any
	if err := yamlv3.Unmarshal(marshaled, &tree); err != nil {
		return nil, fmt.Errorf("unmarshal config map: %w", err)
	}
	stripLoadedPersonaSouls(tree)
	stripInheritedTimezones(tree, cfg, eff)
	var buf bytes.Buffer
	enc := yamlv3.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(tree); err != nil {
		return nil, fmt.Errorf("encode deterministic yaml: %w", err)
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func stripInheritedTimezones(tree map[string]any, cfg *Config, eff *EffectiveConfig) {
	if tree == nil || cfg == nil {
		return
	}
	isInherited := func(section, key, val string) bool {
		if eff != nil {
			prov, ok := eff.Provenance[dotPathToJSONPointer(section+"."+key)]
			return !ok || prov.Source == SourceDefault
		}
		fallback := ""
		if cfg.Owner != nil {
			fallback = strings.TrimSpace(cfg.Owner.Timezone)
		}
		if fallback == "" {
			fallback = "UTC"
		}
		return strings.TrimSpace(val) == "" || strings.TrimSpace(val) == fallback
	}
	for _, item := range []struct {
		section string
		key     string
		val     string
	}{
		{"scheduler", "default_timezone", cfg.Scheduler.DefaultTimezone},
		{"proactive", "timezone", cfg.Proactive.Timezone},
		{"broadcast", "timezone", cfg.Broadcast.Timezone},
	} {
		if !isInherited(item.section, item.key, item.val) {
			continue
		}
		if secMap, ok := tree[item.section].(map[string]any); ok {
			delete(secMap, item.key)
		}
	}
}

func stripLoadedPersonaSouls(tree map[string]any) {
	agentsMap, ok := tree["agents"].(map[string]any)
	if !ok {
		return
	}
	defs, ok := agentsMap["definitions"].([]any)
	if !ok {
		return
	}
	for _, item := range defs {
		def, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if sf, ok := def["soul_file"].(string); ok && strings.TrimSpace(sf) != "" {
			delete(def, "soul")
		}
	}
}

func ParseYAMLToMap(raw []byte) (map[string]any, error) {
	if strings.TrimSpace(string(raw)) == "" {
		return nil, errors.New("YAML document must not be empty")
	}
	var tree map[string]any
	if err := yamlv3.Unmarshal(raw, &tree); err != nil {
		return nil, fmt.Errorf("parse YAML: %w", err)
	}
	if tree == nil {
		return nil, errors.New("YAML top level must be a mapping")
	}
	normalized, err := json.Marshal(tree)
	if err != nil {
		return nil, fmt.Errorf("normalize YAML to JSON: %w", err)
	}
	out, err := unmarshalJSONMapPreserveInts(normalized)
	if err != nil {
		return nil, fmt.Errorf("decode normalized map: %w", err)
	}
	return out, nil
}

func ConfigReferencesVaultSecret(cfg *Config, secretName string) bool {
	if cfg == nil || strings.TrimSpace(secretName) == "" {
		return false
	}
	needle := "vault://" + secretName
	raw, err := json.Marshal(cfg)
	if err != nil {
		return false
	}
	return bytes.Contains(raw, []byte(`"`+needle+`"`))
}

func VaultSecretReferencedSections(cfg *Config, secretName string) []string {
	if cfg == nil || strings.TrimSpace(secretName) == "" {
		return nil
	}
	needle := []byte(`"vault://` + secretName + `"`)
	val := reflect.ValueOf(*cfg)
	typ := val.Type()
	var sections []string
	for i := range typ.NumField() {
		tag := typ.Field(i).Tag.Get("json")
		name, _, _ := strings.Cut(tag, ",")
		if name == "" || name == "-" {
			continue
		}
		raw, err := json.Marshal(val.Field(i).Interface())
		if err != nil {
			continue
		}
		if bytes.Contains(raw, needle) {
			sections = append(sections, name)
		}
	}
	slices.Sort(sections)
	return sections
}
