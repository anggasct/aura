package dev.aura.mobile.android

import android.Manifest
import android.content.Intent
import android.content.pm.PackageManager
import android.net.Uri
import android.os.SystemClock
import android.provider.Settings
import android.util.Size
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.camera.core.Camera
import androidx.camera.core.CameraSelector
import androidx.camera.core.ImageAnalysis
import androidx.camera.core.ImageProxy
import androidx.camera.core.Preview
import androidx.camera.core.resolutionselector.ResolutionSelector
import androidx.camera.core.resolutionselector.ResolutionStrategy
import androidx.camera.lifecycle.ProcessCameraProvider
import androidx.camera.view.PreviewView
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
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
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import androidx.compose.ui.viewinterop.AndroidView
import androidx.core.content.ContextCompat
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.LifecycleEventObserver
import androidx.lifecycle.compose.LocalLifecycleOwner
import com.google.zxing.BarcodeFormat
import com.google.zxing.BinaryBitmap
import com.google.zxing.DecodeHintType
import com.google.zxing.MultiFormatReader
import com.google.zxing.PlanarYUVLuminanceSource
import com.google.zxing.common.GlobalHistogramBinarizer
import com.google.zxing.common.HybridBinarizer
import dev.aura.mobile.crypto.isSupportedAuraQrUri
import dev.aura.mobile.ui.components.AuraButton
import dev.aura.mobile.ui.components.AuraButtonSize
import dev.aura.mobile.ui.components.AuraButtonStyle
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.theme.AuraSpacing
import dev.aura.mobile.ui.theme.LocalAuraColors
import java.nio.ByteBuffer
import java.util.concurrent.Executors
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicLong

@Composable
fun AndroidQrScannerView(
    onScanned: (String) -> Unit,
    onNonAuraQr: (String) -> Unit = {},
    onPermissionDenied: (() -> Unit)? = null,
    onPermissionGranted: (() -> Unit)? = null,
    onClose: () -> Unit = {},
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
        if (granted) {
            onPermissionGranted?.invoke()
        } else {
            onPermissionDenied?.invoke()
        }
    }

    DisposableEffect(lifecycleOwner, context) {
        val observer = LifecycleEventObserver { _, event ->
            if (event == Lifecycle.Event.ON_RESUME) {
                val grantedNow = ContextCompat.checkSelfPermission(
                    context,
                    Manifest.permission.CAMERA,
                ) == PackageManager.PERMISSION_GRANTED
                if (grantedNow != hasPermission) {
                    hasPermission = grantedNow
                    if (grantedNow) {
                        onPermissionGranted?.invoke()
                    }
                }
            }
        }
        lifecycleOwner.lifecycle.addObserver(observer)
        onDispose {
            lifecycleOwner.lifecycle.removeObserver(observer)
        }
    }

    LaunchedEffect(Unit) {
        if (!hasPermission) {
            launcher.launch(Manifest.permission.CAMERA)
        }
    }

    if (!hasPermission) {
        Box(
            modifier = Modifier
                .fillMaxSize()
                .verticalScroll(rememberScrollState())
                .padding(AuraSpacing.Xl),
            contentAlignment = Alignment.Center,
        ) {
            Column(
                modifier = Modifier.fillMaxWidth(),
                horizontalAlignment = Alignment.Start,
                verticalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
            ) {
                Text(
                    text = "Aura needs the camera to scan",
                    style = MaterialTheme.typography.titleMedium,
                    color = colors.ink,
                )
                Text(
                    text = "Allow camera access in your phone\u2019s settings, or paste a link instead.",
                    style = MaterialTheme.typography.bodyMedium,
                    color = colors.ink2,
                )
                AuraButton(
                    label = "Open settings",
                    style = AuraButtonStyle.Solid,
                    size = AuraButtonSize.Card,
                    fullWidth = true,
                    onClick = {
                        val intent = Intent(
                            Settings.ACTION_APPLICATION_DETAILS_SETTINGS,
                            Uri.fromParts("package", context.packageName, null),
                        )
                        runCatching { context.startActivity(intent) }
                    },
                )
                if (onPermissionDenied == null) {
                    AuraButton(
                        label = "Paste a link instead",
                        style = AuraButtonStyle.Line,
                        size = AuraButtonSize.Card,
                        fullWidth = true,
                        onClick = onClose,
                    )
                }
            }
        }
        return
    }

    val executor = remember { Executors.newSingleThreadExecutor() }
    val delivered = remember { AtomicBoolean(false) }
    val disposed = remember { AtomicBoolean(false) }
    val lastNonAuraToastAtMs = remember { AtomicLong(0L) }
    var boundProvider by remember { mutableStateOf<ProcessCameraProvider?>(null) }
    var boundCamera by remember { mutableStateOf<Camera?>(null) }
    var torchEnabled by remember { mutableStateOf(false) }

    DisposableEffect(Unit) {
        onDispose {
            disposed.set(true)
            runCatching { boundCamera?.cameraControl?.enableTorch(false) }
            boundCamera = null
            runCatching { boundProvider?.unbindAll() }
            boundProvider = null
            executor.shutdownNow()
        }
    }

    Box(modifier = Modifier.fillMaxSize()) {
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
                                if (isSupportedAuraQrUri(decoded)) {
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
                            boundCamera = provider.bindToLifecycle(
                                lifecycleOwner,
                                CameraSelector.DEFAULT_BACK_CAMERA,
                                preview,
                                analysis,
                            )
                        }
                    },
                    ContextCompat.getMainExecutor(ctx),
                )
                previewView
            },
        )

        Canvas(modifier = Modifier.fillMaxSize()) {
            val frameSize = (minOf(size.width, size.height) * 0.62f).coerceAtLeast(120f)
            val left = (size.width - frameSize) / 2f
            val top = (size.height - frameSize) / 2f
            val right = left + frameSize
            val bottom = top + frameSize
            val corner = frameSize * 0.18f
            val stroke = 3.dp.toPx()
            val reticleColor = Color.White.copy(alpha = 0.9f)

            drawLine(reticleColor, Offset(left, top), Offset(left + corner, top), stroke, StrokeCap.Round)
            drawLine(reticleColor, Offset(left, top), Offset(left, top + corner), stroke, StrokeCap.Round)
            drawLine(reticleColor, Offset(right, top), Offset(right - corner, top), stroke, StrokeCap.Round)
            drawLine(reticleColor, Offset(right, top), Offset(right, top + corner), stroke, StrokeCap.Round)
            drawLine(reticleColor, Offset(left, bottom), Offset(left + corner, bottom), stroke, StrokeCap.Round)
            drawLine(reticleColor, Offset(left, bottom), Offset(left, bottom - corner), stroke, StrokeCap.Round)
            drawLine(reticleColor, Offset(right, bottom), Offset(right - corner, bottom), stroke, StrokeCap.Round)
            drawLine(reticleColor, Offset(right, bottom), Offset(right, bottom - corner), stroke, StrokeCap.Round)
        }

        Row(
            modifier = Modifier
                .fillMaxWidth()
                .align(Alignment.TopCenter)
                .padding(10.dp),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            IconButton(
                onClick = onClose,
                modifier = Modifier
                    .size(48.dp)
                    .clip(CircleShape)
                    .background(Color.Black.copy(alpha = 0.48f)),
            ) {
                Icon(
                    imageVector = AuraIcons.Close,
                    contentDescription = "Close scanner",
                    tint = Color.White,
                    modifier = Modifier.size(18.dp),
                )
            }
            IconButton(
                onClick = {
                    val next = !torchEnabled
                    torchEnabled = next
                    runCatching { boundCamera?.cameraControl?.enableTorch(next) }
                },
                modifier = Modifier
                    .size(48.dp)
                    .clip(CircleShape)
                    .background(if (torchEnabled) Color.White else Color.Black.copy(alpha = 0.48f)),
            ) {
                Icon(
                    imageVector = AuraIcons.Flash,
                    contentDescription = if (torchEnabled) "Turn off flashlight" else "Turn on flashlight",
                    tint = if (torchEnabled) Color.Black else Color.White,
                    modifier = Modifier.size(18.dp),
                )
            }
        }
    }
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
