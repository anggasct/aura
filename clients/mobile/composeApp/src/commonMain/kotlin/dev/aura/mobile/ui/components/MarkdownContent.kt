package dev.aura.mobile.ui.components

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.IntrinsicSize
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.sizeIn
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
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
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.hapticfeedback.HapticFeedbackType
import androidx.compose.ui.platform.LocalHapticFeedback
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.LinkAnnotation
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.TextLinkStyles
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextDecoration
import androidx.compose.ui.text.withLink
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.mikepenz.markdown.annotator.annotatorSettings
import com.mikepenz.markdown.annotator.buildMarkdownAnnotatedString
import com.mikepenz.markdown.compose.components.markdownComponents
import com.mikepenz.markdown.compose.elements.MarkdownBlockQuote
import com.mikepenz.markdown.compose.elements.MarkdownCodeBlock
import com.mikepenz.markdown.compose.elements.MarkdownCodeFence
import com.mikepenz.markdown.m3.Markdown
import com.mikepenz.markdown.m3.elements.MarkdownCheckBox
import com.mikepenz.markdown.m3.markdownColor
import com.mikepenz.markdown.m3.markdownTypography
import com.mikepenz.markdown.model.markdownDimens
import com.mikepenz.markdown.model.markdownPadding
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.theme.AuraColors
import dev.aura.mobile.ui.theme.LocalAuraColors
import dev.aura.mobile.ui.theme.LocalAuraMonoFont
import dev.snipme.highlights.Highlights
import dev.snipme.highlights.model.BoldHighlight
import dev.snipme.highlights.model.ColorHighlight
import dev.snipme.highlights.model.SyntaxLanguage
import dev.snipme.highlights.model.SyntaxThemes
import kotlinx.coroutines.delay
import org.intellij.markdown.ast.ASTNode
import org.intellij.markdown.ast.getTextInNode
import org.intellij.markdown.flavours.gfm.GFMElementTypes
import org.intellij.markdown.flavours.gfm.GFMFlavourDescriptor
import org.intellij.markdown.flavours.gfm.GFMTokenTypes
import org.intellij.markdown.parser.MarkdownParser

private val SharedGfmFlavour: GFMFlavourDescriptor = GFMFlavourDescriptor()

fun parseGfmMarkdownAst(raw: String): ASTNode =
    MarkdownParser(SharedGfmFlavour).buildMarkdownTreeFromString(raw)

fun resolveSyntaxLanguage(raw: String?): SyntaxLanguage {
    val clean = raw?.trim()?.lowercase()?.substringBefore(' ').orEmpty()
    if (clean.isEmpty()) return SyntaxLanguage.DEFAULT
    return when (clean) {
        "kt", "kts", "kotlin" -> SyntaxLanguage.KOTLIN
        "go", "golang" -> SyntaxLanguage.GO
        "py", "py3", "python", "python3" -> SyntaxLanguage.PYTHON
        "js", "jsx", "mjs", "cjs", "javascript", "json", "jsonc" -> SyntaxLanguage.JAVASCRIPT
        "ts", "tsx", "mts", "typescript" -> SyntaxLanguage.TYPESCRIPT
        "sh", "bash", "zsh", "shell", "console", "fish" -> SyntaxLanguage.SHELL
        "rs", "rust" -> SyntaxLanguage.RUST
        "cs", "csharp", "c#" -> SyntaxLanguage.CSHARP
        "cpp", "c++", "cc", "cxx", "hpp", "hh" -> SyntaxLanguage.CPP
        "c", "h" -> SyntaxLanguage.C
        "rb", "ruby" -> SyntaxLanguage.RUBY
        "java" -> SyntaxLanguage.JAVA
        "dart" -> SyntaxLanguage.DART
        "swift" -> SyntaxLanguage.SWIFT
        "php" -> SyntaxLanguage.PHP
        "pl", "perl" -> SyntaxLanguage.PERL
        "coffee", "coffeescript" -> SyntaxLanguage.COFFEESCRIPT
        else -> SyntaxLanguage.getByName(clean) ?: SyntaxLanguage.DEFAULT
    }
}

fun buildSyntaxHighlightedCode(
    code: String,
    language: String?,
    isDark: Boolean,
): AnnotatedString {
    if (code.isEmpty()) return AnnotatedString("")
    return runCatching {
        val syntaxLang = resolveSyntaxLanguage(language)
        val built = Highlights.Builder()
            .code(code)
            .theme(SyntaxThemes.atom(darkMode = isDark))
            .language(syntaxLang)
            .build()
        val text = built.getCode()
        val maxLen = text.length
        buildAnnotatedString {
            append(text)
            built.getHighlights().forEach { span ->
                val start = span.location.start.coerceIn(0, maxLen)
                val end = span.location.end.coerceIn(start, maxLen)
                if (end > start) {
                    when (span) {
                        is ColorHighlight -> addStyle(
                            SpanStyle(color = Color(span.rgb).copy(alpha = 1f)),
                            start = start,
                            end = end,
                        )
                        is BoldHighlight -> addStyle(
                            SpanStyle(fontWeight = FontWeight.Bold),
                            start = start,
                            end = end,
                        )
                        else -> Unit
                    }
                }
            }
        }
    }.getOrElse { AnnotatedString(code) }
}

fun buildLinkifiedText(text: String, c: AuraColors): AnnotatedString = buildAnnotatedString {
    val linkStyles = TextLinkStyles(
        style = SpanStyle(
            color = c.ink,
            fontWeight = FontWeight.Medium,
            textDecoration = TextDecoration.Underline,
        ),
    )
    var i = 0
    while (i < text.length) {
        if (text.startsWith("https://", i) || text.startsWith("http://", i)) {
            val end = findBareUrlEnd(text, i)
            val url = text.substring(i, end)
            if (url.length > 8) {
                withLink(LinkAnnotation.Url(url = url, styles = linkStyles)) {
                    append(url)
                }
                i = end
                continue
            }
        }
        append(text[i])
        i++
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

@Composable
fun MarkdownContent(
    text: String,
    onCopyCode: (String) -> Unit,
    modifier: Modifier = Modifier,
    muted: Boolean = false,
    isStreaming: Boolean = false,
) {
    val displayText = rememberThrottledStreamingText(raw = text, isStreaming = isStreaming)
    if (displayText.isBlank()) return
    val allowSyntaxHighlight = remember(displayText, isStreaming) {
        shouldHighlightCodeBlock(displayText, isStreaming)
    }
    val c = LocalAuraColors.current
    val monoFont = LocalAuraMonoFont.current
    val textColor = if (muted) c.ink2 else c.ink

    val bodyStyle = if (muted) {
        TextStyle(
            fontFamily = FontFamily.SansSerif,
            fontWeight = FontWeight.Normal,
            fontSize = 13.5.sp,
            lineHeight = 20.sp,
            color = textColor,
        )
    } else {
        TextStyle(
            fontFamily = FontFamily.SansSerif,
            fontWeight = FontWeight.Normal,
            fontSize = 15.sp,
            lineHeight = 23.5.sp,
            letterSpacing = (-0.1).sp,
            color = textColor,
        )
    }

    val linkStyle = bodyStyle.copy(
        color = textColor,
        fontWeight = FontWeight.Medium,
        textDecoration = TextDecoration.Underline,
    )

    val colors = markdownColor(
        text = textColor,
        codeBackground = c.surface,
        inlineCodeBackground = c.surface2,
        dividerColor = c.hairline,
        tableBackground = c.surface,
    )

    val typography = markdownTypography(
        h1 = TextStyle(
            fontFamily = FontFamily.SansSerif,
            fontWeight = FontWeight.SemiBold,
            fontSize = 19.5.sp,
            lineHeight = 26.sp,
            letterSpacing = (-0.3).sp,
            color = textColor,
        ),
        h2 = TextStyle(
            fontFamily = FontFamily.SansSerif,
            fontWeight = FontWeight.SemiBold,
            fontSize = 17.sp,
            lineHeight = 24.sp,
            letterSpacing = (-0.2).sp,
            color = textColor,
        ),
        h3 = TextStyle(
            fontFamily = FontFamily.SansSerif,
            fontWeight = FontWeight.SemiBold,
            fontSize = 15.5.sp,
            lineHeight = 22.sp,
            color = textColor,
        ),
        h4 = TextStyle(
            fontFamily = FontFamily.SansSerif,
            fontWeight = FontWeight.SemiBold,
            fontSize = 14.5.sp,
            lineHeight = 21.sp,
            color = c.ink2,
        ),
        h5 = TextStyle(
            fontFamily = FontFamily.SansSerif,
            fontWeight = FontWeight.SemiBold,
            fontSize = 13.5.sp,
            lineHeight = 20.sp,
            color = c.ink2,
        ),
        h6 = TextStyle(
            fontFamily = FontFamily.SansSerif,
            fontWeight = FontWeight.SemiBold,
            fontSize = 13.sp,
            lineHeight = 19.sp,
            color = c.ink2,
        ),
        text = bodyStyle,
        code = TextStyle(
            fontFamily = monoFont,
            fontWeight = FontWeight.Normal,
            fontSize = 12.5.sp,
            lineHeight = 19.sp,
            color = c.ink,
        ),
        inlineCode = bodyStyle.copy(
            fontFamily = monoFont,
            fontSize = if (muted) 12.sp else 13.sp,
            color = textColor,
        ),
        quote = bodyStyle.copy(
            fontStyle = FontStyle.Italic,
            color = c.ink2,
        ),
        paragraph = bodyStyle,
        ordered = bodyStyle,
        bullet = bodyStyle,
        list = bodyStyle,
        link = linkStyle,
        textLink = TextLinkStyles(style = linkStyle.toSpanStyle()),
        table = TextStyle(
            fontFamily = FontFamily.SansSerif,
            fontWeight = FontWeight.Normal,
            fontSize = 13.5.sp,
            lineHeight = 20.sp,
            color = textColor,
        ),
    )

    val padding = markdownPadding(
        block = 6.dp,
        list = 4.dp,
        listItemTop = 3.dp,
        listItemBottom = 3.dp,
        listIndent = 14.dp,
        codeBlock = PaddingValues(12.dp),
        blockQuote = PaddingValues(start = 12.dp, end = 12.dp, top = 8.dp, bottom = 8.dp),
        blockQuoteText = PaddingValues(vertical = 2.dp),
        blockQuoteBar = PaddingValues.Absolute(left = 0.dp, top = 0.dp, right = 0.dp, bottom = 0.dp),
    )

    val dimens = markdownDimens(
        dividerThickness = 1.dp,
        codeBackgroundCornerSize = 10.dp,
        blockQuoteThickness = 0.dp,
        tableCornerSize = 10.dp,
    )

    val components = markdownComponents(
        codeFence = { model ->
            MarkdownCodeFence(model.content, model.node, model.typography.code) { code, language, style ->
                AuraCodeCard(
                    code = code,
                    language = language,
                    style = style,
                    c = c,
                    highlightSyntax = allowSyntaxHighlight,
                    onCopyCode = onCopyCode,
                )
            }
        },
        codeBlock = { model ->
            MarkdownCodeBlock(model.content, model.node, model.typography.code) { code, language, style ->
                AuraCodeCard(
                    code = code,
                    language = language,
                    style = style,
                    c = c,
                    highlightSyntax = allowSyntaxHighlight,
                    onCopyCode = onCopyCode,
                )
            }
        },
        blockQuote = { model ->
            AuraMarkdownBlockQuote(
                content = model.content,
                node = model.node,
                style = model.typography.quote,
                c = c,
            )
        },
        table = { model ->
            AuraMarkdownTable(
                content = model.content,
                node = model.node,
                style = model.typography.table,
                c = c,
            )
        },
        horizontalRule = {
            HorizontalDivider(
                color = c.hairline,
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(vertical = 4.dp),
            )
        },
        checkbox = { model ->
            MarkdownCheckBox(model.content, model.node, model.typography.text)
        },
    )

    Markdown(
        content = displayText,
        colors = colors,
        typography = typography,
        modifier = modifier.fillMaxWidth(),
        padding = padding,
        dimens = dimens,
        flavour = SharedGfmFlavour,
        components = components,
    )
}

@Composable
private fun AuraCodeCard(
    code: String,
    language: String?,
    style: TextStyle,
    c: AuraColors,
    highlightSyntax: Boolean,
    onCopyCode: (String) -> Unit,
) {
    val haptics = LocalHapticFeedback.current
    var copied by remember(code) { mutableStateOf(false) }

    LaunchedEffect(copied) {
        if (copied) {
            delay(1_500L)
            copied = false
        }
    }

    val highlighted = remember(code, language, c.isDark, highlightSyntax) {
        if (highlightSyntax) {
            buildSyntaxHighlightedCode(code = code, language = language, isDark = c.isDark)
        } else {
            AnnotatedString(code)
        }
    }

    val displayLang = language?.trim()?.ifBlank { null } ?: "code"

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .padding(vertical = 4.dp)
            .clip(RoundedCornerShape(10.dp))
            .background(c.surface)
            .border(1.dp, c.hairline, RoundedCornerShape(10.dp)),
    ) {
        DisableSelection {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(horizontal = 12.dp, vertical = 7.dp),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Text(
                    text = displayLang,
                    fontFamily = FontFamily.Monospace,
                    fontSize = 11.sp,
                    color = c.ink3,
                )
                Row(
                    modifier = Modifier
                        .sizeIn(minWidth = 48.dp, minHeight = 48.dp)
                        .clip(RoundedCornerShape(8.dp))
                        .clickable(role = Role.Button) {
                            haptics.performHapticFeedback(HapticFeedbackType.TextHandleMove)
                            onCopyCode(code)
                            copied = true
                        }
                        .padding(horizontal = 8.dp, vertical = 6.dp),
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
        }
        HorizontalDivider(color = c.hairline)
        Box(
            modifier = Modifier
                .fillMaxWidth()
                .horizontalScroll(rememberScrollState())
                .padding(12.dp),
        ) {
            Text(
                text = highlighted,
                style = style,
                color = c.ink,
            )
        }
    }
}

@Composable
private fun AuraMarkdownBlockQuote(
    content: String,
    node: ASTNode,
    style: TextStyle,
    c: AuraColors,
) {
    val barColor = c.hairlineStrong
    Box(
        modifier = Modifier
            .fillMaxWidth()
            .padding(vertical = 2.dp)
            .clip(RoundedCornerShape(topEnd = 10.dp, bottomEnd = 10.dp))
            .background(c.surface)
            .drawBehind {
                val barPx = 3.dp.toPx()
                drawLine(
                    color = barColor,
                    start = Offset(barPx / 2f, 0f),
                    end = Offset(barPx / 2f, size.height),
                    strokeWidth = barPx,
                )
            },
    ) {
        MarkdownBlockQuote(content = content, node = node, style = style)
    }
}

@Composable
private fun AuraMarkdownTable(
    content: String,
    node: ASTNode,
    style: TextStyle,
    c: AuraColors,
) {
    val annotator = annotatorSettings()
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

    val colWidths = remember(content, node) {
        List(colCount) { col ->
            val headerLen = headerCells.getOrNull(col)?.getTextInNode(content)?.toString()?.trim()?.length ?: 0
            val maxRowLen = rowNodes.maxOfOrNull { row ->
                row.children.filter { it.type == GFMTokenTypes.CELL }
                    .getOrNull(col)
                    ?.getTextInNode(content)
                    ?.toString()
                    ?.trim()
                    ?.length
                    ?: 0
            } ?: 0
            val chars = maxOf(headerLen, maxRowLen).coerceIn(8, 28)
            (chars * 8 + 28).dp
        }
    }

    val headerStyle = style.copy(
        fontSize = 12.5.sp,
        lineHeight = 18.sp,
        fontWeight = FontWeight.SemiBold,
        color = c.ink,
    )

    Box(
        modifier = Modifier
            .fillMaxWidth()
            .padding(vertical = 4.dp)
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
                verticalAlignment = Alignment.CenterVertically,
            ) {
                headerCells.forEachIndexed { colIdx, cell ->
                    val cellText = content.buildMarkdownAnnotatedString(
                        textNode = cell,
                        style = headerStyle,
                        annotatorSettings = annotator,
                    )
                    Text(
                        text = cellText,
                        style = headerStyle,
                        modifier = Modifier
                            .width(colWidths[colIdx])
                            .padding(horizontal = 12.dp, vertical = 9.dp),
                    )
                }
            }
            rowNodes.forEach { row ->
                HorizontalDivider(color = c.hairline)
                val cells = row.children.filter { it.type == GFMTokenTypes.CELL }
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    verticalAlignment = Alignment.Top,
                ) {
                    for (colIdx in 0 until colCount) {
                        val cell = cells.getOrNull(colIdx)
                        val cellText = if (cell != null) {
                            content.buildMarkdownAnnotatedString(
                                textNode = cell,
                                style = style,
                                annotatorSettings = annotator,
                            )
                        } else {
                            AnnotatedString("")
                        }
                        Text(
                            text = cellText,
                            style = style,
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
