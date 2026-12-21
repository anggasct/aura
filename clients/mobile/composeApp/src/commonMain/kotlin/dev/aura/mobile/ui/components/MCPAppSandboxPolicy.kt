package dev.aura.mobile.ui.components

import dev.aura.mobile.protocol.MCPAppDescriptor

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

    private val headOpenRegex = Regex("<head\\b[^>]*>", RegexOption.IGNORE_CASE)
    private val htmlOpenRegex = Regex("<html\\b[^>]*>", RegexOption.IGNORE_CASE)
    private val doctypeRegex = Regex("^\\s*<!doctype\\b[^>]*>", RegexOption.IGNORE_CASE)

    private fun escapeHtmlAttr(raw: String): String = buildString(raw.length) {
        for (ch in raw) {
            when (ch) {
                '&' -> append("&amp;")
                '"' -> append("&quot;")
                '<' -> append("&lt;")
                '>' -> append("&gt;")
                else -> append(ch)
            }
        }
    }

    private fun quoteJsString(raw: String): String = buildString(raw.length + 2) {
        append('"')
        for (ch in raw) {
            when (ch) {
                '\\' -> append("\\\\")
                '"' -> append("\\\"")
                '\n' -> append("\\n")
                '\r' -> append("\\r")
                '\t' -> append("\\t")
                '<' -> append("\\u003c")
                '>' -> append("\\u003e")
                '&' -> append("\\u0026")
                '\u2028' -> append("\\u2028")
                '\u2029' -> append("\\u2029")
                else -> if (ch.code < 0x20) {
                    append("\\u")
                    append(ch.code.toString(16).padStart(4, '0'))
                } else {
                    append(ch)
                }
            }
        }
        append('"')
    }

    fun buildBootstrapScript(bridgeNonce: String, allowedActions: List<String> = emptyList()): String {
        val cleanNonce = bridgeNonce.trim()
        val nonceJs = quoteJsString(cleanNonce)
        val actionsJs = allowedActions
            .map { it.trim() }
            .filter { it.isNotEmpty() }
            .joinToString(separator = ",", prefix = "[", postfix = "]") { quoteJsString(it) }
        return buildString {
            append("(function(){if(window.__AURA_MCP_BRIDGE__)return;")
            append("var n=").append(nonceJs).append(";")
            append("var a=").append(actionsJs).append(";")
            append("var b=Object.freeze({version:1,bridge_nonce:n,bridgeNonce:n,")
            append("allowed_actions:Object.freeze(a.slice()),allowedActions:Object.freeze(a.slice()),")
            append("postAction:function(id,p){var k=typeof id===\"string\"?id.trim():\"\";if(!k)return false;")
            append("var d=p&&typeof p===\"object\"&&!Array.isArray(p)?p:{};")
            append("if(window.AuraMCPBridge&&typeof window.AuraMCPBridge.postAction===\"function\"){window.AuraMCPBridge.postAction(n,k,JSON.stringify(d));return true;}")
            append("if(window.webkit&&window.webkit.messageHandlers&&window.webkit.messageHandlers.AuraMCPBridge&&typeof window.webkit.messageHandlers.AuraMCPBridge.postMessage===\"function\"){window.webkit.messageHandlers.AuraMCPBridge.postMessage({nonce:n,action_id:k,payload:JSON.stringify(d)});return true;}")
            append("if(window.parent&&window.parent!==window&&typeof window.parent.postMessage===\"function\"){window.parent.postMessage({type:\"aura.mcp_app.interact\",bridge_nonce:n,action_id:k,payload:d},\"*\");return true;}")
            append("return false;}});")
            append("Object.defineProperty(window,\"__AURA_MCP_BRIDGE__\",{value:b,writable:false,configurable:false,enumerable:false});})();")
        }
    }

    fun buildSandboxedHtml(descriptor: MCPAppDescriptor): String {
        val effectiveCsp = descriptor.csp.trim().ifEmpty { "default-src 'none'" }
        val cspMeta = """<meta http-equiv="Content-Security-Policy" content="${escapeHtmlAttr(effectiveCsp)}">"""
        val cleanCspNonce = descriptor.cspNonce.trim()
        val cleanBridgeNonce = descriptor.bridgeNonce.trim()
        val rawHtml = descriptor.html

        val hasInjectedBridge = cleanCspNonce.isNotEmpty() &&
            rawHtml.contains("""<script nonce="$cleanCspNonce" data-aura-mcp-bridge="1">""")
        val bootstrapTag = if (!hasInjectedBridge && cleanBridgeNonce.isNotEmpty()) {
            val nonceAttr = if (cleanCspNonce.isNotEmpty()) """ nonce="${escapeHtmlAttr(cleanCspNonce)}"""" else ""
            """<script$nonceAttr data-aura-mcp-bridge="1">${buildBootstrapScript(cleanBridgeNonce, descriptor.allowedActions)}</script>"""
        } else {
            ""
        }

        val headInjection = cspMeta + bootstrapTag
        val headMatch = headOpenRegex.find(rawHtml)
        if (headMatch != null) {
            val insertAt = headMatch.range.last + 1
            return rawHtml.substring(0, insertAt) + headInjection + rawHtml.substring(insertAt)
        }
        val htmlMatch = htmlOpenRegex.find(rawHtml)
        if (htmlMatch != null) {
            val insertAt = htmlMatch.range.last + 1
            return rawHtml.substring(0, insertAt) +
                """<head><meta charset="utf-8">$headInjection</head>""" +
                rawHtml.substring(insertAt)
        }
        val doctypeMatch = doctypeRegex.find(rawHtml)
        if (doctypeMatch != null) {
            val insertAt = doctypeMatch.range.last + 1
            return rawHtml.substring(0, insertAt) +
                """<head><meta charset="utf-8">$headInjection</head>""" +
                rawHtml.substring(insertAt)
        }
        return """<!doctype html><html><head><meta charset="utf-8">$headInjection</head><body>$rawHtml</body></html>"""
    }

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
