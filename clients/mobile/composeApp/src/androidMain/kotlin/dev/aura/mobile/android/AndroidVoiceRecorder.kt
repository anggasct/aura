package dev.aura.mobile.android

import android.annotation.SuppressLint
import android.media.AudioFormat
import android.media.AudioRecord
import android.media.MediaRecorder
import android.media.audiofx.AcousticEchoCanceler
import android.media.audiofx.AutomaticGainControl
import android.media.audiofx.NoiseSuppressor
import dev.aura.mobile.talk.Pcm16VadConfig
import dev.aura.mobile.talk.Pcm16VadProcessor
import dev.aura.mobile.talk.TalkCaptureMode
import dev.aura.mobile.talk.TalkRecorderPort
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.cancelAndJoin
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch

class AndroidVoiceRecorder(
    private val scope: CoroutineScope,
    private val onPcmChunk: (seq: UInt, bytes: ByteArray, endOfUtterance: Boolean) -> Unit,
    private val onMicRms: (Float) -> Unit = {},
    private val onBargeInDetected: () -> Unit = {},
    private val isPlaybackActive: () -> Boolean = { false },
    private val isBargeInEnabled: () -> Boolean = { true },
    private val vadConfig: Pcm16VadConfig = Pcm16VadConfig(),
) : TalkRecorderPort {
    companion object {
        private const val SAMPLE_RATE_HZ = 16_000
        private const val CHUNK_BYTES = 3_200
    }

    @Volatile
    private var captureMode: TalkCaptureMode = TalkCaptureMode.STREAM_TWO_WAY

    @Volatile
    private var activeRecorder: AudioRecord? = null

    private var recordJob: Job? = null
    private var seq: UInt = 1u

    val isRunning: Boolean
        get() = recordJob?.isActive == true

    @SuppressLint("MissingPermission")
    override fun start(mode: TalkCaptureMode) {
        captureMode = mode
        if (recordJob?.isActive == true) return

        recordJob = scope.launch(Dispatchers.IO) {
            val vad = Pcm16VadProcessor(vadConfig)

            val minBuf = AudioRecord.getMinBufferSize(
                SAMPLE_RATE_HZ,
                AudioFormat.CHANNEL_IN_MONO,
                AudioFormat.ENCODING_PCM_16BIT,
            ).coerceAtLeast(CHUNK_BYTES * 2)

            val recorder = runCatching {
                AudioRecord(
                    MediaRecorder.AudioSource.VOICE_COMMUNICATION,
                    SAMPLE_RATE_HZ,
                    AudioFormat.CHANNEL_IN_MONO,
                    AudioFormat.ENCODING_PCM_16BIT,
                    minBuf,
                )
            }.getOrNull()

            if (recorder == null || recorder.state != AudioRecord.STATE_INITIALIZED) {
                runCatching { recorder?.release() }
                return@launch
            }

            activeRecorder = recorder
            val sessionId = recorder.audioSessionId
            val aec = attachAec(sessionId)
            val ns = attachNs(sessionId)
            val agc = attachAgc(sessionId)

            val buf = ByteArray(CHUNK_BYTES)
            var lastMode = captureMode
            try {
                recorder.startRecording()
                while (isActive) {
                    val read = recorder.read(buf, 0, buf.size)
                    if (read <= 0) continue

                    val currentMode = captureMode
                    if (currentMode != lastMode) {
                        vad.reset()
                        lastMode = currentMode
                    }

                    val playbackActive = isPlaybackActive()
                    val bargeInAllowed = isBargeInEnabled()
                    val result = vad.processFrame(
                        pcmBytes = buf,
                        isPlaybackActive = playbackActive,
                        bargeInEnabled = bargeInAllowed,
                        length = read,
                    )

                    onMicRms(result.visualLevel)

                    if (result.bargeInTriggered) {
                        onBargeInDetected()
                    }

                    if (currentMode == TalkCaptureMode.STREAM_TWO_WAY) {
                        onPcmChunk(seq++, buf.copyOf(read), result.endOfUtterance)
                    }
                }
            } finally {
                val shouldFlushEou = captureMode == TalkCaptureMode.STREAM_TWO_WAY && vad.isInSpeech
                activeRecorder = null
                runCatching { aec?.release() }
                runCatching { ns?.release() }
                runCatching { agc?.release() }
                runCatching { recorder.stop() }
                runCatching { recorder.release() }
                onMicRms(0f)
                if (shouldFlushEou) {
                    onPcmChunk(seq++, ByteArray(0), true)
                }
            }
        }
    }

    override suspend fun stopAndJoin() {
        val job = recordJob
        recordJob = null
        runCatching { activeRecorder?.stop() }
        if (job != null) {
            job.cancelAndJoin()
        }
        onMicRms(0f)
    }

    fun stop() {
        val job = recordJob
        recordJob = null
        runCatching { activeRecorder?.stop() }
        job?.cancel()
        onMicRms(0f)
    }

    private fun attachAec(audioSessionId: Int): AcousticEchoCanceler? = runCatching {
        if (!AcousticEchoCanceler.isAvailable()) return null
        AcousticEchoCanceler.create(audioSessionId)?.apply { enabled = true }
    }.getOrNull()

    private fun attachNs(audioSessionId: Int): NoiseSuppressor? = runCatching {
        if (!NoiseSuppressor.isAvailable()) return null
        NoiseSuppressor.create(audioSessionId)?.apply { enabled = true }
    }.getOrNull()

    private fun attachAgc(audioSessionId: Int): AutomaticGainControl? = runCatching {
        if (!AutomaticGainControl.isAvailable()) return null
        AutomaticGainControl.create(audioSessionId)?.apply { enabled = true }
    }.getOrNull()
}
