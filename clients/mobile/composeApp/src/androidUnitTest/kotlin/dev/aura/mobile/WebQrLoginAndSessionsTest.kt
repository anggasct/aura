package dev.aura.mobile

import dev.aura.mobile.crypto.AuraCrypto
import dev.aura.mobile.crypto.AuraLink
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
import dev.aura.mobile.protocol.WebQrLoginInspectResponse
import dev.aura.mobile.protocol.filterComputeNodeTargets
import dev.aura.mobile.security.AuraPalette
import dev.aura.mobile.security.AuraThemeMode
import dev.aura.mobile.security.BiometricCancelledException
import dev.aura.mobile.security.DevicePublicKey
import dev.aura.mobile.security.HardwareKeyStore
import dev.aura.mobile.security.PairedDeviceState
import dev.aura.mobile.security.SecureCredentialStore
import dev.aura.mobile.security.SecureStorageUnavailableException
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
import dev.aura.mobile.ui.state.formatWebQrCountdown
import dev.aura.mobile.ui.state.formatWebQrRelativeWhen
import dev.aura.mobile.ui.state.formatWebQrWhenAndWhere
import dev.aura.mobile.ui.state.resolveSignApproveHeaderCopy
import dev.aura.mobile.ui.state.resolveSignApproveOutcomeCopy
import dev.aura.mobile.ui.state.resolveSignApproveStayCopy
import dev.aura.mobile.ui.state.resolveSignApproveTechnicalCopy
import dev.aura.mobile.ui.state.resolveWebQrRemainingSeconds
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
import kotlinx.serialization.json.boolean
import kotlinx.serialization.json.int
import kotlinx.serialization.json.jsonArray
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import java.io.File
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
        const val SERVICES_HOST = "aura-relay.kirana.dev"
        const val PAIRED_FP = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
        const val OTHER_FP = "sha256:fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
        const val LOGIN_ID = "wqr_abcdefghijklmnopqrstuvwx26"
    }

    private fun locateRepoRoot(): File {
        var cur = File(System.getProperty("user.dir") ?: ".").canonicalFile
        repeat(8) {
            if (File(cur, "testdata/golden/web-login-uri-vectors.json").isFile) {
                return cur
            }
            cur = cur.parentFile ?: return@repeat
        }
        error("Unable to locate testdata/golden/web-login-uri-vectors.json from ${System.getProperty("user.dir")}")
    }

    private fun sampleInspectJson(
        whereKind: String = "home",
        stay: Boolean = true,
        choices: List<String> = listOf("19", "47", "83"),
        browserLabel: String = "Chrome on macOS",
        clientIpPrefix: String = "192.168.1.0/24",
        createdAt: String = "2026-12-26T10:00:00Z",
        serverTime: String = "2026-12-26T10:00:05Z",
        expiresAt: String = "2026-12-26T10:03:00Z",
        expiresInSeconds: Long = 175L,
    ): String {
        val choicesJson = choices.joinToString(",") { "\"$it\"" }
        return """{"login_id":"$LOGIN_ID","state":"pending","browser_label":"$browserLabel","where_kind":"$whereKind","client_ip_prefix":"$clientIpPrefix","stay":$stay,"choices":[$choicesJson],"created_at":"$createdAt","expires_at":"$expiresAt","expires_in_seconds":$expiresInSeconds,"server_time":"$serverTime"}"""
    }

    @Test
    fun parseWebLoginQrUriMatchesSharedGoKotlinGoldenVectorsAndRefusesForeignHosts() {
        val repoRoot = locateRepoRoot()
        val raw = File(repoRoot, "testdata/golden/web-login-uri-vectors.json").readText()
        val root = Json.parseToJsonElement(raw).jsonObject
        assertEquals(1, root["version"]?.jsonPrimitive?.int)
        val allowedHost = root["allowed_services_host"]?.jsonPrimitive?.content.orEmpty()
        val validFp = root["valid_fingerprint"]?.jsonPrimitive?.content.orEmpty()
        val otherFp = root["other_fingerprint"]?.jsonPrimitive?.content.orEmpty()
        val vectors = root["vectors"]?.jsonArray ?: error("missing vectors array")
        assertTrue(vectors.size >= 10)

        for (el in vectors) {
            val obj = el.jsonObject
            val name = obj["name"]?.jsonPrimitive?.content.orEmpty()
            val uri = obj["uri"]?.jsonPrimitive?.content.orEmpty()
            val wantErr = obj["want_err"]?.jsonPrimitive?.boolean ?: false
            if (wantErr) {
                val isLogin = isWebLoginQrUri(uri, allowedServicesHost = allowedHost)
                val parsedOk = runCatching { parseWebLoginQrUri(uri, allowedServicesHost = allowedHost) }.isSuccess
                assertFalse(isLogin && parsedOk, "vector '$name' should fail for URI: $uri")
                assertFailsWith<IllegalArgumentException>("vector '$name' must throw in parseWebLoginQrUri") {
                    parseWebLoginQrUri(uri, allowedServicesHost = allowedHost)
                }
            } else {
                val wantId = obj["want_login_id"]?.jsonPrimitive?.content.orEmpty()
                val wantFp = obj["want_fingerprint"]?.jsonPrimitive?.content.orEmpty()
                assertTrue(isWebLoginQrUri(uri, allowedServicesHost = allowedHost), "vector '$name' should match isWebLoginQrUri")
                assertTrue(isSupportedAuraQrUri(uri, allowedServicesHost = allowedHost), "vector '$name' should match isSupportedAuraQrUri")
                val parsed = parseWebLoginQrUri(uri, allowedServicesHost = allowedHost)
                assertEquals(wantId, parsed.loginId, "vector '$name' loginId")
                assertEquals(wantFp, parsed.serverFingerprint, "vector '$name' serverFingerprint")
                val link = AuraLink.parse(uri, allowedServicesHost = allowedHost)
                assertTrue(link is AuraLink.WebLogin, "vector '$name' should route to AuraLink.WebLogin")
                assertEquals(parsed, link.uri)
                assertTrue(verifyWebLoginServerFingerprint(parsed.serverFingerprint, validFp))
                assertFalse(verifyWebLoginServerFingerprint(parsed.serverFingerprint, otherFp))
            }
        }

        val foreignHost = "https://evil.example/p#mode=web-login&id=$LOGIN_ID&fp=$PAIRED_FP"
        val suffixAttack = "https://$SERVICES_HOST.evil.example/p#mode=web-login&id=$LOGIN_ID&fp=$PAIRED_FP"
        val validAppLink = "https://$SERVICES_HOST/p#mode=web-login&id=$LOGIN_ID&fp=$PAIRED_FP"
        for (bad in listOf(foreignHost, suffixAttack)) {
            assertFalse(isWebLoginQrUri(bad, allowedServicesHost = SERVICES_HOST))
            assertFalse(isSupportedAuraQrUri(bad, allowedServicesHost = SERVICES_HOST))
            assertFailsWith<IllegalArgumentException> { parseWebLoginQrUri(bad, allowedServicesHost = SERVICES_HOST) }
            assertFailsWith<IllegalArgumentException> { AuraLink.parse(bad, allowedServicesHost = SERVICES_HOST) }
        }
        assertFalse(isWebLoginQrUri(validAppLink, allowedServicesHost = ""))
        assertFailsWith<IllegalArgumentException> { parseWebLoginQrUri(validAppLink, allowedServicesHost = "") }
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
    fun coldAndWarmAppLinkAndCustomSchemeDeepLinksRouteToSignApprove() = runTest(UnconfinedTestDispatcher()) {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        val appLinkUri = "https://$SERVICES_HOST/p#mode=web-login&id=$LOGIN_ID&fp=$PAIRED_FP"
        val customSchemeUri = "aura://web-login?fp=sha256%3A0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef&id=$LOGIN_ID"
        val (controller, realtime) = createController(
            scope = backgroundScope,
            dispatcher = dispatcher,
        ) { req ->
            when {
                req.method == HttpMethod.Get && req.url.encodedPath == "/v1/app/web/qr-login/$LOGIN_ID/inspect" -> {
                    respondJson(sampleInspectJson(browserLabel = "Brave on macOS", whereKind = "home", stay = true))
                }
                else -> defaultMockResponse(req)
            }
        }

        controller.ensureStarted(deepLinkPairUri = appLinkUri)
        runCurrent()
        assertTrue(controller.state.value.linkWebSessionSheet.visible)
        assertEquals(LinkWebSessionStep.VERIFY, controller.state.value.linkWebSessionSheet.step)
        assertEquals("Brave on macOS", controller.state.value.linkWebSessionSheet.inspected?.browserLabel)
        assertEquals(listOf("19", "47", "83"), controller.state.value.linkWebSessionSheet.inspected?.choices)

        controller.dismissLinkWebSessionSheet()
        assertFalse(controller.state.value.linkWebSessionSheet.visible)

        controller.handleAuraUri(customSchemeUri)
        runCurrent()
        assertTrue(controller.state.value.linkWebSessionSheet.visible)
        assertEquals(LinkWebSessionStep.VERIFY, controller.state.value.linkWebSessionSheet.step)

        controller.dismissLinkWebSessionSheet()
        controller.handleAuraUri(appLinkUri)
        runCurrent()
        assertTrue(controller.state.value.linkWebSessionSheet.visible)
        assertEquals(LinkWebSessionStep.VERIFY, controller.state.value.linkWebSessionSheet.step)

        realtime.disconnect()
    }

    @Test
    fun webLoginAppLinkRespectsAppLockClearsOnRevocationAndRejectsUnpaired() = runTest(UnconfinedTestDispatcher()) {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        val appLinkUri = "https://$SERVICES_HOST/p#mode=web-login&id=$LOGIN_ID&fp=$PAIRED_FP"
        var inspectCalls = 0
        val (lockedController, lockedRealtime) = createController(
            scope = backgroundScope,
            dispatcher = dispatcher,
            appLockEnabled = true,
        ) { req ->
            when {
                req.method == HttpMethod.Get && req.url.encodedPath == "/v1/app/web/qr-login/$LOGIN_ID/inspect" -> {
                    inspectCalls++
                    respondJson(sampleInspectJson(browserLabel = "Brave on macOS"))
                }
                else -> defaultMockResponse(req)
            }
        }

        lockedController.ensureStarted(deepLinkPairUri = appLinkUri)
        runCurrent()
        assertTrue(lockedController.state.value.appLocked)
        assertFalse(lockedController.state.value.linkWebSessionSheet.visible)
        assertEquals(0, inspectCalls)

        lockedController.unlockAppLock()
        runCurrent()
        assertFalse(lockedController.state.value.appLocked)
        assertTrue(lockedController.state.value.linkWebSessionSheet.visible)
        assertEquals(LinkWebSessionStep.VERIFY, lockedController.state.value.linkWebSessionSheet.step)
        assertEquals(1, inspectCalls)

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
                    respondJson(sampleInspectJson(browserLabel = "Brave on macOS"))
                }
                else -> defaultMockResponse(req)
            }
        }
        lockedWarmController.ensureStarted()
        runCurrent()
        assertTrue(lockedWarmController.state.value.appLocked)
        lockedWarmController.handleAuraUri(appLinkUri)
        runCurrent()
        assertFalse(lockedWarmController.state.value.linkWebSessionSheet.visible)
        assertEquals(0, lockedWarmInspects)

        lockedWarmController.handleRevoked()
        runCurrent()
        assertNull(lockedWarmController.state.value.paired)
        assertFalse(lockedWarmController.state.value.linkWebSessionSheet.visible)
        assertEquals(0, lockedWarmInspects)
        lockedWarmRealtime.disconnect()

        val (unpairedController, unpairedRealtime) = createController(
            scope = backgroundScope,
            dispatcher = dispatcher,
            paired = false,
        ) { req -> defaultMockResponse(req) }
        unpairedController.ensureStarted()
        runCurrent()
        unpairedController.handleAuraUri(appLinkUri)
        runCurrent()
        assertFalse(unpairedController.state.value.linkWebSessionSheet.visible)
        assertTrue(unpairedController.state.value.toastIsError)
        assertTrue(unpairedController.state.value.toastMessage?.contains("Pair this device", ignoreCase = true) == true)
        unpairedRealtime.disconnect()
    }

    @Test
    fun buildWebQrApproveMessageMatchesCanonicalV2FormatAndRejectsInvalidChoices() {
        val stayTrueMsg = AuraCrypto.buildWebQrApproveMessage(
            loginId = LOGIN_ID,
            deviceId = "dev_mobile01",
            choice = "47",
            stay = true,
        )
        assertContentEquals(
            "aura-web-qr-approve-v2\u0000$LOGIN_ID\u0000dev_mobile01\u000047\u00001".encodeToByteArray(),
            stayTrueMsg,
        )

        val stayFalseMsg = AuraCrypto.buildWebQrApproveMessage(
            loginId = LOGIN_ID,
            deviceId = "dev_mobile01",
            choice = "19",
            stay = false,
        )
        assertContentEquals(
            "aura-web-qr-approve-v2\u0000$LOGIN_ID\u0000dev_mobile01\u000019\u00000".encodeToByteArray(),
            stayFalseMsg,
        )

        assertFailsWith<IllegalArgumentException> {
            AuraCrypto.buildWebQrApproveMessage(LOGIN_ID, "dev_mobile01", "09", true)
        }
        assertFailsWith<IllegalArgumentException> {
            AuraCrypto.buildWebQrApproveMessage(LOGIN_ID, "dev_mobile01", "4829", true)
        }
        assertFailsWith<IllegalArgumentException> {
            AuraCrypto.buildWebQrApproveMessage(LOGIN_ID, "dev_mobile01", "4a", false)
        }
    }

    @Test
    fun failClosedFingerprintMismatchBlocksBothAppLinkAndCustomSchemeBeforeNetwork() = runTest(UnconfinedTestDispatcher()) {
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

        val mismatchedUris = listOf(
            "https://$SERVICES_HOST/p#mode=web-login&id=$LOGIN_ID&fp=$OTHER_FP",
            "aura://web-login?fp=sha256%3Afedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210&id=$LOGIN_ID",
        )
        for (badUri in mismatchedUris) {
            controller.openLinkWebSessionSheet()
            controller.handleWebLoginQrInput(badUri)
            runCurrent()

            assertEquals(0, networkCalls)
            val sheet = controller.state.value.linkWebSessionSheet
            assertTrue(sheet.fingerprintMismatch)
            assertEquals(LinkWebSessionStep.SCAN, sheet.step)
            assertTrue(sheet.error.orEmpty().contains("different Aura", ignoreCase = true))
        }
        realtime.disconnect()
    }

    @Test
    fun inspectApproveFlowSignsMandatoryV2BiometricProofAndRefreshesWebSessions() = runTest(UnconfinedTestDispatcher()) {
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
                        sampleInspectJson(
                            browserLabel = "Chrome on macOS",
                            whereKind = "home",
                            stay = true,
                            choices = listOf("19", "47", "83"),
                        ),
                    )
                }
                req.method == HttpMethod.Post && req.url.encodedPath == "/v1/app/web/qr-login/$LOGIN_ID/approve" -> {
                    capturedApproveBody = (req.body as? TextContent)?.text
                    respondJson(
                        """{"login_id":"$LOGIN_ID","state":"approved","browser_label":"Chrome on macOS","where_kind":"home","client_ip_prefix":"192.168.1.0/24","stay":true,"choices":["19","47","83"],"created_at":"2026-12-26T10:00:00Z","expires_at":"2026-12-26T10:03:00Z","expires_in_seconds":175,"server_time":"2026-12-26T10:00:05Z"}""",
                    )
                }
                req.method == HttpMethod.Get && req.url.encodedPath == "/v1/app/web/sessions" -> {
                    webSessionsFetched++
                    respondJson(
                        """{"sessions":[{"session_id":"ws_01","device_id":"dev_web_01","browser_label":"Chrome on macOS","client_ip_prefix":"192.168.1.0/24","login_method":"qr","stay":true,"passkey_enrolled":false,"created_at":"2026-12-26T10:00:00Z","last_seen_at":"2026-12-26T10:01:00Z","expires_at":"2027-06-24T10:00:00Z","is_current":false}]}""",
                    )
                }
                else -> defaultMockResponse(req)
            }
        }
        controller.start()
        runCurrent()

        controller.openLinkWebSessionSheet("https://$SERVICES_HOST/p#mode=web-login&id=$LOGIN_ID&fp=$PAIRED_FP")
        runCurrent()

        val verifySheet = controller.state.value.linkWebSessionSheet
        assertEquals(LinkWebSessionStep.VERIFY, verifySheet.step)
        assertEquals("Chrome on macOS", verifySheet.inspected?.browserLabel)
        assertEquals("home", verifySheet.inspected?.whereKind)
        assertEquals("from your home network", verifySheet.inspected?.plainWhereLabel)
        assertTrue(verifySheet.inspected?.stay == true)
        assertEquals(listOf("19", "47", "83"), verifySheet.inspected?.choices)

        controller.approveWebQrLogin("47")
        runCurrent()

        assertEquals(LinkWebSessionStep.APPROVED, controller.state.value.linkWebSessionSheet.step)
        assertEquals(1, signedMessages.size)
        assertContentEquals(
            "aura-web-qr-approve-v2\u0000$LOGIN_ID\u0000dev_mobile01\u000047\u00001".encodeToByteArray(),
            signedMessages.first(),
        )

        val bodyJson = Json.parseToJsonElement(assertNotNull(capturedApproveBody)).jsonObject
        assertEquals("47", bodyJson["choice"]?.jsonPrimitive?.content)
        assertNull(bodyJson["verification_code"])
        val proof = assertNotNull(bodyJson["unlock_proof"]?.jsonObject)
        assertEquals(LOGIN_ID, proof["nonce"]?.jsonPrimitive?.content)
        assertEquals("ecdsa_p256_der", proof["sig_format"]?.jsonPrimitive?.content)
        assertEquals("BBBB", proof["signature_b64"]?.jsonPrimitive?.content)

        assertTrue(webSessionsFetched >= 1)
        assertEquals(1, controller.state.value.webSessions.sessions.size)
        assertEquals("ws_01", controller.state.value.webSessions.sessions.first().sessionId)
        assertTrue(controller.state.value.webSessions.sessions.first().stay)
        realtime.disconnect()
    }

    @Test
    fun approveEnforcesMandatoryBiometricAndHandles1stWrongChoiceFailClosed() = runTest(UnconfinedTestDispatcher()) {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        var biometricMode = "cancelled"
        var approveCalls = 0
        val signedMessages = mutableListOf<ByteArray>()

        val (controller, realtime) = createController(
            scope = backgroundScope,
            dispatcher = dispatcher,
            onSign = { msg ->
                when (biometricMode) {
                    "cancelled" -> throw BiometricCancelledException("user cancelled")
                    "unavailable" -> throw SecureStorageUnavailableException("no screen lock")
                    "key_error" -> throw IllegalStateException("hardware unlock key missing")
                    else -> signedMessages += msg
                }
            },
        ) { req ->
            when {
                req.method == HttpMethod.Get && req.url.encodedPath == "/v1/app/web/qr-login/$LOGIN_ID/inspect" -> {
                    respondJson(
                        sampleInspectJson(
                            browserLabel = "Firefox on Linux",
                            whereKind = "unknown",
                            stay = false,
                            choices = listOf("12", "47", "85"),
                        ),
                    )
                }
                req.method == HttpMethod.Post && req.url.encodedPath == "/v1/app/web/qr-login/$LOGIN_ID/approve" -> {
                    approveCalls++
                    respondJson(
                        """{"error":{"code":"wrong_choice","message":"wrong verification choice"}}""",
                        status = HttpStatusCode.Conflict,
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
        assertEquals("from outside your home", controller.state.value.linkWebSessionSheet.inspected?.plainWhereLabel)

        controller.approveWebQrLogin("12")
        runCurrent()
        assertEquals(0, approveCalls)
        assertEquals(LinkWebSessionStep.VERIFY, controller.state.value.linkWebSessionSheet.step)
        assertNull(controller.state.value.linkWebSessionSheet.selectedChoice)
        assertTrue(controller.state.value.linkWebSessionSheet.error.orEmpty().contains("cancelled", ignoreCase = true))

        biometricMode = "unavailable"
        controller.approveWebQrLogin("12")
        runCurrent()
        assertEquals(0, approveCalls)
        assertEquals(LinkWebSessionStep.VERIFY, controller.state.value.linkWebSessionSheet.step)
        assertTrue(controller.state.value.linkWebSessionSheet.error.orEmpty().contains("screen lock", ignoreCase = true))

        biometricMode = "key_error"
        controller.approveWebQrLogin("12")
        runCurrent()
        assertEquals(0, approveCalls)
        assertEquals(LinkWebSessionStep.VERIFY, controller.state.value.linkWebSessionSheet.step)
        val keyErr = controller.state.value.linkWebSessionSheet.error.orEmpty()
        assertTrue(keyErr.contains("security key", ignoreCase = true))
        assertFalse(keyErr.contains("reach your Aura", ignoreCase = true))

        biometricMode = "ok"
        controller.approveWebQrLogin("12")
        runCurrent()
        assertEquals(1, approveCalls)
        assertEquals(1, signedMessages.size)
        assertContentEquals(
            "aura-web-qr-approve-v2\u0000$LOGIN_ID\u0000dev_mobile01\u000012\u00000".encodeToByteArray(),
            signedMessages.first(),
        )
        assertEquals(LinkWebSessionStep.WRONG_CHOICE, controller.state.value.linkWebSessionSheet.step)
        val outcome = resolveSignApproveOutcomeCopy(
            step = controller.state.value.linkWebSessionSheet.step,
            inspected = controller.state.value.linkWebSessionSheet.inspected,
            error = controller.state.value.linkWebSessionSheet.error,
        )
        assertEquals("Wrong number", outcome.title)
        assertTrue(outcome.detail.contains("Nobody was let in"))
        assertEquals("Scan again", outcome.primaryLabel)
        assertTrue(outcome.showsScanAgainAction)
        realtime.disconnect()
    }

    @Test
    fun inspect409AndItsNotMeRejectFlowTransitionCleanly() = runTest(UnconfinedTestDispatcher()) {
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
                            sampleInspectJson(
                                browserLabel = "Safari on macOS",
                                whereKind = "outside",
                                stay = false,
                                clientIpPrefix = "203.0.113.0/24",
                            ),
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

        val (badChoicesController, badChoicesRealtime) = createController(backgroundScope, dispatcher) { req ->
            when {
                req.method == HttpMethod.Get && req.url.encodedPath == "/v1/app/web/qr-login/$LOGIN_ID/inspect" -> {
                    respondJson(sampleInspectJson(choices = listOf("12", "47", "85", "bad")))
                }
                else -> defaultMockResponse(req)
            }
        }
        badChoicesController.start()
        runCurrent()
        badChoicesController.openLinkWebSessionSheet("aura://web-login?fp=$PAIRED_FP&id=$LOGIN_ID")
        runCurrent()
        assertEquals(LinkWebSessionStep.EXPIRED_OR_CANCELLED, badChoicesController.state.value.linkWebSessionSheet.step)
        badChoicesRealtime.disconnect()

        expiredMode = false
        controller.resetLinkWebSessionToScan()
        controller.handleWebLoginQrInput("https://$SERVICES_HOST/p#mode=web-login&id=$LOGIN_ID&fp=$PAIRED_FP")
        runCurrent()
        assertEquals(LinkWebSessionStep.VERIFY, controller.state.value.linkWebSessionSheet.step)

        controller.rejectWebQrLogin()
        runCurrent()
        assertEquals(LinkWebSessionStep.REJECTED, controller.state.value.linkWebSessionSheet.step)
        val outcome = resolveSignApproveOutcomeCopy(
            step = LinkWebSessionStep.REJECTED,
            inspected = controller.state.value.linkWebSessionSheet.inspected,
            error = null,
        )
        assertEquals("Nobody was let in", outcome.title)
        assertEquals("Show me who is signed in", outcome.primaryLabel)
        assertTrue(outcome.showsSignedInDevicesAction)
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
                    respondJson(sampleInspectJson(choices = listOf("19", "47", "83")))
                }
                req.method == HttpMethod.Post && req.url.encodedPath == "/v1/app/web/qr-login/$LOGIN_ID/approve" -> {
                    approveApiCalls++
                    respondJson(sampleInspectJson(choices = listOf("19", "47", "83")))
                }
                else -> defaultMockResponse(req)
            }
        }
        controller.start()
        runCurrent()

        controller.openLinkWebSessionSheet("aura://web-login?fp=$PAIRED_FP&id=$LOGIN_ID")
        runCurrent()
        assertEquals(LinkWebSessionStep.VERIFY, controller.state.value.linkWebSessionSheet.step)

        controller.approveWebQrLogin("47")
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
    fun whereKindFailClosedClockSkewImmunityAndTechnicalDetails() {
        val homeInspect = WebQrLoginInspectResponse(
            loginId = LOGIN_ID,
            browserLabel = "Chrome on Windows",
            whereKind = "home",
            clientIpPrefix = "192.168.1.0/24",
            stay = true,
            choices = listOf("12", "47", "85"),
            createdAt = "2026-12-26T10:00:00Z",
            serverTime = "2026-12-26T10:00:10Z",
            expiresAt = "2026-12-26T10:03:00Z",
            expiresInSeconds = 170L,
        )
        assertEquals("from your home network", homeInspect.plainWhereLabel)
        assertTrue(homeInspect.isHomeNetwork)

        val outsideInspect = homeInspect.copy(whereKind = "outside", clientIpPrefix = "203.0.113.0/24")
        assertEquals("from outside your home", outsideInspect.plainWhereLabel)
        assertFalse(outsideInspect.isHomeNetwork)

        val unknownInspect = homeInspect.copy(whereKind = "unknown", clientIpPrefix = "198.51.100.0/24")
        assertEquals("from outside your home", unknownInspect.plainWhereLabel)
        assertFalse(unknownInspect.isHomeNetwork)
        val unknownTech = resolveSignApproveTechnicalCopy(unknownInspect, PAIRED_FP)
        assertTrue(unknownTech.networkCheck.contains("proxy", ignoreCase = true))
        assertEquals("198.51.100.0/24", unknownTech.networkAddress)
        assertEquals(LOGIN_ID, unknownTech.requestId)
        assertTrue(unknownTech.serverIdentityStatus.startsWith("Verified"))

        val skewedReceivedMs = 9_000_000_000_000L
        assertEquals(170L, resolveWebQrRemainingSeconds(homeInspect, skewedReceivedMs, skewedReceivedMs))
        assertEquals(140L, resolveWebQrRemainingSeconds(homeInspect, skewedReceivedMs, skewedReceivedMs + 30_000L))
        assertEquals("2:20 left", formatWebQrCountdown(140L))
        assertEquals("Expired", formatWebQrCountdown(0L))
        assertEquals("Now", formatWebQrRelativeWhen(homeInspect, skewedReceivedMs, skewedReceivedMs + 20_000L))
        assertEquals("1 minute ago", formatWebQrRelativeWhen(homeInspect, skewedReceivedMs, skewedReceivedMs + 50_000L))
        assertEquals(
            "Now, from your home network",
            formatWebQrWhenAndWhere(homeInspect, skewedReceivedMs, skewedReceivedMs + 10_000L),
        )
        assertEquals(
            "Now, from outside your home",
            formatWebQrWhenAndWhere(unknownInspect, skewedReceivedMs, skewedReceivedMs + 10_000L),
        )
    }

    @Test
    fun signApproveSurfaceContainsZeroBannedJargonOutsideTechnicalDetails() {
        val repoRoot = locateRepoRoot()
        val sheetSrc = File(
            repoRoot,
            "clients/mobile/composeApp/src/commonMain/kotlin/dev/aura/mobile/ui/screens/LinkWebSessionSheet.kt",
        ).readText()
        val sheetOutsideTechnical = sheetSrc.substringBefore("private fun SignApproveTechnicalDetails")
        val stateSrc = File(
            repoRoot,
            "clients/mobile/composeApp/src/commonMain/kotlin/dev/aura/mobile/ui/state/WebSessionState.kt",
        ).readText()
        val stateOutsideTechnical = stateSrc.substringBefore("fun resolveSignApproveTechnicalCopy")
        val controllerSrc = File(
            repoRoot,
            "clients/mobile/composeApp/src/commonMain/kotlin/dev/aura/mobile/ui/state/AuraAppController.kt",
        ).readText()
        val controllerWebQrSection = controllerSrc
            .substringAfter("fun openLinkWebSessionSheet")
            .substringBefore("fun refreshWebSessions")

        val bannedRegexes = listOf(
            Regex("""\bsession\b""", RegexOption.IGNORE_CASE),
            Regex("""\bcookie\b""", RegexOption.IGNORE_CASE),
            Regex("""\btoken\b""", RegexOption.IGNORE_CASE),
            Regex("""\bpasskey\b""", RegexOption.IGNORE_CASE),
            Regex("""\bcli\b""", RegexOption.IGNORE_CASE),
            Regex("""\bstation\b""", RegexOption.IGNORE_CASE),
            Regex("""\bhttponly\b""", RegexOption.IGNORE_CASE),
        )

        val stringLiteralRegex = Regex(""""([^"\\]*(?:\\.[^"\\]*)*)"""")
        val auditedTexts = buildList {
            for (src in listOf(sheetOutsideTechnical, stateOutsideTechnical, controllerWebQrSection)) {
                for (m in stringLiteralRegex.findAll(src)) {
                    add(m.groupValues[1])
                }
            }
            for (step in LinkWebSessionStep.entries) {
                val hdr = resolveSignApproveHeaderCopy(step)
                add(hdr.title)
                hdr.subtitle?.let { add(it) }
                val out = resolveSignApproveOutcomeCopy(
                    step = step,
                    inspected = WebQrLoginInspectResponse(
                        loginId = LOGIN_ID,
                        browserLabel = "Chrome on Linux",
                        whereKind = "outside",
                    ),
                    error = null,
                )
                add(out.title)
                add(out.detail)
                add(out.primaryLabel)
                out.secondaryLabel?.let { add(it) }
            }
            for (stay in listOf(true, false)) {
                val sc = resolveSignApproveStayCopy(stay)
                add(sc.title)
                add(sc.subtitle)
            }
            for (where in listOf("home", "outside", "unknown")) {
                val resp = WebQrLoginInspectResponse(loginId = LOGIN_ID, whereKind = where)
                add(resp.displayBrowserLabel)
                add(resp.plainWhereLabel)
                add(formatWebQrWhenAndWhere(resp, 1000L, 1000L))
            }
        }

        val violations = mutableListOf<String>()
        for (text in auditedTexts) {
            for (re in bannedRegexes) {
                if (re.containsMatchIn(text)) {
                    violations += "Forbidden term (${re.pattern}) in SignApprove copy: \"$text\""
                }
            }
        }
        assertEquals(emptyList(), violations, violations.joinToString("\n"))
    }

    @Test
    fun webSessionsListSurgicalSignOutAndSignOutAll() = runTest(UnconfinedTestDispatcher()) {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        val liveSessions = mutableListOf(
            """{"session_id":"ws_chrome","device_id":"dev_web_1","browser_label":"Chrome on macOS","client_ip_prefix":"192.168.1.0/24","login_method":"passkey","stay":true,"passkey_enrolled":true,"created_at":"2026-12-21T10:00:00Z","last_seen_at":"2026-12-21T16:00:00Z","expires_at":"2026-12-28T10:00:00Z","is_current":false}""",
            """{"session_id":"ws_firefox","device_id":"dev_web_2","browser_label":"Firefox on Linux","client_ip_prefix":"10.0.0.0/24","login_method":"browser","stay":false,"passkey_enrolled":false,"created_at":"2026-12-21T11:00:00Z","last_seen_at":"2026-12-21T15:00:00Z","expires_at":"2026-12-28T11:00:00Z","is_current":false}""",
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
        assertEquals("Browser Sign-In", controller.state.value.webSessions.sessions[1].loginMethodLabel)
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
