package dev.aura.mobile

import dev.aura.mobile.protocol.MCPAppDescriptor
import dev.aura.mobile.ui.components.BridgeCallVerdict
import dev.aura.mobile.ui.components.BridgeRateLimiter
import dev.aura.mobile.ui.components.MCPAppSandboxPolicy
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNotNull
import kotlin.test.assertTrue

class MCPAppSandboxPolicyTest {

    @Test
    fun blocksAllNetworkFileAndUnauthenticatedBridgeCalls() {
        val settings = MCPAppSandboxPolicy.hardenedSettings
        assertFalse(settings.allowFileAccess)
        assertFalse(settings.allowContentAccess)
        assertFalse(settings.databaseEnabled)
        assertFalse(settings.domStorageEnabled)
        assertFalse(settings.geolocationEnabled)
        assertFalse(settings.acceptCookies)
        assertTrue(settings.nonPersistentDataStore)

        val blockedUrls = listOf(
            "https://evil.example/exfil",
            "http://127.0.0.1:8080/internal",
            "file:///etc/passwd",
            "content://com.android.contacts/data",
            "intent://scan/#Intent;end",
            "javascript:alert(1)",
            "ws://evil.example/ws",
            "",
            null,
        )
        for (url in blockedUrls) {
            assertFalse(MCPAppSandboxPolicy.isRequestAllowed(url), "expected URL to be blocked: $url")
        }
        assertTrue(MCPAppSandboxPolicy.isRequestAllowed("about:blank"))
        assertTrue(MCPAppSandboxPolicy.isRequestAllowed("data:image/png;base64,iVBORw0KGgo="))

        val limiter = BridgeRateLimiter(maxCallsPerWindow = 2, windowMs = 5_000L)
        val expectedNonce = "0123456789abcdef0123456789abcdef"

        assertEquals(
            BridgeCallVerdict.DENIED_INVALID_NONCE,
            MCPAppSandboxPolicy.validateBridgeCall(
                providedNonce = "wrong-nonce",
                expectedNonce = expectedNonce,
                actionId = "drilldown",
                allowedActions = listOf("drilldown"),
                nowMs = 1_000L,
                rateLimiter = limiter,
            ),
        )
        assertEquals(
            BridgeCallVerdict.DENIED_RESERVED_ACTION,
            MCPAppSandboxPolicy.validateBridgeCall(
                providedNonce = expectedNonce,
                expectedNonce = expectedNonce,
                actionId = "approve_tool",
                allowedActions = emptyList(),
                nowMs = 1_000L,
                rateLimiter = limiter,
            ),
        )
        assertEquals(
            BridgeCallVerdict.DENIED_UNDECLARED_ACTION,
            MCPAppSandboxPolicy.validateBridgeCall(
                providedNonce = expectedNonce,
                expectedNonce = expectedNonce,
                actionId = "undeclared_action",
                allowedActions = listOf("drilldown"),
                nowMs = 1_000L,
                rateLimiter = limiter,
            ),
        )
        assertEquals(
            BridgeCallVerdict.ALLOWED,
            MCPAppSandboxPolicy.validateBridgeCall(
                providedNonce = expectedNonce,
                expectedNonce = expectedNonce,
                actionId = "drilldown",
                allowedActions = listOf("drilldown"),
                nowMs = 1_000L,
                rateLimiter = limiter,
            ),
        )
        assertEquals(
            BridgeCallVerdict.ALLOWED,
            MCPAppSandboxPolicy.validateBridgeCall(
                providedNonce = expectedNonce,
                expectedNonce = expectedNonce,
                actionId = "drilldown",
                allowedActions = listOf("drilldown"),
                nowMs = 2_000L,
                rateLimiter = limiter,
            ),
        )
        assertEquals(
            BridgeCallVerdict.DENIED_RATE_LIMITED,
            MCPAppSandboxPolicy.validateBridgeCall(
                providedNonce = expectedNonce,
                expectedNonce = expectedNonce,
                actionId = "drilldown",
                allowedActions = listOf("drilldown"),
                nowMs = 3_000L,
                rateLimiter = limiter,
            ),
        )
    }

    @Test
    fun injectsCspAndBridgeNonceIntoFullDocumentHeadAndFragments() {
        val cspNonce = "abcdef0123456789abcdef0123456789"
        val bridgeNonce = "99887766554433221100ffeeddccbbaa"
        val csp = "default-src 'none'; script-src 'nonce-$cspNonce'; connect-src 'none'"

        val fullDoc = MCPAppDescriptor(
            server = "analytics",
            resourceUri = "ui://analytics/overview",
            html = """<!DOCTYPE html><html lang="en"><head data-x="1"><title>Analytics</title></head><body><div id="app">Hi</div></body></html>""",
            csp = csp,
            cspNonce = cspNonce,
            bridgeNonce = bridgeNonce,
            allowedActions = listOf("drilldown", "safe</script><script>alert(1)"),
        )
        val builtFull = MCPAppSandboxPolicy.buildSandboxedHtml(fullDoc)
        assertTrue(builtFull.startsWith("""<!DOCTYPE html><html lang="en"><head data-x="1">"""))
        assertFalse(builtFull.contains("<body><!DOCTYPE html>", ignoreCase = true))
        assertEquals(1, Regex("<html\\b", RegexOption.IGNORE_CASE).findAll(builtFull).count())
        assertEquals(1, Regex("<head\\b", RegexOption.IGNORE_CASE).findAll(builtFull).count())
        assertEquals(1, Regex("<body\\b", RegexOption.IGNORE_CASE).findAll(builtFull).count())
        val cspIdx = builtFull.indexOf("""<meta http-equiv="Content-Security-Policy"""")
        val bootstrapIdx = builtFull.indexOf("""<script nonce="$cspNonce" data-aura-mcp-bridge="1">""")
        val headCloseIdx = builtFull.indexOf("</head>")
        assertTrue(cspIdx > 0 && bootstrapIdx > cspIdx && headCloseIdx > bootstrapIdx)
        assertTrue(builtFull.contains("__AURA_MCP_BRIDGE__"))
        assertTrue(builtFull.contains("AuraMCPBridge.postAction"))
        assertTrue(builtFull.contains("webkit.messageHandlers.AuraMCPBridge.postMessage"))
        assertFalse(builtFull.contains("safe</script>"))

        val extractedNonce = Regex("""var n="([0-9a-f]{32})"""").find(builtFull)?.groupValues?.get(1)
        assertNotNull(extractedNonce)
        assertEquals(bridgeNonce, extractedNonce)

        val limiter = BridgeRateLimiter()
        assertEquals(
            BridgeCallVerdict.ALLOWED,
            MCPAppSandboxPolicy.validateBridgeCall(
                providedNonce = extractedNonce,
                expectedNonce = bridgeNonce,
                actionId = "drilldown",
                allowedActions = listOf("drilldown"),
                nowMs = 1_000L,
                rateLimiter = limiter,
            ),
        )
        assertEquals(
            BridgeCallVerdict.DENIED_INVALID_NONCE,
            MCPAppSandboxPolicy.validateBridgeCall(
                providedNonce = "",
                expectedNonce = bridgeNonce,
                actionId = "drilldown",
                allowedActions = listOf("drilldown"),
                nowMs = 1_000L,
                rateLimiter = limiter,
            ),
        )

        val noHeadDoc = MCPAppSandboxPolicy.buildSandboxedHtml(
            fullDoc.copy(html = """<html><body><p>Body only</p></body></html>"""),
        )
        assertTrue(noHeadDoc.startsWith("""<html><head><meta charset="utf-8"><meta http-equiv="Content-Security-Policy""""))
        assertEquals(1, Regex("<html\\b", RegexOption.IGNORE_CASE).findAll(noHeadDoc).count())

        val fragmentDoc = MCPAppSandboxPolicy.buildSandboxedHtml(
            fullDoc.copy(html = """<div><span>Fragment</span></div>"""),
        )
        assertTrue(fragmentDoc.startsWith("""<!doctype html><html><head><meta charset="utf-8">"""))
        assertTrue(fragmentDoc.contains("""<body><div><span>Fragment</span></div></body></html>"""))
        assertTrue(fragmentDoc.contains("""<script nonce="$cspNonce" data-aura-mcp-bridge="1">"""))

        val serverInjected = MCPAppSandboxPolicy.buildSandboxedHtml(
            fullDoc.copy(
                html = """<!DOCTYPE html><html><head><script nonce="$cspNonce" data-aura-mcp-bridge="1">/*go*/</script></head><body><p>Ok</p></body></html>""",
            ),
        )
        assertEquals(1, Regex("""data-aura-mcp-bridge="1"""").findAll(serverInjected).count())

        val spoofedMarker = MCPAppSandboxPolicy.buildSandboxedHtml(
            fullDoc.copy(
                html = """<!DOCTYPE html><html><head><script nonce="spoofed" data-aura-mcp-bridge="1">/*evil*/</script></head><body><p>Ok</p></body></html>""",
            ),
        )
        assertTrue(spoofedMarker.contains("""<script nonce="$cspNonce" data-aura-mcp-bridge="1">"""))
    }
}
