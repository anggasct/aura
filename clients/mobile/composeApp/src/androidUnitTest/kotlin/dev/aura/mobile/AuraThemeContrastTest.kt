package dev.aura.mobile

import androidx.compose.material3.darkColorScheme
import androidx.compose.material3.lightColorScheme
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.toArgb
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.unit.sp
import dev.aura.mobile.security.AuraPalette
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.AuraTokens
import dev.aura.mobile.ui.theme.auraColorsFor
import dev.aura.mobile.ui.theme.buildAuraTypography
import dev.aura.mobile.ui.theme.toMaterialColorScheme
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertTrue
import org.junit.Test
import java.io.File
import kotlin.math.pow

class AuraThemeContrastTest {

    @Test
    fun allFifteenTypographySlotsBindExplicitlyToSansFont() {
        val customSans = FontFamily.Cursive
        val typography = buildAuraTypography(customSans)
        val slots = listOf(
            "displayLarge" to typography.displayLarge,
            "displayMedium" to typography.displayMedium,
            "displaySmall" to typography.displaySmall,
            "headlineLarge" to typography.headlineLarge,
            "headlineMedium" to typography.headlineMedium,
            "headlineSmall" to typography.headlineSmall,
            "titleLarge" to typography.titleLarge,
            "titleMedium" to typography.titleMedium,
            "titleSmall" to typography.titleSmall,
            "bodyLarge" to typography.bodyLarge,
            "bodyMedium" to typography.bodyMedium,
            "bodySmall" to typography.bodySmall,
            "labelLarge" to typography.labelLarge,
            "labelMedium" to typography.labelMedium,
            "labelSmall" to typography.labelSmall,
        )
        assertEquals(15, slots.size)
        for ((name, style) in slots) {
            assertEquals("Expected $name to use custom sansFont", customSans, style.fontFamily)
            assertTrue(
                "Expected $name fontSize >= 12.sp, got ${style.fontSize}",
                style.fontSize.value >= 12f,
            )
        }
        assertEquals(AuraTokens.Type.Title.size, typography.displayLarge.fontSize)
        assertEquals(AuraTokens.Type.Title.size, typography.headlineSmall.fontSize)
        assertEquals(AuraTokens.Type.Section.size, typography.titleLarge.fontSize)
        assertEquals(AuraTokens.Type.Strong.size, typography.titleMedium.fontSize)
        assertEquals(AuraTokens.Type.Reading.size, typography.bodyLarge.fontSize)
        assertEquals(AuraTokens.Type.Body.size, typography.bodyMedium.fontSize)
        assertEquals(AuraTokens.Type.Control.size, typography.titleSmall.fontSize)
        assertEquals(AuraTokens.Type.Control.size, typography.labelLarge.fontSize)
        assertEquals(AuraTokens.Type.Meta.size, typography.bodySmall.fontSize)
        assertEquals(AuraTokens.Type.Meta.size, typography.labelMedium.fontSize)
        assertEquals(12.sp, typography.labelSmall.fontSize)
        assertEquals(16.sp, typography.labelSmall.lineHeight)
        assertEquals(24f, AuraRadius.Xl.value)
    }

    @Test
    fun allSixPalettesMatchCanonicalDesignTokensRgbaChannels() {
        val tokensFile = locateDesignTokensFile()
        val root = Json.parseToJsonElement(tokensFile.readText()).jsonObject
        val palettesObj = root["palettes"]?.jsonObject ?: error("Missing palettes in design/tokens.json")

        val paletteKeyMap = mapOf(
            AuraPalette.MONOCHROME to "graphite",
            AuraPalette.STONE to "stone",
            AuraPalette.PINE to "pine",
        )

        for (palette in AuraPalette.entries) {
            val paletteKey = paletteKeyMap.getValue(palette)
            val paletteObj = palettesObj[paletteKey]?.jsonObject
                ?: error("Missing palette $paletteKey in design/tokens.json")

            for (isDark in listOf(false, true)) {
                val modeKey = if (isDark) "dark" else "light"
                val modeObj = paletteObj[modeKey]?.jsonObject
                    ?: error("Missing $paletteKey/$modeKey in design/tokens.json")
                val colors = auraColorsFor(palette, isDark)
                val mapped = mapOf(
                    "bg-canvas" to colors.bg,
                    "bg-rail" to colors.bgRail,
                    "bg-surface" to colors.surface,
                    "bg-subtle" to colors.surface2,
                    "bg-bubble-user" to colors.bubbleUser,
                    "bg-attention" to colors.bgAttention,
                    "border-subtle" to colors.hairline,
                    "border-strong" to colors.hairlineStrong,
                    "ink-primary" to colors.ink,
                    "ink-secondary" to colors.ink2,
                    "ink-muted" to colors.ink3,
                    "accent-bg" to colors.primaryBg,
                    "accent-ink" to colors.primaryFg,
                    "success-ink" to colors.ok,
                    "warn-ink" to colors.warn,
                    "warn-bg" to colors.warnBg,
                    "danger-ink" to colors.danger,
                    "danger-bg" to colors.dangerBg,
                )

                assertEquals(modeObj.size, mapped.size)
                for ((tokenName, color) in mapped) {
                    val expectedHex = modeObj[tokenName]?.jsonPrimitive?.content
                        ?: error("Missing $paletteKey/$modeKey/$tokenName in design/tokens.json")
                    val expectedArgb = parseHexToArgb(expectedHex)
                    assertEquals(
                        "RGBA channel mismatch for $paletteKey/$modeKey/$tokenName ($expectedHex)",
                        expectedArgb,
                        color.toArgb(),
                    )
                }
            }
        }
    }

    @Test
    fun allSixPalettesMeetWcagAaContrastForDangerAndWarnOnSurfaceAndSurface2() {
        for (palette in AuraPalette.entries) {
            for (isDark in listOf(true, false)) {
                val colors = auraColorsFor(palette, isDark)
                val surfaces = listOf(
                    "bg" to colors.bg,
                    "bgRail" to colors.bgRail,
                    "surface" to colors.surface,
                    "surface2" to colors.surface2,
                    "bgAttention" to colors.bgAttention,
                )
                val inks = listOf(
                    "ink" to colors.ink,
                    "ink2" to colors.ink2,
                    "ink3" to colors.ink3,
                    "ok" to colors.ok,
                    "warn" to colors.warn,
                    "danger" to colors.danger,
                )
                for ((inkName, inkColor) in inks) {
                    for ((surfaceName, surfaceColor) in surfaces) {
                        val ratio = contrastRatio(inkColor, surfaceColor)
                        assertTrue(
                            "Expected $inkName/$surfaceName >= 4.5 for $palette (dark=$isDark), got $ratio",
                            ratio >= 4.5,
                        )
                    }
                }
            }
        }
    }

    @Test
    fun allSixPalettesMeetWcagAaContrastForTertiaryText() {
        for (palette in AuraPalette.entries) {
            for (isDark in listOf(true, false)) {
                val colors = auraColorsFor(palette, isDark)
                val ratioBg = contrastRatio(colors.ink3, colors.bg)
                val ratioSurface = contrastRatio(colors.ink3, colors.surface)
                val ratioAttention = contrastRatio(colors.ink3, colors.bgAttention)
                assertTrue(
                    "Expected ink3/bg contrast >= 4.5 for $palette (dark=$isDark), got $ratioBg",
                    ratioBg >= 4.5,
                )
                assertTrue(
                    "Expected ink3/surface contrast >= 4.5 for $palette (dark=$isDark), got $ratioSurface",
                    ratioSurface >= 4.5,
                )
                assertTrue(
                    "Expected ink3/bgAttention contrast >= 4.5 for $palette (dark=$isDark), got $ratioAttention",
                    ratioAttention >= 4.5,
                )
                assertTrue(
                    "Expected ink2/bg contrast >= 4.5 for $palette (dark=$isDark)",
                    contrastRatio(colors.ink2, colors.bg) >= 4.5,
                )
                assertTrue(
                    "Expected ink/bg contrast >= 7.0 for $palette (dark=$isDark)",
                    contrastRatio(colors.ink, colors.bg) >= 7.0,
                )
            }
        }
    }

    @Test
    fun materialColorSchemeOverridesDefaultRolesForAllSixPalettes() {
        val defaultDark = darkColorScheme()
        val defaultLight = lightColorScheme()

        for (palette in AuraPalette.entries) {
            for (isDark in listOf(true, false)) {
                val colors = auraColorsFor(palette, isDark)
                val scheme = colors.toMaterialColorScheme()
                val stock = if (isDark) defaultDark else defaultLight

                assertEquals(colors.ink2, scheme.secondary)
                assertEquals(colors.surface, scheme.surfaceContainer)
                assertEquals(colors.surface2, scheme.surfaceContainerHigh)
                assertEquals(colors.hairline, scheme.outlineVariant)
                assertEquals(colors.hairlineStrong, scheme.outline)
                assertEquals(Color.Transparent, scheme.surfaceTint)

                assertNotEquals(stock.secondary, scheme.secondary)
                assertNotEquals(stock.surfaceContainer, scheme.surfaceContainer)
                assertNotEquals(stock.surfaceContainerHigh, scheme.surfaceContainerHigh)
                assertNotEquals(stock.outlineVariant, scheme.outlineVariant)
            }
        }
    }

    private fun locateDesignTokensFile(): File {
        var cur = File(System.getProperty("user.dir") ?: ".").canonicalFile
        repeat(8) {
            val candidate = File(cur, "design/tokens.json")
            if (candidate.isFile) {
                return candidate
            }
            cur = cur.parentFile ?: return@repeat
        }
        error("Unable to locate design/tokens.json from ${System.getProperty("user.dir")}")
    }

    private fun parseHexToArgb(raw: String): Int {
        val hex = raw.removePrefix("#")
        return when (hex.length) {
            6 -> {
                val rgb = hex.toLong(16)
                (0xFF000000L or rgb).toInt()
            }
            8 -> {
                val r = hex.substring(0, 2).toInt(16)
                val g = hex.substring(2, 4).toInt(16)
                val b = hex.substring(4, 6).toInt(16)
                val a = hex.substring(6, 8).toInt(16)
                (a shl 24) or (r shl 16) or (g shl 8) or b
            }
            else -> error("Unsupported hex token format: $raw")
        }
    }

    private fun contrastRatio(foreground: Color, background: Color): Double {
        val l1 = relativeLuminance(foreground)
        val l2 = relativeLuminance(background)
        val lighter = maxOf(l1, l2)
        val darker = minOf(l1, l2)
        return (lighter + 0.05) / (darker + 0.05)
    }

    private fun relativeLuminance(color: Color): Double {
        val r = linearizeChannel(color.red.toDouble())
        val g = linearizeChannel(color.green.toDouble())
        val b = linearizeChannel(color.blue.toDouble())
        return 0.2126 * r + 0.7152 * g + 0.0722 * b
    }

    private fun linearizeChannel(channel: Double): Double =
        if (channel <= 0.03928) {
            channel / 12.92
        } else {
            ((channel + 0.055) / 1.055).pow(2.4)
        }
}
