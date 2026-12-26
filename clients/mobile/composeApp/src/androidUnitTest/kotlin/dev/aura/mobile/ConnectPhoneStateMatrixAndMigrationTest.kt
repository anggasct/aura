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
import dev.aura.mobile.protocol.ApprovalCardView
import dev.aura.mobile.protocol.ClarificationView
import dev.aura.mobile.protocol.SessionSummary
import dev.aura.mobile.protocol.TurnEvent
import dev.aura.mobile.relay.MuxCodec
import dev.aura.mobile.relay.MuxFrame
import dev.aura.mobile.relay.MuxFrameTransport
import dev.aura.mobile.relay.MuxOpenHttpPayload
import dev.aura.mobile.relay.RelayDaemonOfflineException
import dev.aura.mobile.relay.RelayHttpClientEngine
import dev.aura.mobile.relay.RelayMuxConstants
import dev.aura.mobile.relay.RelayMuxSession
import dev.aura.mobile.relay.RelayProtocol
import dev.aura.mobile.relay.RelayRouteConfig
import dev.aura.mobile.relay.RelayTransportManager
import dev.aura.mobile.relay.RelayWireDialer
import dev.aura.mobile.relay.toRelayRouteConfig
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
import dev.aura.mobile.ui.state.PairingProblem
import dev.aura.mobile.ui.state.PairingProblemAction
import dev.aura.mobile.ui.state.parseRfc3339EpochMs
import dev.aura.mobile.ui.state.resolvePairingProblemCopy
import io.ktor.client.engine.mock.MockEngine
import io.ktor.client.engine.mock.MockEngineConfig
import io.ktor.client.engine.mock.respond
import io.ktor.http.ContentType
import io.ktor.http.HttpHeaders
import io.ktor.http.HttpStatusCode
import io.ktor.http.headersOf
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.UnconfinedTestDispatcher
import kotlinx.coroutines.test.advanceTimeBy
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import org.bouncycastle.crypto.generators.Ed25519KeyPairGenerator
import org.bouncycastle.crypto.params.Ed25519KeyGenerationParameters
import org.bouncycastle.crypto.params.Ed25519PrivateKeyParameters
import org.bouncycastle.crypto.params.Ed25519PublicKeyParameters
import org.bouncycastle.crypto.signers.Ed25519Signer
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.io.File
import java.security.SecureRandom
import java.util.concurrent.atomic.AtomicInteger

@OptIn(ExperimentalCoroutinesApi::class)
class ConnectPhoneStateMatrixAndMigrationTest {

    private data class TestServerIdentity(
        val priv: Ed25519PrivateKeyParameters,
        val pub: ByteArray,
        val fingerprint: String,
        val routeId: String,
        val rpkRaw: ByteArray,
        val rpkB64Url: String,
        val rpkB64Std: String,
        val bindingSigB64: String,
    )

    private fun generateTestServerIdentity(): TestServerIdentity {
        val kpg = Ed25519KeyPairGenerator()
        kpg.init(Ed25519KeyGenerationParameters(SecureRandom()))
        val kp = kpg.generateKeyPair()
        val priv = kp.private as Ed25519PrivateKeyParameters
        val pub = (kp.public as Ed25519PublicKeyParameters).encoded
        val fp = AuraCrypto.computeFingerprint(pub)
        val routeId = RelayProtocol.deriveRouteId(pub)
        val rpkPair = PlatformCrypto.x25519GenerateKeyPair()
        val rpkRaw = rpkPair.second
        val bindMsg = RelayProtocol.buildX25519BindingMessage(routeId, rpkRaw)
        val signer = Ed25519Signer().apply {
            init(true, priv)
            update(bindMsg, 0, bindMsg.size)
        }
        val bindSig = signer.generateSignature()
        return TestServerIdentity(
            priv = priv,
            pub = pub,
            fingerprint = fp,
            routeId = routeId,
            rpkRaw = rpkRaw,
            rpkB64Url = PlatformCrypto.base64UrlEncode(rpkRaw),
            rpkB64Std = PlatformCrypto.base64Encode(rpkRaw),
            bindingSigB64 = PlatformCrypto.base64Encode(bindSig),
        )
    }

    private fun signIdentityJson(
        id: TestServerIdentity,
        nonce: String,
        originUrl: String,
    ): String {
        val msg = AuraCrypto.buildIdentityChallengeMessage(nonce, originUrl)
        val signer = Ed25519Signer().apply {
            init(true, id.priv)
            update(msg, 0, msg.size)
        }
        val sigB64 = PlatformCrypto.base64Encode(signer.generateSignature())
        return """{"protocol_version":1,"fingerprint":"${id.fingerprint}","public_key_ed25519":"${PlatformCrypto.base64Encode(id.pub)}","public_base_url":"$originUrl","nonce":"$nonce","signature":"$sigB64","api_level":2,"relay_route_id":"${id.routeId}","relay_static_x25519_b64":"${id.rpkB64Std}","relay_binding_signature_b64":"${id.bindingSigB64}"}"""
    }

    private fun locateRepoRoot(): File {
        var dir: File? = File(System.getProperty("user.dir") ?: ".").canonicalFile
        repeat(8) {
            if (dir != null && File(dir, "go.mod").isFile) return dir!!
            dir = dir?.parentFile
        }
        error("Unable to locate repo root")
    }

    @Test
    fun allPhoneStateMatrixRowsRenderExpectedCopyAndActions() {
        val problems = listOf(
            PairingProblem.CodeExpired to Pair("This code is too old", "Scan again"),
            PairingProblem.CodeAlreadyUsed to Pair("Another device used this code", "Scan the new code"),
            PairingProblem.NotAuraCode to Pair("This isn't an Aura code", "Scan again"),
            PairingProblem.CameraNotAllowed to Pair("Aura needs the camera to scan", "Open settings"),
            PairingProblem.ComputerOffline("home-server") to Pair("Aura on home-server is offline", "Try again"),
            PairingProblem.RelayNotReachable to Pair("Can't reach the connection service", "Try again"),
            PairingProblem.IdentityMismatch to Pair("This is not the Aura from the code. Nothing was sent.", "Scan again"),
            PairingProblem.RejectedOnComputer to Pair("This phone was not connected", "Scan again"),
            PairingProblem.NobodyAnswered to Pair("Nobody answered on your computer", "Scan again"),
            PairingProblem.NoAuraYet to Pair("Aura lives on a computer", "Send myself the link"),
            PairingProblem.AppTooOld("https://aura-relay.kirana.dev/p") to Pair("Update Aura on this phone, then scan again", "Update"),
            PairingProblem.DisconnectedLater("home-server") to Pair("This phone is no longer connected to home-server", "Scan a new code"),
        )
        for ((problem, expected) in problems) {
            val copy = resolvePairingProblemCopy(problem)
            assertEquals("Title mismatch for $problem", expected.first, copy.title)
            assertEquals("Primary action mismatch for $problem", expected.second, copy.primaryLabel)
            assertTrue("Body must be non-blank for $problem", copy.body.isNotBlank())
        }
        val cameraCopy = resolvePairingProblemCopy(PairingProblem.CameraNotAllowed)
        assertEquals("Paste a link instead", cameraCopy.secondaryLabel)
        assertEquals(PairingProblemAction.PASTE_LINK, cameraCopy.secondaryAction)

        val appOldCopy = resolvePairingProblemCopy(PairingProblem.AppTooOld("https://aura-relay.kirana.dev/p"))
        assertEquals(PairingProblemAction.OPEN_UPDATE_URL, appOldCopy.primaryAction)
    }

    @Test
    fun pairingWizardScreensContainZeroForbiddenWords() {
        val forbidden = listOf(
            "pairing uri",
            "endpoint",
            "token",
            "fingerprint",
            "capability",
            "node",
            "server pin",
        )
        val repoRoot = locateRepoRoot()
        val onboardingSrc = File(
            repoRoot,
            "clients/mobile/composeApp/src/commonMain/kotlin/dev/aura/mobile/ui/screens/OnboardingScreen.kt",
        ).readText()
        val pairingStateSrc = File(
            repoRoot,
            "clients/mobile/composeApp/src/commonMain/kotlin/dev/aura/mobile/ui/state/PairingState.kt",
        ).readText()
        val rootSrc = File(
            repoRoot,
            "clients/mobile/composeApp/src/commonMain/kotlin/dev/aura/mobile/ui/screens/AuraAppRoot.kt",
        ).readText()
        val revokedSection = rootSrc.substringAfter("private fun SignedOutRevokedScreen").substringBefore("\n@Composable")

        val stringLiteralRegex = Regex(""""([^"\\]*(?:\\.[^"\\]*)*)"""")
        val allTextToAudit = buildList {
            for (src in listOf(onboardingSrc, pairingStateSrc, revokedSection)) {
                for (m in stringLiteralRegex.findAll(src)) {
                    add(m.groupValues[1])
                }
            }
            val matrixProblems = listOf(
                PairingProblem.CodeExpired,
                PairingProblem.CodeAlreadyUsed,
                PairingProblem.NotAuraCode,
                PairingProblem.CameraNotAllowed,
                PairingProblem.ComputerOffline("home-server"),
                PairingProblem.RelayNotReachable,
                PairingProblem.IdentityMismatch,
                PairingProblem.RejectedOnComputer,
                PairingProblem.NobodyAnswered,
                PairingProblem.NoAuraYet,
                PairingProblem.AppTooOld("https://aura-relay.kirana.dev/p"),
                PairingProblem.DisconnectedLater("home-server"),
            )
            for (p in matrixProblems) {
                val c = resolvePairingProblemCopy(p)
                add(c.title)
                add(c.body)
                add(c.primaryLabel)
                c.secondaryLabel?.let { add(it) }
            }
        }

        for (literal in allTextToAudit) {
            val lower = literal.lowercase()
            for (word in forbidden) {
                assertFalse(
                    "Forbidden word '$word' found in pairing UI text: \"$literal\"",
                    lower.contains(word),
                )
            }
        }

        val waitStepSection = onboardingSrc
            .substringAfter("private fun PairingWaitStep")
            .substringBefore("private fun PairingDoneNotificationsStep")
        assertFalse(
            "Wait step must not contain 'encrypted relay'",
            waitStepSection.lowercase().contains("encrypted relay"),
        )
    }

    @Test
    fun controllerMapsAllPairingErrorRowsAndPreservesServerNameOnRevoke() = runTest(UnconfinedTestDispatcher()) {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        val jsonHeaders = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString())
        val id = generateTestServerIdentity()
        val baseUrl = "https://aura.example.com"
        val pairLink = "https://aura-relay.kirana.dev/p#v=1&url=https%3A%2F%2Faura.example.com&code=abcd2345-efgh6723ijkl4567&fp=${id.fingerprint}&name=home-server"

        var redeemMode = "used"
        var pollMode = "rejected"
        val engine = MockEngine(
            MockEngineConfig().apply {
                this.dispatcher = dispatcher
                addHandler { req ->
                    when (req.url.encodedPath) {
                        "/v1/app/identity" -> {
                            val nonce = req.url.parameters["nonce"].orEmpty()
                            respond(signIdentityJson(id, nonce, baseUrl), HttpStatusCode.OK, jsonHeaders)
                        }
                        "/v1/app/pair/redeem" -> when (redeemMode) {
                            "used" -> respond("""{"error":{"code":"pairing_code_used","message":"used"}}""", HttpStatusCode.Conflict, jsonHeaders)
                            "expired" -> respond("""{"error":{"code":"pairing_code_expired","message":"expired"}}""", HttpStatusCode.Gone, jsonHeaders)
                            "invalid" -> respond("""{"error":{"code":"pairing_code_invalid","message":"invalid"}}""", HttpStatusCode.BadRequest, jsonHeaders)
                            "upgrade" -> respond(
                                """{"error":{"code":"client_upgrade_required","message":"old"},"min_version":"0.5.0","current_version":"0.1.0","platform":"android","download_url":"https://aura-relay.kirana.dev/p"}""",
                                HttpStatusCode.UpgradeRequired,
                                jsonHeaders,
                            )
                            else -> respond(
                                """{"request_id":"req_1","poll_token":"poll_1","expires_at":"2026-12-26T12:10:00Z"}""",
                                HttpStatusCode.Accepted,
                                jsonHeaders,
                            )
                        }
                        "/v1/app/pair/status/req_1" -> when (pollMode) {
                            "rejected" -> respond("""{"request_id":"req_1","state":"rejected"}""", HttpStatusCode.OK, jsonHeaders)
                            "expired" -> respond("""{"request_id":"req_1","state":"expired"}""", HttpStatusCode.OK, jsonHeaders)
                            else -> respond("""{"request_id":"req_1","state":"approved","device_id":"dev_1","credential":"aura_dev_1"}""", HttpStatusCode.OK, jsonHeaders)
                        }
                        else -> respond("""{}""", HttpStatusCode.OK, jsonHeaders)
                    }
                }
            },
        )

        val api = AuraApiClient(engine)
        val creds = FakeCredStore()
        val local = FakeLocalStore()
        val keys = FakeKeyStore()
        val rt = AuraRealtimeClient(api.httpClient)
        lateinit var controller: AuraAppController
        val clientWithHooks = AuraApiClient(
            engine = engine,
            onClientUpgradeRequired = { controller.handleClientUpgradeRequired(it) },
            onDeviceRevoked = { controller.handleRevoked() },
        )
        controller = AuraAppController(
            scope = backgroundScope,
            api = clientWithHooks,
            realtime = rt,
            localStore = local,
            credentialStore = creds,
            pairingCoordinator = PairingCoordinator(clientWithHooks, keys, creds, nowMs = { testScheduler.currentTime }),
            outboxCoordinator = OutboxCoordinator(clientWithHooks, local, creds) { testScheduler.currentTime },
            approvalCoordinator = ApprovalCoordinator(clientWithHooks, keys, creds, local),
            revocationCoordinator = RevocationCoordinator(rt, local, creds, keys),
            nowMs = { testScheduler.currentTime },
        )
        controller.start()
        runCurrent()

        controller.setPairingCameraDenied()
        runCurrent()
        assertEquals(PairingProblem.CameraNotAllowed, controller.state.value.pairingProblem)

        controller.clearPairingCameraDenied()
        runCurrent()
        assertNull(controller.state.value.pairingProblem)

        controller.verifyPairingUri("https://evil.example/p#v=1")
        runCurrent()
        assertEquals(PairingProblem.NotAuraCode, controller.state.value.pairingProblem)

        redeemMode = "used"
        controller.verifyPairingUri(pairLink)
        runCurrent()
        assertEquals(PairingProblem.CodeAlreadyUsed, controller.state.value.pairingProblem)

        redeemMode = "expired"
        controller.verifyPairingUri(pairLink)
        runCurrent()
        assertEquals(PairingProblem.CodeExpired, controller.state.value.pairingProblem)

        redeemMode = "invalid"
        controller.verifyPairingUri(pairLink)
        runCurrent()
        assertEquals(PairingProblem.NotAuraCode, controller.state.value.pairingProblem)

        redeemMode = "upgrade"
        controller.verifyPairingUri(pairLink)
        runCurrent()
        assertEquals(PairingProblem.AppTooOld("https://aura-relay.kirana.dev/p"), controller.state.value.pairingProblem)

        redeemMode = "ok"
        pollMode = "rejected"
        controller.verifyPairingUri(pairLink)
        runCurrent()
        assertEquals(PairingProblem.RejectedOnComputer, controller.state.value.pairingProblem)

        pollMode = "expired"
        controller.verifyPairingUri(pairLink)
        runCurrent()
        assertEquals(PairingProblem.NobodyAnswered, controller.state.value.pairingProblem)

        pollMode = "approved"
        controller.verifyPairingUri(pairLink)
        runCurrent()
        assertEquals(3, controller.state.value.onboardingStep)
        assertEquals("home-server", controller.state.value.paired?.serverName)

        controller.handleRevoked()
        runCurrent()
        assertEquals(AppRoute.SIGNED_OUT_REVOKED, controller.state.value.route)
        assertEquals("home-server", controller.state.value.disconnectedServerName)
    }

    @Test
    fun pairingCoordinatorPollsBeyondSixMinutesUntilExpiresAtAndRecoversFromOffline4404() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val jsonHeaders = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString())
        val id = generateTestServerIdentity()
        val baseUrl = "https://aura.example.com"
        val startMs = requireNotNull(parseRfc3339EpochMs("2026-12-26T12:00:00Z"))
        val expiresIso = "2026-12-26T12:10:00Z"
        val polls = AtomicInteger(0)

        val engine = MockEngine(
            MockEngineConfig().apply {
                this.dispatcher = dispatcher
                addHandler { req ->
                    when (req.url.encodedPath) {
                        "/v1/app/identity" -> {
                            val nonce = req.url.parameters["nonce"].orEmpty()
                            respond(signIdentityJson(id, nonce, baseUrl), HttpStatusCode.OK, jsonHeaders)
                        }
                        "/v1/app/pair/redeem" -> respond(
                            """{"request_id":"req_long","poll_token":"poll_long","expires_at":"$expiresIso"}""",
                            HttpStatusCode.Accepted,
                            jsonHeaders,
                        )
                        "/v1/app/pair/status/req_long" -> {
                            val n = polls.incrementAndGet()
                            when {
                                n == 3 -> throw RelayDaemonOfflineException()
                                n <= 220 -> respond("""{"request_id":"req_long","state":"pending"}""", HttpStatusCode.OK, jsonHeaders)
                                else -> respond("""{"request_id":"req_long","state":"approved","device_id":"dev_long","credential":"aura_dev_long"}""", HttpStatusCode.OK, jsonHeaders)
                            }
                        }
                        else -> respond("""{}""", HttpStatusCode.OK, jsonHeaders)
                    }
                }
            },
        )

        val api = AuraApiClient(engine)
        val coordinator = PairingCoordinator(
            api = api,
            hardwareKeyStore = FakeKeyStore(),
            credentialStore = FakeCredStore(),
            nowMs = { startMs + testScheduler.currentTime },
        )
        val verified = coordinator.verifyServerFromUri(
            "aura://pair?v=1&url=https%3A%2F%2Faura.example.com&code=abcd2345-efgh6723ijkl4567&fp=${id.fingerprint}",
        )
        val pending = coordinator.redeem(verified, "Pixel 9", "android")

        var sawOffline = false
        var recovered = false
        val outcome = coordinator.pollUntilSettled(
            pending = pending,
            intervalMs = 2_000L,
            onTransientError = { err -> if (err is RelayDaemonOfflineException) sawOffline = true },
            onRecoveredFromError = { if (sawOffline) recovered = true },
        )
        assertTrue(sawOffline)
        assertTrue(recovered)
        assertTrue("Expected approved after 221 polls (440s > 6m), got $outcome", outcome is PairPollOutcome.Approved)
        assertTrue("Expected > 180 polls, got ${polls.get()}", polls.get() > 180)
    }

    @Test
    fun movingRelayAddressVerifiesIdentityThroughNewHostAndRefusesDifferentIdentity() = runTest {
        val serverA = generateTestServerIdentity()
        val serverB = generateTestServerIdentity()
        val oldRelay = "wss://old-relay.example"
        val newGoodRelay = "wss://new-relay.example"
        val newEvilRelay = "wss://evil-relay.example"

        var relayStatusUrl = newGoodRelay
        val dialedRelayUrls = mutableListOf<String>()

        val directEngine = MockEngine { req ->
            if (req.url.encodedPath == "/v1/app/relay/status") {
                respond(
                    content = """{"enabled":true,"state":"connected","mode":"official","relay_url":"$relayStatusUrl","official_url":"$relayStatusUrl","route_id":"${serverA.routeId}"}""",
                    status = HttpStatusCode.OK,
                    headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                )
            } else {
                respond("not found", HttpStatusCode.NotFound)
            }
        }

        val fakeDialer = object : RelayWireDialer {
            override suspend fun dial(route: RelayRouteConfig, scope: CoroutineScope): RelayMuxSession {
                dialedRelayUrls += route.relayUrl
                val transport = FakeHttpIdentityMuxTransport(
                    responder = { path ->
                        val nonce = path.substringAfter("nonce=").substringBefore("&")
                        val origin = RelayProtocol.relaySyntheticOrigin(serverA.routeId)
                        when (route.relayUrl) {
                            newGoodRelay -> signIdentityJson(serverA, nonce, origin)
                            newEvilRelay -> signIdentityJson(serverB, nonce, origin)
                            else -> error("unexpected relayUrl ${route.relayUrl}")
                        }
                    },
                )
                return RelayMuxSession(transport, scope).also { it.start() }
            }
        }

        val relayManager = RelayTransportManager(dialer = fakeDialer, isCryptoSupported = { true })
        val credStore = FakeCredStore()
        val initial = PairedDeviceState(
            baseUrl = "https://aura.example.com",
            serverFingerprint = serverA.fingerprint,
            deviceId = "dev_1",
            credential = "aura_dev_1",
            deviceName = "Pixel",
            publicKeyAlg = "ecdsa_p256",
            relayUrl = oldRelay,
            relayRouteId = serverA.routeId,
            relayStaticPubKeyB64 = serverA.rpkB64Std,
            serverName = "home-server",
        )
        credStore.save(initial)

        val api = AuraApiClient(directEngine)
        val coordinator = PairingCoordinator(
            api = api,
            hardwareKeyStore = FakeKeyStore(),
            credentialStore = credStore,
            relayManager = relayManager,
            isCryptoSupported = { true },
        )

        val migrated = coordinator.checkAndMigrateRelayAddress(initial)
        assertNotNull("Expected valid moving address to migrate", migrated)
        assertEquals(newGoodRelay, migrated?.relayUrl)
        assertEquals(newGoodRelay, credStore.load()?.relayUrl)
        assertTrue(newGoodRelay in dialedRelayUrls)
        assertEquals(newGoodRelay, relayManager.resolveRouteForHost("aura.example.com")?.relayUrl)

        relayStatusUrl = newEvilRelay
        val rejected = coordinator.checkAndMigrateRelayAddress(requireNotNull(migrated))
        assertNull("Expected differing server identity on new relay to be refused", rejected)
        assertEquals(newGoodRelay, credStore.load()?.relayUrl)
        assertEquals(newGoodRelay, relayManager.resolveRouteForHost("aura.example.com")?.relayUrl)

        relayManager.close()
        api.close()
    }

    @Test
    fun movingRelayAddressEvictsOldActiveSessionAndNextRequestDialsNewRelay() = runTest {
        val serverA = generateTestServerIdentity()
        val oldRelay = "wss://old-relay.example"
        val newGoodRelay = "wss://new-relay.example"
        val syntheticOrigin = RelayProtocol.relaySyntheticOrigin(serverA.routeId)

        val dialedRelayUrls = mutableListOf<String>()
        val requestRelayUrls = mutableListOf<String>()
        val transportClosedFlags = mutableMapOf<String, Boolean>()

        val directEngine = MockEngine { req ->
            if (req.url.encodedPath == "/v1/app/relay/status") {
                respond(
                    content = """{"enabled":true,"state":"connected","mode":"official","relay_url":"$newGoodRelay","official_url":"$newGoodRelay","route_id":"${serverA.routeId}"}""",
                    status = HttpStatusCode.OK,
                    headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
                )
            } else {
                respond("not found", HttpStatusCode.NotFound)
            }
        }

        val fakeDialer = object : RelayWireDialer {
            override suspend fun dial(route: RelayRouteConfig, scope: CoroutineScope): RelayMuxSession {
                dialedRelayUrls += route.relayUrl
                val transport = FakeHttpIdentityMuxTransport(
                    responder = { path ->
                        requestRelayUrls += route.relayUrl
                        val nonce = path.substringAfter("nonce=").substringBefore("&")
                        signIdentityJson(serverA, nonce, syntheticOrigin)
                    },
                    onClosed = { transportClosedFlags[route.relayUrl] = true },
                )
                return RelayMuxSession(transport, scope).also { it.start() }
            }
        }

        val relayManager = RelayTransportManager(dialer = fakeDialer, isCryptoSupported = { true })
        val relayEngine = RelayHttpClientEngine(directDelegate = directEngine, relayManager = relayManager)
        val relayApi = AuraApiClient(relayEngine)
        val credStore = FakeCredStore()
        val initial = PairedDeviceState(
            baseUrl = syntheticOrigin,
            serverFingerprint = serverA.fingerprint,
            deviceId = "dev_1",
            credential = "aura_dev_1",
            deviceName = "Pixel",
            publicKeyAlg = "ecdsa_p256",
            relayUrl = oldRelay,
            relayRouteId = serverA.routeId,
            relayStaticPubKeyB64 = serverA.rpkB64Std,
            serverName = "home-server",
        )
        credStore.save(initial)
        relayManager.setPersistentRoute(initial.toRelayRouteConfig())

        val initialSession = relayManager.getOrConnectSession(requireNotNull(initial.toRelayRouteConfig()))
        val oldNonce = AuraCrypto.generateChallengeNonceHex(16)
        relayApi.getIdentity(syntheticOrigin, oldNonce)
        assertEquals(listOf(oldRelay), dialedRelayUrls)
        assertEquals(listOf(oldRelay), requestRelayUrls)
        assertFalse(initialSession.isClosed)

        val directApi = AuraApiClient(directEngine)
        val coordinator = PairingCoordinator(
            api = directApi,
            hardwareKeyStore = FakeKeyStore(),
            credentialStore = credStore,
            relayManager = relayManager,
            isCryptoSupported = { true },
        )

        val migrated = coordinator.checkAndMigrateRelayAddress(initial)
        assertEquals(newGoodRelay, migrated?.relayUrl)
        assertTrue("Expected old active RelayMuxSession to close on migration", initialSession.isClosed)
        assertTrue("Expected old relay transport to close on migration", transportClosedFlags[oldRelay] == true)

        val newNonce = AuraCrypto.generateChallengeNonceHex(16)
        val proof = relayApi.getIdentity(syntheticOrigin, newNonce)
        AuraCrypto.verifyIdentityProof(
            proof = proof,
            expectedNonceHex = newNonce,
            expectedFingerprint = serverA.fingerprint,
            expectedBaseUrl = syntheticOrigin,
            expectedRelayRouteId = serverA.routeId,
            expectedRelayStaticPubKeyB64Url = serverA.rpkB64Url,
        )
        assertEquals(listOf(oldRelay, newGoodRelay, newGoodRelay), requestRelayUrls)
        assertEquals(newGoodRelay, dialedRelayUrls.last())

        relayApi.close()
        directApi.close()
        relayManager.close()
    }

    private class FakeHttpIdentityMuxTransport(
        private val responder: (path: String) -> String,
        private val onClosed: () -> Unit = {},
    ) : MuxFrameTransport {
        private val incoming = kotlinx.coroutines.channels.Channel<ByteArray>(kotlinx.coroutines.channels.Channel.UNLIMITED)

        override suspend fun readFrame(): ByteArray = incoming.receive()

        override suspend fun writeFrame(frame: ByteArray) {
            val decoded = MuxCodec.decodeFrame(frame)
            if (decoded.type == RelayMuxConstants.FRAME_OPEN_HTTP) {
                val req = dev.aura.mobile.protocol.AuraWireJson.decodeFromString(
                    MuxOpenHttpPayload.serializer(),
                    decoded.payload.decodeToString(),
                )
                val bodyBytes = responder(req.path).encodeToByteArray()
                val headJson = """{"status":200,"headers":{"Content-Type":["application/json"]}}""".encodeToByteArray()
                incoming.send(
                    MuxCodec.encodeFrame(
                        MuxFrame(
                            type = RelayMuxConstants.FRAME_HTTP_RESP_HEAD,
                            streamId = decoded.streamId,
                            payload = headJson,
                        ),
                    ),
                )
                incoming.send(
                    MuxCodec.encodeFrame(
                        MuxFrame(
                            type = RelayMuxConstants.FRAME_STREAM_DATA,
                            flags = RelayMuxConstants.FLAG_EOF,
                            streamId = decoded.streamId,
                            payload = bodyBytes,
                        ),
                    ),
                )
            }
        }

        override suspend fun close() {
            onClosed()
            incoming.close()
        }
    }

    private class FakeKeyStore : HardwareKeyStore {
        override suspend fun ensureUnlockKeyPair(): DevicePublicKey =
            DevicePublicKey("ecdsa_p256", "BEBkftPV3zvjUuI0oiqndHieQffXL5C8Fh3ItAuxbeRNMwtjjMQCQSXdOnt4qvsKTvXp6C1f0xa8Xy8v/lWsBAA=")
        override suspend fun signApprovalUnlock(canonicalMessage: ByteArray, promptTitle: String, promptSubtitle: String): UnlockSignature =
            UnlockSignature("asn1_der", "MEQCIA==")
        override suspend fun deleteUnlockKey() {}
    }

    private class FakeCredStore : SecureCredentialStore {
        private var state: PairedDeviceState? = null
        override suspend fun load(): PairedDeviceState? = state
        override suspend fun save(state: PairedDeviceState) { this.state = state }
        override suspend fun updateCursor(hubEpoch: String, lastWsSeq: Long) { state = state?.copy(hubEpoch = hubEpoch, lastWsSeq = lastWsSeq) }
        override suspend fun updatePreferences(appLockEnabled: Boolean?, palette: AuraPalette?, themeMode: AuraThemeMode?, quietHoursEnabled: Boolean?) {}
        override suspend fun wipeAll() { state = null }
    }

    private class FakeLocalStore : AuraLocalStore {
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
}
