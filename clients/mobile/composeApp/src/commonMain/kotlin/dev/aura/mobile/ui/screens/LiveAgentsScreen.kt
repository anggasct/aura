package dev.aura.mobile.ui.screens

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.sizeIn
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.derivedStateOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.aura.mobile.protocol.ActivityRunItem
import dev.aura.mobile.protocol.CommandWorkerSummary
import dev.aura.mobile.protocol.StaffClarificationItem
import dev.aura.mobile.protocol.sanitizeUntrustedDisplay
import dev.aura.mobile.ui.components.IndeterminateProgressBar
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.ActivityFilterKind
import dev.aura.mobile.ui.state.ActivityScopeFilter
import dev.aura.mobile.ui.state.AuraUiState
import dev.aura.mobile.ui.state.RunDetailTab
import dev.aura.mobile.ui.state.formatCostMicros
import dev.aura.mobile.ui.state.isFailureActivityState
import dev.aura.mobile.ui.state.isHarvestableWorktree
import dev.aura.mobile.ui.state.isTerminalActivityState
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.LocalAuraColors
import dev.aura.mobile.ui.theme.LocalAuraMonoFont

@Composable
fun LiveAgentsScreen(
    state: AuraUiState,
    onBack: () -> Unit,
    onRefresh: () -> Unit,
    onSelectFilterKind: (ActivityFilterKind) -> Unit,
    onSelectScopeFilter: (ActivityScopeFilter) -> Unit,
    onToggleShowTerminal: (Boolean) -> Unit,
    onOpenRunDetail: (ActivityRunItem, RunDetailTab) -> Unit,
    onAnswerStaffClarification: (String, String) -> Unit,
    onOpenSession: (String) -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    val activity = state.activity

    val scopedRuns by remember(activity.runs, activity.scopeFilter, state.activeSessionId) {
        derivedStateOf {
            when (activity.scopeFilter) {
                ActivityScopeFilter.THIS_CHAT -> activity.runs.filter {
                    state.activeSessionId.isBlank() || it.parentSessionId == state.activeSessionId
                }
                ActivityScopeFilter.ALL_CHATS -> activity.runs
            }
        }
    }

    val filteredRuns by remember(scopedRuns, activity.filterKind, activity.showTerminal) {
        derivedStateOf {
            scopedRuns.filter { run ->
                val matchesKind = when (activity.filterKind) {
                    ActivityFilterKind.ALL -> true
                    ActivityFilterKind.CENTER -> run.kind.equals("center", ignoreCase = true)
                    ActivityFilterKind.STAFF -> run.kind.equals("staff", ignoreCase = true)
                    ActivityFilterKind.CHILD -> run.kind.equals("child", ignoreCase = true) || run.kind.equals("worker", ignoreCase = true)
                }
                val matchesTerminal = activity.showTerminal || !isTerminalActivityState(run.state)
                matchesKind && matchesTerminal
            }
        }
    }

    val failedRuns by remember(scopedRuns) {
        derivedStateOf { scopedRuns.filter { isFailureActivityState(it.state) } }
    }
    val harvestableRuns by remember(scopedRuns) {
        derivedStateOf { scopedRuns.filter { isHarvestableWorktree(it) } }
    }
    val pendingClarifications = activity.pendingStaffClarifications

    Column(
        modifier = Modifier
            .fillMaxSize()
            .background(c.bg)
            .statusBarsPadding()
            .windowInsetsPadding(WindowInsets.navigationBars),
    ) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .height(54.dp)
                .padding(horizontal = 4.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(4.dp),
        ) {
            IconButton(onClick = onBack, modifier = Modifier.size(48.dp)) {
                Icon(AuraIcons.ChevronLeft, contentDescription = "Back", tint = c.ink2, modifier = Modifier.size(21.dp))
            }
            Text(
                text = "Live Agents",
                style = MaterialTheme.typography.titleMedium,
                color = c.ink,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.weight(1f),
            )
            ScopeTogglePill(
                selected = activity.scopeFilter,
                onSelect = onSelectScopeFilter,
            )
            IconButton(onClick = onRefresh, modifier = Modifier.size(48.dp)) {
                Icon(AuraIcons.Retry, contentDescription = "Refresh live agents", tint = c.ink2, modifier = Modifier.size(18.dp))
            }
        }
        HorizontalDivider(color = c.hairline)

        if (activity.loading) {
            IndeterminateProgressBar(
                trackColor = c.surface2,
                fillColor = c.primaryBg,
                modifier = Modifier.fillMaxWidth().height(2.dp),
            )
        }

        if (activity.showingCachedOffline) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .background(c.warnBg)
                    .padding(horizontal = 16.dp, vertical = 8.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                Icon(AuraIcons.AlertTriangle, contentDescription = null, tint = c.warn, modifier = Modifier.size(14.dp))
                Text(
                    text = "Offline · showing cached state",
                    style = MaterialTheme.typography.labelMedium,
                    color = c.warn,
                )
            }
        }

        Row(
            modifier = Modifier
                .fillMaxWidth()
                .horizontalScroll(rememberScrollState())
                .padding(horizontal = 16.dp, vertical = 10.dp),
            horizontalArrangement = Arrangement.spacedBy(6.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            ActivityFilterKind.entries.forEach { kind ->
                val selected = activity.filterKind == kind
                Box(
                    modifier = Modifier
                        .heightIn(min = 48.dp)
                        .clip(RoundedCornerShape(AuraRadius.Md))
                        .background(if (selected) c.primaryBg else c.surface)
                        .border(1.dp, if (selected) c.primaryBg else c.hairline, RoundedCornerShape(AuraRadius.Md))
                        .clickable(role = Role.RadioButton) { onSelectFilterKind(kind) }
                        .padding(horizontal = 14.dp, vertical = 10.dp),
                    contentAlignment = Alignment.Center,
                ) {
                    Text(
                        text = kind.label,
                        style = MaterialTheme.typography.labelMedium.copy(
                            fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Medium,
                        ),
                        color = if (selected) c.primaryFg else c.ink2,
                        maxLines = 1,
                    )
                }
            }

            Box(
                modifier = Modifier
                    .heightIn(min = 48.dp)
                    .clip(RoundedCornerShape(AuraRadius.Md))
                    .background(if (activity.showTerminal) c.surface2 else c.surface)
                    .border(1.dp, if (activity.showTerminal) c.hairlineStrong else c.hairline, RoundedCornerShape(AuraRadius.Md))
                    .clickable(role = Role.Checkbox) { onToggleShowTerminal(!activity.showTerminal) }
                    .padding(horizontal = 12.dp, vertical = 10.dp),
                contentAlignment = Alignment.Center,
            ) {
                Text(
                    text = if (activity.showTerminal) "Showing Completed/Failed" else "Active Only",
                    style = MaterialTheme.typography.labelMedium,
                    color = if (activity.showTerminal) c.ink else c.ink3,
                    maxLines = 1,
                )
            }
        }

        LazyColumn(
            modifier = Modifier.weight(1f).fillMaxWidth(),
            contentPadding = PaddingValues(horizontal = 16.dp, vertical = 8.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            if (pendingClarifications.isNotEmpty() || failedRuns.isNotEmpty() || harvestableRuns.isNotEmpty()) {
                item(key = "needs-attention-strip") {
                    NeedsAttentionSection(
                        clarifications = pendingClarifications,
                        failedRuns = failedRuns.take(3),
                        harvestableRuns = harvestableRuns.take(3),
                        runs = activity.runs,
                        onOpenRunDetail = onOpenRunDetail,
                        onAnswerStaffClarification = onAnswerStaffClarification,
                    )
                }
            }

            if (filteredRuns.isEmpty() && !activity.loading) {
                item(key = "empty-runs") {
                    Column(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(AuraRadius.Lg))
                            .background(c.surface)
                            .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Lg))
                            .padding(24.dp),
                        verticalArrangement = Arrangement.spacedBy(6.dp),
                    ) {
                        Text(
                            text = "No agent runs in view",
                            style = MaterialTheme.typography.titleSmall,
                            color = c.ink,
                        )
                        Text(
                            text = "Active sub-agents, delegated staff specialists, and Command Center runs stream here in real time.",
                            style = MaterialTheme.typography.bodySmall,
                            color = c.ink3,
                        )
                    }
                }
            } else {
                items(
                    items = filteredRuns,
                    key = { it.stableKey },
                ) { run ->
                    ActivityRunCard(
                        run = run,
                        monoFont = mono,
                        onOpen = { onOpenRunDetail(run, RunDetailTab.TIMELINE) },
                        onInspectDiff = { onOpenRunDetail(run, RunDetailTab.OUTPUT) },
                        onOpenParentSession = if (run.parentSessionId.isNotBlank()) {
                            { onOpenSession(run.parentSessionId) }
                        } else {
                            null
                        },
                    )
                }
            }
        }
    }
}

@Composable
private fun ScopeTogglePill(
    selected: ActivityScopeFilter,
    onSelect: (ActivityScopeFilter) -> Unit,
) {
    val c = LocalAuraColors.current
    Row(
        modifier = Modifier
            .clip(RoundedCornerShape(AuraRadius.Md))
            .background(c.surface)
            .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Md))
            .padding(2.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        ActivityScopeFilter.entries.forEach { scope ->
            val isSel = selected == scope
            Box(
                modifier = Modifier
                    .heightIn(min = 48.dp)
                    .clip(RoundedCornerShape(AuraRadius.Sm))
                    .background(if (isSel) c.surface2 else Color.Transparent)
                    .clickable(role = Role.RadioButton) { onSelect(scope) }
                    .padding(horizontal = 10.dp, vertical = 6.dp),
                contentAlignment = Alignment.Center,
            ) {
                Text(
                    text = scope.label,
                    style = MaterialTheme.typography.labelSmall.copy(
                        fontWeight = if (isSel) FontWeight.SemiBold else FontWeight.Medium,
                    ),
                    color = if (isSel) c.ink else c.ink3,
                    maxLines = 1,
                )
            }
        }
    }
}

@Composable
private fun NeedsAttentionSection(
    clarifications: List<StaffClarificationItem>,
    failedRuns: List<ActivityRunItem>,
    harvestableRuns: List<ActivityRunItem>,
    runs: List<ActivityRunItem>,
    onOpenRunDetail: (ActivityRunItem, RunDetailTab) -> Unit,
    onAnswerStaffClarification: (String, String) -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    Column(
        modifier = Modifier.fillMaxWidth(),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Text(
            text = "NEEDS ATTENTION",
            style = MaterialTheme.typography.labelSmall.copy(fontWeight = FontWeight.SemiBold, letterSpacing = 0.8.sp),
            color = c.ink3,
        )

        clarifications.forEach { cl ->
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(AuraRadius.Md))
                    .background(c.warnBg)
                    .border(1.dp, c.warn.copy(alpha = 0.45f), RoundedCornerShape(AuraRadius.Md))
                    .padding(12.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(3.dp)) {
                    Text(
                        text = "Specialist Question · ${cl.specialistName.ifBlank { cl.specialistId }}",
                        style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                        color = c.warn,
                    )
                    Text(
                        text = sanitizeUntrustedDisplay(cl.question),
                        style = MaterialTheme.typography.bodySmall,
                        color = c.ink,
                        maxLines = 2,
                        overflow = TextOverflow.Ellipsis,
                    )
                }
                val linkedRun = runs.firstOrNull { it.id == cl.childId } ?: ActivityRunItem(
                    kind = "staff",
                    id = cl.childId.ifBlank { cl.tokenId },
                    parentSessionId = cl.parentSessionId,
                    agentId = cl.specialistId,
                    name = cl.specialistName.ifBlank { cl.specialistId },
                    taskSummary = cl.contextSummary,
                    state = "awaiting_clarification",
                )
                Box(
                    modifier = Modifier
                        .sizeIn(minWidth = 48.dp, minHeight = 48.dp)
                        .clip(RoundedCornerShape(AuraRadius.Sm))
                        .background(c.primaryBg)
                        .clickable(role = Role.Button) {
                            onOpenRunDetail(linkedRun, RunDetailTab.TIMELINE)
                        }
                        .padding(horizontal = 12.dp),
                    contentAlignment = Alignment.Center,
                ) {
                    Text("Answer", style = MaterialTheme.typography.labelMedium, color = c.primaryFg)
                }
            }
        }

        failedRuns.forEach { run ->
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(AuraRadius.Md))
                    .background(c.dangerBg)
                    .border(1.dp, c.danger.copy(alpha = 0.45f), RoundedCornerShape(AuraRadius.Md))
                    .padding(12.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                Icon(AuraIcons.AlertTriangle, contentDescription = null, tint = c.danger, modifier = Modifier.size(16.dp))
                Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                    Text(
                        text = "${run.displayName} · ${run.errorCode.ifBlank { run.state }}",
                        style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                        color = c.danger,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                    if (run.errorMessage.isNotBlank()) {
                        Text(
                            text = sanitizeUntrustedDisplay(run.errorMessage),
                            style = MaterialTheme.typography.bodySmall,
                            color = c.ink,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                        )
                    }
                }
                Box(
                    modifier = Modifier
                        .sizeIn(minWidth = 48.dp, minHeight = 48.dp)
                        .clip(RoundedCornerShape(AuraRadius.Sm))
                        .background(c.surface)
                        .border(1.dp, c.danger.copy(alpha = 0.4f), RoundedCornerShape(AuraRadius.Sm))
                        .clickable(role = Role.Button) { onOpenRunDetail(run, RunDetailTab.TIMELINE) }
                        .padding(horizontal = 12.dp),
                    contentAlignment = Alignment.Center,
                ) {
                    Text("Inspect", style = MaterialTheme.typography.labelMedium, color = c.danger)
                }
            }
        }

        harvestableRuns.forEach { run ->
            val wt = run.worktreeSummary ?: return@forEach
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(AuraRadius.Md))
                    .background(c.surface)
                    .border(1.dp, c.hairlineStrong, RoundedCornerShape(AuraRadius.Md))
                    .padding(12.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                Icon(AuraIcons.GitBranch, contentDescription = null, tint = c.ok, modifier = Modifier.size(16.dp))
                Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                    Text(
                        text = wt.branch,
                        style = MaterialTheme.typography.labelMedium.copy(fontFamily = mono, fontWeight = FontWeight.SemiBold),
                        color = c.ink,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                    Text(
                        text = "+${wt.commitsAhead} commits${if (wt.dirty) " · uncommitted edits" else ""}",
                        style = MaterialTheme.typography.labelSmall.copy(fontFeatureSettings = "tnum"),
                        color = c.ink3,
                    )
                }
                Box(
                    modifier = Modifier
                        .sizeIn(minWidth = 48.dp, minHeight = 48.dp)
                        .clip(RoundedCornerShape(AuraRadius.Sm))
                        .background(c.primaryBg)
                        .clickable(role = Role.Button) { onOpenRunDetail(run, RunDetailTab.OUTPUT) }
                        .padding(horizontal = 12.dp),
                    contentAlignment = Alignment.Center,
                ) {
                    Text("Review Diff", style = MaterialTheme.typography.labelMedium, color = c.primaryFg)
                }
            }
        }
    }
}

@Composable
private fun ActivityRunCard(
    run: ActivityRunItem,
    monoFont: androidx.compose.ui.text.font.FontFamily,
    onOpen: () -> Unit,
    onInspectDiff: () -> Unit,
    onOpenParentSession: (() -> Unit)?,
) {
    val c = LocalAuraColors.current
    val failed = isFailureActivityState(run.state)
    val running = !isTerminalActivityState(run.state)
    val costLabel = remember(run.costMicros) { formatCostMicros(run.costMicros) }
    val kindLabel = when (run.kind.lowercase()) {
        "center" -> "Command Run"
        "staff" -> "Staff"
        "worker" -> "Worker"
        else -> "Sub-agent"
    }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Lg))
            .background(c.surface)
            .border(
                width = 1.dp,
                color = if (failed) c.danger.copy(alpha = 0.5f) else c.hairline,
                shape = RoundedCornerShape(AuraRadius.Lg),
            )
            .clickable(role = Role.Button, onClick = onOpen)
            .padding(14.dp),
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            Box(
                modifier = Modifier
                    .clip(RoundedCornerShape(AuraRadius.Sm))
                    .background(c.surface2)
                    .padding(horizontal = 7.dp, vertical = 3.dp),
            ) {
                Text(
                    text = kindLabel,
                    style = MaterialTheme.typography.labelSmall.copy(fontWeight = FontWeight.Medium),
                    color = c.ink2,
                )
            }
            Text(
                text = run.displayName,
                style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold),
                color = c.ink,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.weight(1f),
            )
            RunStateChip(state = run.state)
        }

        if (run.taskSummary.isNotBlank() || run.focusTool.isNotBlank()) {
            Text(
                text = if (running && run.focusTool.isNotBlank()) {
                    "Active: ${sanitizeUntrustedDisplay(run.focusTool, 128)}"
                } else {
                    sanitizeUntrustedDisplay(run.taskSummary)
                },
                style = MaterialTheme.typography.bodySmall,
                color = c.ink2,
                maxLines = 2,
                overflow = TextOverflow.Ellipsis,
            )
        }

        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            if (run.tainted) {
                Text(
                    text = "External content",
                    style = MaterialTheme.typography.labelSmall,
                    color = c.warn,
                )
            }
            if (run.tokensUsed > 0L) {
                val tokenText = if (run.budgetTokens > 0L) {
                    "${run.tokensUsed}/${run.budgetTokens} tok"
                } else {
                    "${run.tokensUsed} tok"
                }
                Text(
                    text = tokenText,
                    style = MaterialTheme.typography.labelSmall.copy(
                        fontFamily = monoFont,
                        fontFeatureSettings = "tnum",
                    ),
                    color = c.ink3,
                )
            }
            if (costLabel.isNotBlank()) {
                Text(
                    text = costLabel,
                    style = MaterialTheme.typography.labelSmall.copy(
                        fontFamily = monoFont,
                        fontFeatureSettings = "tnum",
                    ),
                    color = c.ink3,
                )
            }
            Spacer(modifier = Modifier.weight(1f))
            if (onOpenParentSession != null) {
                Box(
                    modifier = Modifier
                        .sizeIn(minWidth = 48.dp, minHeight = 48.dp)
                        .clip(RoundedCornerShape(AuraRadius.Sm))
                        .clickable(role = Role.Button, onClick = onOpenParentSession)
                        .padding(horizontal = 10.dp),
                    contentAlignment = Alignment.Center,
                ) {
                    Text(
                        text = "Open Chat",
                        style = MaterialTheme.typography.labelSmall.copy(fontWeight = FontWeight.SemiBold),
                        color = c.ink2,
                    )
                }
            }
        }

        if (run.budgetTokens > 0L) {
            val fraction = (run.tokensUsed.toFloat() / run.budgetTokens.toFloat()).coerceIn(0f, 1f)
            val barColor = when {
                fraction >= 0.95f -> c.danger
                fraction >= 0.80f -> c.warn
                else -> c.primaryBg
            }
            Box(
                modifier = Modifier
                    .fillMaxWidth()
                    .height(3.dp)
                    .clip(RoundedCornerShape(99.dp))
                    .background(c.surface2),
            ) {
                Box(
                    modifier = Modifier
                        .fillMaxWidth(fraction)
                        .height(3.dp)
                        .clip(RoundedCornerShape(99.dp))
                        .background(barColor),
                )
            }
        }

        if (run.steps.isNotEmpty()) {
            val done = run.steps.count { it.status.equals("done", ignoreCase = true) }
            val inProgress = run.steps.count { it.status.equals("in_progress", ignoreCase = true) }
            val frac = (done.toFloat() / run.steps.size.toFloat()).coerceIn(0f, 1f)
            Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                Text(
                    text = "$done/${run.steps.size} done${if (inProgress > 0) " · $inProgress in progress" else ""}",
                    style = MaterialTheme.typography.labelSmall.copy(fontFeatureSettings = "tnum"),
                    color = c.ink3,
                )
                Box(
                    modifier = Modifier
                        .fillMaxWidth()
                        .height(3.dp)
                        .clip(RoundedCornerShape(99.dp))
                        .background(c.surface2),
                ) {
                    Box(
                        modifier = Modifier
                            .fillMaxWidth(frac)
                            .height(3.dp)
                            .clip(RoundedCornerShape(99.dp))
                            .background(c.ok),
                    )
                }
            }
        }

        if (run.workers.isNotEmpty()) {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(start = 6.dp),
                verticalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                run.workers.forEach { worker ->
                    WorkerLineageRow(worker = worker, monoFont = monoFont)
                }
            }
        }

        run.verification?.let { verdict ->
            val verdictColor = when (verdict.status.lowercase()) {
                "approved" -> c.ok
                "changes_requested", "exhausted" -> c.warn
                else -> c.ink2
            }
            val p0Count = verdict.findings.count { it.severity.equals("P0", ignoreCase = true) }
            Row(
                modifier = Modifier
                    .clip(RoundedCornerShape(AuraRadius.Sm))
                    .background(c.surface2)
                    .padding(horizontal = 8.dp, vertical = 4.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                Text(
                    text = verdict.status.uppercase() + if (p0Count > 0) " · $p0Count P0" else "",
                    style = MaterialTheme.typography.labelSmall.copy(fontFamily = monoFont, fontWeight = FontWeight.SemiBold),
                    color = verdictColor,
                )
            }
        }

        if (failed) {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(AuraRadius.Md))
                    .background(c.dangerBg)
                    .border(1.dp, c.danger.copy(alpha = 0.4f), RoundedCornerShape(AuraRadius.Md))
                    .padding(10.dp),
                verticalArrangement = Arrangement.spacedBy(4.dp),
            ) {
                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                    Text(
                        text = run.errorCode.ifBlank { run.state },
                        style = MaterialTheme.typography.labelSmall.copy(fontFamily = monoFont, fontWeight = FontWeight.SemiBold),
                        color = c.danger,
                    )
                    if (run.failedTool.isNotBlank()) {
                        Text(
                            text = "· ${run.failedTool}",
                            style = MaterialTheme.typography.labelSmall.copy(fontFamily = monoFont),
                            color = c.ink2,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                        )
                    }
                }
                if (run.errorMessage.isNotBlank()) {
                    Text(
                        text = sanitizeUntrustedDisplay(run.errorMessage),
                        style = MaterialTheme.typography.bodySmall,
                        color = c.ink,
                        maxLines = 2,
                        overflow = TextOverflow.Ellipsis,
                    )
                }
            }
        }

        run.worktreeSummary?.takeIf { it.branch.isNotBlank() }?.let { wt ->
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(AuraRadius.Sm))
                    .background(c.surface2)
                    .clickable(role = Role.Button, onClick = onInspectDiff)
                    .padding(horizontal = 10.dp, vertical = 8.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                Icon(AuraIcons.GitBranch, contentDescription = null, tint = c.ink2, modifier = Modifier.size(14.dp))
                Text(
                    text = wt.branch,
                    style = MaterialTheme.typography.labelSmall.copy(fontFamily = monoFont),
                    color = c.ink,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f),
                )
                Text(
                    text = if (wt.harvestState.isNotBlank()) wt.harvestState else "+${wt.commitsAhead}",
                    style = MaterialTheme.typography.labelSmall.copy(fontFamily = monoFont),
                    color = c.ok,
                )
            }
        }
    }
}

@Composable
private fun WorkerLineageRow(
    worker: CommandWorkerSummary,
    monoFont: androidx.compose.ui.text.font.FontFamily,
) {
    val c = LocalAuraColors.current
    Row(
        modifier = Modifier.fillMaxWidth(),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Box(
            modifier = Modifier
                .width(1.dp)
                .height(22.dp)
                .background(c.hairlineStrong),
        )
        Column(modifier = Modifier.weight(1f)) {
            Text(
                text = worker.name.ifBlank { worker.agentId },
                style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.Medium),
                color = c.ink,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            val sub = when {
                worker.errorCode.isNotBlank() -> "${worker.errorCode}${if (worker.failedTool.isNotBlank()) " · ${worker.failedTool}" else ""}"
                worker.worktreeBranch.isNotBlank() -> worker.worktreeBranch
                else -> worker.role
            }
            Text(
                text = sub,
                style = MaterialTheme.typography.labelSmall.copy(fontFamily = monoFont),
                color = if (worker.errorCode.isNotBlank()) c.danger else c.ink3,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
        }
        RunStateChip(state = worker.state)
    }
}

@Composable
fun RunStateChip(state: String) {
    val c = LocalAuraColors.current
    val normalized = state.trim().lowercase()
    val (bg, fg, label) = when (normalized) {
        "running", "verifying" -> Triple(c.ok.copy(alpha = 0.14f), c.ok, normalized.replaceFirstChar { it.uppercase() })
        "succeeded" -> Triple(c.surface2, c.ok, "Done")
        "awaiting_clarification", "awaiting_approval" -> Triple(c.warnBg, c.warn, "Waiting")
        "failed", "deadline_exceeded", "interrupted" -> Triple(c.dangerBg, c.danger, normalized.replace('_', ' '))
        "cancelled" -> Triple(c.surface2, c.ink3, "Cancelled")
        else -> Triple(c.surface2, c.ink2, state.ifBlank { "Unknown" })
    }
    Row(
        modifier = Modifier
            .clip(RoundedCornerShape(99.dp))
            .background(bg)
            .padding(horizontal = 8.dp, vertical = 3.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(5.dp),
    ) {
        Box(
            modifier = Modifier
                .size(5.dp)
                .clip(CircleShape)
                .background(fg),
        )
        Text(
            text = label,
            style = MaterialTheme.typography.labelSmall.copy(fontWeight = FontWeight.SemiBold),
            color = fg,
            maxLines = 1,
        )
    }
}
