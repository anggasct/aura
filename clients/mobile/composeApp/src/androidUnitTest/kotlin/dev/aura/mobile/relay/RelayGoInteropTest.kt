package dev.aura.mobile.relay

import dev.aura.mobile.crypto.AuraCrypto
import dev.aura.mobile.network.AuraApiClient
import dev.aura.mobile.network.AuraRealtimeClient
import dev.aura.mobile.network.RealtimeConnectionState
import dev.aura.mobile.network.RealtimeEvent
import dev.aura.mobile.network.createPlatformHttpEngine
import dev.aura.mobile.protocol.AuraWireJson
import dev.aura.mobile.protocol.CreateSessionRequest
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withTimeout
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Assert.fail
import org.junit.Assume.assumeTrue
import org.junit.Test
import java.io.BufferedReader
import java.io.File
import java.io.InputStreamReader
import java.util.concurrent.Executors
import java.util.concurrent.TimeUnit
import java.util.concurrent.TimeoutException

class RelayGoInteropTest {

    @Serializable
    private data class GoHarnessInfo(
        @SerialName("relay_url") val relayUrl: String,
        @SerialName("route_id") val routeId: String,
        @SerialName("rpk_b64url") val rpkB64Url: String,
        val fingerprint: String,
        @SerialName("device_id") val deviceId: String,
        val credential: String,
    )

    private fun locateRepoRoot(): File {
        var dir: File? = File(System.getProperty("user.dir") ?: ".").canonicalFile
        repeat(8) {
            val candidate = dir?.let { File(it, "go.mod") }
            if (candidate != null && candidate.isFile) {
                return requireNotNull(dir)
            }
            dir = dir?.parentFile
        }
        error("Unable to locate go.mod from ${System.getProperty("user.dir")}")
    }

    private fun resolveGoBinary(): String? {
        val candidates = listOf(
            "go",
            "/usr/local/go/bin/go",
            "${System.getProperty("user.home")}/.local/share/mise/shims/go",
        )
        for (cmd in candidates) {
            try {
                val proc = ProcessBuilder(cmd, "version")
                    .redirectErrorStream(true)
                    .start()
                if (proc.waitFor(5, TimeUnit.SECONDS) && proc.exitValue() == 0) {
                    return cmd
                }
            } catch (_: Exception) {
            }
        }
        return null
    }

    @Test
    fun liveGoRelayAndDaemonInteropWithRealKtorDialer() = runBlocking {
        val goBin = resolveGoBinary()
        assumeTrue("go binary not found on PATH; skipping live cross-language relay interop test", goBin != null)

        val repoRoot = locateRepoRoot()
        val stopFile = File.createTempFile("aura-relay-interop-stop-", ".flag")
        stopFile.delete()
        val pb = ProcessBuilder(
            requireNotNull(goBin),
            "test",
            "-v",
            "-count=1",
            "./internal/channels/app",
            "-run",
            "^TestRelayCrossLangHarness$",
        )
        pb.directory(repoRoot)
        pb.environment()["AURA_RELAY_INTEROP_HARNESS"] = "1"
        pb.environment()["AURA_RELAY_INTEROP_STOP_FILE"] = stopFile.absolutePath
        pb.redirectErrorStream(true)

        val proc = pb.start()
        val reader = BufferedReader(InputStreamReader(proc.inputStream))
        val outputLog = StringBuilder()
        val readerExecutor = Executors.newSingleThreadExecutor()
        val infoFuture = readerExecutor.submit<GoHarnessInfo?> {
            while (true) {
                val line = reader.readLine() ?: break
                outputLog.appendLine(line)
                val idx = line.indexOf("INTEROP_READY:")
                if (idx >= 0) {
                    val jsonPart = line.substring(idx + "INTEROP_READY:".length).trim()
                    return@submit AuraWireJson.decodeFromString(GoHarnessInfo.serializer(), jsonPart)
                }
            }
            null
        }
        val info: GoHarnessInfo? = try {
            infoFuture.get(60, TimeUnit.SECONDS)
        } catch (_: TimeoutException) {
            proc.destroyForcibly()
            infoFuture.cancel(true)
            null
        } finally {
            readerExecutor.shutdownNow()
        }

        val harness = info ?: run {
            proc.destroyForcibly()
            error("Go relay harness did not emit INTEROP_READY:\n$outputLog")
        }

        val directEngine = createPlatformHttpEngine()
        val relayManager = RelayTransportManager(directEngine = directEngine)
        val relayEngine = RelayHttpClientEngine(directDelegate = directEngine, relayManager = relayManager)
        val api = AuraApiClient(engine = relayEngine)
        val rtScope = CoroutineScope(SupervisorJob() + Dispatchers.Default)

        try {
            val origin = RelayProtocol.relaySyntheticOrigin(harness.routeId)
            relayManager.registerTransientRoute(
                originUrl = origin,
                relayUrl = harness.relayUrl,
                routeId = harness.routeId,
                staticPubKeyB64Url = harness.rpkB64Url,
            )

            val nonce = AuraCrypto.generateChallengeNonceHex(16)
            val proof = api.getIdentity(origin, nonce)
            AuraCrypto.verifyIdentityProof(
                proof = proof,
                expectedNonceHex = nonce,
                expectedFingerprint = harness.fingerprint,
                expectedBaseUrl = origin,
                expectedRelayRouteId = harness.routeId,
                expectedRelayStaticPubKeyB64Url = harness.rpkB64Url,
            )
            assertEquals(ActiveTransportMode.ENCRYPTED_RELAY_E2EE, relayManager.activeTransportMode.value)

            val createdSession = api.createSession(origin, harness.credential, CreateSessionRequest(agentId = "main"))
            val sessions = api.listSessions(origin, harness.credential)
            assertTrue(sessions.sessions.any { it.id == createdSession.session.id })

            val uploadBytes = ByteArray(192 * 1024) { ((it * 31) and 0xFF).toByte() }
            val uploaded = api.uploadAttachment(
                baseUrl = origin,
                credential = harness.credential,
                sessionId = createdSession.session.id,
                uploadKey = "interop-up-1",
                filename = "interop.bin",
                mimeType = "application/octet-stream",
                bytes = uploadBytes,
            )
            assertTrue(uploaded.primaryArtifactId.isNotBlank())

            val downloaded = api.downloadAttachment(origin, harness.credential, uploaded.primaryArtifactId)
            assertArrayEquals(uploadBytes, downloaded)

            val realtime = AuraRealtimeClient(httpClient = api.httpClient)
            val events = ArrayList<RealtimeEvent>()
            val collectorJob = rtScope.launch {
                realtime.controlEvents.collect { events.add(it) }
            }
            realtime.connect(rtScope, origin, harness.credential)
            withTimeout(10_000L) {
                realtime.state.first { it == RealtimeConnectionState.CONNECTED }
            }
            withTimeout(10_000L) {
                while (events.none { it is RealtimeEvent.Resumed }) {
                    kotlinx.coroutines.delay(25L)
                }
            }
            assertTrue(events.any { it is RealtimeEvent.Resumed })
            realtime.disconnect()
            collectorJob.cancel()

            val offlineRouteId = "a".repeat(32)
            val offlineOrigin = RelayProtocol.relaySyntheticOrigin(offlineRouteId)
            relayManager.registerTransientRoute(
                originUrl = offlineOrigin,
                relayUrl = harness.relayUrl,
                routeId = offlineRouteId,
                staticPubKeyB64Url = harness.rpkB64Url,
            )
            try {
                api.getIdentity(offlineOrigin, AuraCrypto.generateChallengeNonceHex(16))
                fail("expected RelayDaemonOfflineException (4404) for offline route")
            } catch (_: RelayDaemonOfflineException) {
            }
        } finally {
            rtScope.cancel()
            api.close()
            try {
                stopFile.writeText("stop")
            } catch (_: Exception) {
            }
            if (!proc.waitFor(10, TimeUnit.SECONDS)) {
                proc.destroyForcibly()
            }
            stopFile.delete()
        }
    }
}
