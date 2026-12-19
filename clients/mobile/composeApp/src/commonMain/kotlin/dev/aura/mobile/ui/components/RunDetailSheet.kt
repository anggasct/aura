package dev.aura.mobile.ui.components

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.sizeIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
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
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.aura.mobile.protocol.ActivityRunItem
import dev.aura.mobile.protocol.StaffClarificationItem
import dev.aura.mobile.protocol.sanitizeUntrustedDisplay
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.screens.RunStateChip
import dev.aura.mobile.ui.state.RunDetailSheetState
import dev.aura.mobile.ui.state.RunDetailTab
import dev.aura.mobile.ui.state.formatCostMicros
import dev.aura.mobile.ui.state.formatRunDiagnosticsBundle
import dev.aura.mobile.ui.state.humanFailureExplanation
import dev.aura.mobile.ui.state.isFailureActivityState
import dev.aura.mobile.ui.state.isHarvestableWorktree
import dev.aura.mobile.ui.state.isTerminalActivityState
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.LocalAuraColors
import dev.aura.mobile.ui.theme.LocalAuraMonoFont

private val HarvestStrategies = listOf(
    "squash" to "Squash",
    "ff" to "Fast-Forward",
    "merge" to "Merge",
    "cherry-pick" to "Cherry-pick",
)

@OptIn(ExperimentalLayoutApi::class)
@Composable
fun RunDetailSheetContent(
    detail: RunDetailSheetState,
    pendingClarification: StaffClarificationItem?,
    offline: Boolean,
    onSelectTab: (RunDetailTab) -> Unit,
    onSelectHarvestStrategy: (String) -> Unit,
    onCopyDiagnostics: (String) -> Unit,
    onRetry: (ActivityRunItem, Boolean) -> Unit,
    onCancelRun: (ActivityRunItem) -> Unit,
    onSteerCommandRun: (String, String, String) -> Unit,
    onAnswerClarification: (String, String) -> Unit,
    onRequestMerge: (String, String) -> Unit,
    onRequestDiscard: (String) -> Unit,
    onOpenParentSession: (String) -> Unit,
    onRefreshTrace: () -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    val run = detail.run
    val failed = isFailureActivityState(run.state)
    val running = !isTerminalActivityState(run.state)
    val isCenter = run.kind.equals("center", ignoreCase = true)
    val harvestable = isHarvestableWorktree(run)
    var steerText by remember(run.id) { mutableStateOf("") }
    var clarificationAnswer by remember(pendingClarification?.tokenId) { mutableStateOf("") }
    var showRawTail by remember(run.id) { mutableStateOf(false) }
    var showCancelConfirm by remember(run.id) { mutableStateOf(false) }

    val visibleTabs = remember(isCenter) {
        if (isCenter) {
            listOf(RunDetailTab.TIMELINE, RunDetailTab.BOARD, RunDetailTab.OUTPUT)
        } else {
            listOf(RunDetailTab.TIMELINE, RunDetailTab.OUTPUT)
        }
    }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .verticalScroll(rememberScrollState())
            .padding(start = 18.dp, end = 18.dp, top = 4.dp, bottom = 24.dp),
        verticalArrangement = Arrangement.spacedBy(14.dp),
    ) {
        Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                Text(
                    text = run.displayName,
                    style = MaterialTheme.typography.titleMedium.copy(fontWeight = FontWeight.SemiBold),
                    color = c.ink,
                    maxLines = 2,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f),
                )
                RunStateChip(state = run.state)
            }

            FlowRow(
                horizontalArrangement = Arrangement.spacedBy(8.dp),
                verticalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                MetadataTag(text = run.kind.uppercase(), mono = true)
                if (run.agentId.isNotBlank()) MetadataTag(text = run.agentId)
                if (run.tainted) MetadataTag(text = "External content", warn = true)
                if (run.parentSessionId.isNotBlank()) {
                    Box(
                        modifier = Modifier
                            .sizeIn(minWidth = 48.dp, minHeight = 48.dp)
                            .clip(RoundedCornerShape(AuraRadius.Sm))
                            .background(c.surface2)
                            .clickable(role = Role.Button) { onOpenParentSession(run.parentSessionId) }
                            .padding(horizontal = 12.dp, vertical = 8.dp),
                        contentAlignment = Alignment.Center,
                    ) {
                        Text(
                            text = "Parent session",
                            style = MaterialTheme.typography.labelSmall.copy(fontWeight = FontWeight.SemiBold),
                            color = c.ink2,
                        )
                    }
                }
            }
        }

        if (failed) {
            val diagBundle = remember(run, detail.trace) { formatRunDiagnosticsBundle(run, detail.trace) }
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(AuraRadius.Md))
                    .background(c.dangerBg)
                    .border(1.dp, c.danger, RoundedCornerShape(AuraRadius.Md))
                    .padding(14.dp),
                verticalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    Icon(AuraIcons.AlertTriangle, contentDescription = null, tint = c.danger, modifier = Modifier.size(16.dp))
                    Text(
                        text = run.errorCode.ifBlank { run.state },
                        style = MaterialTheme.typography.labelMedium.copy(fontFamily = mono, fontWeight = FontWeight.SemiBold),
                        color = c.danger,
                    )
                }
                Text(
                    text = humanFailureExplanation(run.errorCode.ifBlank { run.state }),
                    style = MaterialTheme.typography.bodySmall,
                    color = c.ink,
                )
                if (run.failedTool.isNotBlank()) {
                    SelectionContainer {
                        Text(
                            text = "Failed during: ${run.failedTool}",
                            style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono),
                            color = c.ink2,
                        )
                    }
                }
                if (run.errorMessage.isNotBlank()) {
                    SelectionContainer {
                        Text(
                            text = sanitizeUntrustedDisplay(run.errorMessage, 1024),
                            style = MaterialTheme.typography.bodySmall.copy(fontFamily = mono, fontSize = 11.5.sp),
                            color = c.ink,
                        )
                    }
                }
                val tailEvents = detail.trace?.events.orEmpty().takeLast(8)
                if (tailEvents.isNotEmpty()) {
                    Box(
                        modifier = Modifier
                            .heightIn(min = 48.dp)
                            .clip(RoundedCornerShape(AuraRadius.Sm))
                            .clickable(role = Role.Button) { showRawTail = !showRawTail }
                            .padding(horizontal = 4.dp, vertical = 8.dp),
                        contentAlignment = Alignment.CenterStart,
                    ) {
                        Text(
                            text = if (showRawTail) "Hide recent trace (${tailEvents.size})" else "Show recent trace (${tailEvents.size})",
                            style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                            color = c.danger,
                        )
                    }
                    if (showRawTail) {
                        Column(
                            modifier = Modifier
                                .fillMaxWidth()
                                .clip(RoundedCornerShape(AuraRadius.Sm))
                                .background(c.surface)
                                .padding(10.dp),
                            verticalArrangement = Arrangement.spacedBy(4.dp),
                        ) {
                            tailEvents.forEach { ev ->
                                Text(
                                    text = "#${ev.sequence} ${sanitizeUntrustedDisplay(ev.toolName.ifBlank { ev.kind }, 96)}: ${sanitizeUntrustedDisplay(ev.summary)}",
                                    style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono),
                                    color = if (ev.isError) c.danger else c.ink2,
                                )
                            }
                        }
                    }
                }

                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    Box(
                        modifier = Modifier
                            .weight(1f)
                            .heightIn(min = 48.dp)
                            .clip(RoundedCornerShape(AuraRadius.Md))
                            .background(c.surface)
                            .border(1.dp, c.hairlineStrong, RoundedCornerShape(AuraRadius.Md))
                            .clickable(role = Role.Button) { onCopyDiagnostics(diagBundle) }
                            .padding(horizontal = 12.dp),
                        contentAlignment = Alignment.Center,
                    ) {
                        Text("Copy Diagnostics", style = MaterialTheme.typography.labelMedium, color = c.ink)
                    }
                    if (!offline) {
                        val budgetHit = run.errorCode.equals("budget_exceeded", ignoreCase = true)
                        Box(
                            modifier = Modifier
                                .weight(1f)
                                .heightIn(min = 48.dp)
                                .clip(RoundedCornerShape(AuraRadius.Md))
                                .background(c.primaryBg)
                                .clickable(role = Role.Button) { onRetry(run, budgetHit) }
                                .padding(horizontal = 12.dp),
                            contentAlignment = Alignment.Center,
                        ) {
                            Text(
                                text = if (budgetHit) "Retry (Higher Budget)" else "Retry",
                                style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                                color = c.primaryFg,
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis,
                            )
                        }
                    }
                }
            }
        }

        FlowRow(
            horizontalArrangement = Arrangement.spacedBy(8.dp),
            verticalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            if (run.tokensUsed > 0L || run.budgetTokens > 0L) {
                val label = if (run.budgetTokens > 0L) "${run.tokensUsed} / ${run.budgetTokens}" else "${run.tokensUsed}"
                TelemetryBadge(label = "Tokens", value = label)
            }
            val cost = formatCostMicros(run.costMicros)
            if (cost.isNotBlank()) {
                TelemetryBadge(label = "Est. Cost", value = cost)
            }
            if (run.steps.isNotEmpty()) {
                val done = run.steps.count { it.status.equals("done", ignoreCase = true) }
                TelemetryBadge(label = "Steps", value = "$done/${run.steps.size}")
            }
        }

        if (pendingClarification != null) {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(AuraRadius.Md))
                    .background(c.warnBg)
                    .border(1.dp, c.warn.copy(alpha = 0.5f), RoundedCornerShape(AuraRadius.Md))
                    .padding(12.dp),
                verticalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                Text(
                    text = "Specialist Question · ${pendingClarification.specialistName.ifBlank { pendingClarification.specialistId }}",
                    style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                    color = c.warn,
                )
                Text(
                    text = sanitizeUntrustedDisplay(pendingClarification.question),
                    style = MaterialTheme.typography.bodyMedium,
                    color = c.ink,
                )
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .heightIn(min = 48.dp)
                        .clip(RoundedCornerShape(AuraRadius.Md))
                        .background(c.surface)
                        .border(1.dp, c.hairlineStrong, RoundedCornerShape(AuraRadius.Md))
                        .padding(start = 12.dp, end = 4.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    Box(modifier = Modifier.weight(1f).padding(vertical = 10.dp)) {
                        if (clarificationAnswer.isEmpty()) {
                            Text("Answer specialist…", style = MaterialTheme.typography.bodyMedium, color = c.ink3)
                        }
                        BasicTextField(
                            value = clarificationAnswer,
                            onValueChange = { clarificationAnswer = it },
                            textStyle = MaterialTheme.typography.bodyMedium.copy(color = c.ink),
                            cursorBrush = SolidColor(c.ink),
                            modifier = Modifier.fillMaxWidth(),
                        )
                    }
                    Box(
                        modifier = Modifier
                            .sizeIn(minWidth = 48.dp, minHeight = 48.dp)
                            .clip(RoundedCornerShape(AuraRadius.Sm))
                            .clickable(enabled = !offline && clarificationAnswer.isNotBlank(), role = Role.Button) {
                                onAnswerClarification(pendingClarification.tokenId, clarificationAnswer)
                                clarificationAnswer = ""
                            }
                            .padding(horizontal = 10.dp),
                        contentAlignment = Alignment.Center,
                    ) {
                        Text(
                            text = "Send",
                            style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                            color = if (!offline && clarificationAnswer.isNotBlank()) c.ink else c.ink3,
                        )
                    }
                }
            }
        }

        Row(
            modifier = Modifier
                .fillMaxWidth()
                .horizontalScroll(rememberScrollState()),
            horizontalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            visibleTabs.forEach { tab ->
                val selected = detail.selectedTab == tab
                Box(
                    modifier = Modifier
                        .heightIn(min = 48.dp)
                        .clip(RoundedCornerShape(AuraRadius.Md))
                        .background(if (selected) c.primaryBg else c.surface)
                        .border(1.dp, if (selected) c.primaryBg else c.hairline, RoundedCornerShape(AuraRadius.Md))
                        .clickable(role = Role.Tab) { onSelectTab(tab) }
                        .padding(horizontal = 14.dp, vertical = 10.dp),
                    contentAlignment = Alignment.Center,
                ) {
                    Text(
                        text = tab.label,
                        style = MaterialTheme.typography.labelMedium.copy(
                            fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Medium,
                        ),
                        color = if (selected) c.primaryFg else c.ink2,
                    )
                }
            }
        }

        when (detail.selectedTab) {
            RunDetailTab.TIMELINE -> {
                if (detail.traceLoading) {
                    IndeterminateProgressBar(
                        trackColor = c.surface2,
                        fillColor = c.primaryBg,
                        modifier = Modifier.fillMaxWidth().height(2.dp),
                    )
                }
                if (!detail.traceError.isNullOrBlank()) {
                    Row(
                        modifier = Modifier.fillMaxWidth(),
                        horizontalArrangement = Arrangement.SpaceBetween,
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Text(sanitizeUntrustedDisplay(detail.traceError), style = MaterialTheme.typography.bodySmall, color = c.danger, modifier = Modifier.weight(1f))
                        Box(
                            modifier = Modifier
                                .sizeIn(minWidth = 48.dp, minHeight = 48.dp)
                                .clip(RoundedCornerShape(AuraRadius.Sm))
                                .clickable(role = Role.Button, onClick = onRefreshTrace)
                                .padding(horizontal = 10.dp),
                            contentAlignment = Alignment.Center,
                        ) {
                            Text(
                                text = "Retry",
                                style = MaterialTheme.typography.labelMedium,
                                color = c.ink,
                            )
                        }
                    }
                }
                if (run.steps.isNotEmpty()) {
                    Column(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(AuraRadius.Md))
                            .background(c.surface)
                            .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Md))
                            .padding(12.dp),
                        verticalArrangement = Arrangement.spacedBy(6.dp),
                    ) {
                        Text("Checklist", style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold), color = c.ink2)
                        run.steps.forEach { step ->
                            Row(
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(8.dp),
                            ) {
                                Text(
                                    text = "${step.position}.",
                                    style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono),
                                    color = c.ink3,
                                )
                                Text(
                                    text = step.title,
                                    style = MaterialTheme.typography.bodySmall,
                                    color = c.ink,
                                    modifier = Modifier.weight(1f),
                                )
                                Text(
                                    text = step.status,
                                    style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono),
                                    color = if (step.status == "done") c.ok else c.ink3,
                                )
                            }
                        }
                    }
                }
                val events = detail.trace?.events.orEmpty()
                if (events.isEmpty() && !detail.traceLoading) {
                    Text(
                        text = "No trace events recorded yet.",
                        style = MaterialTheme.typography.bodySmall,
                        color = c.ink3,
                    )
                } else {
                    Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                        events.forEach { ev ->
                            Column(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .clip(RoundedCornerShape(AuraRadius.Md))
                                    .background(if (ev.untrusted) c.surface2 else c.surface)
                                    .border(
                                        1.dp,
                                        if (ev.isError) c.danger.copy(alpha = 0.5f) else c.hairline,
                                        RoundedCornerShape(AuraRadius.Md),
                                    )
                                    .padding(10.dp),
                                verticalArrangement = Arrangement.spacedBy(3.dp),
                            ) {
                                Row(
                                    modifier = Modifier.fillMaxWidth(),
                                    horizontalArrangement = Arrangement.SpaceBetween,
                                ) {
                                    Text(
                                        text = ev.toolName.ifBlank { ev.kind },
                                        style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono, fontWeight = FontWeight.SemiBold),
                                        color = if (ev.isError) c.danger else c.ink,
                                    )
                                    if (ev.untrusted) {
                                        Text(
                                            text = "Untrusted data",
                                            style = MaterialTheme.typography.labelSmall,
                                            color = c.warn,
                                        )
                                    }
                                }
                                if (ev.summary.isNotBlank()) {
                                    Text(
                                        text = sanitizeUntrustedDisplay(ev.summary),
                                        style = MaterialTheme.typography.bodySmall,
                                        color = c.ink2,
                                    )
                                }
                            }
                        }
                    }
                }
            }

            RunDetailTab.BOARD -> {
                val messages = detail.boardMessages
                if (messages.isEmpty()) {
                    Text(
                        text = "No board messages yet.",
                        style = MaterialTheme.typography.bodySmall,
                        color = c.ink3,
                    )
                } else {
                    Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                        messages.forEach { msg ->
                            Column(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .clip(RoundedCornerShape(AuraRadius.Md))
                                    .background(if (msg.tainted) c.surface2 else c.surface)
                                    .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Md))
                                    .padding(10.dp),
                                verticalArrangement = Arrangement.spacedBy(4.dp),
                            ) {
                                Row(
                                    modifier = Modifier.fillMaxWidth(),
                                    horizontalArrangement = Arrangement.SpaceBetween,
                                ) {
                                    Text(
                                        text = msg.senderName.ifBlank { msg.senderRole },
                                        style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                                        color = c.ink,
                                    )
                                    Text(
                                        text = "#${msg.seq}",
                                        style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono),
                                        color = c.ink3,
                                    )
                                }
                                Text(
                                    text = sanitizeUntrustedDisplay(msg.body, 1024),
                                    style = MaterialTheme.typography.bodySmall,
                                    color = c.ink2,
                                )
                            }
                        }
                    }
                }

                if (!offline && running) {
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .heightIn(min = 48.dp)
                            .clip(RoundedCornerShape(AuraRadius.Md))
                            .background(c.surface)
                            .border(1.dp, c.hairlineStrong, RoundedCornerShape(AuraRadius.Md))
                            .padding(start = 12.dp, end = 4.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(8.dp),
                    ) {
                        Box(modifier = Modifier.weight(1f).padding(vertical = 10.dp)) {
                            if (steerText.isEmpty()) {
                                Text("Steer command run…", style = MaterialTheme.typography.bodyMedium, color = c.ink3)
                            }
                            BasicTextField(
                                value = steerText,
                                onValueChange = { steerText = it },
                                textStyle = MaterialTheme.typography.bodyMedium.copy(color = c.ink),
                                cursorBrush = SolidColor(c.ink),
                                modifier = Modifier.fillMaxWidth(),
                            )
                        }
                        Box(
                            modifier = Modifier
                                .sizeIn(minWidth = 48.dp, minHeight = 48.dp)
                                .clip(RoundedCornerShape(AuraRadius.Sm))
                                .clickable(enabled = !detail.busyAction && steerText.isNotBlank(), role = Role.Button) {
                                    onSteerCommandRun(run.id, steerText, "")
                                    steerText = ""
                                }
                                .padding(horizontal = 12.dp),
                            contentAlignment = Alignment.Center,
                        ) {
                            Text(
                                text = "Steer",
                                style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                                color = if (steerText.isNotBlank()) c.ink else c.ink3,
                            )
                        }
                    }
                }
            }

            RunDetailTab.OUTPUT -> {
                if (run.worktreeSummary == null) {
                    Text(
                        text = run.taskSummary.ifBlank { "No isolated worktree attached to this run." },
                        style = MaterialTheme.typography.bodySmall,
                        color = c.ink2,
                    )
                } else {
                    if (detail.diffLoading) {
                        IndeterminateProgressBar(
                            trackColor = c.surface2,
                            fillColor = c.primaryBg,
                            modifier = Modifier.fillMaxWidth().height(2.dp),
                        )
                    }
                    detail.diffError?.let { err ->
                        Text(err, style = MaterialTheme.typography.bodySmall, color = c.danger)
                    }
                    detail.diff?.let { diff ->
                        Column(
                            modifier = Modifier
                                .fillMaxWidth()
                                .clip(RoundedCornerShape(AuraRadius.Md))
                                .background(c.surface)
                                .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Md))
                                .padding(12.dp),
                            verticalArrangement = Arrangement.spacedBy(8.dp),
                        ) {
                            Text(
                                text = "${diff.branch} · +${diff.commitsAhead} commits · ${diff.changedFiles.size} files",
                                style = MaterialTheme.typography.labelMedium.copy(fontFamily = mono, fontWeight = FontWeight.SemiBold),
                                color = c.ink,
                            )
                            if (diff.diffStat.isNotBlank()) {
                                Text(
                                    text = sanitizeUntrustedDisplay(diff.diffStat, 1024),
                                    style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono),
                                    color = c.ink2,
                                )
                            }
                            if (diff.patch.isNotBlank()) {
                                Column(
                                    modifier = Modifier
                                        .fillMaxWidth()
                                        .clip(RoundedCornerShape(AuraRadius.Sm))
                                        .background(c.bg)
                                        .horizontalScroll(rememberScrollState())
                                        .padding(10.dp),
                                ) {
                                    diff.patch.lineSequence().take(160).forEach { line ->
                                        val cleanLine = sanitizeUntrustedDisplay(line, 512)
                                        val lineColor = when {
                                            cleanLine.startsWith("+") && !cleanLine.startsWith("+++") -> c.ok
                                            cleanLine.startsWith("-") && !cleanLine.startsWith("---") -> c.danger
                                            cleanLine.startsWith("@@") -> c.warn
                                            else -> c.ink2
                                        }
                                        Text(
                                            text = cleanLine,
                                            style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono, fontSize = 11.sp),
                                            color = lineColor,
                                        )
                                    }
                                }
                            }
                        }
                    }

                    if (harvestable && !offline) {
                        Text(
                            text = "Harvest Strategy",
                            style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                            color = c.ink2,
                        )
                        FlowRow(
                            horizontalArrangement = Arrangement.spacedBy(6.dp),
                            verticalArrangement = Arrangement.spacedBy(6.dp),
                        ) {
                            HarvestStrategies.forEach { (value, label) ->
                                val selected = detail.selectedHarvestStrategy == value
                                Box(
                                    modifier = Modifier
                                        .heightIn(min = 48.dp)
                                        .clip(RoundedCornerShape(AuraRadius.Md))
                                        .background(if (selected) c.primaryBg else c.surface)
                                        .border(1.dp, if (selected) c.primaryBg else c.hairline, RoundedCornerShape(AuraRadius.Md))
                                        .clickable(role = Role.RadioButton) { onSelectHarvestStrategy(value) }
                                        .padding(horizontal = 12.dp, vertical = 10.dp),
                                    contentAlignment = Alignment.Center,
                                ) {
                                    Text(
                                        text = label,
                                        style = MaterialTheme.typography.labelMedium,
                                        color = if (selected) c.primaryFg else c.ink2,
                                    )
                                }
                            }
                        }
                    }
                }
            }
        }

        if (!offline && (running || harvestable)) {
            HorizontalDivider(color = c.hairline)
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                if (running) {
                    Box(
                        modifier = Modifier
                            .weight(1f)
                            .heightIn(min = 48.dp)
                            .clip(RoundedCornerShape(AuraRadius.Md))
                            .background(c.dangerBg)
                            .border(1.dp, c.danger.copy(alpha = 0.45f), RoundedCornerShape(AuraRadius.Md))
                            .clickable(role = Role.Button) { showCancelConfirm = true }
                            .padding(horizontal = 14.dp),
                        contentAlignment = Alignment.Center,
                    ) {
                        Text("Cancel Run", style = MaterialTheme.typography.labelLarge, color = c.danger)
                    }
                }
                if (harvestable) {
                    Box(
                        modifier = Modifier
                            .weight(1f)
                            .heightIn(min = 48.dp)
                            .clip(RoundedCornerShape(AuraRadius.Md))
                            .background(c.dangerBg)
                            .border(1.dp, c.danger.copy(alpha = 0.45f), RoundedCornerShape(AuraRadius.Md))
                            .clickable(role = Role.Button) { onRequestDiscard(run.id) }
                            .padding(horizontal = 12.dp),
                        contentAlignment = Alignment.Center,
                    ) {
                        Text("Discard", style = MaterialTheme.typography.labelLarge, color = c.danger)
                    }
                    Box(
                        modifier = Modifier
                            .weight(1f)
                            .heightIn(min = 48.dp)
                            .clip(RoundedCornerShape(AuraRadius.Md))
                            .background(c.primaryBg)
                            .clickable(role = Role.Button) { onRequestMerge(run.id, detail.selectedHarvestStrategy) }
                            .padding(horizontal = 12.dp),
                        contentAlignment = Alignment.Center,
                    ) {
                        Text("Merge Worktree", style = MaterialTheme.typography.labelLarge, color = c.primaryFg)
                    }
                }
            }
        }
    }

    if (showCancelConfirm) {
        AlertDialog(
            onDismissRequest = { showCancelConfirm = false },
            containerColor = c.surface,
            title = { Text("Cancel active run?", color = c.ink) },
            text = { Text("This stops ${sanitizeUntrustedDisplay(run.displayName, 128)} and cancels in-flight work.", color = c.ink2) },
            confirmButton = {
                TextButton(
                    onClick = {
                        showCancelConfirm = false
                        onCancelRun(run)
                    },
                ) {
                    Text("Cancel Run", color = c.danger)
                }
            },
            dismissButton = {
                TextButton(onClick = { showCancelConfirm = false }) {
                    Text("Keep Running", color = c.ink2)
                }
            },
        )
    }
}

@Composable
private fun MetadataTag(
    text: String,
    mono: Boolean = false,
    warn: Boolean = false,
) {
    val c = LocalAuraColors.current
    val monoFont = LocalAuraMonoFont.current
    Box(
        modifier = Modifier
            .clip(RoundedCornerShape(AuraRadius.Sm))
            .background(if (warn) c.warnBg else c.surface2)
            .padding(horizontal = 8.dp, vertical = 4.dp),
    ) {
        Text(
            text = text,
            style = MaterialTheme.typography.labelSmall.copy(
                fontFamily = if (mono) monoFont else MaterialTheme.typography.labelSmall.fontFamily,
            ),
            color = if (warn) c.warn else c.ink2,
        )
    }
}

@Composable
private fun TelemetryBadge(
    label: String,
    value: String,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    Column(
        modifier = Modifier
            .clip(RoundedCornerShape(AuraRadius.Md))
            .background(c.surface)
            .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Md))
            .padding(horizontal = 10.dp, vertical = 7.dp),
        verticalArrangement = Arrangement.spacedBy(2.dp),
    ) {
        Text(label, style = MaterialTheme.typography.labelSmall, color = c.ink3)
        Text(
            text = value,
            style = MaterialTheme.typography.labelMedium.copy(
                fontFamily = mono,
                fontWeight = FontWeight.SemiBold,
                fontFeatureSettings = "tnum",
            ),
            color = c.ink,
        )
    }
}
