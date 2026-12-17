package dev.aura.mobile.ui.theme

import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Typography
import androidx.compose.material3.darkColorScheme
import androidx.compose.material3.lightColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.sp
import dev.aura.mobile.security.AuraPalette
import dev.aura.mobile.security.AuraThemeMode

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
    ink2 = Color(0xFF9C9CA4),
    ink3 = Color(0xFF63636A),
    primaryBg = Color(0xFFF5F5F7),
    primaryFg = Color(0xFF0A0A0B),
    ok = Color(0xFF38A169),
    warn = Color(0xFFC78D36),
    warnBg = Color(0x1AC78D36),
    danger = Color(0xFFD65757),
    dangerBg = Color(0x1AD65757),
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
    ink2 = Color(0xFF585860),
    ink3 = Color(0xFF8C8C96),
    primaryBg = Color(0xFF111113),
    primaryFg = Color(0xFFFFFFFF),
    ok = Color(0xFF1F7A4C),
    warn = Color(0xFFA16207),
    warnBg = Color(0x14A16207),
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
    ink2 = Color(0xFFA8A095),
    ink3 = Color(0xFF706960),
    primaryBg = Color(0xFFEBE5DC),
    primaryFg = Color(0xFF141210),
    ok = Color(0xFF5EA37C),
    warn = Color(0xFFCF9240),
    warnBg = Color(0x1ACF9240),
    danger = Color(0xFFCF5E59),
    dangerBg = Color(0x1ACF5E59),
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
    ink2 = Color(0xFF5E584F),
    ink3 = Color(0xFF8F887D),
    primaryBg = Color(0xFF1C1A17),
    primaryFg = Color(0xFFFAF8F4),
    ok = Color(0xFF256F49),
    warn = Color(0xFF9C6111),
    warnBg = Color(0x149C6111),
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
    ink2 = Color(0xFF9CA6A0),
    ink3 = Color(0xFF66706A),
    primaryBg = Color(0xFFE7EDE9),
    primaryFg = Color(0xFF0B0D0C),
    ok = Color(0xFF59A87A),
    warn = Color(0xFFC79340),
    warnBg = Color(0x1AC79340),
    danger = Color(0xFFD16060),
    dangerBg = Color(0x1AD16060),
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
    ink2 = Color(0xFF4E5952),
    ink3 = Color(0xFF7F8C84),
    primaryBg = Color(0xFF173326),
    primaryFg = Color(0xFFFFFFFF),
    ok = Color(0xFF1F6E47),
    warn = Color(0xFF9C6210),
    warnBg = Color(0x149C6210),
    danger = Color(0xFFAD3434),
    dangerBg = Color(0x14AD3434),
    isDark = false,
)

val LocalAuraColors = staticCompositionLocalOf { MonochromeDark }

val AuraTypography = Typography(
    headlineSmall = TextStyle(
        fontFamily = FontFamily.SansSerif,
        fontWeight = FontWeight.SemiBold,
        fontSize = 21.sp,
        lineHeight = 28.sp,
        letterSpacing = (-0.4).sp,
    ),
    titleMedium = TextStyle(
        fontFamily = FontFamily.SansSerif,
        fontWeight = FontWeight.SemiBold,
        fontSize = 15.5.sp,
        lineHeight = 22.sp,
        letterSpacing = (-0.2).sp,
    ),
    bodyLarge = TextStyle(
        fontFamily = FontFamily.SansSerif,
        fontWeight = FontWeight.Normal,
        fontSize = 15.sp,
        lineHeight = 24.sp,
        letterSpacing = (-0.1).sp,
    ),
    bodyMedium = TextStyle(
        fontFamily = FontFamily.SansSerif,
        fontWeight = FontWeight.Normal,
        fontSize = 13.5.sp,
        lineHeight = 20.sp,
    ),
    labelMedium = TextStyle(
        fontFamily = FontFamily.SansSerif,
        fontWeight = FontWeight.Medium,
        fontSize = 12.sp,
        lineHeight = 16.sp,
    ),
    labelSmall = TextStyle(
        fontFamily = FontFamily.SansSerif,
        fontWeight = FontWeight.SemiBold,
        fontSize = 11.sp,
        lineHeight = 14.sp,
        letterSpacing = 0.4.sp,
    ),
)

fun auraColorsFor(palette: AuraPalette, isDark: Boolean): AuraColors = when (palette) {
    AuraPalette.MONOCHROME -> if (isDark) MonochromeDark else MonochromeLight
    AuraPalette.STONE -> if (isDark) StoneDark else StoneLight
    AuraPalette.PINE -> if (isDark) PineDark else PineLight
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

    val materialScheme = if (isDark) {
        darkColorScheme(
            primary = colors.primaryBg,
            onPrimary = colors.primaryFg,
            background = colors.bg,
            onBackground = colors.ink,
            surface = colors.surface,
            onSurface = colors.ink,
            surfaceVariant = colors.surface2,
            onSurfaceVariant = colors.ink2,
            outline = colors.hairlineStrong,
            error = colors.danger,
        )
    } else {
        lightColorScheme(
            primary = colors.primaryBg,
            onPrimary = colors.primaryFg,
            background = colors.bg,
            onBackground = colors.ink,
            surface = colors.surface,
            onSurface = colors.ink,
            surfaceVariant = colors.surface2,
            onSurfaceVariant = colors.ink2,
            outline = colors.hairlineStrong,
            error = colors.danger,
        )
    }

    CompositionLocalProvider(LocalAuraColors provides colors) {
        MaterialTheme(
            colorScheme = materialScheme,
            typography = AuraTypography,
            content = content,
        )
    }
}
