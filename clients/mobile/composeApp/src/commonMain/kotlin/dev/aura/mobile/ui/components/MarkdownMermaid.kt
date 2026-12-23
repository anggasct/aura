package dev.aura.mobile.ui.components

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.selection.DisableSelection
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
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
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.PathEffect
import androidx.compose.ui.hapticfeedback.HapticFeedbackType
import androidx.compose.ui.platform.LocalHapticFeedback
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.theme.AuraColors
import dev.aura.mobile.ui.theme.AuraTouchTarget
import kotlinx.coroutines.delay
import kotlin.math.roundToInt

enum class MobileFlowDirection { TD, TB, BT, LR, RL }
enum class MobileNodeShape { RECT, ROUND, DIAMOND, CIRCLE, STADIUM }
enum class MobileEdgeStyle { SOLID, DASHED, THICK }

data class MobileFlowNode(val id: String, val label: String, val shape: MobileNodeShape)
data class MobileFlowEdge(val from: String, val to: String, val label: String?, val style: MobileEdgeStyle)
data class MobileSeqParticipant(val id: String, val label: String)
data class MobileSeqMessage(val from: String, val to: String, val label: String, val dashed: Boolean)
data class MobilePieSlice(val label: String, val value: Double)

sealed interface MobileMermaidDiagram {
    val kindLabel: String

    data class Flowchart(
        val direction: MobileFlowDirection,
        val nodes: List<MobileFlowNode>,
        val edges: List<MobileFlowEdge>,
    ) : MobileMermaidDiagram {
        override val kindLabel: String = "Flowchart"
    }

    data class Sequence(
        val participants: List<MobileSeqParticipant>,
        val messages: List<MobileSeqMessage>,
    ) : MobileMermaidDiagram {
        override val kindLabel: String = "Sequence Diagram"
    }

    data class State(
        val nodes: List<MobileFlowNode>,
        val edges: List<MobileFlowEdge>,
    ) : MobileMermaidDiagram {
        override val kindLabel: String = "State Diagram"
    }

    data class Pie(
        val title: String?,
        val showData: Boolean,
        val slices: List<MobilePieSlice>,
    ) : MobileMermaidDiagram {
        override val kindLabel: String = "Pie Chart"
    }
}

sealed interface MobileMermaidResult {
    data class Parsed(val diagram: MobileMermaidDiagram) : MobileMermaidResult
    data class Unsupported(val reason: String) : MobileMermaidResult
}

private const val MAX_MERMAID_LINES = 250
private const val MAX_MERMAID_NODES = 80
private const val MAX_MERMAID_EDGES = 160

private fun unquoteMermaid(raw: String): String {
    val t = raw.trim()
    return if ((t.startsWith("\"") && t.endsWith("\"")) || (t.startsWith("'") && t.endsWith("'"))) {
        t.substring(1, t.length - 1).trim()
    } else {
        t
    }
}

private val StadiumRe = Regex("^([A-Za-z0-9_.-]+)\\(\\[([^\\]]+)]\\)$")
private val CircleRe = Regex("^([A-Za-z0-9_.-]+)\\(\\(([^)]+)\\)\\)$")
private val DiamondRe = Regex("^([A-Za-z0-9_.-]+)\\{([^}]+)}$")
private val RoundRe = Regex("^([A-Za-z0-9_.-]+)\\(([^)]+)\\)$")
private val RectRe = Regex("^([A-Za-z0-9_.-]+)\\[([^\\]]+)]$")
private val BareNodeRe = Regex("^([A-Za-z0-9_.-]+)$")

private fun parseMobileNodeToken(token: String): MobileFlowNode? {
    val t = token.trim()
    if (t.isEmpty()) return null
    StadiumRe.matchEntire(t)?.let { return MobileFlowNode(it.groupValues[1], unquoteMermaid(it.groupValues[2]), MobileNodeShape.STADIUM) }
    CircleRe.matchEntire(t)?.let { return MobileFlowNode(it.groupValues[1], unquoteMermaid(it.groupValues[2]), MobileNodeShape.CIRCLE) }
    DiamondRe.matchEntire(t)?.let { return MobileFlowNode(it.groupValues[1], unquoteMermaid(it.groupValues[2]), MobileNodeShape.DIAMOND) }
    RoundRe.matchEntire(t)?.let { return MobileFlowNode(it.groupValues[1], unquoteMermaid(it.groupValues[2]), MobileNodeShape.ROUND) }
    RectRe.matchEntire(t)?.let { return MobileFlowNode(it.groupValues[1], unquoteMermaid(it.groupValues[2]), MobileNodeShape.RECT) }
    BareNodeRe.matchEntire(t)?.let { return MobileFlowNode(it.groupValues[1], it.groupValues[1], MobileNodeShape.RECT) }
    return null
}

private val LabeledEdgeRe = Regex("^(.+?)\\s*(-->|-\\.->|==>)\\s*\\|([^|]+)\\|\\s*(.+)$")
private val InlineLabelEdgeRe = Regex("^(.+?)\\s*--\\s+([^->=]+?)\\s+(-->|==>)\\s*(.+)$")
private val PlainEdgeRe = Regex("^(.+?)\\s*(-->|-\\.->|==>|---)\\s*(.+)$")
private val FlowDirRe = Regex("^(?:flowchart|graph)\\s+(TD|TB|BT|LR|RL)\\b", RegexOption.IGNORE_CASE)
private val FlowSkipRe = Regex("^(?:subgraph|end|classDef|class|style|linkStyle|click|direction)\\b", RegexOption.IGNORE_CASE)

private fun parseMobileFlowchart(header: String, body: List<String>): MobileMermaidResult {
    val dirStr = FlowDirRe.find(header)?.groupValues?.getOrNull(1)?.uppercase() ?: "TD"
    val direction = runCatching { MobileFlowDirection.valueOf(dirStr) }.getOrDefault(MobileFlowDirection.TD)
    val nodes = LinkedHashMap<String, MobileFlowNode>()
    val edges = mutableListOf<MobileFlowEdge>()

    fun upsert(node: MobileFlowNode) {
        val prev = nodes[node.id]
        if (prev == null) {
            if (nodes.size < MAX_MERMAID_NODES) nodes[node.id] = node
        } else if (prev.label == prev.id && node.label != node.id) {
            nodes[node.id] = node
        }
    }

    for (rawLine in body) {
        val line = rawLine.trim()
        if (line.isEmpty() || line.startsWith("%%") || FlowSkipRe.containsMatchIn(line)) continue
        for (stmt in line.split(';').map { it.trim() }.filter { it.isNotEmpty() }) {
            val m1 = LabeledEdgeRe.matchEntire(stmt)
            val m2 = if (m1 == null) InlineLabelEdgeRe.matchEntire(stmt) else null
            val m3 = if (m1 == null && m2 == null) PlainEdgeRe.matchEntire(stmt) else null
            if (m1 != null || m2 != null || m3 != null) {
                val lhs: String
                val op: String
                val label: String?
                val rhs: String
                when {
                    m1 != null -> {
                        lhs = m1.groupValues[1]; op = m1.groupValues[2]; label = unquoteMermaid(m1.groupValues[3]); rhs = m1.groupValues[4]
                    }
                    m2 != null -> {
                        lhs = m2.groupValues[1]; label = unquoteMermaid(m2.groupValues[2]); op = m2.groupValues[3]; rhs = m2.groupValues[4]
                    }
                    else -> {
                        val m = m3 ?: continue
                        lhs = m.groupValues[1]; op = m.groupValues[2]; label = null; rhs = m.groupValues[3]
                    }
                }
                val from = parseMobileNodeToken(lhs)
                val to = parseMobileNodeToken(rhs)
                if (from != null && to != null && edges.size < MAX_MERMAID_EDGES) {
                    upsert(from)
                    upsert(to)
                    val style = when (op) {
                        "-.->" -> MobileEdgeStyle.DASHED
                        "==>" -> MobileEdgeStyle.THICK
                        else -> MobileEdgeStyle.SOLID
                    }
                    edges += MobileFlowEdge(from.id, to.id, label, style)
                    continue
                }
            }
            parseMobileNodeToken(stmt)?.let(::upsert)
        }
    }

    return if (nodes.isEmpty()) {
        MobileMermaidResult.Unsupported("No flowchart nodes found")
    } else {
        MobileMermaidResult.Parsed(MobileMermaidDiagram.Flowchart(direction, nodes.values.toList(), edges))
    }
}

private val PartDeclRe = Regex("^(?:participant|actor)\\s+([A-Za-z0-9_.-]+)(?:\\s+as\\s+(.+))?$", RegexOption.IGNORE_CASE)
private val SeqMsgRe = Regex("^([A-Za-z0-9_.-]+)\\s*(-->>|->>|-->|->|--x|-x)\\s*([A-Za-z0-9_.-]+)\\s*:\\s*(.*)$")

private fun parseMobileSequence(body: List<String>): MobileMermaidResult {
    val participants = LinkedHashMap<String, MobileSeqParticipant>()
    val messages = mutableListOf<MobileSeqMessage>()

    fun ensure(id: String, label: String? = null) {
        val clean = id.trim()
        if (clean.isEmpty()) return
        val existing = participants[clean]
        if (existing == null) {
            if (participants.size < MAX_MERMAID_NODES) {
                participants[clean] = MobileSeqParticipant(clean, (label ?: clean).trim())
            }
        } else if (label != null && existing.label == existing.id) {
            participants[clean] = existing.copy(label = label.trim())
        }
    }

    for (rawLine in body) {
        val line = rawLine.trim()
        if (line.isEmpty() || line.startsWith("%%")) continue
        val partMatch = PartDeclRe.matchEntire(line)
        if (partMatch != null) {
            ensure(partMatch.groupValues[1], partMatch.groupValues[2].takeIf { it.isNotBlank() }?.let(::unquoteMermaid))
            continue
        }
        SeqMsgRe.matchEntire(line)?.let { m ->
            if (messages.size < MAX_MERMAID_EDGES) {
                val from = m.groupValues[1]
                val arrow = m.groupValues[2]
                val to = m.groupValues[3]
                ensure(from)
                ensure(to)
                messages += MobileSeqMessage(from, to, m.groupValues[4].trim(), arrow.startsWith("--"))
            }
        }
    }

    return if (participants.isEmpty() || messages.isEmpty()) {
        MobileMermaidResult.Unsupported("No sequence messages found")
    } else {
        MobileMermaidResult.Parsed(MobileMermaidDiagram.Sequence(participants.values.toList(), messages))
    }
}

private val StateAliasRe = Regex("^state\\s+\"([^\"]+)\"\\s+as\\s+([A-Za-z0-9_.-]+)$", RegexOption.IGNORE_CASE)
private val StateTransRe = Regex("^(\\[\\*]|[A-Za-z0-9_.-]+)\\s*-->\\s*(\\[\\*]|[A-Za-z0-9_.-]+)(?:\\s*:\\s*(.+))?$")

private fun parseMobileState(body: List<String>): MobileMermaidResult {
    val nodes = LinkedHashMap<String, MobileFlowNode>()
    val edges = mutableListOf<MobileFlowEdge>()

    fun ensure(raw: String, isStart: Boolean): String {
        if (raw == "[*]") {
            val id = if (isStart) "__start__" else "__end__"
            if (id !in nodes) {
                nodes[id] = MobileFlowNode(id, if (isStart) "Start" else "End", MobileNodeShape.CIRCLE)
            }
            return id
        }
        val clean = raw.trim()
        if (nodes.size < MAX_MERMAID_NODES && clean !in nodes) {
            nodes[clean] = MobileFlowNode(clean, clean, MobileNodeShape.ROUND)
        }
        return clean
    }

    for (rawLine in body) {
        val line = rawLine.trim()
        if (line.isEmpty() || line.startsWith("%%")) continue
        val aliasMatch = StateAliasRe.matchEntire(line)
        if (aliasMatch != null) {
            nodes[aliasMatch.groupValues[2]] = MobileFlowNode(aliasMatch.groupValues[2], aliasMatch.groupValues[1], MobileNodeShape.ROUND)
            continue
        }
        StateTransRe.matchEntire(line)?.let { m ->
            if (edges.size < MAX_MERMAID_EDGES) {
                val from = ensure(m.groupValues[1], isStart = true)
                val to = ensure(m.groupValues[2], isStart = false)
                val label = m.groupValues[3].trim().ifBlank { null }
                edges += MobileFlowEdge(from, to, label, MobileEdgeStyle.SOLID)
            }
        }
    }

    return if (nodes.isEmpty() || edges.isEmpty()) {
        MobileMermaidResult.Unsupported("No state transitions found")
    } else {
        MobileMermaidResult.Parsed(MobileMermaidDiagram.State(nodes.values.toList(), edges))
    }
}

private val PieTitleRe = Regex("\\btitle\\s+(.+)$", RegexOption.IGNORE_CASE)
private val PieSliceRe = Regex("^\"([^\"]+)\"\\s*:\\s*([0-9]+(?:\\.[0-9]+)?)$")

private fun parseMobilePie(header: String, body: List<String>): MobileMermaidResult {
    val showData = header.contains("showData", ignoreCase = true)
    var title = PieTitleRe.find(header)?.groupValues?.getOrNull(1)?.trim()
    val slices = mutableListOf<MobilePieSlice>()

    for (rawLine in body) {
        val line = rawLine.trim()
        if (line.isEmpty() || line.startsWith("%%")) continue
        if (line.startsWith("title ", ignoreCase = true)) {
            title = line.substring(6).trim()
            continue
        }
        PieSliceRe.matchEntire(line)?.let { m ->
            val v = m.groupValues[2].toDoubleOrNull()
            if (v != null && v > 0.0 && slices.size < 24) {
                slices += MobilePieSlice(m.groupValues[1].trim(), v)
            }
        }
    }

    return if (slices.isEmpty()) {
        MobileMermaidResult.Unsupported("No pie slices found")
    } else {
        MobileMermaidResult.Parsed(MobileMermaidDiagram.Pie(title, showData, slices))
    }
}

fun parseMobileMermaidDiagram(source: String): MobileMermaidResult {
    val lines = source.replace("\r\n", "\n").split('\n')
    if (lines.size > MAX_MERMAID_LINES) return MobileMermaidResult.Unsupported("Diagram exceeds line limit")
    val headerIdx = lines.indexOfFirst { it.trim().isNotEmpty() && !it.trim().startsWith("%%") }
    if (headerIdx < 0) return MobileMermaidResult.Unsupported("Empty diagram")
    val header = lines[headerIdx].trim()
    val body = lines.drop(headerIdx + 1)
    val lower = header.lowercase()
    return when {
        lower.startsWith("flowchart") || lower.startsWith("graph") -> parseMobileFlowchart(header, body)
        lower.startsWith("sequencediagram") -> parseMobileSequence(body)
        lower.startsWith("statediagram") -> parseMobileState(body)
        lower.startsWith("pie") -> parseMobilePie(header, body)
        else -> MobileMermaidResult.Unsupported("Unsupported diagram type")
    }
}

@Composable
internal fun AuraMermaidCard(
    code: String,
    deferred: Boolean,
    style: TextStyle,
    c: AuraColors,
    onCopyCode: (String) -> Unit,
) {
    val haptics = LocalHapticFeedback.current
    var showSource by remember(code) { mutableStateOf(false) }
    var copied by remember(code) { mutableStateOf(false) }

    LaunchedEffect(copied) {
        if (copied) {
            delay(1_500L)
            copied = false
        }
    }

    val result = remember(code, deferred) {
        if (deferred) MobileMermaidResult.Unsupported("Streaming") else parseMobileMermaidDiagram(code)
    }
    val parsed = (result as? MobileMermaidResult.Parsed)?.diagram

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .padding(vertical = 4.dp)
            .clip(RoundedCornerShape(10.dp))
            .background(c.surface)
            .border(1.dp, c.hairline, RoundedCornerShape(10.dp)),
    ) {
        DisableSelection {
            MermaidHeaderBar(
                title = parsed?.kindLabel ?: "mermaid",
                canToggle = parsed != null,
                showSource = showSource,
                copied = copied,
                c = c,
                onToggle = { showSource = !showSource },
                onCopy = {
                    haptics.performHapticFeedback(HapticFeedbackType.TextHandleMove)
                    onCopyCode(code)
                    copied = true
                },
            )
        }
        HorizontalDivider(color = c.hairline)
        if (parsed == null || showSource) {
            Box(
                modifier = Modifier
                    .fillMaxWidth()
                    .horizontalScroll(rememberScrollState())
                    .padding(12.dp),
            ) {
                Text(text = code, style = style, color = c.ink)
            }
        } else {
            Box(
                modifier = Modifier
                    .fillMaxWidth()
                    .horizontalScroll(rememberScrollState())
                    .padding(12.dp),
            ) {
                when (parsed) {
                    is MobileMermaidDiagram.Flowchart -> FlowchartBody(parsed.nodes, parsed.edges, c)
                    is MobileMermaidDiagram.State -> FlowchartBody(parsed.nodes, parsed.edges, c)
                    is MobileMermaidDiagram.Sequence -> SequenceBody(parsed, c)
                    is MobileMermaidDiagram.Pie -> PieBody(parsed, c)
                }
            }
        }
    }
}

@Composable
private fun MermaidHeaderBar(
    title: String,
    canToggle: Boolean,
    showSource: Boolean,
    copied: Boolean,
    c: AuraColors,
    onToggle: () -> Unit,
    onCopy: () -> Unit,
) {
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .background(c.surface2)
            .padding(start = 12.dp, end = 4.dp),
        horizontalArrangement = Arrangement.SpaceBetween,
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Text(
            text = title,
            fontFamily = FontFamily.Monospace,
            fontSize = 11.sp,
            color = c.ink3,
        )
        Row(verticalAlignment = Alignment.CenterVertically) {
            if (canToggle) {
                Box(
                    modifier = Modifier
                        .defaultMinSize(minWidth = AuraTouchTarget, minHeight = AuraTouchTarget)
                        .clickable(role = Role.Button, onClick = onToggle),
                    contentAlignment = Alignment.Center,
                ) {
                    Row(
                        modifier = Modifier.padding(horizontal = 8.dp, vertical = 5.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(4.dp),
                    ) {
                        Icon(
                            imageVector = AuraIcons.Code,
                            contentDescription = if (showSource) "Show diagram" else "Show source",
                            tint = c.ink2,
                            modifier = Modifier.size(12.dp),
                        )
                        Text(
                            text = if (showSource) "Diagram" else "Source",
                            style = MaterialTheme.typography.labelSmall,
                            color = c.ink2,
                        )
                    }
                }
            }
            Box(
                modifier = Modifier
                    .defaultMinSize(minWidth = AuraTouchTarget, minHeight = AuraTouchTarget)
                    .clickable(role = Role.Button, onClick = onCopy),
                contentAlignment = Alignment.Center,
            ) {
                Row(
                    modifier = Modifier.padding(horizontal = 8.dp, vertical = 5.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(4.dp),
                ) {
                    Icon(
                        imageVector = if (copied) AuraIcons.Check else AuraIcons.Copy,
                        contentDescription = if (copied) "Copied" else "Copy diagram",
                        tint = if (copied) c.ok else c.ink2,
                        modifier = Modifier.size(12.dp),
                    )
                    Text(
                        text = if (copied) "Copied" else "Copy",
                        style = MaterialTheme.typography.labelSmall,
                        color = if (copied) c.ok else c.ink2,
                    )
                }
            }
        }
    }
}

@Composable
private fun FlowchartBody(
    nodes: List<MobileFlowNode>,
    edges: List<MobileFlowEdge>,
    c: AuraColors,
) {
    val nodeById = remember(nodes) { nodes.associateBy { it.id } }
    Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
        if (edges.isEmpty()) {
            Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                nodes.forEach { n -> FlowNodeChip(n, c) }
            }
        } else {
            edges.forEach { edge ->
                val from = nodeById[edge.from]
                val to = nodeById[edge.to]
                if (from != null && to != null) {
                    Row(
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(8.dp),
                    ) {
                        FlowNodeChip(from, c)
                        Column(horizontalAlignment = Alignment.CenterHorizontally) {
                            if (!edge.label.isNullOrBlank()) {
                                Text(
                                    text = edge.label,
                                    fontSize = 11.sp,
                                    color = c.ink2,
                                )
                            }
                            Text(
                                text = when (edge.style) {
                                    MobileEdgeStyle.DASHED -> "┄┄▸"
                                    MobileEdgeStyle.THICK -> "━━▸"
                                    MobileEdgeStyle.SOLID -> "──▸"
                                },
                                fontFamily = FontFamily.Monospace,
                                fontSize = 13.sp,
                                color = c.ink2,
                            )
                        }
                        FlowNodeChip(to, c)
                    }
                }
            }
        }
    }
}

@Composable
private fun FlowNodeChip(node: MobileFlowNode, c: AuraColors) {
    val shape = when (node.shape) {
        MobileNodeShape.CIRCLE -> CircleShape
        MobileNodeShape.STADIUM -> RoundedCornerShape(999.dp)
        MobileNodeShape.ROUND -> RoundedCornerShape(12.dp)
        MobileNodeShape.DIAMOND -> RoundedCornerShape(4.dp)
        MobileNodeShape.RECT -> RoundedCornerShape(6.dp)
    }
    Box(
        modifier = Modifier
            .clip(shape)
            .background(c.surface2)
            .border(1.dp, c.hairlineStrong, shape)
            .padding(horizontal = 12.dp, vertical = 7.dp),
        contentAlignment = Alignment.Center,
    ) {
        Text(
            text = node.label,
            fontSize = 12.5.sp,
            fontWeight = FontWeight.Medium,
            color = c.ink,
            textAlign = TextAlign.Center,
        )
    }
}

@Composable
private fun SequenceBody(diagram: MobileMermaidDiagram.Sequence, c: AuraColors) {
    val labelById = remember(diagram) { diagram.participants.associate { it.id to it.label } }
    Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
        Row(horizontalArrangement = Arrangement.spacedBy(10.dp)) {
            diagram.participants.forEach { p ->
                Box(
                    modifier = Modifier
                        .clip(RoundedCornerShape(7.dp))
                        .background(c.surface2)
                        .border(1.dp, c.hairlineStrong, RoundedCornerShape(7.dp))
                        .padding(horizontal = 10.dp, vertical = 6.dp),
                ) {
                    Text(
                        text = p.label,
                        fontSize = 12.sp,
                        fontWeight = FontWeight.SemiBold,
                        color = c.ink,
                    )
                }
            }
        }
        diagram.messages.forEach { msg ->
            val fromLabel = labelById[msg.from] ?: msg.from
            val toLabel = labelById[msg.to] ?: msg.to
            Row(
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                Text(text = fromLabel, fontSize = 12.sp, fontWeight = FontWeight.Medium, color = c.ink)
                Canvas(modifier = Modifier.width(34.dp).height(12.dp)) {
                    val y = size.height / 2f
                    val effect = if (msg.dashed) PathEffect.dashPathEffect(floatArrayOf(6f, 5f)) else null
                    drawLine(
                        color = c.ink2,
                        start = Offset(0f, y),
                        end = Offset(size.width - 4f, y),
                        strokeWidth = 2f,
                        pathEffect = effect,
                    )
                    drawLine(color = c.ink2, start = Offset(size.width - 8f, y - 4f), end = Offset(size.width, y), strokeWidth = 2f)
                    drawLine(color = c.ink2, start = Offset(size.width - 8f, y + 4f), end = Offset(size.width, y), strokeWidth = 2f)
                }
                Text(text = toLabel, fontSize = 12.sp, fontWeight = FontWeight.Medium, color = c.ink)
                if (msg.label.isNotBlank()) {
                    Text(text = ": ${msg.label}", fontSize = 12.sp, color = c.ink2)
                }
            }
        }
    }
}

@Composable
private fun PieBody(diagram: MobileMermaidDiagram.Pie, c: AuraColors) {
    val palette = listOf(
        if (c.isDark) Color(0xFF6C9CF5) else Color(0xFF2D5BE3),
        c.ok,
        c.warn,
        c.danger,
        if (c.isDark) Color(0xFFA78BFA) else Color(0xFF6D28D9),
        c.ink2,
    )
    val total = diagram.slices.sumOf { it.value }.takeIf { it > 0.0 } ?: 1.0

    Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
        if (!diagram.title.isNullOrBlank()) {
            Text(
                text = diagram.title,
                fontSize = 13.5.sp,
                fontWeight = FontWeight.SemiBold,
                color = c.ink,
            )
        }
        Row(
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(16.dp),
        ) {
            Canvas(modifier = Modifier.size(112.dp)) {
                var startAngle = -90f
                diagram.slices.forEachIndexed { idx, slice ->
                    val sweep = ((slice.value / total) * 360.0).toFloat()
                    drawArc(
                        color = palette[idx % palette.size].copy(alpha = 0.85f),
                        startAngle = startAngle,
                        sweepAngle = sweep,
                        useCenter = true,
                        size = Size(size.width, size.height),
                    )
                    startAngle += sweep
                }
            }
            Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                diagram.slices.forEachIndexed { idx, slice ->
                    val pct = ((slice.value / total) * 100.0).roundToInt()
                    val suffix = if (diagram.showData) "${slice.value} ($pct%)" else "$pct%"
                    Row(
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                    ) {
                        Box(
                            modifier = Modifier
                                .size(10.dp)
                                .clip(RoundedCornerShape(3.dp))
                                .background(palette[idx % palette.size].copy(alpha = 0.85f)),
                        )
                        Text(
                            text = "${slice.label} · $suffix",
                            fontSize = 12.sp,
                            color = c.ink,
                        )
                    }
                }
            }
        }
    }
}
