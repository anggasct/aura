package dev.aura.mobile.avatar

import dev.aura.mobile.protocol.TalkPhase

data class AvatarRuntimeSignals(
    val talkPhase: TalkPhase = TalkPhase.STANDBY,
    val isPlaybackActive: Boolean = false,
    val activeWorkerCount: Int = 0,
    val pendingApprovalCount: Int = 0,
    val hasActiveError: Boolean = false,
    val serverState: AvatarCognitiveState? = null,
    val serverStateGenerationId: Long = 0L,
    val detail: String = "",
)

data class AvatarPresenceState(
    val state: AvatarCognitiveState = AvatarCognitiveState.IDLE,
    val generationId: Long = 0L,
    val detail: String = "",
    val requiresApprovalAction: Boolean = false,
)

class AvatarStateMachine {
    private var activeGenerationId: Long = 0L
    private var invalidatedUpTo: Long = 0L

    val currentGenerationId: Long
        get() = activeGenerationId

    fun reset(initialGenerationId: Long = 0L) {
        activeGenerationId = initialGenerationId.coerceAtLeast(0L)
        invalidatedUpTo = 0L
    }

    fun onBargeIn(generationId: Long = activeGenerationId): Long {
        val target = maxOf(activeGenerationId, generationId)
        activeGenerationId = target
        invalidatedUpTo = maxOf(invalidatedUpTo, target)
        return target
    }

    fun acceptGeneration(generationId: Long): Boolean {
        if (generationId <= 0L) {
            return activeGenerationId >= invalidatedUpTo
        }
        if (generationId <= invalidatedUpTo || generationId < activeGenerationId) {
            return false
        }
        activeGenerationId = generationId
        return true
    }

    fun reduce(signals: AvatarRuntimeSignals): AvatarPresenceState {
        val acceptedServer = signals.serverState != null &&
            (signals.serverStateGenerationId <= 0L || acceptGeneration(signals.serverStateGenerationId))
        val effectiveServer = if (acceptedServer) signals.serverState else null

        val resolved = when {
            signals.hasActiveError || effectiveServer == AvatarCognitiveState.ERROR ->
                AvatarCognitiveState.ERROR
            signals.pendingApprovalCount > 0 || effectiveServer == AvatarCognitiveState.AWAITING_APPROVAL ->
                AvatarCognitiveState.AWAITING_APPROVAL
            signals.isPlaybackActive || signals.talkPhase == TalkPhase.SPEAKING || effectiveServer == AvatarCognitiveState.SPEAKING ->
                AvatarCognitiveState.SPEAKING
            signals.talkPhase == TalkPhase.LISTENING || effectiveServer == AvatarCognitiveState.LISTENING ->
                AvatarCognitiveState.LISTENING
            signals.talkPhase == TalkPhase.THINKING || effectiveServer == AvatarCognitiveState.THINKING ->
                AvatarCognitiveState.THINKING
            signals.activeWorkerCount > 0 || signals.talkPhase == TalkPhase.WORKING || effectiveServer == AvatarCognitiveState.WORKING_IN_BACKGROUND ->
                AvatarCognitiveState.WORKING_IN_BACKGROUND
            else ->
                AvatarCognitiveState.IDLE
        }

        return AvatarPresenceState(
            state = resolved,
            generationId = activeGenerationId,
            detail = signals.detail,
            requiresApprovalAction = resolved == AvatarCognitiveState.AWAITING_APPROVAL,
        )
    }
}
