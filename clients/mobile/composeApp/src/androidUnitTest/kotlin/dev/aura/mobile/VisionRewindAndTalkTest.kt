package dev.aura.mobile

import dev.aura.mobile.domain.ApprovalCoordinator
import dev.aura.mobile.domain.OperationCoordinator
import dev.aura.mobile.domain.OutboxCoordinator
import dev.aura.mobile.domain.PairingCoordinator
import dev.aura.mobile.domain.RevocationCoordinator
import dev.aura.mobile.network.AuraApiClient
import dev.aura.mobile.network.AuraRealtimeClient
import dev.aura.mobile.network.RealtimeConnectionState
import dev.aura.mobile.protocol.ApprovalCardView
import dev.aura.mobile.protocol.AuraWireJson
import dev.aura.mobile.protocol.BinaryVideoFrame
import dev.aura.mobile.protocol.ClarificationView
import dev.aura.mobile.protocol.HubFrame
import dev.aura.mobile.protocol.SessionSummary
import dev.aura.mobile.protocol.TalkVisionSource
import dev.aura.mobile.protocol.TurnEvent
import dev.aura.mobile.protocol.VideoFrameRateLimiter
import dev.aura.mobile.protocol.computeBoundedVideoDimensions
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
import dev.aura.mobile.ui.state.AuraAppController
import io.ktor.client.engine.mock.MockEngine
import io.ktor.client.engine.mock.MockEngineConfig
import io.ktor.client.engine.mock.respond
import io.ktor.http.ContentType
import io.ktor.http.HttpHeaders
import io.ktor.http.HttpStatusCode
import io.ktor.http.content.TextContent
import io.ktor.http.headersOf
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.UnconfinedTestDispatcher
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.jsonPrimitive
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

@OptIn(ExperimentalCoroutinesApi::class)
class VisionRewindAndTalkTest {

    private fun testPairedState(capabilities: List<String> = listOf("chat", "approvals", "voice", "canvas", "vision")) =
        PairedDeviceState(
            baseUrl = "https://aura.example.com",
            serverFingerprint = "sha256:${"a".repeat(64)}",
            deviceId = "dev_test_001",
            credential = "aura_dev_secret",
            deviceName = "Pixel Test",
            publicKeyAlg = "ecdsa_p256",
            capabilities = capabilities,
        )

    private class FakeCredStore(var current: PairedDeviceState? = null) : SecureCredentialStore {
        override suspend fun load(): PairedDeviceState? = current
        override suspend fun save(state: PairedDeviceState) { current = state }
        override suspend fun updateCursor(hubEpoch: String, lastWsSeq: Long) {
            current = current?.copy(hubEpoch = hubEpoch, lastWsSeq = lastWsSeq)
        }
        override suspend fun updatePreferences(
            appLockEnabled: Boolean?,
            palette: AuraPalette?,
            themeMode: AuraThemeMode?,
        ) = Unit
        override suspend fun wipeAll() { current = null }
    }

    private class FakeHardwareKeyStore : HardwareKeyStore {
        override suspend fun ensureUnlockKeyPair() = DevicePublicKey("ecdsa_p256", "dGVzdA==")
        override suspend fun signApprovalUnlock(
            canonicalMessage: ByteArray,
            promptTitle: String,
            promptSubtitle: String,
        ) = UnlockSignature("ecdsa_p256_raw_rs", "c2ln")
        override suspend fun deleteUnlockKey() = Unit
    }

    private class FakeLocalStore : AuraLocalStore {
        val sessions = mutableListOf<SessionSummary>()
        val eventsBySession = mutableMapOf<String, List<TurnEvent>>()
        val outbox = mutableListOf<OutboxMessage>()

        override suspend fun upsertSessions(sessions: List<SessionSummary>) {
            this.sessions.clear()
            this.sessions.addAll(sessions)
        }
        override suspend fun listSessions(): List<SessionSummary> = sessions.toList()
        override suspend fun upsertEvents(sessionId: String, events: List<TurnEvent>) {
            eventsBySession[sessionId] = events
        }
        override suspend fun listEvents(sessionId: String): List<TurnEvent> = eventsBySession[sessionId].orEmpty()
        override suspend fun latestEventSequence(sessionId: String): Long = eventsBySession[sessionId]?.maxOfOrNull { it.sequence } ?: 0L
        override suspend fun replaceOpenApprovals(approvals: List<ApprovalCardView>) = Unit
        override suspend fun upsertApproval(approval: ApprovalCardView) = Unit
        override suspend fun listApprovals(): List<ApprovalCardView> = emptyList()
        override suspend fun replaceOpenClarifications(clarifications: List<ClarificationView>) = Unit
        override suspend fun upsertClarification(clarification: ClarificationView) = Unit
        override suspend fun listClarifications(): List<ClarificationView> = emptyList()
        override suspend fun enqueueOutbox(message: OutboxMessage) {
            outbox.removeAll { it.idempotencyKey == message.idempotencyKey }
            outbox.add(message)
        }
        override suspend fun listPendingOutbox(): List<OutboxMessage> = outbox.filter { it.state != OutboxState.SENT }
        override suspend fun listOutboxForSession(sessionId: String): List<OutboxMessage> =
            outbox.filter { it.sessionId == sessionId && it.state != OutboxState.SENT }
        override suspend fun markOutboxState(idempotencyKey: String, state: OutboxState, attempts: Int, lastError: String?) {
            val idx = outbox.indexOfFirst { it.idempotencyKey == idempotencyKey }
            if (idx >= 0) {
                outbox[idx] = outbox[idx].copy(state = state, attempts = attempts, lastError = lastError)
            }
        }
        override suspend fun deleteOutbox(idempotencyKey: String) {
            outbox.removeAll { it.idempotencyKey == idempotencyKey }
        }
        override suspend fun wipeAll() {
            sessions.clear()
            eventsBySession.clear()
            outbox.clear()
        }
    }

    @Test
    fun binaryVideoFrameEncodesAndDecodesExactWireLayout() {
        val jpeg = byteArrayOf(0xFF.toByte(), 0xD8.toByte(), 0x01, 0x02, 0xFF.toByte(), 0xD9.toByte())
        val flags = (BinaryVideoFrame.FLAG_SNAPSHOT.toInt() or BinaryVideoFrame.FLAG_SCREEN_SHARE.toInt()).toByte()
        val frame = BinaryVideoFrame(
            tag = BinaryVideoFrame.TAG_IN,
            flags = flags,
            seq = 0x01020304u,
            codecId = BinaryVideoFrame.CODEC_JPEG,
            width = 640u,
            height = 480u,
            payload = jpeg,
        )
        val encoded = BinaryVideoFrame.encode(frame)
        assertEquals(BinaryVideoFrame.HEADER_BYTES + jpeg.size, encoded.size)
        assertEquals(0x12.toByte(), encoded[0])
        assertEquals(0x03.toByte(), encoded[1])
        assertEquals(0x01.toByte(), encoded[2])
        assertEquals(0x02.toByte(), encoded[3])
        assertEquals(0x03.toByte(), encoded[4])
        assertEquals(0x04.toByte(), encoded[5])
        assertEquals(0x00.toByte(), encoded[6])
        assertEquals(0x01.toByte(), encoded[7])
        assertEquals(0x02.toByte(), encoded[8])
        assertEquals(0x80.toByte(), encoded[9])
        assertEquals(0x01.toByte(), encoded[10])
        assertEquals(0xE0.toByte(), encoded[11])

        val decoded = BinaryVideoFrame.decode(encoded)
        assertEquals(frame, decoded)
        assertArrayEquals(jpeg, decoded.payload)
    }

    @Test
    fun binaryVideoFrameRejectsOversizedDimensionsPayloadAndReservedFlags() {
        val smallJpeg = byteArrayOf(1, 2, 3)
        assertTrue(
            runCatching {
                BinaryVideoFrame.encode(
                    BinaryVideoFrame(seq = 1u, width = 1025u, height = 512u, payload = smallJpeg),
                )
            }.isFailure,
        )
        assertTrue(
            runCatching {
                BinaryVideoFrame.encode(
                    BinaryVideoFrame(seq = 1u, width = 640u, height = 480u, payload = ByteArray(BinaryVideoFrame.MAX_PAYLOAD_BYTES + 1) { 1 }),
                )
            }.isFailure,
        )
        assertTrue(
            runCatching {
                BinaryVideoFrame.encode(
                    BinaryVideoFrame(flags = 0x04, seq = 1u, width = 640u, height = 480u, payload = smallJpeg),
                )
            }.isFailure,
        )

        val (bw, bh) = computeBoundedVideoDimensions(2048, 1024)
        assertEquals(1024, bw)
        assertEquals(512, bh)

        val limiter = VideoFrameRateLimiter(maxFps = 1)
        assertTrue(limiter.tryAcquire(1000L))
        assertFalse(limiter.tryAcquire(1500L))
        assertTrue(limiter.tryAcquire(1500L, force = true))
        assertTrue(limiter.tryAcquire(2600L))
    }

    @Test
    fun effortHintPersistsInOutboxAndRewindFlowSwitchesSession() = runTest {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        val sid = "main/app/aaaaaaaaaaaaaaaaaaaaaaaaaa"
        val newSid = "main/app/bbbbbbbbbbbbbbbbbbbbbbbbbb"
        val credStore = FakeCredStore(testPairedState())
        val localStore = FakeLocalStore()
        localStore.sessions.add(SessionSummary(id = sid, title = "Main"))
        var sentEffortHint: String? = null

        val engine = MockEngine(
            MockEngineConfig().apply {
                this.dispatcher = dispatcher
                addHandler { req ->
                    val body = (req.body as? TextContent)?.text.orEmpty()
                    when (req.url.encodedPath) {
                        "/v1/app/sessions/$sid/messages" -> {
                            val obj = AuraWireJson.parseToJsonElement(body) as JsonObject
                            sentEffortHint = obj["effort_hint"]?.jsonPrimitive?.content
                            respond(
                                content = """{"kind":"turn","turn_id":"t1","session_id":"$sid","state":"queued","effort_hint":"high"}""",
                                status = HttpStatusCode.Accepted,
                                headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                            )
                        }
                        "/v1/app/operations/sessions.rewind" -> {
                            val isDryRun = body.contains("\"dry_run\":true")
                            val hasTarget = body.contains("\"target\":\"cp-1\"")
                            val payload = when {
                                !hasTarget -> """{"kind":"operation","operation_id":"sessions.rewind","performed":true,"data":{"session_id":"$sid","mode":"both","checkpoints":[{"id":"cp-1","kind":"pre_turn","event_sequence":5,"file_count":3,"label":"Before refactor","created_at":"2026-12-19T12:00:00Z"}]}}"""
                                isDryRun -> """{"kind":"operation","operation_id":"sessions.rewind","performed":true,"data":{"session_id":"$sid","mode":"both","dry_run":true,"checkpoint_id":"cp-1","workspace_diff":{"added":["a.kt"],"modified":["b.kt"],"deleted":[],"total_changes":2,"diff_stat":"2 files changed"}}}"""
                                else -> """{"kind":"operation","operation_id":"sessions.rewind","performed":true,"lines":["Rewound to cp-1"],"data":{"session_id":"$sid","mode":"both","dry_run":false,"checkpoint_id":"cp-1","new_session_id":"$newSid"}}"""
                            }
                            respond(payload, HttpStatusCode.OK, headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()))
                        }
                        "/v1/app/operations/sessions.rewind/preview" -> respond(
                            content = """{"operation_id":"sessions.rewind","request_digest":"${"a".repeat(64)}","preview_digest":"${"b".repeat(64)}","lines":["Rewind to cp-1"],"unlock_required":true,"risk":"destructive","input":{"session":"$sid","target":"cp-1","mode":"both","dry_run":false},"unlock_challenge":{"nonce":"${"c".repeat(32)}","operation_id":"sessions.rewind","device_id":"dev_test_001","request_digest":"${"a".repeat(64)}","preview_digest":"${"b".repeat(64)}"}}""",
                            status = HttpStatusCode.OK,
                            headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                        )
                        else -> respond(
                            """{"sessions":[],"events":[],"approvals":[],"clarifications":[]}""",
                            HttpStatusCode.OK,
                            headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                        )
                    }
                }
            },
        )
        val api = AuraApiClient(engine)
        val realtime = AuraRealtimeClient(api.httpClient, ioDispatcher = dispatcher)
        realtime.setStateForTest(RealtimeConnectionState.CONNECTED)
        val hw = FakeHardwareKeyStore()
        val ops = OperationCoordinator(api, hw, credStore, localStore)
        val controller = AuraAppController(
            scope = backgroundScope,
            api = api,
            realtime = realtime,
            localStore = localStore,
            credentialStore = credStore,
            pairingCoordinator = PairingCoordinator(api, hw, credStore),
            outboxCoordinator = OutboxCoordinator(api, localStore, credStore) { 1_000L },
            approvalCoordinator = ApprovalCoordinator(api, hw, credStore, localStore),
            revocationCoordinator = RevocationCoordinator(realtime, localStore, credStore, hw),
            operationCoordinator = ops,
        )

        controller.start()
        runCurrent()
        controller.openSession(SessionSummary(id = sid, origin = "app"))
        runCurrent()

        controller.setDefaultDeliveryMode("steer")
        runCurrent()
        assertEquals("steer", credStore.current?.defaultDeliveryMode)

        controller.selectEffortHint("high")
        controller.sendMessage("Analyze architecture")
        runCurrent()
        assertEquals("high", sentEffortHint)

        controller.openRewindSheet()
        runCurrent()
        assertEquals(1, controller.state.value.rewindSheet?.checkpoints?.size)

        controller.selectRewindCheckpoint("cp-1", "both")
        runCurrent()
        assertEquals(2, controller.state.value.rewindSheet?.previewDiff?.totalChanges)

        controller.confirmRewindWithBiometrics()
        runCurrent()
        assertEquals("sessions.rewind", controller.state.value.confirmingOperation?.operationId)

        controller.confirmOperationWithBiometrics()
        runCurrent()
        assertEquals(newSid, controller.state.value.activeSessionId)
        assertNull(controller.state.value.rewindSheet)
    }

    @Test
    fun talkVisionCapabilityGatingTaintAndWorkerCancelFlow() = runTest(UnconfinedTestDispatcher()) {
        val sentAudioFrames = mutableListOf<Pair<String, JsonElement>>()
        val sentVideoFrames = mutableListOf<BinaryVideoFrame>()
        val noVisionStore = FakeCredStore(testPairedState(capabilities = listOf("chat", "voice")))
        val localStore = FakeLocalStore()
        val api = AuraApiClient(MockEngine { respond("{}", HttpStatusCode.OK) })
        val realtime = AuraRealtimeClient(api.httpClient)
        val hw = FakeHardwareKeyStore()

        val controllerNoVision = AuraAppController(
            scope = backgroundScope,
            api = api,
            realtime = realtime,
            localStore = localStore,
            credentialStore = noVisionStore,
            pairingCoordinator = PairingCoordinator(api, hw, noVisionStore),
            outboxCoordinator = OutboxCoordinator(api, localStore, noVisionStore) { 5_000L },
            approvalCoordinator = ApprovalCoordinator(api, hw, noVisionStore, localStore),
            revocationCoordinator = RevocationCoordinator(realtime, localStore, noVisionStore, hw),
            sendAudioJsonFrame = { type, _, payload ->
                sentAudioFrames += type to payload
                true
            },
            sendVideoBinaryFrame = { frame ->
                sentVideoFrames += frame
                true
            },
            nowMs = { 5_000L },
        )
        controllerNoVision.start()
        runCurrent()
        controllerNoVision.enterTalkMode()
        runCurrent()
        assertFalse(controllerNoVision.state.value.talk.visionCapabilityGranted)
        controllerNoVision.toggleTalkCamera()
        assertEquals(TalkVisionSource.NONE, controllerNoVision.state.value.talk.visionSource)

        val visionStore = FakeCredStore(testPairedState(capabilities = listOf("chat", "voice", "vision")))
        val controller = AuraAppController(
            scope = backgroundScope,
            api = api,
            realtime = realtime,
            localStore = localStore,
            credentialStore = visionStore,
            pairingCoordinator = PairingCoordinator(api, hw, visionStore),
            outboxCoordinator = OutboxCoordinator(api, localStore, visionStore) { 5_000L },
            approvalCoordinator = ApprovalCoordinator(api, hw, visionStore, localStore),
            revocationCoordinator = RevocationCoordinator(realtime, localStore, visionStore, hw),
            sendAudioJsonFrame = { type, _, payload ->
                sentAudioFrames += type to payload
                true
            },
            sendVideoBinaryFrame = { frame ->
                sentVideoFrames += frame
                true
            },
            nowMs = { 5_000L },
        )
        controller.start()
        runCurrent()
        controller.enterTalkMode()
        runCurrent()
        controller.toggleTalkCamera()
        assertFalse(controller.state.value.talk.visionTainted)
        controller.onTalkVideoFrameCaptured(byteArrayOf(0xFF.toByte(), 0xD8.toByte(), 0x01), 640, 480)
        runCurrent()
        assertEquals(0, sentVideoFrames.size)

        controller.handleHubFrame(
            HubFrame(
                stream = "audio",
                type = "talk.error",
                payload = AuraWireJson.parseToJsonElement("""{"talk_id":"","code":"vision_not_enabled","message":"Vision disabled by server","fallback":"text_only"}"""),
            ),
        )
        runCurrent()
        assertEquals(TalkVisionSource.NONE, controller.state.value.talk.visionSource)
        assertFalse(controller.state.value.talk.visionActive)

        controller.handleHubFrame(
            HubFrame(
                stream = "audio",
                type = "talk.started",
                payload = AuraWireJson.parseToJsonElement("""{"talk_id":"tk-1","session_id":"s1","mode":"two_way","effective_stt":"server","effective_tts":"server","generation_id":1,"vision_active":true}"""),
            ),
        )
        runCurrent()
        assertTrue(controller.state.value.talk.visionCapabilityGranted)
        assertTrue(controller.state.value.talk.visionActive)
        controller.toggleTalkCamera()
        assertEquals(TalkVisionSource.CAMERA_BACK, controller.state.value.talk.visionSource)
        assertTrue(controller.state.value.talk.visionTainted)

        controller.onTalkVideoFrameCaptured(byteArrayOf(0xFF.toByte(), 0xD8.toByte(), 0x01), 640, 480)
        runCurrent()
        assertEquals(1, sentVideoFrames.size)
        assertEquals(BinaryVideoFrame.TAG_IN, sentVideoFrames.first().tag)

        controller.stopTalkVision()
        assertEquals(TalkVisionSource.NONE, controller.state.value.talk.visionSource)
        assertTrue(controller.state.value.talk.visionTainted)

        controller.handleHubFrame(
            HubFrame(
                stream = "audio",
                type = "talk.worker_status",
                payload = AuraWireJson.parseToJsonElement("""{"talk_id":"tk-1","call_id":"call-9","generation_id":1,"tool_name":"web_search","state":"running","summary":"Searching docs"}"""),
            ),
        )
        runCurrent()
        assertEquals(1, controller.state.value.talk.activeWorkers.size)

        controller.cancelTalkWorker("call-9")
        runCurrent()
        assertTrue(sentAudioFrames.any { it.first == "talk.worker_cancel" && it.second.toString().contains("call-9") })

        controller.handleHubFrame(
            HubFrame(
                stream = "audio",
                type = "talk.terminated",
                payload = AuraWireJson.parseToJsonElement("""{"talk_id":"tk-1","reason":"budget_exceeded","message":"Budget exhausted"}"""),
            ),
        )
        runCurrent()
        assertFalse(controller.state.value.talk.active)
        assertEquals("budget_exceeded", controller.state.value.talk.terminatedReason)
    }
}
