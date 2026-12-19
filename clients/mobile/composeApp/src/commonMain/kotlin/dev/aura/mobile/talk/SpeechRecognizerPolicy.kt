package dev.aura.mobile.talk

enum class SttErrorKind {
    NO_SPEECH,
    PERMISSION_DENIED,
    FATAL,
}

sealed interface SttBackoffDecision {
    data class RetryAfter(val delayMs: Long, val attempt: Int) : SttBackoffDecision
    data class StopWithError(val message: String) : SttBackoffDecision
}

class SpeechRecognizerBackoffPolicy(
    private val delaysMs: List<Long> = DEFAULT_DELAYS_MS,
    private val maxConsecutiveFatalErrors: Int = DEFAULT_MAX_CONSECUTIVE_FATAL_ERRORS,
) {
    companion object {
        val DEFAULT_DELAYS_MS: List<Long> = listOf(300L, 800L, 2_000L, 5_000L)
        const val DEFAULT_MAX_CONSECUTIVE_FATAL_ERRORS: Int = 5
    }

    private var consecutiveNoSpeech: Int = 0
    private var consecutiveFatal: Int = 0

    val fatalErrorCount: Int
        get() = consecutiveFatal

    fun reset() {
        consecutiveNoSpeech = 0
        consecutiveFatal = 0
    }

    fun onSpeechResult() {
        consecutiveNoSpeech = 0
        consecutiveFatal = 0
    }

    fun onError(kind: SttErrorKind, fatalMessage: String = "Speech recognition unavailable"): SttBackoffDecision {
        return when (kind) {
            SttErrorKind.PERMISSION_DENIED -> {
                SttBackoffDecision.StopWithError("Microphone permission required")
            }
            SttErrorKind.NO_SPEECH -> {
                val idx = consecutiveNoSpeech.coerceAtMost(delaysMs.lastIndex)
                consecutiveNoSpeech++
                SttBackoffDecision.RetryAfter(delaysMs[idx], consecutiveNoSpeech)
            }
            SttErrorKind.FATAL -> {
                consecutiveFatal++
                if (consecutiveFatal >= maxConsecutiveFatalErrors) {
                    SttBackoffDecision.StopWithError(fatalMessage)
                } else {
                    val idx = (consecutiveFatal - 1).coerceAtMost(delaysMs.lastIndex)
                    SttBackoffDecision.RetryAfter(delaysMs[idx], consecutiveFatal)
                }
            }
        }
    }
}

data class SpeechLanguageConfig(
    val explicitLanguageTag: String?,
    val preferredLanguageTag: String?,
    val enableLanguageDetection: Boolean,
    val allowedDetectionLanguages: List<String>,
)

fun resolveSpeechLanguageConfig(
    requestedLanguage: String,
    deviceLocaleTag: String,
): SpeechLanguageConfig {
    val clean = requestedLanguage.trim().lowercase()
    return when (clean) {
        "id", "id-id", "in", "in-id" -> SpeechLanguageConfig(
            explicitLanguageTag = "id-ID",
            preferredLanguageTag = "id-ID",
            enableLanguageDetection = false,
            allowedDetectionLanguages = emptyList(),
        )
        "en", "en-us" -> SpeechLanguageConfig(
            explicitLanguageTag = "en-US",
            preferredLanguageTag = "en-US",
            enableLanguageDetection = false,
            allowedDetectionLanguages = emptyList(),
        )
        "auto", "" -> {
            val normalizedLocale = deviceLocaleTag.trim().lowercase()
            val preferred = when {
                normalizedLocale.startsWith("id") || normalizedLocale.startsWith("in") -> "id-ID"
                else -> null
            }
            SpeechLanguageConfig(
                explicitLanguageTag = null,
                preferredLanguageTag = preferred,
                enableLanguageDetection = true,
                allowedDetectionLanguages = listOf("id-ID", "en-US"),
            )
        }
        else -> SpeechLanguageConfig(
            explicitLanguageTag = requestedLanguage.trim(),
            preferredLanguageTag = requestedLanguage.trim(),
            enableLanguageDetection = false,
            allowedDetectionLanguages = emptyList(),
        )
    }
}
