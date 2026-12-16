package dev.aura.mobile.ui.screens

import androidx.compose.animation.AnimatedVisibility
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
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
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
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextDecoration
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.aura.mobile.network.RealtimeConnectionState
import dev.aura.mobile.protocol.ApprovalCardView
import dev.aura.mobile.protocol.ClarificationView
import dev.aura.mobile.protocol.TurnEvent
import dev.aura.mobile.storage.OutboxMessage
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.ActiveToolActivity
import dev.aura.mobile.ui.state.AuraUiState
import dev.aura.mobile.ui.theme.LocalAuraColors
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.jsonPrimitive

@Composable
fun ChatScreen(
    state: AuraUiState,
    onOpenDrawer: () -> Unit,
    onOpenPersonaSheet: () -> Unit,
    onOpenInbox: () -> Unit,
    onOpenAttachSheet: () -> Unit,
    onOpenVoice: () -> Unit,
    onSendMessage: (String) -> Unit,
    onSetDeliveryMode: (String) -> Unit,
    onCancelTurn: () -> Unit,
    onContinueCrossChannel: () -> Unit,
    onInspectApproval: (String) -> Unit,
    onAnswerClarification: (ClarificationView, String, String, String) -> Unit,
    onRemoveAttachment: (String) -> Unit,
) {
    val c = LocalAuraColors.current
    var draft by remember { mutableStateOf("") }
    var toolsExpanded by remember { mutableStateOf(false) }
    val listState = rememberLazyListState()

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

    LaunchedEffect(state.events.size, state.outbox.size, state.streamingBuffer.length) {
        val total = state.events.size + state.outbox.size + 3
        if (total > 0) {
            listState.animateScrollToItem(total.coerceAtLeast(0))
        }
    }

    Column(
        modifier = Modifier
            .fillMaxSize()
            .background(c.bg)
            .statusBarsPadding()
            .imePadding(),
    ) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .height(52.dp)
                .padding(horizontal = 8.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            IconButton(onClick = onOpenDrawer) {
                Icon(AuraIcons.Menu, contentDescription = "Menu", tint = c.ink2, modifier = Modifier.size(21.dp))
            }

            Row(
                modifier = Modifier
                    .clip(RoundedCornerShape(10.dp))
                    .clickable(onClick = onOpenPersonaSheet)
                    .padding(horizontal = 10.dp, vertical = 6.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                Box(
                    modifier = Modifier
                        .size(6.dp)
                        .clip(CircleShape)
                        .background(
                            if (state.connectionState == RealtimeConnectionState.CONNECTED) c.ok else c.warn,
                        ),
                )
                Text(
                    text = state.activePersona.replaceFirstChar { it.uppercase() },
                    style = MaterialTheme.typography.titleMedium,
                    color = c.ink,
                )
                Icon(
                    AuraIcons.ChevronDown,
                    contentDescription = "Switch persona",
                    tint = c.ink3,
                    modifier = Modifier.size(14.dp),
                )
            }

            Box {
                IconButton(onClick = onOpenInbox) {
                    Icon(AuraIcons.Shield, contentDescription = "Approvals", tint = c.ink2, modifier = Modifier.size(20.dp))
                }
                if (state.openApprovalsCount > 0) {
                    Box(
                        modifier = Modifier
                            .align(Alignment.TopEnd)
                            .padding(top = 6.dp, end = 6.dp)
                            .size(16.dp)
                            .clip(CircleShape)
                            .background(c.primaryBg),
                        contentAlignment = Alignment.Center,
                    ) {
                        Text(
                            text = state.openApprovalsCount.toString(),
                            color = c.primaryFg,
                            fontSize = 10.sp,
                            fontWeight = FontWeight.Bold,
                        )
                    }
                }
            }
        }

        if (state.connectionState == RealtimeConnectionState.DISCONNECTED) {
            StripBanner(
                text = "Offline — messages queue locally",
                actionLabel = null,
                warn = true,
                onAction = {},
            )
        }

        if (state.isReadOnlyCrossChannel) {
            StripBanner(
                text = "${state.activeSessionOrigin.replaceFirstChar { it.uppercase() }} session · read-only",
                actionLabel = "Continue in App",
                warn = false,
                onAction = onContinueCrossChannel,
            )
        }

        if (state.activeSessionTainted) {
            StripBanner(
                text = "Tainted session · untrusted content entered",
                actionLabel = null,
                warn = true,
                onAction = {},
            )
        }

        LazyColumn(
            state = listState,
            modifier = Modifier
                .weight(1f)
                .fillMaxWidth(),
            contentPadding = PaddingValues(horizontal = 20.dp, vertical = 18.dp),
            verticalArrangement = Arrangement.spacedBy(20.dp),
        ) {
            if (state.events.isEmpty() && state.outbox.isEmpty() && state.streamingBuffer.isEmpty()) {
                item(key = "empty") {
                    Column(
                        modifier = Modifier
                            .fillMaxWidth()
                            .padding(top = 80.dp),
                        horizontalAlignment = Alignment.Start,
                        verticalArrangement = Arrangement.spacedBy(8.dp),
                    ) {
                        Text(
                            text = "Aura",
                            style = MaterialTheme.typography.headlineSmall,
                            color = c.ink,
                        )
                        Text(
                            text = "Ready on ${state.activePersona}. History, approvals, and tools stay synchronized with your host.",
                            style = MaterialTheme.typography.bodyMedium,
                            color = c.ink3,
                        )
                    }
                }
            }

            items(items = state.events, key = { "${it.sessionId}:${it.sequence}:${it.id}" }) { ev ->
                EventItem(event = ev)
            }

            items(items = state.outbox, key = { it.idempotencyKey }) { item ->
                OutboxItem(message = item)
            }

            if (state.streamingBuffer.isNotBlank()) {
                item(key = "streaming") {
                    Text(
                        text = state.streamingBuffer,
                        style = MaterialTheme.typography.bodyLarge,
                        color = c.ink,
                    )
                }
            }

            if (state.turnRunning || state.activeToolSteps.isNotEmpty()) {
                item(key = "activity") {
                    ActivityTimelineRow(
                        steps = state.activeToolSteps,
                        expanded = toolsExpanded,
                        onToggle = { toolsExpanded = !toolsExpanded },
                        onStop = onCancelTurn,
                    )
                }
            }

            items(items = sessionApprovals, key = { "apr:${it.tokenId}" }) { card ->
                InlineApprovalBlock(card = card, onClick = { onInspectApproval(card.tokenId) })
            }

            items(items = sessionClarifications, key = { "clr:${it.tokenId}" }) { cl ->
                InlineClarificationBlock(card = cl, onAnswer = onAnswerClarification)
            }
        }

        if (!state.isReadOnlyCrossChannel) {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .background(c.bg)
                    .navigationBarsPadding()
                    .padding(horizontal = 14.dp, vertical = 10.dp),
                verticalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                AnimatedVisibility(visible = state.turnRunning) {
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .padding(horizontal = 4.dp),
                        horizontalArrangement = Arrangement.SpaceBetween,
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Text("Turn active", style = MaterialTheme.typography.labelMedium, color = c.ink3)
                        Row(
                            modifier = Modifier
                                .clip(RoundedCornerShape(8.dp))
                                .background(c.surface)
                                .border(1.dp, c.hairline, RoundedCornerShape(8.dp))
                                .padding(2.dp),
                            horizontalArrangement = Arrangement.spacedBy(2.dp),
                        ) {
                            listOf("steer", "queue", "interrupt").forEach { mode ->
                                val selected = state.deliveryMode.equals(mode, ignoreCase = true)
                                Box(
                                    modifier = Modifier
                                        .clip(RoundedCornerShape(6.dp))
                                        .background(if (selected) c.surface2 else c.bg.copy(alpha = 0f))
                                        .clickable { onSetDeliveryMode(mode) }
                                        .padding(horizontal = 8.dp, vertical = 4.dp),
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
                    }
                }

                if (state.pendingAttachments.isNotEmpty()) {
                    Row(
                        modifier = Modifier.fillMaxWidth(),
                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                    ) {
                        state.pendingAttachments.forEach { att ->
                            Row(
                                modifier = Modifier
                                    .clip(RoundedCornerShape(8.dp))
                                    .background(c.surface)
                                    .border(1.dp, c.hairline, RoundedCornerShape(8.dp))
                                    .clickable { onRemoveAttachment(att.artifactId) }
                                    .padding(horizontal = 8.dp, vertical = 4.dp),
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(4.dp),
                            ) {
                                Text(att.filename, style = MaterialTheme.typography.labelMedium, color = c.ink2, maxLines = 1, overflow = TextOverflow.Ellipsis)
                                Icon(AuraIcons.Close, contentDescription = "Remove", tint = c.ink3, modifier = Modifier.size(12.dp))
                            }
                        }
                    }
                }

                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(24.dp))
                        .background(c.surface)
                        .border(1.dp, c.hairlineStrong, RoundedCornerShape(24.dp))
                        .padding(horizontal = 6.dp, vertical = 5.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                    IconButton(onClick = onOpenAttachSheet, modifier = Modifier.size(36.dp)) {
                        Icon(AuraIcons.Plus, contentDescription = "Attach", tint = c.ink2, modifier = Modifier.size(19.dp))
                    }

                    Box(modifier = Modifier.weight(1f).padding(vertical = 6.dp)) {
                        if (draft.isEmpty()) {
                            Text("Message Aura", style = MaterialTheme.typography.bodyLarge, color = c.ink3)
                        }
                        BasicTextField(
                            value = draft,
                            onValueChange = { draft = it },
                            textStyle = MaterialTheme.typography.bodyLarge.copy(color = c.ink),
                            cursorBrush = SolidColor(c.ink),
                            maxLines = 5,
                            modifier = Modifier.fillMaxWidth(),
                        )
                    }

                    val canSend = draft.isNotBlank() || state.pendingAttachments.isNotEmpty()
                    if (canSend) {
                        Box(
                            modifier = Modifier
                                .size(36.dp)
                                .clip(CircleShape)
                                .background(c.primaryBg)
                                .clickable {
                                    val textToSend = draft
                                    draft = ""
                                    onSendMessage(textToSend)
                                },
                            contentAlignment = Alignment.Center,
                        ) {
                            Icon(AuraIcons.ArrowUp, contentDescription = "Send", tint = c.primaryFg, modifier = Modifier.size(17.dp))
                        }
                    } else {
                        IconButton(onClick = onOpenVoice, modifier = Modifier.size(36.dp)) {
                            Icon(AuraIcons.Waveform, contentDescription = "Voice", tint = c.ink2, modifier = Modifier.size(19.dp))
                        }
                    }
                }
            }
        }
    }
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
                Text(
                    text = actionLabel,
                    style = MaterialTheme.typography.labelMedium.copy(
                        fontWeight = FontWeight.SemiBold,
                        textDecoration = TextDecoration.Underline,
                    ),
                    color = c.ink,
                    modifier = Modifier.clickable(onClick = onAction).padding(start = 12.dp),
                )
            }
        }
        HorizontalDivider(color = c.hairline)
    }
}

@Composable
private fun EventItem(event: TurnEvent) {
    val c = LocalAuraColors.current
    val text = extractEventText(event)
    if (text.isBlank()) return
    val isUser = event.author.equals("user", ignoreCase = true) ||
        event.author.equals("owner", ignoreCase = true) ||
        event.kind == "turn.accepted"

    if (isUser) {
        Column(modifier = Modifier.fillMaxWidth(), horizontalAlignment = Alignment.End) {
            Box(
                modifier = Modifier
                    .widthIn(max = 310.dp)
                    .clip(RoundedCornerShape(topStart = 20.dp, topEnd = 20.dp, bottomStart = 20.dp, bottomEnd = 5.dp))
                    .background(c.bubbleUser)
                    .padding(horizontal = 15.dp, vertical = 11.dp),
            ) {
                Text(text = text, style = MaterialTheme.typography.bodyLarge, color = c.ink)
            }
        }
    } else {
        Column(modifier = Modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(8.dp)) {
            Text(text = text, style = MaterialTheme.typography.bodyLarge, color = c.ink)
        }
    }
}

@Composable
private fun OutboxItem(message: OutboxMessage) {
    val c = LocalAuraColors.current
    Column(
        modifier = Modifier.fillMaxWidth(),
        horizontalAlignment = Alignment.End,
        verticalArrangement = Arrangement.spacedBy(4.dp),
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
        Text(
            text = if (message.lastError != null) "Not sent yet · ${message.lastError}" else "Not sent yet · queued",
            style = MaterialTheme.typography.labelSmall,
            color = c.warn,
        )
    }
}

@Composable
private fun ActivityTimelineRow(
    steps: List<ActiveToolActivity>,
    expanded: Boolean,
    onToggle: () -> Unit,
    onStop: () -> Unit,
) {
    val c = LocalAuraColors.current
    val runningCount = steps.count { it.running }
    val summary = when {
        steps.isEmpty() -> "Working…"
        runningCount > 0 -> "${steps.lastOrNull { it.running }?.toolName ?: "Working"} · ${steps.size} steps"
        else -> "Completed ${steps.size} steps"
    }

    Column(modifier = Modifier.fillMaxWidth()) {
        HorizontalDivider(color = c.hairline)
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .clickable(onClick = onToggle)
                .padding(vertical = 11.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Row(
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(9.dp),
                modifier = Modifier.weight(1f),
            ) {
                Box(modifier = Modifier.size(6.dp).clip(CircleShape).background(c.ink))
                Text(summary, style = MaterialTheme.typography.bodyMedium, color = c.ink2, maxLines = 1, overflow = TextOverflow.Ellipsis)
            }
            Text(
                text = "Stop",
                style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                color = c.danger,
                modifier = Modifier.clickable(onClick = onStop).padding(horizontal = 6.dp, vertical = 2.dp),
            )
        }
        if (expanded && steps.isNotEmpty()) {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(start = 14.dp, bottom = 10.dp),
                verticalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                steps.forEach { step ->
                    Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.SpaceBetween) {
                        Text(step.toolName, fontFamily = FontFamily.Monospace, fontSize = 12.sp, color = c.ink)
                        Text(step.status, style = MaterialTheme.typography.labelSmall, color = c.ink3)
                    }
                }
            }
        }
        HorizontalDivider(color = c.hairline)
    }
}

@Composable
fun InlineApprovalBlock(
    card: ApprovalCardView,
    onClick: () -> Unit,
) {
    val c = LocalAuraColors.current
    val settled = card.state != "opening" && card.state != "pending"
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(14.dp))
            .background(c.surface)
            .border(1.dp, c.hairlineStrong, RoundedCornerShape(14.dp))
            .clickable(onClick = onClick)
            .padding(14.dp),
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.SpaceBetween) {
            val kicker = when {
                settled -> "${card.decision ?: card.state} · ${card.resolvedSurface ?: "synced"}"
                !card.taintSource.isNullOrBlank() -> "APPROVAL REQUIRED · TAINTED"
                else -> "APPROVAL REQUIRED"
            }
            Text(
                text = kicker.uppercase(),
                style = MaterialTheme.typography.labelSmall,
                color = if (settled) c.ok else c.warn,
            )
            Text(
                text = card.riskClass.replaceFirstChar { it.uppercase() },
                style = MaterialTheme.typography.labelSmall,
                color = if (card.riskClass == "destructive" || card.riskClass == "trust_grant") c.danger else c.ink3,
            )
        }

        Text(
            text = card.cardText.ifBlank { "${card.toolName}@${card.toolVersion}" },
            fontFamily = FontFamily.Monospace,
            fontSize = 12.sp,
            lineHeight = 18.sp,
            color = c.ink,
            maxLines = 3,
            overflow = TextOverflow.Ellipsis,
        )

        HorizontalDivider(color = c.hairline)
        Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.SpaceBetween) {
            Text(
                text = if (card.unlockRequired && !settled) "Biometric unlock required" else "Exact digest bound",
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

@Composable
private fun InlineClarificationBlock(
    card: ClarificationView,
    onAnswer: (ClarificationView, String, String, String) -> Unit,
) {
    val c = LocalAuraColors.current
    val q = card.questions.getOrNull(card.currentIndex) ?: card.questions.firstOrNull() ?: return
    Column(
        modifier = Modifier.fillMaxWidth(),
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Text(text = q.prompt, style = MaterialTheme.typography.bodyMedium, color = c.ink2)
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            q.options.take(3).forEach { opt ->
                Box(
                    modifier = Modifier
                        .clip(RoundedCornerShape(99.dp))
                        .border(1.dp, c.hairlineStrong, RoundedCornerShape(99.dp))
                        .clickable { onAnswer(card, q.id, q.prompt, opt.label) }
                        .padding(horizontal = 12.dp, vertical = 7.dp),
                ) {
                    Text(text = opt.label, style = MaterialTheme.typography.labelMedium, color = c.ink)
                }
            }
        }
    }
}

private fun extractEventText(event: TurnEvent): String {
    val obj = event.payload as? JsonObject ?: return ""
    return obj["text"]?.jsonPrimitive?.contentOrNull
        ?: obj["content"]?.jsonPrimitive?.contentOrNull
        ?: obj["message"]?.jsonPrimitive?.contentOrNull
        ?: obj["input_text"]?.jsonPrimitive?.contentOrNull
        ?: ""
}
