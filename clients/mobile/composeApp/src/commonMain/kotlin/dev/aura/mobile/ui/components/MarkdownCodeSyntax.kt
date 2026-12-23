package dev.aura.mobile.ui.components

import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontStyle
import androidx.compose.ui.text.font.FontWeight
import dev.snipme.highlights.model.SyntaxLanguage

private val FallbackTokenLanguages = setOf(
    "yaml", "yml", "toml", "ini", "env", "dotenv",
    "sql", "html", "htm", "xml", "svg", "css", "scss",
    "dockerfile", "docker", "hcl", "tf", "terraform", "json", "jsonc", "md", "markdown",
)

private val SqlKeywords = Regex(
    "\\b(SELECT|FROM|WHERE|INSERT|INTO|VALUES|UPDATE|SET|DELETE|CREATE|TABLE|INDEX|DROP|ALTER|JOIN|LEFT|RIGHT|INNER|OUTER|ON|GROUP|BY|ORDER|LIMIT|OFFSET|AND|OR|NOT|NULL|AS|DISTINCT|HAVING|UNION|PRIMARY|KEY|FOREIGN|REFERENCES|BEGIN|COMMIT|ROLLBACK|PRAGMA|WITH|CASE|WHEN|THEN|ELSE|END)\\b",
    RegexOption.IGNORE_CASE,
)

private val DockerfileKeywords = Regex(
    "^\\s*(FROM|RUN|CMD|LABEL|EXPOSE|ENV|ADD|COPY|ENTRYPOINT|VOLUME|USER|WORKDIR|ARG|ONBUILD|STOPSIGNAL|HEALTHCHECK|SHELL)\\b",
    setOf(RegexOption.MULTILINE, RegexOption.IGNORE_CASE),
)

private val YamlKeyRegex = Regex("^(\\s*[A-Za-z0-9_.-]+)(\\s*:)", RegexOption.MULTILINE)
private val StringRegex = Regex("\"(?:\\\\.|[^\"\\\\])*\"|'(?:\\\\.|[^'\\\\])*'")
private val HashCommentRegex = Regex("#[^\\n]*")
private val SqlCommentRegex = Regex("--[^\\n]*")
private val XmlTagRegex = Regex("</?[A-Za-z][A-Za-z0-9:_-]*|/?\\s*>")
private val CssPropRegex = Regex("([a-z-]+)(\\s*:)")
private val NumberRegex = Regex("\\b\\d+(?:\\.\\d+)?\\b")
private val BoolNullRegex = Regex("\\b(true|false|null|nil)\\b", RegexOption.IGNORE_CASE)

fun isFallbackHighlightedLanguage(raw: String?): Boolean {
    val clean = raw?.trim()?.lowercase()?.substringBefore(' ').orEmpty()
    return clean in FallbackTokenLanguages
}

private const val MAX_HIGHLIGHT_CHARS = 64_000

fun buildRichSyntaxHighlightedCode(
    code: String,
    language: String?,
    isDark: Boolean,
): AnnotatedString {
    if (code.isEmpty()) return AnnotatedString("")
    if (code.length > MAX_HIGHLIGHT_CHARS) return AnnotatedString(code)
    val clean = language?.trim()?.lowercase()?.substringBefore(' ').orEmpty()
    val resolved = resolveSyntaxLanguage(clean)
    if (resolved != SyntaxLanguage.DEFAULT && clean != "json" && clean != "jsonc") {
        return buildSyntaxHighlightedCode(code = code, language = clean, isDark = isDark)
    }
    if (clean !in FallbackTokenLanguages) {
        return buildSyntaxHighlightedCode(code = code, language = clean, isDark = isDark)
    }

    val kwColor = if (isDark) Color(0xFFC98CF9) else Color(0xFF8925A8)
    val strColor = if (isDark) Color(0xFF8AD69F) else Color(0xFF1A6B3C)
    val numColor = if (isDark) Color(0xFFE8B068) else Color(0xFFA1520A)
    val commentColor = if (isDark) Color(0xFF858594) else Color(0xFF666672)
    val attrColor = if (isDark) Color(0xFF6AD3E0) else Color(0xFF0F6277)

    return buildAnnotatedString {
        append(code)
        NumberRegex.findAll(code).forEach { m ->
            addStyle(SpanStyle(color = numColor), m.range.first, m.range.last + 1)
        }
        BoolNullRegex.findAll(code).forEach { m ->
            addStyle(SpanStyle(color = kwColor, fontWeight = FontWeight.Medium), m.range.first, m.range.last + 1)
        }
        when (clean) {
            "sql" -> {
                SqlKeywords.findAll(code).forEach { m ->
                    addStyle(SpanStyle(color = kwColor, fontWeight = FontWeight.SemiBold), m.range.first, m.range.last + 1)
                }
            }
            "dockerfile", "docker" -> {
                DockerfileKeywords.findAll(code).forEach { m ->
                    val g = m.groups[1]?.value ?: return@forEach
                    val start = code.indexOf(g, m.range.first)
                    if (start >= 0) {
                        addStyle(SpanStyle(color = kwColor, fontWeight = FontWeight.SemiBold), start, start + g.length)
                    }
                }
            }
            "html", "htm", "xml", "svg" -> {
                XmlTagRegex.findAll(code).forEach { m ->
                    addStyle(SpanStyle(color = attrColor, fontWeight = FontWeight.Medium), m.range.first, m.range.last + 1)
                }
            }
            "css", "scss" -> {
                CssPropRegex.findAll(code).forEach { m ->
                    val g = m.groups[1]?.value ?: return@forEach
                    val start = code.indexOf(g, m.range.first)
                    if (start >= 0) {
                        addStyle(SpanStyle(color = attrColor), start, start + g.length)
                    }
                }
            }
            else -> {
                YamlKeyRegex.findAll(code).forEach { m ->
                    val g = m.groups[1]?.value ?: return@forEach
                    val start = code.indexOf(g, m.range.first)
                    if (start >= 0) {
                        addStyle(SpanStyle(color = attrColor, fontWeight = FontWeight.Medium), start, start + g.length)
                    }
                }
            }
        }
        StringRegex.findAll(code).forEach { m ->
            addStyle(SpanStyle(color = strColor), m.range.first, m.range.last + 1)
        }
        val commentRe = if (clean == "sql") SqlCommentRegex else HashCommentRegex
        if (clean != "json" && clean != "html" && clean != "htm" && clean != "xml" && clean != "svg") {
            commentRe.findAll(code).forEach { m ->
                addStyle(SpanStyle(color = commentColor, fontStyle = FontStyle.Italic), m.range.first, m.range.last + 1)
            }
        }
    }
}
