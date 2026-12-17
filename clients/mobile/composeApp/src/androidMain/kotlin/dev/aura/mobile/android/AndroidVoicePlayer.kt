package dev.aura.mobile.android

import android.media.AudioAttributes
import android.media.AudioFormat
import android.media.AudioTrack
import dev.aura.mobile.protocol.BinaryAudioFrame
import java.util.concurrent.locks.ReentrantLock
import kotlin.concurrent.withLock

class AndroidVoicePlayer {
    companion object {
        private const val SAMPLE_RATE_HZ = 16_000
    }

    private val lock = ReentrantLock()
    private var track: AudioTrack? = null

    fun playFrame(frame: BinaryAudioFrame) {
        if (frame.tag != BinaryAudioFrame.TAG_OUT) return
        if (frame.codecId != BinaryAudioFrame.CODEC_PCM16_16K_MONO) return
        if (frame.payload.isEmpty()) return

        lock.withLock {
            val active = ensureTrackLocked() ?: return
            runCatching {
                if (active.playState != AudioTrack.PLAYSTATE_PLAYING) {
                    active.play()
                }
                active.write(frame.payload, 0, frame.payload.size, AudioTrack.WRITE_BLOCKING)
            }
        }
    }

    fun stopAndFlush() {
        lock.withLock {
            val active = track ?: return
            runCatching {
                if (active.playState == AudioTrack.PLAYSTATE_PLAYING) {
                    active.pause()
                }
                active.flush()
            }
        }
    }

    fun release() {
        lock.withLock {
            val active = track
            track = null
            if (active != null) {
                runCatching {
                    active.stop()
                    active.release()
                }
            }
        }
    }

    private fun ensureTrackLocked(): AudioTrack? {
        val existing = track
        if (existing != null && existing.state == AudioTrack.STATE_INITIALIZED) {
            return existing
        }
        val minBuf = AudioTrack.getMinBufferSize(
            SAMPLE_RATE_HZ,
            AudioFormat.CHANNEL_OUT_MONO,
            AudioFormat.ENCODING_PCM_16BIT,
        ).coerceAtLeast(6_400)

        val created = AudioTrack.Builder()
            .setAudioAttributes(
                AudioAttributes.Builder()
                    .setUsage(AudioAttributes.USAGE_VOICE_COMMUNICATION)
                    .setContentType(AudioAttributes.CONTENT_TYPE_SPEECH)
                    .build(),
            )
            .setAudioFormat(
                AudioFormat.Builder()
                    .setEncoding(AudioFormat.ENCODING_PCM_16BIT)
                    .setSampleRate(SAMPLE_RATE_HZ)
                    .setChannelMask(AudioFormat.CHANNEL_OUT_MONO)
                    .build(),
            )
            .setBufferSizeInBytes(minBuf)
            .setTransferMode(AudioTrack.MODE_STREAM)
            .build()

        if (created.state != AudioTrack.STATE_INITIALIZED) {
            created.release()
            return null
        }
        track = created
        return created
    }
}
