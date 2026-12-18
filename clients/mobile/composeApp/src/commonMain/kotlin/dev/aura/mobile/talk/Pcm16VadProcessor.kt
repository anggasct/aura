package dev.aura.mobile.talk

import kotlin.math.sqrt

/**
 * Computes normalized linear RMS amplitude in `[0f, 1f]` from 16-bit signed little-endian PCM bytes.
 */
fun computePcm16Rms(pcmBytes: ByteArray, length: Int = pcmBytes.size): Float {
    val usable = minOf(length, pcmBytes.size)
    val sampleCount = usable / 2
    if (sampleCount <= 0) return 0f

    var sumSquares = 0.0
    var i = 0
    val limit = sampleCount * 2
    while (i < limit) {
        val lo = pcmBytes[i].toInt() and 0xFF
        val hi = pcmBytes[i + 1].toInt()
        val sample = (hi shl 8) or lo
        val d = sample.toDouble()
        sumSquares += d * d
        i += 2
    }
    val rms = sqrt(sumSquares / sampleCount) / 32768.0
    return rms.toFloat().coerceIn(0f, 1f)
}

/**
 * Applies a gentle perceptual curve so normal conversational speech RMS (`~0.03..0.25`)
 * translates cleanly into expressive `[0f, 1f]` waveform bar heights without harsh clipping.
 */
fun normalizeRmsForVisual(rms: Float): Float {
    val clamped = rms.coerceIn(0f, 1f)
    if (clamped < 0.004f) return 0f
    return sqrt((clamped * 3.2f).coerceIn(0f, 1f)).coerceIn(0f, 1f)
}

data class Pcm16VadConfig(
    val frameDurationMs: Int = 100,
    val speechThreshold: Float = 0.025f,
    val bargeInThreshold: Float = 0.055f,
    val speechOnsetMs: Int = 180,
    val bargeInOnsetMs: Int = 200,
    val silenceEndpointMs: Int = 900,
) {
    init {
        require(frameDurationMs > 0) { "frameDurationMs must be positive" }
        require(speechThreshold in 0f..1f) { "speechThreshold must be in 0..1" }
        require(bargeInThreshold in 0f..1f) { "bargeInThreshold must be in 0..1" }
        require(speechOnsetMs > 0) { "speechOnsetMs must be positive" }
        require(bargeInOnsetMs > 0) { "bargeInOnsetMs must be positive" }
        require(silenceEndpointMs > 0) { "silenceEndpointMs must be positive" }
    }
}

data class VadFrameResult(
    val rms: Float,
    val visualLevel: Float,
    val isSpeechFrame: Boolean,
    val inSpeech: Boolean,
    val speechStarted: Boolean,
    val endOfUtterance: Boolean,
    val bargeInTriggered: Boolean,
)

/**
 * Pure-Kotlin energy + hangover Voice Activity Detector for 16 kHz PCM16 mono frames.
 *
 * - Detects speech onset after [Pcm16VadConfig.speechOnsetMs] of sustained speech energy.
 * - Detects silence endpointing (EOU) after [Pcm16VadConfig.silenceEndpointMs] of trailing silence.
 * - During active playback, uses an elevated [Pcm16VadConfig.bargeInThreshold] and [Pcm16VadConfig.bargeInOnsetMs]
 *   so speaking over Aura triggers immediate barge-in while ignoring residual speaker echo.
 */
class Pcm16VadProcessor(
    private val config: Pcm16VadConfig = Pcm16VadConfig(),
) {
    private var inSpeech: Boolean = false
    private var onsetAccumMs: Int = 0
    private var silenceAccumMs: Int = 0
    private var bargeInAccumMs: Int = 0

    val isInSpeech: Boolean
        get() = inSpeech

    fun reset() {
        inSpeech = false
        onsetAccumMs = 0
        silenceAccumMs = 0
        bargeInAccumMs = 0
    }

    fun processFrame(
        pcmBytes: ByteArray,
        isPlaybackActive: Boolean = false,
        bargeInEnabled: Boolean = true,
        length: Int = pcmBytes.size,
    ): VadFrameResult {
        val rms = computePcm16Rms(pcmBytes, length)
        return processRms(
            rms = rms,
            isPlaybackActive = isPlaybackActive,
            bargeInEnabled = bargeInEnabled,
        )
    }

    fun processRms(
        rms: Float,
        isPlaybackActive: Boolean = false,
        bargeInEnabled: Boolean = true,
    ): VadFrameResult {
        val clampedRms = rms.coerceIn(0f, 1f)
        val visual = normalizeRmsForVisual(clampedRms)

        if (isPlaybackActive) {
            onsetAccumMs = 0
            silenceAccumMs = 0
            if (!bargeInEnabled) {
                bargeInAccumMs = 0
                return VadFrameResult(
                    rms = clampedRms,
                    visualLevel = visual,
                    isSpeechFrame = false,
                    inSpeech = inSpeech,
                    speechStarted = false,
                    endOfUtterance = false,
                    bargeInTriggered = false,
                )
            }

            val aboveBargeIn = clampedRms >= config.bargeInThreshold
            var bargeInTriggered = false
            var speechStarted = false
            if (aboveBargeIn) {
                bargeInAccumMs += config.frameDurationMs
                if (bargeInAccumMs >= config.bargeInOnsetMs) {
                    bargeInTriggered = true
                    if (!inSpeech) {
                        inSpeech = true
                        speechStarted = true
                    }
                    bargeInAccumMs = 0
                    silenceAccumMs = 0
                }
            } else {
                bargeInAccumMs = 0
            }

            return VadFrameResult(
                rms = clampedRms,
                visualLevel = visual,
                isSpeechFrame = aboveBargeIn,
                inSpeech = inSpeech,
                speechStarted = speechStarted,
                endOfUtterance = false,
                bargeInTriggered = bargeInTriggered,
            )
        }

        bargeInAccumMs = 0
        val isSpeechFrame = clampedRms >= config.speechThreshold
        var speechStarted = false
        var endOfUtterance = false

        if (!inSpeech) {
            if (isSpeechFrame) {
                onsetAccumMs += config.frameDurationMs
                if (onsetAccumMs >= config.speechOnsetMs) {
                    inSpeech = true
                    speechStarted = true
                    onsetAccumMs = 0
                    silenceAccumMs = 0
                }
            } else {
                onsetAccumMs = 0
            }
        } else {
            if (isSpeechFrame) {
                silenceAccumMs = 0
            } else {
                silenceAccumMs += config.frameDurationMs
                if (silenceAccumMs >= config.silenceEndpointMs) {
                    inSpeech = false
                    onsetAccumMs = 0
                    silenceAccumMs = 0
                    endOfUtterance = true
                }
            }
        }

        return VadFrameResult(
            rms = clampedRms,
            visualLevel = visual,
            isSpeechFrame = isSpeechFrame,
            inSpeech = inSpeech,
            speechStarted = speechStarted,
            endOfUtterance = endOfUtterance,
            bargeInTriggered = false,
        )
    }
}
