package dev.aura.mobile.ui.screens

import androidx.compose.animation.core.LinearEasing
import androidx.compose.animation.core.RepeatMode
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.animation.core.tween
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
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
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
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.aura.mobile.protocol.ActivityRunItem
import dev.aura.mobile.protocol.CommandWorkerSummary
import dev.aura.mobile.protocol.StaffClarificationItem
import dev.aura.mobile.protocol.sanitizeUntrustedDisplay
import dev.aura.mobile.ui.components.AuraActionButton
import dev.aura.mobile.ui.components.AuraButtonVariant
import dev.aura.mobile.ui.components.AuraIconAction
import dev.aura.mobile.ui.components.AuraPillChip
import dev.aura.mobile.ui.components.AuraSegmentOption
import dev.aura.mobile.ui.components.AuraSegmentedControl
import dev.aura.mobile.ui.components.AuraTextField
import dev.aura.mobile.ui.components.AuraTopBar
import dev.aura.mobile.ui.components.IndeterminateProgressBar
import dev.aura.mobile.ui.components.rememberReducedMotionEnabled
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.ActivityFilterKind
import dev.aura.mobile.ui.state.ActivityScopeFilter
import dev.aura.mobile.ui.state.AuraUiState
import dev.aura.mobile.ui.state.LiveAgentsDisplayModel
import dev.aura.mobile.ui.state.RunDetailTab
import dev.aura.mobile.ui.state.buildLiveAgentsDisplayModel
import dev.aura.mobile.ui.state.formatCostMicros
import dev.aura.mobile.ui.state.isFailureActivityState
import dev.aura.mobile.ui.state.isTerminalActivityState
import dev.aura.mobile.ui.state.syntheticClarificationRun
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.AuraTouchTarget
import dev.aura.mobile.ui.theme.LocalAuraColors
import dev.aura.mobile.ui.theme.LocalAuraMonoFont

@Immutable
data class LiveAgentsCallbacks(
    val onBack: () -> Unit,
    val onRefresh: () -> Unit,
    val onSelectFilterKind: (ActivityFilterKind) -> Unit,
    val onSelectScopeFilter: (ActivityScopeFilter) -> Unit,
    val onToggleShowTerminal: (Boolean) -> Unit,
    val onOpenRunDetail: (ActivityRunItem, RunDetailTab) -> Unit,
    val onOpenWorkerDetail: (ActivityRunItem, CommandWorkerSummary) -> Unit,
    val onAnswerStaffClarification: (String, String, () -> Unit) -> Unit,
    val onOpenSession: (String) -> Unit,
)

@Composable
fun LiveAgentsScreen(
    state: AuraUiState,
    callbacks: LiveAgentsCallbacks,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    val activity = state.activity
    val reducedMotion = rememberReducedMotionEnabled()

    val displayModel = remember(activity, state.activeSessionId) {
        buildLiveAgentsDisplayModel(activity, state.activeSessionId)
    }

    Column(
        modifier = Modifier
            .fillMaxSize()
            .background(c.bg)
            .windowInsetsPadding(WindowInsets.navigationBars),
    ) {
        AuraTopBar(
            title = "Live Agents",
            onNavigateBack = callbacks.onBack,
            actions = {
                AuraIconAction(
                    icon = AuraIcons.Retry,
                    contentDescription = "Refresh live agents",
                    onClick = callbacks.onRefresh,
                    tint = c.ink2,
                )
            },
        )

        if (activity.loading && !displayModel.showSkeleton) {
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

        Box(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 16.dp, vertical = 4.dp),
        ) {
            AuraSegmentedControl(
                options = ActivityScopeFilter.entries.map { AuraSegmentOption(it, it.label) },
                selected = activity.scopeFilter,
                onSelect = callbacks.onSelectScopeFilter,
                compact = true,
            )
        }

        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 16.dp, vertical = 2.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            Row(
                modifier = Modifier
                    .weight(1f)
                    .horizontalScroll(rememberScrollState()),
                horizontalArrangement = Arrangement.spacedBy(6.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                ActivityFilterKind.entries.forEach { kind ->
                    AuraPillChip(
                        label = kind.label,
                        selected = activity.filterKind == kind,
                        onClick = { callbacks.onSelectFilterKind(kind) },
                    )
                }
            }
            Box(
                modifier = Modifier
                    .width(1.dp)
                    .height(20.dp)
                    .background(c.hairlineStrong),
            )
            AuraPillChip(
                label = if (activity.showTerminal) "All Runs" else "Active Only",
                selected = !activity.showTerminal,
                compact = true,
                onClick = { callbacks.onToggleShowTerminal(!activity.showTerminal) },
            )
        }

        LazyColumn(
            modifier = Modifier.weight(1f).fillMaxWidth(),
            contentPadding = PaddingValues(horizontal = 16.dp, vertical = 8.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            if (displayModel.showErrorBanner && !displayModel.errorMessage.isNullOrBlank()) {
                item(key = "activity-error-banner") {
                    LiveAgentsErrorBanner(
                        message = displayModel.errorMessage,
                        onRetry = callbacks.onRefresh,
                    )
                }
            }

            if (displayModel.showSkeleton) {
                item(key = "loading-skeleton") {
                    LiveAgentsLoadingSkeleton(reducedMotion = reducedMotion)
                }
            }

            if (activity.filterKind == ActivityFilterKind.ALL && displayModel.hasAttentionItems) {
                item(key = "needs-attention-strip") {
                    NeedsAttentionSection(
                        model = displayModel,
                        runs = activity.runs,
                        offline = activity.showingCachedOffline,
                        onOpenRunDetail = callbacks.onOpenRunDetail,
                        onAnswerStaffClarification = callbacks.onAnswerStaffClarification,
                    )
                }
            }

            if (displayModel.showEmptyState) {
                item(key = "empty-runs") {
                    LiveAgentsEmptyCard()
                }
            } else {
                items(
                    items = displayModel.topLevelRuns,
                    key = { it.stableKey },
                ) { run ->
                    ActivityRunCard(
                        run = run,
                        nestedWorkerRuns = displayModel.workersByCenterId[run.id].orEmpty(),
                        monoFont = mono,
                        onOpen = { callbacks.onOpenRunDetail(run, RunDetailTab.TIMELINE) },
                        onInspectDiff = { callbacks.onOpenRunDetail(run, RunDetailTab.OUTPUT) },
                        onOpenWorkerSummary = { worker -> callbacks.onOpenWorkerDetail(run, worker) },
                        onOpenWorkerRun = { workerRun -> callbacks.onOpenRunDetail(workerRun, RunDetailTab.TIMELINE) },
                        onOpenParentSession = if (run.parentSessionId.isNotBlank()) {
                            { callbacks.onOpenSession(run.parentSessionId) }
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
private fun LiveAgentsErrorBanner(
    message: String,
    onRetry: () -> Unit,
) {
    val c = LocalAuraColors.current
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Lg))
            .background(c.dangerBg)
            .border(1.dp, c.danger.copy(alpha = 0.5f), RoundedCornerShape(AuraRadius.Lg))
            .padding(14.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Row(
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            Icon(AuraIcons.AlertTriangle, contentDescription = null, tint = c.danger, modifier = Modifier.size(16.dp))
            Text(
                text = "Could not load live agents",
                style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold),
                color = c.danger,
            )
        }
        Text(
            text = sanitizeUntrustedDisplay(message, 280),
            style = MaterialTheme.typography.bodySmall,
            color = c.ink,
        )
        AuraActionButton(
            label = "Retry",
            variant = AuraButtonVariant.Primary,
            compact = true,
            onClick = onRetry,
        )
    }
}

@Composable
private fun LiveAgentsLoadingSkeleton(reducedMotion: Boolean) {
    val c = LocalAuraColors.current
    val pulseAlpha = if (reducedMotion) {
        0.55f
    } else {
        val transition = rememberInfiniteTransition(label = "live-agents-skeleton")
        val a by transition.animateFloat(
            initialValue = 0.35f,
            targetValue = 0.75f,
            animationSpec = infiniteRepeatable(
                animation = tween(durationMillis = 1_100, easing = LinearEasing),
                repeatMode = RepeatMode.Reverse,
            ),
            label = "live-agents-skeleton-alpha",
        )
        a
    }

    Column(verticalArrangement = Arrangement.spacedBy(12.dp)) {
        repeat(3) {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(AuraRadius.Lg))
                    .background(c.surface)
                    .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Lg))
                    .padding(14.dp)
                    .alpha(pulseAlpha),
                verticalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Box(
                        modifier = Modifier
                            .width(74.dp)
                            .height(18.dp)
                            .clip(RoundedCornerShape(AuraRadius.Sm))
                            .background(c.surface2),
                    )
                    Box(
                        modifier = Modifier
                            .weight(1f)
                            .height(18.dp)
                            .clip(RoundedCornerShape(AuraRadius.Sm))
                            .background(c.surface2),
                    )
                    Box(
                        modifier = Modifier
                            .width(56.dp)
                            .height(18.dp)
                            .clip(CircleShape)
                            .background(c.surface2),
                    )
                }
                Box(
                    modifier = Modifier
                        .fillMaxWidth(0.78f)
                        .height(14.dp)
                        .clip(RoundedCornerShape(AuraRadius.Sm))
                        .background(c.surface2),
                )
                Box(
                    modifier = Modifier
                        .fillMaxWidth(0.45f)
                        .height(12.dp)
                        .clip(RoundedCornerShape(AuraRadius.Sm))
                        .background(c.surface2),
                )
            }
        }
    }
}

@Composable
private fun LiveAgentsEmptyCard() {
    val c = LocalAuraColors.current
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

@Composable
private fun NeedsAttentionSection(
    model: LiveAgentsDisplayModel,
    runs: List<ActivityRunItem>,
    offline: Boolean,
    onOpenRunDetail: (ActivityRunItem, RunDetailTab) -> Unit,
    onAnswerStaffClarification: (String, String, () -> Unit) -> Unit,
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

        model.pendingClarifications.forEach { cl ->
            InlineClarificationAttentionCard(
                clarification = cl,
                runs = runs,
                offline = offline,
                onOpenRunDetail = onOpenRunDetail,
                onAnswerStaffClarification = onAnswerStaffClarification,
            )
        }

        model.awaitingApprovalRuns.forEach { run ->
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
                Icon(AuraIcons.Shield, contentDescription = null, tint = c.warn, modifier = Modifier.size(16.dp))
                Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                    Text(
                        text = "${sanitizeUntrustedDisplay(run.displayName, 64)} · Approval waiting",
                        style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                        color = c.warn,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                    val summary = run.pendingAction?.summary?.ifBlank { run.focus } ?: run.focus
                    if (summary.isNotBlank()) {
                        Text(
                            text = sanitizeUntrustedDisplay(summary, 160),
                            style = MaterialTheme.typography.bodySmall,
                            color = c.ink,
                            maxLines = 2,
                            overflow = TextOverflow.Ellipsis,
                        )
                    }
                }
                AuraActionButton(
                    label = "Review",
                    variant = AuraButtonVariant.Primary,
                    dense = true,
                    onClick = { onOpenRunDetail(run, RunDetailTab.TIMELINE) },
                )
            }
        }

        model.failedRuns.forEach { run ->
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
                        text = "${sanitizeUntrustedDisplay(run.displayName, 64)} · ${run.errorCode.ifBlank { run.state }}",
                        style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                        color = c.danger,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                    if (run.errorMessage.isNotBlank()) {
                        Text(
                            text = sanitizeUntrustedDisplay(run.errorMessage, 200),
                            style = MaterialTheme.typography.bodySmall,
                            color = c.ink,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                        )
                    }
                }
                AuraActionButton(
                    label = "Inspect",
                    variant = AuraButtonVariant.Destructive,
                    dense = true,
                    onClick = { onOpenRunDetail(run, RunDetailTab.TIMELINE) },
                )
            }
        }

        model.harvestableRuns.forEach { run ->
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
                        text = sanitizeUntrustedDisplay(wt.branch, 128),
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
                AuraActionButton(
                    label = "Review Diff",
                    variant = AuraButtonVariant.Primary,
                    dense = true,
                    onClick = { onOpenRunDetail(run, RunDetailTab.OUTPUT) },
                )
            }
        }
    }
}

@Composable
private fun InlineClarificationAttentionCard(
    clarification: StaffClarificationItem,
    runs: List<ActivityRunItem>,
    offline: Boolean,
    onOpenRunDetail: (ActivityRunItem, RunDetailTab) -> Unit,
    onAnswerStaffClarification: (String, String, () -> Unit) -> Unit,
) {
    val c = LocalAuraColors.current
    var answerText by remember(clarification.tokenId) { mutableStateOf("") }
    val linkedRun = remember(runs, clarification) {
        runs.firstOrNull {
            (clarification.childId.isNotBlank() && it.id == clarification.childId) ||
                (clarification.childId.isBlank() && clarification.tokenId.isNotBlank() && it.id == clarification.tokenId)
        } ?: syntheticClarificationRun(clarification)
    }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Md))
            .background(c.warnBg)
            .border(1.dp, c.warn.copy(alpha = 0.45f), RoundedCornerShape(AuraRadius.Md))
            .padding(12.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            Text(
                text = "Specialist Question · ${sanitizeUntrustedDisplay(clarification.specialistName.ifBlank { clarification.specialistId }, 64)}",
                style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                color = c.warn,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.weight(1f),
            )
            AuraActionButton(
                label = "Details",
                variant = AuraButtonVariant.Subtle,
                dense = true,
                onClick = { onOpenRunDetail(linkedRun, RunDetailTab.TIMELINE) },
            )
        }
        if (clarification.contextSummary.isNotBlank()) {
            Text(
                text = sanitizeUntrustedDisplay(clarification.contextSummary, 280),
                style = MaterialTheme.typography.bodySmall,
                color = c.ink2,
                maxLines = 3,
                overflow = TextOverflow.Ellipsis,
            )
        }
        Text(
            text = sanitizeUntrustedDisplay(clarification.question, 360),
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
                placeholder = "Reply inline…",
                modifier = Modifier.weight(1f),
            )
            AuraActionButton(
                label = "Send Answer",
                variant = AuraButtonVariant.Primary,
                compact = true,
                enabled = !offline && answerText.isNotBlank(),
                onClick = {
                    val draft = answerText
                    onAnswerStaffClarification(clarification.tokenId, draft) { answerText = "" }
                },
            )
        }
    }
}

internal fun resolveRunCardSubtitle(run: ActivityRunItem): String {
    val running = !isTerminalActivityState(run.state)
    if (run.kind.equals("center", ignoreCase = true)) {
        return when {
            run.focus.isNotBlank() -> sanitizeUntrustedDisplay(run.focus, 200)
            run.taskSummary.isNotBlank() -> sanitizeUntrustedDisplay(run.taskSummary, 200)
            run.focusTool.isNotBlank() -> "Active: ${sanitizeUntrustedDisplay(run.focusTool, 128)}"
            else -> ""
        }
    }
    return when {
        running && run.focusTool.isNotBlank() -> "Active: ${sanitizeUntrustedDisplay(run.focusTool, 128)}"
        run.focus.isNotBlank() -> sanitizeUntrustedDisplay(run.focus, 200)
        run.taskSummary.isNotBlank() -> sanitizeUntrustedDisplay(run.taskSummary, 200)
        else -> ""
    }
}

@Composable
private fun ActivityRunCard(
    run: ActivityRunItem,
    nestedWorkerRuns: List<ActivityRunItem>,
    monoFont: androidx.compose.ui.text.font.FontFamily,
    onOpen: () -> Unit,
    onInspectDiff: () -> Unit,
    onOpenWorkerSummary: (CommandWorkerSummary) -> Unit,
    onOpenWorkerRun: (ActivityRunItem) -> Unit,
    onOpenParentSession: (() -> Unit)?,
) {
    val c = LocalAuraColors.current
    val failed = isFailureActivityState(run.state)
    val costLabel = remember(run.costMicros) { formatCostMicros(run.costMicros) }
    val subtitle = remember(run) { resolveRunCardSubtitle(run) }
    val kindLabel = when (run.kind.lowercase()) {
        "center" -> "Command Run"
        "staff" -> "Staff"
        "worker" -> "Worker"
        else -> "Sub-agent"
    }

    val summaryWorkerIds = remember(run.workers) {
        run.workers.mapNotNull { it.childId.takeIf(String::isNotBlank) }.toSet()
    }
    val extraNestedWorkers = remember(nestedWorkerRuns, summaryWorkerIds) {
        nestedWorkerRuns.filter { it.id !in summaryWorkerIds }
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
                text = sanitizeUntrustedDisplay(run.displayName, 120),
                style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold),
                color = c.ink,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.weight(1f),
            )
            RunStateChip(state = run.state)
        }

        if (subtitle.isNotBlank()) {
            Text(
                text = subtitle,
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
                AuraActionButton(
                    label = "Open Chat",
                    variant = AuraButtonVariant.Subtle,
                    dense = true,
                    onClick = onOpenParentSession,
                )
            }
        }

        RunCardProgressBars(run = run)

        if (run.workers.isNotEmpty() || extraNestedWorkers.isNotEmpty()) {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(start = 6.dp),
                verticalArrangement = Arrangement.spacedBy(2.dp),
            ) {
                run.workers.forEach { worker ->
                    WorkerLineageRow(
                        name = worker.name.ifBlank { worker.agentId },
                        sub = when {
                            worker.errorCode.isNotBlank() -> "${worker.errorCode}${if (worker.failedTool.isNotBlank()) " · ${worker.failedTool}" else ""}"
                            worker.worktreeBranch.isNotBlank() -> worker.worktreeBranch
                            else -> worker.role
                        },
                        isError = worker.errorCode.isNotBlank(),
                        state = worker.state,
                        monoFont = monoFont,
                        onClick = { onOpenWorkerSummary(worker) },
                    )
                }
                extraNestedWorkers.forEach { workerRun ->
                    WorkerLineageRow(
                        name = workerRun.displayName,
                        sub = when {
                            workerRun.errorCode.isNotBlank() -> workerRun.errorCode
                            workerRun.focusTool.isNotBlank() -> workerRun.focusTool
                            else -> workerRun.taskSummary.ifBlank { "worker" }
                        },
                        isError = workerRun.errorCode.isNotBlank(),
                        state = workerRun.state,
                        monoFont = monoFont,
                        onClick = { onOpenWorkerRun(workerRun) },
                    )
                }
            }
        }

        run.verification?.let { verdict ->
            val verdictColor = when (verdict.status.lowercase()) {
                "approved", "passed" -> c.ok
                "failed", "rejected" -> c.danger
                "changes_requested", "needs_revision", "exhausted" -> c.warn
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
                    text = verdict.status.replace('_', ' ').uppercase() + if (p0Count > 0) " · $p0Count P0" else "",
                    style = MaterialTheme.typography.labelSmall.copy(fontFamily = monoFont, fontWeight = FontWeight.SemiBold),
                    color = verdictColor,
                )
            }
        }

        if (failed) {
            RunCardFailureSummary(run = run, monoFont = monoFont)
        }

        run.worktreeSummary?.takeIf { it.branch.isNotBlank() }?.let { wt ->
            Box(
                modifier = Modifier
                    .fillMaxWidth()
                    .defaultMinSize(minHeight = AuraTouchTarget)
                    .clickable(role = Role.Button, onClick = onInspectDiff),
                contentAlignment = Alignment.Center,
            ) {
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .height(34.dp)
                        .clip(RoundedCornerShape(AuraRadius.Sm))
                        .background(c.surface2)
                        .padding(horizontal = 10.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                    Icon(AuraIcons.GitBranch, contentDescription = null, tint = c.ink2, modifier = Modifier.size(14.dp))
                    Text(
                        text = sanitizeUntrustedDisplay(wt.branch, 128),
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
}

@Composable
private fun RunCardProgressBars(run: ActivityRunItem) {
    val c = LocalAuraColors.current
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
        val done = run.steps.count {
            it.status.equals("done", ignoreCase = true) || it.status.equals("completed", ignoreCase = true)
        }
        val inProgress = run.steps.count {
            it.status.equals("in_progress", ignoreCase = true) || it.status.equals("running", ignoreCase = true)
        }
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
}

@Composable
private fun RunCardFailureSummary(
    run: ActivityRunItem,
    monoFont: androidx.compose.ui.text.font.FontFamily,
) {
    val c = LocalAuraColors.current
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
                    text = "· ${sanitizeUntrustedDisplay(run.failedTool, 64)}",
                    style = MaterialTheme.typography.labelSmall.copy(fontFamily = monoFont),
                    color = c.ink2,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
        }
        if (run.errorMessage.isNotBlank()) {
            Text(
                text = sanitizeUntrustedDisplay(run.errorMessage, 240),
                style = MaterialTheme.typography.bodySmall,
                color = c.ink,
                maxLines = 2,
                overflow = TextOverflow.Ellipsis,
            )
        }
    }
}

@Composable
private fun WorkerLineageRow(
    name: String,
    sub: String,
    isError: Boolean,
    state: String,
    monoFont: androidx.compose.ui.text.font.FontFamily,
    onClick: () -> Unit,
) {
    val c = LocalAuraColors.current
    Box(
        modifier = Modifier
            .fillMaxWidth()
            .defaultMinSize(minHeight = AuraTouchTarget)
            .clickable(role = Role.Button, onClick = onClick),
        contentAlignment = Alignment.Center,
    ) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(vertical = 4.dp),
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
                    text = sanitizeUntrustedDisplay(name, 64),
                    style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.Medium),
                    color = c.ink,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
                Text(
                    text = sanitizeUntrustedDisplay(sub, 96),
                    style = MaterialTheme.typography.labelSmall.copy(fontFamily = monoFont),
                    color = if (isError) c.danger else c.ink3,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
            RunStateChip(state = state)
        }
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
            style = MaterialTheme.typography.labelSmall.copy(fontWeight = FontWeight.Medium),
            color = fg,
            maxLines = 1,
        )
    }
}
