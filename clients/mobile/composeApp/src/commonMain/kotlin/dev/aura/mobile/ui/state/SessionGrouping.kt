package dev.aura.mobile.ui.state

import dev.aura.mobile.protocol.SessionSummary

enum class SessionDateBucket(val label: String) {
    TODAY("Today"),
    YESTERDAY("Yesterday"),
    PREVIOUS_7_DAYS("Previous 7 days"),
    OLDER("Older"),
}

data class SessionGroup(
    val bucket: SessionDateBucket,
    val sessions: List<SessionSummary>,
)

private const val MILLIS_PER_DAY = 86_400_000L

fun groupSessionsByDate(
    sessions: List<SessionSummary>,
    nowEpochMillis: Long,
): List<SessionGroup> {
    if (sessions.isEmpty()) return emptyList()
    val todayEpochDay = floorDiv(nowEpochMillis, MILLIS_PER_DAY)
    val buckets = linkedMapOf<SessionDateBucket, MutableList<SessionSummary>>(
        SessionDateBucket.TODAY to mutableListOf(),
        SessionDateBucket.YESTERDAY to mutableListOf(),
        SessionDateBucket.PREVIOUS_7_DAYS to mutableListOf(),
        SessionDateBucket.OLDER to mutableListOf(),
    )
    sessions.forEach { session ->
        val rawTs = session.updatedAt.ifBlank { session.createdAt }
        val bucket = classifyIsoDateBucket(rawTs, todayEpochDay)
        buckets.getValue(bucket).add(session)
    }
    return buckets.entries
        .filter { it.value.isNotEmpty() }
        .map { SessionGroup(bucket = it.key, sessions = it.value) }
}

internal fun classifyIsoDateBucket(
    isoTimestamp: String,
    todayEpochDay: Long,
): SessionDateBucket {
    val epochDay = parseIsoUtcEpochDay(isoTimestamp) ?: return SessionDateBucket.OLDER
    val diff = todayEpochDay - epochDay
    return when {
        diff <= 0L -> SessionDateBucket.TODAY
        diff == 1L -> SessionDateBucket.YESTERDAY
        diff in 2L..7L -> SessionDateBucket.PREVIOUS_7_DAYS
        else -> SessionDateBucket.OLDER
    }
}

/**
 * Parses an ISO-8601 date prefix (`YYYY-MM-DD...`) into UTC days since 1970-01-01.
 * Pure Kotlin (no java.time) for full KMP compatibility.
 */
internal fun parseIsoUtcEpochDay(isoTimestamp: String): Long? {
    val trimmed = isoTimestamp.trim()
    if (trimmed.length < 10) return null
    if (trimmed[4] != '-' || trimmed[7] != '-') return null
    val year = trimmed.substring(0, 4).toIntOrNull() ?: return null
    val month = trimmed.substring(5, 7).toIntOrNull() ?: return null
    val day = trimmed.substring(8, 10).toIntOrNull() ?: return null
    if (month !in 1..12) return null
    val maxDay = daysInMonth(year, month)
    if (day !in 1..maxDay) return null
    return civilToEpochDay(year, month, day)
}

private fun isLeapYear(year: Int): Boolean =
    (year % 4 == 0 && year % 100 != 0) || (year % 400 == 0)

private fun daysInMonth(year: Int, month: Int): Int = when (month) {
    1, 3, 5, 7, 8, 10, 12 -> 31
    4, 6, 9, 11 -> 30
    2 -> if (isLeapYear(year)) 29 else 28
    else -> 0
}

/**
 * Howard Hinnant's civil-date-to-days algorithm (exact for proleptic Gregorian calendar).
 */
private fun civilToEpochDay(year: Int, month: Int, day: Int): Long {
    val y = (if (month <= 2) year - 1 else year).toLong()
    val era = if (y >= 0L) y / 400L else (y - 399L) / 400L
    val yoe = y - era * 400L
    val m = month.toLong()
    val doy = (153L * (m + if (m > 2L) -3L else 9L) + 2L) / 5L + day.toLong() - 1L
    val doe = yoe * 365L + yoe / 4L - yoe / 100L + doy
    return era * 146097L + doe - 719468L
}

private fun floorDiv(a: Long, b: Long): Long {
    var q = a / b
    if ((a xor b) < 0L && q * b != a) {
        q--
    }
    return q
}
