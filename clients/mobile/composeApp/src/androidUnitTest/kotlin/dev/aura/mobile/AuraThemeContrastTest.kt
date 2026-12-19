package dev.aura.mobile

import androidx.compose.material3.darkColorScheme
import androidx.compose.material3.lightColorScheme
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.font.FontFamily
import dev.aura.mobile.security.AuraPalette
import dev.aura.mobile.ui.theme.auraColorsFor
import dev.aura.mobile.ui.theme.buildAuraTypography
import dev.aura.mobile.ui.theme.toMaterialColorScheme
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertTrue
import org.junit.Test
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
        }
    }

    @Test
    fun allSixPalettesMeetWcagAaContrastForDangerAndWarnOnSurfaceAndSurface2() {
        for (palette in AuraPalette.entries) {
            for (isDark in listOf(true, false)) {
                val colors = auraColorsFor(palette, isDark)
                val dangerOnSurface = contrastRatio(colors.danger, colors.surface)
                val dangerOnSurface2 = contrastRatio(colors.danger, colors.surface2)
                val warnOnSurface = contrastRatio(colors.warn, colors.surface)
                val warnOnSurface2 = contrastRatio(colors.warn, colors.surface2)
                assertTrue(
                    "Expected danger/surface >= 4.5 for $palette (dark=$isDark), got $dangerOnSurface",
                    dangerOnSurface >= 4.5,
                )
                assertTrue(
                    "Expected danger/surface2 >= 4.5 for $palette (dark=$isDark), got $dangerOnSurface2",
                    dangerOnSurface2 >= 4.5,
                )
                assertTrue(
                    "Expected warn/surface >= 4.5 for $palette (dark=$isDark), got $warnOnSurface",
                    warnOnSurface >= 4.5,
                )
                assertTrue(
                    "Expected warn/surface2 >= 4.5 for $palette (dark=$isDark), got $warnOnSurface2",
                    warnOnSurface2 >= 4.5,
                )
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
                assertTrue(
                    "Expected ink3/bg contrast >= 4.5 for $palette (dark=$isDark), got $ratioBg",
                    ratioBg >= 4.5,
                )
                assertTrue(
                    "Expected ink3/surface contrast >= 4.5 for $palette (dark=$isDark), got $ratioSurface",
                    ratioSurface >= 4.5,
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
