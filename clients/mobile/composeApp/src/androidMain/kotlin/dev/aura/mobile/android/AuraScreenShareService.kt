package dev.aura.mobile.android

import android.app.Activity
import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.Context
import android.content.Intent
import android.content.pm.ServiceInfo
import android.graphics.Bitmap
import android.graphics.PixelFormat
import android.hardware.display.DisplayManager
import android.hardware.display.VirtualDisplay
import android.media.ImageReader
import android.media.projection.MediaProjection
import android.media.projection.MediaProjectionManager
import android.os.Build
import android.os.Handler
import android.os.HandlerThread
import android.os.IBinder
import androidx.core.app.NotificationCompat
import dev.aura.mobile.R
import dev.aura.mobile.protocol.BinaryVideoFrame
import dev.aura.mobile.protocol.computeBoundedVideoDimensions

class AuraScreenShareService : Service() {
    companion object {
        const val ACTION_START = "dev.aura.mobile.action.START_SCREEN_SHARE"
        const val ACTION_STOP = "dev.aura.mobile.action.STOP_SCREEN_SHARE"
        const val EXTRA_RESULT_CODE = "result_code"
        const val EXTRA_RESULT_DATA = "result_data"
        private const val CHANNEL_ID = "aura_screen_share"
        private const val NOTIFICATION_ID = 4108

        @Volatile
        var onFrameCallback: ((ByteArray, Int, Int, Byte) -> Unit)? = null

        @Volatile
        var onStoppedCallback: (() -> Unit)? = null
    }

    private val captureLock = Any()
    private var projection: MediaProjection? = null
    private var virtualDisplay: VirtualDisplay? = null
    private var imageReader: ImageReader? = null
    private var captureThread: HandlerThread? = null
    private var lastFrameMs: Long = 0L

    override fun onBind(intent: Intent?): IBinder? = null

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        when (intent?.action) {
            ACTION_STOP -> {
                stopCapture()
                onStoppedCallback?.invoke()
                stopSelf()
                return START_NOT_STICKY
            }
            ACTION_START -> {
                val resultCode = intent.getIntExtra(EXTRA_RESULT_CODE, Activity.RESULT_CANCELED)
                val resultData = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
                    intent.getParcelableExtra(EXTRA_RESULT_DATA, Intent::class.java)
                } else {
                    @Suppress("DEPRECATION")
                    intent.getParcelableExtra(EXTRA_RESULT_DATA)
                }
                if (resultCode != Activity.RESULT_OK || resultData == null) {
                    stopSelf()
                    return START_NOT_STICKY
                }
                startForegroundNotice()
                startCapture(resultCode, resultData)
            }
        }
        return START_NOT_STICKY
    }

    override fun onDestroy() {
        stopCapture()
        super.onDestroy()
    }

    private fun startForegroundNotice() {
        val manager = getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
            val channel = NotificationChannel(
                CHANNEL_ID,
                "Aura Screen Share",
                NotificationManager.IMPORTANCE_LOW,
            )
            manager.createNotificationChannel(channel)
        }
        val stopIntent = Intent(this, AuraScreenShareService::class.java).apply { action = ACTION_STOP }
        val stopPending = PendingIntent.getService(
            this,
            0,
            stopIntent,
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
        )
        val notification: Notification = NotificationCompat.Builder(this, CHANNEL_ID)
            .setSmallIcon(R.drawable.ic_aura_notification)
            .setContentTitle("Aura live screen share")
            .setContentText("Streaming screen frames to active Talk session")
            .setOngoing(true)
            .addAction(0, "Stop", stopPending)
            .build()
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
            startForeground(NOTIFICATION_ID, notification, ServiceInfo.FOREGROUND_SERVICE_TYPE_MEDIA_PROJECTION)
        } else {
            startForeground(NOTIFICATION_ID, notification)
        }
    }

    private fun startCapture(resultCode: Int, resultData: Intent) {
        stopCapture()
        val mgr = getSystemService(Context.MEDIA_PROJECTION_SERVICE) as MediaProjectionManager
        val mp = mgr.getMediaProjection(resultCode, resultData) ?: run {
            stopSelf()
            return
        }
        val metrics = resources.displayMetrics
        val (w, h) = computeBoundedVideoDimensions(metrics.widthPixels.coerceAtLeast(1), metrics.heightPixels.coerceAtLeast(1))
        val thread = HandlerThread("aura-screen-share").apply { start() }
        val handler = Handler(thread.looper)
        val reader = ImageReader.newInstance(w, h, PixelFormat.RGBA_8888, 2)

        mp.registerCallback(
            object : MediaProjection.Callback() {
                override fun onStop() {
                    stopCapture()
                    onStoppedCallback?.invoke()
                    stopSelf()
                }
            },
            handler,
        )

        reader.setOnImageAvailableListener({ r ->
            val image = r.acquireLatestImage() ?: return@setOnImageAvailableListener
            try {
                val now = System.currentTimeMillis()
                if (now - lastFrameMs < 950L) return@setOnImageAvailableListener
                lastFrameMs = now
                val plane = image.planes[0]
                val buffer = plane.buffer
                val pixelStride = plane.pixelStride
                if (pixelStride <= 0) return@setOnImageAvailableListener
                val rowStride = plane.rowStride
                val rowPadding = (rowStride - pixelStride * w).coerceAtLeast(0)
                val paddedWidth = (w + rowPadding / pixelStride).coerceAtLeast(w)
                val padded = Bitmap.createBitmap(paddedWidth, h, Bitmap.Config.ARGB_8888)
                padded.copyPixelsFromBuffer(buffer)
                val cropped = Bitmap.createBitmap(padded, 0, 0, w, h)
                padded.recycle()
                try {
                    encodeBitmapToBoundedJpeg(cropped)?.let { (bytes, bw, bh) ->
                        onFrameCallback?.invoke(bytes, bw, bh, BinaryVideoFrame.FLAG_SCREEN_SHARE)
                    }
                } finally {
                    cropped.recycle()
                }
            } finally {
                image.close()
            }
        }, handler)

        val display = mp.createVirtualDisplay(
            "AuraScreenShare",
            w,
            h,
            metrics.densityDpi,
            DisplayManager.VIRTUAL_DISPLAY_FLAG_AUTO_MIRROR,
            reader.surface,
            null,
            handler,
        )
        synchronized(captureLock) {
            projection = mp
            imageReader = reader
            virtualDisplay = display
            captureThread = thread
        }
    }

    private fun stopCapture() {
        val prevDisplay: VirtualDisplay?
        val prevReader: ImageReader?
        val prevProjection: MediaProjection?
        val prevThread: HandlerThread?
        synchronized(captureLock) {
            prevDisplay = virtualDisplay
            prevReader = imageReader
            prevProjection = projection
            prevThread = captureThread
            virtualDisplay = null
            imageReader = null
            projection = null
            captureThread = null
        }
        runCatching { prevDisplay?.release() }
        runCatching { prevReader?.close() }
        runCatching { prevProjection?.stop() }
        runCatching { prevThread?.quitSafely() }
    }
}
