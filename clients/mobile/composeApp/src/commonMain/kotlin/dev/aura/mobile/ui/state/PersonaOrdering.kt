package dev.aura.mobile.ui.state

import dev.aura.mobile.protocol.PersonaSummary
import dev.aura.mobile.protocol.SessionSummary

fun defaultPersonaDisplayName(id: String): String {
    val clean = id.trim()
    if (clean.isEmpty() || clean.equals("main", ignoreCase = true)) {
        return "Aura"
    }
    return clean.replaceFirstChar { it.uppercase() }
}

fun PersonaSummary.displayName(): String =
    name.trim().ifEmpty { defaultPersonaDisplayName(id) }

fun PersonaSummary.monogramLetter(): String =
    displayName().firstOrNull { it.isLetterOrDigit() }?.uppercaseChar()?.toString() ?: "A"

fun synthesizeFallbackPersonas(
    sessions: List<SessionSummary>,
    activePersona: String = "main",
): List<PersonaSummary> {
    val seen = LinkedHashMap<String, PersonaSummary>()
    fun addId(rawId: String) {
        val clean = rawId.trim()
        if (clean.isEmpty()) return
        val key = clean.lowercase()
        if (!seen.containsKey(key)) {
            seen[key] = PersonaSummary(
                id = clean,
                name = defaultPersonaDisplayName(clean),
                isDefault = key == "main",
            )
        }
    }
    addId("main")
    addId(activePersona)
    sessions.forEach { addId(it.agentId) }
    return seen.values.toList()
}

fun normalizeServerPersonas(
    personas: List<PersonaSummary>,
    defaultAgentId: String,
    sessions: List<SessionSummary>,
    activePersona: String,
): List<PersonaSummary> {
    if (personas.isEmpty()) {
        return synthesizeFallbackPersonas(sessions, activePersona)
    }
    val hasExplicitDefault = personas.any { it.isDefault }
    val normalizedDefaultId = defaultAgentId.trim().ifEmpty { "main" }
    val deduped = LinkedHashMap<String, PersonaSummary>()
    for (p in personas) {
        val cleanId = p.id.trim()
        if (cleanId.isEmpty()) continue
        val key = cleanId.lowercase()
        if (!deduped.containsKey(key)) {
            val isDefault = if (hasExplicitDefault) {
                p.isDefault
            } else {
                cleanId.equals(normalizedDefaultId, ignoreCase = true)
            }
            deduped[key] = p.copy(
                id = cleanId,
                name = p.name.trim(),
                description = p.description.trim(),
                isDefault = isDefault,
            )
        }
    }
    return if (deduped.isEmpty()) {
        synthesizeFallbackPersonas(sessions, activePersona)
    } else {
        deduped.values.toList()
    }
}

fun recordRecentPersona(
    recentPersonaIds: List<String>,
    agentId: String,
    maxSize: Int = 16,
): List<String> {
    val clean = agentId.trim()
    if (clean.isEmpty()) return recentPersonaIds
    val filtered = recentPersonaIds.filterNot { it.equals(clean, ignoreCase = true) }
    return (listOf(clean) + filtered).take(maxSize)
}

fun orderPersonas(
    personas: List<PersonaSummary>,
    recentPersonaIds: List<String>,
): List<PersonaSummary> {
    val deduped = LinkedHashMap<String, PersonaSummary>()
    for (p in personas) {
        val key = p.id.trim().lowercase()
        if (key.isNotEmpty() && !deduped.containsKey(key)) {
            deduped[key] = p
        }
    }
    val recentRank = HashMap<String, Int>()
    recentPersonaIds.forEachIndexed { idx, id ->
        val key = id.trim().lowercase()
        if (key.isNotEmpty() && !recentRank.containsKey(key)) {
            recentRank[key] = idx
        }
    }
    return deduped.values.sortedWith(
        compareBy<PersonaSummary>(
            { if (it.isDefault) 0 else 1 },
            { recentRank[it.id.trim().lowercase()] ?: Int.MAX_VALUE },
            { it.displayName().lowercase() },
            { it.id.trim().lowercase() },
        ),
    )
}

fun visibleChatPersonas(
    personas: List<PersonaSummary>,
    activePersona: String = "main",
    sessions: List<SessionSummary> = emptyList(),
): List<PersonaSummary> {
    val sessionIds = sessions.mapNotNull { it.agentId.trim().lowercase().takeIf(String::isNotEmpty) }.toSet()
    val activeKey = activePersona.trim().lowercase()
    return personas.filter { p ->
        if (!p.enabled) return@filter false
        val key = p.id.trim().lowercase()
        p.isDefault ||
            key == "main" ||
            (activeKey.isNotEmpty() && key == activeKey) ||
            key in sessionIds ||
            p.showInChat
    }
}

fun filterPersonas(
    personas: List<PersonaSummary>,
    query: String,
): List<PersonaSummary> {
    val q = query.trim().lowercase()
    if (q.isEmpty()) return personas
    return personas.filter { p ->
        p.displayName().lowercase().contains(q) ||
            p.id.lowercase().contains(q) ||
            p.description.lowercase().contains(q)
    }
}
