package dev.aura.mobile.talk

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertTrue

class TalkGenerationGateTest {

    @Test
    fun monotonicGenerationAcceptsCurrentAndNewerAndDropsStale() {
        val gate = TalkGenerationGate()
        gate.onSessionStarted(1L)

        assertTrue(gate.isBinaryPlaybackAllowed())
        assertTrue(gate.accept(1L))
        assertTrue(gate.accept(2L))
        assertEquals(2L, gate.currentGenerationId)

        assertFalse(gate.accept(1L))
        assertTrue(gate.accept(2L))
    }

    @Test
    fun localBargeInImmediatelyInvalidatesCurrentGenerationAndBinaryPlaybackUntilNewerGenerationArrives() {
        val gate = TalkGenerationGate()
        gate.onSessionStarted(1L)
        assertTrue(gate.accept(2L))
        assertTrue(gate.isBinaryPlaybackAllowed())

        val invalidated = gate.invalidateOnBargeIn(2L)
        assertEquals(2L, invalidated)
        assertFalse(gate.isBinaryPlaybackAllowed())
        assertFalse(gate.accept(2L))
        assertFalse(gate.accept(1L))

        // New generation from server cleanly re-opens gate
        assertTrue(gate.accept(3L))
        assertEquals(3L, gate.currentGenerationId)
        assertTrue(gate.isBinaryPlaybackAllowed())
    }

    @Test
    fun resetClearsInvalidationStateForNewSession() {
        val gate = TalkGenerationGate()
        gate.onSessionStarted(5L)
        gate.invalidateOnBargeIn(5L)
        assertFalse(gate.isBinaryPlaybackAllowed())

        gate.reset(0L)
        gate.onSessionStarted(1L)
        assertEquals(1L, gate.currentGenerationId)
        assertTrue(gate.accept(1L))
        assertTrue(gate.isBinaryPlaybackAllowed())
    }
}
