package dev.aura.mobile.android

import android.content.Context
import android.media.AudioAttributes
import android.os.Bundle
import android.speech.tts.TextToSpeech
import android.speech.tts.UtteranceProgressListener
import dev.aura.mobile.talk.DeviceSpeechSynthesizer
import java.util.Locale
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicLong

class AndroidDeviceSpeechSynthesizer(
    context: Context,
) : DeviceSpeechSynthesizer {

    private data class PendingChunk(
        val generationId: Long,
        val seq: Int,
        val text: String,
        val languageHint: String,
        val final: Boolean,
        val onStart: () -> Unit,
        val onDone: (Boolean) -> Unit,
    )

    private data class ActiveCallbacks(
        val generationId: Long,
        val final: Boolean,
        val onStart: () -> Unit,
        val onDone: (Boolean) -> Unit,
    )

    private val appContext = context.applicationContext
    private val lock = Any()
    private val pendingQueue = ArrayDeque<PendingChunk>()
    private val callbacksByUtteranceId = ConcurrentHashMap<String, ActiveCallbacks>()
    private val readyFlag = AtomicBoolean(false)
    private val releasedFlag = AtomicBoolean(false)
    private val stopEpoch = AtomicLong(0L)

    @Volatile
    private var tts: TextToSpeech? = null

    @Volatile
    private var initStarted = false

    override val isReady: Boolean
        get() = readyFlag.get()

    override fun enqueueChunk(
        generationId: Long,
        seq: Int,
        text: String,
        languageHint: String,
        final: Boolean,
        onStart: () -> Unit,
        onDone: (finalChunk: Boolean) -> Unit,
    ) {
        if (releasedFlag.get()) return
        val clean = text.trim()
        if (clean.isEmpty()) {
            if (final) onDone(true)
            return
        }

        val chunk = PendingChunk(
            generationId = generationId,
            seq = seq,
            text = clean,
            languageHint = languageHint,
            final = final,
            onStart = onStart,
            onDone = onDone,
        )

        synchronized(lock) {
            ensureInitializedLocked()
            if (!readyFlag.get()) {
                pendingQueue.addLast(chunk)
                return
            }
        }
        speakChunkNow(chunk)
    }

    override fun stop() {
        stopEpoch.incrementAndGet()
        synchronized(lock) {
            pendingQueue.clear()
        }
        callbacksByUtteranceId.clear()
        runCatching { tts?.stop() }
    }

    override fun release() {
        if (!releasedFlag.compareAndSet(false, true)) return
        stop()
        val instance = synchronized(lock) {
            readyFlag.set(false)
            val old = tts
            tts = null
            old
        }
        runCatching { instance?.shutdown() }
    }

    private fun ensureInitializedLocked() {
        if (initStarted || releasedFlag.get()) return
        initStarted = true
        runCatching {
            tts = TextToSpeech(appContext) { status ->
                if (releasedFlag.get()) return@TextToSpeech
                if (status == TextToSpeech.SUCCESS) {
                    val engine = tts
                    if (engine != null) {
                        configureEngine(engine)
                        readyFlag.set(true)
                        drainPendingQueue()
                    }
                } else {
                    readyFlag.set(false)
                    synchronized(lock) { pendingQueue.clear() }
                }
            }
        }.onFailure {
            readyFlag.set(false)
        }
    }

    private fun configureEngine(engine: TextToSpeech) {
        runCatching {
            engine.setAudioAttributes(
                AudioAttributes.Builder()
                    .setUsage(AudioAttributes.USAGE_VOICE_COMMUNICATION)
                    .setContentType(AudioAttributes.CONTENT_TYPE_SPEECH)
                    .build(),
            )
        }
        engine.setOnUtteranceProgressListener(
            object : UtteranceProgressListener() {
                override fun onStart(utteranceId: String?) {
                    val id = utteranceId ?: return
                    callbacksByUtteranceId[id]?.onStart?.invoke()
                }

                override fun onDone(utteranceId: String?) {
                    val id = utteranceId ?: return
                    val cb = callbacksByUtteranceId.remove(id) ?: return
                    cb.onDone(cb.final)
                }

                @Deprecated("Deprecated in Android API")
                override fun onError(utteranceId: String?) {
                    val id = utteranceId ?: return
                    val cb = callbacksByUtteranceId.remove(id) ?: return
                    cb.onDone(cb.final)
                }

                override fun onError(utteranceId: String?, errorCode: Int) {
                    val id = utteranceId ?: return
                    val cb = callbacksByUtteranceId.remove(id) ?: return
                    cb.onDone(cb.final)
                }
            },
        )
    }

    private fun drainPendingQueue() {
        val toSpeak = mutableListOf<PendingChunk>()
        synchronized(lock) {
            while (pendingQueue.isNotEmpty()) {
                toSpeak.add(pendingQueue.removeFirst())
            }
        }
        for (chunk in toSpeak) {
            speakChunkNow(chunk)
        }
    }

    private fun speakChunkNow(chunk: PendingChunk) {
        val engine = tts ?: return
        val epoch = stopEpoch.get()
        val locale = selectLocale(engine, chunk.languageHint, chunk.text)
        runCatching { engine.language = locale }

        val utteranceId = "talk_${epoch}_${chunk.generationId}_${chunk.seq}"
        callbacksByUtteranceId[utteranceId] = ActiveCallbacks(
            generationId = chunk.generationId,
            final = chunk.final,
            onStart = chunk.onStart,
            onDone = chunk.onDone,
        )

        val params = Bundle().apply {
            putFloat(TextToSpeech.Engine.KEY_PARAM_VOLUME, 1.0f)
        }
        val rc = runCatching {
            engine.speak(chunk.text, TextToSpeech.QUEUE_ADD, params, utteranceId)
        }.getOrDefault(TextToSpeech.ERROR)
        if (rc == TextToSpeech.ERROR) {
            callbacksByUtteranceId.remove(utteranceId)?.let { it.onDone(it.final) }
        }
    }

    private fun selectLocale(engine: TextToSpeech, languageHint: String, text: String): Locale {
        val preferred = when (languageHint.trim().lowercase()) {
            "id", "id-id" -> Locale("id", "ID")
            "en", "en-us" -> Locale.US
            else -> detectLocaleFromText(text)
        }
        val avail = runCatching { engine.isLanguageAvailable(preferred) }.getOrDefault(TextToSpeech.LANG_NOT_SUPPORTED)
        if (avail >= TextToSpeech.LANG_AVAILABLE) {
            return preferred
        }
        val defaultLocale = Locale.getDefault()
        val defaultAvail = runCatching { engine.isLanguageAvailable(defaultLocale) }
            .getOrDefault(TextToSpeech.LANG_NOT_SUPPORTED)
        return if (defaultAvail >= TextToSpeech.LANG_AVAILABLE) defaultLocale else Locale.US
    }

    private fun detectLocaleFromText(text: String): Locale {
        val tokens = text.lowercase()
            .split(Regex("[^a-z]+"))
            .filter { it.length >= 2 }
        var idHits = 0
        var enHits = 0
        for (t in tokens) {
            if (t in INDONESIAN_MARKERS) idHits++
            if (t in ENGLISH_MARKERS) enHits++
        }
        return when {
            idHits >= 2 && idHits >= enHits -> Locale("id", "ID")
            idHits == 1 && enHits == 0 -> Locale("id", "ID")
            enHits > 0 -> Locale.US
            else -> Locale.getDefault()
        }
    }

    companion object {
        private val INDONESIAN_MARKERS = setOf(
            "yang", "dan", "dengan", "untuk", "tidak", "bisa", "akan", "dari",
            "saya", "kamu", "anda", "sudah", "belum", "lagi", "tolong", "cek",
            "hari", "ini", "itu", "ada", "atau", "juga", "karena", "kalau",
            "silakan", "terima", "kasih", "baik", "sedang", "sedikit", "semua",
        )
        private val ENGLISH_MARKERS = setOf(
            "the", "and", "with", "for", "not", "can", "will", "from",
            "you", "your", "have", "has", "this", "that", "here", "there",
            "please", "check", "today", "working", "still", "done", "ready",
        )
    }
}
