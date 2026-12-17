package dev.aura.mobile.ui.state

import dev.aura.mobile.protocol.CanvasComponent
import dev.aura.mobile.protocol.CanvasPanel
import kotlin.math.roundToInt

private val CanvasPanelComparator = Comparator<CanvasPanel> { a, b ->
    when {
        a.pinned != b.pinned -> if (a.pinned) -1 else 1
        a.updatedAt != b.updatedAt -> b.updatedAt.compareTo(a.updatedAt)
        else -> a.id.compareTo(b.id)
    }
}

fun sortCanvasPanels(panels: List<CanvasPanel>): List<CanvasPanel> =
    panels.sortedWith(CanvasPanelComparator)

fun upsertPanel(panels: List<CanvasPanel>, incoming: CanvasPanel): List<CanvasPanel> {
    val existing = panels.firstOrNull { it.id == incoming.id }
    if (existing != null && incoming.version < existing.version) {
        return panels
    }
    if (incoming.status.equals("dismissed", ignoreCase = true)) {
        return sortCanvasPanels(panels.filterNot { it.id == incoming.id })
    }
    val next = if (existing == null) {
        panels + incoming
    } else {
        panels.map { if (it.id == incoming.id) incoming else it }
    }
    return sortCanvasPanels(next)
}

fun dismissPanel(panels: List<CanvasPanel>, panelId: String, version: Long): List<CanvasPanel> {
    val existing = panels.firstOrNull { it.id == panelId } ?: return panels
    if (version > 0 && version < existing.version) {
        return panels
    }
    return sortCanvasPanels(panels.filterNot { it.id == panelId })
}

fun panelsForSession(panels: List<CanvasPanel>, sessionId: String): List<CanvasPanel> {
    val active = panels.filter { panel ->
        !panel.status.equals("dismissed", ignoreCase = true) &&
            (panel.sessionId.isBlank() || (sessionId.isNotBlank() && panel.sessionId == sessionId))
    }
    return sortCanvasPanels(active)
}

fun optimisticallyToggleChecklist(
    panel: CanvasPanel,
    checklistId: String,
    itemId: String,
    checked: Boolean,
): CanvasPanel {
    var updated = false
    val nextComponents = panel.components.map { component ->
        if (component is CanvasComponent.Checklist &&
            (component.id == checklistId || (checklistId.isBlank() && component.items.any { it.id == itemId }))
        ) {
            val nextItems = component.items.map { item ->
                if (item.id == itemId) {
                    updated = true
                    val nextStatus = when {
                        checked -> "done"
                        item.status.equals("done", ignoreCase = true) -> "todo"
                        else -> item.status
                    }
                    item.copy(checked = checked, status = nextStatus)
                } else {
                    item
                }
            }
            component.copy(items = nextItems)
        } else {
            component
        }
    }
    return if (updated) panel.copy(components = nextComponents) else panel
}

fun panelHudSubtitle(panel: CanvasPanel): String {
    val progress = panel.components.firstOrNull { it is CanvasComponent.Progress } as? CanvasComponent.Progress
    if (progress != null) {
        if (progress.indeterminate) {
            return progress.label.ifBlank { progress.detail.ifBlank { "In progress" } }
        }
        val pct = resolveProgressPercent(progress)
        val hasRatio = progress.current != null && progress.total != null && progress.total > 0.0
        val ratioText = if (hasRatio) {
            "${formatCanvasNumber(progress.current!!)}/${formatCanvasNumber(progress.total!!)}"
        } else {
            null
        }
        val pctText = pct?.let { "${it.roundToInt().coerceIn(0, 100)}%" }
        if (pctText != null && ratioText != null) return "$pctText · $ratioText"
        if (pctText != null) return pctText
        if (ratioText != null) return ratioText
    }

    val checklist = panel.components
        .filterIsInstance<CanvasComponent.Checklist>()
        .firstOrNull { it.items.isNotEmpty() }
    if (checklist != null) {
        val done = checklist.items.count { it.checked }
        return "$done/${checklist.items.size} done"
    }

    val metricRow = panel.components
        .filterIsInstance<CanvasComponent.MetricRow>()
        .firstOrNull { it.items.isNotEmpty() }
    if (metricRow != null) {
        val first = metricRow.items.first()
        val combined = listOf(first.label.trim(), first.value.trim()).filter { it.isNotEmpty() }.joinToString(" ")
        if (combined.isNotEmpty()) return combined
    }

    return panel.subtitle.trim()
}

fun panelHudProgressFraction(panel: CanvasPanel): Float? {
    val progress = panel.components.firstOrNull { it is CanvasComponent.Progress } as? CanvasComponent.Progress
    if (progress != null) {
        if (progress.indeterminate) return null
        val pct = resolveProgressPercent(progress) ?: return null
        return (pct / 100.0).toFloat().coerceIn(0f, 1f)
    }

    val checklist = panel.components
        .filterIsInstance<CanvasComponent.Checklist>()
        .firstOrNull { it.items.isNotEmpty() }
    if (checklist != null) {
        return (checklist.items.count { it.checked }.toFloat() / checklist.items.size.toFloat()).coerceIn(0f, 1f)
    }

    return null
}

fun panelHudIsIndeterminate(panel: CanvasPanel): Boolean {
    val progress = panel.components.firstOrNull { it is CanvasComponent.Progress } as? CanvasComponent.Progress
    return progress?.indeterminate == true
}

fun resolveProgressPercent(progress: CanvasComponent.Progress): Double? {
    if (progress.percent != null) {
        return progress.percent.coerceIn(0.0, 100.0)
    }
    if (progress.current != null && progress.total != null && progress.total > 0.0) {
        return ((progress.current / progress.total) * 100.0).coerceIn(0.0, 100.0)
    }
    return null
}

fun formatCanvasNumber(value: Double): String {
    val asLong = value.toLong()
    return if (value == asLong.toDouble()) {
        asLong.toString()
    } else {
        val tenths = (value * 10.0).roundToInt() / 10.0
        val tenthsLong = tenths.toLong()
        if (tenths == tenthsLong.toDouble()) tenthsLong.toString() else tenths.toString()
    }
}

fun isSafeHttpUrl(url: String): Boolean {
    val trimmed = url.trim()
    val lower = trimmed.lowercase()
    val rest = when {
        lower.startsWith("https://") -> trimmed.substring(8)
        lower.startsWith("http://") -> trimmed.substring(7)
        else -> return false
    }
    return rest.isNotBlank() && !rest.first().isWhitespace()
}
