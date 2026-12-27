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
import androidx.compose.foundation.layout.defaultMinSize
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
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.derivedStateOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshotFlow
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Brush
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
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.selected
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardCapitalization
import androidx.compose.ui.text.style.LineHeightStyle
import androidx.compose.ui.text.style.TextDecoration
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.aura.mobile.network.RealtimeConnectionState
import dev.aura.mobile.protocol.ActivityRunItem
import dev.aura.mobile.protocol.ApprovalCardView
import dev.aura.mobile.protocol.CanvasPanel
import dev.aura.mobile.protocol.BudgetLimitFailure
import dev.aura.mobile.protocol.ClarificationView
import dev.aura.mobile.protocol.FileAttachmentRef
import dev.aura.mobile.protocol.sanitizeUntrustedDisplay
import dev.aura.mobile.storage.OutboxMessage
import dev.aura.mobile.storage.OutboxState
import dev.aura.mobile.ui.components.ActiveTurnOverridesStrip
import dev.aura.mobile.ui.components.AuraActionButton
import dev.aura.mobile.ui.components.BudgetLimitChatCard
import dev.aura.mobile.ui.components.AuraButtonVariant
import dev.aura.mobile.ui.components.AuraIconAction
import dev.aura.mobile.ui.components.AuraModalBottomSheet
import dev.aura.mobile.ui.components.AuraPillChip
import dev.aura.mobile.ui.components.AuraSegmentOption
import dev.aura.mobile.ui.components.AuraSegmentedControl
import dev.aura.mobile.ui.components.AuraTextField
import dev.aura.mobile.ui.components.AuraTopBar
import dev.aura.mobile.ui.components.CanvasStatusDot
import dev.aura.mobile.ui.components.CommandTimelineCard
import dev.aura.mobile.ui.components.InboxItemCard
import dev.aura.mobile.ui.components.InboxItemCardCallbacks
import dev.aura.mobile.ui.components.InboxItemCardState
import dev.aura.mobile.ui.components.OtherChatNotice
import dev.aura.mobile.ui.components.TeamWorkCard
import dev.aura.mobile.ui.components.TeamWorkCardCallbacks
import dev.aura.mobile.ui.components.IndeterminateProgressBar
import dev.aura.mobile.ui.components.MarkdownContent
import dev.aura.mobile.ui.components.PlatformImagePreview
import dev.aura.mobile.ui.components.SlashAutocompleteSheet
import dev.aura.mobile.ui.components.TurnControlsSheetCallbacks
import dev.aura.mobile.ui.components.TurnControlsSheetContent
import dev.aura.mobile.ui.components.TurnControlsSheetState
import dev.aura.mobile.ui.components.buildLinkifiedText
import dev.aura.mobile.ui.components.currentEpochMillis
import dev.aura.mobile.ui.components.hasActiveTurnOverrides
import dev.aura.mobile.ui.components.rememberReducedMotionEnabled
import dev.aura.mobile.ui.components.rememberSandboxExpiryCountdown
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.ActiveToolActivity
import dev.aura.mobile.ui.state.AssistantSegment
import dev.aura.mobile.ui.state.AuraUiState
import dev.aura.mobile.ui.state.ChatTimelineItem
import dev.aura.mobile.ui.state.CommandTimelineEntry
import dev.aura.mobile.ui.state.DeliveryModeOptions
import dev.aura.mobile.ui.state.InboxAskAboutDraft
import dev.aura.mobile.ui.state.InboxCardFeedbackState
import dev.aura.mobile.ui.state.InboxCopy
import dev.aura.mobile.ui.state.InlineFailureGroup
import dev.aura.mobile.ui.state.LiveActivityBannerState
import dev.aura.mobile.ui.state.LiveBannerPriority
import dev.aura.mobile.ui.state.RunDetailTab
import dev.aura.mobile.ui.state.SlashCommandEngine
import dev.aura.mobile.ui.state.buildChatTimeline
import dev.aura.mobile.ui.state.computeElapsedSeconds
import dev.aura.mobile.ui.state.extractDesktopApprovalPreviewArtifactId
import dev.aura.mobile.ui.state.filterDeduplicatedSessionClarifications
import dev.aura.mobile.ui.state.formatApprovalBadgeText
import dev.aura.mobile.ui.state.formatElapsedCompact
import dev.aura.mobile.ui.state.formatFailureDiagnosticsBundle
import dev.aura.mobile.ui.state.formatRiskClassLabel
import dev.aura.mobile.ui.state.followUpPlaceholder
import dev.aura.mobile.ui.state.formatToolDisplayName
import dev.aura.mobile.ui.state.groupTurnFailures
import dev.aura.mobile.ui.state.isTerminalActivityState
import dev.aura.mobile.ui.state.panelHudIsIndeterminate
import dev.aura.mobile.ui.state.panelHudProgressFraction
import dev.aura.mobile.ui.state.panelHudSubtitle
import dev.aura.mobile.ui.state.panelsForSession
import dev.aura.mobile.ui.state.parseApprovalTargetMetadata
import dev.aura.mobile.ui.state.ProjectTargetStatus
import dev.aura.mobile.ui.state.projectAccentColor
import dev.aura.mobile.ui.state.projectIconVector
import dev.aura.mobile.ui.state.resolveActiveProjectTargetState
import dev.aura.mobile.ui.state.resolveLiveActivityBanner
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.LocalAuraColors
import dev.aura.mobile.ui.theme.LocalAuraMonoFont
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.distinctUntilChanged
import kotlinx.coroutines.launch

@Immutable
data class ChatScreenCallbacks(
    val onOpenDrawer: () -> Unit,
    val onOpenPersonaSheet: () -> Unit,
    val onNewSession: () -> Unit,
    val onOpenInbox: () -> Unit,
    val onOpenCanvas: (String) -> Unit,
    val onOpenAttachSheet: () -> Unit,
    val onOpenVoice: () -> Unit,
    val onSendMessage: (String) -> Unit,
    val onDraftChange: (String) -> Unit = {},
    val onRetryRefreshSession: () -> Unit = {},
    val onRetryOutbox: (String) -> Unit = {},
    val onDiscardOutbox: (String) -> Unit = {},
    val onCancelTurn: () -> Unit,
    val onContinueCrossChannel: () -> Unit,
    val onInspectApproval: (String) -> Unit,
    val onApproveInline: (ApprovalCardView) -> Unit = {},
    val onRejectInline: (ApprovalCardView) -> Unit = {},
    val onAnswerClarificationSelected: (ClarificationView, String, String, List<String>) -> Unit,
    val onAnswerClarificationFreeText: (ClarificationView, String) -> Unit,
    val onRemoveAttachment: (String) -> Unit,
    val onLoadAttachmentPreview: (String) -> Unit,
    val onOpenImageLightbox: (String) -> Unit = {},
    val onSaveAttachment: (FileAttachmentRef) -> Unit = {},
    val onOpenAttachment: (FileAttachmentRef) -> Unit = {},
    val onShareAttachment: (FileAttachmentRef) -> Unit = {},
    val onCopyText: (String) -> Unit,
    val onShareText: (String) -> Unit,
    val onSelectTierHint: (String?) -> Unit = {},
    val onSelectEffortHint: (String?) -> Unit = {},
    val onSelectDeliveryMode: (String) -> Unit = {},
    val onSelectSessionApprovalMode: (String?) -> Unit = {},
    val onSelectSessionSandboxMode: (String?, String?) -> Unit = { _, _ -> },
    val onLockGlobalAdminMode: () -> Unit = {},
    val onRefreshSecurityExpiry: () -> Unit = {},
    val onSelectProject: (String?) -> Unit = {},
    val onOpenAddProject: () -> Unit = {},
    val onCheckProjectStatus: () -> Unit = {},
    val onOpenRewind: () -> Unit = {},
    val onOpenLiveAgents: () -> Unit = {},
    val onOpenRunDetail: (ActivityRunItem, RunDetailTab) -> Unit = { _, _ -> },
    val onRetryFailedRun: (ActivityRunItem, Boolean) -> Unit = { _, _ -> },
    val onOpenSkillPicker: () -> Unit = {},
    val onClearSkill: () -> Unit = {},
    val onReviewAndConfirmCommand: (CommandTimelineEntry) -> Unit = {},
    val onLoadOlderEvents: () -> Unit = {},
    val onRaiseBudgetLimit: (String, BudgetLimitFailure, String?) -> Unit = { _, _, _ -> },
    val onDismissBudgetLimitCard: (String) -> Unit = {},
    val onOpenBudgetSettings: () -> Unit = {},
    val onDismissAskAbout: () -> Unit = {},
    val onJumpToTeamChatGroup: (sessionId: String, groupId: String) -> Unit = { _, _ -> },
    val teamCardCallbacks: TeamWorkCardCallbacks = TeamWorkCardCallbacks(),
    val inboxCardCallbacks: InboxItemCardCallbacks = InboxItemCardCallbacks(),
)

@OptIn(ExperimentalLayoutApi::class)
@Composable
fun ChatScreen(
    state: AuraUiState,
    callbacks: ChatScreenCallbacks,
) {
    val c = LocalAuraColors.current
    val focusManager = LocalFocusManager.current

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

    val sessionApprovals = remember(state.approvals, state.activeSessionId, state.activity.runs) {
        filterActiveSessionApprovals(
            approvals = state.approvals,
            activeSessionId = state.activeSessionId,
            runs = state.activity.runs,
        )
    }
    val sessionClarifications = remember(state.clarifications, state.activeSessionId, state.activeSessionInboxItems) {
        filterDeduplicatedSessionClarifications(
            clarifications = state.clarifications,
            activeSessionId = state.activeSessionId,
            sessionInboxItems = state.activeSessionInboxItems,
        )
    }
    val activeCanvasPanels = remember(state.canvasPanels, state.activeSessionId) {
        panelsForSession(state.canvasPanels, state.activeSessionId)
    }
    val liveBanner = remember(
        state.activity.runs,
        state.activity.pendingStaffClarifications,
        state.activity.dismissedFailureRunKeys,
        activeCanvasPanels,
        state.activeSessionId,
    ) {
        resolveLiveActivityBanner(
            runs = state.activity.runs,
            pendingClarifications = state.activity.pendingStaffClarifications,
            activeCanvasPanels = activeCanvasPanels,
            activeSessionId = state.activeSessionId,
            dismissedFailureRunKeys = state.activity.dismissedFailureRunKeys,
        )
    }
    val turnFailures = remember(state.activity.runs, state.activeSessionId) {
        groupTurnFailures(state.activity.runs, state.activeSessionId)
    }
    val reducedMotion = rememberReducedMotionEnabled()

    val activeSession = remember(state.sessions, state.activeSessionId) {
        state.sessions.firstOrNull { it.id == state.activeSessionId }
    }
    val timeline = remember(state.events, state.activeCommandEntries, state.turnRunning) {
        buildChatTimeline(
            events = state.events,
            commandEntries = state.activeCommandEntries,
            activeTurnRunning = state.turnRunning,
        )
    }
    val latestAssistantTurnKey = remember(timeline) {
        timeline.lastOrNull { it is ChatTimelineItem.AssistantTurn }?.key
    }
    var initialScrollDoneForSession by remember { mutableStateOf("") }
    var prevSessionIdForAnchor by remember { mutableStateOf(state.activeSessionId) }
    var prevFirstTimelineKey by remember { mutableStateOf<String?>(null) }

    val showOlderHeader = state.hasMoreBefore && timeline.isNotEmpty()
    val latestHasMoreBefore by rememberUpdatedState(state.hasMoreBefore)
    val latestLoadingOlderEvents by rememberUpdatedState(state.loadingOlderEvents)
    val latestOnLoadOlderEvents by rememberUpdatedState(callbacks.onLoadOlderEvents)

    LaunchedEffect(state.activeSessionId, forceScrollTrigger) {
        initialScrollDoneForSession = ""
        if (timeline.isNotEmpty() || state.outbox.isNotEmpty() || state.turnRunning) {
            val count = listState.layoutInfo.totalItemsCount
            if (count > 0) {
                runCatching { listState.scrollToItem(count - 1) }
            }
            initialScrollDoneForSession = state.activeSessionId
        }
    }

    LaunchedEffect(state.activeSessionId, timeline.firstOrNull()?.key, timeline.size, showOlderHeader) {
        val currentSession = state.activeSessionId
        val firstKey = timeline.firstOrNull()?.key
        val isSameSession = currentSession == prevSessionIdForAnchor
        val prevKey = prevFirstTimelineKey
        val wasInitialTailArrival = isSameSession && prevKey == null && firstKey != null
        val wasPrepend = isSameSession &&
            prevKey != null &&
            firstKey != null &&
            firstKey != prevKey

        if (wasPrepend) {
            val newAnchorIdx = timeline.indexOfFirst { it.key == prevKey }
            if (newAnchorIdx > 0) {
                val currentFirstVisibleKey = listState.layoutInfo.visibleItemsInfo.firstOrNull()?.key as? String
                val visibleTimelineIdx = if (currentFirstVisibleKey != null) {
                    timeline.indexOfFirst { it.key == currentFirstVisibleKey }
                } else {
                    -1
                }
                if (visibleTimelineIdx < newAnchorIdx) {
                    val targetIndex = (if (showOlderHeader) 1 else 0) + newAnchorIdx
                    val savedOffset = listState.firstVisibleItemScrollOffset
                    runCatching { listState.scrollToItem(targetIndex, savedOffset) }
                }
            }
        } else if (wasInitialTailArrival || (!isSameSession && timeline.isNotEmpty())) {
            val count = listState.layoutInfo.totalItemsCount
            if (count > 0) {
                runCatching { listState.scrollToItem(count - 1) }
            }
            initialScrollDoneForSession = currentSession
        }

        prevSessionIdForAnchor = currentSession
        prevFirstTimelineKey = firstKey
    }

    LaunchedEffect(listState, state.activeSessionId, initialScrollDoneForSession) {
        if (initialScrollDoneForSession != state.activeSessionId) {
            return@LaunchedEffect
        }
        snapshotFlow {
            val total = listState.layoutInfo.totalItemsCount
            total > 0 && listState.firstVisibleItemIndex <= 2
        }
            .distinctUntilChanged()
            .collect { nearTop ->
                if (nearTop && latestHasMoreBefore && !latestLoadingOlderEvents) {
                    latestOnLoadOlderEvents()
                }
            }
    }

    LaunchedEffect(
        timeline.lastOrNull(),
        state.outbox.size,
        state.turnRunning,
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

    var showTurnControlsSheet by remember { mutableStateOf(false) }
    val activeProjectTarget = remember(
        state.activeProjectId,
        state.projects,
        state.nodeTargets,
        activeSession?.projectId,
        activeSession?.projectName,
        activeSession?.projectSlug,
    ) {
        val matchingSession = activeSession?.takeIf {
            !state.activeProjectId.isNullOrBlank() && it.projectId == state.activeProjectId
        }
        resolveActiveProjectTargetState(
            activeProjectId = state.activeProjectId,
            projects = state.projects,
            nodeTargets = state.nodeTargets,
            fallbackProjectName = matchingSession?.projectName,
            fallbackProjectSlug = matchingSession?.projectSlug,
        )
    }

    Column(
        modifier = Modifier
            .fillMaxSize()
            .background(c.bg),
    ) {
        ChatScreenTopBar(
            state = state,
            activeSession = activeSession,
            activeProjectTarget = activeProjectTarget,
            reducedMotion = reducedMotion,
            callbacks = callbacks,
            onOpenTurnControls = { showTurnControlsSheet = true },
        )

        ChatStatusBanners(
            state = state,
            liveBanner = liveBanner,
            reducedMotion = reducedMotion,
            callbacks = callbacks,
        )

        Box(
            modifier = Modifier
                .weight(1f)
                .fillMaxWidth()
                .pointerInput(Unit) {
                    detectTapGestures(onTap = { focusManager.clearFocus() })
                },
        ) {
            ChatTimelineList(
                state = state,
                listState = listState,
                timeline = timeline,
                latestAssistantTurnKey = latestAssistantTurnKey,
                turnFailures = turnFailures,
                sessionClarifications = sessionClarifications,
                showOlderHeader = showOlderHeader,
                reducedMotion = reducedMotion,
                elapsedSeconds = elapsedSeconds,
                toolsExpanded = toolsExpanded,
                isNearBottom = isNearBottom,
                onToggleToolsExpanded = { if (state.activeToolSteps.isNotEmpty()) toolsExpanded = !toolsExpanded },
                onRequestScrollToBottom = { forceScrollTrigger++ },
                callbacks = callbacks,
            )
        }

        if (!state.isReadOnlyCrossChannel) {
            ChatComposerDock(
                state = state,
                activeProjectTarget = activeProjectTarget,
                sessionApprovals = sessionApprovals,
                callbacks = callbacks,
                onOpenTurnControls = { showTurnControlsSheet = true },
                onSubmitted = { forceScrollTrigger++ },
            )
        } else {
            Spacer(modifier = Modifier.windowInsetsPadding(WindowInsets.navigationBars))
        }
    }

    AuraModalBottomSheet(
        visible = showTurnControlsSheet,
        onDismiss = { showTurnControlsSheet = false },
    ) {
        TurnControlsSheetContent(
            state = TurnControlsSheetState(
                selectedTierHint = state.selectedTierHint,
                selectedEffortHint = state.selectedEffortHint,
                selectedSkill = state.selectedSkill,
                deliveryMode = state.deliveryMode,
                deliveryModeOverride = state.deliveryModeOverride,
                activeProjectId = state.activeProjectId,
                projects = state.projects,
                nodeTargets = state.nodeTargets,
                hasTimeline = !state.isReadOnlyCrossChannel && timeline.isNotEmpty(),
                sessionApprovalMode = activeSession?.approvalMode,
                sessionApprovalSource = activeSession?.approvalSource,
                sessionApprovalOverride = activeSession?.approvalModeOverride,
                sessionSandboxMode = activeSession?.sandboxMode,
                sessionSandboxSource = activeSession?.sandboxSource,
                sessionSandboxOverride = activeSession?.sandboxModeOverride,
                sessionSandboxExpiresAt = activeSession?.sandboxExpiresAt,
            ),
            callbacks = TurnControlsSheetCallbacks(
                onSelectSessionApprovalMode = callbacks.onSelectSessionApprovalMode,
                onSelectSessionSandboxMode = callbacks.onSelectSessionSandboxMode,
                onRefreshSecurityExpiry = callbacks.onRefreshSecurityExpiry,
                onSelectTierHint = callbacks.onSelectTierHint,
                onSelectEffortHint = callbacks.onSelectEffortHint,
                onSelectDeliveryMode = callbacks.onSelectDeliveryMode,
                onSelectProject = { pid ->
                    callbacks.onSelectProject(pid)
                    showTurnControlsSheet = false
                },
                onOpenAddProject = {
                    showTurnControlsSheet = false
                    callbacks.onOpenAddProject()
                },
                onOpenSkillPicker = {
                    showTurnControlsSheet = false
                    callbacks.onOpenSkillPicker()
                },
                onClearSkill = callbacks.onClearSkill,
                onOpenRewind = {
                    showTurnControlsSheet = false
                    callbacks.onOpenRewind()
                },
                onResetAll = {
                    callbacks.onSelectTierHint(null)
                    callbacks.onSelectEffortHint(null)
                    callbacks.onSelectDeliveryMode("default")
                    callbacks.onClearSkill()
                },
            ),
        )
    }
}

@Composable
private fun ChatScreenTopBar(
    state: AuraUiState,
    activeSession: dev.aura.mobile.protocol.SessionSummary?,
    activeProjectTarget: dev.aura.mobile.ui.state.ActiveProjectTargetState,
    reducedMotion: Boolean,
    callbacks: ChatScreenCallbacks,
    onOpenTurnControls: () -> Unit,
) {
    val c = LocalAuraColors.current
    val haptics = LocalHapticFeedback.current
    val personaTitle = state.activePersonaDisplayName
    val activeSessionTitle = activeSession?.title?.trim().orEmpty()
    val connDotAlpha = if (reducedMotion || state.connectionState == RealtimeConnectionState.CONNECTED) {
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

    AuraTopBar(
        title = personaTitle,
        onNavigateBack = callbacks.onOpenDrawer,
        navigationIcon = AuraIcons.Menu,
        navigationContentDescription = "Menu",
        showBottomDivider = false,
        titleContent = {
            Row(
                modifier = Modifier.weight(1f),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(4.dp),
            ) {
                Column(
                    modifier = Modifier
                        .weight(1f, fill = false)
                        .heightIn(min = 48.dp)
                        .clip(RoundedCornerShape(AuraRadius.Md))
                        .clickable(role = Role.Button, onClick = callbacks.onOpenPersonaSheet)
                        .padding(horizontal = 6.dp, vertical = 4.dp),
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
                            modifier = Modifier.weight(1f, fill = false),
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

                ChatActiveProjectPill(
                    activeProjectTarget = activeProjectTarget,
                    onClick = onOpenTurnControls,
                )

                val sandboxExpiry = rememberSandboxExpiryCountdown(
                    sandboxMode = activeSession?.sandboxMode,
                    sandboxExpiresAt = activeSession?.sandboxExpiresAt,
                    onExpired = callbacks.onRefreshSecurityExpiry,
                )
                if (activeSession?.sandboxMode == "none" && !sandboxExpiry.isExpired) {
                    val srcLabel = when (activeSession.sandboxSource) {
                        "project" -> "Project"
                        "override", "config" -> "Global"
                        else -> "Chat"
                    }
                    val expirySuffix = if (sandboxExpiry.compactLabel.isNotBlank()) {
                        " · ${sandboxExpiry.compactLabel}"
                    } else {
                        ""
                    }
                    Spacer(Modifier.width(4.dp))
                    AuraPillChip(
                        label = "Admin · $srcLabel$expirySuffix · Lock",
                        selected = true,
                        compact = true,
                        onClick = {
                            if (activeSession.sandboxSource == "override" || activeSession.sandboxSource == "config") {
                                callbacks.onLockGlobalAdminMode()
                            } else {
                                callbacks.onSelectSessionSandboxMode("enforce", null)
                            }
                        },
                    )
                }
                if (activeSession?.approvalMode == "bypass") {
                    val srcLabel = when (activeSession.approvalSource) {
                        "project" -> "Project"
                        "override", "config" -> "Global"
                        else -> "Chat"
                    }
                    Spacer(Modifier.width(4.dp))
                    AuraPillChip(
                        label = "Bypass · $srcLabel",
                        selected = true,
                        compact = true,
                        onClick = { callbacks.onSelectSessionApprovalMode("auto_safe") },
                    )
                }
            }
        },
        actions = {
            AuraIconAction(
                icon = AuraIcons.ComposeNew,
                contentDescription = "New chat",
                tint = c.ink2,
                iconSize = 19.dp,
                onClick = {
                    haptics.performHapticFeedback(HapticFeedbackType.TextHandleMove)
                    callbacks.onNewSession()
                },
            )
            AuraIconAction(
                icon = AuraIcons.Shield,
                contentDescription = "Inbox",
                tint = c.ink2,
                iconSize = 20.dp,
                badgeCount = state.inboxNeedsBadgeCount,
                showDot = state.inboxNeedsBadgeCount == 0 && state.inboxHasUnseenUpdates,
                onClick = callbacks.onOpenInbox,
            )
        },
    )
}

@Composable
private fun ChatActiveProjectPill(
    activeProjectTarget: dev.aura.mobile.ui.state.ActiveProjectTargetState,
    onClick: () -> Unit,
) {
    val c = LocalAuraColors.current
    val pillAccent = activeProjectTarget.project?.let { projectAccentColor(it.color, c.isDark) }
    val pillDotColor = when (activeProjectTarget.status) {
        ProjectTargetStatus.NODE_ONLINE -> c.ok
        ProjectTargetStatus.NODE_HALTED -> c.danger
        ProjectTargetStatus.NODE_OFFLINE, ProjectTargetStatus.NODE_DRIFT, ProjectTargetStatus.ARCHIVED -> c.warn
        else -> null
    }
    val pillBorder = when {
        activeProjectTarget.status == ProjectTargetStatus.NODE_HALTED -> c.danger.copy(alpha = 0.55f)
        activeProjectTarget.isAlert -> c.warn.copy(alpha = 0.55f)
        pillAccent != null -> pillAccent.copy(alpha = 0.45f)
        else -> c.hairline
    }
    val pillBg = when {
        activeProjectTarget.status == ProjectTargetStatus.NODE_HALTED -> c.dangerBg
        activeProjectTarget.isAlert -> c.warnBg
        else -> c.surface
    }
    val pillText = buildString {
        append(activeProjectTarget.pillLabel)
        activeProjectTarget.pillBadge?.let {
            append(" · ")
            append(it)
        }
    }
    Box(
        modifier = Modifier
            .heightIn(min = 48.dp)
            .clickable(role = Role.Button, onClick = onClick)
            .semantics { contentDescription = "Active project $pillText" },
        contentAlignment = Alignment.Center,
    ) {
        Row(
            modifier = Modifier
                .height(30.dp)
                .widthIn(max = 156.dp)
                .clip(CircleShape)
                .background(pillBg)
                .border(1.dp, pillBorder, CircleShape)
                .padding(horizontal = 9.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(5.dp),
        ) {
            if (pillDotColor != null) {
                Box(
                    modifier = Modifier
                        .size(6.dp)
                        .clip(CircleShape)
                        .background(pillDotColor),
                )
            } else {
                Icon(
                    imageVector = if (activeProjectTarget.isGeneral) {
                        AuraIcons.Sparkles
                    } else {
                        projectIconVector(activeProjectTarget.project?.icon.orEmpty())
                    },
                    contentDescription = null,
                    tint = pillAccent ?: c.ink2,
                    modifier = Modifier.size(12.dp),
                )
            }
            Text(
                text = pillText,
                style = MaterialTheme.typography.labelSmall.copy(fontWeight = FontWeight.Medium),
                color = if (activeProjectTarget.status == ProjectTargetStatus.NODE_HALTED) c.danger else c.ink2,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
        }
    }
}

@Composable
private fun ChatStatusBanners(
    state: AuraUiState,
    liveBanner: LiveActivityBannerState?,
    reducedMotion: Boolean,
    callbacks: ChatScreenCallbacks,
) {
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
                onAction = callbacks.onRetryRefreshSession,
            )
        }
        state.isReadOnlyCrossChannel -> {
            StripBanner(
                text = "${state.activeSessionOrigin.replaceFirstChar { it.uppercase() }} session · read-only",
                actionLabel = "Continue in App",
                warn = false,
                onAction = callbacks.onContinueCrossChannel,
            )
        }
    }

    if (state.activeSessionTainted) {
        TaintedHairlineNotice()
    }

    OtherChatNotice(
        groups = state.team.groups,
        activeSessionId = state.activeSessionId,
        sessions = state.sessions,
        onJumpToChat = callbacks.onJumpToTeamChatGroup,
    )

    if (liveBanner != null && liveBanner.canvasPanels.isNotEmpty()) {
        LiveActivityPillDock(
            banner = liveBanner,
            reducedMotion = reducedMotion,
            onOpenLiveAgents = callbacks.onOpenLiveAgents,
            onOpenRunDetail = { run -> callbacks.onOpenRunDetail(run, RunDetailTab.TIMELINE) },
            onOpenCanvas = callbacks.onOpenCanvas,
        )
    }
}

@Composable
private fun ChatTimelineList(
    state: AuraUiState,
    listState: androidx.compose.foundation.lazy.LazyListState,
    timeline: List<ChatTimelineItem>,
    latestAssistantTurnKey: String?,
    turnFailures: Map<String, dev.aura.mobile.ui.state.InlineFailureGroup>,
    sessionClarifications: List<ClarificationView>,
    showOlderHeader: Boolean,
    reducedMotion: Boolean,
    elapsedSeconds: Int,
    toolsExpanded: Boolean,
    isNearBottom: Boolean,
    onToggleToolsExpanded: () -> Unit,
    onRequestScrollToBottom: () -> Unit,
    callbacks: ChatScreenCallbacks,
) {
    val c = LocalAuraColors.current
    val haptics = LocalHapticFeedback.current
    val scope = rememberCoroutineScope()
    val personaTitle = state.activePersonaDisplayName
    val personaDescription = state.activePersonaSummary?.description.orEmpty()
    val teamGroupsById = remember(state.team.groups) {
        state.team.groups.associateBy { it.id }
    }
    val anchoredTeamGroupIds = remember(timeline) {
        timeline.filterIsInstance<ChatTimelineItem.TeamWork>().map { it.groupId }.toSet()
    }
    val unanchoredSessionTeamGroups = remember(state.team.groups, state.activeSessionId, anchoredTeamGroupIds) {
        if (state.activeSessionId.isBlank()) {
            emptyList()
        } else {
            state.team.groups.filter { it.sessionId == state.activeSessionId && it.id !in anchoredTeamGroupIds }
        }
    }
    val teamInlineQuestionTokens = remember(state.team.groups, state.activeSessionId) {
        state.team.groups
            .filter { it.sessionId == state.activeSessionId }
            .flatMap { it.tasks }
            .mapNotNull { it.question?.tokenId?.takeIf { id -> id.isNotBlank() } }
            .toSet()
    }
    val visibleClarifications = remember(sessionClarifications, teamInlineQuestionTokens) {
        sessionClarifications.filterNot { it.tokenId in teamInlineQuestionTokens }
    }

    LaunchedEffect(state.team.highlightedGroupId, timeline, unanchoredSessionTeamGroups) {
        val targetGroupId = state.team.highlightedGroupId?.takeIf { it.isNotBlank() } ?: return@LaunchedEffect
        val prefixCount = if (showOlderHeader) 1 else 0
        val timelineIdx = timeline.indexOfFirst { it is ChatTimelineItem.TeamWork && it.groupId == targetGroupId }
        if (timelineIdx >= 0) {
            runCatching { listState.animateScrollToItem(prefixCount + timelineIdx) }
            return@LaunchedEffect
        }
        val unanchoredIdx = unanchoredSessionTeamGroups.indexOfFirst { it.id == targetGroupId }
        if (unanchoredIdx >= 0) {
            runCatching { listState.animateScrollToItem(prefixCount + timeline.size + unanchoredIdx) }
        }
    }

    Box(modifier = Modifier.fillMaxSize()) {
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
            } else if (timeline.isEmpty() && unanchoredSessionTeamGroups.isEmpty() && state.outbox.isEmpty() && state.streamingBuffer.isEmpty() && !state.turnRunning) {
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
                                callbacks.onDraftChange(prompt)
                            },
                        )
                    }
                }
            }

            if (showOlderHeader && !isLoadingSession) {
                item(key = "load-earlier-history") {
                    LoadEarlierMessagesBanner(
                        loading = state.loadingOlderEvents,
                        reducedMotion = reducedMotion,
                        onClick = {
                            if (!state.loadingOlderEvents) {
                                haptics.performHapticFeedback(HapticFeedbackType.TextHandleMove)
                                callbacks.onLoadOlderEvents()
                            }
                        },
                    )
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
                            onLoadAttachmentPreview = callbacks.onLoadAttachmentPreview,
                            onOpenImageLightbox = callbacks.onOpenImageLightbox,
                            onSaveAttachment = callbacks.onSaveAttachment,
                            onOpenAttachment = callbacks.onOpenAttachment,
                            onShareAttachment = callbacks.onShareAttachment,
                            onCopyText = callbacks.onCopyText,
                        )
                    }

                    is ChatTimelineItem.AssistantTurn -> {
                        val retryText = item.retryPrompt
                        val isLatestAssistantTurn = item.key == latestAssistantTurnKey
                        val failureGroup = item.turnId.takeIf { it.isNotBlank() }?.let { turnFailures[it] }
                        Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
                            AssistantTurnItem(
                                item = item,
                                attachmentPreviews = state.attachmentPreviews,
                                downloadingArtifactIds = state.downloadingArtifactIds,
                                onLoadAttachmentPreview = callbacks.onLoadAttachmentPreview,
                                onOpenImageLightbox = callbacks.onOpenImageLightbox,
                                onSaveAttachment = callbacks.onSaveAttachment,
                                onOpenAttachment = callbacks.onOpenAttachment,
                                onShareAttachment = callbacks.onShareAttachment,
                                onCopyText = callbacks.onCopyText,
                                onShareText = callbacks.onShareText,
                                onRetry = if (!item.isInProgress && !state.turnRunning && isLatestAssistantTurn && !state.isReadOnlyCrossChannel && !retryText.isNullOrBlank()) {
                                    {
                                        haptics.performHapticFeedback(HapticFeedbackType.TextHandleMove)
                                        callbacks.onSendMessage(retryText)
                                        onRequestScrollToBottom()
                                    }
                                } else {
                                    null
                                },
                            )
                            if (failureGroup != null) {
                                InlineFailureDiagnosticCard(
                                    group = failureGroup,
                                    onInspectTrace = { run -> callbacks.onOpenRunDetail(run, RunDetailTab.TIMELINE) },
                                    onCopyDiagnostics = { bundle ->
                                        haptics.performHapticFeedback(HapticFeedbackType.TextHandleMove)
                                        callbacks.onCopyText(bundle)
                                    },
                                    onRetry = { run ->
                                        val higherBudget = run.errorCode.equals("budget_exceeded", ignoreCase = true)
                                        callbacks.onRetryFailedRun(run, higherBudget)
                                    },
                                )
                            }
                        }
                    }

                    is ChatTimelineItem.FailureNotice -> {
                        val retryText = item.retryPrompt
                        FailureNoticeItem(
                            detail = item.detail,
                            onRetry = if (!state.isReadOnlyCrossChannel && !retryText.isNullOrBlank()) {
                                {
                                    haptics.performHapticFeedback(HapticFeedbackType.TextHandleMove)
                                    callbacks.onSendMessage(retryText)
                                    onRequestScrollToBottom()
                                }
                            } else {
                                null
                            },
                        )
                    }

                    is ChatTimelineItem.BudgetLimitCard -> {
                        if (item.key !in state.dismissedBudgetCardKeys) {
                            BudgetLimitChatCard(
                                failure = item.failure,
                                busy = item.key in state.busyBudgetCardKeys,
                                onRaiseLimit = {
                                    callbacks.onRaiseBudgetLimit(item.key, item.failure, item.keptMessage)
                                },
                                onOpenBudgetSettings = callbacks.onOpenBudgetSettings,
                                onDismiss = { callbacks.onDismissBudgetLimitCard(item.key) },
                            )
                        }
                    }

                    is ChatTimelineItem.CommandResult -> {
                        CommandTimelineCard(
                            entry = item.entry,
                            onCopy = callbacks.onCopyText,
                            onReviewAndConfirm = callbacks.onReviewAndConfirmCommand,
                        )
                    }

                    is ChatTimelineItem.TeamWork -> {
                        val group = teamGroupsById[item.groupId]
                        if (group != null) {
                            TeamWorkCard(
                                group = group,
                                callbacks = callbacks.teamCardCallbacks,
                                approvals = state.approvals,
                                canDecideApprovals = state.hasApprovalsCapability && !state.inbox.noApprovalsPermission,
                                questionAnswerSeqByToken = state.team.questionAnswerSeqByToken,
                                busyActionKey = state.team.busyActionKey,
                                actionError = state.team.actionErrorsByGroup[group.id],
                                inlinePrivateOutput = state.team.inlinePrivateOutputs[group.id],
                                showSessionName = false,
                                highlighted = state.team.highlightedGroupId == group.id,
                            )
                        }
                    }

                    is ChatTimelineItem.SystemNotice -> {
                        SystemNoticeItem(
                            text = item.text,
                            isError = item.isError,
                        )
                    }
                }
            }

            items(items = unanchoredSessionTeamGroups, key = { "team-unanchored:${it.id}" }) { group ->
                TeamWorkCard(
                    group = group,
                    callbacks = callbacks.teamCardCallbacks,
                    approvals = state.approvals,
                    canDecideApprovals = state.hasApprovalsCapability && !state.inbox.noApprovalsPermission,
                    questionAnswerSeqByToken = state.team.questionAnswerSeqByToken,
                    busyActionKey = state.team.busyActionKey,
                    actionError = state.team.actionErrorsByGroup[group.id],
                    inlinePrivateOutput = state.team.inlinePrivateOutputs[group.id],
                    showSessionName = false,
                    highlighted = state.team.highlightedGroupId == group.id,
                )
            }

            items(items = state.outbox, key = { it.idempotencyKey }) { item ->
                OutboxItem(
                    message = item,
                    offline = state.connectionState == RealtimeConnectionState.DISCONNECTED,
                    onRetry = { callbacks.onRetryOutbox(item.idempotencyKey) },
                    onDiscard = { callbacks.onDiscardOutbox(item.idempotencyKey) },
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
                                onToggle = onToggleToolsExpanded,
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
                                        onCopyCode = callbacks.onCopyText,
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

            items(items = visibleClarifications, key = { "clr:${it.tokenId}" }) { cl ->
                InlineClarificationBlock(
                    card = cl,
                    onSubmitSelected = callbacks.onAnswerClarificationSelected,
                    onSubmitFreeText = callbacks.onAnswerClarificationFreeText,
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
                    .clickable(role = Role.Button) {
                        haptics.performHapticFeedback(HapticFeedbackType.TextHandleMove)
                        scope.launch {
                            val target = (listState.layoutInfo.totalItemsCount - 1).coerceAtLeast(0)
                            runCatching { listState.animateScrollToItem(target) }
                        }
                    },
                contentAlignment = Alignment.Center,
            ) {
                Box(
                    modifier = Modifier
                        .size(38.dp)
                        .clip(CircleShape)
                        .background(c.surface)
                        .border(1.dp, c.hairlineStrong, CircleShape),
                    contentAlignment = Alignment.Center,
                ) {
                    Icon(
                        AuraIcons.ArrowDown,
                        contentDescription = "Scroll to latest",
                        tint = c.ink,
                        modifier = Modifier.size(17.dp),
                    )
                }
            }
        }
    }
}

@Composable
private fun ChatComposerDock(
    state: AuraUiState,
    activeProjectTarget: dev.aura.mobile.ui.state.ActiveProjectTargetState,
    sessionApprovals: List<ApprovalCardView>,
    callbacks: ChatScreenCallbacks,
    onOpenTurnControls: () -> Unit,
    onSubmitted: () -> Unit,
) {
    val c = LocalAuraColors.current
    val haptics = LocalHapticFeedback.current
    val draft = state.activeDraft
    val personaTitle = state.activePersonaDisplayName

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .background(c.bg)
            .windowInsetsPadding(WindowInsets.ime.union(WindowInsets.navigationBars))
            .padding(horizontal = 12.dp, vertical = 8.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        val hasInput = draft.isNotBlank() || state.pendingAttachments.isNotEmpty()
        val submitCurrentDraft = {
            if (hasInput && !activeProjectTarget.sendBlocked) {
                haptics.performHapticFeedback(HapticFeedbackType.TextHandleMove)
                val textToSend = draft
                callbacks.onDraftChange("")
                callbacks.onSendMessage(textToSend)
                onSubmitted()
            }
        }
        val stopCurrentTurn = {
            haptics.performHapticFeedback(HapticFeedbackType.TextHandleMove)
            callbacks.onCancelTurn()
        }

        val slashSections = remember(draft, state.commandCatalog) {
            SlashCommandEngine.filterSuggestions(draft, state.commandCatalog)
        }
        if (slashSections.isNotEmpty()) {
            SlashAutocompleteSheet(
                sections = slashSections,
                onSelect = { suggestion ->
                    haptics.performHapticFeedback(HapticFeedbackType.TextHandleMove)
                    callbacks.onDraftChange(suggestion.insertText)
                },
            )
        }

        ChatSessionInboxRequestsBlock(
            state = state,
            sessionApprovals = sessionApprovals,
            callbacks = callbacks,
        )

        val askAboutDraft = state.activeAskAboutDraft
        if (askAboutDraft != null) {
            ChatAskAboutQuotationBar(
                draft = askAboutDraft,
                onDismiss = callbacks.onDismissAskAbout,
            )
        }

        ActiveTurnOverridesStrip(
            selectedTierHint = state.selectedTierHint,
            selectedEffortHint = state.selectedEffortHint,
            selectedSkill = state.selectedSkill,
            deliveryModeOverride = state.deliveryModeOverride,
            onClearTier = { callbacks.onSelectTierHint(null) },
            onClearEffort = { callbacks.onSelectEffortHint(null) },
            onClearSkill = callbacks.onClearSkill,
            onClearDeliveryMode = { callbacks.onSelectDeliveryMode("default") },
        )

        if (activeProjectTarget.sendBlocked) {
            ChatBlockedProjectBanner(
                activeProjectTarget = activeProjectTarget,
                onSwitchToGeneral = { callbacks.onSelectProject(null) },
                onCheckProjectStatus = callbacks.onCheckProjectStatus,
            )
        }

        if (state.pendingAttachments.isNotEmpty() || state.uploadingAttachmentCount > 0) {
            ChatPendingAttachmentsRow(
                state = state,
                onLoadAttachmentPreview = callbacks.onLoadAttachmentPreview,
                onRemoveAttachment = callbacks.onRemoveAttachment,
            )
        }

        val composerTextStyle = MaterialTheme.typography.bodyLarge.copy(
            color = c.ink,
            lineHeight = 22.sp,
            lineHeightStyle = LineHeightStyle(
                alignment = LineHeightStyle.Alignment.Center,
                trim = LineHeightStyle.Trim.None,
            ),
        )
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .clip(RoundedCornerShape(24.dp))
                .background(c.surface)
                .border(1.dp, c.hairlineStrong, RoundedCornerShape(24.dp))
                .padding(horizontal = 5.dp, vertical = 4.dp),
            verticalAlignment = Alignment.Bottom,
        ) {
            ComposerCompactIconAction(
                icon = AuraIcons.Plus,
                contentDescription = "Attach",
                tint = c.ink2,
                iconSize = 19.dp,
                onClick = callbacks.onOpenAttachSheet,
            )
            ComposerCompactIconAction(
                icon = AuraIcons.Sliders,
                contentDescription = "Turn controls",
                tint = c.ink2,
                iconSize = 18.dp,
                showDot = hasActiveTurnOverrides(
                    selectedTierHint = state.selectedTierHint,
                    selectedEffortHint = state.selectedEffortHint,
                    selectedSkill = state.selectedSkill,
                    deliveryModeOverride = state.deliveryModeOverride,
                ),
                dotColor = when (activeProjectTarget.status) {
                    ProjectTargetStatus.NODE_HALTED -> c.danger
                    ProjectTargetStatus.NODE_OFFLINE, ProjectTargetStatus.NODE_DRIFT, ProjectTargetStatus.ARCHIVED -> c.warn
                    else -> c.ok
                },
                onClick = onOpenTurnControls,
            )

            Box(
                modifier = Modifier
                    .weight(1f)
                    .heightIn(min = 38.dp)
                    .padding(start = 4.dp, end = 6.dp, top = 8.dp, bottom = 8.dp),
                contentAlignment = Alignment.CenterStart,
            ) {
                if (draft.isEmpty()) {
                    Text(
                        text = if (state.turnRunning) followUpPlaceholder(state.deliveryMode) else "Message $personaTitle",
                        style = composerTextStyle,
                        color = c.ink3,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                }
                BasicTextField(
                    value = draft,
                    onValueChange = callbacks.onDraftChange,
                    textStyle = composerTextStyle,
                    cursorBrush = SolidColor(c.ink),
                    maxLines = 6,
                    keyboardOptions = KeyboardOptions(
                        capitalization = KeyboardCapitalization.Sentences,
                        imeAction = ImeAction.Default,
                    ),
                    modifier = Modifier.fillMaxWidth(),
                )
            }

            if (hasInput && state.turnRunning) {
                Box(
                    modifier = Modifier
                        .size(width = 34.dp, height = 38.dp)
                        .clip(CircleShape)
                        .clickable(role = Role.Button, onClick = stopCurrentTurn)
                        .semantics { contentDescription = "Stop current reply" },
                    contentAlignment = Alignment.Center,
                ) {
                    Box(
                        modifier = Modifier
                            .size(10.dp)
                            .clip(RoundedCornerShape(2.dp))
                            .background(c.danger),
                    )
                }
            }

            val actionMode = when {
                hasInput -> ComposerActionMode.SEND
                state.turnRunning -> ComposerActionMode.WORKING_STOP
                else -> ComposerActionMode.VOICE
            }
            ComposerActionButton(
                mode = actionMode,
                sendEnabled = !activeProjectTarget.sendBlocked,
                onSend = submitCurrentDraft,
                onLongPressSend = if (state.turnRunning) {
                    {
                        haptics.performHapticFeedback(HapticFeedbackType.LongPress)
                        val idx = DeliveryModeOptions.indexOfFirst {
                            it.mode.equals(state.deliveryMode, ignoreCase = true)
                        }.coerceAtLeast(0)
                        val nextMode = DeliveryModeOptions[(idx + 1) % DeliveryModeOptions.size].mode
                        callbacks.onSelectDeliveryMode(nextMode)
                    }
                } else {
                    null
                },
                onStop = stopCurrentTurn,
                onVoice = callbacks.onOpenVoice,
            )
        }
    }
}

@Composable
private fun ChatBlockedProjectBanner(
    activeProjectTarget: dev.aura.mobile.ui.state.ActiveProjectTargetState,
    onSwitchToGeneral: () -> Unit,
    onCheckProjectStatus: () -> Unit,
) {
    val c = LocalAuraColors.current
    val isHalted = activeProjectTarget.status == ProjectTargetStatus.NODE_HALTED
    val bannerAccent = if (isHalted) c.danger else c.warn
    val bannerBg = if (isHalted) c.dangerBg else c.warnBg
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Md))
            .background(bannerBg)
            .border(1.dp, bannerAccent.copy(alpha = 0.45f), RoundedCornerShape(AuraRadius.Md))
            .padding(horizontal = 12.dp, vertical = 9.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Row(
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            Icon(
                imageVector = AuraIcons.AlertTriangle,
                contentDescription = null,
                tint = bannerAccent,
                modifier = Modifier.size(15.dp),
            )
            Text(
                text = activeProjectTarget.blockReason ?: "Selected project is unavailable.",
                style = MaterialTheme.typography.bodySmall,
                color = c.ink,
                modifier = Modifier.weight(1f),
            )
        }
        Row(
            horizontalArrangement = Arrangement.spacedBy(8.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            AuraPillChip(
                label = "Switch to General",
                selected = true,
                compact = true,
                onClick = onSwitchToGeneral,
            )
            AuraPillChip(
                label = "Check Status",
                compact = true,
                leadingIcon = AuraIcons.Retry,
                onClick = onCheckProjectStatus,
            )
        }
    }
}

@Composable
private fun ChatPendingAttachmentsRow(
    state: AuraUiState,
    onLoadAttachmentPreview: (String) -> Unit,
    onRemoveAttachment: (String) -> Unit,
) {
    val c = LocalAuraColors.current
    LazyRow(
        modifier = Modifier.fillMaxWidth(),
        horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        if (state.uploadingAttachmentCount > 0) {
            item(key = "uploading-chip") {
                Column(
                    modifier = Modifier
                        .widthIn(min = 120.dp)
                        .clip(RoundedCornerShape(10.dp))
                        .background(c.surface)
                        .border(1.dp, c.hairline, RoundedCornerShape(10.dp))
                        .padding(horizontal = 10.dp, vertical = 7.dp),
                    verticalArrangement = Arrangement.spacedBy(5.dp),
                ) {
                    Text(
                        text = if (state.uploadingAttachmentCount > 1) {
                            "Uploading ${state.uploadingAttachmentCount} files…"
                        } else {
                            "Uploading…"
                        },
                        style = MaterialTheme.typography.labelMedium,
                        color = c.ink2,
                    )
                    IndeterminateProgressBar(
                        trackColor = c.surface2,
                        fillColor = c.primaryBg,
                        modifier = Modifier.fillMaxWidth().height(2.dp),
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
            Box(
                modifier = Modifier
                    .heightIn(min = 48.dp)
                    .clickable(role = Role.Button) { onRemoveAttachment(att.artifactId) },
                contentAlignment = Alignment.Center,
            ) {
                Row(
                    modifier = Modifier
                        .height(34.dp)
                        .clip(RoundedCornerShape(AuraRadius.Md))
                        .background(c.surface)
                        .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Md))
                        .padding(horizontal = 10.dp),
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
                                .size(22.dp)
                                .clip(RoundedCornerShape(5.dp)),
                        )
                    } else {
                        Icon(
                            imageVector = if (isImage) AuraIcons.Image else AuraIcons.File,
                            contentDescription = null,
                            tint = c.ink3,
                            modifier = Modifier.size(14.dp),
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
                starters.take(3).forEach { prompt ->
                    Box(
                        modifier = Modifier
                            .heightIn(min = 48.dp)
                            .clickable(role = Role.Button) { onPickStarter(prompt) },
                        contentAlignment = Alignment.CenterStart,
                    ) {
                        Box(
                            modifier = Modifier
                                .heightIn(min = 36.dp)
                                .clip(RoundedCornerShape(AuraRadius.Md))
                                .background(c.surface)
                                .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Md))
                                .padding(horizontal = 12.dp, vertical = 8.dp),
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
}

@Composable
private fun StreamingCursor() {
    val c = LocalAuraColors.current
    val reducedMotion = rememberReducedMotionEnabled()
    val alpha = if (reducedMotion) {
        0.8f
    } else {
        val infinite = rememberInfiniteTransition(label = "stream-cursor")
        val animated by infinite.animateFloat(
            initialValue = 0.2f,
            targetValue = 0.9f,
            animationSpec = infiniteRepeatable(
                animation = tween(durationMillis = 650, easing = LinearEasing),
                repeatMode = RepeatMode.Reverse,
            ),
            label = "stream-cursor-alpha",
        )
        animated
    }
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
                .padding(horizontal = 18.dp, vertical = 2.dp),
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
                AuraActionButton(
                    label = actionLabel,
                    variant = AuraButtonVariant.Subtle,
                    dense = true,
                    onClick = onAction,
                )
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

        if (!item.isInProgress && item.copyableText.isNotBlank()) {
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
            Column(
                modifier = Modifier.width(64.dp),
                verticalArrangement = Arrangement.spacedBy(4.dp),
                horizontalAlignment = Alignment.End,
            ) {
                Text("Saving…", style = MaterialTheme.typography.labelSmall, color = c.ink3)
                IndeterminateProgressBar(
                    trackColor = c.surface2,
                    fillColor = c.primaryBg,
                    modifier = Modifier.fillMaxWidth().height(2.dp),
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

    Column(modifier = Modifier.fillMaxWidth()) {
        Box(
            modifier = Modifier
                .heightIn(min = 48.dp)
                .clickable(role = Role.Button) { expanded = !expanded },
            contentAlignment = Alignment.CenterStart,
        ) {
            Row(
                modifier = Modifier
                    .height(32.dp)
                    .clip(RoundedCornerShape(AuraRadius.Md))
                    .background(c.surface)
                    .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Md))
                    .padding(horizontal = 12.dp),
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
        }

        AnimatedVisibility(visible = expanded) {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(AuraRadius.Md))
                    .background(c.surface)
                    .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Md)),
            ) {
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
private fun SystemNoticeItem(
    text: String,
    isError: Boolean,
) {
    val c = LocalAuraColors.current
    val bgColor = if (isError) c.dangerBg else c.surface2
    val borderColor = if (isError) c.danger.copy(alpha = 0.28f) else c.hairline
    val textColor = if (isError) c.danger else c.ink2
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(12.dp))
            .background(bgColor)
            .border(1.dp, borderColor, RoundedCornerShape(12.dp))
            .padding(horizontal = 14.dp, vertical = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Text(
            text = text,
            style = MaterialTheme.typography.bodySmall,
            color = textColor,
            modifier = Modifier.weight(1f),
        )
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
            AuraActionButton(
                label = "Retry",
                dense = true,
                leadingIcon = AuraIcons.Retry,
                onClick = onRetry,
            )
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
            .padding(horizontal = 8.dp, vertical = 6.dp),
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
    val reducedMotion = rememberReducedMotionEnabled()
    val alpha = if (reducedMotion) {
        0.55f
    } else {
        val infinite = rememberInfiniteTransition(label = "session-skeleton")
        val animated by infinite.animateFloat(
            initialValue = 0.35f,
            targetValue = 0.78f,
            animationSpec = infiniteRepeatable(
                animation = tween(durationMillis = 820, easing = LinearEasing),
                repeatMode = RepeatMode.Reverse,
            ),
            label = "session-skeleton-alpha",
        )
        animated
    }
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
    val reducedMotion = rememberReducedMotionEnabled()
    val alpha = if (reducedMotion) {
        0.55f
    } else {
        val infinite = rememberInfiniteTransition(label = "img-skeleton")
        val animated by infinite.animateFloat(
            initialValue = 0.35f,
            targetValue = 0.8f,
            animationSpec = infiniteRepeatable(
                animation = tween(durationMillis = 850, easing = LinearEasing),
                repeatMode = RepeatMode.Reverse,
            ),
            label = "img-skeleton-alpha",
        )
        animated
    }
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
                AuraActionButton(
                    label = "Retry",
                    dense = true,
                    onClick = onRetry,
                )
                AuraActionButton(
                    label = "Discard",
                    variant = AuraButtonVariant.Destructive,
                    dense = true,
                    onClick = onDiscard,
                )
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
private fun ComposerCompactIconAction(
    icon: ImageVector,
    contentDescription: String,
    tint: Color,
    iconSize: Dp,
    showDot: Boolean = false,
    dotColor: Color = LocalAuraColors.current.ok,
    onClick: () -> Unit,
) {
    Box(
        modifier = Modifier
            .size(width = 34.dp, height = 38.dp)
            .clip(CircleShape)
            .clickable(role = Role.Button, onClick = onClick)
            .semantics { this.contentDescription = contentDescription },
        contentAlignment = Alignment.Center,
    ) {
        Icon(
            imageVector = icon,
            contentDescription = null,
            tint = tint,
            modifier = Modifier.size(iconSize),
        )
        if (showDot) {
            Box(
                modifier = Modifier
                    .align(Alignment.TopEnd)
                    .padding(top = 6.dp, end = 4.dp)
                    .size(6.dp)
                    .clip(CircleShape)
                    .background(dotColor),
            )
        }
    }
}

@OptIn(ExperimentalFoundationApi::class)
@Composable
private fun ComposerActionButton(
    mode: ComposerActionMode,
    sendEnabled: Boolean = true,
    onSend: () -> Unit,
    onLongPressSend: (() -> Unit)? = null,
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
                        .size(38.dp)
                        .clip(CircleShape)
                        .background(if (sendEnabled) c.primaryBg else c.surface2)
                        .alpha(if (sendEnabled) 1f else 0.45f)
                        .combinedClickable(
                            enabled = sendEnabled,
                            role = Role.Button,
                            onClick = onSend,
                            onLongClick = if (sendEnabled) onLongPressSend else null,
                        ),
                    contentAlignment = Alignment.Center,
                ) {
                    Icon(
                        AuraIcons.ArrowUp,
                        contentDescription = if (sendEnabled) "Send" else "Send disabled",
                        tint = if (sendEnabled) c.primaryFg else c.ink3,
                        modifier = Modifier.size(18.dp),
                    )
                }
            }

            ComposerActionMode.WORKING_STOP -> {
                val reducedMotion = rememberReducedMotionEnabled()
                val sweepAngle = if (reducedMotion) {
                    0f
                } else {
                    val infinite = rememberInfiniteTransition(label = "stop-ring")
                    val animated by infinite.animateFloat(
                        initialValue = 0f,
                        targetValue = 360f,
                        animationSpec = infiniteRepeatable(
                            animation = tween(durationMillis = 1050, easing = LinearEasing),
                            repeatMode = RepeatMode.Restart,
                        ),
                        label = "stop-ring-rot",
                    )
                    animated
                }
                Box(
                    modifier = Modifier
                        .size(38.dp)
                        .clip(CircleShape)
                        .background(c.surface2)
                        .clickable(role = Role.Button, onClick = onStop),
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
                            .size(10.dp)
                            .clip(RoundedCornerShape(2.5.dp))
                            .background(c.ink),
                    )
                }
            }

            ComposerActionMode.VOICE -> {
                Box(
                    modifier = Modifier
                        .size(38.dp)
                        .clip(CircleShape)
                        .background(c.surface2)
                        .border(1.dp, c.hairline, CircleShape)
                        .clickable(role = Role.Button, onClick = onVoice),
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
    val reducedMotion = rememberReducedMotionEnabled()
    val activeStep = steps.lastOrNull { it.running }
    val title = when {
        activeStep != null -> "Using ${formatToolDisplayName(activeStep.toolName)}…"
        streaming -> "Drafting"
        steps.isNotEmpty() -> "Working · ${steps.size} ${if (steps.size == 1) "step" else "steps"}"
        else -> "Thinking"
    }
    val elapsedLabel = if (elapsedSeconds > 0) formatElapsedCompact(elapsedSeconds) else ""

    val phase = if (reducedMotion) {
        1f
    } else {
        val infinite = rememberInfiniteTransition(label = "working-dots")
        val animated by infinite.animateFloat(
            initialValue = 0f,
            targetValue = 3f,
            animationSpec = infiniteRepeatable(
                animation = tween(durationMillis = 1200, easing = LinearEasing),
                repeatMode = RepeatMode.Restart,
            ),
            label = "working-phase",
        )
        animated
    }

    val shimmerOffset = if (reducedMotion) {
        0.5f
    } else {
        val shimmerTransition = rememberInfiniteTransition(label = "working-shimmer")
        val sweep by shimmerTransition.animateFloat(
            initialValue = -0.35f,
            targetValue = 1.35f,
            animationSpec = infiniteRepeatable(
                animation = tween(durationMillis = 1800, easing = LinearEasing),
                repeatMode = RepeatMode.Restart,
            ),
            label = "working-shimmer-x",
        )
        sweep
    }

    val surfaceModifier = if (reducedMotion) {
        Modifier.background(c.surface)
    } else {
        Modifier.background(
            brush = Brush.horizontalGradient(
                0f to c.surface,
                (shimmerOffset - 0.2f).coerceIn(0f, 1f) to c.surface,
                shimmerOffset.coerceIn(0f, 1f) to c.surface2,
                (shimmerOffset + 0.2f).coerceIn(0f, 1f) to c.surface,
                1f to c.surface,
            ),
        )
    }

    val hasSteps = steps.isNotEmpty()
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .then(
                if (hasSteps) {
                    Modifier
                        .clip(RoundedCornerShape(AuraRadius.Lg))
                        .then(surfaceModifier)
                        .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Lg))
                } else {
                    Modifier
                },
            ),
    ) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .heightIn(min = if (hasSteps) 42.dp else 36.dp)
                .clickable(enabled = hasSteps, role = Role.Button, onClick = onToggle)
                .padding(horizontal = if (hasSteps) 14.dp else 4.dp, vertical = if (hasSteps) 10.dp else 6.dp),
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
                        style = MaterialTheme.typography.labelSmall.copy(fontFeatureSettings = "tnum"),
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

fun filterActiveSessionApprovals(
    approvals: List<ApprovalCardView>,
    activeSessionId: String,
    runs: List<ActivityRunItem> = emptyList(),
): List<ApprovalCardView> {
    if (activeSessionId.isBlank()) return emptyList()
    val childSessionIds = runs.asSequence()
        .filter { it.parentSessionId == activeSessionId && it.childSessionId.isNotBlank() }
        .map { it.childSessionId }
        .toSet()
    return approvals.filter { card ->
        (card.state == "opening" || card.state == "pending") &&
            (card.sessionId == activeSessionId || card.sessionId in childSessionIds)
    }
}

@Composable
fun InlineApprovalBlock(
    card: ApprovalCardView,
    onClick: () -> Unit,
    busy: Boolean = false,
    onApprove: (() -> Unit)? = null,
    onReject: (() -> Unit)? = null,
) {
    val c = LocalAuraColors.current
    val monoFont = LocalAuraMonoFont.current
    val settled = card.state != "opening" && card.state != "pending"
    val fullViewPending = (card.fullViewRequired || card.ask?.detailTruncated == true) &&
        card.fullArguments.isNullOrBlank()
    val showQuickActions = !settled && !fullViewPending && onApprove != null && onReject != null
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Lg))
            .background(c.surface)
            .border(1.dp, if (!settled) c.warn.copy(alpha = 0.45f) else c.hairlineStrong, RoundedCornerShape(AuraRadius.Lg))
            .clickable(role = Role.Button, onClick = onClick)
            .padding(horizontal = 14.dp, vertical = 12.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            val kicker = when {
                settled -> "${card.decision ?: card.state} · ${card.resolvedSurface ?: "synced"}"
                card.ask?.outside == true || !card.taintSource.isNullOrBlank() -> "APPROVAL REQUIRED · EXTERNAL CONTENT"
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

        card.reviewerAssessment?.let { assessment ->
            ReviewerAdvisoryBlock(assessment = assessment, compact = true)
        }

        val targetMetadata = remember(card) { parseApprovalTargetMetadata(card) }
        if (targetMetadata.hasAny) {
            ApprovalTargetMetadataBlock(metadata = targetMetadata, compact = true)
        }

        val askTitle = card.ask?.title?.ifBlank { null }
        if (askTitle != null) {
            Text(
                text = askTitle,
                style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold),
                color = c.ink,
                maxLines = 2,
                overflow = TextOverflow.Ellipsis,
            )
        }
        Text(
            text = card.ask?.detail?.ifBlank { null }
                ?: card.cardText.ifBlank { formatToolDisplayName(card.toolName) },
            fontFamily = monoFont,
            fontSize = 12.sp,
            lineHeight = 17.sp,
            color = c.ink2,
            maxLines = 3,
            overflow = TextOverflow.Ellipsis,
        )

        HorizontalDivider(color = c.hairline)

        if (showQuickActions) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                Box(
                    modifier = Modifier
                        .heightIn(min = 44.dp)
                        .clickable(enabled = !busy, role = Role.Button, onClick = onClick),
                    contentAlignment = Alignment.Center,
                ) {
                    Text(
                        text = "Details",
                        style = MaterialTheme.typography.labelMedium,
                        color = c.ink2,
                        modifier = Modifier.padding(horizontal = 4.dp),
                    )
                }
                Spacer(modifier = Modifier.weight(1f))
                Box(
                    modifier = Modifier
                        .heightIn(min = 44.dp)
                        .clickable(enabled = !busy, role = Role.Button, onClick = onReject),
                    contentAlignment = Alignment.Center,
                ) {
                    Row(
                        modifier = Modifier
                            .height(34.dp)
                            .clip(CircleShape)
                            .background(c.surface2)
                            .border(1.dp, c.hairlineStrong, CircleShape)
                            .padding(horizontal = 14.dp),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Text(
                            text = "Deny",
                            style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                            color = c.danger,
                        )
                    }
                }
                Box(
                    modifier = Modifier
                        .heightIn(min = 44.dp)
                        .clickable(enabled = !busy, role = Role.Button, onClick = onApprove),
                    contentAlignment = Alignment.Center,
                ) {
                    Row(
                        modifier = Modifier
                            .height(34.dp)
                            .clip(CircleShape)
                            .background(if (busy) c.surface2 else c.primaryBg)
                            .padding(horizontal = 16.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                    ) {
                        if (card.unlockRequired) {
                            Icon(
                                AuraIcons.Lock,
                                contentDescription = null,
                                tint = if (busy) c.ink3 else c.primaryFg,
                                modifier = Modifier.size(13.dp),
                            )
                        }
                        Text(
                            text = if (busy) "Working…" else "Approve",
                            style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                            color = if (busy) c.ink3 else c.primaryFg,
                        )
                    }
                }
            }
        } else {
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

        Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
            q.options.forEach { opt ->
                val isPicked = opt.label in selected
                val optionBg = when {
                    isPicked -> c.primaryBg
                    opt.recommended -> c.surface2
                    else -> c.bg
                }
                val optionBorder = when {
                    isPicked -> c.primaryBg
                    opt.recommended -> c.ok.copy(alpha = 0.45f)
                    else -> c.hairline
                }
                val labelColor = if (isPicked) c.primaryFg else c.ink
                val descColor = if (isPicked) c.primaryFg.copy(alpha = 0.78f) else c.ink3
                val badgeBg = if (isPicked) {
                    c.primaryFg.copy(alpha = 0.16f)
                } else {
                    c.ok.copy(alpha = if (c.isDark) 0.2f else 0.14f)
                }
                val badgeFg = if (isPicked) c.primaryFg else c.ok

                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .heightIn(min = 48.dp)
                        .clip(RoundedCornerShape(10.dp))
                        .background(optionBg)
                        .border(1.dp, optionBorder, RoundedCornerShape(10.dp))
                        .clickable(role = Role.Button) {
                            if (q.multiSelect) {
                                selected = if (isPicked) selected - opt.label else selected + opt.label
                            } else {
                                onSubmitSelected(card, q.id, q.prompt, listOf(opt.label))
                            }
                        }
                        .semantics { this.selected = isPicked }
                        .padding(horizontal = 12.dp, vertical = 10.dp),
                    verticalArrangement = Arrangement.spacedBy(3.dp),
                ) {
                    Row(
                        modifier = Modifier.fillMaxWidth(),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(8.dp),
                    ) {
                        Text(
                            text = opt.label,
                            style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.Medium),
                            color = labelColor,
                            modifier = Modifier.weight(1f),
                        )
                        if (opt.recommended) {
                            Box(
                                modifier = Modifier
                                    .clip(RoundedCornerShape(6.dp))
                                    .background(badgeBg)
                                    .padding(horizontal = 6.dp, vertical = 2.dp),
                            ) {
                                Text(
                                    text = "Recommended",
                                    style = MaterialTheme.typography.labelSmall.copy(fontWeight = FontWeight.SemiBold),
                                    color = badgeFg,
                                )
                            }
                        }
                    }
                    if (opt.description.isNotBlank()) {
                        Text(
                            text = opt.description,
                            style = MaterialTheme.typography.bodySmall,
                            color = descColor,
                        )
                    }
                }
            }
        }

        FlowRow(
            horizontalArrangement = Arrangement.spacedBy(8.dp),
            verticalArrangement = Arrangement.spacedBy(2.dp),
        ) {
            AuraPillChip(
                label = "Other…",
                selected = showOther,
                onClick = { showOther = !showOther },
            )
        }

        if (q.multiSelect && selected.isNotEmpty()) {
            AuraActionButton(
                label = "Submit (${selected.size})",
                variant = AuraButtonVariant.Primary,
                compact = true,
                onClick = { onSubmitSelected(card, q.id, q.prompt, selected.toList()) },
            )
        }

        if (showOther) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                AuraTextField(
                    value = otherText,
                    onValueChange = { otherText = it },
                    placeholder = "Write custom answer",
                    containerColor = c.bg,
                    modifier = Modifier.weight(1f),
                )
                AuraActionButton(
                    label = "Send",
                    variant = AuraButtonVariant.Primary,
                    compact = true,
                    enabled = otherText.isNotBlank(),
                    onClick = {
                        onSubmitFreeText(card, otherText)
                        otherText = ""
                    },
                )
            }
        }
    }
}

@Composable
private fun LiveActivityPillDock(
    banner: LiveActivityBannerState,
    reducedMotion: Boolean,
    onOpenLiveAgents: () -> Unit,
    onOpenRunDetail: (ActivityRunItem) -> Unit,
    onOpenCanvas: (String) -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    var expanded by remember { mutableStateOf(false) }

    if (banner.priority == LiveBannerPriority.ACTIVE_CANVAS && banner.canvasPanels.isNotEmpty()) {
        LiveCanvasHudStrip(
            panels = banner.canvasPanels,
            onOpenPanel = onOpenCanvas,
        )
        return
    }

    val isFailure = banner.priority == LiveBannerPriority.FAILED
    val isNeedsAction = banner.priority == LiveBannerPriority.NEEDS_ACTION
    val containerBg = when {
        isFailure -> c.dangerBg
        isNeedsAction -> c.warnBg
        else -> c.surface
    }
    val borderColor = when {
        isFailure -> c.danger
        isNeedsAction -> c.warn
        else -> c.hairline
    }
    val dotColor = when {
        isFailure -> c.danger
        isNeedsAction -> c.warn
        else -> c.ok
    }
    val dotAlpha = if (reducedMotion || isFailure) {
        1f
    } else {
        val pulse = rememberInfiniteTransition(label = "activity-dot")
        val a by pulse.animateFloat(
            initialValue = 0.35f,
            targetValue = 1f,
            animationSpec = infiniteRepeatable(
                animation = tween(durationMillis = 1000, easing = LinearEasing),
                repeatMode = RepeatMode.Reverse,
            ),
            label = "activity-dot-alpha",
        )
        a
    }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .padding(horizontal = 14.dp, vertical = 4.dp)
            .clip(RoundedCornerShape(AuraRadius.Md))
            .background(containerBg)
            .border(1.dp, borderColor, RoundedCornerShape(AuraRadius.Md)),
    ) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .defaultMinSize(minHeight = 48.dp)
                .clickable(role = Role.Button) {
                    if (banner.runs.isNotEmpty()) {
                        expanded = !expanded
                    } else {
                        onOpenLiveAgents()
                    }
                }
                .padding(horizontal = 12.dp, vertical = 6.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            Box(
                modifier = Modifier
                    .size(6.dp)
                    .alpha(dotAlpha)
                    .clip(CircleShape)
                    .background(dotColor),
            )
            Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(1.dp)) {
                Text(
                    text = banner.headline,
                    style = MaterialTheme.typography.labelLarge.copy(fontWeight = FontWeight.SemiBold),
                    color = if (isFailure) c.danger else c.ink,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
                if (banner.detail.isNotBlank()) {
                    Text(
                        text = banner.detail,
                        style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono),
                        color = c.ink2,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                }
            }
            if (banner.hasActiveRuns) {
                val activeCreatedAt = banner.runs.firstOrNull { !isTerminalActivityState(it.state) }?.createdAt.orEmpty()
                ElapsedTimeText(active = true, createdAt = activeCreatedAt)
            }
            if (banner.costLabel.isNotBlank()) {
                Text(
                    text = banner.costLabel,
                    style = MaterialTheme.typography.labelSmall.copy(
                        fontFamily = mono,
                        fontFeatureSettings = "tnum",
                    ),
                    color = c.ink3,
                )
            }
            if (isFailure && banner.runs.isNotEmpty()) {
                Box(
                    modifier = Modifier
                        .defaultMinSize(minWidth = 48.dp, minHeight = 48.dp)
                        .clickable(role = Role.Button) { onOpenRunDetail(banner.runs.first()) },
                    contentAlignment = Alignment.Center,
                ) {
                    Box(
                        modifier = Modifier
                            .height(30.dp)
                            .clip(RoundedCornerShape(AuraRadius.Sm))
                            .background(c.surface)
                            .border(1.dp, c.danger.copy(alpha = 0.5f), RoundedCornerShape(AuraRadius.Sm))
                            .padding(horizontal = 10.dp),
                        contentAlignment = Alignment.Center,
                    ) {
                        Text("Why?", style = MaterialTheme.typography.labelSmall.copy(fontWeight = FontWeight.SemiBold), color = c.danger)
                    }
                }
            }
            Icon(
                imageVector = if (expanded) AuraIcons.ChevronUp else AuraIcons.ChevronDown,
                contentDescription = if (expanded) "Collapse live agents" else "Expand live agents",
                tint = c.ink3,
                modifier = Modifier.size(16.dp),
            )
        }

        AnimatedVisibility(visible = expanded && banner.runs.isNotEmpty()) {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .background(c.surface),
            ) {
                HorizontalDivider(color = c.hairline)
                banner.runs.take(4).forEach { run ->
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .heightIn(min = 48.dp)
                            .clickable(role = Role.Button) { onOpenRunDetail(run) }
                            .padding(horizontal = 12.dp, vertical = 8.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(8.dp),
                    ) {
                        Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(1.dp)) {
                            Text(
                                text = run.displayName,
                                style = MaterialTheme.typography.bodySmall.copy(fontWeight = FontWeight.Medium),
                                color = c.ink,
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis,
                            )
                            val sub = when {
                                run.errorCode.isNotBlank() -> sanitizeUntrustedDisplay("${run.errorCode}: ${run.errorMessage}".trimEnd(':', ' '))
                                run.focusTool.isNotBlank() -> sanitizeUntrustedDisplay(run.focusTool, 128)
                                else -> sanitizeUntrustedDisplay(run.taskSummary)
                            }
                            if (sub.isNotBlank()) {
                                Text(
                                    text = sub,
                                    style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono),
                                    color = if (run.errorCode.isNotBlank()) c.danger else c.ink3,
                                    maxLines = 1,
                                    overflow = TextOverflow.Ellipsis,
                                )
                            }
                        }
                        RunStateChip(state = run.state)
                    }
                    HorizontalDivider(color = c.hairline)
                }
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .heightIn(min = 48.dp)
                        .clickable(role = Role.Button, onClick = onOpenLiveAgents)
                        .padding(horizontal = 12.dp, vertical = 10.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.SpaceBetween,
                ) {
                    Text(
                        text = "Open Live Agents",
                        style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                        color = c.ink,
                    )
                    Icon(AuraIcons.ChevronRight, contentDescription = null, tint = c.ink3, modifier = Modifier.size(15.dp))
                }
            }
        }
    }
}

@Composable
private fun ElapsedTimeText(
    active: Boolean,
    createdAt: String = "",
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    var seconds by remember(createdAt) {
        mutableLongStateOf(computeElapsedSeconds(createdAt, currentEpochMillis()) ?: 0L)
    }
    LaunchedEffect(active, createdAt) {
        if (!active) {
            seconds = 0L
            return@LaunchedEffect
        }
        val initial = computeElapsedSeconds(createdAt, currentEpochMillis())
        if (initial != null) {
            seconds = initial
            while (true) {
                delay(1_000L)
                seconds = computeElapsedSeconds(createdAt, currentEpochMillis()) ?: (seconds + 1L)
            }
        } else {
            while (true) {
                delay(1_000L)
                seconds++
            }
        }
    }
    if (seconds > 0L) {
        Text(
            text = formatElapsedCompact(seconds),
            style = MaterialTheme.typography.labelSmall.copy(
                fontFamily = mono,
                fontFeatureSettings = "tnum",
            ),
            color = c.ink3,
        )
    }
}

@Composable
private fun InlineFailureDiagnosticCard(
    group: InlineFailureGroup,
    onInspectTrace: (ActivityRunItem) -> Unit,
    onCopyDiagnostics: (String) -> Unit,
    onRetry: (ActivityRunItem) -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    val primaryRun = group.runs.first()
    var showBreakdown by remember(group.turnId) { mutableStateOf(false) }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Md))
            .background(c.dangerBg)
            .border(1.dp, c.danger.copy(alpha = 0.5f), RoundedCornerShape(AuraRadius.Md))
            .padding(12.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            Icon(AuraIcons.AlertTriangle, contentDescription = null, tint = c.danger, modifier = Modifier.size(16.dp))
            Text(
                text = if (group.runs.size > 1) {
                    "${group.runs.size}x · ${group.primarySpecialist}"
                } else {
                    group.primarySpecialist
                },
                style = MaterialTheme.typography.labelLarge.copy(fontWeight = FontWeight.SemiBold),
                color = c.ink,
                modifier = Modifier.weight(1f),
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            Box(
                modifier = Modifier
                    .clip(RoundedCornerShape(AuraRadius.Sm))
                    .background(c.surface)
                    .padding(horizontal = 7.dp, vertical = 3.dp),
            ) {
                Text(
                    text = group.errorCode,
                    style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono, fontWeight = FontWeight.SemiBold),
                    color = c.danger,
                )
            }
        }

        Text(
            text = sanitizeUntrustedDisplay(group.primarySummary),
            style = MaterialTheme.typography.bodySmall,
            color = c.ink,
            maxLines = 3,
            overflow = TextOverflow.Ellipsis,
        )

        if (group.primaryFailedTool.isNotBlank()) {
            Text(
                text = "Failed during: ${group.primaryFailedTool}",
                style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono),
                color = c.ink2,
            )
        }

        if (group.runs.size > 1) {
            Box(
                modifier = Modifier
                    .defaultMinSize(minWidth = 48.dp, minHeight = 48.dp)
                    .clickable(role = Role.Button) { showBreakdown = !showBreakdown },
                contentAlignment = Alignment.CenterStart,
            ) {
                Text(
                    text = if (showBreakdown) "Hide runs" else "Show all ${group.runs.size} runs",
                    style = MaterialTheme.typography.labelSmall.copy(fontWeight = FontWeight.SemiBold),
                    color = c.danger,
                )
            }
            if (showBreakdown) {
                Column(verticalArrangement = Arrangement.spacedBy(2.dp)) {
                    group.runs.forEach { run ->
                        Box(
                            modifier = Modifier
                                .fillMaxWidth()
                                .defaultMinSize(minHeight = 48.dp)
                                .clickable(role = Role.Button) { onInspectTrace(run) },
                            contentAlignment = Alignment.Center,
                        ) {
                            Row(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .height(34.dp)
                                    .clip(RoundedCornerShape(AuraRadius.Sm))
                                    .background(c.surface)
                                    .padding(horizontal = 10.dp),
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.SpaceBetween,
                            ) {
                                Text(
                                    text = sanitizeUntrustedDisplay(run.displayName, 64),
                                    style = MaterialTheme.typography.labelSmall,
                                    color = c.ink,
                                    maxLines = 1,
                                    overflow = TextOverflow.Ellipsis,
                                    modifier = Modifier.weight(1f),
                                )
                                Text(
                                    text = run.errorCode.ifBlank { run.state },
                                    style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono),
                                    color = c.danger,
                                )
                            }
                        }
                    }
                }
            }
        }

        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            AuraActionButton(
                label = "Trace",
                compact = true,
                fullWidth = true,
                onClick = { onInspectTrace(primaryRun) },
                modifier = Modifier.weight(1f),
            )
            AuraActionButton(
                label = "Copy",
                compact = true,
                fullWidth = true,
                onClick = { onCopyDiagnostics(formatFailureDiagnosticsBundle(group)) },
                modifier = Modifier.weight(1f),
            )
            AuraActionButton(
                label = "Retry",
                variant = AuraButtonVariant.Primary,
                compact = true,
                onClick = { onRetry(primaryRun) },
            )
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

@Composable
private fun LoadEarlierMessagesBanner(
    loading: Boolean,
    reducedMotion: Boolean,
    onClick: () -> Unit,
) {
    val c = LocalAuraColors.current
    Box(
        modifier = Modifier
            .fillMaxWidth()
            .heightIn(min = 48.dp)
            .clickable(
                enabled = !loading,
                role = Role.Button,
                onClick = onClick,
            )
            .padding(top = 2.dp, bottom = 6.dp),
        contentAlignment = Alignment.Center,
    ) {
        Column(
            modifier = Modifier
                .heightIn(min = 32.dp)
                .clip(RoundedCornerShape(99.dp))
                .background(c.surface)
                .border(1.dp, c.hairline, RoundedCornerShape(99.dp))
                .padding(horizontal = 14.dp, vertical = 6.dp),
            horizontalAlignment = Alignment.CenterHorizontally,
            verticalArrangement = Arrangement.spacedBy(4.dp, Alignment.CenterVertically),
        ) {
            Text(
                text = if (loading) "Loading earlier messages" else "Load earlier messages",
                style = MaterialTheme.typography.labelMedium,
                color = c.ink3,
            )
            if (loading) {
                if (reducedMotion) {
                    Box(
                        modifier = Modifier
                            .width(84.dp)
                            .height(2.dp)
                            .clip(RoundedCornerShape(99.dp))
                            .background(c.hairlineStrong),
                    )
                } else {
                    IndeterminateProgressBar(
                        trackColor = c.surface2,
                        fillColor = c.ink3,
                        modifier = Modifier
                            .width(84.dp)
                            .height(2.dp),
                    )
                }
            }
        }
    }
}

@Composable
private fun ChatSessionInboxRequestsBlock(
    state: AuraUiState,
    sessionApprovals: List<ApprovalCardView>,
    callbacks: ChatScreenCallbacks,
) {
    val c = LocalAuraColors.current
    val haptics = LocalHapticFeedback.current
    val teamGroupsInChat = remember(state.team.groups, state.activeSessionId) {
        state.team.groups.filter { it.sessionId == state.activeSessionId }
    }
    val handledTokens = remember(teamGroupsInChat) {
        buildSet {
            teamGroupsInChat.forEach { g ->
                g.tasks.forEach { t ->
                    t.question?.tokenId?.takeIf { it.isNotBlank() }?.let { add(it) }
                    t.approval?.tokenId?.takeIf { it.isNotBlank() }?.let { add(it) }
                }
            }
        }
    }
    val handledLimitGroupIds = remember(teamGroupsInChat) {
        teamGroupsInChat.filter { it.state.equals("paused_limit", ignoreCase = true) }.map { it.id }.toSet()
    }
    val sessionInboxItems = remember(state.activeSessionInboxItems, handledTokens, handledLimitGroupIds) {
        state.activeSessionInboxItems.filterNot { item ->
            val tok = item.tokenId.ifBlank { item.id }
            (item.kind == "question" && tok in handledTokens) ||
                (item.kind == "permission" && tok in handledTokens) ||
                (item.kind == "team_limit" && (item.teamLimit?.groupId ?: item.id) in handledLimitGroupIds)
        }
    }
    val filteredSessionApprovals = remember(sessionApprovals, handledTokens) {
        sessionApprovals.filterNot { it.tokenId in handledTokens }
    }
    val showSharedCard = sessionInboxItems.isNotEmpty()
    val visible = showSharedCard || filteredSessionApprovals.isNotEmpty()

    AnimatedVisibility(
        visible = visible,
        enter = fadeIn(tween(150)) + expandVertically(tween(180)),
        exit = fadeOut(tween(120)) + shrinkVertically(tween(150)),
    ) {
        if (showSharedCard) {
            val primaryItem = sessionInboxItems.first()
            val tokenId = primaryItem.tokenId.ifBlank { primaryItem.id }
            val previewArtId = remember(tokenId, state.approvals) {
                state.approvals
                    .firstOrNull { it.tokenId == tokenId }
                    ?.let { extractDesktopApprovalPreviewArtifactId(it) }
                    .orEmpty()
            }
            LaunchedEffect(previewArtId) {
                if (previewArtId.isNotBlank() && state.attachmentPreviews[previewArtId] == null) {
                    callbacks.onLoadAttachmentPreview(previewArtId)
                }
            }
            val previewBytes = previewArtId.takeIf { it.isNotBlank() }?.let { state.attachmentPreviews[it] }
            val nowMs = remember(state.inbox.lastSyncedAtMs, sessionInboxItems.size) { currentEpochMillis() }
            Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                InboxItemCard(
                    cardState = InboxItemCardState(
                        item = primaryItem,
                        nowEpochMs = nowMs,
                        disconnected = state.connectionState == RealtimeConnectionState.DISCONNECTED,
                        settled = false,
                        canDecide = state.hasApprovalsCapability && !state.inbox.noApprovalsPermission,
                        feedback = state.inbox.cardFeedback[primaryItem.stableKey] ?: InboxCardFeedbackState(),
                        fullArgumentsText = state.inbox.fullArgumentsByTokenId[tokenId] ?: primaryItem.fullArguments,
                        fullArgumentsLoading = tokenId in state.inbox.fullArgumentsLoadingTokenIds,
                        fullArgumentsViewed = tokenId in state.inbox.fullArgumentsViewedTokenIds,
                        fullArgumentsError = state.inbox.fullArgumentsErrorByTokenId[tokenId],
                        previewImageBytes = previewBytes,
                    ),
                    callbacks = callbacks.inboxCardCallbacks,
                )
                if (sessionInboxItems.size > 1) {
                    Text(
                        text = "+${sessionInboxItems.size - 1} more waiting in this chat",
                        style = MaterialTheme.typography.labelSmall,
                        color = c.ink3,
                        modifier = Modifier.padding(horizontal = 4.dp),
                    )
                }
            }
        } else {
            val primaryCard = filteredSessionApprovals.firstOrNull()
            if (primaryCard != null) {
                Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                    InlineApprovalBlock(
                        card = primaryCard,
                        busy = state.approvalBusy,
                        onApprove = {
                            haptics.performHapticFeedback(HapticFeedbackType.TextHandleMove)
                            callbacks.onApproveInline(primaryCard)
                        },
                        onReject = {
                            haptics.performHapticFeedback(HapticFeedbackType.TextHandleMove)
                            callbacks.onRejectInline(primaryCard)
                        },
                        onClick = { callbacks.onInspectApproval(primaryCard.tokenId) },
                    )
                    if (filteredSessionApprovals.size > 1) {
                        Text(
                            text = "+${filteredSessionApprovals.size - 1} more waiting in this chat",
                            style = MaterialTheme.typography.labelSmall,
                            color = c.ink3,
                            modifier = Modifier.padding(horizontal = 4.dp),
                        )
                    }
                }
            }
        }
    }
}

@Composable
private fun ChatAskAboutQuotationBar(
    draft: InboxAskAboutDraft,
    onDismiss: () -> Unit,
) {
    val c = LocalAuraColors.current
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(14.dp))
            .background(c.surface)
            .border(
                width = 1.dp,
                color = if (draft.outside) c.warn.copy(alpha = 0.5f) else c.hairlineStrong,
                shape = RoundedCornerShape(14.dp),
            )
            .padding(start = 12.dp, end = 4.dp, top = 8.dp, bottom = 8.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Column(
            modifier = Modifier.weight(1f),
            verticalArrangement = Arrangement.spacedBy(2.dp),
        ) {
            Text(
                text = draft.title,
                style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                color = c.ink,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            if (draft.preview.isNotBlank() && draft.preview != draft.title) {
                Text(
                    text = draft.preview,
                    style = MaterialTheme.typography.bodySmall,
                    color = c.ink2,
                    maxLines = 2,
                    overflow = TextOverflow.Ellipsis,
                )
            }
            if (draft.outside) {
                Text(
                    text = InboxCopy.OUTSIDE_TEXT_WARNING,
                    style = MaterialTheme.typography.labelSmall,
                    color = c.warn,
                )
            }
        }
        AuraIconAction(
            icon = AuraIcons.Close,
            contentDescription = "Remove attached update",
            tint = c.ink3,
            iconSize = 15.dp,
            onClick = onDismiss,
        )
    }
}
