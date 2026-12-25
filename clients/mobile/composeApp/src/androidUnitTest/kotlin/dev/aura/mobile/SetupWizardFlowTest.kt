package dev.aura.mobile

import dev.aura.mobile.crypto.AuraCrypto
import dev.aura.mobile.crypto.HexCodec
import dev.aura.mobile.crypto.PlatformCrypto
import dev.aura.mobile.domain.ApprovalCoordinator
import dev.aura.mobile.domain.ConfigControlCoordinator
import dev.aura.mobile.domain.OutboxCoordinator
import dev.aura.mobile.domain.PairingCoordinator
import dev.aura.mobile.domain.RevocationCoordinator
import dev.aura.mobile.network.AuraApiClient
import dev.aura.mobile.network.AuraRealtimeClient
import dev.aura.mobile.protocol.AiCheckRequest
import dev.aura.mobile.protocol.AiCheckResponse
import dev.aura.mobile.protocol.AiLocalModel
import dev.aura.mobile.protocol.AiLocalResponse
import dev.aura.mobile.protocol.ApprovalCardView
import dev.aura.mobile.protocol.AuraWireJson
import dev.aura.mobile.protocol.ClarificationView
import dev.aura.mobile.protocol.SessionSummary
import dev.aura.mobile.protocol.SetupFinishRequest
import dev.aura.mobile.protocol.SetupFinishResponse
import dev.aura.mobile.protocol.SetupProgressResponse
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
import dev.aura.mobile.ui.state.SetupProblemActionKind
import dev.aura.mobile.ui.state.SetupProviderOption
import dev.aura.mobile.ui.state.SetupStartMode
import dev.aura.mobile.ui.state.SetupWizardStep
import dev.aura.mobile.ui.state.SetupWizardUiState
import dev.aura.mobile.ui.state.applyLocalAiResponse
import dev.aura.mobile.ui.state.buildSetupTimeZoneOptions
import dev.aura.mobile.ui.state.formatLocalAiRowSubtitle
import dev.aura.mobile.ui.state.formatSetupFirstReply
import dev.aura.mobile.ui.state.formatSetupTimeZoneLabel
import dev.aura.mobile.ui.state.hasLockedModelFields
import dev.aura.mobile.ui.state.resolveSetupProblemPresentation
import io.ktor.client.engine.mock.MockEngine
import io.ktor.client.engine.mock.MockEngineConfig
import io.ktor.client.engine.mock.MockRequestHandleScope
import io.ktor.client.engine.mock.respond
import io.ktor.client.plugins.HttpTimeoutCapability
import io.ktor.client.request.HttpRequestData
import io.ktor.client.request.HttpResponseData
import io.ktor.http.ContentType
import io.ktor.http.HttpHeaders
import io.ktor.http.HttpStatusCode
import io.ktor.http.content.TextContent
import io.ktor.http.headersOf
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.launch
import kotlinx.coroutines.test.TestScope
import kotlinx.coroutines.test.UnconfinedTestDispatcher
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.jsonArray
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.io.File

@OptIn(ExperimentalCoroutinesApi::class)
class SetupWizardFlowTest {

    private val jsonHeaders = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString())

    private class FakeCredStore(var state: PairedDeviceState? = null) : SecureCredentialStore {
        val savedStates = mutableListOf<PairedDeviceState>()
        override suspend fun load(): PairedDeviceState? = state
        override suspend fun save(state: PairedDeviceState) {
            this.state = state
            savedStates.add(state)
        }
        override suspend fun updateCursor(hubEpoch: String, lastWsSeq: Long) {
            state = state?.copy(hubEpoch = hubEpoch, lastWsSeq = lastWsSeq)
        }
        override suspend fun updatePreferences(
            appLockEnabled: Boolean?,
            palette: AuraPalette?,
            themeMode: AuraThemeMode?,
            quietHoursEnabled: Boolean?,
        ) {}
        override suspend fun wipeAll() { state = null }
    }

    private class FakeKeyStore(
        var failNextSign: Boolean = false,
    ) : HardwareKeyStore {
        val signedMessages = mutableListOf<ByteArray>()
        override suspend fun ensureUnlockKeyPair(): DevicePublicKey = DevicePublicKey(
            algorithm = "ed25519",
            publicKeyB64 = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=",
        )
        override suspend fun signApprovalUnlock(
            canonicalMessage: ByteArray,
            promptTitle: String,
            promptSubtitle: String,
        ): UnlockSignature {
            if (failNextSign) {
                failNextSign = false
                throw SecurityException("User cancelled biometric prompt")
            }
            signedMessages.add(canonicalMessage)
            return UnlockSignature(sigFormat = "ed25519", signatureB64 = "c2lnX3ZhbGlkX2Jhc2U2NA==")
        }
        override suspend fun deleteUnlockKey() {}
    }

    private class InMemoryLocalStore : AuraLocalStore {
        private val outbox = LinkedHashMap<String, OutboxMessage>()
        override suspend fun upsertSessions(sessions: List<SessionSummary>) {}
        override suspend fun listSessions(): List<SessionSummary> = emptyList()
        override suspend fun upsertEvents(sessionId: String, events: List<TurnEvent>) {}
        override suspend fun listEvents(sessionId: String): List<TurnEvent> = emptyList()
        override suspend fun latestEventSequence(sessionId: String): Long = 0L
        override suspend fun replaceOpenApprovals(approvals: List<ApprovalCardView>) {}
        override suspend fun upsertApproval(approval: ApprovalCardView) {}
        override suspend fun listApprovals(): List<ApprovalCardView> = emptyList()
        override suspend fun replaceOpenClarifications(clarifications: List<ClarificationView>) {}
        override suspend fun upsertClarification(clarification: ClarificationView) {}
        override suspend fun listClarifications(): List<ClarificationView> = emptyList()
        override suspend fun enqueueOutbox(message: OutboxMessage) { outbox[message.idempotencyKey] = message }
        override suspend fun listPendingOutbox(): List<OutboxMessage> =
            outbox.values.filter { it.state == OutboxState.QUEUED || it.state == OutboxState.SENDING }
        override suspend fun listOutboxForSession(sessionId: String): List<OutboxMessage> =
            outbox.values.filter { it.sessionId == sessionId && it.state != OutboxState.SENT }
        override suspend fun markOutboxState(idempotencyKey: String, state: OutboxState, attempts: Int, lastError: String?) {
            outbox[idempotencyKey] = outbox[idempotencyKey]?.copy(state = state, attempts = attempts, lastError = lastError) ?: return
        }
        override suspend fun deleteOutbox(idempotencyKey: String) { outbox.remove(idempotencyKey) }
        override suspend fun wipeAll() { outbox.clear() }
    }

    private fun TestScope.buildController(
        paired: PairedDeviceState?,
        keyStore: FakeKeyStore = FakeKeyStore(),
        credStore: FakeCredStore = FakeCredStore(paired),
        handler: suspend MockRequestHandleScope.(HttpRequestData) -> HttpResponseData,
    ): AuraAppController {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        val engine = MockEngine(
            MockEngineConfig().apply {
                this.dispatcher = dispatcher
                addHandler { req -> handler(req) }
            },
        )
        val api = AuraApiClient(engine)
        val rt = AuraRealtimeClient(api.httpClient)
        val local = InMemoryLocalStore()
        return AuraAppController(
            scope = backgroundScope,
            api = api,
            realtime = rt,
            localStore = local,
            credentialStore = credStore,
            pairingCoordinator = PairingCoordinator(api, keyStore, credStore),
            outboxCoordinator = OutboxCoordinator(api, local, credStore) { 1000L },
            approvalCoordinator = ApprovalCoordinator(api, keyStore, credStore, local),
            revocationCoordinator = RevocationCoordinator(rt, local, credStore, keyStore),
            configControlCoordinator = ConfigControlCoordinator(api, keyStore, credStore),
        )
    }

    private fun ownerPaired(capabilities: List<String> = listOf("chat", "approvals", "config_admin")): PairedDeviceState =
        PairedDeviceState(
            baseUrl = "http://127.0.0.1:8285",
            serverFingerprint = "sha256:${"a".repeat(64)}",
            deviceId = "dev_owner_1",
            credential = "aura_dev_dev_owner_1_secret",
            deviceName = "Owner Pixel",
            publicKeyAlg = "ed25519",
            capabilities = capabilities,
        )

    @Test
    fun completesFourStepFirstSetupWithCanonicalFinishProofAndMemoryOnlyKey() = runTest {
        val fp = "sha256:${"a".repeat(64)}"
        val setupToken = "b".repeat(64)
        val setupUri = "aura://setup?url=http%3A%2F%2F127.0.0.1%3A8285&fp=$fp&token=$setupToken"
        val secretApiKey = "sk-live-memory-only-key-999"

        val seenEndpoints = mutableListOf<String>()
        var capturedChallengePayloadSha = ""
        var capturedFinishBody = ""

        val engine = MockEngine { req ->
            val path = req.url.encodedPath
            val bodyText = (req.body as? TextContent)?.text.orEmpty()
            seenEndpoints.add("${req.method.value} $path")
            when (path) {
                "/v1/app/setup/status" -> respond(
                    content = """{"unclaimed":true,"server_fingerprint":"$fp","protocol_version":1,"listen_address":"127.0.0.1:8285"}""",
                    status = HttpStatusCode.OK,
                    headers = jsonHeaders,
                )
                "/v1/app/setup/claim" -> respond(
                    content = """{"device_id":"dev_owner_1","owner_id":"owner","credential":"aura_dev_dev_owner_1_secret","capabilities":["approvals","chat","config_admin","notifications","voice","vision","canvas","nodes"],"server_fingerprint":"$fp","protocol_version":1}""",
                    status = HttpStatusCode.OK,
                    headers = jsonHeaders,
                )
                "/v1/app/setup/progress" -> respond(
                    content = """{"needs_ai":true,"owner_name":"","time_zone":"","approval_mode":"auto_safe","config_file":"","locked":[]}""",
                    status = HttpStatusCode.OK,
                    headers = jsonHeaders,
                )
                "/v1/app/ai/local" -> respond(
                    content = """{"state":"running","recommended":"qwen3:8b","models":[{"id":"qwen3:8b","size_bytes":5225388164,"tools":true,"vision":false,"context_max":40960}]}""",
                    status = HttpStatusCode.OK,
                    headers = jsonHeaders,
                )
                "/v1/app/ai/check" -> {
                    val timeoutCfg = req.getCapabilityOrNull(HttpTimeoutCapability)
                    assertEquals(200_000L, timeoutCfg?.requestTimeoutMillis)
                    assertEquals(200_000L, timeoutCfg?.socketTimeoutMillis)
                    respond(
                        content = """{"ok":true,"problem":"","provider_message":"","model":"gpt-5-mini","models":[{"id":"gpt-5-mini","display_name":"GPT-5 mini","recommended":true,"price_known":true}],"reply":"Hello! I'm ready when you are.","first_reply_ms":1200,"tools_ok":true,"price_known":true,"context_tokens":400000,"local":false}""",
                        status = HttpStatusCode.OK,
                        headers = jsonHeaders,
                    )
                }
                "/v1/app/config" -> respond(
                    content = """{"active_revision":1,"global_revision":1,"node_local_revision":0,"config_mode":"ui","safe_mode":false,"pending_restart":false,"pending_restart_fields":[],"etag":"\"rev1\"","config":{},"provenance":{}}""",
                    status = HttpStatusCode.OK,
                    headers = jsonHeaders,
                )
                "/v1/app/config/challenge" -> {
                    val obj = Json.parseToJsonElement(bodyText).jsonObject
                    assertEquals("config_apply", obj["action_kind"]!!.jsonPrimitive.content)
                    capturedChallengePayloadSha = obj["payload_sha256"]!!.jsonPrimitive.content
                    respond(
                        content = """{"nonce":"${"c".repeat(64)}","domain":"aura-config-apply-v1","device_id":"dev_owner_1","action_kind":"config_apply","base_revision":1,"payload_sha256":"$capturedChallengePayloadSha","expires_at":"2026-12-25T12:01:00Z"}""",
                        status = HttpStatusCode.OK,
                        headers = jsonHeaders,
                    )
                }
                "/v1/app/setup/finish" -> {
                    capturedFinishBody = bodyText
                    respond(
                        content = """{"revision":2,"model":"gpt-5-mini","restarting":true}""",
                        status = HttpStatusCode.OK,
                        headers = jsonHeaders,
                    )
                }
                else -> error("Unexpected path: $path")
            }
        }

        val credStore = FakeCredStore()
        val keyStore = FakeKeyStore()
        val coordinator = ConfigControlCoordinator(AuraApiClient(engine), keyStore, credStore)

        val paired = coordinator.claimSetupOwner(setupUri, "Owner Pixel", "android")
        assertEquals("dev_owner_1", paired.deviceId)

        val progress = coordinator.getSetupProgress()
        assertTrue(progress.needsAi)
        assertEquals("auto_safe", progress.approvalMode)

        val local = coordinator.getAiLocal()
        assertEquals("running", local.state)
        assertEquals("qwen3:8b", local.recommended)
        assertEquals(1, local.models.size)

        val checked = coordinator.checkAi(
            AiCheckRequest(provider = "openai", apiKey = secretApiKey),
        )
        assertTrue(checked.ok)
        assertEquals("gpt-5-mini", checked.model)
        assertTrue(checked.priceKnown)
        assertTrue(checked.toolsOk)

        val finishReq = SetupFinishRequest(
            provider = "openai",
            model = "gpt-5-mini",
            apiKey = secretApiKey,
            dailyLimitMicros = 10_000_000L,
            ownerName = "Angga",
            timeZone = "Asia/Jakarta",
            approvalMode = "auto_safe",
            baseRevision = 1L,
        )
        val expectedDigest = AuraCrypto.canonicalConfigSha256(
            ConfigControlCoordinator.buildSetupFinishUnlockDigestPayload(finishReq),
        )
        val expectedKeySha = HexCodec.encodeLower(PlatformCrypto.sha256(secretApiKey.encodeToByteArray()))
        assertEquals(
            expectedKeySha,
            ConfigControlCoordinator.buildSetupFinishUnlockDigestPayload(finishReq)["api_key_sha256"]!!.jsonPrimitive.content,
        )

        val finished = coordinator.finishSetup(finishReq)
        assertEquals(2L, finished.revision)
        assertEquals("gpt-5-mini", finished.model)
        assertTrue(finished.restarting)
        assertEquals(expectedDigest, capturedChallengePayloadSha)
        assertTrue(capturedFinishBody.contains("\"unlock_proof\""))
        assertEquals(1, keyStore.signedMessages.size)

        val signedText = keyStore.signedMessages.single().decodeToString()
        assertFalse("Raw API key must never enter signed challenge", signedText.contains(secretApiKey))
        assertTrue("API key must never be persisted to credential store", credStore.savedStates.none { it.toString().contains(secretApiKey) })
        assertTrue(seenEndpoints.contains("GET /v1/app/setup/progress"))
        assertTrue(seenEndpoints.contains("GET /v1/app/ai/local"))
        assertTrue(seenEndpoints.contains("POST /v1/app/ai/check"))
        assertTrue(seenEndpoints.contains("POST /v1/app/setup/finish"))
    }

    @Test
    fun aiCheckConfigures200SecondTimeoutAndCancelsImmediately() = runTest {
        val started = CompletableDeferred<Unit>()
        val cancelled = CompletableDeferred<Unit>()
        var observedTimeoutMs: Long? = null

        val engine = MockEngine { req ->
            observedTimeoutMs = req.getCapabilityOrNull(HttpTimeoutCapability)?.requestTimeoutMillis
            started.complete(Unit)
            try {
                CompletableDeferred<Unit>().await()
            } finally {
                cancelled.complete(Unit)
            }
            respond("{}", HttpStatusCode.OK, jsonHeaders)
        }

        val api = AuraApiClient(engine)
        val job = launch {
            api.checkAi(
                baseUrl = "http://127.0.0.1:8285",
                credential = "aura_dev_1_cred",
                request = AiCheckRequest(provider = "ollama", model = "qwen3:8b"),
            )
        }
        started.await()
        assertEquals(AuraApiClient.HTTP_AI_CHECK_TIMEOUT_MS, observedTimeoutMs)
        assertEquals(200_000L, observedTimeoutMs)

        job.cancel()
        cancelled.await()
        assertTrue(job.isCancelled)
    }

    @Test
    fun everySetupProblemRowProducesExpectedTitleAndActions() {
        val cases = listOf(
            Triple("key_rejected", SetupProviderOption.OPENAI, "OpenAI didn't accept this key") to
                (SetupProblemActionKind.PASTE_NEW_KEY to SetupProblemActionKind.OPEN_KEY_URL),
            Triple("no_credit", SetupProviderOption.OPENAI, "Your OpenAI account has no credit") to
                (SetupProblemActionKind.OPEN_BILLING_URL to SetupProblemActionKind.CHECK_AGAIN),
            Triple("busy", SetupProviderOption.ANTHROPIC, "Anthropic is busy right now") to
                (SetupProblemActionKind.CHECK_AGAIN to null),
            Triple("unreachable", SetupProviderOption.GEMINI, "Aura can't reach Google Gemini. Check the internet connection of the computer running Aura.") to
                (SetupProblemActionKind.CHECK_AGAIN to null),
            Triple("bad_address", SetupProviderOption.CUSTOM, "There is no AI service at this address") to
                (SetupProblemActionKind.CHANGE_ADDRESS to null),
            Triple("address_not_allowed", SetupProviderOption.CUSTOM, "Aura can't use this address. It works with https addresses, and with addresses that start with 192.168, 10 or 172.16 to 172.31.") to
                (SetupProblemActionKind.CHANGE_ADDRESS to null),
            Triple("local_not_running", SetupProviderOption.OLLAMA, "Ollama isn't running") to
                (SetupProblemActionKind.CHECK_AGAIN to SetupProblemActionKind.USE_ANOTHER_AI),
            Triple("local_no_model", SetupProviderOption.OLLAMA, "Ollama has no model yet") to
                (SetupProblemActionKind.OPEN_OLLAMA_LIBRARY to SetupProblemActionKind.USE_ANOTHER_AI),
            Triple("model_missing", SetupProviderOption.OPENAI, "OpenAI doesn't know this model") to
                (SetupProblemActionKind.PICK_ANOTHER_MODEL to null),
            Triple("no_tools", SetupProviderOption.OLLAMA, "This model can chat, but can't do tasks") to
                (SetupProblemActionKind.PICK_ANOTHER_MODEL to SetupProblemActionKind.USE_ANOTHER_AI),
            Triple("little_room", SetupProviderOption.OLLAMA, "This model would forget quickly") to
                (SetupProblemActionKind.GIVE_MORE_ROOM to SetupProblemActionKind.PICK_ANOTHER_MODEL),
            Triple("no_answer", SetupProviderOption.OLLAMA, "qwen3:8b didn't answer in time") to
                (SetupProblemActionKind.CHECK_AGAIN to SetupProblemActionKind.PICK_ANOTHER_MODEL),
            Triple("provider_error", SetupProviderOption.OPENAI, "OpenAI answered with an error") to
                (SetupProblemActionKind.CHECK_AGAIN to SetupProblemActionKind.USE_ANOTHER_AI),
        )

        for ((input, expectedActions) in cases) {
            val (code, provider, expectedTitle) = input
            val res = AiCheckResponse(
                ok = false,
                problem = code,
                providerMessage = if (code == "provider_error") "upstream gateway 502" else "",
                canGiveMoreRoom = if (code == "little_room") true else null,
            )
            val presentation = resolveSetupProblemPresentation(res, provider, "qwen3:8b")
            assertNotNull("Expected presentation for problem '$code'", presentation)
            assertEquals("Title mismatch for '$code'", expectedTitle, presentation!!.title)
            assertEquals("Primary action mismatch for '$code'", expectedActions.first, presentation.primaryAction)
            assertEquals("Secondary action mismatch for '$code'", expectedActions.second, presentation.secondaryAction)
            if (code == "provider_error") {
                assertEquals("upstream gateway 502", presentation.technicalDetails)
            }
            if (code == "little_room") {
                assertEquals("Give it more room", presentation.primaryActionLabel)
            }
        }

        val chooseModel = resolveSetupProblemPresentation(
            AiCheckResponse(ok = false, problem = "choose_model"),
            SetupProviderOption.OPENAI,
            "",
        )
        assertNull("choose_model must not render an error card", chooseModel)

        val littleRoomNoCopy = resolveSetupProblemPresentation(
            AiCheckResponse(ok = false, problem = "little_room", canGiveMoreRoom = false),
            SetupProviderOption.OLLAMA,
            "aura-qwen3-8b",
        )
        assertEquals(SetupProblemActionKind.PICK_ANOTHER_MODEL, littleRoomNoCopy!!.primaryAction)
    }

    @Test
    fun setupProgressRoutesOwnerToStep2AndNonConfigAdminToOwnerNotice() = runTest(UnconfinedTestDispatcher()) {
        val ownerCtrl = buildController(ownerPaired()) { req ->
            when (req.url.encodedPath) {
                "/v1/app/setup/progress" -> respond(
                    content = """{"needs_ai":true,"owner_name":"Angga","time_zone":"Asia/Jakarta","approval_mode":"strict","config_file":"","locked":["owner.timezone"]}""",
                    status = HttpStatusCode.OK,
                    headers = jsonHeaders,
                )
                "/v1/app/ai/local" -> respond(
                    content = """{"state":"running","recommended":"qwen3:8b","models":[{"id":"qwen3:8b","size_bytes":5000,"tools":true,"vision":false,"context_max":32768}]}""",
                    status = HttpStatusCode.OK,
                    headers = jsonHeaders,
                )
                else -> respond("{}", HttpStatusCode.OK, jsonHeaders)
            }
        }
        ownerCtrl.start()
        runCurrent()
        assertEquals(AppRoute.SETUP_WIZARD, ownerCtrl.state.value.route)
        assertEquals(SetupWizardStep.CHOOSE_AI, ownerCtrl.state.value.setupWizard.step)
        assertEquals("Angga", ownerCtrl.state.value.setupWizard.ownerName)
        assertEquals("Asia/Jakarta", ownerCtrl.state.value.setupWizard.timeZoneId)
        assertTrue(ownerCtrl.state.value.setupWizard.isTimeZoneLocked)
        assertEquals(SetupProviderOption.OLLAMA, ownerCtrl.state.value.setupWizard.selectedProvider)

        val nonAdminCtrl = buildController(ownerPaired(capabilities = listOf("chat", "approvals"))) { _ ->
            respond("""{"error":{"code":"capability_denied","message":"missing config_admin"}}""", HttpStatusCode.Forbidden, jsonHeaders)
        }
        nonAdminCtrl.start()
        runCurrent()
        nonAdminCtrl.openSetupWizard()
        runCurrent()
        assertEquals(AppRoute.SETUP_WIZARD, nonAdminCtrl.state.value.route)
        assertEquals(SetupWizardStep.START, nonAdminCtrl.state.value.setupWizard.step)
        assertEquals(SetupStartMode.NO_AI_NON_OWNER, nonAdminCtrl.state.value.setupWizard.startMode)
    }

    @Test
    fun stateMatrixCoversMissingLinkClaimedRateLimitManagedFilePrivateConfirmRecheckAndAlreadyFinished() = runTest(UnconfinedTestDispatcher()) {
        val keyStore = FakeKeyStore()
        var finishAttempts = 0
        var checkCalls = 0
        var statusMode = "claimed"
        val ctrl = buildController(null, keyStore = keyStore) { req ->
            when (req.url.encodedPath) {
                "/v1/app/setup/status" -> when (statusMode) {
                    "rate_limited" -> respond(
                        content = """{"error":{"code":"rate_limited","message":"too many tries"}}""",
                        status = HttpStatusCode.TooManyRequests,
                        headers = jsonHeaders,
                    )
                    else -> respond(
                        content = """{"error":{"code":"setup_already_claimed","message":"already claimed"}}""",
                        status = HttpStatusCode.Gone,
                        headers = jsonHeaders,
                    )
                }
                else -> respond("{}", HttpStatusCode.OK, jsonHeaders)
            }
        }
        ctrl.openSetupWizard("")
        runCurrent()
        assertEquals(SetupStartMode.LINK_MISSING_OR_EXPIRED, ctrl.state.value.setupWizard.startMode)

        val validUri = "aura://setup?url=http%3A%2F%2F127.0.0.1%3A8285&fp=sha256:${"a".repeat(64)}&token=${"b".repeat(64)}"
        ctrl.openSetupWizard(validUri)
        runCurrent()
        assertEquals(SetupStartMode.ALREADY_CLAIMED, ctrl.state.value.setupWizard.startMode)

        statusMode = "rate_limited"
        ctrl.openSetupWizard(validUri)
        runCurrent()
        assertTrue(ctrl.state.value.setupWizard.rateLimitSecondsRemaining > 0)

        val managedCtrl = buildController(ownerPaired()) { req ->
            when (req.url.encodedPath) {
                "/v1/app/setup/progress" -> respond(
                    content = """{"needs_ai":true,"owner_name":"","time_zone":"","approval_mode":"auto_safe","config_file":"/etc/aura/config.yaml","locked":[]}""",
                    status = HttpStatusCode.OK,
                    headers = jsonHeaders,
                )
                else -> respond("{}", HttpStatusCode.OK, jsonHeaders)
            }
        }
        managedCtrl.start()
        runCurrent()
        assertEquals(SetupWizardStep.CHOOSE_AI, managedCtrl.state.value.setupWizard.step)
        assertTrue(managedCtrl.state.value.setupWizard.isManagedFileBlocked)
        assertEquals("/etc/aura/config.yaml", managedCtrl.state.value.setupWizard.managedConfigFile)

        val recheckKeyStore = FakeKeyStore()
        val recheckCtrl = buildController(ownerPaired(), keyStore = recheckKeyStore) { req ->
            when (req.url.encodedPath) {
                "/v1/app/setup/progress" -> respond(
                    content = """{"needs_ai":true,"owner_name":"","time_zone":"","approval_mode":"auto_safe","config_file":"","locked":["owner.name"]}""",
                    status = HttpStatusCode.OK,
                    headers = jsonHeaders,
                )
                "/v1/app/ai/local" -> respond(
                    content = """{"state":"absent","recommended":"","models":[]}""",
                    status = HttpStatusCode.OK,
                    headers = jsonHeaders,
                )
                "/v1/app/ai/check" -> {
                    checkCalls++
                    val body = (req.body as? TextContent)?.text.orEmpty()
                    if (checkCalls == 1 && !body.contains("\"allow_private_endpoint\":true")) {
                        respond(
                            content = """{"error":{"code":"unlock_required","message":"home network needs confirm"}}""",
                            status = HttpStatusCode.Forbidden,
                            headers = jsonHeaders,
                        )
                    } else {
                        respond(
                            content = """{"ok":true,"problem":"","provider_message":"","model":"llama3","models":[{"id":"llama3","display_name":"Llama 3","recommended":true,"price_known":false}],"reply":"Hi there!","first_reply_ms":850,"tools_ok":true,"price_known":false,"context_tokens":32768,"local":false}""",
                            status = HttpStatusCode.OK,
                            headers = jsonHeaders,
                        )
                    }
                }
                "/v1/app/config" -> respond(
                    content = """{"active_revision":1,"global_revision":1,"node_local_revision":0,"config_mode":"ui","safe_mode":false,"pending_restart":false,"pending_restart_fields":[],"etag":"\"rev1\"","config":{},"provenance":{}}""",
                    status = HttpStatusCode.OK,
                    headers = jsonHeaders,
                )
                "/v1/app/config/challenge" -> respond(
                    content = """{"nonce":"${"d".repeat(64)}","domain":"aura-config-apply-v1","device_id":"dev_owner_1","action_kind":"config_apply","base_revision":1,"payload_sha256":"${"e".repeat(64)}","expires_at":"2026-12-25T12:01:00Z"}""",
                    status = HttpStatusCode.OK,
                    headers = jsonHeaders,
                )
                "/v1/app/setup/finish" -> {
                    finishAttempts++
                    val bodyObj = Json.parseToJsonElement((req.body as? TextContent)?.text.orEmpty()).jsonObject
                    assertEquals("", bodyObj["owner_name"]!!.jsonPrimitive.content)
                    assertNull(bodyObj["daily_limit_micros"])
                    if (finishAttempts == 1) {
                        respond(
                            content = """{"error":{"code":"setup_check_required","message":"check expired"}}""",
                            status = HttpStatusCode.Conflict,
                            headers = jsonHeaders,
                        )
                    } else {
                        respond(
                            content = """{"revision":2,"model":"llama3","restarting":false}""",
                            status = HttpStatusCode.OK,
                            headers = jsonHeaders,
                        )
                    }
                }
                else -> respond("{}", HttpStatusCode.OK, jsonHeaders)
            }
        }
        recheckCtrl.start()
        runCurrent()
        recheckCtrl.selectSetupProvider(SetupProviderOption.CUSTOM)
        recheckCtrl.updateSetupCustomBaseUrl("http://192.168.1.50:11434/v1")
        recheckCtrl.runSetupAiCheck()
        runCurrent()
        assertTrue(recheckCtrl.state.value.setupWizard.needsPrivateEndpointConfirm)

        recheckCtrl.runSetupAiCheck(confirmPrivateEndpoint = true)
        runCurrent()
        assertEquals(SetupWizardStep.AI_WORKS, recheckCtrl.state.value.setupWizard.step)
        assertFalse(recheckCtrl.state.value.setupWizard.checkResult!!.priceKnown)

        recheckCtrl.continueSetupToBasics()
        assertEquals(SetupWizardStep.BASICS, recheckCtrl.state.value.setupWizard.step)

        recheckKeyStore.failNextSign = true
        recheckCtrl.finishSetupWizard()
        runCurrent()
        assertEquals(SetupWizardStep.BASICS, recheckCtrl.state.value.setupWizard.step)
        assertEquals("Nothing was saved yet", recheckCtrl.state.value.setupWizard.notice)

        val signedBeforeFinish = recheckKeyStore.signedMessages.size
        recheckCtrl.finishSetupWizard()
        runCurrent()
        assertEquals(2, finishAttempts)
        assertEquals(SetupWizardStep.READY, recheckCtrl.state.value.setupWizard.step)
        assertTrue(
            "setup_check_required must obtain a fresh hardware proof and never reuse the prior proof",
            recheckKeyStore.signedMessages.size >= signedBeforeFinish + 2,
        )
        assertEquals("", recheckCtrl.state.value.setupWizard.apiKey)

        val alreadyDoneCtrl = buildController(ownerPaired()) { req ->
            when (req.url.encodedPath) {
                "/v1/app/setup/progress" -> respond(
                    content = """{"needs_ai":true,"owner_name":"","time_zone":"","approval_mode":"auto_safe","config_file":"","locked":[]}""",
                    status = HttpStatusCode.OK,
                    headers = jsonHeaders,
                )
                "/v1/app/ai/local" -> respond("""{"state":"absent","recommended":"","models":[]}""", HttpStatusCode.OK, jsonHeaders)
                "/v1/app/ai/check" -> respond(
                    content = """{"ok":true,"problem":"","provider_message":"","model":"gpt-5-mini","models":[],"reply":"Hello!","first_reply_ms":500,"tools_ok":true,"price_known":true,"context_tokens":200000,"local":false}""",
                    status = HttpStatusCode.OK,
                    headers = jsonHeaders,
                )
                "/v1/app/config" -> respond("""{"active_revision":1,"global_revision":1,"node_local_revision":0,"config_mode":"ui","safe_mode":false,"pending_restart":false,"pending_restart_fields":[],"etag":"\"rev1\"","config":{},"provenance":{}}""", HttpStatusCode.OK, jsonHeaders)
                "/v1/app/config/challenge" -> respond("""{"nonce":"${"f".repeat(64)}","domain":"aura-config-apply-v1","device_id":"dev_owner_1","action_kind":"config_apply","base_revision":1,"payload_sha256":"${"e".repeat(64)}","expires_at":"2026-12-25T12:01:00Z"}""", HttpStatusCode.OK, jsonHeaders)
                "/v1/app/setup/finish" -> respond(
                    content = """{"error":{"code":"setup_already_finished","message":"already configured"}}""",
                    status = HttpStatusCode.Conflict,
                    headers = jsonHeaders,
                )
                else -> respond("{}", HttpStatusCode.OK, jsonHeaders)
            }
        }
        alreadyDoneCtrl.start()
        runCurrent()
        alreadyDoneCtrl.selectSetupProvider(SetupProviderOption.OPENAI)
        alreadyDoneCtrl.updateSetupApiKey("sk-test")
        alreadyDoneCtrl.runSetupAiCheck()
        runCurrent()
        alreadyDoneCtrl.continueSetupToBasics()
        alreadyDoneCtrl.finishSetupWizard()
        runCurrent()
        assertEquals(SetupWizardStep.READY, alreadyDoneCtrl.state.value.setupWizard.step)
    }

    @Test
    fun everydayWizardCopyHasZeroForbiddenDeveloperJargonAndUsesYourComputer() {
        val repoRoot = locateRepoRoot()
        val wizardScreenSrc = File(
            repoRoot,
            "clients/mobile/composeApp/src/commonMain/kotlin/dev/aura/mobile/ui/screens/SetupWizardScreen.kt",
        ).readText()
        val wizardStateSrc = File(
            repoRoot,
            "clients/mobile/composeApp/src/commonMain/kotlin/dev/aura/mobile/ui/state/SetupWizardState.kt",
        ).readText()

        val exemptBlock = Regex(
            """@OptIn\(ExperimentalLayoutApi::class\)\s*@Composable\s*private fun SetupCustomProviderBlock[\s\S]*?\n\}""",
        )
        val everydayScreenSrc = wizardScreenSrc.replace(exemptBlock, "")
        val stringLiteralRegex = Regex(""""([^"\\]*(?:\\.[^"\\]*)*)"""")
        val extractedStrings = (
            stringLiteralRegex.findAll(everydayScreenSrc).map { it.groupValues[1] } +
                stringLiteralRegex.findAll(wizardStateSrc).map { it.groupValues[1] }
            )
            .filterNot { it.startsWith("http://") || it.startsWith("https://") }
            .filterNot { it.contains("usage.") || it.contains("owner.") || it.contains("security.") || it.contains("models.") || it.contains("model_routes.") }
            .filterNot { it in setOf("openai_chat_compat", "openai_responses", "anthropic_messages", "gemini_native", "auto_safe") }
            .toList()

        val forbiddenWords = listOf(
            "token",
            "vault",
            "webauthn",
            "persona",
            "soul",
            "protocol",
            "revision",
            "yaml",
            "station",
            "daemon",
        )
        val violations = mutableListOf<String>()
        for (text in extractedStrings) {
            val lower = text.lowercase()
            for (word in forbiddenWords) {
                if (Regex("""\b${Regex.escape(word)}\b""").containsMatchIn(lower)) {
                    violations += "Forbidden word '$word' in '$text'"
                }
            }
            if (lower.contains("this computer")) {
                violations += "Found 'this computer' instead of 'your computer' in '$text'"
            }
        }
        assertEquals(emptyList<String>(), violations)
    }

    @Test
    fun parsesGoldenContractPayloadsAndConfirmsBuildProviderAndModelPatchRemoved() {
        val repoRoot = locateRepoRoot()
        val raw = File(repoRoot, "testdata/golden/app-contracts.json").readText()
        val root = Json.parseToJsonElement(raw).jsonObject
        val endpoints = root["rest_endpoints"]!!.jsonArray.map { it.jsonObject }

        fun responseFieldsFor(path: String): Set<String> =
            endpoints.first { it["path"]!!.jsonPrimitive.content == path }["response_fields"]!!
                .jsonArray.map { it.jsonPrimitive.content }.toSet()

        fun requestFieldsFor(path: String): Set<String> =
            endpoints.first { it["path"]!!.jsonPrimitive.content == path }["request_fields"]!!
                .jsonArray.map { it.jsonPrimitive.content }.toSet()

        val progressJson = """{"needs_ai":true,"owner_name":"Angga","time_zone":"Asia/Jakarta","approval_mode":"auto_safe","config_file":"","locked":["owner.name"]}"""
        val progress = AuraWireJson.decodeFromString(SetupProgressResponse.serializer(), progressJson)
        assertTrue(progress.needsAi)
        assertEquals(responseFieldsFor("/v1/app/setup/progress"), Json.parseToJsonElement(progressJson).jsonObject.keys)

        val localJson = """{"state":"running","recommended":"qwen3:8b","models":[{"id":"qwen3:8b","size_bytes":5225388164,"tools":true,"vision":false,"context_max":40960}]}"""
        val local = AuraWireJson.decodeFromString(AiLocalResponse.serializer(), localJson)
        assertEquals("running", local.state)
        assertEquals(responseFieldsFor("/v1/app/ai/local"), Json.parseToJsonElement(localJson).jsonObject.keys)

        val checkJson = """{"ok":true,"problem":"","provider_message":"","model":"gpt-5-mini","models":[{"id":"gpt-5-mini","display_name":"GPT-5 mini","recommended":true,"price_known":true}],"reply":"Hello!","first_reply_ms":1200,"tools_ok":true,"price_known":true,"context_tokens":400000,"context_needed":16384,"can_give_more_room":false,"local":false}"""
        val check = AuraWireJson.decodeFromString(AiCheckResponse.serializer(), checkJson)
        assertTrue(check.ok)
        assertEquals(responseFieldsFor("/v1/app/ai/check"), Json.parseToJsonElement(checkJson).jsonObject.keys)

        val finishJson = """{"revision":2,"model":"gpt-5-mini","restarting":true}"""
        val finish = AuraWireJson.decodeFromString(SetupFinishResponse.serializer(), finishJson)
        assertEquals(2L, finish.revision)
        assertEquals(responseFieldsFor("/v1/app/setup/finish"), Json.parseToJsonElement(finishJson).jsonObject.keys)

        assertTrue("daily_limit_micros" in requestFieldsFor("/v1/app/setup/finish"))
        assertTrue("give_more_room" in requestFieldsFor("/v1/app/ai/check"))

        val mobileRoot = File(repoRoot, "clients/mobile/composeApp/src")
        val legacyHits = mobileRoot.walkTopDown()
            .filter { it.isFile && it.extension == "kt" && it.name != "SetupWizardFlowTest.kt" }
            .filter { it.readText().contains("buildProviderAndModelPatch") }
            .map { it.relativeTo(repoRoot).path }
            .toList()
        assertEquals("Legacy model patch builder must be deleted everywhere", emptyList<String>(), legacyHits)
    }

    @Test
    fun formattingHelpersProduceExpectedPlainLanguageOutput() {
        assertEquals("Looking for an AI on your computer", formatLocalAiRowSubtitle(true, "absent", 0))
        assertEquals("Ollama is running, 2 models found. Free and private", formatLocalAiRowSubtitle(false, "running", 2))
        assertEquals("Ollama is running, 1 model found. Free and private", formatLocalAiRowSubtitle(false, "running", 1))
        assertEquals("First reply in 1.2 seconds", formatSetupFirstReply(1200L))
        assertEquals("Jakarta time, 10:12 now", formatSetupTimeZoneLabel("Asia/Jakarta", "10:12"))
        assertEquals("New York time, 09:05 now", formatSetupTimeZoneLabel("America/New_York", "09:05"))
        assertTrue(hasLockedModelFields(listOf("models.definitions.primary")))
        assertFalse(hasLockedModelFields(listOf("owner.name", "owner.timezone")))

        val defaulted = applyLocalAiResponse(
            SetupWizardUiState(),
            AiLocalResponse(
                state = "running",
                recommended = "qwen3:8b",
                models = listOf(AiLocalModel(id = "qwen3:8b", sizeBytes = 100L, tools = true, vision = false, contextMax = 32768)),
            ),
        )
        assertEquals(SetupProviderOption.OLLAMA, defaulted.selectedProvider)
        assertEquals("qwen3:8b", defaulted.selectedModelId)

        val noRec = applyLocalAiResponse(
            SetupWizardUiState(),
            AiLocalResponse(state = "absent", recommended = "", models = emptyList()),
        )
        assertNull(noRec.selectedProvider)
    }

    @Test
    fun modelSwitchRecheckGuardsFailedCancelledAndPrivateEndpointSwitches() = runTest(UnconfinedTestDispatcher()) {
        val gate = CompletableDeferred<Unit>()
        val startedCancelCheck = CompletableDeferred<Unit>()
        var checkMode = "ok_first"
        var privateProofObservedOnSwitch = false
        val keyStore = FakeKeyStore()

        val ctrl = buildController(ownerPaired(), keyStore = keyStore) { req ->
            val body = (req.body as? TextContent)?.text.orEmpty()
            when (req.url.encodedPath) {
                "/v1/app/setup/progress" -> respond(
                    """{"needs_ai":true,"owner_name":"","time_zone":"","approval_mode":"auto_safe","config_file":"","locked":[]}""",
                    HttpStatusCode.OK,
                    jsonHeaders,
                )
                "/v1/app/ai/local" -> respond("""{"state":"absent","recommended":"","models":[]}""", HttpStatusCode.OK, jsonHeaders)
                "/v1/app/config" -> respond("""{"active_revision":1,"global_revision":1,"node_local_revision":0,"config_mode":"ui","safe_mode":false,"pending_restart":false,"pending_restart_fields":[],"etag":"\"rev1\"","config":{},"provenance":{}}""", HttpStatusCode.OK, jsonHeaders)
                "/v1/app/config/challenge" -> respond("""{"nonce":"${"c".repeat(64)}","domain":"aura-config-apply-v1","device_id":"dev_owner_1","action_kind":"config_apply","base_revision":1,"payload_sha256":"${"d".repeat(64)}","expires_at":"2026-12-25T12:01:00Z"}""", HttpStatusCode.OK, jsonHeaders)
                "/v1/app/ai/check" -> when (checkMode) {
                    "ok_first" -> respond(
                        """{"ok":true,"problem":"","provider_message":"","model":"llama3","models":[{"id":"llama3","display_name":"Llama 3","recommended":true,"price_known":false},{"id":"bad-model","display_name":"Bad","recommended":false,"price_known":false},{"id":"llama3-big","display_name":"Llama 3 Big","recommended":false,"price_known":false}],"reply":"Hello!","first_reply_ms":500,"tools_ok":true,"price_known":false,"context_tokens":32768,"local":false}""",
                        HttpStatusCode.OK,
                        jsonHeaders,
                    )
                    "fail_switch" -> respond(
                        """{"ok":false,"problem":"no_tools","provider_message":"","model":"bad-model","models":[{"id":"llama3","display_name":"Llama 3","recommended":true,"price_known":false},{"id":"bad-model","display_name":"Bad","recommended":false,"price_known":false}],"reply":"","first_reply_ms":0,"tools_ok":false,"price_known":false,"context_tokens":0,"local":false}""",
                        HttpStatusCode.OK,
                        jsonHeaders,
                    )
                    "hang_cancel" -> {
                        startedCancelCheck.complete(Unit)
                        gate.await()
                        respond("{}", HttpStatusCode.OK, jsonHeaders)
                    }
                    "private_switch" -> {
                        val obj = Json.parseToJsonElement(body).jsonObject
                        privateProofObservedOnSwitch = obj["allow_private_endpoint"]?.jsonPrimitive?.content == "true" &&
                            obj["unlock_proof"] != null
                        respond(
                            """{"ok":true,"problem":"","provider_message":"","model":"llama3-big","models":[],"reply":"Hello big!","first_reply_ms":600,"tools_ok":true,"price_known":false,"context_tokens":65536,"local":false}""",
                            HttpStatusCode.OK,
                            jsonHeaders,
                        )
                    }
                    else -> respond("{}", HttpStatusCode.OK, jsonHeaders)
                }
                else -> respond("{}", HttpStatusCode.OK, jsonHeaders)
            }
        }

        ctrl.start()
        runCurrent()
        ctrl.selectSetupProvider(SetupProviderOption.CUSTOM)
        ctrl.updateSetupCustomBaseUrl("http://192.168.1.50:11434/v1")
        ctrl.runSetupAiCheck(confirmPrivateEndpoint = true)
        runCurrent()
        assertEquals(SetupWizardStep.AI_WORKS, ctrl.state.value.setupWizard.step)
        assertTrue(ctrl.state.value.setupWizard.isVerifiedAiReady)
        assertEquals("llama3", ctrl.state.value.setupWizard.selectedModelId)

        checkMode = "hang_cancel"
        ctrl.selectSetupModelAndRecheck("slow-model")
        runCurrent()
        startedCancelCheck.await()
        assertEquals("llama3", ctrl.state.value.setupWizard.selectedModelId)
        assertEquals("slow-model", ctrl.state.value.setupWizard.pendingCheckModelId)
        assertFalse(ctrl.state.value.setupWizard.isVerifiedAiReady)
        ctrl.cancelSetupAiCheck()
        runCurrent()
        assertNull(ctrl.state.value.setupWizard.pendingCheckModelId)
        assertEquals("llama3", ctrl.state.value.setupWizard.selectedModelId)
        assertTrue(ctrl.state.value.setupWizard.isVerifiedAiReady)

        checkMode = "fail_switch"
        ctrl.selectSetupModelAndRecheck("bad-model")
        runCurrent()
        assertEquals("llama3", ctrl.state.value.setupWizard.selectedModelId)
        assertEquals("bad-model", ctrl.state.value.setupWizard.pendingCheckModelId)
        assertFalse(ctrl.state.value.setupWizard.isVerifiedAiReady)
        ctrl.continueSetupToBasics()
        assertEquals(SetupWizardStep.AI_WORKS, ctrl.state.value.setupWizard.step)

        checkMode = "private_switch"
        ctrl.selectSetupModelAndRecheck("llama3-big")
        runCurrent()
        assertTrue("Private endpoint model switch must attach fresh unlock_proof directly", privateProofObservedOnSwitch)
        assertEquals("llama3-big", ctrl.state.value.setupWizard.selectedModelId)
        assertNull(ctrl.state.value.setupWizard.pendingCheckModelId)
        assertTrue(ctrl.state.value.setupWizard.isVerifiedAiReady)
    }

    @Test
    fun clearSetupProviderResetsOpenAiAndReadyQuickActionsBootstrapSessionAndSync() = runTest(UnconfinedTestDispatcher()) {
        val fp = "sha256:${"a".repeat(64)}"
        val setupUri = "aura://setup?url=http%3A%2F%2F127.0.0.1%3A8285&fp=$fp&token=${"b".repeat(64)}"
        var sessionsFetched = false
        val ctrl = buildController(null) { req ->
            when (req.url.encodedPath) {
                "/v1/app/setup/status" -> respond(
                    """{"unclaimed":true,"server_fingerprint":"$fp","protocol_version":1,"listen_address":"127.0.0.1:8285"}""",
                    HttpStatusCode.OK,
                    jsonHeaders,
                )
                "/v1/app/setup/claim" -> respond(
                    """{"device_id":"dev_owner_1","owner_id":"owner","credential":"aura_dev_dev_owner_1_secret","capabilities":["chat","approvals","config_admin"],"server_fingerprint":"$fp","protocol_version":1}""",
                    HttpStatusCode.OK,
                    jsonHeaders,
                )
                "/v1/app/setup/progress" -> respond(
                    """{"needs_ai":true,"owner_name":"","time_zone":"","approval_mode":"auto_safe","config_file":"","locked":[]}""",
                    HttpStatusCode.OK,
                    jsonHeaders,
                )
                "/v1/app/ai/local" -> respond("""{"state":"absent","recommended":"","models":[]}""", HttpStatusCode.OK, jsonHeaders)
                "/v1/app/ai/check" -> respond(
                    """{"ok":true,"problem":"","provider_message":"","model":"gpt-5-mini","models":[],"reply":"Hello!","first_reply_ms":400,"tools_ok":true,"price_known":true,"context_tokens":200000,"local":false}""",
                    HttpStatusCode.OK,
                    jsonHeaders,
                )
                "/v1/app/config" -> respond("""{"active_revision":1,"global_revision":1,"node_local_revision":0,"config_mode":"ui","safe_mode":false,"pending_restart":false,"pending_restart_fields":[],"etag":"\"rev1\"","config":{},"provenance":{}}""", HttpStatusCode.OK, jsonHeaders)
                "/v1/app/config/challenge" -> respond("""{"nonce":"${"c".repeat(64)}","domain":"aura-config-apply-v1","device_id":"dev_owner_1","action_kind":"config_apply","base_revision":1,"payload_sha256":"${"d".repeat(64)}","expires_at":"2026-12-25T12:01:00Z"}""", HttpStatusCode.OK, jsonHeaders)
                "/v1/app/setup/finish" -> respond("""{"revision":2,"model":"gpt-5-mini","restarting":false}""", HttpStatusCode.OK, jsonHeaders)
                "/v1/app/sessions" -> {
                    sessionsFetched = true
                    respond("""{"sessions":[]}""", HttpStatusCode.OK, jsonHeaders)
                }
                else -> respond("{}", HttpStatusCode.OK, jsonHeaders)
            }
        }

        ctrl.openSetupWizard(setupUri)
        runCurrent()
        ctrl.claimSetupOwnerDevice()
        runCurrent()
        assertEquals(SetupWizardStep.CHOOSE_AI, ctrl.state.value.setupWizard.step)
        assertEquals("", ctrl.state.value.activeSessionId)

        ctrl.selectSetupProvider(SetupProviderOption.OPENAI)
        ctrl.updateSetupApiKey("sk-test")
        ctrl.clearSetupProvider()
        runCurrent()
        assertNull(ctrl.state.value.setupWizard.selectedProvider)
        assertEquals("", ctrl.state.value.setupWizard.selectedModelId)
        assertEquals(SetupWizardStep.CHOOSE_AI, ctrl.state.value.setupWizard.step)

        ctrl.selectSetupProvider(SetupProviderOption.OPENAI)
        ctrl.updateSetupApiKey("sk-test")
        ctrl.runSetupAiCheck()
        runCurrent()
        ctrl.continueSetupToBasics()
        ctrl.finishSetupWizard()
        runCurrent()
        assertEquals(SetupWizardStep.READY, ctrl.state.value.setupWizard.step)
        assertTrue(ctrl.state.value.activeSessionId.isNotBlank())
        assertTrue(sessionsFetched)

        ctrl.openPluginsFromSetupReady()
        assertEquals(AppRoute.PLUGINS_HUB, ctrl.state.value.route)
        ctrl.openFoldersFromSetupReady()
        assertEquals(AppRoute.PROJECTS, ctrl.state.value.route)
    }

    @Test
    fun malformedLinkStaleLocalProblemCustomNoCreditTimeZonesAndFreshRecheckFinishAreHandled() = runTest(UnconfinedTestDispatcher()) {
        val unpCtrl = buildController(null) { respond("{}", HttpStatusCode.OK, jsonHeaders) }
        unpCtrl.openSetupWizard("")
        unpCtrl.updateSetupWizardUri("not-a-valid-link")
        unpCtrl.claimSetupOwnerDevice()
        runCurrent()
        assertEquals(SetupStartMode.LINK_MISSING_OR_EXPIRED, unpCtrl.state.value.setupWizard.startMode)
        assertTrue(unpCtrl.state.value.setupWizard.showPasteLinkField)
        assertNotNull(unpCtrl.state.value.setupWizard.error)

        val staleNotRunning = SetupWizardUiState(
            selectedProvider = SetupProviderOption.OLLAMA,
            userPickedProvider = true,
            checkResult = AiCheckResponse(ok = false, problem = "local_not_running"),
        )
        val cleared = applyLocalAiResponse(
            staleNotRunning,
            AiLocalResponse(
                state = "running",
                recommended = "qwen3:8b",
                models = listOf(AiLocalModel(id = "qwen3:8b", sizeBytes = 100L, tools = true, vision = false, contextMax = 32768)),
            ),
        )
        assertNull(cleared.checkResult)
        assertEquals("qwen3:8b", cleared.selectedModelId)

        val customNoCredit = resolveSetupProblemPresentation(
            AiCheckResponse(ok = false, problem = "no_credit"),
            SetupProviderOption.CUSTOM,
            "my-model",
        )
        assertNotNull(customNoCredit)
        assertEquals("Check again", customNoCredit!!.primaryActionLabel)
        assertEquals(SetupProblemActionKind.CHECK_AGAIN, customNoCredit.primaryAction)
        assertEquals(SetupProblemActionKind.USE_ANOTHER_AI, customNoCredit.secondaryAction)

        val tzOptions = buildSetupTimeZoneOptions(
            selectedTimeZone = "Pacific/Honolulu",
            defaultTimeZone = "Africa/Nairobi",
            availableTimeZones = listOf("Africa/Nairobi", "Asia/Jakarta", "Pacific/Honolulu", "America/Anchorage"),
        )
        assertEquals("Africa/Nairobi", tzOptions[0])
        assertEquals("Pacific/Honolulu", tzOptions[1])
        assertTrue("America/Anchorage" in tzOptions)

        var checkCount = 0
        var finishCount = 0
        var secondFinishBody = ""
        val recheckCtrl = buildController(ownerPaired()) { req ->
            val body = (req.body as? TextContent)?.text.orEmpty()
            when (req.url.encodedPath) {
                "/v1/app/setup/progress" -> respond("""{"needs_ai":true,"owner_name":"","time_zone":"","approval_mode":"auto_safe","config_file":"","locked":[]}""", HttpStatusCode.OK, jsonHeaders)
                "/v1/app/ai/local" -> respond("""{"state":"absent","recommended":"","models":[]}""", HttpStatusCode.OK, jsonHeaders)
                "/v1/app/config" -> respond("""{"active_revision":1,"global_revision":1,"node_local_revision":0,"config_mode":"ui","safe_mode":false,"pending_restart":false,"pending_restart_fields":[],"etag":"\"rev1\"","config":{},"provenance":{}}""", HttpStatusCode.OK, jsonHeaders)
                "/v1/app/config/challenge" -> respond("""{"nonce":"${"c".repeat(64)}","domain":"aura-config-apply-v1","device_id":"dev_owner_1","action_kind":"config_apply","base_revision":1,"payload_sha256":"${"d".repeat(64)}","expires_at":"2026-12-25T12:01:00Z"}""", HttpStatusCode.OK, jsonHeaders)
                "/v1/app/ai/check" -> {
                    checkCount++
                    if (checkCount == 1) {
                        respond("""{"ok":true,"problem":"","provider_message":"","model":"gpt-5-mini","models":[],"reply":"Hello!","first_reply_ms":400,"tools_ok":true,"price_known":true,"context_tokens":200000,"local":false}""", HttpStatusCode.OK, jsonHeaders)
                    } else {
                        respond("""{"ok":true,"problem":"","provider_message":"","model":"gpt-5-mini-unpriced","models":[],"reply":"Hello again!","first_reply_ms":400,"tools_ok":true,"price_known":false,"context_tokens":200000,"local":false}""", HttpStatusCode.OK, jsonHeaders)
                    }
                }
                "/v1/app/setup/finish" -> {
                    finishCount++
                    if (finishCount == 1) {
                        respond("""{"error":{"code":"setup_check_required","message":"stale check"}}""", HttpStatusCode.Conflict, jsonHeaders)
                    } else {
                        secondFinishBody = body
                        respond("""{"revision":2,"model":"gpt-5-mini-unpriced","restarting":false}""", HttpStatusCode.OK, jsonHeaders)
                    }
                }
                else -> respond("{}", HttpStatusCode.OK, jsonHeaders)
            }
        }
        recheckCtrl.start()
        runCurrent()
        recheckCtrl.selectSetupProvider(SetupProviderOption.OPENAI)
        recheckCtrl.updateSetupApiKey("sk-test")
        recheckCtrl.runSetupAiCheck()
        runCurrent()
        recheckCtrl.continueSetupToBasics()
        recheckCtrl.finishSetupWizard()
        runCurrent()
        val parsedSecondFinish = Json.parseToJsonElement(secondFinishBody).jsonObject
        assertEquals("gpt-5-mini-unpriced", parsedSecondFinish["model"]!!.jsonPrimitive.content)
        assertNull(parsedSecondFinish["daily_limit_micros"])
    }

    private fun locateRepoRoot(): File {
        var cur = File(System.getProperty("user.dir") ?: ".").canonicalFile
        repeat(8) {
            if (File(cur, "testdata/golden/app-contracts.json").isFile) {
                return cur
            }
            cur = cur.parentFile ?: return@repeat
        }
        error("Unable to locate repo root from ${System.getProperty("user.dir")}")
    }
}
