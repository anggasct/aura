package dev.aura.mobile.android

import android.graphics.Bitmap
import android.graphics.Matrix
import android.view.ViewGroup
import androidx.camera.core.CameraSelector
import androidx.camera.core.ImageAnalysis
import androidx.camera.core.ImageProxy
import androidx.camera.core.Preview
import androidx.camera.lifecycle.ProcessCameraProvider
import androidx.camera.view.PreviewView
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.viewinterop.AndroidView
import androidx.core.content.ContextCompat
import androidx.lifecycle.compose.LocalLifecycleOwner
import dev.aura.mobile.protocol.BinaryVideoFrame
import dev.aura.mobile.protocol.computeBoundedVideoDimensions
import java.io.ByteArrayOutputStream
import java.util.concurrent.Executors

@Composable
fun AndroidTalkCameraPreview(
    useFrontCamera: Boolean,
    onFrameEncoded: (jpegBytes: ByteArray, width: Int, height: Int, flags: Byte) -> Unit,
    modifier: Modifier = Modifier,
) {
    val context = LocalContext.current
    val lifecycleOwner = LocalLifecycleOwner.current
    val latestCallback by rememberUpdatedState(onFrameEncoded)
    val executor = remember { Executors.newSingleThreadExecutor() }
    val previewView = remember(context) {
        PreviewView(context).apply {
            layoutParams = ViewGroup.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT,
                ViewGroup.LayoutParams.MATCH_PARENT,
            )
            scaleType = PreviewView.ScaleType.FILL_CENTER
        }
    }

    DisposableEffect(Unit) {
        onDispose {
            executor.shutdown()
        }
    }

    DisposableEffect(lifecycleOwner, useFrontCamera) {
        val disposed = java.util.concurrent.atomic.AtomicBoolean(false)
        val providerFuture = ProcessCameraProvider.getInstance(context)
        val listener = Runnable {
            if (disposed.get() || executor.isShutdown) return@Runnable
            runCatching {
                val provider = providerFuture.get()
                if (disposed.get() || executor.isShutdown) return@runCatching
                val preview = Preview.Builder().build().also {
                    it.surfaceProvider = previewView.surfaceProvider
                }
                val analysis = ImageAnalysis.Builder()
                    .setBackpressureStrategy(ImageAnalysis.STRATEGY_KEEP_ONLY_LATEST)
                    .build()
                var lastAnalyzedMs = 0L
                analysis.setAnalyzer(executor) { imageProxy ->
                    try {
                        if (disposed.get()) return@setAnalyzer
                        val now = System.currentTimeMillis()
                        if (now - lastAnalyzedMs >= 950L) {
                            lastAnalyzedMs = now
                            encodeImageProxyToBoundedJpeg(imageProxy)?.let { (bytes, w, h) ->
                                latestCallback(bytes, w, h, 0)
                            }
                        }
                    } finally {
                        imageProxy.close()
                    }
                }
                val selector = if (useFrontCamera) {
                    CameraSelector.DEFAULT_FRONT_CAMERA
                } else {
                    CameraSelector.DEFAULT_BACK_CAMERA
                }
                provider.unbindAll()
                provider.bindToLifecycle(lifecycleOwner, selector, preview, analysis)
            }
        }
        providerFuture.addListener(listener, ContextCompat.getMainExecutor(context))

        onDispose {
            disposed.set(true)
            runCatching {
                if (providerFuture.isDone) {
                    providerFuture.get().unbindAll()
                }
            }
        }
    }

    AndroidView(
        factory = { previewView },
        modifier = modifier.fillMaxSize(),
    )
}

internal fun encodeBitmapToBoundedJpeg(bitmap: Bitmap): Triple<ByteArray, Int, Int>? {
    val (targetW, targetH) = computeBoundedVideoDimensions(bitmap.width, bitmap.height)
    val scaled = if (targetW != bitmap.width || targetH != bitmap.height) {
        Bitmap.createScaledBitmap(bitmap, targetW, targetH, true)
    } else {
        bitmap
    }
    try {
        var quality = 80
        while (quality >= 25) {
            val out = ByteArrayOutputStream()
            scaled.compress(Bitmap.CompressFormat.JPEG, quality, out)
            val bytes = out.toByteArray()
            if (bytes.isNotEmpty() && bytes.size <= BinaryVideoFrame.MAX_PAYLOAD_BYTES) {
                return Triple(bytes, scaled.width, scaled.height)
            }
            quality -= 15
        }
        return null
    } finally {
        if (scaled !== bitmap) {
            scaled.recycle()
        }
    }
}

private fun encodeImageProxyToBoundedJpeg(imageProxy: ImageProxy): Triple<ByteArray, Int, Int>? {
    val rawBitmap = runCatching { imageProxy.toBitmap() }.getOrNull() ?: return null
    val rotation = imageProxy.imageInfo.rotationDegrees
    val oriented = if (rotation != 0) {
        val m = Matrix().apply { postRotate(rotation.toFloat()) }
        Bitmap.createBitmap(rawBitmap, 0, 0, rawBitmap.width, rawBitmap.height, m, true).also {
            rawBitmap.recycle()
        }
    } else {
        rawBitmap
    }
    return try {
        encodeBitmapToBoundedJpeg(oriented)
    } finally {
        oriented.recycle()
    }
}
