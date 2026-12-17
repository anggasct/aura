package dev.aura.mobile.ui.components

import androidx.compose.runtime.Composable
import platform.Foundation.NSDate
import platform.Foundation.timeIntervalSince1970

@Composable
actual fun PlatformBackHandler(
    enabled: Boolean,
    onBack: () -> Unit,
) {
    // No-op on iOS (swipe-back gesture is handled natively).
}

@Composable
actual fun PlatformSystemBarEffect(isDark: Boolean) {
    // No-op on iOS (handled by hosting UIViewController).
}

actual fun currentEpochMillis(): Long =
    (NSDate().timeIntervalSince1970 * 1000.0).toLong()
