package dev.aura.mobile.ui.components

import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import dev.aura.mobile.ui.state.SandboxExpiryCountdown
import dev.aura.mobile.ui.state.evaluateSandboxExpiry
import kotlinx.coroutines.delay

@Composable
fun rememberSandboxExpiryCountdown(
    sandboxMode: String?,
    sandboxExpiresAt: String?,
    onExpired: () -> Unit,
): SandboxExpiryCountdown {
    val latestOnExpired by rememberUpdatedState(onExpired)
    var nowMs by remember(sandboxMode, sandboxExpiresAt) { mutableLongStateOf(currentEpochMillis()) }
    val active = sandboxMode == "none" && !sandboxExpiresAt.isNullOrBlank()
    LaunchedEffect(sandboxMode, sandboxExpiresAt) {
        if (sandboxMode != "none" || sandboxExpiresAt.isNullOrBlank()) return@LaunchedEffect
        var notified = false
        while (true) {
            val current = currentEpochMillis()
            nowMs = current
            val eval = evaluateSandboxExpiry(sandboxExpiresAt, current)
            if (eval.hasExpiry && eval.isExpired) {
                if (!notified) {
                    notified = true
                    latestOnExpired()
                }
                break
            }
            delay(15_000L)
        }
    }
    return if (active) {
        evaluateSandboxExpiry(sandboxExpiresAt, nowMs)
    } else {
        SandboxExpiryCountdown(
            hasExpiry = false,
            isExpired = false,
            remainingMillis = 0L,
            compactLabel = "",
        )
    }
}
