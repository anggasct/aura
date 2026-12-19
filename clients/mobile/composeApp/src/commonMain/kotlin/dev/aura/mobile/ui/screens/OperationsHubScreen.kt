package dev.aura.mobile.ui.screens

import androidx.compose.animation.AnimatedVisibility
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
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.aura.mobile.protocol.CronJobItem
import dev.aura.mobile.protocol.CronRunItem
import dev.aura.mobile.protocol.HandoffItem
import dev.aura.mobile.protocol.MemoryEntryItem
import dev.aura.mobile.protocol.ProfileFactItem
import dev.aura.mobile.protocol.WorkflowProposalItem
import dev.aura.mobile.protocol.WorkflowRunItem
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.OperationsHubState
import dev.aura.mobile.ui.state.OperationsHubTab
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.LocalAuraColors
import dev.aura.mobile.ui.theme.LocalAuraMonoFont

@Composable
fun OperationsHubScreen(
    state: OperationsHubState,
    onBack: () -> Unit,
    onSelectTab: (OperationsHubTab) -> Unit,
    onRefresh: () -> Unit,
    onReplyHandoff: (String, String, () -> Unit) -> Unit,
    onReleaseHandoff: (String) -> Unit,
    onInspectWorkflowRun: (String) -> Unit,
    onApproveWorkflowRun: (String, String) -> Unit,
    onCancelWorkflowRun: (String) -> Unit,
    onShowWorkflowProposal: (String) -> Unit,
    onApproveWorkflowProposal: (String) -> Unit,
    onRejectWorkflowProposal: (String) -> Unit,
    onLoadCronRuns: (String) -> Unit,
    onPauseCronJob: (String) -> Unit,
    onResumeCronJob: (String) -> Unit,
    onRunCronJobNow: (String) -> Unit,
    onConfirmCronJob: (String) -> Unit,
    onMemoryQueryChange: (String) -> Unit,
    onSearchMemory: () -> Unit,
    onForgetMemory: (String) -> Unit,
    onAcceptProfileFact: (String) -> Unit,
    onRejectProfileFact: (String) -> Unit,
    onForgetProfileFact: (String) -> Unit,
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
                Text(
                    text = "Operations Hub",
                    style = MaterialTheme.typography.titleMedium,
                    color = c.ink,
                )
            }
            IconButton(onClick = onRefresh, modifier = Modifier.size(48.dp)) {
                Icon(AuraIcons.Retry, contentDescription = "Refresh", tint = c.ink2, modifier = Modifier.size(18.dp))
            }
        }

        Row(
            modifier = Modifier
                .fillMaxWidth()
                .horizontalScroll(rememberScrollState())
                .padding(horizontal = 16.dp, vertical = 6.dp),
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            for (tab in OperationsHubTab.entries) {
                val selected = tab == state.activeTab
                val count = when (tab) {
                    OperationsHubTab.HANDOFFS -> state.handoffs.size
                    OperationsHubTab.WORKFLOWS -> state.workflowProposals.size
                    OperationsHubTab.SCHEDULES -> state.cronJobs.count { it.tainted }
                    OperationsHubTab.MEMORY_PROFILE -> state.profileFacts.count {
                        it.conflict || it.status.lowercase() in setOf("candidate", "unverified", "conflict", "pending")
                    }
                }
                Row(
                    modifier = Modifier
                        .heightIn(min = 48.dp)
                        .clip(RoundedCornerShape(AuraRadius.Md))
                        .background(if (selected) c.primaryBg else c.surface)
                        .border(1.dp, if (selected) c.primaryBg else c.hairline, RoundedCornerShape(AuraRadius.Md))
                        .clickable(role = Role.Tab) { onSelectTab(tab) }
                        .padding(horizontal = 14.dp, vertical = 10.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                    Text(
                        text = tab.label,
                        style = MaterialTheme.typography.labelLarge.copy(
                            fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Medium,
                        ),
                        color = if (selected) c.primaryFg else c.ink2,
                    )
                    if (count > 0) {
                        Text(
                            text = count.toString(),
                            style = MaterialTheme.typography.labelSmall.copy(fontWeight = FontWeight.SemiBold),
                            color = if (selected) c.primaryFg.copy(alpha = 0.8f) else c.warn,
                        )
                    }
                }
            }
        }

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

        if (state.loading) {
            HubLoadingSkeleton()
        } else {
            when (state.activeTab) {
                OperationsHubTab.HANDOFFS -> HandoffsTabContent(
                    handoffs = state.handoffs,
                    busyId = state.busyActionId,
                    onReply = onReplyHandoff,
                    onRelease = onReleaseHandoff,
                )
                OperationsHubTab.WORKFLOWS -> WorkflowsTabContent(
                    runs = state.workflowRuns,
                    proposals = state.workflowProposals,
                    busyId = state.busyActionId,
                    onInspectRun = onInspectWorkflowRun,
                    onApproveRun = onApproveWorkflowRun,
                    onCancelRun = onCancelWorkflowRun,
                    onShowProposal = onShowWorkflowProposal,
                    onApproveProposal = onApproveWorkflowProposal,
                    onRejectProposal = onRejectWorkflowProposal,
                )
                OperationsHubTab.SCHEDULES -> SchedulesTabContent(
                    jobs = state.cronJobs,
                    runsByJobId = state.cronRunsByJobId,
                    loadingJobId = state.loadingCronRunsJobId,
                    busyId = state.busyActionId,
                    onLoadRuns = onLoadCronRuns,
                    onPause = onPauseCronJob,
                    onResume = onResumeCronJob,
                    onRunNow = onRunCronJobNow,
                    onConfirm = onConfirmCronJob,
                )
                OperationsHubTab.MEMORY_PROFILE -> MemoryProfileTabContent(
                    query = state.memoryQuery,
                    searching = state.memorySearching,
                    memories = state.memoryEntries,
                    profileFacts = state.profileFacts,
                    busyId = state.busyActionId,
                    onQueryChange = onMemoryQueryChange,
                    onSearch = onSearchMemory,
                    onForgetMemory = onForgetMemory,
                    onAcceptFact = onAcceptProfileFact,
                    onRejectFact = onRejectProfileFact,
                    onForgetFact = onForgetProfileFact,
                )
            }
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

        Row(
            modifier = Modifier
                .fillMaxWidth()
                .clip(RoundedCornerShape(AuraRadius.Md))
                .background(c.bg)
                .border(1.dp, c.hairlineStrong, RoundedCornerShape(AuraRadius.Md))
                .padding(horizontal = 12.dp, vertical = 10.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Box(modifier = Modifier.weight(1f)) {
                if (replyDraft.isEmpty()) {
                    Text("Write a reply to handoff…", style = MaterialTheme.typography.bodySmall, color = c.ink3)
                }
                BasicTextField(
                    value = replyDraft,
                    onValueChange = { replyDraft = it },
                    textStyle = MaterialTheme.typography.bodySmall.copy(color = c.ink),
                    cursorBrush = SolidColor(c.ink),
                    maxLines = 3,
                    modifier = Modifier.fillMaxWidth(),
                )
            }
        }

        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            HubActionButton(
                label = if (busy) "Sending…" else "Reply",
                primary = true,
                enabled = !busy && replyDraft.isNotBlank(),
                onClick = {
                    val toSend = replyDraft.trim()
                    if (toSend.isNotEmpty()) {
                        onReply(toSend) { replyDraft = "" }
                    }
                },
                modifier = Modifier.weight(1f),
            )
            HubActionButton(
                label = "Release",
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
            StatusChip(text = item.status, fg = c.warn, bg = c.warnBg)
        }
        if (item.summary.isNotBlank()) {
            Text(text = item.summary, style = MaterialTheme.typography.bodySmall, color = c.ink2)
        }
        Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            HubActionButton(label = "Inspect", enabled = !busy, onClick = onShow, modifier = Modifier.weight(1f))
            HubActionButton(label = "Reject", enabled = !busy, onClick = onReject, modifier = Modifier.weight(1f))
            HubActionButton(label = "Approve", primary = true, enabled = !busy, onClick = onApprove, modifier = Modifier.weight(1.2f))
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
    val isActive = item.status.lowercase() in setOf("running", "pending", "waiting", "waiting_approval")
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
                fg = if (item.waitingApproval) c.warn else c.ok,
                bg = if (item.waitingApproval) c.warnBg else c.surface2,
            )
        }
        if (item.currentStep.isNotBlank()) {
            Text(text = "Step: ${item.currentStep}", style = MaterialTheme.typography.bodySmall, color = c.ink2)
        }
        Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            HubActionButton(label = "Inspect", enabled = !busy, onClick = onInspect, modifier = Modifier.weight(1f))
            if (item.waitingApproval) {
                HubActionButton(label = "Approve", primary = true, enabled = !busy, onClick = onApprove, modifier = Modifier.weight(1f))
            }
            if (isActive) {
                HubActionButton(label = "Cancel", destructive = true, enabled = !busy, onClick = onCancel, modifier = Modifier.weight(1f))
            }
        }
    }
}

@Composable
private fun SchedulesTabContent(
    jobs: List<CronJobItem>,
    runsByJobId: Map<String, List<CronRunItem>>,
    loadingJobId: String?,
    busyId: String?,
    onLoadRuns: (String) -> Unit,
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
                loadingRuns = loadingJobId == job.id,
                busy = busyId == "cron:${job.id}",
                onLoadRuns = { onLoadRuns(job.id) },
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
    loadingRuns: Boolean,
    busy: Boolean,
    onLoadRuns: () -> Unit,
    onPause: () -> Unit,
    onResume: () -> Unit,
    onRunNow: () -> Unit,
    onConfirm: () -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    var expanded by remember(job.id) { mutableStateOf(false) }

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
                HubActionButton(label = "Resume", enabled = !busy, onClick = onResume, modifier = Modifier.weight(1f))
            } else {
                HubActionButton(label = "Pause", enabled = !busy, onClick = onPause, modifier = Modifier.weight(1f))
            }
            HubActionButton(label = "Run Now", enabled = !busy, onClick = onRunNow, modifier = Modifier.weight(1f))
            if (job.tainted) {
                HubActionButton(label = "Confirm", primary = true, enabled = !busy, onClick = onConfirm, modifier = Modifier.weight(1f))
            }
        }

        Row(
            modifier = Modifier
                .fillMaxWidth()
                .heightIn(min = 48.dp)
                .clip(RoundedCornerShape(AuraRadius.Sm))
                .clickable(role = Role.Button) {
                    expanded = !expanded
                    if (expanded && runs == null) onLoadRuns()
                }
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
            Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                HorizontalDivider(color = c.hairline)
                if (loadingRuns) {
                    Text("Loading runs…", style = MaterialTheme.typography.bodySmall, color = c.ink3)
                } else if (runs.isNullOrEmpty()) {
                    Text("No recent runs recorded.", style = MaterialTheme.typography.bodySmall, color = c.ink3)
                } else {
                    for (run in runs.take(8)) {
                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            horizontalArrangement = Arrangement.SpaceBetween,
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            Text(
                                text = run.startedAt.ifBlank { run.id },
                                style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono),
                                color = c.ink2,
                            )
                            Text(
                                text = run.status.ifBlank { "done" },
                                style = MaterialTheme.typography.labelSmall.copy(fontWeight = FontWeight.SemiBold),
                                color = if (run.error.isNotBlank()) c.danger else c.ok,
                            )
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
                    Row(
                        modifier = Modifier
                            .weight(1f)
                            .heightIn(min = 48.dp)
                            .clip(RoundedCornerShape(AuraRadius.Md))
                            .background(c.surface)
                            .border(1.dp, c.hairlineStrong, RoundedCornerShape(AuraRadius.Md))
                            .padding(horizontal = 12.dp, vertical = 10.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(8.dp),
                    ) {
                        Icon(AuraIcons.Search, contentDescription = null, tint = c.ink3, modifier = Modifier.size(16.dp))
                        Box(modifier = Modifier.weight(1f)) {
                            if (query.isEmpty()) {
                                Text("Search memories…", style = MaterialTheme.typography.bodyMedium, color = c.ink3)
                            }
                            BasicTextField(
                                value = query,
                                onValueChange = onQueryChange,
                                textStyle = MaterialTheme.typography.bodyMedium.copy(color = c.ink),
                                cursorBrush = SolidColor(c.ink),
                                singleLine = true,
                                keyboardOptions = KeyboardOptions(imeAction = ImeAction.Search),
                                keyboardActions = KeyboardActions(onSearch = { onSearch() }),
                                modifier = Modifier.fillMaxWidth(),
                            )
                        }
                    }
                    HubActionButton(
                        label = if (searching) "…" else "Search",
                        primary = true,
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
                        Box(
                            modifier = Modifier
                                .heightIn(min = 48.dp)
                                .clip(RoundedCornerShape(AuraRadius.Sm))
                                .clickable(role = Role.Button) { onForgetMemory(mem.id) }
                                .padding(horizontal = 10.dp, vertical = 6.dp),
                            contentAlignment = Alignment.Center,
                        ) {
                            Text(
                                text = "Forget",
                                style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                                color = c.danger,
                            )
                        }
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
                        HubActionButton(label = "Accept", primary = true, enabled = !busy, onClick = { onAcceptFact(fact.id) }, modifier = Modifier.weight(1f))
                        HubActionButton(label = "Reject", enabled = !busy, onClick = { onRejectFact(fact.id) }, modifier = Modifier.weight(1f))
                        HubActionButton(label = "Forget", destructive = true, enabled = !busy, onClick = { onForgetFact(fact.id) }, modifier = Modifier.weight(1f))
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
internal fun HubActionButton(
    label: String,
    primary: Boolean = false,
    destructive: Boolean = false,
    enabled: Boolean = true,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val c = LocalAuraColors.current
    val bg = when {
        !enabled -> c.surface2
        destructive -> c.dangerBg
        primary -> c.primaryBg
        else -> c.surface2
    }
    val fg = when {
        !enabled -> c.ink3
        destructive -> c.danger
        primary -> c.primaryFg
        else -> c.ink
    }
    Box(
        modifier = modifier
            .heightIn(min = 48.dp)
            .clip(RoundedCornerShape(AuraRadius.Md))
            .background(bg)
            .border(1.dp, if (destructive) c.danger.copy(alpha = 0.35f) else c.hairline, RoundedCornerShape(AuraRadius.Md))
            .clickable(enabled = enabled, role = Role.Button, onClick = onClick)
            .padding(horizontal = 12.dp, vertical = 10.dp),
        contentAlignment = Alignment.Center,
    ) {
        Text(
            text = label,
            style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
            color = fg,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
    }
}

@Composable
internal fun HubLoadingSkeleton() {
    val c = LocalAuraColors.current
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
                    .padding(14.dp),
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
