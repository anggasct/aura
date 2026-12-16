package dev.aura.mobile.android

import android.annotation.SuppressLint
import android.media.AudioFormat
import android.media.AudioRecord
import android.media.MediaRecorder
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch

class AndroidVoiceRecorder(
    private val scope: CoroutineScope,
    private val onPcmChunk: (seq: UInt, bytes: ByteArray, endOfUtterance: Boolean) -> Unit,
) {
    companion object {
        private const val SAMPLE_RATE_HZ = 16_000
        private const val CHUNK_BYTES = 3_200
    }

    private var recordJob: Job? = null
    private var seq: UInt = 1u

    @SuppressLint("MissingPermission")
    fun start() {
        if (recordJob?.isActive == true) return
        recordJob = scope.launch(Dispatchers.IO) {
            val minBuf = AudioRecord.getMinBufferSize(
                SAMPLE_RATE_HZ,
                AudioFormat.CHANNEL_IN_MONO,
                AudioFormat.ENCODING_PCM_16BIT,
            ).coerceAtLeast(CHUNK_BYTES * 2)

            val recorder = AudioRecord(
                MediaRecorder.AudioSource.VOICE_COMMUNICATION,
                SAMPLE_RATE_HZ,
                AudioFormat.CHANNEL_IN_MONO,
                AudioFormat.ENCODING_PCM_16BIT,
                minBuf,
            )
            if (recorder.state != AudioRecord.STATE_INITIALIZED) {
                recorder.release()
                return@launch
            }

            val buf = ByteArray(CHUNK_BYTES)
            try {
                recorder.startRecording()
                while (isActive) {
                    val read = recorder.read(buf, 0, buf.size)
                    if (read > 0) {
                        onPcmChunk(seq++, buf.copyOf(read), false)
                    }
                }
            } finally {
                runCatching { recorder.stop() }
                recorder.release()
                onPcmChunk(seq++, ByteArray(0), true)
            }
        }
    }

    fun stop() {
        recordJob?.cancel()
        recordJob = null
    }
}
