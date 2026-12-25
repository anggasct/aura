package dev.aura.mobile.ui.theme

import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.material3.ColorScheme
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Typography
import androidx.compose.material3.darkColorScheme
import androidx.compose.material3.lightColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.remember
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import dev.aura.mobile.resources.Res
import dev.aura.mobile.resources.jetbrains_mono_medium
import dev.aura.mobile.resources.jetbrains_mono_regular
import dev.aura.mobile.resources.plus_jakarta_sans_medium
import dev.aura.mobile.resources.plus_jakarta_sans_regular
import dev.aura.mobile.resources.plus_jakarta_sans_semibold
import dev.aura.mobile.security.AuraPalette
import dev.aura.mobile.security.AuraThemeMode
import org.jetbrains.compose.resources.Font

object AuraRadius {
    val Sm: Dp = AuraTokens.Radius.Sm
    val Md: Dp = AuraTokens.Radius.Md
    val Lg: Dp = AuraTokens.Radius.Lg
    val Xl: Dp = AuraTokens.Radius.Xl
    val Pill: Dp = AuraTokens.Radius.Pill
}

object AuraSpacing {
    val Xs: Dp = AuraTokens.Space.Xs
    val Sm: Dp = AuraTokens.Space.Sm
    val Md: Dp = AuraTokens.Space.Md
    val Lg: Dp = AuraTokens.Space.Lg
    val Xl: Dp = AuraTokens.Space.Xl
    val Xxl: Dp = AuraTokens.Space.Xxl
}

object AuraIconSize {
    val Xs: Dp = 14.dp
    val Sm: Dp = 16.dp
    val Md: Dp = 18.dp
    val Lg: Dp = 20.dp
}

val AuraTouchTarget: Dp = AuraTokens.Control.TouchMin

@Immutable
data class AuraColors(
    val bg: Color,
    val bgRail: Color,
    val surface: Color,
    val surface2: Color,
    val bubbleUser: Color,
    val bgAttention: Color,
    val hairline: Color,
    val hairlineStrong: Color,
    val ink: Color,
    val ink2: Color,
    val ink3: Color,
    val primaryBg: Color,
    val primaryFg: Color,
    val ok: Color,
    val warn: Color,
    val warnBg: Color,
    val danger: Color,
    val dangerBg: Color,
    val isDark: Boolean,
)

private fun AuraPaletteTokens.toAuraColors(isDark: Boolean): AuraColors = AuraColors(
    bg = bgCanvas,
    bgRail = bgRail,
    surface = bgSurface,
    surface2 = bgSubtle,
    bubbleUser = bgBubbleUser,
    bgAttention = bgAttention,
    hairline = borderSubtle,
    hairlineStrong = borderStrong,
    ink = inkPrimary,
    ink2 = inkSecondary,
    ink3 = inkMuted,
    primaryBg = accentBg,
    primaryFg = accentInk,
    ok = successInk,
    warn = warnInk,
    warnBg = warnBg,
    danger = dangerInk,
    dangerBg = dangerBg,
    isDark = isDark,
)

private val MonochromeDark = AuraTokens.Palettes.GraphiteDark.toAuraColors(isDark = true)
private val MonochromeLight = AuraTokens.Palettes.GraphiteLight.toAuraColors(isDark = false)
private val StoneDark = AuraTokens.Palettes.StoneDark.toAuraColors(isDark = true)
private val StoneLight = AuraTokens.Palettes.StoneLight.toAuraColors(isDark = false)
private val PineDark = AuraTokens.Palettes.PineDark.toAuraColors(isDark = true)
private val PineLight = AuraTokens.Palettes.PineLight.toAuraColors(isDark = false)

val LocalAuraColors = staticCompositionLocalOf { MonochromeDark }
val LocalAuraMonoFont = staticCompositionLocalOf<FontFamily> { FontFamily.Monospace }

private fun AuraTypeToken.toTextStyle(sansFont: FontFamily): TextStyle = TextStyle(
    fontFamily = sansFont,
    fontWeight = weight,
    fontSize = size,
    lineHeight = lineHeight,
)

fun buildAuraTypography(sansFont: FontFamily = FontFamily.SansSerif): Typography {
    val title = AuraTokens.Type.Title.toTextStyle(sansFont)
    val section = AuraTokens.Type.Section.toTextStyle(sansFont)
    val strong = AuraTokens.Type.Strong.toTextStyle(sansFont)
    val reading = AuraTokens.Type.Reading.toTextStyle(sansFont)
    val body = AuraTokens.Type.Body.toTextStyle(sansFont)
    val control = AuraTokens.Type.Control.toTextStyle(sansFont)
    val meta = AuraTokens.Type.Meta.toTextStyle(sansFont)
    val tiny = AuraTokens.Type.Tiny.toTextStyle(sansFont)
    return Typography(
        displayLarge = title,
        displayMedium = title,
        displaySmall = title,
        headlineLarge = title,
        headlineMedium = title,
        headlineSmall = title,
        titleLarge = section,
        titleMedium = strong,
        titleSmall = control,
        bodyLarge = reading,
        bodyMedium = body,
        bodySmall = meta,
        labelLarge = control,
        labelMedium = meta,
        labelSmall = tiny,
    )
}

val AuraTypography: Typography = buildAuraTypography()

fun auraColorsFor(palette: AuraPalette, isDark: Boolean): AuraColors = when (palette) {
    AuraPalette.MONOCHROME -> if (isDark) MonochromeDark else MonochromeLight
    AuraPalette.STONE -> if (isDark) StoneDark else StoneLight
    AuraPalette.PINE -> if (isDark) PineDark else PineLight
}

fun AuraColors.toMaterialColorScheme(): ColorScheme = if (isDark) {
    darkColorScheme(
        primary = primaryBg,
        onPrimary = primaryFg,
        primaryContainer = surface2,
        onPrimaryContainer = ink,
        secondary = ink2,
        onSecondary = bg,
        secondaryContainer = surface2,
        onSecondaryContainer = ink,
        tertiary = ok,
        onTertiary = bg,
        tertiaryContainer = surface2,
        onTertiaryContainer = ink,
        background = bg,
        onBackground = ink,
        surface = surface,
        onSurface = ink,
        surfaceVariant = surface2,
        onSurfaceVariant = ink2,
        surfaceTint = Color.Transparent,
        surfaceContainerLowest = bg,
        surfaceContainerLow = surface,
        surfaceContainer = surface,
        surfaceContainerHigh = surface2,
        surfaceContainerHighest = bubbleUser,
        outline = hairlineStrong,
        outlineVariant = hairline,
        error = danger,
        onError = primaryFg,
        errorContainer = dangerBg,
        onErrorContainer = danger,
    )
} else {
    lightColorScheme(
        primary = primaryBg,
        onPrimary = primaryFg,
        primaryContainer = surface2,
        onPrimaryContainer = ink,
        secondary = ink2,
        onSecondary = bg,
        secondaryContainer = surface2,
        onSecondaryContainer = ink,
        tertiary = ok,
        onTertiary = bg,
        tertiaryContainer = surface2,
        onTertiaryContainer = ink,
        background = bg,
        onBackground = ink,
        surface = surface,
        onSurface = ink,
        surfaceVariant = surface2,
        onSurfaceVariant = ink2,
        surfaceTint = Color.Transparent,
        surfaceContainerLowest = bg,
        surfaceContainerLow = surface,
        surfaceContainer = surface,
        surfaceContainerHigh = surface2,
        surfaceContainerHighest = bubbleUser,
        outline = hairlineStrong,
        outlineVariant = hairline,
        error = danger,
        onError = primaryFg,
        errorContainer = dangerBg,
        onErrorContainer = danger,
    )
}

@Composable
fun AuraTheme(
    palette: AuraPalette = AuraPalette.MONOCHROME,
    themeMode: AuraThemeMode = AuraThemeMode.SYSTEM,
    content: @Composable () -> Unit,
) {
    val isDark = when (themeMode) {
        AuraThemeMode.SYSTEM -> isSystemInDarkTheme()
        AuraThemeMode.DARK -> true
        AuraThemeMode.LIGHT -> false
    }

    val colors = auraColorsFor(palette, isDark)
    val materialScheme = remember(colors) { colors.toMaterialColorScheme() }

    val sansRegular = Font(Res.font.plus_jakarta_sans_regular, weight = FontWeight.Normal)
    val sansMedium = Font(Res.font.plus_jakarta_sans_medium, weight = FontWeight.Medium)
    val sansSemiBold = Font(Res.font.plus_jakarta_sans_semibold, weight = FontWeight.SemiBold)
    val sansFont = remember(sansRegular, sansMedium, sansSemiBold) {
        FontFamily(sansRegular, sansMedium, sansSemiBold)
    }

    val monoRegular = Font(Res.font.jetbrains_mono_regular, weight = FontWeight.Normal)
    val monoMedium = Font(Res.font.jetbrains_mono_medium, weight = FontWeight.Medium)
    val monoFont = remember(monoRegular, monoMedium) {
        FontFamily(monoRegular, monoMedium)
    }

    val typography = remember(sansFont) { buildAuraTypography(sansFont) }

    CompositionLocalProvider(
        LocalAuraColors provides colors,
        LocalAuraMonoFont provides monoFont,
    ) {
        MaterialTheme(
            colorScheme = materialScheme,
            typography = typography,
            content = content,
        )
    }
}
