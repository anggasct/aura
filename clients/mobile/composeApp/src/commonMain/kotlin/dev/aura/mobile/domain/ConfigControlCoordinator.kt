package dev.aura.mobile.domain

import dev.aura.mobile.crypto.AuraCrypto
import dev.aura.mobile.crypto.HexCodec
import dev.aura.mobile.crypto.IdentityVerificationException
import dev.aura.mobile.crypto.PlatformCrypto
import dev.aura.mobile.crypto.SetupUri
import dev.aura.mobile.network.AuraApiClient
import dev.aura.mobile.protocol.AiCheckRequest
import dev.aura.mobile.protocol.AiCheckResponse
import dev.aura.mobile.protocol.AiLocalResponse
import dev.aura.mobile.protocol.AppApiException
import dev.aura.mobile.protocol.ConfigApplyRequest
import dev.aura.mobile.protocol.ConfigApplyResponse
import dev.aura.mobile.protocol.ConfigChallengeRequest
import dev.aura.mobile.protocol.ConfigDocumentResponse
import dev.aura.mobile.protocol.ConfigImportRequest
import dev.aura.mobile.protocol.ConfigPatchPlan
import dev.aura.mobile.protocol.ConfigRevisionEntry
import dev.aura.mobile.protocol.ConfigRollbackRequest
import dev.aura.mobile.protocol.ConfigSchemaFetchResult
import dev.aura.mobile.protocol.ConfigUnlockProof
import dev.aura.mobile.protocol.ConfigValidateRequest
import dev.aura.mobile.protocol.DiscoverModelsRequest
import dev.aura.mobile.protocol.DiscoverModelsResponse
import dev.aura.mobile.protocol.LegacySecretsResponse
import dev.aura.mobile.protocol.SecretDeleteRequest
import dev.aura.mobile.protocol.SecretMigrateItemRequest
import dev.aura.mobile.protocol.SecretMigrateRequest
import dev.aura.mobile.protocol.SecretMigrateResponse
import dev.aura.mobile.protocol.SecretWriteRequest
import dev.aura.mobile.protocol.SetupClaimRequest
import dev.aura.mobile.protocol.SetupFinishRequest
import dev.aura.mobile.protocol.SetupFinishResponse
import dev.aura.mobile.protocol.SetupProgressResponse
import dev.aura.mobile.protocol.SetupStatusResponse
import dev.aura.mobile.protocol.SystemRestartRequest
import dev.aura.mobile.protocol.SystemRestartResponse
import dev.aura.mobile.protocol.SystemCapabilitiesResponse
import dev.aura.mobile.protocol.SystemUpdateApplyRequest
import dev.aura.mobile.protocol.SystemUpdateChallengeRequest
import dev.aura.mobile.protocol.SystemUpdateCheckResponse
import dev.aura.mobile.protocol.SystemUpdateJobAcceptedResponse
import dev.aura.mobile.protocol.SystemUpdateRollbackRequest
import dev.aura.mobile.protocol.SystemUpdateStatusResponse
import dev.aura.mobile.protocol.TestConnectionRequest
import dev.aura.mobile.protocol.TestConnectionResponse
import dev.aura.mobile.protocol.VaultSecretMeta
import dev.aura.mobile.security.HardwareKeyStore
import dev.aura.mobile.security.PairedDeviceState
import dev.aura.mobile.security.SecureCredentialStore
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonArray
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.put

data class LlmProviderPreset(
    val id: String,
    val label: String,
    val defaultModel: String,
    val defaultBaseUrl: String,
    val secretName: String,
    val requiresApiKey: Boolean = true,
) {
    companion object {
        val ALL: List<LlmProviderPreset> = listOf(
            LlmProviderPreset(
                id = "anthropic",
                label = "Anthropic",
                defaultModel = "claude-sonnet-4-5",
                defaultBaseUrl = "https://api.anthropic.com/v1",
                secretName = "anthropic_api_key",
            ),
            LlmProviderPreset(
                id = "openai",
                label = "OpenAI",
                defaultModel = "gpt-5",
                defaultBaseUrl = "https://api.openai.com/v1",
                secretName = "openai_api_key",
            ),
            LlmProviderPreset(
                id = "gemini",
                label = "Gemini",
                defaultModel = "gemini-2.5-pro",
                defaultBaseUrl = "https://generativelanguage.googleapis.com/v1beta",
                secretName = "gemini_api_key",
            ),
            LlmProviderPreset(
                id = "openrouter",
                label = "OpenRouter",
                defaultModel = "anthropic/claude-sonnet-4-5",
                defaultBaseUrl = "https://openrouter.ai/api/v1",
                secretName = "openrouter_api_key",
            ),
            LlmProviderPreset(
                id = "ollama",
                label = "Local Ollama",
                defaultModel = "llama3.3",
                defaultBaseUrl = "http://127.0.0.1:11434/v1",
                secretName = "ollama_api_key",
                requiresApiKey = false,
            ),
        )
    }
}

class ConfigControlCoordinator(
    private val api: AuraApiClient,
    private val hardwareKeyStore: HardwareKeyStore,
    private val credentialStore: SecureCredentialStore,
) {
    suspend fun claimSetupOwner(
        rawSetupUri: String,
        deviceName: String,
        platform: String,
    ): PairedDeviceState {
        val parsed = SetupUri.parse(rawSetupUri)
        val status = api.getSetupStatus(parsed.serverUrl)
        if (!status.unclaimed) {
            throw IllegalStateException("Server is no longer in unclaimed setup mode")
        }
        val normalizedStatusFp = status.serverFingerprint.trim().lowercase()
        if (normalizedStatusFp != parsed.serverFingerprint) {
            throw IdentityVerificationException("Server fingerprint mismatch during setup claim")
        }
        val pubKey = hardwareKeyStore.ensureUnlockKeyPair()
        val claimed = api.claimSetup(
            baseUrl = parsed.serverUrl,
            request = SetupClaimRequest(
                setupToken = parsed.setupToken,
                deviceName = deviceName.trim().ifEmpty { "Aura Owner Device" },
                platform = platform.trim().lowercase().ifEmpty { "android" },
                publicKeyAlg = pubKey.algorithm,
                publicKeyB64 = pubKey.publicKeyB64,
            ),
        )
        if (claimed.serverFingerprint.trim().lowercase() != parsed.serverFingerprint) {
            throw IdentityVerificationException("Claimed server fingerprint pin mismatch")
        }
        val state = PairedDeviceState(
            baseUrl = parsed.serverUrl,
            serverFingerprint = parsed.serverFingerprint,
            deviceId = claimed.deviceId,
            credential = claimed.credential,
            deviceName = deviceName.trim().ifEmpty { "Aura Owner Device" },
            publicKeyAlg = pubKey.algorithm,
            serverPublicKeyB64 = status.serverPublicKeyB64,
            capabilities = claimed.capabilities,
        )
        credentialStore.save(state)
        return state
    }

    suspend fun getSetupStatus(serverUrl: String): SetupStatusResponse =
        api.getSetupStatus(serverUrl)

    suspend fun getSetupProgress(): SetupProgressResponse {
        val paired = requirePaired()
        return api.getSetupProgress(paired.baseUrl, paired.credential)
    }

    suspend fun getAiLocal(): AiLocalResponse {
        val paired = requirePaired()
        return api.getAiLocal(paired.baseUrl, paired.credential)
    }

    suspend fun checkAi(
        request: AiCheckRequest,
        requirePrivateUnlock: Boolean = false,
        timeoutMs: Long = AuraApiClient.HTTP_AI_CHECK_TIMEOUT_MS,
    ): AiCheckResponse {
        val paired = requirePaired()
        val effectiveRequest = if (requirePrivateUnlock) {
            val rev = fetchConfig().activeRevision
            val payload = buildAiCheckUnlockDigestPayload(
                provider = request.provider,
                protocol = request.protocol,
                baseUrl = request.baseUrl,
                allowPrivateEndpoint = true,
            )
            val proof = signConfigAction(
                actionKind = "config_apply",
                baseRevision = rev,
                payloadForDigest = payload,
                promptTitle = "Confirm home-network address",
                promptSubtitle = "Allow Aura to check this address in your own network",
            )
            request.copy(allowPrivateEndpoint = true, unlockProof = proof)
        } else {
            request
        }
        return api.checkAi(
            baseUrl = paired.baseUrl,
            credential = paired.credential,
            request = effectiveRequest,
            timeoutMs = timeoutMs,
        )
    }

    suspend fun finishSetup(request: SetupFinishRequest): SetupFinishResponse {
        val paired = requirePaired()
        val rev = fetchConfig().activeRevision
        val unsigned = request.copy(
            baseRevision = rev,
            unlockProof = null,
        )
        val payload = buildSetupFinishUnlockDigestPayload(unsigned)
        val proof = signConfigAction(
            actionKind = "config_apply",
            baseRevision = rev,
            payloadForDigest = payload,
            promptTitle = "Confirm setup",
            promptSubtitle = "Save your AI and settings, then restart Aura",
        )
        return api.finishSetup(
            baseUrl = paired.baseUrl,
            credential = paired.credential,
            request = unsigned.copy(unlockProof = proof),
        )
    }

    suspend fun fetchConfig(section: String? = null): ConfigDocumentResponse {
        val paired = requirePaired()
        return api.getConfig(paired.baseUrl, paired.credential, section)
    }

    suspend fun fetchSchema(ifNoneMatch: String? = null): ConfigSchemaFetchResult {
        val paired = requirePaired()
        return api.getConfigSchema(paired.baseUrl, paired.credential, ifNoneMatch)
    }

    suspend fun validatePatch(
        baseRevision: Long,
        patch: JsonObject,
        meshScope: String? = null,
    ): ConfigPatchPlan {
        val paired = requirePaired()
        return api.validateConfig(
            baseUrl = paired.baseUrl,
            credential = paired.credential,
            request = ConfigValidateRequest(
                baseRevision = baseRevision,
                patch = patch,
                meshScope = meshScope,
            ),
        )
    }

    suspend fun signConfigAction(
        actionKind: String,
        baseRevision: Long,
        payloadForDigest: JsonElement,
        promptTitle: String,
        promptSubtitle: String,
        precomputedDigest: String? = null,
    ): ConfigUnlockProof {
        val paired = requirePaired()
        val digest = precomputedDigest?.takeIf { it.length == 64 }
            ?: AuraCrypto.canonicalConfigSha256(payloadForDigest)
        val challenge = api.createConfigChallenge(
            baseUrl = paired.baseUrl,
            credential = paired.credential,
            request = ConfigChallengeRequest(
                actionKind = actionKind,
                baseRevision = baseRevision,
                payloadSha256 = digest,
            ),
        )
        val canonicalMsg = AuraCrypto.buildConfigApplyMessage(
            deviceId = challenge.deviceId.ifBlank { paired.deviceId },
            nonce = challenge.nonce,
            baseRevision = baseRevision,
            payloadSha256 = digest,
        )
        val sig = hardwareKeyStore.signApprovalUnlock(
            canonicalMessage = canonicalMsg,
            promptTitle = promptTitle,
            promptSubtitle = promptSubtitle,
        )
        return ConfigUnlockProof(
            nonce = challenge.nonce,
            sigFormat = sig.sigFormat,
            signature = sig.signatureB64,
        )
    }

    suspend fun applyPatch(
        baseRevision: Long,
        patch: JsonObject,
        reason: String = "",
        meshScope: String? = null,
        knownPlan: ConfigPatchPlan? = null,
        restartAfterApply: Boolean = false,
    ): ConfigApplyResponse {
        val paired = requirePaired()
        val plan = knownPlan ?: validatePatch(baseRevision, patch, meshScope)
        require(plan.valid) {
            plan.errors.joinToString("; ") { "${it.path}: ${it.message}" }.ifBlank { "Configuration patch is invalid" }
        }
        val needsBiometric = plan.biometricRequired || restartAfterApply
        val proof = if (needsBiometric) {
            signConfigAction(
                actionKind = "config_apply",
                baseRevision = baseRevision,
                payloadForDigest = patch,
                promptTitle = if (restartAfterApply) "Confirm Save & Restart" else "Confirm Configuration Change",
                promptSubtitle = if (restartAfterApply) {
                    "Single hardware confirmation to save settings and restart Aura"
                } else {
                    plan.biometricReasons.firstOrNull()
                        ?: "Hardware verification required for sensitive settings"
                },
                precomputedDigest = plan.canonicalPatchSha256,
            )
        } else {
            null
        }
        return api.applyConfig(
            baseUrl = paired.baseUrl,
            credential = paired.credential,
            request = ConfigApplyRequest(
                baseRevision = baseRevision,
                patch = patch,
                meshScope = meshScope,
                reason = reason.ifBlank { null },
                unlockProof = proof,
                restartAfterApply = restartAfterApply,
            ),
        )
    }

    suspend fun listRevisions(limit: Int = 50, before: Long = 0): List<ConfigRevisionEntry> {
        val paired = requirePaired()
        return api.listConfigRevisions(paired.baseUrl, paired.credential, limit, before).revisions
    }

    suspend fun rollbackToRevision(
        baseRevision: Long,
        targetRevision: Long,
        reason: String = "",
        requireBiometric: Boolean = true,
    ): ConfigApplyResponse {
        val paired = requirePaired()
        val normalizedReason = reason.trim()
        val proof = if (requireBiometric) {
            val payload = buildJsonObject {
                put("action", "config_rollback")
                put("target_revision", targetRevision)
                put("reason", normalizedReason)
            }
            signConfigAction(
                actionKind = "config_rollback",
                baseRevision = baseRevision,
                payloadForDigest = payload,
                promptTitle = "Confirm Config Rollback",
                promptSubtitle = "Restore configuration to revision #$targetRevision",
            )
        } else {
            null
        }
        return api.rollbackConfig(
            baseUrl = paired.baseUrl,
            credential = paired.credential,
            request = ConfigRollbackRequest(
                baseRevision = baseRevision,
                targetRevision = targetRevision,
                reason = normalizedReason.ifEmpty { null },
                unlockProof = proof,
            ),
        )
    }

    suspend fun exportYaml(): Pair<String, Long> {
        val paired = requirePaired()
        return api.exportConfigYaml(paired.baseUrl, paired.credential)
    }

    suspend fun importYaml(
        baseRevision: Long,
        yaml: String,
        reason: String = "yaml import",
        requireBiometric: Boolean = true,
    ): ConfigApplyResponse {
        val paired = requirePaired()
        val proof = if (requireBiometric) {
            val payload = buildJsonObject {
                put("action", "config_import")
                put("yaml", yaml)
            }
            signConfigAction(
                actionKind = "config_import",
                baseRevision = baseRevision,
                payloadForDigest = payload,
                promptTitle = "Confirm YAML Import",
                promptSubtitle = "Verify hardware proof to import configuration",
            )
        } else {
            null
        }
        return api.importConfigYaml(
            baseUrl = paired.baseUrl,
            credential = paired.credential,
            request = ConfigImportRequest(
                baseRevision = baseRevision,
                yaml = yaml,
                reason = reason.ifBlank { null },
                unlockProof = proof,
            ),
        )
    }

    suspend fun listSecrets(): List<VaultSecretMeta> {
        val paired = requirePaired()
        return api.listVaultSecrets(paired.baseUrl, paired.credential).secrets
    }

    suspend fun putSecret(
        name: String,
        value: String,
        meshScope: String = "global",
        baseRevision: Long? = null,
    ): VaultSecretMeta {
        val paired = requirePaired()
        val rev = baseRevision ?: fetchConfig().activeRevision
        val payload = buildJsonObject {
            put("name", name)
            put("mesh_scope", meshScope)
        }
        val proof = signConfigAction(
            actionKind = "secret_write",
            baseRevision = rev,
            payloadForDigest = payload,
            promptTitle = "Store Vault Secret",
            promptSubtitle = "Encrypt vault://$name in Aura secret vault",
        )
        return api.putVaultSecret(
            baseUrl = paired.baseUrl,
            credential = paired.credential,
            request = SecretWriteRequest(
                name = name,
                value = value,
                meshScope = meshScope,
                unlockProof = proof,
            ),
        )
    }

    suspend fun deleteSecret(
        name: String,
        force: Boolean = false,
        baseRevision: Long? = null,
    ) {
        val paired = requirePaired()
        val rev = baseRevision ?: fetchConfig().activeRevision
        val payload = buildJsonObject {
            put("name", name)
            put("force", force)
        }
        val proof = signConfigAction(
            actionKind = "secret_delete",
            baseRevision = rev,
            payloadForDigest = payload,
            promptTitle = "Delete Vault Secret",
            promptSubtitle = "Remove vault://$name from Aura secret vault",
        )
        api.deleteVaultSecret(
            baseUrl = paired.baseUrl,
            credential = paired.credential,
            name = name,
            request = SecretDeleteRequest(
                force = force,
                unlockProof = proof,
            ),
        )
    }

    suspend fun listLegacySecrets(): LegacySecretsResponse {
        val paired = requirePaired()
        return api.listLegacySecrets(paired.baseUrl, paired.credential)
    }

    suspend fun migrateLegacySecrets(
        baseRevision: Long,
        items: List<SecretMigrateItemRequest>,
        verifyConnectivity: Boolean = true,
    ): SecretMigrateResponse {
        require(items.isNotEmpty()) { "At least one legacy secret must be selected for migration" }
        val paired = requirePaired()
        val normalizedItems = items.map { item ->
            SecretMigrateItemRequest(
                sourceId = item.sourceId.trim(),
                targetVaultName = item.targetVaultName.trim(),
                meshScope = item.meshScope.trim().ifBlank { "global" },
                expectedContentSha256 = item.expectedContentSha256.trim().lowercase(),
            )
        }
        val payload = buildSecretMigrateDigestPayload(baseRevision, normalizedItems)
        val proof = signConfigAction(
            actionKind = "secret_write",
            baseRevision = baseRevision,
            payloadForDigest = payload,
            promptTitle = "Migrate Legacy File Secrets",
            promptSubtitle = "Encrypt ${normalizedItems.size} file:// secret(s) into vault://",
        )
        return api.migrateLegacySecrets(
            baseUrl = paired.baseUrl,
            credential = paired.credential,
            request = SecretMigrateRequest(
                baseRevision = baseRevision,
                items = normalizedItems,
                verifyConnectivity = verifyConnectivity,
                unlockProof = proof,
            ),
        )
    }

    suspend fun testConnection(
        request: TestConnectionRequest,
        baseRevision: Long? = null,
    ): TestConnectionResponse {
        val paired = requirePaired()
        val normalizedBaseUrl = normalizeProbeBaseUrl(request.baseUrl).ifBlank { null }
        val baseRequest = request.copy(
            baseUrl = normalizedBaseUrl,
            credentialRef = request.credentialRef?.trim()?.ifBlank { null },
        )
        val needsProof = baseRequest.unlockProof == null && (
            baseRequest.allowPrivateEndpoint ||
                (!baseRequest.credentialRef.isNullOrBlank() && isNonCanonicalProviderUrl(baseRequest.provider, baseRequest.baseUrl))
            )

        suspend fun signAndSend(): TestConnectionResponse {
            val providerLower = baseRequest.provider?.trim()?.lowercase().orEmpty()
            val needsConfigLookup = baseRevision == null ||
                baseRequest.baseUrl.isNullOrBlank() ||
                (baseRequest.credentialRef.isNullOrBlank() &&
                    baseRequest.transientCredential.isNullOrBlank() &&
                    providerLower.isNotEmpty() &&
                    providerLower != "ollama")
            val doc = if (needsConfigLookup) fetchConfig() else null
            val rev = baseRevision ?: doc!!.activeRevision
            val resolved = resolveCanonicalProbeTarget(
                action = "test_connection",
                kind = baseRequest.kind,
                provider = baseRequest.provider,
                protocol = baseRequest.protocol,
                baseUrl = baseRequest.baseUrl,
                credentialRef = baseRequest.credentialRef,
                transientCredential = baseRequest.transientCredential,
                config = doc?.config,
            )
            val payload = buildProbeUnlockDigestPayload(
                action = "test_connection",
                baseUrl = resolved.baseUrl,
                credentialRef = resolved.credentialRef,
                allowPrivateEndpoint = baseRequest.allowPrivateEndpoint,
            )
            val proof = signConfigAction(
                actionKind = "config_apply",
                baseRevision = rev,
                payloadForDigest = payload,
                promptTitle = "Verify Connection Probe",
                promptSubtitle = "Authorize probing custom or private endpoint",
            )
            return api.testConfigConnection(paired.baseUrl, paired.credential, baseRequest.copy(unlockProof = proof))
        }

        if (needsProof) {
            return signAndSend()
        }
        return try {
            api.testConfigConnection(paired.baseUrl, paired.credential, baseRequest)
        } catch (e: AppApiException) {
            if (baseRequest.unlockProof == null && e.errorCode == "config_unlock_required") {
                signAndSend()
            } else {
                throw e
            }
        }
    }

    suspend fun discoverModels(
        request: DiscoverModelsRequest,
        baseRevision: Long? = null,
    ): DiscoverModelsResponse {
        val paired = requirePaired()
        val normalizedBaseUrl = normalizeProbeBaseUrl(request.baseUrl).ifBlank { null }
        val baseRequest = request.copy(
            baseUrl = normalizedBaseUrl,
            credentialRef = request.credentialRef?.trim()?.ifBlank { null },
        )
        val needsProof = baseRequest.unlockProof == null && (
            baseRequest.allowPrivateEndpoint ||
                (baseRequest.transientCredential.isNullOrBlank() &&
                    !baseRequest.credentialRef.isNullOrBlank() &&
                    isNonCanonicalProviderUrl(baseRequest.provider, baseRequest.baseUrl))
            )

        suspend fun signAndSend(): DiscoverModelsResponse {
            val providerLower = baseRequest.provider?.trim()?.lowercase().orEmpty()
            val needsConfigLookup = baseRevision == null ||
                baseRequest.baseUrl.isNullOrBlank() ||
                (baseRequest.credentialRef.isNullOrBlank() &&
                    baseRequest.transientCredential.isNullOrBlank() &&
                    providerLower.isNotEmpty() &&
                    providerLower != "ollama")
            val doc = if (needsConfigLookup) fetchConfig() else null
            val rev = baseRevision ?: doc!!.activeRevision
            val resolved = resolveCanonicalProbeTarget(
                action = "discover_models",
                kind = "model",
                provider = baseRequest.provider,
                protocol = baseRequest.protocol,
                baseUrl = baseRequest.baseUrl,
                credentialRef = baseRequest.credentialRef,
                transientCredential = baseRequest.transientCredential,
                config = doc?.config,
            )
            val payload = buildProbeUnlockDigestPayload(
                action = "discover_models",
                baseUrl = resolved.baseUrl,
                credentialRef = resolved.credentialRef,
                allowPrivateEndpoint = baseRequest.allowPrivateEndpoint,
            )
            val proof = signConfigAction(
                actionKind = "config_apply",
                baseRevision = rev,
                payloadForDigest = payload,
                promptTitle = "Verify Model Discovery",
                promptSubtitle = "Authorize discovering models on custom or private endpoint",
            )
            return api.discoverModels(paired.baseUrl, paired.credential, baseRequest.copy(unlockProof = proof))
        }

        if (needsProof) {
            return signAndSend()
        }
        return try {
            api.discoverModels(paired.baseUrl, paired.credential, baseRequest)
        } catch (e: AppApiException) {
            if (baseRequest.unlockProof == null && e.errorCode == "config_unlock_required") {
                signAndSend()
            } else {
                throw e
            }
        }
    }

    data class CanonicalProbeTarget(
        val baseUrl: String,
        val credentialRef: String,
    )

    companion object {
        fun normalizeProbeBaseUrl(rawUrl: String?): String =
            rawUrl?.trim()?.trimEnd('/').orEmpty()

        fun buildAiCheckUnlockDigestPayload(
            provider: String,
            protocol: String?,
            baseUrl: String?,
            allowPrivateEndpoint: Boolean,
        ): JsonObject = buildJsonObject {
            put("action", "ai_check")
            put("provider", provider.trim().lowercase())
            put("protocol", protocol?.trim()?.lowercase().orEmpty())
            put("base_url", normalizeProbeBaseUrl(baseUrl))
            put("allow_private_endpoint", allowPrivateEndpoint)
        }

        fun buildSetupFinishUnlockDigestPayload(request: SetupFinishRequest): JsonObject {
            val apiKey = request.apiKey
            val keyHash = if (!apiKey.isNullOrEmpty()) {
                HexCodec.encodeLower(PlatformCrypto.sha256(apiKey.encodeToByteArray()))
            } else {
                ""
            }
            return buildJsonObject {
                put("action", "setup_finish")
                put("api_key_sha256", keyHash)
                put("provider", request.provider)
                put("model", request.model)
                put("owner_name", request.ownerName)
                put("time_zone", request.timeZone)
                put("approval_mode", request.approvalMode)
                put("base_revision", request.baseRevision)
                if (!request.protocol.isNullOrEmpty()) {
                    put("protocol", request.protocol)
                }
                if (!request.baseUrl.isNullOrEmpty()) {
                    put("base_url", request.baseUrl)
                }
                if (request.allowPrivateEndpoint) {
                    put("allow_private_endpoint", true)
                }
                if (request.dailyLimitMicros != null) {
                    put("daily_limit_micros", request.dailyLimitMicros)
                }
            }
        }

        fun buildProbeUnlockDigestPayload(
            action: String,
            baseUrl: String?,
            credentialRef: String?,
            allowPrivateEndpoint: Boolean,
        ): JsonObject = buildJsonObject {
            put("action", action.trim())
            put("allow_private_endpoint", allowPrivateEndpoint)
            put("base_url", normalizeProbeBaseUrl(baseUrl))
            put("credential_ref", credentialRef?.trim().orEmpty())
        }

        fun resolveCanonicalProbeTarget(
            action: String,
            kind: String? = null,
            provider: String? = null,
            protocol: String? = null,
            baseUrl: String? = null,
            credentialRef: String? = null,
            transientCredential: String? = null,
            config: JsonObject? = null,
        ): CanonicalProbeTarget {
            val providerRaw = provider?.trim().orEmpty()
            val providerLower = providerRaw.lowercase()
            val kindLower = kind?.trim()?.lowercase().orEmpty()
            val isModelProbe = action == "discover_models" || kindLower == "model" || kindLower == "models"
            val transientCred = transientCredential?.trim().orEmpty()
            var credRef = credentialRef?.trim().orEmpty()
            var resolvedProtocol = protocol?.trim()?.lowercase().orEmpty()
            var resolvedBaseUrl = normalizeProbeBaseUrl(baseUrl)

            if (isModelProbe) {
                if (providerRaw.isNotEmpty()) {
                    val configured = lookupConfiguredProvider(config, providerRaw)
                    if (configured != null) {
                        if (resolvedProtocol.isEmpty()) {
                            resolvedProtocol = configured.second.strField("protocol").lowercase()
                        }
                        if (resolvedBaseUrl.isEmpty()) {
                            resolvedBaseUrl = normalizeProbeBaseUrl(configured.second.strField("base_url"))
                        }
                        if (credRef.isEmpty() && transientCred.isEmpty()) {
                            credRef = lookupProviderCredentialRef(config, configured.first)
                        }
                    } else if (providerLower == "ollama") {
                        if (resolvedProtocol.isEmpty()) resolvedProtocol = "ollama"
                        if (resolvedBaseUrl.isEmpty()) resolvedBaseUrl = "http://127.0.0.1:11434"
                    } else {
                        val builtin = BUILTIN_MODEL_PROVIDERS[providerLower]
                        if (builtin != null) {
                            if (resolvedProtocol.isEmpty()) resolvedProtocol = builtin.first
                            if (resolvedBaseUrl.isEmpty()) resolvedBaseUrl = builtin.second
                            if (credRef.isEmpty() && transientCred.isEmpty()) {
                                credRef = lookupProviderCredentialRef(config, providerLower)
                            }
                        }
                    }
                }
                if (resolvedProtocol.isEmpty() && resolvedBaseUrl.isNotEmpty()) {
                    resolvedProtocol = if (isLikelyOllamaUrl(resolvedBaseUrl)) "ollama" else "openai_chat_compat"
                }
                if (resolvedBaseUrl.isEmpty() && resolvedProtocol.isNotEmpty()) {
                    resolvedBaseUrl = defaultDiscoveryBaseUrl(resolvedProtocol, providerLower)
                }
                resolvedBaseUrl = normalizeProbeBaseUrl(resolvedBaseUrl)
            } else if (resolvedBaseUrl.isEmpty()) {
                resolvedBaseUrl = normalizeProbeBaseUrl(CANONICAL_NON_MODEL_PROBE_URLS[providerLower])
            }

            return CanonicalProbeTarget(
                baseUrl = resolvedBaseUrl,
                credentialRef = credRef,
            )
        }

        private val BUILTIN_MODEL_PROVIDERS = mapOf(
            "openai" to ("openai_responses" to "https://api.openai.com/v1"),
            "anthropic" to ("anthropic_messages" to "https://api.anthropic.com/v1"),
            "gemini" to ("gemini_native" to "https://generativelanguage.googleapis.com/v1beta"),
            "openrouter" to ("openai_chat_compat" to "https://openrouter.ai/api/v1"),
            "opencode-go" to ("openai_responses" to "https://opencode.ai/zen/go/v1"),
            "ollama" to ("ollama" to "http://127.0.0.1:11434"),
        )

        private val CANONICAL_NON_MODEL_PROBE_URLS = mapOf(
            "openai" to "https://api.openai.com/v1/models",
            "anthropic" to "https://api.anthropic.com/v1/models",
            "gemini" to "https://generativelanguage.googleapis.com/v1beta/models",
            "openrouter" to "https://openrouter.ai/api/v1/models",
            "discord" to "https://discord.com/api/v10/users/@me",
            "telegram" to "https://api.telegram.org",
        )

        private fun defaultDiscoveryBaseUrl(protocol: String, providerLower: String): String = when (protocol) {
            "openai_chat_compat", "openai_responses" -> when (providerLower) {
                "openrouter" -> "https://openrouter.ai/api/v1"
                "opencode-go" -> "https://opencode.ai/zen/go/v1"
                else -> "https://api.openai.com/v1"
            }
            "anthropic_messages" -> "https://api.anthropic.com/v1"
            "gemini_native" -> "https://generativelanguage.googleapis.com/v1beta"
            "ollama" -> "http://127.0.0.1:11434"
            else -> ""
        }

        private fun isLikelyOllamaUrl(rawUrl: String): Boolean {
            val trimmed = rawUrl.trim()
            val afterScheme = trimmed.substringAfter("://", trimmed)
            val hostPort = afterScheme.substringBefore('/')
            val port = hostPort.substringAfter(':', "")
            if (port == "11434") return true
            val path = afterScheme.substringAfter('/', "").trimEnd('/')
            return path.endsWith("api/tags")
        }

        private fun lookupConfiguredProvider(config: JsonObject?, providerName: String): Pair<String, JsonObject>? {
            val providers = (config?.get("models") as? JsonObject)?.get("providers") as? JsonObject ?: return null
            (providers[providerName] as? JsonObject)?.let { return providerName to it }
            for (key in providers.keys.sorted()) {
                if (key.equals(providerName, ignoreCase = true)) {
                    (providers[key] as? JsonObject)?.let { return key to it }
                }
            }
            return null
        }

        private fun lookupProviderCredentialRef(config: JsonObject?, providerName: String): String {
            if (config == null || providerName.isBlank()) return ""
            val configured = lookupConfiguredProvider(config, providerName.trim())
            val presetRef = configured?.second?.strField("api_key_ref").orEmpty()
            if (presetRef.isNotEmpty()) return presetRef
            val defs = (config["models"] as? JsonObject)?.get("definitions") as? JsonObject ?: return ""
            for (key in defs.keys.sorted()) {
                val defObj = defs[key] as? JsonObject ?: continue
                if (defObj.strField("provider").equals(providerName.trim(), ignoreCase = true)) {
                    val ref = defObj.strField("api_key_ref")
                    if (ref.isNotEmpty()) return ref
                }
            }
            return ""
        }

        private fun JsonObject.strField(key: String): String =
            (this[key] as? JsonPrimitive)?.contentOrNull?.trim().orEmpty()

        fun buildSecretMigrateDigestPayload(
            baseRevision: Long,
            items: List<SecretMigrateItemRequest>,
        ): JsonObject {
            val sorted = items.sortedWith(
                compareBy<SecretMigrateItemRequest>({ it.sourceId.trim() }, { it.targetVaultName.trim() }),
            )
            return buildJsonObject {
                put("action", "secret_migrate")
                put("base_revision", baseRevision)
                put(
                    "items",
                    buildJsonArray {
                        for (item in sorted) {
                            add(
                                buildJsonObject {
                                    put("source_id", item.sourceId.trim())
                                    put("target_vault_name", item.targetVaultName.trim())
                                    put("mesh_scope", item.meshScope.trim().ifBlank { "global" })
                                    put("expected_content_sha256", item.expectedContentSha256.trim().lowercase())
                                },
                            )
                        }
                    },
                )
            }
        }
    }

    private fun isNonCanonicalProviderUrl(provider: String?, baseUrl: String?): Boolean {
        val trimmedUrl = baseUrl?.trim().orEmpty()
        if (trimmedUrl.isEmpty()) return false
        val canonicalHost = when (provider?.trim()?.lowercase()) {
            "openai" -> "api.openai.com"
            "anthropic" -> "api.anthropic.com"
            "gemini" -> "generativelanguage.googleapis.com"
            "openrouter" -> "openrouter.ai"
            "discord" -> "discord.com"
            "telegram" -> "api.telegram.org"
            else -> return true
        }
        val withoutScheme = trimmedUrl.substringAfter("://", trimmedUrl)
        val hostPort = withoutScheme.substringBefore('/')
        val host = hostPort.substringBefore(':').lowercase()
        return host != canonicalHost
    }

    suspend fun requestRestart(reason: String = "apply pending tier 2 changes", baseRevision: Long? = null): SystemRestartResponse {
        val paired = requirePaired()
        val rev = baseRevision ?: fetchConfig().activeRevision
        val payload = buildJsonObject {
            put("action", "system_restart")
            put("reason", reason)
        }
        val proof = signConfigAction(
            actionKind = "system_restart",
            baseRevision = rev,
            payloadForDigest = payload,
            promptTitle = "Restart Aura Server",
            promptSubtitle = "Drain active turns and apply pending configuration",
        )
        return api.requestSystemRestart(
            baseUrl = paired.baseUrl,
            credential = paired.credential,
            request = SystemRestartRequest(
                reason = reason,
                unlockProof = proof,
            ),
        )
    }

    suspend fun getSystemCapabilities(): SystemCapabilitiesResponse {
        val paired = requirePaired()
        return api.getSystemCapabilities(paired.baseUrl, paired.credential)
    }

    suspend fun checkServerUpdate(
        refresh: Boolean = false,
        channel: String? = null,
    ): SystemUpdateCheckResponse {
        val paired = requirePaired()
        return api.checkServerUpdate(
            baseUrl = paired.baseUrl,
            credential = paired.credential,
            refresh = refresh,
            channel = channel,
        )
    }

    suspend fun getServerUpdateStatus(): SystemUpdateStatusResponse {
        val paired = requirePaired()
        return api.getServerUpdateStatus(paired.baseUrl, paired.credential)
    }

    suspend fun applyServerUpdate(
        targetVersion: String,
        sha256: String,
        targetTag: String? = null,
        channel: String? = null,
    ): SystemUpdateJobAcceptedResponse {
        val paired = requirePaired()
        val normalizedDigest = sha256.trim().lowercase()
        val challenge = api.createServerUpdateChallenge(
            baseUrl = paired.baseUrl,
            credential = paired.credential,
            request = SystemUpdateChallengeRequest(
                action = "apply",
                targetVersion = targetVersion,
                sha256 = normalizedDigest,
            ),
        )
        val canonicalMsg = AuraCrypto.buildSystemUpdateMessage(
            deviceId = challenge.deviceId.ifBlank { paired.deviceId },
            nonce = challenge.nonce,
            action = "apply",
            targetVersion = challenge.targetVersion.ifBlank { targetVersion },
            targetSha256 = challenge.targetSha256.ifBlank { normalizedDigest },
        )
        val sig = hardwareKeyStore.signApprovalUnlock(
            canonicalMessage = canonicalMsg,
            promptTitle = "Update Aura Server",
            promptSubtitle = "Confirm once to verify, back up, and update to $targetVersion",
        )
        val proof = ConfigUnlockProof(
            nonce = challenge.nonce,
            sigFormat = sig.sigFormat,
            signature = sig.signatureB64,
        )
        val idempotencyKey = "mob_upd_${HexCodec.encodeLower(PlatformCrypto.randomBytes(12))}"
        return api.applyServerUpdate(
            baseUrl = paired.baseUrl,
            credential = paired.credential,
            request = SystemUpdateApplyRequest(
                targetVersion = targetVersion,
                targetTag = targetTag?.takeIf { it.isNotBlank() },
                sha256 = normalizedDigest,
                channel = channel?.takeIf { it.isNotBlank() },
                unlockProof = proof,
            ),
            idempotencyKey = idempotencyKey,
        )
    }

    suspend fun rollbackServerUpdate(
        targetVersion: String,
        sha256: String,
    ): SystemUpdateJobAcceptedResponse {
        val paired = requirePaired()
        val normalizedDigest = sha256.trim().lowercase()
        val challenge = api.createServerUpdateChallenge(
            baseUrl = paired.baseUrl,
            credential = paired.credential,
            request = SystemUpdateChallengeRequest(
                action = "rollback",
                targetVersion = targetVersion,
                sha256 = normalizedDigest,
            ),
        )
        val canonicalMsg = AuraCrypto.buildSystemUpdateMessage(
            deviceId = challenge.deviceId.ifBlank { paired.deviceId },
            nonce = challenge.nonce,
            action = "rollback",
            targetVersion = challenge.targetVersion.ifBlank { targetVersion },
            targetSha256 = challenge.targetSha256.ifBlank { normalizedDigest },
        )
        val sig = hardwareKeyStore.signApprovalUnlock(
            canonicalMessage = canonicalMsg,
            promptTitle = "Restore Previous Aura Server",
            promptSubtitle = "Confirm once to restore server backup $targetVersion",
        )
        val proof = ConfigUnlockProof(
            nonce = challenge.nonce,
            sigFormat = sig.sigFormat,
            signature = sig.signatureB64,
        )
        val idempotencyKey = "mob_rb_${HexCodec.encodeLower(PlatformCrypto.randomBytes(12))}"
        return api.rollbackServerUpdate(
            baseUrl = paired.baseUrl,
            credential = paired.credential,
            request = SystemUpdateRollbackRequest(
                targetVersion = targetVersion,
                sha256 = normalizedDigest,
                unlockProof = proof,
            ),
            idempotencyKey = idempotencyKey,
        )
    }

    private suspend fun requirePaired(): PairedDeviceState =
        requireNotNull(credentialStore.load()) { "Owner device is not paired" }
}
