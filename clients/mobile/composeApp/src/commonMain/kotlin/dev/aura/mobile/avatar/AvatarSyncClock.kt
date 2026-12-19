package dev.aura.mobile.avatar

import kotlin.math.abs

data class AvatarSyncSample(
    val activeFrame: AvatarVisemeFrame,
    val resynced: Boolean,
    val driftMs: Long,
)

class AvatarSyncClock(
    private val driftThresholdMs: Long = 80L,
    private val snapEaseWindowMs: Long = 50L,
) {
    private var activeGenerationId: Long = 0L
    private var visualOffsetMs: Long = 0L
    private var lastBargeInAtMs: Long = -1L
    private val queue = ArrayDeque<AvatarVisemeFrame>(32)
    private var activeFrame: AvatarVisemeFrame = AvatarVisemeFrame(viseme = AvatarViseme.SIL, rms = 0f)

    val currentGenerationId: Long
        get() = activeGenerationId

    val currentVisualOffsetMs: Long
        get() = visualOffsetMs

    val queuedCount: Int
        get() = queue.size

    fun reset(generationId: Long = 0L) {
        activeGenerationId = generationId.coerceAtLeast(0L)
        visualOffsetMs = 0L
        queue.clear()
        activeFrame = AvatarVisemeFrame(generationId = activeGenerationId, viseme = AvatarViseme.SIL, rms = 0f)
    }

    fun onBargeIn(newGenerationId: Long, nowMs: Long): AvatarVisemeFrame {
        activeGenerationId = maxOf(activeGenerationId + 1L, newGenerationId)
        lastBargeInAtMs = nowMs
        visualOffsetMs = 0L
        queue.clear()
        activeFrame = AvatarVisemeFrame(
            generationId = activeGenerationId,
            audioOffsetMs = 0L,
            rms = 0f,
            viseme = AvatarViseme.SIL,
            prosody = AvatarProsody.NEUTRAL,
        )
        return activeFrame
    }

    fun enqueue(frame: AvatarVisemeFrame): Boolean {
        if (frame.generationId > 0L && frame.generationId < activeGenerationId) {
            return false
        }
        if (frame.generationId > activeGenerationId) {
            activeGenerationId = frame.generationId
            queue.clear()
            visualOffsetMs = frame.audioOffsetMs
        }
        while (queue.size >= MAX_QUEUE_SIZE) {
            queue.removeFirst()
        }
        queue.addLast(frame)
        return true
    }

    fun sampleAtPlaybackHead(playbackHeadMs: Long, dtMs: Long): AvatarSyncSample {
        val safeHead = playbackHeadMs.coerceAtLeast(0L)
        val drift = safeHead - visualOffsetMs
        val needsResync = abs(drift) > driftThresholdMs
        if (needsResync) {
            val stepFraction = (dtMs.coerceAtLeast(1L).toFloat() / snapEaseWindowMs.toFloat()).coerceIn(0f, 1f)
            visualOffsetMs = if (stepFraction >= 1f) {
                safeHead
            } else {
                visualOffsetMs + (drift * stepFraction).toLong()
            }
        } else {
            visualOffsetMs = safeHead
        }

        while (queue.isNotEmpty() && queue.first().audioOffsetMs <= visualOffsetMs) {
            activeFrame = queue.removeFirst()
        }
        return AvatarSyncSample(
            activeFrame = activeFrame,
            resynced = needsResync,
            driftMs = drift,
        )
    }

    fun msSinceBargeIn(nowMs: Long): Long? {
        if (lastBargeInAtMs < 0L) return null
        return (nowMs - lastBargeInAtMs).coerceAtLeast(0L)
    }

    companion object {
        private const val MAX_QUEUE_SIZE = 40
    }
}
