package dev.aura.mobile.domain

import dev.aura.mobile.crypto.AuraCrypto
import dev.aura.mobile.crypto.HexCodec
import dev.aura.mobile.crypto.IdentityVerificationException
import dev.aura.mobile.crypto.PairingUri
import dev.aura.mobile.crypto.PlatformCrypto
import dev.aura.mobile.network.AuraApiClient
import dev.aura.mobile.network.AuraRealtimeClient
import dev.aura.mobile.network.ClientRuntimeInfo
import dev.aura.mobile.protocol.AppApiException
import dev.aura.mobile.protocol.ApprovalCardView
import dev.aura.mobile.protocol.ClientUpgradeRequiredException
import dev.aura.mobile.protocol.InboxEffectMarkRequest
import dev.aura.mobile.protocol.InboxEffectMarkResponse
import dev.aura.mobile.protocol.InboxItem
import dev.aura.mobile.protocol.NodeResumeRequest
import dev.aura.mobile.protocol.NodeResumeResponse
import dev.aura.mobile.protocol.OperationChallengeRequest
import dev.aura.mobile.protocol.OperationChallengeView
import dev.aura.mobile.protocol.OperationPreviewRequest
import dev.aura.mobile.protocol.PairRedeemRequest
import dev.aura.mobile.protocol.ResolveApprovalRequest
import dev.aura.mobile.protocol.ResolveApprovalResponse
import dev.aura.mobile.protocol.SendMessageAboutPayload
import dev.aura.mobile.protocol.SendMessageOutcome
import dev.aura.mobile.protocol.SendMessageRequest
import dev.aura.mobile.protocol.UnlockProof
import dev.aura.mobile.relay.RelayProtocol
import dev.aura.mobile.relay.RelayProtocolException
import dev.aura.mobile.relay.RelayRouteConfig
import dev.aura.mobile.relay.RelayTransportManager
import dev.aura.mobile.relay.RelayUnavailableOnPlatformException
import dev.aura.mobile.relay.decodeRelayPubKey
import dev.aura.mobile.relay.isRelayCryptoSupported
import dev.aura.mobile.relay.toRelayRouteConfig
import dev.aura.mobile.security.BiometricCancelledException
import dev.aura.mobile.security.HardwareKeyStore
import dev.aura.mobile.security.PairedDeviceState
import dev.aura.mobile.security.SecureCredentialStore
import dev.aura.mobile.security.SecureStorageUnavailableException
import dev.aura.mobile.storage.AuraLocalStore
import dev.aura.mobile.storage.OutboxMessage
import dev.aura.mobile.storage.OutboxState
import dev.aura.mobile.ui.state.parseRfc3339EpochMs
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.delay
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

data class VerifiedPairingServer(
    val uri: PairingUri,
    val serverFingerprint: String,
    val canonicalBaseUrl: String,
    val apiLevel: Int = 1,
)

data class PendingPairingRequest(
    val server: VerifiedPairingServer,
    val requestId: String,
    val pollToken: String,
    val expiresAt: String,
    val deviceName: String,
    val publicKeyAlg: String,
    val matchNumber: String = "",
    val requestedCapabilities: List<String> = OWNER_PAIRING_CAPABILITIES,
)

val OWNER_PAIRING_CAPABILITIES: List<String> = listOf(
    "chat",
    "approvals",
    "notifications",
    "voice",
    "vision",
    "canvas",
    "nodes",
    "desktop-use",
    "config_admin",
)

class PairingCoordinator(
    private val api: AuraApiClient,
    private val hardwareKeyStore: HardwareKeyStore,
    private val credentialStore: SecureCredentialStore,
    private val relayManager: RelayTransportManager? = null,
    private val isCryptoSupported: () -> Boolean = { isRelayCryptoSupported() },
    private val nowMs: () -> Long = { ClientRuntimeInfo.epochNowMs },
    private val isolatedRelayApiFactory: (suspend (RelayRouteConfig) -> AuraApiClient)? = null,
) {
    companion object {
        const val DEFAULT_PAIR_POLL_TIMEOUT_MS: Long = 10 * 60_000L
        private const val MAX_PAIR_POLL_ATTEMPTS: Int = 600
    }
    suspend fun verifyServerFromUri(rawUri: String): VerifiedPairingServer {
        val parsed = PairingUri.parse(rawUri)
        if (parsed.hasRelay) {
            if (!isCryptoSupported()) {
                throw RelayUnavailableOnPlatformException()
            }
            val relayUrl = parsed.relayUrl ?: throw IllegalArgumentException("pairing URI missing relay URL")
            val routeId = parsed.relayRouteId ?: throw IllegalArgumentException("pairing URI missing relay route")
            val rpk = parsed.relayStaticPubKeyB64Url ?: throw IllegalArgumentException("pairing URI missing relay key")
            relayManager?.registerTransientRoute(
                originUrl = parsed.serverUrl,
                relayUrl = relayUrl,
                routeId = routeId,
                staticPubKeyB64Url = rpk,
            )
        }
        return try {
            val nonce = AuraCrypto.generateChallengeNonceHex(16)
            val proof = api.getIdentity(parsed.serverUrl, nonce)
            AuraCrypto.verifyIdentityProof(
                proof = proof,
                expectedNonceHex = nonce,
                expectedFingerprint = parsed.serverFingerprint,
                expectedBaseUrl = parsed.serverUrl,
                expectedRelayRouteId = parsed.relayRouteId,
                expectedRelayStaticPubKeyB64Url = parsed.relayStaticPubKeyB64Url,
            )
            VerifiedPairingServer(
                uri = parsed,
                serverFingerprint = parsed.serverFingerprint,
                canonicalBaseUrl = parsed.serverUrl,
                apiLevel = proof.apiLevel ?: 1,
            )
        } catch (c: CancellationException) {
            if (parsed.hasRelay) {
                withContext(NonCancellable) {
                    relayManager?.clearTransientRoute()
                }
            }
            throw c
        } catch (e: Exception) {
            if (parsed.hasRelay) {
                relayManager?.clearTransientRoute()
            }
            throw e
        }
    }

    suspend fun clearTransientPairingRoute() {
        relayManager?.clearTransientRoute()
    }

    suspend fun redeem(
        server: VerifiedPairingServer,
        deviceName: String,
        platform: String,
        requestedCapabilities: List<String> = OWNER_PAIRING_CAPABILITIES,
    ): PendingPairingRequest {
        return try {
            val key = hardwareKeyStore.ensureUnlockKeyPair()
            val matchField = if (server.apiLevel >= AuraCrypto.PAIR_MATCH_MIN_API_LEVEL) 1 else null
            val resp = api.redeemPairing(
                baseUrl = server.canonicalBaseUrl,
                request = PairRedeemRequest(
                    setupCode = server.uri.setupCode,
                    deviceName = deviceName.trim(),
                    platform = platform,
                    publicKeyAlg = key.algorithm,
                    publicKeyB64 = key.publicKeyB64,
                    requestedCapabilities = requestedCapabilities,
                    match = matchField,
                ),
            )
            val matchNumber = AuraCrypto.computePairMatchNumber(
                requestId = resp.requestId,
                keyAlg = key.algorithm,
                publicKeyB64 = key.publicKeyB64,
                serverFingerprint = server.serverFingerprint,
            )
            PendingPairingRequest(
                server = server,
                requestId = resp.requestId,
                pollToken = resp.pollToken,
                expiresAt = resp.expiresAt,
                deviceName = deviceName.trim(),
                publicKeyAlg = key.algorithm,
                matchNumber = matchNumber,
                requestedCapabilities = requestedCapabilities,
            )
        } catch (c: CancellationException) {
            if (server.uri.hasRelay) {
                withContext(NonCancellable) {
                    relayManager?.clearTransientRoute()
                }
            }
            throw c
        } catch (e: Exception) {
            if (server.uri.hasRelay) {
                relayManager?.clearTransientRoute()
            }
            throw e
        }
    }

    suspend fun pollOnce(pending: PendingPairingRequest): PairPollOutcome {
        val status = api.pollPairingStatus(
            baseUrl = pending.server.canonicalBaseUrl,
            requestId = pending.requestId,
            pollToken = pending.pollToken,
        )
        return when (status.state) {
            "pending" -> PairPollOutcome.Pending
            "approved" -> {
                val deviceId = status.deviceId
                    ?: throw IllegalStateException("approved pairing missing device_id")
                val credential = status.credential
                    ?: throw IllegalStateException("approved pairing missing credential")
                val rpkB64 = pending.server.uri.relayStaticPubKeyB64Url?.let { rawUrl ->
                    PlatformCrypto.base64Encode(PlatformCrypto.base64UrlDecode(rawUrl))
                }
                val state = PairedDeviceState(
                    baseUrl = pending.server.canonicalBaseUrl,
                    serverFingerprint = pending.server.serverFingerprint,
                    deviceId = deviceId,
                    credential = credential,
                    deviceName = pending.deviceName,
                    publicKeyAlg = pending.publicKeyAlg,
                    capabilities = pending.requestedCapabilities,
                    relayUrl = pending.server.uri.relayUrl,
                    relayRouteId = pending.server.uri.relayRouteId,
                    relayStaticPubKeyB64 = rpkB64,
                    serverName = pending.server.uri.computerName,
                )
                credentialStore.save(state)
                relayManager?.setPersistentRoute(state.toRelayRouteConfig())
                relayManager?.clearTransientRoute()
                PairPollOutcome.Approved(state)
            }
            "rejected" -> {
                relayManager?.clearTransientRoute()
                PairPollOutcome.Rejected
            }
            "expired" -> {
                relayManager?.clearTransientRoute()
                PairPollOutcome.Expired
            }
            else -> PairPollOutcome.Pending
        }
    }

    suspend fun pollUntilSettled(
        pending: PendingPairingRequest,
        intervalMs: Long = 2_000L,
        maxAttempts: Int = MAX_PAIR_POLL_ATTEMPTS,
        onTransientError: ((Throwable) -> Unit)? = null,
        onRecoveredFromError: (() -> Unit)? = null,
    ): PairPollOutcome {
        val deadlineMs = parseRfc3339EpochMs(pending.expiresAt) ?: (nowMs() + DEFAULT_PAIR_POLL_TIMEOUT_MS)
        var attempts = 0
        try {
            while (attempts < maxAttempts) {
                attempts++
                try {
                    val outcome = pollOnce(pending)
                    if (outcome !is PairPollOutcome.Pending) return outcome
                    onRecoveredFromError?.invoke()
                } catch (c: CancellationException) {
                    throw c
                } catch (e: AppApiException) {
                    if (e.statusCode in setOf(400, 401, 403, 404, 409, 410)) {
                        throw e
                    }
                    onTransientError?.invoke(e)
                } catch (e: ClientUpgradeRequiredException) {
                    throw e
                } catch (e: IdentityVerificationException) {
                    throw e
                } catch (e: Exception) {
                    onTransientError?.invoke(e)
                }
                if (nowMs() >= deadlineMs) {
                    break
                }
                delay(intervalMs)
            }
            if (pending.server.uri.hasRelay) {
                relayManager?.clearTransientRoute()
            }
            return PairPollOutcome.Expired
        } catch (c: CancellationException) {
            if (pending.server.uri.hasRelay) {
                withContext(NonCancellable) {
                    relayManager?.clearTransientRoute()
                }
            }
            throw c
        } catch (e: Exception) {
            if (pending.server.uri.hasRelay) {
                relayManager?.clearTransientRoute()
            }
            throw e
        }
    }

    suspend fun checkAndMigrateRelayAddress(paired: PairedDeviceState): PairedDeviceState? {
        val currentRelayUrl = paired.relayUrl?.trim()?.takeIf { it.isNotEmpty() } ?: return null
        val routeId = paired.relayRouteId?.trim()?.lowercase()?.takeIf { RelayProtocol.isValidRouteId(it) }
            ?: return null
        val rpkStr = paired.relayStaticPubKeyB64?.trim()?.takeIf { it.isNotEmpty() } ?: return null
        val rpkRaw = try {
            decodeRelayPubKey(rpkStr)
        } catch (_: IllegalArgumentException) {
            return null
        }

        val status = try {
            api.getRelayStatus(paired.baseUrl, paired.credential)
        } catch (c: CancellationException) {
            throw c
        } catch (_: Exception) {
            return null
        }
        if (!status.enabled) return null
        if (status.routeId.isNotBlank() && !status.routeId.trim().equals(routeId, ignoreCase = true)) {
            return null
        }
        val candidateRaw = status.relayUrl.trim().takeIf { it.isNotEmpty() } ?: return null
        val currentNormalized = try {
            RelayProtocol.normalizeRelayWssUrl(currentRelayUrl, allowLoopbackWs = true)
        } catch (_: IllegalArgumentException) {
            return null
        }
        val candidateNormalized = try {
            RelayProtocol.normalizeRelayWssUrl(candidateRaw, allowLoopbackWs = true)
        } catch (_: IllegalArgumentException) {
            return null
        }
        if (candidateNormalized == currentNormalized) {
            return null
        }

        val syntheticOrigin = RelayProtocol.relaySyntheticOrigin(routeId)
        val rpkB64Url = PlatformCrypto.base64UrlEncode(rpkRaw)
        val candidateRoute = RelayRouteConfig(
            originHost = "$routeId${RelayProtocol.SYNTHETIC_HOST_SUFFIX}",
            relayUrl = candidateNormalized,
            routeId = routeId,
            staticPubKey32 = rpkRaw,
            isSyntheticOnly = true,
        )

        val probeApi = when {
            isolatedRelayApiFactory != null -> isolatedRelayApiFactory.invoke(candidateRoute)
            relayManager != null -> AuraApiClient(relayManager.createIsolatedRelayEngine(candidateRoute))
            else -> return null
        }
        try {
            val nonce = AuraCrypto.generateChallengeNonceHex(16)
            val proof = probeApi.getIdentity(syntheticOrigin, nonce)
            AuraCrypto.verifyIdentityProof(
                proof = proof,
                expectedNonceHex = nonce,
                expectedFingerprint = paired.serverFingerprint,
                expectedBaseUrl = syntheticOrigin,
                expectedRelayRouteId = routeId,
                expectedRelayStaticPubKeyB64Url = rpkB64Url,
            )
        } catch (c: CancellationException) {
            throw c
        } catch (_: Exception) {
            return null
        } finally {
            probeApi.close()
        }

        val updated = paired.copy(relayUrl = candidateNormalized)
        credentialStore.save(updated)
        relayManager?.setPersistentRoute(updated.toRelayRouteConfig())
        return updated
    }
}

sealed interface PairPollOutcome {
    data object Pending : PairPollOutcome
    data class Approved(val state: PairedDeviceState) : PairPollOutcome
    data object Rejected : PairPollOutcome
    data object Expired : PairPollOutcome
}

data class FlushedOutboxResult(
    val sessionId: String,
    val outcome: SendMessageOutcome,
)

class OutboxCoordinator(
    private val api: AuraApiClient,
    private val localStore: AuraLocalStore,
    private val credentialStore: SecureCredentialStore,
    private val nowMs: () -> Long,
) {
    private val flushMutex = Mutex()

    suspend fun enqueue(
        sessionId: String,
        text: String,
        attachmentIds: List<String> = emptyList(),
        tierHint: String? = null,
        effortHint: String? = null,
        skill: String? = null,
        projectId: String? = null,
        about: SendMessageAboutPayload? = null,
    ): OutboxMessage {
        val key = "msg_${HexCodec.encodeLower(PlatformCrypto.randomBytes(16))}"
        val message = OutboxMessage(
            idempotencyKey = key,
            sessionId = sessionId,
            text = text,
            attachmentIds = attachmentIds,
            tierHint = tierHint,
            effortHint = effortHint,
            skill = skill,
            projectId = projectId?.trim()?.takeIf { it.isNotEmpty() },
            about = about,
            state = OutboxState.QUEUED,
            attempts = 0,
            createdAtMs = nowMs(),
        )
        localStore.enqueueOutbox(message)
        return message
    }

    suspend fun flushAll(): Int = flushAllDetailed().size

    suspend fun flushAllDetailed(): List<FlushedOutboxResult> = flushMutex.withLock {
        val paired = credentialStore.load() ?: return@withLock emptyList()
        val pending = localStore.listPendingOutbox()
        val results = mutableListOf<FlushedOutboxResult>()
        for (item in pending) {
            val nextAttempts = item.attempts + 1
            localStore.markOutboxState(item.idempotencyKey, OutboxState.SENDING, nextAttempts)
            try {
                val outcome = api.sendMessageOutcome(
                    baseUrl = paired.baseUrl,
                    credential = paired.credential,
                    sessionId = item.sessionId,
                    request = SendMessageRequest(
                        text = item.text.ifBlank { null },
                        attachmentIds = item.attachmentIds.ifEmpty { null },
                        tierHint = item.tierHint,
                        effortHint = item.effortHint,
                        skill = item.skill,
                        projectId = item.projectId?.takeIf { it.isNotBlank() },
                        about = item.about,
                    ),
                    idempotencyKey = item.idempotencyKey,
                )
                localStore.markOutboxState(item.idempotencyKey, OutboxState.SENT, nextAttempts)
                results.add(FlushedOutboxResult(sessionId = item.sessionId, outcome = outcome))
            } catch (c: CancellationException) {
                throw c
            } catch (e: AppApiException) {
                if (e.isRevokedOrExpired) {
                    throw e
                }
                val isProjectConflict = e.statusCode == 409 && (
                    e.errorCode == "project_archived" ||
                        e.errorCode == "project_root_unavailable" ||
                        e.errorCode == "remote_node_offline" ||
                        e.errorCode == "remote_node_halted" ||
                        e.errorCode == "remote_node_manifest_drift"
                    )
                val terminal = e.statusCode in 400..499 && e.statusCode != 429
                val errorText = when (e.errorCode) {
                    "project_archived" -> "Project is archived. Unarchive it or switch to General."
                    "project_root_unavailable" -> "Project folder is unavailable on Station. Check the folder path or switch projects."
                    "remote_node_offline" -> "Target node is offline. Switch to General or reconnect the node."
                    "remote_node_halted" -> "Target node is halted by Panic Kill-Switch. Resume the node or switch projects."
                    "remote_node_manifest_drift" -> "Target node folder configuration drifted. Re-approve folders in Devices & Nodes."
                    else -> e.message
                }
                localStore.markOutboxState(
                    idempotencyKey = item.idempotencyKey,
                    state = if (terminal) OutboxState.FAILED else OutboxState.QUEUED,
                    attempts = nextAttempts,
                    lastError = errorText,
                )
                if (isProjectConflict) {
                    throw e
                }
                if (!terminal) break
            } catch (e: Exception) {
                localStore.markOutboxState(
                    idempotencyKey = item.idempotencyKey,
                    state = OutboxState.QUEUED,
                    attempts = nextAttempts,
                    lastError = e.message,
                )
                break
            }
        }
        results
    }
}

class ApprovalCoordinator(
    private val api: AuraApiClient,
    private val hardwareKeyStore: HardwareKeyStore,
    private val credentialStore: SecureCredentialStore,
    private val localStore: AuraLocalStore,
) {
    suspend fun loadDetail(tokenId: String): ApprovalCardView {
        val paired = requireNotNull(credentialStore.load()) { "device not paired" }
        val detail = api.getApproval(paired.baseUrl, paired.credential, tokenId)
        localStore.upsertApproval(detail)
        return detail
    }

    suspend fun reject(card: ApprovalCardView, note: String? = null): ResolveApprovalResponse {
        val paired = requireNotNull(credentialStore.load()) { "device not paired" }
        val response = api.resolveApproval(
            baseUrl = paired.baseUrl,
            credential = paired.credential,
            tokenId = card.tokenId,
            request = ResolveApprovalRequest(
                action = "reject",
                argumentsDigest = card.argumentsDigest,
                previewDigest = card.previewDigest.ifBlank { null },
                unlockProof = null,
                note = note?.trim()?.takeIf { it.isNotEmpty() },
            ),
        )
        localStore.upsertApproval(card.copy(state = "resolved", decision = response.decision))
        return response
    }

    suspend fun approve(
        card: ApprovalCardView,
        action: String = "approve",
    ): ResolveApprovalResponse {
        require(action == "approve" || action == "allow_standing" || action == "allow_scoped") {
            "unsupported approval action: $action"
        }
        val paired = requireNotNull(credentialStore.load()) { "device not paired" }
        val unlockProof = if (card.unlockRequired) {
            val challenge = api.createApprovalChallenge(paired.baseUrl, paired.credential, card.tokenId, action = action)
            val canonicalBytes = AuraCrypto.buildApprovalUnlockMessage(
                tokenId = challenge.tokenId,
                deviceId = challenge.deviceId,
                argumentsDigest = challenge.argumentsDigest,
                previewDigest = challenge.previewDigest,
                nonce = challenge.nonce,
                action = action,
            )
            val sig = hardwareKeyStore.signApprovalUnlock(
                canonicalMessage = canonicalBytes,
                promptTitle = card.ask?.title?.takeIf { it.isNotBlank() } ?: "Allow this action",
                promptSubtitle = "Confirm to continue",
            )
            UnlockProof(
                nonce = challenge.nonce,
                sigFormat = sig.sigFormat,
                signatureB64 = sig.signatureB64,
            )
        } else {
            null
        }

        val response = api.resolveApproval(
            baseUrl = paired.baseUrl,
            credential = paired.credential,
            tokenId = card.tokenId,
            request = ResolveApprovalRequest(
                action = action,
                argumentsDigest = card.argumentsDigest,
                previewDigest = card.previewDigest.ifBlank { null },
                unlockProof = unlockProof,
            ),
        )
        localStore.upsertApproval(card.copy(state = "resolved", decision = response.decision))
        return response
    }

    suspend fun resolveInboxApproval(
        item: InboxItem,
        action: String,
        note: String? = null,
    ): ResolveApprovalResponse {
        require(action == "approve" || action == "reject" || action == "allow_standing" || action == "allow_scoped") {
            "unsupported approval action: $action"
        }
        val paired = requireNotNull(credentialStore.load()) { "device not paired" }
        val tokenId = item.tokenId.ifBlank { item.id }
        val unlockProof = if (
            item.unlockRequired &&
            (action == "approve" || action == "allow_standing" || action == "allow_scoped")
        ) {
            val challenge = api.createApprovalChallenge(paired.baseUrl, paired.credential, tokenId, action = action)
            val canonicalBytes = AuraCrypto.buildApprovalUnlockMessage(
                tokenId = challenge.tokenId,
                deviceId = challenge.deviceId,
                argumentsDigest = challenge.argumentsDigest,
                previewDigest = challenge.previewDigest,
                nonce = challenge.nonce,
                action = action,
            )
            val sig = hardwareKeyStore.signApprovalUnlock(
                canonicalMessage = canonicalBytes,
                promptTitle = item.title.ifBlank { "Allow this action" },
                promptSubtitle = "Confirm to continue",
            )
            UnlockProof(
                nonce = challenge.nonce,
                sigFormat = sig.sigFormat,
                signatureB64 = sig.signatureB64,
            )
        } else {
            null
        }
        return api.resolveApproval(
            baseUrl = paired.baseUrl,
            credential = paired.credential,
            tokenId = tokenId,
            request = ResolveApprovalRequest(
                action = action,
                argumentsDigest = item.requestDigest,
                previewDigest = item.previewDigest.ifBlank { null },
                unlockProof = unlockProof,
                note = note?.trim()?.takeIf { it.isNotEmpty() },
            ),
        )
    }

    suspend fun markInboxEffectWithUnlock(
        item: InboxItem,
        succeeded: Boolean,
    ): InboxEffectMarkResponse {
        val paired = requireNotNull(credentialStore.load()) { "device not paired" }
        val intentId = item.unsure?.intentId?.ifBlank { null } ?: item.id
        val outcome = if (succeeded) "succeeded" else "failed"
        val challenge = api.challengeInboxEffect(paired.baseUrl, paired.credential, intentId, outcome)
        val opId = challenge.operationId.ifBlank { "inbox.effect.mark" }
        val deviceId = challenge.deviceId.ifBlank { paired.deviceId }
        val canonicalBytes = AuraCrypto.buildOperationUnlockMessage(
            operationId = opId,
            deviceId = deviceId,
            requestDigest = challenge.requestDigest,
            previewDigest = challenge.previewDigest,
            nonce = challenge.nonce,
        )
        val sig = hardwareKeyStore.signApprovalUnlock(
            canonicalMessage = canonicalBytes,
            promptTitle = item.title.ifBlank { "Confirm what happened" },
            promptSubtitle = if (succeeded) "Confirm this was sent" else "Confirm this was not sent",
        )
        return api.markInboxEffect(
            baseUrl = paired.baseUrl,
            credential = paired.credential,
            id = intentId,
            request = InboxEffectMarkRequest(
                outcome = outcome,
                succeeded = succeeded,
                requestDigest = challenge.requestDigest.ifBlank { null },
                previewDigest = challenge.previewDigest.ifBlank { null },
                unlockProof = UnlockProof(
                    nonce = challenge.nonce,
                    sigFormat = sig.sigFormat,
                    signatureB64 = sig.signatureB64,
                ),
            ),
        )
    }

    suspend fun resumeNodeWithBiometric(
        deviceId: String,
        deviceDisplayName: String = deviceId,
    ): NodeResumeResponse {
        val paired = requireNotNull(credentialStore.load()) { "device not paired" }
        val preview = api.previewOperation(
            baseUrl = paired.baseUrl,
            credential = paired.credential,
            operationId = "nodes.resume",
            request = OperationPreviewRequest(
                input = buildJsonObject { put("device_id", deviceId) },
            ),
        )
        require(preview.requestDigest.length == 64 && preview.previewDigest.length == 64) {
            "nodes.resume preview missing canonical digests"
        }
        val challenge = preview.unlockChallenge ?: api.createOperationChallenge(
            baseUrl = paired.baseUrl,
            credential = paired.credential,
            operationId = "nodes.resume",
            request = OperationChallengeRequest(
                requestDigest = preview.requestDigest,
                previewDigest = preview.previewDigest,
            ),
        )
        require(challenge.nonce.length >= 32) {
            "nodes.resume server challenge missing nonce"
        }
        val canonicalBytes = AuraCrypto.buildOperationUnlockMessage(
            operationId = challenge.operationId.ifBlank { "nodes.resume" },
            deviceId = challenge.deviceId.ifBlank { paired.deviceId },
            requestDigest = challenge.requestDigest.ifBlank { preview.requestDigest },
            previewDigest = challenge.previewDigest.ifBlank { preview.previewDigest },
            nonce = challenge.nonce,
        )
        val sig = hardwareKeyStore.signApprovalUnlock(
            canonicalMessage = canonicalBytes,
            promptTitle = "Resume $deviceDisplayName",
            promptSubtitle = "Verify biometrics to clear Panic Halt on this node",
        )
        val proof = UnlockProof(
            nonce = challenge.nonce,
            sigFormat = sig.sigFormat,
            signatureB64 = sig.signatureB64,
        )
        return api.resumeNode(
            baseUrl = paired.baseUrl,
            credential = paired.credential,
            deviceId = deviceId,
            request = NodeResumeRequest(
                requestDigest = preview.requestDigest,
                previewDigest = preview.previewDigest,
                unlockProof = proof,
            ),
        )
    }

    suspend fun signStationFolderUnlock(
        existingChallenge: OperationChallengeView?,
        requestDigest: String,
        previewDigest: String,
        promptTitle: String,
        promptSubtitle: String,
    ): UnlockProof {
        val paired = requireNotNull(credentialStore.load()) { "device not paired" }
        val challenge = existingChallenge?.takeIf { it.nonce.length >= 32 }
            ?: api.createOperationChallenge(
                baseUrl = paired.baseUrl,
                credential = paired.credential,
                operationId = "projects.approve_station_folder",
                request = OperationChallengeRequest(
                    requestDigest = requestDigest,
                    previewDigest = previewDigest,
                ),
            )
        require(challenge.nonce.length >= 32) {
            "station folder unlock challenge missing nonce"
        }
        val canonicalBytes = AuraCrypto.buildOperationUnlockMessage(
            operationId = challenge.operationId.ifBlank { "projects.approve_station_folder" },
            deviceId = challenge.deviceId.ifBlank { paired.deviceId },
            requestDigest = challenge.requestDigest.ifBlank { requestDigest },
            previewDigest = challenge.previewDigest.ifBlank { previewDigest },
            nonce = challenge.nonce,
        )
        val sig = hardwareKeyStore.signApprovalUnlock(
            canonicalMessage = canonicalBytes,
            promptTitle = promptTitle,
            promptSubtitle = promptSubtitle,
        )
        return UnlockProof(
            nonce = challenge.nonce,
            sigFormat = sig.sigFormat,
            signatureB64 = sig.signatureB64,
        )
    }

    suspend fun signWebQrLoginApproval(
        loginId: String,
        choice: String,
        stay: Boolean,
        browserLabel: String,
    ): UnlockProof {
        val paired = requireNotNull(credentialStore.load()) { "device not paired" }
        val canonicalBytes = AuraCrypto.buildWebQrApproveMessage(
            loginId = loginId,
            deviceId = paired.deviceId,
            choice = choice,
            stay = stay,
        )
        val sig = hardwareKeyStore.signApprovalUnlock(
            canonicalMessage = canonicalBytes,
            promptTitle = "Confirm sign-in",
            promptSubtitle = "Let ${browserLabel.ifBlank { "this browser" }} open your Aura ($choice)",
        )
        return UnlockProof(
            nonce = loginId,
            sigFormat = sig.sigFormat,
            signatureB64 = sig.signatureB64,
        )
    }
}

class RevocationCoordinator(
    private val realtime: AuraRealtimeClient,
    private val localStore: AuraLocalStore,
    private val credentialStore: SecureCredentialStore,
    private val hardwareKeyStore: HardwareKeyStore,
) {
    private val wipeMutex = Mutex()

    suspend fun wipeOnRevocation() = wipeMutex.withLock {
        realtime.disconnect()
        localStore.wipeAll()
        credentialStore.wipeAll()
        hardwareKeyStore.deleteUnlockKey()
    }
}
