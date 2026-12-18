package dev.aura.mobile.android

import android.content.Context
import android.content.Intent
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.speech.RecognitionListener
import android.speech.RecognizerIntent
import android.speech.SpeechRecognizer
import dev.aura.mobile.talk.OnDeviceSpeechRecognizer
import java.util.Locale

class AndroidOnDeviceSpeechRecognizer(
    context: Context,
) : OnDeviceSpeechRecognizer {

    private val appContext = context.applicationContext
    private val mainHandler = Handler(Looper.getMainLooper())

    private var recognizer: SpeechRecognizer? = null
    private var active: Boolean = false
    private var currentLanguage: String = "auto"

    private var onPartialCallback: ((String) -> Unit)? = null
    private var onFinalCallback: ((String) -> Unit)? = null
    private var onRmsCallback: ((Float) -> Unit)? = null
    private var onErrorCallback: ((Int, String) -> Unit)? = null

    private var restartRunnable: Runnable? = null

    override val isAvailable: Boolean
        get() = runCatching { SpeechRecognizer.isRecognitionAvailable(appContext) }.getOrDefault(false)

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

            active = true
            cancelPendingRestart()
            startSessionOnMain()
        }
    }

    override fun stopListening() {
        runOnMain {
            active = false
            cancelPendingRestart()
            onRmsCallback?.invoke(0f)
            runCatching { recognizer?.cancel() }
            runCatching { recognizer?.destroy() }
            recognizer = null
        }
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

    private fun startSessionOnMain() {
        if (!active) return
        runCatching {
            val sr = recognizer ?: SpeechRecognizer.createSpeechRecognizer(appContext).also { created ->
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
        val intent = Intent(RecognizerIntent.ACTION_RECOGNIZE_SPEECH).apply {
            putExtra(RecognizerIntent.EXTRA_LANGUAGE_MODEL, RecognizerIntent.LANGUAGE_MODEL_FREE_FORM)
            putExtra(RecognizerIntent.EXTRA_PARTIAL_RESULTS, true)
            putExtra(RecognizerIntent.EXTRA_MAX_RESULTS, 1)
            putExtra(RecognizerIntent.EXTRA_SPEECH_INPUT_COMPLETE_SILENCE_LENGTH_MILLIS, 900L)
            putExtra(RecognizerIntent.EXTRA_SPEECH_INPUT_POSSIBLY_COMPLETE_SILENCE_LENGTH_MILLIS, 700L)
            putExtra(RecognizerIntent.EXTRA_CALLING_PACKAGE, appContext.packageName)
        }
        val tag = resolveLanguageTag(language)
        if (tag != null) {
            intent.putExtra(RecognizerIntent.EXTRA_LANGUAGE, tag)
            intent.putExtra(RecognizerIntent.EXTRA_LANGUAGE_PREFERENCE, tag)
        }
        return intent
    }

    private fun resolveLanguageTag(language: String): String? = when (language.trim().lowercase()) {
        "id", "id-id" -> "id-ID"
        "en", "en-us" -> "en-US"
        "auto", "" -> Locale.getDefault().toLanguageTag().takeIf { it.isNotBlank() }
        else -> language.trim()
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
            // Android SpeechRecognizer typically reports RMS in [-2f, 10f] dB.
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
            when (error) {
                SpeechRecognizer.ERROR_NO_MATCH,
                SpeechRecognizer.ERROR_SPEECH_TIMEOUT,
                -> {
                    scheduleRestart(220L)
                }
                SpeechRecognizer.ERROR_RECOGNIZER_BUSY,
                SpeechRecognizer.ERROR_NETWORK_TIMEOUT,
                SpeechRecognizer.ERROR_NETWORK,
                SpeechRecognizer.ERROR_SERVER,
                -> {
                    scheduleRestart(750L)
                }
                SpeechRecognizer.ERROR_INSUFFICIENT_PERMISSIONS -> {
                    active = false
                    onErrorCallback?.invoke(error, "Microphone permission required")
                }
                SpeechRecognizer.ERROR_AUDIO -> {
                    scheduleRestart(900L)
                }
                else -> {
                    scheduleRestart(600L)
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
                onPartialCallback?.invoke(partial)
            }
        }

        override fun onEvent(eventType: Int, params: Bundle?) = Unit
    }
}
