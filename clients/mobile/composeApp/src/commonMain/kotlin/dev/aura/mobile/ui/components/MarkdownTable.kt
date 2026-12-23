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
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.selection.DisableSelection
import androidx.compose.foundation.verticalScroll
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
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import com.mikepenz.markdown.annotator.annotatorSettings
import com.mikepenz.markdown.annotator.buildMarkdownAnnotatedString
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.theme.AuraColors
import dev.aura.mobile.ui.theme.AuraTouchTarget
import kotlinx.coroutines.delay
import org.intellij.markdown.ast.ASTNode
import org.intellij.markdown.ast.getTextInNode
import org.intellij.markdown.flavours.gfm.GFMElementTypes
import org.intellij.markdown.flavours.gfm.GFMTokenTypes

fun parseGfmTableAlignments(rawTableText: String, colCount: Int): List<TextAlign> {
    if (colCount <= 0) return emptyList()
    val lines = rawTableText
        .replace("\r\n", "\n")
        .lines()
        .map { line -> line.trimStart().trimStart('>').trim() }
        .filter { it.isNotBlank() }
    val sepLine = lines.getOrNull(1) ?: return List(colCount) { TextAlign.Start }
    val trimmed = sepLine.removePrefix("|").removeSuffix("|")
    val cells = trimmed.split('|').map { it.trim() }
    return List(colCount) { idx ->
        val token = cells.getOrNull(idx).orEmpty()
        val left = token.startsWith(":")
        val right = token.endsWith(":")
        when {
            left && right -> TextAlign.Center
            right -> TextAlign.End
            else -> TextAlign.Start
        }
    }
}

fun formatTableAsMarkdown(
    headers: List<String>,
    rows: List<List<String>>,
    alignments: List<TextAlign> = emptyList(),
): String {
    if (headers.isEmpty()) return ""
    fun escapeCell(s: String): String = s.replace("\r\n", " ").replace("\n", " ").replace("|", "\\|").trim()
    val headerLine = "| " + headers.joinToString(" | ") { escapeCell(it) } + " |"
    val sepLine = "| " + headers.indices.joinToString(" | ") { idx ->
        when (alignments.getOrNull(idx)) {
            TextAlign.Center -> ":---:"
            TextAlign.End -> "---:"
            else -> "---"
        }
    } + " |"
    val bodyLines = rows.map { row ->
        "| " + headers.indices.joinToString(" | ") { idx -> escapeCell(row.getOrNull(idx).orEmpty()) } + " |"
    }
    return (listOf(headerLine, sepLine) + bodyLines).joinToString("\n")
}

@Composable
internal fun AuraMarkdownTable(
    content: String,
    node: ASTNode,
    style: TextStyle,
    c: AuraColors,
    onCopyTable: (String) -> Unit,
) {
    val annotator = annotatorSettings()
    val haptics = LocalHapticFeedback.current
    var copied by remember(content, node) { mutableStateOf(false) }
    var expanded by remember { mutableStateOf(false) }

    LaunchedEffect(copied) {
        if (copied) {
            delay(1_500L)
            copied = false
        }
    }

    val headerNode = remember(node) {
        node.children.firstOrNull { it.type == GFMElementTypes.HEADER }
    }
    val rowNodes = remember(node) {
        node.children.filter { it.type == GFMElementTypes.ROW }
    }
    val headerCells = remember(headerNode) {
        headerNode?.children?.filter { it.type == GFMTokenTypes.CELL }.orEmpty()
    }
    val colCount = headerCells.size
    if (colCount == 0) return

    val headerStyle = style.copy(
        fontSize = 12.5.sp,
        lineHeight = 18.sp,
        fontWeight = FontWeight.SemiBold,
        color = c.ink,
    )

    val rawTable = remember(content, node) { node.getTextInNode(content).toString() }
    val alignments = remember(rawTable, colCount) { parseGfmTableAlignments(rawTable, colCount) }

    val renderedHeaders = headerCells.map { cell ->
        content.buildMarkdownAnnotatedString(
            textNode = cell,
            style = headerStyle,
            annotatorSettings = annotator,
        )
    }
    val renderedRows = rowNodes.map { row ->
        val cells = row.children.filter { it.type == GFMTokenTypes.CELL }
        List(colCount) { colIdx ->
            val cell = cells.getOrNull(colIdx)
            if (cell != null) {
                content.buildMarkdownAnnotatedString(
                    textNode = cell,
                    style = style,
                    annotatorSettings = annotator,
                )
            } else {
                AnnotatedString("")
            }
        }
    }

    val colWidths = remember(renderedHeaders, renderedRows) {
        List(colCount) { col ->
            val headerLen = renderedHeaders.getOrNull(col)?.text?.trim()?.length ?: 0
            val maxRowLen = renderedRows.maxOfOrNull { row ->
                row.getOrNull(col)?.text?.trim()?.length ?: 0
            } ?: 0
            val chars = maxOf(headerLen, maxRowLen).coerceIn(6, 26)
            (chars * 8 + 28).dp
        }
    }

    val markdownCopyPayload = remember(renderedHeaders, renderedRows, alignments) {
        formatTableAsMarkdown(
            headers = renderedHeaders.map { it.text },
            rows = renderedRows.map { row -> row.map { it.text } },
            alignments = alignments,
        )
    }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .padding(vertical = 4.dp)
            .clip(RoundedCornerShape(10.dp))
            .background(c.surface)
            .border(1.dp, c.hairline, RoundedCornerShape(10.dp)),
    ) {
        DisableSelection {
            TableToolbar(
                colCount = colCount,
                copied = copied,
                c = c,
                onCopy = {
                    haptics.performHapticFeedback(HapticFeedbackType.TextHandleMove)
                    onCopyTable(markdownCopyPayload)
                    copied = true
                },
                onExpand = { expanded = true },
            )
        }
        HorizontalDivider(color = c.hairline)
        TableGridBody(
            renderedHeaders = renderedHeaders,
            renderedRows = renderedRows,
            colWidths = colWidths,
            alignments = alignments,
            headerStyle = headerStyle,
            bodyStyle = style,
            c = c,
        )
    }

    if (expanded) {
        ExpandedTableDialog(
            renderedHeaders = renderedHeaders,
            renderedRows = renderedRows,
            colWidths = colWidths,
            alignments = alignments,
            headerStyle = headerStyle,
            bodyStyle = style,
            c = c,
            onCopy = { onCopyTable(markdownCopyPayload) },
            onDismiss = { expanded = false },
        )
    }
}

@Composable
private fun TableToolbar(
    colCount: Int,
    copied: Boolean,
    c: AuraColors,
    onCopy: () -> Unit,
    onExpand: () -> Unit,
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
            text = "table",
            fontFamily = FontFamily.Monospace,
            fontSize = 11.sp,
            color = c.ink3,
        )
        Row(verticalAlignment = Alignment.CenterVertically) {
            if (colCount >= 3) {
                Box(
                    modifier = Modifier
                        .defaultMinSize(minWidth = AuraTouchTarget, minHeight = AuraTouchTarget)
                        .clickable(role = Role.Button, onClick = onExpand),
                    contentAlignment = Alignment.Center,
                ) {
                    Text(
                        text = "Expand",
                        style = MaterialTheme.typography.labelSmall,
                        color = c.ink2,
                        modifier = Modifier.padding(horizontal = 8.dp, vertical = 5.dp),
                    )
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
                        contentDescription = if (copied) "Copied" else "Copy table",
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
private fun TableGridBody(
    renderedHeaders: List<AnnotatedString>,
    renderedRows: List<List<AnnotatedString>>,
    colWidths: List<Dp>,
    alignments: List<TextAlign>,
    headerStyle: TextStyle,
    bodyStyle: TextStyle,
    c: AuraColors,
) {
    Box(
        modifier = Modifier
            .fillMaxWidth()
            .horizontalScroll(rememberScrollState()),
    ) {
        Column(modifier = Modifier.width(IntrinsicSize.Max)) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .background(c.surface2),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                renderedHeaders.forEachIndexed { colIdx, cellText ->
                    Text(
                        text = cellText,
                        style = headerStyle.copy(textAlign = alignments.getOrElse(colIdx) { TextAlign.Start }),
                        modifier = Modifier
                            .width(colWidths[colIdx])
                            .padding(horizontal = 12.dp, vertical = 9.dp),
                    )
                }
            }
            renderedRows.forEach { row ->
                HorizontalDivider(color = c.hairline)
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    verticalAlignment = Alignment.Top,
                ) {
                    row.forEachIndexed { colIdx, cellText ->
                        Text(
                            text = cellText,
                            style = bodyStyle.copy(textAlign = alignments.getOrElse(colIdx) { TextAlign.Start }),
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
private fun ExpandedTableDialog(
    renderedHeaders: List<AnnotatedString>,
    renderedRows: List<List<AnnotatedString>>,
    colWidths: List<Dp>,
    alignments: List<TextAlign>,
    headerStyle: TextStyle,
    bodyStyle: TextStyle,
    c: AuraColors,
    onCopy: () -> Unit,
    onDismiss: () -> Unit,
) {
    val haptics = LocalHapticFeedback.current
    var dialogCopied by remember { mutableStateOf(false) }

    LaunchedEffect(dialogCopied) {
        if (dialogCopied) {
            delay(1_500L)
            dialogCopied = false
        }
    }

    Dialog(
        onDismissRequest = onDismiss,
        properties = DialogProperties(usePlatformDefaultWidth = false),
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .padding(16.dp)
                .clip(RoundedCornerShape(14.dp))
                .background(c.surface)
                .border(1.dp, c.hairlineStrong, RoundedCornerShape(14.dp)),
        ) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .background(c.surface2)
                    .padding(start = 14.dp, end = 4.dp),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Text(
                    text = "Table",
                    style = MaterialTheme.typography.titleSmall,
                    color = c.ink,
                )
                Row(verticalAlignment = Alignment.CenterVertically) {
                    Box(
                        modifier = Modifier
                            .defaultMinSize(minWidth = AuraTouchTarget, minHeight = AuraTouchTarget)
                            .clickable(role = Role.Button) {
                                haptics.performHapticFeedback(HapticFeedbackType.TextHandleMove)
                                onCopy()
                                dialogCopied = true
                            },
                        contentAlignment = Alignment.Center,
                    ) {
                        Icon(
                            imageVector = if (dialogCopied) AuraIcons.Check else AuraIcons.Copy,
                            contentDescription = if (dialogCopied) "Copied" else "Copy table",
                            tint = if (dialogCopied) c.ok else c.ink2,
                            modifier = Modifier.size(16.dp),
                        )
                    }
                    Box(
                        modifier = Modifier
                            .defaultMinSize(minWidth = AuraTouchTarget, minHeight = AuraTouchTarget)
                            .clickable(role = Role.Button, onClick = onDismiss),
                        contentAlignment = Alignment.Center,
                    ) {
                        Icon(
                            imageVector = AuraIcons.Close,
                            contentDescription = "Close",
                            tint = c.ink2,
                            modifier = Modifier.size(16.dp),
                        )
                    }
                }
            }
            HorizontalDivider(color = c.hairline)
            Box(
                modifier = Modifier
                    .fillMaxWidth()
                    .heightIn(max = 520.dp)
                    .verticalScroll(rememberScrollState()),
            ) {
                TableGridBody(
                    renderedHeaders = renderedHeaders,
                    renderedRows = renderedRows,
                    colWidths = colWidths,
                    alignments = alignments,
                    headerStyle = headerStyle,
                    bodyStyle = bodyStyle,
                    c = c,
                )
            }
        }
    }
}
