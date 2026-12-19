package dev.aura.mobile.avatar

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertTrue

class AvatarSyncClockTest {
    @Test
    fun resyncsSmoothlyWhenDriftExceeds80MsWithoutBlocking() {
        val clock = AvatarSyncClock(driftThresholdMs = 80L, snapEaseWindowMs = 50L)
        clock.reset(generationId = 1L)
        assertTrue(clock.enqueue(AvatarVisemeFrame(generationId = 1L, audioOffsetMs = 0L, rms = 0.5f, viseme = AvatarViseme.AA)))
        assertTrue(clock.enqueue(AvatarVisemeFrame(generationId = 1L, audioOffsetMs = 150L, rms = 0.7f, viseme = AvatarViseme.EE)))

        val initial = clock.sampleAtPlaybackHead(playbackHeadMs = 10L, dtMs = 16L)
        assertFalse(initial.resynced)
        assertEquals(AvatarViseme.AA, initial.activeFrame.viseme)

        val drifted = clock.sampleAtPlaybackHead(playbackHeadMs = 200L, dtMs = 25L)
        assertTrue(drifted.resynced)
        assertTrue(drifted.driftMs > 80L)

        val converged = clock.sampleAtPlaybackHead(playbackHeadMs = 225L, dtMs = 50L)
        assertEquals(AvatarViseme.EE, converged.activeFrame.viseme)
    }

    @Test
    fun bargeInFlushesQueueAndSnapsToSilImmediately() {
        val clock = AvatarSyncClock()
        clock.reset(generationId = 3L)
        assertTrue(clock.enqueue(AvatarVisemeFrame(generationId = 3L, audioOffsetMs = 100L, rms = 0.8f, viseme = AvatarViseme.OO)))
        assertTrue(clock.enqueue(AvatarVisemeFrame(generationId = 3L, audioOffsetMs = 200L, rms = 0.6f, viseme = AvatarViseme.AA)))
        assertEquals(2, clock.queuedCount)

        val snapped = clock.onBargeIn(newGenerationId = 4L, nowMs = 1000L)
        assertEquals(AvatarViseme.SIL, snapped.viseme)
        assertEquals(0f, snapped.rms)
        assertEquals(4L, snapped.generationId)
        assertEquals(0, clock.queuedCount)
        assertTrue((clock.msSinceBargeIn(1016L) ?: 999L) < 33L)

        assertFalse(clock.enqueue(AvatarVisemeFrame(generationId = 3L, audioOffsetMs = 250L, rms = 0.7f, viseme = AvatarViseme.FF)))
        assertEquals(0, clock.queuedCount)
    }
}
