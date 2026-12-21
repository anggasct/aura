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
    val verificationCode: String = "",
    val remainingAttempts: Int = 3,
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
