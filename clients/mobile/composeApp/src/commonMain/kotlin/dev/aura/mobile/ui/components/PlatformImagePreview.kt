package dev.aura.mobile.ui.components

import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier

@Composable
expect fun PlatformImagePreview(
    bytes: ByteArray,
    contentDescription: String,
    modifier: Modifier = Modifier,
)
