package dev.aura.mobile.ui.screens

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.sizeIn
import androidx.compose.foundation.layout.statusBarsPadding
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
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.aura.mobile.protocol.ApprovalCardView
import dev.aura.mobile.protocol.ReviewerAssessmentView
import dev.aura.mobile.protocol.sanitizeUntrustedDisplay
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.formatRiskClassLabel
import dev.aura.mobile.ui.state.formatToolDisplayName
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.LocalAuraColors
import dev.aura.mobile.ui.theme.LocalAuraMonoFont

@Composable
fun ApprovalsInboxScreen(
    approvals: List<ApprovalCardView>,
    onBack: () -> Unit,
    onInspect: (String) -> Unit,
    showReviewerAction: Boolean = false,
    onOpenReviewerSafety: () -> Unit = {},
) {
    val c = LocalAuraColors.current
    val pending = approvals.filter { it.state == "opening" || it.state == "pending" }
    val settled = approvals.filterNot { it.state == "opening" || it.state == "pending" }

    Column(
        modifier = Modifier
            .fillMaxSize()
            .background(c.bg)
            .statusBarsPadding()
            .navigationBarsPadding(),
    ) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .height(54.dp)
                .padding(horizontal = 8.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            IconButton(onClick = onBack, modifier = Modifier.size(48.dp)) {
                Icon(AuraIcons.ChevronLeft, contentDescription = "Back", tint = c.ink2, modifier = Modifier.size(21.dp))
            }
            Text("Approvals", style = MaterialTheme.typography.titleMedium, color = c.ink)
            if (showReviewerAction) {
                IconButton(onClick = onOpenReviewerSafety, modifier = Modifier.size(48.dp)) {
                    Icon(AuraIcons.Shield, contentDescription = "Reviewer & Safety", tint = c.ink2, modifier = Modifier.size(19.dp))
                }
            } else {
                Spacer(modifier = Modifier.width(48.dp))
            }
        }
        HorizontalDivider(color = c.hairline)

        LazyColumn(
            modifier = Modifier.fillMaxSize(),
            contentPadding = PaddingValues(horizontal = 18.dp, vertical = 16.dp),
            verticalArrangement = Arrangement.spacedBy(14.dp),
        ) {
            item {
                Text("Pending", style = MaterialTheme.typography.labelSmall, color = c.ink3)
            }
            if (pending.isEmpty()) {
                item {
                    Text("No open approvals.", style = MaterialTheme.typography.bodyMedium, color = c.ink3)
                }
            } else {
                items(items = pending, key = { it.tokenId }) { card ->
                    InlineApprovalBlock(card = card, onClick = { onInspect(card.tokenId) })
                }
            }

            if (settled.isNotEmpty()) {
                item {
                    Text(
                        "Settled",
                        style = MaterialTheme.typography.labelSmall,
                        color = c.ink3,
                        modifier = Modifier.padding(top = 8.dp),
                    )
                }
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
                                    text = formatToolDisplayName(card.toolName.ifBlank { card.kind }),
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
}

@Composable
fun ApprovalDetailSheet(
    card: ApprovalCardView,
    busy: Boolean,
    onDismiss: () -> Unit,
    onApprove: (String) -> Unit,
    onReject: () -> Unit,
    onCopyText: (String) -> Unit = {},
) {
    val c = LocalAuraColors.current
    val monoFont = LocalAuraMonoFont.current
    val haptics = LocalHapticFeedback.current
    val isPending = card.state == "opening" || card.state == "pending"
    val fullArgs = card.fullArguments?.ifBlank { card.cardText } ?: card.cardText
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
                    text = formatToolDisplayName(card.toolName.ifBlank { "Approval Required" }),
                    style = MaterialTheme.typography.titleMedium,
                    color = c.ink,
                )
                Text(
                    text = formatRiskClassLabel(card.riskClass),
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
            if (!card.taintSource.isNullOrBlank()) {
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(topEnd = AuraRadius.Sm, bottomEnd = AuraRadius.Sm))
                        .background(c.warnBg),
                ) {
                    Box(modifier = Modifier.width(3.dp).heightIn(min = 48.dp).background(c.warn))
                    Column(modifier = Modifier.padding(horizontal = 12.dp, vertical = 10.dp)) {
                        Text(
                            text = "External content in chat",
                            style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                            color = c.warn,
                        )
                        Text(
                            text = "This conversation includes external data (${card.taintSource}). Review every argument carefully before approving.",
                            style = MaterialTheme.typography.bodyMedium,
                            color = c.ink,
                        )
                    }
                }
            }

            card.reviewerAssessment?.let { assessment ->
                ReviewerAdvisoryBlock(assessment = assessment, compact = false)
            }

            Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.SpaceBetween,
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Text("Action details", style = MaterialTheme.typography.labelSmall, color = c.ink3)
                    Row(
                        modifier = Modifier
                            .sizeIn(minWidth = 48.dp, minHeight = 48.dp)
                            .clip(RoundedCornerShape(AuraRadius.Sm))
                            .clickable(role = Role.Button) {
                                haptics.performHapticFeedback(HapticFeedbackType.TextHandleMove)
                                onCopyText(fullArgs)
                            }
                            .padding(horizontal = 10.dp, vertical = 8.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(5.dp),
                    ) {
                        Icon(AuraIcons.Copy, contentDescription = "Copy details", tint = c.ink2, modifier = Modifier.size(14.dp))
                        Text("Copy", style = MaterialTheme.typography.labelMedium, color = c.ink2)
                    }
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
                            text = fullArgs,
                            fontFamily = monoFont,
                            fontSize = 12.sp,
                            lineHeight = 18.sp,
                            color = c.ink,
                        )
                    }
                }
            }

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
                verticalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                Box(
                    modifier = Modifier
                        .fillMaxWidth()
                        .height(48.dp)
                        .clip(RoundedCornerShape(AuraRadius.Md))
                        .background(c.primaryBg)
                        .clickable(enabled = !busy, role = Role.Button) {
                            haptics.performHapticFeedback(HapticFeedbackType.TextHandleMove)
                            onApprove("approve")
                        },
                    contentAlignment = Alignment.Center,
                ) {
                    Text(
                        text = when {
                            busy -> "Verifying…"
                            card.unlockRequired -> "Approve with Biometrics"
                            else -> "Approve"
                        },
                        style = MaterialTheme.typography.bodyLarge.copy(fontWeight = FontWeight.SemiBold),
                        color = c.primaryFg,
                    )
                }

                Box(
                    modifier = Modifier
                        .fillMaxWidth()
                        .height(48.dp)
                        .clip(RoundedCornerShape(AuraRadius.Md))
                        .background(c.surface)
                        .border(1.dp, c.hairlineStrong, RoundedCornerShape(AuraRadius.Md))
                        .clickable(enabled = !busy, role = Role.Button) {
                            haptics.performHapticFeedback(HapticFeedbackType.LongPress)
                            onReject()
                        },
                    contentAlignment = Alignment.Center,
                ) {
                    Text(
                        text = "Reject",
                        style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.SemiBold),
                        color = c.danger,
                    )
                }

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
