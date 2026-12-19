package dev.aura.mobile.ui.components

import android.graphics.BitmapFactory
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.produceState
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.layout.ContentScale
import dev.aura.mobile.ui.theme.LocalAuraColors
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext

private data class DecodedBitmapEntry(
    val bitmap: ImageBitmap,
    val allocationBytes: Int,
)

private object AndroidImageBitmapCache {
    private val lock = Any()
    private val lru = BoundedByteLruCache<String, DecodedBitmapEntry>(
        maxBytes = DEFAULT_IMAGE_CACHE_MAX_BYTES,
        sizeOf = { it.allocationBytes },
    )

    fun get(key: String): ImageBitmap? = synchronized(lock) {
        lru.get(key)?.bitmap
    }

    fun put(key: String, bitmap: ImageBitmap, allocationBytes: Int) {
        synchronized(lock) {
            lru.put(key, DecodedBitmapEntry(bitmap = bitmap, allocationBytes = allocationBytes))
        }
    }
}

@Composable
actual fun PlatformImagePreview(
    bytes: ByteArray,
    contentDescription: String,
    modifier: Modifier,
    contentScale: ContentScale,
    maxWidthPx: Int,
    maxHeightPx: Int,
    cacheKey: String?,
) {
    val c = LocalAuraColors.current
    val effectiveKey = buildString {
        append(cacheKey ?: bytes.contentHashCode().toString())
        append(':')
        append(maxWidthPx)
        append('x')
        append(maxHeightPx)
    }

    val bitmap by produceState<ImageBitmap?>(
        initialValue = AndroidImageBitmapCache.get(effectiveKey),
        key1 = effectiveKey,
        key2 = bytes.size,
    ) {
        val hit = AndroidImageBitmapCache.get(effectiveKey)
        if (hit != null) {
            value = hit
            return@produceState
        }
        value = withContext(Dispatchers.Default) {
            decodeSampledBitmap(bytes, maxWidthPx, maxHeightPx)?.also { (decoded, allocBytes) ->
                AndroidImageBitmapCache.put(effectiveKey, decoded, allocBytes)
            }?.first
        }
    }

    val resolved = bitmap
    if (resolved != null) {
        Image(
            bitmap = resolved,
            contentDescription = contentDescription,
            contentScale = contentScale,
            modifier = modifier,
        )
    } else {
        Box(modifier = modifier.background(c.surface2))
    }
}

private fun decodeSampledBitmap(
    bytes: ByteArray,
    reqWidth: Int,
    reqHeight: Int,
): Pair<ImageBitmap, Int>? {
    if (bytes.isEmpty()) return null
    val bounds = BitmapFactory.Options().apply {
        inJustDecodeBounds = true
    }
    runCatching {
        BitmapFactory.decodeByteArray(bytes, 0, bytes.size, bounds)
    }.getOrNull()
    val sampleSize = calculateInSampleSize(
        srcWidth = bounds.outWidth,
        srcHeight = bounds.outHeight,
        reqWidth = reqWidth,
        reqHeight = reqHeight,
    )
    val decodeOpts = BitmapFactory.Options().apply {
        inSampleSize = sampleSize
    }
    val androidBitmap = runCatching {
        BitmapFactory.decodeByteArray(bytes, 0, bytes.size, decodeOpts)
    }.getOrNull() ?: return null
    val allocBytes = androidBitmap.allocationByteCount.coerceAtLeast(1)
    return androidBitmap.asImageBitmap() to allocBytes
}
