package dev.aura.mobile.node

import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import dev.aura.mobile.protocol.NodeCommandFrame
import dev.aura.mobile.protocol.NodeCommandResultFrame
import kotlinx.coroutines.CoroutineDispatcher
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.put

class ClipboardNodeExecutor(
    private val context: Context,
    private val isForegroundProvider: () -> Boolean = { true },
    private val mainDispatcher: CoroutineDispatcher = Dispatchers.Main,
    private val clipboardReader: (() -> String?)? = null,
    private val clipboardWriter: ((String) -> Unit)? = null,
) {
    companion object {
        const val MAX_CLIPBOARD_BYTES: Int = 64 * 1024

        fun capUtf8Bytes(text: String, maxBytes: Int = MAX_CLIPBOARD_BYTES): Pair<String, Boolean> {
            val encoded = text.encodeToByteArray()
            if (encoded.size <= maxBytes) return text to false
            var cut = maxBytes
            while (cut > 0 && (encoded[cut].toInt() and 0xC0) == 0x80) {
                cut--
            }
            return encoded.decodeToString(0, cut) to true
        }
    }

    suspend fun execute(cmd: NodeCommandFrame): NodeCommandResultFrame {
        val rawParams = cmd.params as? JsonObject ?: JsonObject(emptyMap())
        val params = (rawParams["params"] as? JsonObject) ?: rawParams
        return when (cmd.action) {
            "clipboard_read" -> {
                if (!isForegroundProvider()) {
                    return NodeCommandResultFrame(
                        commandId = cmd.commandId,
                        intentId = cmd.intentId,
                        status = "foreground_required",
                        errorCode = "node_not_in_use",
                        errorMessage = "clipboard read requires foreground window focus",
                    )
                }
                val raw = withContext(mainDispatcher) {
                    if (clipboardReader != null) {
                        clipboardReader.invoke()
                    } else {
                        val cm = context.getSystemService(Context.CLIPBOARD_SERVICE) as? ClipboardManager
                        cm?.primaryClip?.getItemAt(0)?.coerceToText(context)?.toString()
                    }
                }.orEmpty()
                val (capped, truncated) = capUtf8Bytes(raw)
                NodeCommandResultFrame(
                    commandId = cmd.commandId,
                    intentId = cmd.intentId,
                    status = "succeeded",
                    data = buildJsonObject {
                        put("text", capped)
                        put("truncated", truncated)
                    },
                )
            }
            "clipboard_write" -> {
                val text = (params["text"] as? JsonPrimitive)?.contentOrNull.orEmpty()
                val (capped, _) = capUtf8Bytes(text)
                withContext(mainDispatcher) {
                    if (clipboardWriter != null) {
                        clipboardWriter.invoke(capped)
                    } else {
                        val cm = context.getSystemService(Context.CLIPBOARD_SERVICE) as? ClipboardManager
                        cm?.setPrimaryClip(ClipData.newPlainText("Aura", capped))
                    }
                }
                NodeCommandResultFrame(
                    commandId = cmd.commandId,
                    intentId = cmd.intentId,
                    status = "succeeded",
                    data = buildJsonObject { put("written_bytes", capped.encodeToByteArray().size) },
                )
            }
            else -> NodeCommandResultFrame(
                commandId = cmd.commandId,
                intentId = cmd.intentId,
                status = "failed",
                errorCode = "invalid_argument",
                errorMessage = "unsupported clipboard action: ${cmd.action}",
            )
        }
    }
}
