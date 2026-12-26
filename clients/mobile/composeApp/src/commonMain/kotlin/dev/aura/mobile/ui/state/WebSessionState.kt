package dev.aura.mobile.ui.state

import androidx.compose.runtime.Immutable
import dev.aura.mobile.protocol.WebQrLoginInspectResponse
import dev.aura.mobile.protocol.WebSessionItem

enum class LinkWebSessionStep {
    SCAN,
    INSPECTING,
    VERIFY,
    APPROVED,
    REJECTED,
    WRONG_CHOICE,
    EXPIRED_OR_CANCELLED,
}

@Immutable
data class LinkWebSessionSheetState(
    val visible: Boolean = false,
    val step: LinkWebSessionStep = LinkWebSessionStep.SCAN,
    val rawUriInput: String = "",
    val scannedLoginId: String = "",
    val scannedServerFingerprint: String = "",
    val inspected: WebQrLoginInspectResponse? = null,
    val inspectedReceivedAtMs: Long = 0L,
    val selectedChoice: String? = null,
    val busy: Boolean = false,
    val error: String? = null,
    val fingerprintMismatch: Boolean = false,
)

@Immutable
data class WebSessionsState(
    val loading: Boolean = false,
    val busySessionId: String? = null,
    val revokingAll: Boolean = false,
    val error: String? = null,
    val sessions: List<WebSessionItem> = emptyList(),
)

@Immutable
data class SignApproveHeaderCopy(
    val title: String,
    val subtitle: String? = null,
)

@Immutable
data class SignApproveStayCopy(
    val title: String,
    val subtitle: String,
)

enum class SignApproveOutcomeTone {
    NEUTRAL,
    WARN,
    DANGER,
}

@Immutable
data class SignApproveOutcomeCopy(
    val title: String,
    val detail: String,
    val tone: SignApproveOutcomeTone,
    val primaryLabel: String,
    val secondaryLabel: String? = null,
    val showsSignedInDevicesAction: Boolean = false,
    val showsScanAgainAction: Boolean = false,
)

@Immutable
data class SignApproveTechnicalCopy(
    val networkAddress: String,
    val networkCheck: String,
    val requestId: String,
    val serverIdentityStatus: String,
)

fun resolveSignApproveHeaderCopy(step: LinkWebSessionStep): SignApproveHeaderCopy = when (step) {
    LinkWebSessionStep.VERIFY -> SignApproveHeaderCopy(
        title = "Sign in?",
        subtitle = null,
    )
    LinkWebSessionStep.SCAN -> SignApproveHeaderCopy(
        title = "Sign in a browser",
        subtitle = "Scan the code shown on your browser",
    )
    LinkWebSessionStep.INSPECTING -> SignApproveHeaderCopy(
        title = "Sign in?",
        subtitle = "Checking the request",
    )
    LinkWebSessionStep.APPROVED -> SignApproveHeaderCopy(
        title = "Signed in",
        subtitle = null,
    )
    LinkWebSessionStep.REJECTED,
    LinkWebSessionStep.WRONG_CHOICE,
    LinkWebSessionStep.EXPIRED_OR_CANCELLED,
    -> SignApproveHeaderCopy(
        title = "Sign in?",
        subtitle = null,
    )
}

fun resolveSignApproveStayCopy(stay: Boolean): SignApproveStayCopy = if (stay) {
    SignApproveStayCopy(
        title = "Stays signed in",
        subtitle = "\"This is my own computer\" was chosen there",
    )
} else {
    SignApproveStayCopy(
        title = "Only for this visit",
        subtitle = "\"This is my own computer\" was left off",
    )
}

fun resolveSignApproveOutcomeCopy(
    step: LinkWebSessionStep,
    inspected: WebQrLoginInspectResponse?,
    error: String?,
): SignApproveOutcomeCopy = when (step) {
    LinkWebSessionStep.APPROVED -> SignApproveOutcomeCopy(
        title = "Browser signed in",
        detail = "${inspected?.displayBrowserLabel ?: "Your browser"} can now open your Aura.",
        tone = SignApproveOutcomeTone.NEUTRAL,
        primaryLabel = "Done",
    )
    LinkWebSessionStep.REJECTED -> SignApproveOutcomeCopy(
        title = "Nobody was let in",
        detail = "That request was blocked. Check who is signed in if you weren't expecting this.",
        tone = SignApproveOutcomeTone.NEUTRAL,
        primaryLabel = "Show me who is signed in",
        secondaryLabel = "Done",
        showsSignedInDevicesAction = true,
    )
    LinkWebSessionStep.WRONG_CHOICE -> SignApproveOutcomeCopy(
        title = "Wrong number",
        detail = "Nobody was let in, and this code has ended. Show a new code on your browser and scan again.",
        tone = SignApproveOutcomeTone.DANGER,
        primaryLabel = "Scan again",
        secondaryLabel = "Done",
        showsScanAgainAction = true,
    )
    else -> SignApproveOutcomeCopy(
        title = "This code has ended",
        detail = error?.takeIf { it.isNotBlank() } ?: "Show a new code on your browser and scan again.",
        tone = SignApproveOutcomeTone.WARN,
        primaryLabel = "Scan again",
        secondaryLabel = "Done",
        showsScanAgainAction = true,
    )
}

fun resolveSignApproveTechnicalCopy(
    inspected: WebQrLoginInspectResponse,
    serverFingerprint: String,
): SignApproveTechnicalCopy {
    val fp = serverFingerprint.trim().lowercase()
    val pinText = if (fp.startsWith("sha256:") && fp.length >= 19) {
        "Verified (${fp.substring(7, 19)}…)"
    } else {
        "Verified"
    }
    return SignApproveTechnicalCopy(
        networkAddress = inspected.displayIpPrefix,
        networkCheck = inspected.technicalWhereNote,
        requestId = inspected.loginId.ifBlank { "Unavailable" },
        serverIdentityStatus = pinText,
    )
}

fun resolveWebQrRemainingSeconds(
    inspected: WebQrLoginInspectResponse,
    receivedAtMs: Long,
    currentNowMs: Long,
): Long? {
    val initialSeconds = when {
        inspected.expiresInSeconds > 0L -> inspected.expiresInSeconds
        inspected.expiresAt.isNotBlank() && inspected.serverTime.isNotBlank() -> {
            val exp = parseRfc3339EpochMs(inspected.expiresAt)
            val srv = parseRfc3339EpochMs(inspected.serverTime)
            if (exp != null && srv != null) ((exp - srv) / 1_000L).coerceAtLeast(0L) else null
        }
        else -> null
    } ?: return null
    val elapsedSeconds = if (receivedAtMs > 0L) {
        ((currentNowMs - receivedAtMs) / 1_000L).coerceAtLeast(0L)
    } else {
        0L
    }
    return (initialSeconds - elapsedSeconds).coerceAtLeast(0L)
}

fun formatWebQrRelativeWhen(
    inspected: WebQrLoginInspectResponse,
    receivedAtMs: Long,
    currentNowMs: Long,
): String {
    val createdMs = parseRfc3339EpochMs(inspected.createdAt)
    val serverNowMs = parseRfc3339EpochMs(inspected.serverTime)
    val baseAgeSec = if (createdMs != null && serverNowMs != null) {
        ((serverNowMs - createdMs) / 1_000L).coerceAtLeast(0L)
    } else {
        0L
    }
    val elapsedSec = if (receivedAtMs > 0L) {
        ((currentNowMs - receivedAtMs) / 1_000L).coerceAtLeast(0L)
    } else {
        0L
    }
    val totalAgeSec = baseAgeSec + elapsedSec
    return when {
        totalAgeSec < 45L -> "Now"
        totalAgeSec < 90L -> "1 minute ago"
        else -> "${totalAgeSec / 60L} minutes ago"
    }
}

fun formatWebQrWhenAndWhere(
    inspected: WebQrLoginInspectResponse,
    receivedAtMs: Long,
    currentNowMs: Long,
): String {
    val whenLabel = formatWebQrRelativeWhen(inspected, receivedAtMs, currentNowMs)
    return "$whenLabel, ${inspected.plainWhereLabel}"
}

fun formatWebQrCountdown(remainingSeconds: Long): String {
    if (remainingSeconds <= 0L) return "Expired"
    val mins = remainingSeconds / 60L
    val secs = remainingSeconds % 60L
    val secStr = if (secs < 10L) "0$secs" else "$secs"
    return "$mins:$secStr left"
}
