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
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.sizeIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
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
import dev.aura.mobile.protocol.ActivityTraceEvent
import dev.aura.mobile.protocol.ApprovalCardView
import dev.aura.mobile.protocol.ChildDiffOutput
import dev.aura.mobile.protocol.CommandBoardMessage
import dev.aura.mobile.protocol.CommandRunStep
import dev.aura.mobile.protocol.CommandVerificationFinding
import dev.aura.mobile.protocol.CommandVerificationVerdict
import dev.aura.mobile.protocol.CommandWorkerSummary
import dev.aura.mobile.protocol.StaffClarificationItem
import dev.aura.mobile.protocol.sanitizeUntrustedDisplay
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.screens.RunStateChip
import dev.aura.mobile.ui.state.RunDetailSheetState
import dev.aura.mobile.ui.state.RunDetailTab
import dev.aura.mobile.ui.state.computeElapsedSeconds
import dev.aura.mobile.ui.state.formatCostMicros
import dev.aura.mobile.ui.state.formatElapsedCompact
import dev.aura.mobile.ui.state.formatRunDiagnosticsBundle
import dev.aura.mobile.ui.state.humanFailureExplanation
import dev.aura.mobile.ui.state.isFailureActivityState
import dev.aura.mobile.ui.state.isHarvestableWorktree
import dev.aura.mobile.ui.state.isTerminalActivityState
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.AuraTouchTarget
import dev.aura.mobile.ui.theme.LocalAuraColors
import dev.aura.mobile.ui.theme.LocalAuraMonoFont
import kotlinx.coroutines.delay

private const val MAX_RENDERED_DIFF_LINES = 160

private val HarvestStrategies = listOf(
    "squash" to "Squash",
    "merge" to "Merge",
    "ff" to "Fast-Forward",
    "cherry-pick" to "Cherry-pick",
)

@Immutable
data class RunDetailSheetCallbacks(
    val onSelectTab: (RunDetailTab) -> Unit,
    val onSelectHarvestStrategy: (String) -> Unit,
    val onCopyDiagnostics: (String) -> Unit,
    val onRetry: (ActivityRunItem, Boolean) -> Unit,
    val onCancelRun: (ActivityRunItem) -> Unit,
    val onCancelWorker: (String, String) -> Unit,
    val onSteerCommandRun: (String, String, String) -> Unit,
    val onSteerDelegation: (String, String, Boolean) -> Unit = { _, _, _ -> },
    val onSelectSteerTarget: (String, Boolean) -> Unit,
    val onOpenWorkerDetail: (ActivityRunItem, CommandWorkerSummary) -> Unit,
    val onBackToParentRun: () -> Unit,
    val onAnswerClarification: (String, String, () -> Unit) -> Unit,
    val onReviewApproval: (String) -> Unit,
    val onRequestMerge: (String, String) -> Unit,
    val onRequestDiscard: (String) -> Unit,
    val onOpenParentSession: (String) -> Unit,
    val onRefreshTrace: () -> Unit,
    val onDismissActionMessage: () -> Unit,
    val onDismiss: () -> Unit,
)

@Composable
fun RunDetailSheetContent(
    detail: RunDetailSheetState,
    pendingClarification: StaffClarificationItem?,
    linkedApproval: ApprovalCardView?,
    offline: Boolean,
    callbacks: RunDetailSheetCallbacks,
) {
    val c = LocalAuraColors.current
    val run = detail.run
    val running = !isTerminalActivityState(run.state)
    val harvestable = isHarvestableWorktree(run)
    val isCenter = run.kind.equals("center", ignoreCase = true)
    var showCancelConfirm by remember(run.id) { mutableStateOf(false) }

    val visibleTabs = remember(isCenter, run.workers.size, detail.boardMessages.size) {
        buildList {
            add(AuraTabItem(id = RunDetailTab.TIMELINE, label = RunDetailTab.TIMELINE.label))
            if (isCenter || run.workers.isNotEmpty()) {
                val workerLabel = if (run.workers.isNotEmpty()) "Workers (${run.workers.size})" else "Workers"
                add(AuraTabItem(id = RunDetailTab.WORKERS, label = workerLabel))
            }
            if (isCenter || detail.boardMessages.isNotEmpty()) {
                add(
                    AuraTabItem(
                        id = RunDetailTab.BOARD,
                        label = RunDetailTab.BOARD.label,
                        badgeCount = detail.boardMessages.size,
                    ),
                )
            }
            add(AuraTabItem(id = RunDetailTab.OUTPUT, label = RunDetailTab.OUTPUT.label))
        }
    }

    val effectiveTab = if (visibleTabs.any { it.id == detail.selectedTab }) {
        detail.selectedTab
    } else {
        RunDetailTab.TIMELINE
    }

    Column(modifier = Modifier.fillMaxWidth()) {
        RunDetailHeader(
            run = run,
            parentRun = detail.parentRun,
            running = running,
            onBackToParent = callbacks.onBackToParentRun,
            onOpenParentSession = callbacks.onOpenParentSession,
            onDismiss = callbacks.onDismiss,
        )

        AuraTabStrip(
            tabs = visibleTabs,
            selected = effectiveTab,
            onSelect = callbacks.onSelectTab,
            contentPadding = PaddingValues(horizontal = 18.dp),
        )
        HorizontalDivider(color = c.hairline)

        Column(
            modifier = Modifier
                .weight(1f, fill = false)
                .fillMaxWidth()
                .verticalScroll(rememberScrollState())
                .padding(horizontal = 18.dp, vertical = 14.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            if (!detail.actionMessage.isNullOrBlank()) {
                RunDetailActionMessageBanner(
                    message = detail.actionMessage,
                    isError = detail.actionIsError,
                    onDismiss = callbacks.onDismissActionMessage,
                )
            }

            if (run.state.equals("awaiting_approval", ignoreCase = true) ||
                run.pendingAction != null ||
                linkedApproval != null
            ) {
                RunDetailApprovalBanner(
                    run = run,
                    linkedApproval = linkedApproval,
                    onReviewApproval = callbacks.onReviewApproval,
                )
            }

            if (pendingClarification != null) {
                RunDetailClarificationCard(
                    clarification = pendingClarification,
                    offline = offline,
                    onAnswer = callbacks.onAnswerClarification,
                )
            }

            run.verification?.let { verdict ->
                RunDetailVerificationCard(verdict = verdict)
            }

            RunDetailTelemetryRow(run = run)

            if (!isCenter && !offline && running && (run.kind.equals("staff", ignoreCase = true) || run.kind.equals("child", ignoreCase = true))) {
                RunDetailDelegatedSteerCard(
                    childId = run.id,
                    busy = detail.busyAction,
                    steerSuccessSeq = detail.steerSuccessSeq,
                    onSteer = callbacks.onSteerDelegation,
                )
            }

            if (isFailureActivityState(run.state)) {
                RunDetailFailureCard(
                    run = run,
                    detail = detail,
                    offline = offline,
                    onCopyDiagnostics = callbacks.onCopyDiagnostics,
                    onRetry = callbacks.onRetry,
                )
            }

            when (effectiveTab) {
                RunDetailTab.TIMELINE -> RunDetailTimelineTab(
                    run = run,
                    detail = detail,
                    onRefreshTrace = callbacks.onRefreshTrace,
                )
                RunDetailTab.WORKERS -> RunDetailWorkersTab(
                    run = run,
                    offline = offline,
                    busyAction = detail.busyAction,
                    onOpenWorker = { worker -> callbacks.onOpenWorkerDetail(run, worker) },
                    onSteerWorker = { workerName -> callbacks.onSelectSteerTarget(workerName, true) },
                    onCancelWorker = { workerName -> callbacks.onCancelWorker(run.id, workerName) },
                )
                RunDetailTab.BOARD -> RunDetailBoardTab(
                    run = run,
                    detail = detail,
                    offline = offline,
                    running = running,
                    onSelectTarget = { target -> callbacks.onSelectSteerTarget(target, false) },
                    onSteer = callbacks.onSteerCommandRun,
                )
                RunDetailTab.OUTPUT -> RunDetailOutputTab(
                    run = run,
                    detail = detail,
                    offline = offline,
                    harvestable = harvestable,
                    onSelectStrategy = callbacks.onSelectHarvestStrategy,
                )
            }
        }

        if (!offline && (running || harvestable)) {
            RunDetailStickyFooter(
                run = run,
                running = running,
                harvestable = harvestable,
                busy = detail.busyAction,
                selectedStrategy = detail.selectedHarvestStrategy,
                showCancelConfirm = showCancelConfirm,
                onToggleCancelConfirm = { showCancelConfirm = it },
                onConfirmCancel = {
                    showCancelConfirm = false
                    callbacks.onCancelRun(run)
                },
                onRequestDiscard = { callbacks.onRequestDiscard(run.id) },
                onRequestMerge = { callbacks.onRequestMerge(run.id, detail.selectedHarvestStrategy) },
            )
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun RunDetailHeader(
    run: ActivityRunItem,
    parentRun: ActivityRunItem?,
    running: Boolean,
    onBackToParent: () -> Unit,
    onOpenParentSession: (String) -> Unit,
    onDismiss: () -> Unit,
) {
    val c = LocalAuraColors.current
    var nowEpochMs by remember(run.id) { mutableLongStateOf(currentEpochMillis()) }
    LaunchedEffect(run.id, running) {
        nowEpochMs = currentEpochMillis()
        if (!running || run.createdAt.isBlank()) return@LaunchedEffect
        while (true) {
            delay(1_000L)
            nowEpochMs = currentEpochMillis()
        }
    }
    val elapsedSeconds = computeElapsedSeconds(run.createdAt, nowEpochMs)
    val cost = remember(run.costMicros) { formatCostMicros(run.costMicros) }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .padding(start = 18.dp, end = 8.dp, top = 2.dp, bottom = 6.dp),
        verticalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        if (parentRun != null) {
            Row(
                modifier = Modifier
                    .defaultMinSize(minHeight = AuraTouchTarget)
                    .clip(RoundedCornerShape(AuraRadius.Sm))
                    .clickable(role = Role.Button, onClick = onBackToParent)
                    .padding(end = 8.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(4.dp),
            ) {
                Icon(
                    imageVector = AuraIcons.ChevronLeft,
                    contentDescription = "Back to parent command run",
                    tint = c.ink2,
                    modifier = Modifier.size(16.dp),
                )
                Text(
                    text = "Back to ${sanitizeUntrustedDisplay(parentRun.displayName, 48)}",
                    style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.Medium),
                    color = c.ink2,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
        }

        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            Column(
                modifier = Modifier.weight(1f),
                verticalArrangement = Arrangement.spacedBy(4.dp),
            ) {
                Text(
                    text = sanitizeUntrustedDisplay(run.displayName, 160),
                    style = MaterialTheme.typography.titleMedium.copy(fontWeight = FontWeight.SemiBold),
                    color = c.ink,
                    maxLines = 2,
                    overflow = TextOverflow.Ellipsis,
                )
                FlowRow(
                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                    verticalArrangement = Arrangement.spacedBy(4.dp),
                ) {
                    RunStateChip(state = run.state)
                    MetadataTag(
                        text = when (run.kind.lowercase()) {
                            "center" -> "Command Run"
                            "worker" -> "Worker"
                            else -> "Delegated"
                        },
                    )
                    if (run.agentId.isNotBlank()) {
                        MetadataTag(text = sanitizeUntrustedDisplay(run.agentId, 48))
                    }
                    if (run.tainted) {
                        MetadataTag(text = "External content", warn = true)
                    }
                    if (elapsedSeconds != null) {
                        MetadataTag(text = formatElapsedCompact(elapsedSeconds), mono = true)
                    }
                    if (cost.isNotBlank()) {
                        MetadataTag(text = cost, mono = true)
                    }
                }
            }
            if (run.parentSessionId.isNotBlank()) {
                AuraIconAction(
                    icon = AuraIcons.ChevronRight,
                    contentDescription = "Open parent session",
                    tint = c.ink2,
                    onClick = { onOpenParentSession(run.parentSessionId) },
                )
            }
            AuraIconAction(
                icon = AuraIcons.Close,
                contentDescription = "Close run details",
                tint = c.ink2,
                onClick = onDismiss,
            )
        }
    }
}

@Composable
private fun RunDetailActionMessageBanner(
    message: String,
    isError: Boolean,
    onDismiss: () -> Unit,
) {
    val c = LocalAuraColors.current
    val bg = if (isError) c.dangerBg else c.ok.copy(alpha = if (c.isDark) 0.16f else 0.12f)
    val fg = if (isError) c.danger else c.ok
    val border = if (isError) c.danger.copy(alpha = 0.5f) else c.ok.copy(alpha = 0.4f)

    Row(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Md))
            .background(bg)
            .border(1.dp, border, RoundedCornerShape(AuraRadius.Md))
            .padding(start = 12.dp, top = 4.dp, bottom = 4.dp, end = 4.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Icon(
            imageVector = if (isError) AuraIcons.AlertTriangle else AuraIcons.Check,
            contentDescription = null,
            tint = fg,
            modifier = Modifier.size(16.dp),
        )
        Text(
            text = sanitizeUntrustedDisplay(message, 256),
            style = MaterialTheme.typography.bodySmall.copy(fontWeight = FontWeight.Medium),
            color = fg,
            modifier = Modifier.weight(1f),
        )
        AuraIconAction(
            icon = AuraIcons.Close,
            contentDescription = "Dismiss status message",
            tint = fg,
            iconSize = 16.dp,
            onClick = onDismiss,
        )
    }
}

@Composable
private fun RunDetailApprovalBanner(
    run: ActivityRunItem,
    linkedApproval: ApprovalCardView?,
    onReviewApproval: (String) -> Unit,
) {
    val c = LocalAuraColors.current
    val summary = run.pendingAction?.summary?.takeIf { it.isNotBlank() }
        ?: linkedApproval?.cardText?.takeIf { it.isNotBlank() }
        ?: "An operator approval is required before this run can proceed."
    val tokenId = linkedApproval?.tokenId?.takeIf { it.isNotBlank() }
        ?: run.pendingAction?.actionId.orEmpty()

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Md))
            .background(c.warnBg)
            .border(1.dp, c.warn.copy(alpha = 0.5f), RoundedCornerShape(AuraRadius.Md))
            .padding(12.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Row(
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            Icon(AuraIcons.Shield, contentDescription = null, tint = c.warn, modifier = Modifier.size(16.dp))
            Text(
                text = "Approval Required",
                style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                color = c.warn,
            )
        }
        Text(
            text = sanitizeUntrustedDisplay(summary, 320),
            style = MaterialTheme.typography.bodySmall,
            color = c.ink,
        )
        AuraActionButton(
            label = "Review Approval",
            variant = AuraButtonVariant.Primary,
            compact = true,
            fullWidth = true,
            onClick = { onReviewApproval(tokenId) },
        )
    }
}

@Composable
private fun RunDetailClarificationCard(
    clarification: StaffClarificationItem,
    offline: Boolean,
    onAnswer: (String, String, () -> Unit) -> Unit,
) {
    val c = LocalAuraColors.current
    var answerText by remember(clarification.tokenId) { mutableStateOf("") }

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
            text = "Specialist Question · ${sanitizeUntrustedDisplay(clarification.specialistName.ifBlank { clarification.specialistId }, 64)}",
            style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
            color = c.warn,
        )
        if (clarification.contextSummary.isNotBlank()) {
            Text(
                text = sanitizeUntrustedDisplay(clarification.contextSummary, 400),
                style = MaterialTheme.typography.bodySmall,
                color = c.ink2,
            )
        }
        Text(
            text = sanitizeUntrustedDisplay(clarification.question, 512),
            style = MaterialTheme.typography.bodyMedium,
            color = c.ink,
        )
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            AuraTextField(
                value = answerText,
                onValueChange = { answerText = it },
                placeholder = "Answer specialist…",
                modifier = Modifier.weight(1f),
            )
            AuraActionButton(
                label = "Send",
                variant = AuraButtonVariant.Primary,
                compact = true,
                enabled = !offline && answerText.isNotBlank(),
                onClick = {
                    val draft = answerText
                    onAnswer(clarification.tokenId, draft) { answerText = "" }
                },
            )
        }
    }
}

@Composable
private fun RunDetailVerificationCard(verdict: CommandVerificationVerdict) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    val normalized = verdict.status.trim().lowercase()
    val (badgeBg, badgeFg) = when (normalized) {
        "passed", "approved" -> c.ok.copy(alpha = if (c.isDark) 0.18f else 0.12f) to c.ok
        "failed", "rejected" -> c.dangerBg to c.danger
        "needs_revision", "changes_requested", "exhausted" -> c.warnBg to c.warn
        else -> c.surface2 to c.ink2
    }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Md))
            .background(c.surface)
            .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Md))
            .padding(12.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            val heading = if (verdict.round > 0) "Verification · Round ${verdict.round}" else "Verification"
            Text(
                text = heading,
                style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                color = c.ink,
            )
            Box(
                modifier = Modifier
                    .clip(RoundedCornerShape(AuraRadius.Sm))
                    .background(badgeBg)
                    .padding(horizontal = 8.dp, vertical = 3.dp),
            ) {
                Text(
                    text = normalized.replace('_', ' ').uppercase(),
                    style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono, fontWeight = FontWeight.SemiBold),
                    color = badgeFg,
                )
            }
        }
        if (verdict.summary.isNotBlank()) {
            Text(
                text = sanitizeUntrustedDisplay(verdict.summary, 512),
                style = MaterialTheme.typography.bodySmall,
                color = c.ink2,
            )
        }
        if (verdict.findings.isNotEmpty()) {
            Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                verdict.findings.forEach { finding ->
                    VerificationFindingRow(finding = finding)
                }
            }
        }
    }
}

@Composable
private fun VerificationFindingRow(finding: CommandVerificationFinding) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    val sev = finding.severity.trim().uppercase().ifBlank { "P1" }
    val (sevBg, sevFg) = when (sev) {
        "P0" -> c.dangerBg to c.danger
        "P1" -> c.warnBg to c.warn
        else -> c.surface2 to c.ink2
    }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Sm))
            .background(c.bg)
            .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Sm))
            .padding(8.dp),
        verticalArrangement = Arrangement.spacedBy(3.dp),
    ) {
        Row(
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            Box(
                modifier = Modifier
                    .clip(RoundedCornerShape(4.dp))
                    .background(sevBg)
                    .padding(horizontal = 6.dp, vertical = 2.dp),
            ) {
                Text(
                    text = sev,
                    style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono, fontWeight = FontWeight.SemiBold),
                    color = sevFg,
                )
            }
            if (finding.location.isNotBlank()) {
                Text(
                    text = sanitizeUntrustedDisplay(finding.location, 160),
                    style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono),
                    color = c.ink2,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
        }
        if (finding.issue.isNotBlank()) {
            Text(
                text = sanitizeUntrustedDisplay(finding.issue, 320),
                style = MaterialTheme.typography.bodySmall,
                color = c.ink,
            )
        }
        if (finding.suggestion.isNotBlank()) {
            Text(
                text = sanitizeUntrustedDisplay(finding.suggestion, 320),
                style = MaterialTheme.typography.labelSmall,
                color = c.ink3,
            )
        }
    }
}

@Composable
private fun RunDetailDelegatedSteerCard(
    childId: String,
    busy: Boolean,
    steerSuccessSeq: Long,
    onSteer: (String, String, Boolean) -> Unit,
) {
    val c = LocalAuraColors.current
    var draft by remember(childId) { mutableStateOf("") }
    var interrupt by remember(childId) { mutableStateOf(false) }

    LaunchedEffect(steerSuccessSeq) {
        if (steerSuccessSeq > 0L) {
            draft = ""
        }
    }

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
            text = "Steer Delegated Persona",
            style = MaterialTheme.typography.labelLarge.copy(fontWeight = FontWeight.SemiBold),
            color = c.ink,
        )
        AuraSegmentedControl(
            options = listOf(
                AuraSegmentOption(value = false, label = "Queue"),
                AuraSegmentOption(value = true, label = "Interrupt", accentColor = c.danger),
            ),
            selected = interrupt,
            onSelect = { interrupt = it },
            compact = true,
            enabled = !busy,
            modifier = Modifier.fillMaxWidth(),
        )
        AuraTextField(
            value = draft,
            onValueChange = { draft = it },
            placeholder = "Send follow-up or steering guidance…",
            modifier = Modifier.fillMaxWidth(),
        )
        AuraActionButton(
            label = if (interrupt) "Interrupt & Steer" else "Send Follow-up",
            variant = if (interrupt) AuraButtonVariant.Destructive else AuraButtonVariant.Primary,
            compact = true,
            fullWidth = true,
            enabled = !busy && draft.trim().isNotEmpty(),
            onClick = { onSteer(childId, draft.trim(), interrupt) },
        )
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun RunDetailTelemetryRow(run: ActivityRunItem) {
    val cost = remember(run.costMicros) { formatCostMicros(run.costMicros) }
    val hasTokens = run.tokensUsed > 0L || run.budgetTokens > 0L
    val hasSteps = run.steps.isNotEmpty()
    if (!hasTokens && cost.isBlank() && !hasSteps) return

    FlowRow(
        horizontalArrangement = Arrangement.spacedBy(8.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        if (hasTokens) {
            val label = if (run.budgetTokens > 0L) "${run.tokensUsed} / ${run.budgetTokens}" else "${run.tokensUsed}"
            TelemetryBadge(label = "Tokens", value = label)
        }
        if (cost.isNotBlank()) {
            TelemetryBadge(label = "Est. Cost", value = cost)
        }
        if (hasSteps) {
            val done = run.steps.count {
                it.status.equals("done", ignoreCase = true) || it.status.equals("completed", ignoreCase = true)
            }
            TelemetryBadge(label = "Steps", value = "$done/${run.steps.size}")
        }
    }
}

@Composable
private fun RunDetailFailureCard(
    run: ActivityRunItem,
    detail: RunDetailSheetState,
    offline: Boolean,
    onCopyDiagnostics: (String) -> Unit,
    onRetry: (ActivityRunItem, Boolean) -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    var showRawTail by remember(run.id) { mutableStateOf(false) }
    val diagBundle = remember(run, detail.trace) { formatRunDiagnosticsBundle(run, detail.trace) }
    val tailEvents = detail.trace?.events.orEmpty().takeLast(8)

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
                    text = "Failed during: ${sanitizeUntrustedDisplay(run.failedTool, 128)}",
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
        if (tailEvents.isNotEmpty()) {
            Box(
                modifier = Modifier
                    .defaultMinSize(minWidth = AuraTouchTarget, minHeight = AuraTouchTarget)
                    .clip(RoundedCornerShape(AuraRadius.Sm))
                    .clickable(role = Role.Button) { showRawTail = !showRawTail }
                    .padding(horizontal = 4.dp),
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
            AuraActionButton(
                label = "Copy Diagnostics",
                compact = true,
                fullWidth = true,
                onClick = { onCopyDiagnostics(diagBundle) },
                modifier = Modifier.weight(1f),
            )
            if (!offline) {
                val budgetHit = run.errorCode.equals("budget_exceeded", ignoreCase = true)
                AuraActionButton(
                    label = if (budgetHit) "Retry (Higher Budget)" else "Retry",
                    variant = AuraButtonVariant.Primary,
                    compact = true,
                    fullWidth = true,
                    onClick = { onRetry(run, budgetHit) },
                    modifier = Modifier.weight(1f),
                )
            }
        }
    }
}

@Composable
private fun RunDetailTimelineTab(
    run: ActivityRunItem,
    detail: RunDetailSheetState,
    onRefreshTrace: () -> Unit,
) {
    val c = LocalAuraColors.current

    Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Text(
                text = "Execution Trace",
                style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                color = c.ink2,
            )
            AuraActionButton(
                label = "Refresh Trace",
                variant = AuraButtonVariant.Subtle,
                dense = true,
                leadingIcon = AuraIcons.Retry,
                enabled = !detail.traceLoading,
                onClick = onRefreshTrace,
            )
        }

        if (detail.traceLoading) {
            IndeterminateProgressBar(
                trackColor = c.surface2,
                fillColor = c.primaryBg,
                modifier = Modifier.fillMaxWidth().height(2.dp),
            )
        }

        if (!detail.traceError.isNullOrBlank()) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(AuraRadius.Md))
                    .background(c.dangerBg)
                    .border(1.dp, c.danger.copy(alpha = 0.4f), RoundedCornerShape(AuraRadius.Md))
                    .padding(horizontal = 12.dp, vertical = 4.dp),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Text(
                    text = sanitizeUntrustedDisplay(detail.traceError, 240),
                    style = MaterialTheme.typography.bodySmall,
                    color = c.danger,
                    modifier = Modifier.weight(1f),
                )
                Box(
                    modifier = Modifier
                        .sizeIn(minWidth = AuraTouchTarget, minHeight = AuraTouchTarget)
                        .clip(RoundedCornerShape(AuraRadius.Sm))
                        .clickable(role = Role.Button, onClick = onRefreshTrace)
                        .padding(horizontal = 10.dp),
                    contentAlignment = Alignment.Center,
                ) {
                    Text(
                        text = "Retry",
                        style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                        color = c.danger,
                    )
                }
            }
        }

        if (run.steps.isNotEmpty()) {
            RunDetailPlanChecklist(steps = run.steps)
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
                    TraceEventCard(ev = ev)
                }
            }
        }
    }
}

@Composable
private fun RunDetailPlanChecklist(steps: List<CommandRunStep>) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current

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
            text = "Plan Steps",
            style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
            color = c.ink2,
        )
        steps.forEach { step ->
            val statusColor = when (step.status.trim().lowercase()) {
                "done", "completed" -> c.ok
                "running", "in_progress" -> c.primaryBg
                "failed", "error" -> c.danger
                else -> c.ink3
            }
            Row(
                modifier = Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                Text(
                    text = "${step.position}.",
                    style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono),
                    color = c.ink3,
                )
                Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                    Text(
                        text = sanitizeUntrustedDisplay(step.title, 200),
                        style = MaterialTheme.typography.bodySmall,
                        color = c.ink,
                    )
                    if (step.ownerWorker.isNotBlank()) {
                        MetadataTag(text = sanitizeUntrustedDisplay(step.ownerWorker, 40), mono = true)
                    }
                }
                Text(
                    text = step.status.replace('_', ' '),
                    style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono, fontWeight = FontWeight.Medium),
                    color = statusColor,
                )
            }
        }
    }
}

@Composable
private fun TraceEventCard(ev: ActivityTraceEvent) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current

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
        verticalArrangement = Arrangement.spacedBy(4.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            Text(
                text = "#${ev.sequence}",
                style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono),
                color = c.ink3,
            )
            if (ev.phase.isNotBlank()) {
                MetadataTag(text = sanitizeUntrustedDisplay(ev.phase, 32), mono = true)
            }
            Text(
                text = sanitizeUntrustedDisplay(ev.toolName.ifBlank { ev.kind }, 96),
                style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono, fontWeight = FontWeight.SemiBold),
                color = if (ev.isError) c.danger else c.ink,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.weight(1f),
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
                text = sanitizeUntrustedDisplay(ev.summary, 400),
                style = MaterialTheme.typography.bodySmall,
                color = c.ink2,
            )
        }
    }
}

@Composable
private fun RunDetailWorkersTab(
    run: ActivityRunItem,
    offline: Boolean,
    busyAction: Boolean,
    onOpenWorker: (CommandWorkerSummary) -> Unit,
    onSteerWorker: (String) -> Unit,
    onCancelWorker: (String) -> Unit,
) {
    val c = LocalAuraColors.current
    var confirmingCancelWorker by remember(run.id) { mutableStateOf<String?>(null) }

    if (run.workers.isEmpty()) {
        Text(
            text = "No workers spawned for this command run yet.",
            style = MaterialTheme.typography.bodySmall,
            color = c.ink3,
        )
        return
    }

    Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
        run.workers.forEach { worker ->
            val workerKey = worker.name.ifBlank { worker.childId }
            WorkerDetailCard(
                worker = worker,
                offline = offline,
                busyAction = busyAction,
                confirmingCancel = confirmingCancelWorker == workerKey,
                onOpen = { onOpenWorker(worker) },
                onSteer = { onSteerWorker(worker.name.ifBlank { worker.agentId }) },
                onRequestCancel = { confirmingCancelWorker = workerKey },
                onDismissCancel = { confirmingCancelWorker = null },
                onConfirmCancel = {
                    confirmingCancelWorker = null
                    onCancelWorker(worker.name.ifBlank { worker.childId })
                },
            )
        }
    }
}

@Composable
private fun WorkerDetailCard(
    worker: CommandWorkerSummary,
    offline: Boolean,
    busyAction: Boolean,
    confirmingCancel: Boolean,
    onOpen: () -> Unit,
    onSteer: () -> Unit,
    onRequestCancel: () -> Unit,
    onDismissCancel: () -> Unit,
    onConfirmCancel: () -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    val workerRunning = !isTerminalActivityState(worker.state)
    val workerFailed = isFailureActivityState(worker.state)
    val dotColor: Color = when {
        workerFailed -> c.danger
        worker.state.equals("succeeded", ignoreCase = true) -> c.ok
        workerRunning -> c.ok
        else -> c.ink3
    }
    val cost = remember(worker.costMicros) { formatCostMicros(worker.costMicros) }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Md))
            .background(c.surface)
            .border(
                1.dp,
                if (workerFailed) c.danger.copy(alpha = 0.5f) else c.hairline,
                RoundedCornerShape(AuraRadius.Md),
            )
            .clickable(role = Role.Button, onClick = onOpen)
            .padding(12.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            Box(
                modifier = Modifier
                    .size(7.dp)
                    .clip(CircleShape)
                    .background(dotColor),
            )
            Text(
                text = sanitizeUntrustedDisplay(worker.name.ifBlank { worker.agentId.ifBlank { worker.childId } }, 64),
                style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold),
                color = c.ink,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.weight(1f),
            )
            MetadataTag(text = sanitizeUntrustedDisplay(worker.role.ifBlank { "specialist" }, 32))
            RunStateChip(state = worker.state)
        }

        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            if (worker.tainted) {
                MetadataTag(text = "Tainted", warn = true)
            }
            if (worker.tokensUsed > 0L) {
                Text(
                    text = "${worker.tokensUsed} tok",
                    style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono, fontFeatureSettings = "tnum"),
                    color = c.ink3,
                )
            }
            if (cost.isNotBlank()) {
                Text(
                    text = cost,
                    style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono, fontFeatureSettings = "tnum"),
                    color = c.ink3,
                )
            }
            Spacer(modifier = Modifier.weight(1f))
            Text(
                text = "Inspect trace",
                style = MaterialTheme.typography.labelSmall.copy(fontWeight = FontWeight.Medium),
                color = c.ink2,
            )
            Icon(AuraIcons.ChevronRight, contentDescription = null, tint = c.ink3, modifier = Modifier.size(14.dp))
        }

        if (worker.worktreeBranch.isNotBlank()) {
            Row(
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                Icon(AuraIcons.GitBranch, contentDescription = null, tint = c.ink3, modifier = Modifier.size(13.dp))
                Text(
                    text = sanitizeUntrustedDisplay(worker.worktreeBranch, 128),
                    style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono),
                    color = c.ink2,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
        }

        if (worker.errorCode.isNotBlank() || worker.errorMessage.isNotBlank()) {
            Text(
                text = sanitizeUntrustedDisplay(
                    listOf(worker.errorCode, worker.failedTool, worker.errorMessage)
                        .filter { it.isNotBlank() }
                        .joinToString(" · "),
                    240,
                ),
                style = MaterialTheme.typography.bodySmall.copy(fontFamily = mono),
                color = c.danger,
                maxLines = 2,
                overflow = TextOverflow.Ellipsis,
            )
        }

        if (!offline && workerRunning && worker.name.isNotBlank()) {
            if (confirmingCancel) {
                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(AuraRadius.Sm))
                        .background(c.dangerBg)
                        .border(1.dp, c.danger.copy(alpha = 0.4f), RoundedCornerShape(AuraRadius.Sm))
                        .padding(8.dp),
                    verticalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                    Text(
                        text = "Cancel worker ${sanitizeUntrustedDisplay(worker.name, 48)}?",
                        style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                        color = c.danger,
                    )
                    Row(
                        modifier = Modifier.fillMaxWidth(),
                        horizontalArrangement = Arrangement.spacedBy(8.dp),
                    ) {
                        AuraActionButton(
                            label = "Keep",
                            compact = true,
                            fullWidth = true,
                            onClick = onDismissCancel,
                            modifier = Modifier.weight(1f),
                        )
                        AuraActionButton(
                            label = "Confirm Cancel",
                            variant = AuraButtonVariant.Destructive,
                            compact = true,
                            fullWidth = true,
                            enabled = !busyAction,
                            onClick = onConfirmCancel,
                            modifier = Modifier.weight(1f),
                        )
                    }
                }
            } else {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    AuraActionButton(
                        label = "Steer",
                        variant = AuraButtonVariant.Secondary,
                        dense = true,
                        fullWidth = true,
                        enabled = !busyAction,
                        onClick = onSteer,
                        modifier = Modifier.weight(1f),
                    )
                    AuraActionButton(
                        label = "Cancel",
                        variant = AuraButtonVariant.Destructive,
                        dense = true,
                        fullWidth = true,
                        enabled = !busyAction,
                        onClick = onRequestCancel,
                        modifier = Modifier.weight(1f),
                    )
                }
            }
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun RunDetailBoardTab(
    run: ActivityRunItem,
    detail: RunDetailSheetState,
    offline: Boolean,
    running: Boolean,
    onSelectTarget: (String) -> Unit,
    onSteer: (String, String, String) -> Unit,
) {
    val c = LocalAuraColors.current
    var steerText by remember(run.id) { mutableStateOf("") }
    var lastClearedSeq by remember(run.id) { mutableLongStateOf(detail.steerSuccessSeq) }

    LaunchedEffect(detail.steerSuccessSeq) {
        if (detail.steerSuccessSeq > lastClearedSeq) {
            steerText = ""
            lastClearedSeq = detail.steerSuccessSeq
        }
    }

    Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
        if (detail.boardMessages.isEmpty()) {
            Text(
                text = "No board messages yet.",
                style = MaterialTheme.typography.bodySmall,
                color = c.ink3,
            )
        } else {
            Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                detail.boardMessages.forEach { msg ->
                    BoardMessageCard(msg = msg)
                }
            }
        }

        if (!offline && running) {
            if (run.workers.isNotEmpty()) {
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .horizontalScroll(rememberScrollState()),
                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    AuraPillChip(
                        label = "All / Coordinator",
                        compact = true,
                        selected = detail.selectedSteerTarget.isBlank(),
                        onClick = { onSelectTarget("") },
                    )
                    run.workers.filter { it.name.isNotBlank() }.forEach { worker ->
                        AuraPillChip(
                            label = sanitizeUntrustedDisplay(worker.name, 32),
                            compact = true,
                            selected = detail.selectedSteerTarget == worker.name,
                            onClick = { onSelectTarget(worker.name) },
                        )
                    }
                }
            }

            Row(
                modifier = Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                val placeholder = if (detail.selectedSteerTarget.isNotBlank()) {
                    "Steer ${sanitizeUntrustedDisplay(detail.selectedSteerTarget, 24)}…"
                } else {
                    "Steer command run…"
                }
                AuraTextField(
                    value = steerText,
                    onValueChange = { steerText = it },
                    placeholder = placeholder,
                    modifier = Modifier.weight(1f),
                )
                AuraActionButton(
                    label = "Steer",
                    variant = AuraButtonVariant.Primary,
                    compact = true,
                    enabled = !detail.busyAction && steerText.isNotBlank(),
                    onClick = {
                        onSteer(run.id, steerText, detail.selectedSteerTarget)
                    },
                )
            }
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun BoardMessageCard(msg: CommandBoardMessage) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Md))
            .background(if (msg.tainted) c.surface2 else c.surface)
            .border(
                1.dp,
                if (msg.tainted) c.warn.copy(alpha = 0.45f) else c.hairline,
                RoundedCornerShape(AuraRadius.Md),
            )
            .padding(10.dp),
        verticalArrangement = Arrangement.spacedBy(5.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            Text(
                text = sanitizeUntrustedDisplay(msg.senderName.ifBlank { msg.senderRole }, 48),
                style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                color = c.ink,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            if (msg.senderRole.isNotBlank()) {
                MetadataTag(text = sanitizeUntrustedDisplay(msg.senderRole, 24))
            }
            if (msg.tainted) {
                MetadataTag(text = "Tainted", warn = true)
            }
            Spacer(modifier = Modifier.weight(1f))
            Text(
                text = "#${msg.seq}",
                style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono),
                color = c.ink3,
            )
        }
        if (msg.mentions.isNotEmpty()) {
            FlowRow(
                horizontalArrangement = Arrangement.spacedBy(4.dp),
                verticalArrangement = Arrangement.spacedBy(4.dp),
            ) {
                msg.mentions.forEach { mention ->
                    MetadataTag(text = "@${sanitizeUntrustedDisplay(mention, 32)}", mono = true)
                }
            }
        }
        Text(
            text = sanitizeUntrustedDisplay(msg.body, 1024),
            style = MaterialTheme.typography.bodySmall,
            color = c.ink2,
        )
        if (msg.createdAt.isNotBlank()) {
            Text(
                text = sanitizeUntrustedDisplay(msg.createdAt, 32),
                style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono),
                color = c.ink3,
            )
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun RunDetailOutputTab(
    run: ActivityRunItem,
    detail: RunDetailSheetState,
    offline: Boolean,
    harvestable: Boolean,
    onSelectStrategy: (String) -> Unit,
) {
    val c = LocalAuraColors.current

    Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
        if (run.worktreeSummary == null) {
            Text(
                text = sanitizeUntrustedDisplay(run.taskSummary.ifBlank { "No isolated worktree attached to this run." }, 600),
                style = MaterialTheme.typography.bodySmall,
                color = c.ink2,
            )
            return
        }

        if (detail.diffLoading) {
            IndeterminateProgressBar(
                trackColor = c.surface2,
                fillColor = c.primaryBg,
                modifier = Modifier.fillMaxWidth().height(2.dp),
            )
        }
        detail.diffError?.let { err ->
            Text(
                text = sanitizeUntrustedDisplay(err, 240),
                style = MaterialTheme.typography.bodySmall,
                color = c.danger,
            )
        }
        detail.diff?.let { diff ->
            WorktreeDiffCard(diff = diff)
        }

        if (harvestable && !offline) {
            Text(
                text = "Harvest Strategy",
                style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                color = c.ink2,
            )
            FlowRow(
                horizontalArrangement = Arrangement.spacedBy(6.dp),
                verticalArrangement = Arrangement.spacedBy(2.dp),
            ) {
                HarvestStrategies.forEach { (value, label) ->
                    AuraPillChip(
                        label = label,
                        selected = detail.selectedHarvestStrategy == value,
                        onClick = { onSelectStrategy(value) },
                    )
                }
            }
        }
    }
}

@Composable
private fun WorktreeDiffCard(diff: ChildDiffOutput) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    val patchLines = remember(diff.patch) {
        if (diff.patch.isBlank()) emptyList() else diff.patch.lines()
    }
    val clientTruncated = patchLines.size > MAX_RENDERED_DIFF_LINES
    val isTruncated = diff.truncated || clientTruncated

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
            text = "${sanitizeUntrustedDisplay(diff.branch, 128)} · +${diff.commitsAhead} commits · ${diff.changedFiles.size} files",
            style = MaterialTheme.typography.labelMedium.copy(fontFamily = mono, fontWeight = FontWeight.SemiBold),
            color = c.ink,
        )

        if (isTruncated) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(AuraRadius.Sm))
                    .background(c.warnBg)
                    .border(1.dp, c.warn.copy(alpha = 0.45f), RoundedCornerShape(AuraRadius.Sm))
                    .padding(horizontal = 10.dp, vertical = 8.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                Icon(AuraIcons.AlertTriangle, contentDescription = null, tint = c.warn, modifier = Modifier.size(14.dp))
                Text(
                    text = if (clientTruncated && !diff.truncated) {
                        "Diff truncated at $MAX_RENDERED_DIFF_LINES lines (${patchLines.size} total). Review full diff before merging."
                    } else {
                        "Diff output was truncated by size limit. Review full changes before merging."
                    },
                    style = MaterialTheme.typography.labelSmall,
                    color = c.warn,
                )
            }
        }

        if (diff.changedFiles.isNotEmpty()) {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(AuraRadius.Sm))
                    .background(c.bg)
                    .padding(8.dp),
                verticalArrangement = Arrangement.spacedBy(4.dp),
            ) {
                Text(
                    text = "Changed Files (${diff.changedFiles.size})",
                    style = MaterialTheme.typography.labelSmall.copy(fontWeight = FontWeight.SemiBold),
                    color = c.ink3,
                )
                diff.changedFiles.forEach { filePath ->
                    Text(
                        text = sanitizeUntrustedDisplay(filePath, 240),
                        style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono),
                        color = c.ink,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                }
            }
        }

        if (diff.diffStat.isNotBlank()) {
            Text(
                text = sanitizeUntrustedDisplay(diff.diffStat, 1024),
                style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono),
                color = c.ink2,
            )
        }

        if (patchLines.isNotEmpty()) {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(AuraRadius.Sm))
                    .background(c.bg)
                    .horizontalScroll(rememberScrollState())
                    .padding(10.dp),
            ) {
                patchLines.take(MAX_RENDERED_DIFF_LINES).forEach { line ->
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

@Composable
private fun RunDetailStickyFooter(
    run: ActivityRunItem,
    running: Boolean,
    harvestable: Boolean,
    busy: Boolean,
    selectedStrategy: String,
    showCancelConfirm: Boolean,
    onToggleCancelConfirm: (Boolean) -> Unit,
    onConfirmCancel: () -> Unit,
    onRequestDiscard: () -> Unit,
    onRequestMerge: () -> Unit,
) {
    val c = LocalAuraColors.current

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .background(c.bg),
    ) {
        HorizontalDivider(color = c.hairline)
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 18.dp, vertical = 10.dp),
            verticalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            if (showCancelConfirm) {
                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(AuraRadius.Md))
                        .background(c.dangerBg)
                        .border(1.dp, c.danger.copy(alpha = 0.5f), RoundedCornerShape(AuraRadius.Md))
                        .padding(10.dp),
                    verticalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    Text(
                        text = "Cancel ${sanitizeUntrustedDisplay(run.displayName, 64)}?",
                        style = MaterialTheme.typography.labelLarge.copy(fontWeight = FontWeight.SemiBold),
                        color = c.danger,
                    )
                    Text(
                        text = "This stops active work for this run immediately.",
                        style = MaterialTheme.typography.bodySmall,
                        color = c.ink,
                    )
                    Row(
                        modifier = Modifier.fillMaxWidth(),
                        horizontalArrangement = Arrangement.spacedBy(8.dp),
                    ) {
                        AuraActionButton(
                            label = "Keep Running",
                            variant = AuraButtonVariant.Secondary,
                            compact = true,
                            fullWidth = true,
                            onClick = { onToggleCancelConfirm(false) },
                            modifier = Modifier.weight(1f),
                        )
                        AuraActionButton(
                            label = "Confirm Cancel",
                            variant = AuraButtonVariant.Destructive,
                            compact = true,
                            fullWidth = true,
                            enabled = !busy,
                            onClick = onConfirmCancel,
                            modifier = Modifier.weight(1f),
                        )
                    }
                }
            } else {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.spacedBy(10.dp),
                ) {
                    if (running) {
                        AuraActionButton(
                            label = "Cancel Run",
                            variant = AuraButtonVariant.Destructive,
                            fullWidth = true,
                            enabled = !busy,
                            onClick = { onToggleCancelConfirm(true) },
                            modifier = Modifier.weight(1f),
                        )
                    }
                    if (harvestable) {
                        AuraActionButton(
                            label = "Discard",
                            variant = AuraButtonVariant.Destructive,
                            fullWidth = true,
                            enabled = !busy,
                            onClick = onRequestDiscard,
                            modifier = Modifier.weight(1f),
                        )
                        AuraActionButton(
                            label = "Merge ($selectedStrategy)",
                            variant = AuraButtonVariant.Primary,
                            fullWidth = true,
                            enabled = !busy,
                            onClick = onRequestMerge,
                            modifier = Modifier.weight(1f),
                        )
                    }
                }
            }
        }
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
