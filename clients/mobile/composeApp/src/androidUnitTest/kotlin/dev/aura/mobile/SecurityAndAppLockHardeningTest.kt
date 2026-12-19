package dev.aura.mobile

import dev.aura.mobile.android.AndroidUnifiedPushReceiver
import dev.aura.mobile.domain.ApprovalCoordinator
import dev.aura.mobile.domain.OutboxCoordinator
import dev.aura.mobile.domain.PairingCoordinator
import dev.aura.mobile.domain.RevocationCoordinator
import dev.aura.mobile.network.AuraApiClient
import dev.aura.mobile.network.AuraRealtimeClient
import dev.aura.mobile.protocol.ApprovalCardView
import dev.aura.mobile.protocol.ClarificationView
import dev.aura.mobile.protocol.SessionSummary
import dev.aura.mobile.protocol.TurnEvent
import dev.aura.mobile.security.AppLockPolicy
import dev.aura.mobile.security.AuraPalette
import dev.aura.mobile.security.AuraThemeMode
import dev.aura.mobile.security.BiometricPromptApiMode
import dev.aura.mobile.security.DevicePublicKey
import dev.aura.mobile.security.EncryptedPassphraseFileStore
import dev.aura.mobile.security.HardwareKeyStore
import dev.aura.mobile.security.PairedDeviceState
import dev.aura.mobile.security.SecureCredentialStore
import dev.aura.mobile.security.SecureStorageUnavailableException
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
import kotlinx.coroutines.test.UnconfinedTestDispatcher
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Assert.fail
import org.junit.Test
import java.io.File
import java.nio.file.Files

@OptIn(ExperimentalCoroutinesApi::class)
class SecurityAndAppLockHardeningTest {

    @Test
    fun existingDatabaseKeyFileIsNeverOverwrittenWhenDecryptionThrows() {
        val dir = Files.createTempDirectory("aura-db-key-test").toFile()
        try {
            val keyFile = File(dir, "aura_db_key.enc")
            var failDecrypt = false

            val store = EncryptedPassphraseFileStore(
                file = keyFile,
                encrypt = { plain -> byteArrayOf(0x42) + plain },
                decrypt = { blob ->
                    if (failDecrypt) {
                        throw IllegalStateException("transient keystore failure")
                    }
                    blob.copyOfRange(1, blob.size)
                },
                randomBytes = { count -> ByteArray(count) { idx -> (idx + 1).toByte() } },
                writeAtomic = { target, data -> target.writeBytes(data) },
            )

            val created = store.loadOrCreate()
            assertEquals(64, created.size)
            val originalCiphertext = keyFile.readBytes()

            failDecrypt = true
            try {
                store.loadOrCreate()
                fail("expected SecureStorageUnavailableException")
            } catch (_: SecureStorageUnavailableException) {
            }

            assertArrayEquals(originalCiphertext, keyFile.readBytes())

            failDecrypt = false
            assertArrayEquals(created, store.loadOrCreate())
        } finally {
            dir.deleteRecursively()
        }
    }

    @Test
    fun appLockSelectsApiSafePromptModeRelocksAfterGraceAndQueuesColdStartDeepLink() =
        runTest(UnconfinedTestDispatcher()) {
            assertEquals(BiometricPromptApiMode.LEGACY_DEVICE_CREDENTIAL_ALLOWED, AppLockPolicy.selectPromptMode(28))
            assertEquals(BiometricPromptApiMode.LEGACY_DEVICE_CREDENTIAL_ALLOWED, AppLockPolicy.selectPromptMode(29))
            assertEquals(BiometricPromptApiMode.API_30_PLUS_AUTHENTICATORS, AppLockPolicy.selectPromptMode(30))
            assertEquals(BiometricPromptApiMode.API_30_PLUS_AUTHENTICATORS, AppLockPolicy.selectPromptMode(35))

            var clockMs = 10_000L
            val dispatcher = UnconfinedTestDispatcher(testScheduler)
            val engine = MockEngine(
                MockEngineConfig().apply {
                    this.dispatcher = dispatcher
                    addHandler { req ->
                        val jsonHeaders = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString())
                        when (req.url.encodedPath) {
                            "/v1/app/sessions" -> respond("""{"sessions":[]}""", HttpStatusCode.OK, jsonHeaders)
                            "/v1/app/approvals" -> respond(
                                """{"approvals":[{"token_id":"tok_deep","risk_class":"destructive","state":"pending","tool_name":"exec","arguments_digest":"${"a".repeat(64)}"}]}""",
                                HttpStatusCode.OK,
                                jsonHeaders,
                            )
                            "/v1/app/approvals/tok_deep" -> respond(
                                """{"token_id":"tok_deep","risk_class":"destructive","state":"pending","tool_name":"exec","arguments_digest":"${"a".repeat(64)}"}""",
                                HttpStatusCode.OK,
                                jsonHeaders,
                            )
                            "/v1/app/clarifications" -> respond("""{"clarifications":[]}""", HttpStatusCode.OK, jsonHeaders)
                            else -> respond("{}", HttpStatusCode.OK, jsonHeaders)
                        }
                    }
                },
            )
            val creds = SimpleCredStore().apply {
                save(
                    PairedDeviceState(
                        baseUrl = "https://aura.example.com",
                        serverFingerprint = "sha256:" + "a".repeat(64),
                        deviceId = "dev1",
                        credential = "aura_dev_1",
                        deviceName = "Pixel",
                        publicKeyAlg = "ecdsa_p256",
                        appLockEnabled = true,
                    ),
                )
            }
            val local = SimpleLocalStore()
            val keys = SimpleKeyStore()
            val api = AuraApiClient(engine)
            val realtime = AuraRealtimeClient(api.httpClient, ioDispatcher = dispatcher)
            val controller = AuraAppController(
                scope = backgroundScope,
                api = api,
                realtime = realtime,
                localStore = local,
                credentialStore = creds,
                pairingCoordinator = PairingCoordinator(api, keys, creds),
                outboxCoordinator = OutboxCoordinator(api, local, creds) { clockMs },
                approvalCoordinator = ApprovalCoordinator(api, keys, creds, local),
                revocationCoordinator = RevocationCoordinator(realtime, local, creds, keys),
                nowMs = { clockMs },
                appLockGraceMs = 30_000L,
            )

            controller.handleDeepLink("approval", "tok_deep")
            controller.start()
            runCurrent()

            assertTrue(controller.state.value.appLocked)
            assertEquals(AppRoute.CHAT, controller.state.value.route)

            controller.unlockAppLock()
            runCurrent()

            assertFalse(controller.state.value.appLocked)
            assertEquals(AppRoute.INBOX, controller.state.value.route)
            assertEquals("tok_deep", controller.state.value.inspectingApproval?.tokenId)

            controller.onAppBackgrounded()
            clockMs += 10_000L
            controller.onAppForegrounded()
            assertFalse(controller.state.value.appLocked)

            controller.onAppBackgrounded()
            clockMs += 30_000L
            controller.onAppForegrounded()
            assertTrue(controller.state.value.appLocked)
        }

    @Test
    fun unifiedPushReceiverRejectsUnregisteredOrMismatchedBroadcasts() {
        val unpaired = null
        assertFalse(AndroidUnifiedPushReceiver.shouldAcceptBroadcast(unpaired, "org.example.dist", "tok1"))

        val noRegistration = PairedDeviceState(
            baseUrl = "https://aura.example.com",
            serverFingerprint = "sha256:" + "a".repeat(64),
            deviceId = "dev1",
            credential = "aura_dev_1",
            deviceName = "Pixel",
            publicKeyAlg = "ecdsa_p256",
        )
        assertFalse(AndroidUnifiedPushReceiver.shouldAcceptBroadcast(noRegistration, "org.example.dist", "tok1"))

        val registered = noRegistration.copy(
            unifiedPushDistributor = "io.heckel.ntfy",
            unifiedPushToken = "secret-up-token-1234",
        )
        assertFalse(AndroidUnifiedPushReceiver.shouldAcceptBroadcast(registered, "com.rogue.app", "secret-up-token-1234"))
        assertFalse(AndroidUnifiedPushReceiver.shouldAcceptBroadcast(registered, "io.heckel.ntfy", "wrong-token"))
        assertFalse(AndroidUnifiedPushReceiver.shouldAcceptBroadcast(registered, "io.heckel.ntfy", null))
        assertTrue(AndroidUnifiedPushReceiver.shouldAcceptBroadcast(registered, "io.heckel.ntfy", "secret-up-token-1234"))
        assertTrue(AndroidUnifiedPushReceiver.shouldAcceptBroadcast(registered, null, "secret-up-token-1234"))
    }

    private class SimpleKeyStore : HardwareKeyStore {
        override suspend fun ensureUnlockKeyPair() = DevicePublicKey("ecdsa_p256", "BA==")
        override suspend fun signApprovalUnlock(canonicalMessage: ByteArray, promptTitle: String, promptSubtitle: String) =
            UnlockSignature("asn1_der", "MEQCIA==")
        override suspend fun deleteUnlockKey() = Unit
    }

    private class SimpleCredStore : SecureCredentialStore {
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
        override suspend fun wipeAll() { state = null }
    }

    private class SimpleLocalStore : AuraLocalStore {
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
