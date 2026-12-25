package dev.aura.mobile.domain

import dev.aura.mobile.crypto.HexCodec
import dev.aura.mobile.crypto.PlatformCrypto
import dev.aura.mobile.network.AuraApiClient
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.delay

const val RESTART_POLL_INTERVAL_MS: Long = 2_000L
const val RESTART_TIMEOUT_MS: Long = 60_000L
const val RESTART_LATE_MESSAGE: String = "Aura hasn't come back yet"

data class RestartProbeResult(
    val reachable: Boolean,
    val bootId: String? = null,
)

sealed interface ServerRestartOutcome {
    data class Restarted(val bootId: String?) : ServerRestartOutcome
    data object TimedOut : ServerRestartOutcome
}

suspend fun probeServerBootId(
    api: AuraApiClient,
    baseUrl: String,
): RestartProbeResult {
    return try {
        val nonceHex = HexCodec.encodeLower(PlatformCrypto.randomBytes(16))
        val proof = api.getIdentity(baseUrl, nonceHex)
        val clean = proof.bootId?.trim()?.takeIf { it.isNotEmpty() }
        RestartProbeResult(reachable = true, bootId = clean)
    } catch (c: CancellationException) {
        throw c
    } catch (_: Exception) {
        RestartProbeResult(reachable = false, bootId = null)
    }
}

suspend fun waitForServerRestart(
    previousBootId: String?,
    probe: suspend () -> RestartProbeResult,
    intervalMs: Long = RESTART_POLL_INTERVAL_MS,
    timeoutMs: Long = RESTART_TIMEOUT_MS,
    nowMs: () -> Long = { 0L },
    sleepMs: suspend (Long) -> Unit = { delay(it) },
): ServerRestartOutcome {
    val startedAt = nowMs()
    var elapsedBySleep = 0L
    var baselineBootId = previousBootId?.trim()?.takeIf { it.isNotEmpty() }
    var sawUnreachable = false

    fun currentElapsed(): Long = maxOf(elapsedBySleep, (nowMs() - startedAt).coerceAtLeast(0L))

    while (true) {
        val elapsedBeforeSleep = currentElapsed()
        if (elapsedBeforeSleep >= timeoutMs) {
            return ServerRestartOutcome.TimedOut
        }
        val waitMs = minOf(intervalMs, timeoutMs - elapsedBeforeSleep)
        sleepMs(waitMs)
        elapsedBySleep += waitMs

        val result = try {
            probe()
        } catch (c: CancellationException) {
            throw c
        } catch (_: Exception) {
            RestartProbeResult(reachable = false, bootId = null)
        }

        if (!result.reachable) {
            sawUnreachable = true
        } else if (baselineBootId != null) {
            val candidate = result.bootId?.trim()?.takeIf { it.isNotEmpty() }
            if (candidate != null && candidate != baselineBootId) {
                return ServerRestartOutcome.Restarted(candidate)
            }
        } else if (sawUnreachable) {
            return ServerRestartOutcome.Restarted(result.bootId?.trim()?.takeIf { it.isNotEmpty() })
        } else {
            val candidate = result.bootId?.trim()?.takeIf { it.isNotEmpty() }
            if (candidate != null) {
                baselineBootId = candidate
            }
        }

        if (currentElapsed() >= timeoutMs) {
            return ServerRestartOutcome.TimedOut
        }
    }
}
