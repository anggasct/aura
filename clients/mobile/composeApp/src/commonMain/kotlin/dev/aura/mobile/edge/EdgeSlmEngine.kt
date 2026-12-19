package dev.aura.mobile.edge

import dev.aura.mobile.crypto.HexCodec
import dev.aura.mobile.crypto.PlatformCrypto
import dev.aura.mobile.protocol.AuraWireJson
import dev.aura.mobile.protocol.EdgeTriageResultFrame
import dev.aura.mobile.protocol.NodeEdgeFeatures
import dev.aura.mobile.storage.AuraLocalStore
import dev.aura.mobile.storage.EdgeTriageOutboxRecord
import dev.aura.mobile.storage.LocalSlmModelRecord
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable

sealed interface EdgeSlmAvailability {
    data object Ready : EdgeSlmAvailability
    data class Unavailable(val reason: String) : EdgeSlmAvailability
}

data class EdgeSlmTriageOutput(
    val intentClass: String,
    val confidence: Double,
    val summaryRedacted: String,
    val advisoryLabel: String = OFFLINE_ADVISORY_BADGE,
) {
    companion object {
        const val OFFLINE_ADVISORY_BADGE = "On-device SLM · Offline advisory"
    }
}

interface EdgeSlmEngine {
    suspend fun availability(): EdgeSlmAvailability
    suspend fun loadModel(model: LocalSlmModelRecord): Result<Unit>
    suspend fun unload()
    suspend fun runOfflineTriage(prompt: String, cachedContext: List<String>): Result<EdgeSlmTriageOutput>
}

object UnavailableEdgeSlmEngine : EdgeSlmEngine {
    override suspend fun availability(): EdgeSlmAvailability =
        EdgeSlmAvailability.Unavailable("No on-device SLM backend available")

    override suspend fun loadModel(model: LocalSlmModelRecord): Result<Unit> =
        Result.failure(IllegalStateException("On-device SLM backend unavailable"))

    override suspend fun unload() = Unit

    override suspend fun runOfflineTriage(prompt: String, cachedContext: List<String>): Result<EdgeSlmTriageOutput> =
        Result.failure(IllegalStateException("On-device SLM backend unavailable"))
}

@Serializable
private data class CanonicalEdgeTriageSigningPayload(
    val type: String = "device.edge_triage_result",
    @SerialName("event_id") val eventId: String,
    @SerialName("device_id") val deviceId: String,
    @SerialName("occurred_at") val occurredAt: String,
    @SerialName("intent_class") val intentClass: String,
    val confidence: Double,
    @SerialName("summary_redacted") val summaryRedacted: String,
    @SerialName("local_model_id") val localModelId: String,
)

data class EdgeSlmGuardrails(
    val minAvailableRamMb: Int = 1024,
    val pauseOnLowBattery: Boolean = true,
)

class EdgeSlmCoordinator(
    private val store: AuraLocalStore,
    private val engine: EdgeSlmEngine = UnavailableEdgeSlmEngine,
    private val signPayload: suspend (ByteArray) -> Pair<String, String>,
    private val nowMs: () -> Long = { 0L },
    private val nowIso: () -> String = { "2026-12-19T00:00:00Z" },
) {
    suspend fun installVerifiedModel(
        modelId: String,
        displayName: String,
        filePath: String,
        modelBytes: ByteArray,
        expectedSha256: String,
        activate: Boolean = true,
    ): Result<LocalSlmModelRecord> {
        val normalizedExpected = expectedSha256.trim().lowercase()
        if (modelId.isBlank() || normalizedExpected.length != 64) {
            return Result.failure(IllegalArgumentException("invalid model_id or expected SHA-256"))
        }
        val actualSha256 = HexCodec.encodeLower(PlatformCrypto.sha256(modelBytes))
        if (actualSha256 != normalizedExpected) {
            return Result.failure(SecurityException("model SHA-256 verification failed"))
        }
        val record = LocalSlmModelRecord(
            modelId = modelId.trim(),
            displayName = displayName.ifBlank { modelId.trim() },
            filePath = filePath,
            sha256 = actualSha256,
            sizeBytes = modelBytes.size.toLong(),
            active = false,
            installedAtMs = nowMs(),
        )
        store.upsertLocalSlmModel(record)
        if (activate) {
            val loaded = engine.loadModel(record)
            if (loaded.isFailure) {
                return Result.failure(loaded.exceptionOrNull() ?: IllegalStateException("failed to load model"))
            }
            store.setActiveLocalSlmModel(record.modelId)
            return Result.success(record.copy(active = true))
        }
        return Result.success(record)
    }

    suspend fun activateModel(modelId: String): Result<LocalSlmModelRecord> {
        val model = store.listLocalSlmModels().firstOrNull { it.modelId == modelId }
            ?: return Result.failure(IllegalArgumentException("model not installed: $modelId"))
        val loaded = engine.loadModel(model)
        if (loaded.isFailure) {
            return Result.failure(loaded.exceptionOrNull() ?: IllegalStateException("failed to load model"))
        }
        store.setActiveLocalSlmModel(model.modelId)
        return Result.success(model.copy(active = true))
    }

    suspend fun deactivateAll() {
        engine.unload()
        store.setActiveLocalSlmModel(null)
    }

    suspend fun deleteModel(modelId: String) {
        val active = store.listLocalSlmModels().firstOrNull { it.active && it.modelId == modelId }
        if (active != null) {
            engine.unload()
        }
        store.deleteLocalSlmModel(modelId)
    }

    suspend fun advertisedEdgeFeatures(): NodeEdgeFeatures {
        val active = store.listLocalSlmModels().firstOrNull { it.active }
        if (active == null || engine.availability() !is EdgeSlmAvailability.Ready) {
            return NodeEdgeFeatures(localSlm = false, offlineTriage = false, models = emptyList())
        }
        return NodeEdgeFeatures(
            localSlm = true,
            offlineTriage = true,
            models = listOf(active.modelId),
        )
    }

    suspend fun runOfflineTriageAndQueue(
        deviceId: String,
        prompt: String,
        cachedContext: List<String> = emptyList(),
        eventId: String = "edge-${HexCodec.encodeLower(PlatformCrypto.randomBytes(12))}",
    ): Result<Pair<EdgeSlmTriageOutput, EdgeTriageResultFrame>> {
        val active = store.listLocalSlmModels().firstOrNull { it.active }
            ?: return Result.failure(IllegalStateException("no active verified on-device SLM model"))
        val output = engine.runOfflineTriage(prompt, cachedContext).getOrElse { return Result.failure(it) }
        val occurredAt = nowIso()
        val canonicalPayload = CanonicalEdgeTriageSigningPayload(
            eventId = eventId,
            deviceId = deviceId,
            occurredAt = occurredAt,
            intentClass = output.intentClass,
            confidence = output.confidence.coerceIn(0.0, 1.0),
            summaryRedacted = output.summaryRedacted,
            localModelId = active.modelId,
        )
        val canonicalBytes = AuraWireJson.encodeToString(
            CanonicalEdgeTriageSigningPayload.serializer(),
            canonicalPayload,
        ).encodeToByteArray()
        val (sigAlg, sigB64) = signPayload(canonicalBytes)
        val frame = EdgeTriageResultFrame(
            eventId = eventId,
            deviceId = deviceId,
            occurredAt = occurredAt,
            intentClass = canonicalPayload.intentClass,
            confidence = canonicalPayload.confidence,
            summaryRedacted = canonicalPayload.summaryRedacted,
            localModelId = active.modelId,
            sigAlg = sigAlg,
            signatureB64 = sigB64,
        )
        val json = AuraWireJson.encodeToString(EdgeTriageResultFrame.serializer(), frame)
        store.enqueueEdgeTriageOutbox(
            EdgeTriageOutboxRecord(
                eventId = frame.eventId,
                payloadJson = json,
                createdAtMs = nowMs(),
            ),
        )
        return Result.success(output to frame)
    }

    suspend fun flushOutbox(
        sendFrame: suspend (EdgeTriageResultFrame) -> Boolean,
    ): Int {
        val pending = store.listEdgeTriageOutbox(limit = 100)
        var flushed = 0
        for (item in pending) {
            val frame = runCatching {
                AuraWireJson.decodeFromString(EdgeTriageResultFrame.serializer(), item.payloadJson)
            }.getOrNull() ?: continue
            if (sendFrame(frame)) {
                store.deleteEdgeTriageOutbox(item.eventId)
                flushed++
            }
        }
        return flushed
    }

    suspend fun pendingOutboxCount(): Int = store.listEdgeTriageOutbox(limit = 500).size
}
