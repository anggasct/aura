package dev.aura.mobile.ui.components

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.focusable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.IntrinsicSize
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.material3.Checkbox
import androidx.compose.material3.CheckboxDefaults
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.aura.mobile.protocol.ClarificationAnswerEntry
import dev.aura.mobile.protocol.InboxItem
import dev.aura.mobile.protocol.InboxQuestionStep
import dev.aura.mobile.protocol.InboxTechnicalDetails
import dev.aura.mobile.protocol.SendMessageAboutPayload
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.InboxAskAboutDraft
import dev.aura.mobile.ui.state.InboxCardFeedbackState
import dev.aura.mobile.ui.state.InboxCopy
import dev.aura.mobile.ui.state.InboxVisibleCopy
import dev.aura.mobile.ui.state.buildInboxVisibleCopy
import dev.aura.mobile.ui.state.escapeFullViewArgumentsText
import dev.aura.mobile.ui.state.escapeVisibleInboxDisplayText
import dev.aura.mobile.ui.state.formatInboxDetailText
import dev.aura.mobile.ui.state.formatPurchaseButtonLabel
import dev.aura.mobile.ui.state.sanitizePlainInboxText
import dev.aura.mobile.ui.theme.AuraColors
import dev.aura.mobile.ui.theme.AuraIconSize
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.AuraSpacing
import dev.aura.mobile.ui.theme.AuraTokens
import dev.aura.mobile.ui.theme.LocalAuraColors
import dev.aura.mobile.ui.theme.LocalAuraMonoFont

@Immutable
data class InboxItemCardState(
    val item: InboxItem,
    val nowEpochMs: Long = 0L,
    val disconnected: Boolean = false,
    val settled: Boolean = false,
    val canDecide: Boolean = true,
    val feedback: InboxCardFeedbackState = InboxCardFeedbackState(),
    val fullArgumentsText: String? = null,
    val fullArgumentsLoading: Boolean = false,
    val fullArgumentsViewed: Boolean = false,
    val fullArgumentsError: String? = null,
    val previewImageBytes: ByteArray? = null,
) {
    override fun equals(other: Any?): Boolean {
        if (this === other) return true
        if (other !is InboxItemCardState) return false
        return item == other.item &&
            nowEpochMs == other.nowEpochMs &&
            disconnected == other.disconnected &&
            settled == other.settled &&
            canDecide == other.canDecide &&
            feedback == other.feedback &&
            fullArgumentsText == other.fullArgumentsText &&
            fullArgumentsLoading == other.fullArgumentsLoading &&
            fullArgumentsViewed == other.fullArgumentsViewed &&
            fullArgumentsError == other.fullArgumentsError &&
            (previewImageBytes?.contentEquals(other.previewImageBytes) ?: (other.previewImageBytes == null))
    }

    override fun hashCode(): Int {
        var result = item.hashCode()
        result = 31 * result + nowEpochMs.hashCode()
        result = 31 * result + disconnected.hashCode()
        result = 31 * result + settled.hashCode()
        result = 31 * result + canDecide.hashCode()
        result = 31 * result + feedback.hashCode()
        result = 31 * result + (fullArgumentsText?.hashCode() ?: 0)
        result = 31 * result + fullArgumentsLoading.hashCode()
        result = 31 * result + fullArgumentsViewed.hashCode()
        result = 31 * result + (fullArgumentsError?.hashCode() ?: 0)
        result = 31 * result + (previewImageBytes?.contentHashCode() ?: 0)
        return result
    }
}

@Immutable
data class InboxItemCardCallbacks(
    val onResolveApproval: (item: InboxItem, action: String) -> Unit = { _, _ -> },
    val onLoadFullArguments: (item: InboxItem) -> Unit = {},
    val onApproveGuestPairing: (item: InboxItem, code: String) -> Unit = { _, _ -> },
    val onDenyGuestPairing: (item: InboxItem) -> Unit = {},
    val onAnswerQuestion: (item: InboxItem, answers: List<ClarificationAnswerEntry>?, freeText: String?) -> Unit = { _, _, _ -> },
    val onReplyVisitor: (item: InboxItem, text: String) -> Unit = { _, _ -> },
    val onReleaseVisitor: (item: InboxItem) -> Unit = {},
    val onAllowMoreTeamLimit: (item: InboxItem, amountUsd: Double) -> Unit = { _, _ -> },
    val onFinishTeamLimit: (item: InboxItem) -> Unit = {},
    val onApproveWorkflow: (item: InboxItem) -> Unit = {},
    val onRejectWorkflow: (item: InboxItem) -> Unit = {},
    val onOpenWorkflow: (item: InboxItem) -> Unit = {},
    val onApproveGoal: (item: InboxItem, budgetUsd: Double?) -> Unit = { _, _ -> },
    val onRejectGoal: (item: InboxItem) -> Unit = {},
    val onApproveImprovement: (item: InboxItem) -> Unit = {},
    val onRejectImprovement: (item: InboxItem) -> Unit = {},
    val onMarkUnsure: (item: InboxItem, succeeded: Boolean) -> Unit = { _, _ -> },
    val onPauseAutomation: (item: InboxItem) -> Unit = {},
    val onOpenSession: (sessionId: String) -> Unit = {},
    val onAskAbout: (draft: InboxAskAboutDraft) -> Unit = {},
    val onStartRewind: (item: InboxItem) -> Unit = {},
    val onCopyText: (String) -> Unit = {},
)

fun inboxKindIcon(kind: String): ImageVector = when (kind.lowercase()) {
    "permission", "device", "guest_pairing", "purchase" -> AuraIcons.Shield
    "question" -> AuraIcons.RenamePencil
    "visitor" -> AuraIcons.MessageSquare
    "team_limit" -> AuraIcons.Users
    "workflow" -> AuraIcons.GitBranch
    "goal" -> AuraIcons.Check
    "improvement" -> AuraIcons.Book
    "unsure" -> AuraIcons.AlertTriangle
    "automation" -> AuraIcons.WifiOff
    else -> AuraIcons.Shield
}

@Composable
fun InboxItemCard(
    cardState: InboxItemCardState,
    callbacks: InboxItemCardCallbacks,
    modifier: Modifier = Modifier,
    headingFocusRequester: FocusRequester? = null,
) {
    val c = LocalAuraColors.current
    val item = cardState.item
    val fb = cardState.feedback
    val copy = remember(item, cardState.nowEpochMs) { buildInboxVisibleCopy(item, cardState.nowEpochMs) }
    val isExpired = fb.timedOut || item.status.equals("expired", ignoreCase = true)
    val isDecidedElsewhere = !fb.decidedElsewhereText.isNullOrBlank()
    val isProblem = item.group.equals("problem", ignoreCase = true)
    val shape = RoundedCornerShape(AuraRadius.Lg)
    val borderColor = when {
        isProblem -> c.danger.copy(alpha = 0.55f)
        !cardState.settled && !isDecidedElsewhere && !isExpired -> c.warn
        else -> c.hairline
    }
    val containerColor = when {
        !cardState.settled && !isDecidedElsewhere && !isExpired && !isProblem -> c.bgAttention
        else -> c.surface
    }

    var showTechnical by remember(item.stableKey) { mutableStateOf(false) }

    Column(
        modifier = modifier
            .fillMaxWidth()
            .clip(shape)
            .background(containerColor)
            .border(if (borderColor == c.warn) 1.5.dp else 1.dp, borderColor, shape)
            .padding(AuraSpacing.Xl),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
    ) {
        InboxCardHeader(
            item = item,
            copy = copy,
            isProblem = isProblem,
            colors = c,
            headingFocusRequester = headingFocusRequester,
        )

        InboxCardStatusBanners(
            cardState = cardState,
            copy = copy,
            isExpired = isExpired,
            isDecidedElsewhere = isDecidedElsewhere,
            callbacks = callbacks,
            colors = c,
        )

        if (!isDecidedElsewhere && !isExpired) {
            InboxCardDetailContent(
                cardState = cardState,
                copy = copy,
                callbacks = callbacks,
                colors = c,
            )

            InboxCardFooterLinks(
                item = item,
                copy = copy,
                showTechnical = showTechnical,
                onToggleTechnical = { showTechnical = !showTechnical },
                onOpenSession = callbacks.onOpenSession,
                colors = c,
            )

            if (showTechnical && item.technical != null) {
                InboxTechnicalDetailsPanel(
                    technical = item.technical,
                    reviewerRuleIds = item.reviewer?.matchedRuleIds.orEmpty(),
                    colors = c,
                )
            }

            InboxCardActionSection(
                cardState = cardState,
                copy = copy,
                callbacks = callbacks,
                colors = c,
            )
        }
    }
}

@Composable
private fun InboxCardHeader(
    item: InboxItem,
    copy: InboxVisibleCopy,
    isProblem: Boolean,
    colors: AuraColors,
    headingFocusRequester: FocusRequester? = null,
) {
    val iconTint = when {
        isProblem -> colors.danger
        item.kind == "improvement" -> colors.ink2
        else -> colors.warn
    }
    Row(
        modifier = Modifier.fillMaxWidth(),
        horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
        verticalAlignment = Alignment.Top,
    ) {
        Icon(
            imageVector = inboxKindIcon(item.kind),
            contentDescription = null,
            tint = iconTint,
            modifier = Modifier
                .padding(top = 2.dp)
                .size(AuraIconSize.Lg),
        )
        Column(
            modifier = Modifier.weight(1f),
            verticalArrangement = Arrangement.spacedBy(2.dp),
        ) {
            val headingMod = if (headingFocusRequester != null) {
                Modifier
                    .focusRequester(headingFocusRequester)
                    .focusable()
                    .semantics { heading() }
            } else {
                Modifier.semantics { heading() }
            }
            Text(
                text = copy.title,
                style = MaterialTheme.typography.titleMedium.copy(fontWeight = FontWeight.SemiBold),
                color = colors.ink,
                modifier = headingMod,
            )
            if (copy.provenanceLine.isNotBlank()) {
                Text(
                    text = copy.provenanceLine,
                    style = MaterialTheme.typography.bodySmall,
                    color = colors.ink2,
                )
            }
        }
    }
}

@Composable
private fun InboxCardStatusBanners(
    cardState: InboxItemCardState,
    copy: InboxVisibleCopy,
    isExpired: Boolean,
    isDecidedElsewhere: Boolean,
    callbacks: InboxItemCardCallbacks,
    colors: AuraColors,
) {
    val fb = cardState.feedback
    val item = cardState.item

    if (isDecidedElsewhere) {
        InboxStatusBanner(
            title = fb.decidedElsewhereText.orEmpty(),
            body = "Just now. This card goes to Done by itself.",
            accent = colors.ok,
            bg = colors.surface2,
            colors = colors,
        )
        return
    }

    if (isExpired && !cardState.settled) {
        Column(verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm)) {
            InboxStatusBanner(
                title = InboxCopy.TOO_LATE_TITLE,
                body = InboxCopy.TOO_LATE_BODY,
                accent = colors.ink3,
                bg = colors.surface2,
                colors = colors,
            )
            if (copy.showOpenChat) {
                AuraButton(
                    label = InboxCopy.OPEN_THE_CHAT,
                    style = AuraButtonStyle.Line,
                    size = AuraButtonSize.Row,
                    onClick = { callbacks.onOpenSession(item.sessionId) },
                )
            }
        }
        return
    }

    if (copy.outsideWarning != null) {
        InboxOutsideWarningStrip(text = copy.outsideWarning, colors = colors)
    }

    if (fb.cancelledNotice) {
        InboxStatusBanner(
            title = InboxCopy.CONFIRMATION_CANCELLED,
            body = null,
            accent = colors.ink2,
            bg = colors.surface2,
            colors = colors,
        )
    }

    if (!fb.failedMessage.isNullOrBlank()) {
        InboxStatusBanner(
            title = fb.failedMessage,
            body = null,
            accent = colors.danger,
            bg = colors.dangerBg,
            colors = colors,
        )
    }

    if (fb.unsureMarkedNotSent) {
        Column(verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm)) {
            InboxStatusBanner(
                title = "Marked as not sent. Aura will not send it again by itself.",
                body = null,
                accent = colors.ink2,
                bg = colors.surface2,
                colors = colors,
            )
            if (copy.showOpenChat) {
                AuraButton(
                    label = InboxCopy.OPEN_THE_CHAT,
                    style = AuraButtonStyle.Line,
                    size = AuraButtonSize.Row,
                    onClick = { callbacks.onOpenSession(item.sessionId) },
                )
            }
        }
    }
}

@Composable
private fun InboxOutsideWarningStrip(
    text: String,
    colors: AuraColors,
) {
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .height(IntrinsicSize.Min)
            .clip(RoundedCornerShape(AuraRadius.Sm))
            .background(colors.warnBg),
    ) {
        Box(
            modifier = Modifier
                .width(3.dp)
                .fillMaxHeight()
                .background(colors.warn),
        )
        Text(
            text = text,
            style = MaterialTheme.typography.bodySmall.copy(fontWeight = FontWeight.Medium),
            color = colors.warn,
            modifier = Modifier.padding(horizontal = AuraSpacing.Md, vertical = AuraSpacing.Sm),
        )
    }
}

@Composable
private fun InboxStatusBanner(
    title: String,
    body: String?,
    accent: androidx.compose.ui.graphics.Color,
    bg: androidx.compose.ui.graphics.Color,
    colors: AuraColors,
) {
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Md))
            .background(bg)
            .border(1.dp, accent.copy(alpha = 0.3f), RoundedCornerShape(AuraRadius.Md))
            .padding(horizontal = AuraSpacing.Md, vertical = AuraSpacing.Sm),
        verticalArrangement = Arrangement.spacedBy(2.dp),
    ) {
        Text(
            text = title,
            style = MaterialTheme.typography.bodySmall.copy(fontWeight = FontWeight.SemiBold),
            color = colors.ink,
        )
        if (!body.isNullOrBlank()) {
            Text(
                text = body,
                style = MaterialTheme.typography.bodySmall,
                color = colors.ink2,
            )
        }
    }
}

@Composable
private fun InboxCardDetailContent(
    cardState: InboxItemCardState,
    copy: InboxVisibleCopy,
    callbacks: InboxItemCardCallbacks,
    colors: AuraColors,
) {
    val item = cardState.item
    val mono = LocalAuraMonoFont.current

    if (copy.detail.isNotBlank()) {
        if (copy.isCodeLikeDetail) {
            Box(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(AuraRadius.Md))
                    .background(colors.bg)
                    .border(1.dp, colors.hairline, RoundedCornerShape(AuraRadius.Md))
                    .padding(AuraSpacing.Md),
            ) {
                SelectionContainer {
                    Text(
                        text = copy.detail,
                        fontFamily = mono,
                        fontSize = 13.sp,
                        lineHeight = 20.sp,
                        color = colors.ink,
                    )
                }
            }
        } else {
            Text(
                text = copy.detail,
                style = MaterialTheme.typography.bodyMedium,
                color = colors.ink2,
            )
        }
    }

    if (item.kind == "device" && item.device != null) {
        InboxDeviceDetailsBlock(item = item, colors = colors)
    }

    if (item.kind == "purchase" && item.purchase != null) {
        InboxPurchaseDetailsBlock(item = item, colors = colors)
    }

    if (cardState.previewImageBytes != null) {
        Box(
            modifier = Modifier
                .fillMaxWidth()
                .heightIn(max = 180.dp)
                .clip(RoundedCornerShape(AuraRadius.Md))
                .border(1.dp, colors.hairline, RoundedCornerShape(AuraRadius.Md)),
        ) {
            PlatformImagePreview(
                bytes = cardState.previewImageBytes,
                contentDescription = "Screen target preview",
                modifier = Modifier.fillMaxWidth().height(160.dp),
            )
        }
    }

    if (copy.moreLines.isNotEmpty()) {
        Column(verticalArrangement = Arrangement.spacedBy(AuraSpacing.Xs)) {
            copy.moreLines.forEach { line ->
                Text(
                    text = line,
                    style = MaterialTheme.typography.bodySmall,
                    color = colors.ink2,
                )
            }
        }
    }

    if (copy.saysLine != null) {
        Text(
            text = copy.saysLine,
            style = MaterialTheme.typography.bodyMedium,
            color = colors.ink,
        )
    }

    if (copy.reviewerLine != null) {
        Text(
            text = copy.reviewerLine,
            style = MaterialTheme.typography.bodySmall,
            color = if (item.reviewer?.flagged == true) colors.warn else colors.ink2,
        )
    }

    val requiresFullView = item.fullViewRequired && !cardState.settled
    if (requiresFullView || !cardState.fullArgumentsText.isNullOrBlank()) {
        InboxFullViewBlock(
            cardState = cardState,
            onLoadFullArguments = { callbacks.onLoadFullArguments(item) },
            onCopyText = callbacks.onCopyText,
            colors = colors,
        )
    }
}

@Composable
private fun InboxDeviceDetailsBlock(
    item: InboxItem,
    colors: AuraColors,
) {
    val dev = item.device ?: return
    val mono = LocalAuraMonoFont.current
    val safeMatch = escapeVisibleInboxDisplayText(dev.matchNumber.trim(), 64)
    val safeAbilities = dev.abilities
        .map { sanitizePlainInboxText(it, 160) }
        .filter { it.isNotBlank() }
    if (safeMatch.isBlank() && safeAbilities.isEmpty()) return
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Md))
            .background(colors.bg)
            .padding(AuraSpacing.Md),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Xs),
    ) {
        if (safeMatch.isNotBlank()) {
            Text(
                text = "Match number: $safeMatch",
                fontFamily = mono,
                fontSize = 15.sp,
                fontWeight = FontWeight.SemiBold,
                color = colors.ink,
            )
        }
        safeAbilities.forEach { ability ->
            Text(
                text = "• $ability",
                style = MaterialTheme.typography.bodySmall,
                color = colors.ink2,
            )
        }
    }
}

@Composable
private fun InboxPurchaseDetailsBlock(
    item: InboxItem,
    colors: AuraColors,
) {
    val p = item.purchase ?: return
    val merchant = sanitizePlainInboxText(p.merchant, 120)
    val amount = sanitizePlainInboxText(p.amount, 40)
    val currency = sanitizePlainInboxText(p.currency, 16)
    val destination = sanitizePlainInboxText(p.destination, 120)
    val parts = buildList {
        if (merchant.isNotBlank()) add(merchant)
        if (amount.isNotBlank()) add(if (currency.isNotBlank()) "$currency $amount" else amount)
        if (destination.isNotBlank()) add(destination)
    }
    if (parts.isNotEmpty()) {
        Text(
            text = parts.joinToString(" · "),
            style = MaterialTheme.typography.bodySmall.copy(fontWeight = FontWeight.Medium),
            color = colors.ink,
        )
    }
}

@Composable
private fun InboxFullViewBlock(
    cardState: InboxItemCardState,
    onLoadFullArguments: () -> Unit,
    onCopyText: (String) -> Unit,
    colors: AuraColors,
) {
    val mono = LocalAuraMonoFont.current
    val rawFullText = cardState.fullArgumentsText ?: cardState.item.fullArguments
    val escapedFullText = remember(rawFullText) {
        rawFullText?.let { escapeFullViewArgumentsText(it) }
    }
    Column(verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm)) {
        if (!cardState.fullArgumentsViewed || escapedFullText.isNullOrBlank()) {
            AuraButton(
                label = InboxCopy.SHOW_EVERYTHING,
                style = AuraButtonStyle.Line,
                size = AuraButtonSize.Row,
                busy = cardState.fullArgumentsLoading,
                busyLabel = "Loading…",
                onClick = onLoadFullArguments,
            )
        }
        if (!cardState.fullArgumentsError.isNullOrBlank()) {
            Text(
                text = cardState.fullArgumentsError,
                style = MaterialTheme.typography.bodySmall,
                color = colors.danger,
            )
        }
        if (cardState.fullArgumentsViewed && !escapedFullText.isNullOrBlank()) {
            Box(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(AuraRadius.Md))
                    .background(colors.bg)
                    .border(1.dp, colors.hairline, RoundedCornerShape(AuraRadius.Md))
                    .padding(AuraSpacing.Md),
            ) {
                SelectionContainer {
                    Text(
                        text = escapedFullText,
                        fontFamily = mono,
                        fontSize = 12.sp,
                        lineHeight = 18.sp,
                        color = colors.ink,
                    )
                }
            }
            AuraButton(
                label = "Copy",
                style = AuraButtonStyle.Ghost,
                size = AuraButtonSize.Row,
                onClick = { onCopyText(escapedFullText) },
            )
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun InboxCardFooterLinks(
    item: InboxItem,
    copy: InboxVisibleCopy,
    showTechnical: Boolean,
    onToggleTechnical: () -> Unit,
    onOpenSession: (String) -> Unit,
    colors: AuraColors,
) {
    val hasTechnical = item.technical != null
    if (!copy.showOpenChat && !hasTechnical) return
    FlowRow(
        horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Lg),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Xs),
    ) {
        if (copy.showOpenChat) {
            Box(
                modifier = Modifier
                    .heightIn(min = AuraTokens.Control.TouchMin)
                    .clickable(role = Role.Button) { onOpenSession(item.sessionId) },
                contentAlignment = Alignment.CenterStart,
            ) {
                Text(
                    text = InboxCopy.OPEN_THE_CHAT,
                    style = MaterialTheme.typography.bodyMedium,
                    color = colors.ink2,
                )
            }
        }
        if (hasTechnical) {
            Box(
                modifier = Modifier
                    .heightIn(min = AuraTokens.Control.TouchMin)
                    .clickable(role = Role.Button, onClick = onToggleTechnical),
                contentAlignment = Alignment.CenterStart,
            ) {
                Text(
                    text = if (showTechnical) "Hide technical details" else InboxCopy.TECHNICAL_DETAILS,
                    style = MaterialTheme.typography.bodyMedium,
                    color = colors.ink2,
                )
            }
        }
    }
}

@Composable
private fun InboxTechnicalDetailsPanel(
    technical: InboxTechnicalDetails,
    reviewerRuleIds: List<String>,
    colors: AuraColors,
) {
    val mono = LocalAuraMonoFont.current
    val rows = buildList {
        if (technical.toolName.isNotBlank()) add("Tool" to technical.toolName)
        if (technical.tokenId.isNotBlank()) add("Token" to technical.tokenId)
        if (technical.effectId.isNotBlank()) add("Effect" to technical.effectId)
        if (technical.digest.isNotBlank()) add("Digest" to technical.digest)
        if (technical.previewDigest.isNotBlank()) add("Preview digest" to technical.previewDigest)
        if (technical.sessionId.isNotBlank()) add("Session" to technical.sessionId)
        if (technical.turnId.isNotBlank()) add("Turn" to technical.turnId)
        if (technical.checkpointId.isNotBlank()) add("Checkpoint" to technical.checkpointId)
        if (technical.producer.isNotBlank()) add("Producer" to technical.producer)
        if (reviewerRuleIds.isNotEmpty()) add("Reviewer rules" to reviewerRuleIds.joinToString(", "))
        if (technical.extra.isNotBlank()) add("Reference" to technical.extra)
    }
    if (rows.isEmpty()) return

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Md))
            .background(colors.bg)
            .border(1.dp, colors.hairline, RoundedCornerShape(AuraRadius.Md))
            .padding(AuraSpacing.Md),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
    ) {
        rows.forEach { (label, value) ->
            Column(verticalArrangement = Arrangement.spacedBy(2.dp)) {
                Text(
                    text = label,
                    style = MaterialTheme.typography.labelSmall,
                    color = colors.ink3,
                )
                SelectionContainer {
                    Text(
                        text = value,
                        fontFamily = mono,
                        fontSize = 12.sp,
                        lineHeight = 17.sp,
                        color = colors.ink,
                    )
                }
            }
        }
    }
}

@Composable
private fun InboxCardActionSection(
    cardState: InboxItemCardState,
    copy: InboxVisibleCopy,
    callbacks: InboxItemCardCallbacks,
    colors: AuraColors,
) {
    val item = cardState.item
    if (cardState.settled) {
        if (item.rewind != null) {
            AuraButton(
                label = InboxCopy.GO_BACK_TO_BEFORE_THIS,
                style = AuraButtonStyle.Line,
                size = AuraButtonSize.Row,
                disabled = cardState.disconnected,
                disabledReason = if (cardState.disconnected) "Offline" else null,
                onClick = { callbacks.onStartRewind(item) },
            )
        }
        return
    }

    if (item.kind != "update" && item.kind != "meeting_expiring" && !cardState.canDecide) {
        Text(
            text = InboxCopy.DECIDE_ON_COMPUTER,
            style = MaterialTheme.typography.bodySmall.copy(fontWeight = FontWeight.Medium),
            color = colors.ink2,
        )
        return
    }

    if (cardState.feedback.unsureMarkedNotSent) {
        return
    }

    val offlineReason = if (cardState.disconnected) "Offline" else null
    val busy = cardState.feedback.busy
    val disabled = busy || cardState.disconnected
    val fullViewBlocked = item.fullViewRequired && !cardState.fullArgumentsViewed

    when (item.kind.lowercase()) {
        "permission" -> PermissionActionsBlock(
            item = item,
            standingLabel = copy.standingGrantLabel,
            busy = busy,
            busyAction = cardState.feedback.busyAction,
            disabled = disabled,
            allowBlockedByFullView = fullViewBlocked,
            offlineReason = offlineReason,
            onResolve = { action -> callbacks.onResolveApproval(item, action) },
            colors = colors,
        )
        "device" -> BinaryApprovalActionsRow(
            primaryLabel = "Allow",
            secondaryLabel = "Don't allow",
            busy = busy,
            busyAction = cardState.feedback.busyAction,
            disabled = disabled,
            allowDisabled = disabled || fullViewBlocked,
            offlineReason = offlineReason,
            onPrimary = { callbacks.onResolveApproval(item, "approve") },
            onSecondary = { callbacks.onResolveApproval(item, "reject") },
        )
        "purchase" -> BinaryApprovalActionsRow(
            primaryLabel = formatPurchaseButtonLabel(item),
            secondaryLabel = "Don't buy",
            busy = busy,
            busyAction = cardState.feedback.busyAction,
            disabled = disabled,
            allowDisabled = disabled || fullViewBlocked,
            offlineReason = offlineReason,
            onPrimary = { callbacks.onResolveApproval(item, "approve") },
            onSecondary = { callbacks.onResolveApproval(item, "reject") },
        )
        "guest_pairing" -> GuestPairingActionsBlock(
            item = item,
            busy = busy,
            disabled = disabled,
            offlineReason = offlineReason,
            onApprove = { code -> callbacks.onApproveGuestPairing(item, code) },
            onDeny = { callbacks.onDenyGuestPairing(item) },
            colors = colors,
        )
        "question" -> QuestionActionsBlock(
            item = item,
            busy = busy,
            disabled = disabled,
            offlineReason = offlineReason,
            onSubmit = { answers, freeText -> callbacks.onAnswerQuestion(item, answers, freeText) },
            colors = colors,
        )
        "visitor" -> VisitorActionsBlock(
            item = item,
            busy = busy,
            disabled = disabled,
            offlineReason = offlineReason,
            onReply = { text -> callbacks.onReplyVisitor(item, text) },
            onRelease = { callbacks.onReleaseVisitor(item) },
            colors = colors,
        )
        "team_limit" -> TeamLimitActionsBlock(
            item = item,
            busy = busy,
            disabled = disabled,
            offlineReason = offlineReason,
            onAllowMore = { usd -> callbacks.onAllowMoreTeamLimit(item, usd) },
            onFinish = { callbacks.onFinishTeamLimit(item) },
            colors = colors,
        )
        "workflow" -> WorkflowActionsBlock(
            item = item,
            busy = busy,
            disabled = disabled,
            offlineReason = offlineReason,
            onApprove = { callbacks.onApproveWorkflow(item) },
            onReject = { callbacks.onRejectWorkflow(item) },
            onOpen = { callbacks.onOpenWorkflow(item) },
        )
        "goal" -> GoalActionsBlock(
            item = item,
            busy = busy,
            disabled = disabled,
            offlineReason = offlineReason,
            onApprove = { budget -> callbacks.onApproveGoal(item, budget) },
            onReject = { callbacks.onRejectGoal(item) },
            colors = colors,
        )
        "improvement" -> ImprovementActionsBlock(
            item = item,
            busy = busy,
            disabled = disabled,
            allowDisabled = disabled || fullViewBlocked,
            offlineReason = offlineReason,
            onApprove = { callbacks.onApproveImprovement(item) },
            onReject = { callbacks.onRejectImprovement(item) },
            colors = colors,
        )
        "unsure" -> BinaryApprovalActionsRow(
            primaryLabel = "Yes, it was sent",
            secondaryLabel = "No, it wasn't",
            busy = busy,
            busyAction = cardState.feedback.busyAction,
            disabled = disabled,
            allowDisabled = disabled,
            offlineReason = offlineReason,
            onPrimary = { callbacks.onMarkUnsure(item, true) },
            onSecondary = { callbacks.onMarkUnsure(item, false) },
        )
        "automation" -> AutomationActionsBlock(
            item = item,
            copy = copy,
            busy = busy,
            disabled = disabled,
            offlineReason = offlineReason,
            onFixWithAura = {
                val jobId = item.automation?.jobId?.ifBlank { null } ?: item.id
                callbacks.onAskAbout(
                    InboxAskAboutDraft(
                        about = SendMessageAboutPayload(automation = jobId),
                        title = copy.title,
                        preview = copy.detail.ifBlank { copy.title },
                        outside = item.outsideContent,
                    ),
                )
            },
            onPause = { callbacks.onPauseAutomation(item) },
        )
        "update" -> UpdateCardActionsRow(
            item = item,
            copy = copy,
            onOpenSession = callbacks.onOpenSession,
            onAskAbout = callbacks.onAskAbout,
        )
    }
}

@Composable
private fun PermissionActionsBlock(
    item: InboxItem,
    standingLabel: String?,
    busy: Boolean,
    busyAction: String?,
    disabled: Boolean,
    allowBlockedByFullView: Boolean,
    offlineReason: String?,
    onResolve: (String) -> Unit,
    colors: AuraColors,
) {
    var grantStanding by remember(item.stableKey) { mutableStateOf(false) }
    val allowAction = when {
        !grantStanding -> "approve"
        item.standingRuleKind == "exec_allow_rule" -> "allow_scoped"
        else -> "allow_standing"
    }
    Column(verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm)) {
        if (!standingLabel.isNullOrBlank()) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .heightIn(min = AuraTokens.Control.TouchMin)
                    .clickable(enabled = !disabled && !allowBlockedByFullView, role = Role.Checkbox) {
                        grantStanding = !grantStanding
                    },
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
            ) {
                Checkbox(
                    checked = grantStanding,
                    onCheckedChange = null,
                    enabled = !disabled && !allowBlockedByFullView,
                    colors = CheckboxDefaults.colors(
                        checkedColor = colors.primaryBg,
                        checkmarkColor = colors.primaryFg,
                        uncheckedColor = colors.ink2,
                    ),
                )
                Text(
                    text = standingLabel,
                    style = MaterialTheme.typography.bodyMedium,
                    color = colors.ink2,
                )
            }
        }
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
        ) {
            AuraButton(
                label = "Don't allow",
                style = AuraButtonStyle.Line,
                size = AuraButtonSize.Card,
                busy = busy && busyAction == "reject",
                busyLabel = "Saving…",
                disabled = disabled,
                disabledReason = offlineReason,
                fullWidth = true,
                onClick = { onResolve("reject") },
                modifier = Modifier.weight(1f),
            )
            AuraButton(
                label = "Allow",
                style = AuraButtonStyle.Solid,
                size = AuraButtonSize.Card,
                busy = busy && busyAction != "reject",
                busyLabel = "Allowing…",
                disabled = disabled || allowBlockedByFullView,
                disabledReason = offlineReason ?: if (allowBlockedByFullView) "Open Show everything first" else null,
                fullWidth = true,
                onClick = { onResolve(allowAction) },
                modifier = Modifier.weight(1f),
            )
        }
    }
}

@Composable
private fun BinaryApprovalActionsRow(
    primaryLabel: String,
    secondaryLabel: String,
    busy: Boolean,
    busyAction: String?,
    disabled: Boolean,
    allowDisabled: Boolean,
    offlineReason: String?,
    onPrimary: () -> Unit,
    onSecondary: () -> Unit,
) {
    Row(
        modifier = Modifier.fillMaxWidth(),
        horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
    ) {
        AuraButton(
            label = secondaryLabel,
            style = AuraButtonStyle.Line,
            size = AuraButtonSize.Card,
            busy = busy && busyAction == "secondary",
            busyLabel = "Saving…",
            disabled = disabled,
            disabledReason = offlineReason,
            fullWidth = true,
            onClick = onSecondary,
            modifier = Modifier.weight(1f),
        )
        AuraButton(
            label = primaryLabel,
            style = AuraButtonStyle.Solid,
            size = AuraButtonSize.Card,
            busy = busy && busyAction != "secondary",
            busyLabel = "Saving…",
            disabled = allowDisabled,
            disabledReason = offlineReason ?: if (allowDisabled && !disabled) "Open Show everything first" else null,
            fullWidth = true,
            onClick = onPrimary,
            modifier = Modifier.weight(1f),
        )
    }
}

@Composable
private fun GuestPairingActionsBlock(
    item: InboxItem,
    busy: Boolean,
    disabled: Boolean,
    offlineReason: String?,
    onApprove: (String) -> Unit,
    onDeny: () -> Unit,
    colors: AuraColors,
) {
    var code by remember(item.stableKey) { mutableStateOf("") }
    Column(verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm)) {
        InboxPlainTextField(
            value = code,
            onValueChange = { code = it },
            placeholder = "Enter the 8-character code",
            enabled = !disabled,
            colors = colors,
        )
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
        ) {
            AuraButton(
                label = "Deny",
                style = AuraButtonStyle.Line,
                size = AuraButtonSize.Card,
                disabled = disabled,
                disabledReason = offlineReason,
                fullWidth = true,
                onClick = onDeny,
                modifier = Modifier.weight(1f),
            )
            AuraButton(
                label = "Approve",
                style = AuraButtonStyle.Solid,
                size = AuraButtonSize.Card,
                busy = busy,
                busyLabel = "Saving…",
                disabled = disabled || code.trim().isEmpty(),
                disabledReason = offlineReason,
                fullWidth = true,
                onClick = { onApprove(code.trim()) },
                modifier = Modifier.weight(1f),
            )
        }
    }
}

@Composable
private fun QuestionActionsBlock(
    item: InboxItem,
    busy: Boolean,
    disabled: Boolean,
    offlineReason: String?,
    onSubmit: (List<ClarificationAnswerEntry>?, String?) -> Unit,
    colors: AuraColors,
) {
    val detail = item.question
    val steps = detail?.questions.orEmpty()
    val isSingleFreeText = detail == null || detail.kind == "staff" || steps.isEmpty()

    var freeText by remember(item.stableKey) { mutableStateOf("") }
    val selectedByStep = remember(item.stableKey) { mutableStateMapOf<Int, List<String>>() }
    val otherByStep = remember(item.stableKey) { mutableStateMapOf<Int, String>() }
    var validationError by remember(item.stableKey) { mutableStateOf<String?>(null) }

    Column(verticalArrangement = Arrangement.spacedBy(AuraSpacing.Md)) {
        if (isSingleFreeText) {
            InboxPlainTextField(
                value = freeText,
                onValueChange = {
                    freeText = it
                    validationError = null
                },
                placeholder = "Write your answer",
                enabled = !disabled,
                colors = colors,
            )
        } else {
            steps.forEachIndexed { idx, step ->
                QuestionStepOptionsBlock(
                    step = step,
                    selected = selectedByStep[idx].orEmpty(),
                    otherText = otherByStep[idx].orEmpty(),
                    enabled = !disabled,
                    onToggleOption = { label ->
                        validationError = null
                        val current = selectedByStep[idx].orEmpty()
                        selectedByStep[idx] = if (step.multiSelect) {
                            if (label in current) current - label else current + label
                        } else {
                            listOf(label)
                        }
                    },
                    onOtherTextChange = { text ->
                        validationError = null
                        otherByStep[idx] = text
                    },
                    colors = colors,
                )
            }
        }
        if (!validationError.isNullOrBlank()) {
            Text(
                text = validationError.orEmpty(),
                style = MaterialTheme.typography.bodySmall,
                color = colors.danger,
            )
        }
        AuraButton(
            label = "Send answer",
            style = AuraButtonStyle.Solid,
            size = AuraButtonSize.Card,
            busy = busy,
            busyLabel = "Sending…",
            disabled = disabled,
            disabledReason = offlineReason,
            fullWidth = true,
            onClick = {
                if (isSingleFreeText) {
                    val clean = freeText.trim()
                    if (clean.isEmpty()) {
                        validationError = "Write a short answer first."
                    } else {
                        onSubmit(null, clean)
                    }
                } else {
                    val entries = steps.mapIndexed { idx, step ->
                        ClarificationAnswerEntry(
                            id = step.id.ifBlank { "q-$idx" },
                            prompt = step.prompt,
                            selected = selectedByStep[idx].orEmpty(),
                            otherText = otherByStep[idx].orEmpty().trim(),
                        )
                    }
                    if (entries.none { it.selected.isNotEmpty() || it.otherText.isNotEmpty() }) {
                        validationError = "Choose an option or write your own answer."
                    } else {
                        onSubmit(entries, null)
                    }
                }
            },
        )
    }
}

@Composable
private fun QuestionStepOptionsBlock(
    step: InboxQuestionStep,
    selected: List<String>,
    otherText: String,
    enabled: Boolean,
    onToggleOption: (String) -> Unit,
    onOtherTextChange: (String) -> Unit,
    colors: AuraColors,
) {
    val cleanPrompt = sanitizePlainInboxText(step.prompt, 400)
    Column(verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm)) {
        if (cleanPrompt.isNotBlank()) {
            Text(
                text = cleanPrompt,
                style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.Medium),
                color = colors.ink,
            )
        }
        step.options.forEachIndexed { optIdx, opt ->
            val checked = opt.label in selected
            val recommended = step.recommendedIndex == optIdx
            val cleanLabel = sanitizePlainInboxText(opt.label, 240).ifBlank { escapeVisibleInboxDisplayText(opt.label, 240) }
            val cleanDescription = sanitizePlainInboxText(opt.description, 400)
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .heightIn(min = AuraTokens.Control.TouchMin)
                    .clip(RoundedCornerShape(AuraRadius.Md))
                    .background(if (checked) colors.surface2 else colors.bg)
                    .border(
                        width = 1.dp,
                        color = if (checked) colors.primaryBg else colors.hairline,
                        shape = RoundedCornerShape(AuraRadius.Md),
                    )
                    .clickable(enabled = enabled, role = Role.Button) { onToggleOption(opt.label) }
                    .padding(horizontal = AuraSpacing.Md, vertical = AuraSpacing.Sm),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
            ) {
                Icon(
                    imageVector = if (checked) AuraIcons.CheckCircle else AuraIcons.ChevronRight,
                    contentDescription = null,
                    tint = if (checked) colors.primaryBg else colors.ink3,
                    modifier = Modifier.size(AuraIconSize.Sm),
                )
                Column(modifier = Modifier.weight(1f)) {
                    Text(
                        text = if (recommended) "$cleanLabel (Recommended)" else cleanLabel,
                        style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.Medium),
                        color = colors.ink,
                    )
                    if (cleanDescription.isNotBlank()) {
                        Text(
                            text = cleanDescription,
                            style = MaterialTheme.typography.bodySmall,
                            color = colors.ink2,
                        )
                    }
                }
            }
        }
        if (step.allowFreeText || step.options.isEmpty()) {
            InboxPlainTextField(
                value = otherText,
                onValueChange = onOtherTextChange,
                placeholder = "Type your own answer",
                enabled = enabled,
                colors = colors,
            )
        }
    }
}

@Composable
private fun VisitorActionsBlock(
    item: InboxItem,
    busy: Boolean,
    disabled: Boolean,
    offlineReason: String?,
    onReply: (String) -> Unit,
    onRelease: () -> Unit,
    colors: AuraColors,
) {
    var replying by remember(item.stableKey) { mutableStateOf(false) }
    var text by remember(item.stableKey) { mutableStateOf("") }
    Column(verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm)) {
        if (replying) {
            InboxPlainTextField(
                value = text,
                onValueChange = { text = it },
                placeholder = "Write a reply",
                enabled = !disabled,
                colors = colors,
            )
        }
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
        ) {
            AuraButton(
                label = "Give it back to the bot",
                style = AuraButtonStyle.Line,
                size = AuraButtonSize.Card,
                disabled = disabled,
                disabledReason = offlineReason,
                fullWidth = true,
                onClick = onRelease,
                modifier = Modifier.weight(1f),
            )
            AuraButton(
                label = if (replying) "Send reply" else "Reply",
                style = AuraButtonStyle.Solid,
                size = AuraButtonSize.Card,
                busy = busy,
                busyLabel = "Sending…",
                disabled = disabled || (replying && text.trim().isEmpty()),
                disabledReason = offlineReason,
                fullWidth = true,
                onClick = {
                    if (!replying) {
                        replying = true
                    } else if (text.trim().isNotEmpty()) {
                        onReply(text.trim())
                    }
                },
                modifier = Modifier.weight(1f),
            )
        }
    }
}

@Composable
private fun TeamLimitActionsBlock(
    item: InboxItem,
    busy: Boolean,
    disabled: Boolean,
    offlineReason: String?,
    onAllowMore: (Double) -> Unit,
    onFinish: () -> Unit,
    colors: AuraColors,
) {
    var amountText by remember(item.stableKey) { mutableStateOf("10") }
    Column(verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm)) {
        InboxPlainTextField(
            value = amountText,
            onValueChange = { amountText = it },
            placeholder = "Extra limit in dollars (e.g. 10)",
            enabled = !disabled,
            keyboardType = KeyboardType.Number,
            colors = colors,
        )
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
        ) {
            AuraButton(
                label = "Finish with what is there",
                style = AuraButtonStyle.Line,
                size = AuraButtonSize.Card,
                disabled = disabled,
                disabledReason = offlineReason,
                fullWidth = true,
                onClick = onFinish,
                modifier = Modifier.weight(1f),
            )
            AuraButton(
                label = "Allow more",
                style = AuraButtonStyle.Solid,
                size = AuraButtonSize.Card,
                busy = busy,
                busyLabel = "Saving…",
                disabled = disabled,
                disabledReason = offlineReason,
                fullWidth = true,
                onClick = {
                    val usd = amountText.trim().toDoubleOrNull()?.coerceIn(0.1, 100.0) ?: 10.0
                    onAllowMore(usd)
                },
                modifier = Modifier.weight(1f),
            )
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun WorkflowActionsBlock(
    item: InboxItem,
    busy: Boolean,
    disabled: Boolean,
    offlineReason: String?,
    onApprove: () -> Unit,
    onReject: () -> Unit,
    onOpen: () -> Unit,
) {
    Column(verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm)) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
        ) {
            AuraButton(
                label = "Reject",
                style = AuraButtonStyle.Line,
                size = AuraButtonSize.Card,
                disabled = disabled,
                disabledReason = offlineReason,
                fullWidth = true,
                onClick = onReject,
                modifier = Modifier.weight(1f),
            )
            AuraButton(
                label = "Approve",
                style = AuraButtonStyle.Solid,
                size = AuraButtonSize.Card,
                busy = busy,
                busyLabel = "Saving…",
                disabled = disabled,
                disabledReason = offlineReason,
                fullWidth = true,
                onClick = onApprove,
                modifier = Modifier.weight(1f),
            )
        }
        AuraButton(
            label = "Open workflow",
            style = AuraButtonStyle.Ghost,
            size = AuraButtonSize.Row,
            onClick = onOpen,
        )
    }
}

@Composable
private fun GoalActionsBlock(
    item: InboxItem,
    busy: Boolean,
    disabled: Boolean,
    offlineReason: String?,
    onApprove: (Double?) -> Unit,
    onReject: () -> Unit,
    colors: AuraColors,
) {
    val isPausedBudget = item.goal?.status == "paused_budget"
    val cleanGoalSummary = remember(item.goal?.summary) {
        formatInboxDetailText(item.goal?.summary.orEmpty(), 2000)
    }
    var showingPlan by remember(item.stableKey) { mutableStateOf(false) }
    var budgetText by remember(item.stableKey) {
        val current = ((item.goal?.budgetMicros ?: 5_000_000L) / 1_000_000L).coerceAtLeast(1L)
        mutableStateOf((current + 5L).toString())
    }
    Column(verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm)) {
        if (isPausedBudget) {
            InboxPlainTextField(
                value = budgetText,
                onValueChange = { budgetText = it },
                placeholder = "New spending limit in dollars",
                enabled = !disabled,
                keyboardType = KeyboardType.Number,
                colors = colors,
            )
        } else if (showingPlan && cleanGoalSummary.isNotBlank()) {
            Box(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(AuraRadius.Md))
                    .background(colors.bg)
                    .padding(AuraSpacing.Md),
            ) {
                Text(
                    text = cleanGoalSummary,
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
                label = if (isPausedBudget) "Stop" else "Not now",
                style = AuraButtonStyle.Line,
                size = AuraButtonSize.Card,
                disabled = disabled,
                disabledReason = offlineReason,
                fullWidth = true,
                onClick = onReject,
                modifier = Modifier.weight(1f),
            )
            AuraButton(
                label = when {
                    isPausedBudget -> "Allow more"
                    showingPlan -> "Start goal"
                    else -> "See the plan"
                },
                style = AuraButtonStyle.Solid,
                size = AuraButtonSize.Card,
                busy = busy,
                busyLabel = "Saving…",
                disabled = disabled,
                disabledReason = offlineReason,
                fullWidth = true,
                onClick = {
                    if (isPausedBudget) {
                        val usd = budgetText.trim().toDoubleOrNull()?.coerceAtLeast(1.0) ?: 10.0
                        onApprove(usd)
                    } else if (!showingPlan && cleanGoalSummary.isNotBlank()) {
                        showingPlan = true
                    } else {
                        onApprove(null)
                    }
                },
                modifier = Modifier.weight(1f),
            )
        }
    }
}

@Composable
private fun ImprovementActionsBlock(
    item: InboxItem,
    busy: Boolean,
    disabled: Boolean,
    allowDisabled: Boolean,
    offlineReason: String?,
    onApprove: () -> Unit,
    onReject: () -> Unit,
    colors: AuraColors,
) {
    var showingChange by remember(item.stableKey) { mutableStateOf(false) }
    val rationale = remember(item.improvement?.rationale) {
        formatInboxDetailText(item.improvement?.rationale.orEmpty(), 2000)
    }
    val allowStepActive = showingChange || rationale.isBlank()
    Column(verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm)) {
        if (showingChange && rationale.isNotBlank()) {
            Box(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(AuraRadius.Md))
                    .background(colors.bg)
                    .padding(AuraSpacing.Md),
            ) {
                Text(
                    text = rationale,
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
                label = "No, thanks",
                style = AuraButtonStyle.Line,
                size = AuraButtonSize.Card,
                disabled = disabled,
                disabledReason = offlineReason,
                fullWidth = true,
                onClick = onReject,
                modifier = Modifier.weight(1f),
            )
            AuraButton(
                label = if (allowStepActive) "Allow" else "See the change",
                style = AuraButtonStyle.Solid,
                size = AuraButtonSize.Card,
                busy = busy,
                busyLabel = "Saving…",
                disabled = if (allowStepActive) allowDisabled else disabled,
                disabledReason = offlineReason ?: if (allowStepActive && allowDisabled && !disabled) {
                    InboxCopy.OPEN_SHOW_EVERYTHING_FIRST
                } else {
                    null
                },
                fullWidth = true,
                onClick = {
                    if (!allowStepActive) {
                        showingChange = true
                    } else {
                        onApprove()
                    }
                },
                modifier = Modifier.weight(1f),
            )
        }
    }
}

@Composable
private fun AutomationActionsBlock(
    item: InboxItem,
    copy: InboxVisibleCopy,
    busy: Boolean,
    disabled: Boolean,
    offlineReason: String?,
    onFixWithAura: () -> Unit,
    onPause: () -> Unit,
) {
    Row(
        modifier = Modifier.fillMaxWidth(),
        horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
    ) {
        AuraButton(
            label = "Pause it",
            style = AuraButtonStyle.Line,
            size = AuraButtonSize.Card,
            busy = busy,
            busyLabel = "Pausing…",
            disabled = disabled,
            disabledReason = offlineReason,
            fullWidth = true,
            onClick = onPause,
            modifier = Modifier.weight(1f),
        )
        AuraButton(
            label = "Fix it with Aura",
            style = AuraButtonStyle.Solid,
            size = AuraButtonSize.Card,
            disabled = busy,
            fullWidth = true,
            onClick = onFixWithAura,
            modifier = Modifier.weight(1f),
        )
    }
}

@Composable
private fun UpdateCardActionsRow(
    item: InboxItem,
    copy: InboxVisibleCopy,
    onOpenSession: (String) -> Unit,
    onAskAbout: (InboxAskAboutDraft) -> Unit,
) {
    val hasChat = item.sessionId.isNotBlank() && !item.sessionMissing
    val kind = item.update?.kind.orEmpty()
    Row(
        modifier = Modifier.fillMaxWidth(),
        horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
    ) {
        if (hasChat && (kind == "long_job" || kind == "changes_ready")) {
            AuraButton(
                label = if (kind == "changes_ready") "See the changes" else "See result",
                style = AuraButtonStyle.Solid,
                size = AuraButtonSize.Row,
                onClick = { onOpenSession(item.sessionId) },
            )
        }
        AuraButton(
            label = InboxCopy.ASK_ABOUT_IT,
            style = if (hasChat && (kind == "long_job" || kind == "changes_ready")) {
                AuraButtonStyle.Line
            } else {
                AuraButtonStyle.Solid
            },
            size = AuraButtonSize.Row,
            onClick = {
                onAskAbout(
                    InboxAskAboutDraft(
                        about = SendMessageAboutPayload(inboxUpdate = item.id),
                        title = copy.title,
                        preview = copy.detail.ifBlank { copy.title },
                        outside = item.outsideContent,
                    ),
                )
            },
        )
    }
}

@Composable
fun InboxPlainTextField(
    value: String,
    onValueChange: (String) -> Unit,
    placeholder: String,
    enabled: Boolean,
    colors: AuraColors,
    modifier: Modifier = Modifier,
    keyboardType: KeyboardType = KeyboardType.Text,
) {
    Box(
        modifier = modifier
            .fillMaxWidth()
            .heightIn(min = AuraTokens.Control.RowHeight)
            .clip(RoundedCornerShape(AuraRadius.Md))
            .background(colors.bg)
            .border(1.dp, colors.hairlineStrong, RoundedCornerShape(AuraRadius.Md))
            .padding(horizontal = AuraSpacing.Md, vertical = AuraSpacing.Sm),
        contentAlignment = Alignment.CenterStart,
    ) {
        if (value.isEmpty()) {
            Text(
                text = placeholder,
                style = MaterialTheme.typography.bodyMedium,
                color = colors.ink3,
            )
        }
        BasicTextField(
            value = value,
            onValueChange = onValueChange,
            enabled = enabled,
            textStyle = MaterialTheme.typography.bodyMedium.copy(color = colors.ink),
            cursorBrush = SolidColor(colors.ink),
            keyboardOptions = KeyboardOptions(keyboardType = keyboardType),
            modifier = Modifier.fillMaxWidth(),
        )
    }
}
