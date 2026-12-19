package dev.aura.mobile.ui.components

import androidx.compose.runtime.Composable

@Composable
expect fun PlatformBackHandler(
    enabled: Boolean,
    onBack: () -> Unit,
)

@Composable
expect fun PlatformSystemBarEffect(isDark: Boolean)

@Composable
expect fun rememberReducedMotionEnabled(): Boolean

expect fun currentEpochMillis(): Long

expect fun localTimezoneOffsetMillis(epochMillis: Long): Long
