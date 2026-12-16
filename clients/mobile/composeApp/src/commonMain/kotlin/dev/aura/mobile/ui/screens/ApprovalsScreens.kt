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
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.aura.mobile.protocol.ApprovalCardView
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.theme.LocalAuraColors

@Composable
fun ApprovalsInboxScreen(
    approvals: List<ApprovalCardView>,
    onBack: () -> Unit,
    onInspect: (String) -> Unit,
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
                .height(52.dp)
                .padding(horizontal = 8.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            IconButton(onClick = onBack) {
                Icon(AuraIcons.ChevronLeft, contentDescription = "Back", tint = c.ink2, modifier = Modifier.size(21.dp))
            }
            Text("Approvals", style = MaterialTheme.typography.titleMedium, color = c.ink)
            Spacer(modifier = Modifier.width(44.dp))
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
                            .clickable { onInspect(card.tokenId) },
                    ) {
                        Row(
                            modifier = Modifier.fillMaxWidth().padding(vertical = 12.dp),
                            horizontalArrangement = Arrangement.SpaceBetween,
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            Column(modifier = Modifier.weight(1f)) {
                                Text(card.toolName.ifBlank { card.kind }, style = MaterialTheme.typography.bodyMedium, color = c.ink)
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
) {
    val c = LocalAuraColors.current
    val isPending = card.state == "opening" || card.state == "pending"

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(topStart = 24.dp, topEnd = 24.dp))
            .background(c.bg)
            .border(1.dp, c.hairlineStrong, RoundedCornerShape(topStart = 24.dp, topEnd = 24.dp))
            .navigationBarsPadding(),
    ) {
        Box(
            modifier = Modifier
                .padding(top = 10.dp, bottom = 6.dp)
                .width(36.dp)
                .height(4.dp)
                .clip(RoundedCornerShape(99.dp))
                .background(c.hairlineStrong)
                .align(Alignment.CenterHorizontally),
        )

        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 20.dp, vertical = 10.dp),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.Top,
        ) {
            Column(modifier = Modifier.weight(1f)) {
                Text(
                    text = card.toolName.ifBlank { "Approval Required" },
                    style = MaterialTheme.typography.titleMedium,
                    color = c.ink,
                )
                Text(
                    text = "${card.riskClass.replaceFirstChar { it.uppercase() }} · ${card.kind}",
                    style = MaterialTheme.typography.labelMedium,
                    color = if (card.riskClass == "destructive" || card.riskClass == "trust_grant") c.danger else c.ink3,
                )
            }
            IconButton(onClick = onDismiss) {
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
                        .clip(RoundedCornerShape(topEnd = 8.dp, bottomEnd = 8.dp))
                        .background(c.warnBg),
                ) {
                    Box(modifier = Modifier.width(3.dp).heightIn(min = 48.dp).background(c.warn))
                    Column(modifier = Modifier.padding(horizontal = 12.dp, vertical = 10.dp)) {
                        Text("Tainted session", style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold), color = c.warn)
                        Text(
                            text = "Untrusted content provenance: ${card.taintSource}. Inspect every argument carefully.",
                            style = MaterialTheme.typography.bodyMedium,
                            color = c.ink,
                        )
                    }
                }
            }

            Column(modifier = Modifier.fillMaxWidth()) {
                HorizontalDivider(color = c.hairline)
                MetaRow("Operation", "${card.toolName}@${card.toolVersion.ifBlank { "v1" }}")
                MetaRow("Session", card.sessionId.ifBlank { "host" })
                MetaRow("Digest", if (card.argumentsDigest.length >= 16) "sha256:${card.argumentsDigest.take(8)}…${card.argumentsDigest.takeLast(6)}" else card.argumentsDigest)
                if (!card.resolvedSurface.isNullOrBlank()) {
                    MetaRow("Settled on", card.resolvedSurface)
                }
            }

            Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                Text("EXACT ARGUMENTS (FULL · SCROLLABLE)", style = MaterialTheme.typography.labelSmall, color = c.ink3)
                Box(
                    modifier = Modifier
                        .fillMaxWidth()
                        .heightIn(min = 80.dp, max = 220.dp)
                        .clip(RoundedCornerShape(10.dp))
                        .background(c.surface)
                        .border(1.dp, c.hairline, RoundedCornerShape(10.dp))
                        .verticalScroll(rememberScrollState())
                        .padding(12.dp),
                ) {
                    Text(
                        text = card.fullArguments?.ifBlank { card.cardText } ?: card.cardText,
                        fontFamily = FontFamily.Monospace,
                        fontSize = 12.sp,
                        lineHeight = 18.sp,
                        color = c.ink,
                    )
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
                        .clip(RoundedCornerShape(13.dp))
                        .background(c.primaryBg)
                        .clickable(enabled = !busy) { onApprove("approve") },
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
                        .height(44.dp)
                        .clip(RoundedCornerShape(13.dp))
                        .border(1.dp, c.hairlineStrong, RoundedCornerShape(13.dp))
                        .clickable(enabled = !busy, onClick = onReject),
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
                        "Hardware ECDSA P-256 unlock proof · closes peer cards"
                    } else {
                        "Digest-bound · closes Discord and Telegram cards"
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
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .padding(vertical = 9.dp),
        horizontalArrangement = Arrangement.SpaceBetween,
    ) {
        Text(label, style = MaterialTheme.typography.bodyMedium, color = c.ink3)
        Text(value, fontFamily = FontFamily.Monospace, fontSize = 12.sp, color = c.ink)
    }
    HorizontalDivider(color = c.hairline)
}
