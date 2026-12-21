package dev.aura.mobile.protocol

import androidx.compose.runtime.Immutable
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable

@Immutable
@Serializable
data class WebQrLoginInspectResponse(
    @SerialName("login_id") val loginId: String,
    val state: String = "pending",
    @SerialName("browser_label") val browserLabel: String = "",
    @SerialName("client_ip_prefix") val clientIpPrefix: String = "",
    @SerialName("expires_at") val expiresAt: String = "",
    val approved: Boolean = false,
) {
    val isApproved: Boolean
        get() = approved || state.equals("approved", ignoreCase = true)

    val displayBrowserLabel: String
        get() = browserLabel.ifBlank { "Web Browser" }

    val displayIpPrefix: String
        get() = clientIpPrefix.ifBlank { "Unknown network" }
}

@Serializable
data class WebQrLoginApproveRequest(
    @SerialName("verification_code") val verificationCode: String,
    @SerialName("unlock_proof") val unlockProof: UnlockProof? = null,
)

@Immutable
@Serializable
data class WebQrLoginStateResponse(
    @SerialName("login_id") val loginId: String = "",
    val state: String = "",
    val rejected: Boolean = false,
) {
    val isRejected: Boolean
        get() = rejected || state.equals("rejected", ignoreCase = true)
}

@Immutable
@Serializable
data class WebSessionItem(
    @SerialName("session_id") val sessionId: String,
    @SerialName("device_id") val deviceId: String = "",
    @SerialName("browser_label") val browserLabel: String = "",
    @SerialName("client_ip_prefix") val clientIpPrefix: String = "",
    @SerialName("login_method") val loginMethod: String = "qr",
    @SerialName("passkey_enrolled") val passkeyEnrolled: Boolean = false,
    @SerialName("created_at") val createdAt: String = "",
    @SerialName("last_seen_at") val lastSeenAt: String = "",
    @SerialName("expires_at") val expiresAt: String = "",
    @SerialName("is_current") val isCurrent: Boolean = false,
) {
    val displayBrowserLabel: String
        get() = browserLabel.ifBlank { "Web Browser" }

    val loginMethodLabel: String
        get() = when (loginMethod.trim().lowercase()) {
            "passkey" -> "Passkey"
            "qr" -> "QR Sign-In"
            "cli" -> "CLI Recovery"
            "pair" -> "Paired"
            else -> loginMethod.trim().ifBlank { "Web" }
        }
}

@Serializable
data class WebSessionsListResponse(
    val sessions: List<WebSessionItem> = emptyList(),
)

@Serializable
data class WebSessionRevokeResponse(
    val revoked: Boolean = false,
    @SerialName("session_id") val sessionId: String = "",
)

@Serializable
data class WebSessionsRevokeAllResponse(
    @SerialName("revoked_count") val revokedCount: Int = 0,
    @SerialName("revoked_session_ids") val revokedSessionIds: List<String> = emptyList(),
)
