package dev.aura.mobile.ui.state

data class SandboxExpiryCountdown(
    val hasExpiry: Boolean,
    val isExpired: Boolean,
    val remainingMillis: Long,
    val compactLabel: String,
)

fun evaluateSandboxExpiry(
    expiresAtIso: String?,
    nowEpochMillis: Long,
): SandboxExpiryCountdown {
    val raw = expiresAtIso?.trim().orEmpty()
    if (raw.isEmpty()) {
        return SandboxExpiryCountdown(
            hasExpiry = false,
            isExpired = false,
            remainingMillis = 0L,
            compactLabel = "",
        )
    }
    val expiresMs = parseIsoEpochMillis(raw)
        ?: return SandboxExpiryCountdown(
            hasExpiry = false,
            isExpired = false,
            remainingMillis = 0L,
            compactLabel = "",
        )
    val remaining = expiresMs - nowEpochMillis
    if (remaining <= 0L) {
        return SandboxExpiryCountdown(
            hasExpiry = true,
            isExpired = true,
            remainingMillis = 0L,
            compactLabel = "",
        )
    }
    return SandboxExpiryCountdown(
        hasExpiry = true,
        isExpired = false,
        remainingMillis = remaining,
        compactLabel = formatRemainingCountdown(remaining),
    )
}

fun formatRemainingCountdown(remainingMillis: Long): String {
    if (remainingMillis <= 0L) return "0m"
    if (remainingMillis < 60_000L) return "<1m"
    val totalMinutes = (remainingMillis + 59_999L) / 60_000L
    val hours = totalMinutes / 60L
    val mins = totalMinutes % 60L
    return when {
        hours > 0L && mins > 0L -> "${hours}h ${mins}m"
        hours > 0L -> "${hours}h"
        else -> "${totalMinutes}m"
    }
}
