package dev.aura.mobile

import dev.aura.mobile.crypto.AuraCrypto
import dev.aura.mobile.crypto.HexCodec
import dev.aura.mobile.crypto.PlatformCrypto
import dev.aura.mobile.domain.ApprovalCoordinator
import dev.aura.mobile.domain.OutboxCoordinator
import dev.aura.mobile.domain.PairPollOutcome
import dev.aura.mobile.domain.PairingCoordinator
import dev.aura.mobile.domain.RevocationCoordinator
import dev.aura.mobile.network.AuraApiClient
import dev.aura.mobile.network.AuraRealtimeClient
import dev.aura.mobile.protocol.AppApiException
import dev.aura.mobile.protocol.ApprovalCardView
import dev.aura.mobile.protocol.ClarificationView
import dev.aura.mobile.protocol.SessionSummary
import dev.aura.mobile.protocol.TurnEvent
import dev.aura.mobile.security.AuraPalette
import dev.aura.mobile.security.AuraThemeMode
import dev.aura.mobile.security.DevicePublicKey
import dev.aura.mobile.security.HardwareKeyStore
import dev.aura.mobile.security.PairedDeviceState
import dev.aura.mobile.security.SecureCredentialStore
import dev.aura.mobile.security.UnlockSignature
import dev.aura.mobile.storage.AuraLocalStore
import dev.aura.mobile.storage.OutboxMessage
import dev.aura.mobile.storage.OutboxState
import io.ktor.client.engine.mock.MockEngine
import io.ktor.client.engine.mock.respond
import io.ktor.client.engine.mock.toByteArray
import io.ktor.http.ContentType
import io.ktor.http.HttpHeaders
import io.ktor.http.HttpStatusCode
import io.ktor.http.headersOf
import kotlinx.coroutines.test.runTest
import org.bouncycastle.crypto.generators.Ed25519KeyPairGenerator
import org.bouncycastle.crypto.params.Ed25519KeyGenerationParameters
import org.bouncycastle.crypto.params.Ed25519PrivateKeyParameters
import org.bouncycastle.crypto.params.Ed25519PublicKeyParameters
import org.bouncycastle.crypto.signers.Ed25519Signer
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Assert.fail
import org.junit.Test
import java.security.SecureRandom

class ApiAndCoordinatorsTest {

    @Test
    fun sessionEventsDecodePascalCaseAndAttachmentSendsRawBytes() = runTest {
        val expectedBytes = "hello-aura-attachment".encodeToByteArray()
        val expectedSha = HexCodec.encodeLower(PlatformCrypto.sha256(expectedBytes))
        var capturedPath = ""
        var capturedSha = ""
        var capturedUploadKey = ""
        var capturedSession = ""

        val engine = MockEngine { req ->
            capturedPath = req.url.encodedPath
            when {
                capturedPath == "/v1/app/sessions/main/app/abcdefghijklmnopqrstuvwxyz/events" -> {
                    assertEquals("Bearer aura_dev_test", req.headers[HttpHeaders.Authorization])
                    assertNull(req.url.parameters["token"])
                    respond(
                        content = """{"session_id":"main/app/abcdefghijklmnopqrstuvwxyz","events":[{"ID":"ev1","SessionID":"main/app/abcdefghijklmnopqrstuvwxyz","Sequence":7,"TurnID":"t1","Author":"assistant","Kind":"message.completed","SchemaVersion":1,"Payload":{"text":"done"},"CreatedAt":"2026-12-16T12:00:00Z"}]}""",
                        status = HttpStatusCode.OK,
                        headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                    )
                }
                capturedPath == "/v1/app/attachments" -> {
                    capturedSha = req.headers["X-Aura-Content-SHA256"].orEmpty()
                    capturedUploadKey = req.headers["X-Aura-Upload-Key"].orEmpty()
                    capturedSession = req.headers["X-Aura-Session"].orEmpty()
                    respond(
                        content = """{"session_id":"$capturedSession","upload_key":"$capturedUploadKey","sha256":"$capturedSha","kind":"file","primary_artifact_id":"att_123"}""",
                        status = HttpStatusCode.Created,
                        headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                    )
                }
                else -> respond("not found", HttpStatusCode.NotFound)
            }
        }

        val api = AuraApiClient(engine)
        val events = api.listSessionEvents(
            baseUrl = "https://aura.example.com",
            credential = "aura_dev_test",
            sessionId = "main/app/abcdefghijklmnopqrstuvwxyz",
        )
        assertEquals(1, events.events.size)
        assertEquals("ev1", events.events[0].id)
        assertEquals(7L, events.events[0].sequence)
        assertEquals("message.completed", events.events[0].kind)

        val uploaded = api.uploadAttachment(
            baseUrl = "https://aura.example.com",
            credential = "aura_dev_test",
            sessionId = "main/app/abcdefghijklmnopqrstuvwxyz",
            uploadKey = "up_001",
            filename = "notes.txt",
            mimeType = "text/plain",
            bytes = expectedBytes,
        )
        assertEquals(expectedSha, capturedSha)
        assertEquals("up_001", capturedUploadKey)
        assertEquals("att_123", uploaded.primaryArtifactId)
    }

    @Test
    fun pairingFlowVerifiesServerAndPersistsSingleClaimCredential() = runTest {
        val kpg = Ed25519KeyPairGenerator()
        kpg.init(Ed25519KeyGenerationParameters(SecureRandom()))
        val kp = kpg.generateKeyPair()
        val priv = kp.private as Ed25519PrivateKeyParameters
        val pubBytes = (kp.public as Ed25519PublicKeyParameters).encoded
        val fp = AuraCrypto.computeFingerprint(pubBytes)
        var pollCalls = 0

        val engine = MockEngine { req ->
            when (req.url.encodedPath) {
                "/v1/app/identity" -> {
                    val nonce = req.url.parameters["nonce"]!!
                    val msg = AuraCrypto.buildIdentityChallengeMessage(nonce, "https://aura.example.com")
                    val signer = Ed25519Signer()
                    signer.init(true, priv)
                    signer.update(msg, 0, msg.size)
                    val sig = PlatformCrypto.base64Encode(signer.generateSignature())
                    respond(
                        content = """{"protocol_version":1,"fingerprint":"$fp","public_key_ed25519":"${PlatformCrypto.base64Encode(pubBytes)}","public_base_url":"https://aura.example.com","nonce":"$nonce","signature":"$sig"}""",
                        status = HttpStatusCode.OK,
                        headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                    )
                }
                "/v1/app/pair/redeem" -> respond(
                    content = """{"request_id":"pair_abc123","poll_token":"poll_secret","expires_at":"2026-12-16T13:10:00Z"}""",
                    status = HttpStatusCode.Accepted,
                    headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                )
                "/v1/app/pair/status/pair_abc123" -> {
                    assertEquals("Bearer poll_secret", req.headers[HttpHeaders.Authorization])
                    pollCalls++
                    val body = if (pollCalls == 1) {
                        """{"request_id":"pair_abc123","state":"pending"}"""
                    } else {
                        """{"request_id":"pair_abc123","state":"approved","device_id":"dev123456789","credential":"aura_dev_dev123456789_secret"}"""
                    }
                    respond(
                        content = body,
                        status = HttpStatusCode.OK,
                        headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                    )
                }
                else -> respond("not found", HttpStatusCode.NotFound)
            }
        }

        val credStore = InMemoryCredentialStore()
        val keyStore = RecordingKeyStore()
        val coordinator = PairingCoordinator(AuraApiClient(engine), keyStore, credStore)

        val uri = "aura://pair?code=abcd2345-efgh6723ijkl4567&fp=$fp&url=https%3A%2F%2Faura.example.com&v=1"
        val verified = coordinator.verifyServerFromUri(uri)
        val pending = coordinator.redeem(verified, "Pixel 9 Pro", "android")
        assertTrue(coordinator.pollOnce(pending) is PairPollOutcome.Pending)
        val approved = coordinator.pollOnce(pending)
        assertTrue(approved is PairPollOutcome.Approved)
        assertEquals("dev123456789", credStore.load()?.deviceId)
        assertEquals("aura_dev_dev123456789_secret", credStore.load()?.credential)
        assertEquals(2, pending.matchNumber.length)
    }

    @Test
    fun pairingCoordinatorSendsMatchFieldOnlyWhenServerApiLevelSupportsIt() = runTest {
        for ((apiLevel, expectMatch) in listOf(1 to false, 2 to true)) {
            val kpg = Ed25519KeyPairGenerator()
            kpg.init(Ed25519KeyGenerationParameters(SecureRandom()))
            val kp = kpg.generateKeyPair()
            val priv = kp.private as Ed25519PrivateKeyParameters
            val pubBytes = (kp.public as Ed25519PublicKeyParameters).encoded
            val fp = AuraCrypto.computeFingerprint(pubBytes)
            var capturedRedeemBody = ""

            val engine = MockEngine { req ->
                when (req.url.encodedPath) {
                    "/v1/app/identity" -> {
                        val nonce = req.url.parameters["nonce"].orEmpty()
                        val msg = AuraCrypto.buildIdentityChallengeMessage(nonce, "https://aura.example.com")
                        val signer = Ed25519Signer()
                        signer.init(true, priv)
                        signer.update(msg, 0, msg.size)
                        val sig = PlatformCrypto.base64Encode(signer.generateSignature())
                        respond(
                            content = """{"protocol_version":1,"fingerprint":"$fp","public_key_ed25519":"${PlatformCrypto.base64Encode(pubBytes)}","public_base_url":"https://aura.example.com","nonce":"$nonce","signature":"$sig","api_level":$apiLevel}""",
                            status = HttpStatusCode.OK,
                            headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                        )
                    }
                    "/v1/app/pair/redeem" -> {
                        capturedRedeemBody = req.body.toByteArray().decodeToString()
                        respond(
                            content = """{"request_id":"pair_api_level_$apiLevel","poll_token":"poll_secret","expires_at":"2026-12-26T00:00:00Z"}""",
                            status = HttpStatusCode.Accepted,
                            headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                        )
                    }
                    else -> respond("not found", HttpStatusCode.NotFound)
                }
            }

            val coordinator = PairingCoordinator(AuraApiClient(engine), RecordingKeyStore(), InMemoryCredentialStore())
            val uri = "aura://pair?code=abcd2345-efgh6723ijkl4567&fp=$fp&url=https%3A%2F%2Faura.example.com&v=1"
            val verified = coordinator.verifyServerFromUri(uri)
            assertEquals(apiLevel, verified.apiLevel)
            val pending = coordinator.redeem(verified, "Pixel 9", "android")
            val wantNum = AuraCrypto.computePairMatchNumber(
                requestId = "pair_api_level_$apiLevel",
                keyAlg = "ecdsa_p256",
                publicKeyB64 = "BEBkftPV3zvjUuI0oiqndHieQffXL5C8Fh3ItAuxbeRNMwtjjMQCQSXdOnt4qvsKTvXp6C1f0xa8Xy8v/lWsBAA=",
                serverFingerprint = fp,
            )
            assertEquals(wantNum, pending.matchNumber)
            if (expectMatch) {
                assertTrue("expected match:1 in body: $capturedRedeemBody", capturedRedeemBody.contains("\"match\":1"))
            } else {
                assertFalse("expected no match field in body: $capturedRedeemBody", capturedRedeemBody.contains("\"match\""))
            }
        }
    }

    @Test
    fun outboxRetriesOfflineAndDeliversExactlyOnceWithSameIdempotencyKey() = runTest {
        val seenKeys = mutableListOf<String>()
        var failFirst = true
        val engine = MockEngine { req ->
            seenKeys.add(req.headers["Idempotency-Key"].orEmpty())
            if (failFirst) {
                failFirst = false
                respond(
                    content = """{"error":{"code":"unavailable","message":"temporarily offline"}}""",
                    status = HttpStatusCode.ServiceUnavailable,
                    headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                )
            } else {
                respond(
                    content = """{"turn_id":"appturn_1","session_id":"main/app/abcdefghijklmnopqrstuvwxyz","state":"accepted"}""",
                    status = HttpStatusCode.Accepted,
                    headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                )
            }
        }

        val local = InMemoryLocalStore()
        val creds = InMemoryCredentialStore().apply {
            save(
                PairedDeviceState(
                    baseUrl = "https://aura.example.com",
                    serverFingerprint = "sha256:" + "a".repeat(64),
                    deviceId = "dev1",
                    credential = "aura_dev_1",
                    deviceName = "Android",
                    publicKeyAlg = "ecdsa_p256",
                ),
            )
        }
        val outbox = OutboxCoordinator(AuraApiClient(engine), local, creds) { 1_700_000_000_000L }
        val queued = outbox.enqueue("main/app/abcdefghijklmnopqrstuvwxyz", "test offline message")
        assertEquals(0, outbox.flushAll())
        assertEquals(1, local.listPendingOutbox().size)

        assertEquals(1, outbox.flushAll())
        assertEquals(0, local.listPendingOutbox().size)
        assertEquals(0, outbox.flushAll())
        assertEquals(listOf(queued.idempotencyKey, queued.idempotencyKey), seenKeys)
    }

    @Test
    fun approvalRejectSkipsBiometricAndHighRiskApproveSignsChallenge() = runTest {
        val digest = "d".repeat(64)
        val challengeNonce = "e".repeat(64)
        var challengeRequested = false
        var lastResolveBody = ""

        val engine = MockEngine { req ->
            when (req.url.encodedPath) {
                "/v1/app/approvals/tok_high/challenge" -> {
                    challengeRequested = true
                    respond(
                        content = """{"nonce":"$challengeNonce","token_id":"tok_high","device_id":"dev1","arguments_digest":"$digest","expires_at":"2026-12-16T13:01:00Z"}""",
                        status = HttpStatusCode.OK,
                        headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                    )
                }
                "/v1/app/approvals/tok_high/resolve" -> {
                    lastResolveBody = (req.body as io.ktor.http.content.TextContent).text
                    respond(
                        content = """{"token_id":"tok_high","decision":"approved","resolved_at":"2026-12-16T13:00:05Z"}""",
                        status = HttpStatusCode.OK,
                        headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                    )
                }
                else -> respond("not found", HttpStatusCode.NotFound)
            }
        }

        val keyStore = RecordingKeyStore()
        val creds = InMemoryCredentialStore().apply {
            save(
                PairedDeviceState(
                    baseUrl = "https://aura.example.com",
                    serverFingerprint = "sha256:" + "a".repeat(64),
                    deviceId = "dev1",
                    credential = "aura_dev_1",
                    deviceName = "Android",
                    publicKeyAlg = "ecdsa_p256",
                ),
            )
        }
        val local = InMemoryLocalStore()
        val coordinator = ApprovalCoordinator(AuraApiClient(engine), keyStore, creds, local)

        val card = ApprovalCardView(
            tokenId = "tok_high",
            riskClass = "destructive",
            unlockRequired = true,
            toolName = "exec",
            argumentsDigest = digest,
        )

        coordinator.reject(card)
        assertEquals(0, keyStore.signCalls)
        assertFalse(challengeRequested)

        coordinator.approve(card)
        assertTrue(challengeRequested)
        assertEquals(1, keyStore.signCalls)
        assertTrue(lastResolveBody.contains("asn1_der"))
    }

    @Test
    fun deviceRevoked401TriggersWipeAcrossStoresAndHardwareKey() = runTest {
        var revokedTriggered = false
        val engine = MockEngine {
            respond(
                content = """{"error":{"code":"device_revoked","message":"device was revoked"}}""",
                status = HttpStatusCode.Unauthorized,
                headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
            )
        }
        val local = InMemoryLocalStore()
        val creds = InMemoryCredentialStore().apply {
            save(
                PairedDeviceState(
                    baseUrl = "https://aura.example.com",
                    serverFingerprint = "sha256:" + "a".repeat(64),
                    deviceId = "dev1",
                    credential = "aura_dev_1",
                    deviceName = "Android",
                    publicKeyAlg = "ecdsa_p256",
                ),
            )
        }
        val keyStore = RecordingKeyStore()
        lateinit var revoker: RevocationCoordinator
        val api = AuraApiClient(engine) {
            revokedTriggered = true
            revoker.wipeOnRevocation()
        }
        val realtime = AuraRealtimeClient(api.httpClient)
        revoker = RevocationCoordinator(realtime, local, creds, keyStore)

        local.enqueueOutbox(OutboxMessage("k1", "main/app/abcdefghijklmnopqrstuvwxyz", "hi", createdAtMs = 1L))
        try {
            api.listSessions("https://aura.example.com", "aura_dev_1")
            fail("expected AppApiException")
        } catch (e: AppApiException) {
            assertTrue(e.isRevokedOrExpired)
        }
        assertTrue(revokedTriggered)
        assertNull(creds.load())
        assertTrue(local.listPendingOutbox().isEmpty())
        assertTrue(keyStore.deleted)
    }

    private class RecordingKeyStore : HardwareKeyStore {
        var signCalls: Int = 0
        var deleted: Boolean = false

        override suspend fun ensureUnlockKeyPair(): DevicePublicKey =
            DevicePublicKey(
                algorithm = "ecdsa_p256",
                publicKeyB64 = "BEBkftPV3zvjUuI0oiqndHieQffXL5C8Fh3ItAuxbeRNMwtjjMQCQSXdOnt4qvsKTvXp6C1f0xa8Xy8v/lWsBAA=",
            )

        override suspend fun signApprovalUnlock(
            canonicalMessage: ByteArray,
            promptTitle: String,
            promptSubtitle: String,
        ): UnlockSignature {
            signCalls++
            return UnlockSignature(sigFormat = "asn1_der", signatureB64 = "MEQCIA==")
        }

        override suspend fun deleteUnlockKey() {
            deleted = true
        }
    }

    private class InMemoryCredentialStore : SecureCredentialStore {
        private var state: PairedDeviceState? = null
        override suspend fun load(): PairedDeviceState? = state
        override suspend fun save(state: PairedDeviceState) { this.state = state }
        override suspend fun updateCursor(hubEpoch: String, lastWsSeq: Long) {
            state = state?.copy(hubEpoch = hubEpoch, lastWsSeq = lastWsSeq)
        }
        override suspend fun updatePreferences(
            appLockEnabled: Boolean?,
            palette: AuraPalette?,
            themeMode: AuraThemeMode?,
            quietHoursEnabled: Boolean?,
        ) {
            state = state?.copy(
                appLockEnabled = appLockEnabled ?: state!!.appLockEnabled,
                palette = palette ?: state!!.palette,
                themeMode = themeMode ?: state!!.themeMode,
                quietHoursEnabled = quietHoursEnabled ?: state!!.quietHoursEnabled,
            )
        }
        override suspend fun wipeAll() { state = null }
    }

    private class InMemoryLocalStore : AuraLocalStore {
        private val sessions = LinkedHashMap<String, SessionSummary>()
        private val events = LinkedHashMap<String, MutableList<TurnEvent>>()
        private val approvals = LinkedHashMap<String, ApprovalCardView>()
        private val clarifications = LinkedHashMap<String, ClarificationView>()
        private val outbox = LinkedHashMap<String, OutboxMessage>()

        override suspend fun upsertSessions(sessions: List<SessionSummary>) {
            sessions.forEach { this.sessions[it.id] = it }
        }
        override suspend fun listSessions(): List<SessionSummary> = sessions.values.toList()
        override suspend fun upsertEvents(sessionId: String, events: List<TurnEvent>) {
            val list = this.events.getOrPut(sessionId) { mutableListOf() }
            list.addAll(events)
        }
        override suspend fun listEvents(sessionId: String): List<TurnEvent> = events[sessionId].orEmpty()
        override suspend fun latestEventSequence(sessionId: String): Long =
            events[sessionId]?.maxOfOrNull { it.sequence } ?: 0L
        override suspend fun replaceOpenApprovals(approvals: List<ApprovalCardView>) {
            approvals.forEach { this.approvals[it.tokenId] = it }
        }
        override suspend fun upsertApproval(approval: ApprovalCardView) { approvals[approval.tokenId] = approval }
        override suspend fun listApprovals(): List<ApprovalCardView> = approvals.values.toList()
        override suspend fun replaceOpenClarifications(clarifications: List<ClarificationView>) {
            clarifications.forEach { this.clarifications[it.tokenId] = it }
        }
        override suspend fun upsertClarification(clarification: ClarificationView) {
            clarifications[clarification.tokenId] = clarification
        }
        override suspend fun listClarifications(): List<ClarificationView> = clarifications.values.toList()
        override suspend fun enqueueOutbox(message: OutboxMessage) { outbox[message.idempotencyKey] = message }
        override suspend fun listPendingOutbox(): List<OutboxMessage> =
            outbox.values.filter { it.state == OutboxState.QUEUED || it.state == OutboxState.SENDING }
        override suspend fun listOutboxForSession(sessionId: String): List<OutboxMessage> =
            outbox.values.filter { it.sessionId == sessionId && it.state != OutboxState.SENT }
        override suspend fun markOutboxState(idempotencyKey: String, state: OutboxState, attempts: Int, lastError: String?) {
            val cur = outbox[idempotencyKey] ?: return
            outbox[idempotencyKey] = cur.copy(state = state, attempts = attempts, lastError = lastError)
        }
        override suspend fun deleteOutbox(idempotencyKey: String) { outbox.remove(idempotencyKey) }
        override suspend fun wipeAll() {
            sessions.clear(); events.clear(); approvals.clear(); clarifications.clear(); outbox.clear()
        }
    }
}
