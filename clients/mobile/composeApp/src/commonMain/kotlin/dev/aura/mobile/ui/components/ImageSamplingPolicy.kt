package dev.aura.mobile.ui.components

const val DEFAULT_IMAGE_CACHE_MAX_BYTES: Int = 32 * 1024 * 1024

fun calculateInSampleSize(
    srcWidth: Int,
    srcHeight: Int,
    reqWidth: Int,
    reqHeight: Int,
): Int {
    if (srcWidth <= 0 || srcHeight <= 0 || reqWidth <= 0 || reqHeight <= 0) {
        return 1
    }
    var inSampleSize = 1
    while ((srcWidth / inSampleSize) > reqWidth || (srcHeight / inSampleSize) > reqHeight) {
        inSampleSize *= 2
    }
    return inSampleSize.coerceAtLeast(1)
}

class BoundedByteLruCache<K, V>(
    val maxBytes: Int = DEFAULT_IMAGE_CACHE_MAX_BYTES,
    private val sizeOf: (V) -> Int,
) {
    private data class Entry<V>(
        val value: V,
        val bytes: Int,
    )

    private val entries = LinkedHashMap<K, Entry<V>>()
    private var totalBytes: Int = 0

    fun currentBytes(): Int = totalBytes

    fun size(): Int = entries.size

    fun contains(key: K): Boolean = entries.containsKey(key)

    fun get(key: K): V? {
        val existing = entries.remove(key) ?: return null
        entries[key] = existing
        return existing.value
    }

    fun put(key: K, value: V): Boolean {
        val byteSize = sizeOf(value).coerceAtLeast(1)
        val previous = entries.remove(key)
        if (previous != null) {
            totalBytes -= previous.bytes
        }
        if (byteSize > maxBytes) {
            return false
        }
        while (totalBytes + byteSize > maxBytes && entries.isNotEmpty()) {
            val oldestKey = entries.keys.firstOrNull() ?: break
            val removed = entries.remove(oldestKey)
            if (removed != null) {
                totalBytes -= removed.bytes
            }
        }
        if (totalBytes + byteSize > maxBytes) {
            return false
        }
        entries[key] = Entry(value = value, bytes = byteSize)
        totalBytes += byteSize
        return true
    }

    fun remove(key: K): V? {
        val removed = entries.remove(key) ?: return null
        totalBytes -= removed.bytes
        return removed.value
    }

    fun clear() {
        entries.clear()
        totalBytes = 0
    }

    fun snapshotMap(): Map<K, V> {
        val out = LinkedHashMap<K, V>(entries.size)
        for ((k, entry) in entries) {
            out[k] = entry.value
        }
        return out
    }
}
