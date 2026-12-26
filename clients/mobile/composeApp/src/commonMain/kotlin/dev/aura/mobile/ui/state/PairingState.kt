package dev.aura.mobile.ui.state

import androidx.compose.runtime.Immutable
import dev.aura.mobile.crypto.IdentityVerificationException
import dev.aura.mobile.protocol.AppApiException
import dev.aura.mobile.protocol.ClientUpgradeRequiredException
import dev.aura.mobile.relay.RelayDaemonOfflineException
import dev.aura.mobile.relay.RelayProtocolException

sealed interface PairingProblem {
    data object CodeExpired : PairingProblem
    data object CodeAlreadyUsed : PairingProblem
    data object NotAuraCode : PairingProblem
    data object CameraNotAllowed : PairingProblem
    data class ComputerOffline(val serverName: String = "") : PairingProblem
    data object RelayNotReachable : PairingProblem
    data object IdentityMismatch : PairingProblem
    data object RejectedOnComputer : PairingProblem
    data object NobodyAnswered : PairingProblem
    data object NoAuraYet : PairingProblem
    data class AppTooOld(val downloadUrl: String = "") : PairingProblem
    data class DisconnectedLater(val serverName: String = "") : PairingProblem
}

enum class PairingProblemTone {
    WARN,
    DANGER,
    NEUTRAL,
}

enum class PairingProblemAction {
    SCAN_AGAIN,
    TRY_AGAIN,
    OPEN_SETTINGS,
    PASTE_LINK,
    SEND_INSTALL_LINK,
    OPEN_UPDATE_URL,
    BACK_TO_SCAN,
}

@Immutable
data class PairingProblemPresentation(
    val title: String,
    val body: String,
    val primaryLabel: String,
    val primaryAction: PairingProblemAction,
    val secondaryLabel: String? = null,
    val secondaryAction: PairingProblemAction? = null,
    val tone: PairingProblemTone = PairingProblemTone.WARN,
    val autoRetries: Boolean = false,
)

fun resolvePairingProblemCopy(problem: PairingProblem): PairingProblemPresentation = when (problem) {
    PairingProblem.CodeExpired -> PairingProblemPresentation(
        title = "This code is too old",
        body = "Your computer is already showing a new one, just scan again.",
        primaryLabel = "Scan again",
        primaryAction = PairingProblemAction.SCAN_AGAIN,
        tone = PairingProblemTone.WARN,
    )
    PairingProblem.CodeAlreadyUsed -> PairingProblemPresentation(
        title = "Another device used this code",
        body = "If your computer asks about a phone right now, press No there. Then scan the new code.",
        primaryLabel = "Scan the new code",
        primaryAction = PairingProblemAction.SCAN_AGAIN,
        tone = PairingProblemTone.DANGER,
    )
    PairingProblem.NotAuraCode -> PairingProblemPresentation(
        title = "This isn't an Aura code",
        body = "Scan the code shown on your computer under Settings, Phones and computers.",
        primaryLabel = "Scan again",
        primaryAction = PairingProblemAction.SCAN_AGAIN,
        tone = PairingProblemTone.WARN,
    )
    PairingProblem.CameraNotAllowed -> PairingProblemPresentation(
        title = "Aura needs the camera to scan",
        body = "Allow camera access in your phone's settings, or paste a link instead.",
        primaryLabel = "Open settings",
        primaryAction = PairingProblemAction.OPEN_SETTINGS,
        secondaryLabel = "Paste a link instead",
        secondaryAction = PairingProblemAction.PASTE_LINK,
        tone = PairingProblemTone.WARN,
    )
    is PairingProblem.ComputerOffline -> {
        val display = problem.serverName.trim().ifEmpty { "your computer" }
        PairingProblemPresentation(
            title = "Aura on $display is offline",
            body = "Turn that computer on and check its internet. This phone reconnects by itself.",
            primaryLabel = "Try again",
            primaryAction = PairingProblemAction.TRY_AGAIN,
            tone = PairingProblemTone.DANGER,
            autoRetries = true,
        )
    }
    PairingProblem.RelayNotReachable -> PairingProblemPresentation(
        title = "Can't reach the connection service",
        body = "Your phone or the service has no connection right now. Your computer and your chats are fine.",
        primaryLabel = "Try again",
        primaryAction = PairingProblemAction.TRY_AGAIN,
        tone = PairingProblemTone.WARN,
        autoRetries = true,
    )
    PairingProblem.IdentityMismatch -> PairingProblemPresentation(
        title = "This is not the Aura from the code. Nothing was sent.",
        body = "Make sure you scanned the latest code from your own computer, then scan again.",
        primaryLabel = "Scan again",
        primaryAction = PairingProblemAction.SCAN_AGAIN,
        tone = PairingProblemTone.DANGER,
    )
    PairingProblem.RejectedOnComputer -> PairingProblemPresentation(
        title = "This phone was not connected",
        body = "Someone chose No on the computer. Scan the new code there if this was a mistake.",
        primaryLabel = "Scan again",
        primaryAction = PairingProblemAction.SCAN_AGAIN,
        tone = PairingProblemTone.DANGER,
    )
    PairingProblem.NobodyAnswered -> PairingProblemPresentation(
        title = "Nobody answered on your computer",
        body = "The request timed out before anyone chose Yes. Scan the new code on your computer to try again.",
        primaryLabel = "Scan again",
        primaryAction = PairingProblemAction.SCAN_AGAIN,
        tone = PairingProblemTone.WARN,
    )
    PairingProblem.NoAuraYet -> PairingProblemPresentation(
        title = "Aura lives on a computer",
        body = "Install it on a computer or server first. It takes a few minutes, then come back and scan the code there.",
        primaryLabel = "Send myself the link",
        primaryAction = PairingProblemAction.SEND_INSTALL_LINK,
        secondaryLabel = "Scan a code",
        secondaryAction = PairingProblemAction.BACK_TO_SCAN,
        tone = PairingProblemTone.NEUTRAL,
    )
    is PairingProblem.AppTooOld -> {
        val cleanUrl = problem.downloadUrl.trim()
        val hasUrl = cleanUrl.startsWith("https://", ignoreCase = true) ||
            cleanUrl.startsWith("http://", ignoreCase = true)
        PairingProblemPresentation(
            title = "Update Aura on this phone, then scan again",
            body = if (hasUrl) {
                "A newer version of Aura is needed to connect to your computer."
            } else {
                "Install the latest version of Aura from your computer's setup page, then scan again."
            },
            primaryLabel = if (hasUrl) "Update" else "Scan again",
            primaryAction = if (hasUrl) PairingProblemAction.OPEN_UPDATE_URL else PairingProblemAction.SCAN_AGAIN,
            secondaryLabel = if (hasUrl) "Scan again" else null,
            secondaryAction = if (hasUrl) PairingProblemAction.SCAN_AGAIN else null,
            tone = PairingProblemTone.WARN,
        )
    }
    is PairingProblem.DisconnectedLater -> {
        val display = problem.serverName.trim().ifEmpty { "your computer" }
        PairingProblemPresentation(
            title = "This phone is no longer connected to $display",
            body = "You were disconnected from that computer. Scan a new code there if you want to connect again.",
            primaryLabel = "Scan a new code",
            primaryAction = PairingProblemAction.SCAN_AGAIN,
            tone = PairingProblemTone.WARN,
        )
    }
}

fun classifyPairingError(
    error: Throwable,
    duringWait: Boolean = false,
    serverName: String? = null,
): PairingProblem = when (error) {
    is ClientUpgradeRequiredException -> PairingProblem.AppTooOld(error.downloadUrl)
    is IdentityVerificationException -> PairingProblem.IdentityMismatch
    is RelayDaemonOfflineException -> PairingProblem.ComputerOffline(serverName.orEmpty())
    is AppApiException -> when {
        error.statusCode == 409 && error.errorCode == "pairing_code_used" -> PairingProblem.CodeAlreadyUsed
        error.statusCode == 410 && error.errorCode == "pairing_code_expired" ->
            if (duringWait) PairingProblem.NobodyAnswered else PairingProblem.CodeExpired
        error.statusCode == 400 && error.errorCode == "pairing_code_invalid" -> PairingProblem.NotAuraCode
        error.statusCode in 502..504 -> PairingProblem.RelayNotReachable
        else -> PairingProblem.NotAuraCode
    }
    is IllegalArgumentException -> PairingProblem.NotAuraCode
    is RelayProtocolException -> PairingProblem.RelayNotReachable
    else -> PairingProblem.RelayNotReachable
}

private val RFC3339_REGEX = Regex(
    """^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2}):(\d{2})(?:\.(\d{1,9}))?(Z|[+-]\d{2}:\d{2})$""",
)

fun parseRfc3339EpochMs(raw: String): Long? {
    val match = RFC3339_REGEX.matchEntire(raw.trim()) ?: return null
    val year = match.groupValues[1].toIntOrNull() ?: return null
    val month = match.groupValues[2].toIntOrNull() ?: return null
    val day = match.groupValues[3].toIntOrNull() ?: return null
    val hour = match.groupValues[4].toIntOrNull() ?: return null
    val minute = match.groupValues[5].toIntOrNull() ?: return null
    val second = match.groupValues[6].toIntOrNull() ?: return null
    val frac = match.groupValues[7]
    val tz = match.groupValues[8]

    if (month !in 1..12 || day !in 1..31 || hour !in 0..23 || minute !in 0..59 || second !in 0..59) {
        return null
    }
    val maxDay = daysInMonth(year, month)
    if (day > maxDay) return null

    val days = daysFromCivil(year, month, day)
    val baseSeconds = days * 86_400L + hour * 3_600L + minute * 60L + second
    val fracMs = if (frac.isEmpty()) 0L else frac.padEnd(3, '0').take(3).toLongOrNull() ?: 0L

    val offsetSeconds = if (tz == "Z") {
        0L
    } else {
        val sign = if (tz[0] == '-') -1L else 1L
        val offH = tz.substring(1, 3).toIntOrNull() ?: return null
        val offM = tz.substring(4, 6).toIntOrNull() ?: return null
        if (offH > 23 || offM > 59) return null
        sign * (offH * 3_600L + offM * 60L)
    }

    return (baseSeconds - offsetSeconds) * 1_000L + fracMs
}

private fun isLeapYear(year: Int): Boolean =
    (year % 4 == 0 && year % 100 != 0) || (year % 400 == 0)

private fun daysInMonth(year: Int, month: Int): Int = when (month) {
    1, 3, 5, 7, 8, 10, 12 -> 31
    4, 6, 9, 11 -> 30
    2 -> if (isLeapYear(year)) 29 else 28
    else -> 31
}

private fun daysFromCivil(y: Int, m: Int, d: Int): Long {
    val yr = if (m <= 2) y - 1 else y
    val era = if (yr >= 0) yr / 400 else (yr - 399) / 400
    val yoe = yr - era * 400
    val doy = (153 * (m + (if (m > 2) -3 else 9)) + 2) / 5 + d - 1
    val doe = yoe * 365 + yoe / 4 - yoe / 100 + doy
    return era.toLong() * 146_097L + doe.toLong() - 719_468L
}
