package dev.aura.mobile.ui.components

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.IntrinsicSize
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.selection.SelectionContainer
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
import androidx.compose.ui.hapticfeedback.HapticFeedbackType
import androidx.compose.ui.platform.LocalHapticFeedback
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.LinkAnnotation
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.TextLinkStyles
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextDecoration
import androidx.compose.ui.text.withLink
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.theme.AuraColors
import dev.aura.mobile.ui.theme.LocalAuraColors
import kotlinx.coroutines.delay

data class BulletItem(
    val text: String,
    val indentLevel: Int = 0,
)

sealed interface MarkdownBlock {
    data class Heading(val level: Int, val text: String) : MarkdownBlock
    data class Paragraph(val text: String) : MarkdownBlock
    data class BulletList(val items: List<BulletItem>) : MarkdownBlock
    data class OrderedList(val items: List<Pair<String, String>>) : MarkdownBlock
    data class Blockquote(val text: String) : MarkdownBlock
    data class Table(val headers: List<String>, val rows: List<List<String>>) : MarkdownBlock
    data class CodeBlock(val language: String, val code: String) : MarkdownBlock
    data object Rule : MarkdownBlock
}

private val ORDERED_REGEX = Regex("^(\\d+\\.)\\s+(.*)$")
private val TABLE_SEP_CELL_REGEX = Regex("^:?-{1,}:?$")

fun parseMarkdownBlocks(raw: String): List<MarkdownBlock> {
    if (raw.isBlank()) return emptyList()
    val lines = raw.replace("\r\n", "\n").split('\n')
    val blocks = mutableListOf<MarkdownBlock>()
    var i = 0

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

        if (trimmed.startsWith("#### ")) {
            blocks.add(MarkdownBlock.Heading(4, trimmed.removePrefix("#### ").trim()))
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

        if (isBlockquoteLine(trimmed)) {
            val quoteLines = mutableListOf<String>()
            while (i < lines.size && isBlockquoteLine(lines[i].trim())) {
                val stripped = lines[i].trim().removePrefix(">").let {
                    if (it.startsWith(" ")) it.drop(1) else it
                }
                quoteLines.add(stripped)
                i++
            }
            blocks.add(MarkdownBlock.Blockquote(quoteLines.joinToString("\n").trim()))
            continue
        }

        val parsedTable = tryParseTable(lines, i)
        if (parsedTable != null) {
            blocks.add(parsedTable.first)
            i = parsedTable.second
            continue
        }

        if (isBulletLine(line)) {
            val items = mutableListOf<BulletItem>()
            while (i < lines.size && isBulletLine(lines[i])) {
                items.add(parseBulletItem(lines[i]))
                i++
            }
            blocks.add(MarkdownBlock.BulletList(items))
            continue
        }

        if (ORDERED_REGEX.matches(trimmed)) {
            val items = mutableListOf<Pair<String, String>>()
            while (i < lines.size) {
                val m = ORDERED_REGEX.matchEntire(lines[i].trim())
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
            val current = lines[i]
            val t = current.trim()
            if (t.isEmpty() ||
                t.startsWith("```") ||
                t.startsWith("# ") ||
                t.startsWith("## ") ||
                t.startsWith("### ") ||
                t.startsWith("#### ") ||
                isBlockquoteLine(t) ||
                isBulletLine(current) ||
                t == "---" ||
                t == "***" ||
                t == "___" ||
                ORDERED_REGEX.matches(t) ||
                tryParseTable(lines, i) != null
            ) {
                break
            }
            paraLines.add(current)
            i++
        }
        blocks.add(MarkdownBlock.Paragraph(paraLines.joinToString("\n")))
    }

    return blocks
}

private fun isBlockquoteLine(trimmed: String): Boolean =
    trimmed == ">" || trimmed.startsWith("> ")

private fun isBulletLine(line: String): Boolean {
    val trimmed = line.trimStart()
    return trimmed.startsWith("- ") || trimmed.startsWith("* ")
}

private fun parseBulletItem(line: String): BulletItem {
    var leadingSpaces = 0
    for (ch in line) {
        when (ch) {
            ' ' -> leadingSpaces++
            '\t' -> leadingSpaces += 2
            else -> break
        }
    }
    val indentLevel = (leadingSpaces / 2).coerceIn(0, 3)
    val content = line.trimStart().drop(2).trim()
    return BulletItem(text = content, indentLevel = indentLevel)
}

private fun tryParseTable(lines: List<String>, startIndex: Int): Pair<MarkdownBlock.Table, Int>? {
    if (startIndex + 1 >= lines.size) return null
    val headerLine = lines[startIndex]
    val sepLine = lines[startIndex + 1]
    val headers = parsePipeRow(headerLine) ?: return null
    val sepCells = parsePipeRow(sepLine) ?: return null
    if (headers.isEmpty() || sepCells.size != headers.size) return null
    if (!sepCells.all { TABLE_SEP_CELL_REGEX.matches(it) }) return null

    val rows = mutableListOf<List<String>>()
    var idx = startIndex + 2
    while (idx < lines.size) {
        val rowLine = lines[idx]
        val trimmed = rowLine.trim()
        if (trimmed.isEmpty() || !trimmed.contains('|')) break
        if (trimmed.startsWith("```") || trimmed.startsWith("# ") || trimmed.startsWith("## ") ||
            trimmed.startsWith("### ") || trimmed.startsWith("#### ") || isBlockquoteLine(trimmed)
        ) {
            break
        }
        val parsed = parsePipeRow(rowLine) ?: break
        val normalized = List(headers.size) { col -> parsed.getOrNull(col).orEmpty() }
        rows.add(normalized)
        idx++
    }
    return MarkdownBlock.Table(headers = headers, rows = rows) to idx
}

private fun parsePipeRow(line: String): List<String>? {
    val trimmed = line.trim()
    if (!trimmed.contains('|')) return null
    val withoutOuter = trimmed.removePrefix("|").removeSuffix("|")
    val cells = mutableListOf<String>()
    val current = StringBuilder()
    var i = 0
    while (i < withoutOuter.length) {
        val ch = withoutOuter[i]
        if (ch == '\\' && i + 1 < withoutOuter.length && withoutOuter[i + 1] == '|') {
            current.append('|')
            i += 2
        } else if (ch == '|') {
            cells.add(current.toString().trim())
            current.clear()
            i++
        } else {
            current.append(ch)
            i++
        }
    }
    cells.add(current.toString().trim())
    return cells.takeIf { it.isNotEmpty() }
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
                        3 -> MaterialTheme.typography.titleMedium.copy(fontSize = 15.sp)
                        else -> MaterialTheme.typography.bodyLarge.copy(
                            fontSize = 14.sp,
                            fontWeight = FontWeight.SemiBold,
                        )
                    }
                    Text(
                        text = buildInlineAnnotated(block.text, c),
                        style = style,
                        color = if (block.level >= 4) c.ink2 else c.ink,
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
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .padding(start = (item.indentLevel * 14).dp),
                                horizontalArrangement = Arrangement.spacedBy(10.dp),
                            ) {
                                Text(
                                    text = if (item.indentLevel == 0) "–" else "·",
                                    style = MaterialTheme.typography.bodyLarge,
                                    color = c.ink3,
                                )
                                Text(
                                    text = buildInlineAnnotated(item.text, c),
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

                is MarkdownBlock.Blockquote -> {
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .height(IntrinsicSize.Min)
                            .clip(RoundedCornerShape(topEnd = 10.dp, bottomEnd = 10.dp))
                            .background(c.surface),
                    ) {
                        Box(
                            modifier = Modifier
                                .width(3.dp)
                                .fillMaxHeight()
                                .background(c.hairlineStrong),
                        )
                        Text(
                            text = buildInlineAnnotated(block.text, c),
                            style = MaterialTheme.typography.bodyLarge.copy(fontStyle = FontStyle.Italic),
                            color = c.ink2,
                            modifier = Modifier
                                .weight(1f)
                                .padding(horizontal = 12.dp, vertical = 10.dp),
                        )
                    }
                }

                is MarkdownBlock.Table -> {
                    MarkdownTableBlock(table = block, c = c)
                }

                is MarkdownBlock.CodeBlock -> {
                    MarkdownCodeBlock(block = block, c = c, onCopyCode = onCopyCode)
                }

                MarkdownBlock.Rule -> {
                    HorizontalDivider(color = c.hairline, modifier = Modifier.padding(vertical = 4.dp))
                }
            }
        }
    }
}

@Composable
private fun MarkdownTableBlock(
    table: MarkdownBlock.Table,
    c: AuraColors,
) {
    val colWidths = remember(table) {
        table.headers.indices.map { col ->
            val headerLen = table.headers.getOrNull(col)?.length ?: 0
            val maxRowLen = table.rows.maxOfOrNull { it.getOrNull(col)?.length ?: 0 } ?: 0
            val chars = maxOf(headerLen, maxRowLen).coerceIn(6, 28)
            (chars * 8 + 26).dp
        }
    }

    Box(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(10.dp))
            .background(c.surface)
            .border(1.dp, c.hairline, RoundedCornerShape(10.dp))
            .horizontalScroll(rememberScrollState()),
    ) {
        Column(modifier = Modifier.width(IntrinsicSize.Max)) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .background(c.surface2),
            ) {
                table.headers.forEachIndexed { colIdx, header ->
                    Text(
                        text = buildInlineAnnotated(header, c),
                        style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                        color = c.ink,
                        modifier = Modifier
                            .width(colWidths[colIdx])
                            .padding(horizontal = 12.dp, vertical = 9.dp),
                    )
                }
            }
            table.rows.forEach { row ->
                HorizontalDivider(color = c.hairline)
                Row(modifier = Modifier.fillMaxWidth()) {
                    table.headers.indices.forEach { colIdx ->
                        Text(
                            text = buildInlineAnnotated(row.getOrNull(colIdx).orEmpty(), c),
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

@Composable
private fun MarkdownCodeBlock(
    block: MarkdownBlock.CodeBlock,
    c: AuraColors,
    onCopyCode: (String) -> Unit,
) {
    val haptics = LocalHapticFeedback.current
    var copied by remember(block.code) { mutableStateOf(false) }

    LaunchedEffect(copied) {
        if (copied) {
            delay(1_500L)
            copied = false
        }
    }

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
            Row(
                modifier = Modifier
                    .clip(RoundedCornerShape(6.dp))
                    .clickable {
                        haptics.performHapticFeedback(HapticFeedbackType.TextHandleMove)
                        onCopyCode(block.code)
                        copied = true
                    }
                    .padding(horizontal = 6.dp, vertical = 2.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(4.dp),
            ) {
                Icon(
                    imageVector = if (copied) AuraIcons.Check else AuraIcons.Copy,
                    contentDescription = if (copied) "Copied" else "Copy code",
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
        HorizontalDivider(color = c.hairline)
        SelectionContainer {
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
}

private fun buildInlineAnnotated(text: String, c: AuraColors): AnnotatedString = buildAnnotatedString {
    val linkStyles = TextLinkStyles(
        style = SpanStyle(
            color = c.ink,
            textDecoration = TextDecoration.Underline,
        ),
    )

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

            text[i] == '[' -> {
                val closeBracket = text.indexOf(']', i + 1)
                val openParen = if (closeBracket > i + 1 && closeBracket + 1 < text.length && text[closeBracket + 1] == '(') {
                    closeBracket + 1
                } else {
                    -1
                }
                val closeParen = if (openParen > 0) text.indexOf(')', openParen + 1) else -1
                if (closeParen > openParen + 1) {
                    val label = text.substring(i + 1, closeBracket)
                    val url = text.substring(openParen + 1, closeParen).trim()
                    if (url.startsWith("https://") || url.startsWith("http://")) {
                        withLink(LinkAnnotation.Url(url = url, styles = linkStyles)) {
                            append(label)
                        }
                        i = closeParen + 1
                    } else {
                        append(text[i])
                        i++
                    }
                } else {
                    append(text[i])
                    i++
                }
            }

            text.startsWith("https://", i) || text.startsWith("http://", i) -> {
                val urlEnd = findBareUrlEnd(text, i)
                val url = text.substring(i, urlEnd)
                if (url.length > 8) {
                    withLink(LinkAnnotation.Url(url = url, styles = linkStyles)) {
                        append(url)
                    }
                    i = urlEnd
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

private fun findBareUrlEnd(text: String, start: Int): Int {
    var end = start
    while (end < text.length) {
        val ch = text[end]
        if (ch.isWhitespace() || ch == '<' || ch == '>' || ch == '"' || ch == '\'' || ch == '`') {
            break
        }
        end++
    }
    while (end > start) {
        val last = text[end - 1]
        if (last == '.' || last == ',' || last == ';' || last == ':' || last == '!' || last == '?') {
            end--
        } else if (last == ')') {
            val slice = text.substring(start, end)
            if (slice.count { it == ')' } > slice.count { it == '(' }) {
                end--
            } else {
                break
            }
        } else {
            break
        }
    }
    return end
}
