package dev.aura.mobile.ui.components

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.theme.AuraColors

enum class MarkdownCalloutKind(val defaultTitle: String) {
    NOTE("Note"),
    TIP("Tip"),
    IMPORTANT("Important"),
    WARNING("Warning"),
    CAUTION("Caution"),
}

data class MarkdownCalloutMatch(
    val kind: MarkdownCalloutKind,
    val title: String,
    val bodyMarkdown: String,
)

private val CalloutHeaderRegex =
    Regex("^\\s*\\[!(NOTE|TIP|IMPORTANT|WARNING|CAUTION)\\](?:[ \\t]+([^\\n]*))?$", RegexOption.IGNORE_CASE)

fun detectMarkdownCallout(rawBlockquote: String): MarkdownCalloutMatch? {
    val strippedLines = rawBlockquote
        .replace("\r\n", "\n")
        .split('\n')
        .map { line ->
            val trimmed = line.trimStart()
            when {
                trimmed.startsWith("> ") -> trimmed.removePrefix("> ")
                trimmed.startsWith(">") -> trimmed.removePrefix(">")
                else -> line
            }
        }
    val firstNonBlank = strippedLines.indexOfFirst { it.isNotBlank() }
    if (firstNonBlank < 0) return null
    val match = CalloutHeaderRegex.matchEntire(strippedLines[firstNonBlank].trim()) ?: return null
    val kind = when (match.groupValues[1].uppercase()) {
        "TIP" -> MarkdownCalloutKind.TIP
        "IMPORTANT" -> MarkdownCalloutKind.IMPORTANT
        "WARNING" -> MarkdownCalloutKind.WARNING
        "CAUTION" -> MarkdownCalloutKind.CAUTION
        else -> MarkdownCalloutKind.NOTE
    }
    val customTitle = match.groupValues.getOrNull(2)?.trim().orEmpty()
    val body = strippedLines.drop(firstNonBlank + 1).joinToString("\n").trim()
    return MarkdownCalloutMatch(
        kind = kind,
        title = customTitle.ifBlank { kind.defaultTitle },
        bodyMarkdown = body,
    )
}

@Composable
internal fun AuraCalloutCard(
    match: MarkdownCalloutMatch,
    c: AuraColors,
    muted: Boolean,
    onCopyCode: (String) -> Unit,
) {
    val accentColor = when (match.kind) {
        MarkdownCalloutKind.NOTE -> if (c.isDark) Color(0xFF6C9CF5) else Color(0xFF2D5BE3)
        MarkdownCalloutKind.TIP -> c.ok
        MarkdownCalloutKind.IMPORTANT -> if (c.isDark) Color(0xFFA78BFA) else Color(0xFF6D28D9)
        MarkdownCalloutKind.WARNING -> c.warn
        MarkdownCalloutKind.CAUTION -> c.danger
    }
    val bgColor = when (match.kind) {
        MarkdownCalloutKind.WARNING -> c.warnBg
        MarkdownCalloutKind.CAUTION -> c.dangerBg
        else -> accentColor.copy(alpha = if (c.isDark) 0.12f else 0.07f)
    }
    val icon = when (match.kind) {
        MarkdownCalloutKind.WARNING -> AuraIcons.AlertTriangle
        MarkdownCalloutKind.CAUTION -> AuraIcons.Shield
        MarkdownCalloutKind.TIP, MarkdownCalloutKind.IMPORTANT -> AuraIcons.Sparkles
        MarkdownCalloutKind.NOTE -> AuraIcons.Book
    }

    Box(
        modifier = Modifier
            .fillMaxWidth()
            .padding(vertical = 3.dp)
            .clip(RoundedCornerShape(10.dp))
            .background(bgColor)
            .border(1.dp, c.hairline, RoundedCornerShape(10.dp))
            .drawBehind {
                val barPx = 3.dp.toPx()
                drawLine(
                    color = accentColor,
                    start = Offset(barPx / 2f, 0f),
                    end = Offset(barPx / 2f, size.height),
                    strokeWidth = barPx,
                )
            },
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .padding(start = 13.dp, end = 12.dp, top = 9.dp, bottom = 9.dp),
            verticalArrangement = Arrangement.spacedBy(5.dp),
        ) {
            Row(
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                Icon(
                    imageVector = icon,
                    contentDescription = match.title,
                    tint = accentColor,
                    modifier = Modifier.size(14.dp),
                )
                Text(
                    text = match.title,
                    fontFamily = FontFamily.SansSerif,
                    fontWeight = FontWeight.SemiBold,
                    fontSize = 12.5.sp,
                    color = accentColor,
                )
            }
            if (match.bodyMarkdown.isNotBlank()) {
                MarkdownContent(
                    text = match.bodyMarkdown,
                    onCopyCode = onCopyCode,
                    muted = muted,
                    isStreaming = false,
                )
            }
        }
    }
}
