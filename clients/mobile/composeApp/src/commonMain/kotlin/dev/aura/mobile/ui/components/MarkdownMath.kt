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
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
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
import androidx.compose.ui.hapticfeedback.HapticFeedbackType
import androidx.compose.ui.platform.LocalHapticFeedback
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.TextUnit
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.theme.AuraColors
import dev.aura.mobile.ui.theme.AuraTouchTarget
import kotlinx.coroutines.delay

sealed interface MarkdownMathSegment {
    data class Markdown(val content: String) : MarkdownMathSegment
    data class DisplayMath(val latex: String) : MarkdownMathSegment
}

sealed interface MathNode {
    data class Literal(val text: String, val italic: Boolean = false, val bold: Boolean = false) : MathNode
    data class Fraction(val numerator: List<MathNode>, val denominator: List<MathNode>) : MathNode
    data class Sqrt(val inner: List<MathNode>) : MathNode
    data class Script(val base: MathNode, val sup: List<MathNode>?, val sub: List<MathNode>?) : MathNode
    data class Group(val children: List<MathNode>) : MathNode
    data class Matrix(val rows: List<List<List<MathNode>>>) : MathNode
}

private val LatexSymbols = mapOf(
    "alpha" to "α", "beta" to "β", "gamma" to "γ", "delta" to "δ", "epsilon" to "ε", "varepsilon" to "ε",
    "zeta" to "ζ", "eta" to "η", "theta" to "θ", "vartheta" to "ϑ", "iota" to "ι", "kappa" to "κ",
    "lambda" to "λ", "mu" to "μ", "nu" to "ν", "xi" to "ξ", "pi" to "π", "rho" to "ρ",
    "sigma" to "σ", "tau" to "τ", "upsilon" to "υ", "phi" to "φ", "varphi" to "φ", "chi" to "χ",
    "psi" to "ψ", "omega" to "ω",
    "Gamma" to "Γ", "Delta" to "Δ", "Theta" to "Θ", "Lambda" to "Λ", "Xi" to "Ξ", "Pi" to "Π",
    "Sigma" to "Σ", "Phi" to "Φ", "Psi" to "Ψ", "Omega" to "Ω",
    "sum" to "∑", "prod" to "∏", "int" to "∫", "iint" to "∬", "oint" to "∮",
    "infty" to "∞", "partial" to "∂", "nabla" to "∇", "pm" to "±", "mp" to "∓",
    "times" to "×", "div" to "÷", "cdot" to "·", "cdots" to "⋯", "ldots" to "…", "dots" to "…",
    "le" to "≤", "leq" to "≤", "ge" to "≥", "geq" to "≥", "ne" to "≠", "neq" to "≠",
    "approx" to "≈", "equiv" to "≡", "sim" to "∼", "propto" to "∝",
    "to" to "→", "rightarrow" to "→", "leftarrow" to "←", "leftrightarrow" to "↔",
    "Rightarrow" to "⇒", "Leftarrow" to "⇐", "Leftrightarrow" to "⇔", "iff" to "⇔", "implies" to "⇒",
    "mapsto" to "↦", "in" to "∈", "notin" to "∉", "subset" to "⊂", "subseteq" to "⊆",
    "supset" to "⊃", "supseteq" to "⊇", "cup" to "∪", "cap" to "∩", "emptyset" to "∅",
    "forall" to "∀", "exists" to "∃", "neg" to "¬", "land" to "∧", "lor" to "∨",
    "angle" to "∠", "degree" to "°", "circ" to "∘", "star" to "★", "bullet" to "•",
    "quad" to "  ", "qquad" to "    ", "," to " ", ";" to " ", "!" to "",
    "{" to "{", "}" to "}", "%" to "%", "_" to "_", "$" to "$",
)

private val SuperscriptChars = mapOf(
    '0' to '⁰', '1' to '¹', '2' to '²', '3' to '³', '4' to '⁴',
    '5' to '⁵', '6' to '⁶', '7' to '⁷', '8' to '⁸', '9' to '⁹',
    '+' to '⁺', '-' to '⁻', '=' to '⁼', '(' to '⁽', ')' to '⁾',
    'n' to 'ⁿ', 'i' to 'ⁱ',
)

private val SubscriptChars = mapOf(
    '0' to '₀', '1' to '₁', '2' to '₂', '3' to '₃', '4' to '₄',
    '5' to '₅', '6' to '₆', '7' to '₇', '8' to '₈', '9' to '₉',
    '+' to '₊', '-' to '₋', '=' to '₌', '(' to '₍', ')' to '₎',
    'a' to 'ₐ', 'e' to 'ₑ', 'i' to 'ᵢ', 'j' to 'ⱼ', 'k' to 'ₖ',
    'm' to 'ₘ', 'n' to 'ₙ', 'o' to 'ₒ', 'p' to 'ₚ', 'r' to 'ᵣ',
    's' to 'ₛ', 't' to 'ₜ', 'u' to 'ᵤ', 'v' to 'ᵥ', 'x' to 'ₓ',
)

private val MathSignalRegex = Regex("[\\\\^_{}=+\\-*/<>|()\\[\\]]")
private val CurrencyStartRegex = Regex("^\\d+(?:[.,]\\d+)?(?:\\s*[kKmMbB])?(?:\\s|$|[.,;:!?)])")
private val PureProseBetweenDollarsRegex = Regex("^[0-9.,]+(?:\\s+[a-zA-Z]{2,})+\\s*$")
private val ShortMathVarRegex = Regex("^[a-zA-Z][a-zA-Z0-9]*$")

private fun isLikelyInlineMath(inner: String): Boolean {
    val trimmed = inner.trim()
    if (trimmed.isEmpty() || trimmed.length > 240) return false
    if (inner.startsWith(' ') || inner.endsWith(' ')) return false
    if (CurrencyStartRegex.containsMatchIn(trimmed) && !MathSignalRegex.containsMatchIn(trimmed.replace(Regex("^[0-9.,]+"), ""))) {
        return false
    }
    if (PureProseBetweenDollarsRegex.matches(trimmed)) return false
    if (MathSignalRegex.containsMatchIn(trimmed)) return true
    if (ShortMathVarRegex.matches(trimmed) && trimmed.length <= 4) return true
    return false
}

fun formatInlineLatexToPlainMath(latex: String): String {
    val nodes = parseLatexExpression(latex)
    return renderMathNodesToUnicode(nodes)
}

private fun renderMathNodesToUnicode(nodes: List<MathNode>): String {
    val sb = StringBuilder()
    for (node in nodes) {
        when (node) {
            is MathNode.Literal -> sb.append(node.text)
            is MathNode.Group -> sb.append(renderMathNodesToUnicode(node.children))
            is MathNode.Fraction -> {
                val n = renderMathNodesToUnicode(node.numerator).trim()
                val d = renderMathNodesToUnicode(node.denominator).trim()
                sb.append("($n)/($d)")
            }
            is MathNode.Sqrt -> {
                val inner = renderMathNodesToUnicode(node.inner).trim()
                sb.append("√($inner)")
            }
            is MathNode.Script -> {
                sb.append(renderMathNodesToUnicode(listOf(node.base)))
                node.sub?.let { sub ->
                    val rendered = renderMathNodesToUnicode(sub)
                    if (rendered.all { it in SubscriptChars }) {
                        rendered.forEach { ch -> sb.append(SubscriptChars[ch] ?: ch) }
                    } else {
                        sb.append("_($rendered)")
                    }
                }
                node.sup?.let { sup ->
                    val rendered = renderMathNodesToUnicode(sup)
                    if (rendered.all { it in SuperscriptChars }) {
                        rendered.forEach { ch -> sb.append(SuperscriptChars[ch] ?: ch) }
                    } else {
                        sb.append("^($rendered)")
                    }
                }
            }
            is MathNode.Matrix -> {
                sb.append(
                    node.rows.joinToString("; ") { row ->
                        row.joinToString(", ") { cell -> renderMathNodesToUnicode(cell).trim() }
                    },
                )
            }
        }
    }
    return sb.toString()
}

private fun escapeInlineMathForMarkdown(text: String): String {
    val sb = StringBuilder(text.length)
    for (ch in text) {
        if (ch == '_' || ch == '*' || ch == '~' || ch == '[' || ch == ']' || ch == '`') {
            sb.append('\\')
        }
        sb.append(ch)
    }
    return sb.toString()
}

fun transformInlineMathInLine(line: String): String {
    if (!line.contains('$')) return line
    val out = StringBuilder(line.length)
    var i = 0
    var inCodeTicks = 0
    while (i < line.length) {
        val ch = line[i]
        if (ch == '`') {
            var run = 0
            while (i + run < line.length && line[i + run] == '`') run++
            if (inCodeTicks == 0) inCodeTicks = run else if (inCodeTicks == run) inCodeTicks = 0
            out.append(line, i, i + run)
            i += run
            continue
        }
        if (inCodeTicks > 0) {
            out.append(ch)
            i++
            continue
        }
        if (
            (ch == 'h' || ch == 'H') &&
            (line.regionMatches(i, "https://", 0, 8, ignoreCase = true) ||
                line.regionMatches(i, "http://", 0, 7, ignoreCase = true))
        ) {
            var end = i
            while (end < line.length && !line[end].isWhitespace() && line[end] !in "<>)\"'`") {
                end++
            }
            out.append(line, i, end)
            i = end
            continue
        }
        if (ch == '\\' && i + 1 < line.length && line[i + 1] == '$') {
            out.append('$')
            i += 2
            continue
        }
        if (ch == '$' && (i + 1 >= line.length || line[i + 1] != '$')) {
            val prev = if (i > 0) line[i - 1] else '\u0000'
            if (prev.isLetterOrDigit()) {
                out.append(ch)
                i++
                continue
            }
            var close = -1
            var scan = i + 1
            while (scan < line.length) {
                if (line[scan] == '\\') {
                    scan += 2
                    continue
                }
                if (line[scan] == '`') break
                if (line[scan] == '$') {
                    if (scan + 1 < line.length && line[scan + 1] == '$') break
                    close = scan
                    break
                }
                scan++
            }
            if (close > i + 1) {
                val inner = line.substring(i + 1, close)
                val after = if (close + 1 < line.length) line[close + 1] else '\u0000'
                if (!after.isDigit() && isLikelyInlineMath(inner)) {
                    out.append(escapeInlineMathForMarkdown(formatInlineLatexToPlainMath(inner)))
                    i = close + 1
                    continue
                }
            }
        }
        out.append(ch)
        i++
    }
    return out.toString()
}

fun splitMarkdownMathSegments(raw: String, isStreaming: Boolean = false): List<MarkdownMathSegment> {
    if (raw.isEmpty()) return emptyList()
    val lines = raw.replace("\r\n", "\n").split('\n')
    val segments = mutableListOf<MarkdownMathSegment>()
    val mdBuf = mutableListOf<String>()
    val mathBuf = mutableListOf<String>()
    var inFenceChar: Char? = null
    var inFenceLen = 0
    var inDisplayMath = false

    fun flushMd() {
        if (mdBuf.isNotEmpty()) {
            val joined = mdBuf.joinToString("\n")
            if (joined.isNotBlank()) {
                segments += MarkdownMathSegment.Markdown(joined)
            }
            mdBuf.clear()
        }
    }

    for (line in lines) {
        val trimmed = line.trimStart()
        if (trimmed.length >= 3 && (trimmed[0] == '`' || trimmed[0] == '~')) {
            val ch = trimmed[0]
            var run = 0
            while (run < trimmed.length && trimmed[run] == ch) run++
            val rest = trimmed.substring(run).trim()
            if (run >= 3) {
                if (inFenceChar == null && !(ch == '`' && '`' in rest)) {
                    inFenceChar = ch
                    inFenceLen = run
                    mdBuf += line
                    continue
                }
                if (inFenceChar == ch && run >= inFenceLen && rest.isEmpty()) {
                    inFenceChar = null
                    inFenceLen = 0
                    mdBuf += line
                    continue
                }
            }
        }
        if (inFenceChar != null) {
            mdBuf += line
            continue
        }

        val fullTrim = line.trim()
        if (!inDisplayMath && fullTrim.startsWith("$$") && fullTrim.endsWith("$$") && fullTrim.length > 4) {
            val inner = fullTrim.removePrefix("$$").removeSuffix("$$").trim()
            if (inner.isNotEmpty()) {
                flushMd()
                segments += MarkdownMathSegment.DisplayMath(inner)
                continue
            }
        }

        if (!inDisplayMath && fullTrim.startsWith("$$") && !fullTrim.endsWith("$$")) {
            val inner = fullTrim.removePrefix("$$").trim()
            flushMd()
            inDisplayMath = true
            mathBuf.clear()
            if (inner.isNotEmpty()) mathBuf += inner
            continue
        }

        if (fullTrim == "$$") {
            if (!inDisplayMath) {
                flushMd()
                inDisplayMath = true
                mathBuf.clear()
            } else {
                val latex = mathBuf.joinToString("\n").trim()
                if (latex.isNotEmpty()) {
                    segments += MarkdownMathSegment.DisplayMath(latex)
                }
                mathBuf.clear()
                inDisplayMath = false
            }
            continue
        }

        if (inDisplayMath) {
            mathBuf += line
        } else {
            mdBuf += transformInlineMathInLine(line)
        }
    }

    if (inDisplayMath && mathBuf.isNotEmpty()) {
        if (isStreaming) {
            mdBuf += "$$"
            mdBuf.addAll(mathBuf)
        } else {
            segments += MarkdownMathSegment.DisplayMath(mathBuf.joinToString("\n").trim())
        }
    }
    flushMd()
    return segments
}

private const val MAX_MATH_CHARS = 8_192
private const val MAX_MATH_DEPTH = 32

fun parseLatexExpression(latex: String): List<MathNode> {
    val trimmed = latex.trim()
    if (trimmed.isEmpty()) return emptyList()
    if (trimmed.length > MAX_MATH_CHARS) {
        return listOf(MathNode.Literal(trimmed.take(MAX_MATH_CHARS)))
    }
    val parser = LatexParser(trimmed)
    return parser.parseSequence(stopChar = null, depth = 0)
}

private class LatexParser(private val src: String) {
    private var pos = 0

    fun parseSequence(stopChar: Char?, depth: Int): List<MathNode> {
        if (depth >= MAX_MATH_DEPTH) {
            val rest = if (stopChar != null) {
                val end = src.indexOf(stopChar, pos)
                if (end >= 0) {
                    val s = src.substring(pos, end)
                    pos = end + 1
                    s
                } else {
                    val s = src.substring(pos)
                    pos = src.length
                    s
                }
            } else {
                val s = src.substring(pos)
                pos = src.length
                s
            }
            return if (rest.isEmpty()) emptyList() else listOf(MathNode.Literal(rest))
        }
        val nodes = mutableListOf<MathNode>()
        while (pos < src.length) {
            val ch = src[pos]
            if (stopChar != null && ch == stopChar) {
                pos++
                break
            }
            when {
                ch.isWhitespace() -> {
                    pos++
                    if (nodes.isNotEmpty() && nodes.lastOrNull() != MathNode.Literal(" ")) {
                        nodes += MathNode.Literal(" ")
                    }
                }
                ch == '{' -> {
                    pos++
                    val group = MathNode.Group(parseSequence('}', depth + 1))
                    nodes += attachScripts(group, depth + 1)
                }
                ch == '\\' -> {
                    val parsed = parseCommand(depth + 1)
                    if (parsed != null) nodes += attachScripts(parsed, depth + 1)
                }
                ch == '^' || ch == '_' -> {
                    val prev = if (nodes.isNotEmpty()) nodes.removeAt(nodes.lastIndex) else MathNode.Literal("")
                    nodes += attachScripts(prev, depth + 1)
                }
                else -> {
                    pos++
                    val literal = MathNode.Literal(ch.toString(), italic = ch.isLetter())
                    nodes += attachScripts(literal, depth + 1)
                }
            }
        }
        return nodes
    }

    private fun attachScripts(base: MathNode, depth: Int): MathNode {
        var sup: List<MathNode>? = null
        var sub: List<MathNode>? = null
        while (pos < src.length) {
            skipWhitespace()
            if (pos >= src.length) break
            val ch = src[pos]
            if (ch == '^' && sup == null) {
                pos++
                sup = parseSingleArg(depth + 1)
            } else if (ch == '_' && sub == null) {
                pos++
                sub = parseSingleArg(depth + 1)
            } else {
                break
            }
        }
        return if (sup != null || sub != null) MathNode.Script(base, sup, sub) else base
    }

    private fun parseSingleArg(depth: Int): List<MathNode> {
        skipWhitespace()
        if (pos >= src.length) return emptyList()
        return when (src[pos]) {
            '{' -> {
                pos++
                parseSequence('}', depth + 1)
            }
            '\\' -> listOfNotNull(parseCommand(depth + 1))
            else -> {
                val ch = src[pos++]
                listOf(MathNode.Literal(ch.toString(), italic = ch.isLetter()))
            }
        }
    }

    private fun parseCommand(depth: Int): MathNode? {
        pos++
        if (pos >= src.length) return null
        val start = pos
        if (!src[pos].isLetter()) {
            val single = src[pos++].toString()
            return LatexSymbols[single]?.let { MathNode.Literal(it) } ?: MathNode.Literal(single)
        }
        while (pos < src.length && src[pos].isLetter()) pos++
        val cmd = src.substring(start, pos)
        if (depth >= MAX_MATH_DEPTH) {
            return LatexSymbols[cmd]?.let { MathNode.Literal(it) } ?: MathNode.Literal(cmd)
        }
        return when (cmd) {
            "frac", "dfrac", "tfrac" -> {
                val num = parseSingleArg(depth + 1)
                val den = parseSingleArg(depth + 1)
                MathNode.Fraction(num, den)
            }
            "sqrt" -> {
                skipWhitespace()
                if (pos < src.length && src[pos] == '[') {
                    while (pos < src.length && src[pos] != ']') pos++
                    if (pos < src.length) pos++
                }
                MathNode.Sqrt(parseSingleArg(depth + 1))
            }
            "text", "mathrm", "operatorname" -> {
                val inner = renderMathNodesToUnicode(parseSingleArg(depth + 1))
                MathNode.Literal(inner, italic = false)
            }
            "mathbf", "boldsymbol" -> {
                val inner = renderMathNodesToUnicode(parseSingleArg(depth + 1))
                MathNode.Literal(inner, italic = false, bold = true)
            }
            "left", "right" -> {
                skipWhitespace()
                if (pos < src.length) {
                    val delim = src[pos++]
                    if (delim == '.') null else MathNode.Literal(delim.toString())
                } else {
                    null
                }
            }
            "begin" -> parseEnvironment(depth + 1)
            else -> LatexSymbols[cmd]?.let { MathNode.Literal(it) } ?: MathNode.Literal(cmd, italic = false)
        }
    }

    private fun parseEnvironment(depth: Int): MathNode? {
        val envName = renderMathNodesToUnicode(parseSingleArg(depth + 1)).trim()
        val endMarker = "\\end{$envName}"
        val endIdx = src.indexOf(endMarker, pos)
        if (endIdx < 0) return null
        val body = src.substring(pos, endIdx)
        pos = endIdx + endMarker.length
        val rows = body.split("\\\\")
            .map { it.trim() }
            .filter { it.isNotEmpty() }
            .map { rowStr ->
                rowStr.split('&').map { cell -> LatexParser(cell.trim()).parseSequence(null, depth + 1) }
            }
        return if (rows.isEmpty()) null else MathNode.Matrix(rows)
    }

    private fun skipWhitespace() {
        while (pos < src.length && src[pos].isWhitespace()) pos++
    }
}

@Composable
internal fun AuraMathDisplayCard(
    latex: String,
    c: AuraColors,
    onCopyLatex: (String) -> Unit,
) {
    val haptics = LocalHapticFeedback.current
    var copied by remember(latex) { mutableStateOf(false) }

    LaunchedEffect(copied) {
        if (copied) {
            delay(1_500L)
            copied = false
        }
    }

    val ast = remember(latex) { parseLatexExpression(latex) }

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
                    .background(c.surface2)
                    .padding(start = 12.dp, end = 4.dp),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Text(
                    text = "math",
                    fontFamily = FontFamily.Monospace,
                    fontSize = 11.sp,
                    color = c.ink3,
                )
                Box(
                    modifier = Modifier
                        .defaultMinSize(minWidth = AuraTouchTarget, minHeight = AuraTouchTarget)
                        .clickable(role = Role.Button) {
                            haptics.performHapticFeedback(HapticFeedbackType.TextHandleMove)
                            onCopyLatex(latex)
                            copied = true
                        },
                    contentAlignment = Alignment.Center,
                ) {
                    Row(
                        modifier = Modifier.padding(horizontal = 8.dp, vertical = 5.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(4.dp),
                    ) {
                        Icon(
                            imageVector = if (copied) AuraIcons.Check else AuraIcons.Copy,
                            contentDescription = if (copied) "Copied" else "Copy formula",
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
        HorizontalDivider(color = c.hairline)
        Box(
            modifier = Modifier
                .fillMaxWidth()
                .horizontalScroll(rememberScrollState())
                .padding(horizontal = 16.dp, vertical = 14.dp),
            contentAlignment = Alignment.Center,
        ) {
            MathNodeRow(nodes = ast, fontSize = 17.sp, c = c)
        }
    }
}

@Composable
private fun MathNodeRow(
    nodes: List<MathNode>,
    fontSize: TextUnit,
    c: AuraColors,
) {
    Row(
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(1.dp),
    ) {
        nodes.forEach { node ->
            MathNodeItem(node = node, fontSize = fontSize, c = c)
        }
    }
}

@Composable
private fun MathNodeItem(
    node: MathNode,
    fontSize: TextUnit,
    c: AuraColors,
) {
    when (node) {
        is MathNode.Literal -> {
            Text(
                text = node.text,
                fontFamily = FontFamily.Serif,
                fontSize = fontSize,
                fontStyle = if (node.italic) FontStyle.Italic else FontStyle.Normal,
                fontWeight = if (node.bold) FontWeight.Bold else FontWeight.Normal,
                color = c.ink,
            )
        }
        is MathNode.Group -> MathNodeRow(nodes = node.children, fontSize = fontSize, c = c)
        is MathNode.Fraction -> {
            val childSize = (fontSize.value * 0.82f).coerceAtLeast(11f).sp
            Column(
                modifier = Modifier
                    .width(IntrinsicSize.Max)
                    .padding(horizontal = 4.dp),
                horizontalAlignment = Alignment.CenterHorizontally,
            ) {
                MathNodeRow(nodes = node.numerator, fontSize = childSize, c = c)
                HorizontalDivider(
                    color = c.ink,
                    thickness = 1.dp,
                    modifier = Modifier
                        .fillMaxWidth()
                        .padding(vertical = 2.dp),
                )
                MathNodeRow(nodes = node.denominator, fontSize = childSize, c = c)
            }
        }
        is MathNode.Sqrt -> {
            Row(verticalAlignment = Alignment.CenterVertically) {
                Text(
                    text = "√",
                    fontFamily = FontFamily.Serif,
                    fontSize = (fontSize.value * 1.15f).sp,
                    color = c.ink,
                )
                Column(modifier = Modifier.width(IntrinsicSize.Max)) {
                    HorizontalDivider(color = c.ink, thickness = 1.dp, modifier = Modifier.fillMaxWidth())
                    Box(modifier = Modifier.padding(horizontal = 3.dp, vertical = 1.dp)) {
                        MathNodeRow(nodes = node.inner, fontSize = fontSize, c = c)
                    }
                }
            }
        }
        is MathNode.Script -> {
            val scriptSize = (fontSize.value * 0.72f).coerceAtLeast(10f).sp
            Row(verticalAlignment = Alignment.CenterVertically) {
                MathNodeItem(node = node.base, fontSize = fontSize, c = c)
                Column(
                    verticalArrangement = Arrangement.spacedBy(0.dp),
                    horizontalAlignment = Alignment.Start,
                ) {
                    if (node.sup != null) {
                        MathNodeRow(nodes = node.sup, fontSize = scriptSize, c = c)
                    }
                    if (node.sub != null) {
                        MathNodeRow(nodes = node.sub, fontSize = scriptSize, c = c)
                    }
                }
            }
        }
        is MathNode.Matrix -> {
            Column(
                verticalArrangement = Arrangement.spacedBy(4.dp),
                modifier = Modifier.padding(horizontal = 6.dp),
            ) {
                node.rows.forEach { row ->
                    Row(
                        horizontalArrangement = Arrangement.spacedBy(12.dp),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        row.forEach { cell ->
                            MathNodeRow(nodes = cell, fontSize = (fontSize.value * 0.9f).sp, c = c)
                        }
                    }
                }
            }
        }
    }
}
