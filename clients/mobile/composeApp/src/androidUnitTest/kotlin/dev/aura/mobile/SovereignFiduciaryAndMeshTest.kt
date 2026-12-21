package dev.aura.mobile

import dev.aura.mobile.crypto.ActionReceiptPayload
import dev.aura.mobile.crypto.ActionReceiptVerifier
import dev.aura.mobile.crypto.AuraCrypto
import dev.aura.mobile.crypto.HexCodec
import dev.aura.mobile.crypto.PlatformCrypto
import dev.aura.mobile.edge.EdgeSlmAvailability
import dev.aura.mobile.edge.EdgeSlmCoordinator
import dev.aura.mobile.edge.EdgeSlmEngine
import dev.aura.mobile.edge.EdgeSlmTriageOutput
import dev.aura.mobile.mesh.AuraMeshCrypto
import dev.aura.mobile.mesh.AuraMeshSyncCoordinator
import dev.aura.mobile.mesh.BlindRelayTransport
import dev.aura.mobile.mesh.MESH_PAD_BUCKET_BYTES
import dev.aura.mobile.mesh.MOBILE_EDGE_ROLE
import dev.aura.mobile.mesh.MeshCausalEntryPayload
import dev.aura.mobile.mesh.MeshCryptoException
import dev.aura.mobile.mesh.MeshEnvelope
import dev.aura.mobile.mesh.MeshIngestOutcome
import dev.aura.mobile.mesh.MeshTransportMode
import dev.aura.mobile.mesh.X25519MeshCryptoSuite
import dev.aura.mobile.protocol.AuraWireJson
import dev.aura.mobile.protocol.EdgeTriageResultFrame
import dev.aura.mobile.protocol.SovereignParsers
import dev.aura.mobile.storage.AuraLocalStore
import dev.aura.mobile.storage.EdgeTriageOutboxRecord
import dev.aura.mobile.storage.LocalSlmModelRecord
import dev.aura.mobile.storage.MeshCausalEntryRecord
import dev.aura.mobile.storage.MeshKeyEpochRecord
import dev.aura.mobile.storage.MeshPendingCausalRecord
import dev.aura.mobile.storage.MeshSyncCursorRecord
import dev.aura.mobile.storage.OutboxMessage
import dev.aura.mobile.storage.OutboxState
import dev.aura.mobile.ui.screens.WorkspaceHubState
import dev.aura.mobile.ui.screens.WorkspaceModuleId
import dev.aura.mobile.ui.screens.buildWorkspaceHubItems
import dev.aura.mobile.ui.screens.workspaceAttentionCount
import kotlinx.coroutines.runBlocking
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.doubleOrNull
import kotlinx.serialization.json.put
import org.bouncycastle.crypto.params.Ed25519PrivateKeyParameters
import org.bouncycastle.crypto.signers.Ed25519Signer
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test
import java.security.KeyPairGenerator
import java.security.SecureRandom
import java.security.Signature
import java.security.spec.ECGenParameterSpec

private class InMemorySovereignStore : AuraLocalStore {
    val sessions = mutableMapOf<String, dev.aura.mobile.protocol.SessionSummary>()
    val epochs = mutableMapOf<Long, MeshKeyEpochRecord>()
    val causalEntries = mutableMapOf<String, MeshCausalEntryRecord>()
    val pendingCausal = mutableMapOf<String, MeshPendingCausalRecord>()
    val cursors = mutableMapOf<String, MeshSyncCursorRecord>()
    val triageOutbox = mutableMapOf<String, EdgeTriageOutboxRecord>()
    val slmModels = mutableMapOf<String, LocalSlmModelRecord>()
    val purgedTargets = mutableListOf<Pair<String, String>>()

    override suspend fun upsertSessions(sessions: List<dev.aura.mobile.protocol.SessionSummary>) {
        sessions.forEach { this.sessions[it.id] = it }
    }
    override suspend fun listSessions(): List<dev.aura.mobile.protocol.SessionSummary> = sessions.values.toList()
    override suspend fun upsertEvents(sessionId: String, events: List<dev.aura.mobile.protocol.TurnEvent>) = Unit
    override suspend fun listEvents(sessionId: String): List<dev.aura.mobile.protocol.TurnEvent> = emptyList()
    override suspend fun latestEventSequence(sessionId: String): Long = 0L
    override suspend fun replaceOpenApprovals(approvals: List<dev.aura.mobile.protocol.ApprovalCardView>) = Unit
    override suspend fun upsertApproval(approval: dev.aura.mobile.protocol.ApprovalCardView) = Unit
    override suspend fun listApprovals(): List<dev.aura.mobile.protocol.ApprovalCardView> = emptyList()
    override suspend fun replaceOpenClarifications(clarifications: List<dev.aura.mobile.protocol.ClarificationView>) = Unit
    override suspend fun upsertClarification(clarification: dev.aura.mobile.protocol.ClarificationView) = Unit
    override suspend fun listClarifications(): List<dev.aura.mobile.protocol.ClarificationView> = emptyList()
    override suspend fun enqueueOutbox(message: OutboxMessage) = Unit
    override suspend fun listPendingOutbox(): List<OutboxMessage> = emptyList()
    override suspend fun listOutboxForSession(sessionId: String): List<OutboxMessage> = emptyList()
    override suspend fun markOutboxState(idempotencyKey: String, state: OutboxState, attempts: Int, lastError: String?) = Unit
    override suspend fun deleteOutbox(idempotencyKey: String) = Unit

    override suspend fun upsertMeshKeyEpoch(record: MeshKeyEpochRecord) { epochs[record.epoch] = record }
    override suspend fun getMeshKeyEpoch(epoch: Long): MeshKeyEpochRecord? = epochs[epoch]
    override suspend fun listMeshKeyEpochs(): List<MeshKeyEpochRecord> = epochs.values.sortedBy { it.epoch }

    override suspend fun upsertMeshCausalEntry(record: MeshCausalEntryRecord) { causalEntries[record.entryId] = record }
    override suspend fun hasMeshCausalEntry(entryId: String): Boolean = entryId in causalEntries
    override suspend fun listMeshCausalEntries(): List<MeshCausalEntryRecord> = causalEntries.values.toList()

    override suspend fun upsertMeshPendingCausal(record: MeshPendingCausalRecord) { pendingCausal[record.entryId] = record }
    override suspend fun listMeshPendingCausal(): List<MeshPendingCausalRecord> = pendingCausal.values.toList()
    override suspend fun deleteMeshPendingCausal(entryId: String) { pendingCausal.remove(entryId) }

    override suspend fun upsertMeshSyncCursor(record: MeshSyncCursorRecord) { cursors[record.peerNodeId] = record }
    override suspend fun getMeshSyncCursor(peerNodeId: String): MeshSyncCursorRecord? = cursors[peerNodeId]
    override suspend fun listMeshSyncCursors(): List<MeshSyncCursorRecord> = cursors.values.toList()

    override suspend fun purgeTombstonedTarget(targetKind: String, targetId: String) {
        purgedTargets.add(targetKind to targetId)
        if (targetKind.equals("session", ignoreCase = true)) {
            sessions.remove(targetId)
        }
    }

    override suspend fun enqueueEdgeTriageOutbox(record: EdgeTriageOutboxRecord) { triageOutbox[record.eventId] = record }
    override suspend fun listEdgeTriageOutbox(limit: Int): List<EdgeTriageOutboxRecord> = triageOutbox.values.take(limit)
    override suspend fun deleteEdgeTriageOutbox(eventId: String) { triageOutbox.remove(eventId) }

    override suspend fun upsertLocalSlmModel(record: LocalSlmModelRecord) { slmModels[record.modelId] = record }
    override suspend fun listLocalSlmModels(): List<LocalSlmModelRecord> = slmModels.values.toList()
    override suspend fun setActiveLocalSlmModel(modelId: String?) {
        slmModels.keys.toList().forEach { id ->
            slmModels[id] = slmModels[id]!!.copy(active = id == modelId)
        }
    }
    override suspend fun deleteLocalSlmModel(modelId: String) { slmModels.remove(modelId) }

    override suspend fun wipeAll() {
        sessions.clear()
        epochs.clear()
        causalEntries.clear()
        pendingCausal.clear()
        cursors.clear()
        triageOutbox.clear()
        slmModels.clear()
    }
}

private class TestEdgeSlmEngine : EdgeSlmEngine {
    var loaded: LocalSlmModelRecord? = null
    override suspend fun availability(): EdgeSlmAvailability =
        if (loaded != null) EdgeSlmAvailability.Ready else EdgeSlmAvailability.Unavailable("none")
    override suspend fun loadModel(model: LocalSlmModelRecord): Result<Unit> {
        loaded = model
        return Result.success(Unit)
    }
    override suspend fun unload() { loaded = null }
    override suspend fun runOfflineTriage(prompt: String, cachedContext: List<String>): Result<EdgeSlmTriageOutput> =
        Result.success(EdgeSlmTriageOutput("urgent_alert", 0.91, "Offline redacted summary"))
}

class SovereignFiduciaryAndMeshTest {
    @Test
    fun parseMemoryGraphPlaybooksAndTombstoneReceipt() {
        val graphJson = Json.parseToJsonElement(
            """{"entities":[{"id":"ent-1","name":"Aura","kind":"project","tainted":1,"relations":[{"id":"rel-1","subject":"Owner","predicate":"builds","object":"Aura","confidence":0.95,"valid_from":"2026-01-01","superseded_by":"","tainted":0}]}]}""",
        )
        val entities = SovereignParsers.parseGraphSearch(graphJson)
        assertEquals(1, entities.size)
        assertTrue(entities[0].tainted)
        assertEquals("builds", entities[0].relations[0].predicate)

        val consJson = Json.parseToJsonElement("""{"status":"budget_paused","documents_scanned":42,"entities_upserted":3,"relations_upserted":5}""")
        val cons = SovereignParsers.parseConsolidateResult(consJson)
        assertEquals("budget_paused", cons.status)
        assertEquals(42, cons.documentsScanned)

        val playbooksJson = Json.parseToJsonElement(
            """{"playbooks":[{"id":"pb-1","title":"Morning triage","status":"quarantined","trigger_pattern":"morning","steps":["Check inbox","Summarize"],"source_session_count":4,"tainted":1}]}""",
        )
        val playbooks = SovereignParsers.parsePlaybooks(playbooksJson)
        assertEquals(1, playbooks.size)
        assertTrue(playbooks[0].tainted)

        val tombstoneJson = Json.parseToJsonElement(
            """{"seq":77,"target_kind":"memory_document","target_id":"doc-9","entry_sha256":"abcdef0123456789","sig_alg":"ed25519"}""",
        )
        val receipt = SovereignParsers.parseTombstoneReceipt(tombstoneJson)
        assertEquals(77L, receipt.seq)
        assertEquals("ed25519", receipt.sigAlg)
    }

    @Test
    fun parseConstitutionTrustLadderAndDelegationTree() {
        val trustJson = Json.parseToJsonElement(
            """{"rows":[
                {"operation_class":"destructive","stored_level":"L1","effective_level":"L0","clean_runs":30,"violation_count":0,"signature_valid":true},
                {"operation_class":"memory.search","stored_level":"L2","effective_level":"L2","clean_runs":25,"violation_count":0,"signature_valid":false}
            ]}""",
        )
        val rows = SovereignParsers.parseTrustLadder(trustJson)
        assertEquals(2, rows.size)
        assertTrue(rows[0].permanentlyPinnedL0)
        assertEquals("L0", rows[1].effectiveLevel)
        assertFalse(rows[1].signatureValid)

        val grantsJson = Json.parseToJsonElement(
            """{"grants":[
                {"id":"g-child","parent_grant_id":"g-root","depth":1,"actor_id":"agent:sub","audience":"tool:read","scopes":["read"],"max_uses":3,"use_count":1,"tainted":1},
                {"id":"g-root","parent_grant_id":"","depth":0,"actor_id":"agent:main","audience":"tool:all","scopes":["read","write"],"max_uses":10,"use_count":2,"tainted":0}
            ]}""",
        )
        val ordered = SovereignParsers.parseDelegationGrants(grantsJson)
        assertEquals(listOf("g-root", "g-child"), ordered.map { it.id })
        assertEquals(0, ordered[0].depth)
        assertEquals(1, ordered[1].depth)
        assertTrue(ordered[1].tainted)
    }

    @Test
    fun verifyActionReceiptEd25519AndEcdsaP256RejectsSingleByteTamper() {
        val edPriv = Ed25519PrivateKeyParameters(SecureRandom())
        val edPub = edPriv.generatePublicKey().encoded
        val baseReceipt = ActionReceiptPayload(
            id = "rcpt-1",
            receiptVersion = ActionReceiptVerifier.RECEIPT_VERSION_V1,
            ownerId = "owner",
            effectIntentId = "eff-123",
            grantId = "grant-9",
            actorChain = listOf("owner", "agent:alpha"),
            requestDigest = "a".repeat(64),
            outcome = "committed",
            settledAt = "2026-12-19T12:00:00Z",
            sigAlg = "ed25519",
            signerKeyId = "key-ed-1",
            signerPubkeyB64 = PlatformCrypto.base64UrlEncode(edPub),
        )
        val canonical = ActionReceiptVerifier.canonicalReceiptBytes(baseReceipt)
        val signer = Ed25519Signer()
        signer.init(true, edPriv)
        signer.update(canonical, 0, canonical.size)
        val edSig = signer.generateSignature()
        val signedEd = baseReceipt.copy(signatureB64 = PlatformCrypto.base64UrlEncode(edSig))

        val okEd = AuraCrypto.verifyActionReceipt(signedEd, mapOf("key-ed-1" to ("ed25519" to edPub)))
        assertTrue(okEd.verified)
        assertFalse(AuraCrypto.verifyActionReceipt(signedEd, emptyMap()).verified)
        assertFalse(AuraCrypto.verifyActionReceipt(signedEd.copy(outcome = "failed"), mapOf("key-ed-1" to ("ed25519" to edPub))).verified)
        assertFalse(AuraCrypto.verifyActionReceipt(signedEd.copy(requestDigest = "b".repeat(64)), mapOf("key-ed-1" to ("ed25519" to edPub))).verified)
        assertFalse(AuraCrypto.verifyActionReceipt(signedEd.copy(actorChain = listOf("owner", "agent:beta")), mapOf("key-ed-1" to ("ed25519" to edPub))).verified)
        assertFalse(AuraCrypto.verifyActionReceipt(signedEd.copy(settledAt = "2026-12-19T12:00:01Z"), mapOf("key-ed-1" to ("ed25519" to edPub))).verified)
        assertFalse(AuraCrypto.verifyActionReceipt(signedEd.copy(receiptVersion = "aura-receipt.v2"), mapOf("key-ed-1" to ("ed25519" to edPub))).verified)

        val kpg = KeyPairGenerator.getInstance("EC")
        kpg.initialize(ECGenParameterSpec("secp256r1"))
        val ecPair = kpg.generateKeyPair()
        val ecBase = baseReceipt.copy(
            sigAlg = "ecdsa_p256",
            signerKeyId = "key-ec-1",
            signerPubkeyB64 = PlatformCrypto.base64UrlEncode(ecPair.public.encoded),
        )
        val ecSigEngine = Signature.getInstance("SHA256withECDSA")
        ecSigEngine.initSign(ecPair.private)
        ecSigEngine.update(ActionReceiptVerifier.canonicalReceiptBytes(ecBase))
        val ecSigned = ecBase.copy(signatureB64 = PlatformCrypto.base64UrlEncode(ecSigEngine.sign()))
        assertFalse(AuraCrypto.verifyActionReceipt(ecSigned, emptyMap()).verified)
        assertTrue(AuraCrypto.verifyActionReceipt(ecSigned, mapOf("key-ec-1" to ("ecdsa_p256" to ecPair.public.encoded))).verified)
        assertFalse(AuraCrypto.verifyActionReceipt(ecSigned.copy(outcome = "tampered"), mapOf("key-ec-1" to ("ecdsa_p256" to ecPair.public.encoded))).verified)
    }

    @Test
    fun parseAmbientFleetSixClassesAndPrivacyStatus() {
        val nodesJson = Json.parseToJsonElement(
            """{"nodes":[
                {"node_id":"n1","node_class":"mobile","owner_approved":true,"online":true,"capabilities_sha256":"abc"},
                {"node_id":"n2","node_class":"desktop","owner_approved":true,"online":true},
                {"node_id":"n3","node_class":"wearable","owner_approved":false,"online":false},
                {"node_id":"n4","node_class":"spatial_ar","owner_approved":true,"online":true},
                {"node_id":"n5","node_class":"smart_home","owner_approved":true,"online":true},
                {"node_id":"n6","node_class":"embodied_robot","owner_approved":false,"online":false}
            ]}""",
        )
        val nodes = SovereignParsers.parseAmbientNodes(nodesJson)
        assertEquals(6, nodes.size)
        assertEquals(
            setOf("mobile", "desktop", "wearable", "spatial_ar", "smart_home", "embodied_robot"),
            nodes.map { it.nodeClass }.toSet(),
        )

        val privacyJson = Json.parseToJsonElement(
            """{"local_model_healthy":true,"local_model":"gemma-3-1b","egress_scrub_enabled":true,"scrubbed_replacements_total":12,"personas":[{"persona_id":"main","effective_mode":"scrub_cloud","egress_zone":"cloud"}]}""",
        )
        val privacy = SovereignParsers.parsePrivacyStatus(privacyJson)
        assertTrue(privacy.localModelHealthy)
        assertEquals(12L, privacy.scrubbedReplacementsTotal)
        assertEquals("scrub_cloud", privacy.personas.first().effectiveMode)
    }

    @Test
    fun edgeSlmSha256GuardrailAdvertisementAndSignedOutboxFlush() = runBlocking {
        val store = InMemorySovereignStore()
        val engine = TestEdgeSlmEngine()
        val coord = EdgeSlmCoordinator(
            store = store,
            engine = engine,
            signPayload = { bytes -> "ed25519" to PlatformCrypto.base64Encode(PlatformCrypto.sha256(bytes)) },
            nowMs = { 1_700_000_000_000L },
        )

        assertFalse(coord.advertisedEdgeFeatures().localSlm)

        val weights = "quantized-slm-weights-v1".encodeToByteArray()
        val badSha = "0".repeat(64)
        assertTrue(coord.installVerifiedModel("slm-1", "Gemma 1B", "/tmp/m", weights, badSha).isFailure)
        assertFalse(coord.advertisedEdgeFeatures().localSlm)

        val goodSha = HexCodec.encodeLower(PlatformCrypto.sha256(weights))
        val installed = coord.installVerifiedModel("slm-1", "Gemma 1B", "/tmp/m", weights, goodSha)
        assertTrue(installed.isSuccess)
        val features = coord.advertisedEdgeFeatures()
        assertTrue(features.localSlm)
        assertTrue(features.offlineTriage)
        assertEquals(listOf("slm-1"), features.models)

        val triage = coord.runOfflineTriageAndQueue(
            deviceId = "dev-phone-1",
            prompt = "Urgent alert from home sensor",
            eventId = "ev-triage-1",
        )
        assertTrue(triage.isSuccess)
        assertEquals(EdgeSlmTriageOutput.OFFLINE_ADVISORY_BADGE, triage.getOrThrow().first.advisoryLabel)
        assertEquals(1, coord.pendingOutboxCount())

        val sent = mutableListOf<EdgeTriageResultFrame>()
        val flushed = coord.flushOutbox { frame ->
            sent.add(frame)
            true
        }
        assertEquals(1, flushed)
        assertEquals(0, coord.pendingOutboxCount())
        assertEquals("ev-triage-1", sent.single().eventId)
    }

    @Test
    fun meshCryptoEnvelopeSecurityAntiResurrectionAndBlindRelayFallback() = runBlocking {
        val groupRoot = PlatformCrypto.randomBytes(32)
        val relayGroupId = AuraMeshCrypto.deriveRelayGroupId(groupRoot, "owner")
        val relayAuthKey = AuraMeshCrypto.deriveRelayAuthKey(groupRoot, "owner")
        assertEquals(64, relayGroupId.length)
        assertEquals(32, relayAuthKey.size)

        val hmac = AuraMeshCrypto.computeRelayRequestHmac(relayAuthKey, relayGroupId, "GET", "/v1/relay/pull", "1700000000", "abc")
        assertTrue(AuraMeshCrypto.verifyRelayRequestHmac(relayAuthKey, relayGroupId, "GET", "/v1/relay/pull", "1700000000", "abc", hmac))
        assertFalse(AuraMeshCrypto.verifyRelayRequestHmac(relayAuthKey, relayGroupId, "POST", "/v1/relay/pull", "1700000000", "abc", hmac))

        val (recipientPub, recipientPriv) = PlatformCrypto.x25519GenerateKeyPair()
        val epochKey = PlatformCrypto.randomBytes(32)
        val wrapAad = AuraMeshCrypto.canonicalEpochWrapAad("owner", relayGroupId, "node-phone", 1L)
        val wrapped = X25519MeshCryptoSuite.wrapEpochKey(recipientPub, epochKey, wrapAad)
        val unwrapped = AuraMeshCrypto.unwrapEpochKey(recipientPriv, wrapped, wrapAad)
        assertTrue(epochKey.contentEquals(unwrapped))

        val padded = AuraMeshCrypto.padPayload("hello".encodeToByteArray(), MESH_PAD_BUCKET_BYTES)
        assertEquals(MESH_PAD_BUCKET_BYTES, padded.size)
        assertEquals("hello", AuraMeshCrypto.unpadPayload(padded).decodeToString())
        val tamperedPad = padded.copyOf().also { it[it.lastIndex] = 1 }
        assertTrue(runCatching { AuraMeshCrypto.unpadPayload(tamperedPad) }.exceptionOrNull() is MeshCryptoException)

        val store = InMemorySovereignStore()
        store.upsertSessions(listOf(dev.aura.mobile.protocol.SessionSummary(id = "sess-secret", title = "Secret")))
        var currentMs = 1_700_000_000_000L

        val tombstoneEntry = MeshCausalEntryPayload(
            entryId = "e-tomb-1",
            ownerId = "owner",
            originNodeId = "node-home",
            senderSeq = 1L,
            keyEpoch = 1L,
            hlcTs = "2026-12-19T12:00:00Z#0",
            hlcWallMs = currentMs,
            streamKind = "tombstone",
            targetKind = "session",
            targetId = "sess-secret",
        )
        val tombstoneEnv = AuraMeshCrypto.sealEnvelope(
            epochKey = epochKey,
            relayGroupId = relayGroupId,
            senderNodeId = "node-home",
            keyEpoch = 1L,
            senderSeq = 1L,
            plaintext = AuraWireJson.encodeToString(MeshCausalEntryPayload.serializer(), tombstoneEntry).encodeToByteArray(),
        )

        val fakeRelay = object : BlindRelayTransport {
            override suspend fun pullEnvelopes(
                relayGroupId: String,
                afterRelaySeq: Long,
                authHmac: String,
                timestamp: String,
            ): List<Pair<Long, MeshEnvelope>> = listOf(10L to tombstoneEnv)
        }

        val ownerPriv = Ed25519PrivateKeyParameters(SecureRandom())
        val ownerPub = ownerPriv.generatePublicKey().encoded

        val meshCoord = AuraMeshSyncCoordinator(
            store = store,
            relayGroupId = relayGroupId,
            relayAuthKey = relayAuthKey,
            ownerTrustedPublicKey = "ed25519" to ownerPub,
            relayTransport = fakeRelay,
            directFailureThreshold = 2,
            nowMs = { currentMs },
        )
        assertEquals(MOBILE_EDGE_ROLE, meshCoord.role)
        assertFalse(meshCoord.canBidForLeaderLease())
        assertFalse(meshCoord.canExecuteUnattendedEffects())

        assertEquals(MeshTransportMode.DIRECT_WS, meshCoord.recordDirectConnectionFailure(relayConfigured = true))
        assertEquals(MeshTransportMode.BLIND_RELAY_STANDBY, meshCoord.recordDirectConnectionFailure(relayConfigured = true))

        val pulled = meshCoord.pollBlindRelay(mapOf(1L to epochKey))
        assertEquals(1, pulled.size)
        assertTrue(pulled[0] is MeshIngestOutcome.Applied)
        assertTrue(store.listSessions().isEmpty())

        val replayOutcome = meshCoord.ingestEnvelope(epochKey, tombstoneEnv)
        assertTrue(replayOutcome is MeshIngestOutcome.Rejected && replayOutcome.code == "mesh_replay_detected")

        val driftedEntry = tombstoneEntry.copy(
            entryId = "e-drift-2",
            senderSeq = 2L,
            hlcWallMs = currentMs + 120_000L,
        )
        val driftedEnv = AuraMeshCrypto.sealEnvelope(
            epochKey,
            relayGroupId,
            "node-home",
            1L,
            2L,
            AuraWireJson.encodeToString(MeshCausalEntryPayload.serializer(), driftedEntry).encodeToByteArray(),
        )
        val driftOutcome = meshCoord.ingestEnvelope(epochKey, driftedEnv)
        assertTrue(driftOutcome is MeshIngestOutcome.Rejected && driftOutcome.code == "mesh_hlc_drift_exceeded")

        val aadSwapped = driftedEnv.copy(senderSeq = 99L)
        val swapOutcome = meshCoord.ingestEnvelope(epochKey, aadSwapped)
        assertTrue(swapOutcome is MeshIngestOutcome.Rejected)

        val gapEntry1 = tombstoneEntry.copy(entryId = "e-gap-5", senderSeq = 5L, streamKind = "event", targetId = "ev-5")
        val gapEnv1 = AuraMeshCrypto.sealEnvelope(
            epochKey,
            relayGroupId,
            "node-home",
            1L,
            5L,
            AuraWireJson.encodeToString(MeshCausalEntryPayload.serializer(), gapEntry1).encodeToByteArray(),
        )
        meshCoord.ingestEnvelope(epochKey, gapEnv1)
        val gapEntry2 = tombstoneEntry.copy(entryId = "e-gap-8", senderSeq = 8L, streamKind = "event", targetId = "ev-8")
        val gapEnv2 = AuraMeshCrypto.sealEnvelope(
            epochKey,
            relayGroupId,
            "node-home",
            1L,
            8L,
            AuraWireJson.encodeToString(MeshCausalEntryPayload.serializer(), gapEntry2).encodeToByteArray(),
        )
        meshCoord.ingestEnvelope(epochKey, gapEnv2)
        assertTrue(meshCoord.snapshot().withholdingSuspected)

        val unsignedConst = MeshCausalEntryPayload(
            entryId = "e-const-unsigned",
            ownerId = "owner",
            originNodeId = "node-home",
            senderSeq = 9L,
            keyEpoch = 1L,
            hlcTs = "2026-12-19T12:00:09Z#0",
            hlcWallMs = currentMs,
            streamKind = "constitution",
            version = 1,
            documentSha256 = "1".repeat(64),
        )
        val unsignedConstEnv = AuraMeshCrypto.sealEnvelope(
            epochKey,
            relayGroupId,
            "node-home",
            1L,
            9L,
            AuraWireJson.encodeToString(MeshCausalEntryPayload.serializer(), unsignedConst).encodeToByteArray(),
        )
        val unsignedOutcome = meshCoord.ingestEnvelope(epochKey, unsignedConstEnv)
        assertTrue(unsignedOutcome is MeshIngestOutcome.Rejected && unsignedOutcome.code == "mesh_unsigned_fiduciary_update")

        val signedConstBase = unsignedConst.copy(entryId = "e-const-v1", senderSeq = 10L, sigAlg = "ed25519")
        val constSigner = Ed25519Signer().apply {
            init(true, ownerPriv)
            val bytes = AuraMeshSyncCoordinator.canonicalFiduciarySigningPayload(signedConstBase)
            update(bytes, 0, bytes.size)
        }
        val signedConst = signedConstBase.copy(signatureB64 = PlatformCrypto.base64UrlEncode(constSigner.generateSignature()))
        val signedConstEnv = AuraMeshCrypto.sealEnvelope(
            epochKey,
            relayGroupId,
            "node-home",
            1L,
            10L,
            AuraWireJson.encodeToString(MeshCausalEntryPayload.serializer(), signedConst).encodeToByteArray(),
        )
        val signedOutcome = meshCoord.ingestEnvelope(epochKey, signedConstEnv)
        assertTrue(signedOutcome is MeshIngestOutcome.Applied)
        assertEquals(1, meshCoord.snapshot().activeConstitutionVersion)

        val childEntry = MeshCausalEntryPayload(
            entryId = "e-child-12",
            ownerId = "owner",
            originNodeId = "node-home",
            senderSeq = 12L,
            keyEpoch = 1L,
            hlcTs = "2026-12-19T12:00:12Z#0",
            hlcWallMs = currentMs,
            streamKind = "event",
            parentIds = listOf("e-parent-11"),
        )
        val childEnv = AuraMeshCrypto.sealEnvelope(
            epochKey,
            relayGroupId,
            "node-home",
            1L,
            12L,
            AuraWireJson.encodeToString(MeshCausalEntryPayload.serializer(), childEntry).encodeToByteArray(),
        )
        val bufferedOutcome = meshCoord.ingestEnvelope(epochKey, childEnv)
        assertTrue(bufferedOutcome is MeshIngestOutcome.BufferedPendingParents)
        assertFalse(store.hasMeshCausalEntry("e-child-12"))

        val parentEntry = MeshCausalEntryPayload(
            entryId = "e-parent-11",
            ownerId = "owner",
            originNodeId = "node-home",
            senderSeq = 11L,
            keyEpoch = 1L,
            hlcTs = "2026-12-19T12:00:11Z#0",
            hlcWallMs = currentMs,
            streamKind = "event",
        )
        val parentEnv = AuraMeshCrypto.sealEnvelope(
            epochKey,
            relayGroupId,
            "node-home",
            1L,
            11L,
            AuraWireJson.encodeToString(MeshCausalEntryPayload.serializer(), parentEntry).encodeToByteArray(),
        )
        val parentOutcome = meshCoord.ingestEnvelope(epochKey, parentEnv)
        assertTrue(parentOutcome is MeshIngestOutcome.Applied)
        assertTrue(store.hasMeshCausalEntry("e-parent-11"))
        assertTrue(store.hasMeshCausalEntry("e-child-12"))
        assertTrue(store.listMeshPendingCausal().isEmpty())

        val hubState = WorkspaceHubState(
            showActiveNodes = true,
            onlineNodesCount = 2,
            totalNodesCount = 3,
            haltedNodesCount = 1,
        )
        assertEquals(1, workspaceAttentionCount(hubState))
        val ids = buildWorkspaceHubItems(hubState).map { it.id }
        assertTrue(WorkspaceModuleId.ACTIVE_NODES in ids)
        val settingsDests = dev.aura.mobile.ui.state.buildSettingsNavigationDestinations()
        assertTrue(dev.aura.mobile.ui.state.SettingsDestinationId.FIDUCIARY_CENTER in settingsDests)
        assertTrue(dev.aura.mobile.ui.state.SettingsDestinationId.PRIVACY_EDGE in settingsDests)
        assertTrue(dev.aura.mobile.ui.state.SettingsDestinationId.MESH_SYNC in settingsDests)
    }

    @Test
    fun constitutionShowAndSetRoundTripPreservesSpendLimitsAndQuietWindows() {
        val showJson = Json.parseToJsonElement(
            """{
                "owner_id": "owner",
                "version": 3,
                "document_sha256": "abc123",
                "sig_alg": "ed25519",
                "signer_key_id": "owner-ed25519-1",
                "halted": false,
                "document": {
                    "format_version": "constitution.v1",
                    "spend_limits": {
                        "max_tx_usd": 50.25,
                        "max_daily_spend_usd": 250.5
                    },
                    "forbidden_domains": ["evil.example"],
                    "forbidden_recipients": ["blocked@example.com"],
                    "never_cross_circle": true,
                    "quiet_windows": [
                        {"start_hhmm": "22:00", "end_hhmm": "07:00", "timezone": "UTC"},
                        {"start_hhmm": "12:30", "end_hhmm": "13:30", "timezone": "Asia/Jakarta"}
                    ],
                    "trust_thresholds": {
                        "l1_min_clean_runs": 5,
                        "l2_min_clean_runs": 20
                    },
                    "circles": [
                        {"circle": "spouse_family", "members": ["spouse-1"]}
                    ],
                    "notes": "Owner baseline"
                }
            }""",
        )
        val parsed = SovereignParsers.parseConstitutionShow(showJson)
        assertEquals(3, parsed.version)
        assertEquals(50.25, parsed.constraints.maxTxUsd, 0.0001)
        assertEquals(250.5, parsed.constraints.maxDailySpendUsd, 0.0001)
        assertEquals(listOf("evil.example"), parsed.constraints.forbiddenDomains)
        assertEquals(listOf("blocked@example.com"), parsed.constraints.forbiddenRecipients)
        assertEquals(2, parsed.constraints.quietWindows.size)
        assertEquals("22:00", parsed.constraints.quietWindows[0].startHhmm)
        assertEquals("07:00", parsed.constraints.quietWindows[0].endHhmm)
        assertEquals("UTC", parsed.constraints.quietWindows[0].timezone)
        assertEquals("Asia/Jakarta", parsed.constraints.quietWindows[1].timezone)
        assertEquals(5, parsed.constraints.l1MinCleanRuns)
        assertEquals(20, parsed.constraints.l2MinCleanRuns)
        assertEquals("Owner baseline", parsed.constraints.notes)

        val updatedDoc = SovereignParsers.buildConstitutionSetDocument(
            current = parsed,
            maxTxUsd = 75.0,
            maxDailyUsd = 300.0,
            forbiddenDomains = listOf("evil.example", "phish.test"),
        )
        assertFalse("max_tx_usd" in updatedDoc)
        assertFalse("max_daily_spend_usd" in updatedDoc)
        val spendObj = updatedDoc["spend_limits"] as JsonObject
        assertEquals(75.0, (spendObj["max_tx_usd"] as JsonPrimitive).doubleOrNull!!, 0.0001)
        assertEquals(300.0, (spendObj["max_daily_spend_usd"] as JsonPrimitive).doubleOrNull!!, 0.0001)
        val qwArr = updatedDoc["quiet_windows"] as JsonArray
        assertEquals(2, qwArr.size)
        val firstQw = qwArr[0] as JsonObject
        assertEquals("22:00", (firstQw["start_hhmm"] as JsonPrimitive).content)
        assertEquals("07:00", (firstQw["end_hhmm"] as JsonPrimitive).content)
        assertEquals("UTC", (firstQw["timezone"] as JsonPrimitive).content)

        val roundTripped = SovereignParsers.parseConstitutionShow(
            buildJsonObject {
                put("owner_id", "owner")
                put("version", 4)
                put("document", updatedDoc)
            },
        )
        assertEquals(75.0, roundTripped.constraints.maxTxUsd, 0.0001)
        assertEquals(300.0, roundTripped.constraints.maxDailySpendUsd, 0.0001)
        assertEquals(listOf("evil.example", "phish.test"), roundTripped.constraints.forbiddenDomains)
        assertEquals(listOf("blocked@example.com"), roundTripped.constraints.forbiddenRecipients)
        assertEquals(parsed.constraints.quietWindows, roundTripped.constraints.quietWindows)
        assertEquals(5, roundTripped.constraints.l1MinCleanRuns)
        assertEquals(20, roundTripped.constraints.l2MinCleanRuns)
        assertEquals("Owner baseline", roundTripped.constraints.notes)
    }

    @Test
    fun delegationGrantIssueInputIncludesTaskIdAndOmitsMaxUses() {
        val payload = SovereignParsers.buildDelegationGrantIssueInput(
            actorId = " agent:researcher ",
            audience = " tool:read ",
            scopes = listOf(" read ", "", "mcp:list"),
            taskId = " task:daily-brief ",
            ttl = "15m",
            parentGrantId = "grant-parent-1",
        )
        assertEquals("agent:researcher", (payload["actor_id"] as JsonPrimitive).content)
        assertEquals("tool:read", (payload["audience"] as JsonPrimitive).content)
        assertEquals("task:daily-brief", (payload["task_id"] as JsonPrimitive).content)
        assertEquals("15m", (payload["ttl"] as JsonPrimitive).content)
        assertEquals("grant-parent-1", (payload["parent_grant_id"] as JsonPrimitive).content)
        assertEquals(
            listOf("read", "mcp:list"),
            (payload["scopes"] as JsonArray).map { (it as JsonPrimitive).content },
        )
        assertFalse("max_uses" in payload)
        assertFalse("owner_id" in payload)
    }

    @Test
    fun parsePrivacyStatusMatchesBackendContractFields() {
        val backendJson = Json.parseToJsonElement(
            """{
                "egress_scrub": true,
                "local_ner_enabled": true,
                "edge_route": "local-edge-gemma",
                "edge_healthy": true,
                "egress_zones": {
                    "claude-sonnet": "cloud",
                    "local-edge-gemma": "local"
                },
                "persona_modes": {
                    "main": "scrub_cloud",
                    "private": "local_only"
                },
                "replacement_counts": {
                    "email": 7,
                    "phone": 4,
                    "ssn": 1
                }
            }""",
        )
        val status = SovereignParsers.parsePrivacyStatus(backendJson)
        assertTrue(status.egressScrubEnabled)
        assertTrue(status.localNerEnabled)
        assertTrue(status.localModelHealthy)
        assertEquals("local-edge-gemma", status.localModelName)
        assertEquals(12L, status.scrubbedReplacementsTotal)
        assertEquals(mapOf("email" to 7L, "phone" to 4L, "ssn" to 1L), status.replacementCounts)
        assertEquals(mapOf("claude-sonnet" to "cloud", "local-edge-gemma" to "local"), status.egressZones)
        assertEquals(2, status.personas.size)
        assertEquals("main", status.personas[0].personaId)
        assertEquals("scrub_cloud", status.personas[0].effectiveMode)
        assertEquals("cloud", status.personas[0].egressZone)
        assertEquals("private", status.personas[1].personaId)
        assertEquals("local_only", status.personas[1].effectiveMode)
        assertEquals("local", status.personas[1].egressZone)
    }

    @Test
    fun pollBlindRelayMatchesGoBlindRelayCanonicalHmacAndTimestamp() = runBlocking {
        val groupRoot = ByteArray(32) { (it + 1).toByte() }
        val relayGroupId = AuraMeshCrypto.deriveRelayGroupId(groupRoot, "owner")
        val relayAuthKey = AuraMeshCrypto.deriveRelayAuthKey(groupRoot, "owner")
        assertEquals(
            "7af3c0b546da806d4d12337a99ffefc905c2297a31a3fbd195a5406a8a9437c6",
            relayGroupId,
        )

        assertEquals("1970-01-01T00:00:00Z", AuraMeshCrypto.formatUtcRfc3339Nano(0L))
        assertEquals("2023-11-14T22:13:20Z", AuraMeshCrypto.formatUtcRfc3339Nano(1_700_000_000_000L))
        assertEquals("2023-11-14T22:13:20.12Z", AuraMeshCrypto.formatUtcRfc3339Nano(1_700_000_000_120L))
        assertEquals("2026-12-21T19:00:00.123Z", AuraMeshCrypto.formatUtcRfc3339Nano(1_797_879_600_123L))
        assertEquals(
            "/v1/groups/$relayGroupId/frames?since=42&limit=512",
            AuraMeshCrypto.relayPullPath(relayGroupId, 42L, 512),
        )
        assertEquals(
            "/v1/groups/$relayGroupId/frames?since=42",
            AuraMeshCrypto.relayPullPath(relayGroupId, 42L, 0),
        )

        val store = InMemorySovereignStore()
        store.upsertMeshSyncCursor(
            MeshSyncCursorRecord(
                peerNodeId = "relay",
                lastAckedHlc = "",
                lastSenderSeq = 0L,
                lastRelaySeq = 42L,
                updatedAtMs = 1_797_879_600_000L,
            ),
        )

        var capturedGroupId = ""
        var capturedAfterSeq = -1L
        var capturedHmac = ""
        var capturedTimestamp = ""
        val capturingRelay = object : BlindRelayTransport {
            override suspend fun pullEnvelopes(
                relayGroupId: String,
                afterRelaySeq: Long,
                authHmac: String,
                timestamp: String,
            ): List<Pair<Long, MeshEnvelope>> {
                capturedGroupId = relayGroupId
                capturedAfterSeq = afterRelaySeq
                capturedHmac = authHmac
                capturedTimestamp = timestamp
                return emptyList()
            }
        }

        val coord = AuraMeshSyncCoordinator(
            store = store,
            relayGroupId = relayGroupId,
            relayAuthKey = relayAuthKey,
            relayTransport = capturingRelay,
            nowMs = { 1_797_879_600_123L },
        )

        coord.pollBlindRelay(emptyMap())

        assertEquals(relayGroupId, capturedGroupId)
        assertEquals(42L, capturedAfterSeq)
        assertEquals("2026-12-21T19:00:00.123Z", capturedTimestamp)
        assertEquals(
            "1fd89b511ffc794e319f4ff5ba23d3ddec3501050d4f29cabe53397788f3592a",
            capturedHmac,
        )
    }
}
