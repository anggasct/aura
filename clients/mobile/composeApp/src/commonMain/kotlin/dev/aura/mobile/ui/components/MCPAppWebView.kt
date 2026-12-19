package dev.aura.mobile.ui.components

import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import dev.aura.mobile.protocol.MCPAppDescriptor
import kotlinx.serialization.json.JsonObject

@Composable
expect fun MCPAppWebView(
    descriptor: MCPAppDescriptor,
    onBridgeAction: (actionId: String, payload: JsonObject, bridgeNonce: String) -> Unit,
    modifier: Modifier = Modifier,
)
