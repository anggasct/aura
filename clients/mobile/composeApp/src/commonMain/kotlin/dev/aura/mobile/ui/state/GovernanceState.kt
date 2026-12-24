package dev.aura.mobile.ui.state

import dev.aura.mobile.protocol.ClientErrorDetailResponse
import dev.aura.mobile.protocol.ClientErrorGroupView
import dev.aura.mobile.protocol.ClientErrorSummary
import dev.aura.mobile.protocol.DiagnosticsHealthFinding
import dev.aura.mobile.protocol.EvalCaseItem
import dev.aura.mobile.protocol.EvalCompareView
import dev.aura.mobile.protocol.EvalRunItem
import dev.aura.mobile.protocol.ImproveProposalDetail
import dev.aura.mobile.protocol.ImproveProposalItem
import dev.aura.mobile.protocol.ImproveRunItem
import dev.aura.mobile.protocol.ImproveStatusView
import dev.aura.mobile.protocol.LimitationDetailView
import dev.aura.mobile.protocol.LimitationItem
import dev.aura.mobile.protocol.LimitationSummaryView
import dev.aura.mobile.protocol.PairedDeviceItem
import dev.aura.mobile.protocol.ReviewerDecisionItem
import dev.aura.mobile.protocol.ReviewerDigestView
import dev.aura.mobile.protocol.ReviewerRuleDetail
import dev.aura.mobile.protocol.ReviewerRuleSummary
import dev.aura.mobile.protocol.ReviewerStatusView
import dev.aura.mobile.protocol.ReviewerSuggestionItem
import dev.aura.mobile.protocol.SecurityStatusView
import dev.aura.mobile.protocol.SmartHomeEntityItem
import dev.aura.mobile.protocol.SmartHomeOverriddenRule
import dev.aura.mobile.protocol.SmartHomeOverrideItem
import dev.aura.mobile.protocol.SmartHomeRuleItem
import dev.aura.mobile.protocol.SmartHomeStatusView
import dev.aura.mobile.protocol.UsageEntryItem
import dev.aura.mobile.protocol.UsageStatusView

enum class ReviewerSafetyTab(val label: String) {
    RULES("Rules"),
    SUGGESTIONS("Suggestions"),
    DECISIONS("Decisions"),
    SECURITY_BUDGET("Security & Budget"),
}

data class ReviewerSafetyState(
    val activeTab: ReviewerSafetyTab = ReviewerSafetyTab.RULES,
    val loading: Boolean = false,
    val busyAction: String? = null,
    val error: String? = null,
    val reviewerAvailable: Boolean = false,
    val status: ReviewerStatusView = ReviewerStatusView(),
    val ruleEffectFilter: String = "all",
    val ruleEnabledOnly: Boolean = false,
    val rules: List<ReviewerRuleSummary> = emptyList(),
    val selectedRuleDetail: ReviewerRuleDetail? = null,
    val suggestions: List<ReviewerSuggestionItem> = emptyList(),
    val decisions: List<ReviewerDecisionItem> = emptyList(),
    val digest: ReviewerDigestView = ReviewerDigestView(),
    val securityStatus: SecurityStatusView = SecurityStatusView(),
    val usageStatus: UsageStatusView = UsageStatusView(),
    val usageEntries: List<UsageEntryItem> = emptyList(),
    val showUsageEntries: Boolean = false,
    val pendingDowngradePrompt: SecurityDowngradePrompt? = null,
)

data class SecurityDowngradePrompt(
    val kind: String,
    val currentMode: String,
    val targetMode: String,
    val summary: String,
)

data class PairedDevicesState(
    val loading: Boolean = false,
    val busyDeviceId: String? = null,
    val error: String? = null,
    val devices: List<PairedDeviceItem> = emptyList(),
)

enum class HealthEvolutionTab(val label: String) {
    LIMITATIONS("Limitations"),
    SELF_IMPROVEMENT("Self-Improvement"),
    EVALS("Evals"),
    CLIENT_ERRORS("Diagnostics"),
}

data class HealthEvolutionState(
    val activeTab: HealthEvolutionTab = HealthEvolutionTab.LIMITATIONS,
    val loading: Boolean = false,
    val busyAction: String? = null,
    val asyncNotice: String? = null,
    val error: String? = null,
    val limitationStatusFilter: String = "open",
    val limitationSummary: LimitationSummaryView = LimitationSummaryView(),
    val limitations: List<LimitationItem> = emptyList(),
    val selectedLimitation: LimitationDetailView? = null,
    val improveStatus: ImproveStatusView = ImproveStatusView(),
    val improveProposals: List<ImproveProposalItem> = emptyList(),
    val selectedProposal: ImproveProposalDetail? = null,
    val improveRuns: List<ImproveRunItem> = emptyList(),
    val evalStatusFilter: String = "active",
    val evalCases: List<EvalCaseItem> = emptyList(),
    val evalRuns: List<EvalRunItem> = emptyList(),
    val evalCompare: EvalCompareView? = null,
    val clientErrorStatusFilter: String = "open",
    val clientErrorPlatformFilter: String = "all",
    val clientErrorSummary: ClientErrorSummary = ClientErrorSummary(),
    val diagnosticsHealthFindings: List<DiagnosticsHealthFinding> = emptyList(),
    val browserRuntimeActive: Boolean? = null,
    val browserRuntimeVerified: Boolean = false,
    val browserRuntimeVersion: String = "",
    val interpreterReadyCount: Int = 0,
    val interpreterTotalCount: Int = 0,
    val clientErrorGroups: List<ClientErrorGroupView> = emptyList(),
    val selectedClientErrorDetail: ClientErrorDetailResponse? = null,
)

enum class SmartHomeTab(val label: String) {
    CONTROLS("Controls"),
    ALLOWLIST("Allowlist"),
    RULES("Rules"),
}

data class SmartHomeState(
    val activeTab: SmartHomeTab = SmartHomeTab.CONTROLS,
    val loading: Boolean = false,
    val busyEntityId: String? = null,
    val error: String? = null,
    val status: SmartHomeStatusView = SmartHomeStatusView(),
    val entities: List<SmartHomeEntityItem> = emptyList(),
    val allEntities: List<SmartHomeEntityItem> = emptyList(),
    val rules: List<SmartHomeRuleItem> = emptyList(),
    val overrides: List<SmartHomeOverrideItem> = emptyList(),
    val recentOverriddenRules: List<SmartHomeOverriddenRule> = emptyList(),
) {
    val pendingCount: Int
        get() = allEntities.count { it.status == "pending" }
}
