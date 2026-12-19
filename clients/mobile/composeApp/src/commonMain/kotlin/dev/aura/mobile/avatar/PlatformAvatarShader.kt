package dev.aura.mobile.avatar

import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color

expect fun isPlatformAvatarShaderSupported(): Boolean

expect fun createPlatformAvatarShaderBrush(
    widthPx: Float,
    heightPx: Float,
    timeSeconds: Float,
    rms: Float,
    openJaw: Float,
    stateId: Int,
    coreColor: Color,
    shellColor: Color,
    rimColor: Color,
): Brush?
