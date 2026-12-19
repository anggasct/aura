package dev.aura.mobile.android

import android.content.Context
import android.content.Intent
import android.os.Build
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.speech.RecognitionListener
import android.speech.RecognizerIntent
import android.speech.SpeechRecognizer
import android.util.Log
import dev.aura.mobile.talk.OnDeviceSpeechRecognizer
import dev.aura.mobile.talk.SpeechRecognizerBackoffPolicy
import dev.aura.mobile.talk.SttBackoffDecision
import dev.aura.mobile.talk.SttErrorKind
import dev.aura.mobile.talk.resolveSpeechLanguageConfig
import kotlinx.coroutines.CompletableDeferred
import java.util.Locale

class AndroidOnDeviceSpeechRecognizer(
    context: Context,
) : OnDeviceSpeechRecognizer {
    companion object {
        private const val LOG_TAG = "AuraTalkAudio"
    }

    private val appContext = context.applicationContext
    private val mainHandler = Handler(Looper.getMainLooper())
    private val backoffPolicy = SpeechRecognizerBackoffPolicy()

    private var recognizer: SpeechRecognizer? = null
    private var active: Boolean = false
    private var currentLanguage: String = "auto"

    private var onPartialCallback: ((String) -> Unit)? = null
    private var onFinalCallback: ((String) -> Unit)? = null
    private var onRmsCallback: ((Float) -> Unit)? = null
    private var onErrorCallback: ((Int, String) -> Unit)? = null

    private var restartRunnable: Runnable? = null

    override val isAvailable: Boolean
        get() = runCatching {
            val onDeviceAvailable = Build.VERSION.SDK_INT >= Build.VERSION_CODES.S &&
                SpeechRecognizer.isOnDeviceRecognitionAvailable(appContext)
            onDeviceAvailable || SpeechRecognizer.isRecognitionAvailable(appContext)
        }.getOrDefault(false)

    override fun startListening(
        language: String,
        onPartial: (String) -> Unit,
        onFinal: (String) -> Unit,
        onRmsChanged: (Float) -> Unit,
        onError: (code: Int, message: String) -> Unit,
    ) {
        runOnMain {
            currentLanguage = language
            onPartialCallback = onPartial
            onFinalCallback = onFinal
            onRmsCallback = onRmsChanged
            onErrorCallback = onError

            if (!isAvailable) {
                active = false
                onError(SpeechRecognizer.ERROR_CLIENT, "On-device speech recognition is unavailable on this device")
                return@runOnMain
            }

            if (active && recognizer != null) {
                return@runOnMain
            }

            backoffPolicy.reset()
            active = true
            cancelPendingRestart()
            startSessionOnMain()
        }
    }

    override fun stopListening() {
        runOnMain {
            stopListeningOnMain()
        }
    }

    suspend fun stopListeningAndAwait() {
        if (Looper.myLooper() == Looper.getMainLooper()) {
            stopListeningOnMain()
            return
        }
        val done = CompletableDeferred<Unit>()
        mainHandler.post {
            try {
                stopListeningOnMain()
            } finally {
                done.complete(Unit)
            }
        }
        done.await()
    }

    override fun release() {
        stopListening()
        runOnMain {
            onPartialCallback = null
            onFinalCallback = null
            onRmsCallback = null
            onErrorCallback = null
        }
    }

    private fun stopListeningOnMain() {
        active = false
        cancelPendingRestart()
        backoffPolicy.reset()
        onRmsCallback?.invoke(0f)
        runCatching { recognizer?.cancel() }
        runCatching { recognizer?.destroy() }
        recognizer = null
    }

    private fun createPlatformRecognizer(): SpeechRecognizer {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S &&
            runCatching { SpeechRecognizer.isOnDeviceRecognitionAvailable(appContext) }.getOrDefault(false)
        ) {
            val onDevice = runCatching {
                SpeechRecognizer.createOnDeviceSpeechRecognizer(appContext)
            }.getOrNull()
            if (onDevice != null) {
                return onDevice
            }
        }
        return SpeechRecognizer.createSpeechRecognizer(appContext)
    }

    private fun startSessionOnMain() {
        if (!active) return
        runCatching {
            val sr = recognizer ?: createPlatformRecognizer().also { created ->
                created.setRecognitionListener(listener)
                recognizer = created
            }
            sr.startListening(buildRecognizerIntent(currentLanguage))
        }.onFailure { err ->
            active = false
            onRmsCallback?.invoke(0f)
            onErrorCallback?.invoke(
                SpeechRecognizer.ERROR_CLIENT,
                err.message ?: "Unable to start speech recognition",
            )
        }
    }

    private fun scheduleRestart(delayMs: Long) {
        if (!active) return
        cancelPendingRestart()
        val runnable = Runnable {
            if (!active) return@Runnable
            runCatching { recognizer?.destroy() }
            recognizer = null
            startSessionOnMain()
        }
        restartRunnable = runnable
        mainHandler.postDelayed(runnable, delayMs)
    }

    private fun cancelPendingRestart() {
        restartRunnable?.let { mainHandler.removeCallbacks(it) }
        restartRunnable = null
    }

    private fun buildRecognizerIntent(language: String): Intent {
        val cfg = resolveSpeechLanguageConfig(
            requestedLanguage = language,
            deviceLocaleTag = Locale.getDefault().toLanguageTag(),
        )
        val intent = Intent(RecognizerIntent.ACTION_RECOGNIZE_SPEECH).apply {
            putExtra(RecognizerIntent.EXTRA_LANGUAGE_MODEL, RecognizerIntent.LANGUAGE_MODEL_FREE_FORM)
            putExtra(RecognizerIntent.EXTRA_PARTIAL_RESULTS, true)
            putExtra(RecognizerIntent.EXTRA_MAX_RESULTS, 1)
            putExtra(RecognizerIntent.EXTRA_SPEECH_INPUT_COMPLETE_SILENCE_LENGTH_MILLIS, 900L)
            putExtra(RecognizerIntent.EXTRA_SPEECH_INPUT_POSSIBLY_COMPLETE_SILENCE_LENGTH_MILLIS, 700L)
            putExtra(RecognizerIntent.EXTRA_CALLING_PACKAGE, appContext.packageName)
        }
        cfg.explicitLanguageTag?.let { tag ->
            intent.putExtra(RecognizerIntent.EXTRA_LANGUAGE, tag)
        }
        cfg.preferredLanguageTag?.let { pref ->
            intent.putExtra(RecognizerIntent.EXTRA_LANGUAGE_PREFERENCE, pref)
        }
        if (cfg.enableLanguageDetection && Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            intent.putExtra(RecognizerIntent.EXTRA_ENABLE_LANGUAGE_DETECTION, true)
            intent.putStringArrayListExtra(
                RecognizerIntent.EXTRA_LANGUAGE_DETECTION_ALLOWED_LANGUAGES,
                ArrayList(cfg.allowedDetectionLanguages),
            )
        }
        return intent
    }

    private fun classifyError(error: Int): SttErrorKind = when (error) {
        SpeechRecognizer.ERROR_NO_MATCH,
        SpeechRecognizer.ERROR_SPEECH_TIMEOUT,
        -> SttErrorKind.NO_SPEECH
        SpeechRecognizer.ERROR_INSUFFICIENT_PERMISSIONS -> SttErrorKind.PERMISSION_DENIED
        else -> SttErrorKind.FATAL
    }

    private fun runOnMain(block: () -> Unit) {
        if (Looper.myLooper() == Looper.getMainLooper()) {
            block()
        } else {
            mainHandler.post(block)
        }
    }

    private val listener = object : RecognitionListener {
        override fun onReadyForSpeech(params: Bundle?) = Unit

        override fun onBeginningOfSpeech() = Unit

        override fun onRmsChanged(rmsdB: Float) {
            if (!active) return
            val normalized = ((rmsdB + 2f) / 12f).coerceIn(0f, 1f)
            onRmsCallback?.invoke(normalized)
        }

        override fun onBufferReceived(buffer: ByteArray?) = Unit

        override fun onEndOfSpeech() {
            onRmsCallback?.invoke(0f)
        }

        override fun onError(error: Int) {
            onRmsCallback?.invoke(0f)
            if (!active) return
            val kind = classifyError(error)
            when (val decision = backoffPolicy.onError(kind, "Speech recognition paused after repeated errors")) {
                is SttBackoffDecision.RetryAfter -> {
                    scheduleRestart(decision.delayMs)
                }
                is SttBackoffDecision.StopWithError -> {
                    Log.w(LOG_TAG, "Speech recognizer stopped after error code=$error")
                    active = false
                    cancelPendingRestart()
                    onErrorCallback?.invoke(error, decision.message)
                }
            }
        }

        override fun onResults(results: Bundle?) {
            onRmsCallback?.invoke(0f)
            val best = results
                ?.getStringArrayList(SpeechRecognizer.RESULTS_RECOGNITION)
                ?.firstOrNull()
                ?.trim()
                .orEmpty()
            if (best.isNotEmpty()) {
                backoffPolicy.onSpeechResult()
                onFinalCallback?.invoke(best)
            }
            if (active) {
                scheduleRestart(200L)
            }
        }

        override fun onPartialResults(partialResults: Bundle?) {
            if (!active) return
            val partial = partialResults
                ?.getStringArrayList(SpeechRecognizer.RESULTS_RECOGNITION)
                ?.firstOrNull()
                ?.trim()
                .orEmpty()
            if (partial.isNotEmpty()) {
                backoffPolicy.onSpeechResult()
                onPartialCallback?.invoke(partial)
            }
        }

        override fun onEvent(eventType: Int, params: Bundle?) = Unit
    }
}
