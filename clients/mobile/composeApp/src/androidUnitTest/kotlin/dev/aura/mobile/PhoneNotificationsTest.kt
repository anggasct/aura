package dev.aura.mobile

import dev.aura.mobile.crypto.PlatformCrypto
import dev.aura.mobile.crypto.PushDeliveryDeduper
import dev.aura.mobile.crypto.WebPushCrypto
import dev.aura.mobile.domain.ApprovalCoordinator
import dev.aura.mobile.domain.OutboxCoordinator
import dev.aura.mobile.domain.PairingCoordinator
import dev.aura.mobile.domain.PlatformPushBridge
import dev.aura.mobile.domain.PushCopy
import dev.aura.mobile.domain.PushDisplaySpec
import dev.aura.mobile.domain.PushHandleOutcome
import dev.aura.mobile.domain.PushMessageProcessor
import dev.aura.mobile.domain.PushNotificationChannel
import dev.aura.mobile.domain.PushNotificationsCoordinator
import dev.aura.mobile.domain.PushRegistrationResult
import dev.aura.mobile.domain.PushUiStatus
import dev.aura.mobile.domain.RevocationCoordinator
import dev.aura.mobile.domain.UnifiedPushDistributorInfo
import dev.aura.mobile.domain.UnifiedPushEndpointResult
import dev.aura.mobile.domain.parseServerQuietHoursSnapshot
import dev.aura.mobile.network.AuraApiClient
import dev.aura.mobile.network.AuraRealtimeClient
import dev.aura.mobile.network.RealtimeEvent
import dev.aura.mobile.protocol.ApprovalCardView
import dev.aura.mobile.protocol.AuraWireJson
import dev.aura.mobile.protocol.ClarificationView
import dev.aura.mobile.protocol.ConfigDocumentResponse
import dev.aura.mobile.protocol.ConfigProvenanceEntry
import dev.aura.mobile.protocol.EncryptedPushPayload
import dev.aura.mobile.protocol.HubFrame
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
import dev.aura.mobile.ui.state.AppRoute
import dev.aura.mobile.ui.state.AuraAppController
import dev.aura.mobile.ui.state.PushTestPhase
import io.ktor.client.engine.mock.MockEngine
import io.ktor.client.engine.mock.MockEngineConfig
import io.ktor.client.engine.mock.respond
import io.ktor.http.ContentType
import io.ktor.http.HttpHeaders
import io.ktor.http.HttpMethod
import io.ktor.http.HttpStatusCode
import io.ktor.http.content.TextContent
import io.ktor.http.headersOf
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.UnconfinedTestDispatcher
import kotlinx.coroutines.test.advanceTimeBy
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.booleanOrNull
import kotlinx.serialization.json.jsonArray
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import java.io.File
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertIs
import kotlin.test.assertNotEquals
import kotlin.test.assertNotNull
import kotlin.test.assertNull
import kotlin.test.assertTrue

@OptIn(ExperimentalCoroutinesApi::class)
class PhoneNotificationsTest {

    private fun locateRepoRoot(): File {
        var cur = File(System.getProperty("user.dir") ?: ".").canonicalFile
        repeat(8) {
            if (File(cur, "testdata/push_vectors.json").isFile) {
                return cur
            }
            cur = cur.parentFile ?: return@repeat
        }
        error("Unable to locate testdata/push_vectors.json from ${System.getProperty("user.dir")}")
    }

    @Test
    fun rfc8291AppendixAAndSharedGoKotlinVectorsDecryptAndRejectEveryTamperedByte() {
        val repoRoot = locateRepoRoot()
        val raw = File(repoRoot, "testdata/push_vectors.json").readText()
        val root = Json.parseToJsonElement(raw).jsonObject

        val appendixA = root["rfc8291_appendix_a"]!!.jsonObject
        val uaPriv = PlatformCrypto.base64UrlDecode(appendixA["ua_private_b64url"]!!.jsonPrimitive.content)
        val authSecret = PlatformCrypto.base64UrlDecode(appendixA["auth_secret_b64url"]!!.jsonPrimitive.content)
        val ciphertext = PlatformCrypto.base64UrlDecode(appendixA["ciphertext_b64url"]!!.jsonPrimitive.content)
        val expectedPlain = appendixA["plaintext_utf8"]!!.jsonPrimitive.content

        val decryptedA = WebPushCrypto.decrypt(uaPriv, authSecret, ciphertext)
        assertNotNull(decryptedA)
        assertEquals(expectedPlain, decryptedA.decodeToString())

        val asPriv = PlatformCrypto.base64UrlDecode(appendixA["as_private_b64url"]!!.jsonPrimitive.content)
        val salt = PlatformCrypto.base64UrlDecode(appendixA["salt_b64url"]!!.jsonPrimitive.content)
        val uaPub = PlatformCrypto.base64UrlDecode(appendixA["ua_public_b64url"]!!.jsonPrimitive.content)
        val reEncryptedA = WebPushCrypto.encryptDeterministicForTest(
            uaPublicKey65 = uaPub,
            authSecret16 = authSecret,
            plaintext = expectedPlain.encodeToByteArray(),
            asPrivateKey32 = asPriv,
            salt16 = salt,
            recordSize = 4096L,
        )
        assertEquals(appendixA["ciphertext_b64url"]!!.jsonPrimitive.content, PlatformCrypto.base64UrlEncode(reEncryptedA))

        for (i in ciphertext.indices) {
            if (i in 16..19) continue
            val tampered = ciphertext.copyOf()
            tampered[i] = (tampered[i].toInt() xor 0x01).toByte()
            assertNull(
                WebPushCrypto.decrypt(uaPriv, authSecret, tampered),
                "Expected decryption failure when flipping byte $i",
            )
        }
        assertNull(WebPushCrypto.decrypt(uaPriv, authSecret, ciphertext + byteArrayOf(0x00)))
        val badRsHigh = ciphertext.copyOf().apply { this[16] = 0x80.toByte() }
        assertNull(WebPushCrypto.decrypt(uaPriv, authSecret, badRsHigh))
        val badRsLow = ciphertext.copyOf().apply {
            this[16] = 0; this[17] = 0; this[18] = 0; this[19] = 17
        }
        assertNull(WebPushCrypto.decrypt(uaPriv, authSecret, badRsLow))

        val multiCt = WebPushCrypto.encryptDeterministicForTest(
            uaPublicKey65 = uaPub,
            authSecret16 = authSecret,
            plaintext = "sensitive multi-record approval payload".encodeToByteArray(),
            asPrivateKey32 = asPriv,
            salt16 = salt,
            recordSize = 32L,
        )
        assertEquals("sensitive multi-record approval payload", WebPushCrypto.decrypt(uaPriv, authSecret, multiCt)?.decodeToString())
        for (i in multiCt.indices) {
            val tampered = multiCt.copyOf()
            tampered[i] = (tampered[i].toInt() xor 0x01).toByte()
            assertNull(
                WebPushCrypto.decrypt(uaPriv, authSecret, tampered),
                "Expected multi-record decryption failure when flipping byte $i",
            )
        }

        val vectors = root["aura_payload_vectors"]!!.jsonArray
        assertTrue(vectors.size >= 2)
        for (entry in vectors) {
            val obj = entry.jsonObject
            val vecPriv = obj["ua_private_b64url"]!!.jsonPrimitive.content
            val vecAuth = obj["auth_secret_b64url"]!!.jsonPrimitive.content
            val vecCipherB64 = obj["ciphertext_b64url"]!!.jsonPrimitive.content
            val expectedJson = obj["plaintext_json"]!!.jsonPrimitive.content
            val expectedPayloadObj = obj["payload"]!!.jsonObject

            val cipherRaw = WebPushCrypto.decodeGatewayBody(vecCipherB64)
            assertNotNull(cipherRaw)
            val plain = WebPushCrypto.decrypt(
                PlatformCrypto.base64UrlDecode(vecPriv),
                PlatformCrypto.base64UrlDecode(vecAuth),
                cipherRaw,
            )
            assertNotNull(plain)
            assertEquals(expectedJson, plain.decodeToString())

            val parsed = WebPushCrypto.decryptGatewayPayload(vecPriv, vecAuth, vecCipherB64)
            assertNotNull(parsed)
            assertEquals(expectedPayloadObj["delivery_id"]!!.jsonPrimitive.content, parsed.deliveryId)
            assertEquals(expectedPayloadObj["event"]!!.jsonPrimitive.content, parsed.event)
            assertEquals(expectedPayloadObj["ref"]!!.jsonPrimitive.content, parsed.ref)
            assertEquals(expectedPayloadObj["title"]!!.jsonPrimitive.content, parsed.title)
            assertEquals(expectedPayloadObj["text"]!!.jsonPrimitive.content, parsed.text)
            assertFalse(vecCipherB64.contains(parsed.title))
            if (parsed.text.isNotEmpty()) {
                assertFalse(vecCipherB64.contains(parsed.text))
            }
        }
    }

    @Test
    fun dedupeRingBoundsAt200AndDecryptFailureTriggersReregistration() = runTest {
        val persisted = mutableListOf<String>()
        val deduper = PushDeliveryDeduper(
            capacity = 200,
            loadPersisted = { persisted.toList() },
            savePersisted = {
                persisted.clear()
                persisted.addAll(it)
            },
        )
        val shown = mutableListOf<PushDisplaySpec>()
        val dismissed = mutableListOf<Pair<String?, Int>>()
        val acks = mutableListOf<Pair<String, Boolean>>()
        var reregisterCount = 0

        val keys = WebPushCrypto.generateKeyMaterial()
        val paired = samplePaired().copy(
            pushP256PubKeyB64Url = keys.publicKeyB64Url,
            pushP256PrivKeyB64Url = keys.privateKeyB64Url,
            pushAuthSecretB64Url = keys.authSecretB64Url,
            pushConsentGiven = true,
        )

        val processor = PushMessageProcessor(
            deduper = deduper,
            hasNotificationPermission = { true },
            showNotification = { spec ->
                shown.add(spec)
                true
            },
            cancelNotification = { tag, id -> dismissed.add(tag to id) },
            sendAck = { id, wasShown ->
                acks.add(id to wasShown)
                true
            },
            triggerReregister = { reregisterCount++ },
        )

        val payloadJson = """{"v":1,"delivery_id":"del_dup_1","event":"approval","ref":"tok_1","title":"Aura needs your OK","text":"Run a command","sent_at":"2026-12-26T10:00:00Z"}"""
        val encBody = encryptForPhone(keys.publicKeyB64Url, keys.authSecretB64Url, payloadJson)

        val first = processor.handleGatewayMessage(paired, encBody)
        assertIs<PushHandleOutcome.Shown>(first)
        assertEquals(1, shown.size)
        assertEquals(listOf("del_dup_1" to true), acks)

        val duplicate = processor.handleGatewayMessage(paired, encBody)
        assertEquals(PushHandleOutcome.DuplicateIgnored, duplicate)
        assertEquals(1, shown.size)
        assertEquals(1, acks.size)

        val badOutcome = processor.handleGatewayMessage(paired, "AAAA_invalid_tampered_body")
        assertEquals(PushHandleOutcome.DecryptFailedNeedsReregister, badOutcome)
        assertEquals(1, reregisterCount)
        assertEquals(1, shown.size)
        assertEquals(1, acks.size)

        val resolvedJson = """{"v":1,"delivery_id":"del_res_1","event":"resolved","ref":"tok_1","title":"","text":"","sent_at":"2026-12-26T10:01:00Z"}"""
        val resolvedBody = encryptForPhone(keys.publicKeyB64Url, keys.authSecretB64Url, resolvedJson)
        val resOutcome = processor.handleGatewayMessage(paired, resolvedBody)
        assertIs<PushHandleOutcome.ResolvedDismissed>(resOutcome)
        assertEquals(1, dismissed.size)
        assertEquals(shown[0].tag, dismissed[0].first)
        assertEquals(shown[0].notificationId, dismissed[0].second)
        assertEquals(1, acks.size)

        for (i in 1..205) {
            assertTrue(deduper.markIfNew("ring_$i"))
        }
        assertEquals(200, deduper.size())
        assertEquals(200, persisted.size)
        assertFalse(deduper.contains("del_dup_1"))
        assertFalse(deduper.contains("ring_1"))
        assertTrue(deduper.contains("ring_6"))
        assertTrue(deduper.contains("ring_205"))
    }

    @Test
    fun allNotificationEventTypesDecryptToExpectedDisplayAndRespectPrivateEmptyText() = runTest {
        val keys = WebPushCrypto.generateKeyMaterial()
        val paired = samplePaired().copy(
            pushP256PubKeyB64Url = keys.publicKeyB64Url,
            pushP256PrivKeyB64Url = keys.privateKeyB64Url,
            pushAuthSecretB64Url = keys.authSecretB64Url,
        )
        val displayed = mutableListOf<PushDisplaySpec>()
        val acks = mutableListOf<Pair<String, Boolean>>()
        val processor = PushMessageProcessor(
            deduper = PushDeliveryDeduper(),
            hasNotificationPermission = { true },
            showNotification = { spec ->
                displayed.add(spec)
                true
            },
            cancelNotification = { _, _ -> },
            sendAck = { id, shown ->
                acks.add(id to shown)
                true
            },
            triggerReregister = {},
        )

        data class EventCase(
            val event: String,
            val ref: String,
            val title: String,
            val text: String,
            val channel: PushNotificationChannel,
            val highPriority: Boolean,
        )

        val cases = listOf(
            EventCase("approval", "apr:tool", "Aura needs your OK", "Run a command, in Move nightly backups", PushNotificationChannel.APPROVALS, true),
            EventCase("approval", "apr:device", "Is this your device?", "Pixel 9", PushNotificationChannel.APPROVALS, true),
            EventCase("approval", "apr:buy", "Aura wants to buy something", "Bookstore · \$18.00", PushNotificationChannel.APPROVALS, true),
            EventCase("clarification", "clr:1", "Aura has a question", "Which branch should I deploy?", PushNotificationChannel.APPROVALS, true),
            EventCase("incoming_call", "call:1", "Aura is calling", "Mom", PushNotificationChannel.APPROVALS, true),
            EventCase("turn_completed", "sess:1", "Done: Backups", "Moved 12 snapshots safely.", PushNotificationChannel.TASKS, false),
            EventCase("turn_completed", "work:1", "Changes are ready", "Refactor storage", PushNotificationChannel.TASKS, false),
            EventCase("job_failed", "job:1", "Something didn't work", "Nightly report", PushNotificationChannel.TASKS, false),
            EventCase("proactive_alert", "brief:1", "Your morning brief", "3 meetings today.", PushNotificationChannel.PROACTIVE, false),
            EventCase("reminder", "rem:1", "Reminder", "Pay electric bill", PushNotificationChannel.PROACTIVE, false),
            EventCase("update_failed", "upd:1", "The update didn't work", "Aura went back to the version before", PushNotificationChannel.TASKS, false),
            EventCase("test", "test:1", "It works", "This is how Aura will reach you.", PushNotificationChannel.APPROVALS, true),
            EventCase("turn_completed", "priv:1", "Aura is done", "", PushNotificationChannel.TASKS, false),
        )

        cases.forEachIndexed { idx, tc ->
            val payload = EncryptedPushPayload(
                v = 1,
                deliveryId = "del_case_$idx",
                event = tc.event,
                ref = tc.ref,
                title = tc.title,
                text = tc.text,
                sentAt = "2026-12-26T23:30:00Z",
            )
            val json = AuraWireJson.encodeToString(EncryptedPushPayload.serializer(), payload)
            val enc = encryptForPhone(keys.publicKeyB64Url, keys.authSecretB64Url, json)
            val outcome = processor.handleGatewayMessage(paired, enc)
            val shown = assertIs<PushHandleOutcome.Shown>(outcome)
            assertEquals(tc.title, shown.spec.title)
            assertEquals(tc.text, shown.spec.text)
            assertEquals(tc.channel, shown.spec.channel)
            assertEquals(tc.highPriority, shown.spec.highPriority)
            assertTrue(shown.spec.visibilityPrivate)
        }
        assertEquals(cases.size, displayed.size)
        assertEquals(cases.size, acks.size)
        assertEquals(cases.size, displayed.map { it.tag }.toSet().size)
    }

    @Test
    fun registrationWaterfallFollowsOrderAndFallsThroughOnRefusalOrMissingFirebase() = runTest {
        val requests = mutableListOf<String>()
        var registeredProvider = ""
        var registeredTarget = ""
        var gatewayRegisterCalls = 0
        var gatewayRefuse = false
        var serverRefuseGateway = false
        var serverProviders = """["gateway","fcm","unifiedpush"]"""
        var serverFcmProject = "aura-own-proj"
        var lastVapidPassed = ""

        val engine = MockEngine { req ->
            requests.add("${req.method.value} ${req.url}")
            when {
                req.url.encodedPath == "/v1/app/device/push/options" -> respond(
                    content = """{"providers":$serverProviders,"gateway_url":"https://gw.example.com","fcm_project_id":"$serverFcmProject","vapid_public_key":"BVapidKey123"}""",
                    status = HttpStatusCode.OK,
                    headers = jsonHeaders(),
                )
                req.url.host == "gw.example.com" && req.url.encodedPath == "/v1/push/register" -> {
                    gatewayRegisterCalls++
                    if (gatewayRefuse) {
                        respond("""{"error":"invalid_project_id"}""", HttpStatusCode.BadRequest, jsonHeaders())
                    } else {
                        respond("""{"handle":"sealed_gw_handle_1"}""", HttpStatusCode.OK, jsonHeaders())
                    }
                }
                req.url.encodedPath == "/v1/app/device/push" && req.method == HttpMethod.Put -> {
                    val bodyText = (req.body as TextContent).text
                    val bodyObj = Json.parseToJsonElement(bodyText).jsonObject
                    val provider = bodyObj["push_provider"]!!.jsonPrimitive.content
                    if (provider == "gateway" && serverRefuseGateway) {
                        respond("""{"error":{"code":"push_not_available","message":"denied"}}""", HttpStatusCode.Conflict, jsonHeaders())
                    } else {
                        registeredProvider = provider
                        registeredTarget = bodyObj["push_target"]!!.jsonPrimitive.content
                        assertNotNull(bodyObj["p256dh"]?.jsonPrimitive?.content)
                        assertNotNull(bodyObj["auth"]?.jsonPrimitive?.content)
                        respond("""{"device_id":"dev1","push_provider":"$provider","registered":true}""", HttpStatusCode.OK, jsonHeaders())
                    }
                }
                else -> respond("{}", HttpStatusCode.OK, jsonHeaders())
            }
        }

        val api = AuraApiClient(engine)
        val creds = InMemoryCreds(samplePaired())
        val fakeBridge = FakePlatformPushBridge(
            permission = true,
            firebaseConfigured = true,
            projectId = "aura-own-proj",
            fcmToken = "fcm_tok_secret",
            distributor = UnifiedPushDistributorInfo("io.heckel.ntfy", "ntfy"),
            unifiedPushEndpoint = UnifiedPushEndpointResult("https://ntfy.sh/aura123", "BPubUP", "AuthUP16bytes___"),
            onUnifiedPushRegister = { vapid -> lastVapidPassed = vapid },
        )

        val coord = PushNotificationsCoordinator(api, creds, fakeBridge, nowMs = { 5000L })

        val avail = coord.inspectAvailability(samplePaired())
        assertEquals(PushUiStatus.READY_TO_ASK, avail.status)
        assertEquals(PushCopy.CONSENT_GATEWAY, avail.disclosure.summary)
        assertEquals(0, gatewayRegisterCalls)

        val gwRes = assertIs<PushRegistrationResult.Registered>(coord.register(samplePaired()))
        assertEquals("gateway", gwRes.provider)
        assertEquals("sealed_gw_handle_1", registeredTarget)
        assertNotEquals("fcm_tok_secret", registeredTarget)
        assertEquals(1, fakeBridge.weeklyScheduled)

        gatewayRefuse = true
        val fcmRes = assertIs<PushRegistrationResult.Registered>(coord.register(samplePaired()))
        assertEquals("fcm", fcmRes.provider)
        assertEquals("fcm_tok_secret", registeredTarget)

        fakeBridge.firebaseConfigured = false
        val upAvail = coord.inspectAvailability(samplePaired())
        assertEquals(PushUiStatus.READY_TO_ASK, upAvail.status)
        assertEquals("Messages pass through ntfy. Only this phone can read them.", upAvail.disclosure.summary)

        val upRes = assertIs<PushRegistrationResult.Registered>(coord.register(samplePaired()))
        assertEquals("unifiedpush", upRes.provider)
        assertEquals("ntfy", upRes.distributorName)
        assertEquals("BVapidKey123", lastVapidPassed)
        assertEquals("https://ntfy.sh/aura123", registeredTarget)

        fakeBridge.distributor = null
        val noWay = coord.register(samplePaired())
        assertEquals(PushRegistrationResult.Unavailable, noWay)

        serverProviders = """["unifiedpush"]"""
        fakeBridge.firebaseConfigured = true
        fakeBridge.distributor = null
        val gwForbidden = coord.register(samplePaired())
        assertEquals(PushRegistrationResult.GatewayForbidden, gwForbidden)

        serverProviders = """["gateway","unifiedpush"]"""
        gatewayRefuse = false
        serverRefuseGateway = true
        fakeBridge.distributor = UnifiedPushDistributorInfo("io.heckel.ntfy", "ntfy")
        val fallbackToUp = assertIs<PushRegistrationResult.Registered>(coord.register(samplePaired()))
        assertEquals("unifiedpush", fallbackToUp.provider)
    }

    @Test
    fun controllerForegroundReportingPermissionRevocationDisconnectAndTestFlow() = runTest(UnconfinedTestDispatcher()) {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        var deletePushCalls = 0
        var applyConfigCalls = 0
        var lastAppliedQuietStart = ""
        var testPushCalls = 0
        var quietProvenanceSource = "default"
        var quietStartOnServer = "23:00"
        var quietEndOnServer = "07:00"

        val engine = MockEngine(
            MockEngineConfig().apply {
                this.dispatcher = dispatcher
                addHandler { req ->
                    when {
                        req.url.encodedPath == "/v1/app/device/push/options" -> respond(
                            """{"providers":["gateway","unifiedpush"],"gateway_url":"https://gw.example.com","fcm_project_id":"","vapid_public_key":"BVapid"}""",
                            HttpStatusCode.OK,
                            jsonHeaders(),
                        )
                        req.url.host == "gw.example.com" && req.url.encodedPath == "/v1/push/register" -> respond(
                            """{"handle":"gw_handle_ok"}""",
                            HttpStatusCode.OK,
                            jsonHeaders(),
                        )
                        req.url.encodedPath == "/v1/app/device/push" && req.method == HttpMethod.Put -> respond(
                            """{"device_id":"dev1","push_provider":"gateway","registered":true}""",
                            HttpStatusCode.OK,
                            jsonHeaders(),
                        )
                        req.url.encodedPath == "/v1/app/device/push" && req.method == HttpMethod.Delete -> {
                            deletePushCalls++
                            respond("", HttpStatusCode.NoContent)
                        }
                        req.url.encodedPath == "/v1/app/devices/dev1/push/test" && req.method == HttpMethod.Post -> {
                            testPushCalls++
                            respond("""{"delivery_id":"push_test_42"}""", HttpStatusCode.Accepted, jsonHeaders())
                        }
                        req.url.encodedPath == "/v1/app/config" && req.method == HttpMethod.Get -> respond(
                            """{
                              "active_revision": 4,
                              "config_mode": "ui",
                              "config": {
                                "owner": {"timezone": "Asia/Jakarta"},
                                "broadcast": {"quiet_hours": {"enabled": true, "start": "$quietStartOnServer", "end": "$quietEndOnServer"}}
                              },
                              "provenance": {
                                "/broadcast/quiet_hours/enabled": {"source": "$quietProvenanceSource", "locked": false},
                                "/broadcast/quiet_hours/start": {"source": "$quietProvenanceSource", "locked": false},
                                "/broadcast/quiet_hours/end": {"source": "$quietProvenanceSource", "locked": false}
                              }
                            }""",
                            HttpStatusCode.OK,
                            jsonHeaders(),
                        )
                        req.url.encodedPath == "/v1/app/config/apply" && req.method == HttpMethod.Post -> {
                            applyConfigCalls++
                            val text = (req.body as TextContent).text
                            val obj = Json.parseToJsonElement(text).jsonObject
                            lastAppliedQuietStart = obj["patch"]?.jsonObject?.get("broadcast")?.jsonObject
                                ?.get("quiet_hours")?.jsonObject?.get("start")?.jsonPrimitive?.content.orEmpty()
                            respond("""{"revision":5,"restarting":false}""", HttpStatusCode.OK, jsonHeaders())
                        }
                        req.url.encodedPath == "/v1/app/sessions" -> respond("""{"sessions":[]}""", HttpStatusCode.OK, jsonHeaders())
                        req.url.encodedPath == "/v1/app/approvals" -> respond("""{"approvals":[]}""", HttpStatusCode.OK, jsonHeaders())
                        req.url.encodedPath == "/v1/app/clarifications" -> respond("""{"clarifications":[]}""", HttpStatusCode.OK, jsonHeaders())
                        else -> respond("{}", HttpStatusCode.OK, jsonHeaders())
                    }
                }
            },
        )

        val creds = InMemoryCreds(
            samplePaired().copy(
                pushProvider = "gateway",
                pushTarget = "old_handle",
                pushConsentGiven = true,
                capabilities = listOf("chat", "notifications", "config_admin"),
            ),
        )
        val fakeBridge = FakePlatformPushBridge(
            permission = false,
            firebaseConfigured = true,
            projectId = "aura-prod",
            fcmToken = "fcm_tok_live",
        )
        val api = AuraApiClient(engine)
        val rt = AuraRealtimeClient(api.httpClient)
        val sentFrames = mutableListOf<Triple<String, String, String>>()
        rt.onJsonFrameSentForTest = { stream, type, payload ->
            sentFrames.add(Triple(stream, type, payload?.toString().orEmpty()))
        }

        val controller = AuraAppController(
            scope = backgroundScope,
            api = api,
            realtime = rt,
            localStore = EmptyLocalStore(),
            credentialStore = creds,
            pairingCoordinator = PairingCoordinator(api, DummyKeys(), creds),
            outboxCoordinator = OutboxCoordinator(api, EmptyLocalStore(), creds) { 1000L },
            approvalCoordinator = ApprovalCoordinator(api, DummyKeys(), creds, EmptyLocalStore()),
            revocationCoordinator = RevocationCoordinator(rt, EmptyLocalStore(), creds, DummyKeys()),
            platformPush = fakeBridge,
            nowMs = { 1000L },
        )

        controller.start()
        runCurrent()
        assertEquals(1, deletePushCalls)
        assertNull(creds.load()?.pushTarget)
        assertEquals(1, fakeBridge.deletedFirebaseTokenCount)

        controller.onAppForegroundChanged(true)
        runCurrent()
        assertTrue(sentFrames.any { it.first == "system" && it.second == "app.foreground" && it.third.contains("true") })

        controller.onAppForegroundChanged(false)
        runCurrent()
        assertTrue(sentFrames.any { it.first == "system" && it.second == "app.foreground" && it.third.contains("false") })

        controller.onNotificationPermissionResult(false)
        assertEquals(PushUiStatus.PERMISSION_DENIED, controller.state.value.pushNotifications.status)

        fakeBridge.permission = true
        controller.refreshPushNotificationState()
        runCurrent()
        assertTrue(controller.state.value.pushNotifications.quietHours.isFromDefault)
        assertTrue(controller.state.value.pushNotifications.quietHours.canEdit)

        controller.onNotificationPermissionResult(true)
        runCurrent()
        assertEquals(PushUiStatus.ACTIVE, controller.state.value.pushNotifications.status)
        assertEquals("gateway", creds.load()?.pushProvider)
        assertEquals(0, applyConfigCalls)

        val existingCustomDoc = AuraWireJson.decodeFromString(
            ConfigDocumentResponse.serializer(),
            """{
              "active_revision": 4,
              "config_mode": "ui",
              "config": {"owner":{"timezone":"Asia/Jakarta"},"broadcast":{"quiet_hours":{"enabled":true,"start":"23:30","end":"06:30"}}},
              "provenance": {
                "/broadcast/quiet_hours/enabled": {"source": "sqlite", "locked": false},
                "/broadcast/quiet_hours/start": {"source": "sqlite", "locked": false},
                "/broadcast/quiet_hours/end": {"source": "sqlite", "locked": false}
              }
            }""",
        )
        val customSnap = parseServerQuietHoursSnapshot(existingCustomDoc, hasConfigAdmin = true)
        assertFalse(customSnap.isFromDefault)
        assertEquals("23:30", customSnap.start)
        assertEquals("06:30", customSnap.end)
        assertEquals("Asia/Jakarta", customSnap.timezone)

        controller.setPushTestTimeoutForTest(30_000L)
        controller.sendSelfPushTest()
        runCurrent()
        assertEquals(1, testPushCalls)
        assertEquals(PushTestPhase.SENDING, controller.state.value.pushNotifications.testPhase)

        controller.handleRealtimeEvent(
            RealtimeEvent.FrameReceived(
                HubFrame(
                    stream = "system",
                    type = "push.result",
                    payload = Json.parseToJsonElement("""{"device_id":"dev1","delivery_id":"push_test_42","result":"arrived","after_ms":1800}"""),
                ),
            ),
        )
        runCurrent()
        assertEquals(PushTestPhase.ARRIVED, controller.state.value.pushNotifications.testPhase)
        assertEquals(1800L, controller.state.value.pushNotifications.testAfterMs)

        controller.sendSelfPushTest()
        runCurrent()
        advanceTimeBy(30_001L)
        runCurrent()
        assertEquals(PushTestPhase.NOT_ARRIVED, controller.state.value.pushNotifications.testPhase)

        controller.handleRealtimeEvent(
            RealtimeEvent.FrameReceived(
                HubFrame(
                    stream = "system",
                    type = "device.push.changed",
                    payload = Json.parseToJsonElement("""{"device_id":"dev1","state":"unreachable","provider":""}"""),
                ),
            ),
        )
        runCurrent()
        assertEquals(PushUiStatus.REGISTRATION_LOST, controller.state.value.pushNotifications.status)

        controller.turnOffNotifications()
        runCurrent()
        assertEquals(PushUiStatus.OFF_BY_OWNER, controller.state.value.pushNotifications.status)
        assertNotNull(creds.load())

        val beforeDisconnectDeletes = fakeBridge.deletedFirebaseTokenCount
        controller.handleRevoked()
        runCurrent()
        assertTrue(fakeBridge.deletedFirebaseTokenCount > beforeDisconnectDeletes)
        assertNull(creds.load())
    }

    @Test
    fun nonAdminPhoneCanAllowAndTurnOffWithoutConfigWriteAndServiceUnreachableSchedulesRetry() = runTest(UnconfinedTestDispatcher()) {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        var putPushCalls = 0
        var deletePushCalls = 0
        var applyConfigCalls = 0
        var gatewayDown = true

        val engine = MockEngine(
            MockEngineConfig().apply {
                this.dispatcher = dispatcher
                addHandler { req ->
                    when {
                        req.url.encodedPath == "/v1/app/device/push/options" -> respond(
                            """{"providers":["gateway","unifiedpush"],"gateway_url":"https://gw.example.com","fcm_project_id":"","vapid_public_key":"BVapid"}""",
                            HttpStatusCode.OK,
                            jsonHeaders(),
                        )
                        req.url.host == "gw.example.com" && req.url.encodedPath == "/v1/push/register" -> {
                            if (gatewayDown) {
                                respond("""{"error":"unavailable"}""", HttpStatusCode.ServiceUnavailable, jsonHeaders())
                            } else {
                                respond("""{"handle":"gw_handle_nonadmin"}""", HttpStatusCode.OK, jsonHeaders())
                            }
                        }
                        req.url.encodedPath == "/v1/app/device/push" && req.method == HttpMethod.Put -> {
                            putPushCalls++
                            respond("""{"device_id":"dev1","push_provider":"gateway","registered":true}""", HttpStatusCode.OK, jsonHeaders())
                        }
                        req.url.encodedPath == "/v1/app/device/push" && req.method == HttpMethod.Delete -> {
                            deletePushCalls++
                            respond("", HttpStatusCode.NoContent)
                        }
                        req.url.encodedPath == "/v1/app/config" && req.method == HttpMethod.Get -> respond(
                            """{"error":{"code":"capability_denied","message":"missing config_admin"}}""",
                            HttpStatusCode.Forbidden,
                            jsonHeaders(),
                        )
                        req.url.encodedPath == "/v1/app/config/apply" && req.method == HttpMethod.Post -> {
                            applyConfigCalls++
                            respond("{}", HttpStatusCode.OK, jsonHeaders())
                        }
                        else -> respond("{}", HttpStatusCode.OK, jsonHeaders())
                    }
                }
            },
        )

        val nonAdminPaired = samplePaired().copy(capabilities = listOf("chat", "notifications"))
        val creds = InMemoryCreds(nonAdminPaired)
        val fakeBridge = FakePlatformPushBridge(
            permission = true,
            firebaseConfigured = true,
            projectId = "aura-prod",
            fcmToken = "fcm_tok_nonadmin",
        )
        val api = AuraApiClient(engine)
        val rt = AuraRealtimeClient(api.httpClient)

        val controller = AuraAppController(
            scope = backgroundScope,
            api = api,
            realtime = rt,
            localStore = EmptyLocalStore(),
            credentialStore = creds,
            pairingCoordinator = PairingCoordinator(api, DummyKeys(), creds),
            outboxCoordinator = OutboxCoordinator(api, EmptyLocalStore(), creds) { 1000L },
            approvalCoordinator = ApprovalCoordinator(api, DummyKeys(), creds, EmptyLocalStore()),
            revocationCoordinator = RevocationCoordinator(rt, EmptyLocalStore(), creds, DummyKeys()),
            platformPush = fakeBridge,
            nowMs = { 1000L },
        )

        controller.start()
        runCurrent()

        controller.onNotificationPermissionResult(true)
        runCurrent()
        assertEquals(PushUiStatus.SERVICE_UNREACHABLE, controller.state.value.pushNotifications.status)
        assertEquals(1, fakeBridge.retryScheduled)
        assertEquals(0, putPushCalls)

        gatewayDown = false
        controller.onNotificationPermissionResult(true)
        runCurrent()
        assertEquals(PushUiStatus.ACTIVE, controller.state.value.pushNotifications.status)
        assertEquals(1, putPushCalls)
        assertEquals(0, applyConfigCalls)
        assertFalse(controller.state.value.pushNotifications.quietHours.canEdit)

        controller.toggleServerQuietHours(false)
        runCurrent()
        assertEquals(0, applyConfigCalls)

        controller.turnOffNotifications()
        runCurrent()
        assertEquals(1, deletePushCalls)
        assertEquals(PushUiStatus.OFF_BY_OWNER, controller.state.value.pushNotifications.status)
        assertNotNull(creds.load())

        assertEquals(
            "Notifications are off on your phone. Until then, questions wait in Inbox.",
            PushCopy.PERMISSION_DENIED_BODY,
        )
        assertEquals(
            "This phone can't receive notifications while Aura is closed. Questions wait in Inbox.",
            PushCopy.UNAVAILABLE_BODY,
        )
        assertEquals(
            "Couldn't turn on notifications. Aura tries again by itself.",
            PushCopy.SERVICE_UNREACHABLE_BODY,
        )
        assertEquals(
            "Notifications through Aura's service are turned off on your computer.",
            PushCopy.GATEWAY_FORBIDDEN_BODY,
        )
        assertEquals("Notifications don't reach this phone", PushCopy.REGISTRATION_LOST_BODY)
        assertEquals("Off. Questions wait in Inbox.", PushCopy.OFF_BY_OWNER_BODY)
        assertEquals(
            "Messages pass through Aura's service and Google. Only this phone can read them.",
            PushCopy.CONSENT_GATEWAY,
        )
    }

    @Test
    fun reviewRegressionsCoveredAcrossCryptoGatewayUrlColdStartQuietHoursAndDedupe() = runTest(UnconfinedTestDispatcher()) {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)

        // 1. WebPushCrypto huge recordSize (Int.MAX_VALUE) does not signed-overflow when decrypting
        val keys = WebPushCrypto.generateKeyMaterial()
        val uaPub = PlatformCrypto.base64UrlDecode(keys.publicKeyB64Url)
        val uaPriv = PlatformCrypto.base64UrlDecode(keys.privateKeyB64Url)
        val auth = PlatformCrypto.base64UrlDecode(keys.authSecretB64Url)
        val (_, asPriv) = PlatformCrypto.p256GenerateKeyPair()
        val salt = PlatformCrypto.randomBytes(16)
        val maxRsCt = WebPushCrypto.encryptDeterministicForTest(
            uaPublicKey65 = uaPub,
            authSecret16 = auth,
            plaintext = "huge record size ok".encodeToByteArray(),
            asPrivateKey32 = asPriv,
            salt16 = salt,
            recordSize = Int.MAX_VALUE.toLong(),
        )
        assertEquals("huge record size ok", WebPushCrypto.decrypt(uaPriv, auth, maxRsCt)?.decodeToString())

        // 2. Empty ref on resolved skips cancelNotification; atomic deduper prevents concurrent duplicate display
        val cancelled = mutableListOf<Pair<String?, Int>>()
        var showCalls = 0
        var failShow = true
        val deduper = PushDeliveryDeduper()
        val proc = PushMessageProcessor(
            deduper = deduper,
            hasNotificationPermission = { true },
            showNotification = {
                showCalls++
                !failShow
            },
            cancelNotification = { tag, id -> cancelled.add(tag to id) },
            sendAck = { _, _ -> true },
            triggerReregister = {},
        )
        val emptyRefRes = proc.handleDecryptedPayload(
            EncryptedPushPayload(v = 1, deliveryId = "d_res_empty", event = "resolved", ref = ""),
        )
        assertIs<PushHandleOutcome.ResolvedDismissed>(emptyRefRes)
        assertEquals(0, cancelled.size)

        // Failed showNotification removes dedupe claim so retry can still display
        val retryPayload = EncryptedPushPayload(v = 1, deliveryId = "d_retry", event = "approval", ref = "apr_1", title = "OK", text = "Run")
        assertEquals(PushHandleOutcome.PermissionMissingAckedNotShown, proc.handleDecryptedPayload(retryPayload))
        assertFalse(deduper.contains("d_retry"))
        failShow = false
        assertIs<PushHandleOutcome.Shown>(proc.handleDecryptedPayload(retryPayload))
        assertEquals(PushHandleOutcome.DuplicateIgnored, proc.handleDecryptedPayload(retryPayload))
        assertEquals(2, showCalls)

        // 3. AuraApiClient rejects non-HTTPS non-loopback push gateway URL and coordinator falls through
        val rejectedEngine = MockEngine(
            MockEngineConfig().apply {
                this.dispatcher = dispatcher
                addHandler { req ->
                    when {
                        req.url.encodedPath == "/v1/app/device/push/options" -> respond(
                            """{"providers":["gateway","unifiedpush"],"gateway_url":"http://insecure.example.com","fcm_project_id":"","vapid_public_key":"BVapid"}""",
                            HttpStatusCode.OK,
                            jsonHeaders(),
                        )
                        req.url.encodedPath == "/v1/app/device/push" && req.method == HttpMethod.Put -> respond(
                            """{"device_id":"dev1","push_provider":"unifiedpush","registered":true}""",
                            HttpStatusCode.OK,
                            jsonHeaders(),
                        )
                        else -> error("unexpected request to ${req.url}")
                    }
                }
            },
        )
        val rejectApi = AuraApiClient(rejectedEngine)
        val rejectCreds = InMemoryCreds(samplePaired())
        val rejectBridge = FakePlatformPushBridge(
            permission = true,
            firebaseConfigured = true,
            projectId = "aura-proj",
            fcmToken = "fcm_tok",
            distributor = UnifiedPushDistributorInfo("io.heckel.ntfy", "ntfy"),
            unifiedPushEndpoint = UnifiedPushEndpointResult("https://ntfy.sh/up1", "BPubUP", "AuthUP16bytes___"),
        )
        val rejectCoord = PushNotificationsCoordinator(rejectApi, rejectCreds, rejectBridge, nowMs = { 1000L })
        val fallbackRes = assertIs<PushRegistrationResult.Registered>(rejectCoord.register(samplePaired()))
        assertEquals("unifiedpush", fallbackRes.provider)

        // 4. Cold start seeds ACTIVE status immediately; PairNotifyHp OFF toggle writes enabled=false; foreground return from App Settings refreshes PERMISSION_DENIED
        val appliedQuietPatches = mutableListOf<JsonObject>()
        var optionsCalls = 0
        val engine = MockEngine(
            MockEngineConfig().apply {
                this.dispatcher = dispatcher
                addHandler { req ->
                    when {
                        req.url.encodedPath == "/v1/app/device/push/options" -> {
                            optionsCalls++
                            respond(
                                """{"providers":["gateway","unifiedpush"],"gateway_url":"https://gw.example.com","fcm_project_id":"","vapid_public_key":"BVapid"}""",
                                HttpStatusCode.OK,
                                jsonHeaders(),
                            )
                        }
                        req.url.host == "gw.example.com" && req.url.encodedPath == "/v1/push/register" -> respond(
                            """{"handle":"gw_handle_quiet"}""",
                            HttpStatusCode.OK,
                            jsonHeaders(),
                        )
                        req.url.encodedPath == "/v1/app/device/push" && req.method == HttpMethod.Put -> respond(
                            """{"device_id":"dev1","push_provider":"gateway","registered":true}""",
                            HttpStatusCode.OK,
                            jsonHeaders(),
                        )
                        req.url.encodedPath == "/v1/app/config" && req.method == HttpMethod.Get -> respond(
                            """{
                              "active_revision": 7,
                              "config_mode": "ui",
                              "config": {
                                "owner": {"timezone": "Asia/Jakarta"},
                                "broadcast": {"quiet_hours": {"enabled": true, "start": "23:00", "end": "07:00"}}
                              },
                              "provenance": {
                                "/broadcast/quiet_hours/enabled": {"source": "default", "locked": false},
                                "/broadcast/quiet_hours/start": {"source": "default", "locked": false},
                                "/broadcast/quiet_hours/end": {"source": "default", "locked": false}
                              }
                            }""",
                            HttpStatusCode.OK,
                            jsonHeaders(),
                        )
                        req.url.encodedPath == "/v1/app/config/apply" && req.method == HttpMethod.Post -> {
                            val obj = Json.parseToJsonElement((req.body as TextContent).text).jsonObject
                            obj["patch"]?.jsonObject?.get("broadcast")?.jsonObject?.get("quiet_hours")?.jsonObject?.let {
                                appliedQuietPatches.add(it)
                            }
                            respond("""{"revision":8,"restarting":false}""", HttpStatusCode.OK, jsonHeaders())
                        }
                        else -> respond("{}", HttpStatusCode.OK, jsonHeaders())
                    }
                }
            },
        )
        val activePaired = samplePaired().copy(
            pushProvider = "gateway",
            pushTarget = "sealed_existing",
            pushConsentGiven = true,
            capabilities = listOf("chat", "notifications", "config_admin"),
        )
        val creds = InMemoryCreds(activePaired)
        val bridge = FakePlatformPushBridge(permission = true, firebaseConfigured = true, projectId = "aura-proj", fcmToken = "tok_1")
        val api = AuraApiClient(engine)
        val rt = AuraRealtimeClient(api.httpClient)
        val controller = AuraAppController(
            scope = backgroundScope,
            api = api,
            realtime = rt,
            localStore = EmptyLocalStore(),
            credentialStore = creds,
            pairingCoordinator = PairingCoordinator(api, DummyKeys(), creds),
            outboxCoordinator = OutboxCoordinator(api, EmptyLocalStore(), creds) { 1000L },
            approvalCoordinator = ApprovalCoordinator(api, DummyKeys(), creds, EmptyLocalStore()),
            revocationCoordinator = RevocationCoordinator(rt, EmptyLocalStore(), creds, DummyKeys()),
            platformPush = bridge,
            nowMs = { 1000L },
        )

        // Cold start must immediately show ACTIVE without waiting for Settings sheet open
        controller.start()
        runCurrent()
        assertEquals(PushUiStatus.ACTIVE, controller.state.value.pushNotifications.status)

        // Returning from Android App Settings outside onboarding refreshes PERMISSION_DENIED
        controller.onNotificationPermissionResult(false)
        assertEquals(PushUiStatus.PERMISSION_DENIED, controller.state.value.pushNotifications.status)
        val beforeOptions = optionsCalls
        bridge.permission = true
        controller.onAppForegrounded()
        runCurrent()
        assertTrue(optionsCalls > beforeOptions)
        assertEquals(PushUiStatus.ACTIVE, controller.state.value.pushNotifications.status)

        // Onboarding step 3 with default quiet hours toggled OFF explicitly patches enabled=false
        controller.openOnboardingStep3ForTest()
        controller.refreshPushNotificationState()
        runCurrent()
        controller.setPairNotifyQuietHoursChecked(false)
        controller.onNotificationPermissionResult(true)
        runCurrent()
        assertEquals(1, appliedQuietPatches.size)
        assertEquals(false, appliedQuietPatches[0]["enabled"]?.jsonPrimitive?.booleanOrNull)
        assertNull(appliedQuietPatches[0]["start"])

        // Disconnect calls clearDeduper
        val beforeClear = bridge.clearedDeduperCount
        controller.handleRevoked()
        runCurrent()
        assertTrue(bridge.clearedDeduperCount > beforeClear)
    }

    @Test
    fun defaultBuildCompilesWithoutFirebaseConfigAndFallsBackCleanly() {
        assertEquals("", BuildConfig.FIREBASE_APP_ID)
        assertEquals("", BuildConfig.FIREBASE_API_KEY)
        assertEquals("", BuildConfig.FIREBASE_PROJECT_ID)
        assertEquals("", BuildConfig.FIREBASE_GCM_SENDER_ID)
    }

    private fun encryptForPhone(pubB64Url: String, authB64Url: String, plaintextJson: String): String {
        val uaPub = PlatformCrypto.base64UrlDecode(pubB64Url)
        val auth = PlatformCrypto.base64UrlDecode(authB64Url)
        val (_, asPriv) = PlatformCrypto.p256GenerateKeyPair()
        val salt = PlatformCrypto.randomBytes(16)
        val cipher = WebPushCrypto.encryptDeterministicForTest(
            uaPublicKey65 = uaPub,
            authSecret16 = auth,
            plaintext = plaintextJson.encodeToByteArray(),
            asPrivateKey32 = asPriv,
            salt16 = salt,
        )
        return PlatformCrypto.base64UrlEncode(cipher)
    }

    private fun jsonHeaders() = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString())

    private fun samplePaired(): PairedDeviceState {
        val serverKey32 = ByteArray(32) { (it + 1).toByte() }
        return PairedDeviceState(
            baseUrl = "https://aura.example.com",
            serverFingerprint = "sha256:" + "a".repeat(64),
            deviceId = "dev1",
            credential = "aura_dev_1",
            deviceName = "Pixel 9",
            publicKeyAlg = "ecdsa_p256",
            serverPublicKeyB64 = PlatformCrypto.base64Encode(serverKey32),
            capabilities = listOf("chat", "notifications"),
        )
    }

    private class FakePlatformPushBridge(
        var permission: Boolean = true,
        var firebaseConfigured: Boolean = true,
        var projectId: String = "aura-proj",
        var fcmToken: String? = "fcm_tok",
        var distributor: UnifiedPushDistributorInfo? = null,
        var unifiedPushEndpoint: UnifiedPushEndpointResult? = null,
        private val onUnifiedPushRegister: (String) -> Unit = {},
    ) : PlatformPushBridge {
        var deletedFirebaseTokenCount = 0
        var unregisteredUnifiedPushCount = 0
        var weeklyScheduled = 0
        var retryScheduled = 0
        var cancelledRefresh = 0
        var clearedDeduperCount = 0

        override fun hasNotificationPermission(): Boolean = permission
        override fun isFirebaseConfigured(): Boolean = firebaseConfigured
        override fun firebaseProjectId(): String = projectId
        override fun detectUnifiedPushDistributor(): UnifiedPushDistributorInfo? = distributor
        override suspend fun getFirebaseToken(): String? = fcmToken
        override suspend fun deleteFirebaseToken() {
            deletedFirebaseTokenCount++
        }
        override suspend fun registerUnifiedPush(
            distributorPackage: String,
            vapidPublicKey: String,
        ): UnifiedPushEndpointResult? {
            onUnifiedPushRegister(vapidPublicKey)
            return unifiedPushEndpoint
        }
        override suspend fun unregisterUnifiedPush() {
            unregisteredUnifiedPushCount++
        }
        override fun scheduleWeeklyRefresh() {
            weeklyScheduled++
        }
        override fun scheduleRetryRefresh() {
            retryScheduled++
        }
        override fun cancelScheduledRefresh() {
            cancelledRefresh++
        }
        override fun clearDeduper() {
            clearedDeduperCount++
        }
    }

    private class DummyKeys : HardwareKeyStore {
        override suspend fun ensureUnlockKeyPair() = DevicePublicKey("ecdsa_p256", "BA==")
        override suspend fun signApprovalUnlock(canonicalMessage: ByteArray, promptTitle: String, promptSubtitle: String) =
            UnlockSignature("asn1_der", "MEQCIA==")
        override suspend fun deleteUnlockKey() = Unit
    }

    private class InMemoryCreds(initial: PairedDeviceState? = null) : SecureCredentialStore {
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
        ) {
            state = state?.copy(
                appLockEnabled = appLockEnabled ?: state!!.appLockEnabled,
                palette = palette ?: state!!.palette,
                themeMode = themeMode ?: state!!.themeMode,
            )
        }
        override suspend fun wipeAll() {
            state = null
        }
    }

    private class EmptyLocalStore : AuraLocalStore {
        override suspend fun upsertSessions(sessions: List<SessionSummary>) = Unit
        override suspend fun listSessions(): List<SessionSummary> = emptyList()
        override suspend fun upsertEvents(sessionId: String, events: List<TurnEvent>) = Unit
        override suspend fun listEvents(sessionId: String): List<TurnEvent> = emptyList()
        override suspend fun latestEventSequence(sessionId: String): Long = 0L
        override suspend fun replaceOpenApprovals(approvals: List<ApprovalCardView>) = Unit
        override suspend fun upsertApproval(approval: ApprovalCardView) = Unit
        override suspend fun listApprovals(): List<ApprovalCardView> = emptyList()
        override suspend fun replaceOpenClarifications(clarifications: List<ClarificationView>) = Unit
        override suspend fun upsertClarification(clarification: ClarificationView) = Unit
        override suspend fun listClarifications(): List<ClarificationView> = emptyList()
        override suspend fun enqueueOutbox(message: OutboxMessage) = Unit
        override suspend fun listPendingOutbox(): List<OutboxMessage> = emptyList()
        override suspend fun listOutboxForSession(sessionId: String): List<OutboxMessage> = emptyList()
        override suspend fun markOutboxState(idempotencyKey: String, state: OutboxState, attempts: Int, lastError: String?) = Unit
        override suspend fun deleteOutbox(idempotencyKey: String) = Unit
        override suspend fun wipeAll() = Unit
    }
}
