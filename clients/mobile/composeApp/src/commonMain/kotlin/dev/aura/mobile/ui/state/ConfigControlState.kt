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
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonArray
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.jsonArray
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import kotlinx.serialization.json.put
import kotlinx.serialization.json.putJsonObject
import kotlin.math.roundToLong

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
    ): JsonObject {
        val pid = providerId.trim().lowercase()
        val mid = modelId.trim()
        return buildJsonObject {
            putJsonObject("models") {
                if (pid == "ollama") {
                    putJsonObject("providers") {
                        putJsonObject(pid) {
                            put("protocol", "openai_chat_compat")
                            if (baseUrl.isNotBlank()) put("base_url", baseUrl.trim())
                            putJsonObject("capabilities") {
                                put("egress_zone", "local")
                            }
                        }
                    }
                }
                val modelDef = buildJsonObject {
                    put("provider", pid)
                    put("model", mid)
                    if (pid == "ollama") {
                        put("protocol", "openai_chat_compat")
                    }
                    if (baseUrl.isNotBlank()) put("base_url", baseUrl.trim())
                    if (!secretRef.isNullOrBlank()) put("api_key_ref", secretRef.trim())
                    putJsonObject("capabilities") {
                        val defaultCtx = when (pid) {
                            "gemini" -> 1_000_000
                            "ollama" -> 32_768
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
        val updatedDef = buildJsonObject {
            put("id", id)
            put("name", personaName.trim().ifEmpty { "Aura" })
            put("model_route", modelRoute.trim().ifEmpty { "default" })
            put("soul", inlineSoul.trim())
            put("soul_file", "")
            put("instructions", "")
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
    ): JsonObject {
        val kind = channelKind.trim().lowercase()
        return buildJsonObject {
            putJsonObject("channels") {
                putJsonObject(kind) {
                    put("enabled", enabled)
                    if (!tokenSecretRef.isNullOrBlank()) {
                        if (kind == "telegram" || kind == "discord") {
                            put(
                                "accounts",
                                buildJsonArray {
                                    add(
                                        buildJsonObject {
                                            put("name", "default")
                                            put("persona", "main")
                                            put("bot_token_ref", tokenSecretRef.trim())
                                            if (allowlist != null) {
                                                put("allowed_user_ids", buildJsonArray { allowlist.forEach { add(JsonPrimitive(it)) } })
                                            }
                                        },
                                    )
                                },
                            )
                        }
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
