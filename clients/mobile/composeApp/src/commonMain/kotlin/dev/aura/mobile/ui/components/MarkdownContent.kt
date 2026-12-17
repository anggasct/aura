package dev.aura.mobile.ui.components

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextDecoration
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.aura.mobile.ui.theme.AuraColors
import dev.aura.mobile.ui.theme.LocalAuraColors

sealed interface MarkdownBlock {
    data class Heading(val level: Int, val text: String) : MarkdownBlock
    data class Paragraph(val text: String) : MarkdownBlock
    data class BulletList(val items: List<String>) : MarkdownBlock
    data class OrderedList(val items: List<Pair<String, String>>) : MarkdownBlock
    data class CodeBlock(val language: String, val code: String) : MarkdownBlock
    data object Rule : MarkdownBlock
}

fun parseMarkdownBlocks(raw: String): List<MarkdownBlock> {
    if (raw.isBlank()) return emptyList()
    val lines = raw.replace("\r\n", "\n").split('\n')
    val blocks = mutableListOf<MarkdownBlock>()
    var i = 0
    val orderedRegex = Regex("^(\\d+\\.)\\s+(.*)$")

    while (i < lines.size) {
        val line = lines[i]
        val trimmed = line.trim()

        if (trimmed.isEmpty()) {
            i++
            continue
        }

        if (trimmed.startsWith("```")) {
            val lang = trimmed.removePrefix("```").trim()
            val codeLines = mutableListOf<String>()
            i++
            while (i < lines.size && !lines[i].trim().startsWith("```")) {
                codeLines.add(lines[i])
                i++
            }
            if (i < lines.size) i++
            blocks.add(MarkdownBlock.CodeBlock(language = lang, code = codeLines.joinToString("\n")))
            continue
        }

        if (trimmed == "---" || trimmed == "***" || trimmed == "___") {
            blocks.add(MarkdownBlock.Rule)
            i++
            continue
        }

        if (trimmed.startsWith("### ")) {
            blocks.add(MarkdownBlock.Heading(3, trimmed.removePrefix("### ").trim()))
            i++
            continue
        }
        if (trimmed.startsWith("## ")) {
            blocks.add(MarkdownBlock.Heading(2, trimmed.removePrefix("## ").trim()))
            i++
            continue
        }
        if (trimmed.startsWith("# ")) {
            blocks.add(MarkdownBlock.Heading(1, trimmed.removePrefix("# ").trim()))
            i++
            continue
        }

        if (trimmed.startsWith("- ") || trimmed.startsWith("* ")) {
            val items = mutableListOf<String>()
            while (i < lines.size) {
                val t = lines[i].trim()
                if (t.startsWith("- ") || t.startsWith("* ")) {
                    items.add(t.drop(2).trim())
                    i++
                } else {
                    break
                }
            }
            blocks.add(MarkdownBlock.BulletList(items))
            continue
        }

        if (orderedRegex.matches(trimmed)) {
            val items = mutableListOf<Pair<String, String>>()
            while (i < lines.size) {
                val m = orderedRegex.matchEntire(lines[i].trim())
                if (m != null) {
                    items.add(m.groupValues[1] to m.groupValues[2].trim())
                    i++
                } else {
                    break
                }
            }
            blocks.add(MarkdownBlock.OrderedList(items))
            continue
        }

        val paraLines = mutableListOf<String>()
        while (i < lines.size) {
            val t = lines[i].trim()
            if (t.isEmpty() ||
                t.startsWith("```") ||
                t.startsWith("# ") ||
                t.startsWith("## ") ||
                t.startsWith("### ") ||
                t.startsWith("- ") ||
                t.startsWith("* ") ||
                t == "---" ||
                t == "***" ||
                t == "___" ||
                orderedRegex.matches(t)
            ) {
                break
            }
            paraLines.add(lines[i])
            i++
        }
        blocks.add(MarkdownBlock.Paragraph(paraLines.joinToString("\n")))
    }

    return blocks
}

@Composable
fun MarkdownContent(
    text: String,
    onCopyCode: (String) -> Unit,
    modifier: Modifier = Modifier,
) {
    val c = LocalAuraColors.current
    val blocks = remember(text) { parseMarkdownBlocks(text) }

    Column(
        modifier = modifier.fillMaxWidth(),
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        blocks.forEach { block ->
            when (block) {
                is MarkdownBlock.Heading -> {
                    val style = when (block.level) {
                        1 -> MaterialTheme.typography.headlineSmall.copy(fontSize = 19.sp)
                        2 -> MaterialTheme.typography.titleMedium.copy(fontSize = 16.5.sp)
                        else -> MaterialTheme.typography.titleMedium.copy(fontSize = 15.sp)
                    }
                    Text(
                        text = buildInlineAnnotated(block.text, c),
                        style = style,
                        color = c.ink,
                        modifier = Modifier.padding(top = 4.dp),
                    )
                }

                is MarkdownBlock.Paragraph -> {
                    Text(
                        text = buildInlineAnnotated(block.text, c),
                        style = MaterialTheme.typography.bodyLarge,
                        color = c.ink,
                    )
                }

                is MarkdownBlock.BulletList -> {
                    Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                        block.items.forEach { item ->
                            Row(
                                modifier = Modifier.fillMaxWidth(),
                                horizontalArrangement = Arrangement.spacedBy(10.dp),
                            ) {
                                Text("–", style = MaterialTheme.typography.bodyLarge, color = c.ink3)
                                Text(
                                    text = buildInlineAnnotated(item, c),
                                    style = MaterialTheme.typography.bodyLarge,
                                    color = c.ink,
                                    modifier = Modifier.weight(1f),
                                )
                            }
                        }
                    }
                }

                is MarkdownBlock.OrderedList -> {
                    Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                        block.items.forEach { (num, item) ->
                            Row(
                                modifier = Modifier.fillMaxWidth(),
                                horizontalArrangement = Arrangement.spacedBy(8.dp),
                            ) {
                                Text(num, style = MaterialTheme.typography.bodyLarge, color = c.ink3)
                                Text(
                                    text = buildInlineAnnotated(item, c),
                                    style = MaterialTheme.typography.bodyLarge,
                                    color = c.ink,
                                    modifier = Modifier.weight(1f),
                                )
                            }
                        }
                    }
                }

                is MarkdownBlock.CodeBlock -> {
                    Column(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(10.dp))
                            .background(c.surface)
                            .border(1.dp, c.hairline, RoundedCornerShape(10.dp)),
                    ) {
                        Row(
                            modifier = Modifier
                                .fillMaxWidth()
                                .padding(horizontal = 12.dp, vertical = 7.dp),
                            horizontalArrangement = Arrangement.SpaceBetween,
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            Text(
                                text = block.language.ifBlank { "code" },
                                fontFamily = FontFamily.Monospace,
                                fontSize = 11.sp,
                                color = c.ink3,
                            )
                            Text(
                                text = "Copy",
                                style = MaterialTheme.typography.labelSmall,
                                color = c.ink2,
                                modifier = Modifier
                                    .clickable { onCopyCode(block.code) }
                                    .padding(horizontal = 4.dp, vertical = 2.dp),
                            )
                        }
                        HorizontalDivider(color = c.hairline)
                        Box(
                            modifier = Modifier
                                .fillMaxWidth()
                                .horizontalScroll(rememberScrollState())
                                .padding(12.dp),
                        ) {
                            Text(
                                text = block.code,
                                fontFamily = FontFamily.Monospace,
                                fontSize = 12.sp,
                                lineHeight = 18.sp,
                                color = c.ink,
                            )
                        }
                    }
                }

                MarkdownBlock.Rule -> {
                    HorizontalDivider(color = c.hairline, modifier = Modifier.padding(vertical = 4.dp))
                }
            }
        }
    }
}

private fun buildInlineAnnotated(text: String, c: AuraColors): AnnotatedString = buildAnnotatedString {
    var i = 0
    while (i < text.length) {
        when {
            text.startsWith("`", i) -> {
                val end = text.indexOf('`', i + 1)
                if (end > i + 1) {
                    val startIdx = length
                    append(text.substring(i + 1, end))
                    addStyle(
                        SpanStyle(
                            fontFamily = FontFamily.Monospace,
                            fontSize = 13.sp,
                            background = c.surface2,
                            color = c.ink,
                        ),
                        start = startIdx,
                        end = length,
                    )
                    i = end + 1
                } else {
                    append(text[i])
                    i++
                }
            }

            text.startsWith("**", i) -> {
                val end = text.indexOf("**", i + 2)
                if (end > i + 2) {
                    val startIdx = length
                    append(text.substring(i + 2, end))
                    addStyle(SpanStyle(fontWeight = FontWeight.SemiBold), start = startIdx, end = length)
                    i = end + 2
                } else {
                    append(text[i])
                    i++
                }
            }

            text.startsWith("~~", i) -> {
                val end = text.indexOf("~~", i + 2)
                if (end > i + 2) {
                    val startIdx = length
                    append(text.substring(i + 2, end))
                    addStyle(SpanStyle(textDecoration = TextDecoration.LineThrough), start = startIdx, end = length)
                    i = end + 2
                } else {
                    append(text[i])
                    i++
                }
            }

            text.startsWith("*", i) -> {
                val end = text.indexOf('*', i + 1)
                if (end > i + 1 && !text.startsWith("**", i)) {
                    val startIdx = length
                    append(text.substring(i + 1, end))
                    addStyle(SpanStyle(fontStyle = FontStyle.Italic), start = startIdx, end = length)
                    i = end + 1
                } else {
                    append(text[i])
                    i++
                }
            }

            else -> {
                append(text[i])
                i++
            }
        }
    }
}
