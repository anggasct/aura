package dev.aura.mobile.protocol

data class BinaryAudioFrame(
    val tag: Byte,
    val flags: Byte,
    val seq: UInt,
    val codecId: UShort,
    val payload: ByteArray,
) {
    companion object {
        const val TAG_IN: Byte = 0x10
        const val TAG_OUT: Byte = 0x11

        const val FLAG_GAP: Byte = 0x01
        const val FLAG_END_OF_UTTERANCE: Byte = 0x02

        const val CODEC_PCM16_16K_MONO: UShort = 1u
        const val CODEC_OPUS_48K_MONO: UShort = 2u

        const val HEADER_BYTES: Int = 8
        const val MAX_PAYLOAD_BYTES: Int = 64 * 1024

        fun encode(frame: BinaryAudioFrame): ByteArray {
            require(frame.payload.size <= MAX_PAYLOAD_BYTES) {
                "audio payload exceeds $MAX_PAYLOAD_BYTES bytes"
            }
            val out = ByteArray(HEADER_BYTES + frame.payload.size)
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
            frame.payload.copyInto(out, destinationOffset = HEADER_BYTES)
            return out
        }

        fun decode(raw: ByteArray): BinaryAudioFrame {
            require(raw.size >= HEADER_BYTES) { "binary audio frame shorter than $HEADER_BYTES bytes" }
            require(raw.size - HEADER_BYTES <= MAX_PAYLOAD_BYTES) {
                "binary audio payload exceeds $MAX_PAYLOAD_BYTES bytes"
            }
            val tag = raw[0]
            require(tag == TAG_IN || tag == TAG_OUT) { "unknown audio frame tag: $tag" }
            val flags = raw[1]
            val seq = (
                ((raw[2].toInt() and 0xFF) shl 24) or
                    ((raw[3].toInt() and 0xFF) shl 16) or
                    ((raw[4].toInt() and 0xFF) shl 8) or
                    (raw[5].toInt() and 0xFF)
                ).toUInt()
            val codecId = (((raw[6].toInt() and 0xFF) shl 8) or (raw[7].toInt() and 0xFF)).toUShort()
            val payload = raw.copyOfRange(HEADER_BYTES, raw.size)
            return BinaryAudioFrame(
                tag = tag,
                flags = flags,
                seq = seq,
                codecId = codecId,
                payload = payload,
            )
        }
    }

    override fun equals(other: Any?): Boolean {
        if (this === other) return true
        if (other !is BinaryAudioFrame) return false
        return tag == other.tag &&
            flags == other.flags &&
            seq == other.seq &&
            codecId == other.codecId &&
            payload.contentEquals(other.payload)
    }

    override fun hashCode(): Int {
        var result = tag.toInt()
        result = 31 * result + flags.toInt()
        result = 31 * result + seq.hashCode()
        result = 31 * result + codecId.hashCode()
        result = 31 * result + payload.contentHashCode()
        return result
    }
}
