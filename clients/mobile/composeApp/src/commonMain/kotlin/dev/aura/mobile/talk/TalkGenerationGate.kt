package dev.aura.mobile.talk

/**
 * Monotonic generation gate that drops stale `talk.speak_text`, `talk.state`, `talk.audio_end`,
 * and in-flight binary `AudioTagOut` frames belonging to superseded or barged-in generations.
 */
class TalkGenerationGate {
    private var activeGenerationId: Long = 0L
    private var invalidatedUpTo: Long = 0L
    private var binaryPlaybackOpen: Boolean = false

    val currentGenerationId: Long
        get() = activeGenerationId

    val lastInvalidatedGenerationId: Long
        get() = invalidatedUpTo

    fun reset(initialGenerationId: Long = 0L) {
        activeGenerationId = initialGenerationId.coerceAtLeast(0L)
        invalidatedUpTo = 0L
        binaryPlaybackOpen = initialGenerationId > 0L
    }

    /**
     * Synchronizes the gate with a fresh server `talk.started` generation.
     */
    fun onSessionStarted(generationId: Long) {
        val safeGen = generationId.coerceAtLeast(1L)
        activeGenerationId = safeGen
        invalidatedUpTo = 0L
        binaryPlaybackOpen = true
    }

    /**
     * Immediately invalidates the current generation locally upon barge-in before the server
     * round-trip completes, ensuring zero stale binary PCM or `talk.speak_text` chunks leak through.
     */
    fun invalidateOnBargeIn(generationId: Long = activeGenerationId): Long {
        val target = maxOf(activeGenerationId, generationId)
        activeGenerationId = target
        invalidatedUpTo = maxOf(invalidatedUpTo, target)
        binaryPlaybackOpen = false
        return target
    }

    /**
     * Evaluates whether a server event carrying [generationId] belongs to the current or a newer
     * non-invalidated generation. Advances [currentGenerationId] when a newer valid generation arrives.
     */
    fun accept(generationId: Long): Boolean {
        if (generationId <= 0L) {
            return activeGenerationId > invalidatedUpTo
        }
        if (generationId <= invalidatedUpTo) {
            return false
        }
        if (generationId < activeGenerationId) {
            return false
        }
        if (generationId > activeGenerationId) {
            activeGenerationId = generationId
        }
        binaryPlaybackOpen = true
        return true
    }

    /**
     * Binary `AudioTagOut` frames do not carry `generation_id` in their 8-byte wire header.
     * They are allowed only while the current generation has not been locally invalidated.
     */
    fun isBinaryPlaybackAllowed(): Boolean = binaryPlaybackOpen && activeGenerationId > invalidatedUpTo
}
