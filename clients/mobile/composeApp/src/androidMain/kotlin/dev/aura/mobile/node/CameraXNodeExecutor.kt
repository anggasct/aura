package dev.aura.mobile.node

import android.Manifest
import android.content.Context
import android.content.pm.PackageManager
import androidx.camera.core.CameraSelector
import androidx.camera.core.ImageCapture
import androidx.camera.core.ImageCaptureException
import androidx.camera.lifecycle.ProcessCameraProvider
import androidx.core.content.ContextCompat
import androidx.lifecycle.LifecycleOwner
import dev.aura.mobile.crypto.HexCodec
import dev.aura.mobile.crypto.PlatformCrypto
import dev.aura.mobile.protocol.NodeCommandFrame
import dev.aura.mobile.protocol.NodeCommandResultFrame
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlinx.coroutines.withContext
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.intOrNull
import kotlinx.serialization.json.put
import java.io.File
import java.util.concurrent.Executors
import kotlin.coroutines.resume
import kotlin.coroutines.resumeWithException

class CameraXNodeExecutor(
    private val context: Context,
    private val lifecycleOwnerProvider: () -> LifecycleOwner? = { null },
    private val permissionChecker: (String) -> Boolean = { perm ->
        ContextCompat.checkSelfPermission(context, perm) == PackageManager.PERMISSION_GRANTED
    },
    private val photoCapturer: (suspend (lens: String, maxBytes: Int) -> Pair<String, ByteArray>)? = null,
) {
    companion object {
        const val MAX_PHOTO_BYTES: Int = 10 * 1024 * 1024
        const val MAX_CLIP_BYTES: Int = 25 * 1024 * 1024
        const val MAX_CLIP_DURATION_SEC: Int = 15

        fun validateCaptureCaps(action: String, durationSec: Int?, byteSize: Int): String? {
            if (action == "clip") {
                if (durationSec != null && (durationSec <= 0 || durationSec > MAX_CLIP_DURATION_SEC)) {
                    return "clip duration must be between 1 and $MAX_CLIP_DURATION_SEC seconds"
                }
                if (byteSize > MAX_CLIP_BYTES) {
                    return "clip exceeds $MAX_CLIP_BYTES byte cap"
                }
            } else if (byteSize > MAX_PHOTO_BYTES) {
                return "photo exceeds $MAX_PHOTO_BYTES byte cap"
            }
            return null
        }
    }

    suspend fun execute(cmd: NodeCommandFrame, api: NodeApiPort): NodeCommandResultFrame {
        if (!permissionChecker(Manifest.permission.CAMERA)) {
            return NodeCommandResultFrame(
                commandId = cmd.commandId,
                intentId = cmd.intentId,
                status = "denied",
                errorCode = "permission_revoked",
                errorMessage = "CAMERA permission not granted",
            )
        }
        val params = cmd.params as? JsonObject ?: JsonObject(emptyMap())
        val lens = (
            (params["camera"] as? JsonPrimitive)?.contentOrNull
                ?: (params["lens"] as? JsonPrimitive)?.contentOrNull
            )?.lowercase() ?: "rear"
        val durationSec = (params["duration_seconds"] as? JsonPrimitive)?.intOrNull
            ?: (params["duration_sec"] as? JsonPrimitive)?.intOrNull
        if (cmd.action == "clip" && durationSec != null && (durationSec <= 0 || durationSec > MAX_CLIP_DURATION_SEC)) {
            return NodeCommandResultFrame(
                commandId = cmd.commandId,
                intentId = cmd.intentId,
                status = "failed",
                errorCode = "invalid_argument",
                errorMessage = "clip duration must be between 1 and $MAX_CLIP_DURATION_SEC seconds",
            )
        }

        val (mediaType, bytes) = try {
            if (photoCapturer != null) {
                photoCapturer.invoke(lens, if (cmd.action == "clip") MAX_CLIP_BYTES else MAX_PHOTO_BYTES)
            } else if (cmd.action == "clip") {
                return NodeCommandResultFrame(
                    commandId = cmd.commandId,
                    intentId = cmd.intentId,
                    status = "failed",
                    errorCode = "video_capture_unsupported",
                    errorMessage = "video clip capture requires CameraX VideoCapture pipeline",
                )
            } else {
                captureStillPhoto(lens)
            }
        } catch (e: Exception) {
            return NodeCommandResultFrame(
                commandId = cmd.commandId,
                intentId = cmd.intentId,
                status = "failed",
                errorCode = "camera_capture_failed",
                errorMessage = e.message ?: "camera capture failed",
            )
        }

        val capError = validateCaptureCaps(cmd.action, durationSec, bytes.size)
        if (capError != null) {
            return NodeCommandResultFrame(
                commandId = cmd.commandId,
                intentId = cmd.intentId,
                status = "failed",
                errorCode = "payload_too_large",
                errorMessage = capError,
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

    private suspend fun captureStillPhoto(lens: String): Pair<String, ByteArray> {
        val owner = lifecycleOwnerProvider() ?: throw IllegalStateException("camera requires active foreground lifecycle")
        val provider = withContext(Dispatchers.Main) {
            suspendCancellableCoroutine<ProcessCameraProvider> { cont ->
                val future = ProcessCameraProvider.getInstance(context)
                future.addListener(
                    {
                        runCatching { future.get() }
                            .onSuccess { cont.resume(it) }
                            .onFailure { cont.resumeWithException(it) }
                    },
                    ContextCompat.getMainExecutor(context),
                )
            }
        }
        val imageCapture = ImageCapture.Builder()
            .setCaptureMode(ImageCapture.CAPTURE_MODE_MINIMIZE_LATENCY)
            .build()
        val selector = if (lens == "front") CameraSelector.DEFAULT_FRONT_CAMERA else CameraSelector.DEFAULT_BACK_CAMERA
        withContext(Dispatchers.Main) {
            provider.unbindAll()
            provider.bindToLifecycle(owner, selector, imageCapture)
        }
        val tmpFile = File.createTempFile("aura_node_cam_", ".jpg", context.cacheDir)
        val executor = Executors.newSingleThreadExecutor()
        return try {
            suspendCancellableCoroutine<Unit> { cont ->
                val outOpts = ImageCapture.OutputFileOptions.Builder(tmpFile).build()
                imageCapture.takePicture(
                    outOpts,
                    executor,
                    object : ImageCapture.OnImageSavedCallback {
                        override fun onImageSaved(outputFileResults: ImageCapture.OutputFileResults) {
                            cont.resume(Unit)
                        }

                        override fun onError(exception: ImageCaptureException) {
                            cont.resumeWithException(exception)
                        }
                    },
                )
            }
            val bytes = tmpFile.readBytes()
            "image/jpeg" to bytes
        } finally {
            executor.shutdown()
            withContext(Dispatchers.Main) {
                runCatching { provider.unbindAll() }
            }
            runCatching { tmpFile.delete() }
        }
    }
}
