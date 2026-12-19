package dev.aura.mobile.ui.components

import android.annotation.SuppressLint
import android.os.Handler
import android.os.Looper
import android.os.Message
import android.webkit.CookieManager
import android.webkit.JavascriptInterface
import android.webkit.JsPromptResult
import android.webkit.JsResult
import android.webkit.WebChromeClient
import android.webkit.WebResourceRequest
import android.webkit.WebResourceResponse
import android.webkit.WebView
import android.webkit.WebViewClient
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Modifier
import androidx.compose.ui.viewinterop.AndroidView
import dev.aura.mobile.protocol.AuraWireJson
import dev.aura.mobile.protocol.MCPAppDescriptor
import kotlinx.serialization.json.JsonObject
import java.io.ByteArrayInputStream

private class AuraMCPBridgeInterface(
    @Volatile var expectedNonce: String,
    @Volatile var allowedActions: List<String>,
    @Volatile var onBridgeAction: (actionId: String, payload: JsonObject, bridgeNonce: String) -> Unit,
) {
    private val rateLimiter = BridgeRateLimiter()
    private val mainHandler = Handler(Looper.getMainLooper())
    private val lock = Any()

    @JavascriptInterface
    fun postAction(nonce: String, actionId: String, payloadJson: String) {
        val verdict = synchronized(lock) {
            MCPAppSandboxPolicy.validateBridgeCall(
                providedNonce = nonce,
                expectedNonce = expectedNonce,
                actionId = actionId,
                allowedActions = allowedActions,
                nowMs = System.currentTimeMillis(),
                rateLimiter = rateLimiter,
            )
        }
        if (verdict != BridgeCallVerdict.ALLOWED) {
            return
        }
        val parsed = runCatching {
            AuraWireJson.parseToJsonElement(payloadJson.ifBlank { "{}" }) as? JsonObject
        }.getOrNull() ?: JsonObject(emptyMap())
        val callback = onBridgeAction
        val cleanAction = actionId.trim()
        val cleanNonce = nonce.trim()
        mainHandler.post {
            callback(cleanAction, parsed, cleanNonce)
        }
    }
}

@SuppressLint("SetJavaScriptEnabled")
@Composable
actual fun MCPAppWebView(
    descriptor: MCPAppDescriptor,
    onBridgeAction: (actionId: String, payload: JsonObject, bridgeNonce: String) -> Unit,
    modifier: Modifier,
) {
    val bridge = remember {
        AuraMCPBridgeInterface(
            expectedNonce = descriptor.bridgeNonce,
            allowedActions = descriptor.allowedActions,
            onBridgeAction = onBridgeAction,
        )
    }
    val cspWrappedHtml = remember(descriptor.html, descriptor.csp) {
        val meta = if (descriptor.csp.isNotBlank()) {
            """<meta http-equiv="Content-Security-Policy" content="${descriptor.csp.replace("\"", "&quot;")}">"""
        } else {
            ""
        }
        """<!doctype html><html><head><meta charset="utf-8">$meta</head><body>${descriptor.html}</body></html>"""
    }

    AndroidView(
        modifier = modifier,
        factory = { context ->
            WebView(context).apply {
                val cfg = MCPAppSandboxPolicy.hardenedSettings
                settings.javaScriptEnabled = cfg.javaScriptEnabled
                settings.allowFileAccess = cfg.allowFileAccess
                settings.allowContentAccess = cfg.allowContentAccess
                settings.databaseEnabled = cfg.databaseEnabled
                settings.domStorageEnabled = cfg.domStorageEnabled
                settings.setGeolocationEnabled(cfg.geolocationEnabled)
                settings.setSupportMultipleWindows(false)
                settings.javaScriptCanOpenWindowsAutomatically = false
                CookieManager.getInstance().setAcceptCookie(cfg.acceptCookies)
                CookieManager.getInstance().setAcceptThirdPartyCookies(this, false)

                webChromeClient = object : WebChromeClient() {
                    override fun onJsAlert(view: WebView?, url: String?, message: String?, result: JsResult?): Boolean {
                        result?.cancel()
                        return true
                    }

                    override fun onJsConfirm(view: WebView?, url: String?, message: String?, result: JsResult?): Boolean {
                        result?.cancel()
                        return true
                    }

                    override fun onJsPrompt(
                        view: WebView?,
                        url: String?,
                        message: String?,
                        defaultValue: String?,
                        result: JsPromptResult?,
                    ): Boolean {
                        result?.cancel()
                        return true
                    }

                    override fun onCreateWindow(
                        view: WebView?,
                        isDialog: Boolean,
                        isUserGesture: Boolean,
                        resultMsg: Message?,
                    ): Boolean = false
                }

                webViewClient = object : WebViewClient() {
                    override fun shouldOverrideUrlLoading(view: WebView?, request: WebResourceRequest?): Boolean {
                        return !MCPAppSandboxPolicy.isRequestAllowed(request?.url?.toString())
                    }

                    override fun shouldInterceptRequest(
                        view: WebView?,
                        request: WebResourceRequest?,
                    ): WebResourceResponse? {
                        val url = request?.url?.toString()
                        if (MCPAppSandboxPolicy.isRequestAllowed(url)) {
                            return null
                        }
                        return WebResourceResponse(
                            "text/plain",
                            "utf-8",
                            403,
                            "Blocked by Aura MCP App Sandbox",
                            emptyMap(),
                            ByteArrayInputStream(ByteArray(0)),
                        )
                    }
                }

                addJavascriptInterface(bridge, "AuraMCPBridge")
                tag = cspWrappedHtml
                loadDataWithBaseURL("about:blank", cspWrappedHtml, "text/html", "utf-8", null)
            }
        },
        update = { webView ->
            bridge.expectedNonce = descriptor.bridgeNonce
            bridge.allowedActions = descriptor.allowedActions
            bridge.onBridgeAction = onBridgeAction
            if (webView.tag != cspWrappedHtml) {
                webView.tag = cspWrappedHtml
                webView.loadDataWithBaseURL("about:blank", cspWrappedHtml, "text/html", "utf-8", null)
            }
        },
        onRelease = { webView ->
            webView.stopLoading()
            webView.removeJavascriptInterface("AuraMCPBridge")
            webView.destroy()
        },
    )
}
