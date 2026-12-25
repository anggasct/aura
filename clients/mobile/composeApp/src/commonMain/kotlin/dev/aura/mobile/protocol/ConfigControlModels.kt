package dev.aura.mobile.protocol

import kotlinx.serialization.EncodeDefault
import kotlinx.serialization.ExperimentalSerializationApi
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.booleanOrNull
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.doubleOrNull
import kotlinx.serialization.json.intOrNull
import kotlinx.serialization.json.jsonObject

@Serializable
data class SetupStatusResponse(
    val unclaimed: Boolean = false,
    @SerialName("server_fingerprint") val serverFingerprint: String = "",
    @SerialName("server_public_key_b64") val serverPublicKeyB64: String? = null,
    @SerialName("protocol_version") val protocolVersion: Int = 1,
    @SerialName("listen_address") val listenAddress: String? = null,
)

@OptIn(ExperimentalSerializationApi::class)
@Serializable
data class SetupClaimRequest(
    @SerialName("setup_token") val setupToken: String,
    @SerialName("device_name") val deviceName: String,
    val platform: String,
    @SerialName("public_key_alg") val publicKeyAlg: String,
    @SerialName("public_key_b64") val publicKeyB64: String,
    @EncodeDefault(EncodeDefault.Mode.ALWAYS)
    @SerialName("requested_capabilities") val requestedCapabilities: List<String> = listOf(
        "chat",
        "approvals",
        "notifications",
        "voice",
        "vision",
        "canvas",
        "nodes",
        "desktop-use",
        "config_admin",
    ),
)

@Serializable
data class SetupClaimResponse(
    @SerialName("device_id") val deviceId: String,
    @SerialName("owner_id") val ownerId: String = "owner",
    val credential: String,
    val capabilities: List<String> = emptyList(),
    @SerialName("server_fingerprint") val serverFingerprint: String = "",
    @SerialName("protocol_version") val protocolVersion: Int = 1,
)

@Serializable
data class SetupProgressResponse(
    @SerialName("needs_ai") val needsAi: Boolean = false,
    @SerialName("owner_name") val ownerName: String = "",
    @SerialName("time_zone") val timeZone: String = "",
    @SerialName("approval_mode") val approvalMode: String = "auto_safe",
    @SerialName("config_file") val configFile: String = "",
    val locked: List<String> = emptyList(),
)

@Serializable
data class AiLocalModel(
    val id: String = "",
    @SerialName("size_bytes") val sizeBytes: Long = 0L,
    val tools: Boolean = false,
    val vision: Boolean = false,
    @SerialName("context_max") val contextMax: Int = 0,
)

@Serializable
data class AiLocalResponse(
    val state: String = "absent",
    val recommended: String = "",
    val models: List<AiLocalModel> = emptyList(),
)

@Serializable
data class AiCheckRequest(
    val provider: String,
    val protocol: String? = null,
    @SerialName("base_url") val baseUrl: String? = null,
    @SerialName("api_key") val apiKey: String? = null,
    val model: String? = null,
    @SerialName("give_more_room") val giveMoreRoom: Boolean = false,
    @SerialName("allow_private_endpoint") val allowPrivateEndpoint: Boolean = false,
    @SerialName("unlock_proof") val unlockProof: ConfigUnlockProof? = null,
)

@Serializable
data class AiCheckModelItem(
    val id: String = "",
    @SerialName("display_name") val displayName: String? = null,
    val recommended: Boolean = false,
    @SerialName("price_known") val priceKnown: Boolean = false,
)

@Serializable
data class AiCheckResponse(
    val ok: Boolean = false,
    val problem: String = "",
    @SerialName("provider_message") val providerMessage: String = "",
    val model: String = "",
    val models: List<AiCheckModelItem> = emptyList(),
    val reply: String = "",
    @SerialName("first_reply_ms") val firstReplyMs: Long = 0L,
    @SerialName("tools_ok") val toolsOk: Boolean = false,
    @SerialName("price_known") val priceKnown: Boolean = false,
    @SerialName("context_tokens") val contextTokens: Int = 0,
    @SerialName("context_needed") val contextNeeded: Int = 0,
    @SerialName("can_give_more_room") val canGiveMoreRoom: Boolean? = null,
    val local: Boolean = false,
)

@OptIn(ExperimentalSerializationApi::class)
@Serializable
data class SetupFinishRequest(
    val provider: String,
    val protocol: String? = null,
    @SerialName("base_url") val baseUrl: String? = null,
    val model: String,
    @SerialName("api_key") val apiKey: String? = null,
    @SerialName("allow_private_endpoint") val allowPrivateEndpoint: Boolean = false,
    @SerialName("daily_limit_micros") val dailyLimitMicros: Long? = null,
    @EncodeDefault(EncodeDefault.Mode.ALWAYS)
    @SerialName("owner_name") val ownerName: String = "",
    @EncodeDefault(EncodeDefault.Mode.ALWAYS)
    @SerialName("time_zone") val timeZone: String = "",
    @EncodeDefault(EncodeDefault.Mode.ALWAYS)
    @SerialName("approval_mode") val approvalMode: String = "auto_safe",
    @EncodeDefault(EncodeDefault.Mode.ALWAYS)
    @SerialName("base_revision") val baseRevision: Long = 0L,
    @SerialName("unlock_proof") val unlockProof: ConfigUnlockProof? = null,
)

@Serializable
data class SetupFinishResponse(
    val revision: Long = 0L,
    val model: String = "",
    val restarting: Boolean = false,
)

@Serializable
data class ConfigProvenanceEntry(
    val source: String = "default",
    val locked: Boolean = false,
    @SerialName("pending_restart") val pendingRestart: Boolean = false,
    val tier: Int = 1,
    @SerialName("mesh_scope") val meshScope: String = "global",
)

@Serializable
data class HostCapabilityStatus(
    val id: String = "",
    val label: String = "",
    val description: String = "",
    val category: String = "",
    val compiled: Boolean = false,
    val available: Boolean = false,
    val enabled: Boolean = false,
    val active: Boolean = false,
    val effectful: Boolean = false,
    @SerialName("missing_dependency") val missingDependency: String = "",
    @SerialName("unavailable_reason") val unavailableReason: String = "",
)

@Serializable
data class ConfigDocumentResponse(
    @SerialName("active_revision") val activeRevision: Long = 0,
    @SerialName("global_revision") val globalRevision: Long = 0,
    @SerialName("node_local_revision") val nodeLocalRevision: Long = 0,
    @SerialName("config_mode") val configMode: String = "ui",
    @SerialName("safe_mode") val safeMode: Boolean = false,
    @SerialName("pending_restart") val pendingRestart: Boolean = false,
    @SerialName("pending_restart_fields") val pendingRestartFields: List<String> = emptyList(),
    val etag: String = "",
    val config: JsonObject = JsonObject(emptyMap()),
    val provenance: Map<String, ConfigProvenanceEntry> = emptyMap(),
    @SerialName("host_capabilities") val hostCapabilities: List<HostCapabilityStatus> = emptyList(),
)

@Serializable
data class ConfigValidateRequest(
    @SerialName("base_revision") val baseRevision: Long,
    val patch: JsonObject,
    @SerialName("mesh_scope") val meshScope: String? = null,
)

@Serializable
data class ConfigFieldError(
    val path: String = "",
    val message: String = "",
    val code: String? = null,
)

@Serializable
data class ConfigFieldDiff(
    val path: String = "",
    val pointer: String = "",
    val before: JsonElement? = null,
    val after: JsonElement? = null,
    val tier: Int = 1,
    val biometric: String = "never",
    val reload: String = "hot",
)

@Serializable
data class ConfigPatchPlan(
    val valid: Boolean = false,
    val errors: List<ConfigFieldError> = emptyList(),
    @SerialName("tier_required") val tierRequired: Int = 1,
    @SerialName("tier3_fields") val tier3Fields: List<String> = emptyList(),
    @SerialName("locked_fields") val lockedFields: List<String> = emptyList(),
    @SerialName("biometric_required") val biometricRequired: Boolean = false,
    @SerialName("biometric_reasons") val biometricReasons: List<String> = emptyList(),
    @SerialName("restart_required") val restartRequired: Boolean = false,
    @SerialName("restart_fields") val restartFields: List<String> = emptyList(),
    @SerialName("affected_subsystems") val affectedSubsystems: List<String> = emptyList(),
    @SerialName("canonical_patch_sha256") val canonicalPatchSha256: String = "",
    val diff: List<ConfigFieldDiff> = emptyList(),
)

@Serializable
data class ConfigChallengeRequest(
    @SerialName("action_kind") val actionKind: String,
    @SerialName("base_revision") val baseRevision: Long,
    @SerialName("payload_sha256") val payloadSha256: String,
)

@Serializable
data class ConfigChallengeResponse(
    val nonce: String,
    val domain: String = "aura-config-apply-v1",
    @SerialName("device_id") val deviceId: String = "",
    @SerialName("action_kind") val actionKind: String = "",
    @SerialName("base_revision") val baseRevision: Long = 0,
    @SerialName("payload_sha256") val payloadSha256: String = "",
    @SerialName("expires_at") val expiresAt: String = "",
)

@Serializable
data class ConfigUnlockProof(
    val nonce: String,
    @SerialName("sig_format") val sigFormat: String,
    val signature: String,
)

@Serializable
data class ConfigApplyRequest(
    @SerialName("base_revision") val baseRevision: Long,
    val patch: JsonObject,
    @SerialName("mesh_scope") val meshScope: String? = null,
    val reason: String? = null,
    @SerialName("unlock_proof") val unlockProof: ConfigUnlockProof? = null,
    @SerialName("restart_after_apply") val restartAfterApply: Boolean = false,
)

@Serializable
data class ConfigApplyResponse(
    val revision: Long = 0,
    @SerialName("active_revision") val activeRevision: Long = 0,
    @SerialName("global_revision") val globalRevision: Long = 0,
    @SerialName("node_local_revision") val nodeLocalRevision: Long = 0,
    @SerialName("tier_applied") val tierApplied: Int = 1,
    @SerialName("restart_required") val restartRequired: Boolean = false,
    @SerialName("pending_restart") val pendingRestart: Boolean = false,
    @SerialName("pending_restart_fields") val pendingRestartFields: List<String> = emptyList(),
    @SerialName("biometric_verified") val biometricVerified: Boolean = false,
    @SerialName("reloaded_subsystems") val reloadedSubsystems: List<String> = emptyList(),
    val restarting: Boolean = false,
)

@Serializable
data class ConfigRevisionEntry(
    val revision: Long = 0,
    @SerialName("parent_revision") val parentRevision: Long = 0,
    @SerialName("mesh_scope") val meshScope: String = "global",
    @SerialName("patch_json") val patchJson: String = "{}",
    @SerialName("snapshot_sha256") val snapshotSha256: String = "",
    @SerialName("tier_applied") val tierApplied: Int = 1,
    @SerialName("restart_required") val restartRequired: Boolean = false,
    @SerialName("biometric_verified") val biometricVerified: Boolean = false,
    val reason: String = "",
    @SerialName("actor_principal_id") val actorPrincipalId: String = "",
    @SerialName("actor_device_id") val actorDeviceId: String = "",
    @SerialName("rollback_from_revision") val rollbackFromRevision: Long = 0,
    @SerialName("created_at") val createdAt: String = "",
)

@Serializable
data class ConfigRevisionsResponse(
    val revisions: List<ConfigRevisionEntry> = emptyList(),
)

@Serializable
data class ConfigRollbackRequest(
    @SerialName("base_revision") val baseRevision: Long,
    @SerialName("target_revision") val targetRevision: Long,
    val reason: String? = null,
    @SerialName("unlock_proof") val unlockProof: ConfigUnlockProof? = null,
)

@Serializable
data class ConfigImportRequest(
    @SerialName("base_revision") val baseRevision: Long,
    val yaml: String,
    val reason: String? = null,
    @SerialName("unlock_proof") val unlockProof: ConfigUnlockProof? = null,
)

@Serializable
data class VaultSecretMeta(
    val name: String,
    val configured: Boolean = true,
    val fingerprint: String = "",
    @SerialName("key_version") val keyVersion: Int = 1,
    @SerialName("mesh_scope") val meshScope: String = "global",
    @SerialName("updated_at") val updatedAt: String = "",
    @SerialName("updated_by") val updatedBy: String = "",
)

@Serializable
data class VaultSecretsResponse(
    val secrets: List<VaultSecretMeta> = emptyList(),
)

@OptIn(ExperimentalSerializationApi::class)
@Serializable
data class SecretWriteRequest(
    val name: String,
    val value: String,
    @EncodeDefault(EncodeDefault.Mode.ALWAYS)
    @SerialName("mesh_scope") val meshScope: String = "global",
    @SerialName("unlock_proof") val unlockProof: ConfigUnlockProof? = null,
)

@OptIn(ExperimentalSerializationApi::class)
@Serializable
data class SecretDeleteRequest(
    @EncodeDefault(EncodeDefault.Mode.ALWAYS)
    val force: Boolean = false,
    @SerialName("unlock_proof") val unlockProof: ConfigUnlockProof? = null,
)

@Serializable
data class SecretDeleteResponse(
    val deleted: Boolean = false,
    val name: String = "",
)

@OptIn(ExperimentalSerializationApi::class)
@Serializable
data class TestConnectionRequest(
    val kind: String,
    val provider: String? = null,
    val protocol: String? = null,
    @SerialName("base_url") val baseUrl: String? = null,
    @SerialName("credential_ref") val credentialRef: String? = null,
    @SerialName("transient_credential") val transientCredential: String? = null,
    @EncodeDefault(EncodeDefault.Mode.ALWAYS)
    @SerialName("allow_private_endpoint") val allowPrivateEndpoint: Boolean = false,
    @SerialName("unlock_proof") val unlockProof: ConfigUnlockProof? = null,
)

@Serializable
data class DiscoveredModelCapabilities(
    val streaming: Boolean = true,
    val tools: Boolean = true,
    @SerialName("structured_output") val structuredOutput: Boolean = false,
    val vision: Boolean = false,
    val reasoning: Boolean = false,
    val tokenizer: String = "cl100k_base",
    @SerialName("egress_zone") val egressZone: String = "cloud",
)

@Serializable
data class DiscoveredModelPricing(
    @SerialName("micros_per_million_input_tokens") val microsPerMillionInputTokens: Long = 0,
    @SerialName("micros_per_million_output_tokens") val microsPerMillionOutputTokens: Long = 0,
    @SerialName("micros_per_million_cache_tokens") val microsPerMillionCacheTokens: Long = 0,
    @SerialName("micros_per_million_cache_write_tokens") val microsPerMillionCacheWriteTokens: Long = 0,
    @SerialName("micros_per_million_reasoning_tokens") val microsPerMillionReasoningTokens: Long = 0,
)

@Serializable
data class DiscoveredModel(
    val id: String = "",
    @SerialName("display_name") val displayName: String? = null,
    @SerialName("context_tokens") val contextTokens: Int = 0,
    @SerialName("max_output_tokens") val maxOutputTokens: Int = 0,
    @SerialName("owned_by") val ownedBy: String? = null,
    @SerialName("recommended_protocol") val recommendedProtocol: String = "",
    val capabilities: DiscoveredModelCapabilities? = null,
    val pricing: DiscoveredModelPricing? = null,
    @SerialName("price_known") val priceKnown: Boolean = false,
)

@Serializable
data class TestConnectionResponse(
    val ok: Boolean = false,
    val status: Int = 0,
    @SerialName("latency_ms") val latencyMs: Long = 0,
    val message: String? = null,
    @SerialName("discovery_supported") val discoverySupported: Boolean = false,
    @SerialName("discovery_note") val discoveryNote: String? = null,
    @SerialName("discovered_models") val discoveredModels: List<DiscoveredModel> = emptyList(),
)

@Serializable
data class DiscoverModelsRequest(
    val provider: String? = null,
    val protocol: String? = null,
    @SerialName("base_url") val baseUrl: String? = null,
    @SerialName("credential_ref") val credentialRef: String? = null,
    @SerialName("transient_credential") val transientCredential: String? = null,
    @SerialName("allow_private_endpoint") val allowPrivateEndpoint: Boolean = false,
    @SerialName("unlock_proof") val unlockProof: ConfigUnlockProof? = null,
)

@Serializable
data class DiscoverModelsResponse(
    val ok: Boolean = false,
    @SerialName("discovery_supported") val discoverySupported: Boolean = true,
    @SerialName("discovery_note") val discoveryNote: String? = null,
    val models: List<DiscoveredModel> = emptyList(),
    @SerialName("latency_ms") val latencyMs: Long = 0,
    val status: Int = 0,
    val error: String? = null,
)

@Serializable
data class LegacyFileSecretItem(
    @SerialName("source_id") val sourceId: String = "",
    @SerialName("display_path") val displayPath: String = "",
    val basename: String = "",
    @SerialName("config_paths") val configPaths: List<String> = emptyList(),
    @SerialName("suggested_vault_name") val suggestedVaultName: String = "",
    @SerialName("already_in_vault") val alreadyInVault: Boolean = false,
    val status: String = "ready",
    @SerialName("file_fingerprint") val fileFingerprint: String = "",
    @SerialName("content_sha256") val contentSha256: String = "",
    @SerialName("source_layer") val sourceLayer: String = "yaml",
    val locked: Boolean = false,
    @SerialName("test_kind") val testKind: String = "",
    @SerialName("test_provider") val testProvider: String = "",
)

@Serializable
data class LegacySecretsResponse(
    val count: Int = 0,
    val items: List<LegacyFileSecretItem> = emptyList(),
)

@OptIn(ExperimentalSerializationApi::class)
@Serializable
data class SecretMigrateItemRequest(
    @SerialName("source_id") val sourceId: String,
    @SerialName("target_vault_name") val targetVaultName: String,
    @EncodeDefault(EncodeDefault.Mode.ALWAYS)
    @SerialName("mesh_scope") val meshScope: String = "global",
    @SerialName("expected_content_sha256") val expectedContentSha256: String,
)

@OptIn(ExperimentalSerializationApi::class)
@Serializable
data class SecretMigrateRequest(
    @SerialName("base_revision") val baseRevision: Long,
    val items: List<SecretMigrateItemRequest>,
    @EncodeDefault(EncodeDefault.Mode.ALWAYS)
    @SerialName("verify_connectivity") val verifyConnectivity: Boolean = true,
    @SerialName("unlock_proof") val unlockProof: ConfigUnlockProof? = null,
)

@Serializable
data class SecretMigrateConnectivity(
    val tested: Boolean = false,
    val ok: Boolean = false,
    val status: Int = 0,
    @SerialName("latency_ms") val latencyMs: Long = 0,
    val message: String = "",
)

@Serializable
data class SecretShredGuidance(
    @SerialName("display_path") val displayPath: String = "",
    @SerialName("linux_cmd") val linuxCmd: String = "",
    @SerialName("macos_cmd") val macosCmd: String = "",
    @SerialName("cli_cmd") val cliCmd: String = "aura secrets shred-legacy --apply",
    @SerialName("yaml_cleanup_required") val yamlCleanupRequired: Boolean = false,
)

@Serializable
data class SecretMigrateItemResult(
    @SerialName("source_id") val sourceId: String = "",
    @SerialName("target_vault_name") val targetVaultName: String = "",
    val fingerprint: String = "",
    @SerialName("mesh_scope") val meshScope: String = "global",
    @SerialName("config_paths") val configPaths: List<String> = emptyList(),
    val connectivity: SecretMigrateConnectivity? = null,
    @SerialName("shred_guidance") val shredGuidance: SecretShredGuidance = SecretShredGuidance(),
)

@Serializable
data class SecretMigrateResponse(
    val revision: Long = 0,
    @SerialName("active_revision") val activeRevision: Long = 0,
    @SerialName("global_revision") val globalRevision: Long = 0,
    @SerialName("node_local_revision") val nodeLocalRevision: Long = 0,
    @SerialName("reloaded_subsystems") val reloadedSubsystems: List<String> = emptyList(),
    val migrated: List<SecretMigrateItemResult> = emptyList(),
)

@Serializable
data class SystemRestartRequest(
    val reason: String? = null,
    @SerialName("unlock_proof") val unlockProof: ConfigUnlockProof? = null,
)

@Serializable
data class SystemRestartResponse(
    val restarting: Boolean = false,
    @SerialName("scheduled_at") val scheduledAt: String = "",
)

@Serializable
data class WsConfigUpdatedPayload(
    val revision: Long = 0,
    @SerialName("active_revision") val activeRevision: Long = 0,
    @SerialName("global_revision") val globalRevision: Long = 0,
    @SerialName("node_local_revision") val nodeLocalRevision: Long = 0,
    @SerialName("reloaded_subsystems") val reloadedSubsystems: List<String> = emptyList(),
)

@Serializable
data class WsConfigRestartRequiredPayload(
    val revision: Long = 0,
    @SerialName("pending_restart") val pendingRestart: Boolean = true,
    @SerialName("pending_restart_fields") val pendingRestartFields: List<String> = emptyList(),
)

sealed class ConfigSchemaFetchResult {
    data object NotModified : ConfigSchemaFetchResult()
    data class Updated(val etag: String, val schema: JsonObject) : ConfigSchemaFetchResult()
}

data class ConfigSchemaFieldMeta(
    val key: String,
    val pointer: String,
    val title: String,
    val description: String,
    val type: String,
    val tier: Int,
    val reload: String,
    val biometric: String,
    val meshScope: String,
    val group: String,
    val widget: String,
    val secretRef: Boolean,
    val enumValues: List<String> = emptyList(),
    val children: List<ConfigSchemaFieldMeta> = emptyList(),
    val label: String = title,
    val help: String = description,
    val unit: String = "",
    val order: Int = Int.MAX_VALUE,
    val minimum: Double? = null,
    val maximum: Double? = null,
    val pattern: String = "",
    val items: ConfigSchemaFieldMeta? = null,
    val additionalProperties: ConfigSchemaFieldMeta? = null,
    val depth: Int = 0,
) {
    val displayLabel: String
        get() = label.ifBlank { title }.ifBlank { key.replace('_', ' ') }

    val displayHelp: String
        get() = help.ifBlank { description }

    val isReadOnlyTier3: Boolean
        get() = tier >= 3 || reload == "bootstrap"
}

object ConfigSchemaParser {
    const val MAX_SCHEMA_DEPTH = 10

    fun parseSections(schema: JsonObject): List<ConfigSchemaFieldMeta> {
        val props = (schema["properties"] as? JsonObject) ?: return emptyList()
        return props.entries
            .mapNotNull { (key, value) ->
                val obj = value as? JsonObject ?: return@mapNotNull null
                parseNode(key = key, pointer = "/$key", obj = obj, depth = 0)
            }
            .sortedWith(compareBy<ConfigSchemaFieldMeta>({ it.order }, { it.key }))
    }

    private fun parseNode(
        key: String,
        pointer: String,
        obj: JsonObject,
        depth: Int,
    ): ConfigSchemaFieldMeta {
        val childProps = obj["properties"] as? JsonObject
        val children = if (childProps != null && depth < MAX_SCHEMA_DEPTH) {
            childProps.entries
                .mapNotNull { (childKey, childVal) ->
                    val childObj = childVal as? JsonObject ?: return@mapNotNull null
                    parseNode(
                        key = childKey,
                        pointer = "$pointer/$childKey",
                        obj = childObj,
                        depth = depth + 1,
                    )
                }
                .sortedWith(compareBy<ConfigSchemaFieldMeta>({ it.order }, { it.key }))
        } else {
            emptyList()
        }

        val itemsObj = obj["items"] as? JsonObject
        val parsedItems = if (itemsObj != null && depth < MAX_SCHEMA_DEPTH) {
            parseNode(
                key = "${key}_item",
                pointer = "$pointer/*",
                obj = itemsObj,
                depth = depth + 1,
            )
        } else {
            null
        }

        val addPropsObj = (obj["additionalProperties"] as? JsonObject)?.takeUnless { it.containsKey("not") && it.size == 1 }
        val parsedAdditional = if (addPropsObj != null && depth < MAX_SCHEMA_DEPTH) {
            parseNode(
                key = "*",
                pointer = "$pointer/*",
                obj = addPropsObj,
                depth = depth + 1,
            )
        } else {
            null
        }

        val enumList = (obj["enum"] as? JsonArray)
            ?.mapNotNull { (it as? JsonPrimitive)?.contentOrNull }
            ?: emptyList()

        val rawType = when (val t = obj["type"]) {
            is JsonPrimitive -> t.contentOrNull ?: "object"
            is JsonArray -> t.mapNotNull { (it as? JsonPrimitive)?.contentOrNull }
                .firstOrNull { it != "null" } ?: "string"
            else -> when {
                children.isNotEmpty() || parsedAdditional != null -> "object"
                parsedItems != null -> "array"
                else -> "string"
            }
        }

        val label = (obj["x-aura-label"] as? JsonPrimitive)?.contentOrNull
            ?: (obj["title"] as? JsonPrimitive)?.contentOrNull
            ?: humanizeKey(key)
        val help = (obj["x-aura-help"] as? JsonPrimitive)?.contentOrNull
            ?: (obj["description"] as? JsonPrimitive)?.contentOrNull
            ?: ""
        val unit = (obj["x-aura-unit"] as? JsonPrimitive)?.contentOrNull.orEmpty()
        val order = (obj["x-aura-order"] as? JsonPrimitive)?.intOrNull ?: Int.MAX_VALUE
        val pattern = (obj["pattern"] as? JsonPrimitive)?.contentOrNull.orEmpty()
        val secretRef = (obj["x-aura-secret-ref"] as? JsonPrimitive)?.booleanOrNull ?: false
        val explicitWidget = (obj["x-aura-widget"] as? JsonPrimitive)?.contentOrNull
        val inferredWidget = explicitWidget ?: inferWidget(
            rawType = rawType,
            secretRef = secretRef,
            unit = unit,
            enumValues = enumList,
            pattern = pattern,
            children = children,
            items = parsedItems,
            additionalProperties = parsedAdditional,
        )

        return ConfigSchemaFieldMeta(
            key = key,
            pointer = pointer,
            title = (obj["title"] as? JsonPrimitive)?.contentOrNull ?: label,
            description = (obj["description"] as? JsonPrimitive)?.contentOrNull ?: help,
            type = rawType,
            tier = (obj["x-aura-tier"] as? JsonPrimitive)?.intOrNull ?: 1,
            reload = (obj["x-aura-reload"] as? JsonPrimitive)?.contentOrNull ?: "hot",
            biometric = (obj["x-aura-biometric"] as? JsonPrimitive)?.contentOrNull ?: "never",
            meshScope = (obj["x-aura-mesh-scope"] as? JsonPrimitive)?.contentOrNull ?: "global",
            group = (obj["x-aura-group"] as? JsonPrimitive)?.contentOrNull ?: "general",
            widget = inferredWidget,
            secretRef = secretRef,
            enumValues = enumList,
            children = children,
            label = label,
            help = help,
            unit = unit,
            order = order,
            minimum = (obj["minimum"] as? JsonPrimitive)?.doubleOrNull,
            maximum = (obj["maximum"] as? JsonPrimitive)?.doubleOrNull,
            pattern = pattern,
            items = parsedItems,
            additionalProperties = parsedAdditional,
            depth = depth,
        )
    }

    private fun inferWidget(
        rawType: String,
        secretRef: Boolean,
        unit: String,
        enumValues: List<String>,
        pattern: String,
        children: List<ConfigSchemaFieldMeta>,
        items: ConfigSchemaFieldMeta?,
        additionalProperties: ConfigSchemaFieldMeta?,
    ): String {
        if (secretRef) return "secret_ref"
        if (unit == "usd_micros") return "usd_micros"
        if (enumValues.isNotEmpty()) {
            return if (enumValues.size <= 4) "segmented" else "select"
        }
        return when (rawType) {
            "boolean" -> "toggle"
            "integer", "number" -> "number"
            "array" -> if (items?.type == "object" || !items?.children.isNullOrEmpty()) "object_list" else "string_list"
            "object" -> if (children.isEmpty() && additionalProperties != null) "kv_map" else "section"
            "string" -> when {
                pattern.contains("vault://") || pattern.contains("env://") -> "secret_ref"
                pattern.contains("ms|s|m|h") -> "duration"
                pattern.contains("KiB|MiB|GiB") || pattern.contains("KB|MB|GB") -> "byte_size"
                else -> "text"
            }
            else -> "text"
        }
    }

    private fun humanizeKey(raw: String): String =
        raw.split('_', '-')
            .filter { it.isNotEmpty() }
            .joinToString(" ") { part ->
                part.replaceFirstChar { if (it.isLowerCase()) it.titlecase() else it.toString() }
            }

    fun flattenFields(sections: List<ConfigSchemaFieldMeta>): List<ConfigSchemaFieldMeta> {
        val out = ArrayList<ConfigSchemaFieldMeta>()
        fun visit(node: ConfigSchemaFieldMeta) {
            out.add(node)
            for (child in node.children) {
                visit(child)
            }
        }
        for (section in sections) {
            visit(section)
        }
        return out
    }

    fun maxTreeDepth(sections: List<ConfigSchemaFieldMeta>): Int {
        var best = 0
        fun visit(node: ConfigSchemaFieldMeta) {
            if (node.depth > best) best = node.depth
            node.children.forEach(::visit)
            node.items?.let(::visit)
            node.additionalProperties?.let(::visit)
        }
        sections.forEach(::visit)
        return best
    }
}
