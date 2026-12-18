package dev.aura.mobile.android

import android.annotation.SuppressLint
import android.content.Context
import android.media.AudioAttributes
import android.media.AudioDeviceInfo
import android.media.AudioFocusRequest
import android.media.AudioFormat
import android.media.AudioManager
import android.media.AudioRecord
import android.media.MediaRecorder
import android.media.audiofx.AcousticEchoCanceler
import android.media.audiofx.AutomaticGainControl
import android.media.audiofx.NoiseSuppressor
import android.os.Build
import dev.aura.mobile.talk.Pcm16VadConfig
import dev.aura.mobile.talk.Pcm16VadProcessor
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch

enum class VoiceCaptureMode {
    STREAM_TWO_WAY,
    BARGE_IN_MONITOR,
}

class AndroidVoiceRecorder(
    context: Context,
    private val scope: CoroutineScope,
    private val onPcmChunk: (seq: UInt, bytes: ByteArray, endOfUtterance: Boolean) -> Unit,
    private val onMicRms: (Float) -> Unit = {},
    private val onBargeInDetected: () -> Unit = {},
    private val isPlaybackActive: () -> Boolean = { false },
    private val isBargeInEnabled: () -> Boolean = { true },
    private val vadConfig: Pcm16VadConfig = Pcm16VadConfig(),
) {
    companion object {
        private const val SAMPLE_RATE_HZ = 16_000
        private const val CHUNK_BYTES = 3_200 // 100 ms at 16 kHz, 16-bit mono
    }

    private val appContext = context.applicationContext
    private val audioManager = appContext.getSystemService(Context.AUDIO_SERVICE) as? AudioManager

    @Volatile
    private var captureMode: VoiceCaptureMode = VoiceCaptureMode.STREAM_TWO_WAY

    private var recordJob: Job? = null
    private var seq: UInt = 1u

    val isRunning: Boolean
        get() = recordJob?.isActive == true

    @SuppressLint("MissingPermission")
    fun start(mode: VoiceCaptureMode = VoiceCaptureMode.STREAM_TWO_WAY) {
        captureMode = mode
        if (recordJob?.isActive == true) return

        recordJob = scope.launch(Dispatchers.IO) {
            val vad = Pcm16VadProcessor(vadConfig)
            val audioSessionState = acquireCommunicationAudioSession()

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
                releaseCommunicationAudioSession(audioSessionState)
                return@launch
            }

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

                    if (currentMode == VoiceCaptureMode.STREAM_TWO_WAY) {
                        onPcmChunk(seq++, buf.copyOf(read), result.endOfUtterance)
                    }
                }
            } finally {
                val shouldFlushEou = captureMode == VoiceCaptureMode.STREAM_TWO_WAY && vad.isInSpeech
                runCatching { aec?.release() }
                runCatching { ns?.release() }
                runCatching { agc?.release() }
                runCatching { recorder.stop() }
                runCatching { recorder.release() }
                onMicRms(0f)
                if (shouldFlushEou) {
                    onPcmChunk(seq++, ByteArray(0), true)
                }
                releaseCommunicationAudioSession(audioSessionState)
            }
        }
    }

    fun stop() {
        recordJob?.cancel()
        recordJob = null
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

    private data class SavedAudioSession(
        val previousMode: Int,
        val previousSpeakerphoneOn: Boolean,
        val focusRequest: AudioFocusRequest?,
        val setCommunicationDevice: Boolean,
    )

    @Suppress("DEPRECATION")
    private fun acquireCommunicationAudioSession(): SavedAudioSession? {
        val am = audioManager ?: return null
        val prevMode = runCatching { am.mode }.getOrDefault(AudioManager.MODE_NORMAL)
        val prevSpeaker = runCatching { am.isSpeakerphoneOn }.getOrDefault(false)

        val focusAttrs = AudioAttributes.Builder()
            .setUsage(AudioAttributes.USAGE_VOICE_COMMUNICATION)
            .setContentType(AudioAttributes.CONTENT_TYPE_SPEECH)
            .build()

        val focusReq = AudioFocusRequest.Builder(AudioManager.AUDIOFOCUS_GAIN_TRANSIENT_EXCLUSIVE)
            .setAudioAttributes(focusAttrs)
            .setAcceptsDelayedFocusGain(false)
            .setOnAudioFocusChangeListener { /* handled cleanly by session lifecycle */ }
            .build()

        runCatching { am.requestAudioFocus(focusReq) }
        runCatching { am.mode = AudioManager.MODE_IN_COMMUNICATION }

        var setCommDevice = false
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
            runCatching {
                val devices = am.availableCommunicationDevices
                val preferred = devices.firstOrNull {
                    it.type == AudioDeviceInfo.TYPE_BLE_HEADSET ||
                        it.type == AudioDeviceInfo.TYPE_BLUETOOTH_SCO
                } ?: devices.firstOrNull {
                    it.type == AudioDeviceInfo.TYPE_WIRED_HEADSET ||
                        it.type == AudioDeviceInfo.TYPE_USB_HEADSET
                } ?: devices.firstOrNull {
                    it.type == AudioDeviceInfo.TYPE_BUILTIN_SPEAKER
                }
                if (preferred != null) {
                    setCommDevice = am.setCommunicationDevice(preferred)
                }
            }
        } else {
            runCatching {
                val hasExternalHeadset = am.getDevices(AudioManager.GET_DEVICES_OUTPUTS).any {
                    it.type == AudioDeviceInfo.TYPE_BLUETOOTH_SCO ||
                        it.type == AudioDeviceInfo.TYPE_BLUETOOTH_A2DP ||
                        it.type == AudioDeviceInfo.TYPE_WIRED_HEADSET ||
                        it.type == AudioDeviceInfo.TYPE_WIRED_HEADPHONES ||
                        it.type == AudioDeviceInfo.TYPE_USB_HEADSET
                }
                if (!hasExternalHeadset) {
                    am.isSpeakerphoneOn = true
                }
            }
        }

        return SavedAudioSession(
            previousMode = prevMode,
            previousSpeakerphoneOn = prevSpeaker,
            focusRequest = focusReq,
            setCommunicationDevice = setCommDevice,
        )
    }

    @Suppress("DEPRECATION")
    private fun releaseCommunicationAudioSession(saved: SavedAudioSession?) {
        val am = audioManager ?: return
        if (saved == null) return
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S && saved.setCommunicationDevice) {
            runCatching { am.clearCommunicationDevice() }
        } else if (Build.VERSION.SDK_INT < Build.VERSION_CODES.S) {
            runCatching { am.isSpeakerphoneOn = saved.previousSpeakerphoneOn }
        }
        runCatching { am.mode = saved.previousMode }
        saved.focusRequest?.let { req ->
            runCatching { am.abandonAudioFocusRequest(req) }
        }
    }
}
