package dev.aura.mobile.ui.components

import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Modifier
import androidx.compose.ui.interop.UIKitView
import dev.aura.mobile.protocol.AuraWireJson
import dev.aura.mobile.protocol.MCPAppDescriptor
import kotlinx.cinterop.ExperimentalForeignApi
import kotlinx.serialization.json.JsonObject
import platform.Foundation.NSDate
import platform.Foundation.NSURL
import platform.Foundation.timeIntervalSince1970
import platform.WebKit.WKNavigationAction
import platform.WebKit.WKNavigationActionPolicy
import platform.WebKit.WKNavigationDelegateProtocol
import platform.WebKit.WKScriptMessage
import platform.WebKit.WKScriptMessageHandlerProtocol
import platform.WebKit.WKUserContentController
import platform.WebKit.WKWebView
import platform.WebKit.WKWebViewConfiguration
import platform.WebKit.WKWebsiteDataStore
import platform.darwin.NSObject

private class AuraIOSMCPBridgeHandler(
    var expectedNonce: String,
    var allowedActions: List<String>,
    var onBridgeAction: (actionId: String, payload: JsonObject, bridgeNonce: String) -> Unit,
) : NSObject(), WKScriptMessageHandlerProtocol {
    private val rateLimiter = BridgeRateLimiter()

    override fun userContentController(
        userContentController: WKUserContentController,
        didReceiveScriptMessage: WKScriptMessage,
    ) {
        val body = didReceiveScriptMessage.body as? Map<*, *> ?: return
        val nonce = body["nonce"]?.toString().orEmpty()
        val actionId = body["action_id"]?.toString().orEmpty()
        val payloadJson = body["payload"]?.toString().orEmpty()
        val nowMs = (NSDate().timeIntervalSince1970 * 1000.0).toLong()
        val verdict = MCPAppSandboxPolicy.validateBridgeCall(
            providedNonce = nonce,
            expectedNonce = expectedNonce,
            actionId = actionId,
            allowedActions = allowedActions,
            nowMs = nowMs,
            rateLimiter = rateLimiter,
        )
        if (verdict != BridgeCallVerdict.ALLOWED) {
            return
        }
        val parsed = runCatching {
            AuraWireJson.parseToJsonElement(payloadJson.ifBlank { "{}" }) as? JsonObject
        }.getOrNull() ?: JsonObject(emptyMap())
        onBridgeAction(actionId.trim(), parsed, nonce.trim())
    }
}

private class AuraIOSMCPNavigationDelegate : NSObject(), WKNavigationDelegateProtocol {
    override fun webView(
        webView: WKWebView,
        decidePolicyForNavigationAction: WKNavigationAction,
        decisionHandler: (WKNavigationActionPolicy) -> Unit,
    ) {
        val url = decidePolicyForNavigationAction.request.URL?.absoluteString
        val policy = if (MCPAppSandboxPolicy.isRequestAllowed(url)) {
            WKNavigationActionPolicy.WKNavigationActionPolicyAllow
        } else {
            WKNavigationActionPolicy.WKNavigationActionPolicyCancel
        }
        decisionHandler(policy)
    }
}

@OptIn(ExperimentalForeignApi::class)
@Composable
actual fun MCPAppWebView(
    descriptor: MCPAppDescriptor,
    onBridgeAction: (actionId: String, payload: JsonObject, bridgeNonce: String) -> Unit,
    modifier: Modifier,
) {
    val bridgeHandler = remember {
        AuraIOSMCPBridgeHandler(
            expectedNonce = descriptor.bridgeNonce,
            allowedActions = descriptor.allowedActions,
            onBridgeAction = onBridgeAction,
        )
    }
    val navDelegate = remember { AuraIOSMCPNavigationDelegate() }
    val lastHtml = remember { mutableListOf<String>() }
    val cspWrappedHtml = remember(descriptor.html, descriptor.csp) {
        val meta = if (descriptor.csp.isNotBlank()) {
            """<meta http-equiv="Content-Security-Policy" content="${descriptor.csp.replace("\"", "&quot;")}">"""
        } else {
            ""
        }
        """<!doctype html><html><head><meta charset="utf-8">$meta</head><body>${descriptor.html}</body></html>"""
    }

    UIKitView(
        modifier = modifier,
        factory = {
            val contentController = WKUserContentController()
            contentController.addScriptMessageHandler(bridgeHandler, name = "AuraMCPBridge")
            val config = WKWebViewConfiguration().apply {
                websiteDataStore = WKWebsiteDataStore.nonPersistentDataStore()
                userContentController = contentController
            }
            WKWebView(frame = platform.CoreGraphics.CGRectMake(0.0, 0.0, 0.0, 0.0), configuration = config).apply {
                navigationDelegate = navDelegate
                lastHtml.clear()
                lastHtml.add(cspWrappedHtml)
                loadHTMLString(cspWrappedHtml, baseURL = NSURL.URLWithString("about:blank"))
            }
        },
        update = { webView ->
            bridgeHandler.expectedNonce = descriptor.bridgeNonce
            bridgeHandler.allowedActions = descriptor.allowedActions
            bridgeHandler.onBridgeAction = onBridgeAction
            if (lastHtml.firstOrNull() != cspWrappedHtml) {
                lastHtml.clear()
                lastHtml.add(cspWrappedHtml)
                webView.loadHTMLString(cspWrappedHtml, baseURL = NSURL.URLWithString("about:blank"))
            }
        },
        onRelease = { webView ->
            webView.stopLoading()
            webView.configuration.userContentController.removeScriptMessageHandlerForName("AuraMCPBridge")
        },
    )
}
