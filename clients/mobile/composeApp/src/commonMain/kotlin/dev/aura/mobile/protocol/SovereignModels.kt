package dev.aura.mobile.protocol

import dev.aura.mobile.crypto.ActionReceiptPayload
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.booleanOrNull
import kotlinx.serialization.json.buildJsonArray
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.doubleOrNull
import kotlinx.serialization.json.intOrNull
import kotlinx.serialization.json.longOrNull
import kotlinx.serialization.json.put

@Serializable
data class MemoryGraphRelationItem(
    val id: String = "",
    val subject: String = "",
    val predicate: String = "",
    val objectName: String = "",
    val confidence: Double = 0.0,
    val validFrom: String = "",
    val validUntil: String = "",
    val supersededBy: String = "",
    val tainted: Boolean = false,
)

@Serializable
data class MemoryGraphEntityItem(
    val id: String = "",
    val name: String = "",
    val kind: String = "",
    val summary: String = "",
    val tainted: Boolean = false,
    val relations: List<MemoryGraphRelationItem> = emptyList(),
)

@Serializable
data class MemoryConsolidateResult(
    val status: String = "",
    val documentsScanned: Int = 0,
    val entitiesUpserted: Int = 0,
    val relationsUpserted: Int = 0,
    val message: String = "",
)

@Serializable
data class MemoryPlaybookItem(
    val id: String = "",
    val title: String = "",
    val status: String = "quarantined",
    val triggerPattern: String = "",
    val steps: List<String> = emptyList(),
    val sourceSessionCount: Int = 0,
    val benchmarkRunId: String = "",
    val tainted: Boolean = false,
    val updatedAt: String = "",
)

@Serializable
data class ArchiveTombstoneReceipt(
    val seq: Long = 0L,
    val targetKind: String = "",
    val targetId: String = "",
    val entrySha256: String = "",
    val sigAlg: String = "",
    val signerKeyId: String = "",
    val createdAt: String = "",
)

@Serializable
data class ConstitutionQuietWindow(
    val startHhmm: String = "",
    val endHhmm: String = "",
    val timezone: String = "",
)

@Serializable
data class ConstitutionConstraintsView(
    val maxTxUsd: Double = 0.0,
    val maxDailySpendUsd: Double = 0.0,
    val forbiddenDomains: List<String> = emptyList(),
    val forbiddenRecipients: List<String> = emptyList(),
    val quietWindows: List<ConstitutionQuietWindow> = emptyList(),
    val immutableL0Classes: List<String> = emptyList(),
    val neverCrossCircle: Boolean = true,
    val l1MinCleanRuns: Int = 0,
    val l2MinCleanRuns: Int = 0,
    val notes: String = "",
)

@Serializable
data class EstatePolicyView(
    val constitutionVersion: Int = 0,
    val thresholdK: Int = 0,
    val totalN: Int = 0,
    val deadManWindowDays: Int = 0,
    val deadManState: String = "idle",
    val lastCheckinAt: String = "",
    val graceStartedAt: String = "",
    val challengeNonce: String = "",
    val preserveCircles: List<String> = emptyList(),
    val shredCircles: List<String> = emptyList(),
    val postMortemSimulation: String = "forbid",
    val policySha256: String = "",
)

@Serializable
data class AccessCircleItem(
    val circle: String = "",
    val members: List<String> = emptyList(),
    val resourceCount: Int = 0,
    val defaultClosed: Boolean = false,
)

@Serializable
data class ConstitutionStatusView(
    val ownerId: String = "",
    val version: Int = 0,
    val documentSha256: String = "",
    val prevVersionSha256: String = "",
    val sigAlg: String = "",
    val signerKeyId: String = "",
    val halted: Boolean = false,
    val haltEventId: String = "",
    val challengeNonce: String = "",
    val createdAt: String = "",
    val constraints: ConstitutionConstraintsView = ConstitutionConstraintsView(),
    val circles: List<AccessCircleItem> = emptyList(),
    val estate: EstatePolicyView? = null,
)

@Serializable
data class TrustLadderRowItem(
    val operationClass: String = "",
    val storedLevel: String = "L0",
    val effectiveLevel: String = "L0",
    val constitutionVersion: Int = 0,
    val cleanRuns: Int = 0,
    val violationCount: Int = 0,
    val promotedAt: String = "",
    val signatureValid: Boolean = true,
    val permanentlyPinnedL0: Boolean = false,
)

@Serializable
data class DelegationGrantItem(
    val id: String = "",
    val parentGrantId: String = "",
    val depth: Int = 0,
    val actorId: String = "",
    val audience: String = "",
    val scopes: List<String> = emptyList(),
    val taskId: String = "",
    val tainted: Boolean = false,
    val useCount: Int = 0,
    val maxUses: Int = 0,
    val expiresAt: String = "",
    val revoked: Boolean = false,
)

@Serializable
data class AmbientActuatorItem(
    val actuatorId: String = "",
    val hazardClass: String = "informational",
    val osPermissionGranted: Boolean = true,
    val supportedActions: List<String> = emptyList(),
)

@Serializable
data class AmbientPreconditionSpec(
    val name: String = "",
    @SerialName("source_node_id") val sourceNodeId: String = "",
    @SerialName("expected_state") val expectedState: String = "",
    @SerialName("actual_state") val actualState: String = "",
    val verified: Boolean = true,
    @SerialName("verified_at") val verifiedAt: String = "",
)

@Serializable
data class AmbientActuationSpec(
    @SerialName("actuator_id") val actuatorId: String = "",
    val action: String = "",
    val preconditions: List<AmbientPreconditionSpec> = emptyList(),
)

@Serializable
data class AmbientRuleUpsertSpec(
    @SerialName("node_filter_ids") val nodeFilterIds: List<String> = emptyList(),
    @SerialName("target_node_id") val targetNodeId: String = "",
    @SerialName("actuator_id") val actuatorId: String = "",
    val action: String = "",
    val message: String = "",
    val priority: String = "",
    val prompt: String = "",
    @SerialName("cooldown_seconds") val cooldownSeconds: Int = 60,
)

@Serializable
data class AmbientNodeItem(
    val nodeId: String = "",
    val displayName: String = "",
    val nodeClass: String = "mobile",
    val pubkeyAlg: String = "",
    val capabilitiesSha256: String = "",
    val status: String = "pending",
    val ownerApproved: Boolean = false,
    val osPermissionGranted: Boolean = false,
    val online: Boolean = false,
    val lastSeenAt: String = "",
    val hazardClasses: List<String> = emptyList(),
    val actuators: List<AmbientActuatorItem> = emptyList(),
)

@Serializable
data class AmbientRuleItem(
    val id: String = "",
    val name: String = "",
    val triggerEvent: String = "",
    val actionKind: String = "noop",
    val targetNodeId: String = "",
    val actuatorId: String = "",
    val action: String = "",
    val hazardClass: String = "informational",
    val cooldownSeconds: Int = 0,
    val enabled: Boolean = true,
)

@Serializable
data class PrivacyPersonaStatusItem(
    val personaId: String = "",
    val effectiveMode: String = "hybrid",
    val egressZone: String = "cloud",
)

@Serializable
data class PrivacyStatusView(
    val localModelHealthy: Boolean = false,
    val localModelName: String = "",
    val egressScrubEnabled: Boolean = false,
    val localNerEnabled: Boolean = false,
    val scrubbedReplacementsTotal: Long = 0L,
    val replacementCounts: Map<String, Long> = emptyMap(),
    val egressZones: Map<String, String> = emptyMap(),
    val personas: List<PrivacyPersonaStatusItem> = emptyList(),
)

@Serializable
data class PrivacyScrubTestResult(
    val scrubbedText: String = "",
    val replacementCount: Int = 0,
    val classesDetected: List<String> = emptyList(),
)

@Serializable
data class MeshPeerItem(
    val nodeId: String = "",
    val displayName: String = "",
    val role: String = "standby",
    val sigAlg: String = "",
    val kemAlg: String = "",
    val status: String = "pending",
    val lastSyncAt: String = "",
    val pubkeyFingerprint: String = "",
    val pubkeySigB64: String = "",
    val pubkeyKemB64: String = "",
    val endpoint: String = "",
)

@Serializable
data class MeshStatusView(
    val enabled: Boolean = true,
    val localNodeId: String = "",
    val localRole: String = "mobile_edge",
    val relayGroupId: String = "",
    val leaderNodeId: String = "",
    val fencingEpoch: Long = 0L,
    val leaseExpiresAt: String = "",
    val keyEpoch: Long = 0L,
    val cryptoSuite: String = "",
    val syncLagEntries: Long = 0L,
    val relayConfigured: Boolean = false,
    val relayReachable: Boolean = false,
    val withholdingSuspected: Boolean = false,
    val peers: List<MeshPeerItem> = emptyList(),
)

@Serializable
data class EdgeTriageResultFrame(
    @SerialName("event_id") val eventId: String,
    @SerialName("device_id") val deviceId: String,
    @SerialName("occurred_at") val occurredAt: String,
    @SerialName("intent_class") val intentClass: String,
    val confidence: Double,
    @SerialName("summary_redacted") val summaryRedacted: String,
    @SerialName("local_model_id") val localModelId: String,
    @SerialName("sig_alg") val sigAlg: String,
    @SerialName("signature_b64") val signatureB64: String,
)

object SovereignParsers {
    private val PERMANENTLY_L0_CLASSES = setOf(
        "destructive",
        "trust_grant",
        "category:purchase",
        "category:outbound_call",
        "tainted_sink",
    )

    fun parseGraphSearch(data: JsonElement?): List<MemoryGraphEntityItem> {
        val entityObjects = extractArray(data, "entities", "rows", "items").mapNotNull { it as? JsonObject }
        val entityNamesById = buildMap {
            entityObjects.forEach { obj ->
                val id = obj.str("id", "entity_id")
                val name = obj.str("name", "canonical_name", "label")
                if (id.isNotBlank() && name.isNotBlank()) {
                    put(id, name)
                }
            }
        }
        fun parseRelation(r: JsonObject): MemoryGraphRelationItem {
            val subjectId = r.str("subject_entity_id")
            val objectId = r.str("object_entity_id")
            val subject = r.str("subject", "subject_name", "source")
                .ifBlank { entityNamesById[subjectId].orEmpty() }
                .ifBlank { subjectId }
            val objectName = r.str("object", "object_name", "object_literal", "target")
                .ifBlank { entityNamesById[objectId].orEmpty() }
                .ifBlank { objectId }
            return MemoryGraphRelationItem(
                id = r.str("id"),
                subject = subject,
                predicate = r.str("predicate", "relation"),
                objectName = objectName,
                confidence = r.dbl("confidence"),
                validFrom = r.str("valid_from"),
                validUntil = r.str("valid_until"),
                supersededBy = r.str("superseded_by"),
                tainted = r.taintedFlag(),
            )
        }
        val topLevelRelationsByEntity = mutableMapOf<String, MutableList<MemoryGraphRelationItem>>()
        val topLevelRelations = (data as? JsonObject)
            ?.let { extractArray(it["relations"], "relations", "edges") }
            .orEmpty()
            .mapNotNull { it as? JsonObject }
        topLevelRelations.forEach { r ->
            val parsed = parseRelation(r)
            val subjectId = r.str("subject_entity_id")
            val objectId = r.str("object_entity_id")
            if (subjectId.isNotBlank()) {
                topLevelRelationsByEntity.getOrPut(subjectId) { mutableListOf() }.add(parsed)
            }
            if (objectId.isNotBlank() && objectId != subjectId) {
                topLevelRelationsByEntity.getOrPut(objectId) { mutableListOf() }.add(parsed)
            }
        }
        return entityObjects.map { obj ->
            val entityId = obj.str("id", "entity_id")
            val nestedRels = extractArray(obj["relations"], "relations", "edges").mapNotNull { rElem ->
                (rElem as? JsonObject)?.let(::parseRelation)
            }
            val joinedRels = topLevelRelationsByEntity[entityId].orEmpty()
            val mergedRels = buildList {
                val seen = mutableSetOf<String>()
                (nestedRels + joinedRels).forEach { rel ->
                    val dedupeKey = rel.id.ifBlank { "${rel.subject}|${rel.predicate}|${rel.objectName}|${rel.validFrom}" }
                    if (seen.add(dedupeKey)) {
                        add(rel)
                    }
                }
            }
            MemoryGraphEntityItem(
                id = entityId,
                name = obj.str("name", "canonical_name", "label"),
                kind = obj.str("kind", "entity_type", "type"),
                summary = obj.str("summary", "description"),
                tainted = obj.taintedFlag(),
                relations = mergedRels,
            )
        }
    }

    fun parseConsolidateResult(data: JsonElement?): MemoryConsolidateResult {
        val obj = data as? JsonObject ?: return MemoryConsolidateResult()
        val budgetPaused = obj.boolVal("budget_paused") ?: false
        val rawStatus = obj.str("status")
        val status = when {
            budgetPaused -> "budget_paused"
            rawStatus.isNotBlank() -> rawStatus
            else -> "completed"
        }
        return MemoryConsolidateResult(
            status = status,
            documentsScanned = obj.intVal("documents_scanned", "docs_scanned", "scanned_documents"),
            entitiesUpserted = obj.intVal("entities_upserted", "entities_created"),
            relationsUpserted = obj.intVal("relations_upserted", "relations_created"),
            message = obj.str("message", "reason", "text"),
        )
    }

    fun parsePlaybooks(data: JsonElement?): List<MemoryPlaybookItem> {
        fun formatStepElement(elem: JsonElement): String? = when (elem) {
            is JsonPrimitive -> elem.content.trim().takeIf { it.isNotEmpty() && it != "null" }
            is JsonObject -> {
                val tool = elem.str("tool")
                val summary = elem.str("summary", "description", "action")
                val expected = elem.str("expected_outcome")
                val base = when {
                    tool.isNotBlank() && summary.isNotBlank() -> "$tool: $summary"
                    summary.isNotBlank() -> summary
                    tool.isNotBlank() -> tool
                    else -> ""
                }
                val full = if (base.isNotBlank() && expected.isNotBlank()) "$base -> $expected" else base
                full.takeIf { it.isNotBlank() }
            }
            else -> null
        }
        fun parseStepList(obj: JsonObject): List<String> {
            val candidates = listOf("step_items", "steps", "steps_detail", "steps_json")
            for (key in candidates) {
                val arr = obj[key] as? JsonArray ?: continue
                val formatted = arr.mapNotNull(::formatStepElement)
                if (formatted.isNotEmpty() || arr.isEmpty()) {
                    return formatted
                }
            }
            return emptyList()
        }
        val rows = extractArray(data, "playbooks", "rows", "items")
        return rows.mapNotNull { elem ->
            val obj = elem as? JsonObject ?: return@mapNotNull null
            MemoryPlaybookItem(
                id = obj.str("id", "playbook_id"),
                title = obj.str("title", "name", "slug").ifBlank { obj.str("trigger_pattern") },
                status = obj.str("status").lowercase().ifBlank { "quarantined" },
                triggerPattern = obj.str("trigger_pattern"),
                steps = parseStepList(obj),
                sourceSessionCount = obj.intVal("source_session_count", "contributing_sessions"),
                benchmarkRunId = obj.str("benchmark_run_id"),
                tainted = obj.taintedFlag(),
                updatedAt = obj.str("updated_at", "created_at"),
            )
        }
    }

    fun parseTombstoneReceipt(data: JsonElement?): ArchiveTombstoneReceipt {
        val obj = data as? JsonObject ?: return ArchiveTombstoneReceipt()
        val receiptObj = (obj["tombstone"] as? JsonObject) ?: obj
        return ArchiveTombstoneReceipt(
            seq = receiptObj.longVal("seq", "tombstone_seq"),
            targetKind = receiptObj.str("target_kind"),
            targetId = receiptObj.str("target_id"),
            entrySha256 = receiptObj.str("entry_sha256", "tombstone_sha256"),
            sigAlg = receiptObj.str("sig_alg"),
            signerKeyId = receiptObj.str("signer_key_id"),
            createdAt = receiptObj.str("created_at"),
        )
    }

    fun parseConstitutionShow(data: JsonElement?): ConstitutionStatusView {
        val obj = data as? JsonObject ?: return ConstitutionStatusView()
        val doc = obj["document"] as? JsonObject
        val spendLimits = doc?.get("spend_limits") as? JsonObject
        val trustThresholds = doc?.get("trust_thresholds") as? JsonObject
        val quietWindows = parseQuietWindows(doc?.get("quiet_windows") ?: doc?.get("no_outbound_windows"))
        val constraints = ConstitutionConstraintsView(
            maxTxUsd = spendLimits?.dbl("max_tx_usd") ?: doc?.dbl("max_tx_usd") ?: 0.0,
            maxDailySpendUsd = spendLimits?.dbl("max_daily_spend_usd") ?: doc?.dbl("max_daily_spend_usd") ?: 0.0,
            forbiddenDomains = doc?.strList("forbidden_domains") ?: emptyList(),
            forbiddenRecipients = doc?.strList("forbidden_recipients") ?: emptyList(),
            quietWindows = quietWindows,
            immutableL0Classes = doc?.strList("immutable_l0_classes") ?: emptyList(),
            neverCrossCircle = doc?.boolVal("never_cross_circle") ?: true,
            l1MinCleanRuns = trustThresholds?.intVal("l1_min_clean_runs") ?: 0,
            l2MinCleanRuns = trustThresholds?.intVal("l2_min_clean_runs") ?: 0,
            notes = doc?.str("notes").orEmpty(),
        )
        val circlesRaw = doc?.get("circles") as? JsonArray
        val circles = circlesRaw?.mapNotNull { ce ->
            val cObj = ce as? JsonObject ?: return@mapNotNull null
            val name = cObj.str("circle", "name")
            AccessCircleItem(
                circle = name,
                members = cObj.strList("members"),
                resourceCount = cObj.intVal("resource_count"),
                defaultClosed = name == "private_self",
            )
        } ?: listOf(
            AccessCircleItem("private_self", emptyList(), 0, defaultClosed = true),
            AccessCircleItem("spouse_family", emptyList(), 0, defaultClosed = false),
            AccessCircleItem("team_business", emptyList(), 0, defaultClosed = false),
            AccessCircleItem("public_legacy", emptyList(), 0, defaultClosed = false),
        )
        val estateObj = obj["estate"] as? JsonObject
        val estate = estateObj?.let { e ->
            EstatePolicyView(
                constitutionVersion = e.intVal("constitution_version"),
                thresholdK = e.intVal("threshold_k"),
                totalN = e.intVal("total_n"),
                deadManWindowDays = e.intVal("dead_man_window_days"),
                deadManState = e.str("dead_man_state").ifBlank { "idle" },
                lastCheckinAt = e.str("last_checkin_at"),
                graceStartedAt = e.str("grace_started_at"),
                challengeNonce = e.str("challenge_nonce"),
                preserveCircles = e.strList("preserve_circles"),
                shredCircles = e.strList("shred_circles"),
                postMortemSimulation = e.str("post_mortem_simulation").ifBlank { "forbid" },
                policySha256 = e.str("policy_sha256"),
            )
        }
        return ConstitutionStatusView(
            ownerId = obj.str("owner_id"),
            version = obj.intVal("version"),
            documentSha256 = obj.str("document_sha256"),
            prevVersionSha256 = obj.str("prev_version_sha256"),
            sigAlg = obj.str("sig_alg"),
            signerKeyId = obj.str("signer_key_id"),
            halted = obj.boolVal("halted") ?: false,
            haltEventId = obj.str("halt_event_id"),
            challengeNonce = obj.str("challenge_nonce"),
            createdAt = obj.str("created_at"),
            constraints = constraints,
            circles = circles,
            estate = estate,
        )
    }

    fun parseConstitutionQuietWindows(element: JsonElement?): List<ConstitutionQuietWindow> = parseQuietWindows(element)

    private fun parseQuietWindows(element: JsonElement?): List<ConstitutionQuietWindow> {
        val arr = element as? JsonArray ?: return emptyList()
        return arr.mapNotNull { item ->
            when (item) {
                is JsonObject -> {
                    val start = item.str("start_hhmm")
                    val end = item.str("end_hhmm")
                    if (start.isBlank() || end.isBlank()) {
                        null
                    } else {
                        ConstitutionQuietWindow(
                            startHhmm = start,
                            endHhmm = end,
                            timezone = item.str("timezone"),
                        )
                    }
                }
                is JsonPrimitive -> {
                    val raw = item.content.trim()
                    val parts = raw.split("-", limit = 2).map { it.trim() }
                    if (parts.size == 2 && parts[0].isNotBlank() && parts[1].isNotBlank()) {
                        ConstitutionQuietWindow(startHhmm = parts[0], endHhmm = parts[1])
                    } else {
                        null
                    }
                }
                else -> null
            }
        }
    }

    fun buildConstitutionSetDocument(
        current: ConstitutionStatusView,
        maxTxUsd: Double,
        maxDailyUsd: Double,
        forbiddenDomains: List<String>,
        quietWindows: List<ConstitutionQuietWindow> = current.constraints.quietWindows,
    ): JsonObject = buildJsonObject {
        put("format_version", "constitution.v1")
        put(
            "spend_limits",
            buildJsonObject {
                put("max_tx_usd", maxTxUsd)
                put("max_daily_spend_usd", maxDailyUsd)
            },
        )
        val cleanDomains = forbiddenDomains.map { it.trim() }.filter { it.isNotEmpty() }
        if (cleanDomains.isNotEmpty()) {
            put("forbidden_domains", buildJsonArray { cleanDomains.forEach { add(JsonPrimitive(it)) } })
        }
        val cleanRecipients = current.constraints.forbiddenRecipients.map { it.trim() }.filter { it.isNotEmpty() }
        if (cleanRecipients.isNotEmpty()) {
            put("forbidden_recipients", buildJsonArray { cleanRecipients.forEach { add(JsonPrimitive(it)) } })
        }
        put("never_cross_circle", current.constraints.neverCrossCircle)
        val validWindows = quietWindows.filter { it.startHhmm.isNotBlank() && it.endHhmm.isNotBlank() }
        if (validWindows.isNotEmpty()) {
            put(
                "quiet_windows",
                buildJsonArray {
                    validWindows.forEach { w ->
                        add(
                            buildJsonObject {
                                put("start_hhmm", w.startHhmm.trim())
                                put("end_hhmm", w.endHhmm.trim())
                                if (w.timezone.isNotBlank()) put("timezone", w.timezone.trim())
                            },
                        )
                    }
                },
            )
        }
        if (current.constraints.l1MinCleanRuns > 0 || current.constraints.l2MinCleanRuns > 0) {
            put(
                "trust_thresholds",
                buildJsonObject {
                    if (current.constraints.l1MinCleanRuns > 0) put("l1_min_clean_runs", current.constraints.l1MinCleanRuns)
                    if (current.constraints.l2MinCleanRuns > 0) put("l2_min_clean_runs", current.constraints.l2MinCleanRuns)
                },
            )
        }
        val configuredCircles = current.circles.filter { it.circle.isNotBlank() && it.members.isNotEmpty() }
        if (configuredCircles.isNotEmpty()) {
            put(
                "circles",
                buildJsonArray {
                    configuredCircles.forEach { c ->
                        add(
                            buildJsonObject {
                                put("circle", c.circle.trim())
                                put("members", buildJsonArray { c.members.filter { it.isNotBlank() }.forEach { add(JsonPrimitive(it.trim())) } })
                            },
                        )
                    }
                },
            )
        }
        if (current.constraints.notes.isNotBlank()) {
            put("notes", current.constraints.notes)
        }
    }

    fun buildDelegationGrantIssueInput(
        actorId: String,
        audience: String,
        scopes: List<String>,
        taskId: String,
        ttl: String = "",
        parentGrantId: String = "",
    ): JsonObject = buildJsonObject {
        put("actor_id", actorId.trim())
        put("audience", audience.trim())
        put(
            "scopes",
            buildJsonArray {
                scopes.map { it.trim() }.filter { it.isNotEmpty() }.forEach { add(JsonPrimitive(it)) }
            },
        )
        put("task_id", taskId.trim())
        if (parentGrantId.isNotBlank()) put("parent_grant_id", parentGrantId.trim())
        if (ttl.isNotBlank()) put("ttl", ttl.trim())
    }

    fun parseTrustLadder(data: JsonElement?): List<TrustLadderRowItem> {
        val rows = extractArray(data, "rows", "classes", "items")
        return rows.mapNotNull { elem ->
            val obj = elem as? JsonObject ?: return@mapNotNull null
            val opClass = obj.str("operation_class")
            val sigValid = obj.boolVal("signature_valid") ?: false
            val stored = obj.str("stored_level", "level").ifBlank { "L0" }
            val effective = if (!sigValid) "L0" else obj.str("effective_level", "level").ifBlank { stored }
            TrustLadderRowItem(
                operationClass = opClass,
                storedLevel = stored,
                effectiveLevel = effective,
                constitutionVersion = obj.intVal("constitution_version"),
                cleanRuns = obj.intVal("clean_runs"),
                violationCount = obj.intVal("violation_count"),
                promotedAt = obj.str("promoted_at"),
                signatureValid = sigValid,
                permanentlyPinnedL0 = isPermanentlyPinnedL0(opClass),
            )
        }
    }

    fun isPermanentlyPinnedL0(operationClass: String): Boolean {
        val lower = operationClass.trim().lowercase()
        return lower in PERMANENTLY_L0_CLASSES ||
            lower.contains("destructive") ||
            lower.contains("trust_grant") ||
            lower.startsWith("category:purchase") ||
            lower.startsWith("category:outbound_call") ||
            lower.contains("tainted")
    }

    fun parseDelegationGrants(data: JsonElement?): List<DelegationGrantItem> {
        val rows = extractArray(data, "grants", "rows", "items")
        val raw = rows.mapNotNull { elem ->
            val obj = elem as? JsonObject ?: return@mapNotNull null
            DelegationGrantItem(
                id = obj.str("id", "grant_id"),
                parentGrantId = obj.str("parent_grant_id"),
                depth = obj.intVal("depth"),
                actorId = obj.str("actor_id", "grantee_actor_id"),
                audience = obj.str("audience"),
                scopes = obj.strList("scopes"),
                taskId = obj.str("task_id"),
                tainted = obj.taintedFlag(),
                useCount = obj.intVal("use_count"),
                maxUses = obj.intVal("max_uses"),
                expiresAt = obj.str("expires_at"),
                revoked = obj.boolVal("revoked") ?: obj.str("revoked_at").isNotBlank(),
            )
        }
        return orderGrantTree(raw)
    }

    fun orderGrantTree(grants: List<DelegationGrantItem>): List<DelegationGrantItem> {
        val byId = grants.associateBy { it.id }
        val children = grants.groupBy { it.parentGrantId }
        val visited = mutableSetOf<String>()
        val ordered = mutableListOf<DelegationGrantItem>()

        fun visit(item: DelegationGrantItem, computedDepth: Int) {
            if (!visited.add(item.id)) return
            val clampedDepth = maxOf(item.depth, computedDepth).coerceIn(0, 3)
            ordered.add(item.copy(depth = clampedDepth))
            children[item.id].orEmpty().forEach { child -> visit(child, clampedDepth + 1) }
        }

        grants.filter { it.parentGrantId.isBlank() || it.parentGrantId !in byId }.forEach { root ->
            visit(root, root.depth.coerceIn(0, 3))
        }
        grants.forEach { remaining ->
            if (remaining.id !in visited) visit(remaining, remaining.depth.coerceIn(0, 3))
        }
        return ordered
    }

    fun parseActionReceipts(data: JsonElement?): List<ActionReceiptPayload> {
        val rows = extractArray(data, "receipts", "rows", "items")
        return rows.mapNotNull { elem ->
            val obj = elem as? JsonObject ?: return@mapNotNull null
            ActionReceiptPayload(
                id = obj.str("id"),
                receiptVersion = obj.str("receipt_version").ifBlank { "aura-receipt.v1" },
                ownerId = obj.str("owner_id"),
                effectIntentId = obj.str("effect_intent_id"),
                grantId = obj.str("grant_id"),
                actorChain = obj.strList("actor_chain"),
                requestDigest = obj.str("request_digest"),
                outcome = obj.str("outcome"),
                settledAt = obj.str("settled_at"),
                sigAlg = obj.str("sig_alg"),
                signerKeyId = obj.str("signer_key_id"),
                signerPubkeyB64 = obj.str("signer_pubkey_b64"),
                signatureB64 = obj.str("signature_b64"),
                createdAt = obj.str("created_at"),
            )
        }
    }

    fun parseAmbientNodes(data: JsonElement?): List<AmbientNodeItem> {
        val rows = extractArray(data, "nodes", "rows", "items")
        return rows.mapNotNull { elem ->
            val obj = elem as? JsonObject ?: return@mapNotNull null
            val rawStatus = obj.str("status").lowercase()
            val ownerApproved = obj.boolVal("owner_approved")
                ?: (rawStatus == "active" || rawStatus == "approved")
            val normalizedStatus = when {
                rawStatus.isNotBlank() -> rawStatus
                ownerApproved -> "active"
                else -> "pending"
            }
            val capsObj = obj["capabilities"] as? JsonObject
            val actuatorsSource = obj["actuators"] ?: capsObj?.get("actuators")
            val actuators = extractArray(actuatorsSource, "actuators", "rows", "items").mapNotNull { actElem ->
                val act = actElem as? JsonObject ?: return@mapNotNull null
                val actId = act.str("actuator_id", "id")
                if (actId.isBlank()) return@mapNotNull null
                AmbientActuatorItem(
                    actuatorId = actId,
                    hazardClass = act.str("hazard_class").ifBlank { "informational" },
                    osPermissionGranted = act.boolVal("os_permission_granted") ?: true,
                    supportedActions = parseSupportedActions(act),
                )
            }
            val hazardClasses = obj.strList("hazard_classes").ifEmpty {
                actuators.map { it.hazardClass }.filter { it.isNotBlank() }.distinct()
            }
            val osPermissionGranted = obj.boolVal("os_permission_granted") ?: if (actuators.isNotEmpty()) {
                actuators.any { it.osPermissionGranted }
            } else {
                true
            }
            val lastSeenAt = obj.str("last_seen_at")
            val isActive = normalizedStatus == "active" || normalizedStatus == "approved"
            val online = obj.boolVal("online")
                ?: (obj.str("state") == "online" || (isActive && lastSeenAt.isNotBlank()))
            AmbientNodeItem(
                nodeId = obj.str("node_id", "id"),
                displayName = obj.str("display_name", "name").ifBlank { obj.str("node_id", "id") },
                nodeClass = obj.str("node_class", "class").ifBlank { "mobile" },
                pubkeyAlg = obj.str("pubkey_alg", "sig_alg"),
                capabilitiesSha256 = obj.str("capabilities_sha256"),
                status = normalizedStatus,
                ownerApproved = ownerApproved && normalizedStatus != "revoked",
                osPermissionGranted = osPermissionGranted,
                online = online && normalizedStatus != "revoked",
                lastSeenAt = lastSeenAt,
                hazardClasses = hazardClasses,
                actuators = actuators,
            )
        }
    }

    private fun parseSupportedActions(act: JsonObject): List<String> {
        val direct = act.strList("supported_actions", "actions")
        if (direct.isNotEmpty()) return direct.distinct()
        val schema = act["action_schema"] as? JsonObject ?: return emptyList()
        val fromSchema = schema.strList("actions", "enum")
        if (fromSchema.isNotEmpty()) return fromSchema.distinct()
        val props = schema["properties"] as? JsonObject ?: return emptyList()
        val actionProp = props["action"] as? JsonObject ?: return emptyList()
        return actionProp.strList("enum").distinct()
    }

    fun parseAmbientRules(data: JsonElement?): List<AmbientRuleItem> {
        val rows = extractArray(data, "rules", "rows", "items")
        return rows.mapNotNull { elem ->
            val obj = elem as? JsonObject ?: return@mapNotNull null
            val actionCfg = obj["action_config"] as? JsonObject
            AmbientRuleItem(
                id = obj.str("id", "rule_id"),
                name = obj.str("name", "id"),
                triggerEvent = obj.str("event_kind", "trigger_event"),
                actionKind = obj.str("action_kind", "action").ifBlank { "noop" },
                targetNodeId = obj.str("target_node_id", "node_id")
                    .ifBlank { actionCfg?.str("target_node_id").orEmpty() },
                actuatorId = obj.str("actuator_id")
                    .ifBlank { actionCfg?.str("actuator_id").orEmpty() },
                action = obj.str("action")
                    .ifBlank { actionCfg?.str("action").orEmpty() },
                hazardClass = obj.str("hazard_class").ifBlank { "informational" },
                cooldownSeconds = obj.intVal("cooldown_seconds", "cooldown_sec"),
                enabled = obj.boolVal("enabled") ?: true,
            )
        }
    }

    fun encodeAmbientActuationSpec(spec: AmbientActuationSpec): String =
        AuraWireJson.encodeToString(AmbientActuationSpec.serializer(), spec)

    fun decodeAmbientActuationSpec(rawAction: String): AmbientActuationSpec {
        val trimmed = rawAction.trim()
        if (trimmed.startsWith("{")) {
            val decoded = runCatching {
                AuraWireJson.decodeFromString(AmbientActuationSpec.serializer(), trimmed)
            }.getOrNull()
            if (decoded != null) return decoded
        }
        return AmbientActuationSpec(action = trimmed)
    }

    fun buildAmbientActuateInput(
        nodeId: String,
        hazardClass: String,
        rawAction: String,
        node: AmbientNodeItem?,
        nowEpochMs: Long,
    ): Pair<String, JsonObject>? {
        val cleanNodeId = nodeId.trim()
        if (cleanNodeId.isBlank()) return null
        val spec = decodeAmbientActuationSpec(rawAction)
        val matchedActuator = node?.actuators?.firstOrNull { it.actuatorId == spec.actuatorId.trim() }
            ?: node?.actuators?.firstOrNull { it.hazardClass == hazardClass }
            ?: node?.actuators?.firstOrNull()
        val actuatorId = spec.actuatorId.trim().ifBlank { matchedActuator?.actuatorId.orEmpty() }
        val actionName = spec.action.trim()
        if (actuatorId.isBlank() || actionName.isBlank()) return null

        val effectiveHazard = matchedActuator?.hazardClass?.ifBlank { hazardClass } ?: hazardClass
        val isCritical = effectiveHazard == "security_critical" || effectiveHazard == "physical_irreversible"
        val fields = linkedMapOf<String, JsonElement>(
            "node_id" to JsonPrimitive(cleanNodeId),
            "actuator_id" to JsonPrimitive(actuatorId),
            "action" to JsonPrimitive(actionName),
        )
        if (!isCritical) {
            return "ambient.actuate" to JsonObject(fields)
        }
        if (spec.preconditions.isEmpty()) return null
        val verifiedTs = epochMsToUtcRfc3339(nowEpochMs)
        val precondJson = spec.preconditions.map { pc ->
            val pcName = pc.name.trim()
            val srcNode = pc.sourceNodeId.trim()
            if (pcName.isBlank() || srcNode.isBlank() || srcNode == cleanNodeId) return null
            val ts = pc.verifiedAt.trim().ifBlank { verifiedTs }
            val pcFields = linkedMapOf<String, JsonElement>(
                "name" to JsonPrimitive(pcName),
                "source_node_id" to JsonPrimitive(srcNode),
                "expected_state" to JsonPrimitive(pc.expectedState.trim()),
                "actual_state" to JsonPrimitive(pc.actualState.trim()),
                "verified" to JsonPrimitive(pc.verified),
            )
            if (ts.isNotBlank()) {
                pcFields["verified_at"] = JsonPrimitive(ts)
            }
            JsonObject(pcFields)
        }
        fields["preconditions"] = JsonArray(precondJson)
        return "ambient.actuate-critical" to JsonObject(fields)
    }

    fun encodeAmbientRuleUpsertSpec(spec: AmbientRuleUpsertSpec): String =
        AuraWireJson.encodeToString(AmbientRuleUpsertSpec.serializer(), spec)

    fun decodeAmbientRuleUpsertSpec(rawTargetNodeOrSpec: String): AmbientRuleUpsertSpec {
        val trimmed = rawTargetNodeOrSpec.trim()
        if (trimmed.startsWith("{")) {
            val decoded = runCatching {
                AuraWireJson.decodeFromString(AmbientRuleUpsertSpec.serializer(), trimmed)
            }.getOrNull()
            if (decoded != null) return decoded
        }
        return AmbientRuleUpsertSpec(targetNodeId = trimmed)
    }

    fun buildAmbientRuleUpsertInput(
        name: String,
        eventKind: String,
        actionKind: String,
        rawTargetNodeOrSpec: String,
        hazardClass: String,
        nodes: List<AmbientNodeItem>,
    ): JsonObject? {
        val cleanName = name.trim()
        val cleanEventKind = eventKind.trim()
        val cleanActionKind = actionKind.trim()
        if (cleanName.isBlank() || cleanEventKind.isBlank()) return null
        if (cleanActionKind !in setOf("noop", "direct_notify", "direct_actuate", "escalate_turn")) return null

        val spec = decodeAmbientRuleUpsertSpec(rawTargetNodeOrSpec)
        val fields = linkedMapOf<String, JsonElement>(
            "name" to JsonPrimitive(cleanName),
            "event_kind" to JsonPrimitive(cleanEventKind),
            "action_kind" to JsonPrimitive(cleanActionKind),
            "cooldown_seconds" to JsonPrimitive(spec.cooldownSeconds.coerceIn(0, 86_400)),
            "enabled" to JsonPrimitive(true),
        )

        val filterIds = spec.nodeFilterIds.map { it.trim() }.filter { it.isNotBlank() }.ifEmpty {
            if (cleanActionKind != "direct_actuate" && spec.targetNodeId.isNotBlank() && !rawTargetNodeOrSpec.trim().startsWith("{")) {
                listOf(spec.targetNodeId.trim())
            } else {
                emptyList()
            }
        }
        if (filterIds.isNotEmpty()) {
            fields["node_filter"] = JsonObject(
                mapOf("node_ids" to JsonArray(filterIds.map { JsonPrimitive(it) })),
            )
        }

        when (cleanActionKind) {
            "direct_actuate" -> {
                val targetNodeId = spec.targetNodeId.trim()
                val targetNode = nodes.firstOrNull { it.nodeId == targetNodeId }
                val matchedActuator = targetNode?.actuators?.firstOrNull { it.actuatorId == spec.actuatorId.trim() }
                    ?: targetNode?.actuators?.firstOrNull {
                        it.hazardClass != "security_critical" && it.hazardClass != "physical_irreversible"
                    }
                val actuatorId = spec.actuatorId.trim().ifBlank { matchedActuator?.actuatorId.orEmpty() }
                val effectiveHazard = matchedActuator?.hazardClass?.ifBlank { hazardClass } ?: hazardClass
                if (effectiveHazard == "security_critical" || effectiveHazard == "physical_irreversible") {
                    return null
                }
                val action = spec.action.trim().ifBlank {
                    matchedActuator?.supportedActions?.firstOrNull().orEmpty()
                }
                if (targetNodeId.isBlank() || actuatorId.isBlank() || action.isBlank()) return null
                fields["action_config"] = JsonObject(
                    linkedMapOf(
                        "target_node_id" to JsonPrimitive(targetNodeId),
                        "actuator_id" to JsonPrimitive(actuatorId),
                        "action" to JsonPrimitive(action),
                    ),
                )
            }

            "direct_notify" -> {
                val cfg = linkedMapOf<String, JsonElement>()
                if (spec.message.isNotBlank()) cfg["message"] = JsonPrimitive(spec.message.trim())
                if (spec.priority.isNotBlank()) cfg["priority"] = JsonPrimitive(spec.priority.trim())
                if (cfg.isNotEmpty()) fields["action_config"] = JsonObject(cfg)
            }

            "escalate_turn" -> {
                if (spec.prompt.isNotBlank()) {
                    fields["action_config"] = JsonObject(
                        mapOf("prompt" to JsonPrimitive(spec.prompt.trim())),
                    )
                }
            }
        }
        return JsonObject(fields)
    }

    fun epochMsToUtcRfc3339(epochMs: Long): String {
        if (epochMs <= 0L) return ""
        val totalSeconds = epochMs / 1000L
        var days = totalSeconds / 86_400L
        var remSeconds = totalSeconds % 86_400L
        if (remSeconds < 0L) {
            remSeconds += 86_400L
            days -= 1L
        }
        val hour = (remSeconds / 3_600L).toInt()
        val minute = ((remSeconds % 3_600L) / 60L).toInt()
        val second = (remSeconds % 60L).toInt()
        val z = days + 719_468L
        val era = (if (z >= 0L) z else z - 146_096L) / 146_097L
        val doe = z - era * 146_097L
        val yoe = (doe - doe / 1_460L + doe / 36_524L - doe / 146_096L) / 365L
        var year = (yoe + era * 400L).toInt()
        val doy = (doe - (365L * yoe + yoe / 4L - yoe / 100L)).toInt()
        val mp = (5 * doy + 2) / 153
        val day = doy - (153 * mp + 2) / 5 + 1
        val month = mp + if (mp < 10) 3 else -9
        if (month <= 2) year += 1
        return "${year.toString().padStart(4, '0')}-${month.toString().padStart(2, '0')}-${day.toString().padStart(2, '0')}T" +
            "${hour.toString().padStart(2, '0')}:${minute.toString().padStart(2, '0')}:${second.toString().padStart(2, '0')}Z"
    }

    fun parsePrivacyStatus(data: JsonElement?): PrivacyStatusView {
        val obj = data as? JsonObject ?: return PrivacyStatusView()
        val egressZones = (obj["egress_zones"] as? JsonObject)
            ?.entries
            ?.sortedBy { it.key }
            ?.mapNotNull { (modelName, zoneElem) ->
                val zone = (zoneElem as? JsonPrimitive)?.content?.trim().orEmpty()
                if (modelName.isBlank() || zone.isBlank() || zone == "null") null else modelName to zone
            }
            ?.toMap()
            ?: emptyMap()
        val replacementCounts = (obj["replacement_counts"] as? JsonObject)
            ?.entries
            ?.sortedBy { it.key }
            ?.mapNotNull { (cls, countElem) ->
                val count = (countElem as? JsonPrimitive)?.longOrNull ?: return@mapNotNull null
                if (cls.isBlank() || count < 0L) null else cls to count
            }
            ?.toMap()
            ?: emptyMap()
        val personasFromMap = (obj["persona_modes"] as? JsonObject)
            ?.entries
            ?.sortedBy { it.key }
            ?.mapNotNull { (personaId, modeElem) ->
                val mode = (modeElem as? JsonPrimitive)?.content?.trim().orEmpty()
                if (personaId.isBlank() || mode.isBlank() || mode == "null") {
                    null
                } else {
                    val zone = egressZones[personaId]
                        ?: if (mode.equals("local_only", ignoreCase = true)) "local" else "cloud"
                    PrivacyPersonaStatusItem(
                        personaId = personaId,
                        effectiveMode = mode,
                        egressZone = zone,
                    )
                }
            }
        val personas = personasFromMap ?: extractArray(obj["personas"], "personas", "rows").mapNotNull { elem ->
            val p = elem as? JsonObject ?: return@mapNotNull null
            PrivacyPersonaStatusItem(
                personaId = p.str("persona_id", "persona", "id"),
                effectiveMode = p.str("effective_mode", "privacy_mode", "mode").ifBlank { "hybrid" },
                egressZone = p.str("egress_zone").ifBlank { "cloud" },
            )
        }
        val replacementsTotal = if (obj["replacement_counts"] is JsonObject) {
            replacementCounts.values.sum()
        } else {
            obj.longVal("scrubbed_replacements_total", "replacements_total")
        }
        return PrivacyStatusView(
            localModelHealthy = obj.boolVal("edge_healthy", "local_model_healthy", "local_healthy") ?: false,
            localModelName = obj.str("edge_route", "local_model", "local_model_name"),
            egressScrubEnabled = obj.boolVal("egress_scrub", "egress_scrub_enabled") ?: false,
            localNerEnabled = obj.boolVal("local_ner_enabled") ?: false,
            scrubbedReplacementsTotal = replacementsTotal,
            replacementCounts = replacementCounts,
            egressZones = egressZones,
            personas = personas,
        )
    }

    fun parsePrivacyScrubTest(data: JsonElement?): PrivacyScrubTestResult {
        val obj = data as? JsonObject ?: return PrivacyScrubTestResult()
        return PrivacyScrubTestResult(
            scrubbedText = obj.str("scrubbed", "scrubbed_text", "output"),
            replacementCount = obj.intVal("replacement_count", "replacements"),
            classesDetected = obj.strList("classes_detected", "classes"),
        )
    }

    fun parseMeshStatus(statusData: JsonElement?, peersData: JsonElement? = null): MeshStatusView {
        val obj = statusData as? JsonObject ?: JsonObject(emptyMap())
        val peersSource = peersData ?: obj["peers"]
        val peers = extractArray(peersSource, "peers", "rows", "items").mapNotNull { elem ->
            val p = elem as? JsonObject ?: return@mapNotNull null
            MeshPeerItem(
                nodeId = p.str("node_id", "id"),
                displayName = p.str("display_name", "name").ifBlank { p.str("node_id", "id") },
                role = p.str("role").ifBlank { "standby" },
                sigAlg = p.str("sig_alg"),
                kemAlg = p.str("kem_alg"),
                status = p.str("status").lowercase().ifBlank { "pending" },
                lastSyncAt = p.str("last_sync_at"),
                pubkeyFingerprint = p.str("pubkey_fingerprint", "sig_pubkey_sha256"),
                pubkeySigB64 = p.str("pubkey_sig_b64"),
                pubkeyKemB64 = p.str("pubkey_kem_b64"),
                endpoint = p.str("endpoint"),
            )
        }
        val enabled = obj.boolVal("enabled") ?: true
        val relayGroupId = obj.str("relay_group_id")
        val relayConfigured = obj.boolVal("relay_configured")
            ?: (obj.str("relay_url").isNotBlank() || (enabled && relayGroupId.isNotBlank()))
        return MeshStatusView(
            enabled = enabled,
            localNodeId = obj.str("local_node_id", "node_id"),
            localRole = obj.str("local_role", "role").ifBlank { "mobile_edge" },
            relayGroupId = relayGroupId,
            leaderNodeId = obj.str("leader_node_id", "leader"),
            fencingEpoch = obj.longVal("fencing_epoch"),
            leaseExpiresAt = obj.str("lease_expires_at"),
            keyEpoch = obj.longVal("current_key_epoch", "key_epoch"),
            cryptoSuite = obj.str("crypto_suite"),
            syncLagEntries = obj.longVal("pending_entries", "sync_lag_entries", "lag"),
            relayConfigured = relayConfigured,
            relayReachable = obj.boolVal("relay_reachable") ?: false,
            withholdingSuspected = obj.boolVal("withholding_suspected", "mesh_relay_withholding_suspected") ?: false,
            peers = peers,
        )
    }

    fun buildMeshApprovePeerInput(peer: MeshPeerItem): JsonObject? {
        val nodeId = peer.nodeId.trim()
        val name = peer.displayName.trim().ifBlank { nodeId }
        val pubSig = peer.pubkeySigB64.trim()
        val pubKem = peer.pubkeyKemB64.trim()
        if (nodeId.isBlank() || peer.status.equals("revoked", ignoreCase = true) || pubSig.isBlank() || pubKem.isBlank()) {
            return null
        }
        val fields = linkedMapOf<String, JsonElement>(
            "node_id" to JsonPrimitive(nodeId),
            "name" to JsonPrimitive(name),
            "pubkey_sig_b64" to JsonPrimitive(pubSig),
            "pubkey_kem_b64" to JsonPrimitive(pubKem),
        )
        if (peer.role.isNotBlank()) fields["role"] = JsonPrimitive(peer.role.trim())
        if (peer.sigAlg.isNotBlank()) fields["sig_alg"] = JsonPrimitive(peer.sigAlg.trim())
        if (peer.kemAlg.isNotBlank()) fields["kem_alg"] = JsonPrimitive(peer.kemAlg.trim())
        if (peer.endpoint.isNotBlank()) fields["endpoint"] = JsonPrimitive(peer.endpoint.trim())
        return JsonObject(fields)
    }

    private fun extractArray(data: JsonElement?, vararg keys: String): List<JsonElement> = when (data) {
        is JsonArray -> data
        is JsonObject -> {
            keys.firstNotNullOfOrNull { k -> data[k] as? JsonArray } ?: emptyList()
        }
        else -> emptyList()
    }

    private fun JsonObject.str(vararg keys: String): String {
        for (k in keys) {
            val v = (this[k] as? JsonPrimitive)?.content
            if (!v.isNullOrBlank() && v != "null") return v
        }
        return ""
    }

    private fun JsonObject.intVal(vararg keys: String): Int {
        for (k in keys) {
            val v = (this[k] as? JsonPrimitive)?.intOrNull
            if (v != null) return v
        }
        return 0
    }

    private fun JsonObject.longVal(vararg keys: String): Long {
        for (k in keys) {
            val v = (this[k] as? JsonPrimitive)?.longOrNull
            if (v != null) return v
        }
        return 0L
    }

    private fun JsonObject.dbl(vararg keys: String): Double {
        for (k in keys) {
            val v = (this[k] as? JsonPrimitive)?.doubleOrNull
            if (v != null) return v
        }
        return 0.0
    }

    private fun JsonObject.boolVal(vararg keys: String): Boolean? {
        for (k in keys) {
            val p = this[k] as? JsonPrimitive ?: continue
            p.booleanOrNull?.let { return it }
            p.intOrNull?.let { return it != 0 }
        }
        return null
    }

    private fun JsonObject.taintedFlag(): Boolean = boolVal("tainted") ?: false

    private fun JsonObject.strList(vararg keys: String): List<String> {
        for (k in keys) {
            val arr = this[k] as? JsonArray ?: continue
            return arr.mapNotNull { (it as? JsonPrimitive)?.content }.filter { it.isNotBlank() }
        }
        return emptyList()
    }
}
