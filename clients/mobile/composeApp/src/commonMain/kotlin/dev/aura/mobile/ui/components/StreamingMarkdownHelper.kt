package dev.aura.mobile.ui.components

import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import kotlinx.coroutines.delay

const val STREAMING_THROTTLE_MS: Long = 60L

fun hasUnclosedCodeFence(markdown: String): Boolean {
    var openFenceChar: Char? = null
    var openFenceLen = 0
    for (rawLine in markdown.lineSequence()) {
        val trimmed = rawLine.trimStart()
        if (trimmed.length < 3) continue
        val first = trimmed[0]
        if (first != '`' && first != '~') continue
        var run = 0
        while (run < trimmed.length && trimmed[run] == first) {
            run++
        }
        if (run < 3) continue
        val rest = trimmed.substring(run).trim()
        if (openFenceChar == null) {
            if (first == '`' && '`' in rest) continue
            openFenceChar = first
            openFenceLen = run
        } else if (first == openFenceChar && run >= openFenceLen && rest.isEmpty()) {
            openFenceChar = null
            openFenceLen = 0
        }
    }
    return openFenceChar != null
}

fun hasUnclosedDisplayMath(markdown: String): Boolean {
    var inFenceChar: Char? = null
    var inFenceLen = 0
    var openDisplay = false
    for (rawLine in markdown.lineSequence()) {
        val trimmed = rawLine.trimStart()
        if (trimmed.length >= 3 && (trimmed[0] == '`' || trimmed[0] == '~')) {
            val ch = trimmed[0]
            var run = 0
            while (run < trimmed.length && trimmed[run] == ch) run++
            val rest = trimmed.substring(run).trim()
            if (run >= 3) {
                if (inFenceChar == null && !(ch == '`' && '`' in rest)) {
                    inFenceChar = ch
                    inFenceLen = run
                    continue
                }
                if (inFenceChar == ch && run >= inFenceLen && rest.isEmpty()) {
                    inFenceChar = null
                    inFenceLen = 0
                    continue
                }
            }
        }
        if (inFenceChar != null) continue
        var idx = 0
        var inCodeTicks = 0
        while (idx < rawLine.length) {
            val ch = rawLine[idx]
            if (ch == '`') {
                var run = 0
                while (idx + run < rawLine.length && rawLine[idx + run] == '`') run++
                if (inCodeTicks == 0) inCodeTicks = run else if (inCodeTicks == run) inCodeTicks = 0
                idx += run
                continue
            }
            if (inCodeTicks > 0) {
                idx++
                continue
            }
            if (ch == '\\') {
                idx += 2
                continue
            }
            if (ch == '$' && idx + 1 < rawLine.length && rawLine[idx + 1] == '$') {
                openDisplay = !openDisplay
                idx += 2
                continue
            }
            idx++
        }
    }
    return openDisplay
}

fun shouldHighlightCodeBlock(markdown: String, isStreaming: Boolean): Boolean {
    if (!isStreaming) return true
    return !hasUnclosedCodeFence(markdown)
}

@Composable
fun rememberThrottledStreamingText(
    raw: String,
    isStreaming: Boolean,
    intervalMs: Long = STREAMING_THROTTLE_MS,
): String {
    if (!isStreaming) return raw
    var displayed by remember { mutableStateOf(raw) }
    var lastEmitMs by remember { mutableLongStateOf(0L) }

    LaunchedEffect(raw, isStreaming) {
        if (!isStreaming || raw.isEmpty()) {
            displayed = raw
            lastEmitMs = currentEpochMillis()
            return@LaunchedEffect
        }
        val now = currentEpochMillis()
        val elapsed = now - lastEmitMs
        if (lastEmitMs == 0L || elapsed >= intervalMs) {
            displayed = raw
            lastEmitMs = now
        } else {
            delay(intervalMs - elapsed)
            displayed = raw
            lastEmitMs = currentEpochMillis()
        }
    }

    return displayed
}
