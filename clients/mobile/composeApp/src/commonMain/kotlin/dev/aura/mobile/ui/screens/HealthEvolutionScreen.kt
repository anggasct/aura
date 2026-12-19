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
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.union
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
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
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.HealthEvolutionState
import dev.aura.mobile.ui.state.HealthEvolutionTab
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.LocalAuraColors
import dev.aura.mobile.ui.theme.LocalAuraMonoFont

@Composable
fun HealthEvolutionScreen(
    state: HealthEvolutionState,
    onBack: () -> Unit,
    onRefresh: () -> Unit,
    onSelectTab: (HealthEvolutionTab) -> Unit,
    onFilterLimitations: (String) -> Unit,
    onInspectLimitation: (String) -> Unit,
    onDismissLimitationDetail: () -> Unit,
    onAddLimitation: (summary: String, category: String, severity: String) -> Unit,
    onTriageLimitation: (id: String, status: String, note: String) -> Unit,
    onPromoteLimitationToEval: (id: String, slug: String) -> Unit,
    onInspectProposal: (String) -> Unit,
    onDismissProposalDetail: () -> Unit,
    onDecideProposal: (id: String, decision: String) -> Unit,
    onUndoProposal: (id: String, reason: String) -> Unit,
    onChangeZoneLevel: (zone: String, level: String) -> Unit,
    onControlImproveLoop: (action: String) -> Unit,
    onRunImproveNow: () -> Unit,
    onFilterEvals: (String) -> Unit,
    onRunEvals: (mode: String) -> Unit,
    onActivateEval: (id: String) -> Unit,
    onRetireEval: (id: String, reason: String) -> Unit,
    onCompareEvals: (baselineId: String, candidateId: String) -> Unit,
) {
    val c = LocalAuraColors.current

    Column(
        modifier = Modifier
            .fillMaxSize()
            .background(c.bg)
            .statusBarsPadding()
            .windowInsetsPadding(WindowInsets.ime.union(WindowInsets.navigationBars)),
    ) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 8.dp, vertical = 6.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                IconButton(onClick = onBack, modifier = Modifier.size(48.dp)) {
                    Icon(AuraIcons.ChevronLeft, contentDescription = "Back", tint = c.ink, modifier = Modifier.size(22.dp))
                }
                Text("Health & Evolution", style = MaterialTheme.typography.titleMedium, color = c.ink)
            }
            IconButton(onClick = onRefresh, modifier = Modifier.size(48.dp)) {
                Icon(AuraIcons.Retry, contentDescription = "Refresh", tint = c.ink2, modifier = Modifier.size(18.dp))
            }
        }

        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 16.dp, vertical = 6.dp),
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            for (tab in HealthEvolutionTab.entries) {
                val selected = tab == state.activeTab
                Row(
                    modifier = Modifier
                        .weight(1f)
                        .heightIn(min = 48.dp)
                        .clip(RoundedCornerShape(AuraRadius.Md))
                        .background(if (selected) c.primaryBg else c.surface)
                        .border(1.dp, if (selected) c.primaryBg else c.hairline, RoundedCornerShape(AuraRadius.Md))
                        .clickable(role = Role.Tab) { onSelectTab(tab) }
                        .padding(horizontal = 8.dp, vertical = 10.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.Center,
                ) {
                    Text(
                        text = tab.label,
                        style = MaterialTheme.typography.labelMedium.copy(
                            fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Medium,
                        ),
                        color = if (selected) c.primaryFg else c.ink2,
                        maxLines = 1,
                    )
                }
            }
        }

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
                    busy = state.busyAction != null,
                    onFilterStatus = onFilterLimitations,
                    onInspect = onInspectLimitation,
                    onAdd = onAddLimitation,
                )
                HealthEvolutionTab.SELF_IMPROVEMENT -> SelfImproveTabContent(
                    status = state.improveStatus,
                    proposals = state.improveProposals,
                    runs = state.improveRuns,
                    busy = state.busyAction != null,
                    onInspectProposal = onInspectProposal,
                    onDecideProposal = onDecideProposal,
                    onUndoProposal = onUndoProposal,
                    onChangeZoneLevel = onChangeZoneLevel,
                    onControlLoop = onControlImproveLoop,
                    onRunNow = onRunImproveNow,
                )
                HealthEvolutionTab.EVALS -> EvalsTabContent(
                    cases = state.evalCases,
                    runs = state.evalRuns,
                    compare = state.evalCompare,
                    statusFilter = state.evalStatusFilter,
                    busy = state.busyAction != null,
                    onFilterStatus = onFilterEvals,
                    onRunEvals = onRunEvals,
                    onActivateEval = onActivateEval,
                    onRetireEval = onRetireEval,
                    onCompareEvals = onCompareEvals,
                )
            }
        }
    }

    state.selectedLimitation?.let { detail ->
        LimitationDetailDialog(
            detail = detail,
            onDismiss = onDismissLimitationDetail,
            onTriage = { status, note -> onTriageLimitation(detail.id, status, note) },
            onPromoteEval = { slug -> onPromoteLimitationToEval(detail.id, slug) },
        )
    }

    state.selectedProposal?.let { detail ->
        ProposalDetailDialog(
            detail = detail,
            onDismiss = onDismissProposalDetail,
            onApprove = { onDecideProposal(detail.id, "approve") },
            onReject = { onDecideProposal(detail.id, "reject") },
            onUndo = { reason -> onUndoProposal(detail.id, reason) },
        )
    }
}

@Composable
private fun LimitationsTabContent(
    summary: LimitationSummaryView,
    items: List<LimitationItem>,
    statusFilter: String,
    busy: Boolean,
    onFilterStatus: (String) -> Unit,
    onInspect: (String) -> Unit,
    onAdd: (summary: String, category: String, severity: String) -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    var showLogDialog by remember { mutableStateOf(false) }
    var draftSummary by remember { mutableStateOf("") }

    LazyColumn(
        modifier = Modifier.fillMaxSize(),
        contentPadding = PaddingValues(16.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        item {
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                val openCount = summary.countsByStatus["open"] ?: 0
                val wantedCount = summary.countsByStatus["wanted"] ?: 0
                Text(
                    text = "Open: $openCount · Wanted: $wantedCount · Tainted: ${summary.quarantinedTaintedCount}",
                    fontFamily = mono,
                    fontSize = 11.sp,
                    color = c.ink2,
                )
                HubActionButton(
                    label = "Log Limitation",
                    primary = true,
                    enabled = !busy,
                    onClick = { showLogDialog = true },
                )
            }
        }
        item {
            Row(
                modifier = Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()),
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                for (st in listOf("open", "wanted", "resolved", "by_design", "all")) {
                    FilterChipButton(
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

    if (showLogDialog) {
        AlertDialog(
            onDismissRequest = { showLogDialog = false },
            title = { Text("Log Limitation") },
            text = {
                OutlinedTextField(
                    value = draftSummary,
                    onValueChange = { draftSummary = it.take(240) },
                    label = { Text("What capability or behavior is missing?") },
                )
            },
            confirmButton = {
                TextButton(
                    onClick = {
                        if (draftSummary.isNotBlank()) {
                            onAdd(draftSummary.trim(), "missing_capability", "medium")
                            draftSummary = ""
                            showLogDialog = false
                        }
                    },
                ) { Text("Log") }
            },
            dismissButton = {
                TextButton(onClick = { showLogDialog = false }) { Text("Cancel") }
            },
        )
    }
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
                    HubActionButton(
                        label = if (status.paused) "Resume Loop" else "Pause Loop",
                        enabled = !busy && status.enabled,
                        onClick = { onControlLoop(if (status.paused) "resume" else "pause") },
                        modifier = Modifier.weight(1f),
                    )
                    HubActionButton(
                        label = "Run Cycle",
                        primary = true,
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
                        val nextLevel = when {
                            isConfig && level == "off" -> "propose_only"
                            isConfig -> "off"
                            level == "off" -> "propose_only"
                            level == "propose_only" -> "build_and_approve"
                            level == "build_and_approve" -> "auto_if_proven"
                            else -> "off"
                        }
                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            horizontalArrangement = Arrangement.SpaceBetween,
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            Column(modifier = Modifier.weight(1f)) {
                                Text(zone.replaceFirstChar { it.uppercase() }, style = MaterialTheme.typography.bodySmall.copy(fontWeight = FontWeight.Medium), color = c.ink)
                                Text(
                                    text = if (isConfig) "$level (hard cap: propose_only)" else level,
                                    fontFamily = mono,
                                    fontSize = 11.sp,
                                    color = c.ink3,
                                )
                            }
                            HubActionButton(
                                label = "Set $nextLevel",
                                enabled = !busy,
                                onClick = { onChangeZoneLevel(zone, nextLevel) },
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
                    StatusChip(text = prop.status, fg = if (prop.status == "promoted") c.ok else c.warn, bg = c.surface2)
                }
                Text(
                    text = "${prop.zone} · ${prop.targetKey} · ${GovernanceParsers.formatMicrosUsd(prop.costMicros)}",
                    fontFamily = mono,
                    fontSize = 11.sp,
                    color = c.ink3,
                )
                Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    if (prop.status == "awaiting_approval" || prop.requiresOwnerApproval) {
                        HubActionButton(
                            label = "Approve",
                            primary = true,
                            enabled = !busy,
                            onClick = { onDecideProposal(prop.id, "approve") },
                            modifier = Modifier.weight(1f),
                        )
                        HubActionButton(
                            label = "Reject",
                            destructive = true,
                            enabled = !busy,
                            onClick = { onDecideProposal(prop.id, "reject") },
                            modifier = Modifier.weight(1f),
                        )
                    } else if (prop.status == "promoted") {
                        HubActionButton(
                            label = "Undo Applied Change",
                            destructive = true,
                            enabled = !busy,
                            onClick = { onUndoProposal(prop.id, "owner rollback from mobile") },
                            modifier = Modifier.fillMaxWidth(),
                        )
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

    LazyColumn(
        modifier = Modifier.fillMaxSize(),
        contentPadding = PaddingValues(16.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        item {
            Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                HubActionButton(
                    label = "Run Deterministic",
                    primary = true,
                    enabled = !busy,
                    onClick = { onRunEvals("deterministic") },
                    modifier = Modifier.weight(1f),
                )
                if (runs.size >= 2) {
                    HubActionButton(
                        label = "Compare Latest",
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
                    FilterChipButton(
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
                        HubActionButton(
                            label = "Activate (Biometric)",
                            primary = true,
                            enabled = !busy,
                            onClick = { onActivateEval(ev.id) },
                            modifier = Modifier.weight(1f),
                        )
                    }
                    if (ev.status != "retired") {
                        HubActionButton(
                            label = "Retire",
                            destructive = true,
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
private fun LimitationDetailDialog(
    detail: LimitationDetailView,
    onDismiss: () -> Unit,
    onTriage: (status: String, note: String) -> Unit,
    onPromoteEval: (slug: String) -> Unit,
) {
    val c = LocalAuraColors.current
    var note by remember(detail.id) { mutableStateOf(detail.triageNote) }
    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text(detail.summary.ifBlank { detail.id }) },
        text = {
            Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                if (detail.detail.isNotBlank()) {
                    Text(detail.detail, style = MaterialTheme.typography.bodySmall, color = c.ink)
                }
                OutlinedTextField(
                    value = note,
                    onValueChange = { note = it.take(256) },
                    label = { Text("Triage note") },
                    singleLine = true,
                )
            }
        },
        confirmButton = {
            Row(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                TextButton(onClick = { onTriage("wanted", note) }) { Text("Wanted") }
                TextButton(onClick = { onTriage("resolved", note) }) { Text("Resolve") }
                TextButton(onClick = { onPromoteEval("lim-${detail.id.take(12)}") }) { Text("Promote Eval") }
                TextButton(onClick = onDismiss) { Text("Close") }
            }
        },
    )
}

@Composable
private fun ProposalDetailDialog(
    detail: ImproveProposalDetail,
    onDismiss: () -> Unit,
    onApprove: () -> Unit,
    onReject: () -> Unit,
    onUndo: (String) -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text(detail.title.ifBlank { detail.id }) },
        text = {
            Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                Text("Zone: ${detail.zone} · Status: ${detail.status}", fontFamily = mono, fontSize = 11.sp, color = c.ink3)
                if (detail.rationale.isNotBlank()) {
                    Text(detail.rationale, style = MaterialTheme.typography.bodySmall, color = c.ink)
                }
                if (detail.evalCompareSummary.isNotBlank()) {
                    Text("Eval: ${detail.evalCompareSummary}", fontFamily = mono, fontSize = 11.sp, color = c.ink2)
                }
                if (detail.artifactPreview.isNotBlank()) {
                    Text(detail.artifactPreview.take(400), fontFamily = mono, fontSize = 11.sp, color = c.ink2)
                }
            }
        },
        confirmButton = {
            Row(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                if (detail.status == "awaiting_approval") {
                    TextButton(onClick = onApprove) { Text("Approve") }
                    TextButton(onClick = onReject) { Text("Reject", color = c.danger) }
                } else if (detail.status == "promoted") {
                    TextButton(onClick = { onUndo("owner rollback") }) { Text("Undo", color = c.danger) }
                }
                TextButton(onClick = onDismiss) { Text("Close") }
            }
        },
    )
}
