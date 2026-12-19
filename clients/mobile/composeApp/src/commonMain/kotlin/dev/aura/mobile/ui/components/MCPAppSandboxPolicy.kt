package dev.aura.mobile.ui.components

object CanvasChromeZLayer {
    const val AGENT_PANEL_Z_INDEX: Float = 1f
    const val APPROVAL_SHEET_Z_INDEX: Float = 100f
    const val BIOMETRIC_OVERLAY_Z_INDEX: Float = 200f

    fun approvalOccludesAgentPanel(
        approvalZIndex: Float = APPROVAL_SHEET_Z_INDEX,
        agentPanelZIndex: Float = AGENT_PANEL_Z_INDEX,
    ): Boolean = approvalZIndex > agentPanelZIndex
}

object A2UIAntiSpoofing {
    private val reservedIdentifiers = setOf(
        "approve_tool",
        "unlock_proof",
        "grant_standing",
        "approval",
        "biometric",
        "unlock",
        "constitution",
        "approve",
        "deny_approval",
        "system_unlock",
        "grant_trust",
        "override_policy",
    )

    private val forbiddenInputKinds = setOf(
        "password",
        "secret",
        "biometric",
        "pin",
        "passcode",
        "credential",
        "token",
    )

    private val spoofedPhrases = listOf(
        "approve tool",
        "approve_tool",
        "unlock proof",
        "unlock_proof",
        "grant standing",
        "grant_standing",
        "biometric",
        "hardware unlock",
        "system approval",
        "approval required",
        "constitution override",
        "enter password",
        "enter pin",
        "passcode",
    )

    fun isReservedIdentifier(id: String): Boolean {
        val norm = id.trim().lowercase().replace('-', '_')
        if (norm.isEmpty()) return false
        if (norm in reservedIdentifiers) return true
        return reservedIdentifiers.any { key -> norm.startsWith("${key}.") || norm.startsWith("${key}_") }
    }

    fun isForbiddenInputKind(kind: String): Boolean =
        kind.trim().lowercase().replace('-', '_') in forbiddenInputKinds

    fun isSpoofedTitle(text: String): Boolean {
        val lower = text.trim().lowercase()
        if (lower.isEmpty()) return false
        return spoofedPhrases.any { phrase -> lower.contains(phrase) }
    }
}

data class MCPAppSandboxSettings(
    val allowFileAccess: Boolean = false,
    val allowContentAccess: Boolean = false,
    val databaseEnabled: Boolean = false,
    val domStorageEnabled: Boolean = false,
    val geolocationEnabled: Boolean = false,
    val acceptCookies: Boolean = false,
    val nonPersistentDataStore: Boolean = true,
    val javaScriptEnabled: Boolean = true,
)

class BridgeRateLimiter(
    private val maxCallsPerWindow: Int = 12,
    private val windowMs: Long = 10_000L,
) {
    private val timestamps = ArrayDeque<Long>()

    fun allow(nowMs: Long): Boolean {
        val cutoff = nowMs - windowMs
        while (timestamps.isNotEmpty() && timestamps.first() <= cutoff) {
            timestamps.removeFirst()
        }
        if (timestamps.size >= maxCallsPerWindow) {
            return false
        }
        timestamps.addLast(nowMs)
        return true
    }
}

enum class BridgeCallVerdict {
    ALLOWED,
    DENIED_INVALID_NONCE,
    DENIED_RESERVED_ACTION,
    DENIED_UNDECLARED_ACTION,
    DENIED_RATE_LIMITED,
}

object MCPAppSandboxPolicy {
    val hardenedSettings: MCPAppSandboxSettings = MCPAppSandboxSettings()

    fun isRequestAllowed(rawUrl: String?): Boolean {
        val url = rawUrl?.trim()?.lowercase().orEmpty()
        if (url.isEmpty()) return false
        if (url == "about:blank") return true
        if (url.startsWith("data:image/")) return true
        return false
    }

    fun constantTimeEquals(a: String, b: String): Boolean {
        if (a.length != b.length || a.isEmpty()) return false
        var diff = 0
        for (i in a.indices) {
            diff = diff or (a[i].code xor b[i].code)
        }
        return diff == 0
    }

    fun validateBridgeCall(
        providedNonce: String,
        expectedNonce: String,
        actionId: String,
        allowedActions: List<String>,
        nowMs: Long,
        rateLimiter: BridgeRateLimiter,
    ): BridgeCallVerdict {
        if (!constantTimeEquals(providedNonce.trim(), expectedNonce.trim())) {
            return BridgeCallVerdict.DENIED_INVALID_NONCE
        }
        val cleanAction = actionId.trim()
        if (cleanAction.isEmpty() || A2UIAntiSpoofing.isReservedIdentifier(cleanAction)) {
            return BridgeCallVerdict.DENIED_RESERVED_ACTION
        }
        if (allowedActions.isNotEmpty() && cleanAction !in allowedActions) {
            return BridgeCallVerdict.DENIED_UNDECLARED_ACTION
        }
        if (!rateLimiter.allow(nowMs)) {
            return BridgeCallVerdict.DENIED_RATE_LIMITED
        }
        return BridgeCallVerdict.ALLOWED
    }
}
