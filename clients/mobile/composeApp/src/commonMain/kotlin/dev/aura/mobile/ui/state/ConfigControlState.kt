package dev.aura.mobile.ui.state

import dev.aura.mobile.domain.LlmProviderPreset
import dev.aura.mobile.protocol.ConfigDocumentResponse
import dev.aura.mobile.protocol.ConfigPatchPlan
import dev.aura.mobile.protocol.ConfigProvenanceEntry
import dev.aura.mobile.protocol.ConfigRevisionEntry
import dev.aura.mobile.protocol.ConfigSchemaFieldMeta
import dev.aura.mobile.protocol.TestConnectionResponse
import dev.aura.mobile.protocol.VaultSecretMeta
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonArray
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import kotlinx.serialization.json.putJsonObject

enum class ConfigSectionTab(val label: String, val subtitle: String) {
    MODELS_BUDGET("Models & Budget", "Providers, routes, fallback order & spend caps"),
    PERSONAS_STAFF("Personas & Staff", "Inline soul, token budgets, routes & bindings"),
    SECRETS_VAULT("Secrets Vault", "Write-only encrypted vault:// credentials"),
    CHANNELS("Channels", "Discord, Telegram, Email & App push"),
    SECURITY_APPROVALS("Security & Approvals", "Approval mode, sandbox, reviewer & devices"),
    BROADCAST_QUIET_HOURS("Broadcast & Quiet Hours", "Timezone, quiet hours, digests & routing"),
    ADVANCED_INSPECTOR("Advanced Inspector", "All schema sections, provenance, diffs & YAML"),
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
    val safetyPreset: String = "auto_safe",
    val optionalChannelKind: String = "",
    val optionalChannelToken: String = "",
    val phase: ConfigControlPhase = ConfigControlPhase.IDLE,
    val error: String? = null,
    val committedRevision: Long = 0L,
)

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
    val exportedYaml: String? = null,
    val exportedYamlRevision: Long = 0L,
    val inspectorQuery: String = "",
    val phase: ConfigControlPhase = ConfigControlPhase.IDLE,
    val statusNotice: String? = null,
    val error: String? = null,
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

object ConfigPatchBuilders {
    fun buildProviderAndModelPatch(
        providerId: String,
        modelId: String,
        baseUrl: String,
        secretRef: String?,
        dailySpendCapUsd: Double? = null,
        monthlySpendCapUsd: Double? = null,
        fallbackOrder: List<String> = emptyList(),
    ): JsonObject = buildJsonObject {
        putJsonObject("models") {
            putJsonObject("providers") {
                putJsonObject(providerId) {
                    if (baseUrl.isNotBlank()) put("base_url", baseUrl.trim())
                    if (!secretRef.isNullOrBlank()) put("api_key", secretRef.trim())
                }
            }
            putJsonObject("definitions") {
                putJsonObject(modelId) {
                    put("provider", providerId)
                    put("model", modelId)
                }
            }
        }
        val routeModels = if (fallbackOrder.isNotEmpty()) fallbackOrder else listOf(modelId)
        putJsonObject("model_routes") {
            put("default", buildJsonArray { routeModels.forEach { add(JsonPrimitive(it)) } })
        }
        if (dailySpendCapUsd != null || monthlySpendCapUsd != null) {
            putJsonObject("usage") {
                if (dailySpendCapUsd != null) put("daily_cap", dailySpendCapUsd)
                if (monthlySpendCapUsd != null) put("monthly_cap", monthlySpendCapUsd)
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
    ): JsonObject {
        require(personaId.isNotBlank()) { "personaId is required" }
        require(budgetTokens > 0) { "budget_tokens must be positive" }
        return buildJsonObject {
            putJsonObject("agents") {
                putJsonObject("definitions") {
                    putJsonObject(personaId) {
                        put("name", personaName.trim().ifEmpty { "Aura" })
                        put("model_route", modelRoute.trim().ifEmpty { "default" })
                        put("instructions", inlineSoul.trim())
                        put("soul_file", JsonNull)
                        putJsonObject("limits") {
                            put("budget_tokens", budgetTokens)
                        }
                        if (!audience.isNullOrBlank()) {
                            put("audience", audience.trim())
                        }
                        if (tools != null) {
                            put("tools", buildJsonArray { tools.forEach { add(JsonPrimitive(it)) } })
                        }
                    }
                }
            }
        }
    }

    fun buildChannelPatch(
        channelKind: String,
        enabled: Boolean,
        tokenSecretRef: String? = null,
        allowlist: List<String>? = null,
    ): JsonObject = buildJsonObject {
        putJsonObject("channels") {
            putJsonObject(channelKind.trim().lowercase()) {
                put("enabled", enabled)
                if (!tokenSecretRef.isNullOrBlank()) {
                    put("token", tokenSecretRef.trim())
                }
                if (allowlist != null) {
                    put("allowed_users", buildJsonArray { allowlist.forEach { add(JsonPrimitive(it)) } })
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
        digestInterval: String? = null,
        ownerDestination: String? = null,
    ): JsonObject = buildJsonObject {
        putJsonObject("broadcast") {
            if (timezone.isNotBlank()) put("timezone", timezone.trim())
            putJsonObject("quiet_hours") {
                put("enabled", quietHoursEnabled)
                put("start", quietHoursStart.trim())
                put("end", quietHoursEnd.trim())
            }
            if (!digestInterval.isNullOrBlank()) put("digest_interval", digestInterval.trim())
            if (!ownerDestination.isNullOrBlank()) put("owner_destination", ownerDestination.trim())
        }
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
