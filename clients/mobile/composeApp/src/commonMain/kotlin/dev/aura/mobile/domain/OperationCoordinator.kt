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
    ): OperationExecuteOutcome {
        val paired = requireNotNull(credentialStore.load()) { "device not paired" }
        val unlockProof = if (preview.unlockRequired) {
            val challenge = if (!forceRefreshChallenge && preview.unlockChallenge != null) {
                preview.unlockChallenge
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
            val riskLabel = when (preview.risk) {
                "trust_grant" -> "Permission grant"
                "destructive" -> "Destructive action"
                else -> preview.risk
            }
            val sig = hardwareKeyStore.signApprovalUnlock(
                canonicalMessage = canonicalBytes,
                promptTitle = "Confirm ${preview.operationId}",
                promptSubtitle = "Verify hardware unlock proof ($riskLabel)",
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
}
