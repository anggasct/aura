package config

import (
	"encoding/json"
	"slices"
	"strings"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/modules/selfimprove"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/storage"
)

func ClampRestoreConfig(live, backup *Config) (*Config, []storage.ClampedSettingNote) {
	if backup == nil {
		return nil, nil
	}
	clamped := cloneConfigForClamp(backup)
	if live == nil {
		return clamped, nil
	}
	var notes []storage.ClampedSettingNote
	addNote := func(path, reason string) {
		notes = append(notes, storage.ClampedSettingNote{Path: path, Reason: reason})
	}

	if approvalRank(clamped.Security.ApprovalMode) < approvalRank(live.Security.ApprovalMode) {
		clamped.Security.ApprovalMode = live.Security.ApprovalMode
		addNote("security.approval_mode", "Kept your stricter current approval setting")
	}
	if sandboxRank(clamped.Security.SandboxMode) < sandboxRank(live.Security.SandboxMode) {
		clamped.Security.SandboxMode = live.Security.SandboxMode
		addNote("security.sandbox_mode", "Kept your stricter current sandbox setting")
	}
	if live.Reviewer.Enabled && !clamped.Reviewer.Enabled {
		clamped.Reviewer.Enabled = live.Reviewer.Enabled
		addNote("reviewer.enabled", "Kept action review turned on")
	}
	if live.Reviewer.AdvisoryOnEscalated && !clamped.Reviewer.AdvisoryOnEscalated {
		clamped.Reviewer.AdvisoryOnEscalated = live.Reviewer.AdvisoryOnEscalated
		addNote("reviewer.advisory_on_escalated", "Kept review advice enabled")
	}
	if live.Reviewer.Budget.DailyCapMicros > 0 && clamped.Reviewer.Budget.DailyCapMicros < live.Reviewer.Budget.DailyCapMicros {
		clamped.Reviewer.Budget.DailyCapMicros = live.Reviewer.Budget.DailyCapMicros
		addNote("reviewer.budget.daily_cap_micros", "Kept your current reviewer daily budget")
	}
	if live.Reviewer.Budget.MonthlyCapMicros > 0 && clamped.Reviewer.Budget.MonthlyCapMicros < live.Reviewer.Budget.MonthlyCapMicros {
		clamped.Reviewer.Budget.MonthlyCapMicros = live.Reviewer.Budget.MonthlyCapMicros
		addNote("reviewer.budget.monthly_cap_micros", "Kept your current reviewer monthly budget")
	}

	if clamped.Access != nil {
		if live.Access == nil {
			if clamped.Access.StandingGrantTTL > 0 ||
				clamped.Access.Budgets.Trusted.MaxTokensPerDay > 0 ||
				clamped.Access.Budgets.Public.MaxTokensPerDay > 0 {
				clamped.Access = nil
				addNote("access", "Kept your current stricter guest access limits")
			}
		} else {
			if clamped.Access.StandingGrantTTL > live.Access.StandingGrantTTL {
				clamped.Access.StandingGrantTTL = live.Access.StandingGrantTTL
				addNote("access.standing_grant_ttl", "Kept your shorter standing grant duration")
			}
			if clamped.Access.Budgets.Trusted.MaxTokensPerDay > live.Access.Budgets.Trusted.MaxTokensPerDay {
				clamped.Access.Budgets.Trusted.MaxTokensPerDay = live.Access.Budgets.Trusted.MaxTokensPerDay
				addNote("access.budgets.trusted.max_tokens_per_day", "Kept your lower trusted daily token limit")
			}
			if clamped.Access.Budgets.Trusted.MaxTurnsPerMinute > live.Access.Budgets.Trusted.MaxTurnsPerMinute {
				clamped.Access.Budgets.Trusted.MaxTurnsPerMinute = live.Access.Budgets.Trusted.MaxTurnsPerMinute
				addNote("access.budgets.trusted.max_turns_per_minute", "Kept your lower trusted rate limit")
			}
			if clamped.Access.Budgets.Public.MaxTokensPerDay > live.Access.Budgets.Public.MaxTokensPerDay {
				clamped.Access.Budgets.Public.MaxTokensPerDay = live.Access.Budgets.Public.MaxTokensPerDay
				addNote("access.budgets.public.max_tokens_per_day", "Kept your lower public daily token limit")
			}
			if clamped.Access.Budgets.Public.MaxTurnsPerMinute > live.Access.Budgets.Public.MaxTurnsPerMinute {
				clamped.Access.Budgets.Public.MaxTurnsPerMinute = live.Access.Budgets.Public.MaxTurnsPerMinute
				addNote("access.budgets.public.max_turns_per_minute", "Kept your lower public rate limit")
			}
		}
	}

	liveSI := selfimprove.Default()
	if live.SelfImprovement != nil {
		liveSI = *live.SelfImprovement
	}
	backupSI := selfimprove.Default()
	if clamped.SelfImprovement != nil {
		backupSI = *clamped.SelfImprovement
	}
	siChanged := false
	if !liveSI.Enabled && backupSI.Enabled {
		backupSI.Enabled = false
		siChanged = true
		addNote("self_improvement.enabled", "Kept self-improvement turned off")
	}
	if liveSI.BenchmarkGateEnabled && !backupSI.BenchmarkGateEnabled {
		backupSI.BenchmarkGateEnabled = true
		siChanged = true
		addNote("self_improvement.benchmark_gate_enabled", "Kept self-improvement safety checks enabled")
	}
	if backupSI.MaxProposalsPerCycle > liveSI.MaxProposalsPerCycle {
		backupSI.MaxProposalsPerCycle = liveSI.MaxProposalsPerCycle
		siChanged = true
		addNote("self_improvement.max_proposals_per_cycle", "Kept your lower self-improvement proposal limit")
	}
	if backupSI.PerProposalBudgetMicros > liveSI.PerProposalBudgetMicros {
		backupSI.PerProposalBudgetMicros = liveSI.PerProposalBudgetMicros
		siChanged = true
		addNote("self_improvement.per_proposal_budget_micros", "Kept your lower self-improvement proposal budget")
	}
	clampSIZone := func(zoneName string, liveVal string, target *string) {
		if selfImproveZoneRank(*target) > selfImproveZoneRank(liveVal) {
			*target = liveVal
			siChanged = true
			addNote("self_improvement.zones."+zoneName, "Kept your stricter self-improvement autonomy level")
		}
	}
	clampSIZone(selfimprove.ZoneSkills, liveSI.Zones.Skills, &backupSI.Zones.Skills)
	clampSIZone(selfimprove.ZoneRoutines, liveSI.Zones.Routines, &backupSI.Zones.Routines)
	clampSIZone(selfimprove.ZoneInstructions, liveSI.Zones.Instructions, &backupSI.Zones.Instructions)
	clampSIZone(selfimprove.ZoneCuration, liveSI.Zones.Curation, &backupSI.Zones.Curation)
	clampSIZone(selfimprove.ZoneConfiguration, liveSI.Zones.Configuration, &backupSI.Zones.Configuration)
	if siChanged {
		siCopy := backupSI
		clamped.SelfImprovement = &siCopy
	}

	if live.Privacy.EgressScrub && !clamped.Privacy.EgressScrub {
		clamped.Privacy.EgressScrub = true
		addNote("privacy.egress_scrub", "Kept outgoing privacy scrubbing turned on")
	}
	if live.Privacy.LocalNEREnabled && !clamped.Privacy.LocalNEREnabled {
		clamped.Privacy.LocalNEREnabled = true
		addNote("privacy.local_ner_enabled", "Kept local privacy detection turned on")
	}
	liveClasses := live.Privacy.EffectiveClasses()
	backupClasses := clamped.Privacy.EffectiveClasses()
	missingPrivacyClass := false
	for _, cls := range liveClasses {
		if !slices.Contains(backupClasses, cls) {
			missingPrivacyClass = true
			break
		}
	}
	if missingPrivacyClass {
		clamped.Privacy.Classes = slices.Clone(liveClasses)
		addNote("privacy.classes", "Kept all current privacy protection categories")
	}

	liveWebStay := live.Channels.App.Web.StayDays
	if liveWebStay <= 0 {
		liveWebStay = appchannel.DefaultWebStayDays
	}
	backupWebStay := clamped.Channels.App.Web.StayDays
	if backupWebStay <= 0 {
		backupWebStay = appchannel.DefaultWebStayDays
	}
	if backupWebStay > liveWebStay {
		clamped.Channels.App.Web.StayDays = liveWebStay
		addNote("channels.app.web.stay_days", "Kept your shorter web sign-in duration")
	}
	liveWebMax := live.Channels.App.Web.MaxDays
	if liveWebMax <= 0 {
		liveWebMax = appchannel.DefaultWebMaxDays
	}
	backupWebMax := clamped.Channels.App.Web.MaxDays
	if backupWebMax <= 0 {
		backupWebMax = appchannel.DefaultWebMaxDays
	}
	if backupWebMax > liveWebMax {
		clamped.Channels.App.Web.MaxDays = liveWebMax
		addNote("channels.app.web.max_days", "Kept your shorter maximum web session lifetime")
	}

	liveCaps := make(map[string]struct{}, len(live.Capabilities.Enabled))
	for _, capName := range live.Capabilities.Enabled {
		liveCaps[capName] = struct{}{}
	}
	filteredCaps := make([]string, 0, len(clamped.Capabilities.Enabled))
	droppedCap := false
	for _, capName := range clamped.Capabilities.Enabled {
		if _, ok := liveCaps[capName]; ok {
			filteredCaps = append(filteredCaps, capName)
		} else {
			droppedCap = true
		}
	}
	if droppedCap {
		clamped.Capabilities.Enabled = filteredCaps
		addNote("capabilities.enabled", "Did not re-enable capabilities that are currently turned off")
	}

	clampCapMicros := func(path string, liveCap int64, backupCap *int64) {
		if liveCap > 0 && (*backupCap == 0 || *backupCap > liveCap) {
			*backupCap = liveCap
			addNote(path, "Kept your current lower spending limit")
		}
	}
	clampCapMicros("usage.daily_budget_micros", live.Usage.DailyBudgetMicros, &clamped.Usage.DailyBudgetMicros)
	clampCapMicros("usage.monthly_budget_micros", live.Usage.MonthlyBudgetMicros, &clamped.Usage.MonthlyBudgetMicros)
	clampCapMicros("usage.proactive_daily_budget_micros", live.Usage.ProactiveDailyBudgetMicros, &clamped.Usage.ProactiveDailyBudgetMicros)
	clampCapMicros("usage.proactive_monthly_budget_micros", live.Usage.ProactiveMonthlyBudgetMicros, &clamped.Usage.ProactiveMonthlyBudgetMicros)
	clampCapMicros("usage.self_improvement_daily_budget_micros", live.Usage.SelfImprovementDailyBudgetMicros, &clamped.Usage.SelfImprovementDailyBudgetMicros)
	clampCapMicros("usage.self_improvement_monthly_budget_micros", live.Usage.SelfImprovementMonthlyBudgetMicros, &clamped.Usage.SelfImprovementMonthlyBudgetMicros)
	clampCapMicros("usage.consolidation_daily_budget_micros", live.Usage.ConsolidationDailyBudgetMicros, &clamped.Usage.ConsolidationDailyBudgetMicros)
	clampCapMicros("usage.consolidation_monthly_budget_micros", live.Usage.ConsolidationMonthlyBudgetMicros, &clamped.Usage.ConsolidationMonthlyBudgetMicros)

	if live.Talk.Realtime.MaxSessionUSD > 0 && (clamped.Talk.Realtime.MaxSessionUSD == 0 || clamped.Talk.Realtime.MaxSessionUSD > live.Talk.Realtime.MaxSessionUSD) {
		clamped.Talk.Realtime.MaxSessionUSD = live.Talk.Realtime.MaxSessionUSD
		addNote("talk.realtime.max_session_usd", "Kept your lower voice session spending limit")
	}
	if live.Talk.Realtime.MaxSessionDuration > 0 && (clamped.Talk.Realtime.MaxSessionDuration == 0 || clamped.Talk.Realtime.MaxSessionDuration > live.Talk.Realtime.MaxSessionDuration) {
		clamped.Talk.Realtime.MaxSessionDuration = live.Talk.Realtime.MaxSessionDuration
		addNote("talk.realtime.max_session_duration", "Kept your shorter voice session limit")
	}

	clampAgents(live, clamped, addNote)
	clampModelBaseURLs(live, clamped, addNote)

	return clamped, notes
}

func clampAgents(live, clamped *Config, addNote func(path, reason string)) {
	if clamped.Agents == nil {
		return
	}
	liveByID := make(map[string]auraagent.Persona)
	if live.Agents != nil {
		for i := range live.Agents.Definitions {
			p := live.Agents.Definitions[i]
			liveByID[p.ID] = p
		}
	}
	for i := range clamped.Agents.Definitions {
		bp := &clamped.Agents.Definitions[i]
		lp, existed := liveByID[bp.ID]
		if !existed {
			if bp.ToolsPolicy == auraagent.ToolsPolicyAll || len(bp.Tools) > 0 {
				bp.ToolsPolicy = auraagent.ToolsPolicyNone
				bp.Tools = nil
				addNote("agents.definitions."+bp.ID+".tools", "Kept restored persona tools disabled until reviewed")
			}
			if len(bp.PrincipalTools) > 0 {
				bp.PrincipalTools = nil
				addNote("agents.definitions."+bp.ID+".principal_tools", "Kept restored guest tools disabled")
			}
			if len(bp.PublicTools) > 0 {
				bp.PublicTools = nil
				addNote("agents.definitions."+bp.ID+".public_tools", "Kept restored public tools disabled")
			}
			if bp.Audience != "" && bp.Audience != auraagent.AudienceOwner {
				bp.Audience = auraagent.AudienceOwner
				addNote("agents.definitions."+bp.ID+".audience", "Kept restored persona owner-only")
			}
			if bp.A2A != nil && bp.A2A.Expose {
				bp.A2A.Expose = false
				addNote("agents.definitions."+bp.ID+".a2a.expose", "Kept external agent sharing turned off")
			}
			continue
		}

		if personaToolsWidened(&lp, bp) {
			bp.ToolsPolicy = lp.ToolsPolicy
			bp.Tools = slices.Clone(lp.Tools)
			addNote("agents.definitions."+bp.ID+".tools", "Kept current stricter tool permissions for persona")
		}
		if stringSliceHasAdditions(lp.PrincipalTools, bp.PrincipalTools) {
			bp.PrincipalTools = slices.Clone(lp.PrincipalTools)
			addNote("agents.definitions."+bp.ID+".principal_tools", "Kept current stricter guest tool permissions")
		}
		if stringSliceHasAdditions(lp.PublicTools, bp.PublicTools) {
			bp.PublicTools = slices.Clone(lp.PublicTools)
			addNote("agents.definitions."+bp.ID+".public_tools", "Kept current stricter public tool permissions")
		}
		if audienceWidened(lp.Audience, bp.Audience) {
			bp.Audience = lp.Audience
			addNote("agents.definitions."+bp.ID+".audience", "Kept current stricter persona audience")
		}
		liveExpose := lp.A2A != nil && lp.A2A.Expose
		backupExpose := bp.A2A != nil && bp.A2A.Expose
		if !liveExpose && backupExpose {
			bp.A2A.Expose = false
			addNote("agents.definitions."+bp.ID+".a2a.expose", "Kept external agent sharing turned off")
		}
	}
}

func personaToolsWidened(live, backup *auraagent.Persona) bool {
	if live.ToolsPolicy == auraagent.ToolsPolicyAll {
		return false
	}
	if backup.ToolsPolicy == auraagent.ToolsPolicyAll {
		return true
	}
	if live.ToolsPolicy == auraagent.ToolsPolicyNone && len(backup.Tools) > 0 {
		return true
	}
	return stringSliceHasAdditions(live.Tools, backup.Tools)
}

func stringSliceHasAdditions(live, backup []string) bool {
	if len(backup) == 0 {
		return false
	}
	liveSet := make(map[string]struct{}, len(live))
	for _, s := range live {
		liveSet[s] = struct{}{}
	}
	for _, s := range backup {
		if _, ok := liveSet[s]; !ok {
			return true
		}
	}
	return false
}

func audienceWidened(live, backup string) bool {
	rank := func(aud string) int {
		switch strings.TrimSpace(aud) {
		case "", auraagent.AudienceOwner:
			return 1
		case auraagent.AudienceTrusted:
			return 2
		case auraagent.AudiencePublic:
			return 3
		default:
			return 3
		}
	}
	return rank(backup) > rank(live)
}

func clampModelBaseURLs(live, clamped *Config, addNote func(path, reason string)) {
	for name := range clamped.Models.Definitions {
		bDef := clamped.Models.Definitions[name]
		lDef, existed := live.Models.Definitions[name]
		if !existed {
			if strings.TrimSpace(bDef.BaseURL) != "" {
				bDef.BaseURL = ""
				clamped.Models.Definitions[name] = bDef
				addNote("models.definitions."+name+".base_url", "Blocked restoring custom AI endpoint address")
			}
			continue
		}
		if bDef.BaseURL != lDef.BaseURL {
			bDef.BaseURL = lDef.BaseURL
			clamped.Models.Definitions[name] = bDef
			addNote("models.definitions."+name+".base_url", "Kept your current AI endpoint address")
		}
	}
	for name, bProv := range clamped.Models.Providers {
		lProv, existed := live.Models.Providers[name]
		if !existed {
			if strings.TrimSpace(bProv.BaseURL) != "" {
				bProv.BaseURL = ""
				clamped.Models.Providers[name] = bProv
				addNote("models.providers."+name+".base_url", "Blocked restoring custom AI provider endpoint address")
			}
			continue
		}
		if bProv.BaseURL != lProv.BaseURL {
			bProv.BaseURL = lProv.BaseURL
			clamped.Models.Providers[name] = bProv
			addNote("models.providers."+name+".base_url", "Kept your current AI provider endpoint address")
		}
	}
}

func ClampRestoreSnapshotJSON(baseYAMLPath, liveSnapshotJSON, backupSnapshotJSON string) (string, []storage.ClampedSettingNote, error) {
	liveMap := map[string]any{}
	if strings.TrimSpace(liveSnapshotJSON) != "" {
		if err := json.Unmarshal([]byte(liveSnapshotJSON), &liveMap); err != nil {
			return "", nil, err
		}
	}
	backupMap := map[string]any{}
	if strings.TrimSpace(backupSnapshotJSON) != "" {
		if err := json.Unmarshal([]byte(backupSnapshotJSON), &backupMap); err != nil {
			return "", nil, err
		}
	}
	liveEff, err := LoadEffective(&EffectiveOptions{BaseYAMLPath: baseYAMLPath, OverlayMap: liveMap})
	if err != nil {
		return "", nil, err
	}
	backupEff, err := LoadEffective(&EffectiveOptions{BaseYAMLPath: baseYAMLPath, OverlayMap: backupMap})
	if err != nil {
		return "", nil, err
	}
	clampedCfg, notes := ClampRestoreConfig(liveEff.Config, backupEff.Config)
	if len(notes) == 0 {
		return backupSnapshotJSON, nil, nil
	}
	clampedMap, err := configToOverlayMap(clampedCfg)
	if err != nil {
		return "", nil, err
	}
	raw, err := json.Marshal(clampedMap)
	if err != nil {
		return "", nil, err
	}
	return string(raw), notes, nil
}

func configToOverlayMap(cfg *Config) (map[string]any, error) {
	raw, err := json.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func cloneConfigForClamp(src *Config) *Config {
	raw, err := json.Marshal(src)
	if err != nil {
		cp := *src
		return &cp
	}
	var dst Config
	if err := json.Unmarshal(raw, &dst); err != nil {
		cp := *src
		return &cp
	}
	_ = configkit.Duration(0)
	return &dst
}
