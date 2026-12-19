package dev.aura.mobile.android

import android.Manifest
import android.content.pm.PackageManager
import android.os.SystemClock
import android.util.Size
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.camera.core.CameraSelector
import androidx.camera.core.ImageAnalysis
import androidx.camera.core.ImageProxy
import androidx.camera.core.Preview
import androidx.camera.core.resolutionselector.ResolutionSelector
import androidx.camera.core.resolutionselector.ResolutionStrategy
import androidx.camera.lifecycle.ProcessCameraProvider
import androidx.camera.view.PreviewView
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.viewinterop.AndroidView
import androidx.core.content.ContextCompat
import androidx.lifecycle.compose.LocalLifecycleOwner
import com.google.zxing.BarcodeFormat
import com.google.zxing.BinaryBitmap
import com.google.zxing.DecodeHintType
import com.google.zxing.MultiFormatReader
import com.google.zxing.PlanarYUVLuminanceSource
import com.google.zxing.common.GlobalHistogramBinarizer
import com.google.zxing.common.HybridBinarizer
import dev.aura.mobile.ui.theme.LocalAuraColors
import java.nio.ByteBuffer
import java.util.concurrent.Executors
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicLong

@Composable
fun AndroidQrScannerView(
    onScanned: (String) -> Unit,
    onNonAuraQr: (String) -> Unit = {},
) {
    val context = LocalContext.current
    val lifecycleOwner = LocalLifecycleOwner.current
    val colors = LocalAuraColors.current
    var hasPermission by remember {
        mutableStateOf(
            ContextCompat.checkSelfPermission(context, Manifest.permission.CAMERA) == PackageManager.PERMISSION_GRANTED,
        )
    }

    val launcher = rememberLauncherForActivityResult(ActivityResultContracts.RequestPermission()) { granted ->
        hasPermission = granted
    }

    LaunchedEffect(Unit) {
        if (!hasPermission) {
            launcher.launch(Manifest.permission.CAMERA)
        }
    }

    if (!hasPermission) {
        Box(modifier = Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
            Text("Camera permission required to scan QR code", color = colors.ink2)
        }
        return
    }

    val executor = remember { Executors.newSingleThreadExecutor() }
    val delivered = remember { AtomicBoolean(false) }
    val disposed = remember { AtomicBoolean(false) }
    val lastNonAuraToastAtMs = remember { AtomicLong(0L) }
    var boundProvider by remember { mutableStateOf<ProcessCameraProvider?>(null) }

    DisposableEffect(Unit) {
        onDispose {
            disposed.set(true)
            runCatching { boundProvider?.unbindAll() }
            boundProvider = null
            executor.shutdownNow()
        }
    }

    AndroidView(
        modifier = Modifier.fillMaxSize(),
        factory = { ctx ->
            val previewView = PreviewView(ctx)
            val future = ProcessCameraProvider.getInstance(ctx)
            future.addListener(
                {
                    if (disposed.get() || executor.isShutdown) return@addListener
                    val provider = runCatching { future.get() }.getOrNull() ?: return@addListener
                    if (disposed.get() || executor.isShutdown) {
                        runCatching { provider.unbindAll() }
                        return@addListener
                    }
                    boundProvider = provider
                    val preview = Preview.Builder().build().also {
                        it.surfaceProvider = previewView.surfaceProvider
                    }
                    val reader = MultiFormatReader().apply {
                        setHints(
                            mapOf(
                                DecodeHintType.POSSIBLE_FORMATS to listOf(BarcodeFormat.QR_CODE),
                                DecodeHintType.TRY_HARDER to true,
                                DecodeHintType.ALSO_INVERTED to true,
                            ),
                        )
                    }
                    val resolutionSelector = ResolutionSelector.Builder()
                        .setResolutionStrategy(
                            ResolutionStrategy(
                                Size(1280, 720),
                                ResolutionStrategy.FALLBACK_RULE_CLOSEST_HIGHER_THEN_LOWER,
                            ),
                        )
                        .build()
                    val analysis = ImageAnalysis.Builder()
                        .setResolutionSelector(resolutionSelector)
                        .setBackpressureStrategy(ImageAnalysis.STRATEGY_KEEP_ONLY_LATEST)
                        .build()
                    analysis.setAnalyzer(executor) { imageProxy ->
                        try {
                            if (disposed.get()) return@setAnalyzer
                            val decoded = decodeQr(imageProxy, reader) ?: return@setAnalyzer
                            if (decoded.startsWith("aura://pair?")) {
                                if (delivered.compareAndSet(false, true)) {
                                    ContextCompat.getMainExecutor(ctx).execute { onScanned(decoded) }
                                }
                            } else {
                                val now = SystemClock.elapsedRealtime()
                                val prev = lastNonAuraToastAtMs.get()
                                if (now - prev >= 2_500L && lastNonAuraToastAtMs.compareAndSet(prev, now)) {
                                    ContextCompat.getMainExecutor(ctx).execute { onNonAuraQr(decoded) }
                                }
                            }
                        } finally {
                            imageProxy.close()
                        }
                    }
                    runCatching {
                        provider.unbindAll()
                        provider.bindToLifecycle(lifecycleOwner, CameraSelector.DEFAULT_BACK_CAMERA, preview, analysis)
                    }
                },
                ContextCompat.getMainExecutor(ctx),
            )
            previewView
        },
    )
}

private fun decodeQr(imageProxy: ImageProxy, reader: MultiFormatReader): String? {
    val plane = imageProxy.planes.firstOrNull() ?: return null
    val width = imageProxy.width
    val height = imageProxy.height
    if (width <= 0 || height <= 0) return null

    val compactY = extractCompactLuminance(
        buffer = plane.buffer,
        width = width,
        height = height,
        rowStride = plane.rowStride,
        pixelStride = plane.pixelStride,
    )
    val source = PlanarYUVLuminanceSource(
        compactY,
        width,
        height,
        0,
        0,
        width,
        height,
        false,
    )
    return decodeWithFallbacks(source, reader)
}

internal fun extractCompactLuminance(
    buffer: ByteBuffer,
    width: Int,
    height: Int,
    rowStride: Int,
    pixelStride: Int,
): ByteArray {
    val out = ByteArray(width * height)
    val dup = buffer.duplicate()
    val basePos = dup.position()
    val limit = dup.limit()
    val effectiveRowStride = rowStride.coerceAtLeast(width)
    val effectivePixelStride = pixelStride.coerceAtLeast(1)

    if (effectivePixelStride == 1 && effectiveRowStride == width && limit - basePos >= out.size) {
        dup.get(out, 0, out.size)
        return out
    }

    for (row in 0 until height) {
        val rowStart = basePos + row * effectiveRowStride
        if (rowStart >= limit) break
        val dstOffset = row * width
        if (effectivePixelStride == 1) {
            val copyLen = minOf(width, limit - rowStart)
            dup.position(rowStart)
            dup.get(out, dstOffset, copyLen)
        } else {
            for (col in 0 until width) {
                val srcIndex = rowStart + col * effectivePixelStride
                if (srcIndex >= limit) break
                out[dstOffset + col] = dup.get(srcIndex)
            }
        }
    }
    return out
}

private fun decodeWithFallbacks(source: PlanarYUVLuminanceSource, reader: MultiFormatReader): String? {
    val candidates = listOf(
        { BinaryBitmap(HybridBinarizer(source)) },
        { BinaryBitmap(GlobalHistogramBinarizer(source)) },
        { BinaryBitmap(HybridBinarizer(source.invert())) },
    )
    for (bitmapFactory in candidates) {
        val result = runCatching {
            reader.decodeWithState(bitmapFactory()).text
        }.getOrNull()
        reader.reset()
        if (result != null) return result
    }
    return null
}
