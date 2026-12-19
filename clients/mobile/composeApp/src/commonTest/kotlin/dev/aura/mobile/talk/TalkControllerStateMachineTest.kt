package dev.aura.mobile.talk

import dev.aura.mobile.domain.ApprovalCoordinator
import dev.aura.mobile.domain.OutboxCoordinator
import dev.aura.mobile.domain.PairingCoordinator
import dev.aura.mobile.domain.RevocationCoordinator
import dev.aura.mobile.network.AuraApiClient
import dev.aura.mobile.network.AuraRealtimeClient
import dev.aura.mobile.protocol.ApprovalCardView
import dev.aura.mobile.protocol.AuraWireJson
import dev.aura.mobile.protocol.BinaryAudioFrame
import dev.aura.mobile.protocol.ClarificationView
import dev.aura.mobile.protocol.HubFrame
import dev.aura.mobile.protocol.SessionSummary
import dev.aura.mobile.protocol.TalkBackend
import dev.aura.mobile.protocol.TalkBargeInAction
import dev.aura.mobile.protocol.TalkMode
import dev.aura.mobile.protocol.TalkPhase
import dev.aura.mobile.protocol.TalkPreferences
import dev.aura.mobile.protocol.TalkTtsMode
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
import dev.aura.mobile.ui.state.AppRoute
import dev.aura.mobile.ui.state.AuraAppController
import io.ktor.client.engine.mock.MockEngine
import io.ktor.client.engine.mock.MockEngineConfig
import io.ktor.client.engine.mock.respond
import io.ktor.http.ContentType
import io.ktor.http.HttpHeaders
import io.ktor.http.HttpStatusCode
import io.ktor.http.headersOf
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.TestScope
import kotlinx.coroutines.test.UnconfinedTestDispatcher
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.jsonPrimitive
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

@OptIn(ExperimentalCoroutinesApi::class)
class TalkControllerStateMachineTest {

    private data class SentAudioJson(
        val type: String,
        val sessionId: String?,
        val payload: JsonObject,
    )

    private class FakeTts : DeviceSpeechSynthesizer {
        data class Chunk(
            val generationId: Long,
            val seq: Int,
            val text: String,
            val final: Boolean,
            val onStart: () -> Unit,
            val onDone: (Boolean) -> Unit,
        )

        override val isReady: Boolean = true
        val chunks = mutableListOf<Chunk>()
        var stopCount = 0

        override fun enqueueChunk(
            generationId: Long,
            seq: Int,
            text: String,
            languageHint: String,
            final: Boolean,
            onStart: () -> Unit,
            onDone: (finalChunk: Boolean) -> Unit,
        ) {
            chunks.add(Chunk(generationId, seq, text, final, onStart, onDone))
        }

        override fun stop() {
            stopCount++
        }

        override fun release() = Unit
    }

    private class Harness(scope: TestScope) {
        val sentJson = mutableListOf<SentAudioJson>()
        val playedBinaryFrames = mutableListOf<BinaryAudioFrame>()
        val fakeTts = FakeTts()
        var stopPlaybackCount = 0
        val creds = MemCredStore()
        val local = MemLocalStore()
        val keys = MemKeyStore()
        val realtime: AuraRealtimeClient
        val controller: AuraAppController

        init {
            val dispatcher = UnconfinedTestDispatcher(scope.testScheduler)
            val engine = MockEngine(
                MockEngineConfig().apply {
                    this.dispatcher = dispatcher
                    addHandler { req ->
                        val jsonHeaders = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString())
                        when (req.url.encodedPath) {
                            "/v1/app/sessions" -> respond("""{"sessions":[]}""", HttpStatusCode.OK, jsonHeaders)
                            "/v1/app/approvals" -> respond("""{"approvals":[]}""", HttpStatusCode.OK, jsonHeaders)
                            "/v1/app/clarifications" -> respond("""{"clarifications":[]}""", HttpStatusCode.OK, jsonHeaders)
                            else -> respond("{}", HttpStatusCode.OK, jsonHeaders)
                        }
                    }
                },
            )
            val api = AuraApiClient(engine)
            val rt = AuraRealtimeClient(api.httpClient)
            realtime = rt
            controller = AuraAppController(
                scope = scope.backgroundScope,
                api = api,
                realtime = rt,
                localStore = local,
                credentialStore = creds,
                pairingCoordinator = PairingCoordinator(api, keys, creds),
                outboxCoordinator = OutboxCoordinator(api, local, creds) { 1000L },
                approvalCoordinator = ApprovalCoordinator(api, keys, creds, local),
                revocationCoordinator = RevocationCoordinator(rt, local, creds, keys),
                onOutboundAudioFrame = { frame -> playedBinaryFrames.add(frame) },
                onStopAudioPlayback = { stopPlaybackCount++ },
                deviceSpeechSynthesizer = fakeTts,
                sendAudioJsonFrame = { type, sid, payload ->
                    sentJson.add(SentAudioJson(type, sid, payload as JsonObject))
                    true
                },
            )
        }

        suspend fun bootPaired() {
            creds.save(
                PairedDeviceState(
                    baseUrl = "https://aura.example.com",
                    serverFingerprint = "sha256:" + "c".repeat(64),
                    deviceId = "dev1",
                    credential = "aura_dev_1",
                    deviceName = "Pixel",
                    publicKeyAlg = "ecdsa_p256",
                ),
            )
            controller.start()
        }

        suspend fun deliverAudioFrame(type: String, payloadJson: String) {
            val frame = AuraWireJson.decodeFromString<HubFrame>(
                """{"stream":"audio","type":"$type","payload":$payloadJson}""",
            )
            controller.handleHubFrame(frame)
        }
    }

    @Test
    fun startAutoNegotiatesOnDeviceFallbackSeamlesslyWithZeroError() = runTest(UnconfinedTestDispatcher()) {
        val h = Harness(this)
        h.bootPaired()
        runCurrent()

        h.controller.enterTalkMode()
        runCurrent()

        assertEquals(AppRoute.VOICE, h.controller.state.value.route)
        assertTrue(h.controller.state.value.talk.active)
        assertEquals(1, h.sentJson.size)
        assertEquals("talk.start", h.sentJson[0].type)
        assertEquals("auto", h.sentJson[0].payload["mode"]?.jsonPrimitive?.content)
        assertEquals("auto", h.sentJson[0].payload["tts_mode"]?.jsonPrimitive?.content)

        // Server reports unconfigured keys -> seamlessly falls back to on_device + device TTS
        h.deliverAudioFrame(
            "talk.started",
            """{"talk_id":"tk_1","session_id":"${h.controller.state.value.activeSessionId}","mode":"on_device","effective_stt":"device","effective_tts":"device","generation_id":1}""",
        )

        val talk = h.controller.state.value.talk
        assertEquals("tk_1", talk.talkId)
        assertEquals(TalkMode.ON_DEVICE, talk.negotiatedMode)
        assertEquals(TalkBackend.DEVICE, talk.effectiveStt)
        assertEquals(TalkBackend.DEVICE, talk.effectiveTts)
        assertEquals(TalkPhase.LISTENING, talk.phase)
        assertNull(talk.lastError)
        assertNull(talk.fallbackNotice)
    }

    @Test
    fun speakingBargeInInterruptSpeechPreservesWorkAndDropsStaleAudioAndSpeakText() = runTest(UnconfinedTestDispatcher()) {
        val h = Harness(this)
        h.bootPaired()
        runCurrent()

        h.controller.enterTalkMode()
        runCurrent()
        h.deliverAudioFrame(
            "talk.started",
            """{"talk_id":"tk_2","session_id":"s1","mode":"two_way","effective_stt":"server","effective_tts":"device","generation_id":1}""",
        )

        // Tool is running while Aura speaks status update at generation 2
        h.deliverAudioFrame(
            "talk.state",
            """{"talk_id":"tk_2","state":"speaking","generation_id":2,"active_tool":"code_mode_run","work_running":true}""",
        )
        h.deliverAudioFrame(
            "talk.speak_text",
            """{"talk_id":"tk_2","generation_id":2,"seq":1,"text":"Still running your script.","final":false}""",
        )
        assertEquals(TalkPhase.SPEAKING, h.controller.state.value.talk.phase)
        assertTrue(h.controller.state.value.talk.workRunning)
        assertEquals("code_mode_run", h.controller.state.value.talk.activeTool)
        assertEquals(1, h.fakeTts.chunks.size)

        // Binary audio frame from active generation 2 plays cleanly
        val pcmChunk = BinaryAudioFrame(
            tag = BinaryAudioFrame.TAG_OUT,
            flags = 0,
            seq = 1u,
            codecId = BinaryAudioFrame.CODEC_PCM16_16K_MONO,
            payload = ByteArray(160),
        )
        h.controller.handleAudioReceived(pcmChunk)
        assertEquals(1, h.playedBinaryFrames.size)

        // User barges in with interrupt_speech -> stops playback, preserves work_running!
        h.controller.triggerBargeIn(TalkBargeInAction.INTERRUPT_SPEECH)
        runCurrent()

        assertTrue(h.stopPlaybackCount >= 1)
        assertTrue(h.fakeTts.stopCount >= 1)
        val afterBarge = h.controller.state.value.talk
        assertTrue(afterBarge.workRunning, "interrupt_speech must keep work_running alive")
        assertEquals("code_mode_run", afterBarge.activeTool)
        assertEquals(TalkPhase.WORKING, afterBarge.phase)

        val bargeFrame = h.sentJson.last()
        assertEquals("talk.barge_in", bargeFrame.type)
        assertEquals("interrupt_speech", bargeFrame.payload["action"]?.jsonPrimitive?.content)
        assertEquals("2", bargeFrame.payload["generation_id"]?.jsonPrimitive?.content)

        // Stale talk.speak_text and stale binary AudioTagOut from generation 2 MUST be dropped!
        h.deliverAudioFrame(
            "talk.speak_text",
            """{"talk_id":"tk_2","generation_id":2,"seq":2,"text":"Stale sentence that must be dropped.","final":true}""",
        )
        h.controller.handleAudioReceived(pcmChunk.copy(seq = 2u))
        assertEquals(1, h.fakeTts.chunks.size, "Stale speak_text must not enqueue on TTS")
        assertEquals(1, h.playedBinaryFrames.size, "Stale binary AudioTagOut must be dropped")

        // Generation 3 arrives -> accepted cleanly again!
        h.deliverAudioFrame(
            "talk.speak_text",
            """{"talk_id":"tk_2","generation_id":3,"seq":1,"text":"All done now.","final":true}""",
        )
        assertEquals(2, h.fakeTts.chunks.size)
        assertEquals(TalkPhase.SPEAKING, h.controller.state.value.talk.phase)

        // Completing final TTS chunk returns to WORKING (since workRunning is still true)
        h.fakeTts.chunks.last().onDone(true)
        assertEquals(TalkPhase.WORKING, h.controller.state.value.talk.phase)

        // Explicit cancel_turn clears work_running and emits cancel_turn
        h.controller.triggerBargeIn(TalkBargeInAction.CANCEL_TURN)
        runCurrent()
        assertFalse(h.controller.state.value.talk.workRunning)
        assertEquals("", h.controller.state.value.talk.activeTool)
        assertEquals(TalkPhase.LISTENING, h.controller.state.value.talk.phase)
        assertEquals("cancel_turn", h.sentJson.last().payload["action"]?.jsonPrimitive?.content)
    }

    @Test
    fun standbyWakeWordIgnoresAmbientSpeechAndForwardsTrailingCommandImmediately() = runTest(UnconfinedTestDispatcher()) {
        val h = Harness(this)
        h.bootPaired()
        runCurrent()

        h.controller.enterTalkMode(startInStandby = true)
        runCurrent()
        h.deliverAudioFrame(
            "talk.started",
            """{"talk_id":"tk_3","session_id":"s1","mode":"on_device","effective_stt":"device","effective_tts":"device","generation_id":1}""",
        )
        assertTrue(h.controller.state.value.talk.standby)
        assertEquals(TalkPhase.STANDBY, h.controller.state.value.talk.phase)

        // Ambient speech without wake word -> ignored
        h.controller.onOnDeviceSpeechFinal("hari ini meeting jam tiga")
        runCurrent()
        assertTrue(h.controller.state.value.talk.standby)
        assertTrue(h.sentJson.none { it.type == "talk.utterance" })

        // Wake word with trailing command -> immediately exits standby and sends talk.utterance
        h.controller.onOnDeviceSpeechFinal("Hey Aura, cek email terbaru")
        runCurrent()
        assertFalse(h.controller.state.value.talk.standby)
        val utt = h.sentJson.last()
        assertEquals("talk.utterance", utt.type)
        assertEquals("cek email terbaru", utt.payload["text"]?.jsonPrimitive?.content)
        assertEquals("tk_3", utt.payload["talk_id"]?.jsonPrimitive?.content)
    }

    @Test
    fun talkErrorFallbackAndPreferencePersistenceAndEndTalkWorkCleanly() = runTest(UnconfinedTestDispatcher()) {
        val h = Harness(this)
        h.bootPaired()
        runCurrent()

        h.controller.enterTalkMode()
        runCurrent()
        h.deliverAudioFrame(
            "talk.started",
            """{"talk_id":"tk_4","session_id":"s1","mode":"two_way","effective_stt":"server","effective_tts":"server","generation_id":1}""",
        )

        // Mid-session TTS fallback
        h.deliverAudioFrame(
            "talk.error",
            """{"talk_id":"tk_4","code":"tts_rate_limit","message":"Falling back to device voice","fallback":"device_tts"}""",
        )
        assertEquals(TalkBackend.DEVICE, h.controller.state.value.talk.effectiveTts)
        assertEquals("Falling back to device voice", h.controller.state.value.talk.fallbackNotice)

        // Updating talk preferences persists to credential store and renegotiates active session
        h.controller.updateTalkPreferences {
            it.copy(
                mode = TalkMode.ON_DEVICE,
                ttsMode = TalkTtsMode.DEVICE,
                language = "id",
                wakeWordEnabled = true,
                wakePhrase = "Halo Aura",
                bargeInEnabled = false,
            )
        }
        runCurrent()

        val savedPrefs = h.creds.load()?.talkPreferences
        assertEquals(TalkMode.ON_DEVICE, savedPrefs?.mode)
        assertEquals(TalkTtsMode.DEVICE, savedPrefs?.ttsMode)
        assertEquals("id", savedPrefs?.language)
        assertEquals("Halo Aura", savedPrefs?.wakePhrase)
        assertEquals(false, savedPrefs?.bargeInEnabled)
        assertTrue(h.sentJson.any { it.type == "talk.end" })
        assertEquals("talk.start", h.sentJson.last().type)
        assertEquals("on_device", h.sentJson.last().payload["mode"]?.jsonPrimitive?.content)

        // Ending Talk Mode sends talk.end and returns to chat
        h.deliverAudioFrame(
            "talk.started",
            """{"talk_id":"tk_5","session_id":"s1","mode":"on_device","effective_stt":"device","effective_tts":"device","generation_id":1}""",
        )
        h.controller.endTalkMode()
        runCurrent()

        assertEquals(AppRoute.CHAT, h.controller.state.value.route)
        assertFalse(h.controller.state.value.talk.active)
        assertEquals(TalkPhase.ENDED, h.controller.state.value.talk.phase)
        assertEquals("talk.end", h.sentJson.last().type)
        assertEquals("tk_5", h.sentJson.last().payload["talk_id"]?.jsonPrimitive?.content)
    }

    @Test
    fun deviceTtsThreeConsecutiveTurnsWithEmptyFinalSentinelReturnToListeningWithoutCaptionDuplication() =
        runTest(UnconfinedTestDispatcher()) {
            val h = Harness(this)
            h.bootPaired()
            runCurrent()

            h.controller.enterTalkMode()
            runCurrent()
            h.deliverAudioFrame(
                "talk.started",
                """{"talk_id":"tk_multi","session_id":"s1","mode":"on_device","effective_stt":"device","effective_tts":"device","generation_id":1}""",
            )

            for (turn in 1..3) {
                val genId = turn + 1L
                val replyText = "Jawaban untuk giliran $turn."
                h.deliverAudioFrame(
                    "talk.state",
                    """{"talk_id":"tk_multi","state":"speaking","generation_id":$genId,"work_running":false}""",
                )
                h.deliverAudioFrame(
                    "talk.transcript",
                    """{"talk_id":"tk_multi","role":"assistant","text":"$replyText","final":false,"generation_id":$genId}""",
                )
                h.deliverAudioFrame(
                    "talk.speak_text",
                    """{"talk_id":"tk_multi","generation_id":$genId,"seq":1,"text":"$replyText","final":false}""",
                )

                assertEquals(replyText, h.controller.state.value.talk.partialAssistantText)
                assertEquals(TalkPhase.SPEAKING, h.controller.state.value.talk.phase)
                assertTrue(h.controller.state.value.talk.deviceTtsSpeaking)
                assertEquals(1, h.controller.state.value.talk.pendingTtsUtterances)

                val chunk = h.fakeTts.chunks.last()
                if (turn % 2 == 1) {
                    h.deliverAudioFrame(
                        "talk.speak_text",
                        """{"talk_id":"tk_multi","generation_id":$genId,"seq":2,"text":"","final":true}""",
                    )
                    h.deliverAudioFrame(
                        "talk.audio_end",
                        """{"talk_id":"tk_multi","generation_id":$genId}""",
                    )
                    assertEquals(TalkPhase.SPEAKING, h.controller.state.value.talk.phase)
                    chunk.onDone(false)
                } else {
                    chunk.onDone(false)
                    h.deliverAudioFrame(
                        "talk.speak_text",
                        """{"talk_id":"tk_multi","generation_id":$genId,"seq":2,"text":"","final":true}""",
                    )
                    h.deliverAudioFrame(
                        "talk.audio_end",
                        """{"talk_id":"tk_multi","generation_id":$genId}""",
                    )
                }

                h.deliverAudioFrame(
                    "talk.transcript",
                    """{"talk_id":"tk_multi","role":"assistant","text":"$replyText","final":true,"generation_id":$genId}""",
                )

                val afterTurn = h.controller.state.value.talk
                assertEquals(TalkPhase.LISTENING, afterTurn.phase)
                assertFalse(afterTurn.deviceTtsSpeaking)
                assertEquals(0, afterTurn.pendingTtsUtterances)
                assertEquals("", afterTurn.partialAssistantText)
                assertEquals(turn, afterTurn.captions.count { it.role == "assistant" })
                assertEquals(replyText, afterTurn.captions.last().text)
            }
        }

    @Test
    fun websocketReconnectClearsStaleTalkIdAndResendsTalkStartWithoutDuplication() =
        runTest(UnconfinedTestDispatcher()) {
            val h = Harness(this)
            h.bootPaired()
            runCurrent()

            h.controller.enterTalkMode()
            runCurrent()
            h.deliverAudioFrame(
                "talk.started",
                """{"talk_id":"tk_stale","session_id":"s_recon","mode":"on_device","effective_stt":"device","effective_tts":"device","generation_id":1}""",
            )
            assertEquals("tk_stale", h.controller.state.value.talk.talkId)
            val initialStarts = h.sentJson.count { it.type == "talk.start" }
            assertEquals(1, initialStarts)

            h.realtime.setStateForTest(dev.aura.mobile.network.RealtimeConnectionState.DISCONNECTED)
            runCurrent()
            h.realtime.setStateForTest(dev.aura.mobile.network.RealtimeConnectionState.CONNECTED)
            runCurrent()

            assertEquals("", h.controller.state.value.talk.talkId)
            assertEquals(2, h.sentJson.count { it.type == "talk.start" })
            assertEquals("s_recon", h.sentJson.last().payload["session_id"]?.jsonPrimitive?.content)

            h.controller.handleRealtimeEvent(dev.aura.mobile.network.RealtimeEvent.Resumed("ep1", 5L))
            runCurrent()
            assertEquals(2, h.sentJson.count { it.type == "talk.start" })

            h.deliverAudioFrame(
                "talk.started",
                """{"talk_id":"tk_fresh","session_id":"s_recon","mode":"on_device","effective_stt":"device","effective_tts":"device","generation_id":1}""",
            )
            assertEquals("tk_fresh", h.controller.state.value.talk.talkId)

            h.controller.handleRealtimeEvent(
                dev.aura.mobile.network.RealtimeEvent.SyncRequired("gap", "ep2", 10L),
            )
            runCurrent()
            assertEquals("", h.controller.state.value.talk.talkId)
            assertEquals(3, h.sentJson.count { it.type == "talk.start" })
        }

    private class MemKeyStore : HardwareKeyStore {
        override suspend fun ensureUnlockKeyPair() = DevicePublicKey("ecdsa_p256", "BA==")
        override suspend fun signApprovalUnlock(canonicalMessage: ByteArray, promptTitle: String, promptSubtitle: String) =
            UnlockSignature("asn1_der", "MEQCIA==")
        override suspend fun deleteUnlockKey() = Unit
    }

    private class MemCredStore : SecureCredentialStore {
        private var state: PairedDeviceState? = null
        override suspend fun load() = state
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
        override suspend fun updateTalkPreferences(preferences: TalkPreferences) {
            state = state?.copy(talkPreferences = preferences)
        }
        override suspend fun wipeAll() { state = null }
    }

    private class MemLocalStore : AuraLocalStore {
        private val sessions = LinkedHashMap<String, SessionSummary>()
        private val events = LinkedHashMap<String, MutableList<TurnEvent>>()
        private val approvals = LinkedHashMap<String, ApprovalCardView>()
        private val clarifications = LinkedHashMap<String, ClarificationView>()
        private val outbox = LinkedHashMap<String, OutboxMessage>()
        override suspend fun upsertSessions(sessions: List<SessionSummary>) { sessions.forEach { this.sessions[it.id] = it } }
        override suspend fun listSessions() = sessions.values.toList()
        override suspend fun upsertEvents(sessionId: String, events: List<TurnEvent>) { this.events.getOrPut(sessionId) { mutableListOf() }.addAll(events) }
        override suspend fun listEvents(sessionId: String) = events[sessionId].orEmpty()
        override suspend fun latestEventSequence(sessionId: String) = events[sessionId]?.maxOfOrNull { it.sequence } ?: 0L
        override suspend fun replaceOpenApprovals(approvals: List<ApprovalCardView>) { approvals.forEach { this.approvals[it.tokenId] = it } }
        override suspend fun upsertApproval(approval: ApprovalCardView) { approvals[approval.tokenId] = approval }
        override suspend fun listApprovals() = approvals.values.toList()
        override suspend fun replaceOpenClarifications(clarifications: List<ClarificationView>) { clarifications.forEach { this.clarifications[it.tokenId] = it } }
        override suspend fun upsertClarification(clarification: ClarificationView) { clarifications[clarification.tokenId] = clarification }
        override suspend fun listClarifications() = clarifications.values.toList()
        override suspend fun enqueueOutbox(message: OutboxMessage) { outbox[message.idempotencyKey] = message }
        override suspend fun listPendingOutbox() = outbox.values.filter { it.state == OutboxState.QUEUED || it.state == OutboxState.SENDING }
        override suspend fun listOutboxForSession(sessionId: String) = outbox.values.filter { it.sessionId == sessionId && it.state != OutboxState.SENT }
        override suspend fun markOutboxState(idempotencyKey: String, state: OutboxState, attempts: Int, lastError: String?) {
            outbox[idempotencyKey] = outbox[idempotencyKey]?.copy(state = state, attempts = attempts, lastError = lastError) ?: return
        }
        override suspend fun deleteOutbox(idempotencyKey: String) { outbox.remove(idempotencyKey) }
        override suspend fun wipeAll() { sessions.clear(); events.clear(); approvals.clear(); clarifications.clear(); outbox.clear() }
    }
}
