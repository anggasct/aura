package dev.aura.mobile

import dev.aura.mobile.crypto.AuraCrypto
import dev.aura.mobile.crypto.isSupportedAuraQrUri
import dev.aura.mobile.crypto.isWebLoginQrUri
import dev.aura.mobile.crypto.parseWebLoginQrUri
import dev.aura.mobile.crypto.verifyWebLoginServerFingerprint
import dev.aura.mobile.domain.ApprovalCoordinator
import dev.aura.mobile.domain.OutboxCoordinator
import dev.aura.mobile.domain.PairingCoordinator
import dev.aura.mobile.domain.RevocationCoordinator
import dev.aura.mobile.network.AuraApiClient
import dev.aura.mobile.network.AuraRealtimeClient
import dev.aura.mobile.protocol.ApprovalCardView
import dev.aura.mobile.protocol.ClarificationView
import dev.aura.mobile.protocol.NodeTargetItem
import dev.aura.mobile.protocol.PairedDeviceItem
import dev.aura.mobile.protocol.SessionSummary
import dev.aura.mobile.protocol.TurnEvent
import dev.aura.mobile.protocol.filterComputeNodeTargets
import dev.aura.mobile.security.AuraPalette
import dev.aura.mobile.security.AuraThemeMode
import dev.aura.mobile.security.BiometricCancelledException
import dev.aura.mobile.security.DevicePublicKey
import dev.aura.mobile.security.HardwareKeyStore
import dev.aura.mobile.security.PairedDeviceState
import dev.aura.mobile.security.SecureCredentialStore
import dev.aura.mobile.security.UnlockSignature
import dev.aura.mobile.storage.AuraLocalStore
import dev.aura.mobile.storage.OutboxMessage
import dev.aura.mobile.storage.OutboxState
import dev.aura.mobile.ui.screens.buildWorkspaceHubState
import dev.aura.mobile.ui.screens.findDuplicateDeviceNames
import dev.aura.mobile.ui.screens.formatDisambiguatedDeviceTitle
import dev.aura.mobile.ui.screens.partitionSessionsAndComputeNodes
import dev.aura.mobile.ui.state.AuraAppController
import dev.aura.mobile.ui.state.AuraUiState
import dev.aura.mobile.ui.state.LinkWebSessionStep
import io.ktor.client.engine.mock.MockEngine
import io.ktor.client.engine.mock.MockEngineConfig
import io.ktor.client.engine.mock.MockRequestHandleScope
import io.ktor.client.engine.mock.respond
import io.ktor.client.request.HttpRequestData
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
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import kotlin.test.Test
import kotlin.test.assertContentEquals
import kotlin.test.assertEquals
import kotlin.test.assertFailsWith
import kotlin.test.assertFalse
import kotlin.test.assertNotNull
import kotlin.test.assertNull
import kotlin.test.assertTrue

@OptIn(ExperimentalCoroutinesApi::class)
class WebQrLoginAndSessionsTest {

    private companion object {
        const val PAIRED_FP = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
        const val OTHER_FP = "sha256:fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
        const val LOGIN_ID = "wqr_abcdefghijklmnopqrstuvwx26"
    }

    @Test
    fun parseWebLoginQrUriParsesQueryEncodedAndRejectsMalformed() {
        val encoded = "aura://web-login?fp=sha256%3A0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef&id=$LOGIN_ID"
        assertTrue(isWebLoginQrUri(encoded))
        val parsed = parseWebLoginQrUri(encoded)
        assertEquals(LOGIN_ID, parsed.loginId)
        assertEquals(PAIRED_FP, parsed.serverFingerprint)

        val reversed = "aura://web-login?id=$LOGIN_ID&fp=${PAIRED_FP.uppercase()}"
        val parsedRev = parseWebLoginQrUri(reversed)
        assertEquals(LOGIN_ID, parsedRev.loginId)
        assertEquals(PAIRED_FP, parsedRev.serverFingerprint)

        assertFalse(isWebLoginQrUri("aura://pair?v=1&code=abcd"))
        assertTrue(isSupportedAuraQrUri("aura://pair?v=1&code=abcd"))
        assertTrue(isSupportedAuraQrUri("aura://setup?url=http%3A%2F%2F127.0.0.1%3A8285&fp=$PAIRED_FP&token=tok"))
        assertTrue(isSupportedAuraQrUri(encoded))
        assertFalse(isSupportedAuraQrUri("https://example.com/web-login?id=$LOGIN_ID&fp=$PAIRED_FP"))
        assertFalse(isSupportedAuraQrUri("aura://unknown?id=$LOGIN_ID"))
        assertFailsWith<IllegalArgumentException> { parseWebLoginQrUri("https://example.com/web-login?id=$LOGIN_ID&fp=$PAIRED_FP") }
        assertFailsWith<IllegalArgumentException> { parseWebLoginQrUri("aura://web-login?fp=$PAIRED_FP") }
        assertFailsWith<IllegalArgumentException> { parseWebLoginQrUri("aura://web-login?id=$LOGIN_ID") }
        assertFailsWith<IllegalArgumentException> { parseWebLoginQrUri("aura://web-login?id=$LOGIN_ID&fp=sha256:short") }
        assertFailsWith<IllegalArgumentException> { parseWebLoginQrUri("aura://web-login?id=$LOGIN_ID&fp=$PAIRED_FP#frag") }
        assertFailsWith<IllegalArgumentException> { parseWebLoginQrUri("aura://web-login?id=bad/path&fp=$PAIRED_FP") }
    }

    @Test
    fun verifyWebLoginServerFingerprintIsFailClosed() {
        assertTrue(verifyWebLoginServerFingerprint(PAIRED_FP, PAIRED_FP))
        assertTrue(verifyWebLoginServerFingerprint(PAIRED_FP.uppercase(), PAIRED_FP))
        assertFalse(verifyWebLoginServerFingerprint(OTHER_FP, PAIRED_FP))
        assertFalse(verifyWebLoginServerFingerprint("", PAIRED_FP))
        assertFalse(verifyWebLoginServerFingerprint(PAIRED_FP, ""))
        assertFalse(verifyWebLoginServerFingerprint("sha256:nothex", "sha256:nothex"))
    }

    @Test
    fun coldAndWarmWebLoginDeepLinksRouteToLinkWebSessionSheet() = runTest(UnconfinedTestDispatcher()) {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        val webLoginUri = "aura://web-login?fp=sha256%3A0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef&id=$LOGIN_ID"
        val (controller, realtime) = createController(
            scope = backgroundScope,
            dispatcher = dispatcher,
        ) { req ->
            when {
                req.method == HttpMethod.Get && req.url.encodedPath == "/v1/app/web/qr-login/$LOGIN_ID/inspect" -> {
                    respondJson(
                        """{"login_id":"$LOGIN_ID","state":"pending","browser_label":"Brave on macOS","client_ip_prefix":"203.0.113.0/24","expires_at":"2099-01-01T00:03:00Z"}""",
                    )
                }
                else -> defaultMockResponse(req)
            }
        }

        // Cold start with aura://web-login? deep link opens LinkWebSessionSheet and inspects session
        controller.ensureStarted(deepLinkPairUri = webLoginUri)
        runCurrent()
        assertTrue(controller.state.value.linkWebSessionSheet.visible)
        assertEquals(LinkWebSessionStep.VERIFY, controller.state.value.linkWebSessionSheet.step)
        assertEquals("Brave on macOS", controller.state.value.linkWebSessionSheet.inspected?.browserLabel)

        // Dismiss then trigger warm onNewIntent via handleAuraUri
        controller.dismissLinkWebSessionSheet()
        assertFalse(controller.state.value.linkWebSessionSheet.visible)

        controller.handleAuraUri(webLoginUri)
        runCurrent()
        assertTrue(controller.state.value.linkWebSessionSheet.visible)
        assertEquals(LinkWebSessionStep.VERIFY, controller.state.value.linkWebSessionSheet.step)

        realtime.disconnect()
    }

    @Test
    fun webLoginDeepLinkRespectsAppLockClearsOnRevocationAndRejectsUnpaired() = runTest(UnconfinedTestDispatcher()) {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        val webLoginUri = "aura://web-login?fp=sha256%3A0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef&id=$LOGIN_ID"
        var inspectCalls = 0
        val (lockedController, lockedRealtime) = createController(
            scope = backgroundScope,
            dispatcher = dispatcher,
            appLockEnabled = true,
        ) { req ->
            when {
                req.method == HttpMethod.Get && req.url.encodedPath == "/v1/app/web/qr-login/$LOGIN_ID/inspect" -> {
                    inspectCalls++
                    respondJson(
                        """{"login_id":"$LOGIN_ID","state":"pending","browser_label":"Brave on macOS","client_ip_prefix":"203.0.113.0/24","expires_at":"2099-01-01T00:03:00Z"}""",
                    )
                }
                else -> defaultMockResponse(req)
            }
        }

        // Cold start while AppLock is enabled must NOT open LinkWebSessionSheet or call /inspect
        lockedController.ensureStarted(deepLinkPairUri = webLoginUri)
        runCurrent()
        assertTrue(lockedController.state.value.appLocked)
        assertFalse(lockedController.state.value.linkWebSessionSheet.visible)
        assertEquals(0, inspectCalls)

        // Unlocking flushes the queued web-login URI
        lockedController.unlockAppLock()
        runCurrent()
        assertFalse(lockedController.state.value.appLocked)
        assertTrue(lockedController.state.value.linkWebSessionSheet.visible)
        assertEquals(LinkWebSessionStep.VERIFY, lockedController.state.value.linkWebSessionSheet.step)
        assertEquals(1, inspectCalls)

        // Warm deep link while locked queues without inspecting, and handleRevoked clears it cleanly
        lockedController.dismissLinkWebSessionSheet()
        lockedRealtime.disconnect()

        var lockedWarmInspects = 0
        val (lockedWarmController, lockedWarmRealtime) = createController(
            scope = backgroundScope,
            dispatcher = dispatcher,
            appLockEnabled = true,
        ) { req ->
            when {
                req.method == HttpMethod.Get && req.url.encodedPath == "/v1/app/web/qr-login/$LOGIN_ID/inspect" -> {
                    lockedWarmInspects++
                    respondJson(
                        """{"login_id":"$LOGIN_ID","state":"pending","browser_label":"Brave on macOS","client_ip_prefix":"203.0.113.0/24","expires_at":"2099-01-01T00:03:00Z"}""",
                    )
                }
                else -> defaultMockResponse(req)
            }
        }
        lockedWarmController.ensureStarted()
        runCurrent()
        assertTrue(lockedWarmController.state.value.appLocked)
        lockedWarmController.handleAuraUri(webLoginUri)
        runCurrent()
        assertFalse(lockedWarmController.state.value.linkWebSessionSheet.visible)
        assertEquals(0, lockedWarmInspects)

        lockedWarmController.handleRevoked()
        runCurrent()
        assertNull(lockedWarmController.state.value.paired)
        assertFalse(lockedWarmController.state.value.linkWebSessionSheet.visible)
        assertEquals(0, lockedWarmInspects)
        lockedWarmRealtime.disconnect()

        // Unpaired device receiving aura://web-login? shows error toast and does not open sheet
        val (unpairedController, unpairedRealtime) = createController(
            scope = backgroundScope,
            dispatcher = dispatcher,
            paired = false,
        ) { req -> defaultMockResponse(req) }
        unpairedController.ensureStarted()
        runCurrent()
        unpairedController.handleAuraUri(webLoginUri)
        runCurrent()
        assertFalse(unpairedController.state.value.linkWebSessionSheet.visible)
        assertTrue(unpairedController.state.value.toastIsError)
        assertTrue(unpairedController.state.value.toastMessage?.contains("Pair this device", ignoreCase = true) == true)
        unpairedRealtime.disconnect()
    }

    @Test
    fun buildWebQrApproveMessageMatchesCanonicalFormat() {
        val msg = AuraCrypto.buildWebQrApproveMessage(
            loginId = LOGIN_ID,
            deviceId = "dev_mobile01",
            verificationCode = "4829",
        )
        assertContentEquals(
            "aura-web-qr-approve-v1\u0000$LOGIN_ID\u0000dev_mobile01\u00004829".encodeToByteArray(),
            msg,
        )
        assertFailsWith<IllegalArgumentException> {
            AuraCrypto.buildWebQrApproveMessage(LOGIN_ID, "dev_mobile01", "123")
        }
        assertFailsWith<IllegalArgumentException> {
            AuraCrypto.buildWebQrApproveMessage(LOGIN_ID, "dev_mobile01", "12ab")
        }
    }

    @Test
    fun failClosedFingerprintMismatchBlocksBeforeAnyNetworkCall() = runTest(UnconfinedTestDispatcher()) {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        var networkCalls = 0
        val (controller, realtime) = createController(backgroundScope, dispatcher) { req ->
            if (req.url.encodedPath.startsWith("/v1/app/web/")) {
                networkCalls++
            }
            defaultMockResponse(req)
        }
        controller.start()
        runCurrent()

        controller.openLinkWebSessionSheet()
        controller.handleWebLoginQrInput(
            "aura://web-login?fp=sha256%3Afedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210&id=$LOGIN_ID",
        )
        runCurrent()

        assertEquals(0, networkCalls)
        val sheet = controller.state.value.linkWebSessionSheet
        assertTrue(sheet.fingerprintMismatch)
        assertEquals(LinkWebSessionStep.SCAN, sheet.step)
        assertTrue(sheet.error.orEmpty().contains("fingerprint mismatch", ignoreCase = true))
        realtime.disconnect()
    }

    @Test
    fun inspectApproveFlowSignsBiometricProofAndRefreshesWebSessions() = runTest(UnconfinedTestDispatcher()) {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        val signedMessages = mutableListOf<ByteArray>()
        var capturedApproveBody: String? = null
        var webSessionsFetched = 0

        val (controller, realtime) = createController(
            scope = backgroundScope,
            dispatcher = dispatcher,
            onSign = { signedMessages += it },
        ) { req ->
            when {
                req.method == HttpMethod.Get && req.url.encodedPath == "/v1/app/web/qr-login/$LOGIN_ID/inspect" -> {
                    respondJson(
                        """{"login_id":"$LOGIN_ID","state":"pending","browser_label":"Chrome on macOS","client_ip_prefix":"192.168.1.0/24","expires_at":"2099-01-01T00:03:00Z"}""",
                    )
                }
                req.method == HttpMethod.Post && req.url.encodedPath == "/v1/app/web/qr-login/$LOGIN_ID/approve" -> {
                    capturedApproveBody = (req.body as? TextContent)?.text
                    respondJson(
                        """{"login_id":"$LOGIN_ID","state":"approved","browser_label":"Chrome on macOS","client_ip_prefix":"192.168.1.0/24","expires_at":"2099-01-01T00:03:00Z"}""",
                    )
                }
                req.method == HttpMethod.Get && req.url.encodedPath == "/v1/app/web/sessions" -> {
                    webSessionsFetched++
                    respondJson(
                        """{"sessions":[{"session_id":"ws_01","device_id":"dev_web_01","browser_label":"Chrome on macOS","client_ip_prefix":"192.168.1.0/24","login_method":"qr","passkey_enrolled":false,"created_at":"2026-12-21T16:00:00Z","last_seen_at":"2026-12-21T16:01:00Z","expires_at":"2026-12-28T16:00:00Z","is_current":false}]}""",
                    )
                }
                else -> defaultMockResponse(req)
            }
        }
        controller.start()
        runCurrent()

        controller.openLinkWebSessionSheet(
            "aura://web-login?fp=sha256%3A0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef&id=$LOGIN_ID",
        )
        runCurrent()

        val verifySheet = controller.state.value.linkWebSessionSheet
        assertEquals(LinkWebSessionStep.VERIFY, verifySheet.step)
        assertEquals("Chrome on macOS", verifySheet.inspected?.browserLabel)
        assertEquals("192.168.1.0/24", verifySheet.inspected?.clientIpPrefix)

        controller.updateLinkWebSessionCode("48a29x")
        assertEquals("4829", controller.state.value.linkWebSessionSheet.verificationCode)

        controller.approveWebQrLogin()
        runCurrent()

        assertEquals(LinkWebSessionStep.APPROVED, controller.state.value.linkWebSessionSheet.step)
        assertEquals(1, signedMessages.size)
        assertContentEquals(
            "aura-web-qr-approve-v1\u0000$LOGIN_ID\u0000dev_mobile01\u00004829".encodeToByteArray(),
            signedMessages.first(),
        )

        val bodyJson = Json.parseToJsonElement(assertNotNull(capturedApproveBody)).jsonObject
        assertEquals("4829", bodyJson["verification_code"]?.jsonPrimitive?.content)
        val proof = assertNotNull(bodyJson["unlock_proof"]?.jsonObject)
        assertEquals(LOGIN_ID, proof["nonce"]?.jsonPrimitive?.content)
        assertEquals("ecdsa_p256_der", proof["sig_format"]?.jsonPrimitive?.content)
        assertEquals("BBBB", proof["signature_b64"]?.jsonPrimitive?.content)

        assertTrue(webSessionsFetched >= 1)
        assertEquals(1, controller.state.value.webSessions.sessions.size)
        assertEquals("ws_01", controller.state.value.webSessions.sessions.first().sessionId)
        realtime.disconnect()
    }

    @Test
    fun approveHandlesBiometricCancel403CodeMismatchAnd409Cancelled() = runTest(UnconfinedTestDispatcher()) {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        var cancelBiometric = true
        var approveAttempt = 0

        val (controller, realtime) = createController(
            scope = backgroundScope,
            dispatcher = dispatcher,
            onSign = {
                if (cancelBiometric) {
                    throw BiometricCancelledException("user cancelled")
                }
            },
        ) { req ->
            when {
                req.method == HttpMethod.Get && req.url.encodedPath == "/v1/app/web/qr-login/$LOGIN_ID/inspect" -> {
                    respondJson(
                        """{"login_id":"$LOGIN_ID","state":"pending","browser_label":"Firefox on Linux","client_ip_prefix":"10.0.0.0/24","expires_at":"2099-01-01T00:03:00Z"}""",
                    )
                }
                req.method == HttpMethod.Post && req.url.encodedPath == "/v1/app/web/qr-login/$LOGIN_ID/approve" -> {
                    approveAttempt++
                    if (approveAttempt < 3) {
                        respondJson(
                            """{"error":{"code":"qr_login_code_mismatch","message":"verification code does not match"}}""",
                            status = HttpStatusCode.Forbidden,
                        )
                    } else {
                        respondJson(
                            """{"error":{"code":"qr_login_not_pending","message":"qr login cancelled"}}""",
                            status = HttpStatusCode.Conflict,
                        )
                    }
                }
                else -> defaultMockResponse(req)
            }
        }
        controller.start()
        runCurrent()

        controller.openLinkWebSessionSheet("aura://web-login?fp=$PAIRED_FP&id=$LOGIN_ID")
        runCurrent()
        controller.updateLinkWebSessionCode("1111")

        controller.approveWebQrLogin()
        runCurrent()
        assertEquals(0, approveAttempt)
        assertEquals(LinkWebSessionStep.VERIFY, controller.state.value.linkWebSessionSheet.step)
        assertTrue(controller.state.value.linkWebSessionSheet.error.orEmpty().contains("cancelled", ignoreCase = true))

        cancelBiometric = false
        controller.approveWebQrLogin()
        runCurrent()
        assertEquals(1, approveAttempt)
        assertEquals(LinkWebSessionStep.VERIFY, controller.state.value.linkWebSessionSheet.step)
        assertEquals(2, controller.state.value.linkWebSessionSheet.remainingAttempts)
        assertEquals("1111", controller.state.value.linkWebSessionSheet.verificationCode)

        controller.approveWebQrLogin()
        runCurrent()
        assertEquals(2, approveAttempt)
        assertEquals(1, controller.state.value.linkWebSessionSheet.remainingAttempts)

        controller.approveWebQrLogin()
        runCurrent()
        assertEquals(3, approveAttempt)
        assertEquals(LinkWebSessionStep.EXPIRED_OR_CANCELLED, controller.state.value.linkWebSessionSheet.step)
        assertEquals(0, controller.state.value.linkWebSessionSheet.remainingAttempts)
        realtime.disconnect()
    }

    @Test
    fun inspect409AndRejectFlowTransitionCleanly() = runTest(UnconfinedTestDispatcher()) {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        var expiredMode = true
        val (controller, realtime) = createController(backgroundScope, dispatcher) { req ->
            when {
                req.method == HttpMethod.Get && req.url.encodedPath == "/v1/app/web/qr-login/$LOGIN_ID/inspect" -> {
                    if (expiredMode) {
                        respondJson(
                            """{"error":{"code":"qr_login_not_pending","message":"expired"}}""",
                            status = HttpStatusCode.Conflict,
                        )
                    } else {
                        respondJson(
                            """{"login_id":"$LOGIN_ID","state":"pending","browser_label":"Safari on macOS","client_ip_prefix":"loopback","expires_at":"2099-01-01T00:03:00Z"}""",
                        )
                    }
                }
                req.method == HttpMethod.Post && req.url.encodedPath == "/v1/app/web/qr-login/$LOGIN_ID/reject" -> {
                    respondJson("""{"login_id":"$LOGIN_ID","state":"rejected"}""")
                }
                else -> defaultMockResponse(req)
            }
        }
        controller.start()
        runCurrent()

        controller.openLinkWebSessionSheet("aura://web-login?fp=$PAIRED_FP&id=$LOGIN_ID")
        runCurrent()
        assertEquals(LinkWebSessionStep.EXPIRED_OR_CANCELLED, controller.state.value.linkWebSessionSheet.step)

        expiredMode = false
        controller.resetLinkWebSessionToScan()
        controller.handleWebLoginQrInput("aura://web-login?fp=$PAIRED_FP&id=$LOGIN_ID")
        runCurrent()
        assertEquals(LinkWebSessionStep.VERIFY, controller.state.value.linkWebSessionSheet.step)

        controller.rejectWebQrLogin()
        runCurrent()
        assertEquals(LinkWebSessionStep.REJECTED, controller.state.value.linkWebSessionSheet.step)
        realtime.disconnect()
    }

    @Test
    fun dismissingSheetDuringBiometricSigningPreventsApproveApiCall() = runTest(UnconfinedTestDispatcher()) {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        val biometricStarted = CompletableDeferred<Unit>()
        val biometricRelease = CompletableDeferred<Unit>()
        var approveApiCalls = 0

        val (controller, realtime) = createController(
            scope = backgroundScope,
            dispatcher = dispatcher,
            onSign = {
                biometricStarted.complete(Unit)
                biometricRelease.await()
            },
        ) { req ->
            when {
                req.method == HttpMethod.Get && req.url.encodedPath == "/v1/app/web/qr-login/$LOGIN_ID/inspect" -> {
                    respondJson(
                        """{"login_id":"$LOGIN_ID","state":"pending","browser_label":"Chrome on macOS","client_ip_prefix":"192.168.1.0/24","expires_at":"2099-01-01T00:03:00Z"}""",
                    )
                }
                req.method == HttpMethod.Post && req.url.encodedPath == "/v1/app/web/qr-login/$LOGIN_ID/approve" -> {
                    approveApiCalls++
                    respondJson(
                        """{"login_id":"$LOGIN_ID","state":"approved","browser_label":"Chrome on macOS","client_ip_prefix":"192.168.1.0/24","expires_at":"2099-01-01T00:03:00Z"}""",
                    )
                }
                else -> defaultMockResponse(req)
            }
        }
        controller.start()
        runCurrent()

        controller.openLinkWebSessionSheet("aura://web-login?fp=$PAIRED_FP&id=$LOGIN_ID")
        runCurrent()
        assertEquals(LinkWebSessionStep.VERIFY, controller.state.value.linkWebSessionSheet.step)

        controller.updateLinkWebSessionCode("4829")
        controller.approveWebQrLogin()
        runCurrent()
        assertTrue(biometricStarted.isCompleted)

        controller.dismissLinkWebSessionSheet()
        biometricRelease.complete(Unit)
        runCurrent()

        assertEquals(0, approveApiCalls)
        assertFalse(controller.state.value.linkWebSessionSheet.visible)
        realtime.disconnect()
    }

    @Test
    fun webSessionsListSurgicalSignOutAndSignOutAll() = runTest(UnconfinedTestDispatcher()) {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        val liveSessions = mutableListOf(
            """{"session_id":"ws_chrome","device_id":"dev_web_1","browser_label":"Chrome on macOS","client_ip_prefix":"192.168.1.0/24","login_method":"passkey","passkey_enrolled":true,"created_at":"2026-12-21T10:00:00Z","last_seen_at":"2026-12-21T16:00:00Z","expires_at":"2026-12-28T10:00:00Z","is_current":false}""",
            """{"session_id":"ws_firefox","device_id":"dev_web_2","browser_label":"Firefox on Linux","client_ip_prefix":"10.0.0.0/24","login_method":"qr","passkey_enrolled":false,"created_at":"2026-12-21T11:00:00Z","last_seen_at":"2026-12-21T15:00:00Z","expires_at":"2026-12-28T11:00:00Z","is_current":false}""",
        )
        val deletedPaths = mutableListOf<String>()

        val (controller, realtime) = createController(backgroundScope, dispatcher) { req ->
            when {
                req.method == HttpMethod.Get && req.url.encodedPath == "/v1/app/web/sessions" -> {
                    respondJson("""{"sessions":[${liveSessions.joinToString(",")}]}""")
                }
                req.method == HttpMethod.Delete && req.url.encodedPath == "/v1/app/web/sessions/ws_chrome" -> {
                    deletedPaths += req.url.encodedPath
                    liveSessions.removeAll { it.contains("ws_chrome") }
                    respondJson("""{"revoked":true,"session_id":"ws_chrome"}""")
                }
                req.method == HttpMethod.Delete && req.url.encodedPath == "/v1/app/web/sessions" -> {
                    deletedPaths += req.url.encodedPath
                    val count = liveSessions.size
                    liveSessions.clear()
                    respondJson("""{"revoked_count":$count,"revoked_session_ids":["ws_firefox"]}""")
                }
                else -> defaultMockResponse(req)
            }
        }
        controller.start()
        runCurrent()

        controller.refreshWebSessions()
        runCurrent()
        assertEquals(2, controller.state.value.webSessions.sessions.size)
        assertEquals("Passkey", controller.state.value.webSessions.sessions[0].loginMethodLabel)
        assertTrue(controller.state.value.webSessions.sessions[0].passkeyEnrolled)
        assertEquals("QR Sign-In", controller.state.value.webSessions.sessions[1].loginMethodLabel)
        assertFalse(controller.state.value.webSessions.sessions[1].passkeyEnrolled)

        controller.revokeWebSession("ws_chrome")
        runCurrent()
        assertEquals(listOf("/v1/app/web/sessions/ws_chrome"), deletedPaths)
        assertEquals(listOf("ws_firefox"), controller.state.value.webSessions.sessions.map { it.sessionId })

        controller.revokeAllWebSessions()
        runCurrent()
        assertEquals(listOf("/v1/app/web/sessions/ws_chrome", "/v1/app/web/sessions"), deletedPaths)
        assertTrue(controller.state.value.webSessions.sessions.isEmpty())
        realtime.disconnect()
    }

    @Test
    fun strictSeparationExcludesWebFromComputeNodesAndPreservesAppDisambiguation() {
        val targets = listOf(
            NodeTargetItem(deviceId = "dev_station", name = "Primary Station", deviceRole = "station", osPlatform = "linux", online = true),
            NodeTargetItem(deviceId = "dev_exec", name = "MacBook Pro", deviceRole = "executor", osPlatform = "darwin", online = true, remoteExecEnabled = true),
            NodeTargetItem(deviceId = "dev_mesh", name = "Home Server", deviceRole = "standalone", osPlatform = "linux", online = false),
            NodeTargetItem(deviceId = "dev_web", name = "Chrome on macOS", deviceRole = "companion", osPlatform = "web", online = true, remoteExecEnabled = true),
            NodeTargetItem(deviceId = "dev_phone", name = "Pixel 9", deviceRole = "companion", osPlatform = "android", online = true),
        )
        val computeOnly = filterComputeNodeTargets(targets)
        assertEquals(listOf("dev_station", "dev_exec", "dev_mesh"), computeOnly.map { it.deviceId })

        val pairedDevices = listOf(
            PairedDeviceItem(id = "dev_exec", name = "MacBook Pro", platform = "darwin", status = "active", capabilities = listOf("nodes")),
            PairedDeviceItem(id = "dev_web_1", name = "Chrome on macOS", platform = "web", status = "active", capabilities = listOf("chat")),
            PairedDeviceItem(id = "dev_phone_111222", name = "Pixel 9", platform = "android", status = "active", capabilities = listOf("chat", "approvals")),
            PairedDeviceItem(id = "dev_phone_333444", name = "Pixel 9", platform = "android", status = "active", capabilities = listOf("chat", "approvals")),
        )

        val separated = partitionSessionsAndComputeNodes(targets, pairedDevices)
        assertEquals(listOf("dev_station", "dev_exec", "dev_mesh"), separated.computeNodes.map { it.deviceId })
        assertEquals(listOf("dev_phone", "dev_phone_111222", "dev_phone_333444"), separated.pairedApps.map { it.deviceId })
        assertTrue(separated.computeNodes.none { it.platform.equals("web", ignoreCase = true) })
        assertTrue(separated.pairedApps.none { it.platform.equals("web", ignoreCase = true) })

        val dups = findDuplicateDeviceNames(separated.pairedApps)
        assertEquals(setOf("pixel 9"), dups)
        assertEquals("Pixel 9 · #111222", formatDisambiguatedDeviceTitle(separated.pairedApps[1], dups))
        assertEquals("Pixel 9 · #333444", formatDisambiguatedDeviceTitle(separated.pairedApps[2], dups))

        val hubState = buildWorkspaceHubState(AuraUiState(nodeTargets = targets))
        assertEquals(4, hubState.totalNodesCount)
        assertEquals(3, hubState.onlineNodesCount)
    }

    private fun createController(
        scope: CoroutineScope,
        dispatcher: kotlinx.coroutines.CoroutineDispatcher,
        onSign: suspend (ByteArray) -> Unit = {},
        appLockEnabled: Boolean = false,
        paired: Boolean = true,
        handler: suspend MockRequestHandleScope.(HttpRequestData) -> io.ktor.client.request.HttpResponseData,
    ): Pair<AuraAppController, AuraRealtimeClient> {
        val engine = MockEngine(
            MockEngineConfig().apply {
                this.dispatcher = dispatcher
                addHandler { req -> handler(req) }
            },
        )
        val api = AuraApiClient(engine)
        val realtime = AuraRealtimeClient(api.httpClient, ioDispatcher = dispatcher)
        val local = InMemoryStore()
        val creds = InMemoryCredentials(
            if (paired) {
                PairedDeviceState(
                    baseUrl = "https://aura.example.com",
                    serverFingerprint = PAIRED_FP,
                    deviceId = "dev_mobile01",
                    credential = "cred_secret",
                    deviceName = "Pixel 9",
                    publicKeyAlg = "ecdsa_p256",
                    appLockEnabled = appLockEnabled,
                )
            } else {
                null
            },
        )
        val hw = FakeHardwareKeyStore(onSign)
        val controller = AuraAppController(
            scope = scope,
            api = api,
            realtime = realtime,
            localStore = local,
            credentialStore = creds,
            pairingCoordinator = PairingCoordinator(api, hw, creds),
            outboxCoordinator = OutboxCoordinator(api, local, creds, nowMs = { 1000L }),
            approvalCoordinator = ApprovalCoordinator(api, hw, creds, local),
            revocationCoordinator = RevocationCoordinator(realtime, local, creds, hw),
            nowMs = { 1000L },
        )
        return controller to realtime
    }

    private fun MockRequestHandleScope.defaultMockResponse(req: HttpRequestData) = when {
        req.url.encodedPath == "/v1/app/sessions" -> respondJson("""{"sessions":[],"has_more":false}""")
        req.url.encodedPath == "/v1/app/approvals" -> respondJson("""{"approvals":[]}""")
        req.url.encodedPath == "/v1/app/clarifications" -> respondJson("""{"clarifications":[]}""")
        req.url.encodedPath == "/v1/app/personas" -> respondJson("""{"default_agent_id":"main","personas":[{"id":"main","name":"Aura","is_default":true}]}""")
        req.url.encodedPath == "/v1/app/canvas/panels" -> respondJson("""{"panels":[]}""")
        req.url.encodedPath == "/v1/app/activity/runs" -> respondJson("""{"runs":[],"pending_staff_clarifications":[]}""")
        req.url.encodedPath == "/v1/app/node/targets" -> respondJson("""{"targets":[]}""")
        req.url.encodedPath == "/v1/app/web/sessions" -> respondJson("""{"sessions":[]}""")
        req.url.encodedPath.endsWith("/events") -> respondJson("""{"session_id":"main/app/abc","events":[]}""")
        else -> respondJson("""{}""")
    }

    private fun MockRequestHandleScope.respondJson(
        body: String,
        status: HttpStatusCode = HttpStatusCode.OK,
    ) = respond(
        content = body,
        status = status,
        headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
    )

    private class FakeHardwareKeyStore(
        private val onSign: suspend (ByteArray) -> Unit = {},
    ) : HardwareKeyStore {
        override suspend fun ensureUnlockKeyPair(): DevicePublicKey =
            DevicePublicKey("ecdsa_p256", "AAAA")

        override suspend fun signApprovalUnlock(
            canonicalMessage: ByteArray,
            promptTitle: String,
            promptSubtitle: String,
        ): UnlockSignature {
            onSign(canonicalMessage)
            return UnlockSignature("ecdsa_p256_der", "BBBB")
        }

        override suspend fun deleteUnlockKey() = Unit
    }

    private class InMemoryCredentials(private var state: PairedDeviceState?) : SecureCredentialStore {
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
            val cur = state ?: return
            state = cur.copy(
                appLockEnabled = appLockEnabled ?: cur.appLockEnabled,
                palette = palette ?: cur.palette,
                themeMode = themeMode ?: cur.themeMode,
                quietHoursEnabled = quietHoursEnabled ?: cur.quietHoursEnabled,
            )
        }
        override suspend fun wipeAll() { state = null }
    }

    private class InMemoryStore : AuraLocalStore {
        private val sessions = linkedMapOf<String, SessionSummary>()
        private val events = linkedMapOf<String, List<TurnEvent>>()
        private val approvals = linkedMapOf<String, ApprovalCardView>()
        private val clarifications = linkedMapOf<String, ClarificationView>()
        private val outbox = linkedMapOf<String, OutboxMessage>()

        override suspend fun upsertSessions(sessions: List<SessionSummary>) {
            sessions.forEach { this.sessions[it.id] = it }
        }
        override suspend fun listSessions(): List<SessionSummary> = sessions.values.toList()
        override suspend fun upsertEvents(sessionId: String, events: List<TurnEvent>) { this.events[sessionId] = events }
        override suspend fun listEvents(sessionId: String): List<TurnEvent> = events[sessionId].orEmpty()
        override suspend fun latestEventSequence(sessionId: String): Long = events[sessionId]?.maxOfOrNull { it.sequence } ?: 0L
        override suspend fun replaceOpenApprovals(approvals: List<ApprovalCardView>) {
            this.approvals.clear()
            approvals.forEach { this.approvals[it.tokenId] = it }
        }
        override suspend fun upsertApproval(approval: ApprovalCardView) { approvals[approval.tokenId] = approval }
        override suspend fun listApprovals(): List<ApprovalCardView> = approvals.values.toList()
        override suspend fun replaceOpenClarifications(clarifications: List<ClarificationView>) {
            this.clarifications.clear()
            clarifications.forEach { this.clarifications[it.tokenId] = it }
        }
        override suspend fun upsertClarification(clarification: ClarificationView) { clarifications[clarification.tokenId] = clarification }
        override suspend fun listClarifications(): List<ClarificationView> = clarifications.values.toList()
        override suspend fun enqueueOutbox(message: OutboxMessage) { outbox[message.idempotencyKey] = message }
        override suspend fun listPendingOutbox(): List<OutboxMessage> =
            outbox.values.filter { it.state == OutboxState.QUEUED || it.state == OutboxState.SENDING }
        override suspend fun listOutboxForSession(sessionId: String): List<OutboxMessage> =
            outbox.values.filter { it.sessionId == sessionId && it.state != OutboxState.SENT }
        override suspend fun markOutboxState(idempotencyKey: String, state: OutboxState, attempts: Int, lastError: String?) {
            outbox[idempotencyKey]?.let {
                outbox[idempotencyKey] = it.copy(state = state, attempts = attempts, lastError = lastError)
            }
        }
        override suspend fun deleteOutbox(idempotencyKey: String) { outbox.remove(idempotencyKey) }
        override suspend fun wipeAll() {
            sessions.clear()
            events.clear()
            approvals.clear()
            clarifications.clear()
            outbox.clear()
        }
    }
}
