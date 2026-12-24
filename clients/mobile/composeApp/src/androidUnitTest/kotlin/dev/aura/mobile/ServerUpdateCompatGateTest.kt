package dev.aura.mobile

import dev.aura.mobile.crypto.AuraCrypto
import dev.aura.mobile.domain.ApprovalCoordinator
import dev.aura.mobile.domain.ConfigControlCoordinator
import dev.aura.mobile.domain.OperationCoordinator
import dev.aura.mobile.domain.OutboxCoordinator
import dev.aura.mobile.domain.PairingCoordinator
import dev.aura.mobile.domain.ReviewerCoordinator
import dev.aura.mobile.domain.RevocationCoordinator
import dev.aura.mobile.network.AuraApiClient
import dev.aura.mobile.network.AuraRealtimeClient
import dev.aura.mobile.network.RealtimeConnectionState
import dev.aura.mobile.network.RealtimeEvent
import dev.aura.mobile.protocol.ApprovalCardView
import dev.aura.mobile.protocol.AuraWireJson
import dev.aura.mobile.protocol.ClarificationView
import dev.aura.mobile.protocol.ClientUpgradeRequiredException
import dev.aura.mobile.protocol.HubFrame
import dev.aura.mobile.protocol.IdentityProof
import dev.aura.mobile.protocol.SessionSummary
import dev.aura.mobile.protocol.SystemCapabilitiesResponse
import dev.aura.mobile.protocol.SystemUpdateStatusResponse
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
import dev.aura.mobile.ui.state.AuraAppController
import dev.aura.mobile.ui.state.ClientUpgradeRequiredState
import dev.aura.mobile.ui.state.ServerCompatTier
import dev.aura.mobile.ui.state.ServerUpgradeGuidanceKind
import dev.aura.mobile.ui.state.manualServerUpdateCommand
import dev.aura.mobile.ui.state.resolveServerCompatTier
import dev.aura.mobile.ui.state.resolveServerUpgradeGuidanceKind
import io.ktor.client.HttpClient
import io.ktor.client.engine.mock.MockEngine
import io.ktor.client.engine.mock.MockEngineConfig
import io.ktor.client.engine.mock.respond
import io.ktor.client.plugins.websocket.WebSockets
import io.ktor.http.ContentType
import io.ktor.http.HttpHeaders
import io.ktor.http.HttpStatusCode
import io.ktor.http.headersOf
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.launch
import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.advanceTimeBy
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.jsonArray
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import kotlinx.serialization.json.put
import java.io.File
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicInteger
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFailsWith
import kotlin.test.assertFalse
import kotlin.test.assertTrue

class ServerUpdateCompatGateTest {

    private companion object {
        const val SAMPLE_SHA256 = "a1b2c3d4e5f60718293a4b5c6d7e8f90123456789abcdef0123456789abcdef0"
        const val SAMPLE_NONCE = "0123456789abcdef0123456789abcdef"
    }

    private fun locateRepoRoot(): File {
        var cur = File(System.getProperty("user.dir") ?: ".").canonicalFile
        repeat(8) {
            if (File(cur, "testdata/golden/app-contracts.json").isFile) {
                return cur
            }
            cur = cur.parentFile ?: return@repeat
        }
        error("Unable to locate testdata/golden/app-contracts.json from ${System.getProperty("user.dir")}")
    }

    @Test
    fun unknownFutureJsonFieldsDeserializeCleanlyAcrossIdentityCapabilitiesAndUpdateStatus() {
        val identityJson = """
            {
              "protocol_version": 1,
              "fingerprint": "sha256:${"a".repeat(64)}",
              "public_key_ed25519": "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=",
              "public_base_url": "https://aura.example.com",
              "nonce": "$SAMPLE_NONCE",
              "signature": "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA==",
              "server_version": "v0.9.0",
              "api_level": 2,
              "min_client_version": {"android": "0.1.0", "ios": "0.1.0"},
              "future_field_alpha": {"nested": [1, 2, 3]},
              "experimental_flag": true
            }
        """.trimIndent()
        val identity = AuraWireJson.decodeFromString<IdentityProof>(identityJson)
        assertEquals(1, identity.protocolVersion)
        assertEquals("v0.9.0", identity.serverVersion)
        assertEquals(2, identity.apiLevel)
        assertEquals("0.1.0", identity.minClientVersion?.get("android"))

        val capsJson = """
            {
              "server_version": "v0.9.0",
              "server_commit": "deadbeef",
              "server_built": "2026-12-24T00:00:00Z",
              "server_profile": "native-linux",
              "api_level": 1,
              "min_client_version": {"android": "0.1.0"},
              "update_mode": "systemd_binary",
              "update_supported": true,
              "update_guidance": "",
              "features": ["selfupdate.v1", "future.v9"],
              "client_compat": {
                "status": "ok",
                "platform": "android",
                "current_version": "0.2.0",
                "min_version": "0.1.0",
                "download_url": "",
                "future_compat_hint": "ignored"
              },
              "future_top_level_blob": [1, 2, 3]
            }
        """.trimIndent()
        val caps = AuraWireJson.decodeFromString<SystemCapabilitiesResponse>(capsJson)
        assertTrue(caps.hasFeature("selfupdate.v1"))
        assertFalse(caps.hasFeature("missing.feature.v2"))
        assertEquals("systemd_binary", caps.updateMode)
        assertTrue(caps.updateSupported)

        val statusJson = """
            {
              "job_id": "job-42",
              "action": "apply",
              "state": "verifying_ready",
              "previous_version": "v0.4.0",
              "target_version": "v0.5.0",
              "progress_pct": 85,
              "rollback_available": true,
              "rollback_target_version": "v0.4.0",
              "rollback_target_sha256": "$SAMPLE_SHA256",
              "future_watchdog_pid": 12345
            }
        """.trimIndent()
        val status = AuraWireJson.decodeFromString<SystemUpdateStatusResponse>(statusJson)
        assertEquals("job-42", status.jobId)
        assertEquals("verifying_ready", status.state)
        assertEquals(85, status.progressPct)
        assertTrue(status.rollbackAvailable)
    }

    @Test
    fun apiClientInjectsPlatformVersionHeadersAndParses426WithoutRevokingDevice() = runTest {
        var capturedPlatform: String? = null
        var capturedVersion: String? = null
        val revokedCalled = AtomicBoolean(false)
        var upgradeCallbackCaptured: ClientUpgradeRequiredException? = null

        val engine = MockEngine { request ->
            capturedPlatform = request.headers[AuraApiClient.HEADER_CLIENT_PLATFORM]
            capturedVersion = request.headers[AuraApiClient.HEADER_CLIENT_VERSION]
            respond(
                content = """
                    {
                      "error": {
                        "code": "client_upgrade_required",
                        "message": "Aura android app v0.1.0 is below the server minimum v0.3.0. Please update the app."
                      },
                      "min_version": "0.3.0",
                      "current_version": "0.1.0",
                      "platform": "android",
                      "download_url": "https://play.google.com/store/apps/details?id=dev.aura.mobile"
                    }
                """.trimIndent(),
                status = HttpStatusCode.UpgradeRequired,
                headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
            )
        }

        val api = AuraApiClient(
            engine = engine,
            onDeviceRevoked = { revokedCalled.set(true) },
            clientPlatform = "android",
            clientVersion = "0.1.0",
            onClientUpgradeRequired = { ex -> upgradeCallbackCaptured = ex },
        )

        val ex = assertFailsWith<ClientUpgradeRequiredException> {
            api.listSessions("https://aura.example.com", "cred_token")
        }

        assertEquals("android", capturedPlatform)
        assertEquals("0.1.0", capturedVersion)
        assertEquals(426, ex.statusCode)
        assertEquals("client_upgrade_required", ex.errorCode)
        assertEquals("0.3.0", ex.minVersion)
        assertEquals("0.1.0", ex.currentVersion)
        assertEquals("android", ex.platform)
        assertEquals("https://play.google.com/store/apps/details?id=dev.aura.mobile", ex.downloadUrl)
        assertEquals(ex.minVersion, upgradeCallbackCaptured?.minVersion)
        assertFalse(revokedCalled.get(), "HTTP 426 must NEVER invoke onDeviceRevoked")
        api.close()
    }

    @OptIn(ExperimentalCoroutinesApi::class)
    @Test
    fun realtimeClientHaltsImmediatelyOn426WithoutCallingOnDeviceRevoked() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val revokedCalled = AtomicBoolean(false)
        val upgradeCalled = AtomicInteger(0)
        val connectAttempts = AtomicInteger(0)
        var wsPlatformHeader: String? = null
        var wsVersionHeader: String? = null

        val engine = MockEngine(
            MockEngineConfig().apply {
                this.dispatcher = dispatcher
                addHandler { req ->
                    if (req.url.encodedPath == "/v1/app/realtime") {
                        connectAttempts.incrementAndGet()
                        wsPlatformHeader = req.headers[AuraApiClient.HEADER_CLIENT_PLATFORM]
                        wsVersionHeader = req.headers[AuraApiClient.HEADER_CLIENT_VERSION]
                        throw IllegalStateException(
                            "websocket handshake failed",
                            IllegalStateException("Expected status code 101 but received HTTP 426 Upgrade Required"),
                        )
                    }
                    respond("{}", HttpStatusCode.OK)
                }
            },
        )
        val httpClient = HttpClient(engine) {
            install(WebSockets)
        }
        val realtime = AuraRealtimeClient(
            httpClient = httpClient,
            onDeviceRevoked = { revokedCalled.set(true) },
            ioDispatcher = dispatcher,
            clientPlatform = "android",
            clientVersion = "0.1.0",
            onUpgradeRequired = { upgradeCalled.incrementAndGet() },
        )

        assertTrue(
            realtime.isUpgradeRequiredHandshakeError(
                IllegalStateException("Expected status code 101 but received HTTP 426 Upgrade Required"),
            ),
        )
        assertFalse(
            realtime.isUnauthorizedHandshakeError(
                IllegalStateException("Expected status code 101 but received HTTP 426 Upgrade Required"),
            ),
        )

        val events = mutableListOf<RealtimeEvent>()
        val collector = backgroundScope.launch(dispatcher) {
            realtime.controlEvents.collect { events += it }
        }
        runCurrent()

        realtime.connect(
            scope = backgroundScope,
            baseUrl = "https://aura.example.com",
            credential = "cred_token",
        )
        runCurrent()
        advanceTimeBy(60_000L)
        runCurrent()

        assertEquals("android", wsPlatformHeader)
        assertEquals("0.1.0", wsVersionHeader)
        assertTrue(
            events.any { it is RealtimeEvent.UpgradeRequired },
            "Expected RealtimeEvent.UpgradeRequired, got $events",
        )
        assertEquals(RealtimeConnectionState.UPGRADE_REQUIRED, realtime.state.value)
        assertEquals(1, upgradeCalled.get())
        assertFalse(revokedCalled.get(), "Realtime 426 must NEVER invoke onDeviceRevoked")

        realtime.reconnectIfNeeded()
        realtime.resumeFromBackground()
        advanceTimeBy(60_000L)
        runCurrent()
        assertEquals(1, connectAttempts.get(), "Realtime 426 must halt reconnect loop immediately")

        collector.cancel()
        realtime.disconnect()
        httpClient.close()
    }

    @Test
    fun threeTierCompatibilityResolutionMatchesContractAcrossOwnerNonOwnerAndHostingModes() {
        val compatCaps = SystemCapabilitiesResponse(
            serverVersion = "v0.4.0",
            apiLevel = 1,
            updateMode = "systemd_binary",
            updateSupported = true,
            features = listOf("astral.v1", "selfupdate.v1"),
        )
        assertEquals(
            ServerCompatTier.COMPATIBLE,
            resolveServerCompatTier(clientUpgradeRequired = null, capabilities = compatCaps, minServerApiLevel = 1),
        )
        assertTrue(compatCaps.hasFeature("selfupdate.v1"))
        assertFalse(compatCaps.hasFeature("future.canvas.v2"))

        assertEquals(
            ServerCompatTier.SERVER_UPGRADE_REQUIRED,
            resolveServerCompatTier(clientUpgradeRequired = null, capabilities = compatCaps, minServerApiLevel = 2),
        )

        assertEquals(
            ServerCompatTier.CLIENT_UPGRADE_REQUIRED,
            resolveServerCompatTier(
                clientUpgradeRequired = ClientUpgradeRequiredState(
                    minVersion = "0.5.0",
                    currentVersion = "0.1.0",
                    platform = "android",
                    downloadUrl = "https://play.google.com/store/apps/details?id=dev.aura.mobile",
                    message = "Update required",
                ),
                capabilities = compatCaps,
                minServerApiLevel = 1,
            ),
        )

        assertEquals(
            ServerUpgradeGuidanceKind.ONE_TAP_OWNER_UPDATE,
            resolveServerUpgradeGuidanceKind(compatCaps, hasConfigAdmin = true),
        )
        assertEquals(
            ServerUpgradeGuidanceKind.ASK_SERVER_OWNER,
            resolveServerUpgradeGuidanceKind(compatCaps, hasConfigAdmin = false),
        )
        assertEquals(
            ServerUpgradeGuidanceKind.DESKTOP_UPDATER,
            resolveServerUpgradeGuidanceKind(
                compatCaps.copy(updateMode = "desktop_sidecar", updateSupported = false),
                hasConfigAdmin = true,
            ),
        )
        assertEquals(
            ServerUpgradeGuidanceKind.CONTAINER_COMMAND,
            resolveServerUpgradeGuidanceKind(
                compatCaps.copy(updateMode = "container", updateSupported = false),
                hasConfigAdmin = true,
            ),
        )
        assertEquals("docker compose pull && docker compose up -d", manualServerUpdateCommand("container"))
        assertEquals(
            ServerUpgradeGuidanceKind.CLI_COMMAND,
            resolveServerUpgradeGuidanceKind(
                compatCaps.copy(updateMode = "unsupported", updateSupported = false),
                hasConfigAdmin = true,
            ),
        )
        assertEquals("aura update", manualServerUpdateCommand("unsupported"))
    }

    @Test
    fun systemUpdateCanonicalMessageMatchesGoByteForByteAndRejectsInvalidInputs() {
        val msg = AuraCrypto.buildSystemUpdateMessage(
            deviceId = "dev_owner_1",
            nonce = SAMPLE_NONCE,
            action = "apply",
            targetVersion = "v0.5.0",
            targetSha256 = SAMPLE_SHA256.uppercase(),
        )
        val expected = "aura-system-update-v1\u0000dev_owner_1\u0000$SAMPLE_NONCE\u0000apply\u0000v0.5.0\u0000$SAMPLE_SHA256"
            .encodeToByteArray()
        assertTrue(expected.contentEquals(msg), "System update canonical message diverged from Go wire format")

        assertFailsWith<IllegalArgumentException> {
            AuraCrypto.buildSystemUpdateMessage("dev_owner_1", SAMPLE_NONCE, "restart", "v0.5.0", SAMPLE_SHA256)
        }
        assertFailsWith<IllegalArgumentException> {
            AuraCrypto.buildSystemUpdateMessage("dev_owner_1", "short", "apply", "v0.5.0", SAMPLE_SHA256)
        }
        assertFailsWith<IllegalArgumentException> {
            AuraCrypto.buildSystemUpdateMessage("dev_owner_1", SAMPLE_NONCE, "rollback", "v0.4.0", "z".repeat(64))
        }
        assertFailsWith<IllegalArgumentException> {
            AuraCrypto.buildSystemUpdateMessage("dev_owner_1", SAMPLE_NONCE, "apply", "v0.5.0\u0000bad", SAMPLE_SHA256)
        }
    }

    @Test
    fun coordinatorSignsSystemUpdateApplyAndRollbackWithIdempotencyKey() = runTest {
        val seenPaths = mutableListOf<String>()
        val seenIdempotencyKeys = mutableListOf<String?>()
        val signedMessages = mutableListOf<ByteArray>()

        val engine = MockEngine { request ->
            val path = request.url.encodedPath
            seenPaths += path
            seenIdempotencyKeys += request.headers["Idempotency-Key"]
            when (path) {
                "/v1/app/system/update/challenge" -> respond(
                    content = """
                        {
                          "nonce": "$SAMPLE_NONCE",
                          "domain": "aura-system-update-v1",
                          "device_id": "dev_mobile_1",
                          "action": "apply",
                          "target_version": "v0.5.0",
                          "target_sha256": "$SAMPLE_SHA256",
                          "expires_at": "2026-12-24T12:00:00Z"
                        }
                    """.trimIndent(),
                    status = HttpStatusCode.OK,
                    headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                )
                "/v1/app/system/update/apply" -> respond(
                    content = """
                        {
                          "job_id": "job_apply_42",
                          "action": "apply",
                          "state": "downloading",
                          "target_version": "v0.5.0",
                          "started_at": "2026-12-24T12:00:00Z"
                        }
                    """.trimIndent(),
                    status = HttpStatusCode.Accepted,
                    headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                )
                "/v1/app/system/update/rollback" -> respond(
                    content = """
                        {
                          "job_id": "job_rb_42",
                          "action": "rollback",
                          "state": "backing_up",
                          "target_version": "v0.4.0",
                          "started_at": "2026-12-24T12:01:00Z"
                        }
                    """.trimIndent(),
                    status = HttpStatusCode.Accepted,
                    headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                )
                else -> respond("{}", HttpStatusCode.NotFound)
            }
        }

        val api = AuraApiClient(engine = engine, clientPlatform = "android", clientVersion = "0.2.0")
        val fakeKeyStore = object : HardwareKeyStore {
            override suspend fun ensureUnlockKeyPair(): DevicePublicKey =
                DevicePublicKey("ed25519", "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=")

            override suspend fun signApprovalUnlock(
                canonicalMessage: ByteArray,
                promptTitle: String,
                promptSubtitle: String,
            ): UnlockSignature {
                signedMessages += canonicalMessage
                return UnlockSignature("ed25519", "c2lnbmF0dXJl")
            }

            override suspend fun deleteUnlockKey() {}
        }
        val pairedState = PairedDeviceState(
            baseUrl = "https://aura.example.com",
            serverFingerprint = "sha256:${"a".repeat(64)}",
            deviceId = "dev_mobile_1",
            credential = "cred_token",
            deviceName = "Pixel",
            publicKeyAlg = "ed25519",
            capabilities = listOf("chat", "config_admin"),
        )
        val fakeCredStore = object : SecureCredentialStore {
            override suspend fun load(): PairedDeviceState = pairedState
            override suspend fun save(state: PairedDeviceState) {}
            override suspend fun updateCursor(hubEpoch: String, lastWsSeq: Long) {}
            override suspend fun updatePreferences(
                appLockEnabled: Boolean?,
                palette: AuraPalette?,
                themeMode: AuraThemeMode?,
                quietHoursEnabled: Boolean?,
            ) {}
            override suspend fun wipeAll() {}
        }

        val coordinator = ConfigControlCoordinator(api, fakeKeyStore, fakeCredStore)
        val applied = coordinator.applyServerUpdate(
            targetVersion = "v0.5.0",
            sha256 = SAMPLE_SHA256,
            targetTag = "v0.5.0",
            channel = "stable",
        )
        assertEquals("job_apply_42", applied.jobId)
        assertEquals("downloading", applied.state)
        assertTrue(seenIdempotencyKeys.lastOrNull()?.startsWith("mob_upd_") == true)
        assertTrue(
            signedMessages.first().decodeToString().startsWith("aura-system-update-v1\u0000dev_mobile_1\u0000$SAMPLE_NONCE\u0000apply\u0000v0.5.0\u0000$SAMPLE_SHA256"),
        )

        val rolledBack = coordinator.rollbackServerUpdate(
            targetVersion = "v0.4.0",
            sha256 = SAMPLE_SHA256,
        )
        assertEquals("job_rb_42", rolledBack.jobId)
        assertEquals("backing_up", rolledBack.state)
        assertTrue(seenIdempotencyKeys.lastOrNull()?.startsWith("mob_rb_") == true)
        assertEquals(
            listOf(
                "/v1/app/system/update/challenge",
                "/v1/app/system/update/apply",
                "/v1/app/system/update/challenge",
                "/v1/app/system/update/rollback",
            ),
            seenPaths,
        )
        api.close()
    }

    @Test
    fun goldenContractManifestRegistersAllSixSystemUpdateRoutesTwoWsTypesAndSevenErrorCodes() {
        val repoRoot = locateRepoRoot()
        val raw = File(repoRoot, "testdata/golden/app-contracts.json").readText()
        val root = Json.parseToJsonElement(raw).jsonObject

        val restRoutes = (root["rest_endpoints"]?.jsonArray ?: JsonArray(emptyList())).map { el ->
            val obj = el.jsonObject
            (obj["method"]?.jsonPrimitive?.content ?: "") to (obj["path"]?.jsonPrimitive?.content ?: "")
        }.toSet()

        val expectedRoutes = setOf(
            "GET" to "/v1/app/system/capabilities",
            "GET" to "/v1/app/system/update/check",
            "POST" to "/v1/app/system/update/challenge",
            "POST" to "/v1/app/system/update/apply",
            "GET" to "/v1/app/system/update/status",
            "POST" to "/v1/app/system/update/rollback",
        )
        for (route in expectedRoutes) {
            assertTrue(route in restRoutes, "Missing frozen v1 route in app-contracts.json: $route")
        }

        val serverWsTypes = (root["ws_frames"]?.jsonObject?.get("server_types") as? JsonArray)
            ?.map { it.jsonPrimitive.content }
            ?.toSet()
            ?: emptySet()
        assertTrue("system.update.progress" in serverWsTypes, "Missing WS server type system.update.progress")
        assertTrue("system.update.completed" in serverWsTypes, "Missing WS server type system.update.completed")

        val errorCodes = (root["error_codes"]?.jsonArray ?: JsonArray(emptyList()))
            .map { it.jsonPrimitive.content }
            .toSet()
        val expectedErrors = setOf(
            "client_upgrade_required",
            "selfupdate_signature_invalid",
            "selfupdate_mode_unsupported",
            "selfupdate_in_progress",
            "selfupdate_target_changed",
            "selfupdate_backup_failed",
            "selfupdate_rollback_unavailable",
        )
        for (code in expectedErrors) {
            assertTrue(code in errorCodes, "Missing error code in app-contracts.json: $code")
        }
    }

    @OptIn(ExperimentalCoroutinesApi::class)
    @Test
    fun ws426PreservesHttpUpgradeMetadataAndHydratesBlankFieldsFromCapabilities() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val jsonHeaders = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString())
        val engine = MockEngine(
            MockEngineConfig().apply {
                this.dispatcher = dispatcher
                addHandler { req ->
                    when (req.url.encodedPath) {
                        "/v1/app/system/capabilities" -> respond(
                            content = """
                                {
                                  "server_version": "v0.8.0",
                                  "server_commit": "abc1234",
                                  "server_built": "2026-12-24T00:00:00Z",
                                  "server_profile": "native-linux",
                                  "api_level": 1,
                                  "min_client_version": {"android": "0.5.0"},
                                  "update_mode": "systemd_binary",
                                  "update_supported": true,
                                  "update_guidance": "",
                                  "features": ["selfupdate.v1"],
                                  "client_compat": {
                                    "status": "client_upgrade_required",
                                    "platform": "android",
                                    "current_version": "0.1.0",
                                    "min_version": "0.5.0",
                                    "download_url": "https://play.google.com/store/apps/details?id=dev.aura.mobile"
                                  }
                                }
                            """.trimIndent(),
                            status = HttpStatusCode.OK,
                            headers = jsonHeaders,
                        )
                        else -> respond("""{}""", HttpStatusCode.OK, jsonHeaders)
                    }
                }
            },
        )

        val (controller, _) = buildTestController(backgroundScope, dispatcher, engine)
        controller.start()
        runCurrent()

        controller.handleClientUpgradeRequired(
            ClientUpgradeRequiredException(
                minVersion = "0.5.0",
                currentVersion = "0.1.0",
                platform = "android",
                downloadUrl = "https://play.google.com/store/apps/details?id=dev.aura.mobile",
                message = "Please update Aura Mobile.",
            ),
        )
        controller.handleRealtimeEvent(
            RealtimeEvent.UpgradeRequired(
                minVersion = "",
                currentVersion = "0.1.0",
                platform = "android",
                downloadUrl = "",
                message = "Please update Aura Mobile to connect to this server.",
            ),
        )
        runCurrent()

        val preserved = controller.state.value.clientUpgradeRequired
        assertEquals("0.5.0", preserved?.minVersion)
        assertEquals("https://play.google.com/store/apps/details?id=dev.aura.mobile", preserved?.downloadUrl)

        controller.retryAfterCompatibilityBlock()
        runCurrent()
        controller.handleRealtimeEvent(
            RealtimeEvent.UpgradeRequired(
                minVersion = "",
                currentVersion = "0.1.0",
                platform = "android",
                downloadUrl = "",
                message = "Upgrade required",
            ),
        )
        runCurrent()

        val hydrated = controller.state.value.clientUpgradeRequired
        assertEquals("0.5.0", hydrated?.minVersion)
        assertEquals("https://play.google.com/store/apps/details?id=dev.aura.mobile", hydrated?.downloadUrl)
    }

    @OptIn(ExperimentalCoroutinesApi::class)
    @Test
    fun postReconnectStatusFetchCompletesActiveUpdateJobAndDesktopSidecarSkipsCheck() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val jsonHeaders = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString())
        var updateMode = "systemd_binary"
        var updateSupported = true
        var statusPhase = "restarting"
        var checkCalls = 0
        var statusCalls = 0

        val engine = MockEngine(
            MockEngineConfig().apply {
                this.dispatcher = dispatcher
                addHandler { req ->
                    when (req.url.encodedPath) {
                        "/v1/app/system/capabilities" -> respond(
                            content = """
                                {
                                  "server_version": "v0.5.0",
                                  "server_commit": "bbb2222",
                                  "server_built": "2026-12-24T00:00:00Z",
                                  "server_profile": "native-linux",
                                  "api_level": 1,
                                  "min_client_version": {"android": "0.1.0"},
                                  "update_mode": "$updateMode",
                                  "update_supported": $updateSupported,
                                  "update_guidance": "",
                                  "features": ["selfupdate.v1"],
                                  "client_compat": {"status": "ok", "download_url": ""}
                                }
                            """.trimIndent(),
                            status = HttpStatusCode.OK,
                            headers = jsonHeaders,
                        )
                        "/v1/app/system/update/status" -> {
                            statusCalls++
                            respond(
                                content = """
                                    {
                                      "job_id": "job_reconnect_1",
                                      "action": "apply",
                                      "state": "$statusPhase",
                                      "previous_version": "v0.4.0",
                                      "target_version": "v0.5.0",
                                      "expected_version": "v0.5.0",
                                      "progress_pct": 100,
                                      "rollback_available": true
                                    }
                                """.trimIndent(),
                                status = HttpStatusCode.OK,
                                headers = jsonHeaders,
                            )
                        }
                        "/v1/app/system/update/check" -> {
                            checkCalls++
                            respond(
                                content = """
                                    {
                                      "update_mode": "$updateMode",
                                      "update_supported": $updateSupported,
                                      "update_guidance": "",
                                      "current_version": "v0.5.0",
                                      "current_commit": "bbb2222",
                                      "latest_version": "v0.5.0",
                                      "latest_commit": "bbb2222",
                                      "target_tag": "v0.5.0",
                                      "asset_name": "",
                                      "sha256": "$SAMPLE_SHA256",
                                      "release_notes": "",
                                      "update_available": false,
                                      "signature_verified": true,
                                      "rollback_available": true
                                    }
                                """.trimIndent(),
                                status = HttpStatusCode.OK,
                                headers = jsonHeaders,
                            )
                        }
                        else -> respond("""{}""", HttpStatusCode.OK, jsonHeaders)
                    }
                }
            },
        )

        val (controller, realtime) = buildTestController(backgroundScope, dispatcher, engine)
        controller.start()
        runCurrent()

        controller.handleHubFrame(
            HubFrame(
                stream = "system",
                type = "system.update.progress",
                payload = buildJsonObject {
                    put("job_id", "job_reconnect_1")
                    put("action", "apply")
                    put("state", "restarting")
                    put("previous_version", "v0.4.0")
                    put("target_version", "v0.5.0")
                    put("progress_pct", 80)
                    put("message", "Restarting")
                },
            ),
        )
        runCurrent()
        assertTrue(controller.state.value.serverUpdate.isJobActive)

        realtime.setStateForTest(RealtimeConnectionState.DISCONNECTED)
        runCurrent()
        statusPhase = "succeeded"
        statusCalls = 0
        realtime.setStateForTest(RealtimeConnectionState.CONNECTED)
        runCurrent()

        assertTrue(statusCalls >= 1, "Expected post-reconnect status fetch")
        assertEquals("succeeded", controller.state.value.serverUpdate.jobStatus?.state)
        assertFalse(controller.state.value.serverUpdate.isJobActive)
        assertTrue(
            controller.state.value.toastMessage?.contains("v0.5.0") == true,
            "Expected completion toast after post-reconnect status transition, got ${controller.state.value.toastMessage}",
        )

        updateMode = "desktop_sidecar"
        updateSupported = false
        checkCalls = 0
        controller.refreshServerUpdateState(refresh = false)
        runCurrent()
        assertEquals(0, checkCalls, "desktop_sidecar must skip GET /v1/app/system/update/check")
        assertEquals("desktop_sidecar", controller.state.value.serverUpdate.hostingMode)
        assertFalse(controller.state.value.serverUpdate.loading)
    }

    private fun buildTestController(
        scope: CoroutineScope,
        dispatcher: kotlinx.coroutines.CoroutineDispatcher,
        engine: MockEngine,
    ): Pair<AuraAppController, AuraRealtimeClient> {
        val api = AuraApiClient(engine = engine, clientPlatform = "android", clientVersion = "0.1.0")
        val realtime = AuraRealtimeClient(
            httpClient = api.httpClient,
            ioDispatcher = dispatcher,
            clientPlatform = "android",
            clientVersion = "0.1.0",
        )
        val paired = PairedDeviceState(
            baseUrl = "https://aura.example.com",
            serverFingerprint = "sha256:${"a".repeat(64)}",
            deviceId = "dev_mobile_1",
            credential = "cred_token",
            deviceName = "Pixel",
            publicKeyAlg = "ed25519",
            capabilities = listOf("chat", "config_admin"),
        )
        val credStore = object : SecureCredentialStore {
            private var stored: PairedDeviceState? = paired
            override suspend fun load(): PairedDeviceState? = stored
            override suspend fun save(state: PairedDeviceState) { stored = state }
            override suspend fun updateCursor(hubEpoch: String, lastWsSeq: Long) {
                stored = stored?.copy(hubEpoch = hubEpoch, lastWsSeq = lastWsSeq)
            }
            override suspend fun updatePreferences(
                appLockEnabled: Boolean?,
                palette: AuraPalette?,
                themeMode: AuraThemeMode?,
                quietHoursEnabled: Boolean?,
            ) {}
            override suspend fun wipeAll() { stored = null }
        }
        val keyStore = object : HardwareKeyStore {
            override suspend fun ensureUnlockKeyPair(): DevicePublicKey =
                DevicePublicKey("ed25519", "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=")
            override suspend fun signApprovalUnlock(
                canonicalMessage: ByteArray,
                promptTitle: String,
                promptSubtitle: String,
            ): UnlockSignature = UnlockSignature("ed25519", "c2lnbmF0dXJl")
            override suspend fun deleteUnlockKey() {}
        }
        val localStore = object : AuraLocalStore {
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
            override suspend fun enqueueOutbox(message: OutboxMessage) {}
            override suspend fun listPendingOutbox(): List<OutboxMessage> = emptyList()
            override suspend fun listOutboxForSession(sessionId: String): List<OutboxMessage> = emptyList()
            override suspend fun markOutboxState(idempotencyKey: String, state: OutboxState, attempts: Int, lastError: String?) {}
            override suspend fun deleteOutbox(idempotencyKey: String) {}
            override suspend fun wipeAll() {}
        }
        val controller = AuraAppController(
            scope = scope,
            api = api,
            realtime = realtime,
            localStore = localStore,
            credentialStore = credStore,
            pairingCoordinator = PairingCoordinator(api, keyStore, credStore),
            outboxCoordinator = OutboxCoordinator(api, localStore, credStore) { 1_000L },
            approvalCoordinator = ApprovalCoordinator(api, keyStore, credStore, localStore),
            revocationCoordinator = RevocationCoordinator(realtime, localStore, credStore, keyStore),
            operationCoordinator = OperationCoordinator(api, keyStore, credStore, localStore) { 1_000L },
            reviewerCoordinator = ReviewerCoordinator(api, keyStore, credStore),
            configControlCoordinator = ConfigControlCoordinator(api, keyStore, credStore),
            nowMs = { 1_000L },
        )
        return controller to realtime
    }
}
