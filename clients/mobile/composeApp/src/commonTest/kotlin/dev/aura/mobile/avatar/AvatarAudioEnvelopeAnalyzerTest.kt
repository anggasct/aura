package dev.aura.mobile.avatar

import kotlin.math.PI
import kotlin.math.sin
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertTrue

class AvatarAudioEnvelopeAnalyzerTest {
    private fun generateSinePcm16(freqHz: Double, samples: Int, amplitude: Double = 0.7): ByteArray {
        val out = ByteArray(samples * 2)
        for (i in 0 until samples) {
            val s = (amplitude * 32767.0 * sin(2.0 * PI * freqHz * i / 16000.0)).toInt().toShort()
            out[2 * i] = (s.toInt() and 0xFF).toByte()
            out[2 * i + 1] = ((s.toInt() shr 8) and 0xFF).toByte()
        }
        return out
    }

    @Test
    fun silenceClassifiesAsSilWithZeroWeights() {
        val analyzer = AvatarAudioEnvelopeAnalyzer()
        val silence = ByteArray(640)
        val weights = analyzer.ingestPcm16(silence)
        assertEquals(AvatarViseme.SIL, weights.dominant)
        assertEquals(0f, weights.rms)
        assertEquals(0f, weights.openJaw)
    }

    @Test
    fun lowMidHighTonesClassifyDeterministically() {
        val analyzer = AvatarAudioEnvelopeAnalyzer()

        val lowTone = generateSinePcm16(200.0, 640)
        val lowWeights = analyzer.ingestPcm16(lowTone)
        assertEquals(AvatarViseme.OO, lowWeights.dominant)
        assertTrue(lowWeights.rms > 0.5f)
        assertTrue(lowWeights.roundedLip > 0.3f)

        analyzer.snapToSilence()
        val highTone = generateSinePcm16(4200.0, 640)
        val highWeights = analyzer.ingestPcm16(highTone)
        assertEquals(AvatarViseme.FF, highWeights.dominant)
        assertTrue(highWeights.fricative > 0.5f)
    }

    @Test
    fun snapToSilenceImmediatelyZerosSmoothedState() {
        val analyzer = AvatarAudioEnvelopeAnalyzer()
        analyzer.ingestPcm16(generateSinePcm16(440.0, 640))
        val stepped = analyzer.step(0.016f)
        assertTrue(stepped.rms > 0f)

        analyzer.snapToSilence()
        val cleared = analyzer.currentWeights()
        assertEquals(AvatarViseme.SIL, cleared.dominant)
        assertEquals(0f, cleared.rms)
        assertEquals(0f, cleared.openJaw)
    }

    @Test
    fun deviceTtsUtteranceCadenceDrivesActiveVisemes() {
        val analyzer = AvatarAudioEnvelopeAnalyzer()
        val active = analyzer.ingestDeviceTtsProgress(charIndex = 4, totalChars = 40, speaking = true)
        assertTrue(active.rms > 0.2f)
        assertTrue(active.dominant != AvatarViseme.SIL)

        val stopped = analyzer.ingestDeviceTtsProgress(charIndex = 40, totalChars = 40, speaking = false)
        assertEquals(AvatarViseme.SIL, stopped.dominant)
        assertEquals(0f, stopped.rms)
    }
}
