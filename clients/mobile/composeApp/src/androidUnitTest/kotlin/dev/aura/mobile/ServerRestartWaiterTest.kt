package dev.aura.mobile

import dev.aura.mobile.domain.RESTART_LATE_MESSAGE
import dev.aura.mobile.domain.RESTART_POLL_INTERVAL_MS
import dev.aura.mobile.domain.RESTART_TIMEOUT_MS
import dev.aura.mobile.domain.RestartProbeResult
import dev.aura.mobile.domain.ServerRestartOutcome
import dev.aura.mobile.domain.probeServerBootId
import dev.aura.mobile.domain.waitForServerRestart
import dev.aura.mobile.network.AuraApiClient
import dev.aura.mobile.protocol.AppApiException
import dev.aura.mobile.protocol.AuraWireJson
import dev.aura.mobile.protocol.IdentityProof
import io.ktor.client.engine.mock.MockEngine
import io.ktor.client.engine.mock.respond
import io.ktor.http.HttpHeaders
import io.ktor.http.HttpStatusCode
import io.ktor.http.headersOf
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.async
import kotlinx.coroutines.test.advanceTimeBy
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import java.io.IOException
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFailsWith
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

@OptIn(ExperimentalCoroutinesApi::class)
class ServerRestartWaiterTest {

    @Test
    fun pollsEveryTwoSecondsUntilBootIdChangesAndSurvives429AndConnectionErrors() = runTest {
        val pollTimes = mutableListOf<Long>()
        var attempt = 0

        val deferred = async {
            waitForServerRestart(
                previousBootId = "boot-1",
                probe = {
                    pollTimes.add(testScheduler.currentTime)
                    attempt += 1
                    when (attempt) {
                        1 -> RestartProbeResult(reachable = true, bootId = "boot-1")
                        2 -> throw AppApiException(429, "rate_limited", "too many requests")
                        3 -> throw IOException("connection refused")
                        4 -> RestartProbeResult(reachable = true, bootId = "boot-1")
                        else -> RestartProbeResult(reachable = true, bootId = "boot-2")
                    }
                },
                nowMs = { testScheduler.currentTime },
            )
        }

        advanceTimeBy(RESTART_POLL_INTERVAL_MS * 5)
        runCurrent()
        val outcome = deferred.await()

        assertEquals(ServerRestartOutcome.Restarted("boot-2"), outcome)
        assertEquals(listOf(2_000L, 4_000L, 6_000L, 8_000L, 10_000L), pollTimes)
    }

    @Test
    fun stopsAtSixtySecondsAndCanResumeOnTryAgain() = runTest {
        var probes = 0
        var serverBootId: String? = null

        val firstWait = async {
            waitForServerRestart(
                previousBootId = "boot-old",
                probe = {
                    probes += 1
                    if (serverBootId == null) {
                        RestartProbeResult(reachable = false, bootId = null)
                    } else {
                        RestartProbeResult(reachable = true, bootId = serverBootId)
                    }
                },
                nowMs = { testScheduler.currentTime },
            )
        }

        advanceTimeBy(RESTART_TIMEOUT_MS)
        runCurrent()
        assertEquals(ServerRestartOutcome.TimedOut, firstWait.await())
        assertEquals(30, probes)
        assertEquals("Aura hasn't come back yet", RESTART_LATE_MESSAGE)

        advanceTimeBy(RESTART_POLL_INTERVAL_MS * 5)
        runCurrent()
        assertEquals(30, probes)

        serverBootId = "boot-new"
        val retryWait = async {
            waitForServerRestart(
                previousBootId = "boot-old",
                probe = {
                    probes += 1
                    RestartProbeResult(reachable = true, bootId = serverBootId)
                },
                nowMs = { testScheduler.currentTime },
            )
        }
        advanceTimeBy(RESTART_POLL_INTERVAL_MS)
        runCurrent()
        assertEquals(ServerRestartOutcome.Restarted("boot-new"), retryWait.await())
        assertEquals(31, probes)
    }

    @Test
    fun probeServerBootIdTreats429AndConnectionErrorsAsUnreachableAndParsesBootId() = runTest {
        var step = 0
        val engine = MockEngine { req ->
            assertTrue(req.url.encodedPath.endsWith("/v1/app/identity"))
            step += 1
            when (step) {
                1 -> respond(
                    content = """{"error":{"code":"rate_limited","message":"slow down"}}""",
                    status = HttpStatusCode.TooManyRequests,
                    headers = headersOf(HttpHeaders.ContentType, "application/json"),
                )
                2 -> throw IOException("socket closed")
                else -> respond(
                    content = """
                        {
                          "protocol_version": 1,
                          "fingerprint": "sha256:${"a".repeat(64)}",
                          "public_key_ed25519": "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=",
                          "public_base_url": "https://aura.example.com",
                          "nonce": "0123456789abcdef0123456789abcdef",
                          "signature": "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA==",
                          "boot_id": "boot-live-42"
                        }
                    """.trimIndent(),
                    status = HttpStatusCode.OK,
                    headers = headersOf(HttpHeaders.ContentType, "application/json"),
                )
            }
        }
        val api = AuraApiClient(engine)

        val r1 = probeServerBootId(api, "https://aura.example.com")
        assertFalse(r1.reachable)
        assertNull(r1.bootId)

        val r2 = probeServerBootId(api, "https://aura.example.com")
        assertFalse(r2.reachable)
        assertNull(r2.bootId)

        val r3 = probeServerBootId(api, "https://aura.example.com")
        assertTrue(r3.reachable)
        assertEquals("boot-live-42", r3.bootId)
    }

    @Test
    fun preservesCancellationException() = runTest {
        assertFailsWith<CancellationException> {
            waitForServerRestart(
                previousBootId = "boot-1",
                probe = { throw CancellationException("cancelled") },
                nowMs = { testScheduler.currentTime },
                sleepMs = {},
            )
        }
    }

    @Test
    fun identityProofDeserializesOptionalBootId() {
        val withBoot = AuraWireJson.decodeFromString<IdentityProof>(
            """
                {
                  "protocol_version": 1,
                  "fingerprint": "sha256:${"a".repeat(64)}",
                  "public_key_ed25519": "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=",
                  "public_base_url": "https://aura.example.com",
                  "nonce": "0123456789abcdef0123456789abcdef",
                  "signature": "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA==",
                  "boot_id": "boot-xyz"
                }
            """.trimIndent(),
        )
        assertEquals("boot-xyz", withBoot.bootId)

        val withoutBoot = AuraWireJson.decodeFromString<IdentityProof>(
            """
                {
                  "protocol_version": 1,
                  "fingerprint": "sha256:${"a".repeat(64)}",
                  "public_key_ed25519": "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=",
                  "public_base_url": "https://aura.example.com",
                  "nonce": "0123456789abcdef0123456789abcdef",
                  "signature": "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=="
                }
            """.trimIndent(),
        )
        assertNull(withoutBoot.bootId)
    }
}
