package dev.aura.mobile.ui.screens

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.core.RepeatMode
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.animation.core.tween
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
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
import androidx.compose.foundation.layout.ime
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.union
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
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
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.aura.mobile.protocol.CronJobItem
import dev.aura.mobile.protocol.CronRunItem
import dev.aura.mobile.protocol.GoalItem
import dev.aura.mobile.protocol.HandoffItem
import dev.aura.mobile.protocol.MemoryEntryItem
import dev.aura.mobile.protocol.ProfileFactItem
import dev.aura.mobile.protocol.WorkflowProposalItem
import dev.aura.mobile.protocol.WorkflowRunItem
import dev.aura.mobile.ui.components.AuraActionButton
import dev.aura.mobile.ui.components.AuraButtonVariant
import dev.aura.mobile.ui.components.AuraIconAction
import dev.aura.mobile.ui.components.AuraTabItem
import dev.aura.mobile.ui.components.AuraTabStrip
import dev.aura.mobile.ui.components.AuraTextField
import dev.aura.mobile.ui.components.AuraTopBar
import dev.aura.mobile.ui.components.IndeterminateProgressBar
import dev.aura.mobile.ui.components.rememberReducedMotionEnabled
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.MemorySovereignSubTab
import dev.aura.mobile.ui.state.OperationsHubState
import dev.aura.mobile.ui.state.OperationsHubTab
import dev.aura.mobile.ui.state.PlaybookStatusFilter
import dev.aura.mobile.ui.state.WorkflowProposalAction
import dev.aura.mobile.ui.state.workflowProposalActionsFor
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.LocalAuraColors
import dev.aura.mobile.ui.theme.LocalAuraMonoFont

@Immutable
data class OperationsHubCallbacks(
    val onBack: () -> Unit,
    val onSelectTab: (OperationsHubTab) -> Unit,
    val onRefresh: () -> Unit,
    val onReplyHandoff: (String, String, () -> Unit) -> Unit,
    val onReleaseHandoff: (String) -> Unit,
    val onInspectWorkflowRun: (String) -> Unit,
    val onApproveWorkflowRun: (String, String) -> Unit,
    val onCancelWorkflowRun: (String) -> Unit,
    val onShowWorkflowProposal: (String) -> Unit,
    val onApproveWorkflowProposal: (String) -> Unit,
    val onRejectWorkflowProposal: (String) -> Unit,
    val onLoadCronRuns: (String) -> Unit,
    val onToggleCronJobExpanded: (String) -> Unit = onLoadCronRuns,
    val onContinueCronRunInChat: (CronJobItem, CronRunItem) -> Unit = { _, _ -> },
    val onPauseCronJob: (String) -> Unit,
    val onResumeCronJob: (String) -> Unit,
    val onRunCronJobNow: (String) -> Unit,
    val onConfirmCronJob: (String) -> Unit,
    val onMemoryQueryChange: (String) -> Unit,
    val onSearchMemory: () -> Unit,
    val onForgetMemory: (String) -> Unit,
    val onAcceptProfileFact: (String) -> Unit,
    val onRejectProfileFact: (String) -> Unit,
    val onForgetProfileFact: (String) -> Unit,
    val onSelectMemorySubTab: (MemorySovereignSubTab) -> Unit = {},
    val onGraphQueryChange: (String) -> Unit = {},
    val onSearchMemoryGraph: () -> Unit = {},
    val onToggleConsolidateIgnoreIdle: (Boolean) -> Unit = {},
    val onConsolidateMemoryNow: () -> Unit = {},
    val onRebuildMemoryGraph: () -> Unit = {},
    val onSelectPlaybookFilter: (PlaybookStatusFilter) -> Unit = {},
    val onInspectPlaybook: (dev.aura.mobile.protocol.MemoryPlaybookItem) -> Unit = {},
    val onDismissPlaybook: () -> Unit = {},
    val onApprovePlaybook: (String) -> Unit = {},
    val onRetirePlaybook: (String) -> Unit = {},
    val onCryptographicForget: (targetKind: String, targetId: String) -> Unit = { _, _ -> },
    val onRebuildDerivedIndices: () -> Unit = {},
    val onPauseGoal: (String) -> Unit = {},
    val onResumeGoal: (String) -> Unit = {},
    val onCheckGoal: (String) -> Unit = {},
    val onContinueGoalInChat: (GoalItem) -> Unit = {},
    val onOpenActiveNodes: () -> Unit = {},
    val onOpenHealthEvolution: () -> Unit = {},
)

@Composable
fun OperationsHubScreen(
    state: OperationsHubState,
    callbacks: OperationsHubCallbacks,
) {
    val c = LocalAuraColors.current

    Column(
        modifier = Modifier
            .fillMaxSize()
            .background(c.bg)
            .windowInsetsPadding(WindowInsets.ime.union(WindowInsets.navigationBars)),
    ) {
        AuraTopBar(
            title = "Operations",
            onNavigateBack = callbacks.onBack,
            showBottomDivider = false,
            actions = {
                AuraIconAction(
                    icon = AuraIcons.Retry,
                    contentDescription = "Refresh",
                    onClick = callbacks.onRefresh,
                    tint = c.ink2,
                )
            },
        )

        AuraTabStrip(
            tabs = OperationsHubTab.entries.map { tab ->
                AuraTabItem(id = tab, label = tab.label, badgeCount = state.tabBadgeCount(tab))
            },
            selected = state.activeTab,
            onSelect = callbacks.onSelectTab,
        )

        HorizontalDivider(color = c.hairline)

        if (!state.error.isNullOrBlank()) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(horizontal = 16.dp, vertical = 10.dp)
                    .clip(RoundedCornerShape(AuraRadius.Md))
                    .background(c.dangerBg)
                    .border(1.dp, c.danger.copy(alpha = 0.4f), RoundedCornerShape(AuraRadius.Md))
                    .padding(12.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                Icon(AuraIcons.AlertTriangle, contentDescription = null, tint = c.danger, modifier = Modifier.size(16.dp))
                Text(text = state.error, style = MaterialTheme.typography.bodySmall, color = c.ink)
            }
        }

        val showFullSkeleton = state.loading && !state.hasContentForActiveTab()
        if (state.loading && !showFullSkeleton) {
            IndeterminateProgressBar(
                trackColor = c.surface2,
                fillColor = c.primaryBg,
                modifier = Modifier.fillMaxWidth().height(2.dp),
            )
        }

        if (showFullSkeleton) {
            HubLoadingSkeleton()
        } else {
            when (state.activeTab) {
                OperationsHubTab.HANDOFFS -> HandoffsTabContent(
                    handoffs = state.handoffs,
                    busyId = state.busyActionId,
                    onReply = callbacks.onReplyHandoff,
                    onRelease = callbacks.onReleaseHandoff,
                )
                OperationsHubTab.WORKFLOWS -> WorkflowsTabContent(
                    runs = state.workflowRuns,
                    proposals = state.workflowProposals,
                    busyId = state.busyActionId,
                    onInspectRun = callbacks.onInspectWorkflowRun,
                    onApproveRun = callbacks.onApproveWorkflowRun,
                    onCancelRun = callbacks.onCancelWorkflowRun,
                    onShowProposal = callbacks.onShowWorkflowProposal,
                    onApproveProposal = callbacks.onApproveWorkflowProposal,
                    onRejectProposal = callbacks.onRejectWorkflowProposal,
                )
                OperationsHubTab.SCHEDULES -> SchedulesTabContent(
                    jobs = state.cronJobs,
                    runsByJobId = state.cronRunsByJobId,
                    expandedJobIds = state.expandedCronJobIds,
                    loadingJobId = state.loadingCronRunsJobId,
                    pollingJobId = state.pollingCronJobId,
                    busyId = state.busyActionId,
                    onToggleExpand = callbacks.onToggleCronJobExpanded,
                    onContinueInChat = callbacks.onContinueCronRunInChat,
                    onPause = callbacks.onPauseCronJob,
                    onResume = callbacks.onResumeCronJob,
                    onRunNow = callbacks.onRunCronJobNow,
                    onConfirm = callbacks.onConfirmCronJob,
                )
                OperationsHubTab.GOALS -> GoalsTabContent(
                    goals = state.goals,
                    busyId = state.busyActionId,
                    onPause = callbacks.onPauseGoal,
                    onResume = callbacks.onResumeGoal,
                    onCheckNow = callbacks.onCheckGoal,
                    onContinueInChat = callbacks.onContinueGoalInChat,
                )
                OperationsHubTab.MEMORY_VAULT -> Column(modifier = Modifier.fillMaxSize()) {
                    MemorySovereignSubTabBar(
                        state = state.memorySovereign,
                        onSelectSubTab = callbacks.onSelectMemorySubTab,
                    )
                    when (state.memorySovereign.activeSubTab) {
                        MemorySovereignSubTab.SEARCH_PROFILE -> MemoryProfileTabContent(
                            query = state.memoryQuery,
                            searching = state.memorySearching,
                            memories = state.memoryEntries,
                            profileFacts = state.profileFacts,
                            busyId = state.busyActionId,
                            onQueryChange = callbacks.onMemoryQueryChange,
                            onSearch = callbacks.onSearchMemory,
                            onForgetMemory = callbacks.onForgetMemory,
                            onAcceptFact = callbacks.onAcceptProfileFact,
                            onRejectFact = callbacks.onRejectProfileFact,
                            onForgetFact = callbacks.onForgetProfileFact,
                        )
                        MemorySovereignSubTab.GRAPH -> MemoryGraphSubView(
                            state = state.memorySovereign,
                            onGraphQueryChange = callbacks.onGraphQueryChange,
                            onSearchGraph = callbacks.onSearchMemoryGraph,
                            onToggleIgnoreIdle = callbacks.onToggleConsolidateIgnoreIdle,
                            onConsolidateNow = callbacks.onConsolidateMemoryNow,
                            onRebuildGraph = callbacks.onRebuildMemoryGraph,
                            onCryptographicForget = callbacks.onCryptographicForget,
                        )
                        MemorySovereignSubTab.PLAYBOOKS -> MemoryPlaybooksSubView(
                            state = state.memorySovereign,
                            onSelectFilter = callbacks.onSelectPlaybookFilter,
                            onInspectPlaybook = callbacks.onInspectPlaybook,
                            onDismissPlaybook = callbacks.onDismissPlaybook,
                            onApprovePlaybook = callbacks.onApprovePlaybook,
                            onRetirePlaybook = callbacks.onRetirePlaybook,
                        )
                        MemorySovereignSubTab.MAINTENANCE -> MemoryVaultMaintenanceSubView(
                            state = state.memorySovereign,
                            onCryptographicForget = callbacks.onCryptographicForget,
                            onRebuildDerivedIndices = callbacks.onRebuildDerivedIndices,
                        )
                    }
                }
                OperationsHubTab.ACTIVE_NODES -> HubQuickDestinationCard(
                    title = "Active Nodes, Spatial Bus & Smart Home",
                    subtitle = "Inspect remote workstations, trigger Panic Halt, or manage ambient sensors and smart home controls.",
                    actionLabel = "Open Active Nodes",
                    onAction = callbacks.onOpenActiveNodes,
                )
                OperationsHubTab.HEALTH_EVOLUTION -> HubQuickDestinationCard(
                    title = "Station Health, Limitations & Evals",
                    subtitle = "Triage scrubbed client errors, review the Limitation Journal, and run capability evaluations.",
                    actionLabel = "Open Health & Evolution",
                    onAction = callbacks.onOpenHealthEvolution,
                )
            }
        }
    }
}

@Composable
private fun GoalsTabContent(
    goals: List<GoalItem>,
    busyId: String?,
    onPause: (String) -> Unit,
    onResume: (String) -> Unit,
    onCheckNow: (String) -> Unit,
    onContinueInChat: (GoalItem) -> Unit,
) {
    val c = LocalAuraColors.current
    if (goals.isEmpty()) {
        HubEmptyState(
            title = "No active goals",
            subtitle = "Tell Aura in Chat about a multi-step goal you want tracked over time.",
        )
        return
    }
    LazyColumn(
        modifier = Modifier.fillMaxSize(),
        contentPadding = PaddingValues(16.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        items(items = goals, key = { it.id }) { goal ->
            val busy = busyId == "goal:${goal.id}"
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
                    Text(
                        text = goal.title.ifBlank { goal.id },
                        style = MaterialTheme.typography.titleSmall,
                        color = c.ink,
                        maxLines = 2,
                        overflow = TextOverflow.Ellipsis,
                        modifier = Modifier.weight(1f),
                    )
                    Text(
                        text = goal.status.replaceFirstChar { it.uppercase() },
                        style = MaterialTheme.typography.labelSmall,
                        color = if (goal.isPaused) c.warn else c.ok,
                    )
                }
                if (goal.summary.isNotBlank()) {
                    Text(text = goal.summary, style = MaterialTheme.typography.bodySmall, color = c.ink2)
                }
                val metaParts = buildList {
                    if (goal.deadlineAt.isNotBlank()) add("Due ${goal.deadlineAt}")
                    if (goal.budgetMicros > 0L) {
                        val cents = (goal.budgetMicros + 5_000L) / 10_000L
                        val dollars = cents / 100L
                        val rem = (cents % 100L).toString().padStart(2, '0')
                        add("Budget $$dollars.$rem")
                    }
                }
                if (metaParts.isNotEmpty()) {
                    Text(text = metaParts.joinToString(" · "), style = MaterialTheme.typography.labelSmall, color = c.ink3)
                }
                Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    AuraActionButton(
                        label = "Check Now",
                        onClick = { onCheckNow(goal.id) },
                        enabled = !busy,
                        variant = AuraButtonVariant.Secondary,
                        compact = true,
                    )
                    AuraActionButton(
                        label = if (goal.isPaused) "Resume" else "Pause",
                        onClick = { if (goal.isPaused) onResume(goal.id) else onPause(goal.id) },
                        enabled = !busy,
                        variant = AuraButtonVariant.Secondary,
                        compact = true,
                    )
                    AuraActionButton(
                        label = "Chat",
                        onClick = { onContinueInChat(goal) },
                        enabled = !busy,
                        variant = AuraButtonVariant.Primary,
                        compact = true,
                    )
                }
            }
        }
    }
}

@Composable
private fun HubQuickDestinationCard(
    title: String,
    subtitle: String,
    actionLabel: String,
    onAction: () -> Unit,
) {
    val c = LocalAuraColors.current
    Box(
        modifier = Modifier.fillMaxSize().padding(16.dp),
        contentAlignment = Alignment.TopCenter,
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .clip(RoundedCornerShape(AuraRadius.Lg))
                .background(c.surface)
                .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Lg))
                .padding(16.dp),
            verticalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            Text(text = title, style = MaterialTheme.typography.titleSmall, color = c.ink)
            Text(text = subtitle, style = MaterialTheme.typography.bodySmall, color = c.ink2)
            AuraActionButton(
                label = actionLabel,
                onClick = onAction,
                variant = AuraButtonVariant.Primary,
            )
        }
    }
}

@Composable
private fun HandoffsTabContent(
    handoffs: List<HandoffItem>,
    busyId: String?,
    onReply: (String, String, () -> Unit) -> Unit,
    onRelease: (String) -> Unit,
) {
    if (handoffs.isEmpty()) {
        HubEmptyState(
            title = "No open handoffs",
            subtitle = "Conversations delegated to you for human review will appear here.",
        )
        return
    }
    LazyColumn(
        modifier = Modifier.fillMaxSize(),
        contentPadding = PaddingValues(16.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        items(items = handoffs, key = { it.id }) { item ->
            HandoffCard(
                item = item,
                busy = busyId == "handoff:${item.id}",
                onReply = { msg, clearDraft -> onReply(item.id, msg, clearDraft) },
                onRelease = { onRelease(item.id) },
            )
        }
    }
}

@Composable
private fun HandoffCard(
    item: HandoffItem,
    busy: Boolean,
    onReply: (String, () -> Unit) -> Unit,
    onRelease: () -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    var replyDraft by remember(item.id) { mutableStateOf("") }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Lg))
            .background(c.surface)
            .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Lg))
            .padding(14.dp),
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Text(
                text = item.id,
                style = MaterialTheme.typography.labelMedium.copy(fontFamily = mono, fontWeight = FontWeight.SemiBold),
                color = c.ink,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.weight(1f),
            )
            StatusChip(
                text = item.channel.ifBlank { item.state },
                fg = c.warn,
                bg = c.warnBg,
            )
        }

        Row(
            modifier = Modifier
                .fillMaxWidth()
                .clip(RoundedCornerShape(AuraRadius.Sm))
                .background(c.warnBg)
                .border(1.dp, c.warn.copy(alpha = 0.3f), RoundedCornerShape(AuraRadius.Sm))
                .padding(horizontal = 10.dp, vertical = 6.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            Icon(AuraIcons.AlertTriangle, contentDescription = null, tint = c.warn, modifier = Modifier.size(13.dp))
            Text(
                text = "Untrusted external handoff content",
                style = MaterialTheme.typography.labelSmall,
                color = c.ink2,
            )
        }

        if (item.summary.isNotBlank()) {
            Text(
                text = item.summary,
                style = MaterialTheme.typography.bodyMedium,
                color = c.ink,
            )
        }

        AuraTextField(
            value = replyDraft,
            onValueChange = { replyDraft = it },
            placeholder = "Write a reply to handoff…",
            singleLine = false,
            maxLines = 3,
            containerColor = c.bg,
        )

        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            AuraActionButton(
                label = if (busy) "Sending…" else "Reply",
                variant = AuraButtonVariant.Primary,
                compact = true,
                fullWidth = true,
                enabled = !busy && replyDraft.isNotBlank(),
                onClick = {
                    val toSend = replyDraft.trim()
                    if (toSend.isNotEmpty()) {
                        onReply(toSend) { replyDraft = "" }
                    }
                },
                modifier = Modifier.weight(1f),
            )
            AuraActionButton(
                label = "Release",
                compact = true,
                fullWidth = true,
                enabled = !busy,
                onClick = onRelease,
                modifier = Modifier.weight(1f),
            )
        }
    }
}

@Composable
private fun WorkflowsTabContent(
    runs: List<WorkflowRunItem>,
    proposals: List<WorkflowProposalItem>,
    busyId: String?,
    onInspectRun: (String) -> Unit,
    onApproveRun: (String, String) -> Unit,
    onCancelRun: (String) -> Unit,
    onShowProposal: (String) -> Unit,
    onApproveProposal: (String) -> Unit,
    onRejectProposal: (String) -> Unit,
) {
    if (runs.isEmpty() && proposals.isEmpty()) {
        HubEmptyState(
            title = "No workflows or proposals",
            subtitle = "Active workflow runs and dynamic workflow proposals will appear here.",
        )
        return
    }
    LazyColumn(
        modifier = Modifier.fillMaxSize(),
        contentPadding = PaddingValues(16.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        if (proposals.isNotEmpty()) {
            item(key = "hdr:proposals") {
                SectionLabel("Proposals (${proposals.size})")
            }
            items(items = proposals, key = { "prop:${it.id}" }) { prop ->
                WorkflowProposalCard(
                    item = prop,
                    busy = busyId == "prop:${prop.id}",
                    onShow = { onShowProposal(prop.id) },
                    onApprove = { onApproveProposal(prop.id) },
                    onReject = { onRejectProposal(prop.id) },
                )
            }
        }
        if (runs.isNotEmpty()) {
            item(key = "hdr:runs") {
                SectionLabel("Runs (${runs.size})")
            }
            items(items = runs, key = { "run:${it.id}" }) { run ->
                WorkflowRunCard(
                    item = run,
                    busy = busyId == "wf:${run.id}",
                    onInspect = { onInspectRun(run.id) },
                    onApprove = { onApproveRun(run.id, run.currentStep) },
                    onCancel = { onCancelRun(run.id) },
                )
            }
        }
    }
}

@Composable
private fun WorkflowProposalCard(
    item: WorkflowProposalItem,
    busy: Boolean,
    onShow: () -> Unit,
    onApprove: () -> Unit,
    onReject: () -> Unit,
) {
    val c = LocalAuraColors.current
    val actions = workflowProposalActionsFor(item)
    val (chipFg, chipBg) = when (item.status.trim().lowercase()) {
        "approved" -> c.ok to c.surface2
        "rejected" -> c.danger to c.dangerBg
        "expired" -> c.ink3 to c.surface2
        else -> if (item.isPendingDecision) c.warn to c.warnBg else c.ink3 to c.surface2
    }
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
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Text(
                text = item.name,
                style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold),
                color = c.ink,
                modifier = Modifier.weight(1f),
            )
            StatusChip(text = item.status, fg = chipFg, bg = chipBg)
        }
        if (item.summary.isNotBlank()) {
            Text(text = item.summary, style = MaterialTheme.typography.bodySmall, color = c.ink2)
        }
        Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            for (action in actions) {
                when (action) {
                    WorkflowProposalAction.INSPECT -> AuraActionButton(
                        label = "Inspect",
                        compact = true,
                        fullWidth = true,
                        enabled = !busy,
                        onClick = onShow,
                        modifier = Modifier.weight(1f),
                    )
                    WorkflowProposalAction.REJECT -> AuraActionButton(
                        label = "Reject",
                        compact = true,
                        fullWidth = true,
                        enabled = !busy,
                        onClick = onReject,
                        modifier = Modifier.weight(1f),
                    )
                    WorkflowProposalAction.APPROVE -> AuraActionButton(
                        label = "Approve",
                        variant = AuraButtonVariant.Primary,
                        compact = true,
                        fullWidth = true,
                        enabled = !busy,
                        onClick = onApprove,
                        modifier = Modifier.weight(1.2f),
                    )
                }
            }
        }
    }
}

@Composable
private fun WorkflowRunCard(
    item: WorkflowRunItem,
    busy: Boolean,
    onInspect: () -> Unit,
    onApprove: () -> Unit,
    onCancel: () -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    val isActive = item.isActive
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
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                Text(text = item.workflowName, style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold), color = c.ink)
                Text(text = item.id, style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono), color = c.ink3)
            }
            StatusChip(
                text = item.status.ifBlank { "active" },
                fg = if (item.isWaitingApproval) c.warn else c.ok,
                bg = if (item.isWaitingApproval) c.warnBg else c.surface2,
            )
        }
        if (item.currentStep.isNotBlank()) {
            Text(text = "Step: ${item.currentStep}", style = MaterialTheme.typography.bodySmall, color = c.ink2)
        }
        Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            AuraActionButton(label = "Inspect", compact = true, fullWidth = true, enabled = !busy, onClick = onInspect, modifier = Modifier.weight(1f))
            if (item.isWaitingApproval) {
                AuraActionButton(label = "Approve", variant = AuraButtonVariant.Primary, compact = true, fullWidth = true, enabled = !busy, onClick = onApprove, modifier = Modifier.weight(1f))
            }
            if (isActive) {
                AuraActionButton(label = "Cancel", variant = AuraButtonVariant.Destructive, compact = true, fullWidth = true, enabled = !busy, onClick = onCancel, modifier = Modifier.weight(1f))
            }
        }
    }
}

@Composable
private fun SchedulesTabContent(
    jobs: List<CronJobItem>,
    runsByJobId: Map<String, List<CronRunItem>>,
    expandedJobIds: Set<String>,
    loadingJobId: String?,
    pollingJobId: String?,
    busyId: String?,
    onToggleExpand: (String) -> Unit,
    onContinueInChat: (CronJobItem, CronRunItem) -> Unit,
    onPause: (String) -> Unit,
    onResume: (String) -> Unit,
    onRunNow: (String) -> Unit,
    onConfirm: (String) -> Unit,
) {
    if (jobs.isEmpty()) {
        HubEmptyState(
            title = "No schedules configured",
            subtitle = "Recurring Aura cron jobs will appear here.",
        )
        return
    }
    LazyColumn(
        modifier = Modifier.fillMaxSize(),
        contentPadding = PaddingValues(16.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        items(items = jobs, key = { it.id }) { job ->
            CronJobCard(
                job = job,
                runs = runsByJobId[job.id],
                expanded = job.id in expandedJobIds,
                loadingRuns = loadingJobId == job.id,
                pollingRuns = pollingJobId == job.id,
                busy = busyId == "cron:${job.id}",
                onToggleExpand = { onToggleExpand(job.id) },
                onContinueInChat = { run -> onContinueInChat(job, run) },
                onPause = { onPause(job.id) },
                onResume = { onResume(job.id) },
                onRunNow = { onRunNow(job.id) },
                onConfirm = { onConfirm(job.id) },
            )
        }
    }
}

@Composable
private fun CronJobCard(
    job: CronJobItem,
    runs: List<CronRunItem>?,
    expanded: Boolean,
    loadingRuns: Boolean,
    pollingRuns: Boolean,
    busy: Boolean,
    onToggleExpand: () -> Unit,
    onContinueInChat: (CronRunItem) -> Unit,
    onPause: () -> Unit,
    onResume: () -> Unit,
    onRunNow: () -> Unit,
    onConfirm: () -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    var expandedRunId by remember(job.id) { mutableStateOf<String?>(null) }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Lg))
            .background(c.surface)
            .border(1.dp, if (job.tainted) c.warn.copy(alpha = 0.5f) else c.hairline, RoundedCornerShape(AuraRadius.Lg))
            .padding(14.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                Text(text = job.name, style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold), color = c.ink)
                Text(
                    text = listOf(job.schedule, job.timezone).filter { it.isNotBlank() }.joinToString(" · "),
                    style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono),
                    color = c.ink2,
                )
            }
            Row(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                if (job.tainted) {
                    StatusChip(text = "Tainted", fg = c.warn, bg = c.warnBg)
                }
                StatusChip(
                    text = if (job.paused) "Paused" else job.state.ifBlank { "Active" },
                    fg = if (job.paused) c.ink3 else c.ok,
                    bg = c.surface2,
                )
            }
        }
        if (job.nextRunAt.isNotBlank()) {
            Text(
                text = "Next run: ${job.nextRunAt}",
                style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono),
                color = c.ink3,
            )
        }
        Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            if (job.paused) {
                AuraActionButton(label = "Resume", compact = true, fullWidth = true, enabled = !busy, onClick = onResume, modifier = Modifier.weight(1f))
            } else {
                AuraActionButton(label = "Pause", compact = true, fullWidth = true, enabled = !busy, onClick = onPause, modifier = Modifier.weight(1f))
            }
            AuraActionButton(label = if (busy) "Starting…" else "Run Now", compact = true, fullWidth = true, enabled = !busy, onClick = onRunNow, modifier = Modifier.weight(1f))
            if (job.tainted) {
                AuraActionButton(label = "Confirm", variant = AuraButtonVariant.Primary, compact = true, fullWidth = true, enabled = !busy, onClick = onConfirm, modifier = Modifier.weight(1f))
            }
        }

        Row(
            modifier = Modifier
                .fillMaxWidth()
                .heightIn(min = 48.dp)
                .clip(RoundedCornerShape(AuraRadius.Sm))
                .clickable(role = Role.Button, onClick = onToggleExpand)
                .padding(horizontal = 4.dp, vertical = 6.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Text("Run history", style = MaterialTheme.typography.labelMedium, color = c.ink2)
            Icon(
                imageVector = if (expanded) AuraIcons.ChevronUp else AuraIcons.ChevronDown,
                contentDescription = null,
                tint = c.ink3,
                modifier = Modifier.size(16.dp),
            )
        }

        AnimatedVisibility(visible = expanded) {
            Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                HorizontalDivider(color = c.hairline)
                if (pollingRuns) {
                    Text(
                        text = "Updating latest run…",
                        style = MaterialTheme.typography.labelSmall,
                        color = c.primaryBg,
                    )
                }
                if (loadingRuns && runs == null) {
                    Text("Loading runs…", style = MaterialTheme.typography.bodySmall, color = c.ink3)
                } else if (runs.isNullOrEmpty()) {
                    Text("No recent runs recorded.", style = MaterialTheme.typography.bodySmall, color = c.ink3)
                } else {
                    for (run in runs.take(8)) {
                        val isRunExpanded = expandedRunId == run.id
                        val normalizedStatus = run.status.trim().lowercase()
                        val statusColor = when {
                            run.error.isNotBlank() || normalizedStatus in setOf("failed", "script_failed", "expired") -> c.danger
                            run.isInFlight -> c.warn
                            normalizedStatus in setOf("cancelled", "skipped_overlap") -> c.ink3
                            else -> c.ok
                        }
                        Column(
                            modifier = Modifier
                                .fillMaxWidth()
                                .clip(RoundedCornerShape(AuraRadius.Sm))
                                .background(c.bg)
                                .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Sm))
                                .clickable(role = Role.Button) {
                                    expandedRunId = if (isRunExpanded) null else run.id
                                }
                                .padding(10.dp),
                            verticalArrangement = Arrangement.spacedBy(6.dp),
                        ) {
                            Row(
                                modifier = Modifier.fillMaxWidth(),
                                horizontalArrangement = Arrangement.SpaceBetween,
                                verticalAlignment = Alignment.CenterVertically,
                            ) {
                                Text(
                                    text = run.startedAt.ifBlank { run.id },
                                    style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono),
                                    color = c.ink2,
                                    maxLines = 1,
                                    overflow = TextOverflow.Ellipsis,
                                    modifier = Modifier.weight(1f),
                                )
                                StatusChip(
                                    text = run.status.ifBlank { "done" },
                                    fg = statusColor,
                                    bg = c.surface2,
                                )
                            }
                            if (run.error.isNotBlank()) {
                                Text(
                                    text = run.error,
                                    style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono),
                                    color = c.danger,
                                )
                            }
                            if (run.summary.isNotBlank()) {
                                Text(
                                    text = run.summary,
                                    style = MaterialTheme.typography.bodySmall,
                                    color = c.ink,
                                    maxLines = if (isRunExpanded) Int.MAX_VALUE else 2,
                                    overflow = TextOverflow.Ellipsis,
                                )
                            }
                            if (isRunExpanded || run.summary.isNotBlank()) {
                                Row(
                                    modifier = Modifier.fillMaxWidth(),
                                    horizontalArrangement = Arrangement.SpaceBetween,
                                    verticalAlignment = Alignment.CenterVertically,
                                ) {
                                    if (run.summary.isNotBlank()) {
                                        Text(
                                            text = if (isRunExpanded) "Tap to collapse" else "Tap to expand output",
                                            style = MaterialTheme.typography.labelSmall,
                                            color = c.ink3,
                                        )
                                    } else {
                                        Spacer(modifier = Modifier.size(1.dp))
                                    }
                                    AuraActionButton(
                                        label = "Continue in Chat",
                                        variant = AuraButtonVariant.Secondary,
                                        dense = true,
                                        onClick = { onContinueInChat(run) },
                                    )
                                }
                            }
                        }
                    }
                }
            }
        }
    }
}

@Composable
private fun MemoryProfileTabContent(
    query: String,
    searching: Boolean,
    memories: List<MemoryEntryItem>,
    profileFacts: List<ProfileFactItem>,
    busyId: String?,
    onQueryChange: (String) -> Unit,
    onSearch: () -> Unit,
    onForgetMemory: (String) -> Unit,
    onAcceptFact: (String) -> Unit,
    onRejectFact: (String) -> Unit,
    onForgetFact: (String) -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current

    LazyColumn(
        modifier = Modifier.fillMaxSize(),
        contentPadding = PaddingValues(16.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        item(key = "mem:search") {
            Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                SectionLabel("Recall Memory")
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    AuraTextField(
                        value = query,
                        onValueChange = onQueryChange,
                        placeholder = "Search memories…",
                        leadingIcon = AuraIcons.Search,
                        keyboardOptions = KeyboardOptions(imeAction = ImeAction.Search),
                        keyboardActions = KeyboardActions(onSearch = { onSearch() }),
                        modifier = Modifier.weight(1f),
                    )
                    AuraActionButton(
                        label = if (searching) "…" else "Search",
                        variant = AuraButtonVariant.Primary,
                        compact = true,
                        enabled = !searching,
                        onClick = onSearch,
                    )
                }
            }
        }

        if (memories.isNotEmpty()) {
            items(items = memories, key = { "mem:${it.id}" }) { mem ->
                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(AuraRadius.Md))
                        .background(c.surface)
                        .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Md))
                        .padding(12.dp),
                    verticalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                    Row(
                        modifier = Modifier.fillMaxWidth(),
                        horizontalArrangement = Arrangement.SpaceBetween,
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Text(
                            text = mem.kind.ifBlank { mem.id },
                            style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono),
                            color = c.ink3,
                        )
                        AuraActionButton(
                            label = "Forget",
                            variant = AuraButtonVariant.Destructive,
                            dense = true,
                            onClick = { onForgetMemory(mem.id) },
                        )
                    }
                    Text(text = mem.content, style = MaterialTheme.typography.bodySmall, color = c.ink)
                }
            }
        }

        item(key = "hdr:profile") {
            Spacer(modifier = Modifier.height(4.dp))
            SectionLabel("Owner Profile Review (${profileFacts.size})")
        }

        if (profileFacts.isEmpty()) {
            item(key = "prof:empty") {
                Text(
                    text = "No profile facts pending review.",
                    style = MaterialTheme.typography.bodySmall,
                    color = c.ink3,
                )
            }
        } else {
            items(items = profileFacts, key = { "prof:${it.id}" }) { fact ->
                val busy = busyId == "prof:${fact.id}"
                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(AuraRadius.Lg))
                        .background(c.surface)
                        .border(
                            1.dp,
                            if (fact.conflict) c.warn.copy(alpha = 0.55f) else c.hairline,
                            RoundedCornerShape(AuraRadius.Lg),
                        )
                        .padding(14.dp),
                    verticalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    Row(
                        modifier = Modifier.fillMaxWidth(),
                        horizontalArrangement = Arrangement.SpaceBetween,
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Text(
                            text = fact.key,
                            style = MaterialTheme.typography.labelMedium.copy(fontFamily = mono, fontWeight = FontWeight.SemiBold),
                            color = c.ink,
                            modifier = Modifier.weight(1f),
                        )
                        StatusChip(
                            text = if (fact.conflict) "Conflict" else fact.status.ifBlank { "Pending" },
                            fg = if (fact.conflict) c.warn else c.ink2,
                            bg = if (fact.conflict) c.warnBg else c.surface2,
                        )
                    }
                    Text(text = fact.value, style = MaterialTheme.typography.bodyMedium, color = c.ink)
                    Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        AuraActionButton(label = "Accept", variant = AuraButtonVariant.Primary, compact = true, fullWidth = true, enabled = !busy, onClick = { onAcceptFact(fact.id) }, modifier = Modifier.weight(1f))
                        AuraActionButton(label = "Reject", compact = true, fullWidth = true, enabled = !busy, onClick = { onRejectFact(fact.id) }, modifier = Modifier.weight(1f))
                        AuraActionButton(label = "Forget", variant = AuraButtonVariant.Destructive, compact = true, fullWidth = true, enabled = !busy, onClick = { onForgetFact(fact.id) }, modifier = Modifier.weight(1f))
                    }
                }
            }
        }
    }
}

@Composable
internal fun SectionLabel(text: String) {
    val c = LocalAuraColors.current
    Text(
        text = text.uppercase(),
        style = MaterialTheme.typography.labelSmall.copy(
            fontWeight = FontWeight.SemiBold,
            letterSpacing = 0.6.sp,
        ),
        color = c.ink3,
    )
}

@Composable
internal fun StatusChip(text: String, fg: Color, bg: Color) {
    Text(
        text = text,
        style = MaterialTheme.typography.labelSmall.copy(fontWeight = FontWeight.SemiBold),
        color = fg,
        modifier = Modifier
            .clip(RoundedCornerShape(99.dp))
            .background(bg)
            .padding(horizontal = 9.dp, vertical = 4.dp),
    )
}

@Composable
internal fun HubLoadingSkeleton() {
    val c = LocalAuraColors.current
    val reducedMotion = rememberReducedMotionEnabled()
    val pulseAlpha = if (reducedMotion) {
        0.65f
    } else {
        val transition = rememberInfiniteTransition(label = "hub_skeleton_shimmer")
        transition.animateFloat(
            initialValue = 0.45f,
            targetValue = 0.9f,
            animationSpec = infiniteRepeatable(
                animation = tween(durationMillis = 900),
                repeatMode = RepeatMode.Reverse,
            ),
            label = "hub_skeleton_alpha",
        ).value
    }
    Column(
        modifier = Modifier
            .fillMaxSize()
            .padding(16.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        repeat(3) {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(AuraRadius.Lg))
                    .background(c.surface)
                    .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Lg))
                    .padding(14.dp)
                    .alpha(pulseAlpha),
                verticalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                Box(modifier = Modifier.fillMaxWidth(0.55f).height(14.dp).clip(RoundedCornerShape(6.dp)).background(c.surface2))
                Box(modifier = Modifier.fillMaxWidth(0.9f).height(12.dp).clip(RoundedCornerShape(6.dp)).background(c.surface2))
                Box(modifier = Modifier.fillMaxWidth(0.4f).height(12.dp).clip(RoundedCornerShape(6.dp)).background(c.surface2))
            }
        }
    }
}

@Composable
internal fun HubEmptyState(title: String, subtitle: String) {
    val c = LocalAuraColors.current
    Column(
        modifier = Modifier
            .fillMaxSize()
            .padding(horizontal = 28.dp, vertical = 48.dp),
        horizontalAlignment = Alignment.Start,
        verticalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        Text(text = title, style = MaterialTheme.typography.titleMedium, color = c.ink)
        Text(text = subtitle, style = MaterialTheme.typography.bodyMedium, color = c.ink3)
    }
}
