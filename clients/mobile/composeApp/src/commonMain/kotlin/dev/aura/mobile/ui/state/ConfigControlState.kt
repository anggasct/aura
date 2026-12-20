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

enum class ConfigSectionTab(val label: String, val subtitle: String) {
    MODELS_BUDGET("Models & Budget", "Providers, models, routes & spend caps"),
    PERSONAS_STAFF("Personas & Staff", "Inline soul, token budgets, routes & bindings"),
    SECRETS_VAULT("Secrets Vault", "Write-only encrypted vault:// credentials"),
    CHANNELS("Channels", "Discord, Telegram, Email & App push"),
    SECURITY_APPROVALS("Security & Approvals", "Approval mode, sandbox, reviewer & devices"),
    BROADCAST_QUIET_HOURS("Broadcast & Quiet Hours", "Timezone, quiet hours, digests & routing"),
    ADVANCED_INSPECTOR("Advanced Inspector", "All schema sections, provenance, diffs & YAML"),
    REVISIONS("Revisions", "Audit history, snapshots & forward rollback"),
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
    val personaName: String = "Aura",
    val inlineSoul: String = "You are Aura, a calm, precise, and trustworthy personal AI assistant.",
    val defaultBudgetTokens: Int = 32000,
    val budgetTokensDraft: String = defaultBudgetTokens.toString(),
    val safetyPreset: String = "auto_safe",
    val optionalChannelKind: String = "",
    val optionalChannelToken: String = "",
    val phase: ConfigControlPhase = ConfigControlPhase.IDLE,
    val error: String? = null,
    val committedRevision: Long = 0L,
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

data class ConfigControlUiState(
    val activeTab: ConfigSectionTab = ConfigSectionTab.MODELS_BUDGET,
    val document: ConfigDocumentResponse? = null,
    val schemaEtag: String = "",
    val schemaSections: List<ConfigSchemaFieldMeta> = emptyList(),
    val secrets: List<VaultSecretMeta> = emptyList(),
    val revisions: List<ConfigRevisionEntry> = emptyList(),
    val pendingPlan: ConfigPatchPlan? = null,
    val pendingPatch: JsonObject? = null,
    val pendingPatchReason: String = "",
    val lastTestConnection: TestConnectionResponse? = null,
    val modelDiscovery: ModelDiscoveryUiState = ModelDiscoveryUiState(),
    val exportedYaml: String? = null,
    val exportedYamlRevision: Long = 0L,
    val inspectorQuery: String = "",
    val phase: ConfigControlPhase = ConfigControlPhase.IDLE,
    val statusNotice: String? = null,
    val error: String? = null,
    val missingConfigAdmin: Boolean = false,
) {
    val activeRevision: Long get() = document?.activeRevision ?: 0L
    val pendingRestart: Boolean get() = document?.pendingRestart == true
    val pendingRestartFields: List<String> get() = document?.pendingRestartFields.orEmpty()
    val safeMode: Boolean get() = document?.safeMode == true
    val configMode: String get() = document?.configMode ?: "ui"

    fun provenanceFor(pointer: String): ConfigProvenanceEntry? = document?.provenance?.get(pointer)

    fun filteredSchemaSections(): List<ConfigSchemaFieldMeta> {
        val q = inspectorQuery.trim().lowercase()
        if (q.isEmpty()) return schemaSections
        return schemaSections.filter { section ->
            section.key.lowercase().contains(q) ||
                section.title.lowercase().contains(q) ||
                section.group.lowercase().contains(q) ||
                section.children.any { it.key.lowercase().contains(q) || it.pointer.lowercase().contains(q) }
        }
    }
}

data class BuiltinModelProviderMeta(
    val id: String,
    val label: String,
    val protocol: String,
    val baseUrl: String,
)

val BUILTIN_MODEL_PROVIDERS: List<BuiltinModelProviderMeta> = listOf(
    BuiltinModelProviderMeta("anthropic", "Anthropic", "anthropic_messages", "https://api.anthropic.com"),
    BuiltinModelProviderMeta("openai", "OpenAI", "openai_responses", "https://api.openai.com/v1"),
    BuiltinModelProviderMeta("gemini", "Gemini", "gemini_native", "https://generativelanguage.googleapis.com"),
    BuiltinModelProviderMeta("openrouter", "OpenRouter", "openai_chat_compat", "https://openrouter.ai/api/v1"),
    BuiltinModelProviderMeta("opencode-go", "OpenCode Go", "openai_responses", "https://opencode.ai/zen/go"),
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
) {
    val defaultRoutingKey: String
        get() = when {
            routing.containsKey("agent") -> "agent"
            routing.isNotEmpty() -> routing.keys.first()
            else -> "agent"
        }

    val defaultRoutingTarget: String
        get() = routing[defaultRoutingKey].orEmpty()
}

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

data class PersonaConfigView(
    val id: String,
    val name: String,
    val soul: String,
    val soulFile: String,
    val instructions: String,
    val budgetTokens: Int,
    val modelRoute: String,
    val audience: String,
)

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

        return ModelsBudgetSnapshot(
            providers = providers,
            definitions = definitions,
            routing = routing,
            defaultRouteCandidates = defaultCandidates,
            auxiliaryRouteCandidates = auxiliaryCandidates,
            dailyBudgetMicros = dailyMicros,
            monthlyBudgetMicros = monthlyMicros,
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
            PersonaConfigView(
                id = id,
                name = obj["name"].asStr().orEmpty(),
                soul = obj["soul"].asStr().orEmpty(),
                soulFile = obj["soul_file"].asStr().orEmpty(),
                instructions = obj["instructions"].asStr().orEmpty(),
                budgetTokens = budget,
                modelRoute = obj["model_route"].asStr().orEmpty().ifBlank { "default" },
                audience = obj["audience"].asStr().orEmpty().ifBlank { "owner" },
            )
        }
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

    fun buildUpsertProviderPatch(
        providerId: String,
        protocol: String,
        baseUrl: String,
        authScheme: String = "bearer",
        sessionBehavior: String = "none",
        originalProviderId: String? = null,
        existingConfig: JsonObject? = null,
    ): JsonObject {
        val cleanId = providerId.trim().lowercase()
        val cleanProtocol = protocol.trim()
        val cleanBaseUrl = baseUrl.trim()
        val cleanAuth = authScheme.trim().ifBlank { "bearer" }
        val cleanSession = sessionBehavior.trim().ifBlank { "none" }
        require(isValidModelKey(cleanId)) { "Provider ID must start with a lowercase letter and use a-z, 0-9, _ or -" }
        require(cleanProtocol.isNotBlank()) { "Protocol is required" }
        require(cleanBaseUrl.isNotBlank()) { "Base URL is required" }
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
    ): JsonObject {
        val pid = providerId.trim().lowercase()
        val mid = modelId.trim()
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
                        }
                    }
                }
                putJsonObject("definitions") {
                    put("primary", modelDef)
                    put("auxiliary", modelDef)
                }
            }
            val routeModels = if (fallbackOrder.isNotEmpty()) fallbackOrder else listOf("primary")
            putJsonObject("model_routes") {
                putJsonObject("default") {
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
        modelRoute: String = "default",
        audience: String? = null,
        tools: List<String>? = null,
        existingConfig: JsonObject? = null,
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
        val mergedPersona = LinkedHashMap<String, JsonElement>().apply {
            if (existingMatch != null) putAll(existingMatch)
            put("id", JsonPrimitive(id))
            put("name", JsonPrimitive(personaName.trim().ifEmpty { "Aura" }))
            put("model_route", JsonPrimitive(modelRoute.trim().ifEmpty { "default" }))
            put("soul", JsonPrimitive(inlineSoul.trim()))
            put("soul_file", JsonPrimitive(""))
            put("instructions", JsonPrimitive(""))
            put("limits", JsonObject(mergedLimits))
            if (!audience.isNullOrBlank()) {
                put("audience", JsonPrimitive(audience.trim()))
            }
            if (tools != null) {
                put("tools", buildJsonArray { tools.forEach { add(JsonPrimitive(it)) } })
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
                mergedList.add(entry)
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
