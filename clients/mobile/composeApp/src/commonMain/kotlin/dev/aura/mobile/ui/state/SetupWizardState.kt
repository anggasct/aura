package dev.aura.mobile.ui.state

import androidx.compose.runtime.Immutable
import dev.aura.mobile.network.ClientRuntimeInfo
import dev.aura.mobile.protocol.AiCheckModelItem
import dev.aura.mobile.protocol.AiCheckResponse
import dev.aura.mobile.protocol.AiLocalModel
import dev.aura.mobile.protocol.AiLocalResponse

const val MIN_SETUP_DAILY_LIMIT_DOLLARS: Int = 1
const val MAX_SETUP_DAILY_LIMIT_DOLLARS: Int = 1_000
const val DEFAULT_SETUP_DAILY_LIMIT_DOLLARS: Int = 10
const val OLLAMA_LIBRARY_URL: String = "https://ollama.com/library"
const val SETUP_MANAGED_FILE_DOCS_URL: String = "https://aura.dev/operations/configuration"
const val SETUP_LINK_CLI_COMMAND: String = "aura setup link"
const val SETUP_REPLY_MAX_CHARS: Int = 500
const val SETUP_LOCAL_POLL_INTERVAL_MS: Long = 3_000L

enum class SetupWizardStep(val stepNumber: Int) {
    START(1),
    CHOOSE_AI(2),
    AI_WORKS(2),
    BASICS(3),
    RESTARTING(3),
    READY(4),
}

enum class SetupStartMode {
    LOADING_STATUS,
    READY_TO_CLAIM,
    LINK_MISSING_OR_EXPIRED,
    ALREADY_CLAIMED,
    NO_AI_NON_OWNER,
}

enum class SetupProviderOption(
    val id: String,
    val label: String,
    val providerName: String,
    val isLocal: Boolean = false,
    val isSecondary: Boolean = false,
    val requiresAddress: Boolean = false,
    val keyUrl: String? = null,
    val billingUrl: String? = null,
    val limitsUrl: String? = null,
) {
    OLLAMA(
        id = "ollama",
        label = "On your computer",
        providerName = "Ollama",
        isLocal = true,
    ),
    OPENAI(
        id = "openai",
        label = "OpenAI",
        providerName = "OpenAI",
        keyUrl = "https://platform.openai.com/api-keys",
        billingUrl = "https://platform.openai.com/settings/organization/billing/overview",
        limitsUrl = "https://platform.openai.com/settings/organization/limits",
    ),
    ANTHROPIC(
        id = "anthropic",
        label = "Anthropic",
        providerName = "Anthropic",
        keyUrl = "https://console.anthropic.com/settings/keys",
        billingUrl = "https://console.anthropic.com/settings/billing",
        limitsUrl = "https://console.anthropic.com/settings/limits",
    ),
    GEMINI(
        id = "gemini",
        label = "Google Gemini",
        providerName = "Google Gemini",
        keyUrl = "https://aistudio.google.com/apikey",
        billingUrl = "https://aistudio.google.com/spend",
        limitsUrl = "https://aistudio.google.com/rate-limit",
    ),
    OPENROUTER(
        id = "openrouter",
        label = "OpenRouter",
        providerName = "OpenRouter",
        isSecondary = true,
        keyUrl = "https://openrouter.ai/keys",
        billingUrl = "https://openrouter.ai/credits",
        limitsUrl = "https://openrouter.ai/settings/keys",
    ),
    OPENCODE_GO(
        id = "opencode-go",
        label = "OpenCode Go",
        providerName = "OpenCode Go",
        isSecondary = true,
        keyUrl = "https://opencode.ai",
        billingUrl = "https://opencode.ai",
        limitsUrl = "https://opencode.ai",
    ),
    CUSTOM(
        id = "custom",
        label = "Custom",
        providerName = "Your provider",
        isSecondary = true,
        requiresAddress = true,
    ),
    ;

    val requiresApiKey: Boolean
        get() = !isLocal && !requiresAddress

    companion object {
        val PRIMARY: List<SetupProviderOption> = listOf(OLLAMA, OPENAI, ANTHROPIC, GEMINI)
        val SECONDARY: List<SetupProviderOption> = listOf(OPENROUTER, OPENCODE_GO, CUSTOM)

        fun fromId(id: String?): SetupProviderOption? =
            entries.firstOrNull { it.id.equals(id?.trim(), ignoreCase = true) }
    }
}

enum class SetupCustomProtocol(val id: String, val label: String) {
    OPENAI_CHAT("openai_chat_compat", "OpenAI Chat"),
    OPENAI_RESPONSES("openai_responses", "OpenAI Responses"),
    ANTHROPIC("anthropic_messages", "Anthropic"),
    GEMINI("gemini_native", "Google Gemini"),
}

enum class SetupProblemActionKind {
    PASTE_NEW_KEY,
    OPEN_KEY_URL,
    OPEN_BILLING_URL,
    CHECK_AGAIN,
    CHANGE_ADDRESS,
    USE_ANOTHER_AI,
    OPEN_OLLAMA_LIBRARY,
    PICK_ANOTHER_MODEL,
    GIVE_MORE_ROOM,
}

@Immutable
data class SetupProblemPresentation(
    val problemCode: String,
    val title: String,
    val body: String,
    val primaryActionLabel: String,
    val primaryAction: SetupProblemActionKind,
    val secondaryActionLabel: String? = null,
    val secondaryAction: SetupProblemActionKind? = null,
    val technicalDetails: String? = null,
    val isDanger: Boolean = false,
)

@Immutable
data class SetupWizardUiState(
    val step: SetupWizardStep = SetupWizardStep.START,
    val startMode: SetupStartMode = SetupStartMode.READY_TO_CLAIM,
    val setupUriInput: String = "",
    val showPasteLinkField: Boolean = false,
    val showTechnicalDetails: Boolean = false,
    val deviceName: String = "Aura Mobile",
    val claimedDeviceId: String = "",
    val serverFingerprint: String = "",
    val rateLimitSecondsRemaining: Int = 0,
    val claimBusy: Boolean = false,
    val managedConfigFile: String? = null,
    val lockedFields: Set<String> = emptySet(),
    val localAiLoading: Boolean = false,
    val localAiState: String = "absent",
    val localAiRecommended: String = "",
    val localAiModels: List<AiLocalModel> = emptyList(),
    val selectedProvider: SetupProviderOption? = null,
    val userPickedProvider: Boolean = false,
    val showAnotherProvider: Boolean = false,
    val apiKey: String = "",
    val customProtocol: SetupCustomProtocol = SetupCustomProtocol.OPENAI_CHAT,
    val customBaseUrl: String = "",
    val selectedModelId: String = "",
    val pendingCheckModelId: String? = null,
    val allowPrivateEndpoint: Boolean = false,
    val needsPrivateEndpointConfirm: Boolean = false,
    val checkBusy: Boolean = false,
    val checkBusyLocal: Boolean = false,
    val checkBusyModelLabel: String = "",
    val checkResult: AiCheckResponse? = null,
    val showModelPicker: Boolean = false,
    val showLimitEditor: Boolean = false,
    val dailyLimitDollars: Int = DEFAULT_SETUP_DAILY_LIMIT_DOLLARS,
    val dailyLimitDraft: String = DEFAULT_SETUP_DAILY_LIMIT_DOLLARS.toString(),
    val ownerName: String = "",
    val timeZoneId: String = ClientRuntimeInfo.defaultTimeZoneId,
    val localTimeFormatted: String = ClientRuntimeInfo.formatLocalTime(ClientRuntimeInfo.defaultTimeZoneId),
    val showTimeZonePicker: Boolean = false,
    val approvalMode: String = "auto_safe",
    val finishBusy: Boolean = false,
    val finishRechecking: Boolean = false,
    val committedRevision: Long = 0L,
    val restarting: Boolean = false,
    val restartTimedOut: Boolean = false,
    val restartPreviousBootId: String? = null,
    val connectionLost: Boolean = false,
    val notice: String? = null,
    val error: String? = null,
) {
    val isManagedFileBlocked: Boolean
        get() = !managedConfigFile.isNullOrBlank() || hasLockedModelFields(lockedFields)

    val isOwnerNameLocked: Boolean
        get() = "owner.name" in lockedFields

    val isTimeZoneLocked: Boolean
        get() = "owner.timezone" in lockedFields

    val isApprovalModeLocked: Boolean
        get() = "security.approval_mode" in lockedFields

    val isDailyLimitLocked: Boolean
        get() = "usage.daily_budget_micros" in lockedFields

    val dailyLimitValidationError: String?
        get() {
            val parsed = dailyLimitDraft.trim().toIntOrNull()
            return when {
                dailyLimitDraft.isBlank() -> "Enter a number from $1 to $1,000"
                parsed == null || parsed < MIN_SETUP_DAILY_LIMIT_DOLLARS || parsed > MAX_SETUP_DAILY_LIMIT_DOLLARS ->
                    "Enter a number from $1 to $1,000"
                else -> null
            }
        }

    val isDailyLimitValid: Boolean
        get() = dailyLimitValidationError == null

    val isVerifiedAiReady: Boolean
        get() {
            val res = checkResult ?: return false
            if (!res.ok) return false
            val verifiedModel = res.model.trim()
            return verifiedModel.isNotEmpty() &&
                selectedModelId.trim() == verifiedModel &&
                pendingCheckModelId == null
        }

    val effectiveDailyLimitMicros: Long?
        get() {
            val res = checkResult ?: return null
            if (res.local || !res.priceKnown || isDailyLimitLocked) return null
            val dollars = dailyLimitDraft.trim().toIntOrNull()
                ?.takeIf { it in MIN_SETUP_DAILY_LIMIT_DOLLARS..MAX_SETUP_DAILY_LIMIT_DOLLARS }
                ?: dailyLimitDollars
            return dollars.toLong() * 1_000_000L
        }

    val availableModels: List<AiCheckModelItem>
        get() {
            val fromCheck = checkResult?.models.orEmpty()
            if (fromCheck.isNotEmpty()) return fromCheck
            if (selectedProvider == SetupProviderOption.OLLAMA) {
                return localAiModels.map { m ->
                    AiCheckModelItem(
                        id = m.id,
                        displayName = m.id,
                        recommended = m.id == localAiRecommended,
                        priceKnown = false,
                    )
                }
            }
            return emptyList()
        }

    val activeProblem: SetupProblemPresentation?
        get() {
            val res = checkResult ?: return null
            if (res.ok || res.problem.isBlank()) return null
            val provider = selectedProvider ?: SetupProviderOption.OPENAI
            val modelLabel = pendingCheckModelId?.trim()?.ifBlank { null }
                ?: selectedModelId.ifBlank { res.model }.ifBlank { provider.providerName }
            return resolveSetupProblemPresentation(res, provider, modelLabel)
        }
}

fun hasLockedModelFields(locked: Collection<String>): Boolean =
    locked.any { field ->
        val clean = field.trim()
        clean.startsWith("models.") || clean.startsWith("model_routes.")
    }

fun resolveSetupProblemPresentation(
    response: AiCheckResponse,
    provider: SetupProviderOption,
    modelName: String,
): SetupProblemPresentation? {
    val providerName = provider.providerName
    val cleanModel = modelName.trim().ifBlank { providerName }
    return when (response.problem.trim().lowercase()) {
        "", "choose_model" -> null
        "key_rejected" -> SetupProblemPresentation(
            problemCode = "key_rejected",
            title = "$providerName didn't accept this key",
            body = "It may be incomplete or already deleted. Copy it again from your $providerName account, then paste it here.",
            primaryActionLabel = "Paste a new key",
            primaryAction = SetupProblemActionKind.PASTE_NEW_KEY,
            secondaryActionLabel = if (provider.keyUrl != null) "Where do I find it?" else null,
            secondaryAction = if (provider.keyUrl != null) SetupProblemActionKind.OPEN_KEY_URL else null,
            isDanger = true,
        )
        "no_credit" -> {
            val hasBillingUrl = !provider.billingUrl.isNullOrBlank()
            SetupProblemPresentation(
                problemCode = "no_credit",
                title = "Your $providerName account has no credit",
                body = buildString {
                    append("The key is right, but $providerName won't answer until you add credit.")
                    if (provider == SetupProviderOption.OPENAI) {
                        append(" A ChatGPT subscription doesn't include this.")
                    }
                },
                primaryActionLabel = if (hasBillingUrl) "Open billing" else "Check again",
                primaryAction = if (hasBillingUrl) {
                    SetupProblemActionKind.OPEN_BILLING_URL
                } else {
                    SetupProblemActionKind.CHECK_AGAIN
                },
                secondaryActionLabel = if (hasBillingUrl) "Check again" else "Use another AI",
                secondaryAction = if (hasBillingUrl) {
                    SetupProblemActionKind.CHECK_AGAIN
                } else {
                    SetupProblemActionKind.USE_ANOTHER_AI
                },
            )
        }
        "busy" -> SetupProblemPresentation(
            problemCode = "busy",
            title = "$providerName is busy right now",
            body = "Wait a moment and try again.",
            primaryActionLabel = "Check again",
            primaryAction = SetupProblemActionKind.CHECK_AGAIN,
        )
        "unreachable" -> SetupProblemPresentation(
            problemCode = "unreachable",
            title = "Aura can't reach $providerName. Check the internet connection of the computer running Aura.",
            body = "Make sure the computer running Aura is online, then try again.",
            primaryActionLabel = "Check again",
            primaryAction = SetupProblemActionKind.CHECK_AGAIN,
        )
        "bad_address" -> SetupProblemPresentation(
            problemCode = "bad_address",
            title = "There is no AI service at this address",
            body = "Check the address and try again.",
            primaryActionLabel = "Change the address",
            primaryAction = SetupProblemActionKind.CHANGE_ADDRESS,
        )
        "address_not_allowed" -> SetupProblemPresentation(
            problemCode = "address_not_allowed",
            title = "Aura can't use this address. It works with https addresses, and with addresses that start with 192.168, 10 or 172.16 to 172.31.",
            body = "Update the address, then try again.",
            primaryActionLabel = "Change the address",
            primaryAction = SetupProblemActionKind.CHANGE_ADDRESS,
        )
        "local_not_running" -> SetupProblemPresentation(
            problemCode = "local_not_running",
            title = "Ollama isn't running",
            body = "It is installed on your computer, but not started. Open Ollama, Aura will notice by itself.",
            primaryActionLabel = "Check again",
            primaryAction = SetupProblemActionKind.CHECK_AGAIN,
            secondaryActionLabel = "Use another AI",
            secondaryAction = SetupProblemActionKind.USE_ANOTHER_AI,
        )
        "local_no_model" -> SetupProblemPresentation(
            problemCode = "local_no_model",
            title = "Ollama has no model yet",
            body = "Download a model in Ollama, then come back here.",
            primaryActionLabel = "Show me how",
            primaryAction = SetupProblemActionKind.OPEN_OLLAMA_LIBRARY,
            secondaryActionLabel = "Use another AI",
            secondaryAction = SetupProblemActionKind.USE_ANOTHER_AI,
        )
        "model_missing" -> SetupProblemPresentation(
            problemCode = "model_missing",
            title = "$providerName doesn't know this model",
            body = "Pick another model or check the model name.",
            primaryActionLabel = "Pick another model",
            primaryAction = SetupProblemActionKind.PICK_ANOTHER_MODEL,
        )
        "no_tools" -> SetupProblemPresentation(
            problemCode = "no_tools",
            title = "This model can chat, but can't do tasks",
            body = "It can't search, open files, or use apps, so it isn't enough for Aura.",
            primaryActionLabel = "Pick another model",
            primaryAction = SetupProblemActionKind.PICK_ANOTHER_MODEL,
            secondaryActionLabel = "Use another AI",
            secondaryAction = SetupProblemActionKind.USE_ANOTHER_AI,
        )
        "little_room" -> {
            val canGiveMoreRoom = response.canGiveMoreRoom != false
            SetupProblemPresentation(
                problemCode = "little_room",
                title = "This model would forget quickly",
                body = "Ollama lets it remember about 3,000 words, Aura needs at least 12,000. Aura can make a copy with more room. Your own model stays as it is.",
                primaryActionLabel = if (canGiveMoreRoom) "Give it more room" else "Pick another model",
                primaryAction = if (canGiveMoreRoom) {
                    SetupProblemActionKind.GIVE_MORE_ROOM
                } else {
                    SetupProblemActionKind.PICK_ANOTHER_MODEL
                },
                secondaryActionLabel = if (canGiveMoreRoom) "Pick another model" else "Use another AI",
                secondaryAction = if (canGiveMoreRoom) {
                    SetupProblemActionKind.PICK_ANOTHER_MODEL
                } else {
                    SetupProblemActionKind.USE_ANOTHER_AI
                },
            )
        }
        "no_answer" -> SetupProblemPresentation(
            problemCode = "no_answer",
            title = "$cleanModel didn't answer in time",
            body = "Try again, or pick a faster model.",
            primaryActionLabel = "Check again",
            primaryAction = SetupProblemActionKind.CHECK_AGAIN,
            secondaryActionLabel = "Pick another model",
            secondaryAction = SetupProblemActionKind.PICK_ANOTHER_MODEL,
        )
        else -> SetupProblemPresentation(
            problemCode = response.problem.trim().lowercase().ifBlank { "provider_error" },
            title = "$providerName answered with an error",
            body = "Try again, or choose another AI.",
            primaryActionLabel = "Check again",
            primaryAction = SetupProblemActionKind.CHECK_AGAIN,
            secondaryActionLabel = "Use another AI",
            secondaryAction = SetupProblemActionKind.USE_ANOTHER_AI,
            technicalDetails = response.providerMessage.trim().ifBlank { null },
        )
    }
}

fun formatLocalAiRowSubtitle(
    loading: Boolean,
    localState: String,
    modelCount: Int,
): String = when {
    loading -> "Looking for an AI on your computer"
    localState.equals("running", ignoreCase = true) -> {
        val countLabel = if (modelCount == 1) "1 model found" else "$modelCount models found"
        "Ollama is running, $countLabel. Free and private"
    }
    localState.equals("installed", ignoreCase = true) -> "Ollama is installed, not running yet"
    else -> "Free and private with Ollama"
}

fun formatSetupFirstReply(firstReplyMs: Long): String {
    if (firstReplyMs <= 0L) return "Answered right away"
    if (firstReplyMs < 100L) return "First reply in 0.1 seconds"
    val tenths = ((firstReplyMs + 50L) / 100L)
    val whole = tenths / 10L
    val frac = tenths % 10L
    return "First reply in $whole.$frac seconds"
}

fun formatSetupTimeZoneLabel(timeZoneId: String, localTimeFormatted: String): String {
    val cleanZone = timeZoneId.trim().ifBlank { "UTC" }
    val city = cleanZone.substringAfterLast('/').replace('_', ' ')
    val timePart = localTimeFormatted.trim()
    val zoneLabel = if (city.equals("UTC", ignoreCase = true)) "UTC" else "$city time"
    return if (timePart.isNotEmpty()) "$zoneLabel, $timePart now" else zoneLabel
}

fun applyLocalAiResponse(
    current: SetupWizardUiState,
    response: AiLocalResponse,
): SetupWizardUiState {
    val isRunning = response.state.equals("running", ignoreCase = true)
    val shouldDefaultOllama = !current.userPickedProvider &&
        current.selectedProvider == null &&
        isRunning &&
        response.recommended.isNotBlank()
    val priorProblem = current.checkResult?.problem?.trim()?.lowercase().orEmpty()
    val shouldClearStaleLocalProblem = isRunning && (
        priorProblem == "local_not_running" ||
            (priorProblem == "local_no_model" && response.models.isNotEmpty())
        )
    val nextModelId = when {
        shouldDefaultOllama -> response.recommended
        isRunning &&
            current.selectedProvider == SetupProviderOption.OLLAMA &&
            current.selectedModelId.isBlank() &&
            response.recommended.isNotBlank() -> response.recommended
        else -> current.selectedModelId
    }
    return current.copy(
        localAiLoading = false,
        localAiState = response.state,
        localAiRecommended = response.recommended,
        localAiModels = response.models,
        selectedProvider = if (shouldDefaultOllama) SetupProviderOption.OLLAMA else current.selectedProvider,
        selectedModelId = nextModelId,
        checkResult = if (shouldClearStaleLocalProblem) null else current.checkResult,
    )
}

fun buildSetupTimeZoneOptions(
    selectedTimeZone: String,
    defaultTimeZone: String = ClientRuntimeInfo.defaultTimeZoneId,
    availableTimeZones: List<String> = ClientRuntimeInfo.availableTimeZoneIds,
): List<String> {
    val ordered = LinkedHashSet<String>()
    val cleanDefault = defaultTimeZone.trim()
    val cleanSelected = selectedTimeZone.trim()
    if (cleanDefault.isNotEmpty()) ordered.add(cleanDefault)
    if (cleanSelected.isNotEmpty()) ordered.add(cleanSelected)
    COMMON_SETUP_TIMEZONES.forEach { ordered.add(it) }
    availableTimeZones.forEach { tz ->
        val clean = tz.trim()
        if (clean.isNotEmpty()) ordered.add(clean)
    }
    return ordered.toList()
}

fun sanitizeSetupReply(raw: String): String =
    raw.trim().take(SETUP_REPLY_MAX_CHARS)

val COMMON_SETUP_TIMEZONES: List<String> = listOf(
    "Asia/Jakarta",
    "Asia/Makassar",
    "Asia/Jayapura",
    "Asia/Singapore",
    "Asia/Tokyo",
    "Asia/Seoul",
    "Asia/Kolkata",
    "Asia/Dubai",
    "Australia/Sydney",
    "Europe/London",
    "Europe/Berlin",
    "Europe/Paris",
    "Europe/Amsterdam",
    "America/New_York",
    "America/Chicago",
    "America/Denver",
    "America/Los_Angeles",
    "America/Toronto",
    "America/Sao_Paulo",
    "Pacific/Auckland",
    "UTC",
)
