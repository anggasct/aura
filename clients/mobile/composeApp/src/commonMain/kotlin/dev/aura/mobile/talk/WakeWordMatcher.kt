package dev.aura.mobile.talk

data class WakeWordMatch(
    val matched: Boolean,
    val remainder: String = "",
)

/**
 * Pure-Kotlin case-insensitive, punctuation-tolerant wake-word matcher for foreground Standby mode.
 *
 * Matches word-aligned tokens (so `"they aural"` will NOT falsely match `"hey aura"`),
 * and extracts any trailing command with original casing preserved (e.g. `"Hey Aura, cek email"`
 * yields `WakeWordMatch(matched = true, remainder = "cek email")`).
 */
object WakeWordMatcher {
    const val DEFAULT_WAKE_PHRASE = "hey aura"

    private data class WordSpan(
        val normalized: String,
        val start: Int,
        val endExclusive: Int,
    )

    fun match(
        transcript: String,
        wakePhrase: String = DEFAULT_WAKE_PHRASE,
    ): WakeWordMatch {
        if (transcript.isBlank()) return WakeWordMatch(matched = false)
        val targetTokens = tokenize(wakePhrase).ifEmpty { tokenize(DEFAULT_WAKE_PHRASE) }
        if (targetTokens.isEmpty()) return WakeWordMatch(matched = false)

        val transcriptTokens = tokenize(transcript)
        if (transcriptTokens.size < targetTokens.size) {
            return WakeWordMatch(matched = false)
        }

        val maxStart = transcriptTokens.size - targetTokens.size
        for (startIdx in 0..maxStart) {
            var allEqual = true
            for (offset in targetTokens.indices) {
                if (transcriptTokens[startIdx + offset].normalized != targetTokens[offset].normalized) {
                    allEqual = false
                    break
                }
            }
            if (allEqual) {
                val endPos = transcriptTokens[startIdx + targetTokens.size - 1].endExclusive
                val rawRemainder = if (endPos < transcript.length) {
                    transcript.substring(endPos)
                } else {
                    ""
                }
                val cleanedRemainder = stripLeadingSeparators(rawRemainder).trim()
                return WakeWordMatch(matched = true, remainder = cleanedRemainder)
            }
        }
        return WakeWordMatch(matched = false)
    }

    private fun tokenize(input: String): List<WordSpan> {
        val tokens = mutableListOf<WordSpan>()
        var i = 0
        val n = input.length
        while (i < n) {
            while (i < n && !input[i].isLetterOrDigit()) {
                i++
            }
            if (i >= n) break
            val start = i
            val sb = StringBuilder()
            while (i < n && input[i].isLetterOrDigit()) {
                sb.append(input[i].lowercaseChar())
                i++
            }
            if (sb.isNotEmpty()) {
                tokens.add(WordSpan(normalized = sb.toString(), start = start, endExclusive = i))
            }
        }
        return tokens
    }

    private fun stripLeadingSeparators(input: String): String {
        var idx = 0
        while (idx < input.length) {
            val ch = input[idx]
            if (ch.isWhitespace() || ch in ",.!?;:-–—'\"()[]{}") {
                idx++
            } else {
                break
            }
        }
        return if (idx >= input.length) "" else input.substring(idx)
    }
}
