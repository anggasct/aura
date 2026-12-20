package dev.aura.mobile.protocol

import kotlinx.serialization.EncodeDefault
import kotlinx.serialization.ExperimentalSerializationApi
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.booleanOrNull
import kotlinx.serialization.json.contentOrNull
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
data class ConfigProvenanceEntry(
    val source: String = "default",
    val locked: Boolean = false,
    @SerialName("pending_restart") val pendingRestart: Boolean = false,
    val tier: Int = 1,
    @SerialName("mesh_scope") val meshScope: String = "global",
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
    @SerialName("base_url") val baseUrl: String? = null,
    @SerialName("credential_ref") val credentialRef: String? = null,
    @SerialName("transient_credential") val transientCredential: String? = null,
    @EncodeDefault(EncodeDefault.Mode.ALWAYS)
    @SerialName("allow_private_endpoint") val allowPrivateEndpoint: Boolean = false,
    @SerialName("unlock_proof") val unlockProof: ConfigUnlockProof? = null,
)

@Serializable
data class TestConnectionResponse(
    val ok: Boolean = false,
    val status: Int = 0,
    @SerialName("latency_ms") val latencyMs: Long = 0,
    val message: String? = null,
)

@Serializable
data class DiscoverModelsRequest(
    val provider: String? = null,
    val protocol: String? = null,
    @SerialName("base_url") val baseUrl: String? = null,
    @SerialName("credential_ref") val credentialRef: String? = null,
    @SerialName("transient_credential") val transientCredential: String? = null,
)

@Serializable
data class DiscoveredModel(
    val id: String = "",
    @SerialName("display_name") val displayName: String? = null,
    @SerialName("context_tokens") val contextTokens: Int = 0,
    @SerialName("owned_by") val ownedBy: String? = null,
)

@Serializable
data class DiscoverModelsResponse(
    val ok: Boolean = false,
    val models: List<DiscoveredModel> = emptyList(),
    @SerialName("latency_ms") val latencyMs: Long = 0,
    val status: Int = 0,
    val error: String? = null,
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
)

object ConfigSchemaParser {
    fun parseSections(schema: JsonObject): List<ConfigSchemaFieldMeta> {
        val props = (schema["properties"] as? JsonObject) ?: return emptyList()
        return props.entries
            .sortedBy { it.key }
            .mapNotNull { (key, value) ->
                val obj = value as? JsonObject ?: return@mapNotNull null
                parseNode(key = key, pointer = "/$key", obj = obj, depth = 0)
            }
    }

    private fun parseNode(
        key: String,
        pointer: String,
        obj: JsonObject,
        depth: Int,
    ): ConfigSchemaFieldMeta {
        val childProps = (obj["properties"] as? JsonObject)
        val children = if (childProps != null && depth < 3) {
            childProps.entries
                .sortedBy { it.key }
                .mapNotNull { (childKey, childVal) ->
                    val childObj = childVal as? JsonObject ?: return@mapNotNull null
                    parseNode(
                        key = childKey,
                        pointer = "$pointer/$childKey",
                        obj = childObj,
                        depth = depth + 1,
                    )
                }
        } else {
            emptyList()
        }
        val enumList = (obj["enum"] as? kotlinx.serialization.json.JsonArray)
            ?.mapNotNull { (it as? JsonPrimitive)?.contentOrNull }
            ?: emptyList()
        val rawType = when (val t = obj["type"]) {
            is JsonPrimitive -> t.contentOrNull ?: "object"
            else -> if (children.isNotEmpty()) "object" else "string"
        }
        return ConfigSchemaFieldMeta(
            key = key,
            pointer = pointer,
            title = (obj["title"] as? JsonPrimitive)?.contentOrNull ?: key.replace('_', ' '),
            description = (obj["description"] as? JsonPrimitive)?.contentOrNull.orEmpty(),
            type = rawType,
            tier = (obj["x-aura-tier"] as? JsonPrimitive)?.intOrNull ?: 1,
            reload = (obj["x-aura-reload"] as? JsonPrimitive)?.contentOrNull ?: "hot",
            biometric = (obj["x-aura-biometric"] as? JsonPrimitive)?.contentOrNull ?: "never",
            meshScope = (obj["x-aura-mesh-scope"] as? JsonPrimitive)?.contentOrNull ?: "global",
            group = (obj["x-aura-group"] as? JsonPrimitive)?.contentOrNull ?: "general",
            widget = (obj["x-aura-widget"] as? JsonPrimitive)?.contentOrNull ?: rawType,
            secretRef = (obj["x-aura-secret-ref"] as? JsonPrimitive)?.booleanOrNull ?: false,
            enumValues = enumList,
            children = children,
        )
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
}
