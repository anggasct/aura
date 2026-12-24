package dev.aura.mobile.ui.screens

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.ime
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.union
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.aura.mobile.protocol.ClientErrorDetailResponse
import dev.aura.mobile.protocol.ClientErrorGroupView
import dev.aura.mobile.protocol.ClientErrorSummary
import dev.aura.mobile.protocol.DiagnosticsHealthFinding
import dev.aura.mobile.protocol.EvalCaseItem
import dev.aura.mobile.protocol.EvalCompareView
import dev.aura.mobile.protocol.EvalRunItem
import dev.aura.mobile.protocol.GovernanceParsers
import dev.aura.mobile.protocol.ImproveProposalDetail
import dev.aura.mobile.protocol.ImproveProposalItem
import dev.aura.mobile.protocol.ImproveRunItem
import dev.aura.mobile.protocol.ImproveStatusView
import dev.aura.mobile.protocol.LimitationDetailView
import dev.aura.mobile.protocol.LimitationItem
import dev.aura.mobile.protocol.LimitationSummaryView
import dev.aura.mobile.ui.components.AuraActionButton
import dev.aura.mobile.ui.components.AuraButtonVariant
import dev.aura.mobile.ui.components.AuraConfirmSheet
import dev.aura.mobile.ui.components.AuraIconAction
import dev.aura.mobile.ui.components.AuraModalBottomSheet
import dev.aura.mobile.ui.components.AuraPillChip
import dev.aura.mobile.ui.components.AuraTabItem
import dev.aura.mobile.ui.components.AuraTabStrip
import dev.aura.mobile.ui.components.AuraTextField
import dev.aura.mobile.ui.components.AuraTopBar
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.HealthEvolutionState
import dev.aura.mobile.ui.state.HealthEvolutionTab
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.AuraSpacing
import dev.aura.mobile.ui.theme.LocalAuraColors
import dev.aura.mobile.ui.theme.LocalAuraMonoFont

@Immutable
data class HealthEvolutionCallbacks(
    val onBack: () -> Unit,
    val onRefresh: () -> Unit,
    val onSelectTab: (HealthEvolutionTab) -> Unit,
    val onFilterLimitations: (String) -> Unit,
    val onInspectLimitation: (String) -> Unit,
    val onDismissLimitationDetail: () -> Unit,
    val onAddLimitation: (summary: String, category: String, severity: String) -> Unit,
    val onTriageLimitation: (id: String, status: String, note: String) -> Unit,
    val onPromoteLimitationToEval: (id: String, slug: String) -> Unit,
    val onInspectProposal: (String) -> Unit,
    val onDismissProposalDetail: () -> Unit,
    val onDecideProposal: (id: String, decision: String) -> Unit,
    val onUndoProposal: (id: String, reason: String) -> Unit,
    val onChangeZoneLevel: (zone: String, level: String) -> Unit,
    val onControlImproveLoop: (action: String) -> Unit,
    val onRunImproveNow: () -> Unit,
    val onFilterEvals: (String) -> Unit,
    val onRunEvals: (mode: String) -> Unit,
    val onActivateEval: (id: String) -> Unit,
    val onRetireEval: (id: String, reason: String) -> Unit,
    val onCompareEvals: (baselineId: String, candidateId: String) -> Unit,
    val onFilterClientErrorsStatus: (String) -> Unit = {},
    val onFilterClientErrorsPlatform: (String) -> Unit = {},
    val onInspectClientError: (String) -> Unit = {},
    val onDismissClientErrorDetail: () -> Unit = {},
    val onUpdateClientErrorStatus: (groupId: String, status: String) -> Unit = { _, _ -> },
    val onPromoteClientErrorToLimitation: (groupId: String, note: String?) -> Unit = { _, _ -> },
    val onDeleteClientError: (groupId: String) -> Unit = {},
    val onInstallBrowserRuntime: () -> Unit = {},
    val onInstallCodeRuntimes: () -> Unit = {},
    val onCreateStationBackup: () -> Unit = {},
)

@Composable
fun HealthEvolutionScreen(
    state: HealthEvolutionState,
    callbacks: HealthEvolutionCallbacks,
) {
    val c = LocalAuraColors.current
    var showLogLimitationSheet by remember { mutableStateOf(false) }
    var draftLimitationSummary by remember { mutableStateOf("") }

    Column(
        modifier = Modifier
            .fillMaxSize()
            .background(c.bg)
            .windowInsetsPadding(WindowInsets.ime.union(WindowInsets.navigationBars)),
    ) {
        AuraTopBar(
            title = "Health & Evolution",
            onNavigateBack = callbacks.onBack,
            showBottomDivider = false,
            actions = {
                if (state.activeTab == HealthEvolutionTab.LIMITATIONS) {
                    AuraIconAction(
                        icon = AuraIcons.Plus,
                        contentDescription = "Log Limitation",
                        onClick = { showLogLimitationSheet = true },
                        enabled = state.busyAction == null,
                        tint = c.ink,
                    )
                }
                AuraIconAction(
                    icon = AuraIcons.Retry,
                    contentDescription = "Refresh",
                    onClick = callbacks.onRefresh,
                    tint = c.ink2,
                )
            },
        )

        AuraTabStrip(
            tabs = HealthEvolutionTab.entries.map { AuraTabItem(id = it, label = it.label) },
            selected = state.activeTab,
            onSelect = callbacks.onSelectTab,
        )

        HorizontalDivider(color = c.hairline)

        if (!state.asyncNotice.isNullOrBlank()) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(horizontal = 16.dp, vertical = 8.dp)
                    .clip(RoundedCornerShape(AuraRadius.Md))
                    .background(c.surface2)
                    .border(1.dp, c.hairlineStrong, RoundedCornerShape(AuraRadius.Md))
                    .padding(12.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                Icon(AuraIcons.Layers, contentDescription = null, tint = c.ink2, modifier = Modifier.size(16.dp))
                Text(state.asyncNotice, style = MaterialTheme.typography.bodySmall, color = c.ink)
            }
        }

        if (!state.error.isNullOrBlank()) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(horizontal = 16.dp, vertical = 8.dp)
                    .clip(RoundedCornerShape(AuraRadius.Md))
                    .background(c.dangerBg)
                    .border(1.dp, c.danger.copy(alpha = 0.4f), RoundedCornerShape(AuraRadius.Md))
                    .padding(12.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                Icon(AuraIcons.AlertTriangle, contentDescription = null, tint = c.danger, modifier = Modifier.size(16.dp))
                Text(state.error, style = MaterialTheme.typography.bodySmall, color = c.ink)
            }
        }

        if (state.loading) {
            HubLoadingSkeleton()
        } else {
            when (state.activeTab) {
                HealthEvolutionTab.LIMITATIONS -> LimitationsTabContent(
                    summary = state.limitationSummary,
                    items = state.limitations,
                    statusFilter = state.limitationStatusFilter,
                    onFilterStatus = callbacks.onFilterLimitations,
                    onInspect = callbacks.onInspectLimitation,
                )
                HealthEvolutionTab.SELF_IMPROVEMENT -> SelfImproveTabContent(
                    status = state.improveStatus,
                    proposals = state.improveProposals,
                    runs = state.improveRuns,
                    busy = state.busyAction != null,
                    onInspectProposal = callbacks.onInspectProposal,
                    onDecideProposal = callbacks.onDecideProposal,
                    onUndoProposal = callbacks.onUndoProposal,
                    onChangeZoneLevel = callbacks.onChangeZoneLevel,
                    onControlLoop = callbacks.onControlImproveLoop,
                    onRunNow = callbacks.onRunImproveNow,
                )
                HealthEvolutionTab.EVALS -> EvalsTabContent(
                    cases = state.evalCases,
                    runs = state.evalRuns,
                    compare = state.evalCompare,
                    statusFilter = state.evalStatusFilter,
                    busy = state.busyAction != null,
                    onFilterStatus = callbacks.onFilterEvals,
                    onRunEvals = callbacks.onRunEvals,
                    onActivateEval = callbacks.onActivateEval,
                    onRetireEval = callbacks.onRetireEval,
                    onCompareEvals = callbacks.onCompareEvals,
                )
                HealthEvolutionTab.CLIENT_ERRORS -> DiagnosticsClientErrorsTabContent(
                    state = state,
                    callbacks = callbacks,
                )
            }
        }
    }

    AuraConfirmSheet(
        visible = showLogLimitationSheet,
        title = "Log Limitation",
        onDismiss = { showLogLimitationSheet = false },
        confirmLabel = "Log",
        confirmEnabled = draftLimitationSummary.isNotBlank(),
        onConfirm = {
            if (draftLimitationSummary.isNotBlank()) {
                callbacks.onAddLimitation(draftLimitationSummary.trim(), "missing_capability", "medium")
                draftLimitationSummary = ""
                showLogLimitationSheet = false
            }
        },
    ) {
        AuraTextField(
            value = draftLimitationSummary,
            onValueChange = { draftLimitationSummary = it.take(240) },
            label = "MISSING CAPABILITY OR BEHAVIOR",
            placeholder = "Describe what Aura couldn't do…",
            singleLine = false,
            maxLines = 4,
        )
    }

    state.selectedLimitation?.let { detail ->
        LimitationDetailSheet(
            detail = detail,
            onDismiss = callbacks.onDismissLimitationDetail,
            onTriage = { status, note -> callbacks.onTriageLimitation(detail.id, status, note) },
            onPromoteEval = { slug -> callbacks.onPromoteLimitationToEval(detail.id, slug) },
        )
    }

    state.selectedProposal?.let { detail ->
        ProposalDetailSheet(
            detail = detail,
            onDismiss = callbacks.onDismissProposalDetail,
            onApprove = { callbacks.onDecideProposal(detail.id, "approve") },
            onReject = { callbacks.onDecideProposal(detail.id, "reject") },
            onUndo = { reason -> callbacks.onUndoProposal(detail.id, reason) },
        )
    }

    state.selectedClientErrorDetail?.let { detail ->
        ClientErrorDetailSheet(
            detail = detail,
            busy = state.busyAction != null,
            onDismiss = callbacks.onDismissClientErrorDetail,
            onUpdateStatus = { nextStatus -> callbacks.onUpdateClientErrorStatus(detail.group.id, nextStatus) },
            onPromoteToLimitation = { callbacks.onPromoteClientErrorToLimitation(detail.group.id, null) },
            onDelete = { callbacks.onDeleteClientError(detail.group.id) },
        )
    }
}

@Composable
private fun LimitationsTabContent(
    summary: LimitationSummaryView,
    items: List<LimitationItem>,
    statusFilter: String,
    onFilterStatus: (String) -> Unit,
    onInspect: (String) -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current

    LazyColumn(
        modifier = Modifier.fillMaxSize(),
        contentPadding = PaddingValues(16.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        item {
            val openCount = summary.countsByStatus["open"] ?: 0
            val wantedCount = summary.countsByStatus["wanted"] ?: 0
            Text(
                text = "Open: $openCount · Wanted: $wantedCount · Tainted: ${summary.quarantinedTaintedCount}",
                fontFamily = mono,
                fontSize = 11.sp,
                color = c.ink2,
            )
        }
        item {
            Row(
                modifier = Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()),
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                for (st in listOf("open", "wanted", "resolved", "by_design", "all")) {
                    AuraPillChip(
                        label = st.replace("_", " ").replaceFirstChar { it.uppercase() },
                        selected = statusFilter == st,
                        onClick = { onFilterStatus(st) },
                    )
                }
            }
        }
        if (items.isEmpty()) {
            item {
                HubEmptyState(
                    title = "No limitations in view",
                    subtitle = "Observed tool failures and logged capability gaps appear here.",
                )
            }
        } else {
            items(items, key = { it.id }) { item ->
                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(AuraRadius.Lg))
                        .background(c.surface)
                        .border(1.dp, if (item.tainted) c.warn.copy(alpha = 0.5f) else c.hairline, RoundedCornerShape(AuraRadius.Lg))
                        .clickable { onInspect(item.id) }
                        .padding(14.dp),
                    verticalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                    Row(
                        modifier = Modifier.fillMaxWidth(),
                        horizontalArrangement = Arrangement.SpaceBetween,
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Text(item.summary.ifBlank { item.id }, style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold), color = c.ink, modifier = Modifier.weight(1f))
                        StatusChip(
                            text = item.severity,
                            fg = if (item.severity == "high" || item.severity == "critical") c.danger else c.warn,
                            bg = c.surface2,
                        )
                    }
                    Text(
                        text = "${item.status} · ${item.capabilityGroup} · ×${item.count}",
                        fontFamily = mono,
                        fontSize = 11.sp,
                        color = c.ink3,
                    )
                }
            }
        }
    }
}

enum class ImproveProposalAction {
    APPROVE,
    REJECT,
    UNDO,
}

fun improveProposalActionsFor(status: String): List<ImproveProposalAction> =
    when (status.trim().lowercase()) {
        "awaiting_approval" -> listOf(ImproveProposalAction.APPROVE, ImproveProposalAction.REJECT)
        "promoted" -> listOf(ImproveProposalAction.UNDO)
        else -> emptyList()
    }

@Composable
private fun SelfImproveTabContent(
    status: ImproveStatusView,
    proposals: List<ImproveProposalItem>,
    runs: List<ImproveRunItem>,
    busy: Boolean,
    onInspectProposal: (String) -> Unit,
    onDecideProposal: (String, String) -> Unit,
    onUndoProposal: (String, String) -> Unit,
    onChangeZoneLevel: (String, String) -> Unit,
    onControlLoop: (String) -> Unit,
    onRunNow: () -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    var pickingZone by remember { mutableStateOf<Pair<String, String>?>(null) }

    LazyColumn(
        modifier = Modifier.fillMaxSize(),
        contentPadding = PaddingValues(16.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        item {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(AuraRadius.Lg))
                    .background(c.surface)
                    .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Lg))
                    .padding(14.dp),
                verticalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.SpaceBetween,
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Text("Self-Improvement Loop", style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold), color = c.ink)
                    StatusChip(
                        text = when {
                            !status.enabled -> "Disabled"
                            status.paused -> "Paused"
                            else -> "Active"
                        },
                        fg = if (status.enabled && !status.paused) c.ok else c.warn,
                        bg = c.surface2,
                    )
                }
                Text(
                    text = "${status.activeProposals} active · ${status.awaitingApproval} awaiting approval · ${status.promotedTotal} promoted",
                    fontFamily = mono,
                    fontSize = 11.sp,
                    color = c.ink3,
                )
                Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    AuraActionButton(
                        label = if (status.paused) "Resume Loop" else "Pause Loop",
                        compact = true,
                        fullWidth = true,
                        enabled = !busy && status.enabled,
                        onClick = { onControlLoop(if (status.paused) "resume" else "pause") },
                        modifier = Modifier.weight(1f),
                    )
                    AuraActionButton(
                        label = "Run Cycle",
                        variant = AuraButtonVariant.Primary,
                        compact = true,
                        fullWidth = true,
                        enabled = !busy && status.enabled && !status.paused,
                        onClick = onRunNow,
                        modifier = Modifier.weight(1f),
                    )
                }
            }
        }

        if (status.zones.isNotEmpty()) {
            item {
                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(AuraRadius.Lg))
                        .background(c.surface)
                        .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Lg))
                        .padding(14.dp),
                    verticalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    Text("Autonomy Zones", style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold), color = c.ink)
                    for ((zone, level) in status.zones.entries.sortedBy { it.key }) {
                        val isConfig = zone == "configuration"
                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            horizontalArrangement = Arrangement.SpaceBetween,
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            Column(modifier = Modifier.weight(1f)) {
                                Text(zone.replaceFirstChar { it.uppercase() }, style = MaterialTheme.typography.bodySmall.copy(fontWeight = FontWeight.Medium), color = c.ink)
                                Text(
                                    text = if (isConfig) "hard cap: propose_only" else "autonomy level",
                                    fontFamily = mono,
                                    fontSize = 11.sp,
                                    color = c.ink3,
                                )
                            }
                            AuraPillChip(
                                label = level.replace("_", " "),
                                trailingIcon = AuraIcons.ChevronDown,
                                enabled = !busy,
                                onClick = { pickingZone = zone to level },
                            )
                        }
                    }
                }
            }
        }

        items(proposals, key = { it.id }) { prop ->
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(AuraRadius.Lg))
                    .background(c.surface)
                    .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Lg))
                    .clickable { onInspectProposal(prop.id) }
                    .padding(14.dp),
                verticalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.SpaceBetween,
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Text(prop.title.ifBlank { prop.id }, style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold), color = c.ink, modifier = Modifier.weight(1f))
                    StatusChip(
                        text = prop.status,
                        fg = when (prop.status.trim().lowercase()) {
                            "promoted" -> c.ok
                            "awaiting_approval" -> c.warn
                            else -> c.ink3
                        },
                        bg = c.surface2,
                    )
                }
                Text(
                    text = "${prop.zone} · ${prop.targetKey} · ${GovernanceParsers.formatMicrosUsd(prop.costMicros)}",
                    fontFamily = mono,
                    fontSize = 11.sp,
                    color = c.ink3,
                )
                val actions = improveProposalActionsFor(prop.status)
                if (actions.isNotEmpty()) {
                    Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        if (ImproveProposalAction.APPROVE in actions) {
                            AuraActionButton(
                                label = "Approve",
                                variant = AuraButtonVariant.Primary,
                                compact = true,
                                fullWidth = true,
                                enabled = !busy,
                                onClick = { onDecideProposal(prop.id, "approve") },
                                modifier = Modifier.weight(1f),
                            )
                        }
                        if (ImproveProposalAction.REJECT in actions) {
                            AuraActionButton(
                                label = "Reject",
                                variant = AuraButtonVariant.Destructive,
                                compact = true,
                                fullWidth = true,
                                enabled = !busy,
                                onClick = { onDecideProposal(prop.id, "reject") },
                                modifier = Modifier.weight(1f),
                            )
                        }
                        if (ImproveProposalAction.UNDO in actions) {
                            AuraActionButton(
                                label = "Undo Applied Change",
                                variant = AuraButtonVariant.Destructive,
                                compact = true,
                                fullWidth = true,
                                enabled = !busy,
                                onClick = { onUndoProposal(prop.id, "owner rollback from mobile") },
                            )
                        }
                    }
                }
            }
        }

        if (runs.isNotEmpty()) {
            item {
                Text("Recent Runs", style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold), color = c.ink)
            }
            items(runs, key = { it.id }) { run ->
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(AuraRadius.Md))
                        .background(c.surface)
                        .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Md))
                        .padding(12.dp),
                    horizontalArrangement = Arrangement.SpaceBetween,
                ) {
                    Column(modifier = Modifier.weight(1f)) {
                        Text("${run.kind} · ${run.outcome}", style = MaterialTheme.typography.bodySmall.copy(fontWeight = FontWeight.Medium), color = c.ink)
                        Text("${run.proposalsCreated} created · ${run.proposalsPromoted} promoted", fontFamily = mono, fontSize = 11.sp, color = c.ink3)
                    }
                    Text(GovernanceParsers.formatMicrosUsd(run.costMicros), fontFamily = mono, fontSize = 11.sp, color = c.ink2)
                }
            }
        }
    }

    pickingZone?.let { (zone, currentLevel) ->
        val isConfig = zone == "configuration"
        val allowedLevels = if (isConfig) {
            listOf("off", "propose_only")
        } else {
            listOf("off", "propose_only", "build_and_approve", "auto_if_proven")
        }
        AuraModalBottomSheet(
            visible = true,
            onDismiss = { pickingZone = null },
        ) {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(horizontal = AuraSpacing.Xl)
                    .padding(bottom = AuraSpacing.Xl),
                verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
            ) {
                Text(
                    text = "${zone.replaceFirstChar { it.uppercase() }} Autonomy",
                    style = MaterialTheme.typography.titleMedium,
                    color = c.ink,
                )
                if (isConfig) {
                    Text(
                        text = "Configuration zone is capped at propose_only.",
                        style = MaterialTheme.typography.bodySmall,
                        color = c.ink3,
                    )
                }
                for (level in allowedLevels) {
                    AuraActionButton(
                        label = level.replace("_", " "),
                        variant = if (level == currentLevel) AuraButtonVariant.Primary else AuraButtonVariant.Secondary,
                        fullWidth = true,
                        onClick = {
                            if (level != currentLevel) {
                                onChangeZoneLevel(zone, level)
                            }
                            pickingZone = null
                        },
                    )
                }
            }
        }
    }
}

@Composable
private fun EvalsTabContent(
    cases: List<EvalCaseItem>,
    runs: List<EvalRunItem>,
    compare: EvalCompareView?,
    statusFilter: String,
    busy: Boolean,
    onFilterStatus: (String) -> Unit,
    onRunEvals: (String) -> Unit,
    onActivateEval: (String) -> Unit,
    onRetireEval: (String, String) -> Unit,
    onCompareEvals: (String, String) -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    var pickingZone by remember { mutableStateOf<Pair<String, String>?>(null) }

    LazyColumn(
        modifier = Modifier.fillMaxSize(),
        contentPadding = PaddingValues(16.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        item {
            Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                AuraActionButton(
                    label = "Run Deterministic",
                    variant = AuraButtonVariant.Primary,
                    compact = true,
                    fullWidth = true,
                    enabled = !busy,
                    onClick = { onRunEvals("deterministic") },
                    modifier = Modifier.weight(1f),
                )
                if (runs.size >= 2) {
                    AuraActionButton(
                        label = "Compare Latest",
                        compact = true,
                        fullWidth = true,
                        enabled = !busy,
                        onClick = { onCompareEvals(runs[1].id, runs[0].id) },
                        modifier = Modifier.weight(1f),
                    )
                }
            }
        }
        compare?.let { cmp ->
            item {
                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(AuraRadius.Md))
                        .background(c.surface2)
                        .border(1.dp, c.hairlineStrong, RoundedCornerShape(AuraRadius.Md))
                        .padding(12.dp),
                    verticalArrangement = Arrangement.spacedBy(4.dp),
                ) {
                    Text("Comparison: ${cmp.verdict}", style = MaterialTheme.typography.labelLarge.copy(fontWeight = FontWeight.SemiBold), color = c.ink)
                    Text(
                        text = "+${cmp.improved} improved · -${cmp.regressed} regressed · ${cmp.unchanged} unchanged",
                        fontFamily = mono,
                        fontSize = 11.sp,
                        color = c.ink2,
                    )
                }
            }
        }
        item {
            Row(
                modifier = Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()),
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                for (st in listOf("active", "proposed", "retired", "all")) {
                    AuraPillChip(
                        label = st.replaceFirstChar { it.uppercase() },
                        selected = statusFilter == st,
                        onClick = { onFilterStatus(st) },
                    )
                }
            }
        }
        items(cases, key = { it.id }) { ev ->
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(AuraRadius.Lg))
                    .background(c.surface)
                    .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Lg))
                    .padding(14.dp),
                verticalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.SpaceBetween,
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Text(ev.title.ifBlank { ev.slug }, style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold), color = c.ink, modifier = Modifier.weight(1f))
                    StatusChip(text = ev.status, fg = if (ev.status == "active") c.ok else c.ink3, bg = c.surface2)
                }
                Text("${ev.slug} · ${ev.kind} · v${ev.version}", fontFamily = mono, fontSize = 11.sp, color = c.ink3)
                Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    if (ev.status == "proposed") {
                        AuraActionButton(
                            label = "Activate (Biometric)",
                            variant = AuraButtonVariant.Primary,
                            compact = true,
                            fullWidth = true,
                            enabled = !busy,
                            onClick = { onActivateEval(ev.id) },
                            modifier = Modifier.weight(1f),
                        )
                    }
                    if (ev.status != "retired") {
                        AuraActionButton(
                            label = "Retire",
                            variant = AuraButtonVariant.Destructive,
                            compact = true,
                            fullWidth = true,
                            enabled = !busy,
                            onClick = { onRetireEval(ev.id, "retired by owner from mobile") },
                            modifier = Modifier.weight(1f),
                        )
                    }
                }
            }
        }
    }
}

@Composable
private fun LimitationDetailSheet(
    detail: LimitationDetailView,
    onDismiss: () -> Unit,
    onTriage: (status: String, note: String) -> Unit,
    onPromoteEval: (slug: String) -> Unit,
) {
    val c = LocalAuraColors.current
    var note by remember(detail.id) { mutableStateOf(detail.triageNote) }
    AuraModalBottomSheet(
        visible = true,
        onDismiss = onDismiss,
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = AuraSpacing.Xl)
                .padding(bottom = AuraSpacing.Xl),
            verticalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
        ) {
            Text(detail.summary.ifBlank { detail.id }, style = MaterialTheme.typography.titleMedium, color = c.ink)
            if (detail.detail.isNotBlank()) {
                Text(detail.detail, style = MaterialTheme.typography.bodyMedium, color = c.ink2)
            }
            AuraTextField(
                value = note,
                onValueChange = { note = it.take(256) },
                label = "TRIAGE NOTE",
                placeholder = "Optional note…",
                singleLine = true,
            )
            Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm)) {
                AuraActionButton(
                    label = "Wanted",
                    compact = true,
                    fullWidth = true,
                    onClick = { onTriage("wanted", note) },
                    modifier = Modifier.weight(1f),
                )
                AuraActionButton(
                    label = "Resolve",
                    variant = AuraButtonVariant.Primary,
                    compact = true,
                    fullWidth = true,
                    onClick = { onTriage("resolved", note) },
                    modifier = Modifier.weight(1f),
                )
            }
            Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm)) {
                AuraActionButton(
                    label = "Promote Eval",
                    compact = true,
                    fullWidth = true,
                    onClick = { onPromoteEval("lim-${detail.id.take(12)}") },
                    modifier = Modifier.weight(1f),
                )
                AuraActionButton(
                    label = "Close",
                    variant = AuraButtonVariant.Subtle,
                    compact = true,
                    fullWidth = true,
                    onClick = onDismiss,
                    modifier = Modifier.weight(1f),
                )
            }
        }
    }
}

@Composable
private fun ProposalDetailSheet(
    detail: ImproveProposalDetail,
    onDismiss: () -> Unit,
    onApprove: () -> Unit,
    onReject: () -> Unit,
    onUndo: (String) -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    AuraModalBottomSheet(
        visible = true,
        onDismiss = onDismiss,
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = AuraSpacing.Xl)
                .padding(bottom = AuraSpacing.Xl),
            verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
        ) {
            Text(detail.title.ifBlank { detail.id }, style = MaterialTheme.typography.titleMedium, color = c.ink)
            Text("Zone: ${detail.zone} · Status: ${detail.status}", fontFamily = mono, fontSize = 11.sp, color = c.ink3)
            if (detail.rationale.isNotBlank()) {
                Text(detail.rationale, style = MaterialTheme.typography.bodyMedium, color = c.ink2)
            }
            if (detail.evalCompareSummary.isNotBlank()) {
                Text("Eval: ${detail.evalCompareSummary}", fontFamily = mono, fontSize = 11.sp, color = c.ink2)
            }
            if (detail.artifactPreview.isNotBlank()) {
                Text(detail.artifactPreview.take(400), fontFamily = mono, fontSize = 11.sp, color = c.ink2)
            }
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(top = AuraSpacing.Sm),
                horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
            ) {
                val detailActions = improveProposalActionsFor(detail.status)
                if (ImproveProposalAction.APPROVE in detailActions) {
                    AuraActionButton(
                        label = "Approve",
                        variant = AuraButtonVariant.Primary,
                        compact = true,
                        fullWidth = true,
                        onClick = onApprove,
                        modifier = Modifier.weight(1f),
                    )
                }
                if (ImproveProposalAction.REJECT in detailActions) {
                    AuraActionButton(
                        label = "Reject",
                        variant = AuraButtonVariant.Destructive,
                        compact = true,
                        fullWidth = true,
                        onClick = onReject,
                        modifier = Modifier.weight(1f),
                    )
                }
                if (ImproveProposalAction.UNDO in detailActions) {
                    AuraActionButton(
                        label = "Undo",
                        variant = AuraButtonVariant.Destructive,
                        compact = true,
                        fullWidth = true,
                        onClick = { onUndo("owner rollback") },
                        modifier = Modifier.weight(1f),
                    )
                }
                AuraActionButton(
                    label = "Close",
                    compact = true,
                    fullWidth = true,
                    onClick = onDismiss,
                    modifier = Modifier.weight(1f),
                )
            }
        }
    }
}

@Composable
private fun DiagnosticsClientErrorsTabContent(
    state: HealthEvolutionState,
    callbacks: HealthEvolutionCallbacks,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    val summary = state.clientErrorSummary
    val healthFindings = state.diagnosticsHealthFindings
    val groups = state.clientErrorGroups

    LazyColumn(
        modifier = Modifier.fillMaxSize(),
        contentPadding = PaddingValues(16.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        item {
            StationRuntimesBackupCard(
                state = state,
                callbacks = callbacks,
            )
        }
        item {
            val forwardLabel = if (summary.sentryForwardingEnabled) " · Forwarder ON" else ""
            Text(
                text = "Open: ${summary.openGroups} · Fatal 24h: ${summary.fatalGroups24h} · Events 24h: ${summary.events24h}$forwardLabel",
                fontFamily = mono,
                fontSize = 11.sp,
                color = c.ink2,
            )
        }
        if (healthFindings.isNotEmpty()) {
            item {
                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(AuraRadius.Md))
                        .background(c.warnBg)
                        .border(1.dp, c.warn.copy(alpha = 0.45f), RoundedCornerShape(AuraRadius.Md))
                        .padding(12.dp),
                    verticalArrangement = Arrangement.spacedBy(4.dp),
                ) {
                    Text("Station Health Findings", style = MaterialTheme.typography.labelLarge, color = c.warn)
                    healthFindings.forEach { finding ->
                        val prefix = finding.code.ifBlank { finding.displayComponent }
                        Text(
                            listOf(prefix, finding.displayDetail).filter { it.isNotBlank() }.joinToString(": "),
                            style = MaterialTheme.typography.bodySmall,
                            color = c.ink,
                        )
                    }
                }
            }
        }
        item {
            Row(
                modifier = Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()),
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                for (st in listOf("open", "resolved", "ignored", "all")) {
                    AuraPillChip(
                        label = st.replaceFirstChar { it.uppercase() },
                        selected = state.clientErrorStatusFilter == st,
                        onClick = { callbacks.onFilterClientErrorsStatus(st) },
                    )
                }
            }
        }
        item {
            Row(
                modifier = Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()),
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                for (plat in listOf("all", "android", "ios", "web", "desktop")) {
                    AuraPillChip(
                        label = when (plat) {
                            "all" -> "All Platforms"
                            "ios" -> "iOS"
                            else -> plat.replaceFirstChar { it.uppercase() }
                        },
                        compact = true,
                        selected = state.clientErrorPlatformFilter == plat,
                        onClick = { callbacks.onFilterClientErrorsPlatform(plat) },
                    )
                }
            }
        }
        if (groups.isEmpty()) {
            item {
                HubEmptyState(
                    title = "No client errors in view",
                    subtitle = "Scrubbed crashes and unexpected API/operation errors from Mobile, Web, and Desktop appear here.",
                )
            }
        } else {
            items(groups, key = { it.id }) { group ->
                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(AuraRadius.Lg))
                        .background(c.surface)
                        .border(
                            1.dp,
                            if (group.severity == "fatal") c.danger.copy(alpha = 0.55f) else c.hairline,
                            RoundedCornerShape(AuraRadius.Lg),
                        )
                        .clickable { callbacks.onInspectClientError(group.id) }
                        .padding(14.dp),
                    verticalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                    Row(
                        modifier = Modifier.fillMaxWidth(),
                        horizontalArrangement = Arrangement.SpaceBetween,
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Text(
                            group.title.ifBlank { group.id },
                            style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold),
                            color = c.ink,
                            modifier = Modifier.weight(1f),
                        )
                        StatusChip(
                            text = group.severity,
                            fg = when (group.severity) {
                                "fatal" -> c.danger
                                "warn" -> c.warn
                                else -> c.ink2
                            },
                            bg = c.surface2,
                        )
                    }
                    Text(
                        text = "${group.clientPlatform} · ${group.kind} · ${group.status} · ×${group.occurrenceCount} (${group.affectedDevices} dev)",
                        fontFamily = mono,
                        fontSize = 11.sp,
                        color = c.ink3,
                    )
                    if (group.component.isNotBlank() || group.routeOrScreen.isNotBlank()) {
                        Text(
                            text = listOf(group.component, group.routeOrScreen).filter { it.isNotBlank() }.joinToString(" · "),
                            fontFamily = mono,
                            fontSize = 11.sp,
                            color = c.ink2,
                        )
                    }
                    if (group.limitationEntryId.isNotBlank()) {
                        Text(
                            text = "Linked Limitation: ${group.limitationEntryId}",
                            fontFamily = mono,
                            fontSize = 10.5.sp,
                            color = c.ok,
                        )
                    }
                }
            }
        }
    }
}

@Composable
private fun ClientErrorDetailSheet(
    detail: ClientErrorDetailResponse,
    busy: Boolean,
    onDismiss: () -> Unit,
    onUpdateStatus: (String) -> Unit,
    onPromoteToLimitation: () -> Unit,
    onDelete: () -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    val group = detail.group
    val latestEvent = detail.events.firstOrNull()
    val stackText = latestEvent?.stackTrace?.ifBlank { group.sampleStack } ?: group.sampleStack

    AuraModalBottomSheet(
        visible = true,
        onDismiss = onDismiss,
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .verticalScroll(rememberScrollState())
                .padding(horizontal = AuraSpacing.Xl)
                .padding(bottom = AuraSpacing.Xl),
            verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
        ) {
            Text(group.title.ifBlank { group.id }, style = MaterialTheme.typography.titleMedium, color = c.ink)
            Text(
                "${group.clientPlatform} · ${group.kind} · ${group.severity} · ${group.status} · ×${group.occurrenceCount}",
                fontFamily = mono,
                fontSize = 11.sp,
                color = c.ink3,
            )
            if (group.sampleMessage.isNotBlank()) {
                Text(group.sampleMessage, style = MaterialTheme.typography.bodyMedium, color = c.ink2)
            }
            if (stackText.isNotBlank()) {
                Text("SCRUBBED STACK TRACE", style = MaterialTheme.typography.labelSmall, color = c.ink3)
                Text(
                    text = stackText.take(2400),
                    fontFamily = mono,
                    fontSize = 10.5.sp,
                    color = c.ink,
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(AuraRadius.Sm))
                        .background(c.surface2)
                        .padding(10.dp),
                )
            }
            val resolvedBreadcrumbs = latestEvent?.resolvedBreadcrumbs.orEmpty()
            if (resolvedBreadcrumbs.isNotEmpty()) {
                Text("BREADCRUMBS", style = MaterialTheme.typography.labelSmall, color = c.ink3)
                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(AuraRadius.Sm))
                        .background(c.bg)
                        .padding(8.dp),
                    verticalArrangement = Arrangement.spacedBy(4.dp),
                ) {
                    resolvedBreadcrumbs.take(15).forEach { bc ->
                        val header = listOf(bc.displayTimestamp, bc.category).filter { it.isNotBlank() }.joinToString(" · ")
                        Text(
                            text = if (header.isNotBlank()) "[$header] ${bc.message}" else bc.message,
                            fontFamily = mono,
                            fontSize = 10.5.sp,
                            color = c.ink2,
                        )
                    }
                }
            } else if (!latestEvent?.breadcrumbsJson.isNullOrBlank() && latestEvent?.breadcrumbsJson != "[]") {
                Text("BREADCRUMBS", style = MaterialTheme.typography.labelSmall, color = c.ink3)
                Text(
                    text = latestEvent?.breadcrumbsJson.orEmpty().take(800),
                    fontFamily = mono,
                    fontSize = 10.5.sp,
                    color = c.ink2,
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(AuraRadius.Sm))
                        .background(c.bg)
                        .padding(8.dp),
                )
            }
            Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm)) {
                if (group.status != "resolved") {
                    AuraActionButton(
                        label = "Resolve",
                        variant = AuraButtonVariant.Primary,
                        compact = true,
                        fullWidth = true,
                        enabled = !busy,
                        onClick = { onUpdateStatus("resolved") },
                        modifier = Modifier.weight(1f),
                    )
                } else {
                    AuraActionButton(
                        label = "Reopen",
                        compact = true,
                        fullWidth = true,
                        enabled = !busy,
                        onClick = { onUpdateStatus("open") },
                        modifier = Modifier.weight(1f),
                    )
                }
                if (group.status != "ignored") {
                    AuraActionButton(
                        label = "Ignore",
                        compact = true,
                        fullWidth = true,
                        enabled = !busy,
                        onClick = { onUpdateStatus("ignored") },
                        modifier = Modifier.weight(1f),
                    )
                }
            }
            Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm)) {
                AuraActionButton(
                    label = if (group.limitationEntryId.isNotBlank()) "Linked Limitation" else "Promote Limitation",
                    compact = true,
                    fullWidth = true,
                    enabled = !busy && group.limitationEntryId.isBlank(),
                    onClick = onPromoteToLimitation,
                    modifier = Modifier.weight(1.3f),
                )
                AuraActionButton(
                    label = "Delete",
                    variant = AuraButtonVariant.Destructive,
                    compact = true,
                    fullWidth = true,
                    enabled = !busy,
                    onClick = onDelete,
                    modifier = Modifier.weight(0.9f),
                )
            }
        }
    }
}

@Composable
private fun StationRuntimesBackupCard(
    state: HealthEvolutionState,
    callbacks: HealthEvolutionCallbacks,
) {
    val c = LocalAuraColors.current
    val busy = state.busyAction != null
    val browserSubtitle = when {
        state.browserRuntimeActive == false -> "Not active on this host"
        state.browserRuntimeVerified -> "Ready (${state.browserRuntimeVersion.ifBlank { "verified" }})"
        state.browserRuntimeActive == true -> "Not installed yet — tap to install"
        else -> "Managed headless Chrome runtime"
    }
    val interpSubtitle = when {
        state.interpreterTotalCount > 0 && state.interpreterReadyCount == state.interpreterTotalCount ->
            "All ready (${state.interpreterReadyCount}/${state.interpreterTotalCount})"
        state.interpreterTotalCount > 0 ->
            "${state.interpreterReadyCount}/${state.interpreterTotalCount} installed — Python, JavaScript, Go"
        else -> "Python, JavaScript, and Go sandboxed runtimes"
    }
    val backupNeedsAttention = state.diagnosticsHealthFindings.any {
        it.code == "backup_missing" || it.code == "backup_stale"
    }
    val backupSubtitle = if (backupNeedsAttention) {
        "Backup attention needed — create a verified snapshot now"
    } else {
        "Automatic daily verified snapshots with retention enabled"
    }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Lg))
            .background(c.surface)
            .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Lg))
            .padding(14.dp),
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Text(
            text = "Station Runtimes & Backup",
            style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold),
            color = c.ink,
        )
        Text(
            text = "One-tap SHA-256 verified runtime setup and automatic daily backups.",
            style = MaterialTheme.typography.bodySmall,
            color = c.ink2,
        )
        StationMaintenanceRow(
            title = "Browser Automation Runtime",
            subtitle = browserSubtitle,
            actionLabel = if (state.busyAction == "runtime.browser.install") "Installing…" else if (state.browserRuntimeVerified) "Re-verify" else "Install",
            enabled = !busy && state.browserRuntimeActive != false,
            onClick = callbacks.onInstallBrowserRuntime,
        )
        HorizontalDivider(color = c.hairline)
        StationMaintenanceRow(
            title = "Code Interpreter Runtimes",
            subtitle = interpSubtitle,
            actionLabel = if (state.busyAction == "runtime.interpreter.install") "Installing…" else if (state.interpreterTotalCount > 0 && state.interpreterReadyCount == state.interpreterTotalCount) "All Ready" else "Install All",
            enabled = !busy,
            onClick = callbacks.onInstallCodeRuntimes,
        )
        HorizontalDivider(color = c.hairline)
        StationMaintenanceRow(
            title = "Station Backup",
            subtitle = backupSubtitle,
            actionLabel = if (state.busyAction == "storage.backup") "Backing up…" else "Backup Now",
            enabled = !busy,
            onClick = callbacks.onCreateStationBackup,
        )
    }
}

@Composable
private fun StationMaintenanceRow(
    title: String,
    subtitle: String,
    actionLabel: String,
    enabled: Boolean,
    onClick: () -> Unit,
) {
    val c = LocalAuraColors.current
    Row(
        modifier = Modifier.fillMaxWidth(),
        horizontalArrangement = Arrangement.spacedBy(10.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            Text(title, style = MaterialTheme.typography.labelLarge, color = c.ink)
            Text(subtitle, style = MaterialTheme.typography.bodySmall, color = c.ink2)
        }
        AuraActionButton(
            label = actionLabel,
            compact = true,
            enabled = enabled,
            onClick = onClick,
        )
    }
}
