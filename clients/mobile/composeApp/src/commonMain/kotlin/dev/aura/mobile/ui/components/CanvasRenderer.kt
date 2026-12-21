package dev.aura.mobile.ui.components

import androidx.compose.animation.animateColorAsState
import androidx.compose.animation.core.FastOutSlowInEasing
import androidx.compose.animation.core.LinearEasing
import androidx.compose.animation.core.RepeatMode
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.animation.core.tween
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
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
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.hapticfeedback.HapticFeedbackType
import androidx.compose.ui.platform.LocalHapticFeedback
import androidx.compose.ui.platform.LocalUriHandler
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextDecoration
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.aura.mobile.protocol.CanvasComponent
import dev.aura.mobile.protocol.CanvasPanel
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.formatCanvasNumber
import dev.aura.mobile.ui.state.isSafeHttpUrl
import dev.aura.mobile.ui.state.resolveProgressPercent
import dev.aura.mobile.ui.theme.AuraColors
import dev.aura.mobile.ui.theme.LocalAuraColors
import kotlinx.serialization.json.JsonObject
import kotlin.math.roundToInt

fun canvasToneColor(tone: String, c: AuraColors): Color = when (tone.trim().lowercase()) {
    "ok" -> c.ok
    "warn" -> c.warn
    "danger" -> c.danger
    else -> c.ink
}

fun canvasToneTintBg(tone: String, c: AuraColors): Color = when (tone.trim().lowercase()) {
    "ok" -> c.ok.copy(alpha = if (c.isDark) 0.16f else 0.11f)
    "warn" -> c.warnBg
    "danger" -> c.dangerBg
    else -> c.surface2
}

fun canvasStatusColor(status: String, c: AuraColors): Color = when (status.trim().lowercase()) {
    "running", "success" -> c.ok
    "warning" -> c.warn
    "error" -> c.danger
    else -> c.ink
}

@Composable
fun CanvasStatusDot(
    status: String,
    modifier: Modifier = Modifier,
    sizeDp: Float = 7f,
) {
    val c = LocalAuraColors.current
    val color = canvasStatusColor(status, c)
    val isRunning = status.equals("running", ignoreCase = true)
    val alpha = if (isRunning) {
        val pulse = rememberInfiniteTransition(label = "canvas-status-pulse")
        val animated by pulse.animateFloat(
            initialValue = 0.32f,
            targetValue = 1f,
            animationSpec = infiniteRepeatable(
                animation = tween(durationMillis = 850, easing = LinearEasing),
                repeatMode = RepeatMode.Reverse,
            ),
            label = "canvas-status-pulse-alpha",
        )
        animated
    } else {
        1f
    }

    Box(
        modifier = modifier
            .size(sizeDp.dp)
            .alpha(alpha)
            .clip(CircleShape)
            .background(color),
    )
}

@Composable
fun CanvasPanelContent(
    panel: CanvasPanel,
    busy: Boolean,
    onToggleChecklist: (checklistId: String, itemId: String, checked: Boolean) -> Unit,
    onTriggerPrompt: (buttonId: String) -> Unit,
    onDismissPanel: () -> Unit,
    onCopyText: (String) -> Unit,
    onInteract: (panelVersion: Long, actionId: String, payload: JsonObject, bridgeNonce: String?) -> Unit = { _, _, _, _ -> },
    modifier: Modifier = Modifier,
) {
    if (panel.schemaVersion == "a2ui.v1" || panel.schemaVersion == "mcp_app.v1") {
        A2UIPanelContent(
            panel = panel,
            busy = busy,
            onInteract = onInteract,
            modifier = modifier,
        )
        return
    }
    val c = LocalAuraColors.current

    Column(
        modifier = modifier.fillMaxWidth(),
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        if (panel.components.isEmpty()) {
            Text(
                text = panel.subtitle.ifBlank { "No content yet." },
                style = MaterialTheme.typography.bodyMedium,
                color = c.ink3,
            )
            return@Column
        }

        panel.components.forEach { component ->
            when (component) {
                is CanvasComponent.MetricRow -> CanvasMetricRowBlock(component = component, c = c)
                is CanvasComponent.Progress -> CanvasProgressBlock(component = component, c = c)
                is CanvasComponent.Checklist -> CanvasChecklistBlock(
                    component = component,
                    busy = busy,
                    c = c,
                    onToggle = onToggleChecklist,
                )
                is CanvasComponent.KeyValue -> CanvasKeyValueBlock(component = component, c = c)
                is CanvasComponent.Table -> CanvasTableBlock(component = component, c = c)
                is CanvasComponent.Callout -> CanvasCalloutBlock(component = component, c = c)
                is CanvasComponent.Text -> CanvasTextBlock(component = component, onCopyText = onCopyText)
                CanvasComponent.Divider -> HorizontalDivider(
                    color = c.hairline,
                    modifier = Modifier
                        .fillMaxWidth()
                        .padding(vertical = 2.dp),
                )
                is CanvasComponent.Actions -> CanvasActionsBlock(
                    component = component,
                    busy = busy,
                    c = c,
                    onTriggerPrompt = onTriggerPrompt,
                    onDismissPanel = onDismissPanel,
                )
                is CanvasComponent.Unknown -> Unit
            }
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun CanvasMetricRowBlock(
    component: CanvasComponent.MetricRow,
    c: AuraColors,
) {
    if (component.items.isEmpty()) return
    FlowRow(
        modifier = Modifier.fillMaxWidth(),
        horizontalArrangement = Arrangement.spacedBy(8.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        component.items.forEach { item ->
            val cardShape = RoundedCornerShape(12.dp)
            Column(
                modifier = Modifier
                    .weight(1f)
                    .widthIn(min = 120.dp)
                    .clip(cardShape)
                    .background(c.surface)
                    .border(1.dp, c.hairline, cardShape)
                    .padding(horizontal = 11.dp, vertical = 10.dp),
                verticalArrangement = Arrangement.spacedBy(4.dp),
            ) {
                if (item.label.isNotBlank()) {
                    Text(
                        text = item.label.uppercase(),
                        style = MaterialTheme.typography.labelSmall.copy(
                            fontSize = 10.sp,
                            letterSpacing = 0.6.sp,
                            fontWeight = FontWeight.SemiBold,
                        ),
                        color = c.ink3,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                }
                Text(
                    text = item.value,
                    style = MaterialTheme.typography.titleMedium.copy(
                        fontSize = 18.sp,
                        lineHeight = 22.sp,
                        fontWeight = FontWeight.SemiBold,
                        letterSpacing = (-0.3).sp,
                        fontFeatureSettings = "tnum",
                    ),
                    color = c.ink,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
                if (item.delta.isNotBlank()) {
                    val deltaColor = if (item.tone.isBlank() || item.tone.equals("neutral", ignoreCase = true)) {
                        c.ink2
                    } else {
                        canvasToneColor(item.tone, c)
                    }
                    Box(
                        modifier = Modifier
                            .clip(RoundedCornerShape(6.dp))
                            .background(canvasToneTintBg(item.tone, c))
                            .padding(horizontal = 6.dp, vertical = 2.dp),
                    ) {
                        Text(
                            text = item.delta,
                            style = MaterialTheme.typography.labelSmall.copy(
                                fontSize = 10.5.sp,
                                fontWeight = FontWeight.Medium,
                                fontFeatureSettings = "tnum",
                            ),
                            color = deltaColor,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                        )
                    }
                }
            }
        }
    }
}

@Composable
private fun CanvasProgressBlock(
    component: CanvasComponent.Progress,
    c: AuraColors,
) {
    val pct = remember(component) { resolveProgressPercent(component) }
    val targetFraction = if (component.indeterminate) 0f else ((pct ?: 0.0) / 100.0).toFloat().coerceIn(0f, 1f)
    val animatedFraction by animateFloatAsState(
        targetValue = targetFraction,
        animationSpec = tween(durationMillis = 280, easing = FastOutSlowInEasing),
        label = "canvas-progress-fraction",
    )

    val fillColor = if (component.tone.isBlank() || component.tone.equals("neutral", ignoreCase = true)) {
        c.primaryBg
    } else {
        canvasToneColor(component.tone, c)
    }

    val readout = remember(component, pct) {
        when {
            component.indeterminate -> "Running"
            component.current != null && component.total != null && component.total > 0.0 && pct != null ->
                "${formatCanvasNumber(component.current)}/${formatCanvasNumber(component.total)} · ${pct.roundToInt()}%"
            component.current != null && component.total != null && component.total > 0.0 ->
                "${formatCanvasNumber(component.current)}/${formatCanvasNumber(component.total)}"
            pct != null -> "${pct.roundToInt()}%"
            else -> ""
        }
    }

    Column(
        modifier = Modifier.fillMaxWidth(),
        verticalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        if (component.label.isNotBlank() || readout.isNotBlank()) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Text(
                    text = component.label,
                    style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.Medium),
                    color = c.ink,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f),
                )
                if (readout.isNotBlank()) {
                    Text(
                        text = readout,
                        fontFamily = FontFamily.Monospace,
                        fontSize = 12.sp,
                        color = c.ink2,
                        style = MaterialTheme.typography.labelMedium.copy(fontFeatureSettings = "tnum"),
                    )
                }
            }
        }

        if (component.indeterminate) {
            IndeterminateProgressBar(
                trackColor = c.surface2,
                fillColor = fillColor,
                modifier = Modifier
                    .fillMaxWidth()
                    .height(6.dp),
            )
        } else {
            Box(
                modifier = Modifier
                    .fillMaxWidth()
                    .height(6.dp)
                    .clip(RoundedCornerShape(99.dp))
                    .background(c.surface2),
            ) {
                if (animatedFraction > 0f) {
                    Box(
                        modifier = Modifier
                            .fillMaxHeight()
                            .fillMaxWidth(animatedFraction)
                            .clip(RoundedCornerShape(99.dp))
                            .background(fillColor),
                    )
                }
            }
        }

        if (component.detail.isNotBlank()) {
            Text(
                text = component.detail,
                style = MaterialTheme.typography.labelMedium,
                color = c.ink3,
            )
        }
    }
}

@Composable
fun IndeterminateProgressBar(
    trackColor: Color,
    fillColor: Color,
    modifier: Modifier = Modifier,
) {
    val reducedMotion = rememberReducedMotionEnabled()
    if (reducedMotion) {
        Canvas(
            modifier = modifier.clip(RoundedCornerShape(99.dp)),
        ) {
            val radius = CornerRadius(size.height / 2f, size.height / 2f)
            drawRoundRect(
                color = trackColor,
                topLeft = Offset.Zero,
                size = size,
                cornerRadius = radius,
            )
            val segWidth = size.width * 0.36f
            drawRoundRect(
                color = fillColor,
                topLeft = Offset((size.width - segWidth) * 0.5f, 0f),
                size = Size(segWidth, size.height),
                cornerRadius = radius,
            )
        }
        return
    }

    val transition = rememberInfiniteTransition(label = "canvas-indeterminate")
    val phase by transition.animateFloat(
        initialValue = -0.35f,
        targetValue = 1.0f,
        animationSpec = infiniteRepeatable(
            animation = tween(durationMillis = 1_350, easing = FastOutSlowInEasing),
            repeatMode = RepeatMode.Restart,
        ),
        label = "canvas-indeterminate-phase",
    )

    Canvas(
        modifier = modifier.clip(RoundedCornerShape(99.dp)),
    ) {
        val radius = CornerRadius(size.height / 2f, size.height / 2f)
        drawRoundRect(
            color = trackColor,
            topLeft = Offset.Zero,
            size = size,
            cornerRadius = radius,
        )
        val segWidth = size.width * 0.36f
        val startX = (phase * size.width).coerceAtLeast(0f)
        val endX = (phase * size.width + segWidth).coerceAtMost(size.width)
        val clampedWidth = (endX - startX).coerceAtLeast(0f)
        if (clampedWidth > 0f) {
            drawRoundRect(
                color = fillColor,
                topLeft = Offset(startX, 0f),
                size = Size(clampedWidth, size.height),
                cornerRadius = radius,
            )
        }
    }
}

@Composable
private fun CanvasChecklistBlock(
    component: CanvasComponent.Checklist,
    busy: Boolean,
    c: AuraColors,
    onToggle: (checklistId: String, itemId: String, checked: Boolean) -> Unit,
) {
    if (component.items.isEmpty()) return
    val haptics = LocalHapticFeedback.current
    val doneCount = remember(component.items) { component.items.count { it.checked } }
    val totalCount = component.items.size

    Column(
        modifier = Modifier.fillMaxWidth(),
        verticalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 2.dp),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Text(
                text = component.title.ifBlank { "Checklist" }.uppercase(),
                style = MaterialTheme.typography.labelSmall.copy(
                    letterSpacing = 0.6.sp,
                    fontWeight = FontWeight.SemiBold,
                ),
                color = c.ink3,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            Text(
                text = "$doneCount/$totalCount",
                fontFamily = FontFamily.Monospace,
                fontSize = 11.5.sp,
                color = if (doneCount == totalCount) c.ok else c.ink3,
                style = MaterialTheme.typography.labelSmall.copy(fontFeatureSettings = "tnum"),
            )
        }

        val containerShape = RoundedCornerShape(14.dp)
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .clip(containerShape)
                .background(c.surface)
                .border(1.dp, c.hairline, containerShape),
        ) {
            component.items.forEachIndexed { index, item ->
                if (index > 0) {
                    HorizontalDivider(color = c.hairline)
                }
                val canToggle = component.interactive && !busy
                val isRunning = !item.checked && item.status.equals("running", ignoreCase = true)
                val isBlocked = !item.checked && item.status.equals("blocked", ignoreCase = true)

                val boxBg by animateColorAsState(
                    targetValue = if (item.checked) c.primaryBg else Color.Transparent,
                    animationSpec = tween(160),
                    label = "canvas-check-bg",
                )
                val boxBorder by animateColorAsState(
                    targetValue = when {
                        item.checked -> c.primaryBg
                        isBlocked -> c.danger
                        isRunning -> c.ok
                        else -> c.hairlineStrong
                    },
                    animationSpec = tween(160),
                    label = "canvas-check-border",
                )

                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clickable(enabled = canToggle) {
                            haptics.performHapticFeedback(HapticFeedbackType.TextHandleMove)
                            onToggle(component.id, item.id, !item.checked)
                        }
                        .padding(horizontal = 13.dp, vertical = 11.dp),
                    verticalAlignment = Alignment.Top,
                    horizontalArrangement = Arrangement.spacedBy(11.dp),
                ) {
                    Box(
                        modifier = Modifier
                            .padding(top = 1.dp)
                            .size(20.dp)
                            .clip(RoundedCornerShape(6.dp))
                            .background(boxBg)
                            .border(1.5.dp, boxBorder, RoundedCornerShape(6.dp)),
                        contentAlignment = Alignment.Center,
                    ) {
                        when {
                            item.checked -> Icon(
                                imageVector = AuraIcons.Check,
                                contentDescription = "Checked",
                                tint = c.primaryFg,
                                modifier = Modifier.size(13.dp),
                            )
                            isRunning -> CanvasStatusDot(status = "running", sizeDp = 6f)
                            isBlocked -> Box(
                                modifier = Modifier
                                    .size(6.dp)
                                    .clip(CircleShape)
                                    .background(c.danger),
                            )
                        }
                    }

                    Column(
                        modifier = Modifier.weight(1f),
                        verticalArrangement = Arrangement.spacedBy(2.dp),
                    ) {
                        Text(
                            text = item.label,
                            style = MaterialTheme.typography.bodyMedium.copy(
                                fontWeight = if (item.checked) FontWeight.Normal else FontWeight.Medium,
                                textDecoration = if (item.checked) TextDecoration.LineThrough else TextDecoration.None,
                            ),
                            color = if (item.checked) c.ink3 else c.ink,
                        )
                        if (item.detail.isNotBlank()) {
                            Text(
                                text = item.detail,
                                style = MaterialTheme.typography.labelMedium,
                                color = c.ink3,
                            )
                        }
                    }

                    if (isRunning || isBlocked) {
                        val badgeColor = if (isBlocked) c.danger else c.ok
                        val badgeBg = if (isBlocked) c.dangerBg else canvasToneTintBg("ok", c)
                        Box(
                            modifier = Modifier
                                .clip(RoundedCornerShape(6.dp))
                                .background(badgeBg)
                                .padding(horizontal = 6.dp, vertical = 2.dp),
                        ) {
                            Text(
                                text = if (isBlocked) "Blocked" else "Running",
                                style = MaterialTheme.typography.labelSmall.copy(fontSize = 10.sp),
                                color = badgeColor,
                            )
                        }
                    }
                }
            }
        }
    }
}

@Composable
private fun CanvasKeyValueBlock(
    component: CanvasComponent.KeyValue,
    c: AuraColors,
) {
    if (component.rows.isEmpty()) return
    val shape = RoundedCornerShape(12.dp)
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(shape)
            .background(c.surface)
            .border(1.dp, c.hairline, shape),
    ) {
        component.rows.forEachIndexed { idx, row ->
            if (idx > 0) {
                HorizontalDivider(color = c.hairline)
            }
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(horizontal = 13.dp, vertical = 9.dp),
                horizontalArrangement = Arrangement.spacedBy(12.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Text(
                    text = row.key,
                    style = MaterialTheme.typography.labelMedium,
                    color = c.ink3,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
                Text(
                    text = row.value,
                    style = MaterialTheme.typography.bodyMedium.copy(
                        fontFamily = if (row.mono) FontFamily.Monospace else FontFamily.SansSerif,
                        fontSize = if (row.mono) 12.5.sp else 13.5.sp,
                        fontWeight = FontWeight.Medium,
                    ),
                    color = if (row.tone.isBlank() || row.tone.equals("neutral", ignoreCase = true)) {
                        c.ink
                    } else {
                        canvasToneColor(row.tone, c)
                    },
                    textAlign = TextAlign.End,
                    modifier = Modifier.weight(1f),
                )
            }
        }
    }
}

@Composable
private fun CanvasTableBlock(
    component: CanvasComponent.Table,
    c: AuraColors,
) {
    val colCount = maxOf(component.headers.size, component.rows.maxOfOrNull { it.size } ?: 0)
    if (colCount == 0) return

    val colWidths = remember(component.headers, component.rows, colCount) {
        List(colCount) { col ->
            val headerLen = component.headers.getOrNull(col)?.trim()?.length ?: 0
            val maxRowLen = component.rows.maxOfOrNull { row ->
                row.getOrNull(col)?.trim()?.length ?: 0
            } ?: 0
            val chars = maxOf(headerLen, maxRowLen).coerceIn(8, 28)
            (chars * 8 + 28).dp
        }
    }

    val tableShape = RoundedCornerShape(12.dp)
    Column(
        modifier = Modifier.fillMaxWidth(),
        verticalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        if (component.caption.isNotBlank()) {
            Text(
                text = component.caption.uppercase(),
                style = MaterialTheme.typography.labelSmall.copy(
                    letterSpacing = 0.6.sp,
                    fontWeight = FontWeight.SemiBold,
                ),
                color = c.ink3,
                modifier = Modifier.padding(horizontal = 2.dp),
            )
        }

        Box(
            modifier = Modifier
                .fillMaxWidth()
                .clip(tableShape)
                .background(c.surface)
                .border(1.dp, c.hairline, tableShape)
                .horizontalScroll(rememberScrollState()),
        ) {
            Column(modifier = Modifier.width(IntrinsicSize.Max)) {
                if (component.headers.isNotEmpty()) {
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .background(c.surface2),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        for (colIdx in 0 until colCount) {
                            Text(
                                text = component.headers.getOrNull(colIdx).orEmpty(),
                                style = MaterialTheme.typography.labelMedium.copy(
                                    fontWeight = FontWeight.SemiBold,
                                ),
                                color = c.ink,
                                modifier = Modifier
                                    .width(colWidths[colIdx])
                                    .padding(horizontal = 12.dp, vertical = 9.dp),
                            )
                        }
                    }
                }
                component.rows.forEachIndexed { rowIdx, row ->
                    if (component.headers.isNotEmpty() || rowIdx > 0) {
                        HorizontalDivider(color = c.hairline)
                    }
                    Row(
                        modifier = Modifier.fillMaxWidth(),
                        verticalAlignment = Alignment.Top,
                    ) {
                        for (colIdx in 0 until colCount) {
                            Text(
                                text = row.getOrNull(colIdx).orEmpty(),
                                style = MaterialTheme.typography.bodyMedium,
                                color = c.ink,
                                modifier = Modifier
                                    .width(colWidths[colIdx])
                                    .padding(horizontal = 12.dp, vertical = 8.dp),
                            )
                        }
                    }
                }
            }
        }
    }
}

@Composable
private fun CanvasCalloutBlock(
    component: CanvasComponent.Callout,
    c: AuraColors,
) {
    if (component.title.isBlank() && component.body.isBlank()) return
    val tone = component.tone.trim().lowercase()
    val barColor = when (tone) {
        "ok" -> c.ok
        "warn" -> c.warn
        "danger" -> c.danger
        else -> c.hairlineStrong
    }
    val bgColor = when (tone) {
        "ok" -> c.ok.copy(alpha = if (c.isDark) 0.12f else 0.08f)
        "warn" -> c.warnBg
        "danger" -> c.dangerBg
        else -> c.surface
    }
    val titleColor = when (tone) {
        "ok" -> c.ok
        "warn" -> c.warn
        "danger" -> c.danger
        else -> c.ink
    }

    Box(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(topStart = 4.dp, bottomStart = 4.dp, topEnd = 10.dp, bottomEnd = 10.dp))
            .background(bgColor)
            .drawBehind {
                val barPx = 3.dp.toPx()
                drawLine(
                    color = barColor,
                    start = Offset(barPx / 2f, 0f),
                    end = Offset(barPx / 2f, size.height),
                    strokeWidth = barPx,
                )
            }
            .padding(start = 14.dp, end = 12.dp, top = 10.dp, bottom = 10.dp),
    ) {
        Column(verticalArrangement = Arrangement.spacedBy(3.dp)) {
            if (component.title.isNotBlank()) {
                Text(
                    text = component.title,
                    style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                    color = titleColor,
                )
            }
            if (component.body.isNotBlank()) {
                Text(
                    text = component.body,
                    style = MaterialTheme.typography.bodyMedium,
                    color = c.ink,
                )
            }
        }
    }
}

@Composable
private fun CanvasTextBlock(
    component: CanvasComponent.Text,
    onCopyText: (String) -> Unit,
) {
    if (component.markdown.isBlank()) return
    MarkdownContent(
        text = component.markdown,
        onCopyCode = onCopyText,
    )
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun CanvasActionsBlock(
    component: CanvasComponent.Actions,
    busy: Boolean,
    c: AuraColors,
    onTriggerPrompt: (buttonId: String) -> Unit,
    onDismissPanel: () -> Unit,
) {
    if (component.buttons.isEmpty()) return
    val haptics = LocalHapticFeedback.current
    val uriHandler = LocalUriHandler.current

    FlowRow(
        modifier = Modifier.fillMaxWidth(),
        horizontalArrangement = Arrangement.spacedBy(8.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        component.buttons.forEach { button ->
            val style = button.style.trim().lowercase()
            val shape = RoundedCornerShape(11.dp)
            val bgColor = when (style) {
                "primary" -> c.primaryBg
                "danger" -> c.dangerBg
                else -> c.surface2
            }
            val fgColor = when (style) {
                "primary" -> c.primaryFg
                "danger" -> c.danger
                else -> c.ink
            }
            val borderColor = when (style) {
                "primary" -> Color.Transparent
                "danger" -> c.danger.copy(alpha = 0.35f)
                else -> c.hairlineStrong
            }

            Box(
                modifier = Modifier
                    .alpha(if (busy) 0.55f else 1f)
                    .clip(shape)
                    .background(bgColor)
                    .then(
                        if (borderColor != Color.Transparent) {
                            Modifier.border(1.dp, borderColor, shape)
                        } else {
                            Modifier
                        },
                    )
                    .clickable(enabled = !busy) {
                        haptics.performHapticFeedback(HapticFeedbackType.TextHandleMove)
                        when (button.actionType.trim().lowercase()) {
                            "prompt" -> onTriggerPrompt(button.id)
                            "open_url" -> if (isSafeHttpUrl(button.url)) {
                                runCatching { uriHandler.openUri(button.url.trim()) }
                            }
                            "dismiss" -> onDismissPanel()
                        }
                    }
                    .padding(horizontal = 14.dp, vertical = 10.dp),
                contentAlignment = Alignment.Center,
            ) {
                Text(
                    text = button.label,
                    style = MaterialTheme.typography.labelMedium.copy(
                        fontSize = 13.sp,
                        fontWeight = FontWeight.SemiBold,
                    ),
                    color = fgColor,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
        }
    }
}
