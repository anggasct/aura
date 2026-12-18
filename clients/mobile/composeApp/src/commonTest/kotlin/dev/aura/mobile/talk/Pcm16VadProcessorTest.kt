package dev.aura.mobile.talk

import kotlin.math.PI
import kotlin.math.sin
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertTrue

class Pcm16VadProcessorTest {

    private fun pcmFrame(sampleCount: Int = 1600, amplitude: Int = 0): ByteArray {
        val bytes = ByteArray(sampleCount * 2)
        for (i in 0 until sampleCount) {
            val s = amplitude.coerceIn(-32768, 32767)
            bytes[i * 2] = (s and 0xFF).toByte()
            bytes[i * 2 + 1] = ((s shr 8) and 0xFF).toByte()
        }
        return bytes
    }

    private fun sinePcmFrame(sampleCount: Int = 1600, peak: Int = 6000): ByteArray {
        val bytes = ByteArray(sampleCount * 2)
        for (i in 0 until sampleCount) {
            val angle = 2.0 * PI * 440.0 * i / 16000.0
            val s = (sin(angle) * peak).toInt().coerceIn(-32768, 32767)
            bytes[i * 2] = (s and 0xFF).toByte()
            bytes[i * 2 + 1] = ((s shr 8) and 0xFF).toByte()
        }
        return bytes
    }

    @Test
    fun computePcm16RmsHandlesSilenceSineAndExtremes() {
        assertEquals(0f, computePcm16Rms(ByteArray(0)))
        assertEquals(0f, computePcm16Rms(pcmFrame(amplitude = 0)))

        val negMin = computePcm16Rms(pcmFrame(sampleCount = 10, amplitude = -32768))
        assertTrue(negMin in 0.99f..1.0f, "Expected ~1.0 for -32768, got $negMin")

        val negOne = computePcm16Rms(pcmFrame(sampleCount = 10, amplitude = -1))
        assertTrue(negOne < 0.001f, "Expected ~0 for -1, got $negOne")

        // Sine wave RMS is peak / sqrt(2) / 32768
        val sineRms = computePcm16Rms(sinePcmFrame(peak = 10_000))
        val expected = (10_000.0 / kotlin.math.sqrt(2.0) / 32768.0).toFloat()
        assertTrue(kotlin.math.abs(sineRms - expected) < 0.01f, "Expected ~$expected, got $sineRms")
    }

    @Test
    fun detectsSpeechOnsetAt180MsAndIgnoresSingleTransientSpike() {
        val vad = Pcm16VadProcessor(
            Pcm16VadConfig(
                frameDurationMs = 100,
                speechThreshold = 0.025f,
                speechOnsetMs = 180,
                silenceEndpointMs = 900,
            ),
        )
        val loud = sinePcmFrame(peak = 6000) // RMS ~0.13
        val silent = pcmFrame(amplitude = 0)

        // Single 100ms spike followed by silence should NOT enter speech
        val spike = vad.processFrame(loud)
        assertFalse(spike.inSpeech)
        assertFalse(spike.speechStarted)
        val afterSpike = vad.processFrame(silent)
        assertFalse(afterSpike.inSpeech)

        // Two consecutive 100ms frames (200ms >= 180ms) trigger speech onset
        val f1 = vad.processFrame(loud)
        assertFalse(f1.inSpeech)
        val f2 = vad.processFrame(loud)
        assertTrue(f2.inSpeech)
        assertTrue(f2.speechStarted)
        assertFalse(f2.endOfUtterance)
    }

    @Test
    fun detectsSilenceEndpointAfter900MsAndResetsOnSpeechResume() {
        val vad = Pcm16VadProcessor(
            Pcm16VadConfig(
                frameDurationMs = 100,
                speechThreshold = 0.025f,
                speechOnsetMs = 180,
                silenceEndpointMs = 900,
            ),
        )
        val loud = sinePcmFrame(peak = 6000)
        val silent = pcmFrame(amplitude = 0)

        // Enter speech
        vad.processFrame(loud)
        assertTrue(vad.processFrame(loud).inSpeech)

        // 500ms pause then speech resumes -> no EOU
        repeat(5) {
            val res = vad.processFrame(silent)
            assertTrue(res.inSpeech)
            assertFalse(res.endOfUtterance)
        }
        assertTrue(vad.processFrame(loud).inSpeech)

        // 800ms silence -> still in speech
        repeat(8) {
            val res = vad.processFrame(silent)
            assertTrue(res.inSpeech)
            assertFalse(res.endOfUtterance)
        }

        // 900ms silence -> EOU fires and returns to idle
        val eou = vad.processFrame(silent)
        assertTrue(eou.endOfUtterance)
        assertFalse(eou.inSpeech)
        assertFalse(vad.isInSpeech)
    }

    @Test
    fun elevatedBargeInThresholdDuringPlaybackIgnoresResidualEchoAndTriggersOnUserSpeech() {
        val vad = Pcm16VadProcessor(
            Pcm16VadConfig(
                frameDurationMs = 100,
                speechThreshold = 0.025f,
                bargeInThreshold = 0.055f,
                bargeInOnsetMs = 200,
            ),
        )

        // Residual speaker echo (RMS 0.04) is above normal speechThreshold (0.025) but below bargeInThreshold (0.055)
        repeat(5) {
            val res = vad.processRms(rms = 0.04f, isPlaybackActive = true, bargeInEnabled = true)
            assertFalse(res.bargeInTriggered)
            assertFalse(res.endOfUtterance)
        }

        // When barge-in is disabled, even strong speech must not trigger barge-in
        repeat(4) {
            val res = vad.processRms(rms = 0.25f, isPlaybackActive = true, bargeInEnabled = false)
            assertFalse(res.bargeInTriggered)
        }

        // Sustained user speech (200ms at RMS 0.14) triggers barge-in cleanly
        val b1 = vad.processRms(rms = 0.14f, isPlaybackActive = true, bargeInEnabled = true)
        assertFalse(b1.bargeInTriggered)
        val b2 = vad.processRms(rms = 0.14f, isPlaybackActive = true, bargeInEnabled = true)
        assertTrue(b2.bargeInTriggered)
        assertTrue(b2.inSpeech)

        vad.reset()
        assertFalse(vad.isInSpeech)
    }
}
