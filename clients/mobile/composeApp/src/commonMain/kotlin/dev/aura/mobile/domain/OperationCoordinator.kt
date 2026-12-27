package dev.aura.mobile.domain

import dev.aura.mobile.crypto.AuraCrypto
import dev.aura.mobile.crypto.HexCodec
import dev.aura.mobile.crypto.PlatformCrypto
import dev.aura.mobile.network.AuraApiClient
import dev.aura.mobile.protocol.CommandCatalog
import dev.aura.mobile.protocol.CommandCatalogFetchResult
import dev.aura.mobile.protocol.CommandCatalogSnapshot
import dev.aura.mobile.protocol.OperationChallengeRequest
import dev.aura.mobile.protocol.OperationExecuteOutcome
import dev.aura.mobile.protocol.OperationExecuteRequest
import dev.aura.mobile.protocol.OperationPreviewRequest
import dev.aura.mobile.protocol.OperationPreviewView
import dev.aura.mobile.protocol.UnlockProof
import dev.aura.mobile.security.HardwareKeyStore
import dev.aura.mobile.security.SecureCredentialStore
import dev.aura.mobile.storage.AuraLocalStore
import kotlinx.serialization.json.JsonElement

class OperationCoordinator(
    private val api: AuraApiClient,
    private val hardwareKeyStore: HardwareKeyStore,
    private val credentialStore: SecureCredentialStore,
    private val localStore: AuraLocalStore,
    private val nowMs: () -> Long = { 0L },
) {
    suspend fun loadCachedCatalog(): CommandCatalogSnapshot? = localStore.loadCommandCatalog()

    suspend fun refreshCommandCatalog(): CommandCatalog? {
        val paired = credentialStore.load() ?: return null
        val cached = localStore.loadCommandCatalog()
        return when (val res = api.getCommandCatalog(paired.baseUrl, paired.credential, cached?.etag)) {
            CommandCatalogFetchResult.NotModified -> cached?.catalog
            is CommandCatalogFetchResult.Updated -> {
                val snapshot = CommandCatalogSnapshot(
                    etag = res.etag,
                    catalog = res.catalog,
                    updatedAtMs = nowMs(),
                )
                localStore.saveCommandCatalog(snapshot)
                res.catalog
            }
        }
    }

    suspend fun preview(
        operationId: String,
        input: JsonElement? = null,
        sessionId: String? = null,
    ): OperationPreviewView {
        val paired = requireNotNull(credentialStore.load()) { "device not paired" }
        return api.previewOperation(
            baseUrl = paired.baseUrl,
            credential = paired.credential,
            operationId = operationId,
            request = OperationPreviewRequest(input = input, sessionId = sessionId?.ifBlank { null }),
        )
    }

    suspend fun execute(
        operationId: String,
        input: JsonElement? = null,
        sessionId: String? = null,
        idempotencyKey: String? = null,
    ): OperationExecuteOutcome {
        val paired = requireNotNull(credentialStore.load()) { "device not paired" }
        val key = idempotencyKey ?: "op_${HexCodec.encodeLower(PlatformCrypto.randomBytes(12))}"
        return api.executeOperation(
            baseUrl = paired.baseUrl,
            credential = paired.credential,
            operationId = operationId,
            request = OperationExecuteRequest(input = input, sessionId = sessionId?.ifBlank { null }),
            idempotencyKey = key,
        )
    }

    suspend fun confirmAndExecute(
        preview: OperationPreviewView,
        sessionId: String? = null,
        forceRefreshChallenge: Boolean = false,
        promptTitle: String? = null,
        promptSubtitle: String? = null,
    ): OperationExecuteOutcome {
        val paired = requireNotNull(credentialStore.load()) { "device not paired" }
        val unlockProof = if (preview.unlockRequired) {
            val existing = preview.unlockChallenge
            val challenge = if (!forceRefreshChallenge && existing != null && !isChallengeExpired(existing.expiresAt, nowMs())) {
                existing
            } else {
                api.createOperationChallenge(
                    baseUrl = paired.baseUrl,
                    credential = paired.credential,
                    operationId = preview.operationId,
                    request = OperationChallengeRequest(
                        requestDigest = preview.requestDigest,
                        previewDigest = preview.previewDigest,
                    ),
                )
            }
            val canonicalBytes = AuraCrypto.buildOperationUnlockMessage(
                operationId = challenge.operationId,
                deviceId = challenge.deviceId,
                requestDigest = challenge.requestDigest,
                previewDigest = challenge.previewDigest,
                nonce = challenge.nonce,
            )
            val resolvedTitle = promptTitle?.trim()?.takeIf { it.isNotEmpty() }
                ?: defaultUnlockPromptTitle(preview.operationId)
            val resolvedSubtitle = promptSubtitle?.trim()?.takeIf { it.isNotEmpty() }
                ?: defaultUnlockPromptSubtitle(preview.risk)
            val sig = hardwareKeyStore.signApprovalUnlock(
                canonicalMessage = canonicalBytes,
                promptTitle = resolvedTitle,
                promptSubtitle = resolvedSubtitle,
            )
            UnlockProof(
                nonce = challenge.nonce,
                sigFormat = sig.sigFormat,
                signatureB64 = sig.signatureB64,
            )
        } else {
            null
        }
        val key = "op_${HexCodec.encodeLower(PlatformCrypto.randomBytes(12))}"
        return api.executeOperation(
            baseUrl = paired.baseUrl,
            credential = paired.credential,
            operationId = preview.operationId,
            request = OperationExecuteRequest(
                input = preview.input,
                sessionId = sessionId?.ifBlank { null },
                previewDigest = preview.previewDigest.ifBlank { null },
                unlockProof = unlockProof,
            ),
            idempotencyKey = key,
        )
    }

    private fun defaultUnlockPromptTitle(operationId: String): String = when (operationId) {
        "sessions.rewind" -> "Go back to before this"
        "pairing.approve" -> "Allow guest"
        "goals.approve" -> "Start goal"
        "goals.cancel" -> "Stop goal"
        "improve.decide" -> "Confirm improvement"
        "workflow.approve", "workflow.proposal.approve" -> "Approve routine"
        else -> {
            val words = operationId
                .split('.', '_', '-')
                .filter { it.isNotBlank() }
                .joinToString(" ")
                .replaceFirstChar { it.uppercase() }
            if (words.isNotBlank()) "Confirm $words" else "Confirm action"
        }
    }

    private fun defaultUnlockPromptSubtitle(risk: String): String = when (risk) {
        "trust_grant" -> "Confirm granting this permission"
        "destructive" -> "Confirm this change"
        else -> "Confirm to continue"
    }

    internal fun isChallengeExpired(expiresAtIso: String, nowEpochMs: Long): Boolean {
        if (nowEpochMs <= 0L || expiresAtIso.isBlank()) return false
        val expiresMs = parseIso8601EpochMs(expiresAtIso) ?: return false
        return nowEpochMs >= (expiresMs - 5_000L)
    }

    private fun parseIso8601EpochMs(raw: String): Long? {
        val m = ISO_REGEX.matchEntire(raw.trim()) ?: return null
        val year = m.groupValues[1].toIntOrNull() ?: return null
        val month = m.groupValues[2].toIntOrNull() ?: return null
        val day = m.groupValues[3].toIntOrNull() ?: return null
        val hour = m.groupValues[4].toIntOrNull() ?: return null
        val minute = m.groupValues[5].toIntOrNull() ?: return null
        val second = m.groupValues[6].toIntOrNull() ?: return null
        if (month !in 1..12 || day !in 1..31 || hour !in 0..23 || minute !in 0..59 || second !in 0..59) return null
        val days = daysSinceEpoch(year, month, day)
        return ((days * 86_400L) + (hour * 3_600L) + (minute * 60L) + second) * 1_000L
    }

    private fun daysSinceEpoch(year: Int, month: Int, day: Int): Long {
        val y = if (month <= 2) year - 1 else year
        val era = if (y >= 0) y / 400 else (y - 399) / 400
        val yoe = y - era * 400
        val doy = (153 * (month + if (month > 2) -3 else 9) + 2) / 5 + day - 1
        val doe = yoe * 365 + yoe / 4 - yoe / 100 + doy
        return era * 146_097L + doe - 719_468L
    }

    companion object {
        private val ISO_REGEX = Regex("""^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2}):(\d{2})(?:\.\d+)?Z$""")
    }
}
