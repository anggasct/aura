package dev.aura.mobile.ui.components

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.layout.ContentScale
import dev.aura.mobile.ui.theme.LocalAuraColors

@Composable
actual fun PlatformImagePreview(
    bytes: ByteArray,
    contentDescription: String,
    modifier: Modifier,
    contentScale: ContentScale,
    maxWidthPx: Int,
    maxHeightPx: Int,
    cacheKey: String?,
) {
    val c = LocalAuraColors.current
    Box(modifier = modifier.background(c.surface2))
}
