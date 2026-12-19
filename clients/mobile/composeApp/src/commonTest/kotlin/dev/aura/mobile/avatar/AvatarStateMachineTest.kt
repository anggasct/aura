package dev.aura.mobile.avatar

import dev.aura.mobile.protocol.TalkPhase
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertTrue

class AvatarStateMachineTest {
    @Test
    fun resolvesStrictSevenStatePriorityOrder() {
        val sm = AvatarStateMachine()

        assertEquals(
            AvatarCognitiveState.IDLE,
            sm.reduce(AvatarRuntimeSignals(talkPhase = TalkPhase.STANDBY)).state,
        )
        assertEquals(
            AvatarCognitiveState.WORKING_IN_BACKGROUND,
            sm.reduce(AvatarRuntimeSignals(talkPhase = TalkPhase.STANDBY, activeWorkerCount = 1)).state,
        )
        assertEquals(
            AvatarCognitiveState.THINKING,
            sm.reduce(AvatarRuntimeSignals(talkPhase = TalkPhase.THINKING, activeWorkerCount = 1)).state,
        )
        assertEquals(
            AvatarCognitiveState.LISTENING,
            sm.reduce(AvatarRuntimeSignals(talkPhase = TalkPhase.LISTENING, activeWorkerCount = 1)).state,
        )
        assertEquals(
            AvatarCognitiveState.SPEAKING,
            sm.reduce(AvatarRuntimeSignals(talkPhase = TalkPhase.LISTENING, isPlaybackActive = true)).state,
        )

        val approval = sm.reduce(
            AvatarRuntimeSignals(
                talkPhase = TalkPhase.SPEAKING,
                isPlaybackActive = true,
                pendingApprovalCount = 1,
            ),
        )
        assertEquals(AvatarCognitiveState.AWAITING_APPROVAL, approval.state)
        assertTrue(approval.requiresApprovalAction)

        val err = sm.reduce(
            AvatarRuntimeSignals(
                talkPhase = TalkPhase.SPEAKING,
                pendingApprovalCount = 1,
                hasActiveError = true,
            ),
        )
        assertEquals(AvatarCognitiveState.ERROR, err.state)
        assertFalse(err.requiresApprovalAction)
    }

    @Test
    fun fencesStaleServerStatesAfterBargeIn() {
        val sm = AvatarStateMachine()
        sm.reset(initialGenerationId = 2L)
        sm.onBargeIn(generationId = 2L)

        val stale = sm.reduce(
            AvatarRuntimeSignals(
                talkPhase = TalkPhase.LISTENING,
                serverState = AvatarCognitiveState.SPEAKING,
                serverStateGenerationId = 2L,
            ),
        )
        assertEquals(AvatarCognitiveState.LISTENING, stale.state)

        val fresh = sm.reduce(
            AvatarRuntimeSignals(
                talkPhase = TalkPhase.STANDBY,
                serverState = AvatarCognitiveState.SPEAKING,
                serverStateGenerationId = 3L,
            ),
        )
        assertEquals(AvatarCognitiveState.SPEAKING, fresh.state)
        assertEquals(3L, sm.currentGenerationId)
    }
}
