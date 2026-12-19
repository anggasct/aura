package dev.aura.mobile.security

object QuietHoursPolicy {
    const val DEFAULT_START_MINUTES: Int = 22 * 60
    const val DEFAULT_END_MINUTES: Int = 7 * 60
    private const val MINUTES_PER_DAY: Int = 24 * 60

    fun normalizeMinutes(minutes: Int): Int {
        val m = minutes % MINUTES_PER_DAY
        return if (m < 0) m + MINUTES_PER_DAY else m
    }

    fun isQuietNow(
        nowMinutes: Int,
        startMinutes: Int = DEFAULT_START_MINUTES,
        endMinutes: Int = DEFAULT_END_MINUTES,
        enabled: Boolean = true,
    ): Boolean {
        if (!enabled) return false
        val now = normalizeMinutes(nowMinutes)
        val start = normalizeMinutes(startMinutes)
        val end = normalizeMinutes(endMinutes)
        if (start == end) return false
        return if (start < end) {
            now in start until end
        } else {
            now >= start || now < end
        }
    }

    fun formatMinutes(minutes: Int): String {
        val norm = normalizeMinutes(minutes)
        val h = norm / 60
        val m = norm % 60
        return "${h.toString().padStart(2, '0')}:${m.toString().padStart(2, '0')}"
    }
}
