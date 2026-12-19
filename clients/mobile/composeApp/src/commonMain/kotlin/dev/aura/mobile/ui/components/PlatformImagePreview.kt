package dev.aura.mobile.ui.components

import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.layout.ContentScale

@Composable
expect fun PlatformImagePreview(
    bytes: ByteArray,
    contentDescription: String,
    modifier: Modifier = Modifier,
    contentScale: ContentScale = ContentScale.Crop,
    maxWidthPx: Int = 1080,
    maxHeightPx: Int = 1080,
    cacheKey: String? = null,
)
