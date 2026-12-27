package dev.aura.mobile.protocol

import dev.aura.mobile.crypto.PlatformCrypto
import kotlinx.serialization.DeserializationStrategy
import kotlinx.serialization.EncodeDefault
import kotlinx.serialization.ExperimentalSerializationApi
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonContentPolymorphicSerializer
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.contentOrNull

val AuraWireJson: Json = Json {
    encodeDefaults = false
    ignoreUnknownKeys = true
    explicitNulls = false
}

@Serializable
data class ApiErrorEnvelope(
    val error: ApiErrorBody,
    val file: String? = null,
)

@Serializable
data class ApiErrorBody(
    val code: String,
    val message: String,
)

open class AppApiException(
    val statusCode: Int,
    val errorCode: String,
    override val message: String,
    val file: String? = null,
) : Exception(message) {
    val isRevokedOrExpired: Boolean
        get() = statusCode == 401 && (errorCode == "device_revoked" || errorCode == "device_idle_expired")
}

@Serializable
data class IdentityProof(
    @SerialName("protocol_version") val protocolVersion: Int,
    val fingerprint: String,
    @SerialName("public_key_ed25519") val publicKeyEd25519: String,
    @SerialName("public_base_url") val publicBaseUrl: String,
    val nonce: String,
    val signature: String,
    @SerialName("relay_route_id") val relayRouteId: String? = null,
    @SerialName("relay_static_x25519_b64") val relayStaticX25519B64: String? = null,
    @SerialName("relay_binding_signature_b64") val relayBindingSignatureB64: String? = null,
    @SerialName("server_version") val serverVersion: String? = null,
    @SerialName("api_level") val apiLevel: Int? = null,
    @SerialName("min_client_version") val minClientVersion: Map<String, String>? = null,
    @SerialName("boot_id") val bootId: String? = null,
)

@Serializable
data class PairRedeemRequest(
    @SerialName("setup_code") val setupCode: String,
    @SerialName("device_name") val deviceName: String,
    val platform: String,
    @SerialName("public_key_alg") val publicKeyAlg: String,
    @SerialName("public_key_b64") val publicKeyB64: String,
    @SerialName("requested_capabilities") val requestedCapabilities: List<String>,
    val match: Int? = null,
)

@Serializable
data class PairRedeemResponse(
    @SerialName("request_id") val requestId: String,
    @SerialName("poll_token") val pollToken: String,
    @SerialName("expires_at") val expiresAt: String,
)

@Serializable
data class PairStatusResponse(
    @SerialName("request_id") val requestId: String,
    val state: String,
    @SerialName("device_id") val deviceId: String? = null,
    val credential: String? = null,
)

@Serializable
data class RelayStatusResponse(
    val enabled: Boolean = false,
    val state: String = "disabled",
    val mode: String = "off",
    @SerialName("relay_url") val relayUrl: String = "",
    @SerialName("official_url") val officialUrl: String = "",
    @SerialName("route_id") val routeId: String = "",
    @SerialName("last_connected_at") val lastConnectedAt: String? = null,
    @SerialName("last_error") val lastError: String? = null,
    @SerialName("active_clients") val activeClients: Int = 0,
)

@Serializable
data class RotateResponse(
    @SerialName("device_id") val deviceId: String,
    val credential: String,
    @SerialName("credential_version") val credentialVersion: Int,
    @SerialName("previous_valid_until") val previousValidUntil: String? = null,
)

@Serializable
data class PushOptionsResponse(
    val providers: List<String> = emptyList(),
    @SerialName("gateway_url") val gatewayUrl: String = "",
    @SerialName("fcm_project_id") val fcmProjectId: String = "",
    @SerialName("vapid_public_key") val vapidPublicKey: String = "",
)

@Serializable
data class PushRegistrationRequest(
    @SerialName("push_provider") val pushProvider: String,
    @SerialName("push_target") val pushTarget: String,
    @SerialName("push_environment") val pushEnvironment: String? = null,
    val environment: String? = null,
    val p256dh: String? = null,
    val auth: String? = null,
    @SerialName("project_id") val projectId: String? = null,
)

@Serializable
data class PushRegistrationResponse(
    @SerialName("device_id") val deviceId: String,
    @SerialName("push_provider") val pushProvider: String,
    @SerialName("push_environment") val pushEnvironment: String? = null,
    val registered: Boolean = true,
)

@Serializable
data class PushAckRequest(
    @SerialName("delivery_id") val deliveryId: String,
    val shown: Boolean,
)

@Serializable
data class PushTestResponse(
    @SerialName("delivery_id") val deliveryId: String = "",
)

@Serializable
data class PushGatewayRegisterRequest(
    val token: String,
    @SerialName("project_id") val projectId: String,
    @SerialName("server_key") val serverKey: String,
)

@Serializable
data class PushGatewayRegisterResponse(
    val handle: String = "",
)

@Serializable
data class EncryptedPushPayload(
    val v: Int = 1,
    @SerialName("delivery_id") val deliveryId: String = "",
    val event: String = "",
    val ref: String = "",
    val title: String = "",
    val text: String = "",
    @SerialName("sent_at") val sentAt: String = "",
)

@Serializable
data class AppForegroundPayload(
    val active: Boolean,
)

@Serializable
data class DevicePushChangedPayload(
    @SerialName("device_id") val deviceId: String = "",
    val state: String = "",
    val provider: String = "",
)

@Serializable
data class PushResultPayload(
    @SerialName("device_id") val deviceId: String = "",
    @SerialName("delivery_id") val deliveryId: String = "",
    val result: String = "",
    @SerialName("after_ms") val afterMs: Long = 0L,
)

@Serializable
data class PushWakeupPayload(
    val v: Int,
    @SerialName("event_type") val eventType: String,
    @SerialName("ref_id") val refId: String,
    val priority: String,
    @SerialName("collapse_key") val collapseKey: String? = null,
    @SerialName("sent_at") val sentAt: String,
)

@Serializable
data class SessionSummary(
    val id: String,
    @SerialName("owner_id") val ownerId: String = "",
    @SerialName("agent_id") val agentId: String = "main",
    val origin: String = "",
    @SerialName("delivery_mode") val deliveryMode: String = "queue",
    @SerialName("delivery_mode_override") val deliveryModeOverride: String? = null,
    val title: String = "",
    @SerialName("title_locked") val titleLocked: Boolean = false,
    @SerialName("source_session_id") val sourceSessionId: String? = null,
    @SerialName("last_sequence") val lastSequence: Long = 0,
    val tainted: Boolean = false,
    @SerialName("created_at") val createdAt: String = "",
    @SerialName("updated_at") val updatedAt: String = "",
    @SerialName("project_id") val projectId: String? = null,
    @SerialName("project_slug") val projectSlug: String? = null,
    @SerialName("project_name") val projectName: String? = null,
    @SerialName("project_host_kind") val projectHostKind: String? = null,
    @SerialName("project_folder_count") val projectFolderCount: Int = 0,
    @SerialName("approval_mode") val approvalMode: String? = null,
    @SerialName("approval_source") val approvalSource: String? = null,
    @SerialName("approval_mode_override") val approvalModeOverride: String? = null,
    @SerialName("sandbox_mode") val sandboxMode: String? = null,
    @SerialName("sandbox_source") val sandboxSource: String? = null,
    @SerialName("sandbox_mode_override") val sandboxModeOverride: String? = null,
    @SerialName("sandbox_expires_at") val sandboxExpiresAt: String? = null,
    val team: SessionTeamCounts? = null,
    @SerialName("needs_you") val needsYou: Int = 0,
    val metadata: JsonObject? = null,
)

@Serializable
data class ListSessionsResponse(
    val sessions: List<SessionSummary> = emptyList(),
    @SerialName("next_cursor") val nextCursor: String? = null,
    @SerialName("has_more") val hasMore: Boolean = false,
)

@Serializable
data class PersonaSummary(
    val id: String,
    val name: String = "",
    val description: String = "",
    val instructions: String = "",
    @SerialName("is_default") val isDefault: Boolean = false,
    @SerialName("is_builtin") val isBuiltin: Boolean = false,
    @SerialName("is_customized") val isCustomized: Boolean = false,
    val enabled: Boolean = true,
    @SerialName("show_in_chat") val showInChat: Boolean = true,
    @SerialName("tools_inherited") val toolsInherited: Boolean = false,
    @SerialName("model_route") val modelRoute: String = "",
    val audience: String = "owner",
    @SerialName("budget_tokens") val budgetTokens: Int = 0,
    val tools: List<String> = emptyList(),
    val plugins: List<String> = emptyList(),
    val knowledge: List<String> = emptyList(),
    @SerialName("principal_tools") val principalTools: List<String> = emptyList(),
    @SerialName("public_tools") val publicTools: List<String> = emptyList(),
)

@Serializable
data class CatalogToolEntry(
    val name: String = "",
    val label: String = "",
    val description: String = "",
    val category: String = "",
    @SerialName("category_label") val categoryLabel: String = "",
    val risk: String = "read",
    @SerialName("opt_in") val optIn: Boolean = false,
    @SerialName("owner_only") val ownerOnly: Boolean = false,
    @SerialName("required_capabilities") val requiredCapabilities: List<String> = emptyList(),
    @SerialName("missing_capabilities") val missingCapabilities: List<String> = emptyList(),
    val available: Boolean = true,
    @SerialName("allow_trusted") val allowTrusted: Boolean = false,
    @SerialName("allow_public") val allowPublic: Boolean = false,
)

@Serializable
data class CatalogPluginEntry(
    val id: String = "",
    val name: String = "",
    val description: String = "",
    val state: String = "",
    val enabled: Boolean = false,
    val tools: List<String> = emptyList(),
)

@Serializable
data class CatalogMCPServerEntry(
    val name: String = "",
    val entry: String = "",
    val transport: String = "",
    val trusted: Boolean = false,
    val tools: List<String> = emptyList(),
)

@Serializable
data class CatalogKnowledgeCollectionEntry(
    val id: String = "",
    val name: String = "",
    val trusted: Boolean = false,
)

@Serializable
data class PersonaCapabilitiesCatalog(
    val tools: List<CatalogToolEntry> = emptyList(),
    val plugins: List<CatalogPluginEntry> = emptyList(),
    @SerialName("mcp_servers") val mcpServers: List<CatalogMCPServerEntry> = emptyList(),
    @SerialName("knowledge_collections") val knowledgeCollections: List<CatalogKnowledgeCollectionEntry> = emptyList(),
)

@Serializable
data class PluginSecretRequirement(
    val name: String = "",
    val label: String = "",
    val ref: String = "",
    @SerialName("vault_name") val vaultName: String = "",
    val configured: Boolean = false,
    val secret: Boolean = true,
    val placeholder: String = "",
    @SerialName("help_text") val helpText: String = "",
)

@Serializable
data class PluginToolSummary(
    val id: String = "",
    val name: String = "",
    val label: String = "",
    val description: String = "",
    val tier: String = "read",
)

@Serializable
data class InstalledPluginItem(
    val id: String = "",
    val name: String = "",
    val version: String = "",
    val description: String = "",
    val state: String = "",
    val enabled: Boolean = false,
    @SerialName("pending_approval") val pendingApproval: Boolean = false,
    val digest: String = "",
    @SerialName("auth_kind") val authKind: String = "none",
    @SerialName("auth_status") val authStatus: String = "none",
    @SerialName("required_secrets") val requiredSecrets: List<PluginSecretRequirement> = emptyList(),
    val egress: List<String> = emptyList(),
    val tools: List<PluginToolSummary> = emptyList(),
    @SerialName("enabled_personas") val enabledPersonas: List<String> = emptyList(),
)

@Serializable
data class InstalledMCPServerItem(
    val name: String = "",
    val entry: String = "",
    val transport: String = "",
    @SerialName("target_summary") val targetSummary: String = "",
    @SerialName("trust_state") val trustState: String = "",
    val trusted: Boolean = false,
    @SerialName("pinned_tool_count") val pinnedToolCount: Int = 0,
    val tools: List<String> = emptyList(),
    @SerialName("enabled_personas") val enabledPersonas: List<String> = emptyList(),
)

@Serializable
data class InstalledSkillItem(
    val id: String = "",
    val name: String = "",
    val description: String = "",
    val origin: String = "",
    val state: String = "",
    val enabled: Boolean = false,
)

@Serializable
data class InstalledPluginsBundle(
    val plugins: List<InstalledPluginItem> = emptyList(),
    @SerialName("mcp_servers") val mcpServers: List<InstalledMCPServerItem> = emptyList(),
    val skills: List<InstalledSkillItem> = emptyList(),
)

@Serializable
data class MCPPresetEnvPlaceholder(
    val key: String = "",
    val label: String = "",
    @SerialName("vault_name") val vaultName: String = "",
    val placeholder: String = "",
    val required: Boolean = false,
)

@Serializable
data class MCPPresetTemplate(
    val name: String = "",
    val transport: String = "streamable_http",
    val command: String = "",
    val args: List<String> = emptyList(),
    val url: String = "",
    @SerialName("requires_local_runtime") val requiresLocalRuntime: Boolean = false,
    @SerialName("env_placeholders") val envPlaceholders: List<MCPPresetEnvPlaceholder> = emptyList(),
)

@Serializable
data class DiscoverPluginItem(
    val id: String = "",
    val kind: String = "",
    val category: String = "",
    @SerialName("category_label") val categoryLabel: String = "",
    val name: String = "",
    val description: String = "",
    @SerialName("icon_key") val iconKey: String = "",
    @SerialName("auth_kind") val authKind: String = "none",
    @SerialName("install_source") val installSource: String = "",
    @SerialName("registry_ref") val registryRef: String = "",
    val version: String = "",
    val installed: Boolean = false,
    @SerialName("mcp_preset") val mcpPreset: MCPPresetTemplate? = null,
    @SerialName("required_secrets") val requiredSecrets: List<PluginSecretRequirement> = emptyList(),
    val egress: List<String> = emptyList(),
    @SerialName("tools_preview") val toolsPreview: List<String> = emptyList(),
)

@Serializable
data class PluginRegistryStatus(
    val enabled: Boolean = false,
    val reachable: Boolean = false,
    @SerialName("error_hint") val errorHint: String = "",
)

@Serializable
data class PluginsCatalogResponse(
    val installed: InstalledPluginsBundle = InstalledPluginsBundle(),
    val discover: List<DiscoverPluginItem> = emptyList(),
    @SerialName("registry_status") val registryStatus: PluginRegistryStatus = PluginRegistryStatus(),
    @SerialName("google_oauth_configured") val googleOAuthConfigured: Boolean = false,
)

@Serializable
data class PluginOAuthStartRequest(
    @SerialName("prefer_paste") val preferPaste: Boolean = false,
)

@Serializable
data class PluginOAuthStartResponse(
    val status: String = "",
    @SerialName("authorize_url") val authorizeUrl: String = "",
    val state: String = "",
    @SerialName("redirect_uri") val redirectUri: String = "",
    val mode: String = "",
    @SerialName("expires_at") val expiresAt: String = "",
    @SerialName("required_secrets") val requiredSecrets: List<PluginSecretRequirement> = emptyList(),
)

@Serializable
data class PluginOAuthCompleteRequest(
    val state: String,
    @SerialName("callback_url") val callbackUrl: String,
)

@Serializable
data class PluginOAuthCompleteResponse(
    @SerialName("plugin_id") val pluginId: String = "",
    val connected: Boolean = false,
    val reloaded: Boolean = false,
)

@Serializable
data class PersonasResponse(
    @SerialName("default_agent_id") val defaultAgentId: String = "main",
    val personas: List<PersonaSummary> = emptyList(),
)

@Serializable
data class TurnEvent(
    @SerialName("ID") val id: String = "",
    @SerialName("SessionID") val sessionId: String = "",
    @SerialName("Sequence") val sequence: Long = 0,
    @SerialName("TurnID") val turnId: String = "",
    @SerialName("InvocationID") val invocationId: String = "",
    @SerialName("Branch") val branch: String = "",
    @SerialName("Author") val author: String = "",
    @SerialName("Kind") val kind: String = "",
    @SerialName("SchemaVersion") val schemaVersion: Int = 1,
    @SerialName("Payload") val payload: JsonElement? = null,
    @SerialName("ProviderUsage") val providerUsage: JsonElement? = null,
    @SerialName("ModelDefinitionID") val modelDefinitionId: String = "",
    @SerialName("ModelVersion") val modelVersion: String = "",
    @SerialName("CreatedAt") val createdAt: String = "",
)

@Serializable
data class SessionEventsResponse(
    @SerialName("session_id") val sessionId: String,
    val events: List<TurnEvent> = emptyList(),
    @SerialName("has_more_before") val hasMoreBefore: Boolean = false,
    @SerialName("oldest_seq") val oldestSeq: Long = 0,
    @SerialName("latest_seq") val latestSeq: Long = 0,
)

@Serializable
data class ContinueSessionResponse(
    @SerialName("session_id") val sessionId: String,
    @SerialName("fork_id") val forkId: String,
    @SerialName("source_session_id") val sourceSessionId: String,
    @SerialName("source_sequence") val sourceSequence: Long,
    val tainted: Boolean = false,
    @SerialName("created_at") val createdAt: String,
)

@Serializable
data class PatchSessionRequest(
    @SerialName("project_id") val projectId: String? = null,
)

@Serializable
data class PatchSessionResponse(
    @SerialName("session_id") val sessionId: String = "",
    @SerialName("project_id") val projectId: String? = null,
    @SerialName("project_slug") val projectSlug: String? = null,
    @SerialName("project_name") val projectName: String? = null,
    @SerialName("project_host_kind") val projectHostKind: String? = null,
    @SerialName("project_folder_count") val projectFolderCount: Int = 0,
    @SerialName("approval_mode") val approvalMode: String? = null,
    @SerialName("approval_source") val approvalSource: String? = null,
    @SerialName("approval_mode_override") val approvalModeOverride: String? = null,
    @SerialName("sandbox_mode") val sandboxMode: String? = null,
    @SerialName("sandbox_source") val sandboxSource: String? = null,
    @SerialName("sandbox_mode_override") val sandboxModeOverride: String? = null,
    @SerialName("sandbox_expires_at") val sandboxExpiresAt: String? = null,
    val updated: Boolean = false,
)

@Serializable
data class SendMessageRequest(
    val text: String? = null,
    @SerialName("attachment_ids") val attachmentIds: List<String>? = null,
    @SerialName("tier_hint") val tierHint: String? = null,
    @SerialName("effort_hint") val effortHint: String? = null,
    val skill: String? = null,
    @SerialName("project_id") val projectId: String? = null,
    val about: SendMessageAboutPayload? = null,
)

@Serializable
data class SendMessageResponse(
    val kind: String = "turn",
    @SerialName("turn_id") val turnId: String,
    @SerialName("session_id") val sessionId: String,
    val state: String,
    val steered: Boolean = false,
    @SerialName("steer_id") val steerId: String? = null,
    @SerialName("skill_name") val skillName: String? = null,
    @SerialName("tier_hint") val tierHint: String? = null,
    @SerialName("effort_hint") val effortHint: String? = null,
)

@Serializable
data class CommandResponsePayload(
    val kind: String = "command",
    @SerialName("command_id") val commandId: String = "",
    @SerialName("intent_id") val intentId: String? = null,
    @SerialName("session_id") val sessionId: String = "",
    val command: String = "",
    @SerialName("operation_id") val operationId: String? = null,
    val lines: List<String> = emptyList(),
    val code: String? = null,
    val diagnostic: Boolean = false,
    @SerialName("switch_session_id") val switchSessionId: String? = null,
    @SerialName("confirmation_required") val confirmationRequired: Boolean = false,
    @SerialName("unlock_required") val unlockRequired: Boolean = false,
    @SerialName("request_digest") val requestDigest: String? = null,
    @SerialName("preview_digest") val previewDigest: String? = null,
    @SerialName("operation_input") val operationInput: JsonElement? = null,
    @SerialName("untrusted_output") val untrustedOutput: Boolean = false,
    val data: JsonElement? = null,
)

@Serializable
data class CommandProgressPayload(
    @SerialName("command_id") val commandId: String = "",
    @SerialName("session_id") val sessionId: String = "",
    val command: String = "",
    @SerialName("operation_id") val operationId: String? = null,
    val message: String = "",
)

sealed interface SendMessageOutcome {
    data class Turn(val response: SendMessageResponse) : SendMessageOutcome
    data class Command(val response: CommandResponsePayload) : SendMessageOutcome
    data class CommandAsync(val response: CommandResponsePayload) : SendMessageOutcome
}

@Serializable
data class SetDeliveryModeRequest(
    val mode: String,
)

@Serializable
data class SetDeliveryModeResponse(
    @SerialName("session_id") val sessionId: String,
    @SerialName("effective_mode") val effectiveMode: String,
    @SerialName("session_override") val sessionOverride: String = "",
    @SerialName("default_mode") val defaultMode: String = "queue",
    val updated: Boolean = false,
)

@Serializable
data class SetSessionTitleRequest(
    val title: String,
)

@Serializable
data class SetSessionTitleResponse(
    @SerialName("session_id") val sessionId: String,
    val title: String,
    @SerialName("title_locked") val titleLocked: Boolean = true,
    val updated: Boolean = false,
)

@Serializable
data class SessionUpdatedPayload(
    @SerialName("session_id") val sessionId: String,
    val title: String = "",
    @SerialName("title_locked") val titleLocked: Boolean = false,
    @SerialName("project_id") val projectId: String? = null,
    @SerialName("project_slug") val projectSlug: String? = null,
    @SerialName("project_name") val projectName: String? = null,
    @SerialName("project_host_kind") val projectHostKind: String? = null,
    @SerialName("project_folder_count") val projectFolderCount: Int = 0,
    @SerialName("approval_mode") val approvalMode: String? = null,
    @SerialName("approval_source") val approvalSource: String? = null,
    @SerialName("approval_mode_override") val approvalModeOverride: String? = null,
    @SerialName("sandbox_mode") val sandboxMode: String? = null,
    @SerialName("sandbox_source") val sandboxSource: String? = null,
    @SerialName("sandbox_mode_override") val sandboxModeOverride: String? = null,
    @SerialName("sandbox_expires_at") val sandboxExpiresAt: String? = null,
)

@Serializable
data class DeleteSessionResponse(
    val deleted: Boolean = false,
    @SerialName("session_id") val sessionId: String = "",
    @SerialName("deleted_session_ids") val deletedSessionIds: List<String> = emptyList(),
)

@Serializable
data class SessionDeletedPayload(
    @SerialName("session_id") val sessionId: String = "",
    @SerialName("deleted_session_ids") val deletedSessionIds: List<String> = emptyList(),
)

@Serializable
data class CancelTurnResponse(
    @SerialName("session_id") val sessionId: String,
    val cancelled: Boolean,
)

@Serializable
data class AttachmentPart(
    val text: String? = null,
    val image: JsonElement? = null,
    val audio: JsonElement? = null,
    val source: String? = null,
    val detail: String? = null,
)

@Serializable
data class AttachmentUploadResponse(
    @SerialName("session_id") val sessionId: String,
    @SerialName("upload_key") val uploadKey: String,
    val sha256: String,
    val kind: String,
    @SerialName("primary_artifact_id") val primaryArtifactId: String,
    @SerialName("companion_artifact_ids") val companionArtifactIds: List<String> = emptyList(),
    val part: AttachmentPart? = null,
    @SerialName("created_at") val createdAt: String = "",
)

@Serializable
data class ReviewerAssessmentView(
    val signal: String = "",
    val summary: String = "",
    @SerialName("matched_rule_ids") val matchedRuleIds: List<String> = emptyList(),
)

@Serializable
data class PairingApprovalMeshView(
    @SerialName("node_id") val nodeId: String = "",
    @SerialName("mesh_role") val meshRole: String = "",
    @SerialName("sig_alg") val sigAlg: String = "",
    @SerialName("sig_key_prefix") val sigKeyPrefix: String = "",
    @SerialName("kem_alg") val kemAlg: String = "",
    @SerialName("kem_key_prefix") val kemKeyPrefix: String = "",
    @SerialName("leader_notice") val leaderNotice: String = "",
)

@Serializable
data class PairingApprovalPayloadView(
    @SerialName("code_id") val codeId: String = "",
    @SerialName("device_name") val deviceName: String = "",
    val platform: String = "",
    val role: String = "",
    @SerialName("role_label") val roleLabel: String = "",
    @SerialName("match_number") val matchNumber: String = "",
    val via: String = "",
    val abilities: List<String> = emptyList(),
    val mesh: PairingApprovalMeshView? = null,
)

@Serializable
data class ApprovalAskView(
    val title: String = "",
    val detail: String = "",
    val more: String = "",
    val says: String = "",
    val from: String = "",
    val outside: Boolean = false,
    val every: String = "",
    @SerialName("detail_truncated") val detailTruncated: Boolean = false,
)

@Serializable
data class ApprovalCardView(
    @SerialName("token_id") val tokenId: String,
    @SerialName("approval_id") val approvalId: String = "",
    val kind: String = "turn",
    @SerialName("risk_class") val riskClass: String = "change",
    @SerialName("fresh_approval") val freshApproval: Boolean = false,
    @SerialName("unlock_required") val unlockRequired: Boolean = false,
    @SerialName("session_id") val sessionId: String = "",
    @SerialName("turn_id") val turnId: String = "",
    @SerialName("tool_name") val toolName: String = "",
    @SerialName("tool_version") val toolVersion: String = "",
    @SerialName("arguments_digest") val argumentsDigest: String = "",
    @SerialName("preview_digest") val previewDigest: String = "",
    @SerialName("card_text") val cardText: String = "",
    @SerialName("full_arguments") val fullArguments: String? = null,
    @SerialName("full_view_required") val fullViewRequired: Boolean = false,
    val ask: ApprovalAskView? = null,
    @SerialName("reason_code") val reasonCode: String? = null,
    @SerialName("taint_source") val taintSource: String? = null,
    @SerialName("standing_allowed") val standingAllowed: Boolean = false,
    @SerialName("scoped_grant_label") val scopedGrantLabel: String? = null,
    val state: String = "pending",
    val decision: String? = null,
    @SerialName("resolved_surface") val resolvedSurface: String? = null,
    @SerialName("resolved_device_label") val resolvedDeviceLabel: String? = null,
    @SerialName("created_at") val createdAt: String = "",
    @SerialName("expires_at") val expiresAt: String = "",
    @SerialName("reviewer_assessment") val reviewerAssessment: ReviewerAssessmentView? = null,
    @SerialName("target_device_id") val targetDeviceId: String? = null,
    @SerialName("target_device_name") val targetDeviceName: String? = null,
    @SerialName("workspace_alias") val workspaceAlias: String? = null,
    @SerialName("workspace_path") val workspacePath: String? = null,
    @SerialName("sandbox_posture") val sandboxPosture: String? = null,
    @SerialName("requested_role") val requestedRole: String? = null,
    @SerialName("mesh_node_id") val meshNodeId: String? = null,
    @SerialName("mesh_fingerprint") val meshFingerprint: String? = null,
    @SerialName("target_rect") val targetRect: DesktopTargetRect? = null,
    @SerialName("preview_artifact_id") val previewArtifactId: String? = null,
    val pairing: PairingApprovalPayloadView? = null,
)

@Serializable
data class ListApprovalsResponse(
    val approvals: List<ApprovalCardView> = emptyList(),
)

@Serializable
data class ApprovalChallengeRequest(
    val action: String? = null,
)

@Serializable
data class ApprovalChallengeResponse(
    val nonce: String,
    @SerialName("token_id") val tokenId: String,
    @SerialName("device_id") val deviceId: String,
    @SerialName("arguments_digest") val argumentsDigest: String,
    @SerialName("preview_digest") val previewDigest: String = "",
    @SerialName("expires_at") val expiresAt: String,
)

@Serializable
data class UnlockProof(
    val nonce: String,
    @SerialName("sig_format") val sigFormat: String,
    @SerialName("signature_b64") val signatureB64: String,
)

@Serializable
data class ResolveApprovalRequest(
    val action: String,
    @SerialName("arguments_digest") val argumentsDigest: String,
    @SerialName("preview_digest") val previewDigest: String? = null,
    @SerialName("unlock_proof") val unlockProof: UnlockProof? = null,
    val note: String? = null,
)

@Serializable
data class ResolveApprovalResponse(
    @SerialName("token_id") val tokenId: String,
    val decision: String,
    @SerialName("resolved_at") val resolvedAt: String = "",
    val degraded: Boolean = false,
)

@Serializable
data class ClarificationOption(
    val label: String,
    val description: String = "",
    val recommended: Boolean = false,
)

@Serializable
data class ClarificationQuestion(
    val id: String,
    val prompt: String,
    @SerialName("multi_select") val multiSelect: Boolean = false,
    val options: List<ClarificationOption> = emptyList(),
)

@Serializable
data class ClarificationView(
    @SerialName("token_id") val tokenId: String,
    @SerialName("clarification_id") val clarificationId: String = "",
    val kind: String = "durable",
    @SerialName("child_id") val childId: String? = null,
    @SerialName("specialist_id") val specialistId: String? = null,
    @SerialName("specialist_name") val specialistName: String? = null,
    @SerialName("parent_session_id") val parentSessionId: String? = null,
    @SerialName("session_id") val sessionId: String = "",
    @SerialName("turn_id") val turnId: String = "",
    val questions: List<ClarificationQuestion> = emptyList(),
    @SerialName("draft_answers") val draftAnswers: JsonObject? = null,
    @SerialName("current_index") val currentIndex: Int = 0,
    @SerialName("awaiting_free_text") val awaitingFreeText: Boolean = false,
    val state: String = "pending",
    @SerialName("resolved_surface") val resolvedSurface: String? = null,
    @SerialName("resolved_device_label") val resolvedDeviceLabel: String? = null,
    @SerialName("created_at") val createdAt: String = "",
    @SerialName("expires_at") val expiresAt: String = "",
)

@Serializable
data class ListClarificationsResponse(
    val clarifications: List<ClarificationView> = emptyList(),
)

@Serializable
data class ClarificationAnswerEntry(
    val id: String,
    val prompt: String,
    val selected: List<String> = emptyList(),
    @SerialName("other_text") val otherText: String = "",
)

@Serializable
data class AnswerClarificationRequest(
    val op: String? = null,
    @SerialName("question_index") val questionIndex: Int? = null,
    @SerialName("option_index") val optionIndex: Int? = null,
    val status: String? = null,
    val answers: List<ClarificationAnswerEntry>? = null,
    @SerialName("free_text") val freeText: String? = null,
)

@Serializable
data class AnswerClarificationResponse(
    val clarification: ClarificationView,
    val terminal: Boolean,
)

@Serializable
data class HubFrame(
    @SerialName("ws_seq") val wsSeq: Long = 0,
    @SerialName("hub_epoch") val hubEpoch: String = "",
    val stream: String,
    val type: String,
    @SerialName("session_id") val sessionId: String? = null,
    @SerialName("session_seq") val sessionSeq: Long? = null,
    @SerialName("turn_id") val turnId: String? = null,
    val payload: JsonElement? = null,
)

@Serializable
data class SyncRequiredPayload(
    @SerialName("hub_epoch") val hubEpoch: String,
    @SerialName("latest_ws_seq") val latestWsSeq: Long,
    val reason: String,
)

@Serializable
data class ResumedPayload(
    @SerialName("hub_epoch") val hubEpoch: String,
    @SerialName("latest_ws_seq") val latestWsSeq: Long,
)

@Serializable
data class WsErrorPayload(
    val code: String,
    val message: String,
)

@Serializable
data class ApprovalSettledPayload(
    @SerialName("token_id") val tokenId: String,
    val state: String,
    val decision: String? = null,
    @SerialName("resolved_surface") val resolvedSurface: String? = null,
    @SerialName("resolved_device_label") val resolvedDeviceLabel: String? = null,
    @SerialName("resolved_at") val resolvedAt: String? = null,
)

@Serializable
data class ClarificationSettledPayload(
    @SerialName("token_id") val tokenId: String,
    val state: String,
    @SerialName("resolved_surface") val resolvedSurface: String? = null,
    @SerialName("resolved_device_label") val resolvedDeviceLabel: String? = null,
)

@Serializable
data class TranscriptPayload(
    val text: String,
    val language: String? = null,
    @SerialName("duration_ms") val durationMs: Long? = null,
    val confidence: Double? = null,
)

@Serializable
data class CanvasMetricItem(
    val label: String = "",
    val value: String = "",
    val delta: String = "",
    val tone: String = "neutral",
)

@Serializable
data class CanvasChecklistItem(
    val id: String = "",
    val label: String = "",
    val checked: Boolean = false,
    val status: String = "",
    val detail: String = "",
)

@Serializable
data class CanvasKeyValueRow(
    val key: String = "",
    val value: String = "",
    val mono: Boolean = false,
    val tone: String = "neutral",
)

@Serializable
data class CanvasActionButton(
    val id: String = "",
    val label: String = "",
    val style: String = "secondary",
    @SerialName("action_type") val actionType: String = "prompt",
    val prompt: String = "",
    val url: String = "",
)

@Serializable(with = CanvasComponentSerializer::class)
sealed interface CanvasComponent {
    @Serializable
    data class MetricRow(
        val items: List<CanvasMetricItem> = emptyList(),
    ) : CanvasComponent

    @Serializable
    data class Progress(
        val label: String = "",
        val current: Double? = null,
        val total: Double? = null,
        val percent: Double? = null,
        val indeterminate: Boolean = false,
        val detail: String = "",
        val tone: String = "neutral",
    ) : CanvasComponent

    @Serializable
    data class Checklist(
        val id: String = "",
        val title: String = "",
        val interactive: Boolean = true,
        val items: List<CanvasChecklistItem> = emptyList(),
    ) : CanvasComponent

    @Serializable
    data class KeyValue(
        val rows: List<CanvasKeyValueRow> = emptyList(),
    ) : CanvasComponent

    @Serializable
    data class Table(
        val caption: String = "",
        val headers: List<String> = emptyList(),
        val rows: List<List<String>> = emptyList(),
    ) : CanvasComponent

    @Serializable
    data class Callout(
        val title: String = "",
        val body: String = "",
        val tone: String = "neutral",
    ) : CanvasComponent

    @Serializable
    data class Text(
        val markdown: String = "",
    ) : CanvasComponent

    @Serializable
    data object Divider : CanvasComponent

    @Serializable
    data class Actions(
        val buttons: List<CanvasActionButton> = emptyList(),
    ) : CanvasComponent

    @Serializable
    data class Unknown(
        @SerialName("type") val rawType: String = "unknown",
    ) : CanvasComponent
}

object CanvasComponentSerializer : JsonContentPolymorphicSerializer<CanvasComponent>(CanvasComponent::class) {
    override fun selectDeserializer(element: JsonElement): DeserializationStrategy<CanvasComponent> {
        val type = ((element as? JsonObject)?.get("type") as? JsonPrimitive)?.contentOrNull?.trim()?.lowercase()
        return when (type) {
            "metric_row" -> CanvasComponent.MetricRow.serializer()
            "progress" -> CanvasComponent.Progress.serializer()
            "checklist" -> CanvasComponent.Checklist.serializer()
            "key_value" -> CanvasComponent.KeyValue.serializer()
            "table" -> CanvasComponent.Table.serializer()
            "callout" -> CanvasComponent.Callout.serializer()
            "text" -> CanvasComponent.Text.serializer()
            "divider" -> CanvasComponent.Divider.serializer()
            "actions" -> CanvasComponent.Actions.serializer()
            else -> CanvasComponent.Unknown.serializer()
        }
    }
}

@Serializable
data class A2UISelectOption(
    val value: String,
    val label: String,
)

@Serializable
data class A2UIChartPoint(
    val label: String,
    val value: Double,
)

@Serializable
data class A2UIChartSeries(
    val name: String = "",
    val points: List<A2UIChartPoint> = emptyList(),
)

@Serializable
data class A2UINode(
    val type: String,
    val id: String = "",
    val title: String = "",
    val direction: String = "vertical",
    val text: String = "",
    val markdown: String = "",
    val label: String = "",
    val tone: String = "",
    val caption: String = "",
    val headers: List<String> = emptyList(),
    val rows: List<List<String>> = emptyList(),
    val sortable: Boolean = false,
    val filterable: Boolean = false,
    @SerialName("sort_columns") val sortColumns: List<String> = emptyList(),
    @SerialName("filter_columns") val filterColumns: List<String> = emptyList(),
    @SerialName("chart_type") val chartType: String = "bar",
    val series: List<A2UIChartSeries> = emptyList(),
    @SerialName("action_id") val actionId: String = "",
    @SerialName("submit_label") val submitLabel: String = "",
    @SerialName("operation_id") val operationId: String = "",
    val name: String = "",
    @SerialName("input_kind") val inputKind: String = "text",
    val placeholder: String = "",
    @SerialName("default_value") val defaultValue: JsonElement? = null,
    val required: Boolean = false,
    val min: Double? = null,
    val max: Double? = null,
    val step: Double? = null,
    val options: List<A2UISelectOption> = emptyList(),
    val style: String = "",
    val prompt: String = "",
    val children: List<A2UINode> = emptyList(),
)

@Serializable
data class A2UIBlueprint(
    @SerialName("schema_version") val schemaVersion: String = "a2ui.v1",
    val root: A2UINode? = null,
    val nodes: List<A2UINode> = emptyList(),
) {
    fun effectiveRoots(): List<A2UINode> = when {
        root != null -> listOf(root)
        else -> nodes
    }
}

@Serializable
data class MCPAppDescriptor(
    val server: String = "",
    @SerialName("resource_uri") val resourceUri: String = "",
    val html: String = "",
    val sandbox: String = "allow-scripts",
    val csp: String = "",
    @SerialName("csp_nonce") val cspNonce: String = "",
    @SerialName("bridge_nonce") val bridgeNonce: String = "",
    @SerialName("allowed_actions") val allowedActions: List<String> = emptyList(),
)

@Serializable
data class CanvasPanel(
    val id: String,
    @SerialName("owner_id") val ownerId: String = "",
    @SerialName("session_id") val sessionId: String = "",
    @SerialName("agent_id") val agentId: String = "main",
    @SerialName("schema_version") val schemaVersion: String = "legacy",
    val kind: String = "status",
    val title: String = "",
    val subtitle: String = "",
    val status: String = "active",
    val pinned: Boolean = false,
    val tainted: Boolean = false,
    @SerialName("mcp_server") val mcpServer: String = "",
    @SerialName("resource_uri") val resourceUri: String = "",
    val version: Long = 1,
    val components: List<CanvasComponent> = emptyList(),
    val blueprint: JsonObject? = null,
    @SerialName("mcp_app") val mcpApp: MCPAppDescriptor? = null,
    @SerialName("created_at") val createdAt: String = "",
    @SerialName("updated_at") val updatedAt: String = "",
)

@Serializable
data class CanvasPanelsResponse(
    val panels: List<CanvasPanel> = emptyList(),
)

@Serializable
data class CanvasPanelEnvelope(
    val panel: CanvasPanel? = null,
)

@Serializable
data class CanvasActionRequest(
    @SerialName("action_type") val actionType: String,
    @SerialName("checklist_id") val checklistId: String? = null,
    @SerialName("item_id") val itemId: String? = null,
    val checked: Boolean? = null,
    @SerialName("button_id") val buttonId: String? = null,
    @SerialName("session_id") val sessionId: String? = null,
)

@Serializable
data class CanvasActionResponse(
    val panel: CanvasPanel? = null,
    @SerialName("submitted_turn") val submittedTurn: Boolean = false,
    @SerialName("session_id") val sessionId: String = "",
)

@Serializable
data class CanvasInteractRequest(
    @SerialName("panel_version") val panelVersion: Long,
    @SerialName("action_id") val actionId: String,
    val payload: JsonObject = JsonObject(emptyMap()),
    @SerialName("session_id") val sessionId: String? = null,
    @SerialName("idempotency_key") val idempotencyKey: String? = null,
    @SerialName("bridge_nonce") val bridgeNonce: String? = null,
)

@Serializable
data class CanvasInteractResponse(
    @SerialName("interaction_id") val interactionId: String = "",
    val panel: CanvasPanel? = null,
    @SerialName("panel_version") val panelVersion: Long = 0,
    @SerialName("action_id") val actionId: String = "",
    @SerialName("submitted_turn") val submittedTurn: Boolean = false,
    @SerialName("session_id") val sessionId: String = "",
    val tainted: Boolean = false,
    @SerialName("taint_source") val taintSource: String = "",
    @SerialName("unlock_required") val unlockRequired: Boolean = false,
    @SerialName("operation_id") val operationId: String = "",
    @SerialName("operation_input") val operationInput: JsonElement? = null,
    @SerialName("operation_result") val operationResult: JsonElement? = null,
    @SerialName("created_at") val createdAt: String = "",
)

@Serializable
data class CanvasInteractionRecordedPayload(
    @SerialName("interaction_id") val interactionId: String = "",
    @SerialName("panel_id") val panelId: String = "",
    @SerialName("panel_version") val panelVersion: Long = 0,
    @SerialName("action_id") val actionId: String = "",
    @SerialName("session_id") val sessionId: String = "",
    @SerialName("submitted_turn") val submittedTurn: Boolean = false,
    val tainted: Boolean = false,
    @SerialName("taint_source") val taintSource: String = "",
    @SerialName("unlock_required") val unlockRequired: Boolean = false,
    @SerialName("operation_id") val operationId: String = "",
)

@Serializable
data class CanvasPanelUpsertedPayload(
    val panel: CanvasPanel,
)

@Serializable
data class CanvasPanelDismissedPayload(
    @SerialName("panel_id") val panelId: String,
    @SerialName("session_id") val sessionId: String = "",
    val version: Long = 0,
)

@Serializable
data class CatalogCommand(
    val name: String,
    val usage: String = "",
    val summary: String = "",
    @SerialName("turn_starting") val turnStarting: Boolean = false,
)

@Serializable
data class CatalogParam(
    val name: String,
    val flag: String = "",
    val kind: String = "string",
    val summary: String = "",
    val required: Boolean = false,
    val position: Int = 0,
    val rest: Boolean = false,
    val enum: List<String> = emptyList(),
    val default: JsonElement? = null,
    val prompt: String = "",
)

@Serializable
data class CatalogOperation(
    val id: String,
    val verb: String = "",
    val command: String = "",
    val usage: String = "",
    val summary: String = "",
    val risk: String = "read",
    @SerialName("fresh_approval") val freshApproval: Boolean = false,
    @SerialName("unlock_required") val unlockRequired: Boolean = false,
    val confirmation: String = "",
    val preview: Boolean = false,
    @SerialName("long_running") val longRunning: Boolean = false,
    @SerialName("untrusted_output") val untrustedOutput: Boolean = false,
    val params: List<CatalogParam> = emptyList(),
)

@Serializable
data class CatalogOperationGroup(
    val name: String,
    val summary: String = "",
    val operations: List<CatalogOperation> = emptyList(),
)

@Serializable
data class CommandCatalog(
    val commands: List<CatalogCommand> = emptyList(),
    val groups: List<CatalogOperationGroup> = emptyList(),
)

@Serializable
data class CommandCatalogSnapshot(
    val etag: String,
    val catalog: CommandCatalog,
    @SerialName("updated_at_ms") val updatedAtMs: Long = 0L,
)

@Serializable
data class OperationPreviewRequest(
    val input: JsonElement? = null,
    @SerialName("session_id") val sessionId: String? = null,
)

@Serializable
data class OperationChallengeRequest(
    @SerialName("request_digest") val requestDigest: String,
    @SerialName("preview_digest") val previewDigest: String,
)

@Serializable
data class OperationChallengeView(
    val nonce: String,
    @SerialName("operation_id") val operationId: String,
    @SerialName("device_id") val deviceId: String,
    @SerialName("request_digest") val requestDigest: String,
    @SerialName("preview_digest") val previewDigest: String = "",
    @SerialName("expires_at") val expiresAt: String = "",
)

@Serializable
data class OperationPreviewView(
    @SerialName("operation_id") val operationId: String,
    @SerialName("request_digest") val requestDigest: String,
    @SerialName("preview_digest") val previewDigest: String,
    val lines: List<String> = emptyList(),
    val empty: Boolean = false,
    @SerialName("unlock_required") val unlockRequired: Boolean = false,
    val risk: String = "change",
    val summary: String = "",
    val input: JsonElement? = null,
    @SerialName("unlock_challenge") val unlockChallenge: OperationChallengeView? = null,
)

@Serializable
data class OperationExecuteRequest(
    val input: JsonElement? = null,
    @SerialName("session_id") val sessionId: String? = null,
    @SerialName("preview_digest") val previewDigest: String? = null,
    @SerialName("unlock_proof") val unlockProof: UnlockProof? = null,
)

@Serializable
data class OperationResultView(
    val kind: String = "operation",
    @SerialName("operation_id") val operationId: String = "",
    val data: JsonElement? = null,
    val lines: List<String> = emptyList(),
    @SerialName("untrusted_output") val untrustedOutput: Boolean = false,
    @SerialName("request_digest") val requestDigest: String = "",
    val performed: Boolean = false,
)

@Serializable
data class PreviewStaleEnvelope(
    val error: ApiErrorBody,
    val preview: OperationPreviewView,
)

class OperationPreviewStaleException(
    val refreshedPreview: OperationPreviewView,
    override val message: String = "Preview changed; please review again",
) : Exception(message)

sealed interface OperationExecuteOutcome {
    data class Completed(val result: OperationResultView) : OperationExecuteOutcome
    data class Async(val accepted: CommandResponsePayload) : OperationExecuteOutcome
}

sealed interface CommandCatalogFetchResult {
    data object NotModified : CommandCatalogFetchResult
    data class Updated(val etag: String, val catalog: CommandCatalog) : CommandCatalogFetchResult
}

object NativeSessionId {
    private const val BASE32_ALPHABET = "abcdefghijklmnopqrstuvwxyz234567"
    private val AGENT_ID_REGEX = Regex("^[a-z0-9_-]{1,64}$")
    private val TOKEN_REGEX = Regex("^[a-z2-7]{26}$")

    fun generate(agentId: String = "main"): String {
        val clean = agentId.trim().lowercase()
        require(AGENT_ID_REGEX.matches(clean)) { "invalid agent_id: $agentId" }
        val bytes = PlatformCrypto.randomBytes(26)
        val token = buildString(26) {
            for (b in bytes) {
                append(BASE32_ALPHABET[b.toInt() and 0x1F])
            }
        }
        return "$clean/app/$token"
    }

    fun isValid(sessionId: String): Boolean {
        val parts = sessionId.split('/')
        return parts.size == 3 &&
            AGENT_ID_REGEX.matches(parts[0]) &&
            parts[1] == "app" &&
            TOKEN_REGEX.matches(parts[2])
    }
}
