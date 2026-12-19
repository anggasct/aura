package dev.aura.mobile.avatar

data class AvatarQualityInputs(
    val presetId: AvatarPresetId = AvatarPresetId.OBSIDIAN_ORB,
    val displayScope: AvatarDisplayScope = AvatarDisplayScope.TALK_AND_HOME,
    val renderQuality: AvatarRenderQuality = AvatarRenderQuality.AUTO,
    val surface: AvatarSurface = AvatarSurface.TALK,
    val reducedMotionEnabled: Boolean = false,
    val powerSaverEnabled: Boolean = false,
    val thermalState: ThermalState = ThermalState.NOMINAL,
    val shaderSupported: Boolean = true,
)

class AvatarQualityGovernor(
    private val slowFrameThresholdMs: Float = 22f,
    private val slowFrameStreakLimit: Int = 15,
    private val recoveryCooldownMs: Long = 10_000L,
) {
    private var thermalStepDownLevel: Int = 0
    private var slowFrameStreak: Int = 0
    private var lastStepDownAtMs: Long = -1L

    fun reset() {
        thermalStepDownLevel = 0
        slowFrameStreak = 0
        lastStepDownAtMs = -1L
    }

    fun recordFrameTime(frameDurationMs: Float, nowMs: Long) {
        if (frameDurationMs > slowFrameThresholdMs) {
            slowFrameStreak++
            if (slowFrameStreak >= slowFrameStreakLimit) {
                if (thermalStepDownLevel < 2) {
                    thermalStepDownLevel++
                }
                lastStepDownAtMs = nowMs
                slowFrameStreak = 0
            }
        } else {
            slowFrameStreak = 0
            if (thermalStepDownLevel > 0 && lastStepDownAtMs >= 0L && (nowMs - lastStepDownAtMs) >= recoveryCooldownMs) {
                thermalStepDownLevel--
                lastStepDownAtMs = nowMs
            }
        }
    }

    fun resolveTier(inputs: AvatarQualityInputs, nowMs: Long = 0L): AvatarRenderTier {
        if (inputs.presetId == AvatarPresetId.NONE || inputs.displayScope == AvatarDisplayScope.OFF) {
            return AvatarRenderTier.OFF
        }
        if (inputs.surface == AvatarSurface.HOME && inputs.displayScope == AvatarDisplayScope.TALK_ONLY) {
            return AvatarRenderTier.OFF
        }
        if (inputs.reducedMotionEnabled || inputs.renderQuality == AvatarRenderQuality.MINIMAL) {
            return AvatarRenderTier.MINIMAL_STATIC
        }

        val hardwareDegraded = inputs.powerSaverEnabled ||
            inputs.thermalState == ThermalState.MODERATE ||
            inputs.thermalState == ThermalState.SEVERE

        if (hardwareDegraded) {
            if (thermalStepDownLevel < 1) {
                thermalStepDownLevel = 1
                lastStepDownAtMs = nowMs
            }
            if (inputs.thermalState == ThermalState.SEVERE) {
                thermalStepDownLevel = 2
                lastStepDownAtMs = nowMs
            }
        } else if (thermalStepDownLevel > 0 && lastStepDownAtMs >= 0L && nowMs > 0L && (nowMs - lastStepDownAtMs) >= recoveryCooldownMs) {
            thermalStepDownLevel--
            lastStepDownAtMs = nowMs
        }

        val baseTier = when {
            inputs.renderQuality == AvatarRenderQuality.STANDARD || !inputs.shaderSupported ->
                AvatarRenderTier.VECTOR_30FPS
            else ->
                AvatarRenderTier.FULL_SHADER_60FPS
        }

        return applyStepDown(baseTier, thermalStepDownLevel)
    }

    private fun applyStepDown(base: AvatarRenderTier, steps: Int): AvatarRenderTier {
        var current = base
        repeat(steps.coerceAtLeast(0)) {
            current = when (current) {
                AvatarRenderTier.FULL_SHADER_60FPS -> AvatarRenderTier.VECTOR_30FPS
                AvatarRenderTier.VECTOR_30FPS -> AvatarRenderTier.MINIMAL_STATIC
                AvatarRenderTier.MINIMAL_STATIC -> AvatarRenderTier.MINIMAL_STATIC
                AvatarRenderTier.OFF -> AvatarRenderTier.OFF
            }
        }
        return current
    }
}
