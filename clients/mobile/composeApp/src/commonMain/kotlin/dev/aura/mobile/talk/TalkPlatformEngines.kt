package dev.aura.mobile.talk

interface OnDeviceSpeechRecognizer {
    val isAvailable: Boolean

    fun startListening(
        language: String,
        onPartial: (String) -> Unit,
        onFinal: (String) -> Unit,
        onRmsChanged: (Float) -> Unit,
        onError: (code: Int, message: String) -> Unit,
    )

    fun stopListening()

    fun release()
}

interface DeviceSpeechSynthesizer {
    val isReady: Boolean

    fun enqueueChunk(
        generationId: Long,
        seq: Int,
        text: String,
        languageHint: String,
        final: Boolean,
        onStart: () -> Unit = {},
        onDone: (finalChunk: Boolean) -> Unit = {},
    )

    fun stop()

    fun release()
}

object NoOpOnDeviceSpeechRecognizer : OnDeviceSpeechRecognizer {
    override val isAvailable: Boolean = false
    override fun startListening(
        language: String,
        onPartial: (String) -> Unit,
        onFinal: (String) -> Unit,
        onRmsChanged: (Float) -> Unit,
        onError: (code: Int, message: String) -> Unit,
    ) = Unit

    override fun stopListening() = Unit
    override fun release() = Unit
}

object NoOpDeviceSpeechSynthesizer : DeviceSpeechSynthesizer {
    override val isReady: Boolean = false
    override fun enqueueChunk(
        generationId: Long,
        seq: Int,
        text: String,
        languageHint: String,
        final: Boolean,
        onStart: () -> Unit,
        onDone: (finalChunk: Boolean) -> Unit,
    ) = Unit

    override fun stop() = Unit
    override fun release() = Unit
}
