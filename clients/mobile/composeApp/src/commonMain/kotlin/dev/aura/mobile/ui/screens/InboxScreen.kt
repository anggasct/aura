package dev.aura.mobile.ui.screens

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.focusable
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
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.derivedStateOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.runtime.withFrameNanos
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import dev.aura.mobile.network.RealtimeConnectionState
import dev.aura.mobile.protocol.InboxItem
import dev.aura.mobile.protocol.InboxReviewerDecisionItem
import dev.aura.mobile.protocol.InboxStandingRule
import dev.aura.mobile.protocol.SendMessageAboutPayload
import dev.aura.mobile.ui.components.AuraButton
import dev.aura.mobile.ui.components.AuraButtonSize
import dev.aura.mobile.ui.components.AuraButtonStyle
import dev.aura.mobile.ui.components.AuraEmptyState
import dev.aura.mobile.ui.components.AuraEmptyStateAction
import dev.aura.mobile.ui.components.AuraIconAction
import dev.aura.mobile.ui.components.AuraListRow
import dev.aura.mobile.ui.components.AuraListRowTrailingAction
import dev.aura.mobile.ui.components.AuraLoadError
import dev.aura.mobile.ui.components.AuraLoadErrorVariant
import dev.aura.mobile.ui.components.AuraSkeleton
import dev.aura.mobile.ui.components.AuraTopBar
import dev.aura.mobile.ui.components.InboxItemCard
import dev.aura.mobile.ui.components.InboxItemCardCallbacks
import dev.aura.mobile.ui.components.InboxItemCardState
import dev.aura.mobile.ui.components.InboxPlainTextField
import dev.aura.mobile.ui.components.ViewTabItem
import dev.aura.mobile.ui.components.ViewTabs
import dev.aura.mobile.ui.components.currentEpochMillis
import dev.aura.mobile.ui.components.inboxKindIcon
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.AuraUiState
import dev.aura.mobile.ui.state.InboxAskAboutDraft
import dev.aura.mobile.ui.state.InboxCardFeedbackState
import dev.aura.mobile.ui.state.InboxCopy
import dev.aura.mobile.ui.state.InboxInsteadFollowUpState
import dev.aura.mobile.ui.state.InboxRewindPreviewState
import dev.aura.mobile.ui.state.InboxRewindUndoState
import dev.aura.mobile.ui.state.InboxSingleItemState
import dev.aura.mobile.ui.state.InboxTab
import dev.aura.mobile.ui.state.InboxUiState
import dev.aura.mobile.ui.state.InboxUnsureFollowUpState
import dev.aura.mobile.ui.state.buildInboxVisibleCopy
import dev.aura.mobile.ui.state.extractDesktopApprovalPreviewArtifactId
import dev.aura.mobile.ui.state.formatDoneHeadline
import dev.aura.mobile.ui.state.formatDoneMetaLine
import dev.aura.mobile.ui.state.formatInboxClockOrDate
import dev.aura.mobile.ui.state.formatInboxDetailText
import dev.aura.mobile.ui.state.formatInboxEpochClock
import dev.aura.mobile.ui.state.formatInboxRelativeTime
import dev.aura.mobile.ui.state.formatReviewerVerdictPlain
import dev.aura.mobile.ui.state.formatStandingRuleSubtitle
import dev.aura.mobile.ui.state.formatUpdateFirstLine
import dev.aura.mobile.ui.state.humanizeReviewerToolName
import dev.aura.mobile.ui.state.sanitizePlainInboxText
import dev.aura.mobile.ui.theme.AuraColors
import dev.aura.mobile.ui.theme.AuraIconSize
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.AuraSpacing
import dev.aura.mobile.ui.theme.AuraTokens
import dev.aura.mobile.ui.theme.LocalAuraColors
import kotlinx.coroutines.delay

@Immutable
data class InboxScreenCallbacks(
    val onBack: () -> Unit,
    val onCloseSingleItem: () -> Unit,
    val onRetrySingleItem: () -> Unit,
    val onSelectTab: (InboxTab) -> Unit,
    val onRefreshActiveTab: () -> Unit,
    val onLoadMoreNeeds: () -> Unit,
    val onLoadMoreUpdates: () -> Unit,
    val onLoadMoreDone: () -> Unit,
    val onToggleExpandNeedsItem: (String) -> Unit,
    val onToggleExpandUpdate: (String) -> Unit,
    val onMarkVisibleUpdatesSeen: (List<String>) -> Unit,
    val onMarkAllUpdatesRead: () -> Unit,
    val onRevokeStandingRule: (InboxStandingRule) -> Unit,
    val onToggleReviewerDecisions: () -> Unit,
    val onUpdateInsteadDraft: (String) -> Unit,
    val onSendInsteadFollowUp: () -> Unit,
    val onDismissInsteadFollowUp: () -> Unit,
    val onDismissUnsureFollowUp: () -> Unit = {},
    val onDismissSettledNotice: () -> Unit,
    val onConsumeFocusTarget: () -> Unit = {},
    val onLoadAttachmentPreview: (String) -> Unit = {},
    val onConfirmRewind: () -> Unit,
    val onRefreshRewindPreview: () -> Unit,
    val onDismissRewindPreview: () -> Unit,
    val onUndoRewind: () -> Unit,
    val onOpenReviewerSafety: () -> Unit,
    val cardCallbacks: InboxItemCardCallbacks,
)

@Composable
fun InboxScreen(
    state: AuraUiState,
    callbacks: InboxScreenCallbacks,
) {
    val c = LocalAuraColors.current
    val inbox = state.inbox
    val disconnected = state.connectionState == RealtimeConnectionState.DISCONNECTED
    val canDecide = state.hasApprovalsCapability && !inbox.noApprovalsPermission
    val single = inbox.singleItem
    val nowMs = remember(inbox.lastSyncedAtMs, inbox.needsItems.size, inbox.doneItems.size, inbox.updatesItems.size) {
        currentEpochMillis()
    }

    Column(
        modifier = Modifier
            .fillMaxSize()
            .background(c.bg)
            .navigationBarsPadding(),
    ) {
        if (inbox.liveAnnouncement.isNotBlank()) {
            Box(
                modifier = Modifier
                    .size(1.dp)
                    .semantics {
                        liveRegion = LiveRegionMode.Polite
                        contentDescription = inbox.liveAnnouncement
                    },
            )
        }

        AuraTopBar(
            title = "Inbox",
            onNavigateBack = {
                if (single != null) callbacks.onCloseSingleItem() else callbacks.onBack()
            },
            showBottomDivider = single != null,
            actions = {
                if (single == null) {
                    AuraIconAction(
                        icon = AuraIcons.Retry,
                        contentDescription = "Refresh Inbox",
                        onClick = callbacks.onRefreshActiveTab,
                        tint = c.ink2,
                    )
                }
                if (single == null && (state.reviewerAvailable || state.hasOperation("security.status"))) {
                    AuraIconAction(
                        icon = AuraIcons.Shield,
                        contentDescription = "Reviewer & Safety",
                        onClick = callbacks.onOpenReviewerSafety,
                        tint = c.ink2,
                    )
                }
            },
        )

        if (single == null) {
            val showNeedsCount = !inbox.needsLoading || inbox.needsLoadedOnce
            val tabItems = remember(inbox.needsTotal, inbox.updatesUnseen, showNeedsCount) {
                listOf(
                    ViewTabItem(
                        id = InboxTab.NEEDS_YOU,
                        label = InboxTab.NEEDS_YOU.label,
                        count = if (showNeedsCount && inbox.needsTotal > 0) inbox.needsTotal else null,
                    ),
                    ViewTabItem(
                        id = InboxTab.UPDATES,
                        label = InboxTab.UPDATES.label,
                        showDot = inbox.updatesUnseen > 0,
                        dotContentDescription = "Unread updates",
                    ),
                    ViewTabItem(
                        id = InboxTab.DONE,
                        label = InboxTab.DONE.label,
                    ),
                )
            }
            ViewTabs(
                tabs = tabItems,
                activeId = state.inboxTab,
                onSelect = callbacks.onSelectTab,
                contentDescription = "Inbox views",
                modifier = Modifier.padding(horizontal = AuraSpacing.Lg),
            )
        }

        if (single != null) {
            InboxSingleItemBody(
                single = single,
                inbox = inbox,
                state = state,
                nowMs = nowMs,
                disconnected = disconnected,
                canDecide = canDecide,
                callbacks = callbacks,
                colors = c,
            )
        } else {
            InboxGlobalNotices(
                inbox = inbox,
                disconnected = disconnected,
                callbacks = callbacks,
                colors = c,
            )
            when (state.inboxTab) {
                InboxTab.NEEDS_YOU -> InboxNeedsYouTab(
                    inbox = inbox,
                    state = state,
                    nowMs = nowMs,
                    disconnected = disconnected,
                    canDecide = canDecide,
                    callbacks = callbacks,
                    colors = c,
                )
                InboxTab.UPDATES -> InboxUpdatesTab(
                    inbox = inbox,
                    nowMs = nowMs,
                    disconnected = disconnected,
                    callbacks = callbacks,
                    colors = c,
                )
                InboxTab.DONE -> InboxDoneTab(
                    inbox = inbox,
                    nowMs = nowMs,
                    disconnected = disconnected,
                    canDecide = canDecide,
                    callbacks = callbacks,
                    colors = c,
                )
            }
        }
    }
}

@Composable
private fun InboxGlobalNotices(
    inbox: InboxUiState,
    disconnected: Boolean,
    callbacks: InboxScreenCallbacks,
    colors: AuraColors,
) {
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .padding(horizontal = AuraSpacing.Lg),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
    ) {
        if (disconnected) {
            val timeLabel = formatInboxEpochClock(inbox.lastSyncedAtMs)
            AuraLoadError(
                variant = AuraLoadErrorVariant.Offline,
                title = InboxCopy.OFFLINE_TITLE,
                description = InboxCopy.offlineDetail(timeLabel),
                retryLabel = InboxCopy.TRY_AGAIN,
                onRetry = callbacks.onRefreshActiveTab,
                modifier = Modifier.padding(top = AuraSpacing.Md),
            )
        }

        if (inbox.unavailableSources.isNotEmpty()) {
            InboxBannerRow(
                message = InboxCopy.PARTIAL_SOURCE_MISSING,
                actionLabel = InboxCopy.TRY_AGAIN,
                onAction = callbacks.onRefreshActiveTab,
                accentBg = colors.warnBg,
                accentBorder = colors.warn.copy(alpha = 0.4f),
                colors = colors,
            )
        }

        val settledNotice = inbox.settledDeepLinkNotice
        if (!settledNotice.isNullOrBlank()) {
            InboxBannerRow(
                message = settledNotice,
                actionLabel = "Dismiss",
                onAction = callbacks.onDismissSettledNotice,
                accentBg = colors.surface,
                accentBorder = colors.hairlineStrong,
                colors = colors,
            )
        }

        val instead = inbox.insteadFollowUp
        if (instead != null) {
            InboxInsteadFollowUpBar(
                followUp = instead,
                disconnected = disconnected,
                onDraftChange = callbacks.onUpdateInsteadDraft,
                onSend = callbacks.onSendInsteadFollowUp,
                onDismiss = callbacks.onDismissInsteadFollowUp,
                colors = colors,
            )
        }

        val unsure = inbox.unsureFollowUp
        if (unsure != null) {
            InboxUnsureFollowUpBar(
                followUp = unsure,
                onOpenChat = {
                    callbacks.onDismissUnsureFollowUp()
                    callbacks.cardCallbacks.onOpenSession(unsure.sessionId)
                },
                onDismiss = callbacks.onDismissUnsureFollowUp,
                colors = colors,
            )
        }
    }
}

@Composable
private fun InboxUnsureFollowUpBar(
    followUp: InboxUnsureFollowUpState,
    onOpenChat: () -> Unit,
    onDismiss: () -> Unit,
    colors: AuraColors,
) {
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .padding(top = AuraSpacing.Sm)
            .clip(RoundedCornerShape(AuraRadius.Md))
            .background(colors.surface)
            .border(1.dp, colors.hairlineStrong, RoundedCornerShape(AuraRadius.Md))
            .padding(AuraSpacing.Md),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
    ) {
        Text(
            text = InboxCopy.UNSURE_MARKED_NOT_SENT,
            style = MaterialTheme.typography.bodySmall.copy(fontWeight = FontWeight.SemiBold),
            color = colors.ink,
        )
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
        ) {
            if (followUp.showOpenChat) {
                AuraButton(
                    label = InboxCopy.OPEN_THE_CHAT,
                    style = AuraButtonStyle.Line,
                    size = AuraButtonSize.Row,
                    onClick = onOpenChat,
                )
            }
            AuraButton(
                label = "Dismiss",
                style = AuraButtonStyle.Ghost,
                size = AuraButtonSize.Row,
                onClick = onDismiss,
            )
        }
    }
}

@Composable
private fun InboxBannerRow(
    message: String,
    actionLabel: String,
    onAction: () -> Unit,
    accentBg: androidx.compose.ui.graphics.Color,
    accentBorder: androidx.compose.ui.graphics.Color,
    colors: AuraColors,
) {
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .padding(top = AuraSpacing.Sm)
            .clip(RoundedCornerShape(AuraRadius.Md))
            .background(accentBg)
            .border(1.dp, accentBorder, RoundedCornerShape(AuraRadius.Md))
            .padding(horizontal = AuraSpacing.Md, vertical = AuraSpacing.Sm),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
    ) {
        Text(
            text = message,
            style = MaterialTheme.typography.bodySmall,
            color = colors.ink,
            modifier = Modifier.weight(1f),
        )
        AuraButton(
            label = actionLabel,
            style = AuraButtonStyle.Ghost,
            size = AuraButtonSize.Row,
            onClick = onAction,
        )
    }
}

@Composable
private fun InboxInsteadFollowUpBar(
    followUp: InboxInsteadFollowUpState,
    disconnected: Boolean,
    onDraftChange: (String) -> Unit,
    onSend: () -> Unit,
    onDismiss: () -> Unit,
    colors: AuraColors,
) {
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .padding(top = AuraSpacing.Sm)
            .clip(RoundedCornerShape(AuraRadius.Md))
            .background(colors.surface)
            .border(1.dp, colors.hairlineStrong, RoundedCornerShape(AuraRadius.Md))
            .padding(AuraSpacing.Md),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
    ) {
        Text(
            text = InboxCopy.TELL_AURA_INSTEAD_LABEL,
            style = MaterialTheme.typography.bodySmall.copy(fontWeight = FontWeight.SemiBold),
            color = colors.ink,
        )
        InboxPlainTextField(
            value = followUp.draft,
            onValueChange = onDraftChange,
            placeholder = InboxCopy.TELL_AURA_INSTEAD_LABEL,
            enabled = !followUp.sending && !disconnected,
            colors = colors,
        )
        if (!followUp.error.isNullOrBlank()) {
            Text(
                text = followUp.error,
                style = MaterialTheme.typography.bodySmall,
                color = colors.danger,
            )
        }
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
        ) {
            AuraButton(
                label = "Dismiss",
                style = AuraButtonStyle.Ghost,
                size = AuraButtonSize.Row,
                disabled = followUp.sending,
                onClick = onDismiss,
            )
            AuraButton(
                label = "Send",
                style = AuraButtonStyle.Solid,
                size = AuraButtonSize.Row,
                busy = followUp.sending,
                busyLabel = "Sending…",
                disabled = disconnected || followUp.draft.trim().isEmpty(),
                onClick = onSend,
            )
        }
    }
}

@Composable
private fun InboxSingleItemBody(
    single: InboxSingleItemState,
    inbox: InboxUiState,
    state: AuraUiState,
    nowMs: Long,
    disconnected: Boolean,
    canDecide: Boolean,
    callbacks: InboxScreenCallbacks,
    colors: AuraColors,
) {
    LazyColumn(
        modifier = Modifier.fillMaxSize(),
        contentPadding = PaddingValues(AuraSpacing.Lg),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
    ) {
        item(key = "single-body") {
            when {
                single.loading -> AuraSkeleton(rows = 2, label = "Loading request")
                single.notFound -> AuraEmptyState(
                    title = InboxCopy.ITEM_NOT_FOUND,
                    icon = AuraIcons.Clock,
                    action = AuraEmptyStateAction(
                        label = "Back to Inbox",
                        onClick = callbacks.onCloseSingleItem,
                    ),
                )
                !single.error.isNullOrBlank() -> AuraLoadError(
                    title = InboxCopy.COULD_NOT_LOAD,
                    description = single.error,
                    retryLabel = InboxCopy.TRY_AGAIN,
                    onRetry = callbacks.onRetrySingleItem,
                )
                single.item != null -> {
                    val item = single.item
                    val previewArtId = remember(item.tokenId, item.id, state.approvals) {
                        resolveInboxItemPreviewArtifactId(item, state)
                    }
                    LaunchedEffect(previewArtId) {
                        if (previewArtId.isNotBlank() && state.attachmentPreviews[previewArtId] == null) {
                            callbacks.onLoadAttachmentPreview(previewArtId)
                        }
                    }
                    InboxItemCard(
                        cardState = buildCardState(item, inbox, state, nowMs, disconnected, single.settled, canDecide),
                        callbacks = callbacks.cardCallbacks,
                    )
                }
            }
        }
    }
}

@Composable
private fun InboxNeedsYouTab(
    inbox: InboxUiState,
    state: AuraUiState,
    nowMs: Long,
    disconnected: Boolean,
    canDecide: Boolean,
    callbacks: InboxScreenCallbacks,
    colors: AuraColors,
) {
    val focusRequesters = remember { mutableMapOf<String, FocusRequester>() }
    val emptyFocusRequester = remember { FocusRequester() }
    LaunchedEffect(inbox.pendingFocusTargetKey, inbox.needsItems) {
        val target = inbox.pendingFocusTargetKey ?: return@LaunchedEffect
        withFrameNanos {}
        if (target == InboxCopy.EMPTY_FOCUS_TARGET_KEY) {
            if (inbox.needsItems.isEmpty()) {
                runCatching { emptyFocusRequester.requestFocus() }
                callbacks.onConsumeFocusTarget()
            }
        } else if (inbox.needsItems.any { it.stableKey == target }) {
            var requester = focusRequesters[target]
            if (requester == null) {
                withFrameNanos {}
                requester = focusRequesters[target]
            }
            if (requester != null) {
                runCatching { requester.requestFocus() }
                callbacks.onConsumeFocusTarget()
            }
        } else {
            callbacks.onConsumeFocusTarget()
        }
    }
    LazyColumn(
        modifier = Modifier.fillMaxSize(),
        contentPadding = PaddingValues(AuraSpacing.Lg),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
    ) {
        when {
            inbox.needsLoading && inbox.needsItems.isEmpty() -> {
                item(key = "needs-skeleton") {
                    AuraSkeleton(rows = 3, label = "Loading Inbox")
                }
            }
            !canDecide && inbox.needsItems.isEmpty() -> {
                item(key = "needs-no-perm") {
                    AuraEmptyState(
                        title = InboxCopy.DECIDE_ON_COMPUTER,
                        description = "This phone can read Updates, while approvals and decisions stay on your computer.",
                        icon = AuraIcons.Monitor,
                        action = AuraEmptyStateAction(
                            label = "Open Updates",
                            onClick = { callbacks.onSelectTab(InboxTab.UPDATES) },
                        ),
                    )
                }
            }
            !inbox.needsError.isNullOrBlank() && inbox.needsItems.isEmpty() -> {
                item(key = "needs-error") {
                    AuraLoadError(
                        title = InboxCopy.COULD_NOT_LOAD,
                        retryLabel = InboxCopy.TRY_AGAIN,
                        onRetry = callbacks.onRefreshActiveTab,
                    )
                }
            }
            inbox.needsItems.isEmpty() -> {
                item(key = "needs-empty") {
                    Box(
                        modifier = Modifier
                            .fillMaxWidth()
                            .focusRequester(emptyFocusRequester)
                            .focusable(),
                    ) {
                        AuraEmptyState(
                            title = InboxCopy.EMPTY_NEEDS_TITLE,
                            description = InboxCopy.EMPTY_NEEDS_BODY,
                            icon = AuraIcons.Check,
                        )
                    }
                }
            }
            else -> {
                itemsIndexed(
                    items = inbox.needsItems,
                    key = { _, item -> "needs:${item.stableKey}" },
                ) { index, item ->
                    val expanded = index == 0 || item.stableKey in inbox.expandedItemKeys
                    if (expanded) {
                        val requester = remember(item.stableKey) {
                            focusRequesters.getOrPut(item.stableKey) { FocusRequester() }
                        }
                        val previewArtId = remember(item.tokenId, item.id, state.approvals) {
                            resolveInboxItemPreviewArtifactId(item, state)
                        }
                        LaunchedEffect(previewArtId) {
                            if (previewArtId.isNotBlank() && state.attachmentPreviews[previewArtId] == null) {
                                callbacks.onLoadAttachmentPreview(previewArtId)
                            }
                        }
                        InboxItemCard(
                            cardState = buildCardState(item, inbox, state, nowMs, disconnected, false, canDecide),
                            callbacks = callbacks.cardCallbacks,
                            headingFocusRequester = requester,
                        )
                    } else {
                        InboxCompactNeedsRow(
                            item = item,
                            nowMs = nowMs,
                            onClick = { callbacks.onToggleExpandNeedsItem(item.stableKey) },
                            colors = colors,
                        )
                    }
                }
                if (!inbox.needsCursor.isNullOrBlank()) {
                    item(key = "needs-load-more") {
                        AuraButton(
                            label = "Load more",
                            style = AuraButtonStyle.Line,
                            size = AuraButtonSize.Row,
                            busy = inbox.needsLoading,
                            busyLabel = "Loading…",
                            fullWidth = true,
                            onClick = callbacks.onLoadMoreNeeds,
                        )
                    }
                }
            }
        }
    }
}

@Composable
private fun InboxCompactNeedsRow(
    item: InboxItem,
    nowMs: Long,
    onClick: () -> Unit,
    colors: AuraColors,
) {
    val copy = remember(item, nowMs) { buildInboxVisibleCopy(item, nowMs) }
    val isProblem = item.group.equals("problem", ignoreCase = true)
    val iconTint = if (isProblem) colors.danger else colors.warn
    val age = remember(item.createdAt, nowMs) { formatInboxRelativeTime(item.createdAt, nowMs) }

    Column(modifier = Modifier.fillMaxWidth()) {
        HorizontalDivider(color = colors.hairline)
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .heightIn(min = 68.dp)
                .clickable(role = Role.Button, onClick = onClick)
                .padding(vertical = AuraSpacing.Md, horizontal = AuraSpacing.Xs),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
        ) {
            Icon(
                imageVector = inboxKindIcon(item.kind),
                contentDescription = null,
                tint = iconTint,
                modifier = Modifier.size(AuraIconSize.Lg),
            )
            Column(
                modifier = Modifier.weight(1f),
                verticalArrangement = Arrangement.spacedBy(2.dp),
            ) {
                Text(
                    text = copy.title,
                    style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.SemiBold),
                    color = colors.ink,
                    maxLines = 2,
                    overflow = TextOverflow.Ellipsis,
                )
                val subtitle = copy.provenanceLine.ifBlank { copy.detail }
                if (subtitle.isNotBlank()) {
                    Text(
                        text = subtitle,
                        style = MaterialTheme.typography.bodySmall,
                        color = colors.ink2,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                }
            }
            if (age.isNotBlank()) {
                Text(
                    text = age,
                    style = MaterialTheme.typography.bodySmall,
                    color = colors.ink3,
                )
            }
        }
    }
}

@Composable
private fun InboxUpdatesTab(
    inbox: InboxUiState,
    nowMs: Long,
    disconnected: Boolean,
    callbacks: InboxScreenCallbacks,
    colors: AuraColors,
) {
    val listState = rememberLazyListState()
    val visibleUnseenIds by remember(inbox.updatesItems, listState) {
        derivedStateOf {
            val visibleKeys = listState.layoutInfo.visibleItemsInfo.mapNotNull { it.key as? String }.toSet()
            inbox.updatesItems
                .filter { it.kind == "update" && it.update?.unseen == true && "upd:${it.id}" in visibleKeys }
                .map { it.id }
                .take(100)
        }
    }

    LaunchedEffect(visibleUnseenIds, disconnected, inbox.updatesLoading) {
        if (!disconnected && !inbox.updatesLoading && visibleUnseenIds.isNotEmpty()) {
            delay(1_000L)
            callbacks.onMarkVisibleUpdatesSeen(visibleUnseenIds)
        }
    }

    LazyColumn(
        state = listState,
        modifier = Modifier.fillMaxSize(),
        contentPadding = PaddingValues(AuraSpacing.Lg),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
    ) {
        if (!inbox.updatesActionError.isNullOrBlank()) {
            item(key = "updates-action-err") {
                InboxBannerRow(
                    message = inbox.updatesActionError,
                    actionLabel = InboxCopy.TRY_AGAIN,
                    onAction = callbacks.onRefreshActiveTab,
                    accentBg = colors.dangerBg,
                    accentBorder = colors.danger.copy(alpha = 0.4f),
                    colors = colors,
                )
            }
        }

        if (inbox.updatesItems.isNotEmpty() && inbox.updatesUnseen > 0) {
            item(key = "updates-toolbar") {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.SpaceBetween,
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Text(
                        text = "New updates waiting",
                        style = MaterialTheme.typography.bodySmall,
                        color = colors.ink2,
                    )
                    AuraButton(
                        label = InboxCopy.MARK_ALL_READ,
                        style = AuraButtonStyle.Ghost,
                        size = AuraButtonSize.Row,
                        busy = inbox.markingAllRead,
                        busyLabel = "Saving…",
                        disabled = disconnected,
                        onClick = callbacks.onMarkAllUpdatesRead,
                    )
                }
            }
        }

        when {
            inbox.updatesLoading && inbox.updatesItems.isEmpty() -> {
                item(key = "updates-skeleton") {
                    AuraSkeleton(rows = 3, label = "Loading Updates")
                }
            }
            !inbox.updatesError.isNullOrBlank() && inbox.updatesItems.isEmpty() -> {
                item(key = "updates-error") {
                    AuraLoadError(
                        title = InboxCopy.COULD_NOT_LOAD,
                        retryLabel = InboxCopy.TRY_AGAIN,
                        onRetry = callbacks.onRefreshActiveTab,
                    )
                }
            }
            inbox.updatesItems.isEmpty() -> {
                item(key = "updates-empty") {
                    AuraEmptyState(
                        title = InboxCopy.EMPTY_UPDATES_TITLE,
                        description = InboxCopy.EMPTY_UPDATES_BODY,
                        icon = AuraIcons.Check,
                    )
                }
            }
            else -> {
                items(
                    items = inbox.updatesItems,
                    key = { "upd:${it.id}" },
                ) { item ->
                    val isBrief = item.kind == "update" && item.update?.kind == "brief"
                    if (isBrief) {
                        InboxBriefUpdateCard(
                            item = item,
                            expanded = item.id in inbox.expandedUpdateIds,
                            nowMs = nowMs,
                            onToggleExpand = { callbacks.onToggleExpandUpdate(item.id) },
                            onAskAbout = callbacks.cardCallbacks.onAskAbout,
                            colors = colors,
                        )
                    } else {
                        InboxCompactUpdateRow(
                            item = item,
                            expanded = item.id in inbox.expandedUpdateIds,
                            nowMs = nowMs,
                            onToggleExpand = { callbacks.onToggleExpandUpdate(item.id) },
                            onOpenSession = callbacks.cardCallbacks.onOpenSession,
                            onAskAbout = callbacks.cardCallbacks.onAskAbout,
                            colors = colors,
                        )
                    }
                }
                if (!inbox.updatesCursor.isNullOrBlank()) {
                    item(key = "updates-load-more") {
                        AuraButton(
                            label = "Load more",
                            style = AuraButtonStyle.Line,
                            size = AuraButtonSize.Row,
                            busy = inbox.updatesLoading,
                            busyLabel = "Loading…",
                            fullWidth = true,
                            onClick = callbacks.onLoadMoreUpdates,
                        )
                    }
                }
            }
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun InboxBriefUpdateCard(
    item: InboxItem,
    expanded: Boolean,
    nowMs: Long,
    onToggleExpand: () -> Unit,
    onAskAbout: (InboxAskAboutDraft) -> Unit,
    colors: AuraColors,
) {
    val fullText = remember(item) {
        formatInboxDetailText(item.update?.text?.ifBlank { null } ?: item.summary, 8000)
    }
    val title = remember(item) { sanitizePlainInboxText(item.title, 200).ifBlank { "Brief" } }
    val timeText = remember(item.createdAt, nowMs) { formatInboxClockOrDate(item.createdAt, nowMs) }
    val isLong = fullText.length > 260

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Lg))
            .background(colors.surface)
            .border(1.dp, colors.hairline, RoundedCornerShape(AuraRadius.Lg))
            .padding(AuraSpacing.Xl),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
        ) {
            if (item.update?.unseen == true) {
                Box(
                    modifier = Modifier
                        .size(7.dp)
                        .clip(CircleShape)
                        .background(colors.warn)
                        .semantics { contentDescription = "Unread update" },
                )
            }
            Text(
                text = title,
                style = MaterialTheme.typography.titleMedium.copy(fontWeight = FontWeight.SemiBold),
                color = colors.ink,
                modifier = Modifier.weight(1f),
            )
            if (timeText.isNotBlank()) {
                Text(text = timeText, style = MaterialTheme.typography.bodySmall, color = colors.ink3)
            }
        }
        if (item.outsideContent) {
            Text(
                text = InboxCopy.OUTSIDE_TEXT_WARNING,
                style = MaterialTheme.typography.bodySmall.copy(fontWeight = FontWeight.Medium),
                color = colors.warn,
            )
        }
        if (fullText.isNotBlank()) {
            Text(
                text = fullText,
                style = MaterialTheme.typography.bodyMedium,
                color = colors.ink2,
                maxLines = if (expanded || !isLong) Int.MAX_VALUE else 5,
                overflow = TextOverflow.Ellipsis,
            )
        }
        FlowRow(
            horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
            verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
        ) {
            if (isLong) {
                AuraButton(
                    label = if (expanded) "Show less" else "Read all",
                    style = AuraButtonStyle.Solid,
                    size = AuraButtonSize.Row,
                    onClick = onToggleExpand,
                )
            }
            AuraButton(
                label = InboxCopy.ASK_ABOUT_IT,
                style = if (isLong) AuraButtonStyle.Line else AuraButtonStyle.Solid,
                size = AuraButtonSize.Row,
                onClick = {
                    onAskAbout(
                        InboxAskAboutDraft(
                            about = SendMessageAboutPayload(inboxUpdate = item.id),
                            title = title,
                            preview = fullText.ifBlank { title },
                            outside = item.outsideContent,
                        ),
                    )
                },
            )
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun InboxCompactUpdateRow(
    item: InboxItem,
    expanded: Boolean,
    nowMs: Long,
    onToggleExpand: () -> Unit,
    onOpenSession: (String) -> Unit,
    onAskAbout: (InboxAskAboutDraft) -> Unit,
    colors: AuraColors,
) {
    val updateKind = item.update?.kind.orEmpty()
    val fullText = remember(item) {
        formatInboxDetailText(item.update?.text?.ifBlank { null } ?: item.summary, 8000)
    }
    val title = remember(item) { sanitizePlainInboxText(item.title, 200).ifBlank { "Update from Aura" } }
    val preview = remember(fullText, title) {
        val first = formatUpdateFirstLine(fullText)
        if (first.equals(title, ignoreCase = true)) "" else first
    }
    val timeText = remember(item.createdAt, nowMs) { formatInboxClockOrDate(item.createdAt, nowMs) }
    val hasChat = item.sessionId.isNotBlank() && !item.sessionMissing

    val askAction = {
        onAskAbout(
            InboxAskAboutDraft(
                about = SendMessageAboutPayload(inboxUpdate = item.id),
                title = title,
                preview = fullText.ifBlank { title },
                outside = item.outsideContent,
            ),
        )
    }

    Column(modifier = Modifier.fillMaxWidth()) {
        HorizontalDivider(color = colors.hairline)
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .padding(vertical = AuraSpacing.Md, horizontal = AuraSpacing.Xs),
            verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
        ) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
            ) {
                Box(contentAlignment = Alignment.Center) {
                    Icon(
                        imageVector = if (updateKind.contains("fail")) AuraIcons.AlertTriangle else AuraIcons.Check,
                        contentDescription = null,
                        tint = if (updateKind.contains("fail")) colors.danger else colors.ok,
                        modifier = Modifier.size(AuraIconSize.Lg),
                    )
                    if (item.update?.unseen == true) {
                        Box(
                            modifier = Modifier
                                .align(Alignment.TopEnd)
                                .size(7.dp)
                                .clip(CircleShape)
                                .background(colors.warn)
                                .semantics { contentDescription = "Unread update" },
                        )
                    }
                }
                Column(
                    modifier = Modifier.weight(1f),
                    verticalArrangement = Arrangement.spacedBy(2.dp),
                ) {
                    Text(
                        text = title,
                        style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.Medium),
                        color = colors.ink,
                        maxLines = 2,
                        overflow = TextOverflow.Ellipsis,
                    )
                    val meta = listOf(timeText, if (!expanded) preview else "").filter { it.isNotBlank() }.joinToString(" · ")
                    if (meta.isNotBlank()) {
                        Text(
                            text = meta,
                            style = MaterialTheme.typography.bodySmall,
                            color = colors.ink2,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                        )
                    }
                }
                if (!expanded) {
                    val (actionLabel, actionClick) = when {
                        updateKind == "changes_ready" && hasChat -> "See the changes" to { onOpenSession(item.sessionId) }
                        updateKind == "long_job" && hasChat -> "See result" to { onOpenSession(item.sessionId) }
                        fullText.isNotBlank() -> "Read all" to onToggleExpand
                        item.kind == "update" -> InboxCopy.ASK_ABOUT_IT to askAction
                        else -> null to null
                    }
                    if (actionLabel != null && actionClick != null) {
                        AuraButton(
                            label = actionLabel,
                            style = AuraButtonStyle.Line,
                            size = AuraButtonSize.Row,
                            onClick = actionClick,
                        )
                    }
                }
            }

            if (item.outsideContent) {
                Text(
                    text = InboxCopy.OUTSIDE_TEXT_WARNING,
                    style = MaterialTheme.typography.bodySmall.copy(fontWeight = FontWeight.Medium),
                    color = colors.warn,
                )
            }

            if (expanded) {
                if (fullText.isNotBlank()) {
                    Text(
                        text = fullText,
                        style = MaterialTheme.typography.bodyMedium,
                        color = colors.ink2,
                    )
                }
                FlowRow(
                    horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
                    verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
                ) {
                    if (hasChat) {
                        AuraButton(
                            label = if (updateKind == "changes_ready") "See the changes" else "See result",
                            style = AuraButtonStyle.Line,
                            size = AuraButtonSize.Row,
                            onClick = { onOpenSession(item.sessionId) },
                        )
                    }
                    if (item.kind == "update") {
                        AuraButton(
                            label = InboxCopy.ASK_ABOUT_IT,
                            style = AuraButtonStyle.Line,
                            size = AuraButtonSize.Row,
                            onClick = askAction,
                        )
                    }
                    AuraButton(
                        label = "Show less",
                        style = AuraButtonStyle.Ghost,
                        size = AuraButtonSize.Row,
                        onClick = onToggleExpand,
                    )
                }
            }
        }
    }
}

@Composable
private fun InboxDoneTab(
    inbox: InboxUiState,
    nowMs: Long,
    disconnected: Boolean,
    canDecide: Boolean,
    callbacks: InboxScreenCallbacks,
    colors: AuraColors,
) {
    LazyColumn(
        modifier = Modifier.fillMaxSize(),
        contentPadding = PaddingValues(AuraSpacing.Lg),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
    ) {
        val rewindUndo = inbox.rewindUndo
        if (rewindUndo != null) {
            item(key = "done-rewind-undo") {
                InboxRewindUndoBanner(
                    undo = rewindUndo,
                    disconnected = disconnected,
                    onUndo = callbacks.onUndoRewind,
                    colors = colors,
                )
            }
        }

        val rewindPreview = inbox.rewindPreview
        if (rewindPreview != null) {
            item(key = "done-rewind-preview") {
                InboxRewindPreviewCard(
                    preview = rewindPreview,
                    nowMs = nowMs,
                    disconnected = disconnected,
                    onConfirm = callbacks.onConfirmRewind,
                    onRefresh = callbacks.onRefreshRewindPreview,
                    onCancel = callbacks.onDismissRewindPreview,
                    colors = colors,
                )
            }
        }

        when {
            inbox.doneLoading && inbox.doneItems.isEmpty() && inbox.doneSummary == null -> {
                item(key = "done-skeleton") {
                    AuraSkeleton(rows = 3, label = "Loading Done")
                }
            }
            !canDecide && inbox.doneItems.isEmpty() && inbox.doneSummary == null -> {
                item(key = "done-no-perm") {
                    AuraEmptyState(
                        title = InboxCopy.DECIDE_ON_COMPUTER,
                        icon = AuraIcons.Monitor,
                    )
                }
            }
            !inbox.doneError.isNullOrBlank() && inbox.doneItems.isEmpty() -> {
                item(key = "done-error") {
                    AuraLoadError(
                        title = InboxCopy.COULD_NOT_LOAD,
                        retryLabel = InboxCopy.TRY_AGAIN,
                        onRetry = callbacks.onRefreshActiveTab,
                    )
                }
            }
            else -> {
                val rules = inbox.doneSummary?.standingRules.orEmpty()
                if (rules.isNotEmpty()) {
                    item(key = "done-rules-hdr") {
                        Text(
                            text = "Active permissions",
                            style = MaterialTheme.typography.labelLarge.copy(fontWeight = FontWeight.SemiBold),
                            color = colors.ink2,
                            modifier = Modifier.semantics { heading() },
                        )
                    }
                    items(items = rules, key = { "rule:${it.kind}:${it.id}" }) { rule ->
                        AuraListRow(
                            title = "Always allowed: ${sanitizePlainInboxText(rule.label, 200)}",
                            meta = formatStandingRuleSubtitle(rule, nowMs),
                            leadingIcon = AuraIcons.Check,
                            action = if (rule.revocable && canDecide) {
                                AuraListRowTrailingAction(
                                    label = InboxCopy.STOP_ALLOWING,
                                    busy = inbox.revokingRuleId == rule.id,
                                    busyLabel = "Stopping…",
                                    disabled = disconnected,
                                    disabledReason = if (disconnected) "Offline" else null,
                                    onClick = { callbacks.onRevokeStandingRule(rule) },
                                )
                            } else {
                                null
                            },
                        )
                    }
                }

                if (inbox.doneItems.isEmpty()) {
                    item(key = "done-empty") {
                        AuraEmptyState(
                            title = InboxCopy.EMPTY_DONE_TITLE,
                            description = InboxCopy.EMPTY_DONE_BODY,
                            icon = AuraIcons.History,
                        )
                    }
                } else {
                    items(items = inbox.doneItems, key = { "done:${it.stableKey}" }) { item ->
                        InboxDoneRow(
                            item = item,
                            nowMs = nowMs,
                            disconnected = disconnected,
                            canDecide = canDecide,
                            onOpenSession = callbacks.cardCallbacks.onOpenSession,
                            onStartRewind = callbacks.cardCallbacks.onStartRewind,
                            colors = colors,
                        )
                    }
                    if (!inbox.doneCursor.isNullOrBlank()) {
                        item(key = "done-load-more") {
                            AuraButton(
                                label = "Load more",
                                style = AuraButtonStyle.Line,
                                size = AuraButtonSize.Row,
                                busy = inbox.doneLoading,
                                busyLabel = "Loading…",
                                fullWidth = true,
                                onClick = callbacks.onLoadMoreDone,
                            )
                        }
                    }
                }

                val doneSummary = inbox.doneSummary
                if (doneSummary != null) {
                    item(key = "done-reviewer-summary") {
                        InboxReviewerSummaryBlock(
                            count = doneSummary.reviewerDecisions30d,
                            loading = inbox.reviewerLoading,
                            decisions = inbox.reviewerDecisions,
                            onToggle = callbacks.onToggleReviewerDecisions,
                            colors = colors,
                        )
                    }
                }
            }
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun InboxDoneRow(
    item: InboxItem,
    nowMs: Long,
    disconnected: Boolean,
    canDecide: Boolean,
    onOpenSession: (String) -> Unit,
    onStartRewind: (InboxItem) -> Unit,
    colors: AuraColors,
) {
    val headline = remember(item) { formatDoneHeadline(item) }
    val meta = remember(item, nowMs) { formatDoneMetaLine(item, nowMs) }
    val (icon, tint) = when (item.status.trim().lowercase()) {
        "approved", "resolved" -> AuraIcons.Check to colors.ok
        "denied", "failed" -> AuraIcons.Close to colors.danger
        "expired" -> AuraIcons.Clock to colors.ink3
        else -> AuraIcons.MessageSquare to colors.ink2
    }
    val hasChat = item.sessionId.isNotBlank() && !item.sessionMissing
    var showTechnical by remember(item.stableKey) { mutableStateOf(false) }

    Column(modifier = Modifier.fillMaxWidth()) {
        HorizontalDivider(color = colors.hairline)
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .padding(vertical = AuraSpacing.Md, horizontal = AuraSpacing.Xs),
            verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
        ) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
            ) {
                Icon(
                    imageVector = icon,
                    contentDescription = null,
                    tint = tint,
                    modifier = Modifier.size(AuraIconSize.Lg),
                )
                Column(
                    modifier = Modifier.weight(1f),
                    verticalArrangement = Arrangement.spacedBy(2.dp),
                ) {
                    Text(
                        text = headline,
                        style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.Medium),
                        color = colors.ink,
                    )
                    if (meta.isNotBlank()) {
                        Text(
                            text = meta,
                            style = MaterialTheme.typography.bodySmall,
                            color = colors.ink2,
                        )
                    }
                }
            }
            if (hasChat || item.rewind != null || item.technical != null) {
                FlowRow(
                    horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
                    verticalArrangement = Arrangement.spacedBy(AuraSpacing.Xs),
                ) {
                    if (item.rewind != null && canDecide) {
                        AuraButton(
                            label = InboxCopy.GO_BACK_TO_BEFORE_THIS,
                            style = AuraButtonStyle.Line,
                            size = AuraButtonSize.Row,
                            disabled = disconnected,
                            disabledReason = if (disconnected) "Offline" else null,
                            onClick = { onStartRewind(item) },
                        )
                    }
                    if (hasChat) {
                        AuraButton(
                            label = InboxCopy.OPEN_THE_CHAT,
                            style = AuraButtonStyle.Ghost,
                            size = AuraButtonSize.Row,
                            onClick = { onOpenSession(item.sessionId) },
                        )
                    }
                    if (item.technical != null) {
                        AuraButton(
                            label = if (showTechnical) "Hide technical details" else InboxCopy.TECHNICAL_DETAILS,
                            style = AuraButtonStyle.Ghost,
                            size = AuraButtonSize.Row,
                            onClick = { showTechnical = !showTechnical },
                        )
                    }
                }
            }
            if (showTechnical && item.technical != null) {
                val tech = item.technical
                val lines = listOfNotNull(
                    tech.toolName.takeIf { it.isNotBlank() }?.let { "Tool: $it" },
                    tech.tokenId.takeIf { it.isNotBlank() }?.let { "Token: $it" },
                    tech.digest.takeIf { it.isNotBlank() }?.let { "Digest: $it" },
                    tech.sessionId.takeIf { it.isNotBlank() }?.let { "Session: $it" },
                    tech.checkpointId.takeIf { it.isNotBlank() }?.let { "Checkpoint: $it" },
                )
                if (lines.isNotEmpty()) {
                    Column(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(AuraRadius.Md))
                            .background(colors.surface)
                            .padding(AuraSpacing.Md),
                        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Xs),
                    ) {
                        lines.forEach { line ->
                            Text(text = line, style = MaterialTheme.typography.bodySmall, color = colors.ink2)
                        }
                    }
                }
            }
        }
    }
}

@Composable
private fun InboxReviewerSummaryBlock(
    count: Int,
    loading: Boolean,
    decisions: List<InboxReviewerDecisionItem>?,
    onToggle: () -> Unit,
    colors: AuraColors,
) {
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .padding(top = AuraSpacing.Sm),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
    ) {
        Text(
            text = InboxCopy.reviewerDecisionsSummary(count),
            style = MaterialTheme.typography.bodySmall,
            color = colors.ink2,
        )
        AuraButton(
            label = if (decisions != null) "Hide" else InboxCopy.SHOW_THOSE,
            style = AuraButtonStyle.Ghost,
            size = AuraButtonSize.Row,
            busy = loading,
            busyLabel = "Loading…",
            onClick = onToggle,
        )
        if (decisions != null) {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(AuraRadius.Md))
                    .background(colors.surface)
                    .border(1.dp, colors.hairline, RoundedCornerShape(AuraRadius.Md))
                    .padding(AuraSpacing.Md),
                verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
            ) {
                if (decisions.isEmpty()) {
                    Text(
                        text = "No routine decisions recorded yet.",
                        style = MaterialTheme.typography.bodySmall,
                        color = colors.ink2,
                    )
                } else {
                    decisions.forEach { d ->
                        val title = humanizeReviewerToolName(d.toolName)
                        val meta = listOf(
                            formatReviewerVerdictPlain(d.verdict),
                            d.createdAt.take(10),
                        ).filter { it.isNotBlank() }.joinToString(" · ")
                        AuraListRow(title = title, meta = meta)
                    }
                }
            }
        }
    }
}

@Composable
private fun InboxRewindPreviewCard(
    preview: InboxRewindPreviewState,
    nowMs: Long,
    disconnected: Boolean,
    onConfirm: () -> Unit,
    onRefresh: () -> Unit,
    onCancel: () -> Unit,
    colors: AuraColors,
) {
    val timeLabel = remember(preview.capturedAt, nowMs) { formatInboxClockOrDate(preview.capturedAt, nowMs) }
    val cleanTitle = remember(preview.item.title) { sanitizePlainInboxText(preview.item.title, 120) }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Lg))
            .background(colors.bgAttention)
            .border(1.5.dp, colors.warn, RoundedCornerShape(AuraRadius.Lg))
            .padding(AuraSpacing.Xl),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
    ) {
        Text(
            text = "Go back to before \"$cleanTitle\"",
            style = MaterialTheme.typography.titleMedium.copy(fontWeight = FontWeight.SemiBold),
            color = colors.ink,
        )
        Text(
            text = InboxCopy.rewindWholeFolderWarning(timeLabel),
            style = MaterialTheme.typography.bodyMedium,
            color = colors.ink2,
        )

        if (preview.loading) {
            AuraSkeleton(rows = 2, label = "Checking files")
        } else {
            if (!preview.blockedConflictMessage.isNullOrBlank()) {
                InboxBannerRow(
                    message = preview.blockedConflictMessage,
                    actionLabel = InboxCopy.TRY_AGAIN,
                    onAction = onConfirm,
                    accentBg = colors.warnBg,
                    accentBorder = colors.warn.copy(alpha = 0.45f),
                    colors = colors,
                )
            }
            if (!preview.staleMessage.isNullOrBlank()) {
                InboxBannerRow(
                    message = preview.staleMessage,
                    actionLabel = InboxCopy.REFRESH_PREVIEW,
                    onAction = onRefresh,
                    accentBg = colors.warnBg,
                    accentBorder = colors.warn.copy(alpha = 0.45f),
                    colors = colors,
                )
            }
            if (!preview.error.isNullOrBlank()) {
                Text(text = preview.error, style = MaterialTheme.typography.bodySmall, color = colors.danger)
            }

            Column(verticalArrangement = Arrangement.spacedBy(AuraSpacing.Xs)) {
                preview.modified.forEach { file ->
                    Text(text = "• Restore earlier version: $file", style = MaterialTheme.typography.bodySmall, color = colors.ink)
                }
                preview.added.forEach { file ->
                    Text(text = "• Remove file created since then: $file", style = MaterialTheme.typography.bodySmall, color = colors.danger)
                }
                preview.deleted.forEach { file ->
                    Text(text = "• Restore deleted file: $file", style = MaterialTheme.typography.bodySmall, color = colors.ok)
                }
                if (preview.modified.isEmpty() && preview.added.isEmpty() && preview.deleted.isEmpty()) {
                    Text(
                        text = "No folder files will change.",
                        style = MaterialTheme.typography.bodySmall,
                        color = colors.ink2,
                    )
                }
            }

            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
            ) {
                AuraButton(
                    label = "Cancel",
                    style = AuraButtonStyle.Line,
                    size = AuraButtonSize.Card,
                    disabled = preview.confirming,
                    fullWidth = true,
                    onClick = onCancel,
                    modifier = Modifier.weight(1f),
                )
                AuraButton(
                    label = "Go back",
                    style = AuraButtonStyle.Solid,
                    size = AuraButtonSize.Card,
                    busy = preview.confirming,
                    busyLabel = "Going back…",
                    disabled = disconnected || !preview.staleMessage.isNullOrBlank(),
                    disabledReason = if (disconnected) "Offline" else null,
                    fullWidth = true,
                    onClick = onConfirm,
                    modifier = Modifier.weight(1f),
                )
            }
        }
    }
}

@Composable
private fun InboxRewindUndoBanner(
    undo: InboxRewindUndoState,
    disconnected: Boolean,
    onUndo: () -> Unit,
    colors: AuraColors,
) {
    val msg = buildString {
        append("Went back cleanly (${undo.restoredCount} restored, ${undo.deletedCount} removed).")
        if (!undo.error.isNullOrBlank()) {
            append(" ")
            append(undo.error)
        }
    }
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Md))
            .background(colors.surface)
            .border(1.dp, colors.ok.copy(alpha = 0.45f), RoundedCornerShape(AuraRadius.Md))
            .padding(horizontal = AuraSpacing.Md, vertical = AuraSpacing.Sm),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
    ) {
        Text(
            text = msg,
            style = MaterialTheme.typography.bodySmall,
            color = colors.ink,
            modifier = Modifier.weight(1f),
        )
        AuraButton(
            label = InboxCopy.UNDO,
            style = AuraButtonStyle.Line,
            size = AuraButtonSize.Row,
            busy = undo.busy,
            busyLabel = "Undoing…",
            disabled = disconnected,
            onClick = onUndo,
        )
    }
}

private fun resolveInboxItemPreviewArtifactId(
    item: InboxItem,
    state: AuraUiState,
): String {
    val tokenId = item.tokenId.ifBlank { item.id }
    val approval = state.approvals.firstOrNull { it.tokenId == tokenId } ?: return ""
    return extractDesktopApprovalPreviewArtifactId(approval)
}

private fun buildCardState(
    item: InboxItem,
    inbox: InboxUiState,
    state: AuraUiState,
    nowMs: Long,
    disconnected: Boolean,
    settled: Boolean,
    canDecide: Boolean,
): InboxItemCardState {
    val tokenId = item.tokenId.ifBlank { item.id }
    val previewArtId = resolveInboxItemPreviewArtifactId(item, state)
    val previewBytes = previewArtId.takeIf { it.isNotBlank() }?.let { state.attachmentPreviews[it] }
    return InboxItemCardState(
        item = item,
        nowEpochMs = nowMs,
        disconnected = disconnected,
        settled = settled,
        canDecide = canDecide,
        feedback = inbox.cardFeedback[item.stableKey] ?: InboxCardFeedbackState(),
        fullArgumentsText = inbox.fullArgumentsByTokenId[tokenId] ?: item.fullArguments,
        fullArgumentsLoading = tokenId in inbox.fullArgumentsLoadingTokenIds,
        fullArgumentsViewed = tokenId in inbox.fullArgumentsViewedTokenIds,
        fullArgumentsError = inbox.fullArgumentsErrorByTokenId[tokenId],
        previewImageBytes = previewBytes,
    )
}
