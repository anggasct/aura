package dev.aura.mobile.avatar

import kotlin.concurrent.Volatile
import kotlin.math.PI
import kotlin.math.abs
import kotlin.math.roundToInt
import kotlin.math.sin
import kotlin.math.sqrt

class AvatarAudioEnvelopeAnalyzer {
    @Volatile
    private var packedTargets: Long = 0L

    private var smoothRms: Float = 0f
    private var smoothOpenJaw: Float = 0f
    private var smoothVowelSpread: Float = 0f
    private var smoothRoundedLip: Float = 0f
    private var smoothFricative: Float = 0f

    private var lowLp: Double = 0.0
    private var midLp: Double = 0.0

    fun ingestPcm16NoAlloc(pcmBytes: ByteArray, length: Int = pcmBytes.size) {
        val usable = minOf(length, pcmBytes.size)
        val sampleCount = usable / 2
        if (sampleCount <= 0) {
            packedTargets = 0L
            return
        }

        var sumSq = 0.0
        var lowE = 0.0
        var midE = 0.0
        var highE = 0.0
        var lLp = lowLp
        var mLp = midLp

        var i = 0
        val limit = sampleCount * 2
        while (i < limit) {
            val lo = pcmBytes[i].toInt() and 0xFF
            val hi = pcmBytes[i + 1].toInt()
            val sample = ((hi shl 8) or lo).toDouble() / 32768.0
            sumSq += sample * sample
            lLp += ALPHA_LOW * (sample - lLp)
            mLp += ALPHA_MID * (sample - mLp)
            val midBand = mLp - lLp
            val highBand = sample - mLp
            lowE += lLp * lLp
            midE += midBand * midBand
            highE += highBand * highBand
            i += 2
        }
        lowLp = lLp
        midLp = mLp

        val rms = sqrt(sumSq / sampleCount).toFloat().coerceIn(0f, 1f)
        val visualRms = if (rms < SILENCE_THRESHOLD) {
            0f
        } else {
            sqrt((rms * 3.0f).coerceIn(0f, 1f)).coerceIn(0f, 1f)
        }

        if (visualRms <= 0f) {
            packedTargets = 0L
            return
        }

        val total = lowE + midE + highE
        val lowRatio = if (total > 0.0) (lowE / total).toFloat() else 0.34f
        val midRatio = if (total > 0.0) (midE / total).toFloat() else 0.33f
        val highRatio = if (total > 0.0) (highE / total).toFloat() else 0.33f

        val dominantOrdinal = when {
            highRatio >= 0.42f -> AvatarViseme.FF.ordinal
            highRatio >= 0.28f && midRatio >= 0.25f -> AvatarViseme.TH.ordinal
            lowRatio >= 0.58f -> AvatarViseme.OO.ordinal
            midRatio >= 0.42f -> AvatarViseme.EE.ordinal
            else -> AvatarViseme.AA.ordinal
        }

        packedTargets = packTargets(
            rms = visualRms,
            openJaw = (visualRms * (0.45f + 0.55f * lowRatio + 0.25f * midRatio)).coerceIn(0f, 1f),
            vowelSpread = (visualRms * midRatio * 1.6f).coerceIn(0f, 1f),
            roundedLip = (visualRms * lowRatio * 1.4f).coerceIn(0f, 1f),
            fricative = (visualRms * highRatio * 1.8f).coerceIn(0f, 1f),
            visemeOrdinal = dominantOrdinal,
        )
    }

    fun ingestPcm16(pcmBytes: ByteArray, length: Int = pcmBytes.size): AvatarVisemeWeights {
        ingestPcm16NoAlloc(pcmBytes, length)
        return unpackTargets(packedTargets)
    }

    fun applyServerVisemeHint(frame: AvatarVisemeFrame) {
        val rms = frame.rms.coerceIn(0f, 1f)
        if (frame.viseme == AvatarViseme.SIL || rms < SILENCE_THRESHOLD) {
            packedTargets = 0L
            return
        }
        val (jaw, spread, round, fric) = when (frame.viseme) {
            AvatarViseme.AA -> QuadFloats((rms * 0.95f).coerceIn(0f, 1f), rms * 0.35f, rms * 0.20f, rms * 0.10f)
            AvatarViseme.EE -> QuadFloats(rms * 0.45f, (rms * 0.95f).coerceIn(0f, 1f), rms * 0.10f, rms * 0.20f)
            AvatarViseme.OO -> QuadFloats(rms * 0.65f, rms * 0.15f, (rms * 0.95f).coerceIn(0f, 1f), rms * 0.10f)
            AvatarViseme.FF -> QuadFloats(rms * 0.20f, rms * 0.30f, rms * 0.15f, (rms * 0.95f).coerceIn(0f, 1f))
            AvatarViseme.TH -> QuadFloats(rms * 0.30f, rms * 0.50f, rms * 0.15f, rms * 0.75f)
            AvatarViseme.SIL -> QuadFloats(0f, 0f, 0f, 0f)
        }
        packedTargets = packTargets(rms, jaw, spread, round, fric, frame.viseme.ordinal)
    }

    fun ingestDeviceTtsProgress(charIndex: Int, totalChars: Int, speaking: Boolean): AvatarVisemeWeights {
        if (!speaking || totalChars <= 0) {
            packedTargets = 0L
            return unpackTargets(0L)
        }
        val progress = (charIndex.coerceIn(0, totalChars).toFloat() / totalChars.toFloat())
        val wave = abs(sin(progress * PI * 12.0)).toFloat()
        val rms = (0.28f + 0.52f * wave).coerceIn(0f, 1f)
        val viseme = when ((charIndex / 2) % 5) {
            0 -> AvatarViseme.AA
            1 -> AvatarViseme.EE
            2 -> AvatarViseme.OO
            3 -> AvatarViseme.TH
            else -> AvatarViseme.FF
        }
        applyServerVisemeHint(AvatarVisemeFrame(rms = rms, viseme = viseme))
        return unpackTargets(packedTargets)
    }

    fun snapToSilence() {
        packedTargets = 0L
        smoothRms = 0f
        smoothOpenJaw = 0f
        smoothVowelSpread = 0f
        smoothRoundedLip = 0f
        smoothFricative = 0f
        lowLp = 0.0
        midLp = 0.0
    }

    fun step(dtSeconds: Float): AvatarVisemeWeights {
        val dt = dtSeconds.coerceIn(0.001f, 0.1f)
        val attack = (dt * 24f).coerceIn(0f, 1f)
        val release = (dt * 16f).coerceIn(0f, 1f)
        val bits = packedTargets

        val tRms = unpackField(bits, SHIFT_RMS)
        val tJaw = unpackField(bits, SHIFT_JAW)
        val tSpread = unpackField(bits, SHIFT_SPREAD)
        val tRound = unpackField(bits, SHIFT_ROUND)
        val tFric = unpackField(bits, SHIFT_FRIC)
        val visOrd = ((bits ushr SHIFT_VIS) and 0x7L).toInt()
        val vis = AvatarViseme.entries.getOrElse(visOrd) { AvatarViseme.SIL }

        smoothRms = lerpDirectional(smoothRms, tRms, attack, release)
        smoothOpenJaw = lerpDirectional(smoothOpenJaw, tJaw, attack, release)
        smoothVowelSpread = lerpDirectional(smoothVowelSpread, tSpread, attack, release)
        smoothRoundedLip = lerpDirectional(smoothRoundedLip, tRound, attack, release)
        smoothFricative = lerpDirectional(smoothFricative, tFric, attack, release)

        return AvatarVisemeWeights(
            rms = smoothRms,
            openJaw = smoothOpenJaw,
            vowelSpread = smoothVowelSpread,
            roundedLip = smoothRoundedLip,
            fricative = smoothFricative,
            dominant = if (smoothRms < SILENCE_THRESHOLD) AvatarViseme.SIL else vis,
        )
    }

    fun currentWeights(): AvatarVisemeWeights {
        val bits = packedTargets
        val visOrd = ((bits ushr SHIFT_VIS) and 0x7L).toInt()
        val vis = AvatarViseme.entries.getOrElse(visOrd) { AvatarViseme.SIL }
        return AvatarVisemeWeights(
            rms = smoothRms,
            openJaw = smoothOpenJaw,
            vowelSpread = smoothVowelSpread,
            roundedLip = smoothRoundedLip,
            fricative = smoothFricative,
            dominant = if (smoothRms < SILENCE_THRESHOLD) AvatarViseme.SIL else vis,
        )
    }

    private fun lerpDirectional(current: Float, target: Float, attack: Float, release: Float): Float {
        val factor = if (target > current) attack else release
        return current + (target - current) * factor
    }

    private fun packTargets(
        rms: Float,
        openJaw: Float,
        vowelSpread: Float,
        roundedLip: Float,
        fricative: Float,
        visemeOrdinal: Int,
    ): Long {
        val bRms = packField(rms) shl SHIFT_RMS
        val bJaw = packField(openJaw) shl SHIFT_JAW
        val bSpread = packField(vowelSpread) shl SHIFT_SPREAD
        val bRound = packField(roundedLip) shl SHIFT_ROUND
        val bFric = packField(fricative) shl SHIFT_FRIC
        val bVis = (visemeOrdinal.toLong() and 0x7L) shl SHIFT_VIS
        return bRms or bJaw or bSpread or bRound or bFric or bVis
    }

    private fun unpackTargets(bits: Long): AvatarVisemeWeights {
        val visOrd = ((bits ushr SHIFT_VIS) and 0x7L).toInt()
        return AvatarVisemeWeights(
            rms = unpackField(bits, SHIFT_RMS),
            openJaw = unpackField(bits, SHIFT_JAW),
            vowelSpread = unpackField(bits, SHIFT_SPREAD),
            roundedLip = unpackField(bits, SHIFT_ROUND),
            fricative = unpackField(bits, SHIFT_FRIC),
            dominant = AvatarViseme.entries.getOrElse(visOrd) { AvatarViseme.SIL },
        )
    }

    private fun packField(value: Float): Long =
        (value.coerceIn(0f, 1f) * FIELD_MAX).roundToInt().toLong() and FIELD_MASK

    private fun unpackField(bits: Long, shift: Int): Float =
        ((bits ushr shift) and FIELD_MASK).toFloat() / FIELD_MAX

    private data class QuadFloats(val a: Float, val b: Float, val c: Float, val d: Float)

    companion object {
        private const val ALPHA_LOW = 0.14
        private const val ALPHA_MID = 0.45
        private const val SILENCE_THRESHOLD = 0.012f
        private const val FIELD_MASK = 0xFFFL
        private const val FIELD_MAX = 4095f
        private const val SHIFT_RMS = 0
        private const val SHIFT_JAW = 12
        private const val SHIFT_SPREAD = 24
        private const val SHIFT_ROUND = 36
        private const val SHIFT_FRIC = 48
        private const val SHIFT_VIS = 60
    }
}
