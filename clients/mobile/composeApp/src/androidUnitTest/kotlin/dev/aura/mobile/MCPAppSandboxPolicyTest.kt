package dev.aura.mobile

import dev.aura.mobile.ui.components.BridgeCallVerdict
import dev.aura.mobile.ui.components.BridgeRateLimiter
import dev.aura.mobile.ui.components.MCPAppSandboxPolicy
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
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
}
