package dev.aura.mobile.node

import android.content.Context
import android.content.Intent
import androidx.core.content.ContextCompat
import dev.aura.mobile.crypto.HexCodec
import dev.aura.mobile.crypto.PlatformCrypto
import dev.aura.mobile.protocol.NodeCommandFrame
import dev.aura.mobile.protocol.NodeCommandResultFrame
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import java.util.concurrent.TimeUnit

class MediaProjectionNodeExecutor(
    private val context: Context,
    private val consentRequester: (suspend () -> Pair<Int, Intent>?)? = null,
    private val frameCapturer: (suspend () -> Pair<String, ByteArray>)? = null,
) {
    companion object {
        const val MAX_SNAPSHOT_BYTES: Int = 10 * 1024 * 1024
    }

    suspend fun execute(cmd: NodeCommandFrame, api: NodeApiPort): NodeCommandResultFrame {
        val (mediaType, bytes) = try {
            if (frameCapturer != null) {
                frameCapturer.invoke()
            } else {
                val consent = consentRequester?.invoke()
                    ?: return NodeCommandResultFrame(
                        commandId = cmd.commandId,
                        intentId = cmd.intentId,
                        status = "denied",
                        errorCode = "permission_revoked",
                        errorMessage = "screen capture consent was not granted",
                    )
                val future = MediaProjectionCaptureService.prepareCaptureFuture()
                val svcIntent = Intent(context, MediaProjectionCaptureService::class.java).apply {
                    putExtra(MediaProjectionCaptureService.EXTRA_RESULT_CODE, consent.first)
                    putExtra(MediaProjectionCaptureService.EXTRA_RESULT_DATA, consent.second)
                }
                ContextCompat.startForegroundService(context, svcIntent)
                val captured = withContext(Dispatchers.IO) {
                    future.get(10, TimeUnit.SECONDS)
                }
                "image/jpeg" to captured
            }
        } catch (e: Exception) {
            return NodeCommandResultFrame(
                commandId = cmd.commandId,
                intentId = cmd.intentId,
                status = "failed",
                errorCode = "screen_snapshot_failed",
                errorMessage = e.message ?: "screen snapshot failed",
            )
        }

        if (bytes.size > MAX_SNAPSHOT_BYTES) {
            return NodeCommandResultFrame(
                commandId = cmd.commandId,
                intentId = cmd.intentId,
                status = "failed",
                errorCode = "payload_too_large",
                errorMessage = "snapshot exceeds $MAX_SNAPSHOT_BYTES byte cap",
            )
        }

        val uploaded = api.uploadArtifact(
            intentId = cmd.intentId,
            commandId = cmd.commandId,
            mediaType = mediaType,
            bytes = bytes,
        )
        val sha256 = uploaded.sha256.ifBlank { HexCodec.encodeLower(PlatformCrypto.sha256(bytes)) }
        return NodeCommandResultFrame(
            commandId = cmd.commandId,
            intentId = cmd.intentId,
            status = "succeeded",
            artifactId = uploaded.artifactId,
            data = buildJsonObject {
                put("artifact_id", uploaded.artifactId)
                put("media_type", uploaded.mediaType.ifBlank { mediaType })
                put("size_bytes", uploaded.sizeBytes)
                put("sha256", sha256)
            },
        )
    }
}
