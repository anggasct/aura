package dev.aura.mobile

import dev.aura.mobile.protocol.SessionSummary
import dev.aura.mobile.ui.state.SessionDateBucket
import dev.aura.mobile.ui.state.groupSessionsByDate
import org.junit.Assert.assertEquals
import org.junit.Test

class SessionGroupingTest {

    @Test
    fun groupsSessionsIntoTodayYesterdayPrevious7DaysAndOlder() {
        // 2026-12-17T12:00:00Z in epoch milliseconds:
        // Days from 1970-01-01 to 2026-12-17 = 20804 days (20804 * 86_400_000L = 1_797_465_600_000L)
        // Let's verify using java.time.Instant in androidUnitTest to be 100% exact.
        val nowMillis = java.time.Instant.parse("2026-12-17T12:00:00Z").toEpochMilli()

        val sessions = listOf(
            SessionSummary(id = "s-today", title = "Today chat", updatedAt = "2026-12-17T08:15:00Z"),
            SessionSummary(id = "s-future-skew", title = "Clock skew", updatedAt = "2026-12-18T00:01:00Z"),
            SessionSummary(id = "s-yesterday", title = "Yesterday chat", updatedAt = "2026-12-16T23:59:59Z"),
            SessionSummary(id = "s-3d", title = "3 days ago", updatedAt = "2026-12-14T10:00:00Z"),
            SessionSummary(id = "s-7d", title = "7 days ago", updatedAt = "2026-12-10T01:00:00Z"),
            SessionSummary(id = "s-8d", title = "8 days ago", updatedAt = "2026-12-09T23:59:00Z"),
            SessionSummary(id = "s-blank", title = "Missing timestamp", updatedAt = "", createdAt = ""),
            SessionSummary(id = "s-invalid", title = "Bad timestamp", updatedAt = "not-a-date"),
            SessionSummary(id = "s-fallback-created", title = "Created today", updatedAt = "", createdAt = "2026-12-17T04:00:00Z"),
        )

        val groups = groupSessionsByDate(sessions, nowMillis)
        assertEquals(4, groups.size)

        assertEquals(SessionDateBucket.TODAY, groups[0].bucket)
        assertEquals(listOf("s-today", "s-future-skew", "s-fallback-created"), groups[0].sessions.map { it.id })

        assertEquals(SessionDateBucket.YESTERDAY, groups[1].bucket)
        assertEquals(listOf("s-yesterday"), groups[1].sessions.map { it.id })

        assertEquals(SessionDateBucket.PREVIOUS_7_DAYS, groups[2].bucket)
        assertEquals(listOf("s-3d", "s-7d"), groups[2].sessions.map { it.id })

        assertEquals(SessionDateBucket.OLDER, groups[3].bucket)
        assertEquals(listOf("s-8d", "s-blank", "s-invalid"), groups[3].sessions.map { it.id })
    }

    @Test
    fun handlesLeapYearMonthBoundary() {
        val nowMillis = java.time.Instant.parse("2024-03-01T09:00:00Z").toEpochMilli()
        val sessions = listOf(
            SessionSummary(id = "leap-yesterday", updatedAt = "2024-02-29T18:00:00Z"),
            SessionSummary(id = "feb-28", updatedAt = "2024-02-28T18:00:00Z"),
            SessionSummary(id = "invalid-feb-30", updatedAt = "2024-02-30T10:00:00Z"),
        )

        val groups = groupSessionsByDate(sessions, nowMillis)
        assertEquals(3, groups.size)
        assertEquals(SessionDateBucket.YESTERDAY, groups[0].bucket)
        assertEquals(listOf("leap-yesterday"), groups[0].sessions.map { it.id })
        assertEquals(SessionDateBucket.PREVIOUS_7_DAYS, groups[1].bucket)
        assertEquals(listOf("feb-28"), groups[1].sessions.map { it.id })
        assertEquals(SessionDateBucket.OLDER, groups[2].bucket)
        assertEquals(listOf("invalid-feb-30"), groups[2].sessions.map { it.id })
    }
}
