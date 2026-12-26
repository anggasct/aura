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
    @SerialName("where_kind") val whereKind: String = "unknown",
    @SerialName("client_ip_prefix") val clientIpPrefix: String = "",
    val stay: Boolean = false,
    val choices: List<String> = emptyList(),
    @SerialName("created_at") val createdAt: String = "",
    @SerialName("expires_at") val expiresAt: String = "",
    @SerialName("expires_in_seconds") val expiresInSeconds: Long = 0L,
    @SerialName("server_time") val serverTime: String = "",
    val approved: Boolean = false,
) {
    val isApproved: Boolean
        get() = approved || state.equals("approved", ignoreCase = true)

    val displayBrowserLabel: String
        get() = browserLabel.ifBlank { "Web browser" }

    val whereKindNormalized: String
        get() = when (whereKind.trim().lowercase()) {
            "home" -> "home"
            "outside" -> "outside"
            else -> "unknown"
        }

    val isHomeNetwork: Boolean
        get() = whereKindNormalized == "home"

    val plainWhereLabel: String
        get() = if (isHomeNetwork) "from your home network" else "from outside your home"

    val technicalWhereNote: String
        get() = when (whereKindNormalized) {
            "home" -> "Home network (private address, no unverified proxy headers)"
            "outside" -> "Outside home (public network address)"
            else -> "Unverified network (untrusted proxy header or unknown address)"
        }

    val displayIpPrefix: String
        get() = clientIpPrefix.ifBlank { "Unavailable" }
}

@Serializable
data class WebQrLoginApproveRequest(
    val choice: String,
    @SerialName("unlock_proof") val unlockProof: UnlockProof,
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
    val stay: Boolean = false,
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
            "browser" -> "Browser Sign-In"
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
