package dev.aura.mobile.node

import android.app.Activity
import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.Service
import android.content.Intent
import android.content.pm.ServiceInfo
import android.graphics.Bitmap
import android.graphics.PixelFormat
import android.hardware.display.DisplayManager
import android.media.ImageReader
import android.media.projection.MediaProjection
import android.media.projection.MediaProjectionManager
import android.os.Build
import android.os.Handler
import android.os.HandlerThread
import android.os.IBinder
import androidx.core.app.NotificationCompat
import java.io.ByteArrayOutputStream
import java.util.concurrent.CompletableFuture
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicReference

class MediaProjectionCaptureService : Service() {
    companion object {
        private const val CHANNEL_ID = "aura_screen_capture"
        private const val NOTIFICATION_ID = 4107
        const val EXTRA_RESULT_CODE = "result_code"
        const val EXTRA_RESULT_DATA = "result_data"

        private val pendingResult = AtomicReference<CompletableFuture<ByteArray>?>(null)

        fun prepareCaptureFuture(): CompletableFuture<ByteArray> {
            val future = CompletableFuture<ByteArray>()
            pendingResult.getAndSet(future)?.cancel(true)
            return future
        }
    }

    override fun onBind(intent: Intent?): IBinder? = null

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        ensureNotificationChannel()
        val notification = buildNotification()
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
            startForeground(
                NOTIFICATION_ID,
                notification,
                ServiceInfo.FOREGROUND_SERVICE_TYPE_MEDIA_PROJECTION,
            )
        } else {
            startForeground(NOTIFICATION_ID, notification)
        }

        val resultCode = intent?.getIntExtra(EXTRA_RESULT_CODE, Activity.RESULT_CANCELED) ?: Activity.RESULT_CANCELED
        @Suppress("DEPRECATION")
        val data: Intent? = intent?.getParcelableExtra(EXTRA_RESULT_DATA)
        val future = pendingResult.get()
        if (resultCode != Activity.RESULT_OK || data == null) {
            future?.completeExceptionally(SecurityException("MediaProjection consent missing"))
            stopSelf()
            return START_NOT_STICKY
        }

        val thread = HandlerThread("aura-screen-capture").apply { start() }
        val handler = Handler(thread.looper)
        handler.post {
            val pm = getSystemService(MEDIA_PROJECTION_SERVICE) as MediaProjectionManager
            val projection = pm.getMediaProjection(resultCode, data)
            val callback = object : MediaProjection.Callback() {
                override fun onStop() {
                    if (future != null && !future.isDone) {
                        future.completeExceptionally(IllegalStateException("MediaProjection stopped"))
                    }
                }
            }
            projection?.registerCallback(callback, handler)
            val metrics = resources.displayMetrics
            val width = metrics.widthPixels.coerceAtLeast(1)
            val height = metrics.heightPixels.coerceAtLeast(1)
            val density = metrics.densityDpi
            val reader = ImageReader.newInstance(width, height, PixelFormat.RGBA_8888, 2)
            val virtualDisplay = projection?.createVirtualDisplay(
                "aura_snapshot",
                width,
                height,
                density,
                DisplayManager.VIRTUAL_DISPLAY_FLAG_AUTO_MIRROR,
                reader.surface,
                null,
                handler,
            )
            try {
                var captured: ByteArray? = null
                val deadline = System.currentTimeMillis() + TimeUnit.SECONDS.toMillis(5)
                while (System.currentTimeMillis() < deadline && captured == null) {
                    val img = reader.acquireLatestImage()
                    if (img != null) {
                        try {
                            val plane = img.planes[0]
                            val rowStride = plane.rowStride
                            val pixelStride = plane.pixelStride
                            val rowPadding = rowStride - pixelStride * width
                            val bmp = Bitmap.createBitmap(
                                width + rowPadding / pixelStride,
                                height,
                                Bitmap.Config.ARGB_8888,
                            )
                            bmp.copyPixelsFromBuffer(plane.buffer)
                            val cropped = Bitmap.createBitmap(bmp, 0, 0, width, height)
                            bmp.recycle()
                            val out = ByteArrayOutputStream()
                            cropped.compress(Bitmap.CompressFormat.JPEG, 85, out)
                            cropped.recycle()
                            captured = out.toByteArray()
                        } finally {
                            img.close()
                        }
                    } else {
                        Thread.sleep(60)
                    }
                }
                if (captured != null) {
                    future?.complete(captured)
                } else {
                    future?.completeExceptionally(IllegalStateException("timed out waiting for screen frame"))
                }
            } catch (e: Exception) {
                future?.completeExceptionally(e)
            } finally {
                runCatching { virtualDisplay?.release() }
                runCatching { reader.close() }
                runCatching { projection?.stop() }
                thread.quitSafely()
                stopSelf()
            }
        }
        return START_NOT_STICKY
    }

    private fun ensureNotificationChannel() {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
            val nm = getSystemService(NOTIFICATION_SERVICE) as NotificationManager
            val channel = NotificationChannel(
                CHANNEL_ID,
                "Aura Screen Snapshot",
                NotificationManager.IMPORTANCE_LOW,
            )
            nm.createNotificationChannel(channel)
        }
    }

    private fun buildNotification(): Notification =
        NotificationCompat.Builder(this, CHANNEL_ID)
            .setContentTitle("Aura is capturing Screen")
            .setContentText("Single-frame snapshot in progress")
            .setSmallIcon(android.R.drawable.ic_menu_camera)
            .setOngoing(true)
            .build()
}
