package dev.aura.mobile.ui.components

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
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Slider
import androidx.compose.material3.SliderDefaults
import androidx.compose.material3.Switch
import androidx.compose.material3.SwitchDefaults
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.zIndex
import dev.aura.mobile.protocol.A2UIBlueprint
import dev.aura.mobile.protocol.A2UINode
import dev.aura.mobile.protocol.AuraWireJson
import dev.aura.mobile.protocol.CanvasPanel
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.theme.AuraColors
import dev.aura.mobile.ui.theme.LocalAuraColors
import dev.aura.mobile.ui.theme.LocalAuraMonoFont
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.booleanOrNull
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.doubleOrNull
import kotlin.math.max
import kotlin.math.roundToInt

fun parseA2UIBlueprint(panel: CanvasPanel): A2UIBlueprint? {
    val raw = panel.blueprint ?: return null
    return runCatching {
        AuraWireJson.decodeFromJsonElement(A2UIBlueprint.serializer(), raw)
    }.getOrNull()
}

fun sortAndFilterTableRows(
    headers: List<String>,
    rows: List<List<String>>,
    filterQuery: String,
    sortColumnIndex: Int?,
    sortAscending: Boolean,
    filterColumns: List<String> = emptyList(),
): List<List<String>> {
    val q = filterQuery.trim().lowercase()
    val allowedIndices = if (filterColumns.isEmpty()) {
        headers.indices.toSet()
    } else {
        headers.mapIndexedNotNull { idx, h -> if (h in filterColumns) idx else null }.toSet()
    }
    val filtered = if (q.isEmpty()) {
        rows
    } else {
        rows.filter { row ->
            row.withIndex().any { (idx, cell) ->
                (allowedIndices.isEmpty() || idx in allowedIndices) && cell.lowercase().contains(q)
            }
        }
    }
    if (sortColumnIndex == null || sortColumnIndex !in headers.indices) {
        return filtered
    }
    return filtered.sortedWith { a, b ->
        val av = a.getOrNull(sortColumnIndex).orEmpty()
        val bv = b.getOrNull(sortColumnIndex).orEmpty()
        val an = av.toDoubleOrNull()
        val bn = bv.toDoubleOrNull()
        val cmp = if (an != null && bn != null) {
            an.compareTo(bn)
        } else {
            av.lowercase().compareTo(bv.lowercase())
        }
        if (sortAscending) cmp else -cmp
    }
}

fun snapSliderValue(raw: Double, min: Double?, max: Double?, step: Double?): Double {
    val lo = min ?: 0.0
    val hi = max ?: 100.0
    val clamped = raw.coerceIn(lo, hi)
    val effectiveStep = if (step != null && step > 0.0) step else 1.0
    val steps = ((clamped - lo) / effectiveStep).roundToInt()
    return (lo + steps * effectiveStep).coerceIn(lo, hi)
}

fun buildA2UIFormPayload(
    inputs: List<A2UINode>,
    values: Map<String, Any>,
): JsonObject {
    val entries = linkedMapOf<String, JsonElement>()
    for (node in inputs) {
        val name = node.name.trim()
        if (name.isEmpty() || A2UIAntiSpoofing.isForbiddenInputKind(node.inputKind)) continue
        val raw = values[name]
        when (node.inputKind.lowercase()) {
            "toggle" -> entries[name] = JsonPrimitive((raw as? Boolean) ?: false)
            "slider" -> {
                val snapped = snapSliderValue(
                    raw = (raw as? Number)?.toDouble() ?: node.min ?: 0.0,
                    min = node.min,
                    max = node.max,
                    step = node.step,
                )
                val asLong = snapped.toLong()
                entries[name] = if (snapped == asLong.toDouble()) JsonPrimitive(asLong) else JsonPrimitive(snapped)
            }
            "number" -> {
                val num = when (raw) {
                    is Number -> raw.toDouble()
                    is String -> raw.trim().toDoubleOrNull()
                    else -> null
                }
                if (num != null) {
                    entries[name] = JsonPrimitive(num)
                }
            }
            else -> {
                val str = raw?.toString().orEmpty()
                if (str.isNotEmpty() || node.required) {
                    entries[name] = JsonPrimitive(str)
                }
            }
        }
    }
    return JsonObject(entries)
}

@Composable
fun AgentPanelIsolatedContainer(
    panel: CanvasPanel,
    modifier: Modifier = Modifier,
    content: @Composable () -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    val shape = RoundedCornerShape(16.dp)
    val badgeLabel = if (panel.schemaVersion == "mcp_app.v1") "Agent Panel · Sandboxed MCP App" else "Agent Panel"

    Column(
        modifier = modifier
            .fillMaxWidth()
            .zIndex(CanvasChromeZLayer.AGENT_PANEL_Z_INDEX)
            .clip(shape)
            .background(c.surface)
            .border(1.dp, c.hairline, shape)
            .padding(14.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Row(
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(6.dp),
                modifier = Modifier
                    .clip(RoundedCornerShape(8.dp))
                    .background(c.surface2)
                    .border(1.dp, c.hairline, RoundedCornerShape(8.dp))
                    .padding(horizontal = 8.dp, vertical = 4.dp),
            ) {
                Icon(
                    imageVector = AuraIcons.Sparkles,
                    contentDescription = null,
                    tint = c.ink2,
                    modifier = Modifier.size(13.dp),
                )
                Text(
                    text = badgeLabel.uppercase(),
                    style = MaterialTheme.typography.labelSmall.copy(
                        fontFamily = mono,
                        fontSize = 10.sp,
                        letterSpacing = 0.6.sp,
                        fontWeight = FontWeight.SemiBold,
                    ),
                    color = c.ink2,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
            if (panel.tainted) {
                Box(
                    modifier = Modifier
                        .clip(RoundedCornerShape(8.dp))
                        .background(c.warnBg)
                        .padding(horizontal = 8.dp, vertical = 4.dp),
                ) {
                    Text(
                        text = "UNTRUSTED",
                        style = MaterialTheme.typography.labelSmall.copy(
                            fontFamily = mono,
                            fontSize = 10.sp,
                            fontWeight = FontWeight.SemiBold,
                            letterSpacing = 0.5.sp,
                        ),
                        color = c.warn,
                    )
                }
            }
        }
        content()
    }
}

@Composable
fun A2UIPanelContent(
    panel: CanvasPanel,
    busy: Boolean,
    onInteract: (panelVersion: Long, actionId: String, payload: JsonObject, bridgeNonce: String?) -> Unit,
    modifier: Modifier = Modifier,
) {
    val c = LocalAuraColors.current

    if (A2UIAntiSpoofing.isReservedIdentifier(panel.id) ||
        A2UIAntiSpoofing.isSpoofedTitle(panel.title) ||
        A2UIAntiSpoofing.isSpoofedTitle(panel.subtitle)
    ) {
        AgentPanelIsolatedContainer(panel = panel, modifier = modifier) {
            Text(
                text = "Blocked panel content: reserved security surface identifier.",
                style = MaterialTheme.typography.bodySmall,
                color = c.danger,
            )
        }
        return
    }

    AgentPanelIsolatedContainer(panel = panel, modifier = modifier) {
        when (panel.schemaVersion) {
            "mcp_app.v1" -> {
                val desc = panel.mcpApp
                if (desc == null) {
                    Text(
                        text = "Sandboxed MCP App descriptor unavailable.",
                        style = MaterialTheme.typography.bodySmall,
                        color = c.ink3,
                    )
                } else {
                    MCPAppWebView(
                        descriptor = desc,
                        onBridgeAction = { actionId, payload, bridgeNonce ->
                            onInteract(panel.version, actionId, payload, bridgeNonce)
                        },
                        modifier = Modifier
                            .fillMaxWidth()
                            .heightIn(min = 220.dp, max = 420.dp)
                            .clip(RoundedCornerShape(12.dp))
                            .border(1.dp, c.hairline, RoundedCornerShape(12.dp)),
                    )
                }
            }
            else -> {
                val blueprint = remember(panel.id, panel.version, panel.blueprint) {
                    parseA2UIBlueprint(panel)
                }
                if (blueprint == null) {
                    Text(
                        text = panel.subtitle.ifBlank { "Unable to render declarative panel." },
                        style = MaterialTheme.typography.bodySmall,
                        color = c.ink3,
                    )
                } else {
                    Column(
                        modifier = Modifier.fillMaxWidth(),
                        verticalArrangement = Arrangement.spacedBy(12.dp),
                    ) {
                        blueprint.effectiveRoots().forEach { node ->
                            A2UINodeRenderer(
                                node = node,
                                panelVersion = panel.version,
                                busy = busy,
                                c = c,
                                onInteract = { actionId, payload ->
                                    onInteract(panel.version, actionId, payload, null)
                                },
                            )
                        }
                    }
                }
            }
        }
    }
}

@Composable
private fun A2UINodeRenderer(
    node: A2UINode,
    panelVersion: Long,
    busy: Boolean,
    c: AuraColors,
    onInteract: (actionId: String, payload: JsonObject) -> Unit,
) {
    if (A2UIAntiSpoofing.isReservedIdentifier(node.id) || A2UIAntiSpoofing.isReservedIdentifier(node.actionId)) {
        return
    }
    if (A2UIAntiSpoofing.isSpoofedTitle(node.title) ||
        A2UIAntiSpoofing.isSpoofedTitle(node.label) ||
        A2UIAntiSpoofing.isSpoofedTitle(node.submitLabel) ||
        A2UIAntiSpoofing.isSpoofedTitle(node.text) ||
        A2UIAntiSpoofing.isSpoofedTitle(node.markdown)
    ) {
        return
    }

    when (node.type.lowercase()) {
        "container" -> {
            Column(
                modifier = Modifier.fillMaxWidth(),
                verticalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                if (node.title.isNotBlank()) {
                    Text(
                        text = node.title,
                        style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold),
                        color = c.ink,
                    )
                }
                if (node.direction.equals("horizontal", ignoreCase = true)) {
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .horizontalScroll(rememberScrollState()),
                        horizontalArrangement = Arrangement.spacedBy(10.dp),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        node.children.forEach { child ->
                            A2UINodeRenderer(child, panelVersion, busy, c, onInteract)
                        }
                    }
                } else {
                    node.children.forEach { child ->
                        A2UINodeRenderer(child, panelVersion, busy, c, onInteract)
                    }
                }
            }
        }
        "text" -> {
            val content = node.text.ifBlank { node.markdown }
            if (content.isNotBlank()) {
                Text(
                    text = content,
                    style = MaterialTheme.typography.bodyMedium,
                    color = if (node.tone.isNotBlank()) canvasToneColor(node.tone, c) else c.ink2,
                )
            }
        }
        "badge" -> {
            if (node.label.isNotBlank()) {
                Box(
                    modifier = Modifier
                        .clip(RoundedCornerShape(8.dp))
                        .background(canvasToneTintBg(node.tone, c))
                        .padding(horizontal = 9.dp, vertical = 4.dp),
                ) {
                    Text(
                        text = node.label,
                        style = MaterialTheme.typography.labelSmall.copy(fontWeight = FontWeight.SemiBold),
                        color = canvasToneColor(node.tone, c),
                    )
                }
            }
        }
        "table" -> A2UITableBlock(node = node, c = c)
        "chart" -> A2UIChartBlock(node = node, c = c)
        "form" -> A2UIFormBlock(node = node, busy = busy, c = c, onSubmit = onInteract)
        "action_button" -> A2UIActionButtonBlock(node = node, busy = busy, c = c, onClick = onInteract)
        else -> Unit
    }
}

@Composable
private fun A2UITableBlock(
    node: A2UINode,
    c: AuraColors,
) {
    val mono = LocalAuraMonoFont.current
    var filterQuery by remember(node.id, node.headers) { mutableStateOf("") }
    var sortColIndex by remember(node.id, node.headers) { mutableStateOf<Int?>(null) }
    var sortAsc by remember(node.id, node.headers) { mutableStateOf(true) }

    val visibleRows = remember(node.headers, node.rows, node.filterColumns, filterQuery, sortColIndex, sortAsc) {
        sortAndFilterTableRows(node.headers, node.rows, filterQuery, sortColIndex, sortAsc, node.filterColumns)
    }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(12.dp))
            .background(c.surface2)
            .border(1.dp, c.hairline, RoundedCornerShape(12.dp))
            .padding(10.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        if (node.caption.isNotBlank()) {
            Text(
                text = node.caption,
                style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                color = c.ink,
            )
        }
        if (node.filterable) {
            Box(
                modifier = Modifier
                    .fillMaxWidth()
                    .heightIn(min = 48.dp)
                    .clip(RoundedCornerShape(10.dp))
                    .background(c.surface)
                    .border(1.dp, c.hairline, RoundedCornerShape(10.dp))
                    .padding(horizontal = 12.dp, vertical = 10.dp),
                contentAlignment = Alignment.CenterStart,
            ) {
                if (filterQuery.isEmpty()) {
                    Text(
                        text = "Filter rows...",
                        style = MaterialTheme.typography.bodySmall,
                        color = c.ink3,
                    )
                }
                BasicTextField(
                    value = filterQuery,
                    onValueChange = { filterQuery = it },
                    singleLine = true,
                    textStyle = MaterialTheme.typography.bodySmall.copy(color = c.ink),
                    cursorBrush = SolidColor(c.ink),
                    modifier = Modifier.fillMaxWidth(),
                )
            }
        }
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .horizontalScroll(rememberScrollState()),
        ) {
            Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                Row(horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                    node.headers.forEachIndexed { idx, header ->
                        val isSortable = node.sortable && (node.sortColumns.isEmpty() || header in node.sortColumns)
                        Row(
                            modifier = Modifier
                                .widthIn(min = 84.dp)
                                .heightIn(min = 48.dp)
                                .let { m ->
                                    if (isSortable) {
                                        m.clickable(role = Role.Button) {
                                            if (sortColIndex == idx) {
                                                sortAsc = !sortAsc
                                            } else {
                                                sortColIndex = idx
                                                sortAsc = true
                                            }
                                        }
                                    } else {
                                        m
                                    }
                                }
                                .padding(horizontal = 4.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(4.dp),
                        ) {
                            Text(
                                text = header.uppercase(),
                                style = MaterialTheme.typography.labelSmall.copy(
                                    fontFamily = mono,
                                    fontWeight = FontWeight.SemiBold,
                                    letterSpacing = 0.4.sp,
                                ),
                                color = if (sortColIndex == idx) c.ink else c.ink3,
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis,
                            )
                            if (sortColIndex == idx) {
                                Icon(
                                    imageVector = if (sortAsc) AuraIcons.ChevronUp else AuraIcons.ChevronDown,
                                    contentDescription = if (sortAsc) "Sorted ascending" else "Sorted descending",
                                    tint = c.ink,
                                    modifier = Modifier.size(12.dp),
                                )
                            }
                        }
                    }
                }
                HorizontalDivider(color = c.hairline)
                visibleRows.forEach { row ->
                    Row(
                        horizontalArrangement = Arrangement.spacedBy(12.dp),
                        modifier = Modifier.padding(vertical = 4.dp),
                    ) {
                        node.headers.indices.forEach { idx ->
                            Text(
                                text = row.getOrNull(idx).orEmpty(),
                                style = MaterialTheme.typography.bodySmall.copy(
                                    fontFamily = mono,
                                    fontFeatureSettings = "tnum",
                                ),
                                color = c.ink,
                                modifier = Modifier
                                    .widthIn(min = 84.dp)
                                    .padding(horizontal = 4.dp),
                                maxLines = 2,
                                overflow = TextOverflow.Ellipsis,
                            )
                        }
                    }
                }
            }
        }
    }
}

@Composable
private fun A2UIChartBlock(
    node: A2UINode,
    c: AuraColors,
) {
    val mono = LocalAuraMonoFont.current
    val allSeries = node.series.filter { it.points.isNotEmpty() }
    if (allSeries.isEmpty()) return
    val points = allSeries.first().points
    val maxVal = max(1.0, allSeries.flatMap { it.points }.maxOf { kotlin.math.abs(it.value) })
    val palette = listOf(c.ink, c.ok, c.warn, c.danger, c.ink2)

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(12.dp))
            .background(c.surface2)
            .border(1.dp, c.hairline, RoundedCornerShape(12.dp))
            .padding(12.dp),
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        if (node.title.isNotBlank()) {
            Text(
                text = node.title,
                style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                color = c.ink,
            )
        }
        Canvas(
            modifier = Modifier
                .fillMaxWidth()
                .height(140.dp),
        ) {
            when (node.chartType.lowercase()) {
                "line" -> {
                    allSeries.forEachIndexed { sIdx, series ->
                        val seriesColor = palette[sIdx % palette.size]
                        val sPoints = series.points
                        val path = Path()
                        val stepX = if (sPoints.size > 1) size.width / (sPoints.size - 1) else size.width
                        sPoints.forEachIndexed { i, pt ->
                            val x = i * stepX
                            val y = size.height - ((pt.value / maxVal).toFloat().coerceIn(0f, 1f) * (size.height - 16f)) - 8f
                            if (i == 0) path.moveTo(x, y) else path.lineTo(x, y)
                            drawCircle(color = seriesColor, radius = 4.dp.toPx(), center = Offset(x, y))
                        }
                        drawPath(
                            path = path,
                            color = seriesColor,
                            style = Stroke(width = 2.dp.toPx(), cap = StrokeCap.Round),
                        )
                    }
                }
                "pie" -> {
                    val total = points.sumOf { max(0.0, it.value) }.coerceAtLeast(1.0)
                    val diameter = minOf(size.width, size.height) - 8f
                    val topLeft = Offset((size.width - diameter) / 2f, (size.height - diameter) / 2f)
                    var startAngle = -90f
                    points.forEachIndexed { idx, pt ->
                        val sweep = ((max(0.0, pt.value) / total) * 360.0).toFloat()
                        drawArc(
                            color = palette[idx % palette.size],
                            startAngle = startAngle,
                            sweepAngle = sweep,
                            useCenter = true,
                            topLeft = topLeft,
                            size = Size(diameter, diameter),
                        )
                        startAngle += sweep
                    }
                }
                else -> {
                    val slotWidth = size.width / points.size.coerceAtLeast(1)
                    val seriesCount = allSeries.size.coerceAtLeast(1)
                    val groupWidth = slotWidth * 0.72f
                    val barWidth = (groupWidth / seriesCount).coerceAtLeast(6f)
                    allSeries.forEachIndexed { sIdx, series ->
                        val seriesColor = palette[sIdx % palette.size]
                        series.points.forEachIndexed { idx, pt ->
                            val h = ((pt.value / maxVal).toFloat().coerceIn(0f, 1f) * (size.height - 8f)).coerceAtLeast(4f)
                            val groupStart = idx * slotWidth + (slotWidth - groupWidth) / 2f
                            val x = groupStart + sIdx * barWidth
                            drawRoundRect(
                                color = if (seriesCount == 1) palette[idx % palette.size] else seriesColor,
                                topLeft = Offset(x, size.height - h),
                                size = Size((barWidth - 2f).coerceAtLeast(4f), h),
                                cornerRadius = CornerRadius(6f, 6f),
                            )
                        }
                    }
                }
            }
        }
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .horizontalScroll(rememberScrollState()),
            horizontalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            points.forEachIndexed { idx, pt ->
                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(5.dp),
                ) {
                    Box(
                        modifier = Modifier
                            .size(8.dp)
                            .clip(CircleShape)
                            .background(palette[idx % palette.size]),
                    )
                    Text(
                        text = "${pt.label}: ${pt.value.roundToInt()}",
                        style = MaterialTheme.typography.labelSmall.copy(
                            fontFamily = mono,
                            fontFeatureSettings = "tnum",
                        ),
                        color = c.ink2,
                    )
                }
            }
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun A2UIFormBlock(
    node: A2UINode,
    busy: Boolean,
    c: AuraColors,
    onSubmit: (actionId: String, payload: JsonObject) -> Unit,
) {
    val mono = LocalAuraMonoFont.current
    val inputNodes = remember(node) { collectInputNodes(node.children) }
    val fieldValues = remember(node.actionId, inputNodes) {
        mutableStateMapOf<String, Any>().apply {
            for (input in inputNodes) {
                val name = input.name.trim()
                if (name.isEmpty()) continue
                val defPrim = input.defaultValue as? JsonPrimitive
                when (input.inputKind.lowercase()) {
                    "toggle" -> put(name, defPrim?.booleanOrNull ?: false)
                    "slider" -> put(name, defPrim?.doubleOrNull ?: input.min ?: 0.0)
                    "select" -> put(name, defPrim?.contentOrNull ?: input.options.firstOrNull()?.value.orEmpty())
                    else -> put(name, defPrim?.contentOrNull.orEmpty())
                }
            }
        }
    }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(12.dp))
            .background(c.surface2)
            .border(1.dp, c.hairline, RoundedCornerShape(12.dp))
            .padding(12.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        if (node.title.isNotBlank()) {
            Text(
                text = node.title,
                style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold),
                color = c.ink,
            )
        }
        node.children.filterNot { it.type.equals("input", ignoreCase = true) }.forEach { nonInput ->
            A2UINodeRenderer(
                node = nonInput,
                panelVersion = 1L,
                busy = busy,
                c = c,
                onInteract = onSubmit,
            )
        }
        inputNodes.forEach { input ->
            if (A2UIAntiSpoofing.isForbiddenInputKind(input.inputKind)) return@forEach
            val name = input.name.trim()
            if (name.isEmpty()) return@forEach
            when (input.inputKind.lowercase()) {
                "toggle" -> {
                    val checked = (fieldValues[name] as? Boolean) ?: false
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .heightIn(min = 48.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.SpaceBetween,
                    ) {
                        Text(
                            text = input.label,
                            style = MaterialTheme.typography.bodyMedium,
                            color = c.ink,
                        )
                        Switch(
                            checked = checked,
                            onCheckedChange = { fieldValues[name] = it },
                            enabled = !busy,
                            colors = SwitchDefaults.colors(
                                checkedThumbColor = c.surface,
                                checkedTrackColor = c.ink,
                            ),
                        )
                    }
                }
                "slider" -> {
                    val minV = (input.min ?: 0.0).toFloat()
                    val maxV = (input.max ?: 100.0).toFloat().coerceAtLeast(minV + 1f)
                    val cur = ((fieldValues[name] as? Number)?.toFloat() ?: minV).coerceIn(minV, maxV)
                    val steps = input.step?.takeIf { it > 0.0 }?.let { step ->
                        (((maxV - minV) / step).roundToInt() - 1).coerceAtLeast(0)
                    } ?: 0
                    Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            horizontalArrangement = Arrangement.SpaceBetween,
                        ) {
                            Text(
                                text = input.label,
                                style = MaterialTheme.typography.bodySmall.copy(fontWeight = FontWeight.Medium),
                                color = c.ink2,
                            )
                            Text(
                                text = snapSliderValue(cur.toDouble(), input.min, input.max, input.step).let { v ->
                                    val l = v.toLong()
                                    if (v == l.toDouble()) l.toString() else v.toString()
                                },
                                style = MaterialTheme.typography.labelMedium.copy(
                                    fontFamily = mono,
                                    fontFeatureSettings = "tnum",
                                ),
                                color = c.ink,
                            )
                        }
                        Slider(
                            value = cur,
                            onValueChange = { raw ->
                                fieldValues[name] = snapSliderValue(raw.toDouble(), input.min, input.max, input.step)
                            },
                            valueRange = minV..maxV,
                            steps = steps,
                            enabled = !busy,
                            colors = SliderDefaults.colors(
                                thumbColor = c.ink,
                                activeTrackColor = c.ink,
                            ),
                            modifier = Modifier.heightIn(min = 48.dp),
                        )
                    }
                }
                "select" -> {
                    val selected = fieldValues[name]?.toString().orEmpty()
                    Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                        Text(
                            text = input.label,
                            style = MaterialTheme.typography.bodySmall.copy(fontWeight = FontWeight.Medium),
                            color = c.ink2,
                        )
                        FlowRow(
                            horizontalArrangement = Arrangement.spacedBy(8.dp),
                            verticalArrangement = Arrangement.spacedBy(8.dp),
                        ) {
                            input.options.forEach { opt ->
                                val active = opt.value == selected
                                Box(
                                    modifier = Modifier
                                        .heightIn(min = 48.dp)
                                        .clip(RoundedCornerShape(10.dp))
                                        .background(if (active) c.ink else c.surface)
                                        .border(1.dp, if (active) c.ink else c.hairline, RoundedCornerShape(10.dp))
                                        .clickable(enabled = !busy, role = Role.RadioButton) {
                                            fieldValues[name] = opt.value
                                        }
                                        .padding(horizontal = 14.dp, vertical = 10.dp),
                                    contentAlignment = Alignment.Center,
                                ) {
                                    Text(
                                        text = opt.label,
                                        style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.Medium),
                                        color = if (active) c.surface else c.ink,
                                    )
                                }
                            }
                        }
                    }
                }
                else -> {
                    val curText = fieldValues[name]?.toString().orEmpty()
                    Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                        Text(
                            text = input.label,
                            style = MaterialTheme.typography.bodySmall.copy(fontWeight = FontWeight.Medium),
                            color = c.ink2,
                        )
                        Box(
                            modifier = Modifier
                                .fillMaxWidth()
                                .heightIn(min = 48.dp)
                                .clip(RoundedCornerShape(10.dp))
                                .background(c.surface)
                                .border(1.dp, c.hairline, RoundedCornerShape(10.dp))
                                .padding(horizontal = 12.dp, vertical = 12.dp),
                            contentAlignment = Alignment.CenterStart,
                        ) {
                            if (curText.isEmpty() && input.placeholder.isNotBlank()) {
                                Text(
                                    text = input.placeholder,
                                    style = MaterialTheme.typography.bodyMedium,
                                    color = c.ink3,
                                )
                            }
                            BasicTextField(
                                value = curText,
                                onValueChange = { fieldValues[name] = it },
                                enabled = !busy,
                                singleLine = true,
                                keyboardOptions = KeyboardOptions(
                                    keyboardType = if (input.inputKind.equals("number", ignoreCase = true)) {
                                        KeyboardType.Decimal
                                    } else {
                                        KeyboardType.Text
                                    },
                                ),
                                textStyle = MaterialTheme.typography.bodyMedium.copy(
                                    color = c.ink,
                                    fontFamily = if (input.inputKind.equals("number", ignoreCase = true) || input.inputKind.equals("date", ignoreCase = true)) {
                                        mono
                                    } else {
                                        MaterialTheme.typography.bodyMedium.fontFamily
                                    },
                                ),
                                cursorBrush = SolidColor(c.ink),
                                modifier = Modifier.fillMaxWidth(),
                            )
                        }
                    }
                }
            }
        }
        Box(
            modifier = Modifier
                .fillMaxWidth()
                .heightIn(min = 48.dp)
                .clip(RoundedCornerShape(12.dp))
                .background(if (busy) c.surface else c.ink)
                .clickable(enabled = !busy, role = Role.Button) {
                    val payload = buildA2UIFormPayload(inputNodes, fieldValues)
                    onSubmit(node.actionId, payload)
                }
                .padding(horizontal = 16.dp, vertical = 12.dp),
            contentAlignment = Alignment.Center,
        ) {
            Text(
                text = node.submitLabel.ifBlank { "Submit" },
                style = MaterialTheme.typography.labelLarge.copy(fontWeight = FontWeight.SemiBold),
                color = if (busy) c.ink3 else c.surface,
            )
        }
    }
}

@Composable
private fun A2UIActionButtonBlock(
    node: A2UINode,
    busy: Boolean,
    c: AuraColors,
    onClick: (actionId: String, payload: JsonObject) -> Unit,
) {
    val bg = when (node.style.lowercase()) {
        "danger" -> c.dangerBg
        "secondary" -> c.surface2
        else -> c.ink
    }
    val fg = when (node.style.lowercase()) {
        "danger" -> c.danger
        "secondary" -> c.ink
        else -> c.surface
    }
    Box(
        modifier = Modifier
            .fillMaxWidth()
            .heightIn(min = 48.dp)
            .clip(RoundedCornerShape(12.dp))
            .background(bg)
            .border(1.dp, c.hairline, RoundedCornerShape(12.dp))
            .clickable(enabled = !busy, role = Role.Button) {
                onClick(node.actionId, JsonObject(emptyMap()))
            }
            .padding(horizontal = 16.dp, vertical = 12.dp),
        contentAlignment = Alignment.Center,
    ) {
        Text(
            text = node.label,
            style = MaterialTheme.typography.labelLarge.copy(fontWeight = FontWeight.SemiBold),
            color = fg,
        )
    }
}

private fun collectInputNodes(nodes: List<A2UINode>): List<A2UINode> {
    val out = mutableListOf<A2UINode>()
    for (n in nodes) {
        if (n.type.equals("input", ignoreCase = true)) {
            out += n
        } else if (n.children.isNotEmpty()) {
            out += collectInputNodes(n.children)
        }
    }
    return out
}
