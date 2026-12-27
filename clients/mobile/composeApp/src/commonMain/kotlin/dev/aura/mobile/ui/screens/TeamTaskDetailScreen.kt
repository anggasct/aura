package dev.aura.mobile.ui.screens

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.unit.dp
import dev.aura.mobile.network.RealtimeConnectionState
import dev.aura.mobile.protocol.ActivityTraceEvent
import dev.aura.mobile.protocol.TeamGroup
import dev.aura.mobile.protocol.TeamTask
import dev.aura.mobile.ui.components.AttentionAction
import dev.aura.mobile.ui.components.AttentionCard
import dev.aura.mobile.ui.components.AttentionCardKind
import dev.aura.mobile.ui.components.AttentionCardModel
import dev.aura.mobile.ui.components.AttentionSecondaryAction
import dev.aura.mobile.ui.components.AttentionSecondaryStyle
import dev.aura.mobile.ui.components.AuraButton
import dev.aura.mobile.ui.components.AuraButtonSize
import dev.aura.mobile.ui.components.AuraButtonSpec
import dev.aura.mobile.ui.components.AuraButtonStyle
import dev.aura.mobile.ui.components.AuraLoadError
import dev.aura.mobile.ui.components.AuraLoadErrorVariant
import dev.aura.mobile.ui.components.AuraPillChip
import dev.aura.mobile.ui.components.AuraSkeleton
import dev.aura.mobile.ui.components.AuraTopBar
import dev.aura.mobile.ui.components.TeamActionErrorBanner
import dev.aura.mobile.ui.components.TeamApprovalBlock
import dev.aura.mobile.ui.components.TeamChangesActionsBlock
import dev.aura.mobile.ui.components.TeamQuestionBlock
import dev.aura.mobile.ui.components.WorkCardCheckStatus
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.AuraUiState
import dev.aura.mobile.ui.state.FormattedTeamActionError
import dev.aura.mobile.ui.state.describeTeamGroup
import dev.aura.mobile.ui.state.evaluateTeamApprovalPolicy
import dev.aura.mobile.ui.state.formatTeamCheckStatus
import dev.aura.mobile.ui.state.formatTeamClockTime
import dev.aura.mobile.ui.state.formatTeamDuration
import dev.aura.mobile.ui.state.formatTeamErrorMessage
import dev.aura.mobile.ui.state.formatTeamFocusTool
import dev.aura.mobile.ui.state.formatTeamMicrosUsd
import dev.aura.mobile.ui.state.isActiveTeamGroup
import dev.aura.mobile.ui.state.isSettledTeamGroup
import dev.aura.mobile.ui.state.isSyntheticChildGroup
import dev.aura.mobile.ui.state.resolveOwnerTimeZone
import dev.aura.mobile.ui.state.sanitizeTeamMultiline
import dev.aura.mobile.ui.state.sanitizeTeamText
import dev.aura.mobile.ui.state.visibleTaskPersonaName
import dev.aura.mobile.ui.theme.AuraIconSize
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.AuraSpacing
import dev.aura.mobile.ui.theme.AuraTokens
import dev.aura.mobile.ui.theme.LocalAuraColors
import dev.aura.mobile.ui.theme.LocalAuraMonoFont
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

private val MERGE_STRATEGIES: List<String> = listOf("squash", "merge", "ff", "cherry-pick")
private val DIAGNOSTICS_JSON: Json = Json { prettyPrint = true }

@OptIn(ExperimentalLayoutApi::class)
@Composable
fun TeamTaskDetailScreen(
    state: AuraUiState,
    callbacks: TeamScreenCallbacks,
) {
    val colors = LocalAuraColors.current
    val team = state.team
    val selected = team.selectedTask ?: return
    val group = remember(team.groups, selected.groupId) {
        team.groups.firstOrNull { it.id == selected.groupId }
    }
    val matchedTask = remember(group, selected.position, team.detailResponse) {
        group?.tasks?.firstOrNull { it.position == selected.position }
            ?: group?.tasks?.firstOrNull()
            ?: team.detailResponse?.task
    }

    var mergeStrategy by remember(selected.groupId, selected.position) { mutableStateOf("squash") }

    Column(
        modifier = Modifier
            .fillMaxSize()
            .background(colors.bg)
            .navigationBarsPadding(),
    ) {
        AuraTopBar(
            title = "Team",
            onNavigateBack = callbacks.onClearSelectedTask,
        )

        if (group == null || matchedTask == null) {
            Box(
                modifier = Modifier
                    .fillMaxSize()
                    .padding(AuraSpacing.Lg),
            ) {
                if (team.detailLoading) {
                    AuraSkeleton(rows = 3, label = "Loading")
                } else {
                    AuraLoadError(
                        variant = AuraLoadErrorVariant.Failed,
                        title = "Couldn't load the work",
                        description = if (team.detailLoadError != null) {
                            "The work itself is not affected. This is only the list."
                        } else {
                            "This item is no longer available."
                        },
                        retryLabel = "Try again",
                        onRetry = { callbacks.onSelectTask(selected.groupId, selected.position) },
                    )
                }
            }
            return
        }

        val effectiveTimezone = remember(team.ownerTimezone) { resolveOwnerTimeZone(team.ownerTimezone) }
        val canDecideApprovals = state.hasApprovalsCapability && !state.inbox.noApprovalsPermission
        val disconnected = state.connectionState == RealtimeConnectionState.DISCONNECTED || team.showingCachedOffline
        val settled = isSettledTeamGroup(group)
        val active = isActiveTeamGroup(group)
        val taskActive = matchedTask.state in setOf("running", "starting", "waiting")
        val personaName = visibleTaskPersonaName(matchedTask)
        val targetLabel = personaName ?: "this worker"
        val safeTaskTitle = sanitizeTeamText(matchedTask.title, 160)
        val safeGroupTitle = sanitizeTeamText(group.title, 240)
        val safeSessionTitle = sanitizeTeamText(group.sessionTitle, 160)
        val elapsed = formatTeamDuration(
            matchedTask.startedAt ?: group.createdAt,
            matchedTask.completedAt ?: group.completedAt,
        )
        val costText = if (group.costKnown && matchedTask.costMicros > 0L) {
            formatTeamMicrosUsd(matchedTask.costMicros)
        } else {
            ""
        }
        val metaLine = listOfNotNull(
            personaName,
            safeSessionTitle.takeIf { it.isNotBlank() }?.let { "for $it" },
            elapsed.takeIf { it.isNotBlank() },
            costText.takeIf { it.isNotBlank() }?.let { "about $it" },
        ).joinToString(", ")

        val checkStatus = formatTeamCheckStatus(group.check, settled)
        val errInfo = matchedTask.error?.let { formatTeamErrorMessage(it) }
        val outputText = sanitizeTeamMultiline(
            team.detailResponse?.output?.takeIf { it.isNotBlank() } ?: matchedTask.preview,
            16_000,
        )
        val groupState = group.state.trim().lowercase()
        val canMessage = matchedTask.childId.isNotBlank() &&
            matchedTask.state != "skipped" &&
            groupState != "paused_limit"
        val canRetry = !isSyntheticChildGroup(group.id) && (
            matchedTask.state in setOf("failed", "cancelled", "skipped") ||
                groupState == "cancelled"
            )
        val presentation = describeTeamGroup(group)
        val doneCount = if (group.counts.total > 0) group.counts.done else group.tasks.count { it.state == "done" }
        val stopLabel = if (matchedTask.childId.isBlank() && group.tasks.size > 1) "Stop job" else "Stop"
        val isAnyBusy = team.busyActionKey != null

        LazyColumn(
            modifier = Modifier.fillMaxSize(),
            contentPadding = PaddingValues(horizontal = AuraSpacing.Lg, vertical = AuraSpacing.Lg),
            verticalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
        ) {
            if (disconnected) {
                item(key = "detail-offline") {
                    AuraLoadError(
                        variant = AuraLoadErrorVariant.Offline,
                        title = "Can't reach Aura",
                        description = "Work on your Aura server continues.",
                        lastUpdated = formatTeamClockTime(
                            team.lastUpdatedAt?.takeIf { it.isNotBlank() } ?: group.updatedAt,
                            effectiveTimezone,
                        ).takeIf { it.isNotBlank() },
                        retryLabel = "Try again",
                        onRetry = { callbacks.onSelectTask(selected.groupId, selected.position) },
                    )
                }
            }

            item(key = "detail-header") {
                Column(verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm)) {
                    Text(
                        text = safeTaskTitle.ifBlank { safeGroupTitle },
                        style = MaterialTheme.typography.headlineSmall,
                        color = colors.ink,
                    )
                    if (metaLine.isNotBlank()) {
                        Text(
                            text = metaLine,
                            style = MaterialTheme.typography.bodySmall,
                            color = colors.ink2,
                        )
                    }
                    FlowRow(
                        horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
                        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
                    ) {
                        if (group.sessionId.isNotBlank()) {
                            AuraButton(
                                spec = AuraButtonSpec(
                                    label = "Open chat",
                                    style = AuraButtonStyle.Line,
                                    size = AuraButtonSize.Row,
                                ),
                                onClick = { callbacks.onOpenChat(group.sessionId) },
                            )
                        }
                        if (active || taskActive) {
                            AuraButton(
                                spec = AuraButtonSpec(
                                    label = stopLabel,
                                    style = AuraButtonStyle.Line,
                                    size = AuraButtonSize.Row,
                                    leadingIcon = AuraIcons.StopCircle,
                                    busy = team.busyActionKey == "stop:${group.id}",
                                    disabled = isAnyBusy && team.busyActionKey != "stop:${group.id}",
                                ),
                                onClick = { callbacks.onStopTask(group, matchedTask) },
                            )
                        }
                    }
                }
            }

            if (groupState == "paused_limit") {
                item(key = "detail-paused-limit") {
                    AttentionCard(
                        model = AttentionCardModel(
                            kind = AttentionCardKind.Permission,
                            badgeLabel = "Limit reached",
                            title = presentation.headline,
                            body = presentation.summary,
                            primaryAction = AttentionAction(
                                label = "Allow $1 more",
                                busy = team.busyActionKey == "extend:${group.id}",
                                disabled = isAnyBusy && team.busyActionKey != "extend:${group.id}",
                                onClick = { callbacks.cardCallbacks.onExtendGroup(group) },
                            ),
                            secondaryActions = listOf(
                                AttentionSecondaryAction(
                                    label = if (doneCount > 0) "Finish with these $doneCount" else "Finish now",
                                    style = AttentionSecondaryStyle.Line,
                                    busy = team.busyActionKey == "finish:${group.id}",
                                    disabled = isAnyBusy && team.busyActionKey != "finish:${group.id}",
                                    onClick = { callbacks.cardCallbacks.onFinishGroup(group) },
                                ),
                            ),
                        ),
                    )
                }
            }

            val q = matchedTask.question
            if (q != null) {
                item(key = "detail-question") {
                    TeamQuestionBlock(
                        tokenId = q.tokenId,
                        questionText = sanitizeTeamText(q.text, 1000),
                        sourceName = personaName ?: safeTaskTitle,
                        sentSeq = team.questionAnswerSeqByToken[q.tokenId] ?: 0,
                        busy = team.busyActionKey == "answer:${q.tokenId}",
                        disabled = isAnyBusy && team.busyActionKey != "answer:${q.tokenId}",
                        onSubmit = { ans -> callbacks.cardCallbacks.onAnswerQuestion(group, q.tokenId, ans) },
                    )
                }
            }

            val approval = matchedTask.approval
            if (approval != null) {
                val fullCard = state.approvals.firstOrNull { it.tokenId == approval.tokenId }
                val policy = evaluateTeamApprovalPolicy(
                    fullCard = fullCard,
                    groupTainted = group.tainted,
                    canDecideApprovals = canDecideApprovals,
                )
                item(key = "detail-approval") {
                    TeamApprovalBlock(
                        title = sanitizeTeamText(fullCard?.ask?.title, 400).ifBlank { sanitizeTeamText(approval.summary, 400) },
                        body = sanitizeTeamText(fullCard?.ask?.detail, 1000).takeIf { it.isNotBlank() },
                        sourceName = personaName ?: safeTaskTitle,
                        canDecide = policy.canDecide,
                        taintWarning = policy.taintWarning,
                        requiresFullInspection = policy.requiresFullInspection,
                        allowBusy = team.busyActionKey == "approval:${approval.tokenId}:approve",
                        denyBusy = team.busyActionKey == "approval:${approval.tokenId}:reject",
                        disabled = isAnyBusy && team.busyActionKey?.startsWith("approval:${approval.tokenId}:") != true,
                        onAllow = { callbacks.cardCallbacks.onResolveApproval(group, approval.tokenId, "approve") },
                        onDeny = { callbacks.cardCallbacks.onResolveApproval(group, approval.tokenId, "reject") },
                        onShowEverything = { callbacks.cardCallbacks.onInspectApproval(approval.tokenId) },
                    )
                }
            }

            if (checkStatus != null) {
                item(key = "detail-check") {
                    TeamDetailCheckBanner(
                        status = checkStatus,
                        summary = sanitizeTeamText(group.check.summary, 600).takeIf { it.isNotBlank() },
                    )
                }
            }

            if (matchedTask.changes.state == "ready" && matchedTask.childId.isNotBlank()) {
                item(key = "detail-changes") {
                    TeamChangesActionsBlock(
                        files = matchedTask.changes.files,
                        hasBranch = matchedTask.changes.branch.isNotBlank(),
                        canDecide = canDecideApprovals,
                        mergeBusy = team.busyActionKey == "merge:${matchedTask.childId}",
                        discardBusy = team.busyActionKey == "discard:${matchedTask.childId}",
                        disabled = isAnyBusy && team.busyActionKey?.endsWith(":${matchedTask.childId}") != true,
                        onMerge = { callbacks.cardCallbacks.onMergeChanges(group, matchedTask.childId, mergeStrategy) },
                        onSeeFirst = { callbacks.cardCallbacks.onInspectChanges(group, matchedTask) },
                        onDiscard = { callbacks.cardCallbacks.onDiscardChanges(group, matchedTask.childId) },
                    )
                }
            }

            if (team.detailError != null) {
                item(key = "detail-load-err") {
                    TeamReloadErrorBanner(
                        message = "Couldn't load the full details.",
                        onRetry = { callbacks.onSelectTask(selected.groupId, selected.position) },
                    )
                }
            }

            item(key = "detail-steps") {
                TeamDetailStepsSection(
                    heading = if (settled || matchedTask.state == "done") "What it did" else "What it is doing",
                    events = team.detailResponse?.events.orEmpty(),
                    task = matchedTask,
                    errorText = errInfo?.text,
                )
            }

            if (outputText.isNotBlank() || errInfo != null || matchedTask.isPrivate || checkStatus == WorkCardCheckStatus.Unavailable) {
                item(key = "detail-result") {
                    TeamDetailResultSection(
                        outputText = outputText,
                        errorText = errInfo?.text,
                        isPrivate = matchedTask.isPrivate,
                        notChecked = checkStatus == WorkCardCheckStatus.Unavailable,
                        canRetry = canRetry,
                        retryLabel = if (groupState == "cancelled") "Continue" else "Try again",
                        retryBusy = team.busyActionKey == "retry:${group.id}",
                        retryDisabled = isAnyBusy && team.busyActionKey != "retry:${group.id}",
                        onRetry = { callbacks.onRetryTask(group, matchedTask) },
                    )
                }
            }

            if (canMessage) {
                item(key = "detail-followup") {
                    TeamDetailFollowUpComposer(
                        childId = matchedTask.childId,
                        targetLabel = targetLabel,
                        sentSeq = team.followUpSentSeqByChild[matchedTask.childId] ?: 0,
                        busy = team.busyActionKey == "message:${matchedTask.childId}",
                        disabled = isAnyBusy && team.busyActionKey != "message:${matchedTask.childId}",
                        onSend = { text, interrupt ->
                            callbacks.onMessageTask(group, matchedTask.childId, text, interrupt)
                        },
                    )
                }
            }

            val asked = sanitizeTeamMultiline(team.detailResponse?.asked, 8_000).trim()
            if (asked.isNotBlank()) {
                item(key = "detail-asked") {
                    Column(verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm)) {
                        TeamSectionHeading(title = "What Aura asked for")
                        Text(
                            text = asked,
                            style = MaterialTheme.typography.bodyMedium,
                            color = colors.ink2,
                        )
                    }
                }
            }

            if (!team.detailActionNotice.isNullOrBlank()) {
                item(key = "detail-notice") {
                    val shape = RoundedCornerShape(AuraRadius.Md)
                    Text(
                        text = team.detailActionNotice,
                        style = MaterialTheme.typography.bodySmall,
                        color = colors.ok,
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(shape)
                            .background(colors.surface)
                            .border(1.dp, colors.hairline, shape)
                            .padding(horizontal = AuraSpacing.Md, vertical = AuraSpacing.Sm),
                    )
                }
            }

            if (team.detailActionError != null) {
                item(key = "detail-action-err") {
                    TeamActionErrorBanner(message = team.detailActionError.userMessage)
                }
            }

            item(key = "detail-technical") {
                TeamDetailTechnicalBlock(
                    group = group,
                    task = matchedTask,
                    actionError = team.detailActionError,
                    detailError = team.detailError,
                    mergeStrategy = mergeStrategy,
                    onSelectMergeStrategy = { mergeStrategy = it },
                    onCopyDiagnostics = {
                        val payload = buildTeamDiagnosticsJson(group, matchedTask)
                        callbacks.onCopyDiagnostics(payload)
                    },
                )
            }
        }
    }
}

@Composable
private fun TeamDetailCheckBanner(
    status: WorkCardCheckStatus,
    summary: String?,
) {
    val colors = LocalAuraColors.current
    val (label, tint, icon) = when (status) {
        WorkCardCheckStatus.Approved -> Triple("Checked", colors.ok, AuraIcons.CheckCircle)
        WorkCardCheckStatus.ChangesRequested -> Triple("Check found issues", colors.warn, AuraIcons.AlertTriangle)
        WorkCardCheckStatus.Unavailable -> Triple("Not checked", colors.ink2, AuraIcons.Clock)
    }
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Md))
            .background(colors.surface2)
            .padding(horizontal = AuraSpacing.Md, vertical = AuraSpacing.Sm),
        horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
        verticalAlignment = Alignment.Top,
    ) {
        Icon(
            imageVector = icon,
            contentDescription = null,
            tint = tint,
            modifier = Modifier.padding(top = 2.dp).size(AuraIconSize.Sm),
        )
        Column(verticalArrangement = Arrangement.spacedBy(AuraSpacing.Xs)) {
            Text(
                text = label,
                style = MaterialTheme.typography.bodySmall.copy(fontWeight = FontWeight.SemiBold),
                color = colors.ink,
            )
            if (!summary.isNullOrBlank()) {
                Text(
                    text = summary,
                    style = MaterialTheme.typography.bodySmall,
                    color = colors.ink2,
                )
            }
        }
    }
}

@Composable
private fun TeamDetailStepsSection(
    heading: String,
    events: List<ActivityTraceEvent>,
    task: TeamTask,
    errorText: String?,
) {
    val colors = LocalAuraColors.current
    val shape = RoundedCornerShape(AuraRadius.Lg)
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(shape)
            .background(colors.surface)
            .border(1.dp, colors.hairline, shape)
            .padding(AuraSpacing.Lg),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
    ) {
        TeamSectionHeading(title = heading)
        if (events.isNotEmpty()) {
            events.forEach { ev ->
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
                    verticalAlignment = Alignment.Top,
                ) {
                    Box(
                        modifier = Modifier
                            .padding(top = 6.dp)
                            .size(6.dp)
                            .clip(CircleShape)
                            .background(colors.ink3),
                    )
                    Column(modifier = Modifier.weight(1f)) {
                        Text(
                            text = sanitizeTeamText(ev.summary, 400).ifBlank {
                                if (ev.toolName.isNotBlank()) formatTeamFocusTool(ev.toolName) else "Working"
                            },
                            style = MaterialTheme.typography.bodyMedium,
                            color = colors.ink,
                        )
                        if (ev.toolName.isNotBlank()) {
                            Text(
                                text = formatTeamFocusTool(ev.toolName),
                                style = MaterialTheme.typography.labelSmall,
                                color = colors.ink3,
                            )
                        }
                    }
                }
            }
        } else {
            val fallback = when (task.state) {
                "waiting" -> "Starts in a moment"
                "running" -> formatTeamFocusTool(task.focusTool)
                "done" -> "Finished."
                else -> errorText?.takeIf { it.isNotBlank() } ?: "No steps recorded yet."
            }
            Text(
                text = fallback,
                style = MaterialTheme.typography.bodyMedium,
                color = colors.ink2,
            )
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun TeamDetailResultSection(
    outputText: String,
    errorText: String?,
    isPrivate: Boolean,
    notChecked: Boolean,
    canRetry: Boolean,
    retryLabel: String,
    retryBusy: Boolean,
    retryDisabled: Boolean,
    onRetry: () -> Unit,
) {
    val colors = LocalAuraColors.current
    val shape = RoundedCornerShape(AuraRadius.Lg)
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(shape)
            .background(colors.surface)
            .border(1.dp, colors.hairline, shape)
            .padding(AuraSpacing.Lg),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
    ) {
        FlowRow(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
            verticalArrangement = Arrangement.spacedBy(AuraSpacing.Xs),
        ) {
            TeamSectionHeading(title = "Result")
            if (isPrivate) {
                Row(
                    modifier = Modifier
                        .clip(RoundedCornerShape(AuraRadius.Sm))
                        .background(colors.surface2)
                        .padding(horizontal = AuraSpacing.Sm, vertical = AuraSpacing.Xs),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Xs),
                ) {
                    Icon(
                        imageVector = AuraIcons.Lock,
                        contentDescription = null,
                        tint = colors.ink2,
                        modifier = Modifier.size(AuraIconSize.Xs),
                    )
                    Text(
                        text = "Kept on this computer",
                        style = MaterialTheme.typography.labelSmall,
                        color = colors.ink2,
                    )
                }
            }
            if (notChecked) {
                Text(
                    text = "Not checked",
                    style = MaterialTheme.typography.labelSmall,
                    color = colors.ink2,
                    modifier = Modifier
                        .clip(RoundedCornerShape(AuraRadius.Sm))
                        .background(colors.surface2)
                        .padding(horizontal = AuraSpacing.Sm, vertical = AuraSpacing.Xs),
                )
            }
        }
        if (!errorText.isNullOrBlank()) {
            Text(
                text = errorText,
                style = MaterialTheme.typography.bodyMedium,
                color = colors.danger,
            )
        }
        if (outputText.isNotBlank()) {
            Text(
                text = outputText,
                style = MaterialTheme.typography.bodyMedium,
                color = colors.ink,
            )
        }
        if (canRetry) {
            AuraButton(
                spec = AuraButtonSpec(
                    label = retryLabel,
                    style = AuraButtonStyle.Solid,
                    size = AuraButtonSize.Card,
                    busy = retryBusy,
                    disabled = retryDisabled,
                ),
                onClick = onRetry,
            )
        }
    }
}

@Composable
private fun TeamDetailFollowUpComposer(
    childId: String,
    targetLabel: String,
    sentSeq: Int = 0,
    busy: Boolean,
    disabled: Boolean,
    onSend: (text: String, interrupt: Boolean) -> Unit,
) {
    val colors = LocalAuraColors.current
    var text by remember(childId) { mutableStateOf("") }
    var interruptMode by remember(childId) { mutableStateOf(false) }
    var menuOpen by remember(childId) { mutableStateOf(false) }
    LaunchedEffect(childId, sentSeq) {
        if (sentSeq > 0) {
            text = ""
            interruptMode = false
        }
    }
    val shape = RoundedCornerShape(AuraRadius.Md)
    val locked = busy || disabled
    val submitFollowUp: (Boolean) -> Unit = { interrupt ->
        val clean = text.trim()
        if (clean.isNotEmpty() && !locked) {
            onSend(clean, interrupt)
        }
    }

    Column(
        modifier = Modifier.fillMaxWidth(),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Row(
                modifier = Modifier
                    .weight(1f)
                    .heightIn(min = AuraTokens.Control.TouchMin)
                    .clip(shape)
                    .background(colors.surface)
                    .border(1.dp, colors.hairline, shape)
                    .padding(horizontal = AuraSpacing.Md, vertical = AuraSpacing.Sm),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
            ) {
                Icon(
                    imageVector = AuraIcons.MessageSquare,
                    contentDescription = null,
                    tint = colors.ink3,
                    modifier = Modifier.size(AuraIconSize.Sm),
                )
                Box(modifier = Modifier.weight(1f)) {
                    if (text.isEmpty()) {
                        Text(
                            text = "Tell $targetLabel something",
                            style = MaterialTheme.typography.bodyMedium,
                            color = colors.ink3,
                        )
                    }
                    BasicTextField(
                        value = text,
                        onValueChange = { if (!locked) text = it },
                        enabled = !locked,
                        textStyle = MaterialTheme.typography.bodyMedium.copy(color = colors.ink),
                        cursorBrush = SolidColor(colors.ink),
                        singleLine = true,
                        keyboardOptions = KeyboardOptions(imeAction = ImeAction.Send),
                        keyboardActions = KeyboardActions(onSend = { submitFollowUp(interruptMode) }),
                        modifier = Modifier
                            .fillMaxWidth()
                            .semantics { contentDescription = "Tell $targetLabel something" },
                    )
                }
            }
            AuraButton(
                spec = AuraButtonSpec(
                    label = if (interruptMode) "Interrupt" else "Send",
                    style = AuraButtonStyle.Solid,
                    size = AuraButtonSize.Card,
                    busy = busy,
                    disabled = locked || text.trim().isEmpty(),
                ),
                onClick = { submitFollowUp(interruptMode) },
            )
            AuraButton(
                spec = AuraButtonSpec(
                    label = "Mode",
                    style = AuraButtonStyle.Line,
                    size = AuraButtonSize.Row,
                    leadingIcon = AuraIcons.ChevronDown,
                    disabled = locked,
                    contentDescription = "Send options",
                ),
                onClick = { menuOpen = !menuOpen },
            )
        }
        if (menuOpen) {
            Row(
                horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
            ) {
                AuraPillChip(
                    label = "Send next",
                    selected = !interruptMode,
                    onClick = {
                        interruptMode = false
                        menuOpen = false
                    },
                )
                AuraPillChip(
                    label = "Interrupt now",
                    selected = interruptMode,
                    onClick = {
                        interruptMode = true
                        menuOpen = false
                        submitFollowUp(true)
                    },
                )
            }
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun TeamDetailTechnicalBlock(
    group: TeamGroup,
    task: TeamTask,
    actionError: FormattedTeamActionError?,
    detailError: FormattedTeamActionError?,
    mergeStrategy: String,
    onSelectMergeStrategy: (String) -> Unit,
    onCopyDiagnostics: () -> Unit,
) {
    val colors = LocalAuraColors.current
    val monoFont = LocalAuraMonoFont.current
    var expanded by remember(group.id, task.position) { mutableStateOf(false) }
    val shape = RoundedCornerShape(AuraRadius.Md)

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(shape)
            .background(colors.surface)
            .border(1.dp, colors.hairline, shape),
    ) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .heightIn(min = AuraTokens.Control.TouchMin)
                .semantics { stateDescription = if (expanded) "Expanded" else "Collapsed" }
                .clickable(role = Role.Button) { expanded = !expanded }
                .padding(horizontal = AuraSpacing.Md, vertical = AuraSpacing.Sm),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Text(
                text = "Technical details",
                style = MaterialTheme.typography.labelMedium,
                color = colors.ink2,
            )
            Icon(
                imageVector = if (expanded) AuraIcons.ChevronDown else AuraIcons.ChevronRight,
                contentDescription = null,
                tint = colors.ink3,
                modifier = Modifier.size(AuraIconSize.Xs),
            )
        }
        if (expanded) {
            HorizontalDivider(color = colors.hairline)
            Column(
                modifier = Modifier.padding(AuraSpacing.Md),
                verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
            ) {
                Text(
                    text = buildString {
                        appendLine("Group ID: ${sanitizeTeamText(group.id, 128)}")
                        appendLine("Round: ${group.round}")
                        appendLine("Position: ${task.position} (attempt ${task.attempt})")
                        if (task.childId.isNotBlank()) appendLine("Task ID: ${sanitizeTeamText(task.childId, 128)}")
                        if (task.changes.branch.isNotBlank()) appendLine("Branch: ${sanitizeTeamText(task.changes.branch, 160)}")
                        if (task.error != null) {
                            appendLine("Error code: ${sanitizeTeamText(task.error.code, 80).ifBlank { "unknown" }}")
                            appendLine("Error detail: ${sanitizeTeamText(task.error.message, 400).ifBlank { "none" }}")
                        }
                        if (!actionError?.rawDetail.isNullOrBlank()) {
                            appendLine("Last action error: ${sanitizeTeamText(actionError?.rawDetail, 400)}")
                        }
                        if (!detailError?.rawDetail.isNullOrBlank()) {
                            appendLine("Detail load error: ${sanitizeTeamText(detailError?.rawDetail, 400)}")
                        }
                    }.trimEnd(),
                    style = MaterialTheme.typography.bodySmall.copy(fontFamily = monoFont),
                    color = colors.ink2,
                )
                if (task.changes.state == "ready") {
                    Text(
                        text = "Merge strategy",
                        style = MaterialTheme.typography.labelSmall,
                        color = colors.ink3,
                    )
                    FlowRow(
                        horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
                        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
                    ) {
                        MERGE_STRATEGIES.forEach { strategy ->
                            AuraPillChip(
                                label = strategy,
                                selected = mergeStrategy == strategy,
                                compact = true,
                                onClick = { onSelectMergeStrategy(strategy) },
                            )
                        }
                    }
                }
                AuraButton(
                    spec = AuraButtonSpec(
                        label = "Copy diagnostics",
                        style = AuraButtonStyle.Line,
                        size = AuraButtonSize.Row,
                        leadingIcon = AuraIcons.Copy,
                    ),
                    onClick = onCopyDiagnostics,
                )
            }
        }
    }
}

internal fun buildTeamDiagnosticsJson(group: TeamGroup, task: TeamTask): String {
    val payload = buildJsonObject {
        put("group_id", group.id)
        put("round", group.round)
        put("group_state", group.state)
        put("position", task.position)
        put("attempt", task.attempt)
        put("child_id", task.childId)
        put("task_state", task.state)
    }
    return DIAGNOSTICS_JSON.encodeToString(JsonObject.serializer(), payload)
}
