package dev.aura.mobile.ui.state

import dev.aura.mobile.protocol.ProjectSummary
import dev.aura.mobile.protocol.SessionSummary
import dev.aura.mobile.ui.components.localTimezoneOffsetMillis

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
private const val MILLIS_PER_HOUR = 3_600_000L
private const val MILLIS_PER_MINUTE = 60_000L
private const val MILLIS_PER_SECOND = 1_000L

fun groupSessionsByDate(
    sessions: List<SessionSummary>,
    nowEpochMillis: Long,
    timezoneOffsetProvider: (Long) -> Long = ::localTimezoneOffsetMillis,
): List<SessionGroup> = groupSessionsByTimestamp(
    sessions = sessions,
    nowEpochMillis = nowEpochMillis,
    timestampSelector = { it.updatedAt.ifBlank { it.createdAt } },
    timezoneOffsetProvider = timezoneOffsetProvider,
)

enum class SessionDrawerGroupingMode(val label: String) {
    ALL("All"),
    BY_PROJECT("By Project"),
}

const val PROJECT_FILTER_ALL: String = "all"
const val PROJECT_FILTER_GENERAL: String = "general"

fun defaultDrawerGroupingMode(projects: List<ProjectSummary>): SessionDrawerGroupingMode =
    if (projects.any { !it.archived }) SessionDrawerGroupingMode.BY_PROJECT else SessionDrawerGroupingMode.ALL

enum class SessionDrawerViewMode(val label: String) {
    ALL("All"),
    ACTIVE("Active"),
}

enum class SessionDrawerSortMode(val label: String, val chipLabel: String) {
    RECENT("Recent Activity", "Recent"),
    CREATED("Date Created", "Created"),
}

data class DrawerSessionSection(
    val key: String,
    val label: String,
    val sessions: List<SessionSummary>,
    val isLiveActive: Boolean = false,
    val projectId: String? = null,
    val isGeneral: Boolean = false,
    val isCollapsible: Boolean = false,
    val project: ProjectSummary? = null,
)

fun filterSessionsByProjectFilter(
    sessions: List<SessionSummary>,
    selectedProjectFilter: String,
): List<SessionSummary> = when (selectedProjectFilter) {
    PROJECT_FILTER_ALL, "" -> sessions
    PROJECT_FILTER_GENERAL -> sessions.filter { it.projectId.isNullOrBlank() }
    else -> sessions.filter { it.projectId == selectedProjectFilter }
}

fun availableDrawerChannels(sessions: List<SessionSummary>): List<Pair<String, String>> {
    val present = linkedSetOf<String>()
    sessions.forEach { s ->
        present.add(s.origin.ifBlank { "app" }.lowercase())
    }
    val preferred = listOf("app", "discord", "telegram", "email", "http", "terminal")
    return buildList {
        add("all" to "All")
        for (key in preferred) {
            if (key in present) {
                add(key to key.replaceFirstChar { it.uppercase() })
                present.remove(key)
            }
        }
        for (extra in present.sorted()) {
            add(extra to extra.replaceFirstChar { it.uppercase() })
        }
    }
}

fun buildDrawerSessionSections(
    sessions: List<SessionSummary>,
    viewMode: SessionDrawerViewMode = SessionDrawerViewMode.ALL,
    sortMode: SessionDrawerSortMode = SessionDrawerSortMode.RECENT,
    nowEpochMillis: Long,
    activeSessionId: String,
    runningTurnSessionIds: Set<String>,
    pendingActionSessionIds: Set<String>,
    timezoneOffsetProvider: (Long) -> Long = ::localTimezoneOffsetMillis,
    groupingMode: SessionDrawerGroupingMode = SessionDrawerGroupingMode.ALL,
    projects: List<ProjectSummary> = emptyList(),
    selectedProjectFilter: String = PROJECT_FILTER_ALL,
    includeEmptyProjects: Boolean = false,
): List<DrawerSessionSection> {
    val scopedSessions = filterSessionsByProjectFilter(sessions, selectedProjectFilter)
    val activeProjects = sortProjectsForDisplay(projects.filter { !it.archived })

    val timestampSelector: (SessionSummary) -> String = when (sortMode) {
        SessionDrawerSortMode.RECENT -> { s -> s.updatedAt.ifBlank { s.createdAt } }
        SessionDrawerSortMode.CREATED -> { s -> s.createdAt.ifBlank { s.updatedAt } }
    }

    if (viewMode == SessionDrawerViewMode.ACTIVE) {
        if (scopedSessions.isEmpty()) return emptyList()
        val activeIds = buildSet {
            addAll(runningTurnSessionIds)
            addAll(pendingActionSessionIds)
            if (activeSessionId.isNotBlank()) add(activeSessionId)
        }
        val activeSessions = scopedSessions
            .filter { it.id in activeIds }
            .sortedWith(
                compareBy<SessionSummary> { session ->
                    when {
                        session.id in runningTurnSessionIds -> 0
                        session.id in pendingActionSessionIds -> 1
                        session.id == activeSessionId -> 2
                        else -> 3
                    }
                }
                    .thenByDescending(timestampSelector)
                    .thenByDescending { it.id },
            )
        return if (activeSessions.isEmpty()) {
            emptyList()
        } else {
            listOf(
                DrawerSessionSection(
                    key = "active:filtered",
                    label = "ACTIVE NOW",
                    sessions = activeSessions,
                    isLiveActive = true,
                ),
            )
        }
    }

    val livePinnedIds = runningTurnSessionIds + pendingActionSessionIds
    val (liveSessionsRaw, restSessionsRaw) = scopedSessions.partition { it.id in livePinnedIds }
    val sections = mutableListOf<DrawerSessionSection>()

    if (liveSessionsRaw.isNotEmpty()) {
        val liveOrdered = liveSessionsRaw.sortedWith(
            compareBy<SessionSummary> { session ->
                if (session.id in runningTurnSessionIds) 0 else 1
            }
                .thenByDescending(timestampSelector)
                .thenByDescending { it.id },
        )
        sections.add(
            DrawerSessionSection(
                key = "active:now",
                label = "ACTIVE NOW",
                sessions = liveOrdered,
                isLiveActive = true,
            ),
        )
    }

    if (groupingMode == SessionDrawerGroupingMode.BY_PROJECT && selectedProjectFilter == PROJECT_FILTER_ALL) {
        val sessionsByProjectId = restSessionsRaw
            .filter { !it.projectId.isNullOrBlank() }
            .groupBy { it.projectId.orEmpty() }
            .mapValues { (_, list) ->
                list.sortedWith(
                    compareByDescending(timestampSelector)
                        .thenByDescending { it.id },
                )
            }
        val generalSessions = restSessionsRaw
            .filter { it.projectId.isNullOrBlank() }
            .sortedWith(
                compareByDescending(timestampSelector)
                    .thenByDescending { it.id },
            )

        val knownIds = activeProjects.map { it.id }.toSet()
        val orderedProjects = activeProjects.sortedWith(
            compareByDescending<ProjectSummary> { it.pinned }
                .thenByDescending { proj ->
                    val latestFromSessions = sessionsByProjectId[proj.id]?.firstOrNull()?.let(timestampSelector).orEmpty()
                    val fromProject = proj.lastSessionAt?.takeIf { it.isNotBlank() } ?: proj.updatedAt
                    maxOf(latestFromSessions, fromProject)
                }
                .thenBy { it.name.lowercase() }
                .thenBy { it.id },
        )

        orderedProjects.forEach { proj ->
            val groupSessions = sessionsByProjectId[proj.id].orEmpty()
            if (groupSessions.isNotEmpty() || includeEmptyProjects) {
                sections.add(
                    DrawerSessionSection(
                        key = "project:${proj.id}",
                        label = proj.name.ifBlank { proj.slug.ifBlank { "Project" } },
                        sessions = groupSessions,
                        isLiveActive = false,
                        projectId = proj.id,
                        isGeneral = false,
                        isCollapsible = true,
                        project = proj,
                    ),
                )
            }
        }

        val orphanProjectIds = sessionsByProjectId.keys.filter { it !in knownIds }.sorted()
        orphanProjectIds.forEach { pid ->
            val groupSessions = sessionsByProjectId[pid].orEmpty()
            val sample = groupSessions.firstOrNull()
            val label = sample?.projectName?.takeIf { it.isNotBlank() }
                ?: sample?.projectSlug?.takeIf { it.isNotBlank() }
                ?: "Project"
            sections.add(
                DrawerSessionSection(
                    key = "project:$pid",
                    label = label,
                    sessions = groupSessions,
                    isLiveActive = false,
                    projectId = pid,
                    isGeneral = false,
                    isCollapsible = true,
                    project = null,
                ),
            )
        }

        if (generalSessions.isNotEmpty() || includeEmptyProjects) {
            sections.add(
                DrawerSessionSection(
                    key = "project:general",
                    label = "General",
                    sessions = generalSessions,
                    isLiveActive = false,
                    projectId = null,
                    isGeneral = true,
                    isCollapsible = true,
                    project = null,
                ),
            )
        }
        return sections
    }

    if (restSessionsRaw.isNotEmpty()) {
        val ordered = restSessionsRaw.sortedWith(
            compareByDescending(timestampSelector)
                .thenByDescending { it.id },
        )
        val keyPrefix = if (sortMode == SessionDrawerSortMode.CREATED) "created" else "recent"
        groupSessionsByTimestamp(
            sessions = ordered,
            nowEpochMillis = nowEpochMillis,
            timestampSelector = timestampSelector,
            timezoneOffsetProvider = timezoneOffsetProvider,
        ).forEach { group ->
            sections.add(
                DrawerSessionSection(
                    key = "$keyPrefix:${group.bucket.name}",
                    label = group.bucket.label,
                    sessions = group.sessions,
                    isLiveActive = false,
                ),
            )
        }
    }

    return sections
}

private fun groupSessionsByTimestamp(
    sessions: List<SessionSummary>,
    nowEpochMillis: Long,
    timestampSelector: (SessionSummary) -> String,
    timezoneOffsetProvider: (Long) -> Long,
): List<SessionGroup> {
    if (sessions.isEmpty()) return emptyList()
    val todayLocalDay = floorDiv(nowEpochMillis + timezoneOffsetProvider(nowEpochMillis), MILLIS_PER_DAY)
    val buckets = linkedMapOf<SessionDateBucket, MutableList<SessionSummary>>(
        SessionDateBucket.TODAY to mutableListOf(),
        SessionDateBucket.YESTERDAY to mutableListOf(),
        SessionDateBucket.PREVIOUS_7_DAYS to mutableListOf(),
        SessionDateBucket.OLDER to mutableListOf(),
    )
    sessions.forEach { session ->
        val rawTs = timestampSelector(session)
        val bucket = classifyIsoDateBucket(rawTs, todayLocalDay, timezoneOffsetProvider)
        buckets.getValue(bucket).add(session)
    }
    return buckets.entries
        .filter { it.value.isNotEmpty() }
        .map { SessionGroup(bucket = it.key, sessions = it.value) }
}

internal fun classifyIsoDateBucket(
    isoTimestamp: String,
    todayLocalDay: Long,
    timezoneOffsetProvider: (Long) -> Long = { 0L },
): SessionDateBucket {
    val epochMillis = parseIsoEpochMillis(isoTimestamp)
    val localDay = if (epochMillis != null) {
        floorDiv(epochMillis + timezoneOffsetProvider(epochMillis), MILLIS_PER_DAY)
    } else {
        parseIsoUtcEpochDay(isoTimestamp) ?: return SessionDateBucket.OLDER
    }
    val diff = todayLocalDay - localDay
    return when {
        diff <= 0L -> SessionDateBucket.TODAY
        diff == 1L -> SessionDateBucket.YESTERDAY
        diff in 2L..7L -> SessionDateBucket.PREVIOUS_7_DAYS
        else -> SessionDateBucket.OLDER
    }
}

internal fun parseIsoEpochMillis(isoTimestamp: String): Long? {
    val trimmed = isoTimestamp.trim()
    if (trimmed.length < 19) return null
    val epochDay = parseIsoUtcEpochDay(trimmed) ?: return null
    val sep = trimmed[10]
    if (sep != 'T' && sep != 't' && sep != ' ') return null
    if (trimmed[13] != ':' || trimmed[16] != ':') return null
    val hour = trimmed.substring(11, 13).toIntOrNull() ?: return null
    val minute = trimmed.substring(14, 16).toIntOrNull() ?: return null
    val second = trimmed.substring(17, 19).toIntOrNull() ?: return null
    if (hour !in 0..23 || minute !in 0..59 || second !in 0..59) return null

    var idx = 19
    var millis = 0L
    if (idx < trimmed.length && (trimmed[idx] == '.' || trimmed[idx] == ',')) {
        idx++
        val start = idx
        while (idx < trimmed.length && trimmed[idx].isDigit()) {
            idx++
        }
        val frac = trimmed.substring(start, idx)
        if (frac.isNotEmpty()) {
            val padded = (frac + "000").substring(0, 3)
            millis = padded.toLongOrNull() ?: return null
        }
    }

    val tzOffsetMillis = when {
        idx >= trimmed.length -> 0L
        trimmed[idx] == 'Z' || trimmed[idx] == 'z' -> {
            if (idx != trimmed.lastIndex) return null
            0L
        }
        trimmed[idx] == '+' || trimmed[idx] == '-' -> {
            val sign = if (trimmed[idx] == '+') 1L else -1L
            val tzPart = trimmed.substring(idx + 1)
            val tzHour: Int
            val tzMin: Int
            when {
                tzPart.length == 5 && tzPart[2] == ':' -> {
                    tzHour = tzPart.substring(0, 2).toIntOrNull() ?: return null
                    tzMin = tzPart.substring(3, 5).toIntOrNull() ?: return null
                }
                tzPart.length == 4 -> {
                    tzHour = tzPart.substring(0, 2).toIntOrNull() ?: return null
                    tzMin = tzPart.substring(2, 4).toIntOrNull() ?: return null
                }
                tzPart.length == 2 -> {
                    tzHour = tzPart.toIntOrNull() ?: return null
                    tzMin = 0
                }
                else -> return null
            }
            if (tzHour !in 0..23 || tzMin !in 0..59) return null
            sign * (tzHour * MILLIS_PER_HOUR + tzMin * MILLIS_PER_MINUTE)
        }
        else -> return null
    }

    val utcBase = epochDay * MILLIS_PER_DAY +
        hour * MILLIS_PER_HOUR +
        minute * MILLIS_PER_MINUTE +
        second * MILLIS_PER_SECOND +
        millis
    return utcBase - tzOffsetMillis
}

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
