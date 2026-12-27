package dev.aura.mobile.ui.components

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.Immutable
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
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import dev.aura.mobile.protocol.ApprovalCardView
import dev.aura.mobile.protocol.SessionSummary
import dev.aura.mobile.protocol.TeamGroup
import dev.aura.mobile.protocol.TeamTask
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.FormattedTeamActionError
import dev.aura.mobile.ui.state.InboxCopy
import dev.aura.mobile.ui.state.TeamDiffSheetState
import dev.aura.mobile.ui.state.TeamInlinePrivateOutput
import dev.aura.mobile.ui.state.describeTeamGroup
import dev.aura.mobile.ui.state.evaluateTeamApprovalPolicy
import dev.aura.mobile.ui.state.findGroupAttention
import dev.aura.mobile.ui.state.formatTeamCheckStatus
import dev.aura.mobile.ui.state.formatTeamDuration
import dev.aura.mobile.ui.state.formatTeamErrorMessage
import dev.aura.mobile.ui.state.formatTeamFocusTool
import dev.aura.mobile.ui.state.formatTeamMicrosUsd
import dev.aura.mobile.ui.state.isSettledTeamGroup
import dev.aura.mobile.ui.state.isSyntheticChildGroup
import dev.aura.mobile.ui.state.mapTeamTaskState
import dev.aura.mobile.ui.state.resolveTeamSessionTitle
import dev.aura.mobile.ui.state.sanitizeTeamMultiline
import dev.aura.mobile.ui.state.sanitizeTeamText
import dev.aura.mobile.ui.state.visibleTaskPersonaName
import dev.aura.mobile.ui.theme.AuraIconSize
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.AuraSpacing
import dev.aura.mobile.ui.theme.AuraTokens
import dev.aura.mobile.ui.theme.LocalAuraColors
import dev.aura.mobile.ui.theme.LocalAuraMonoFont

@Immutable
data class TeamWorkCardCallbacks(
    val onOpenTask: ((groupId: String, position: Int) -> Unit)? = null,
    val onOpenChat: ((sessionId: String) -> Unit)? = null,
    val onStopGroup: (TeamGroup) -> Unit = {},
    val onFinishGroup: (TeamGroup) -> Unit = {},
    val onExtendGroup: (TeamGroup) -> Unit = {},
    val onRetryGroup: (TeamGroup) -> Unit = {},
    val onAnswerQuestion: (group: TeamGroup, tokenId: String, answer: String) -> Unit = { _, _, _ -> },
    val onResolveApproval: (group: TeamGroup, tokenId: String, action: String) -> Unit = { _, _, _ -> },
    val onInspectApproval: (tokenId: String) -> Unit = {},
    val onMergeChanges: (group: TeamGroup, childId: String, strategy: String) -> Unit = { _, _, _ -> },
    val onInspectChanges: (group: TeamGroup, task: TeamTask) -> Unit = { _, _ -> },
    val onDiscardChanges: (group: TeamGroup, childId: String) -> Unit = { _, _ -> },
    val onReadPrivate: (group: TeamGroup, task: TeamTask) -> Unit = { _, _ -> },
    val onClosePrivateOutput: (groupId: String) -> Unit = {},
)

private fun buildTeamWorkCardModel(
    group: TeamGroup,
    callbacks: TeamWorkCardCallbacks,
    busyActionKey: String?,
    showSessionName: Boolean,
): Pair<WorkCardModel, Boolean> {
    val settled = isSettledTeamGroup(group)
    val isSynthetic = isSyntheticChildGroup(group.id)
    val presentation = describeTeamGroup(group)
    val tasks = group.tasks
    val firstPosition = tasks.firstOrNull()?.position ?: 1
    val privateTasks = tasks.filter { it.isPrivate }
    val readablePrivateTasks = privateTasks.filter {
        it.preview.isNotBlank() || it.state == "done" || it.state == "failed" || it.state == "cancelled"
    }
    val allPrivate = tasks.isNotEmpty() && privateTasks.size == tasks.size
    val checkStatus = formatTeamCheckStatus(group.check, settled)
    val isAnyBusy = busyActionKey != null

    val mappedTasks = tasks.map { task ->
        val personaName = visibleTaskPersonaName(task)
        val safeTaskTitle = sanitizeTeamText(task.title, 160).ifBlank { "Task ${task.position}" }
        val safePreview = sanitizeTeamText(task.preview, 400)
        val errInfo = task.error?.let { formatTeamErrorMessage(it) }
        val detail = when {
            errInfo != null && errInfo.text.isNotBlank() -> errInfo.text
            task.question != null -> "Waiting for your answer"
            task.approval != null -> "Waiting for permission"
            task.state == "running" -> {
                val focus = formatTeamFocusTool(task.focusTool)
                val elapsed = formatTeamDuration(task.startedAt, task.completedAt)
                if (elapsed.isNotBlank()) "$focus, $elapsed" else focus
            }
            task.state == "waiting" -> "Starts in a moment"
            task.changes.state == "ready" -> {
                val n = task.changes.files
                if (n > 0) "$n ${if (n == 1) "file" else "files"} changed, in a separate copy" else "Changes ready"
            }
            task.isPrivate && task.state == "done" -> "Saved locally"
            safePreview.isNotBlank() && !task.isPrivate -> safePreview
            else -> null
        }
        WorkCardTask(
            id = "${group.id}-${task.position}",
            title = safeTaskTitle,
            state = mapTeamTaskState(task),
            personaName = personaName,
            detail = detail,
            isPrivate = task.isPrivate && !allPrivate,
            onSelect = callbacks.onOpenTask?.let { open -> { open(group.id, task.position) } },
        )
    }

    val groupState = group.state.trim().lowercase()
    val doneCount = if (group.counts.total > 0) group.counts.done else tasks.count { it.state == "done" }

    var primaryAction: WorkCardAction? = null
    val secondaryActions = mutableListOf<WorkCardSecondaryAction>()

    when {
        (groupState == "working" || groupState == "checking") && group.queued -> {
            secondaryActions += WorkCardSecondaryAction(
                label = "Stop",
                style = WorkCardSecondaryStyle.Line,
                busy = busyActionKey == "stop:${group.id}",
                disabled = isAnyBusy && busyActionKey != "stop:${group.id}",
                onClick = { callbacks.onStopGroup(group) },
            )
        }
        groupState == "checking" -> {
            secondaryActions += WorkCardSecondaryAction(
                label = "Show it now",
                style = WorkCardSecondaryStyle.Line,
                busy = busyActionKey == "finish:${group.id}",
                disabled = isAnyBusy && busyActionKey != "finish:${group.id}",
                onClick = { callbacks.onFinishGroup(group) },
            )
            secondaryActions += WorkCardSecondaryAction(
                label = "Stop",
                style = WorkCardSecondaryStyle.Line,
                busy = busyActionKey == "stop:${group.id}",
                disabled = isAnyBusy && busyActionKey != "stop:${group.id}",
                onClick = { callbacks.onStopGroup(group) },
            )
        }
        groupState == "working" -> {
            secondaryActions += WorkCardSecondaryAction(
                label = "Stop",
                style = WorkCardSecondaryStyle.Line,
                busy = busyActionKey == "stop:${group.id}",
                disabled = isAnyBusy && busyActionKey != "stop:${group.id}",
                onClick = { callbacks.onStopGroup(group) },
            )
        }
        groupState == "paused_limit" -> {
            primaryAction = WorkCardAction(
                label = "Allow $1 more",
                busy = busyActionKey == "extend:${group.id}",
                disabled = isAnyBusy && busyActionKey != "extend:${group.id}",
                onClick = { callbacks.onExtendGroup(group) },
            )
            secondaryActions += WorkCardSecondaryAction(
                label = if (doneCount > 0) "Finish with these $doneCount" else "Finish now",
                style = WorkCardSecondaryStyle.Line,
                busy = busyActionKey == "finish:${group.id}",
                disabled = isAnyBusy && busyActionKey != "finish:${group.id}",
                onClick = { callbacks.onFinishGroup(group) },
            )
        }
        groupState == "partial" || groupState == "failed" -> {
            if (!isSynthetic) {
                primaryAction = WorkCardAction(
                    label = "Try again",
                    busy = busyActionKey == "retry:${group.id}",
                    disabled = isAnyBusy && busyActionKey != "retry:${group.id}",
                    onClick = { callbacks.onRetryGroup(group) },
                )
            }
        }
        groupState == "cancelled" -> {
            if (!isSynthetic) {
                secondaryActions += WorkCardSecondaryAction(
                    label = "Continue",
                    style = WorkCardSecondaryStyle.Line,
                    busy = busyActionKey == "retry:${group.id}",
                    disabled = isAnyBusy && busyActionKey != "retry:${group.id}",
                    onClick = { callbacks.onRetryGroup(group) },
                )
            }
        }
    }

    if (readablePrivateTasks.isNotEmpty()) {
        val targetPrivate = readablePrivateTasks.first()
        secondaryActions += WorkCardSecondaryAction(
            label = "Read",
            style = WorkCardSecondaryStyle.Line,
            busy = busyActionKey == "read:${targetPrivate.childId}",
            disabled = isAnyBusy && busyActionKey != "read:${targetPrivate.childId}",
            onClick = { callbacks.onReadPrivate(group, targetPrivate) },
        )
    }

    if (showSessionName && group.sessionId.isNotBlank() && callbacks.onOpenChat != null) {
        secondaryActions += WorkCardSecondaryAction(
            label = "Open chat",
            style = WorkCardSecondaryStyle.Ghost,
            onClick = { callbacks.onOpenChat.invoke(group.sessionId) },
        )
    }

    val elapsed = formatTeamDuration(group.createdAt, group.completedAt)
    val costLabel = when {
        group.costKnown && group.spentMicros > 0L -> formatTeamMicrosUsd(group.spentMicros)
        elapsed.isNotBlank() -> elapsed
        else -> null
    }
    val safeGroupTitle = sanitizeTeamText(group.title, 240)
    val safeSessionTitle = sanitizeTeamText(group.sessionTitle, 160)
    val safeCheckSummary = sanitizeTeamText(group.check.summary, 600)
    val progressParts = buildList {
        if (showSessionName && safeSessionTitle.isNotBlank()) add(safeSessionTitle)
        if (group.counts.total > 1 && groupState == "working") add("$doneCount of ${group.counts.total} done")
    }
    val progressLabel = progressParts.takeIf { it.isNotEmpty() }?.joinToString(" · ")

    val model = WorkCardModel(
        title = safeGroupTitle.ifBlank { presentation.headline },
        state = presentation.cardState,
        stateLabel = presentation.stateLabel,
        summary = presentation.summary.takeIf { it.isNotBlank() },
        progressLabel = progressLabel,
        costLabel = costLabel,
        checkStatus = checkStatus,
        checkSummary = safeCheckSummary.takeIf { it.isNotBlank() },
        isPrivate = allPrivate,
        tasks = mappedTasks,
        headerAction = callbacks.onOpenTask?.let { open ->
            WorkCardHeaderAction(
                label = "Details",
                contentDescription = "Open details for ${safeGroupTitle.ifBlank { "work" }}",
                onClick = { open(group.id, firstPosition) },
            )
        },
        primaryAction = primaryAction,
        secondaryActions = secondaryActions,
    )
    return model to presentation.hasUnknownError
}

@Composable
fun TeamWorkCard(
    group: TeamGroup,
    callbacks: TeamWorkCardCallbacks,
    approvals: List<ApprovalCardView> = emptyList(),
    canDecideApprovals: Boolean = true,
    questionAnswerSeqByToken: Map<String, Int> = emptyMap(),
    busyActionKey: String? = null,
    actionError: FormattedTeamActionError? = null,
    inlinePrivateOutput: TeamInlinePrivateOutput? = null,
    showSessionName: Boolean = false,
    highlighted: Boolean = false,
    modifier: Modifier = Modifier,
) {
    val colors = LocalAuraColors.current
    val (cardModel, hasUnknownError) = remember(group, callbacks, busyActionKey, showSessionName) {
        buildTeamWorkCardModel(group, callbacks, busyActionKey, showSessionName)
    }
    val highlightModifier = if (highlighted) {
        Modifier
            .clip(RoundedCornerShape(AuraRadius.Lg))
            .border(2.dp, colors.warn, RoundedCornerShape(AuraRadius.Lg))
    } else {
        Modifier
    }

    Column(
        modifier = modifier.fillMaxWidth().then(highlightModifier),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
    ) {
        WorkCard(model = cardModel)
        TeamWorkCardAttachments(
            group = group,
            callbacks = callbacks,
            approvals = approvals,
            canDecideApprovals = canDecideApprovals,
            questionAnswerSeqByToken = questionAnswerSeqByToken,
            busyActionKey = busyActionKey,
            actionError = actionError,
            inlinePrivateOutput = inlinePrivateOutput,
            hasUnknownError = hasUnknownError,
        )
    }
}

@Composable
private fun TeamWorkCardAttachments(
    group: TeamGroup,
    callbacks: TeamWorkCardCallbacks,
    approvals: List<ApprovalCardView>,
    canDecideApprovals: Boolean,
    questionAnswerSeqByToken: Map<String, Int>,
    busyActionKey: String?,
    actionError: FormattedTeamActionError?,
    inlinePrivateOutput: TeamInlinePrivateOutput?,
    hasUnknownError: Boolean,
) {
    val isAnyBusy = busyActionKey != null
    val settled = isSettledTeamGroup(group)
    val failedWithError = remember(group.tasks) { group.tasks.filter { it.error != null } }
    val showTechDetails = hasUnknownError ||
        (settled && failedWithError.isNotEmpty()) ||
        !actionError?.rawDetail.isNullOrBlank()

    group.tasks.forEach { task ->
        val safeTaskTitle = sanitizeTeamText(task.title, 160).ifBlank { "Task ${task.position}" }
        val q = task.question
        if (q != null) {
            TeamQuestionBlock(
                tokenId = q.tokenId,
                questionText = sanitizeTeamText(q.text, 1000),
                sourceName = visibleTaskPersonaName(task) ?: safeTaskTitle,
                sentSeq = questionAnswerSeqByToken[q.tokenId] ?: 0,
                busy = busyActionKey == "answer:${q.tokenId}",
                disabled = isAnyBusy && busyActionKey != "answer:${q.tokenId}",
                onSubmit = { answer -> callbacks.onAnswerQuestion(group, q.tokenId, answer) },
            )
        }
        val a = task.approval
        if (a != null) {
            val fullCard = approvals.firstOrNull { it.tokenId == a.tokenId }
            val policy = evaluateTeamApprovalPolicy(
                fullCard = fullCard,
                groupTainted = group.tainted,
                canDecideApprovals = canDecideApprovals,
            )
            TeamApprovalBlock(
                title = sanitizeTeamText(fullCard?.ask?.title, 400).ifBlank { sanitizeTeamText(a.summary, 400) },
                body = sanitizeTeamText(fullCard?.ask?.detail, 1000).takeIf { it.isNotBlank() },
                sourceName = visibleTaskPersonaName(task) ?: safeTaskTitle,
                canDecide = policy.canDecide,
                taintWarning = policy.taintWarning,
                requiresFullInspection = policy.requiresFullInspection,
                allowBusy = busyActionKey == "approval:${a.tokenId}:approve",
                denyBusy = busyActionKey == "approval:${a.tokenId}:reject",
                disabled = isAnyBusy && busyActionKey?.startsWith("approval:${a.tokenId}:") != true,
                onAllow = { callbacks.onResolveApproval(group, a.tokenId, "approve") },
                onDeny = { callbacks.onResolveApproval(group, a.tokenId, "reject") },
                onShowEverything = { callbacks.onInspectApproval(a.tokenId) },
            )
        }
        if (task.changes.state == "ready" && task.childId.isNotBlank()) {
            TeamChangesActionsBlock(
                files = task.changes.files,
                hasBranch = task.changes.branch.isNotBlank(),
                canDecide = canDecideApprovals,
                mergeBusy = busyActionKey == "merge:${task.childId}",
                discardBusy = busyActionKey == "discard:${task.childId}",
                disabled = isAnyBusy && busyActionKey?.endsWith(":${task.childId}") != true,
                onMerge = { callbacks.onMergeChanges(group, task.childId, "squash") },
                onSeeFirst = { callbacks.onInspectChanges(group, task) },
                onDiscard = { callbacks.onDiscardChanges(group, task.childId) },
            )
        }
    }

    if (inlinePrivateOutput != null) {
        TeamPrivateReaderCard(
            output = inlinePrivateOutput,
            onClose = { callbacks.onClosePrivateOutput(group.id) },
        )
    }

    if (actionError != null) {
        TeamActionErrorBanner(message = actionError.userMessage)
    }

    if (showTechDetails) {
        TeamTechnicalDetailsExpander(
            group = group,
            failedWithError = failedWithError,
            actionError = actionError,
        )
    }
}

@Composable
fun TeamQuestionBlock(
    tokenId: String,
    questionText: String,
    sourceName: String,
    sentSeq: Int = 0,
    busy: Boolean,
    disabled: Boolean = false,
    onSubmit: (String) -> Unit,
) {
    val colors = LocalAuraColors.current
    val safeQuestion = sanitizeTeamText(questionText, 1000)
    val safeSource = sanitizeTeamText(sourceName, 160)
    var draft by remember(tokenId) { mutableStateOf("") }
    LaunchedEffect(tokenId, sentSeq) {
        if (sentSeq > 0) {
            draft = ""
        }
    }
    val locked = busy || disabled
    val shape = RoundedCornerShape(AuraRadius.Md)
    val submitDraft: () -> Unit = {
        val clean = draft.trim()
        if (clean.isNotEmpty() && !locked) {
            onSubmit(clean)
        }
    }

    Column(
        modifier = Modifier.fillMaxWidth(),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
    ) {
        AttentionCard(
            model = AttentionCardModel(
                kind = AttentionCardKind.Question,
                title = safeQuestion,
                source = safeSource,
            ),
        )
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Box(
                modifier = Modifier
                    .weight(1f)
                    .heightIn(min = AuraTokens.Control.TouchMin)
                    .clip(shape)
                    .background(colors.surface)
                    .border(1.dp, colors.hairline, shape)
                    .padding(horizontal = AuraSpacing.Md, vertical = AuraSpacing.Sm),
                contentAlignment = Alignment.CenterStart,
            ) {
                if (draft.isEmpty()) {
                    Text(
                        text = "Write your answer...",
                        style = MaterialTheme.typography.bodyMedium,
                        color = colors.ink3,
                    )
                }
                BasicTextField(
                    value = draft,
                    onValueChange = { if (!locked) draft = it },
                    enabled = !locked,
                    textStyle = MaterialTheme.typography.bodyMedium.copy(color = colors.ink),
                    cursorBrush = SolidColor(colors.ink),
                    singleLine = true,
                    keyboardOptions = KeyboardOptions(imeAction = ImeAction.Send),
                    keyboardActions = KeyboardActions(onSend = { submitDraft() }),
                    modifier = Modifier
                        .fillMaxWidth()
                        .semantics { contentDescription = "Write your answer" },
                )
            }
            AuraButton(
                spec = AuraButtonSpec(
                    label = "Answer",
                    style = AuraButtonStyle.Solid,
                    size = AuraButtonSize.Card,
                    busy = busy,
                    disabled = disabled || draft.trim().isEmpty(),
                ),
                onClick = submitDraft,
            )
        }
    }
}

@Composable
fun TeamApprovalBlock(
    title: String,
    body: String?,
    sourceName: String,
    canDecide: Boolean = true,
    taintWarning: String? = null,
    requiresFullInspection: Boolean = false,
    allowBusy: Boolean,
    denyBusy: Boolean,
    disabled: Boolean = false,
    onAllow: () -> Unit,
    onDeny: () -> Unit,
    onShowEverything: (() -> Unit)? = null,
) {
    val safeTitle = sanitizeTeamText(title, 400)
    val safeBody = body?.let { sanitizeTeamText(it, 1000) }?.takeIf { it.isNotBlank() }
    val safeSource = sanitizeTeamText(sourceName, 160)
    val details = listOfNotNull(taintWarning?.takeIf { it.isNotBlank() })
    val helperText = when {
        !canDecide -> InboxCopy.DECIDE_ON_COMPUTER
        requiresFullInspection -> "Review the full request before allowing."
        else -> null
    }
    val secondaryActions = if (!canDecide) {
        emptyList()
    } else {
        buildList {
            if (requiresFullInspection && onShowEverything != null) {
                add(
                    AttentionSecondaryAction(
                        label = "Show everything",
                        style = AttentionSecondaryStyle.Line,
                        disabled = disabled || allowBusy || denyBusy,
                        onClick = onShowEverything,
                    ),
                )
            }
            add(
                AttentionSecondaryAction(
                    label = "Don't allow",
                    style = AttentionSecondaryStyle.Line,
                    busy = denyBusy,
                    disabled = disabled || allowBusy,
                    onClick = onDeny,
                ),
            )
        }
    }
    AttentionCard(
        model = AttentionCardModel(
            kind = AttentionCardKind.Permission,
            title = safeTitle,
            body = safeBody,
            source = safeSource,
            details = details,
            helperText = helperText,
            primaryAction = if (canDecide) {
                AttentionAction(
                    label = "Allow",
                    busy = allowBusy,
                    disabled = disabled || denyBusy || requiresFullInspection,
                    disabledReason = if (requiresFullInspection) "Show everything first" else null,
                    onClick = onAllow,
                )
            } else {
                null
            },
            secondaryActions = secondaryActions,
        ),
    )
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
fun TeamChangesActionsBlock(
    files: Int,
    hasBranch: Boolean,
    canDecide: Boolean = true,
    mergeBusy: Boolean,
    discardBusy: Boolean,
    disabled: Boolean = false,
    onMerge: () -> Unit,
    onSeeFirst: (() -> Unit)? = null,
    onDiscard: () -> Unit,
) {
    val colors = LocalAuraColors.current
    val shape = RoundedCornerShape(AuraRadius.Lg)
    val headline = if (files > 0) {
        "$files ${if (files == 1) "file" else "files"} changed, in a separate copy"
    } else {
        "Changes ready in a separate copy"
    }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(shape)
            .background(colors.surface)
            .border(1.dp, colors.hairline, shape)
            .padding(horizontal = AuraSpacing.Xl, vertical = AuraSpacing.Lg),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
    ) {
        Column(verticalArrangement = Arrangement.spacedBy(AuraSpacing.Xs)) {
            Row(
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
            ) {
                Icon(
                    imageVector = AuraIcons.GitBranch,
                    contentDescription = null,
                    tint = colors.ok,
                    modifier = Modifier.size(AuraIconSize.Sm),
                )
                Text(
                    text = headline,
                    style = MaterialTheme.typography.titleSmall,
                    color = colors.ink,
                )
            }
            Text(
                text = "Your project still has the old version until you use these changes.",
                style = MaterialTheme.typography.bodySmall,
                color = colors.ink2,
            )
            if (!canDecide) {
                Text(
                    text = InboxCopy.DECIDE_ON_COMPUTER,
                    style = MaterialTheme.typography.bodySmall.copy(fontWeight = FontWeight.Medium),
                    color = colors.ink2,
                )
            }
        }
        FlowRow(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
            verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
        ) {
            if (canDecide) {
                AuraButton(
                    spec = AuraButtonSpec(
                        label = "Use these changes",
                        style = AuraButtonStyle.Solid,
                        size = AuraButtonSize.Card,
                        busy = mergeBusy,
                        disabled = disabled || discardBusy,
                    ),
                    onClick = onMerge,
                )
            }
            if (onSeeFirst != null && hasBranch) {
                AuraButton(
                    spec = AuraButtonSpec(
                        label = "See them first",
                        style = AuraButtonStyle.Line,
                        size = AuraButtonSize.Card,
                        disabled = disabled,
                    ),
                    onClick = onSeeFirst,
                )
            }
            if (canDecide) {
                AuraButton(
                    spec = AuraButtonSpec(
                        label = "Throw away",
                        style = AuraButtonStyle.Danger,
                        size = AuraButtonSize.Card,
                        busy = discardBusy,
                        disabled = disabled || mergeBusy,
                    ),
                    onClick = onDiscard,
                )
            }
        }
    }
}

@Composable
private fun TeamPrivateReaderCard(
    output: TeamInlinePrivateOutput,
    onClose: () -> Unit,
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
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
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
                    style = MaterialTheme.typography.labelSmall.copy(fontWeight = FontWeight.Medium),
                    color = colors.ink2,
                )
            }
            AuraButton(
                spec = AuraButtonSpec(
                    label = "Close",
                    style = AuraButtonStyle.Ghost,
                    size = AuraButtonSize.Row,
                ),
                onClick = onClose,
            )
        }
        Text(
            text = sanitizeTeamMultiline(output.output, 16_000),
            style = MaterialTheme.typography.bodyMedium,
            color = colors.ink,
        )
    }
}

@Composable
fun TeamActionErrorBanner(
    message: String,
    modifier: Modifier = Modifier,
) {
    val colors = LocalAuraColors.current
    val shape = RoundedCornerShape(AuraRadius.Md)
    Row(
        modifier = modifier
            .fillMaxWidth()
            .clip(shape)
            .background(colors.dangerBg)
            .border(1.dp, colors.danger.copy(alpha = 0.35f), shape)
            .padding(horizontal = AuraSpacing.Md, vertical = AuraSpacing.Sm),
        horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Icon(
            imageVector = AuraIcons.AlertTriangle,
            contentDescription = null,
            tint = colors.danger,
            modifier = Modifier.size(AuraIconSize.Sm),
        )
        Text(
            text = message,
            style = MaterialTheme.typography.bodySmall,
            color = colors.danger,
            modifier = Modifier.weight(1f),
        )
    }
}

@Composable
private fun TeamTechnicalDetailsExpander(
    group: TeamGroup,
    failedWithError: List<TeamTask>,
    actionError: FormattedTeamActionError?,
) {
    val colors = LocalAuraColors.current
    val monoFont = LocalAuraMonoFont.current
    var expanded by remember(group.id) { mutableStateOf(false) }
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
                verticalArrangement = Arrangement.spacedBy(AuraSpacing.Xs),
            ) {
                Text(
                    text = "Group: ${sanitizeTeamText(group.id, 128)} (round ${group.round})",
                    style = MaterialTheme.typography.bodySmall.copy(fontFamily = monoFont),
                    color = colors.ink2,
                )
                failedWithError.forEach { task ->
                    val safeTitle = sanitizeTeamText(task.title, 160).ifBlank { "Task ${task.position}" }
                    val safeCode = sanitizeTeamText(task.error?.code, 80).ifBlank { "unknown" }
                    val safeDetail = sanitizeTeamText(task.error?.message, 400).ifBlank { "no detail" }
                    Text(
                        text = "$safeTitle: $safeCode — $safeDetail",
                        style = MaterialTheme.typography.bodySmall.copy(fontFamily = monoFont),
                        color = colors.ink2,
                    )
                }
                if (!actionError?.rawDetail.isNullOrBlank()) {
                    Text(
                        text = "Last error: ${sanitizeTeamText(actionError?.rawDetail, 400)}",
                        style = MaterialTheme.typography.bodySmall.copy(fontFamily = monoFont),
                        color = colors.ink2,
                    )
                }
            }
        }
    }
}

@Composable
fun OtherChatNotice(
    groups: List<TeamGroup>,
    activeSessionId: String,
    sessions: List<SessionSummary>,
    onJumpToChat: (sessionId: String, groupId: String) -> Unit,
    modifier: Modifier = Modifier,
) {
    if (activeSessionId.isBlank()) return
    val waitingGroups = remember(groups, activeSessionId) {
        groups.filter { it.sessionId.isNotBlank() && it.sessionId != activeSessionId && it.needsYou }
    }
    val first = waitingGroups.firstOrNull() ?: return
    val attention = remember(first) { findGroupAttention(first) }
    val chatTitle = remember(first, sessions) {
        resolveTeamSessionTitle(first.sessionId, first.sessionTitle, sessions)
    }
    val extraCount = waitingGroups.size - 1
    val safeFirstTitle = sanitizeTeamText(first.title, 200)
    val heading = when {
        attention != null && !attention.personaName.isNullOrBlank() -> "${attention.personaName}: ${attention.prompt}"
        attention != null -> attention.prompt
        else -> "${safeFirstTitle.ifBlank { "Work" }} needs you"
    }
    val subline = if (extraCount > 0) "In $chatTitle · $extraCount more waiting" else "In $chatTitle"
    val actionLabel = if (attention?.kind == "limit" || attention?.kind == "approval") "Review" else "Answer"

    val colors = LocalAuraColors.current
    val shape = RoundedCornerShape(AuraRadius.Md)
    Row(
        modifier = modifier
            .fillMaxWidth()
            .padding(horizontal = AuraSpacing.Lg, vertical = AuraSpacing.Sm)
            .clip(shape)
            .background(colors.bgAttention)
            .border(1.dp, colors.warn, shape)
            .semantics(mergeDescendants = true) {}
            .padding(horizontal = AuraSpacing.Md, vertical = AuraSpacing.Sm),
        horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Icon(
            imageVector = if (attention?.kind == "approval" || attention?.kind == "limit") {
                AuraIcons.Shield
            } else {
                AuraIcons.MessageSquare
            },
            contentDescription = null,
            tint = colors.warn,
            modifier = Modifier.size(AuraIconSize.Md),
        )
        Column(
            modifier = Modifier.weight(1f),
            verticalArrangement = Arrangement.spacedBy(2.dp),
        ) {
            Text(
                text = heading,
                style = MaterialTheme.typography.labelLarge.copy(fontWeight = FontWeight.SemiBold),
                color = colors.ink,
                maxLines = 2,
                overflow = TextOverflow.Ellipsis,
            )
            Text(
                text = subline,
                style = MaterialTheme.typography.bodySmall,
                color = colors.ink2,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
        }
        AuraButton(
            spec = AuraButtonSpec(
                label = actionLabel,
                style = AuraButtonStyle.Solid,
                size = AuraButtonSize.Row,
            ),
            onClick = { onJumpToChat(first.sessionId, first.id) },
        )
    }
}

@Composable
fun TeamDiffSheet(
    sheet: TeamDiffSheetState?,
    onDismiss: () -> Unit,
    onCopyDiff: (String) -> Unit,
) {
    val colors = LocalAuraColors.current
    val monoFont = LocalAuraMonoFont.current
    AuraModalBottomSheet(
        visible = sheet != null,
        onDismiss = onDismiss,
    ) {
        val current = sheet ?: return@AuraModalBottomSheet
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = AuraSpacing.Xl, vertical = AuraSpacing.Md)
                .verticalScroll(rememberScrollState()),
            verticalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
        ) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Text(
                    text = sanitizeTeamText(current.title, 200).ifBlank { "Changes preview" },
                    style = MaterialTheme.typography.titleMedium,
                    color = colors.ink,
                    modifier = Modifier.weight(1f),
                )
                AuraButton(
                    spec = AuraButtonSpec(
                        label = "Close",
                        style = AuraButtonStyle.Ghost,
                        size = AuraButtonSize.Row,
                    ),
                    onClick = onDismiss,
                )
            }
            when {
                current.loading -> {
                    AuraSkeleton(rows = 3, showAvatar = false, label = "Loading changes")
                }
                !current.error.isNullOrBlank() -> {
                    AuraLoadError(
                        variant = AuraLoadErrorVariant.Failed,
                        title = "Couldn't load the changes",
                        description = sanitizeTeamText(current.error, 400),
                    )
                }
                current.diff != null -> {
                    val diff = current.diff
                    val safeDiffStat = sanitizeTeamMultiline(diff.diffStat, 4_000)
                    val safePatch = sanitizeTeamMultiline(diff.patch, 65_536)
                    if (safeDiffStat.isNotBlank()) {
                        Text(
                            text = safeDiffStat,
                            style = MaterialTheme.typography.bodySmall.copy(fontFamily = monoFont),
                            color = colors.ink2,
                        )
                    }
                    if (safePatch.isNotBlank()) {
                        AuraDiffCard(
                            code = safePatch,
                            style = MaterialTheme.typography.bodySmall.copy(fontFamily = monoFont),
                            c = colors,
                            onCopyCode = onCopyDiff,
                        )
                    } else {
                        Text(
                            text = "No file differences found.",
                            style = MaterialTheme.typography.bodyMedium,
                            color = colors.ink2,
                        )
                    }
                }
            }
        }
    }
}
