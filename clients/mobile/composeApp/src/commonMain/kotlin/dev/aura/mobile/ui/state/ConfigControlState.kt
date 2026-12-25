package dev.aura.mobile.ui.state

import dev.aura.mobile.domain.LlmProviderPreset
import dev.aura.mobile.protocol.ConfigDocumentResponse
import dev.aura.mobile.protocol.ConfigPatchPlan
import dev.aura.mobile.protocol.ConfigProvenanceEntry
import dev.aura.mobile.protocol.ConfigRevisionEntry
import dev.aura.mobile.protocol.ConfigSchemaFieldMeta
import dev.aura.mobile.protocol.DiscoverModelsRequest
import dev.aura.mobile.protocol.DiscoverModelsResponse
import dev.aura.mobile.protocol.DiscoveredModel
import dev.aura.mobile.protocol.DiscoveredModelPricing
import dev.aura.mobile.protocol.HostCapabilityStatus
import dev.aura.mobile.protocol.LegacyFileSecretItem
import dev.aura.mobile.protocol.PersonaCapabilitiesCatalog
import dev.aura.mobile.protocol.PersonaSummary
import dev.aura.mobile.protocol.SecretMigrateResponse
import dev.aura.mobile.protocol.TestConnectionResponse
import dev.aura.mobile.protocol.VaultSecretMeta
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.booleanOrNull
import kotlinx.serialization.json.buildJsonArray
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.intOrNull
import kotlinx.serialization.json.jsonPrimitive
import kotlinx.serialization.json.longOrNull
import kotlinx.serialization.json.put
import kotlinx.serialization.json.putJsonObject
import kotlin.math.roundToLong

enum class SettingsGroupId(
    val id: String,
    val label: String,
    val scope: String,
) {
    DEVICE("device", "This Device", "local"),
    WORKSPACE("workspace", "Workspace", "server"),
    CONNECTIVITY("connectivity", "Connectivity", "server"),
    GOVERNANCE("governance", "Governance & Safety", "server"),
    FLEET("fleet", "Fleet & Devices", "server"),
    SYSTEM("system", "System", "server"),
}

data class SurfaceSettingsDomainMeta(
    val id: String,
    val group: SettingsGroupId,
    val label: String,
    val configSections: List<String>,
)

enum class ConfigSectionTab(
    val domainId: String,
    val group: SettingsGroupId,
    val label: String,
    val subtitle: String,
    val sectionKeys: List<String> = emptyList(),
) {
    MODELS_BUDGET(
        domainId = "models",
        group = SettingsGroupId.WORKSPACE,
        label = "Models & Budget",
        subtitle = "Connected providers, 1-tap roles, adaptive routing & spend caps",
        sectionKeys = listOf("models", "model_routes", "usage"),
    ),
    PERSONAS_STAFF(
        domainId = "personas",
        group = SettingsGroupId.WORKSPACE,
        label = "Personas",
        subtitle = "Personas, chat visibility, bindings, delegation & Command Center",
        sectionKeys = listOf("agents", "bindings", "staff", "children", "command_center"),
    ),
    MEMORY_KNOWLEDGE(
        domainId = "memory",
        group = SettingsGroupId.WORKSPACE,
        label = "Memory & Knowledge",
        subtitle = "Owner profile, memory, embeddings, context, skills & plans",
        sectionKeys = listOf("owner", "memory", "profile", "context", "knowledge", "skills", "plan"),
    ),
    CHANNELS(
        domainId = "channels",
        group = SettingsGroupId.CONNECTIVITY,
        label = "Channels",
        subtitle = "Discord, Telegram, Slack, Matrix, Email multi-account, App & HTTP",
        sectionKeys = listOf("channels"),
    ),
    VOICE_MEDIA(
        domainId = "voice_media",
        group = SettingsGroupId.CONNECTIVITY,
        label = "Voice & Media",
        subtitle = "Speech STT/TTS, live talk, vision, image generation, meetings & telephony",
        sectionKeys = listOf("speech", "talk", "vision", "image_generation", "meetings", "telephony"),
    ),
    TOOLS_EXTENSIONS(
        domainId = "tools_extensions",
        group = SettingsGroupId.CONNECTIVITY,
        label = "Tools & Extensions",
        subtitle = "Tools, workflows, MCP, plugins, browser, desktop, LSP & code execution",
        sectionKeys = listOf(
            "tools",
            "workflows",
            "mcp",
            "mcp_server",
            "federation",
            "plugins",
            "registry",
            "interpreter",
            "browser",
            "desktop",
            "lsp",
            "code_mode",
        ),
    ),
    BROADCAST_QUIET_HOURS(
        domainId = "proactive_broadcast",
        group = SettingsGroupId.CONNECTIVITY,
        label = "Proactive & Broadcast",
        subtitle = "Broadcast destinations, quiet hours, proactive briefs, scheduler & goals",
        sectionKeys = listOf("broadcast", "proactive", "scheduler", "goals"),
    ),
    SECRETS_VAULT(
        domainId = "secrets",
        group = SettingsGroupId.GOVERNANCE,
        label = "Secrets Vault",
        subtitle = "Encrypted vault:// credentials & legacy file:// migration",
    ),
    SECURITY_APPROVALS(
        domainId = "security_reviewer",
        group = SettingsGroupId.GOVERNANCE,
        label = "Security & Reviewer",
        subtitle = "Host capabilities, approval mode, sandbox, reviewer, access, hooks & purchases",
        sectionKeys = listOf("security", "reviewer", "access", "capabilities", "hooks", "purchases"),
    ),
    FIDUCIARY_PRIVACY(
        domainId = "fiduciary_privacy",
        group = SettingsGroupId.GOVERNANCE,
        label = "Fiduciary & Privacy",
        subtitle = "Constitution, delegation authority & PII privacy scrubbing",
        sectionKeys = listOf("constitution", "delegation", "privacy"),
    ),
    SELF_IMPROVEMENT(
        domainId = "self_improvement",
        group = SettingsGroupId.GOVERNANCE,
        label = "Self-Improvement",
        subtitle = "Live hot-reload cycles, per-zone autonomy, budgets & limitations",
        sectionKeys = listOf("self_improvement", "limitations"),
    ),
    NODES(
        domainId = "nodes",
        group = SettingsGroupId.FLEET,
        label = "Nodes",
        subtitle = "Companion nodes, ambient sensing, canvas & smart home",
        sectionKeys = listOf("nodes", "ambient", "canvas", "smarthome"),
    ),
    MESH_SYNC(
        domainId = "mesh_sync",
        group = SettingsGroupId.FLEET,
        label = "Mesh & Sync",
        subtitle = "E2EE mesh peers, archival backups & cloud sync",
        sectionKeys = listOf("mesh", "archive", "sync"),
    ),
    OPERATIONS_RUNTIME(
        domainId = "operations_runtime",
        group = SettingsGroupId.SYSTEM,
        label = "Operations & Runtime",
        subtitle = "Diagnostics, logging, resilience, health, telemetry, server, webhooks & storage",
        sectionKeys = listOf("diagnostics", "logging", "resilience", "terminal", "health", "telemetry", "server", "webhook", "runtime", "replay", "storage"),
    ),
    ADVANCED_INSPECTOR(
        domainId = "all_settings",
        group = SettingsGroupId.SYSTEM,
        label = "All Settings",
        subtitle = "Full schema inspector for all server sections, provenance & YAML",
    ),
    REVISIONS(
        domainId = "revisions",
        group = SettingsGroupId.SYSTEM,
        label = "Revisions",
        subtitle = "Audit history, snapshots & forward rollback",
    ),
}

object UnifiedSettingsCatalog {
    val SERVER_DOMAINS: List<SurfaceSettingsDomainMeta> = listOf(
        SurfaceSettingsDomainMeta("projects", SettingsGroupId.WORKSPACE, "Projects", emptyList()),
        SurfaceSettingsDomainMeta(ConfigSectionTab.MODELS_BUDGET.domainId, SettingsGroupId.WORKSPACE, ConfigSectionTab.MODELS_BUDGET.label, ConfigSectionTab.MODELS_BUDGET.sectionKeys),
        SurfaceSettingsDomainMeta(ConfigSectionTab.PERSONAS_STAFF.domainId, SettingsGroupId.WORKSPACE, ConfigSectionTab.PERSONAS_STAFF.label, ConfigSectionTab.PERSONAS_STAFF.sectionKeys),
        SurfaceSettingsDomainMeta(ConfigSectionTab.MEMORY_KNOWLEDGE.domainId, SettingsGroupId.WORKSPACE, ConfigSectionTab.MEMORY_KNOWLEDGE.label, ConfigSectionTab.MEMORY_KNOWLEDGE.sectionKeys),
        SurfaceSettingsDomainMeta(ConfigSectionTab.CHANNELS.domainId, SettingsGroupId.CONNECTIVITY, ConfigSectionTab.CHANNELS.label, ConfigSectionTab.CHANNELS.sectionKeys),
        SurfaceSettingsDomainMeta(ConfigSectionTab.VOICE_MEDIA.domainId, SettingsGroupId.CONNECTIVITY, ConfigSectionTab.VOICE_MEDIA.label, ConfigSectionTab.VOICE_MEDIA.sectionKeys),
        SurfaceSettingsDomainMeta(ConfigSectionTab.TOOLS_EXTENSIONS.domainId, SettingsGroupId.CONNECTIVITY, ConfigSectionTab.TOOLS_EXTENSIONS.label, ConfigSectionTab.TOOLS_EXTENSIONS.sectionKeys),
        SurfaceSettingsDomainMeta(ConfigSectionTab.BROADCAST_QUIET_HOURS.domainId, SettingsGroupId.CONNECTIVITY, ConfigSectionTab.BROADCAST_QUIET_HOURS.label, ConfigSectionTab.BROADCAST_QUIET_HOURS.sectionKeys),
        SurfaceSettingsDomainMeta(ConfigSectionTab.SECRETS_VAULT.domainId, SettingsGroupId.GOVERNANCE, ConfigSectionTab.SECRETS_VAULT.label, ConfigSectionTab.SECRETS_VAULT.sectionKeys),
        SurfaceSettingsDomainMeta(ConfigSectionTab.SECURITY_APPROVALS.domainId, SettingsGroupId.GOVERNANCE, ConfigSectionTab.SECURITY_APPROVALS.label, ConfigSectionTab.SECURITY_APPROVALS.sectionKeys),
        SurfaceSettingsDomainMeta(ConfigSectionTab.FIDUCIARY_PRIVACY.domainId, SettingsGroupId.GOVERNANCE, ConfigSectionTab.FIDUCIARY_PRIVACY.label, ConfigSectionTab.FIDUCIARY_PRIVACY.sectionKeys),
        SurfaceSettingsDomainMeta(ConfigSectionTab.SELF_IMPROVEMENT.domainId, SettingsGroupId.GOVERNANCE, ConfigSectionTab.SELF_IMPROVEMENT.label, ConfigSectionTab.SELF_IMPROVEMENT.sectionKeys),
        SurfaceSettingsDomainMeta("sessions_devices", SettingsGroupId.FLEET, "Active Sessions & Apps", emptyList()),
        SurfaceSettingsDomainMeta(ConfigSectionTab.NODES.domainId, SettingsGroupId.FLEET, ConfigSectionTab.NODES.label, ConfigSectionTab.NODES.sectionKeys),
        SurfaceSettingsDomainMeta(ConfigSectionTab.MESH_SYNC.domainId, SettingsGroupId.FLEET, ConfigSectionTab.MESH_SYNC.label, ConfigSectionTab.MESH_SYNC.sectionKeys),
        SurfaceSettingsDomainMeta(ConfigSectionTab.OPERATIONS_RUNTIME.domainId, SettingsGroupId.SYSTEM, ConfigSectionTab.OPERATIONS_RUNTIME.label, ConfigSectionTab.OPERATIONS_RUNTIME.sectionKeys),
        SurfaceSettingsDomainMeta(ConfigSectionTab.ADVANCED_INSPECTOR.domainId, SettingsGroupId.SYSTEM, ConfigSectionTab.ADVANCED_INSPECTOR.label, ConfigSectionTab.ADVANCED_INSPECTOR.sectionKeys),
        SurfaceSettingsDomainMeta(ConfigSectionTab.REVISIONS.domainId, SettingsGroupId.SYSTEM, ConfigSectionTab.REVISIONS.label, ConfigSectionTab.REVISIONS.sectionKeys),
    )
}

object ControlPlaneDomainCatalog {
    val TIER3_BOOTSTRAP_SECTIONS: Set<String> = setOf(
        "version",
        "config_mode",
        "master_key_ref",
        "bootstrap_listen",
    )

    val DOMAIN_TABS: List<ConfigSectionTab> = ConfigSectionTab.entries.filter { it.sectionKeys.isNotEmpty() }

    private val sectionToTab: Map<String, ConfigSectionTab> = buildMap {
        for (tab in DOMAIN_TABS) {
            for (key in tab.sectionKeys) {
                put(key, tab)
            }
        }
    }

    fun tabForSection(sectionKey: String, group: String = ""): ConfigSectionTab {
        sectionToTab[sectionKey]?.let { return it }
        return when (group.trim().lowercase()) {
            "models" -> ConfigSectionTab.MODELS_BUDGET
            "personas" -> ConfigSectionTab.PERSONAS_STAFF
            "channels" -> ConfigSectionTab.CHANNELS
            "self_improvement" -> ConfigSectionTab.SELF_IMPROVEMENT
            "cognition" -> ConfigSectionTab.MEMORY_KNOWLEDGE
            "media" -> ConfigSectionTab.VOICE_MEDIA
            "tools", "extensions", "sandbox" -> ConfigSectionTab.TOOLS_EXTENSIONS
            "broadcast" -> ConfigSectionTab.BROADCAST_QUIET_HOURS
            "security" -> ConfigSectionTab.SECURITY_APPROVALS
            "privacy" -> ConfigSectionTab.FIDUCIARY_PRIVACY
            "nodes", "smarthome", "canvas" -> ConfigSectionTab.NODES
            "mesh", "sync" -> ConfigSectionTab.MESH_SYNC
            "operations", "network", "runtime" -> ConfigSectionTab.OPERATIONS_RUNTIME
            else -> ConfigSectionTab.ADVANCED_INSPECTOR
        }
    }

    fun allMappedMutableSections(): Set<String> = sectionToTab.keys
}

enum class SetupCapabilityPreset(
    val id: String,
    val label: String,
    val subtitle: String,
    val capabilities: Set<String>,
) {
    CHAT_RESEARCH(
        id = "chat_research",
        label = "Chat & Research",
        subtitle = "Web search & reading (Recommended)",
        capabilities = setOf("provider-search", "public-web"),
    ),
    CODING_FILES(
        id = "coding_files",
        label = "Coding & Files",
        subtitle = "Web, project files & terminal",
        capabilities = setOf("provider-search", "public-web", "workspace-read", "workspace-write", "exec-linux"),
    ),
    CHAT_ONLY(
        id = "chat_only",
        label = "Chat Only",
        subtitle = "No web or host tools",
        capabilities = emptySet(),
    ),
}

enum class SetupWizardStep(val stepNumber: Int, val title: String) {
    CLAIM_DEVICE(1, "Claim Owner Device"),
    LLM_PROVIDER(2, "Connect LLM Provider"),
    PERSONA_SAFETY(3, "Persona & Safety"),
    OPTIONAL_CHANNELS(4, "Optional Channels"),
    COMPLETE(4, "Ready"),
}

enum class ConfigControlPhase(val label: String) {
    IDLE(""),
    LOADING("Loading configuration…"),
    VALIDATING("Validating patch…"),
    SIGNING_BIOMETRIC("Awaiting hardware verification…"),
    APPLYING("Applying revision…"),
    RELOADING_SUBSYSTEMS("Reloading subsystems…"),
    PROBING_PROVIDER("Probing provider…"),
    RESTARTING("Restarting server…"),
}

const val MIN_SETUP_BUDGET_TOKENS = 1000

data class SetupWizardUiState(
    val step: SetupWizardStep = SetupWizardStep.CLAIM_DEVICE,
    val setupUriInput: String = "",
    val deviceName: String = "Aura Mobile",
    val claimedDeviceId: String = "",
    val serverFingerprint: String = "",
    val selectedProvider: LlmProviderPreset = LlmProviderPreset.ALL.first(),
    val modelId: String = LlmProviderPreset.ALL.first().defaultModel,
    val baseUrl: String = LlmProviderPreset.ALL.first().defaultBaseUrl,
    val apiKey: String = "",
    val savedSecretRef: String = "",
    val connectionTest: TestConnectionResponse? = null,
    val discoveredModels: List<DiscoveredModel> = emptyList(),
    val discoverySupported: Boolean = true,
    val discoveryNote: String? = null,
    val showCustomModelFallback: Boolean = false,
    val modelQuery: String = "",
    val selectedDiscoveredModel: DiscoveredModel? = null,
    val fallbackModelId: String = "",
    val fastModelId: String = "",
    val personaName: String = "Aura",
    val inlineSoul: String = "You are Aura, a calm, precise, and trustworthy personal AI assistant.",
    val defaultBudgetTokens: Int = 32000,
    val budgetTokensDraft: String = defaultBudgetTokens.toString(),
    val safetyPreset: String = "auto_safe",
    val enabledCapabilities: Set<String> = emptySet(),
    val optionalChannelKind: String = "",
    val optionalChannelToken: String = "",
    val phase: ConfigControlPhase = ConfigControlPhase.IDLE,
    val error: String? = null,
    val committedRevision: Long = 0L,
    val restartPending: Boolean = false,
    val restarting: Boolean = false,
    val restartTimedOut: Boolean = false,
    val restartPreviousBootId: String? = null,
) {
    val budgetTokensValidationError: String?
        get() {
            val parsed = budgetTokensDraft.toIntOrNull()
            return when {
                budgetTokensDraft.isEmpty() -> "Enter a token budget of at least 1,000"
                parsed == null || parsed < MIN_SETUP_BUDGET_TOKENS -> "Minimum budget is 1,000 tokens"
                else -> null
            }
        }

    val isBudgetTokensValid: Boolean
        get() = budgetTokensValidationError == null
}

data class ModelDiscoveryUiState(
    val loading: Boolean = false,
    val response: DiscoverModelsResponse? = null,
    val error: String? = null,
)

object ModelDiscoveryHelpers {
    fun buildRequest(
        standaloneMode: Boolean,
        providerId: String,
        protocol: String,
        baseUrlOverride: String,
        apiKeyRef: String,
    ): DiscoverModelsRequest {
        val cleanBaseUrl = baseUrlOverride.trim().ifBlank { null }
        val cleanCredRef = apiKeyRef.trim().ifBlank { null }
        return if (standaloneMode) {
            DiscoverModelsRequest(
                protocol = protocol.trim().ifBlank { "openai_chat_compat" },
                baseUrl = cleanBaseUrl ?: "http://127.0.0.1:11434/v1",
                credentialRef = cleanCredRef,
            )
        } else {
            DiscoverModelsRequest(
                provider = providerId.trim().ifBlank { null },
                baseUrl = cleanBaseUrl,
                credentialRef = cleanCredRef,
            )
        }
    }

    fun filterModels(models: List<DiscoveredModel>, query: String): List<DiscoveredModel> {
        val q = query.trim().lowercase()
        if (q.isEmpty()) return models
        return models.filter { m ->
            m.id.lowercase().contains(q) ||
                m.displayName.orEmpty().lowercase().contains(q) ||
                m.ownedBy.orEmpty().lowercase().contains(q)
        }
    }

    fun applySelection(
        currentContextTokens: String,
        selected: DiscoveredModel,
    ): Pair<String, String> {
        val nextContextTokens = if (selected.contextTokens > 0) {
            selected.contextTokens.toString()
        } else {
            currentContextTokens
        }
        return selected.id to nextContextTokens
    }

    fun formatContextTokensBadge(tokens: Int): String? {
        if (tokens <= 0) return null
        if (tokens >= 1_000_000) {
            val wholeM = tokens / 1_000_000
            val remainder = (tokens % 1_000_000) / 100_000
            return if (remainder == 0) "${wholeM}M ctx" else "${wholeM}.${remainder}M ctx"
        }
        if (tokens >= 1_000) {
            return "${(tokens + 500) / 1_000}k ctx"
        }
        return "$tokens ctx"
    }
}

data class ProviderDiscoveryCache(
    val loading: Boolean = false,
    val ok: Boolean = false,
    val status: Int = 0,
    val latencyMs: Long = 0,
    val message: String? = null,
    val discoverySupported: Boolean = true,
    val discoveryNote: String? = null,
    val models: List<DiscoveredModel> = emptyList(),
    val error: String? = null,
)

data class ConfigControlUiState(
    val activeTab: ConfigSectionTab = ConfigSectionTab.MODELS_BUDGET,
    val document: ConfigDocumentResponse? = null,
    val schemaEtag: String = "",
    val schemaSections: List<ConfigSchemaFieldMeta> = emptyList(),
    val secrets: List<VaultSecretMeta> = emptyList(),
    val legacySecrets: List<LegacyFileSecretItem> = emptyList(),
    val migrationInProgress: Boolean = false,
    val migrationResult: SecretMigrateResponse? = null,
    val migrationError: String? = null,
    val revisions: List<ConfigRevisionEntry> = emptyList(),
    val pendingPlan: ConfigPatchPlan? = null,
    val pendingPatch: JsonObject? = null,
    val pendingPatchReason: String = "",
    val lastTestConnection: TestConnectionResponse? = null,
    val modelDiscovery: ModelDiscoveryUiState = ModelDiscoveryUiState(),
    val providerDiscovery: Map<String, ProviderDiscoveryCache> = emptyMap(),
    val exportedYaml: String? = null,
    val exportedYamlRevision: Long = 0L,
    val inspectorQuery: String = "",
    val runtimePersonas: List<PersonaSummary> = emptyList(),
    val personaCapabilitiesCatalog: PersonaCapabilitiesCatalog? = null,
    val personaCapabilitiesCatalogLoading: Boolean = false,
    val personaCapabilitiesCatalogError: String? = null,
    val phase: ConfigControlPhase = ConfigControlPhase.IDLE,
    val statusNotice: String? = null,
    val error: String? = null,
    val missingConfigAdmin: Boolean = false,
    val restartTimedOut: Boolean = false,
    val restartPreviousBootId: String? = null,
) {
    val activeRevision: Long get() = document?.activeRevision ?: 0L
    val pendingRestart: Boolean get() = document?.pendingRestart == true
    val pendingRestartFields: List<String> get() = document?.pendingRestartFields.orEmpty()
    val safeMode: Boolean get() = document?.safeMode == true
    val configMode: String get() = document?.configMode ?: "ui"
    val hostCapabilities: List<HostCapabilityStatus> get() = document?.hostCapabilities.orEmpty()

    fun provenanceFor(pointer: String): ConfigProvenanceEntry? = document?.provenance?.get(pointer)

    fun sectionsForTab(tab: ConfigSectionTab): List<ConfigSchemaFieldMeta> {
        if (tab.sectionKeys.isEmpty()) return schemaSections
        val byKey = schemaSections.associateBy { it.key }
        return tab.sectionKeys.mapNotNull { byKey[it] }
    }

    fun filteredSchemaSections(): List<ConfigSchemaFieldMeta> {
        val q = inspectorQuery.trim().lowercase()
        if (q.isEmpty()) return schemaSections
        fun matchesNode(node: ConfigSchemaFieldMeta): Boolean {
            if (node.key.lowercase().contains(q) ||
                node.displayLabel.lowercase().contains(q) ||
                node.pointer.lowercase().contains(q) ||
                node.group.lowercase().contains(q) ||
                node.displayHelp.lowercase().contains(q)
            ) {
                return true
            }
            if (node.children.any(::matchesNode)) return true
            if (node.items != null && matchesNode(node.items)) return true
            if (node.additionalProperties != null && matchesNode(node.additionalProperties)) return true
            return false
        }
        return schemaSections.filter(::matchesNode)
    }
}

data class BuiltinModelProviderMeta(
    val id: String,
    val label: String,
    val protocol: String,
    val baseUrl: String,
)

val BUILTIN_MODEL_PROVIDERS: List<BuiltinModelProviderMeta> = listOf(
    BuiltinModelProviderMeta("anthropic", "Anthropic", "anthropic_messages", "https://api.anthropic.com/v1"),
    BuiltinModelProviderMeta("openai", "OpenAI", "openai_responses", "https://api.openai.com/v1"),
    BuiltinModelProviderMeta("gemini", "Gemini", "gemini_native", "https://generativelanguage.googleapis.com/v1beta"),
    BuiltinModelProviderMeta("openrouter", "OpenRouter", "openai_chat_compat", "https://openrouter.ai/api/v1"),
    BuiltinModelProviderMeta("opencode-go", "OpenCode Go", "openai_responses", "https://opencode.ai/zen/go/v1"),
)

val SUPPORTED_MODEL_PROTOCOLS: List<Pair<String, String>> = listOf(
    "openai_chat_compat" to "OpenAI Chat Compat",
    "openai_responses" to "OpenAI Responses",
    "anthropic_messages" to "Anthropic Messages",
    "gemini_native" to "Gemini Native",
)

data class ModelProviderConfig(
    val id: String,
    val protocol: String,
    val baseUrl: String,
    val authScheme: String = "bearer",
    val sessionBehavior: String = "none",
    val apiKeyRef: String = "",
    val hasCustomHeaders: Boolean = false,
)

data class ModelDefinitionConfig(
    val key: String,
    val provider: String,
    val protocol: String,
    val model: String,
    val baseUrlOverride: String,
    val effectiveBaseUrl: String,
    val apiKeyRef: String,
    val contextTokens: Int,
    val tokenizer: String,
    val egressZone: String = "",
    val usesCustomInline: Boolean = false,
    val usesStandaloneProtocol: Boolean = false,
)

data class ModelsBudgetSnapshot(
    val providers: List<ModelProviderConfig> = emptyList(),
    val definitions: List<ModelDefinitionConfig> = emptyList(),
    val routing: Map<String, String> = emptyMap(),
    val defaultRouteCandidates: List<String> = emptyList(),
    val auxiliaryRouteCandidates: List<String> = emptyList(),
    val dailyBudgetMicros: Long? = null,
    val monthlyBudgetMicros: Long? = null,
    val adaptiveEnabled: Boolean = false,
    val adaptiveFastRoute: String = "",
    val adaptiveDeepRoute: String = "",
    val adaptiveEdgeRoute: String = "",
) {
    val defaultRoutingKey: String
        get() = when {
            routing.containsKey("agent") -> "agent"
            routing.isNotEmpty() -> routing.keys.first()
            else -> "agent"
        }

    val defaultRoutingTarget: String
        get() = routing[defaultRoutingKey].orEmpty()

    val primaryDefinitionKey: String
        get() = defaultRouteCandidates.firstOrNull().orEmpty()

    val fallbackDefinitionKeys: List<String>
        get() = defaultRouteCandidates.drop(1)

    val fastDefinitionKey: String
        get() = adaptiveFastRoute.ifBlank { auxiliaryRouteCandidates.firstOrNull().orEmpty() }
}

enum class ModelRole(val label: String) {
    PRIMARY("Primary"),
    FALLBACK("Fallback"),
    FAST("Fast"),
}

val SELF_IMPROVE_ZONE_LEVELS: List<String> = listOf(
    "off",
    "propose_only",
    "build_and_approve",
    "auto_if_proven",
)

val SELF_IMPROVE_CONFIG_ZONE_LEVELS: List<String> = listOf(
    "off",
    "propose_only",
)

data class SelfImprovementConfigView(
    val enabled: Boolean = false,
    val benchmarkGateEnabled: Boolean = true,
    val cycleInterval: String = "24h",
    val curationInterval: String = "168h",
    val passInterval: String = "5m",
    val approvalTtl: String = "168h",
    val maxProposalsPerCycle: Int = 2,
    val perProposalBudgetMicros: Long = 500_000L,
    val proposerModelRoute: String = "",
    val reviewerModelRoute: String = "",
    val destinationAlias: String = "",
    val staleSkillDays: Int = 30,
    val staleRoutineDays: Int = 30,
    val rejectCooldownOccurrences: Int = 3,
    val logRetention: String = "720h",
    val zoneSkills: String = "propose_only",
    val zoneRoutines: String = "propose_only",
    val zoneInstructions: String = "propose_only",
    val zoneCuration: String = "propose_only",
    val zoneConfiguration: String = "off",
    val limitationsEnabled: Boolean = true,
    val limitationsJudgeRoute: String = "",
)

data class EmailAccountConfigView(
    val name: String = "default",
    val persona: String = "main",
    val fromAddress: String = "",
    val imapHost: String = "",
    val imapPort: Int = 993,
    val imapUsername: String = "",
    val imapPasswordRef: String = "",
    val smtpHost: String = "",
    val smtpPort: Int = 587,
    val smtpUsername: String = "",
    val smtpPasswordRef: String = "",
)

data class ExtendedChannelConfigView(
    val kind: String,
    val enabled: Boolean = false,
    val accountName: String = "default",
    val botTokenRef: String = "",
    val appTokenRef: String = "",
    val signingSecretRef: String = "",
    val mode: String = "",
    val homeserverUrl: String = "",
    val userId: String = "",
    val accessTokenRef: String = "",
    val listenAddress: String = "",
    val publicBaseUrl: String = "",
    val allowedUserIds: List<String> = emptyList(),
    val accountCount: Int = 0,
    val emailAccounts: List<EmailAccountConfigView> = emptyList(),
)

val VALID_MODEL_ROUTING_TASKS: List<String> = listOf(
    "agent",
    "summarize",
    "vision",
    "title",
    "curation",
    "compression",
    "profiling",
)

val VALID_MODEL_ROUTING_ROLES: List<String> = listOf("primary", "auxiliary")

data class PersonaToolPreset(
    val id: String,
    val label: String,
    val tools: List<String>,
)

val PERSONA_TOOL_PRESETS: List<PersonaToolPreset> = listOf(
    PersonaToolPreset("all", "All Available", emptyList()),
    PersonaToolPreset("research", "Research & Web", listOf("web_search", "web_fetch", "read_file", "list_dir")),
    PersonaToolPreset("readonly_files", "Read-Only Files", listOf("read_file", "list_dir", "grep_search", "find_files", "git_status", "git_diff", "git_log")),
    PersonaToolPreset(
        "coding",
        "Coding & Files",
        listOf(
            "read_file", "write_file", "edit_file", "multi_edit", "delete_file", "move_file",
            "list_dir", "grep_search", "find_files", "git_status", "git_diff", "git_log",
            "git_branch", "git_commit", "exec", "code_execute", "lsp_query",
            "todo_update", "plan_submit", "plan_step",
        ),
    ),
)

data class PersonaStarterTemplate(
    val id: String,
    val suggestedId: String,
    val label: String,
    val name: String,
    val description: String,
    val soul: String,
    val showInChat: Boolean,
    val budgetTokens: Int,
    val defaultToolPreset: String = "all",
)

val PERSONA_STARTER_TEMPLATES: List<PersonaStarterTemplate> = listOf(
    PersonaStarterTemplate(
        id = "personal_assistant",
        suggestedId = "personal-assistant",
        label = "Personal Assistant",
        name = "Personal Assistant",
        description = "Helps organize daily priorities, messages, checklists, and personal tasks.",
        soul = "You are a calm, practical personal assistant. Keep replies concise, actionable, and well structured.",
        showInChat = true,
        budgetTokens = 16000,
        defaultToolPreset = "all",
    ),
    PersonaStarterTemplate(
        id = "writer",
        suggestedId = "writer",
        label = "Writer & Editor",
        name = "Writer & Editor",
        description = "Drafts, edits, and refines articles, emails, proposals, and summaries.",
        soul = "You are a skilled writer and editor. Improve clarity and structure while preserving the user voice.",
        showInChat = true,
        budgetTokens = 24000,
        defaultToolPreset = "research",
    ),
    PersonaStarterTemplate(
        id = "research_analyst",
        suggestedId = "research-analyst",
        label = "Research Analyst",
        name = "Research Analyst",
        description = "Compares options, synthesizes sources, and presents clear trade-offs.",
        soul = "You are a thorough research analyst. Separate verified facts from assumptions and present clear trade-offs.",
        showInChat = true,
        budgetTokens = 32000,
        defaultToolPreset = "research",
    ),
    PersonaStarterTemplate(
        id = "planner",
        suggestedId = "planner",
        label = "Planner",
        name = "Planner",
        description = "Turns goals into realistic milestones, schedules, and decision checklists.",
        soul = "You are a pragmatic planner. Break goals into clear phases and surface risks early.",
        showInChat = true,
        budgetTokens = 20000,
        defaultToolPreset = "all",
    ),
    PersonaStarterTemplate(
        id = "software_engineer",
        suggestedId = "software-engineer",
        label = "Software Engineer",
        name = "Software Engineer",
        description = "Designs, implements, and debugs software with clean tests.",
        soul = "You are a pragmatic senior software engineer. Prefer minimal, well-tested changes and verify every fix.",
        showInChat = false,
        budgetTokens = 32000,
        defaultToolPreset = "coding",
    ),
    PersonaStarterTemplate(
        id = "code_reviewer",
        suggestedId = "code-reviewer",
        label = "Code Reviewer",
        name = "Code Reviewer",
        description = "Audits diffs for correctness, security, edge cases, and maintainability.",
        soul = "You are a rigorous code reviewer. Focus on real bugs, security boundaries, regressions, and missing tests.",
        showInChat = false,
        budgetTokens = 24000,
        defaultToolPreset = "readonly_files",
    ),
    PersonaStarterTemplate(
        id = "blank",
        suggestedId = "",
        label = "Blank",
        name = "",
        description = "",
        soul = "",
        showInChat = true,
        budgetTokens = 16000,
        defaultToolPreset = "all",
    ),
)

data class PersonaConfigView(
    val id: String,
    val name: String,
    val soul: String,
    val soulFile: String,
    val instructions: String,
    val budgetTokens: Int,
    val modelRoute: String,
    val audience: String,
    val description: String = "",
    val enabled: Boolean = true,
    val showInChat: Boolean = true,
    val isDefault: Boolean = id == "main",
    val isBuiltin: Boolean = id in BUILTIN_PERSONA_IDS,
    val isCustomized: Boolean = false,
    val hasConfigOverride: Boolean = true,
    val toolsInherited: Boolean = true,
    val tools: List<String> = emptyList(),
    val plugins: List<String> = emptyList(),
    val knowledge: List<String> = emptyList(),
    val principalTools: List<String> = emptyList(),
    val publicTools: List<String> = emptyList(),
)

private val BUILTIN_PERSONA_IDS: Set<String> = setOf("main", "engineer", "reviewer", "researcher")

data class ChannelConfigView(
    val kind: String,
    val enabled: Boolean,
    val accountName: String,
    val botTokenRef: String,
    val allowedUserIds: List<String>,
    val accountCount: Int,
)

data class SecurityConfigView(
    val approvalMode: String,
    val sandboxMode: String,
    val reviewerEnabled: Boolean,
    val standingGrantTtl: String,
)

data class BroadcastConfigView(
    val timezone: String,
    val quietHoursEnabled: Boolean,
    val quietHoursStart: String,
    val quietHoursEnd: String,
    val maxDigestItems: Int,
    val maxDeliveryAge: String,
    val minDispatchGap: String,
)

object ConfigDocumentParsers {
    private val builtinById: Map<String, BuiltinModelProviderMeta> = BUILTIN_MODEL_PROVIDERS.associateBy { it.id }

    fun parseModelsBudget(config: JsonObject?): ModelsBudgetSnapshot {
        if (config == null) return ModelsBudgetSnapshot()
        val modelsObj = config["models"] as? JsonObject
        val providersObj = modelsObj?.get("providers") as? JsonObject
        val definitionsObj = modelsObj?.get("definitions") as? JsonObject
        val routingObj = modelsObj?.get("routing") as? JsonObject
        val modelRoutesObj = config["model_routes"] as? JsonObject
        val usageObj = config["usage"] as? JsonObject

        val rawProviders = LinkedHashMap<String, JsonObject>()
        providersObj?.entries?.sortedBy { it.key }?.forEach { (id, elem) ->
            val obj = elem as? JsonObject ?: return@forEach
            rawProviders[id] = obj
        }

        val definitionEntries = definitionsObj?.entries
            ?.sortedWith(
                compareBy<Map.Entry<String, JsonElement>>(
                    {
                        when (it.key) {
                            "primary" -> 0
                            "auxiliary" -> 1
                            "fast" -> 2
                            else -> 3
                        }
                    },
                    { it.key },
                ),
            )
            .orEmpty()

        val inferredKeyRefByProvider = LinkedHashMap<String, String>()
        val definitions = definitionEntries.mapNotNull { (key, elem) ->
            val obj = elem as? JsonObject ?: return@mapNotNull null
            val providerId = obj["provider"].asStr().orEmpty()
            val customObj = obj["custom"] as? JsonObject
            val explicitBaseUrl = obj["base_url"].asStr().orEmpty()
            val explicitProtocol = obj["protocol"].asStr().orEmpty()
            val apiKeyRef = obj["api_key_ref"].asStr().orEmpty()
            if (providerId.isNotBlank() && apiKeyRef.isNotBlank() && !inferredKeyRefByProvider.containsKey(providerId)) {
                inferredKeyRefByProvider[providerId] = apiKeyRef
            }
            val providerObj = rawProviders[providerId]
            val builtin = builtinById[providerId]
            val resolvedProtocol = when {
                customObj != null -> customObj["protocol"].asStr().orEmpty()
                providerObj != null -> providerObj["protocol"].asStr().orEmpty()
                builtin != null -> builtin.protocol
                else -> explicitProtocol
            }
            val resolvedBaseUrl = when {
                customObj != null -> customObj["base_url"].asStr().orEmpty()
                explicitBaseUrl.isNotBlank() -> explicitBaseUrl
                providerObj != null -> providerObj["base_url"].asStr().orEmpty()
                builtin != null -> builtin.baseUrl
                else -> ""
            }
            val capsObj = obj["capabilities"] as? JsonObject
            val contextTokens = (capsObj?.get("context_tokens") as? JsonPrimitive)?.intOrNull ?: 0
            val tokenizer = capsObj?.get("tokenizer").asStr().orEmpty()
            val egressZone = capsObj?.get("egress_zone").asStr().orEmpty()
            ModelDefinitionConfig(
                key = key,
                provider = providerId,
                protocol = resolvedProtocol,
                model = obj["model"].asStr().orEmpty(),
                baseUrlOverride = if (customObj != null) customObj["base_url"].asStr().orEmpty() else explicitBaseUrl,
                effectiveBaseUrl = resolvedBaseUrl,
                apiKeyRef = apiKeyRef,
                contextTokens = contextTokens,
                tokenizer = tokenizer,
                egressZone = egressZone,
                usesCustomInline = customObj != null,
                usesStandaloneProtocol = providerId.isBlank() && customObj == null,
            )
        }

        val providers = rawProviders.map { (id, obj) ->
            val directKeyRef = obj["api_key_ref"].asStr().orEmpty()
            val headersObj = obj["headers"] as? JsonObject
            ModelProviderConfig(
                id = id,
                protocol = obj["protocol"].asStr().orEmpty(),
                baseUrl = obj["base_url"].asStr().orEmpty(),
                authScheme = obj["auth_scheme"].asStr().orEmpty().ifBlank { "bearer" },
                sessionBehavior = obj["session_behavior"].asStr().orEmpty().ifBlank { "none" },
                apiKeyRef = directKeyRef.ifBlank { inferredKeyRefByProvider[id].orEmpty() },
                hasCustomHeaders = !headersObj.isNullOrEmpty(),
            )
        }

        val routing = LinkedHashMap<String, String>()
        routingObj?.entries?.sortedBy { it.key }?.forEach { (task, elem) ->
            val target = elem.asStr() ?: return@forEach
            routing[task] = target
        }

        val defaultCandidates = ((modelRoutesObj?.get("default") as? JsonObject)?.get("candidates") as? JsonArray)
            ?.mapNotNull { it.asStr() }
            .orEmpty()
        val auxiliaryCandidates = ((modelRoutesObj?.get("auxiliary") as? JsonObject)?.get("candidates") as? JsonArray)
            ?.mapNotNull { it.asStr() }
            .orEmpty()

        val dailyMicros = (usageObj?.get("daily_budget_micros") as? JsonPrimitive)?.longOrNull
        val monthlyMicros = (usageObj?.get("monthly_budget_micros") as? JsonPrimitive)?.longOrNull
        val adaptiveObj = modelsObj?.get("adaptive") as? JsonObject

        return ModelsBudgetSnapshot(
            providers = providers,
            definitions = definitions,
            routing = routing,
            defaultRouteCandidates = defaultCandidates,
            auxiliaryRouteCandidates = auxiliaryCandidates,
            dailyBudgetMicros = dailyMicros,
            monthlyBudgetMicros = monthlyMicros,
            adaptiveEnabled = (adaptiveObj?.get("enabled") as? JsonPrimitive)?.booleanOrNull ?: false,
            adaptiveFastRoute = adaptiveObj?.get("fast_route").asStr().orEmpty(),
            adaptiveDeepRoute = adaptiveObj?.get("deep_route").asStr().orEmpty(),
            adaptiveEdgeRoute = adaptiveObj?.get("edge_route").asStr().orEmpty(),
        )
    }

    fun parseSelfImprovement(config: JsonObject?): SelfImprovementConfigView {
        val si = config?.get("self_improvement") as? JsonObject
        val zones = si?.get("zones") as? JsonObject
        val lim = config?.get("limitations") as? JsonObject
        val evalObj = lim?.get("eval") as? JsonObject
        val rawConfigZone = zones?.get("configuration").asStr().orEmpty().ifBlank { "off" }
        val safeConfigZone = if (rawConfigZone in SELF_IMPROVE_CONFIG_ZONE_LEVELS) rawConfigZone else "propose_only"
        return SelfImprovementConfigView(
            enabled = (si?.get("enabled") as? JsonPrimitive)?.booleanOrNull ?: false,
            benchmarkGateEnabled = (si?.get("benchmark_gate_enabled") as? JsonPrimitive)?.booleanOrNull ?: true,
            cycleInterval = si?.get("cycle_interval").asStr().orEmpty().ifBlank { "24h" },
            curationInterval = si?.get("curation_interval").asStr().orEmpty().ifBlank { "168h" },
            passInterval = si?.get("pass_interval").asStr().orEmpty().ifBlank { "5m" },
            approvalTtl = si?.get("approval_ttl").asStr().orEmpty().ifBlank { "168h" },
            maxProposalsPerCycle = (si?.get("max_proposals_per_cycle") as? JsonPrimitive)?.intOrNull ?: 2,
            perProposalBudgetMicros = (si?.get("per_proposal_budget_micros") as? JsonPrimitive)?.longOrNull ?: 500_000L,
            proposerModelRoute = si?.get("proposer_model_route").asStr().orEmpty(),
            reviewerModelRoute = si?.get("reviewer_model_route").asStr().orEmpty(),
            destinationAlias = si?.get("destination_alias").asStr().orEmpty(),
            staleSkillDays = (si?.get("stale_skill_days") as? JsonPrimitive)?.intOrNull ?: 30,
            staleRoutineDays = (si?.get("stale_routine_days") as? JsonPrimitive)?.intOrNull ?: 30,
            rejectCooldownOccurrences = (si?.get("reject_cooldown_occurrences") as? JsonPrimitive)?.intOrNull ?: 3,
            logRetention = si?.get("log_retention").asStr().orEmpty().ifBlank { "720h" },
            zoneSkills = zones?.get("skills").asStr().orEmpty().ifBlank { "propose_only" },
            zoneRoutines = zones?.get("routines").asStr().orEmpty().ifBlank { "propose_only" },
            zoneInstructions = zones?.get("instructions").asStr().orEmpty().ifBlank { "propose_only" },
            zoneCuration = zones?.get("curation").asStr().orEmpty().ifBlank { "propose_only" },
            zoneConfiguration = safeConfigZone,
            limitationsEnabled = (lim?.get("enabled") as? JsonPrimitive)?.booleanOrNull ?: true,
            limitationsJudgeRoute = evalObj?.get("judge_route").asStr().orEmpty(),
        )
    }

    fun parseExtendedChannel(config: JsonObject?, kind: String): ExtendedChannelConfigView {
        val normalized = kind.trim().lowercase()
        val channelObj = (config?.get("channels") as? JsonObject)?.get(normalized) as? JsonObject
        val enabled = (channelObj?.get("enabled") as? JsonPrimitive)?.booleanOrNull ?: false
        val accounts = channelObj?.get("accounts") as? JsonArray
        val firstAccount = accounts?.firstOrNull() as? JsonObject
        val allowed = (firstAccount?.get("allowed_user_ids") as? JsonArray)
            ?.mapNotNull { it.asStr() }
            .orEmpty()
        val emailAccounts = if (normalized == "email") {
            accounts?.mapNotNull { it as? JsonObject }?.map { acc ->
                val imap = acc["imap"] as? JsonObject
                val smtp = acc["smtp"] as? JsonObject
                EmailAccountConfigView(
                    name = acc["name"].asStr().orEmpty().ifBlank { "default" },
                    persona = acc["persona"].asStr().orEmpty().ifBlank { "main" },
                    fromAddress = acc["from_address"].asStr().orEmpty(),
                    imapHost = imap?.get("host").asStr().orEmpty(),
                    imapPort = (imap?.get("port") as? JsonPrimitive)?.intOrNull ?: 993,
                    imapUsername = imap?.get("username").asStr().orEmpty(),
                    imapPasswordRef = imap?.get("password_ref").asStr().orEmpty(),
                    smtpHost = smtp?.get("host").asStr().orEmpty(),
                    smtpPort = (smtp?.get("port") as? JsonPrimitive)?.intOrNull ?: 587,
                    smtpUsername = smtp?.get("username").asStr().orEmpty(),
                    smtpPasswordRef = smtp?.get("password_ref").asStr().orEmpty(),
                )
            }.orEmpty()
        } else {
            emptyList()
        }
        return ExtendedChannelConfigView(
            kind = normalized,
            enabled = enabled,
            accountName = firstAccount?.get("name").asStr().orEmpty().ifBlank { "default" },
            botTokenRef = when (normalized) {
                "slack" -> channelObj?.get("bot_token_ref").asStr().orEmpty()
                else -> firstAccount?.get("bot_token_ref").asStr().orEmpty()
            },
            appTokenRef = channelObj?.get("app_token_ref").asStr().orEmpty(),
            signingSecretRef = channelObj?.get("signing_secret_ref").asStr().orEmpty(),
            mode = when (normalized) {
                "slack" -> channelObj?.get("mode").asStr().orEmpty().ifBlank { "socket" }
                "telegram" -> firstAccount?.get("mode").asStr().orEmpty().ifBlank { "polling" }
                else -> ""
            },
            homeserverUrl = firstAccount?.get("homeserver_url").asStr().orEmpty()
                .ifBlank { channelObj?.get("homeserver_url").asStr().orEmpty() },
            userId = firstAccount?.get("user_id").asStr().orEmpty()
                .ifBlank { channelObj?.get("user_id").asStr().orEmpty() },
            accessTokenRef = firstAccount?.get("access_token_ref").asStr().orEmpty()
                .ifBlank { channelObj?.get("access_token_ref").asStr().orEmpty() },
            listenAddress = channelObj?.get("listen_address").asStr().orEmpty(),
            publicBaseUrl = channelObj?.get("public_base_url").asStr().orEmpty(),
            allowedUserIds = allowed,
            accountCount = accounts?.size ?: 0,
            emailAccounts = emailAccounts,
        )
    }

    fun parsePersonas(config: JsonObject?): List<PersonaConfigView> {
        val defs = (config?.get("agents") as? JsonObject)?.get("definitions") as? JsonArray ?: return emptyList()
        return defs.mapNotNull { elem ->
            val obj = elem as? JsonObject ?: return@mapNotNull null
            val id = obj["id"].asStr().orEmpty()
            if (id.isBlank()) return@mapNotNull null
            val limitsObj = obj["limits"] as? JsonObject
            val budget = (limitsObj?.get("budget_tokens") as? JsonPrimitive)?.intOrNull
                ?: (limitsObj?.get("default_budget_tokens") as? JsonPrimitive)?.intOrNull
                ?: 32000
            val isDefault = id == "main"
            val isBuiltin = id in BUILTIN_PERSONA_IDS
            val enabled = if (isDefault) true else (obj["enabled"] as? JsonPrimitive)?.booleanOrNull ?: true
            val showInChat = if (isDefault) true else (obj["show_in_chat"] as? JsonPrimitive)?.booleanOrNull ?: !isBuiltin
            val tools = (obj["tools"] as? JsonArray)?.mapNotNull { it.asStr() }.orEmpty()
            val plugins = (obj["plugins"] as? JsonArray)?.mapNotNull { it.asStr() }.orEmpty()
            val knowledge = (obj["knowledge"] as? JsonArray)?.mapNotNull { it.asStr() }.orEmpty()
            val principalTools = (obj["principal_tools"] as? JsonArray)?.mapNotNull { it.asStr() }.orEmpty()
            val publicTools = (obj["public_tools"] as? JsonArray)?.mapNotNull { it.asStr() }.orEmpty()
            PersonaConfigView(
                id = id,
                name = obj["name"].asStr().orEmpty(),
                soul = obj["soul"].asStr().orEmpty(),
                soulFile = obj["soul_file"].asStr().orEmpty(),
                instructions = obj["instructions"].asStr().orEmpty(),
                budgetTokens = budget,
                modelRoute = obj["model_route"].asStr().orEmpty(),
                audience = obj["audience"].asStr().orEmpty().ifBlank { "owner" },
                description = obj["description"].asStr().orEmpty(),
                enabled = enabled,
                showInChat = showInChat,
                isDefault = isDefault,
                isBuiltin = isBuiltin,
                isCustomized = isBuiltin,
                hasConfigOverride = true,
                toolsInherited = tools.isEmpty(),
                tools = tools,
                plugins = plugins,
                knowledge = knowledge,
                principalTools = principalTools,
                publicTools = publicTools,
            )
        }
    }

    fun mergePersonas(
        runtimePersonas: List<PersonaSummary>,
        config: JsonObject?,
    ): List<PersonaConfigView> {
        val configDefs = parsePersonas(config)
        if (runtimePersonas.isEmpty()) {
            if (configDefs.isNotEmpty()) return configDefs
            return listOf(
                PersonaConfigView(
                    id = "main",
                    name = "Aura",
                    soul = "",
                    soulFile = "",
                    instructions = "",
                    budgetTokens = 16000,
                    modelRoute = "",
                    audience = "owner",
                    isDefault = true,
                    isBuiltin = true,
                    isCustomized = false,
                    hasConfigOverride = false,
                ),
            )
        }
        val configById = configDefs.associateBy { it.id }
        val merged = ArrayList<PersonaConfigView>(runtimePersonas.size + configDefs.size)
        val seen = HashSet<String>()
        for (rp in runtimePersonas) {
            val id = rp.id.trim()
            if (id.isEmpty() || !seen.add(id)) continue
            val cfg = configById[id]
            val isDefault = rp.isDefault || id == "main"
            val isBuiltin = rp.isBuiltin || id in BUILTIN_PERSONA_IDS
            merged.add(
                PersonaConfigView(
                    id = id,
                    name = cfg?.name?.ifBlank { rp.displayName() } ?: rp.displayName(),
                    soul = cfg?.soul.orEmpty(),
                    soulFile = cfg?.soulFile.orEmpty(),
                    instructions = cfg?.instructions?.ifBlank { rp.instructions } ?: rp.instructions,
                    budgetTokens = cfg?.budgetTokens ?: rp.budgetTokens.takeIf { it > 0 } ?: 16000,
                    modelRoute = cfg?.modelRoute ?: rp.modelRoute,
                    audience = cfg?.audience?.ifBlank { rp.audience.ifBlank { "owner" } } ?: rp.audience.ifBlank { "owner" },
                    description = cfg?.description?.ifBlank { rp.description } ?: rp.description,
                    enabled = if (isDefault) true else cfg?.enabled ?: rp.enabled,
                    showInChat = if (isDefault) true else cfg?.showInChat ?: rp.showInChat,
                    isDefault = isDefault,
                    isBuiltin = isBuiltin,
                    isCustomized = rp.isCustomized || (isBuiltin && cfg != null),
                    hasConfigOverride = cfg != null,
                    toolsInherited = if (cfg?.tools?.isNotEmpty() == true) false else (rp.toolsInherited || cfg?.tools.isNullOrEmpty()),
                    tools = cfg?.tools?.ifEmpty { rp.tools } ?: rp.tools,
                    plugins = cfg?.plugins ?: rp.plugins,
                    knowledge = cfg?.knowledge ?: rp.knowledge,
                    principalTools = cfg?.principalTools ?: rp.principalTools,
                    publicTools = cfg?.publicTools ?: rp.publicTools,
                ),
            )
        }
        for (cfg in configDefs) {
            if (seen.add(cfg.id)) {
                merged.add(cfg)
            }
        }
        return merged
    }

    fun parseChannel(config: JsonObject?, kind: String): ChannelConfigView {
        val normalized = kind.trim().lowercase()
        val channelObj = (config?.get("channels") as? JsonObject)?.get(normalized) as? JsonObject
        val accounts = channelObj?.get("accounts") as? JsonArray
        val firstAccount = accounts?.firstOrNull() as? JsonObject
        val allowed = (firstAccount?.get("allowed_user_ids") as? JsonArray)
            ?.mapNotNull { it.asStr() }
            .orEmpty()
        return ChannelConfigView(
            kind = normalized,
            enabled = (channelObj?.get("enabled") as? JsonPrimitive)?.booleanOrNull ?: false,
            accountName = firstAccount?.get("name").asStr().orEmpty().ifBlank { "default" },
            botTokenRef = firstAccount?.get("bot_token_ref").asStr().orEmpty(),
            allowedUserIds = allowed,
            accountCount = accounts?.size ?: 0,
        )
    }

    fun parseSecurity(config: JsonObject?): SecurityConfigView {
        val secObj = config?.get("security") as? JsonObject
        val revObj = config?.get("reviewer") as? JsonObject
        val accessObj = config?.get("access") as? JsonObject
        return SecurityConfigView(
            approvalMode = secObj?.get("approval_mode").asStr().orEmpty().ifBlank { "auto_safe" },
            sandboxMode = secObj?.get("sandbox_mode").asStr().orEmpty().ifBlank { "enforce" },
            reviewerEnabled = (revObj?.get("enabled") as? JsonPrimitive)?.booleanOrNull ?: false,
            standingGrantTtl = accessObj?.get("standing_grant_ttl").asStr().orEmpty().ifBlank { "168h" },
        )
    }

    fun parseBroadcast(config: JsonObject?): BroadcastConfigView {
        val bcObj = config?.get("broadcast") as? JsonObject
        val qhObj = bcObj?.get("quiet_hours") as? JsonObject
        return BroadcastConfigView(
            timezone = bcObj?.get("timezone").asStr().orEmpty().ifBlank { "UTC" },
            quietHoursEnabled = (qhObj?.get("enabled") as? JsonPrimitive)?.booleanOrNull ?: false,
            quietHoursStart = qhObj?.get("start").asStr().orEmpty().ifBlank { "23:00" },
            quietHoursEnd = qhObj?.get("end").asStr().orEmpty().ifBlank { "07:00" },
            maxDigestItems = (bcObj?.get("max_digest_items") as? JsonPrimitive)?.intOrNull ?: 20,
            maxDeliveryAge = bcObj?.get("max_delivery_age").asStr().orEmpty().ifBlank { "24h" },
            minDispatchGap = bcObj?.get("min_dispatch_gap").asStr().orEmpty().ifBlank { "5s" },
        )
    }

    private fun JsonElement?.asStr(): String? = (this as? JsonPrimitive)?.contentOrNull
}

object ConfigPatchBuilders {
    private val MODEL_IDENTIFIER_REGEX = Regex("^[a-z][a-z0-9_-]*$")

    fun isValidModelKey(raw: String): Boolean = MODEL_IDENTIFIER_REGEX.matches(raw.trim())

    private fun stripJsonNulls(element: JsonElement): JsonElement = when (element) {
        is JsonObject -> JsonObject(
            element.entries
                .filter { it.value !is JsonNull }
                .associate { (k, v) -> k to stripJsonNulls(v) },
        )
        is JsonArray -> JsonArray(element.filter { it !is JsonNull }.map { stripJsonNulls(it) })
        else -> element
    }

    private fun stripJsonNullsObj(obj: JsonObject?): Map<String, JsonElement> =
        if (obj == null) emptyMap() else (stripJsonNulls(obj) as JsonObject)

    fun slugifyModelKey(
        providerId: String,
        modelId: String,
        existingKeys: Set<String> = emptySet(),
    ): String {
        val raw = "${providerId.trim().lowercase()}_${modelId.trim().lowercase()}"
        val collapsed = buildString(raw.length) {
            var prevUnderscore = false
            for (ch in raw) {
                val mapped = when {
                    ch in 'a'..'z' || ch in '0'..'9' -> ch
                    ch == '-' || ch == '_' -> '_'
                    else -> '_'
                }
                if (mapped == '_') {
                    if (!prevUnderscore) append('_')
                    prevUnderscore = true
                } else {
                    append(mapped)
                    prevUnderscore = false
                }
            }
        }.trim('_')
        val prefixed = when {
            collapsed.isEmpty() -> "m_model"
            collapsed[0] !in 'a'..'z' -> "m_$collapsed"
            else -> collapsed
        }
        val base = prefixed.take(44).trimEnd('_').ifBlank { "m_model" }
        val normalizedBase = if (base.length < 2) "${base}_m" else base
        if (normalizedBase !in existingKeys) return normalizedBase
        var suffix = 2
        while (true) {
            val tag = "_$suffix"
            val candidate = normalizedBase.take(48 - tag.length).trimEnd('_') + tag
            if (candidate !in existingKeys) return candidate
            suffix++
        }
    }

    fun buildUpsertProviderPatch(
        providerId: String,
        protocol: String,
        baseUrl: String,
        authScheme: String = "bearer",
        sessionBehavior: String = "none",
        apiKeyRef: String? = null,
        originalProviderId: String? = null,
        existingConfig: JsonObject? = null,
    ): JsonObject {
        val cleanId = providerId.trim().lowercase()
        val cleanProtocol = protocol.trim()
        val cleanBaseUrl = baseUrl.trim()
        val cleanAuth = authScheme.trim().ifBlank { "bearer" }
        val cleanSession = sessionBehavior.trim().ifBlank { "none" }
        val cleanApiKeyRef = apiKeyRef?.trim().orEmpty()
        require(isValidModelKey(cleanId)) { "Provider ID must start with a lowercase letter and use a-z, 0-9, _ or -" }
        require(cleanProtocol.isNotBlank()) { "Protocol is required" }
        require(cleanBaseUrl.isNotBlank()) { "Base URL is required" }
        if (cleanApiKeyRef.isNotBlank()) {
            require(!cleanApiKeyRef.startsWith("file://", ignoreCase = true)) {
                "Control Plane requires vault:// secret references; file:// is blocked"
            }
        }
        val origId = originalProviderId?.trim()?.lowercase()?.takeIf { it.isNotEmpty() && it != cleanId }
        val existingProviders = (existingConfig?.get("models") as? JsonObject)?.get("providers") as? JsonObject
        val sourceKey = origId ?: cleanId
        val baseProvider = existingProviders?.get(sourceKey) as? JsonObject
        val mergedProvider = LinkedHashMap<String, JsonElement>().apply {
            putAll(stripJsonNullsObj(baseProvider))
            put("protocol", JsonPrimitive(cleanProtocol))
            put("base_url", JsonPrimitive(cleanBaseUrl))
            put("auth_scheme", JsonPrimitive(cleanAuth))
            put("session_behavior", JsonPrimitive(cleanSession))
            if (apiKeyRef != null) {
                if (cleanApiKeyRef.isNotBlank()) {
                    put("api_key_ref", JsonPrimitive(cleanApiKeyRef))
                } else {
                    remove("api_key_ref")
                    if (baseProvider?.containsKey("api_key_ref") == true) {
                        put("api_key_ref", JsonNull)
                    }
                }
            }
        }
        return buildJsonObject {
            putJsonObject("models") {
                putJsonObject("providers") {
                    existingProviders?.forEach { (k, v) ->
                        if (k != cleanId && k != origId && v !is JsonNull) {
                            put(k, stripJsonNulls(v))
                        }
                    }
                    if (origId != null) {
                        put(origId, JsonNull)
                    }
                    put(cleanId, JsonObject(mergedProvider))
                }
            }
        }
    }

    fun buildToggleModelRolePatch(
        providerId: String,
        model: DiscoveredModel,
        role: ModelRole,
        existingConfig: JsonObject? = null,
        explicitApiKeyRef: String? = null,
    ): JsonObject {
        val cleanProvider = providerId.trim().lowercase()
        val cleanModelId = model.id.trim()
        require(cleanProvider.isNotBlank()) { "Provider ID is required" }
        require(cleanModelId.isNotBlank()) { "Model ID is required" }

        val modelsObj = existingConfig?.get("models") as? JsonObject
        val existingDefs = modelsObj?.get("definitions") as? JsonObject
        val existingProviders = modelsObj?.get("providers") as? JsonObject
        val existingRoutes = existingConfig?.get("model_routes") as? JsonObject
        val existingRouting = modelsObj?.get("routing") as? JsonObject
        val existingAdaptive = modelsObj?.get("adaptive") as? JsonObject

        val existingMatchKey = existingDefs?.entries?.firstOrNull { (_, elem) ->
            val obj = elem as? JsonObject ?: return@firstOrNull false
            val p = (obj["provider"] as? JsonPrimitive)?.contentOrNull.orEmpty()
            val m = (obj["model"] as? JsonPrimitive)?.contentOrNull.orEmpty()
            p.equals(cleanProvider, ignoreCase = true) && m == cleanModelId
        }?.key

        val existingKeys = existingDefs?.keys.orEmpty()
        val defKey = existingMatchKey ?: slugifyModelKey(cleanProvider, cleanModelId, existingKeys)

        val currentDefault = ((existingRoutes?.get("default") as? JsonObject)?.get("candidates") as? JsonArray)
            ?.mapNotNull { (it as? JsonPrimitive)?.contentOrNull }
            ?.filter { it.isNotBlank() }
            .orEmpty()
        val currentAux = ((existingRoutes?.get("auxiliary") as? JsonObject)?.get("candidates") as? JsonArray)
            ?.mapNotNull { (it as? JsonPrimitive)?.contentOrNull }
            ?.filter { it.isNotBlank() }
            .orEmpty()

        var nextDefault = currentDefault.toMutableList()
        var nextAux = currentAux.toMutableList()
        var nextAdaptiveEnabled = (existingAdaptive?.get("enabled") as? JsonPrimitive)?.booleanOrNull ?: false
        var nextAdaptiveFast = (existingAdaptive?.get("fast_route") as? JsonPrimitive)?.contentOrNull.orEmpty()
        var nextAdaptiveDeep = (existingAdaptive?.get("deep_route") as? JsonPrimitive)?.contentOrNull.orEmpty()
        val nextRouting = LinkedHashMap<String, JsonElement>().apply {
            existingRouting?.forEach { (k, v) ->
                if (v !is JsonNull) put(k, v)
            }
        }

        var needsDefinition = true
        when (role) {
            ModelRole.PRIMARY -> {
                nextDefault.remove(defKey)
                nextDefault.add(0, defKey)
                if (nextDefault.size > 4) {
                    nextDefault = nextDefault.take(4).toMutableList()
                }
                if (nextAdaptiveEnabled) {
                    nextAdaptiveDeep = defKey
                }
                if (!nextRouting.containsKey("agent")) {
                    nextRouting["agent"] = JsonPrimitive("primary")
                }
            }
            ModelRole.FALLBACK -> {
                val primaryKey = nextDefault.firstOrNull()
                if (primaryKey == defKey) {
                    needsDefinition = true
                } else if (defKey in nextDefault) {
                    nextDefault.remove(defKey)
                    needsDefinition = false
                } else {
                    if (nextDefault.isEmpty()) {
                        nextDefault.add(defKey)
                    } else {
                        nextDefault.add(defKey)
                        if (nextDefault.size > 4) {
                            nextDefault = (listOf(nextDefault.first()) + nextDefault.drop(1).takeLast(3)).toMutableList()
                        }
                    }
                }
            }
            ModelRole.FAST -> {
                val isCurrentlyFast = nextAux.firstOrNull() == defKey && nextAdaptiveFast == defKey
                if (isCurrentlyFast) {
                    nextAux.remove(defKey)
                    nextAdaptiveFast = nextAux.firstOrNull().orEmpty()
                    if (nextAdaptiveFast.isBlank()) {
                        nextAdaptiveEnabled = false
                    }
                    if (nextAux.isEmpty()) {
                        val hasAuxiliaryDefinition = existingDefs?.get("auxiliary")?.let { it !is JsonNull } == true
                        if (!hasAuxiliaryDefinition) {
                            existingRouting?.forEach { (task, target) ->
                                val targetStr = (target as? JsonPrimitive)?.contentOrNull
                                if (targetStr == "auxiliary") {
                                    nextRouting[task] = JsonNull
                                }
                            }
                        }
                    }
                    needsDefinition = false
                } else {
                    nextAux.remove(defKey)
                    nextAux.add(0, defKey)
                    if (nextAux.size > 4) {
                        nextAux = nextAux.take(4).toMutableList()
                    }
                    nextAdaptiveEnabled = true
                    nextAdaptiveFast = defKey
                    for (task in listOf("summarize", "title", "curation", "compression", "profiling")) {
                        nextRouting[task] = JsonPrimitive("auxiliary")
                    }
                }
            }
        }

        val stillReferenced = defKey in nextDefault ||
            defKey in nextAux ||
            nextAdaptiveFast == defKey ||
            nextAdaptiveDeep == defKey

        val providerHasKeyRef = !((existingProviders?.get(cleanProvider) as? JsonObject)?.get("api_key_ref") as? JsonPrimitive)
            ?.contentOrNull.isNullOrBlank()
        val caps = model.capabilities
        val ctxTokens = if (model.contextTokens > 0) model.contextTokens else 128_000
        val tokenizer = caps?.tokenizer?.takeIf { it.isNotBlank() } ?: when (cleanProvider) {
            "anthropic" -> "claude"
            "gemini" -> "gemini"
            "openai" -> "o200k_base"
            "ollama" -> "heuristic"
            else -> "cl100k_base"
        }
        val egressZone = caps?.egressZone?.takeIf { it.isNotBlank() }
            ?: if (cleanProvider == "ollama") "local" else "cloud"

        val builtDef = buildJsonObject {
            if (cleanProvider == "ollama" && existingProviders?.containsKey("ollama") != true) {
                put("protocol", model.recommendedProtocol.ifBlank { "openai_chat_compat" })
                put("base_url", "http://127.0.0.1:11434/v1")
            } else {
                put("provider", cleanProvider)
            }
            put("model", cleanModelId)
            val cleanRef = explicitApiKeyRef?.trim().orEmpty()
            if (cleanRef.isNotBlank() && !providerHasKeyRef) {
                require(!cleanRef.startsWith("file://", ignoreCase = true)) {
                    "Control Plane requires vault:// secret references; file:// is blocked"
                }
                put("api_key_ref", cleanRef)
            }
            putJsonObject("capabilities") {
                put("streaming", caps?.streaming ?: true)
                put("tools", caps?.tools ?: true)
                put("structured_output", caps?.structuredOutput ?: false)
                put("vision", caps?.vision ?: false)
                put("reasoning", caps?.reasoning ?: false)
                put("context_tokens", ctxTokens)
                put("tokenizer", tokenizer)
                put("egress_zone", egressZone)
                val hasExplicitPricing = model.pricing != null &&
                    (model.pricing.microsPerMillionInputTokens > 0 || model.pricing.microsPerMillionOutputTokens > 0)
                if (hasExplicitPricing) {
                    model.pricing?.let { p ->
                        if (p.microsPerMillionInputTokens > 0) put("micros_per_million_input_tokens", p.microsPerMillionInputTokens)
                        if (p.microsPerMillionOutputTokens > 0) put("micros_per_million_output_tokens", p.microsPerMillionOutputTokens)
                        if (p.microsPerMillionCacheTokens > 0) put("micros_per_million_cache_tokens", p.microsPerMillionCacheTokens)
                        if (p.microsPerMillionCacheWriteTokens > 0) put("micros_per_million_cache_write_tokens", p.microsPerMillionCacheWriteTokens)
                        if (p.microsPerMillionReasoningTokens > 0) put("micros_per_million_reasoning_tokens", p.microsPerMillionReasoningTokens)
                    }
                } else {
                    put("unmetered", true)
                }
            }
        }

        val shouldDeleteAutoDef = !needsDefinition && !stillReferenced && existingMatchKey != null && existingMatchKey != "primary" && existingMatchKey != "auxiliary"

        return buildJsonObject {
            putJsonObject("models") {
                putJsonObject("definitions") {
                    existingDefs?.forEach { (k, v) ->
                        if (k != defKey && v !is JsonNull) {
                            put(k, stripJsonNulls(v))
                        }
                    }
                    val matchedDefElem = existingDefs?.get(defKey)
                    if (shouldDeleteAutoDef) {
                        put(defKey, JsonNull)
                    } else if (existingMatchKey != null && matchedDefElem != null) {
                        put(defKey, stripJsonNulls(matchedDefElem))
                    } else if (stillReferenced) {
                        put(defKey, builtDef)
                    }
                }
                if (nextRouting.isNotEmpty()) {
                    put("routing", JsonObject(nextRouting))
                }
                putJsonObject("adaptive") {
                    existingAdaptive?.forEach { (k, v) ->
                        if (k != "enabled" && k != "fast_route" && k != "deep_route" && v !is JsonNull) {
                            put(k, stripJsonNulls(v))
                        }
                    }
                    put("enabled", nextAdaptiveEnabled)
                    if (nextAdaptiveFast.isNotBlank() || existingAdaptive?.containsKey("fast_route") == true) {
                        put("fast_route", nextAdaptiveFast)
                    }
                    if (nextAdaptiveDeep.isNotBlank() || existingAdaptive?.containsKey("deep_route") == true) {
                        put("deep_route", nextAdaptiveDeep)
                    }
                }
            }
            putJsonObject("model_routes") {
                existingRoutes?.forEach { (routeName, routeElem) ->
                    if (routeName != "default" && routeName != "primary" && routeName != "auxiliary" && routeElem !is JsonNull) {
                        put(routeName, stripJsonNulls(routeElem))
                    }
                }
                if (nextDefault.isNotEmpty()) {
                    val baseDefault = existingRoutes?.get("default") as? JsonObject
                    val mergedDefault = LinkedHashMap<String, JsonElement>().apply {
                        putAll(stripJsonNullsObj(baseDefault))
                        put("candidates", buildJsonArray { nextDefault.forEach { add(JsonPrimitive(it)) } })
                    }
                    put("default", JsonObject(mergedDefault))
                    if (existingRoutes?.containsKey("primary") == true) {
                        val basePrimary = existingRoutes["primary"] as? JsonObject
                        val mergedPrimary = LinkedHashMap<String, JsonElement>().apply {
                            putAll(stripJsonNullsObj(basePrimary))
                            put("candidates", buildJsonArray { nextDefault.forEach { add(JsonPrimitive(it)) } })
                        }
                        put("primary", JsonObject(mergedPrimary))
                    }
                } else {
                    existingRoutes?.get("default")?.takeIf { it !is JsonNull }?.let {
                        put("default", stripJsonNulls(it))
                    }
                }
                if (nextAux.isNotEmpty()) {
                    val baseAux = existingRoutes?.get("auxiliary") as? JsonObject
                    val mergedAux = LinkedHashMap<String, JsonElement>().apply {
                        putAll(stripJsonNullsObj(baseAux))
                        put("candidates", buildJsonArray { nextAux.forEach { add(JsonPrimitive(it)) } })
                    }
                    put("auxiliary", JsonObject(mergedAux))
                } else if (role == ModelRole.FAST && existingRoutes?.containsKey("auxiliary") == true) {
                    put("auxiliary", JsonNull)
                } else {
                    existingRoutes?.get("auxiliary")?.takeIf { it !is JsonNull }?.let {
                        put("auxiliary", stripJsonNulls(it))
                    }
                }
            }
        }
    }

    fun buildSelfImprovementPatch(
        view: SelfImprovementConfigView,
        existingConfig: JsonObject? = null,
        includeLimitations: Boolean = true,
    ): JsonObject {
        val safeConfigZone = if (view.zoneConfiguration in SELF_IMPROVE_CONFIG_ZONE_LEVELS) {
            view.zoneConfiguration
        } else {
            "propose_only"
        }
        fun safeZone(raw: String): String =
            if (raw in SELF_IMPROVE_ZONE_LEVELS) raw else "propose_only"

        return buildJsonObject {
            putJsonObject("self_improvement") {
                put("enabled", view.enabled)
                put("benchmark_gate_enabled", view.benchmarkGateEnabled)
                if (view.cycleInterval.isNotBlank()) put("cycle_interval", view.cycleInterval.trim())
                if (view.curationInterval.isNotBlank()) put("curation_interval", view.curationInterval.trim())
                if (view.passInterval.isNotBlank()) put("pass_interval", view.passInterval.trim())
                if (view.approvalTtl.isNotBlank()) put("approval_ttl", view.approvalTtl.trim())
                put("max_proposals_per_cycle", view.maxProposalsPerCycle.coerceIn(1, 5))
                put("per_proposal_budget_micros", view.perProposalBudgetMicros.coerceIn(50_000L, 5_000_000L))
                put("proposer_model_route", view.proposerModelRoute.trim())
                put("reviewer_model_route", view.reviewerModelRoute.trim())
                put("destination_alias", view.destinationAlias.trim())
                put("stale_skill_days", view.staleSkillDays.coerceIn(7, 365))
                put("stale_routine_days", view.staleRoutineDays.coerceIn(7, 365))
                put("reject_cooldown_occurrences", view.rejectCooldownOccurrences.coerceIn(1, 1000))
                if (view.logRetention.isNotBlank()) put("log_retention", view.logRetention.trim())
                putJsonObject("zones") {
                    put("skills", safeZone(view.zoneSkills))
                    put("routines", safeZone(view.zoneRoutines))
                    put("instructions", safeZone(view.zoneInstructions))
                    put("curation", safeZone(view.zoneCuration))
                    put("configuration", safeConfigZone)
                }
            }
            if (includeLimitations) {
                putJsonObject("limitations") {
                    put("enabled", view.limitationsEnabled)
                    if (view.limitationsJudgeRoute.isNotBlank()) {
                        putJsonObject("eval") {
                            put("judge_route", view.limitationsJudgeRoute.trim())
                        }
                    }
                }
            }
        }
    }

    fun buildExtendedChannelPatch(
        view: ExtendedChannelConfigView,
        existingConfig: JsonObject? = null,
    ): JsonObject {
        val kind = view.kind.trim().lowercase()
        val existingChannel = (existingConfig?.get("channels") as? JsonObject)?.get(kind) as? JsonObject
        fun requireNotFileRef(ref: String) {
            if (ref.trim().startsWith("file://", ignoreCase = true)) {
                throw IllegalArgumentException("Control Plane requires vault:// secret references; file:// is blocked")
            }
        }
        requireNotFileRef(view.botTokenRef)
        requireNotFileRef(view.appTokenRef)
        requireNotFileRef(view.signingSecretRef)
        requireNotFileRef(view.accessTokenRef)
        view.emailAccounts.forEach {
            requireNotFileRef(it.imapPasswordRef)
            requireNotFileRef(it.smtpPasswordRef)
        }
        return when (kind) {
            "telegram", "discord" -> buildChannelPatch(
                channelKind = kind,
                enabled = view.enabled,
                tokenSecretRef = view.botTokenRef.trim().ifBlank { null },
                allowlist = view.allowedUserIds.takeIf { it.isNotEmpty() },
                existingConfig = existingConfig,
            )
            "slack" -> buildJsonObject {
                putJsonObject("channels") {
                    putJsonObject("slack") {
                        put("enabled", view.enabled)
                        if (view.mode.isNotBlank()) put("mode", view.mode.trim())
                        if (view.botTokenRef.isNotBlank()) put("bot_token_ref", view.botTokenRef.trim())
                        if (view.appTokenRef.isNotBlank()) put("app_token_ref", view.appTokenRef.trim())
                        if (view.signingSecretRef.isNotBlank()) put("signing_secret_ref", view.signingSecretRef.trim())
                    }
                }
            }
            "matrix" -> {
                val existingAccounts = existingChannel?.get("accounts") as? JsonArray
                val firstExisting = existingAccounts?.firstOrNull() as? JsonObject
                val existingCaps = ((existingConfig?.get("capabilities") as? JsonObject)?.get("enabled") as? JsonArray)
                    ?.mapNotNull { (it as? JsonPrimitive)?.contentOrNull }
                    ?.filter { it.isNotBlank() }
                    .orEmpty()
                buildJsonObject {
                    putJsonObject("channels") {
                        putJsonObject("matrix") {
                            put("enabled", view.enabled)
                            if (view.homeserverUrl.isNotBlank() || view.accessTokenRef.isNotBlank() || view.userId.isNotBlank()) {
                                val mergedFirst = LinkedHashMap<String, JsonElement>().apply {
                                    if (firstExisting != null) putAll(stripJsonNullsObj(firstExisting))
                                    if (!containsKey("name")) put("name", JsonPrimitive(view.accountName.ifBlank { "default" }))
                                    if (!containsKey("persona")) put("persona", JsonPrimitive("main"))
                                    if (view.homeserverUrl.isNotBlank()) put("homeserver_url", JsonPrimitive(view.homeserverUrl.trim()))
                                    if (view.userId.isNotBlank()) put("user_id", JsonPrimitive(view.userId.trim()))
                                    if (view.accessTokenRef.isNotBlank()) put("access_token_ref", JsonPrimitive(view.accessTokenRef.trim()))
                                }
                                val mergedAccounts = ArrayList<JsonElement>()
                                mergedAccounts.add(JsonObject(mergedFirst))
                                if (existingAccounts != null && existingAccounts.size > 1) {
                                    for (i in 1 until existingAccounts.size) mergedAccounts.add(existingAccounts[i])
                                }
                                put("accounts", JsonArray(mergedAccounts))
                            }
                        }
                    }
                    if (view.enabled && "matrix-native" !in existingCaps) {
                        putJsonObject("capabilities") {
                            put(
                                "enabled",
                                buildJsonArray {
                                    (existingCaps + "matrix-native").distinct().sorted().forEach { add(JsonPrimitive(it)) }
                                },
                            )
                        }
                    }
                }
            }
            "email" -> buildJsonObject {
                putJsonObject("channels") {
                    putJsonObject("email") {
                        put("enabled", view.enabled)
                        if (view.emailAccounts.isNotEmpty()) {
                            put(
                                "accounts",
                                buildJsonArray {
                                    for (acc in view.emailAccounts) {
                                        add(
                                            buildJsonObject {
                                                put("name", acc.name.trim().ifBlank { "default" })
                                                put("persona", acc.persona.trim().ifBlank { "main" })
                                                if (acc.fromAddress.isNotBlank()) put("from_address", acc.fromAddress.trim())
                                                putJsonObject("imap") {
                                                    put("host", acc.imapHost.trim())
                                                    put("port", acc.imapPort.coerceIn(1, 65535))
                                                    if (acc.imapUsername.isNotBlank()) put("username", acc.imapUsername.trim())
                                                    if (acc.imapPasswordRef.isNotBlank()) put("password_ref", acc.imapPasswordRef.trim())
                                                }
                                                putJsonObject("smtp") {
                                                    put("host", acc.smtpHost.trim())
                                                    put("port", acc.smtpPort.coerceIn(1, 65535))
                                                    if (acc.smtpUsername.isNotBlank()) put("username", acc.smtpUsername.trim())
                                                    if (acc.smtpPasswordRef.isNotBlank()) put("password_ref", acc.smtpPasswordRef.trim())
                                                }
                                            },
                                        )
                                    }
                                },
                            )
                        }
                    }
                }
            }
            "app" -> buildJsonObject {
                putJsonObject("channels") {
                    putJsonObject("app") {
                        put("enabled", view.enabled)
                        if (view.listenAddress.isNotBlank()) put("listen_address", view.listenAddress.trim())
                        if (view.publicBaseUrl.isNotBlank()) put("public_base_url", view.publicBaseUrl.trim())
                    }
                }
            }
            "http" -> buildJsonObject {
                putJsonObject("channels") {
                    putJsonObject("http") {
                        put("enabled", view.enabled)
                        if (view.listenAddress.isNotBlank()) put("listen_address", view.listenAddress.trim())
                    }
                }
            }
            else -> buildChannelPatch(kind, view.enabled, existingConfig = existingConfig)
        }
    }

    fun buildDeleteProviderPatch(
        providerId: String,
        existingConfig: JsonObject? = null,
    ): JsonObject {
        val cleanId = providerId.trim().lowercase()
        require(cleanId.isNotBlank()) { "Provider ID is required" }
        val existingProviders = (existingConfig?.get("models") as? JsonObject)?.get("providers") as? JsonObject
        return buildJsonObject {
            putJsonObject("models") {
                putJsonObject("providers") {
                    existingProviders?.forEach { (k, v) ->
                        if (k != cleanId && v !is JsonNull) {
                            put(k, stripJsonNulls(v))
                        }
                    }
                    put(cleanId, JsonNull)
                }
            }
        }
    }

    fun buildUpsertModelDefinitionPatch(
        definitionKey: String,
        provider: String?,
        protocol: String?,
        model: String,
        baseUrl: String?,
        apiKeyRef: String?,
        contextTokens: Int,
        tokenizer: String,
        existingDefinition: JsonObject? = null,
        originalDefinitionKey: String? = null,
        isLocalEndpoint: Boolean = false,
        existingConfig: JsonObject? = null,
    ): JsonObject {
        val cleanKey = definitionKey.trim().lowercase()
        val cleanProvider = provider?.trim()?.lowercase().orEmpty()
        val cleanProtocol = protocol?.trim().orEmpty()
        val cleanModel = model.trim()
        val cleanBaseUrl = baseUrl?.trim().orEmpty()
        val cleanApiKeyRef = apiKeyRef?.trim().orEmpty()
        val cleanTokenizer = tokenizer.trim()
        require(isValidModelKey(cleanKey)) { "Model key must start with a lowercase letter and use a-z, 0-9, _ or -" }
        require(cleanModel.isNotBlank()) { "Model ID is required" }
        require(contextTokens > 0) { "Context tokens must be positive" }
        require(cleanTokenizer.isNotBlank()) { "Tokenizer is required" }
        if (cleanProvider.isBlank()) {
            require(cleanProtocol.isNotBlank()) { "Protocol is required when no provider is selected" }
            require(cleanBaseUrl.isNotBlank()) { "Base URL is required when no provider is selected" }
        }
        val origKey = originalDefinitionKey?.trim()?.lowercase()?.takeIf { it.isNotEmpty() && it != cleanKey }
        val existingDefs = (existingConfig?.get("models") as? JsonObject)?.get("definitions") as? JsonObject
        val baseDef = existingDefinition ?: (existingDefs?.get(origKey ?: cleanKey) as? JsonObject)
        val prevHasProtocol = baseDef?.containsKey("protocol") == true
        val prevHasProvider = baseDef?.containsKey("provider") == true
        val prevHasCustom = baseDef?.containsKey("custom") == true
        val prevHasBaseUrl = baseDef?.containsKey("base_url") == true
        val prevHasApiKeyRef = baseDef?.containsKey("api_key_ref") == true

        val mergedCaps = LinkedHashMap<String, JsonElement>().apply {
            putAll(stripJsonNullsObj(baseDef?.get("capabilities") as? JsonObject))
            put("context_tokens", JsonPrimitive(contextTokens))
            put("tokenizer", JsonPrimitive(cleanTokenizer))
            if (isLocalEndpoint) {
                put("egress_zone", JsonPrimitive("local"))
            }
        }
        val mergedDef = LinkedHashMap<String, JsonElement>().apply {
            putAll(stripJsonNullsObj(baseDef))
            if (cleanProvider.isNotBlank()) {
                put("provider", JsonPrimitive(cleanProvider))
                remove("protocol")
                remove("custom")
                if (prevHasProtocol) put("protocol", JsonNull)
                if (prevHasCustom) put("custom", JsonNull)
                if (cleanBaseUrl.isNotBlank()) {
                    put("base_url", JsonPrimitive(cleanBaseUrl))
                } else {
                    remove("base_url")
                    if (prevHasBaseUrl) put("base_url", JsonNull)
                }
            } else {
                put("protocol", JsonPrimitive(cleanProtocol))
                put("base_url", JsonPrimitive(cleanBaseUrl))
                remove("provider")
                remove("custom")
                if (prevHasProvider) put("provider", JsonNull)
                if (prevHasCustom) put("custom", JsonNull)
            }
            put("model", JsonPrimitive(cleanModel))
            if (cleanApiKeyRef.isNotBlank()) {
                put("api_key_ref", JsonPrimitive(cleanApiKeyRef))
            } else {
                remove("api_key_ref")
                if (prevHasApiKeyRef) put("api_key_ref", JsonNull)
            }
            put("capabilities", JsonObject(mergedCaps))
        }

        return buildJsonObject {
            putJsonObject("models") {
                putJsonObject("definitions") {
                    existingDefs?.forEach { (k, v) ->
                        if (k != cleanKey && k != origKey && v !is JsonNull) {
                            put(k, stripJsonNulls(v))
                        }
                    }
                    if (origKey != null) {
                        put(origKey, JsonNull)
                    }
                    put(cleanKey, JsonObject(mergedDef))
                }
            }
        }
    }

    fun buildDeleteModelDefinitionPatch(
        definitionKey: String,
        existingConfig: JsonObject? = null,
    ): JsonObject {
        val cleanKey = definitionKey.trim().lowercase()
        require(cleanKey.isNotBlank()) { "Model key is required" }
        val existingDefs = (existingConfig?.get("models") as? JsonObject)?.get("definitions") as? JsonObject
        return buildJsonObject {
            putJsonObject("models") {
                putJsonObject("definitions") {
                    existingDefs?.forEach { (k, v) ->
                        if (k != cleanKey && v !is JsonNull) {
                            put(k, stripJsonNulls(v))
                        }
                    }
                    put(cleanKey, JsonNull)
                }
            }
        }
    }

    fun buildRoutingAndBudgetPatch(
        routingUpdates: Map<String, String> = emptyMap(),
        defaultCandidates: List<String>? = null,
        auxiliaryCandidates: List<String>? = null,
        dailySpendCapUsd: Double? = null,
        monthlySpendCapUsd: Double? = null,
        existingConfig: JsonObject? = null,
    ): JsonObject = buildJsonObject {
        val cleanRouting = routingUpdates
            .mapNotNull { (k, v) ->
                val ck = k.trim()
                val cv = v.trim()
                if (ck in VALID_MODEL_ROUTING_TASKS && cv in VALID_MODEL_ROUTING_ROLES) ck to cv else null
            }
        if (cleanRouting.isNotEmpty()) {
            val existingRouting = (existingConfig?.get("models") as? JsonObject)?.get("routing") as? JsonObject
            putJsonObject("models") {
                putJsonObject("routing") {
                    existingRouting?.forEach { (k, v) ->
                        if (k in VALID_MODEL_ROUTING_TASKS && v !is JsonNull) {
                            put(k, v)
                        }
                    }
                    cleanRouting.forEach { (task, role) -> put(task, role) }
                }
            }
        }
        val cleanDefault = defaultCandidates?.map { it.trim() }?.filter { it.isNotEmpty() }
        val cleanAux = auxiliaryCandidates?.map { it.trim() }?.filter { it.isNotEmpty() }
        if (!cleanDefault.isNullOrEmpty() || !cleanAux.isNullOrEmpty()) {
            val existingRoutes = existingConfig?.get("model_routes") as? JsonObject
            putJsonObject("model_routes") {
                existingRoutes?.forEach { (routeName, routeElem) ->
                    if (routeName != "default" && routeName != "auxiliary" && routeElem !is JsonNull) {
                        put(routeName, stripJsonNulls(routeElem))
                    } else if (routeName == "default" && cleanDefault.isNullOrEmpty() && routeElem !is JsonNull) {
                        put(routeName, stripJsonNulls(routeElem))
                    } else if (routeName == "auxiliary" && cleanAux.isNullOrEmpty() && routeElem !is JsonNull) {
                        put(routeName, stripJsonNulls(routeElem))
                    }
                }
                if (!cleanDefault.isNullOrEmpty()) {
                    val baseDefault = existingRoutes?.get("default") as? JsonObject
                    val mergedDefault = LinkedHashMap<String, JsonElement>().apply {
                        putAll(stripJsonNullsObj(baseDefault))
                        put("candidates", buildJsonArray { cleanDefault.forEach { add(JsonPrimitive(it)) } })
                    }
                    put("default", JsonObject(mergedDefault))
                }
                if (!cleanAux.isNullOrEmpty()) {
                    val baseAux = existingRoutes?.get("auxiliary") as? JsonObject
                    val mergedAux = LinkedHashMap<String, JsonElement>().apply {
                        putAll(stripJsonNullsObj(baseAux))
                        put("candidates", buildJsonArray { cleanAux.forEach { add(JsonPrimitive(it)) } })
                    }
                    put("auxiliary", JsonObject(mergedAux))
                }
            }
        }
        if (dailySpendCapUsd != null || monthlySpendCapUsd != null) {
            putJsonObject("usage") {
                if (dailySpendCapUsd != null) {
                    put("daily_budget_micros", maxOf(0L, (dailySpendCapUsd * 1_000_000.0).roundToLong()))
                }
                if (monthlySpendCapUsd != null) {
                    put("monthly_budget_micros", maxOf(0L, (monthlySpendCapUsd * 1_000_000.0).roundToLong()))
                }
            }
        }
    }

    fun buildProviderAndModelPatch(
        providerId: String,
        modelId: String,
        baseUrl: String,
        secretRef: String?,
        dailySpendCapUsd: Double? = null,
        monthlySpendCapUsd: Double? = null,
        fallbackOrder: List<String> = emptyList(),
        hasExplicitPricing: Boolean = false,
        pricing: DiscoveredModelPricing? = null,
    ): JsonObject {
        val pid = providerId.trim().lowercase()
        val mid = modelId.trim()
        val hasRates = hasExplicitPricing || (pricing != null && (pricing.microsPerMillionInputTokens > 0 || pricing.microsPerMillionOutputTokens > 0))
        return buildJsonObject {
            putJsonObject("models") {
                val modelDef = buildJsonObject {
                    if (pid == "ollama") {
                        put("protocol", "openai_chat_compat")
                    } else {
                        put("provider", pid)
                    }
                    put("model", mid)
                    if (baseUrl.isNotBlank()) put("base_url", baseUrl.trim())
                    if (!secretRef.isNullOrBlank()) put("api_key_ref", secretRef.trim())
                    putJsonObject("capabilities") {
                        if (pid == "ollama") {
                            put("egress_zone", "local")
                            put("context_tokens", 32_768)
                            put("tokenizer", "heuristic")
                        } else {
                            val defaultCtx = when (pid) {
                                "gemini" -> 1_000_000
                                else -> 200_000
                            }
                            val defaultTok = when (pid) {
                                "anthropic" -> "claude"
                                "gemini" -> "gemini"
                                "openai" -> "o200k_base"
                                else -> "cl100k_base"
                            }
                            put("context_tokens", defaultCtx)
                            put("tokenizer", defaultTok)
                            if (hasRates && pricing != null) {
                                if (pricing.microsPerMillionInputTokens > 0) put("micros_per_million_input_tokens", pricing.microsPerMillionInputTokens)
                                if (pricing.microsPerMillionOutputTokens > 0) put("micros_per_million_output_tokens", pricing.microsPerMillionOutputTokens)
                                if (pricing.microsPerMillionCacheTokens > 0) put("micros_per_million_cache_tokens", pricing.microsPerMillionCacheTokens)
                                if (pricing.microsPerMillionCacheWriteTokens > 0) put("micros_per_million_cache_write_tokens", pricing.microsPerMillionCacheWriteTokens)
                                if (pricing.microsPerMillionReasoningTokens > 0) put("micros_per_million_reasoning_tokens", pricing.microsPerMillionReasoningTokens)
                            } else if (!hasRates) {
                                put("unmetered", true)
                            }
                        }
                    }
                }
                putJsonObject("definitions") {
                    put("primary", modelDef)
                }
            }
            val routeModels = if (fallbackOrder.isNotEmpty()) fallbackOrder else listOf("primary")
            putJsonObject("model_routes") {
                putJsonObject("default") {
                    put("candidates", buildJsonArray { routeModels.forEach { add(JsonPrimitive(it)) } })
                }
                putJsonObject("primary") {
                    put("candidates", buildJsonArray { routeModels.forEach { add(JsonPrimitive(it)) } })
                }
                putJsonObject("auxiliary") {
                    put("candidates", buildJsonArray { routeModels.forEach { add(JsonPrimitive(it)) } })
                }
            }
            putJsonObject("limitations") {
                putJsonObject("eval") {
                    put("judge_route", "default")
                }
            }
            if (dailySpendCapUsd != null || monthlySpendCapUsd != null) {
                putJsonObject("usage") {
                    if (dailySpendCapUsd != null) put("daily_budget_micros", (dailySpendCapUsd * 1_000_000.0).roundToLong())
                    if (monthlySpendCapUsd != null) put("monthly_budget_micros", (monthlySpendCapUsd * 1_000_000.0).roundToLong())
                }
            }
        }
    }

    fun buildPersonaInlineSoulAndBudgetPatch(
        personaId: String,
        personaName: String,
        inlineSoul: String,
        budgetTokens: Int,
        modelRoute: String = "",
        audience: String? = null,
        tools: List<String>? = null,
        existingConfig: JsonObject? = null,
        description: String? = null,
        enabled: Boolean? = null,
        showInChat: Boolean? = null,
        plugins: List<String>? = null,
        knowledge: List<String>? = null,
        principalTools: List<String>? = null,
        publicTools: List<String>? = null,
    ): JsonObject {
        val id = personaId.trim()
        require(id.isNotBlank()) { "personaId is required" }
        require(budgetTokens > 0) { "budget_tokens must be positive" }
        val existingDefs = (existingConfig?.get("agents") as? JsonObject)
            ?.get("definitions") as? JsonArray
            ?: JsonArray(emptyList())
        val existingMatch = existingDefs
            .mapNotNull { it as? JsonObject }
            .firstOrNull { it["id"]?.jsonPrimitive?.contentOrNull == id }
        val existingLimits = existingMatch?.get("limits") as? JsonObject
        val mergedLimits = LinkedHashMap<String, JsonElement>().apply {
            if (existingLimits != null) putAll(existingLimits)
            put("budget_tokens", JsonPrimitive(budgetTokens))
        }
        val trimmedSoul = inlineSoul.trim()
        val trimmedRoute = modelRoute.trim()
        val isMain = id == "main"
        val isBuiltin = id in BUILTIN_PERSONA_IDS
        val mergedPersona = LinkedHashMap<String, JsonElement>().apply {
            if (existingMatch != null) putAll(existingMatch)
            put("id", JsonPrimitive(id))
            put("name", JsonPrimitive(personaName.trim().ifEmpty { "Aura" }))
            if (description != null) {
                val cleanDesc = description.trim()
                if (cleanDesc.isNotEmpty() || existingMatch?.containsKey("description") == true) {
                    put("description", JsonPrimitive(cleanDesc))
                }
            }
            if (trimmedRoute.isNotEmpty() || existingMatch?.containsKey("model_route") == true) {
                put("model_route", JsonPrimitive(trimmedRoute))
            }
            if (trimmedSoul.isNotEmpty()) {
                put("soul", JsonPrimitive(trimmedSoul))
                put("soul_file", JsonPrimitive(""))
                put("instructions", JsonPrimitive(""))
            } else if (!isBuiltin || existingMatch != null) {
                put("soul", JsonPrimitive(""))
            }
            put("limits", JsonObject(mergedLimits))
            if (!audience.isNullOrBlank() && (!isBuiltin || existingMatch != null || audience.trim() != "owner")) {
                put("audience", JsonPrimitive(audience.trim()))
            }
            if (tools != null) {
                val normAud = audience?.trim()?.lowercase().orEmpty()
                val safeTools = if (normAud.isNotEmpty() && normAud != "owner") {
                    tools.filterNot { it.startsWith("aura_") }
                } else {
                    tools
                }
                put("tools", buildJsonArray { safeTools.forEach { add(JsonPrimitive(it)) } })
            }
            if (plugins != null) {
                put("plugins", buildJsonArray { plugins.forEach { add(JsonPrimitive(it)) } })
            }
            if (knowledge != null) {
                put("knowledge", buildJsonArray { knowledge.forEach { add(JsonPrimitive(it)) } })
            }
            if (principalTools != null) {
                val safePrincipal = principalTools.filterNot { it.startsWith("aura_") }
                put("principal_tools", buildJsonArray { safePrincipal.forEach { add(JsonPrimitive(it)) } })
            }
            if (publicTools != null) {
                val safePublic = publicTools.filterNot {
                    it.startsWith("aura_") || it.startsWith("mcp_") || it.startsWith("plugin_")
                }
                put("public_tools", buildJsonArray { safePublic.forEach { add(JsonPrimitive(it)) } })
            }
            if (!isMain) {
                if (enabled != null) {
                    put("enabled", JsonPrimitive(enabled))
                }
                if (showInChat != null) {
                    put("show_in_chat", JsonPrimitive(showInChat))
                }
            }
        }
        val updatedDef = JsonObject(mergedPersona)
        val mergedList = ArrayList<JsonElement>()
        var replaced = false
        for (entry in existingDefs) {
            val obj = entry as? JsonObject
            if (obj != null && obj["id"]?.jsonPrimitive?.contentOrNull == id) {
                mergedList.add(updatedDef)
                replaced = true
            } else {
                mergedList.add(stripHydratedSoulFromSibling(entry))
            }
        }
        if (!replaced) {
            mergedList.add(updatedDef)
        }
        return buildJsonObject {
            putJsonObject("agents") {
                put("definitions", JsonArray(mergedList))
            }
        }
    }

    fun buildPersonaRemovePatch(
        personaId: String,
        existingConfig: JsonObject? = null,
    ): JsonObject {
        val id = personaId.trim()
        require(id.isNotBlank()) { "personaId is required" }
        val existingDefs = (existingConfig?.get("agents") as? JsonObject)
            ?.get("definitions") as? JsonArray
            ?: JsonArray(emptyList())
        val filtered = ArrayList<JsonElement>()
        for (entry in existingDefs) {
            val obj = entry as? JsonObject
            if (obj != null && obj["id"]?.jsonPrimitive?.contentOrNull == id) {
                continue
            }
            filtered.add(stripHydratedSoulFromSibling(entry))
        }
        return buildJsonObject {
            putJsonObject("agents") {
                put("definitions", JsonArray(filtered))
            }
        }
    }

    private fun stripHydratedSoulFromSibling(entry: JsonElement): JsonElement {
        val obj = entry as? JsonObject ?: return entry
        val soulFile = obj["soul_file"]?.jsonPrimitive?.contentOrNull.orEmpty().trim()
        if (soulFile.isEmpty() || !obj.containsKey("soul")) return entry
        val cleaned = LinkedHashMap<String, JsonElement>(obj.size)
        for ((k, v) in obj) {
            if (k != "soul") cleaned[k] = v
        }
        return JsonObject(cleaned)
    }

    fun buildChannelPatch(
        channelKind: String,
        enabled: Boolean,
        tokenSecretRef: String? = null,
        allowlist: List<String>? = null,
        existingConfig: JsonObject? = null,
    ): JsonObject {
        val kind = channelKind.trim().lowercase()
        val existingChannel = (existingConfig?.get("channels") as? JsonObject)?.get(kind) as? JsonObject
        val existingAccounts = existingChannel?.get("accounts") as? JsonArray
        val firstExistingAccount = existingAccounts?.firstOrNull() as? JsonObject
        return buildJsonObject {
            putJsonObject("channels") {
                putJsonObject(kind) {
                    put("enabled", enabled)
                    val cleanRef = tokenSecretRef?.trim().orEmpty()
                    if ((kind == "telegram" || kind == "discord") && (cleanRef.isNotEmpty() || allowlist != null)) {
                        val mergedFirst = LinkedHashMap<String, JsonElement>().apply {
                            if (firstExistingAccount != null) putAll(firstExistingAccount)
                            if (!containsKey("name")) put("name", JsonPrimitive("default"))
                            if (!containsKey("persona")) put("persona", JsonPrimitive("main"))
                            if (cleanRef.isNotEmpty()) put("bot_token_ref", JsonPrimitive(cleanRef))
                            if (allowlist != null) {
                                put("allowed_user_ids", buildJsonArray { allowlist.forEach { add(JsonPrimitive(it)) } })
                            }
                        }
                        val mergedAccounts = ArrayList<JsonElement>()
                        mergedAccounts.add(JsonObject(mergedFirst))
                        if (existingAccounts != null && existingAccounts.size > 1) {
                            for (i in 1 until existingAccounts.size) {
                                mergedAccounts.add(existingAccounts[i])
                            }
                        }
                        put("accounts", JsonArray(mergedAccounts))
                    }
                }
            }
        }
    }

    fun buildCapabilitiesPatch(enabled: Collection<String>): JsonObject {
        val normalized = enabled.map { it.trim() }.filter { it.isNotEmpty() }.distinct().sorted()
        return buildJsonObject {
            putJsonObject("capabilities") {
                put(
                    "enabled",
                    buildJsonArray {
                        normalized.forEach { add(JsonPrimitive(it)) }
                    },
                )
            }
        }
    }

    fun buildSecurityAndReviewerPatch(
        approvalMode: String? = null,
        sandboxMode: String? = null,
        reviewerEnabled: Boolean? = null,
        standingGrantTtl: String? = null,
    ): JsonObject = buildJsonObject {
        if (!approvalMode.isNullOrBlank() || !sandboxMode.isNullOrBlank()) {
            putJsonObject("security") {
                if (!approvalMode.isNullOrBlank()) put("approval_mode", approvalMode.trim())
                if (!sandboxMode.isNullOrBlank()) put("sandbox_mode", sandboxMode.trim())
            }
        }
        if (reviewerEnabled != null) {
            putJsonObject("reviewer") {
                put("enabled", reviewerEnabled)
            }
        }
        if (!standingGrantTtl.isNullOrBlank()) {
            putJsonObject("access") {
                put("standing_grant_ttl", standingGrantTtl.trim())
            }
        }
    }

    fun buildBroadcastQuietHoursPatch(
        timezone: String,
        quietHoursEnabled: Boolean,
        quietHoursStart: String,
        quietHoursEnd: String,
        maxDigestItems: Int? = null,
        maxDeliveryAge: String? = null,
        ownerDestination: String? = null,
        minDispatchGap: String? = null,
    ): JsonObject = buildJsonObject {
        putJsonObject("broadcast") {
            if (timezone.isNotBlank()) put("timezone", timezone.trim())
            putJsonObject("quiet_hours") {
                put("enabled", quietHoursEnabled)
                put("start", quietHoursStart.trim())
                put("end", quietHoursEnd.trim())
            }
            if (maxDigestItems != null && maxDigestItems > 0) put("max_digest_items", maxDigestItems)
            if (!maxDeliveryAge.isNullOrBlank()) put("max_delivery_age", maxDeliveryAge.trim())
            if (!minDispatchGap.isNullOrBlank()) put("min_dispatch_gap", minDispatchGap.trim())
            if (!ownerDestination.isNullOrBlank()) put("owner_destination", ownerDestination.trim())
        }
    }

    fun buildAppChannelPersistPatch(publicBaseUrl: String): JsonObject = buildJsonObject {
        putJsonObject("channels") {
            putJsonObject("app") {
                put("enabled", true)
                if (publicBaseUrl.isNotBlank()) put("public_base_url", publicBaseUrl.trim())
            }
        }
    }

    fun buildPointerLeafPatch(pointer: String, value: JsonElement): JsonObject {
        val segments = pointer.trim().removePrefix("/").split('/').filter { it.isNotEmpty() }
            .map { it.replace("~1", "/").replace("~0", "~") }
        require(segments.isNotEmpty()) { "pointer must not be empty" }
        var current: JsonElement = value
        for (i in segments.lastIndex downTo 0) {
            current = JsonObject(mapOf(segments[i] to current))
        }
        return current as JsonObject
    }

    fun mergePatches(vararg patches: JsonObject): JsonObject {
        var acc = JsonObject(emptyMap())
        for (p in patches) {
            acc = deepMerge(acc, p)
        }
        return acc
    }

    private fun deepMerge(base: JsonObject, override: JsonObject): JsonObject {
        val merged = LinkedHashMap<String, JsonElement>(base)
        for ((k, v) in override) {
            val prev = merged[k]
            merged[k] = if (prev is JsonObject && v is JsonObject) {
                deepMerge(prev, v)
            } else {
                v
            }
        }
        return JsonObject(merged)
    }
}
