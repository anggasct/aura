package dev.aura.mobile.domain

import dev.aura.mobile.crypto.AuraCrypto
import dev.aura.mobile.crypto.IdentityVerificationException
import dev.aura.mobile.crypto.SetupUri
import dev.aura.mobile.network.AuraApiClient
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
import dev.aura.mobile.protocol.SystemRestartRequest
import dev.aura.mobile.protocol.SystemRestartResponse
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
                defaultBaseUrl = "https://api.anthropic.com",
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
                defaultBaseUrl = "https://generativelanguage.googleapis.com",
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
    ): ConfigApplyResponse {
        val paired = requirePaired()
        val plan = knownPlan ?: validatePatch(baseRevision, patch, meshScope)
        require(plan.valid) {
            plan.errors.joinToString("; ") { "${it.path}: ${it.message}" }.ifBlank { "Configuration patch is invalid" }
        }
        val proof = if (plan.biometricRequired) {
            signConfigAction(
                actionKind = "config_apply",
                baseRevision = baseRevision,
                payloadForDigest = patch,
                promptTitle = "Confirm Configuration Change",
                promptSubtitle = plan.biometricReasons.firstOrNull()
                    ?: "Hardware verification required for sensitive settings",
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
        val needsProof = request.unlockProof == null && (
            request.allowPrivateEndpoint ||
                (!request.credentialRef.isNullOrBlank() && isNonCanonicalProviderUrl(request.provider, request.baseUrl))
            )
        val signedRequest = if (needsProof) {
            val rev = baseRevision ?: fetchConfig().activeRevision
            val payload = buildJsonObject {
                put("action", "test_connection")
                put("allow_private_endpoint", request.allowPrivateEndpoint)
                put("base_url", request.baseUrl.orEmpty())
                put("credential_ref", request.credentialRef.orEmpty())
            }
            val proof = signConfigAction(
                actionKind = "config_apply",
                baseRevision = rev,
                payloadForDigest = payload,
                promptTitle = "Verify Connection Probe",
                promptSubtitle = "Authorize probing custom or private endpoint",
            )
            request.copy(unlockProof = proof)
        } else {
            request
        }
        return api.testConfigConnection(paired.baseUrl, paired.credential, signedRequest)
    }

    suspend fun discoverModels(
        request: DiscoverModelsRequest,
        baseRevision: Long? = null,
    ): DiscoverModelsResponse {
        val paired = requirePaired()
        val needsProof = request.unlockProof == null && (
            request.allowPrivateEndpoint ||
                (request.transientCredential.isNullOrBlank() &&
                    !request.credentialRef.isNullOrBlank() &&
                    isNonCanonicalProviderUrl(request.provider, request.baseUrl))
            )
        val signedRequest = if (needsProof) {
            val rev = baseRevision ?: fetchConfig().activeRevision
            val payload = buildJsonObject {
                put("action", "discover_models")
                put("allow_private_endpoint", request.allowPrivateEndpoint)
                put("base_url", request.baseUrl.orEmpty())
                put("credential_ref", request.credentialRef.orEmpty())
            }
            val proof = signConfigAction(
                actionKind = "config_apply",
                baseRevision = rev,
                payloadForDigest = payload,
                promptTitle = "Verify Model Discovery",
                promptSubtitle = "Authorize discovering models on custom or private endpoint",
            )
            request.copy(unlockProof = proof)
        } else {
            request
        }
        return api.discoverModels(paired.baseUrl, paired.credential, signedRequest)
    }

    companion object {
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

    private suspend fun requirePaired(): PairedDeviceState =
        requireNotNull(credentialStore.load()) { "Owner device is not paired" }
}
