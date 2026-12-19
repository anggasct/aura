package dev.aura.mobile.protocol

import kotlin.math.roundToInt

data class BinaryVideoFrame(
    val tag: Byte = TAG_IN,
    val flags: Byte = 0,
    val seq: UInt,
    val codecId: UShort = CODEC_JPEG,
    val width: UShort,
    val height: UShort,
    val payload: ByteArray,
) {
    companion object {
        const val TAG_IN: Byte = 0x12

        const val FLAG_SNAPSHOT: Byte = 0x01
        const val FLAG_SCREEN_SHARE: Byte = 0x02
        const val VALID_FLAGS_MASK: Int = 0x03

        const val CODEC_JPEG: UShort = 1u

        const val HEADER_BYTES: Int = 12
        const val MAX_PAYLOAD_BYTES: Int = 128 * 1024
        const val MAX_FRAME_BYTES: Int = 256 * 1024
        const val MAX_DIMENSION: Int = 1024

        fun encode(frame: BinaryVideoFrame): ByteArray {
            require(frame.tag == TAG_IN) { "unsupported video frame tag: ${frame.tag}" }
            require((frame.flags.toInt() and VALID_FLAGS_MASK.inv()) == 0) {
                "reserved video frame flag bits must be zero"
            }
            require(frame.codecId == CODEC_JPEG) { "unsupported video codec id: ${frame.codecId}" }
            val w = frame.width.toInt()
            val h = frame.height.toInt()
            require(w in 1..MAX_DIMENSION && h in 1..MAX_DIMENSION) {
                "video dimensions must be within 1..$MAX_DIMENSION (got ${w}x$h)"
            }
            require(frame.payload.isNotEmpty() && frame.payload.size <= MAX_PAYLOAD_BYTES) {
                "video payload must be 1..$MAX_PAYLOAD_BYTES bytes (got ${frame.payload.size})"
            }
            val totalSize = HEADER_BYTES + frame.payload.size
            require(totalSize <= MAX_FRAME_BYTES) {
                "video frame exceeds $MAX_FRAME_BYTES bytes"
            }

            val out = ByteArray(totalSize)
            out[0] = frame.tag
            out[1] = frame.flags
            val s = frame.seq.toInt()
            out[2] = ((s ushr 24) and 0xFF).toByte()
            out[3] = ((s ushr 16) and 0xFF).toByte()
            out[4] = ((s ushr 8) and 0xFF).toByte()
            out[5] = (s and 0xFF).toByte()
            val c = frame.codecId.toInt()
            out[6] = ((c ushr 8) and 0xFF).toByte()
            out[7] = (c and 0xFF).toByte()
            out[8] = ((w ushr 8) and 0xFF).toByte()
            out[9] = (w and 0xFF).toByte()
            out[10] = ((h ushr 8) and 0xFF).toByte()
            out[11] = (h and 0xFF).toByte()
            frame.payload.copyInto(out, destinationOffset = HEADER_BYTES)
            return out
        }

        fun decode(raw: ByteArray): BinaryVideoFrame {
            require(raw.size >= HEADER_BYTES) { "binary video frame shorter than $HEADER_BYTES bytes" }
            require(raw.size <= MAX_FRAME_BYTES) { "binary video frame exceeds $MAX_FRAME_BYTES bytes" }
            val payloadSize = raw.size - HEADER_BYTES
            require(payloadSize in 1..MAX_PAYLOAD_BYTES) {
                "binary video payload must be 1..$MAX_PAYLOAD_BYTES bytes"
            }
            val tag = raw[0]
            require(tag == TAG_IN) { "unknown video frame tag: $tag" }
            val flags = raw[1]
            require((flags.toInt() and VALID_FLAGS_MASK.inv()) == 0) {
                "reserved video frame flag bits must be zero"
            }
            val seq = (
                ((raw[2].toInt() and 0xFF) shl 24) or
                    ((raw[3].toInt() and 0xFF) shl 16) or
                    ((raw[4].toInt() and 0xFF) shl 8) or
                    (raw[5].toInt() and 0xFF)
                ).toUInt()
            val codecId = (((raw[6].toInt() and 0xFF) shl 8) or (raw[7].toInt() and 0xFF)).toUShort()
            require(codecId == CODEC_JPEG) { "unsupported video codec id: $codecId" }
            val width = (((raw[8].toInt() and 0xFF) shl 8) or (raw[9].toInt() and 0xFF)).toUShort()
            val height = (((raw[10].toInt() and 0xFF) shl 8) or (raw[11].toInt() and 0xFF)).toUShort()
            require(width.toInt() in 1..MAX_DIMENSION && height.toInt() in 1..MAX_DIMENSION) {
                "video dimensions must be within 1..$MAX_DIMENSION"
            }
            val payload = raw.copyOfRange(HEADER_BYTES, raw.size)
            return BinaryVideoFrame(
                tag = tag,
                flags = flags,
                seq = seq,
                codecId = codecId,
                width = width,
                height = height,
                payload = payload,
            )
        }
    }

    override fun equals(other: Any?): Boolean {
        if (this === other) return true
        if (other !is BinaryVideoFrame) return false
        return tag == other.tag &&
            flags == other.flags &&
            seq == other.seq &&
            codecId == other.codecId &&
            width == other.width &&
            height == other.height &&
            payload.contentEquals(other.payload)
    }

    override fun hashCode(): Int {
        var result = tag.toInt()
        result = 31 * result + flags.toInt()
        result = 31 * result + seq.hashCode()
        result = 31 * result + codecId.hashCode()
        result = 31 * result + width.hashCode()
        result = 31 * result + height.hashCode()
        result = 31 * result + payload.contentHashCode()
        return result
    }
}

fun computeBoundedVideoDimensions(
    width: Int,
    height: Int,
    maxDimension: Int = BinaryVideoFrame.MAX_DIMENSION,
): Pair<Int, Int> {
    require(width > 0 && height > 0) { "dimensions must be positive" }
    val bound = maxDimension.coerceIn(1, BinaryVideoFrame.MAX_DIMENSION)
    val longest = maxOf(width, height)
    if (longest <= bound) return width to height
    val scale = bound.toDouble() / longest.toDouble()
    val scaledW = (width * scale).roundToInt().coerceIn(1, bound)
    val scaledH = (height * scale).roundToInt().coerceIn(1, bound)
    return scaledW to scaledH
}

class VideoFrameRateLimiter(
    maxFps: Int = 1,
) {
    private val minIntervalMs: Long = (1_000L / maxFps.coerceIn(1, 2)).coerceAtLeast(500L)
    private var lastSentAtMs: Long = Long.MIN_VALUE

    fun tryAcquire(nowMs: Long, force: Boolean = false): Boolean {
        if (!force && lastSentAtMs != Long.MIN_VALUE && (nowMs - lastSentAtMs) < minIntervalMs) {
            return false
        }
        lastSentAtMs = nowMs
        return true
    }

    fun reset() {
        lastSentAtMs = Long.MIN_VALUE
    }
}
