package dev.aura.mobile.ui.components

import androidx.compose.runtime.Composable
import platform.Foundation.NSDate
import platform.Foundation.NSTimeZone
import platform.Foundation.dateWithTimeIntervalSince1970
import platform.Foundation.localTimeZone
import platform.Foundation.secondsFromGMTForDate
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

@Composable
actual fun rememberReducedMotionEnabled(): Boolean = false

actual fun currentEpochMillis(): Long =
    (NSDate().timeIntervalSince1970 * 1000.0).toLong()

actual fun localTimezoneOffsetMillis(epochMillis: Long): Long {
    val date = NSDate.dateWithTimeIntervalSince1970(epochMillis / 1000.0)
    return NSTimeZone.localTimeZone.secondsFromGMTForDate(date) * 1000L
}
