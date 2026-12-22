package dev.aura.mobile

import androidx.core.app.NotificationCompat
import dev.aura.mobile.android.AndroidPushNotifications
import dev.aura.mobile.domain.ApprovalCoordinator
import dev.aura.mobile.domain.OutboxCoordinator
import dev.aura.mobile.domain.PairingCoordinator
import dev.aura.mobile.domain.RevocationCoordinator
import dev.aura.mobile.network.AuraApiClient
import dev.aura.mobile.network.AuraRealtimeClient
import dev.aura.mobile.protocol.ActivityRunItem
import dev.aura.mobile.protocol.ApprovalCardView
import dev.aura.mobile.protocol.ClarificationView
import dev.aura.mobile.protocol.HubFrame
import dev.aura.mobile.protocol.PushWakeupPayload
import dev.aura.mobile.protocol.SessionSummary
import dev.aura.mobile.protocol.TalkPhase
import dev.aura.mobile.protocol.TalkPreferences
import dev.aura.mobile.protocol.TalkSessionState
import dev.aura.mobile.protocol.TurnEvent
import dev.aura.mobile.security.AuraPalette
import dev.aura.mobile.security.AuraThemeMode
import dev.aura.mobile.security.DevicePublicKey
import dev.aura.mobile.security.HardwareKeyStore
import dev.aura.mobile.security.PairedDeviceState
import dev.aura.mobile.security.QuietHoursPolicy
import dev.aura.mobile.security.SecureCredentialStore
import dev.aura.mobile.security.UnlockSignature
import dev.aura.mobile.storage.AuraLocalStore
import dev.aura.mobile.storage.OutboxMessage
import dev.aura.mobile.storage.OutboxState
import dev.aura.mobile.talk.AudioOutputRoute
import dev.aura.mobile.talk.TalkAudioOwner
import dev.aura.mobile.talk.resolveDesiredTalkAudioOwner
import dev.aura.mobile.ui.components.TurnOverrideKind
import dev.aura.mobile.ui.components.buildActiveOverrideChips
import dev.aura.mobile.ui.components.hasActiveTurnOverrides
import dev.aura.mobile.ui.screens.filterActiveSessionApprovals
import dev.aura.mobile.ui.state.AppRoute
import dev.aura.mobile.ui.state.AuraAppController
import dev.aura.mobile.ui.state.formatApprovalBadgeText
import dev.aura.mobile.ui.state.formatApprovalCountLabel
import dev.aura.mobile.ui.state.formatRiskClassLabel
import dev.aura.mobile.ui.state.formatToolDisplayName
import dev.aura.mobile.ui.state.stripMarkdownForCaptions
import io.ktor.client.engine.mock.MockEngine
import io.ktor.client.engine.mock.MockEngineConfig
import io.ktor.client.engine.mock.MockRequestHandleScope
import io.ktor.client.engine.mock.respond
import io.ktor.http.ContentType
import io.ktor.http.HttpHeaders
import io.ktor.http.HttpMethod
import io.ktor.http.HttpStatusCode
import io.ktor.http.content.TextContent
import io.ktor.http.headersOf
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.UnconfinedTestDispatcher
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

@OptIn(ExperimentalCoroutinesApi::class)
class VisualCraftAndControlsTest {

    @Test
    fun quietHoursPolicyHandlesNormalAndMidnightWrapRanges() {
        assertTrue(QuietHoursPolicy.isQuietNow(nowMinutes = 10 * 60, startMinutes = 9 * 60, endMinutes = 17 * 60, enabled = true))
        assertTrue(QuietHoursPolicy.isQuietNow(nowMinutes = 9 * 60, startMinutes = 9 * 60, endMinutes = 17 * 60, enabled = true))
        assertFalse(QuietHoursPolicy.isQuietNow(nowMinutes = 17 * 60, startMinutes = 9 * 60, endMinutes = 17 * 60, enabled = true))
        assertFalse(QuietHoursPolicy.isQuietNow(nowMinutes = 8 * 60, startMinutes = 9 * 60, endMinutes = 17 * 60, enabled = true))

        assertTrue(QuietHoursPolicy.isQuietNow(nowMinutes = 22 * 60, startMinutes = 22 * 60, endMinutes = 7 * 60, enabled = true))
        assertTrue(QuietHoursPolicy.isQuietNow(nowMinutes = 23 * 60 + 59, startMinutes = 22 * 60, endMinutes = 7 * 60, enabled = true))
        assertTrue(QuietHoursPolicy.isQuietNow(nowMinutes = 0, startMinutes = 22 * 60, endMinutes = 7 * 60, enabled = true))
        assertTrue(QuietHoursPolicy.isQuietNow(nowMinutes = 6 * 60 + 59, startMinutes = 22 * 60, endMinutes = 7 * 60, enabled = true))
        assertFalse(QuietHoursPolicy.isQuietNow(nowMinutes = 7 * 60, startMinutes = 22 * 60, endMinutes = 7 * 60, enabled = true))
        assertFalse(QuietHoursPolicy.isQuietNow(nowMinutes = 14 * 60, startMinutes = 22 * 60, endMinutes = 7 * 60, enabled = true))
        assertFalse(QuietHoursPolicy.isQuietNow(nowMinutes = 21 * 60 + 59, startMinutes = 22 * 60, endMinutes = 7 * 60, enabled = true))

        assertFalse(QuietHoursPolicy.isQuietNow(nowMinutes = 23 * 60, startMinutes = 22 * 60, endMinutes = 7 * 60, enabled = false))
        assertFalse(QuietHoursPolicy.isQuietNow(nowMinutes = 22 * 60, startMinutes = 22 * 60, endMinutes = 22 * 60, enabled = true))
        assertEquals("22:00", QuietHoursPolicy.formatMinutes(22 * 60))
        assertEquals("07:05", QuietHoursPolicy.formatMinutes(7 * 60 + 5))
    }

    @Test
    fun pushNotificationsRespectQuietHoursPolicy() {
        val pairedQuiet = samplePairedState().copy(
            quietHoursEnabled = true,
            quietHoursStartMinutes = 22 * 60,
            quietHoursEndMinutes = 7 * 60,
        )
        val approvalPayload = PushWakeupPayload(
            v = 1,
            eventType = "approval",
            refId = "tok-1",
            priority = "high",
            sentAt = "2026-12-19T05:00:00Z",
        )

        val duringQuietLate = AndroidPushNotifications.resolveNotificationDelivery(
            payload = approvalPayload,
            paired = pairedQuiet,
            nowMinutes = 23 * 60 + 30,
        )
        assertTrue(duringQuietLate.silent)
        assertEquals(NotificationCompat.PRIORITY_LOW, duringQuietLate.priority)

        val duringQuietEarly = AndroidPushNotifications.resolveNotificationDelivery(
            payload = approvalPayload,
            paired = pairedQuiet,
            nowMinutes = 2 * 60 + 15,
        )
        assertTrue(duringQuietEarly.silent)
        assertEquals(NotificationCompat.PRIORITY_LOW, duringQuietEarly.priority)

        val outsideQuiet = AndroidPushNotifications.resolveNotificationDelivery(
            payload = approvalPayload,
            paired = pairedQuiet,
            nowMinutes = 12 * 60,
        )
        assertFalse(outsideQuiet.silent)
        assertEquals(NotificationCompat.PRIORITY_HIGH, outsideQuiet.priority)

        val quietDisabled = AndroidPushNotifications.resolveNotificationDelivery(
            payload = approvalPayload,
            paired = pairedQuiet.copy(quietHoursEnabled = false),
            nowMinutes = 23 * 60 + 30,
        )
        assertFalse(quietDisabled.silent)
        assertEquals(NotificationCompat.PRIORITY_HIGH, quietDisabled.priority)
    }

    @Test
    fun standbyAudioOwnerIsIdleWhenWakeWordDisabled() {
        val talk = TalkSessionState(
            active = true,
            phase = TalkPhase.STANDBY,
            standby = true,
        )
        val disabledOwner = resolveDesiredTalkAudioOwner(
            route = AppRoute.VOICE,
            talk = talk,
            prefs = TalkPreferences(wakeWordEnabled = false),
            hasMicPermission = true,
            isDeviceSpeechAvailable = true,
            outputRoute = AudioOutputRoute.LOUDSPEAKER,
            focusLost = false,
        )
        assertEquals(TalkAudioOwner.IDLE, disabledOwner)

        val enabledOwner = resolveDesiredTalkAudioOwner(
            route = AppRoute.VOICE,
            talk = talk,
            prefs = TalkPreferences(wakeWordEnabled = true),
            hasMicPermission = true,
            isDeviceSpeechAvailable = true,
            outputRoute = AudioOutputRoute.LOUDSPEAKER,
            focusLost = false,
        )
        assertEquals(TalkAudioOwner.ON_DEVICE_STT, enabledOwner)
    }

    @Test
    fun talkPrimaryActionTransitionsAllPhasesAndWakeWordGuardsStandby() = runTest(UnconfinedTestDispatcher()) {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        val (controller, _, _) = createController(backgroundScope, dispatcher)
        controller.start()
        runCurrent()

        controller.enterTalkMode()
        runCurrent()
        assertEquals(AppRoute.VOICE, controller.state.value.route)
        assertTrue(controller.state.value.talk.active)
        assertEquals(TalkPhase.LISTENING, controller.state.value.talk.phase)

        controller.toggleTalkStandby()
        assertFalse(controller.state.value.talk.standby)
        assertNotNull(controller.state.value.toastMessage)

        controller.handleTalkPrimaryAction()
        assertTrue(controller.state.value.talk.muted)
        assertEquals(TalkPhase.MUTED, controller.state.value.talk.phase)

        controller.handleTalkPrimaryAction()
        assertFalse(controller.state.value.talk.muted)
        assertEquals(TalkPhase.LISTENING, controller.state.value.talk.phase)

        controller.updateTalkPreferences { it.copy(wakeWordEnabled = true) }
        runCurrent()
        controller.toggleTalkStandby()
        assertTrue(controller.state.value.talk.standby)
        assertEquals(TalkPhase.STANDBY, controller.state.value.talk.phase)

        controller.handleTalkPrimaryAction()
        assertFalse(controller.state.value.talk.standby)
        assertEquals(TalkPhase.LISTENING, controller.state.value.talk.phase)

        controller.toggleTalkStandby()
        assertTrue(controller.state.value.talk.standby)
        controller.updateTalkPreferences { it.copy(wakeWordEnabled = false) }
        runCurrent()
        assertFalse(controller.state.value.talk.standby)
        assertEquals(TalkPhase.LISTENING, controller.state.value.talk.phase)

        controller.handleHubFrame(
            HubFrame(
                stream = "audio",
                type = "talk.state",
                payload = JsonObject(mapOf("state" to JsonPrimitive("speaking"), "generation_id" to JsonPrimitive(1))),
            ),
        )
        assertEquals(TalkPhase.SPEAKING, controller.state.value.talk.phase)
        controller.handleTalkPrimaryAction()
        assertEquals(TalkPhase.LISTENING, controller.state.value.talk.phase)
        assertFalse(controller.state.value.talk.isSpeaking)

        controller.handleHubFrame(
            HubFrame(
                stream = "audio",
                type = "talk.state",
                payload = JsonObject(mapOf("state" to JsonPrimitive("thinking"), "generation_id" to JsonPrimitive(2))),
            ),
        )
        assertEquals(TalkPhase.THINKING, controller.state.value.talk.phase)
        controller.handleTalkPrimaryAction()
        assertEquals(TalkPhase.LISTENING, controller.state.value.talk.phase)

        controller.handleHubFrame(
            HubFrame(
                stream = "audio",
                type = "talk.state",
                payload = JsonObject(
                    mapOf(
                        "state" to JsonPrimitive("working"),
                        "work_running" to JsonPrimitive(true),
                        "generation_id" to JsonPrimitive(3),
                    ),
                ),
            ),
        )
        assertEquals(TalkPhase.WORKING, controller.state.value.talk.phase)
        controller.handleTalkPrimaryAction()
        assertEquals(TalkPhase.LISTENING, controller.state.value.talk.phase)
        assertFalse(controller.state.value.talk.workRunning)
    }

    @Test
    fun openApprovalsFromTalkKeepsSessionForSheetAndEndsCleanlyForInbox() = runTest(UnconfinedTestDispatcher()) {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        val openApproval = ApprovalCardView(
            tokenId = "tok-open-1",
            sessionId = "sess-1",
            toolName = "aura_exec",
            toolVersion = "1",
            riskClass = "destructive",
            cardText = "rm -rf build",
            argumentsDigest = "sha256:abc",
            state = "pending",
        )
        val (controller, _, local) = createController(backgroundScope, dispatcher, initialApprovals = listOf(openApproval))
        controller.start()
        runCurrent()

        controller.enterTalkMode()
        runCurrent()
        assertTrue(controller.state.value.talk.active)

        controller.openApprovalsFromTalk()
        runCurrent()
        assertEquals(AppRoute.VOICE, controller.state.value.route)
        assertTrue(controller.state.value.talk.active)
        assertEquals("tok-open-1", controller.state.value.inspectingApproval?.tokenId)

        controller.dismissApprovalSheet()
        local.replaceOpenApprovals(emptyList())
        controller.handleHubFrame(
            HubFrame(
                stream = "approval",
                type = "approval.settled",
                payload = JsonObject(
                    mapOf(
                        "token_id" to JsonPrimitive("tok-open-1"),
                        "decision" to JsonPrimitive("approved"),
                        "state" to JsonPrimitive("settled"),
                    ),
                ),
            ),
        )
        runCurrent()

        controller.openApprovalsFromTalk()
        runCurrent()
        assertEquals(AppRoute.INBOX, controller.state.value.route)
        assertFalse(controller.state.value.talk.active)
        assertEquals(TalkPhase.ENDED, controller.state.value.talk.phase)
    }

    @Test
    fun starterDraftPopulatesWithoutSendingMessage() = runTest(UnconfinedTestDispatcher()) {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        var sendRequests = 0
        val (controller, _, local) = createController(
            scope = backgroundScope,
            dispatcher = dispatcher,
            onMessagePost = { sendRequests++ },
        )
        controller.start()
        runCurrent()

        val starterPrompt = "What's on my radar today?"
        controller.updateSessionDraft(starterPrompt)
        runCurrent()

        assertEquals(starterPrompt, controller.state.value.activeDraft)
        assertEquals(0, sendRequests)
        assertTrue(local.listPendingOutbox().isEmpty())
    }

    @Test
    fun rotateCredentialNowLocksConcurrentCallsUntilComplete() = runTest(UnconfinedTestDispatcher()) {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        val rotateGate = CompletableDeferred<Unit>()
        var rotateCalls = 0
        val (controller, creds, _) = createController(
            scope = backgroundScope,
            dispatcher = dispatcher,
            onRotateRequest = {
                rotateCalls++
                rotateGate.await()
            },
        )
        controller.start()
        runCurrent()

        controller.rotateCredentialNow()
        assertTrue(controller.state.value.rotatingCredential)
        assertEquals(1, rotateCalls)

        controller.rotateCredentialNow()
        assertEquals(1, rotateCalls)

        rotateGate.complete(Unit)
        runCurrent()

        assertFalse(controller.state.value.rotatingCredential)
        assertEquals("aura_dev_rotated_2", creds.load()?.credential)
        assertEquals("Device credential rotated", controller.state.value.toastMessage)
        assertFalse(controller.state.value.toastIsError)
    }

    @Test
    fun copyFormattersCleanToolNamesMarkdownAndApprovalCounts() {
        assertEquals("Searching the web", formatToolDisplayName("aura_web_search"))
        assertEquals("Reading workspace", formatToolDisplayName("aura_read_file"))
        assertEquals("Running script", formatToolDisplayName("aura_code_execute"))
        assertEquals("Running command", formatToolDisplayName("mcp_shell"))
        assertEquals("Custom Lookup", formatToolDisplayName("aura_custom_lookup"))
        assertEquals("Running tool", formatToolDisplayName("   "))

        val rawCaption = """
            ## Summary
            - **Done** checking `config.yaml` and [Aura Docs](https://aura.dev/docs).
            - See https://example.com/raw-link for details.
            ```kotlin
            val x = 1
            ```
        """.trimIndent()
        val stripped = stripMarkdownForCaptions(rawCaption)
        assertFalse(stripped.contains("**"))
        assertFalse(stripped.contains("```"))
        assertFalse(stripped.contains("https://"))
        assertTrue(stripped.contains("Summary"))
        assertTrue(stripped.contains("Done checking config.yaml and Aura Docs."))
        assertTrue(stripped.contains("(code block)"))

        assertEquals("1 approval", formatApprovalCountLabel(1))
        assertEquals("3 approvals", formatApprovalCountLabel(3))
        assertEquals("0 approvals", formatApprovalCountLabel(0))

        assertEquals("1", formatApprovalBadgeText(1))
        assertEquals("99", formatApprovalBadgeText(99))
        assertEquals("99+", formatApprovalBadgeText(100))
        assertEquals("99+", formatApprovalBadgeText(250))

        assertEquals("Destructive action", formatRiskClassLabel("destructive"))
        assertEquals("Permission grant", formatRiskClassLabel("trust_grant"))
    }

    @Test
    fun activeSessionApprovalFilterIncludesActiveAndChildSessionsOnly() {
        val activeCard = ApprovalCardView(
            tokenId = "tok-active",
            sessionId = "main/app/sess-1",
            toolName = "aura_exec",
            state = "pending",
        )
        val childCard = ApprovalCardView(
            tokenId = "tok-child",
            sessionId = "child/run-9",
            toolName = "aura_exec",
            state = "opening",
        )
        val otherSessionCard = ApprovalCardView(
            tokenId = "tok-other",
            sessionId = "main/app/sess-2",
            toolName = "aura_exec",
            state = "pending",
        )
        val resolvedCard = ApprovalCardView(
            tokenId = "tok-done",
            sessionId = "main/app/sess-1",
            toolName = "aura_exec",
            state = "resolved",
        )
        val runs = listOf(
            ActivityRunItem(
                id = "run-9",
                parentSessionId = "main/app/sess-1",
                childSessionId = "child/run-9",
            ),
        )

        val matched = filterActiveSessionApprovals(
            approvals = listOf(activeCard, childCard, otherSessionCard, resolvedCard),
            activeSessionId = "main/app/sess-1",
            runs = runs,
        )
        assertEquals(listOf("tok-active", "tok-child"), matched.map { it.tokenId })

        val emptyActive = filterActiveSessionApprovals(
            approvals = listOf(activeCard, otherSessionCard),
            activeSessionId = "",
            runs = runs,
        )
        assertTrue(emptyActive.isEmpty())
    }

    @Test
    fun turnControlsOverridesTrackDeliveryModeOverrideOnly() {
        assertFalse(hasActiveTurnOverrides(null, null, null, null))
        assertFalse(hasActiveTurnOverrides(null, null, null, ""))
        assertFalse(hasActiveTurnOverrides(null, null, null, "  "))
        assertTrue(buildActiveOverrideChips(null, null, null, null).isEmpty())
        assertTrue(buildActiveOverrideChips(null, null, null, "").isEmpty())

        assertTrue(hasActiveTurnOverrides(null, null, null, "queue"))
        assertTrue(hasActiveTurnOverrides(null, null, null, "steer"))
        assertTrue(hasActiveTurnOverrides(null, null, null, "interrupt"))

        val queueChips = buildActiveOverrideChips(null, null, null, "queue")
        assertEquals(1, queueChips.size)
        assertEquals(TurnOverrideKind.DELIVERY_MODE, queueChips.first().kind)
        assertEquals("Follow-up: Queue", queueChips.first().label)

        val steerChips = buildActiveOverrideChips(null, null, null, "steer")
        assertEquals("Follow-up: Steer", steerChips.single().label)
    }

    @Test
    fun deliveryModeOverridePersistsAcrossCloseReopenAndClearsWithDefault() = runTest(UnconfinedTestDispatcher()) {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        val creds = InMemoryCredStore(samplePairedState())
        val initialSession = SessionSummary(
            id = "sess-1",
            agentId = "main",
            origin = "app",
            deliveryMode = "queue",
            deliveryModeOverride = null,
            updatedAt = "2026-12-19T05:00:00Z",
        )
        val local = InMemoryLocalStore(initialSessions = listOf(initialSession))
        val keys = NoopKeyStore()
        var serverSessionOverride = ""
        val modeRequests = mutableListOf<String>()

        val engine = MockEngine(
            MockEngineConfig().apply {
                this.dispatcher = dispatcher
                addHandler { req ->
                    val path = req.url.encodedPath
                    when {
                        path == "/v1/app/sessions" -> {
                            val effective = serverSessionOverride.ifBlank { "queue" }
                            val overrideField = if (serverSessionOverride.isBlank()) "" else ""","delivery_mode_override":"$serverSessionOverride""""
                            jsonResponse("""{"sessions":[{"id":"sess-1","agent_id":"main","origin":"app","delivery_mode":"$effective"$overrideField,"updated_at":"2026-12-19T05:00:00Z"}]}""")
                        }
                        path == "/v1/app/sessions/sess-1/events" -> jsonResponse("""{"session_id":"sess-1","events":[]}""")
                        path == "/v1/app/sessions/sess-1/mode" && req.method == HttpMethod.Patch -> {
                            val body = (req.body as? TextContent)?.text.orEmpty()
                            modeRequests.add(body)
                            val requested = Regex(""""mode"\s*:\s*"([^"]+)"""").find(body)?.groupValues?.get(1).orEmpty()
                            serverSessionOverride = if (requested == "default" || requested.isBlank()) "" else requested
                            val effective = serverSessionOverride.ifBlank { "queue" }
                            jsonResponse("""{"session_id":"sess-1","effective_mode":"$effective","session_override":"$serverSessionOverride","default_mode":"queue","updated":true}""")
                        }
                        path == "/v1/app/approvals" -> jsonResponse("""{"approvals":[]}""")
                        path == "/v1/app/clarifications" -> jsonResponse("""{"clarifications":[]}""")
                        path == "/v1/app/personas" -> jsonResponse("""{"personas":[]}""")
                        path == "/v1/app/canvas/panels" -> jsonResponse("""{"panels":[]}""")
                        path == "/v1/app/talk/preferences" -> jsonResponse("""{"mode":"auto","tts_mode":"auto","language":"auto","voice":"","wake_word_enabled":false,"wake_phrase":"Hey Aura","barge_in_enabled":true}""")
                        else -> jsonResponse("{}")
                    }
                }
            },
        )
        val api = AuraApiClient(engine)
        val rt = AuraRealtimeClient(api.httpClient)
        val controller = AuraAppController(
            scope = backgroundScope,
            api = api,
            realtime = rt,
            localStore = local,
            credentialStore = creds,
            pairingCoordinator = PairingCoordinator(api, keys, creds),
            outboxCoordinator = OutboxCoordinator(api, local, creds) { 1000L },
            approvalCoordinator = ApprovalCoordinator(api, keys, creds, local),
            revocationCoordinator = RevocationCoordinator(rt, local, creds, keys),
        )

        controller.start()
        runCurrent()

        // Inheriting server default "queue" must NOT show an override chip.
        assertEquals("queue", controller.state.value.deliveryMode)
        assertNull(controller.state.value.deliveryModeOverride)
        assertFalse(hasActiveTurnOverrides(null, null, null, controller.state.value.deliveryModeOverride))

        // Changing local default must NOT silently override the active session on the server.
        controller.setDefaultDeliveryMode("steer")
        runCurrent()
        assertEquals("steer", creds.load()?.defaultDeliveryMode)
        assertEquals("steer", controller.state.value.defaultDeliveryMode)
        assertTrue(modeRequests.isEmpty())
        assertEquals("queue", controller.state.value.deliveryMode)
        assertNull(controller.state.value.deliveryModeOverride)

        // Setting a session override persists to state.sessions & localStore across close/reopen.
        controller.setDeliveryMode("steer")
        runCurrent()
        assertEquals("steer", controller.state.value.deliveryMode)
        assertEquals("steer", controller.state.value.deliveryModeOverride)
        assertEquals("steer", local.listSessions().single().deliveryMode)
        assertEquals("steer", local.listSessions().single().deliveryModeOverride)

        // Simulate closing and reopening from the cached session list.
        controller.openSession(controller.state.value.sessions.single())
        runCurrent()
        assertEquals("steer", controller.state.value.deliveryMode)
        assertEquals("steer", controller.state.value.deliveryModeOverride)

        // Starting a new chat must clear the previous session's override.
        controller.newSession()
        runCurrent()
        assertNull(controller.state.value.deliveryModeOverride)
        assertEquals("steer", controller.state.value.deliveryMode)

        // Re-opening sess-1 restores the persisted override.
        controller.openSession(controller.state.value.sessions.single())
        runCurrent()
        assertEquals("steer", controller.state.value.deliveryMode)
        assertEquals("steer", controller.state.value.deliveryModeOverride)

        // Fresh controller instance restart from persisted localStore & creds preserves override.
        val restarted = AuraAppController(
            scope = backgroundScope,
            api = api,
            realtime = AuraRealtimeClient(api.httpClient),
            localStore = local,
            credentialStore = creds,
            pairingCoordinator = PairingCoordinator(api, keys, creds),
            outboxCoordinator = OutboxCoordinator(api, local, creds) { 1000L },
            approvalCoordinator = ApprovalCoordinator(api, keys, creds, local),
            revocationCoordinator = RevocationCoordinator(AuraRealtimeClient(api.httpClient), local, creds, keys),
        )
        restarted.start()
        runCurrent()
        assertEquals("steer", restarted.state.value.deliveryMode)
        assertEquals("steer", restarted.state.value.deliveryModeOverride)

        // Clearing the override sends "default", restores server default, and hides the chip across reopen.
        controller.setDeliveryMode("default")
        runCurrent()
        assertTrue(modeRequests.last().contains(""""mode":"default""""))
        assertEquals("queue", controller.state.value.deliveryMode)
        assertNull(controller.state.value.deliveryModeOverride)
        assertEquals("queue", local.listSessions().single().deliveryMode)
        assertNull(local.listSessions().single().deliveryModeOverride)

        controller.openSession(controller.state.value.sessions.single())
        runCurrent()
        assertEquals("queue", controller.state.value.deliveryMode)
        assertNull(controller.state.value.deliveryModeOverride)
        assertTrue(buildActiveOverrideChips(null, null, null, controller.state.value.deliveryModeOverride).isEmpty())
    }

    private fun createController(
        scope: CoroutineScope,
        dispatcher: kotlinx.coroutines.CoroutineDispatcher,
        initialApprovals: List<ApprovalCardView> = emptyList(),
        onMessagePost: () -> Unit = {},
        onRotateRequest: suspend () -> Unit = {},
    ): Triple<AuraAppController, InMemoryCredStore, InMemoryLocalStore> {
        val creds = InMemoryCredStore(samplePairedState())
        val local = InMemoryLocalStore(
            initialSessions = listOf(SessionSummary(id = "sess-1", agentId = "main", origin = "app")),
            initialApprovals = initialApprovals,
        )
        val keys = NoopKeyStore()
        val engine = MockEngine(
            MockEngineConfig().apply {
                this.dispatcher = dispatcher
                addHandler { req ->
                    val path = req.url.encodedPath
                    when {
                        path == "/v1/app/sessions" -> jsonResponse("""{"sessions":[{"id":"sess-1","agent_id":"main","origin":"app","updated_at":"2026-12-19T05:00:00Z"}]}""")
                        path == "/v1/app/sessions/sess-1/events" -> jsonResponse("""{"session_id":"sess-1","events":[]}""")
                        path == "/v1/app/sessions/sess-1/messages" -> {
                            onMessagePost()
                            jsonResponse("""{"accepted":true}""")
                        }
                        path == "/v1/app/approvals" -> {
                            val listJson = if (initialApprovals.isEmpty()) {
                                "[]"
                            } else {
                                """[{"token_id":"tok-open-1","session_id":"sess-1","tool_name":"aura_exec","tool_version":"1","risk_class":"destructive","card_text":"rm -rf build","args_digest":"sha256:abc","state":"pending"}]"""
                            }
                            jsonResponse("""{"approvals":$listJson}""")
                        }
                        path == "/v1/app/approvals/tok-open-1" -> jsonResponse("""{"token_id":"tok-open-1","session_id":"sess-1","tool_name":"aura_exec","tool_version":"1","risk_class":"destructive","card_text":"rm -rf build","full_arguments":"{\"cmd\":\"rm -rf build\"}","args_digest":"sha256:abc","state":"pending"}""")
                        path == "/v1/app/clarifications" -> jsonResponse("""{"clarifications":[]}""")
                        path == "/v1/app/personas" -> jsonResponse("""{"personas":[]}""")
                        path == "/v1/app/canvas/panels" -> jsonResponse("""{"panels":[]}""")
                        path == "/v1/app/talk/preferences" -> jsonResponse("""{"mode":"auto","tts_mode":"auto","language":"auto","voice":"","wake_word_enabled":false,"wake_phrase":"Hey Aura","barge_in_enabled":true}""")
                        path == "/v1/app/auth/rotate" -> {
                            onRotateRequest()
                            jsonResponse("""{"device_id":"dev-1","credential":"aura_dev_rotated_2","credential_version":2}""")
                        }
                        else -> jsonResponse("{}")
                    }
                }
            },
        )
        val api = AuraApiClient(engine)
        val rt = AuraRealtimeClient(api.httpClient)
        val controller = AuraAppController(
            scope = scope,
            api = api,
            realtime = rt,
            localStore = local,
            credentialStore = creds,
            pairingCoordinator = PairingCoordinator(api, keys, creds),
            outboxCoordinator = OutboxCoordinator(api, local, creds) { 1000L },
            approvalCoordinator = ApprovalCoordinator(api, keys, creds, local),
            revocationCoordinator = RevocationCoordinator(rt, local, creds, keys),
        )
        return Triple(controller, creds, local)
    }

    private fun MockRequestHandleScope.jsonResponse(body: String) = respond(
        content = body,
        status = HttpStatusCode.OK,
        headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
    )

    private fun samplePairedState(): PairedDeviceState = PairedDeviceState(
        baseUrl = "https://aura.example.com",
        serverFingerprint = "sha256:" + "a".repeat(64),
        deviceId = "dev-1",
        credential = "aura_dev_1",
        deviceName = "Pixel",
        publicKeyAlg = "ecdsa_p256",
    )

    private class InMemoryCredStore(initial: PairedDeviceState? = null) : SecureCredentialStore {
        private var state: PairedDeviceState? = initial
        override suspend fun load(): PairedDeviceState? = state
        override suspend fun save(state: PairedDeviceState) {
            this.state = state
        }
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
                appLockEnabled = appLockEnabled ?: state?.appLockEnabled ?: false,
                palette = palette ?: state?.palette ?: AuraPalette.MONOCHROME,
                themeMode = themeMode ?: state?.themeMode ?: AuraThemeMode.SYSTEM,
                quietHoursEnabled = quietHoursEnabled ?: state?.quietHoursEnabled ?: true,
            )
        }
        override suspend fun wipeAll() {
            state = null
        }
    }

    private class InMemoryLocalStore(
        initialSessions: List<SessionSummary> = emptyList(),
        initialApprovals: List<ApprovalCardView> = emptyList(),
    ) : AuraLocalStore {
        private val sessions = linkedMapOf<String, SessionSummary>().apply {
            initialSessions.forEach { put(it.id, it) }
        }
        private val events = linkedMapOf<String, MutableMap<Long, TurnEvent>>()
        private val outbox = linkedMapOf<String, OutboxMessage>()
        private val approvals = linkedMapOf<String, ApprovalCardView>().apply {
            initialApprovals.forEach { put(it.tokenId, it) }
        }
        private val clarifications = linkedMapOf<String, ClarificationView>()

        override suspend fun upsertSessions(sessions: List<SessionSummary>) {
            sessions.forEach { this.sessions[it.id] = it }
        }
        override suspend fun listSessions(): List<SessionSummary> = sessions.values.toList()
        override suspend fun deleteSession(sessionId: String) {
            sessions.remove(sessionId)
            events.remove(sessionId)
            outbox.entries.removeAll { it.value.sessionId == sessionId }
        }
        override suspend fun upsertEvents(sessionId: String, events: List<TurnEvent>) {
            val bucket = this.events.getOrPut(sessionId) { linkedMapOf() }
            events.forEach { bucket[it.sequence] = it }
        }
        override suspend fun listEvents(sessionId: String): List<TurnEvent> =
            events[sessionId]?.values?.sortedBy { it.sequence }.orEmpty()
        override suspend fun latestEventSequence(sessionId: String): Long =
            events[sessionId]?.keys?.maxOrNull() ?: 0L
        override suspend fun replaceOpenApprovals(approvals: List<ApprovalCardView>) {
            this.approvals.clear()
            approvals.forEach { this.approvals[it.tokenId] = it }
        }
        override suspend fun upsertApproval(approval: ApprovalCardView) {
            approvals[approval.tokenId] = approval
        }
        override suspend fun listApprovals(): List<ApprovalCardView> = approvals.values.toList()
        override suspend fun replaceOpenClarifications(clarifications: List<ClarificationView>) {
            this.clarifications.clear()
            clarifications.forEach { this.clarifications[it.tokenId] = it }
        }
        override suspend fun upsertClarification(clarification: ClarificationView) {
            clarifications[clarification.tokenId] = clarification
        }
        override suspend fun listClarifications(): List<ClarificationView> = clarifications.values.toList()
        override suspend fun enqueueOutbox(message: OutboxMessage) {
            outbox[message.idempotencyKey] = message
        }
        override suspend fun listPendingOutbox(): List<OutboxMessage> =
            outbox.values.filter { it.state == OutboxState.QUEUED || it.state == OutboxState.SENDING }
        override suspend fun listOutboxForSession(sessionId: String): List<OutboxMessage> =
            outbox.values.filter { it.sessionId == sessionId && it.state != OutboxState.SENT }
        override suspend fun markOutboxState(idempotencyKey: String, state: OutboxState, attempts: Int, lastError: String?) {
            outbox[idempotencyKey]?.let {
                outbox[idempotencyKey] = it.copy(state = state, attempts = attempts, lastError = lastError)
            }
        }
        override suspend fun deleteOutbox(idempotencyKey: String) {
            outbox.remove(idempotencyKey)
        }
        override suspend fun wipeAll() {
            sessions.clear()
            events.clear()
            outbox.clear()
            approvals.clear()
            clarifications.clear()
        }
    }

    private class NoopKeyStore : HardwareKeyStore {
        override suspend fun ensureUnlockKeyPair(): DevicePublicKey = DevicePublicKey("ecdsa_p256", "AAAA")
        override suspend fun signApprovalUnlock(
            canonicalMessage: ByteArray,
            promptTitle: String,
            promptSubtitle: String,
        ): UnlockSignature = UnlockSignature("ecdsa_p256_der", "BBBB")
        override suspend fun deleteUnlockKey() {}
    }
}
