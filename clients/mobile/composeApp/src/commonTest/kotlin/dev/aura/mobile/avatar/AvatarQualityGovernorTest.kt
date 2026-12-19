package dev.aura.mobile.avatar

import kotlin.test.Test
import kotlin.test.assertEquals

class AvatarQualityGovernorTest {
    @Test
    fun offAndReducedMotionRulesLockDeterministically() {
        val gov = AvatarQualityGovernor()

        assertEquals(
            AvatarRenderTier.OFF,
            gov.resolveTier(AvatarQualityInputs(presetId = AvatarPresetId.NONE)),
        )
        assertEquals(
            AvatarRenderTier.OFF,
            gov.resolveTier(AvatarQualityInputs(displayScope = AvatarDisplayScope.OFF)),
        )
        assertEquals(
            AvatarRenderTier.OFF,
            gov.resolveTier(
                AvatarQualityInputs(
                    displayScope = AvatarDisplayScope.TALK_ONLY,
                    surface = AvatarSurface.HOME,
                ),
            ),
        )
        assertEquals(
            AvatarRenderTier.MINIMAL_STATIC,
            gov.resolveTier(AvatarQualityInputs(reducedMotionEnabled = true)),
        )
        assertEquals(
            AvatarRenderTier.MINIMAL_STATIC,
            gov.resolveTier(AvatarQualityInputs(renderQuality = AvatarRenderQuality.MINIMAL)),
        )
    }

    @Test
    fun powerSaverAndSustainedSlowFramesStepDownWithTenSecondHysteresis() {
        val gov = AvatarQualityGovernor(
            slowFrameThresholdMs = 22f,
            slowFrameStreakLimit = 15,
            recoveryCooldownMs = 10_000L,
        )
        val base = AvatarQualityInputs(shaderSupported = true)
        assertEquals(AvatarRenderTier.FULL_SHADER_60FPS, gov.resolveTier(base, nowMs = 0L))

        for (i in 1..15) {
            gov.recordFrameTime(frameDurationMs = 26f, nowMs = i * 26L)
        }
        assertEquals(AvatarRenderTier.VECTOR_30FPS, gov.resolveTier(base, nowMs = 500L))

        for (i in 1..15) {
            gov.recordFrameTime(frameDurationMs = 28f, nowMs = 500L + i * 28L)
        }
        assertEquals(AvatarRenderTier.MINIMAL_STATIC, gov.resolveTier(base, nowMs = 1_000L))

        gov.recordFrameTime(frameDurationMs = 12f, nowMs = 5_000L)
        assertEquals(AvatarRenderTier.MINIMAL_STATIC, gov.resolveTier(base, nowMs = 5_000L))

        gov.recordFrameTime(frameDurationMs = 12f, nowMs = 11_100L)
        assertEquals(AvatarRenderTier.VECTOR_30FPS, gov.resolveTier(base, nowMs = 11_100L))

        gov.recordFrameTime(frameDurationMs = 12f, nowMs = 21_200L)
        assertEquals(AvatarRenderTier.FULL_SHADER_60FPS, gov.resolveTier(base, nowMs = 21_200L))

        assertEquals(
            AvatarRenderTier.VECTOR_30FPS,
            gov.resolveTier(base.copy(powerSaverEnabled = true), nowMs = 22_000L),
        )
        assertEquals(
            AvatarRenderTier.MINIMAL_STATIC,
            gov.resolveTier(base.copy(thermalState = ThermalState.SEVERE), nowMs = 22_500L),
        )
    }
}
