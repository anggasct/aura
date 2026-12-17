package dev.aura.mobile.ui.components

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import dev.aura.mobile.ui.theme.LocalAuraColors

@Composable
actual fun PlatformImagePreview(
    bytes: ByteArray,
    contentDescription: String,
    modifier: Modifier,
) {
    val c = LocalAuraColors.current
    Box(modifier = modifier.background(c.surface2))
}
