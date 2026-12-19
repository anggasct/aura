package dev.aura.mobile.ui.screens

import androidx.compose.animation.AnimatedContent
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.core.FastOutSlowInEasing
import androidx.compose.animation.core.LinearEasing
import androidx.compose.animation.core.RepeatMode
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.animation.core.tween
import androidx.compose.animation.expandVertically
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.scaleIn
import androidx.compose.animation.scaleOut
import androidx.compose.animation.shrinkVertically
import androidx.compose.animation.togetherWith
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.ime
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.sizeIn
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.union
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyRow
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.text.selection.DisableSelection
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.derivedStateOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.hapticfeedback.HapticFeedbackType
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.platform.LocalHapticFeedback
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardCapitalization
import androidx.compose.ui.text.style.TextDecoration
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.aura.mobile.network.RealtimeConnectionState
import dev.aura.mobile.protocol.ApprovalCardView
import dev.aura.mobile.protocol.CanvasPanel
import dev.aura.mobile.protocol.ClarificationView
import dev.aura.mobile.protocol.FileAttachmentRef
import dev.aura.mobile.storage.OutboxMessage
import dev.aura.mobile.storage.OutboxState
import dev.aura.mobile.ui.components.CanvasStatusDot
import dev.aura.mobile.ui.components.IndeterminateProgressBar
import dev.aura.mobile.ui.components.MarkdownContent
import dev.aura.mobile.ui.components.PlatformImagePreview
import dev.aura.mobile.ui.components.buildLinkifiedText
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.ActiveToolActivity
import dev.aura.mobile.ui.state.AssistantSegment
import dev.aura.mobile.ui.state.AuraUiState
import dev.aura.mobile.ui.state.ChatTimelineItem
import dev.aura.mobile.ui.state.buildChatTimeline
import dev.aura.mobile.ui.state.formatApprovalBadgeText
import dev.aura.mobile.ui.state.formatRiskClassLabel
import dev.aura.mobile.ui.state.formatToolDisplayName
import dev.aura.mobile.ui.state.panelHudIsIndeterminate
import dev.aura.mobile.ui.state.panelHudProgressFraction
import dev.aura.mobile.ui.state.panelHudSubtitle
import dev.aura.mobile.ui.state.panelsForSession
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.LocalAuraColors
import dev.aura.mobile.ui.theme.LocalAuraMonoFont
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

@OptIn(ExperimentalLayoutApi::class)
@Composable
fun ChatScreen(
    state: AuraUiState,
    onOpenDrawer: () -> Unit,
    onOpenPersonaSheet: () -> Unit,
    onNewSession: () -> Unit,
    onOpenInbox: () -> Unit,
    onOpenCanvas: (String) -> Unit,
    onOpenAttachSheet: () -> Unit,
    onOpenVoice: () -> Unit,
    onSendMessage: (String) -> Unit,
    onDraftChange: (String) -> Unit = {},
    onRetryRefreshSession: () -> Unit = {},
    onRetryOutbox: (String) -> Unit = {},
    onDiscardOutbox: (String) -> Unit = {},
    onSetDeliveryMode: (String) -> Unit,
    onCancelTurn: () -> Unit,
    onContinueCrossChannel: () -> Unit,
    onInspectApproval: (String) -> Unit,
    onAnswerClarificationSelected: (ClarificationView, String, String, List<String>) -> Unit,
    onAnswerClarificationFreeText: (ClarificationView, String) -> Unit,
    onRemoveAttachment: (String) -> Unit,
    onLoadAttachmentPreview: (String) -> Unit,
    onOpenImageLightbox: (String) -> Unit = {},
    onSaveAttachment: (FileAttachmentRef) -> Unit = {},
    onOpenAttachment: (FileAttachmentRef) -> Unit = {},
    onShareAttachment: (FileAttachmentRef) -> Unit = {},
    onCopyText: (String) -> Unit,
    onShareText: (String) -> Unit,
) {
    val c = LocalAuraColors.current
    val haptics = LocalHapticFeedback.current
    val focusManager = LocalFocusManager.current
    val scope = rememberCoroutineScope()

    val draft = state.activeDraft
    var toolsExpanded by remember { mutableStateOf(false) }
    var elapsedSeconds by remember { mutableIntStateOf(0) }
    var forceScrollTrigger by remember { mutableIntStateOf(0) }
    val listState = rememberLazyListState()

    val isNearBottom by remember {
        derivedStateOf {
            val info = listState.layoutInfo
            val total = info.totalItemsCount
            if (total == 0 || !listState.canScrollForward) {
                true
            } else {
                val lastVisibleIndex = info.visibleItemsInfo.lastOrNull()?.index ?: 0
                lastVisibleIndex >= (total - 2).coerceAtLeast(0)
            }
        }
    }

    LaunchedEffect(state.turnRunning) {
        if (!state.turnRunning) {
            elapsedSeconds = 0
            toolsExpanded = false
            return@LaunchedEffect
        }
        elapsedSeconds = 0
        while (true) {
            delay(1_000L)
            elapsedSeconds++
        }
    }

    val sessionApprovals = remember(state.approvals, state.activeSessionId) {
        state.approvals.filter {
            (it.sessionId == state.activeSessionId || state.activeSessionId.isBlank()) &&
                (it.state == "opening" || it.state == "pending")
        }
    }
    val sessionClarifications = remember(state.clarifications, state.activeSessionId) {
        state.clarifications.filter {
            it.sessionId == state.activeSessionId &&
                (it.state == "opening" || it.state == "pending")
        }
    }
    val activeCanvasPanels = remember(state.canvasPanels, state.activeSessionId) {
        panelsForSession(state.canvasPanels, state.activeSessionId)
    }

    val activeSessionTitle = remember(state.sessions, state.activeSessionId) {
        state.sessions.firstOrNull { it.id == state.activeSessionId }?.title?.trim().orEmpty()
    }
    val personaTitle = state.activePersonaDisplayName
    val personaDescription = state.activePersonaSummary?.description.orEmpty()
    val timeline = remember(state.events) { buildChatTimeline(state.events) }
    val latestAssistantTurnKey = remember(timeline) {
        timeline.lastOrNull { it is ChatTimelineItem.AssistantTurn }?.key
    }

    LaunchedEffect(state.activeSessionId, forceScrollTrigger) {
        val count = listState.layoutInfo.totalItemsCount
        if (count > 0) {
            runCatching { listState.scrollToItem(count - 1) }
        }
    }

    LaunchedEffect(
        timeline.size,
        state.outbox.size,
        state.streamingBuffer.length,
        state.activeToolSteps.size,
        sessionApprovals.size,
        sessionClarifications.size,
    ) {
        if (isNearBottom) {
            val count = listState.layoutInfo.totalItemsCount
            if (count > 0) {
                runCatching { listState.scrollToItem(count - 1) }
            }
        }
    }

    val connDotAlpha = if (state.connectionState == RealtimeConnectionState.CONNECTED) {
        1f
    } else {
        val pulse = rememberInfiniteTransition(label = "conn-pulse")
        val a by pulse.animateFloat(
            initialValue = 0.35f,
            targetValue = 1f,
            animationSpec = infiniteRepeatable(
                animation = tween(durationMillis = 900, easing = LinearEasing),
                repeatMode = RepeatMode.Reverse,
            ),
            label = "conn-pulse-alpha",
        )
        a
    }

    Column(
        modifier = Modifier
            .fillMaxSize()
            .background(c.bg)
            .statusBarsPadding(),
    ) {
        Box(
            modifier = Modifier
                .fillMaxWidth()
                .height(54.dp)
                .padding(horizontal = 4.dp),
        ) {
            IconButton(
                onClick = onOpenDrawer,
                modifier = Modifier
                    .align(Alignment.CenterStart)
                    .size(48.dp),
            ) {
                Icon(AuraIcons.Menu, contentDescription = "Menu", tint = c.ink2, modifier = Modifier.size(21.dp))
            }

            Column(
                modifier = Modifier
                    .align(Alignment.Center)
                    .padding(horizontal = 104.dp)
                    .heightIn(min = 48.dp)
                    .clip(RoundedCornerShape(AuraRadius.Md))
                    .clickable(role = Role.Button, onClick = onOpenPersonaSheet)
                    .padding(horizontal = 10.dp, vertical = 4.dp),
                horizontalAlignment = Alignment.CenterHorizontally,
                verticalArrangement = Arrangement.Center,
            ) {
                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                    Box(
                        modifier = Modifier
                            .size(6.dp)
                            .alpha(connDotAlpha)
                            .clip(CircleShape)
                            .background(
                                if (state.connectionState == RealtimeConnectionState.CONNECTED) c.ok else c.warn,
                            ),
                    )
                    Text(
                        text = personaTitle,
                        style = MaterialTheme.typography.titleMedium,
                        color = c.ink,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                    Icon(
                        AuraIcons.ChevronDown,
                        contentDescription = "Switch persona",
                        tint = c.ink3,
                        modifier = Modifier.size(14.dp),
                    )
                }
                if (activeSessionTitle.isNotBlank()) {
                    Text(
                        text = activeSessionTitle,
                        style = MaterialTheme.typography.labelSmall.copy(fontWeight = FontWeight.Normal),
                        color = c.ink3,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                }
            }

            Row(
                modifier = Modifier.align(Alignment.CenterEnd),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                IconButton(
                    onClick = {
                        haptics.performHapticFeedback(HapticFeedbackType.TextHandleMove)
                        onNewSession()
                    },
                    modifier = Modifier.size(48.dp),
                ) {
                    Icon(AuraIcons.ComposeNew, contentDescription = "New chat", tint = c.ink2, modifier = Modifier.size(19.dp))
                }
                Box(modifier = Modifier.size(48.dp), contentAlignment = Alignment.Center) {
                    IconButton(onClick = onOpenInbox, modifier = Modifier.size(48.dp)) {
                        Icon(AuraIcons.Shield, contentDescription = "Approvals", tint = c.ink2, modifier = Modifier.size(20.dp))
                    }
                    if (state.openApprovalsCount > 0) {
                        Box(
                            modifier = Modifier
                                .align(Alignment.TopEnd)
                                .padding(top = 5.dp, end = 4.dp)
                                .heightIn(min = 18.dp)
                                .widthIn(min = 18.dp)
                                .clip(CircleShape)
                                .background(c.primaryBg)
                                .padding(horizontal = 5.dp, vertical = 1.dp),
                            contentAlignment = Alignment.Center,
                        ) {
                            Text(
                                text = formatApprovalBadgeText(state.openApprovalsCount),
                                color = c.primaryFg,
                                fontSize = 10.sp,
                                fontWeight = FontWeight.Bold,
                                maxLines = 1,
                            )
                        }
                    }
                }
            }
        }

        val streamRefreshError = state.streamRefreshError
        when {
            state.connectionState == RealtimeConnectionState.DISCONNECTED -> {
                StripBanner(
                    text = "Offline — messages queue locally",
                    actionLabel = null,
                    warn = true,
                    onAction = {},
                )
            }
            !streamRefreshError.isNullOrBlank() -> {
                StripBanner(
                    text = streamRefreshError,
                    actionLabel = "Retry",
                    warn = true,
                    onAction = onRetryRefreshSession,
                )
            }
            state.isReadOnlyCrossChannel -> {
                StripBanner(
                    text = "${state.activeSessionOrigin.replaceFirstChar { it.uppercase() }} session · read-only",
                    actionLabel = "Continue in App",
                    warn = false,
                    onAction = onContinueCrossChannel,
                )
            }
        }

        if (state.activeSessionTainted) {
            TaintedHairlineNotice()
        }

        LiveCanvasHudStrip(
            panels = activeCanvasPanels,
            onOpenPanel = onOpenCanvas,
        )

        Box(
            modifier = Modifier
                .weight(1f)
                .fillMaxWidth()
                .pointerInput(Unit) {
                    detectTapGestures(onTap = { focusManager.clearFocus() })
                },
        ) {
            LazyColumn(
                state = listState,
                modifier = Modifier.fillMaxSize(),
                contentPadding = PaddingValues(horizontal = 20.dp, vertical = 16.dp),
                verticalArrangement = Arrangement.spacedBy(18.dp),
            ) {
                val isLoadingSession = state.loadingSessionId != null &&
                    state.loadingSessionId == state.activeSessionId &&
                    timeline.isEmpty()

                if (isLoadingSession) {
                    item(key = "session-loading") {
                        SessionLoadingSkeleton()
                    }
                } else if (timeline.isEmpty() && state.outbox.isEmpty() && state.streamingBuffer.isEmpty() && !state.turnRunning) {
                    item(key = "empty") {
                        Box(
                            modifier = Modifier
                                .fillParentMaxHeight()
                                .fillMaxWidth(),
                            contentAlignment = Alignment.Center,
                        ) {
                            CalmEmptyState(
                                persona = state.activePersona,
                                personaTitle = personaTitle,
                                personaDescription = personaDescription,
                                readOnly = state.isReadOnlyCrossChannel,
                                onPickStarter = { prompt ->
                                    haptics.performHapticFeedback(HapticFeedbackType.TextHandleMove)
                                    onDraftChange(prompt)
                                },
                            )
                        }
                    }
                }

                items(
                    items = timeline,
                    key = { it.key },
                ) { item ->
                    when (item) {
                        is ChatTimelineItem.UserMessage -> {
                            UserMessageItem(
                                item = item,
                                attachmentPreviews = state.attachmentPreviews,
                                downloadingArtifactIds = state.downloadingArtifactIds,
                                onLoadAttachmentPreview = onLoadAttachmentPreview,
                                onOpenImageLightbox = onOpenImageLightbox,
                                onSaveAttachment = onSaveAttachment,
                                onOpenAttachment = onOpenAttachment,
                                onShareAttachment = onShareAttachment,
                                onCopyText = onCopyText,
                            )
                        }

                        is ChatTimelineItem.AssistantTurn -> {
                            val retryText = item.retryPrompt
                            val isLatestAssistantTurn = item.key == latestAssistantTurnKey
                            AssistantTurnItem(
                                item = item,
                                attachmentPreviews = state.attachmentPreviews,
                                downloadingArtifactIds = state.downloadingArtifactIds,
                                onLoadAttachmentPreview = onLoadAttachmentPreview,
                                onOpenImageLightbox = onOpenImageLightbox,
                                onSaveAttachment = onSaveAttachment,
                                onOpenAttachment = onOpenAttachment,
                                onShareAttachment = onShareAttachment,
                                onCopyText = onCopyText,
                                onShareText = onShareText,
                                onRetry = if (isLatestAssistantTurn && !state.isReadOnlyCrossChannel && !retryText.isNullOrBlank()) {
                                    {
                                        haptics.performHapticFeedback(HapticFeedbackType.TextHandleMove)
                                        onSendMessage(retryText)
                                        forceScrollTrigger++
                                    }
                                } else {
                                    null
                                },
                            )
                        }

                        is ChatTimelineItem.FailureNotice -> {
                            val retryText = item.retryPrompt
                            FailureNoticeItem(
                                detail = item.detail,
                                onRetry = if (!state.isReadOnlyCrossChannel && !retryText.isNullOrBlank()) {
                                    {
                                        haptics.performHapticFeedback(HapticFeedbackType.TextHandleMove)
                                        onSendMessage(retryText)
                                        forceScrollTrigger++
                                    }
                                } else {
                                    null
                                },
                            )
                        }
                    }
                }

                items(items = state.outbox, key = { it.idempotencyKey }) { item ->
                    OutboxItem(
                        message = item,
                        offline = state.connectionState == RealtimeConnectionState.DISCONNECTED,
                        onRetry = { onRetryOutbox(item.idempotencyKey) },
                        onDiscard = { onDiscardOutbox(item.idempotencyKey) },
                    )
                }

                if (state.turnRunning || state.activeToolSteps.isNotEmpty() || state.streamingBuffer.isNotBlank()) {
                    item(key = "live-turn") {
                        Column(
                            modifier = Modifier.fillMaxWidth(),
                            verticalArrangement = Arrangement.spacedBy(10.dp),
                        ) {
                            if (state.turnRunning || state.activeToolSteps.isNotEmpty()) {
                                WorkingActivityBlock(
                                    steps = state.activeToolSteps,
                                    streaming = state.streamingBuffer.isNotBlank(),
                                    elapsedSeconds = elapsedSeconds,
                                    expanded = toolsExpanded,
                                    onToggle = { if (state.activeToolSteps.isNotEmpty()) toolsExpanded = !toolsExpanded },
                                )
                            }
                            if (state.streamingBuffer.isNotBlank()) {
                                Column(
                                    modifier = Modifier.fillMaxWidth(),
                                    verticalArrangement = Arrangement.spacedBy(4.dp),
                                ) {
                                    SelectionContainer {
                                        MarkdownContent(
                                            text = state.streamingBuffer,
                                            onCopyCode = onCopyText,
                                            isStreaming = state.turnRunning,
                                        )
                                    }
                                    if (state.turnRunning) {
                                        StreamingCursor()
                                    }
                                }
                            }
                        }
                    }
                }

                items(items = sessionApprovals, key = { "apr:${it.tokenId}" }) { card ->
                    InlineApprovalBlock(card = card, onClick = { onInspectApproval(card.tokenId) })
                }

                items(items = sessionClarifications, key = { "clr:${it.tokenId}" }) { cl ->
                    InlineClarificationBlock(
                        card = cl,
                        onSubmitSelected = onAnswerClarificationSelected,
                        onSubmitFreeText = onAnswerClarificationFreeText,
                    )
                }

                item(key = "bottom-anchor") {
                    Spacer(modifier = Modifier.height(1.dp))
                }
            }

            androidx.compose.animation.AnimatedVisibility(
                visible = !isNearBottom && listState.layoutInfo.totalItemsCount > 0,
                modifier = Modifier
                    .align(Alignment.BottomEnd)
                    .padding(end = 16.dp, bottom = 12.dp),
                enter = fadeIn(tween(160)) + scaleIn(initialScale = 0.85f, animationSpec = tween(160)),
                exit = fadeOut(tween(140)) + scaleOut(targetScale = 0.85f, animationSpec = tween(140)),
            ) {
                Box(
                    modifier = Modifier
                        .size(48.dp)
                        .clip(CircleShape)
                        .background(c.surface2)
                        .border(1.dp, c.hairlineStrong, CircleShape)
                        .clickable(role = Role.Button) {
                            haptics.performHapticFeedback(HapticFeedbackType.TextHandleMove)
                            scope.launch {
                                val target = (listState.layoutInfo.totalItemsCount - 1).coerceAtLeast(0)
                                runCatching { listState.animateScrollToItem(target) }
                            }
                        },
                    contentAlignment = Alignment.Center,
                ) {
                    Icon(
                        AuraIcons.ArrowDown,
                        contentDescription = "Scroll to latest",
                        tint = c.ink,
                        modifier = Modifier.size(18.dp),
                    )
                }
            }
        }

        if (!state.isReadOnlyCrossChannel) {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .background(c.bg)
                    .windowInsetsPadding(WindowInsets.ime.union(WindowInsets.navigationBars))
                    .padding(horizontal = 14.dp, vertical = 10.dp),
                verticalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                val hasInput = draft.isNotBlank() || state.pendingAttachments.isNotEmpty()
                val submitCurrentDraft = {
                    if (hasInput) {
                        haptics.performHapticFeedback(HapticFeedbackType.TextHandleMove)
                        val textToSend = draft
                        onDraftChange("")
                        onSendMessage(textToSend)
                        forceScrollTrigger++
                    }
                }
                val stopCurrentTurn = {
                    haptics.performHapticFeedback(HapticFeedbackType.TextHandleMove)
                    onCancelTurn()
                }

                AnimatedVisibility(visible = state.turnRunning) {
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .padding(horizontal = 4.dp),
                        horizontalArrangement = Arrangement.SpaceBetween,
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Row(
                            modifier = Modifier
                                .clip(RoundedCornerShape(AuraRadius.Sm))
                                .background(c.surface)
                                .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Sm))
                                .padding(2.dp),
                            horizontalArrangement = Arrangement.spacedBy(2.dp),
                        ) {
                            listOf("steer", "queue", "interrupt").forEach { mode ->
                                val selected = state.deliveryMode.equals(mode, ignoreCase = true)
                                Box(
                                    modifier = Modifier
                                        .sizeIn(minWidth = 48.dp, minHeight = 48.dp)
                                        .clip(RoundedCornerShape(AuraRadius.Sm))
                                        .background(if (selected) c.surface2 else c.bg.copy(alpha = 0f))
                                        .clickable(role = Role.Button) { onSetDeliveryMode(mode) }
                                        .padding(horizontal = 10.dp),
                                    contentAlignment = Alignment.Center,
                                ) {
                                    Text(
                                        text = mode.replaceFirstChar { it.uppercase() },
                                        fontSize = 11.sp,
                                        fontWeight = FontWeight.Medium,
                                        color = if (selected) c.ink else c.ink3,
                                    )
                                }
                            }
                        }

                        if (hasInput) {
                            Row(
                                modifier = Modifier
                                    .sizeIn(minWidth = 48.dp, minHeight = 48.dp)
                                    .clip(RoundedCornerShape(AuraRadius.Sm))
                                    .background(c.surface)
                                    .border(1.dp, c.hairlineStrong, RoundedCornerShape(AuraRadius.Sm))
                                    .clickable(role = Role.Button, onClick = stopCurrentTurn)
                                    .padding(horizontal = 12.dp),
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(5.dp),
                            ) {
                                Box(
                                    modifier = Modifier
                                        .size(7.dp)
                                        .clip(RoundedCornerShape(1.5.dp))
                                        .background(c.danger),
                                )
                                Text(
                                    text = "Stop",
                                    fontSize = 11.sp,
                                    fontWeight = FontWeight.SemiBold,
                                    color = c.danger,
                                )
                            }
                        }
                    }
                }

                if (state.pendingAttachments.isNotEmpty() || state.uploadingAttachmentCount > 0) {
                    LazyRow(
                        modifier = Modifier.fillMaxWidth(),
                        horizontalArrangement = Arrangement.spacedBy(8.dp),
                    ) {
                        if (state.uploadingAttachmentCount > 0) {
                            item(key = "uploading-chip") {
                                Row(
                                    modifier = Modifier
                                        .clip(RoundedCornerShape(10.dp))
                                        .background(c.surface)
                                        .border(1.dp, c.hairline, RoundedCornerShape(10.dp))
                                        .padding(horizontal = 10.dp, vertical = 7.dp),
                                    verticalAlignment = Alignment.CenterVertically,
                                    horizontalArrangement = Arrangement.spacedBy(7.dp),
                                ) {
                                    CircularProgressIndicator(
                                        modifier = Modifier.size(14.dp),
                                        strokeWidth = 1.8.dp,
                                        color = c.ink,
                                    )
                                    Text(
                                        text = if (state.uploadingAttachmentCount > 1) {
                                            "Uploading ${state.uploadingAttachmentCount} files…"
                                        } else {
                                            "Uploading…"
                                        },
                                        style = MaterialTheme.typography.labelMedium,
                                        color = c.ink2,
                                    )
                                }
                            }
                        }
                        items(items = state.pendingAttachments, key = { it.artifactId }) { att ->
                            val isImage = att.kind.equals("image", ignoreCase = true)
                            if (isImage) {
                                LaunchedEffect(att.artifactId) {
                                    onLoadAttachmentPreview(att.artifactId)
                                }
                            }
                            val previewBytes = state.attachmentPreviews[att.artifactId]
                            Row(
                                modifier = Modifier
                                    .heightIn(min = 48.dp)
                                    .clip(RoundedCornerShape(AuraRadius.Md))
                                    .background(c.surface)
                                    .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Md))
                                    .clickable(role = Role.Button) { onRemoveAttachment(att.artifactId) }
                                    .padding(horizontal = 10.dp, vertical = 8.dp),
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(6.dp),
                            ) {
                                if (previewBytes != null) {
                                    PlatformImagePreview(
                                        bytes = previewBytes,
                                        contentDescription = att.filename,
                                        contentScale = ContentScale.Crop,
                                        maxWidthPx = 128,
                                        maxHeightPx = 128,
                                        cacheKey = att.artifactId,
                                        modifier = Modifier
                                            .size(26.dp)
                                            .clip(RoundedCornerShape(6.dp)),
                                    )
                                } else {
                                    Icon(
                                        imageVector = if (isImage) AuraIcons.Image else AuraIcons.File,
                                        contentDescription = null,
                                        tint = c.ink3,
                                        modifier = Modifier.size(15.dp),
                                    )
                                }
                                Text(
                                    text = att.filename,
                                    style = MaterialTheme.typography.labelMedium,
                                    color = c.ink2,
                                    maxLines = 1,
                                    overflow = TextOverflow.Ellipsis,
                                    modifier = Modifier.widthIn(max = 140.dp),
                                )
                                Icon(
                                    AuraIcons.Close,
                                    contentDescription = "Remove",
                                    tint = c.ink3,
                                    modifier = Modifier.size(12.dp),
                                )
                            }
                        }
                    }
                }

                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(AuraRadius.Xl))
                        .background(c.surface)
                        .border(1.dp, c.hairlineStrong, RoundedCornerShape(AuraRadius.Xl))
                        .padding(horizontal = 4.dp, vertical = 3.dp),
                    verticalAlignment = Alignment.Bottom,
                    horizontalArrangement = Arrangement.spacedBy(4.dp),
                ) {
                    IconButton(onClick = onOpenAttachSheet, modifier = Modifier.size(48.dp)) {
                        Icon(AuraIcons.Plus, contentDescription = "Attach", tint = c.ink2, modifier = Modifier.size(19.dp))
                    }

                    Box(modifier = Modifier.weight(1f).padding(vertical = 12.dp)) {
                        if (draft.isEmpty()) {
                            Text(
                                text = if (state.turnRunning) "Send follow-up…" else "Message $personaTitle",
                                style = MaterialTheme.typography.bodyLarge,
                                color = c.ink3,
                            )
                        }
                        BasicTextField(
                            value = draft,
                            onValueChange = onDraftChange,
                            textStyle = MaterialTheme.typography.bodyLarge.copy(color = c.ink),
                            cursorBrush = SolidColor(c.ink),
                            maxLines = 5,
                            keyboardOptions = KeyboardOptions(
                                capitalization = KeyboardCapitalization.Sentences,
                                imeAction = ImeAction.Default,
                            ),
                            modifier = Modifier.fillMaxWidth(),
                        )
                    }

                    val actionMode = when {
                        hasInput -> ComposerActionMode.SEND
                        state.turnRunning -> ComposerActionMode.WORKING_STOP
                        else -> ComposerActionMode.VOICE
                    }
                    ComposerActionButton(
                        mode = actionMode,
                        onSend = submitCurrentDraft,
                        onStop = stopCurrentTurn,
                        onVoice = onOpenVoice,
                    )
                }
            }
        } else {
            Spacer(modifier = Modifier.windowInsetsPadding(WindowInsets.navigationBars))
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun CalmEmptyState(
    persona: String,
    personaTitle: String,
    personaDescription: String,
    readOnly: Boolean,
    onPickStarter: (String) -> Unit,
) {
    val c = LocalAuraColors.current
    val (fallbackSubtitle, starters) = remember(persona) {
        when (persona.lowercase()) {
            "engineer" -> "Codebase analysis, patches, and focused test runs." to listOf(
                "Summarize recent repo status and open work",
                "Help me trace a failing test",
                "Draft an implementation plan for a feature",
            )
            "reviewer" -> "Read-only reviews focused on risk, edge cases, and clarity." to listOf(
                "Review the latest diff for regressions",
                "Check error handling and concurrency risks",
                "Audit API contract and naming consistency",
            )
            "researcher" -> "Synthesis across web sources and your Obsidian vault." to listOf(
                "Compare architectural trade-offs on a topic",
                "Search my notes for related prior decisions",
                "Summarize key takeaways with citations",
            )
            else -> "Quiet, continuous help across your devices." to listOf(
                "What's on my radar today?",
                "Help me think through a decision",
                "Draft a concise note or message",
                "Check pending approvals and tasks",
            )
        }
    }
    val subtitle = personaDescription.ifBlank { fallbackSubtitle }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .padding(vertical = 24.dp),
        horizontalAlignment = Alignment.Start,
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Text(
            text = personaTitle,
            style = MaterialTheme.typography.headlineSmall,
            color = c.ink,
        )
        Text(
            text = subtitle,
            style = MaterialTheme.typography.bodyMedium,
            color = c.ink3,
        )

        if (!readOnly) {
            FlowRow(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(top = 14.dp),
                horizontalArrangement = Arrangement.spacedBy(8.dp),
                verticalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                starters.forEach { prompt ->
                    Box(
                        modifier = Modifier
                            .heightIn(min = 48.dp)
                            .clip(RoundedCornerShape(AuraRadius.Md))
                            .background(c.surface)
                            .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Md))
                            .clickable(role = Role.Button) { onPickStarter(prompt) }
                            .padding(horizontal = 14.dp, vertical = 12.dp),
                        contentAlignment = Alignment.CenterStart,
                    ) {
                        Text(
                            text = prompt,
                            style = MaterialTheme.typography.bodyMedium,
                            color = c.ink2,
                        )
                    }
                }
            }
        }
    }
}

@Composable
private fun StreamingCursor() {
    val c = LocalAuraColors.current
    val infinite = rememberInfiniteTransition(label = "stream-cursor")
    val alpha by infinite.animateFloat(
        initialValue = 0.2f,
        targetValue = 0.9f,
        animationSpec = infiniteRepeatable(
            animation = tween(durationMillis = 650, easing = LinearEasing),
            repeatMode = RepeatMode.Reverse,
        ),
        label = "stream-cursor-alpha",
    )
    Box(
        modifier = Modifier
            .width(7.dp)
            .height(14.dp)
            .alpha(alpha)
            .clip(RoundedCornerShape(2.dp))
            .background(c.ink2),
    )
}

@Composable
private fun StripBanner(
    text: String,
    actionLabel: String?,
    warn: Boolean,
    onAction: () -> Unit,
) {
    val c = LocalAuraColors.current
    Column(modifier = Modifier.fillMaxWidth()) {
        HorizontalDivider(color = c.hairline)
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .background(if (warn) c.warnBg else c.surface)
                .padding(horizontal = 18.dp, vertical = 9.dp),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Text(
                text = text,
                style = MaterialTheme.typography.labelMedium,
                color = if (warn) c.warn else c.ink2,
                modifier = Modifier.weight(1f),
            )
            if (actionLabel != null) {
                Box(
                    modifier = Modifier
                        .sizeIn(minWidth = 48.dp, minHeight = 48.dp)
                        .clip(RoundedCornerShape(AuraRadius.Sm))
                        .clickable(role = Role.Button, onClick = onAction)
                        .padding(horizontal = 10.dp),
                    contentAlignment = Alignment.Center,
                ) {
                    Text(
                        text = actionLabel,
                        style = MaterialTheme.typography.labelMedium.copy(
                            fontWeight = FontWeight.SemiBold,
                            textDecoration = TextDecoration.Underline,
                        ),
                        color = c.ink,
                    )
                }
            }
        }
        HorizontalDivider(color = c.hairline)
    }
}

@Composable
private fun TaintedHairlineNotice() {
    val c = LocalAuraColors.current
    Column(modifier = Modifier.fillMaxWidth()) {
        HorizontalDivider(color = c.hairline)
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .background(c.surface)
                .padding(horizontal = 18.dp, vertical = 6.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            Box(
                modifier = Modifier
                    .size(5.dp)
                    .clip(CircleShape)
                    .background(c.warn),
            )
            Text(
                text = "External content in chat · review actions carefully",
                style = MaterialTheme.typography.labelSmall.copy(fontWeight = FontWeight.Medium),
                color = c.ink2,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
        }
        HorizontalDivider(color = c.hairline)
    }
}

@OptIn(ExperimentalFoundationApi::class)
@Composable
private fun UserMessageItem(
    item: ChatTimelineItem.UserMessage,
    attachmentPreviews: Map<String, ByteArray>,
    downloadingArtifactIds: Set<String>,
    onLoadAttachmentPreview: (String) -> Unit,
    onOpenImageLightbox: (String) -> Unit,
    onSaveAttachment: (FileAttachmentRef) -> Unit,
    onOpenAttachment: (FileAttachmentRef) -> Unit,
    onShareAttachment: (FileAttachmentRef) -> Unit,
    onCopyText: (String) -> Unit,
) {
    val c = LocalAuraColors.current
    val haptics = LocalHapticFeedback.current
    val linkified = remember(item.text, c) { buildLinkifiedText(item.text, c) }

    Column(
        modifier = Modifier.fillMaxWidth(),
        horizontalAlignment = Alignment.End,
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        item.imageArtifactIds.forEach { artifactId ->
            LaunchedEffect(artifactId) { onLoadAttachmentPreview(artifactId) }
            val bytes = attachmentPreviews[artifactId]
            if (bytes != null) {
                PlatformImagePreview(
                    bytes = bytes,
                    contentDescription = "Attachment",
                    contentScale = ContentScale.Fit,
                    cacheKey = artifactId,
                    modifier = Modifier
                        .widthIn(max = 280.dp)
                        .heightIn(max = 280.dp)
                        .clip(RoundedCornerShape(14.dp))
                        .border(1.dp, c.hairline, RoundedCornerShape(14.dp))
                        .clickable { onOpenImageLightbox(artifactId) },
                )
            } else {
                ImageLoadingPlaceholder(
                    modifier = Modifier
                        .width(200.dp)
                        .height(140.dp),
                )
            }
        }
        item.fileAttachments.forEach { file ->
            FileAttachmentCard(
                file = file,
                downloading = file.artifactId in downloadingArtifactIds,
                isUserSide = true,
                onOpen = onOpenAttachment,
                onSave = onSaveAttachment,
                onShare = onShareAttachment,
            )
        }
        if (item.text.isNotBlank()) {
            Box(
                modifier = Modifier
                    .widthIn(max = 316.dp)
                    .clip(RoundedCornerShape(topStart = 20.dp, topEnd = 20.dp, bottomStart = 20.dp, bottomEnd = 5.dp))
                    .background(c.bubbleUser)
                    .combinedClickable(
                        onClick = {},
                        onLongClick = {
                            haptics.performHapticFeedback(HapticFeedbackType.LongPress)
                            onCopyText(item.text)
                        },
                    )
                    .padding(horizontal = 15.dp, vertical = 10.dp),
            ) {
                Text(
                    text = linkified,
                    style = MaterialTheme.typography.bodyLarge,
                    color = c.ink,
                )
            }
        }
    }
}

@Composable
private fun AssistantTurnItem(
    item: ChatTimelineItem.AssistantTurn,
    attachmentPreviews: Map<String, ByteArray>,
    downloadingArtifactIds: Set<String>,
    onLoadAttachmentPreview: (String) -> Unit,
    onOpenImageLightbox: (String) -> Unit,
    onSaveAttachment: (FileAttachmentRef) -> Unit,
    onOpenAttachment: (FileAttachmentRef) -> Unit,
    onShareAttachment: (FileAttachmentRef) -> Unit,
    onCopyText: (String) -> Unit,
    onShareText: (String) -> Unit,
    onRetry: (() -> Unit)?,
) {
    val c = LocalAuraColors.current
    val haptics = LocalHapticFeedback.current
    var copied by remember(item.key) { mutableStateOf(false) }

    LaunchedEffect(copied) {
        if (copied) {
            delay(1_500L)
            copied = false
        }
    }

    Column(
        modifier = Modifier.fillMaxWidth(),
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        SelectionContainer {
            Column(
                modifier = Modifier.fillMaxWidth(),
                verticalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                item.segments.forEachIndexed { segIdx, segment ->
                    when (segment) {
                        is AssistantSegment.Text -> {
                            MarkdownContent(
                                text = segment.markdown,
                                onCopyCode = onCopyText,
                                muted = segment.isPrelude,
                            )
                        }

                        is AssistantSegment.Images -> {
                            segment.artifactIds.forEach { artifactId ->
                                LaunchedEffect(artifactId) { onLoadAttachmentPreview(artifactId) }
                                val bytes = attachmentPreviews[artifactId]
                                if (bytes != null) {
                                    PlatformImagePreview(
                                        bytes = bytes,
                                        contentDescription = "Attachment",
                                        contentScale = ContentScale.Fit,
                                        cacheKey = artifactId,
                                        modifier = Modifier
                                            .fillMaxWidth()
                                            .heightIn(max = 280.dp)
                                            .clip(RoundedCornerShape(12.dp))
                                            .border(1.dp, c.hairline, RoundedCornerShape(12.dp))
                                            .clickable { onOpenImageLightbox(artifactId) },
                                    )
                                } else {
                                    ImageLoadingPlaceholder(
                                        modifier = Modifier
                                            .fillMaxWidth()
                                            .height(180.dp),
                                    )
                                }
                            }
                        }

                        is AssistantSegment.Files -> {
                            DisableSelection {
                                Column(
                                    modifier = Modifier.fillMaxWidth(),
                                    verticalArrangement = Arrangement.spacedBy(8.dp),
                                ) {
                                    segment.files.forEach { file ->
                                        FileAttachmentCard(
                                            file = file,
                                            downloading = file.artifactId in downloadingArtifactIds,
                                            isUserSide = false,
                                            onOpen = onOpenAttachment,
                                            onSave = onSaveAttachment,
                                            onShare = onShareAttachment,
                                        )
                                    }
                                }
                            }
                        }

                        is AssistantSegment.ToolsSummary -> {
                            DisableSelection {
                                CompletedToolsPill(
                                    summary = segment,
                                    key = "${item.key}:tools:$segIdx",
                                )
                            }
                        }
                    }
                }
            }
        }

        if (item.copyableText.isNotBlank()) {
            Row(
                modifier = Modifier.padding(top = 2.dp),
                horizontalArrangement = Arrangement.spacedBy(4.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                QuietMessageAction(
                    icon = if (copied) AuraIcons.Check else AuraIcons.Copy,
                    label = if (copied) "Copied" else "Copy",
                    tint = if (copied) c.ok else c.ink3,
                    onClick = {
                        haptics.performHapticFeedback(HapticFeedbackType.TextHandleMove)
                        onCopyText(item.copyableText)
                        copied = true
                    },
                )
                QuietMessageAction(
                    icon = AuraIcons.Share,
                    label = "Share",
                    tint = c.ink3,
                    onClick = { onShareText(item.copyableText) },
                )
                if (onRetry != null) {
                    QuietMessageAction(
                        icon = AuraIcons.Retry,
                        label = "Retry",
                        tint = c.ink3,
                        onClick = onRetry,
                    )
                }
            }
        }
    }
}

@Composable
private fun FileAttachmentCard(
    file: FileAttachmentRef,
    downloading: Boolean,
    isUserSide: Boolean,
    onOpen: (FileAttachmentRef) -> Unit,
    onSave: (FileAttachmentRef) -> Unit,
    onShare: (FileAttachmentRef) -> Unit,
) {
    val c = LocalAuraColors.current
    val monoFont = LocalAuraMonoFont.current
    val haptics = LocalHapticFeedback.current
    val shape = RoundedCornerShape(AuraRadius.Md)
    val badgeLabel = remember(file.filename, file.mediaType) {
        fileExtensionBadge(file.filename, file.mediaType)
    }
    val subtitle = remember(file.sizeBytes, file.mediaType, badgeLabel) {
        val sizeText = formatFileSize(file.sizeBytes)
        val kindText = badgeLabel ?: file.mediaType.substringBefore(';').trim().ifBlank { "File" }
        if (sizeText.isNotEmpty()) {
            "$kindText · $sizeText"
        } else {
            file.mediaType.substringBefore(';').trim().ifBlank { kindText }
        }
    }

    Row(
        modifier = (if (isUserSide) Modifier.widthIn(max = 316.dp) else Modifier.fillMaxWidth())
            .clip(shape)
            .background(c.surface)
            .border(1.dp, c.hairline, shape)
            .clickable(enabled = !downloading) {
                haptics.performHapticFeedback(HapticFeedbackType.TextHandleMove)
                onOpen(file)
            }
            .padding(horizontal = 11.dp, vertical = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Box(
            modifier = Modifier
                .size(38.dp)
                .clip(RoundedCornerShape(10.dp))
                .background(c.surface2)
                .border(1.dp, c.hairline, RoundedCornerShape(10.dp)),
            contentAlignment = Alignment.Center,
        ) {
            if (badgeLabel != null) {
                Text(
                    text = badgeLabel,
                    fontFamily = monoFont,
                    fontWeight = FontWeight.Bold,
                    fontSize = if (badgeLabel.length >= 4) 9.5.sp else 10.5.sp,
                    letterSpacing = 0.2.sp,
                    color = c.ink2,
                    maxLines = 1,
                )
            } else {
                Icon(
                    imageVector = AuraIcons.File,
                    contentDescription = null,
                    tint = c.ink2,
                    modifier = Modifier.size(18.dp),
                )
            }
        }

        Column(
            modifier = Modifier.weight(1f),
            verticalArrangement = Arrangement.spacedBy(2.dp),
        ) {
            Text(
                text = file.filename.ifBlank { file.artifactId },
                style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.Medium),
                color = c.ink,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            Text(
                text = subtitle,
                style = MaterialTheme.typography.labelSmall.copy(
                    fontWeight = FontWeight.Normal,
                    fontFeatureSettings = "tnum",
                ),
                color = c.ink3,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
        }

        if (downloading) {
            Box(
                modifier = Modifier.size(34.dp),
                contentAlignment = Alignment.Center,
            ) {
                CircularProgressIndicator(
                    modifier = Modifier.size(18.dp),
                    strokeWidth = 2.dp,
                    color = c.ink2,
                )
            }
        } else {
            Row(
                verticalAlignment = Alignment.CenterVertically,
            ) {
                IconButton(
                    onClick = {
                        haptics.performHapticFeedback(HapticFeedbackType.TextHandleMove)
                        onSave(file)
                    },
                    modifier = Modifier.size(48.dp),
                ) {
                    Icon(
                        imageVector = AuraIcons.Download,
                        contentDescription = "Save to Downloads",
                        tint = c.ink2,
                        modifier = Modifier.size(18.dp),
                    )
                }
                IconButton(
                    onClick = {
                        haptics.performHapticFeedback(HapticFeedbackType.TextHandleMove)
                        onShare(file)
                    },
                    modifier = Modifier.size(48.dp),
                ) {
                    Icon(
                        imageVector = AuraIcons.Share,
                        contentDescription = "Share file",
                        tint = c.ink2,
                        modifier = Modifier.size(18.dp),
                    )
                }
            }
        }
    }
}

private fun fileExtensionBadge(filename: String, mediaType: String): String? {
    val cleanName = filename.trim()
    val dot = cleanName.lastIndexOf('.')
    if (dot in 1 until cleanName.length - 1) {
        val ext = cleanName.substring(dot + 1).trim()
        if (ext.length in 2..4 && ext.all { it.isLetterOrDigit() }) {
            return ext.uppercase()
        }
    }
    val mime = mediaType.substringBefore(';').trim().lowercase()
    return when (mime) {
        "application/pdf" -> "PDF"
        "text/plain" -> "TXT"
        "text/csv" -> "CSV"
        "text/markdown" -> "MD"
        "text/html" -> "HTML"
        "application/json" -> "JSON"
        "application/zip", "application/x-zip-compressed" -> "ZIP"
        "application/vnd.openxmlformats-officedocument.wordprocessingml.document" -> "DOCX"
        "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet" -> "XLSX"
        "application/vnd.openxmlformats-officedocument.presentationml.presentation" -> "PPTX"
        else -> null
    }
}

private fun formatFileSize(bytes: Long): String {
    if (bytes <= 0L) return ""
    if (bytes < 1024L) return "$bytes B"
    val kb = bytes / 1024.0
    if (kb < 1024.0) return "${formatTenths(kb)} KB"
    val mb = kb / 1024.0
    if (mb < 1024.0) return "${formatTenths(mb)} MB"
    val gb = mb / 1024.0
    return "${formatTenths(gb)} GB"
}

private fun formatTenths(value: Double): String {
    val scaled = kotlin.math.round(value * 10.0).toLong()
    val whole = scaled / 10L
    val frac = scaled % 10L
    return if (frac == 0L || whole >= 100L) "$whole" else "$whole.$frac"
}

@Composable
private fun CompletedToolsPill(
    summary: AssistantSegment.ToolsSummary,
    key: String,
) {
    val c = LocalAuraColors.current
    var expanded by remember(key) { mutableStateOf(false) }
    val label = "Used ${summary.totalCalls} ${if (summary.totalCalls == 1) "tool" else "tools"}"

    Column(
        modifier = Modifier
            .clip(RoundedCornerShape(AuraRadius.Md))
            .background(c.surface)
            .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Md)),
    ) {
        Row(
            modifier = Modifier
                .heightIn(min = 48.dp)
                .clickable(role = Role.Button) { expanded = !expanded }
                .padding(horizontal = 12.dp, vertical = 10.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            Icon(
                imageVector = AuraIcons.Check,
                contentDescription = null,
                tint = c.ok,
                modifier = Modifier.size(12.dp),
            )
            Text(
                text = label,
                style = MaterialTheme.typography.labelMedium,
                color = c.ink2,
            )
            Icon(
                imageVector = if (expanded) AuraIcons.ChevronUp else AuraIcons.ChevronDown,
                contentDescription = if (expanded) "Collapse tools" else "Expand tools",
                tint = c.ink3,
                modifier = Modifier.size(13.dp),
            )
        }

        AnimatedVisibility(visible = expanded) {
            Column(modifier = Modifier.fillMaxWidth()) {
                HorizontalDivider(color = c.hairline)
                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .padding(horizontal = 12.dp, vertical = 9.dp),
                    verticalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                    summary.tools.forEach { tool ->
                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.SpaceBetween,
                        ) {
                            Row(
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(7.dp),
                                modifier = Modifier.weight(1f),
                            ) {
                                Icon(
                                    imageVector = AuraIcons.Check,
                                    contentDescription = "Completed",
                                    tint = c.ok,
                                    modifier = Modifier.size(12.dp),
                                )
                                Text(
                                    text = formatToolDisplayName(tool.name),
                                    style = MaterialTheme.typography.bodyMedium,
                                    color = c.ink2,
                                    maxLines = 1,
                                    overflow = TextOverflow.Ellipsis,
                                )
                            }
                            if (tool.count > 1) {
                                Text(
                                    text = "×${tool.count}",
                                    style = MaterialTheme.typography.labelSmall,
                                    color = c.ink3,
                                    modifier = Modifier.padding(start = 8.dp),
                                )
                            }
                        }
                    }
                }
            }
        }
    }
}

@Composable
private fun FailureNoticeItem(
    detail: String,
    onRetry: (() -> Unit)?,
) {
    val c = LocalAuraColors.current
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(12.dp))
            .background(c.dangerBg)
            .border(1.dp, c.danger.copy(alpha = 0.28f), RoundedCornerShape(12.dp))
            .padding(horizontal = 14.dp, vertical = 12.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Icon(
            imageVector = AuraIcons.AlertTriangle,
            contentDescription = "Error",
            tint = c.danger,
            modifier = Modifier.size(16.dp),
        )
        Text(
            text = detail,
            style = MaterialTheme.typography.bodyMedium,
            color = c.ink,
            modifier = Modifier.weight(1f),
        )
        if (onRetry != null) {
            Row(
                modifier = Modifier
                    .sizeIn(minWidth = 48.dp, minHeight = 48.dp)
                    .clip(RoundedCornerShape(AuraRadius.Sm))
                    .background(c.surface)
                    .border(1.dp, c.hairlineStrong, RoundedCornerShape(AuraRadius.Sm))
                    .clickable(role = Role.Button, onClick = onRetry)
                    .padding(horizontal = 12.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(5.dp),
            ) {
                Icon(
                    imageVector = AuraIcons.Retry,
                    contentDescription = "Retry",
                    tint = c.ink,
                    modifier = Modifier.size(13.dp),
                )
                Text(
                    text = "Retry",
                    style = MaterialTheme.typography.labelSmall,
                    color = c.ink,
                )
            }
        }
    }
}

@Composable
private fun QuietMessageAction(
    icon: ImageVector,
    label: String,
    tint: Color,
    onClick: () -> Unit,
) {
    Row(
        modifier = Modifier
            .sizeIn(minWidth = 48.dp, minHeight = 48.dp)
            .clip(RoundedCornerShape(AuraRadius.Sm))
            .clickable(role = Role.Button, onClick = onClick)
            .padding(horizontal = 8.dp, vertical = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(5.dp),
    ) {
        Icon(icon, contentDescription = label, tint = tint, modifier = Modifier.size(14.dp))
        Text(label, style = MaterialTheme.typography.labelSmall, color = tint)
    }
}

@Composable
private fun SessionLoadingSkeleton() {
    val c = LocalAuraColors.current
    val infinite = rememberInfiniteTransition(label = "session-skeleton")
    val alpha by infinite.animateFloat(
        initialValue = 0.35f,
        targetValue = 0.78f,
        animationSpec = infiniteRepeatable(
            animation = tween(durationMillis = 820, easing = LinearEasing),
            repeatMode = RepeatMode.Reverse,
        ),
        label = "session-skeleton-alpha",
    )
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .padding(top = 12.dp),
        verticalArrangement = Arrangement.spacedBy(18.dp),
    ) {
        Box(
            modifier = Modifier
                .align(Alignment.End)
                .width(210.dp)
                .height(44.dp)
                .alpha(alpha)
                .clip(RoundedCornerShape(18.dp))
                .background(c.surface2),
        )
        Column(
            modifier = Modifier.fillMaxWidth(),
            verticalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            Box(
                modifier = Modifier
                    .fillMaxWidth(0.92f)
                    .height(16.dp)
                    .alpha(alpha)
                    .clip(RoundedCornerShape(6.dp))
                    .background(c.surface2),
            )
            Box(
                modifier = Modifier
                    .fillMaxWidth(0.76f)
                    .height(16.dp)
                    .alpha(alpha)
                    .clip(RoundedCornerShape(6.dp))
                    .background(c.surface2),
            )
            Box(
                modifier = Modifier
                    .fillMaxWidth(0.54f)
                    .height(16.dp)
                    .alpha(alpha)
                    .clip(RoundedCornerShape(6.dp))
                    .background(c.surface2),
            )
        }
        Box(
            modifier = Modifier
                .align(Alignment.End)
                .width(160.dp)
                .height(40.dp)
                .alpha(alpha)
                .clip(RoundedCornerShape(18.dp))
                .background(c.surface2),
        )
    }
}

@Composable
private fun ImageLoadingPlaceholder(modifier: Modifier = Modifier) {
    val c = LocalAuraColors.current
    val infinite = rememberInfiniteTransition(label = "img-skeleton")
    val alpha by infinite.animateFloat(
        initialValue = 0.35f,
        targetValue = 0.8f,
        animationSpec = infiniteRepeatable(
            animation = tween(durationMillis = 850, easing = LinearEasing),
            repeatMode = RepeatMode.Reverse,
        ),
        label = "img-skeleton-alpha",
    )
    Box(
        modifier = modifier
            .alpha(alpha)
            .clip(RoundedCornerShape(12.dp))
            .background(c.surface2)
            .border(1.dp, c.hairline, RoundedCornerShape(12.dp)),
    )
}

@Composable
private fun OutboxItem(
    message: OutboxMessage,
    offline: Boolean,
    onRetry: () -> Unit,
    onDiscard: () -> Unit,
) {
    val c = LocalAuraColors.current
    val failed = message.lastError != null || message.state == OutboxState.FAILED
    val hasProblem = failed || offline
    Column(
        modifier = Modifier.fillMaxWidth(),
        horizontalAlignment = Alignment.End,
        verticalArrangement = Arrangement.spacedBy(5.dp),
    ) {
        Box(
            modifier = Modifier
                .widthIn(max = 310.dp)
                .clip(RoundedCornerShape(topStart = 20.dp, topEnd = 20.dp, bottomStart = 20.dp, bottomEnd = 5.dp))
                .background(c.bubbleUser)
                .padding(horizontal = 15.dp, vertical = 11.dp),
        ) {
            Text(text = message.text.ifBlank { "(attachment)" }, style = MaterialTheme.typography.bodyLarge, color = c.ink)
        }
        Row(
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            Text(
                text = when {
                    message.lastError != null -> "Not sent · ${message.lastError}"
                    failed -> "Not sent"
                    offline -> "Offline · queued"
                    else -> "Sending…"
                },
                style = MaterialTheme.typography.labelSmall,
                color = if (hasProblem) c.warn else c.ink3,
            )
            if (failed) {
                Box(
                    modifier = Modifier
                        .sizeIn(minWidth = 48.dp, minHeight = 48.dp)
                        .clip(RoundedCornerShape(AuraRadius.Sm))
                        .background(c.surface)
                        .border(1.dp, c.hairlineStrong, RoundedCornerShape(AuraRadius.Sm))
                        .clickable(role = Role.Button, onClick = onRetry)
                        .padding(horizontal = 12.dp),
                    contentAlignment = Alignment.Center,
                ) {
                    Text("Retry", style = MaterialTheme.typography.labelSmall, color = c.ink)
                }
                Box(
                    modifier = Modifier
                        .sizeIn(minWidth = 48.dp, minHeight = 48.dp)
                        .clip(RoundedCornerShape(AuraRadius.Sm))
                        .background(c.dangerBg)
                        .border(1.dp, c.danger.copy(alpha = 0.3f), RoundedCornerShape(AuraRadius.Sm))
                        .clickable(role = Role.Button, onClick = onDiscard)
                        .padding(horizontal = 12.dp),
                    contentAlignment = Alignment.Center,
                ) {
                    Text("Discard", style = MaterialTheme.typography.labelSmall, color = c.danger)
                }
            }
        }
    }
}

private enum class ComposerActionMode {
    VOICE,
    SEND,
    WORKING_STOP,
}

@Composable
private fun ComposerActionButton(
    mode: ComposerActionMode,
    onSend: () -> Unit,
    onStop: () -> Unit,
    onVoice: () -> Unit,
) {
    val c = LocalAuraColors.current
    AnimatedContent(
        targetState = mode,
        transitionSpec = {
            (fadeIn(tween(150)) + scaleIn(initialScale = 0.86f, animationSpec = tween(150)))
                .togetherWith(fadeOut(tween(120)) + scaleOut(targetScale = 0.86f, animationSpec = tween(120)))
        },
        label = "composer-action",
    ) { current ->
        when (current) {
            ComposerActionMode.SEND -> {
                Box(
                    modifier = Modifier
                        .size(48.dp)
                        .clip(CircleShape)
                        .clickable(role = Role.Button, onClick = onSend),
                    contentAlignment = Alignment.Center,
                ) {
                    Box(
                        modifier = Modifier
                            .size(40.dp)
                            .clip(CircleShape)
                            .background(c.primaryBg),
                        contentAlignment = Alignment.Center,
                    ) {
                        Icon(
                            AuraIcons.ArrowUp,
                            contentDescription = "Send",
                            tint = c.primaryFg,
                            modifier = Modifier.size(18.dp),
                        )
                    }
                }
            }

            ComposerActionMode.WORKING_STOP -> {
                val infinite = rememberInfiniteTransition(label = "stop-ring")
                val sweepAngle by infinite.animateFloat(
                    initialValue = 0f,
                    targetValue = 360f,
                    animationSpec = infiniteRepeatable(
                        animation = tween(durationMillis = 1050, easing = LinearEasing),
                        repeatMode = RepeatMode.Restart,
                    ),
                    label = "stop-ring-rot",
                )
                Box(
                    modifier = Modifier
                        .size(48.dp)
                        .clip(CircleShape)
                        .clickable(role = Role.Button, onClick = onStop),
                    contentAlignment = Alignment.Center,
                ) {
                    Box(
                        modifier = Modifier
                            .size(40.dp)
                            .clip(CircleShape)
                            .background(c.surface2),
                        contentAlignment = Alignment.Center,
                    ) {
                        Canvas(modifier = Modifier.fillMaxSize()) {
                            val strokePx = 2.dp.toPx()
                            val inset = strokePx / 2f + 1.dp.toPx()
                            val arcSize = Size(size.width - inset * 2f, size.height - inset * 2f)
                            val topLeft = Offset(inset, inset)
                            drawArc(
                                color = c.hairlineStrong,
                                startAngle = 0f,
                                sweepAngle = 360f,
                                useCenter = false,
                                topLeft = topLeft,
                                size = arcSize,
                                style = Stroke(width = strokePx),
                            )
                            drawArc(
                                color = c.ink,
                                startAngle = sweepAngle,
                                sweepAngle = 110f,
                                useCenter = false,
                                topLeft = topLeft,
                                size = arcSize,
                                style = Stroke(width = strokePx, cap = StrokeCap.Round),
                            )
                        }
                        Box(
                            modifier = Modifier
                                .size(11.dp)
                                .clip(RoundedCornerShape(2.5.dp))
                                .background(c.ink),
                        )
                    }
                }
            }

            ComposerActionMode.VOICE -> {
                Box(
                    modifier = Modifier
                        .size(48.dp)
                        .clip(CircleShape)
                        .clickable(role = Role.Button, onClick = onVoice),
                    contentAlignment = Alignment.Center,
                ) {
                    Box(
                        modifier = Modifier
                            .size(40.dp)
                            .clip(CircleShape)
                            .background(c.surface2)
                            .border(1.dp, c.hairline, CircleShape),
                        contentAlignment = Alignment.Center,
                    ) {
                        Icon(
                            AuraIcons.Waveform,
                            contentDescription = "Voice chat",
                            tint = c.ink,
                            modifier = Modifier.size(18.dp),
                        )
                    }
                }
            }
        }
    }
}

@Composable
private fun WorkingActivityBlock(
    steps: List<ActiveToolActivity>,
    streaming: Boolean,
    elapsedSeconds: Int,
    expanded: Boolean,
    onToggle: () -> Unit,
) {
    val c = LocalAuraColors.current
    val monoFont = LocalAuraMonoFont.current
    val activeStep = steps.lastOrNull { it.running }
    val title = when {
        activeStep != null -> formatToolDisplayName(activeStep.toolName)
        streaming -> "Writing response"
        steps.isNotEmpty() -> "Working · ${steps.size} ${if (steps.size == 1) "step" else "steps"}"
        else -> "Thinking"
    }
    val elapsedLabel = when {
        elapsedSeconds >= 60 -> "${elapsedSeconds / 60}m ${(elapsedSeconds % 60).toString().padStart(2, '0')}s"
        elapsedSeconds > 0 -> "${elapsedSeconds}s"
        else -> ""
    }

    val infinite = rememberInfiniteTransition(label = "working-dots")
    val phase by infinite.animateFloat(
        initialValue = 0f,
        targetValue = 3f,
        animationSpec = infiniteRepeatable(
            animation = tween(durationMillis = 1200, easing = LinearEasing),
            repeatMode = RepeatMode.Restart,
        ),
        label = "working-phase",
    )

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Lg))
            .background(c.surface)
            .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Lg)),
    ) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .heightIn(min = 48.dp)
                .clickable(enabled = steps.isNotEmpty(), role = Role.Button, onClick = onToggle)
                .padding(horizontal = 14.dp, vertical = 12.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Row(
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(10.dp),
                modifier = Modifier.weight(1f),
            ) {
                Row(
                    horizontalArrangement = Arrangement.spacedBy(3.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    for (idx in 0 until 3) {
                        val dist = kotlin.math.abs(phase - idx.toFloat()).coerceAtMost(1.5f)
                        val dotAlpha = (1f - (dist / 1.5f) * 0.72f).coerceIn(0.24f, 1f)
                        Box(
                            modifier = Modifier
                                .size(5.dp)
                                .alpha(dotAlpha)
                                .clip(CircleShape)
                                .background(c.ink),
                        )
                    }
                }
                Text(
                    text = title,
                    style = MaterialTheme.typography.bodyMedium,
                    color = c.ink,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }

            Row(
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                if (elapsedLabel.isNotEmpty()) {
                    Text(
                        text = elapsedLabel,
                        fontFamily = monoFont,
                        fontSize = 11.sp,
                        color = c.ink3,
                    )
                }
                if (steps.isNotEmpty()) {
                    Icon(
                        imageVector = if (expanded) AuraIcons.ChevronUp else AuraIcons.ChevronDown,
                        contentDescription = if (expanded) "Collapse steps" else "Expand steps",
                        tint = c.ink3,
                        modifier = Modifier.size(14.dp),
                    )
                }
            }
        }

        AnimatedVisibility(visible = expanded && steps.isNotEmpty()) {
            Column(modifier = Modifier.fillMaxWidth()) {
                HorizontalDivider(color = c.hairline)
                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .padding(horizontal = 14.dp, vertical = 10.dp),
                    verticalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    steps.forEach { step ->
                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.SpaceBetween,
                        ) {
                            Row(
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(8.dp),
                                modifier = Modifier.weight(1f),
                            ) {
                                if (step.running) {
                                    Box(
                                        modifier = Modifier
                                            .size(6.dp)
                                            .clip(CircleShape)
                                            .background(c.ink),
                                    )
                                } else {
                                    Icon(
                                        AuraIcons.Check,
                                        contentDescription = "Done",
                                        tint = c.ok,
                                        modifier = Modifier.size(13.dp),
                                    )
                                }
                                Text(
                                    text = formatToolDisplayName(step.toolName),
                                    style = MaterialTheme.typography.bodyMedium,
                                    color = if (step.running) c.ink else c.ink2,
                                    maxLines = 1,
                                    overflow = TextOverflow.Ellipsis,
                                )
                            }
                            Text(
                                text = if (step.running) "running" else "done",
                                style = MaterialTheme.typography.labelSmall,
                                color = c.ink3,
                            )
                        }
                    }
                }
            }
        }
    }
}

@Composable
fun InlineApprovalBlock(
    card: ApprovalCardView,
    onClick: () -> Unit,
) {
    val c = LocalAuraColors.current
    val monoFont = LocalAuraMonoFont.current
    val settled = card.state != "opening" && card.state != "pending"
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Lg))
            .background(c.surface)
            .border(1.dp, c.hairlineStrong, RoundedCornerShape(AuraRadius.Lg))
            .clickable(role = Role.Button, onClick = onClick)
            .padding(14.dp),
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.SpaceBetween) {
            val kicker = when {
                settled -> "${card.decision ?: card.state} · ${card.resolvedSurface ?: "synced"}"
                !card.taintSource.isNullOrBlank() -> "APPROVAL REQUIRED · EXTERNAL CONTENT"
                else -> "APPROVAL REQUIRED"
            }
            Text(
                text = kicker.uppercase(),
                style = MaterialTheme.typography.labelSmall,
                color = if (settled) c.ok else c.warn,
            )
            Text(
                text = formatRiskClassLabel(card.riskClass),
                style = MaterialTheme.typography.labelSmall,
                color = if (card.riskClass == "destructive" || card.riskClass == "trust_grant") c.danger else c.ink3,
            )
        }

        Text(
            text = card.cardText.ifBlank { formatToolDisplayName(card.toolName) },
            fontFamily = monoFont,
            fontSize = 12.sp,
            lineHeight = 18.sp,
            color = c.ink,
            maxLines = 3,
            overflow = TextOverflow.Ellipsis,
        )

        HorizontalDivider(color = c.hairline)
        Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.SpaceBetween) {
            Text(
                text = if (card.unlockRequired && !settled) "Biometric unlock required" else "Verified action details",
                style = MaterialTheme.typography.labelMedium,
                color = c.ink2,
            )
            Text(
                text = if (settled) "Details" else "Review →",
                style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                color = c.ink,
            )
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun InlineClarificationBlock(
    card: ClarificationView,
    onSubmitSelected: (ClarificationView, String, String, List<String>) -> Unit,
    onSubmitFreeText: (ClarificationView, String) -> Unit,
) {
    val c = LocalAuraColors.current
    val q = card.questions.getOrNull(card.currentIndex) ?: card.questions.firstOrNull() ?: return
    var selected by remember(card.tokenId, q.id) { mutableStateOf(setOf<String>()) }
    var showOther by remember(card.tokenId, q.id) { mutableStateOf(card.awaitingFreeText) }
    var otherText by remember(card.tokenId, q.id) { mutableStateOf("") }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(14.dp))
            .background(c.surface)
            .border(1.dp, c.hairline, RoundedCornerShape(14.dp))
            .padding(14.dp),
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        if (card.questions.size > 1) {
            Text(
                text = "Question ${card.currentIndex + 1} of ${card.questions.size}",
                style = MaterialTheme.typography.labelSmall,
                color = c.ink3,
            )
        }
        Text(text = q.prompt, style = MaterialTheme.typography.bodyMedium, color = c.ink)

        FlowRow(
            horizontalArrangement = Arrangement.spacedBy(8.dp),
            verticalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            q.options.forEach { opt ->
                val isPicked = opt.label in selected
                Box(
                    modifier = Modifier
                        .heightIn(min = 48.dp)
                        .clip(CircleShape)
                        .background(if (isPicked) c.primaryBg else c.bg)
                        .border(1.dp, if (isPicked) c.primaryBg else c.hairlineStrong, CircleShape)
                        .clickable(role = Role.Button) {
                            if (q.multiSelect) {
                                selected = if (isPicked) selected - opt.label else selected + opt.label
                            } else {
                                onSubmitSelected(card, q.id, q.prompt, listOf(opt.label))
                            }
                        }
                        .padding(horizontal = 14.dp, vertical = 12.dp),
                    contentAlignment = Alignment.Center,
                ) {
                    Text(
                        text = opt.label,
                        style = MaterialTheme.typography.labelMedium,
                        color = if (isPicked) c.primaryFg else c.ink,
                    )
                }
            }

            Box(
                modifier = Modifier
                    .heightIn(min = 48.dp)
                    .clip(CircleShape)
                    .border(1.dp, c.hairline, CircleShape)
                    .clickable(role = Role.Button) { showOther = !showOther }
                    .padding(horizontal = 14.dp, vertical = 12.dp),
                contentAlignment = Alignment.Center,
            ) {
                Text("Other…", style = MaterialTheme.typography.labelMedium, color = c.ink2)
            }
        }

        if (q.multiSelect && selected.isNotEmpty()) {
            Box(
                modifier = Modifier
                    .heightIn(min = 48.dp)
                    .clip(RoundedCornerShape(AuraRadius.Md))
                    .background(c.primaryBg)
                    .clickable(role = Role.Button) { onSubmitSelected(card, q.id, q.prompt, selected.toList()) }
                    .padding(horizontal = 16.dp, vertical = 12.dp),
                contentAlignment = Alignment.Center,
            ) {
                Text(
                    text = "Submit (${selected.size})",
                    style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                    color = c.primaryFg,
                )
            }
        }

        if (showOther) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .heightIn(min = 48.dp)
                    .clip(RoundedCornerShape(AuraRadius.Md))
                    .background(c.bg)
                    .border(1.dp, c.hairlineStrong, RoundedCornerShape(AuraRadius.Md))
                    .padding(start = 12.dp, end = 4.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                Box(modifier = Modifier.weight(1f).padding(vertical = 10.dp)) {
                    if (otherText.isEmpty()) {
                        Text("Write custom answer", style = MaterialTheme.typography.bodyMedium, color = c.ink3)
                    }
                    BasicTextField(
                        value = otherText,
                        onValueChange = { otherText = it },
                        textStyle = MaterialTheme.typography.bodyMedium.copy(color = c.ink),
                        cursorBrush = SolidColor(c.ink),
                        modifier = Modifier.fillMaxWidth(),
                    )
                }
                Box(
                    modifier = Modifier
                        .sizeIn(minWidth = 48.dp, minHeight = 48.dp)
                        .clip(RoundedCornerShape(AuraRadius.Sm))
                        .clickable(enabled = otherText.isNotBlank(), role = Role.Button) {
                            onSubmitFreeText(card, otherText)
                            otherText = ""
                        }
                        .padding(horizontal = 10.dp),
                    contentAlignment = Alignment.Center,
                ) {
                    Text(
                        text = "Send",
                        style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                        color = if (otherText.isNotBlank()) c.ink else c.ink3,
                    )
                }
            }
        }
    }
}

@Composable
private fun LiveCanvasHudStrip(
    panels: List<CanvasPanel>,
    onOpenPanel: (String) -> Unit,
) {
    val c = LocalAuraColors.current
    val haptics = LocalHapticFeedback.current
    var lastTopPanel by remember { mutableStateOf<CanvasPanel?>(null) }
    var lastCount by remember { mutableIntStateOf(0) }
    if (panels.isNotEmpty()) {
        lastTopPanel = panels.first()
        lastCount = panels.size
    }

    AnimatedVisibility(
        visible = panels.isNotEmpty(),
        enter = fadeIn(tween(180)) + expandVertically(tween(220, easing = FastOutSlowInEasing)),
        exit = fadeOut(tween(150)) + shrinkVertically(tween(180, easing = FastOutSlowInEasing)),
    ) {
        val topPanel = panels.firstOrNull() ?: lastTopPanel ?: return@AnimatedVisibility
        val panelCount = if (panels.isNotEmpty()) panels.size else lastCount
        val summary = remember(topPanel) { panelHudSubtitle(topPanel) }
        val progressFraction = remember(topPanel) { panelHudProgressFraction(topPanel) }
        val indeterminate = remember(topPanel) { panelHudIsIndeterminate(topPanel) }
        val animatedProgress by animateFloatAsState(
            targetValue = progressFraction ?: 0f,
            animationSpec = tween(durationMillis = 260, easing = FastOutSlowInEasing),
            label = "canvas-hud-progress",
        )
        val shape = RoundedCornerShape(14.dp)

        Column(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 14.dp, vertical = 4.dp)
                .clip(shape)
                .background(c.surface)
                .border(1.dp, c.hairline, shape)
                .clickable {
                    haptics.performHapticFeedback(HapticFeedbackType.TextHandleMove)
                    onOpenPanel(topPanel.id)
                }
                .padding(horizontal = 12.dp, vertical = 9.dp),
            verticalArrangement = Arrangement.spacedBy(7.dp),
        ) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                CanvasStatusDot(status = topPanel.status, sizeDp = 7.5f)
                Column(
                    modifier = Modifier.weight(1f),
                    verticalArrangement = Arrangement.spacedBy(1.dp),
                ) {
                    Text(
                        text = topPanel.title.ifBlank { topPanel.kind.replaceFirstChar { it.uppercase() } },
                        style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.SemiBold),
                        color = c.ink,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                    if (summary.isNotBlank()) {
                        Text(
                            text = summary,
                            style = MaterialTheme.typography.labelMedium.copy(fontFeatureSettings = "tnum"),
                            color = c.ink2,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                        )
                    }
                }
                if (panelCount > 1) {
                    Box(
                        modifier = Modifier
                            .clip(RoundedCornerShape(99.dp))
                            .background(c.surface2)
                            .border(1.dp, c.hairline, RoundedCornerShape(99.dp))
                            .padding(horizontal = 7.dp, vertical = 2.dp),
                    ) {
                        Text(
                            text = "+${panelCount - 1}",
                            style = MaterialTheme.typography.labelSmall.copy(
                                fontSize = 10.5.sp,
                                fontWeight = FontWeight.SemiBold,
                                fontFeatureSettings = "tnum",
                            ),
                            color = c.ink2,
                        )
                    }
                }
                Icon(
                    imageVector = AuraIcons.ChevronRight,
                    contentDescription = "Open Live Canvas",
                    tint = c.ink3,
                    modifier = Modifier.size(15.dp),
                )
            }

            if (indeterminate) {
                IndeterminateProgressBar(
                    trackColor = c.surface2,
                    fillColor = c.primaryBg,
                    modifier = Modifier
                        .fillMaxWidth()
                        .height(3.dp),
                )
            } else if (progressFraction != null) {
                Box(
                    modifier = Modifier
                        .fillMaxWidth()
                        .height(3.dp)
                        .clip(RoundedCornerShape(99.dp))
                        .background(c.surface2),
                ) {
                    if (animatedProgress > 0f) {
                        Box(
                            modifier = Modifier
                                .fillMaxHeight()
                                .fillMaxWidth(animatedProgress)
                                .clip(RoundedCornerShape(99.dp))
                                .background(c.primaryBg),
                        )
                    }
                }
            }
        }
    }
}
