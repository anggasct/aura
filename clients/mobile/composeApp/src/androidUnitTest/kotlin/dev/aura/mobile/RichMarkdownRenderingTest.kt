package dev.aura.mobile

import androidx.compose.ui.text.style.TextAlign
import dev.aura.mobile.ui.components.DiffLineKind
import dev.aura.mobile.ui.components.MarkdownCalloutKind
import dev.aura.mobile.ui.components.MarkdownMathSegment
import dev.aura.mobile.ui.components.MathNode
import dev.aura.mobile.ui.components.MobileMermaidDiagram
import dev.aura.mobile.ui.components.MobileMermaidResult
import dev.aura.mobile.ui.components.buildRichSyntaxHighlightedCode
import dev.aura.mobile.ui.components.classifyDiffLine
import dev.aura.mobile.ui.components.detectMarkdownCallout
import dev.aura.mobile.ui.components.formatInlineLatexToPlainMath
import dev.aura.mobile.ui.components.formatTableAsMarkdown
import dev.aura.mobile.ui.components.hasUnclosedCodeFence
import dev.aura.mobile.ui.components.hasUnclosedDisplayMath
import dev.aura.mobile.ui.components.isSafeMarkdownUrl
import dev.aura.mobile.ui.components.parseGfmMarkdownAst
import dev.aura.mobile.ui.components.parseGfmTableAlignments
import dev.aura.mobile.ui.components.parseLatexExpression
import dev.aura.mobile.ui.components.parseMobileMermaidDiagram
import dev.aura.mobile.ui.components.splitMarkdownMathSegments
import dev.aura.mobile.ui.components.transformInlineMathInLine
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.jsonArray
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import org.intellij.markdown.MarkdownElementTypes
import org.intellij.markdown.MarkdownTokenTypes
import org.intellij.markdown.flavours.gfm.GFMElementTypes
import org.intellij.markdown.flavours.gfm.GFMTokenTypes
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.io.File

class RichMarkdownRenderingTest {

    private fun loadGoldenCases(): Map<String, JsonObject> {
        val candidates = listOf(
            File("../../testdata/golden/chat-markdown-fixtures.json"),
            File("../../../testdata/golden/chat-markdown-fixtures.json"),
            File("testdata/golden/chat-markdown-fixtures.json"),
        )
        val file = candidates.firstOrNull { it.isFile }
            ?: error("Could not locate testdata/golden/chat-markdown-fixtures.json from ${File(".").absolutePath}")
        val root = Json.parseToJsonElement(file.readText()).jsonObject
        val cases = root["cases"]?.jsonArray ?: JsonArray(emptyList())
        return cases.associate { el ->
            val obj = el.jsonObject
            obj.getValue("id").jsonPrimitive.content to obj
        }
    }

    @Test
    fun goldenAlignedTableParsesAlignmentsAndFormatsCopyableMarkdown() {
        val cases = loadGoldenCases()
        val tableCase = cases.getValue("gfm-aligned-table")
        val md = tableCase.getValue("markdown").jsonPrimitive.content
        val expectedHeaders = tableCase.getValue("expectedHeaders").jsonArray.map { it.jsonPrimitive.content }

        val ast = parseGfmMarkdownAst(md)
        assertTrue(ast.children.any { it.type == GFMElementTypes.TABLE })

        val alignments = parseGfmTableAlignments(md, expectedHeaders.size)
        assertEquals(listOf(TextAlign.Start, TextAlign.Center, TextAlign.End), alignments)

        val formatted = formatTableAsMarkdown(
            headers = expectedHeaders,
            rows = listOf(listOf("Web Workspace", "Ready", "12ms")),
            alignments = alignments,
        )
        assertTrue(formatted.contains("| Component | Status | Latency |"))
        assertTrue(formatted.contains("| --- | :---: | ---: |"))
    }

    @Test
    fun goldenDiffClassifiesAddedRemovedHunkAndContextLines() {
        val cases = loadGoldenCases()
        val diffCase = cases.getValue("unified-diff")
        assertEquals(DiffLineKind.ADD, classifyDiffLine(diffCase.getValue("expectedAdded").jsonPrimitive.content))
        assertEquals(DiffLineKind.DEL, classifyDiffLine(diffCase.getValue("expectedRemoved").jsonPrimitive.content))
        assertEquals(DiffLineKind.HUNK, classifyDiffLine(diffCase.getValue("expectedHunk").jsonPrimitive.content))
        assertEquals(DiffLineKind.HUNK, classifyDiffLine("--- a/app.go"))
        assertEquals(DiffLineKind.HUNK, classifyDiffLine("+++ b/app.go"))
        assertEquals(DiffLineKind.CONTEXT, classifyDiffLine(" contextLine()"))
    }

    @Test
    fun goldenFallbackSyntaxHighlightingColorsYamlSqlDockerfileAndJson() {
        val cases = loadGoldenCases()
        val codeCase = cases.getValue("code-highlight-languages")
        val languages = codeCase.getValue("languages").jsonArray
        assertTrue(languages.isNotEmpty())
        for (item in languages) {
            val obj = item.jsonObject
            val lang = obj.getValue("lang").jsonPrimitive.content
            val code = obj.getValue("code").jsonPrimitive.content
            val dark = buildRichSyntaxHighlightedCode(code, lang, isDark = true)
            val light = buildRichSyntaxHighlightedCode(code, lang, isDark = false)
            assertEquals(code, dark.text)
            assertTrue("Expected highlight spans for $lang (dark)", dark.spanStyles.isNotEmpty())
            assertTrue("Expected highlight spans for $lang (light)", light.spanStyles.isNotEmpty())
        }
    }

    @Test
    fun goldenCalloutsDetectAllFiveKindsAndCustomTitles() {
        val cases = loadGoldenCases()
        val items = cases.getValue("callouts").getValue("items").jsonArray
        assertEquals(5, items.size)
        for (el in items) {
            val obj = el.jsonObject
            val expected = obj.getValue("calloutKind").jsonPrimitive.content.uppercase()
            val md = obj.getValue("markdown").jsonPrimitive.content
            val parsed = detectMarkdownCallout(md)
            assertNotNull("Expected callout match for $expected", parsed)
            assertEquals(MarkdownCalloutKind.valueOf(expected), parsed?.kind)
            assertTrue(parsed?.bodyMarkdown?.isNotBlank() == true)
        }
        val tip = detectMarkdownCallout("> [!TIP] Quick Shortcut\n> Press Ctrl+K to jump.")
        assertEquals("Quick Shortcut", tip?.title)
    }

    @Test
    fun goldenLatexMathParsesInlineDisplayAndPreservesCurrencyStrings() {
        val cases = loadGoldenCases()
        val mathCase = cases.getValue("latex-math-and-currency")
        val inlineMd = mathCase.getValue("inlineMarkdown").jsonPrimitive.content
        val displayMd = mathCase.getValue("displayMarkdown").jsonPrimitive.content
        val currencyMd = mathCase.getValue("currencyMarkdown").jsonPrimitive.content

        val transformedInline = transformInlineMathInLine(inlineMd)
        assertTrue(transformedInline.contains("mc²"))
        assertTrue(transformedInline.contains("α"))
        assertTrue(transformedInline.contains("≤"))

        val displaySegments = splitMarkdownMathSegments(displayMd, isStreaming = false)
        assertEquals(3, displaySegments.size)
        assertTrue(displaySegments[1] is MarkdownMathSegment.DisplayMath)
        val latex = (displaySegments[1] as MarkdownMathSegment.DisplayMath).latex
        val ast = parseLatexExpression(latex)
        assertTrue(ast.any { it is MathNode.Fraction })
        val frac = ast.first { it is MathNode.Fraction } as MathNode.Fraction
        assertTrue(frac.denominator.any { it is MathNode.Sqrt })

        val transformedCurrency = transformInlineMathInLine(currencyMd)
        assertTrue(transformedCurrency.contains("$100"))
        assertTrue(transformedCurrency.contains("$50"))
        assertTrue(transformedCurrency.contains("$75"))
        assertTrue(transformedCurrency.contains("$200"))
        assertFalse(formatInlineLatexToPlainMath("x^2 + y_1").contains('^'))
    }

    @Test
    fun goldenMermaidDiagramsParseAllFourFamiliesAndFallbackOnUnsupported() {
        val cases = loadGoldenCases()
        val mermaidCase = cases.getValue("mermaid-diagrams")
        val diagrams = mermaidCase.getValue("diagrams").jsonArray
        for (el in diagrams) {
            val obj = el.jsonObject
            val expected = obj.getValue("expectedKind").jsonPrimitive.content
            val code = obj.getValue("code").jsonPrimitive.content
            val res = parseMobileMermaidDiagram(code)
            assertTrue("Expected $expected to parse cleanly", res is MobileMermaidResult.Parsed)
            val parsed = (res as MobileMermaidResult.Parsed).diagram
            when (expected) {
                "flowchart" -> assertTrue(parsed is MobileMermaidDiagram.Flowchart)
                "sequence" -> assertTrue(parsed is MobileMermaidDiagram.Sequence)
                "state" -> assertTrue(parsed is MobileMermaidDiagram.State)
                "pie" -> assertTrue(parsed is MobileMermaidDiagram.Pie)
                else -> error("Unexpected diagram kind $expected")
            }
        }
        val unsupported = parseMobileMermaidDiagram(mermaidCase.getValue("unsupportedCode").jsonPrimitive.content)
        assertTrue(unsupported is MobileMermaidResult.Unsupported)
    }

    @Test
    fun goldenStreamingUnclosedBlocksDeferCleanly() {
        val cases = loadGoldenCases()
        val streamCase = cases.getValue("streaming-unclosed")
        val unclosedCode = streamCase.getValue("unclosedCode").jsonPrimitive.content
        val unclosedMath = streamCase.getValue("unclosedMath").jsonPrimitive.content

        assertTrue(hasUnclosedCodeFence(unclosedCode))
        assertTrue(hasUnclosedDisplayMath(unclosedMath))

        val streamingSegments = splitMarkdownMathSegments(unclosedMath, isStreaming = true)
        assertTrue(streamingSegments.none { it is MarkdownMathSegment.DisplayMath })

        assertTrue(hasUnclosedDisplayMath("Single line $$\\frac{1}{2}"))
        val singleLineStream = splitMarkdownMathSegments("$$\\frac{1}{2}", isStreaming = true)
        assertTrue(singleLineStream.none { it is MarkdownMathSegment.DisplayMath })
    }

    @Test
    fun goldenListsHostileUrlsInlineMathEscapingAndDeepLatexGuardWorkSafely() {
        val cases = loadGoldenCases()
        val listMd = cases.getValue("lists-tasks-and-rules").getValue("markdown").jsonPrimitive.content
        val listAst = parseGfmMarkdownAst(listMd)
        val types = listAst.children.map { it.type }
        assertTrue(MarkdownElementTypes.ATX_1 in types)
        assertTrue(MarkdownElementTypes.ATX_5 in types)
        assertTrue(MarkdownElementTypes.UNORDERED_LIST in types)
        assertTrue(MarkdownElementTypes.ORDERED_LIST in types)
        assertTrue(MarkdownTokenTypes.HORIZONTAL_RULE in types)

        val hostileMd = cases.getValue("hostile-untrusted").getValue("markdown").jsonPrimitive.content
        assertTrue(hostileMd.contains("javascript:alert(1)"))
        assertFalse(isSafeMarkdownUrl("javascript:alert(1)"))
        assertFalse(isSafeMarkdownUrl("data:text/html,<script>alert(1)</script>"))
        assertFalse(isSafeMarkdownUrl("intent://scan/#Intent;end"))
        assertFalse(isSafeMarkdownUrl("file:///etc/passwd"))
        assertTrue(isSafeMarkdownUrl("https://aura.example.com/docs"))
        assertTrue(isSafeMarkdownUrl("http://127.0.0.1:8285"))
        assertTrue(isSafeMarkdownUrl("mailto:owner@example.com"))

        val quotedTableAlignments = parseGfmTableAlignments(
            "> | A | B | C |\n> | :--- | :---: | ---: |\n> | 1 | 2 | 3 |",
            3,
        )
        assertEquals(listOf(TextAlign.Start, TextAlign.Center, TextAlign.End), quotedTableAlignments)

        val escapedInline = transformInlineMathInLine("Check \$x_{foo} * y_{bar}\$ and https://example.com/p?\$100")
        assertTrue(escapedInline.contains("\\_"))
        assertTrue(escapedInline.contains("\\*"))
        assertTrue(escapedInline.contains("https://example.com/p?\$100"))

        val deeplyNested = "{".repeat(500) + "x" + "}".repeat(500)
        val parsedDeep = parseLatexExpression(deeplyNested)
        assertTrue(parsedDeep.isNotEmpty())
    }
}
