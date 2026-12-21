package dev.aura.mobile.mesh

import dev.aura.mobile.crypto.HexCodec
import dev.aura.mobile.crypto.PlatformCrypto
import dev.aura.mobile.protocol.AuraWireJson
import dev.aura.mobile.storage.AuraLocalStore
import dev.aura.mobile.storage.MeshCausalEntryRecord
import dev.aura.mobile.storage.MeshPendingCausalRecord
import dev.aura.mobile.storage.MeshSyncCursorRecord
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable

const val MOBILE_EDGE_ROLE = "mobile_edge"
const val MESH_MAX_HLC_DRIFT_MS = 60_000L
const val MESH_RELAY_PULL_DEFAULT_LIMIT = 512

@Serializable
data class MeshCausalEntryPayload(
    @SerialName("entry_id") val entryId: String,
    @SerialName("owner_id") val ownerId: String = "",
    @SerialName("origin_node_id") val originNodeId: String,
    @SerialName("sender_seq") val senderSeq: Long,
    @SerialName("key_epoch") val keyEpoch: Long,
    @SerialName("hlc_ts") val hlcTs: String,
    @SerialName("hlc_wall_ms") val hlcWallMs: Long = 0L,
    @SerialName("stream_kind") val streamKind: String,
    @SerialName("parent_ids") val parentIds: List<String> = emptyList(),
    @SerialName("target_kind") val targetKind: String = "",
    @SerialName("target_id") val targetId: String = "",
    @SerialName("version") val version: Int = 0,
    @SerialName("prev_version_sha256") val prevVersionSha256: String = "",
    @SerialName("document_sha256") val documentSha256: String = "",
    @SerialName("sig_alg") val sigAlg: String = "",
    @SerialName("signature_b64") val signatureB64: String = "",
    @SerialName("payload_json") val payloadJson: String = "",
)

enum class MeshTransportMode {
    DIRECT_WS,
    BLIND_RELAY_STANDBY,
    OFFLINE,
}

sealed interface MeshIngestOutcome {
    data class Applied(val entryId: String, val streamKind: String) : MeshIngestOutcome
    data class BufferedPendingParents(val entryId: String, val missingParents: List<String>) : MeshIngestOutcome
    data class Rejected(val code: String, val reason: String) : MeshIngestOutcome
}

data class MeshContinuitySnapshot(
    val role: String = MOBILE_EDGE_ROLE,
    val transportMode: MeshTransportMode = MeshTransportMode.DIRECT_WS,
    val withholdingSuspected: Boolean = false,
    val consecutiveDirectFailures: Int = 0,
    val activeConstitutionVersion: Int = 0,
    val activeConstitutionSha256: String = "",
    val tombstonedIds: Set<String> = emptySet(),
    val revokedGrantIds: Set<String> = emptySet(),
)

interface BlindRelayTransport {
    suspend fun pullEnvelopes(
        relayGroupId: String,
        afterRelaySeq: Long,
        authHmac: String,
        timestamp: String,
    ): List<Pair<Long, MeshEnvelope>>
}

class AuraMeshSyncCoordinator(
    private val store: AuraLocalStore,
    private val relayGroupId: String,
    private val relayAuthKey: ByteArray = ByteArray(0),
    private val ownerTrustedPublicKey: Pair<String, ByteArray>? = null,
    private val relayTransport: BlindRelayTransport? = null,
    private val directFailureThreshold: Int = 3,
    private val nowMs: () -> Long = { 0L },
) {
    companion object {
        fun canonicalFiduciarySigningPayload(entry: MeshCausalEntryPayload): ByteArray =
            AuraMeshCrypto.lengthPrefixedBytes(
                "mesh.fiduciary.v1",
                entry.entryId,
                entry.ownerId,
                entry.streamKind.lowercase(),
                entry.version.toString(),
                entry.prevVersionSha256,
                entry.documentSha256,
            )
    }

    val role: String = MOBILE_EDGE_ROLE

    fun canBidForLeaderLease(): Boolean = false
    fun canExecuteUnattendedEffects(): Boolean = false

    private var consecutiveDirectFailures: Int = 0
    private var transportMode: MeshTransportMode = MeshTransportMode.DIRECT_WS
    private var withholdingSuspected: Boolean = false
    private var constitutionVersion: Int = 0
    private var constitutionSha256: String = ""
    private val tombstonedTargets = mutableSetOf<String>()
    private val revokedGrants = mutableSetOf<String>()
    private val lwwRegistry = mutableMapOf<String, Pair<String, String>>()
    private val expectedNextSeq = mutableMapOf<String, Long>()
    private val gapObservations = mutableMapOf<String, Int>()
    private val parentGraph = mutableMapOf<String, List<String>>()
    private val knownEpochKeys = mutableMapOf<Long, ByteArray>()

    fun snapshot(): MeshContinuitySnapshot = MeshContinuitySnapshot(
        role = role,
        transportMode = transportMode,
        withholdingSuspected = withholdingSuspected,
        consecutiveDirectFailures = consecutiveDirectFailures,
        activeConstitutionVersion = constitutionVersion,
        activeConstitutionSha256 = constitutionSha256,
        tombstonedIds = tombstonedTargets.toSet(),
        revokedGrantIds = revokedGrants.toSet(),
    )

    fun recordDirectConnectionFailure(relayConfigured: Boolean): MeshTransportMode {
        consecutiveDirectFailures++
        transportMode = if (relayConfigured && consecutiveDirectFailures >= directFailureThreshold) {
            MeshTransportMode.BLIND_RELAY_STANDBY
        } else if (consecutiveDirectFailures >= directFailureThreshold) {
            MeshTransportMode.OFFLINE
        } else {
            transportMode
        }
        return transportMode
    }

    fun recordDirectConnectionRestored(): MeshTransportMode {
        consecutiveDirectFailures = 0
        transportMode = MeshTransportMode.DIRECT_WS
        return transportMode
    }

    suspend fun pollBlindRelay(
        epochKeys: Map<Long, ByteArray>,
        peerNodeId: String = "relay",
        limit: Int = MESH_RELAY_PULL_DEFAULT_LIMIT,
    ): List<MeshIngestOutcome> {
        knownEpochKeys.putAll(epochKeys)
        val transport = relayTransport ?: return emptyList()
        val cursor = store.getMeshSyncCursor(peerNodeId)
        val afterSeq = cursor?.lastRelaySeq ?: 0L
        val timestamp = AuraMeshCrypto.formatUtcRfc3339Nano(nowMs())
        val path = AuraMeshCrypto.relayPullPath(relayGroupId, afterSeq, limit)
        val bodySha = HexCodec.encodeLower(PlatformCrypto.sha256(ByteArray(0)))
        val hmac = if (relayAuthKey.isNotEmpty()) {
            AuraMeshCrypto.computeRelayRequestHmac(
                relayAuthKey = relayAuthKey,
                relayGroupId = relayGroupId,
                method = "GET",
                path = path,
                timestamp = timestamp,
                bodySha256 = bodySha,
            )
        } else {
            ""
        }
        val envelopes = transport.pullEnvelopes(relayGroupId, afterSeq, hmac, timestamp)
        val outcomes = mutableListOf<MeshIngestOutcome>()
        var highestRelaySeq = afterSeq
        for ((relaySeq, env) in envelopes) {
            val epochKey = epochKeys[env.keyEpoch]
            if (epochKey == null) {
                outcomes.add(MeshIngestOutcome.Rejected("mesh_unknown_epoch", "missing key for epoch ${env.keyEpoch}"))
                continue
            }
            val outcome = ingestEnvelope(epochKey, env, relaySeq)
            outcomes.add(outcome)
            if (relaySeq > highestRelaySeq) {
                highestRelaySeq = relaySeq
            }
        }
        if (highestRelaySeq > afterSeq) {
            store.upsertMeshSyncCursor(
                MeshSyncCursorRecord(
                    peerNodeId = peerNodeId,
                    lastAckedHlc = cursor?.lastAckedHlc ?: "",
                    lastSenderSeq = cursor?.lastSenderSeq ?: 0L,
                    lastRelaySeq = highestRelaySeq,
                    updatedAtMs = nowMs(),
                ),
            )
        }
        return outcomes
    }

    suspend fun ingestEnvelope(
        epochKey: ByteArray,
        envelope: MeshEnvelope,
        relaySeq: Long = 0L,
    ): MeshIngestOutcome {
        knownEpochKeys[envelope.keyEpoch] = epochKey
        val outcome = ingestEnvelopeInternal(epochKey, envelope, relaySeq, isDrain = false)
        if (outcome is MeshIngestOutcome.Applied) {
            drainPendingCausalBuffer()
        }
        return outcome
    }

    private suspend fun drainPendingCausalBuffer() {
        var progressed = true
        while (progressed) {
            progressed = false
            val pendingList = store.listMeshPendingCausal()
            for (pending in pendingList) {
                val missing = pending.missingParentsJson
                    .split(",")
                    .map { it.trim() }
                    .filter { it.isNotEmpty() && !store.hasMeshCausalEntry(it) }
                if (missing.isNotEmpty()) continue
                val env = runCatching {
                    AuraWireJson.decodeFromString(MeshEnvelope.serializer(), pending.envelopeB64)
                }.getOrNull() ?: continue
                val key = knownEpochKeys[env.keyEpoch] ?: continue
                store.deleteMeshPendingCausal(pending.entryId)
                val outcome = ingestEnvelopeInternal(key, env, relaySeq = 0L, isDrain = true)
                if (outcome is MeshIngestOutcome.Applied) {
                    progressed = true
                }
            }
        }
    }

    private suspend fun ingestEnvelopeInternal(
        epochKey: ByteArray,
        envelope: MeshEnvelope,
        relaySeq: Long,
        isDrain: Boolean,
    ): MeshIngestOutcome {
        val plaintext = try {
            AuraMeshCrypto.openEnvelope(epochKey, relayGroupId, envelope)
        } catch (e: MeshCryptoException) {
            return MeshIngestOutcome.Rejected(e.code, e.message ?: "envelope decryption failed")
        }
        val entry = runCatching {
            AuraWireJson.decodeFromString(MeshCausalEntryPayload.serializer(), plaintext.decodeToString())
        }.getOrElse {
            return MeshIngestOutcome.Rejected("mesh_invalid_payload", "malformed causal entry payload")
        }
        if (entry.originNodeId != envelope.senderNodeId ||
            entry.senderSeq != envelope.senderSeq ||
            entry.keyEpoch != envelope.keyEpoch
        ) {
            return MeshIngestOutcome.Rejected("mesh_aad_mismatch", "envelope metadata disagrees with payload")
        }

        val currentMs = nowMs()
        if (!isDrain && currentMs > 0L && entry.hlcWallMs > 0L && kotlin.math.abs(entry.hlcWallMs - currentMs) > MESH_MAX_HLC_DRIFT_MS) {
            return MeshIngestOutcome.Rejected("mesh_hlc_drift_exceeded", "HLC wall clock drift exceeds 60s")
        }

        val cursor = store.getMeshSyncCursor(entry.originNodeId)
        val lastSeq = cursor?.lastSenderSeq ?: 0L
        if (!isDrain && entry.senderSeq <= lastSeq) {
            return MeshIngestOutcome.Rejected("mesh_replay_detected", "replayed sender_seq ${entry.senderSeq} <= $lastSeq")
        }

        if (!isDrain) {
            val expectedSeq = expectedNextSeq[entry.originNodeId] ?: (lastSeq + 1L)
            if (entry.senderSeq > expectedSeq) {
                val count = (gapObservations[entry.originNodeId] ?: 0) + 1
                gapObservations[entry.originNodeId] = count
                if (count >= 2) {
                    withholdingSuspected = true
                }
            } else {
                gapObservations.remove(entry.originNodeId)
                expectedNextSeq[entry.originNodeId] = entry.senderSeq + 1L
            }
        }

        if (wouldCreateCycle(entry.entryId, entry.parentIds)) {
            return MeshIngestOutcome.Rejected("mesh_causal_cycle_detected", "causal DAG cycle detected for ${entry.entryId}")
        }

        val missingParents = entry.parentIds.filter { !store.hasMeshCausalEntry(it) }
        if (missingParents.isNotEmpty()) {
            parentGraph[entry.entryId] = entry.parentIds
            store.upsertMeshPendingCausal(
                MeshPendingCausalRecord(
                    entryId = entry.entryId,
                    originNodeId = entry.originNodeId,
                    senderSeq = entry.senderSeq,
                    missingParentsJson = missingParents.joinToString(","),
                    envelopeB64 = AuraWireJson.encodeToString(MeshEnvelope.serializer(), envelope),
                    receivedAtMs = currentMs,
                ),
            )
            return MeshIngestOutcome.BufferedPendingParents(entry.entryId, missingParents)
        }

        val applyError = applyCausalEntry(entry, plaintext)
        if (applyError != null) {
            return applyError
        }

        parentGraph[entry.entryId] = entry.parentIds
        store.upsertMeshCausalEntry(
            MeshCausalEntryRecord(
                entryId = entry.entryId,
                originNodeId = entry.originNodeId,
                senderSeq = entry.senderSeq,
                keyEpoch = entry.keyEpoch,
                hlcTs = entry.hlcTs,
                streamKind = entry.streamKind,
                payloadSha256 = HexCodec.encodeLower(PlatformCrypto.sha256(plaintext)),
                appliedAtMs = currentMs,
            ),
        )
        store.upsertMeshSyncCursor(
            MeshSyncCursorRecord(
                peerNodeId = entry.originNodeId,
                lastAckedHlc = entry.hlcTs,
                lastSenderSeq = maxOf(lastSeq, entry.senderSeq),
                lastRelaySeq = maxOf(cursor?.lastRelaySeq ?: 0L, relaySeq),
                updatedAtMs = currentMs,
            ),
        )
        return MeshIngestOutcome.Applied(entry.entryId, entry.streamKind)
    }

    private suspend fun applyCausalEntry(
        entry: MeshCausalEntryPayload,
        rawBytes: ByteArray,
    ): MeshIngestOutcome.Rejected? {
        when (entry.streamKind.lowercase()) {
            "constitution", "estate_policy", "trust_ladder_state" -> {
                if (!verifyFiduciaryOwnerSignature(entry)) {
                    return MeshIngestOutcome.Rejected("mesh_unsigned_fiduciary_update", "valid owner cryptographic signature required")
                }
                if (entry.version <= constitutionVersion) {
                    return MeshIngestOutcome.Rejected("mesh_constitution_rollback", "non-monotonic constitution version")
                }
                if (constitutionSha256.isNotEmpty() && entry.prevVersionSha256 != constitutionSha256) {
                    return MeshIngestOutcome.Rejected("mesh_constitution_chain_broken", "prev_version_sha256 mismatch")
                }
                constitutionVersion = entry.version
                constitutionSha256 = entry.documentSha256.ifBlank {
                    HexCodec.encodeLower(PlatformCrypto.sha256(rawBytes))
                }
            }
            "tombstone", "archive_tombstone" -> {
                val key = "${entry.targetKind.lowercase()}:${entry.targetId}"
                tombstonedTargets.add(key)
                tombstonedTargets.add(entry.targetId)
                store.purgeTombstonedTarget(entry.targetKind, entry.targetId)
            }
            "delegation_revocation", "delegation" -> {
                if (entry.targetId.isNotBlank()) {
                    revokedGrants.add(entry.targetId)
                    store.purgeTombstonedTarget("delegation", entry.targetId)
                }
            }
            "memory", "profile", "goal", "access_circle" -> {
                val targetKey = "${entry.targetKind.lowercase()}:${entry.targetId}"
                if (targetKey in tombstonedTargets || entry.targetId in tombstonedTargets) {
                    return null
                }
                val existing = lwwRegistry[targetKey]
                val candidate = entry.hlcTs to entry.originNodeId
                if (existing == null || compareLww(candidate, existing) > 0) {
                    lwwRegistry[targetKey] = candidate
                }
            }
        }
        return null
    }

    private fun verifyFiduciaryOwnerSignature(entry: MeshCausalEntryPayload): Boolean {
        val trusted = ownerTrustedPublicKey ?: return false
        if (entry.sigAlg.isBlank() || entry.signatureB64.isBlank()) return false
        if (!trusted.first.equals(entry.sigAlg, ignoreCase = true)) return false
        val sigBytes = runCatching { PlatformCrypto.base64UrlDecode(entry.signatureB64) }.getOrNull() ?: return false
        val payload = canonicalFiduciarySigningPayload(entry)
        return when (trusted.first.lowercase()) {
            "ed25519" -> PlatformCrypto.verifyEd25519(trusted.second, payload, sigBytes)
            "ecdsa_p256" -> PlatformCrypto.verifyEcdsaP256Der(trusted.second, payload, sigBytes)
            else -> false
        }
    }

    private fun compareLww(a: Pair<String, String>, b: Pair<String, String>): Int {
        val hlcCmp = a.first.compareTo(b.first)
        return if (hlcCmp != 0) hlcCmp else a.second.compareTo(b.second)
    }

    private fun wouldCreateCycle(entryId: String, parents: List<String>): Boolean {
        if (entryId in parents) return true
        val visited = mutableSetOf<String>()
        val stack = ArrayDeque(parents)
        while (stack.isNotEmpty()) {
            val current = stack.removeLast()
            if (current == entryId) return true
            if (visited.add(current)) {
                parentGraph[current].orEmpty().forEach { stack.addLast(it) }
            }
        }
        return false
    }
}
