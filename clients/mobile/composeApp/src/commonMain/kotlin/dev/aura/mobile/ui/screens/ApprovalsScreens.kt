package dev.aura.mobile.ui.screens

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.IntrinsicSize
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.foundation.verticalScroll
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
import androidx.compose.ui.hapticfeedback.HapticFeedbackType
import androidx.compose.ui.platform.LocalHapticFeedback
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.aura.mobile.protocol.ApprovalCardView
import dev.aura.mobile.protocol.BroadcastInboxItem
import dev.aura.mobile.protocol.ClarificationView
import dev.aura.mobile.protocol.ReviewerAssessmentView
import dev.aura.mobile.protocol.sanitizeUntrustedDisplay
import dev.aura.mobile.ui.components.AuraActionButton
import dev.aura.mobile.ui.components.AuraButtonVariant
import dev.aura.mobile.ui.components.AuraIconAction
import dev.aura.mobile.ui.components.AuraPillChip
import dev.aura.mobile.ui.components.AuraTabItem
import dev.aura.mobile.ui.components.AuraTabStrip
import dev.aura.mobile.ui.components.AuraTopBar
import dev.aura.mobile.ui.components.IndeterminateProgressBar
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.ApprovalTargetMetadata
import dev.aura.mobile.ui.state.InboxTab
import dev.aura.mobile.ui.state.formatRiskClassLabel
import dev.aura.mobile.ui.state.formatToolDisplayName
import dev.aura.mobile.ui.state.parseApprovalTargetMetadata
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.LocalAuraColors
import dev.aura.mobile.ui.theme.LocalAuraMonoFont

@Composable
fun ApprovalsInboxScreen(
    approvals: List<ApprovalCardView>,
    clarifications: List<ClarificationView> = emptyList(),
    onBack: () -> Unit,
    onInspect: (String) -> Unit,
    onOpenClarificationSession: (String) -> Unit = {},
    showReviewerAction: Boolean = false,
    onOpenReviewerSafety: () -> Unit = {},
    activeTab: InboxTab = InboxTab.PENDING,
    broadcastItems: List<BroadcastInboxItem> = emptyList(),
    broadcastLoading: Boolean = false,
    onSelectTab: (InboxTab) -> Unit = {},
    onRefreshBroadcasts: () -> Unit = {},
    onContinueBroadcastInChat: (BroadcastInboxItem) -> Unit = {},
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    val pending = approvals.filter { it.state == "opening" || it.state == "pending" }
    val openClarifications = clarifications.filter { it.state == "pending" || it.state.isBlank() }
    val settled = approvals.filterNot { it.state == "opening" || it.state == "pending" }
    val unreadBroadcasts = broadcastItems.count { it.unread }

    Column(
        modifier = Modifier
            .fillMaxSize()
            .background(c.bg)
            .navigationBarsPadding(),
    ) {
        AuraTopBar(
            title = "Inbox",
            onNavigateBack = onBack,
            showBottomDivider = false,
            actions = {
                if (activeTab == InboxTab.UPDATES) {
                    AuraIconAction(
                        icon = AuraIcons.Retry,
                        contentDescription = "Refresh updates",
                        onClick = onRefreshBroadcasts,
                        tint = c.ink2,
                    )
                }
                if (showReviewerAction) {
                    AuraIconAction(
                        icon = AuraIcons.Shield,
                        contentDescription = "Reviewer & Safety",
                        onClick = onOpenReviewerSafety,
                        tint = c.ink2,
                    )
                }
            },
        )

        AuraTabStrip(
            tabs = listOf(
                AuraTabItem(
                    id = InboxTab.PENDING,
                    label = InboxTab.PENDING.label,
                    badgeCount = pending.size + openClarifications.size,
                ),
                AuraTabItem(id = InboxTab.UPDATES, label = InboxTab.UPDATES.label, badgeCount = unreadBroadcasts),
                AuraTabItem(id = InboxTab.HISTORY, label = InboxTab.HISTORY.label, badgeCount = settled.size),
            ),
            selected = activeTab,
            onSelect = onSelectTab,
        )

        HorizontalDivider(color = c.hairline)

        if (activeTab == InboxTab.UPDATES && broadcastLoading) {
            IndeterminateProgressBar(
                trackColor = c.surface2,
                fillColor = c.primaryBg,
                modifier = Modifier.fillMaxWidth().height(2.dp),
            )
        }

        when (activeTab) {
            InboxTab.PENDING -> {
                LazyColumn(
                    modifier = Modifier.fillMaxSize(),
                    contentPadding = PaddingValues(horizontal = 18.dp, vertical = 16.dp),
                    verticalArrangement = Arrangement.spacedBy(14.dp),
                ) {
                    if (pending.isEmpty() && openClarifications.isEmpty()) {
                        item {
                            Text(
                                "All caught up. No open approvals or questions right now.",
                                style = MaterialTheme.typography.bodyMedium,
                                color = c.ink3,
                            )
                        }
                    } else {
                        items(items = pending, key = { it.tokenId }) { card ->
                            InlineApprovalBlock(card = card, onClick = { onInspect(card.tokenId) })
                        }
                        items(items = openClarifications, key = { "clar:${it.tokenId}" }) { item ->
                            val question = item.questions.getOrNull(item.currentIndex) ?: item.questions.firstOrNull()
                            Column(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .clip(RoundedCornerShape(AuraRadius.Lg))
                                    .background(c.surface)
                                    .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Lg))
                                    .clickable(role = Role.Button) { onOpenClarificationSession(item.sessionId) }
                                    .padding(14.dp),
                                verticalArrangement = Arrangement.spacedBy(6.dp),
                            ) {
                                Text(
                                    text = "Clarification Needed",
                                    style = MaterialTheme.typography.labelSmall,
                                    color = c.primaryBg,
                                )
                                Text(
                                    text = question?.prompt.orEmpty().ifBlank { "Aura needs your input to continue." },
                                    style = MaterialTheme.typography.bodyMedium,
                                    color = c.ink,
                                )
                                Text(
                                    text = "Tap to answer in chat",
                                    style = MaterialTheme.typography.labelSmall,
                                    color = c.ink3,
                                )
                            }
                        }
                    }
                }
            }

            InboxTab.HISTORY -> {
                LazyColumn(
                    modifier = Modifier.fillMaxSize(),
                    contentPadding = PaddingValues(horizontal = 18.dp, vertical = 16.dp),
                    verticalArrangement = Arrangement.spacedBy(14.dp),
                ) {
                    if (settled.isEmpty()) {
                        item {
                            Text(
                                "No settled approvals yet.",
                                style = MaterialTheme.typography.bodyMedium,
                                color = c.ink3,
                            )
                        }
                    } else {
                        items(items = settled, key = { "settled:${it.tokenId}" }) { card ->
                            Column(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .clickable(role = Role.Button) { onInspect(card.tokenId) },
                            ) {
                                Row(
                                    modifier = Modifier
                                        .fillMaxWidth()
                                        .heightIn(min = 52.dp)
                                        .padding(vertical = 10.dp),
                                    horizontalArrangement = Arrangement.SpaceBetween,
                                    verticalAlignment = Alignment.CenterVertically,
                                ) {
                                    Column(modifier = Modifier.weight(1f)) {
                                        Text(
                                            text = card.ask?.title?.ifBlank { null }
                                                ?: formatToolDisplayName(card.toolName.ifBlank { card.kind }),
                                            style = MaterialTheme.typography.bodyMedium,
                                            color = c.ink,
                                        )
                                        Text(
                                            text = "${card.decision ?: card.state} · ${card.resolvedSurface ?: "host"}",
                                            style = MaterialTheme.typography.labelSmall,
                                            color = c.ink3,
                                        )
                                    }
                                    Text(
                                        text = (card.decision ?: card.state).replaceFirstChar { it.uppercase() },
                                        style = MaterialTheme.typography.labelMedium,
                                        color = if (card.decision == "rejected") c.danger else c.ok,
                                    )
                                }
                                HorizontalDivider(color = c.hairline)
                            }
                        }
                    }
                }
            }

            InboxTab.UPDATES -> {
                if (broadcastItems.isEmpty() && !broadcastLoading) {
                    Box(
                        modifier = Modifier.fillMaxSize().padding(32.dp),
                        contentAlignment = Alignment.Center,
                    ) {
                        Column(
                            horizontalAlignment = Alignment.CenterHorizontally,
                            verticalArrangement = Arrangement.spacedBy(6.dp),
                        ) {
                            Text("No updates yet", style = MaterialTheme.typography.titleSmall, color = c.ink)
                            Text(
                                text = "Scheduled briefs and proactive Aura broadcasts sent to the app channel will appear here.",
                                style = MaterialTheme.typography.bodySmall,
                                color = c.ink3,
                                textAlign = TextAlign.Center,
                            )
                        }
                    }
                } else {
                    LazyColumn(
                        modifier = Modifier.fillMaxSize(),
                        contentPadding = PaddingValues(horizontal = 18.dp, vertical = 16.dp),
                        verticalArrangement = Arrangement.spacedBy(12.dp),
                    ) {
                        items(items = broadcastItems, key = { "bcst:${it.id}" }) { item ->
                            var expanded by remember(item.id) { mutableStateOf(false) }
                            val producerLabel = when {
                                item.producer.equals("cron", ignoreCase = true) -> "Schedule"
                                item.producer.startsWith("agent-notice", ignoreCase = true) -> "Agent Notice"
                                item.producer.isNotBlank() -> item.producer.replaceFirstChar { it.uppercase() }
                                else -> "Update"
                            }
                            val priorityColor = when (item.priority.lowercase()) {
                                "urgent" -> c.danger
                                "warning" -> c.warn
                                else -> c.ok
                            }
                            Column(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .clip(RoundedCornerShape(AuraRadius.Lg))
                                    .background(c.surface)
                                    .border(
                                        1.dp,
                                        if (item.tainted) c.warn.copy(alpha = 0.5f) else c.hairline,
                                        RoundedCornerShape(AuraRadius.Lg),
                                    )
                                    .clickable(role = Role.Button) { expanded = !expanded }
                                    .padding(14.dp),
                                verticalArrangement = Arrangement.spacedBy(8.dp),
                            ) {
                                Row(
                                    modifier = Modifier.fillMaxWidth(),
                                    horizontalArrangement = Arrangement.SpaceBetween,
                                    verticalAlignment = Alignment.CenterVertically,
                                ) {
                                    Row(
                                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                                        verticalAlignment = Alignment.CenterVertically,
                                    ) {
                                        Text(
                                            text = producerLabel,
                                            style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold),
                                            color = c.ink,
                                        )
                                        Text(
                                            text = item.priority.uppercase(),
                                            style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono),
                                            color = priorityColor,
                                        )
                                    }
                                    Text(
                                        text = item.createdAt.ifBlank { item.age },
                                        style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono),
                                        color = c.ink3,
                                    )
                                }
                                if (item.tainted) {
                                    Row(
                                        modifier = Modifier
                                            .fillMaxWidth()
                                            .clip(RoundedCornerShape(AuraRadius.Sm))
                                            .background(c.warnBg)
                                            .padding(horizontal = 10.dp, vertical = 6.dp),
                                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                                        verticalAlignment = Alignment.CenterVertically,
                                    ) {
                                        Icon(
                                            AuraIcons.AlertTriangle,
                                            contentDescription = null,
                                            tint = c.warn,
                                            modifier = Modifier.size(13.dp),
                                        )
                                        Text(
                                            text = "Includes external untrusted content",
                                            style = MaterialTheme.typography.labelSmall,
                                            color = c.ink2,
                                        )
                                    }
                                }
                                if (item.text.isNotBlank()) {
                                    Text(
                                        text = sanitizeUntrustedDisplay(item.text),
                                        style = MaterialTheme.typography.bodyMedium,
                                        color = c.ink,
                                        maxLines = if (expanded) Int.MAX_VALUE else 4,
                                        overflow = TextOverflow.Ellipsis,
                                    )
                                }
                                Row(
                                    modifier = Modifier.fillMaxWidth(),
                                    horizontalArrangement = Arrangement.SpaceBetween,
                                    verticalAlignment = Alignment.CenterVertically,
                                ) {
                                    Text(
                                        text = if (expanded) "Tap to collapse" else "Tap to inspect full update",
                                        style = MaterialTheme.typography.labelSmall,
                                        color = c.ink3,
                                    )
                                    AuraActionButton(
                                        label = "Continue in Chat",
                                        variant = AuraButtonVariant.Primary,
                                        dense = true,
                                        onClick = { onContinueBroadcastInChat(item) },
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
fun ApprovalDetailSheet(
    card: ApprovalCardView,
    busy: Boolean,
    onDismiss: () -> Unit,
    onApprove: (String) -> Unit,
    onReject: () -> Unit,
    onCopyText: (String) -> Unit = {},
    loadError: String? = null,
    onRetryLoad: () -> Unit = {},
) {
    val c = LocalAuraColors.current
    val haptics = LocalHapticFeedback.current
    val isPending = card.state == "opening" || card.state == "pending"
    val requiresFullView = card.fullViewRequired || card.ask?.detailTruncated == true
    val fullViewLoading = requiresFullView && card.fullArguments.isNullOrBlank()
    var viewedFullArgs by remember(card.tokenId) { mutableStateOf(false) }
    val fullViewBlocked = requiresFullView && (card.fullArguments.isNullOrBlank() || !viewedFullArgs)
    var showSecurityDetails by remember(card.tokenId) { mutableStateOf(false) }

    Column(modifier = Modifier.fillMaxWidth()) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(start = 20.dp, end = 8.dp, top = 4.dp, bottom = 6.dp),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Column(modifier = Modifier.weight(1f)) {
                Text(
                    text = card.ask?.title?.ifBlank { null }
                        ?: formatToolDisplayName(card.toolName.ifBlank { "Approval Required" }),
                    style = MaterialTheme.typography.titleMedium,
                    color = c.ink,
                )
                Text(
                    text = card.ask?.from?.ifBlank { null } ?: formatRiskClassLabel(card.riskClass),
                    style = MaterialTheme.typography.labelMedium,
                    color = if (card.riskClass == "destructive" || card.riskClass == "trust_grant") c.danger else c.ink3,
                )
            }
            IconButton(onClick = onDismiss, modifier = Modifier.size(48.dp)) {
                Icon(AuraIcons.Close, contentDescription = "Close", tint = c.ink2, modifier = Modifier.size(19.dp))
            }
        }

        HorizontalDivider(color = c.hairline)

        Column(
            modifier = Modifier
                .fillMaxWidth()
                .weight(1f, fill = false)
                .verticalScroll(rememberScrollState())
                .padding(horizontal = 20.dp, vertical = 16.dp),
            verticalArrangement = Arrangement.spacedBy(16.dp),
        ) {
            if (card.ask?.outside == true || !card.taintSource.isNullOrBlank()) {
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .height(IntrinsicSize.Min)
                        .clip(RoundedCornerShape(topEnd = AuraRadius.Sm, bottomEnd = AuraRadius.Sm))
                        .background(c.warnBg),
                ) {
                    Box(modifier = Modifier.width(3.dp).fillMaxHeight().background(c.warn))
                    Column(modifier = Modifier.padding(horizontal = 12.dp, vertical = 10.dp)) {
                        Text(
                            text = "This includes text from outside. Read it carefully.",
                            style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                            color = c.warn,
                        )
                        if (!card.taintSource.isNullOrBlank()) {
                            Text(
                                text = "Source: ${card.taintSource}",
                                style = MaterialTheme.typography.bodySmall,
                                color = c.ink,
                            )
                        }
                    }
                }
            }

            card.reviewerAssessment?.let { assessment ->
                ReviewerAdvisoryBlock(assessment = assessment, compact = false)
            }

            val targetMetadata = remember(card) { parseApprovalTargetMetadata(card) }
            if (targetMetadata.hasAny) {
                ApprovalTargetMetadataBlock(metadata = targetMetadata, compact = false)
            }

            ApprovalAskDetailsBlock(
                card = card,
                fullViewLoading = fullViewLoading,
                loadError = loadError,
                onRetryLoad = onRetryLoad,
                onViewedFullArgs = { viewedFullArgs = true },
                onCopyText = { text ->
                    haptics.performHapticFeedback(HapticFeedbackType.TextHandleMove)
                    onCopyText(text)
                },
            )

            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(AuraRadius.Md))
                    .background(c.surface)
                    .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Md)),
            ) {
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .heightIn(min = 48.dp)
                        .clickable(role = Role.Button) { showSecurityDetails = !showSecurityDetails }
                        .padding(horizontal = 14.dp, vertical = 12.dp),
                    horizontalArrangement = Arrangement.SpaceBetween,
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Text("Security details", style = MaterialTheme.typography.bodyMedium, color = c.ink2)
                    Icon(
                        imageVector = if (showSecurityDetails) AuraIcons.ChevronUp else AuraIcons.ChevronDown,
                        contentDescription = if (showSecurityDetails) "Collapse security details" else "Expand security details",
                        tint = c.ink3,
                        modifier = Modifier.size(16.dp),
                    )
                }
                if (showSecurityDetails) {
                    HorizontalDivider(color = c.hairline)
                    Column(modifier = Modifier.padding(horizontal = 14.dp)) {
                        MetaRow("Tool", "${card.toolName}@${card.toolVersion.ifBlank { "v1" }}")
                        MetaRow("Session", card.sessionId.ifBlank { "host" })
                        MetaRow(
                            "Verification hash",
                            if (card.argumentsDigest.length >= 16) {
                                "sha256:${card.argumentsDigest.take(8)}…${card.argumentsDigest.takeLast(6)}"
                            } else {
                                card.argumentsDigest
                            },
                        )
                        if (!card.resolvedSurface.isNullOrBlank()) {
                            MetaRow("Settled on", card.resolvedSurface)
                        }
                    }
                }
            }
        }

        if (isPending) {
            HorizontalDivider(color = c.hairline)
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(horizontal = 20.dp, vertical = 14.dp),
                verticalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                AuraActionButton(
                    label = when {
                        busy -> "Verifying…"
                        fullViewLoading -> if (loadError != null) "Retry loading details" else "Loading full details…"
                        fullViewBlocked -> "Show everything first"
                        card.unlockRequired -> "Approve with Biometrics"
                        else -> "Approve"
                    },
                    variant = AuraButtonVariant.Primary,
                    fullWidth = true,
                    enabled = !busy && !fullViewBlocked,
                    onClick = {
                        haptics.performHapticFeedback(HapticFeedbackType.TextHandleMove)
                        onApprove("approve")
                    },
                )

                if (card.standingAllowed && card.scopedGrantLabel.isNullOrBlank()) {
                    AuraActionButton(
                        label = "Allow without asking",
                        variant = AuraButtonVariant.Secondary,
                        fullWidth = true,
                        enabled = !busy && !fullViewBlocked,
                        onClick = {
                            haptics.performHapticFeedback(HapticFeedbackType.TextHandleMove)
                            onApprove("allow_standing")
                        },
                    )
                }

                AuraActionButton(
                    label = "Reject",
                    variant = AuraButtonVariant.Destructive,
                    fullWidth = true,
                    enabled = !busy,
                    onClick = {
                        haptics.performHapticFeedback(HapticFeedbackType.LongPress)
                        onReject()
                    },
                )

                Text(
                    text = if (card.unlockRequired) {
                        "Protected by device biometrics · syncs across your devices"
                    } else {
                        "Verified before execution · syncs across your devices"
                    },
                    style = MaterialTheme.typography.labelSmall,
                    color = c.ink3,
                    textAlign = TextAlign.Center,
                    modifier = Modifier.fillMaxWidth(),
                )
            }
        }
    }
}

@Composable
private fun ApprovalAskDetailsBlock(
    card: ApprovalCardView,
    fullViewLoading: Boolean,
    loadError: String?,
    onRetryLoad: () -> Unit,
    onViewedFullArgs: () -> Unit,
    onCopyText: (String) -> Unit,
) {
    val c = LocalAuraColors.current
    val monoFont = LocalAuraMonoFont.current
    val ask = card.ask
    val bodyText = ask?.detail?.ifBlank { null }
        ?: card.fullArguments?.ifBlank { null }
        ?: card.cardText
    var showFullArgs by remember(card.tokenId) { mutableStateOf(false) }

    Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Text("Action details", style = MaterialTheme.typography.labelSmall, color = c.ink3)
            AuraPillChip(
                label = "Copy",
                compact = true,
                leadingIcon = AuraIcons.Copy,
                contentDescription = "Copy details",
                onClick = { onCopyText(card.fullArguments?.ifBlank { null } ?: bodyText) },
            )
        }
        Box(
            modifier = Modifier
                .fillMaxWidth()
                .clip(RoundedCornerShape(AuraRadius.Md))
                .background(c.surface)
                .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Md))
                .padding(12.dp),
        ) {
            SelectionContainer {
                Text(
                    text = bodyText,
                    fontFamily = monoFont,
                    fontSize = 12.sp,
                    lineHeight = 18.sp,
                    color = c.ink,
                )
            }
        }
        if (ask != null && ask.more.isNotBlank()) {
            Text(
                text = ask.more,
                style = MaterialTheme.typography.bodySmall,
                color = c.ink2,
            )
        }
        if (ask != null && !ask.outside && ask.says.isNotBlank()) {
            Box(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(AuraRadius.Sm))
                    .background(c.surface2)
                    .padding(horizontal = 12.dp, vertical = 8.dp),
            ) {
                Text(
                    text = "Aura says: '${ask.says}'",
                    style = MaterialTheme.typography.bodySmall,
                    color = c.ink,
                )
            }
        }
        if (card.standingAllowed && ask != null && ask.every.isNotBlank()) {
            Text(
                text = ask.every,
                style = MaterialTheme.typography.bodySmall,
                color = c.ink2,
            )
        }
        if (fullViewLoading) {
            if (!loadError.isNullOrBlank()) {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.SpaceBetween,
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Text(
                        text = loadError,
                        style = MaterialTheme.typography.labelSmall,
                        color = c.danger,
                        modifier = Modifier.weight(1f),
                    )
                    AuraPillChip(
                        label = "Retry",
                        compact = true,
                        onClick = onRetryLoad,
                    )
                }
            } else {
                Text(
                    text = "Loading full arguments before approval is enabled…",
                    style = MaterialTheme.typography.labelSmall,
                    color = c.warn,
                )
            }
        } else if (!card.fullArguments.isNullOrBlank() && ask != null) {
            AuraPillChip(
                label = if (showFullArgs) "Hide full arguments" else "Show everything",
                compact = true,
                onClick = {
                    val next = !showFullArgs
                    showFullArgs = next
                    if (next) {
                        onViewedFullArgs()
                    }
                },
            )
            if (showFullArgs) {
                Box(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(AuraRadius.Md))
                        .background(c.surface2)
                        .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Md))
                        .padding(12.dp),
                ) {
                    SelectionContainer {
                        Text(
                            text = card.fullArguments,
                            fontFamily = monoFont,
                            fontSize = 12.sp,
                            lineHeight = 18.sp,
                            color = c.ink,
                        )
                    }
                }
            }
        }
    }
}

@Composable
private fun MetaRow(label: String, value: String) {
    val c = LocalAuraColors.current
    val monoFont = LocalAuraMonoFont.current
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .padding(vertical = 9.dp),
        horizontalArrangement = Arrangement.SpaceBetween,
    ) {
        Text(label, style = MaterialTheme.typography.bodyMedium, color = c.ink3)
        Text(value, fontFamily = monoFont, fontSize = 12.sp, color = c.ink)
    }
    HorizontalDivider(color = c.hairline)
}

@Composable
fun ReviewerAdvisoryBlock(
    assessment: ReviewerAssessmentView,
    compact: Boolean,
    modifier: Modifier = Modifier,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    val normalized = assessment.signal.trim().lowercase()
    val (label, fg, bg) = when (normalized) {
        "routine" -> Triple("Routine", c.ok, c.surface2)
        "caution" -> Triple("Caution", c.warn, c.warnBg)
        "high_risk" -> Triple("High Risk", c.danger, c.dangerBg)
        else -> Triple(normalized.ifBlank { "Advisory" }.replaceFirstChar { it.uppercase() }, c.ink2, c.surface2)
    }
    val safeSummary = sanitizeUntrustedDisplay(assessment.summary, 280)
    Column(
        modifier = modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Md))
            .background(bg)
            .border(1.dp, fg.copy(alpha = 0.35f), RoundedCornerShape(AuraRadius.Md))
            .padding(horizontal = 12.dp, vertical = if (compact) 8.dp else 10.dp),
        verticalArrangement = Arrangement.spacedBy(4.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Row(
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                Icon(AuraIcons.Shield, contentDescription = null, tint = fg, modifier = Modifier.size(14.dp))
                Text(
                    text = "Reviewer Advisory",
                    style = MaterialTheme.typography.labelSmall.copy(fontWeight = FontWeight.SemiBold),
                    color = c.ink2,
                )
            }
            Text(
                text = label,
                style = MaterialTheme.typography.labelSmall.copy(fontWeight = FontWeight.SemiBold),
                color = fg,
            )
        }
        if (safeSummary.isNotBlank()) {
            Text(
                text = safeSummary,
                style = MaterialTheme.typography.bodySmall,
                color = c.ink,
                maxLines = if (compact) 2 else 6,
            )
        }
        if (assessment.matchedRuleIds.isNotEmpty()) {
            Text(
                text = "Rules: ${assessment.matchedRuleIds.joinToString(", ") { sanitizeUntrustedDisplay(it, 64) }}",
                fontFamily = mono,
                fontSize = 11.sp,
                color = c.ink3,
            )
        }
    }
}

@Composable
fun ApprovalTargetMetadataBlock(
    metadata: ApprovalTargetMetadata,
    compact: Boolean,
    modifier: Modifier = Modifier,
) {
    if (!metadata.hasAny) return
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    val containmentLabel = metadata.containmentLabel
    val containmentFg = if (metadata.isLinuxLandlock) c.ok else c.warn

    Column(
        modifier = modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Md))
            .background(c.surface2.copy(alpha = 0.7f))
            .border(1.dp, c.hairlineStrong, RoundedCornerShape(AuraRadius.Md))
            .padding(horizontal = 12.dp, vertical = if (compact) 8.dp else 10.dp),
        verticalArrangement = Arrangement.spacedBy(if (compact) 4.dp else 6.dp),
    ) {
        if (!metadata.targetNode.isNullOrBlank()) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Text("Target Node", style = MaterialTheme.typography.labelSmall, color = c.ink3)
                Text(
                    text = sanitizeUntrustedDisplay(metadata.targetNode, 96),
                    style = MaterialTheme.typography.labelMedium.copy(fontFamily = mono, fontWeight = FontWeight.SemiBold),
                    color = c.ink,
                )
            }
        }
        if (!metadata.workspace.isNullOrBlank()) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Text("Workspace", style = MaterialTheme.typography.labelSmall, color = c.ink3)
                Text(
                    text = sanitizeUntrustedDisplay(metadata.workspace, 96),
                    style = MaterialTheme.typography.labelMedium.copy(fontFamily = mono),
                    color = c.ink,
                )
            }
        }
        if (!containmentLabel.isNullOrBlank()) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Text("Containment", style = MaterialTheme.typography.labelSmall, color = c.ink3)
                Text(
                    text = containmentLabel,
                    style = MaterialTheme.typography.labelSmall.copy(fontWeight = FontWeight.SemiBold),
                    color = containmentFg,
                )
            }
        }
        if (!metadata.pairingRole.isNullOrBlank()) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Text("Device Role", style = MaterialTheme.typography.labelSmall, color = c.ink3)
                Text(
                    text = sanitizeUntrustedDisplay(metadata.pairingRole, 64),
                    style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                    color = c.ink,
                )
            }
        }
        if (!metadata.meshNodeId.isNullOrBlank()) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Text("Mesh Node", style = MaterialTheme.typography.labelSmall, color = c.ink3)
                Text(
                    text = "${sanitizeUntrustedDisplay(metadata.meshNodeId, 64)} · standby",
                    style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono),
                    color = c.ink2,
                )
            }
        }
        if (!metadata.meshFingerprint.isNullOrBlank()) {
            Column(verticalArrangement = Arrangement.spacedBy(2.dp)) {
                Text("Mesh Fingerprint", style = MaterialTheme.typography.labelSmall, color = c.ink3)
                Text(
                    text = sanitizeUntrustedDisplay(metadata.meshFingerprint, 128),
                    style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono, fontSize = 11.sp),
                    color = c.ink,
                )
            }
        }
        if (!compact && (!metadata.meshNodeId.isNullOrBlank() || !metadata.meshFingerprint.isNullOrBlank())) {
            Text(
                text = "Single-leader fencing keeps cron jobs and channel bots active only on Primary Station.",
                style = MaterialTheme.typography.labelSmall,
                color = c.ink3,
            )
        }
    }
}
