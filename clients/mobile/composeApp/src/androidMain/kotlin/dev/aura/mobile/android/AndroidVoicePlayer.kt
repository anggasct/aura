package dev.aura.mobile.android

import android.media.AudioAttributes
import android.media.AudioFormat
import android.media.AudioTrack
import dev.aura.mobile.protocol.BinaryAudioFrame
import dev.aura.mobile.talk.TalkPlayerPort
import dev.aura.mobile.talk.computePcm16Rms
import dev.aura.mobile.talk.normalizeRmsForVisual
import java.util.concurrent.LinkedBlockingQueue
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicLong
import java.util.concurrent.locks.ReentrantLock
import kotlin.concurrent.withLock

class AndroidVoicePlayer(
    private val onPlaybackRms: (Float) -> Unit = {},
) : TalkPlayerPort {
    companion object {
        private const val SAMPLE_RATE_HZ = 16_000
        private const val WRITE_SLICE_BYTES = 1_600
        private const val IDLE_POLL_MS = 250L
        private const val IDLE_PAUSE_NS = 500_000_000L
    }

    private data class QueuedPcm(
        val epoch: Long,
        val pcm: ByteArray,
    )

    private val trackLock = ReentrantLock()
    private val queue = LinkedBlockingQueue<QueuedPcm>(128)
    private val playbackEpoch = AtomicLong(1L)
    private val released = AtomicBoolean(false)

    @Volatile
    private var track: AudioTrack? = null

    @Volatile
    private var workerThread: Thread? = null

    fun playFrame(frame: BinaryAudioFrame) {
        if (released.get()) return
        if (frame.tag != BinaryAudioFrame.TAG_OUT) return
        if (frame.codecId != BinaryAudioFrame.CODEC_PCM16_16K_MONO) return
        if (frame.payload.isEmpty()) return

        ensureWorkerStarted()
        val epoch = playbackEpoch.get()
        if (!queue.offer(QueuedPcm(epoch, frame.payload))) {
            queue.poll()
            queue.offer(QueuedPcm(epoch, frame.payload))
        }
    }

    override fun stopAndFlush() {
        playbackEpoch.incrementAndGet()
        queue.clear()
        onPlaybackRms(0f)
        val active = track ?: return
        runCatching {
            if (active.playState == AudioTrack.PLAYSTATE_PLAYING) {
                active.pause()
            }
            active.flush()
        }
    }

    override fun release() {
        if (!released.compareAndSet(false, true)) return
        playbackEpoch.incrementAndGet()
        queue.clear()
        onPlaybackRms(0f)

        val worker = workerThread
        workerThread = null
        worker?.interrupt()

        trackLock.withLock {
            val active = track
            track = null
            if (active != null) {
                runCatching {
                    active.pause()
                    active.flush()
                    active.stop()
                    active.release()
                }
            }
        }
    }

    private fun ensureWorkerStarted() {
        if (workerThread?.isAlive == true) return
        synchronized(this) {
            if (released.get() || workerThread?.isAlive == true) return
            val t = Thread({ runPlaybackLoop() }, "aura-voice-player").apply {
                isDaemon = true
                start()
            }
            workerThread = t
        }
    }

    private fun runPlaybackLoop() {
        var lastWriteNs = 0L
        while (!released.get()) {
            val item = try {
                queue.poll(IDLE_POLL_MS, TimeUnit.MILLISECONDS)
            } catch (_: InterruptedException) {
                if (released.get()) break
                continue
            }

            if (item == null) {
                onPlaybackRms(0f)
                if (lastWriteNs != 0L && (System.nanoTime() - lastWriteNs) >= IDLE_PAUSE_NS) {
                    pauseTrackIfDrained()
                    lastWriteNs = 0L
                }
                continue
            }

            if (item.epoch != playbackEpoch.get()) {
                continue
            }

            writePcmChunk(item)
            lastWriteNs = System.nanoTime()
        }
        onPlaybackRms(0f)
    }

    private fun pauseTrackIfDrained() {
        trackLock.withLock {
            if (released.get() || queue.isNotEmpty()) return
            val active = track ?: return
            runCatching {
                if (active.playState == AudioTrack.PLAYSTATE_PLAYING) {
                    active.pause()
                }
            }
        }
    }

    private fun writePcmChunk(item: QueuedPcm) {
        trackLock.withLock {
            if (released.get() || item.epoch != playbackEpoch.get()) return
            val active = ensureTrackLocked() ?: return
            runCatching {
                if (active.playState != AudioTrack.PLAYSTATE_PLAYING) {
                    active.play()
                }
                val visual = normalizeRmsForVisual(computePcm16Rms(item.pcm))
                onPlaybackRms(visual)

                var offset = 0
                while (offset < item.pcm.size && !released.get() && item.epoch == playbackEpoch.get()) {
                    val count = minOf(WRITE_SLICE_BYTES, item.pcm.size - offset)
                    val written = active.write(item.pcm, offset, count, AudioTrack.WRITE_BLOCKING)
                    if (written <= 0) break
                    offset += written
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
