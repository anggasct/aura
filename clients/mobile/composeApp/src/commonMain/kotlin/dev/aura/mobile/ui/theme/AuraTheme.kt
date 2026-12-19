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
import androidx.compose.ui.unit.sp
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
    val Sm: Dp = 8.dp
    val Md: Dp = 12.dp
    val Lg: Dp = 16.dp
    val Xl: Dp = 24.dp
}

object AuraSpacing {
    val Xs: Dp = 4.dp
    val Sm: Dp = 8.dp
    val Md: Dp = 12.dp
    val Lg: Dp = 16.dp
    val Xl: Dp = 20.dp
    val Xxl: Dp = 24.dp
}

object AuraIconSize {
    val Xs: Dp = 14.dp
    val Sm: Dp = 16.dp
    val Md: Dp = 18.dp
    val Lg: Dp = 20.dp
}

val AuraTouchTarget: Dp = 48.dp

@Immutable
data class AuraColors(
    val bg: Color,
    val surface: Color,
    val surface2: Color,
    val bubbleUser: Color,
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

private val MonochromeDark = AuraColors(
    bg = Color(0xFF0A0A0B),
    surface = Color(0xFF121214),
    surface2 = Color(0xFF1A1A1D),
    bubbleUser = Color(0xFF1D1D21),
    hairline = Color(0x14FFFFFF),
    hairlineStrong = Color(0x29FFFFFF),
    ink = Color(0xFFF5F5F7),
    ink2 = Color(0xFFAEAEB6),
    ink3 = Color(0xFF85858E),
    primaryBg = Color(0xFFF5F5F7),
    primaryFg = Color(0xFF0A0A0B),
    ok = Color(0xFF38A169),
    warn = Color(0xFFC78D36),
    warnBg = Color(0x1AC78D36),
    danger = Color(0xFFE06666),
    dangerBg = Color(0x1AE06666),
    isDark = true,
)

private val MonochromeLight = AuraColors(
    bg = Color(0xFFFFFFFF),
    surface = Color(0xFFF7F7F8),
    surface2 = Color(0xFFEFEFF1),
    bubbleUser = Color(0xFFF0F0F2),
    hairline = Color(0x140A0A0C),
    hairlineStrong = Color(0x290A0A0C),
    ink = Color(0xFF111113),
    ink2 = Color(0xFF4D4D55),
    ink3 = Color(0xFF676771),
    primaryBg = Color(0xFF111113),
    primaryFg = Color(0xFFFFFFFF),
    ok = Color(0xFF1F7A4C),
    warn = Color(0xFF8F5504),
    warnBg = Color(0x148F5504),
    danger = Color(0xFFB91C1C),
    dangerBg = Color(0x12B91C1C),
    isDark = false,
)

private val StoneDark = AuraColors(
    bg = Color(0xFF11100F),
    surface = Color(0xFF191715),
    surface2 = Color(0xFF23201D),
    bubbleUser = Color(0xFF24211E),
    hairline = Color(0x14F0EAE0),
    hairlineStrong = Color(0x26F0EAE0),
    ink = Color(0xFFF2EEE7),
    ink2 = Color(0xFFB5ADA2),
    ink3 = Color(0xFF8F877C),
    primaryBg = Color(0xFFEBE5DC),
    primaryFg = Color(0xFF141210),
    ok = Color(0xFF5EA37C),
    warn = Color(0xFFCF9240),
    warnBg = Color(0x1ACF9240),
    danger = Color(0xFFDF6E69),
    dangerBg = Color(0x1ADF6E69),
    isDark = true,
)

private val StoneLight = AuraColors(
    bg = Color(0xFFFAF8F4),
    surface = Color(0xFFF2EFE9),
    surface2 = Color(0xFFE9E4DC),
    bubbleUser = Color(0xFFECE7DE),
    hairline = Color(0x141C1A17),
    hairlineStrong = Color(0x261C1A17),
    ink = Color(0xFF1A1815),
    ink2 = Color(0xFF504A42),
    ink3 = Color(0xFF6B645A),
    primaryBg = Color(0xFF1C1A17),
    primaryFg = Color(0xFFFAF8F4),
    ok = Color(0xFF256F49),
    warn = Color(0xFF87520B),
    warnBg = Color(0x1487520B),
    danger = Color(0xFFAD3530),
    dangerBg = Color(0x14AD3530),
    isDark = false,
)

private val PineDark = AuraColors(
    bg = Color(0xFF0B0D0C),
    surface = Color(0xFF131614),
    surface2 = Color(0xFF1B201D),
    bubbleUser = Color(0xFF1C221F),
    hairline = Color(0x14EBF2ED),
    hairlineStrong = Color(0x26EBF2ED),
    ink = Color(0xFFF1F4F2),
    ink2 = Color(0xFFA7B3AC),
    ink3 = Color(0xFF818D86),
    primaryBg = Color(0xFFE7EDE9),
    primaryFg = Color(0xFF0B0D0C),
    ok = Color(0xFF59A87A),
    warn = Color(0xFFC79340),
    warnBg = Color(0x1AC79340),
    danger = Color(0xFFDF6E6E),
    dangerBg = Color(0x1ADF6E6E),
    isDark = true,
)

private val PineLight = AuraColors(
    bg = Color(0xFFFBFCFB),
    surface = Color(0xFFF2F5F3),
    surface2 = Color(0xFFE8EDEA),
    bubbleUser = Color(0xFFEBF0ED),
    hairline = Color(0x14131815),
    hairlineStrong = Color(0x26131815),
    ink = Color(0xFF111613),
    ink2 = Color(0xFF424E47),
    ink3 = Color(0xFF5B6961),
    primaryBg = Color(0xFF173326),
    primaryFg = Color(0xFFFFFFFF),
    ok = Color(0xFF1F6E47),
    warn = Color(0xFF8A5409),
    warnBg = Color(0x148A5409),
    danger = Color(0xFFAD3434),
    dangerBg = Color(0x14AD3434),
    isDark = false,
)

val LocalAuraColors = staticCompositionLocalOf { MonochromeDark }
val LocalAuraMonoFont = staticCompositionLocalOf<FontFamily> { FontFamily.Monospace }

fun buildAuraTypography(sansFont: FontFamily = FontFamily.SansSerif): Typography = Typography(
    displayLarge = TextStyle(
        fontFamily = sansFont,
        fontWeight = FontWeight.SemiBold,
        fontSize = 36.sp,
        lineHeight = 44.sp,
        letterSpacing = (-0.6).sp,
    ),
    displayMedium = TextStyle(
        fontFamily = sansFont,
        fontWeight = FontWeight.SemiBold,
        fontSize = 30.sp,
        lineHeight = 38.sp,
        letterSpacing = (-0.5).sp,
    ),
    displaySmall = TextStyle(
        fontFamily = sansFont,
        fontWeight = FontWeight.SemiBold,
        fontSize = 26.sp,
        lineHeight = 34.sp,
        letterSpacing = (-0.4).sp,
    ),
    headlineLarge = TextStyle(
        fontFamily = sansFont,
        fontWeight = FontWeight.SemiBold,
        fontSize = 24.sp,
        lineHeight = 32.sp,
        letterSpacing = (-0.4).sp,
    ),
    headlineMedium = TextStyle(
        fontFamily = sansFont,
        fontWeight = FontWeight.SemiBold,
        fontSize = 22.sp,
        lineHeight = 30.sp,
        letterSpacing = (-0.4).sp,
    ),
    headlineSmall = TextStyle(
        fontFamily = sansFont,
        fontWeight = FontWeight.SemiBold,
        fontSize = 21.sp,
        lineHeight = 28.sp,
        letterSpacing = (-0.4).sp,
    ),
    titleLarge = TextStyle(
        fontFamily = sansFont,
        fontWeight = FontWeight.SemiBold,
        fontSize = 18.sp,
        lineHeight = 24.sp,
        letterSpacing = (-0.25).sp,
    ),
    titleMedium = TextStyle(
        fontFamily = sansFont,
        fontWeight = FontWeight.SemiBold,
        fontSize = 16.sp,
        lineHeight = 22.sp,
        letterSpacing = (-0.2).sp,
    ),
    titleSmall = TextStyle(
        fontFamily = sansFont,
        fontWeight = FontWeight.SemiBold,
        fontSize = 14.5.sp,
        lineHeight = 20.sp,
        letterSpacing = (-0.1).sp,
    ),
    bodyLarge = TextStyle(
        fontFamily = sansFont,
        fontWeight = FontWeight.Normal,
        fontSize = 15.sp,
        lineHeight = 23.sp,
        letterSpacing = (-0.1).sp,
    ),
    bodyMedium = TextStyle(
        fontFamily = sansFont,
        fontWeight = FontWeight.Normal,
        fontSize = 14.sp,
        lineHeight = 20.sp,
    ),
    bodySmall = TextStyle(
        fontFamily = sansFont,
        fontWeight = FontWeight.Normal,
        fontSize = 12.5.sp,
        lineHeight = 18.sp,
    ),
    labelLarge = TextStyle(
        fontFamily = sansFont,
        fontWeight = FontWeight.SemiBold,
        fontSize = 13.sp,
        lineHeight = 18.sp,
    ),
    labelMedium = TextStyle(
        fontFamily = sansFont,
        fontWeight = FontWeight.Medium,
        fontSize = 12.sp,
        lineHeight = 16.sp,
    ),
    labelSmall = TextStyle(
        fontFamily = sansFont,
        fontWeight = FontWeight.SemiBold,
        fontSize = 11.sp,
        lineHeight = 14.sp,
        letterSpacing = 0.4.sp,
    ),
)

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
