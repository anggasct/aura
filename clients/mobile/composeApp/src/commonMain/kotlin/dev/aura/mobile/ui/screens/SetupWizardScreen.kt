package dev.aura.mobile.ui.screens

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.ime
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.union
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.focus.onFocusChanged
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.text.input.VisualTransformation
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.aura.mobile.domain.LlmProviderPreset
import dev.aura.mobile.protocol.DiscoveredModel
import dev.aura.mobile.ui.components.AuraActionButton
import dev.aura.mobile.ui.components.AuraButtonVariant
import dev.aura.mobile.ui.components.AuraPillChip
import dev.aura.mobile.ui.components.AuraSegmentOption
import dev.aura.mobile.ui.components.AuraSegmentedControl
import dev.aura.mobile.ui.components.AuraTextField
import dev.aura.mobile.ui.components.AuraTopBar
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.ConfigControlPhase
import dev.aura.mobile.ui.state.MIN_SETUP_BUDGET_TOKENS
import dev.aura.mobile.ui.state.ModelDiscoveryHelpers
import dev.aura.mobile.ui.state.SetupCapabilityPreset
import dev.aura.mobile.ui.state.SetupWizardStep
import dev.aura.mobile.ui.state.SetupWizardUiState
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.LocalAuraColors
import dev.aura.mobile.ui.theme.LocalAuraMonoFont

@Immutable
data class SetupWizardCallbacks(
    val onBack: () -> Unit,
    val onOpenQrScanner: () -> Unit,
    val onUpdateSetupUri: (String) -> Unit,
    val onUpdateDeviceName: (String) -> Unit,
    val onClaimDevice: () -> Unit,
    val onSelectProvider: (LlmProviderPreset) -> Unit,
    val onSelectDiscoveredModel: (DiscoveredModel) -> Unit = {},
    val onToggleCustomModelFallback: (Boolean) -> Unit = {},
    val onUpdateModelQuery: (String) -> Unit = {},
    val onUpdateModelId: (String) -> Unit,
    val onUpdateBaseUrl: (String) -> Unit,
    val onUpdateApiKey: (String) -> Unit,
    val onTestProviderConnection: () -> Unit,
    val onSaveProviderAndContinue: () -> Unit,
    val onUpdatePersonaName: (String) -> Unit,
    val onUpdateInlineSoul: (String) -> Unit,
    val onUpdateBudgetTokens: (String) -> Unit,
    val onSelectSafetyPreset: (String) -> Unit,
    val onSelectCapabilityPreset: (SetupCapabilityPreset) -> Unit = {},
    val onToggleCapability: (String) -> Unit = {},
    val onContinueToChannels: () -> Unit,
    val onSelectOptionalChannel: (String) -> Unit,
    val onUpdateOptionalChannelToken: (String) -> Unit,
    val onFinishSetup: (skipChannel: Boolean) -> Unit,
    val onEnterApp: () -> Unit,
)

@OptIn(ExperimentalLayoutApi::class)
@Composable
fun SetupWizardScreen(
    state: SetupWizardUiState,
    callbacks: SetupWizardCallbacks,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current

    Column(
        modifier = Modifier
            .fillMaxSize()
            .background(c.bg)
            .windowInsetsPadding(WindowInsets.ime.union(WindowInsets.navigationBars)),
    ) {
        AuraTopBar(
            title = "Zero-YAML Setup",
            subtitle = "Step ${state.step.stepNumber} of 4 · ${state.step.title}",
            onNavigateBack = callbacks.onBack,
            showBottomDivider = false,
        )

        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 18.dp, vertical = 6.dp),
            horizontalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            for (i in 1..4) {
                val active = state.step.stepNumber >= i
                Box(
                    modifier = Modifier
                        .weight(1f)
                        .height(3.dp)
                        .clip(CircleShape)
                        .background(if (active) c.primaryBg else c.hairlineStrong),
                )
            }
        }
        HorizontalDivider(color = c.hairline)

        if (state.phase != ConfigControlPhase.IDLE) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .background(c.surface)
                    .padding(horizontal = 18.dp, vertical = 10.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                Icon(AuraIcons.Activity, contentDescription = null, tint = c.ink2, modifier = Modifier.size(16.dp))
                Text(state.phase.label, style = MaterialTheme.typography.labelMedium, color = c.ink2)
            }
            HorizontalDivider(color = c.hairline)
        }

        Column(
            modifier = Modifier
                .weight(1f)
                .verticalScroll(rememberScrollState())
                .padding(horizontal = 18.dp, vertical = 18.dp),
            verticalArrangement = Arrangement.spacedBy(16.dp),
        ) {
            if (!state.error.isNullOrBlank()) {
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(AuraRadius.Md))
                        .background(c.dangerBg)
                        .border(1.dp, c.danger.copy(alpha = 0.35f), RoundedCornerShape(AuraRadius.Md))
                        .padding(14.dp),
                    horizontalArrangement = Arrangement.spacedBy(10.dp),
                    verticalAlignment = Alignment.Top,
                ) {
                    Icon(AuraIcons.AlertTriangle, contentDescription = null, tint = c.danger, modifier = Modifier.size(18.dp))
                    Text(state.error, style = MaterialTheme.typography.bodyMedium, color = c.danger)
                }
            }

            when (state.step) {
                SetupWizardStep.CLAIM_DEVICE -> {
                    WizardSectionCard(
                        title = "Claim Your Aura Server",
                        subtitle = "Scan the terminal QR code or paste the single-use aura://setup URI printed by aura server.",
                    ) {
                        WizardTextField(
                            label = "SETUP URI",
                            value = state.setupUriInput,
                            onValueChange = callbacks.onUpdateSetupUri,
                            placeholder = "aura://setup?url=http://127.0.0.1:8285&fp=sha256:...&token=...",
                            useMono = true,
                        )
                        WizardTextField(
                            label = "DEVICE NAME",
                            value = state.deviceName,
                            onValueChange = callbacks.onUpdateDeviceName,
                            placeholder = "Owner Phone",
                        )
                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            horizontalArrangement = Arrangement.spacedBy(10.dp),
                        ) {
                            AuraActionButton(
                                label = "Scan QR",
                                leadingIcon = AuraIcons.Camera,
                                fullWidth = true,
                                onClick = callbacks.onOpenQrScanner,
                                modifier = Modifier.weight(1f),
                            )
                            AuraActionButton(
                                label = "Claim & Pair",
                                variant = AuraButtonVariant.Primary,
                                fullWidth = true,
                                enabled = state.setupUriInput.isNotBlank() && state.phase == ConfigControlPhase.IDLE,
                                onClick = callbacks.onClaimDevice,
                                modifier = Modifier.weight(1.4f),
                            )
                        }
                    }
                }

                SetupWizardStep.LLM_PROVIDER -> {
                    WizardSectionCard(
                        title = "Connect First LLM Provider",
                        subtitle = "API keys are encrypted in vault:// and never written to aura.yaml.",
                    ) {
                        if (state.serverFingerprint.isNotBlank()) {
                            Row(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .clip(RoundedCornerShape(AuraRadius.Sm))
                                    .background(c.surface2)
                                    .padding(horizontal = 12.dp, vertical = 8.dp),
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(8.dp),
                            ) {
                                Icon(AuraIcons.Shield, contentDescription = null, tint = c.ok, modifier = Modifier.size(15.dp))
                                Text(
                                    text = state.serverFingerprint.take(28) + "…",
                                    style = TextStyle(fontFamily = mono, fontSize = 11.5.sp, color = c.ink2),
                                )
                            }
                        }

                        FlowRow(
                            horizontalArrangement = Arrangement.spacedBy(8.dp),
                            verticalArrangement = Arrangement.spacedBy(2.dp),
                        ) {
                            LlmProviderPreset.ALL.forEach { preset ->
                                AuraPillChip(
                                    label = preset.label,
                                    selected = state.selectedProvider.id == preset.id,
                                    onClick = { callbacks.onSelectProvider(preset) },
                                )
                            }
                        }

                        WizardTextField(
                            label = "BASE URL",
                            value = state.baseUrl,
                            onValueChange = callbacks.onUpdateBaseUrl,
                            placeholder = state.selectedProvider.defaultBaseUrl,
                            useMono = true,
                        )
                        if (state.selectedProvider.requiresApiKey) {
                            WizardTextField(
                                label = "API KEY (STORED AS vault://${state.selectedProvider.secretName})",
                                value = state.apiKey,
                                onValueChange = callbacks.onUpdateApiKey,
                                placeholder = "sk-...",
                                useMono = true,
                                isSecret = true,
                            )
                        }

                        state.connectionTest?.let { res ->
                            Row(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .clip(RoundedCornerShape(AuraRadius.Sm))
                                    .background(if (res.ok) c.surface2 else c.dangerBg)
                                    .padding(12.dp),
                                horizontalArrangement = Arrangement.SpaceBetween,
                                verticalAlignment = Alignment.CenterVertically,
                            ) {
                                Text(
                                    if (res.ok) {
                                        val countNote = if (res.discoveredModels.isNotEmpty()) {
                                            " · ${res.discoveredModels.size} models discovered"
                                        } else {
                                            ""
                                        }
                                        "Connected (${res.status})$countNote"
                                    } else {
                                        res.message ?: "Probe failed"
                                    },
                                    style = MaterialTheme.typography.labelMedium,
                                    color = if (res.ok) c.ok else c.danger,
                                )
                                Text(
                                    "${res.latencyMs}ms",
                                    style = TextStyle(fontFamily = mono, fontSize = 11.5.sp, color = c.ink3),
                                )
                            }
                        }

                        if (state.discoveredModels.isNotEmpty()) {
                            val filtered = remember(state.discoveredModels, state.modelQuery) {
                                ModelDiscoveryHelpers.filterModels(state.discoveredModels, state.modelQuery)
                            }
                            if (state.discoveredModels.size > 5) {
                                WizardTextField(
                                    label = "SEARCH DISCOVERED MODELS",
                                    value = state.modelQuery,
                                    onValueChange = callbacks.onUpdateModelQuery,
                                    placeholder = "Filter models…",
                                    useMono = true,
                                )
                            }
                            Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                                filtered.take(12).forEach { model ->
                                    val selected = state.modelId == model.id
                                    Row(
                                        modifier = Modifier
                                            .fillMaxWidth()
                                            .clip(RoundedCornerShape(AuraRadius.Sm))
                                            .background(if (selected) c.surface2 else c.bg)
                                            .border(
                                                if (selected) 1.5.dp else 1.dp,
                                                if (selected) c.ok else c.hairline,
                                                RoundedCornerShape(AuraRadius.Sm),
                                            )
                                            .clickable(role = Role.Button) { callbacks.onSelectDiscoveredModel(model) }
                                            .padding(horizontal = 12.dp, vertical = 10.dp),
                                        horizontalArrangement = Arrangement.SpaceBetween,
                                        verticalAlignment = Alignment.CenterVertically,
                                    ) {
                                        Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                                            Text(
                                                model.displayName?.takeIf { it.isNotBlank() } ?: model.id,
                                                style = MaterialTheme.typography.titleSmall,
                                                color = c.ink,
                                            )
                                            val caps = buildList {
                                                ModelDiscoveryHelpers.formatContextTokensBadge(model.contextTokens)?.let(::add)
                                                if (model.capabilities?.vision == true) add("Vision")
                                                if (model.capabilities?.tools == true) add("Tools")
                                                if (model.capabilities?.reasoning == true) add("Reasoning")
                                            }.joinToString(" · ")
                                            if (caps.isNotBlank()) {
                                                Text(caps, style = TextStyle(fontFamily = mono, fontSize = 11.sp, color = c.ink3))
                                            }
                                        }
                                        AuraPillChip(
                                            label = if (selected) "Primary" else "Select",
                                            compact = true,
                                            selected = selected,
                                            accentColor = c.ok,
                                            onClick = { callbacks.onSelectDiscoveredModel(model) },
                                        )
                                    }
                                }
                            }
                            AuraPillChip(
                                label = if (state.showCustomModelFallback) "Hide Custom Model ID" else "+ Custom Model ID…",
                                compact = true,
                                onClick = { callbacks.onToggleCustomModelFallback(!state.showCustomModelFallback) },
                            )
                        }

                        if (state.showCustomModelFallback || !state.discoverySupported || (state.connectionTest != null && state.discoveredModels.isEmpty())) {
                            if (!state.discoveryNote.isNullOrBlank()) {
                                Text(state.discoveryNote, style = MaterialTheme.typography.bodySmall, color = c.ink3)
                            }
                            WizardTextField(
                                label = "CUSTOM MODEL ID",
                                value = state.modelId,
                                onValueChange = callbacks.onUpdateModelId,
                                placeholder = state.selectedProvider.defaultModel,
                                useMono = true,
                            )
                        }

                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            horizontalArrangement = Arrangement.spacedBy(10.dp),
                        ) {
                            AuraActionButton(
                                label = "Connect & Discover",
                                leadingIcon = AuraIcons.Plug,
                                fullWidth = true,
                                onClick = callbacks.onTestProviderConnection,
                                modifier = Modifier.weight(1f),
                            )
                            AuraActionButton(
                                label = "Continue",
                                variant = AuraButtonVariant.Primary,
                                fullWidth = true,
                                enabled = state.modelId.isNotBlank() && state.phase == ConfigControlPhase.IDLE,
                                onClick = callbacks.onSaveProviderAndContinue,
                                modifier = Modifier.weight(1f),
                            )
                        }
                    }
                }

                SetupWizardStep.PERSONA_SAFETY -> {
                    WizardSectionCard(
                        title = "Persona & Safety Preset",
                        subtitle = "Configure Aura's inline DB-stored soul, token budget, and default approval posture.",
                    ) {
                        WizardTextField(
                            label = "PERSONA NAME",
                            value = state.personaName,
                            onValueChange = callbacks.onUpdatePersonaName,
                            placeholder = "Aura",
                        )
                        WizardTextField(
                            label = "INLINE SOUL / INSTRUCTIONS",
                            value = state.inlineSoul,
                            onValueChange = callbacks.onUpdateInlineSoul,
                            placeholder = "Describe Aura's voice, boundaries, and priorities…",
                            minLines = 3,
                        )
                        var budgetHadFocus by remember { mutableStateOf(false) }
                        val budgetError = state.budgetTokensValidationError
                        WizardTextField(
                            label = "DEFAULT BUDGET TOKENS",
                            value = state.budgetTokensDraft,
                            onValueChange = callbacks.onUpdateBudgetTokens,
                            placeholder = "32000",
                            useMono = true,
                            isError = budgetError != null,
                            keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Number),
                            modifier = Modifier.onFocusChanged { focusState ->
                                if (budgetHadFocus && !focusState.isFocused) {
                                    val parsed = state.budgetTokensDraft.toIntOrNull()
                                    if (parsed != null && parsed >= MIN_SETUP_BUDGET_TOKENS) {
                                        val normalized = parsed.toString()
                                        if (normalized != state.budgetTokensDraft) {
                                            callbacks.onUpdateBudgetTokens(normalized)
                                        }
                                    }
                                }
                                budgetHadFocus = focusState.isFocused
                            },
                        )
                        if (budgetError != null) {
                            Text(
                                text = budgetError,
                                style = MaterialTheme.typography.labelSmall,
                                color = c.danger,
                            )
                        }

                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            horizontalArrangement = Arrangement.spacedBy(10.dp),
                        ) {
                            SafetyPresetCard(
                                title = "Auto Safe",
                                subtitle = "Fast read-only tools; biometric confirm on writes",
                                selected = state.safetyPreset == "auto_safe",
                                onClick = { callbacks.onSelectSafetyPreset("auto_safe") },
                                modifier = Modifier.weight(1f),
                            )
                            SafetyPresetCard(
                                title = "Strict",
                                subtitle = "Explicit approval required for every tool action",
                                selected = state.safetyPreset == "strict",
                                onClick = { callbacks.onSelectSafetyPreset("strict") },
                                modifier = Modifier.weight(1f),
                            )
                        }

                        SetupCapabilitiesPicker(
                            enabledCapabilities = state.enabledCapabilities,
                            onSelectPreset = callbacks.onSelectCapabilityPreset,
                            onToggleCapability = callbacks.onToggleCapability,
                        )

                        AuraActionButton(
                            label = "Continue to Channels",
                            variant = AuraButtonVariant.Primary,
                            fullWidth = true,
                            enabled = state.personaName.isNotBlank() && state.isBudgetTokensValid && state.phase == ConfigControlPhase.IDLE,
                            onClick = callbacks.onContinueToChannels,
                        )
                    }
                }

                SetupWizardStep.OPTIONAL_CHANNELS -> {
                    WizardSectionCard(
                        title = "Optional Messaging Channel",
                        subtitle = "Connect Telegram or Discord now via vault://, or finish immediately and add channels later.",
                    ) {
                        AuraSegmentedControl(
                            options = listOf(
                                AuraSegmentOption("", "Skip"),
                                AuraSegmentOption("telegram", "Telegram"),
                                AuraSegmentOption("discord", "Discord"),
                            ),
                            selected = state.optionalChannelKind,
                            onSelect = callbacks.onSelectOptionalChannel,
                        )

                        if (state.optionalChannelKind.isNotBlank()) {
                            WizardTextField(
                                label = "${state.optionalChannelKind.uppercase()} BOT TOKEN (vault://)",
                                value = state.optionalChannelToken,
                                onValueChange = callbacks.onUpdateOptionalChannelToken,
                                placeholder = "Paste bot token…",
                                useMono = true,
                                isSecret = true,
                            )
                        }

                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            horizontalArrangement = Arrangement.spacedBy(10.dp),
                        ) {
                            AuraActionButton(
                                label = "Skip & Finish",
                                leadingIcon = AuraIcons.Check,
                                fullWidth = true,
                                onClick = { callbacks.onFinishSetup(true) },
                                modifier = Modifier.weight(1f),
                            )
                            AuraActionButton(
                                label = "Commit Rev #1",
                                variant = AuraButtonVariant.Primary,
                                fullWidth = true,
                                enabled = state.phase == ConfigControlPhase.IDLE,
                                onClick = { callbacks.onFinishSetup(state.optionalChannelKind.isBlank()) },
                                modifier = Modifier.weight(1.3f),
                            )
                        }
                    }
                }

                SetupWizardStep.COMPLETE -> {
                    val readySubtitle = when {
                        state.restarting -> "Setup is locked. Aura is restarting now to activate your selected capabilities and will reconnect automatically."
                        state.restartPending -> "Setup is locked (rev #${state.committedRevision}). Restart your Aura server so newly enabled capabilities become active."
                        else -> "Setup Mode is now permanently locked. Configuration revision #${state.committedRevision} is active."
                    }
                    WizardSectionCard(
                        title = "Aura Is Ready",
                        subtitle = readySubtitle,
                    ) {
                        Row(
                            modifier = Modifier
                                .fillMaxWidth()
                                .clip(RoundedCornerShape(AuraRadius.Sm))
                                .background(c.surface2)
                                .padding(14.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(10.dp),
                        ) {
                            Icon(AuraIcons.Check, contentDescription = null, tint = c.ok, modifier = Modifier.size(20.dp))
                            Text(
                                "rev #${state.committedRevision} · owner device ${state.claimedDeviceId}",
                                style = TextStyle(fontFamily = mono, fontSize = 12.sp, color = c.ink),
                            )
                        }
                        AuraActionButton(
                            label = "Start Chatting",
                            variant = AuraButtonVariant.Primary,
                            fullWidth = true,
                            onClick = callbacks.onEnterApp,
                        )
                    }
                }
            }
        }
    }
}

@Composable
private fun WizardSectionCard(
    title: String,
    subtitle: String,
    content: @Composable () -> Unit,
) {
    val c = LocalAuraColors.current
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Lg))
            .background(c.surface)
            .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Lg))
            .padding(18.dp),
        verticalArrangement = Arrangement.spacedBy(14.dp),
    ) {
        Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
            Text(title, style = MaterialTheme.typography.headlineSmall, color = c.ink)
            Text(subtitle, style = MaterialTheme.typography.bodyMedium, color = c.ink2)
        }
        content()
    }
}

@Composable
private fun SafetyPresetCard(
    title: String,
    subtitle: String,
    selected: Boolean,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val c = LocalAuraColors.current
    Column(
        modifier = modifier
            .heightIn(min = 84.dp)
            .clip(RoundedCornerShape(AuraRadius.Md))
            .background(if (selected) c.surface2 else c.bg)
            .border(1.dp, if (selected) c.primaryBg else c.hairline, RoundedCornerShape(AuraRadius.Md))
            .clickable(role = Role.RadioButton, onClick = onClick)
            .padding(12.dp),
        verticalArrangement = Arrangement.spacedBy(4.dp),
    ) {
        Text(title, style = MaterialTheme.typography.titleMedium, color = c.ink)
        Text(subtitle, style = MaterialTheme.typography.labelMedium, color = c.ink2)
    }
}

@Composable
internal fun WizardTextField(
    label: String,
    value: String,
    onValueChange: (String) -> Unit,
    placeholder: String,
    useMono: Boolean = false,
    isSecret: Boolean = false,
    minLines: Int = 1,
    isError: Boolean = false,
    keyboardOptions: KeyboardOptions = KeyboardOptions.Default,
    modifier: Modifier = Modifier,
) {
    AuraTextField(
        value = value,
        onValueChange = onValueChange,
        modifier = modifier,
        label = label,
        placeholder = placeholder,
        singleLine = minLines == 1,
        minLines = minLines,
        maxLines = if (minLines == 1) 1 else (minLines + 4),
        isError = isError,
        monospace = useMono,
        containerColor = LocalAuraColors.current.bg,
        keyboardOptions = keyboardOptions,
        visualTransformation = if (isSecret) PasswordVisualTransformation() else VisualTransformation.None,
    )
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun SetupCapabilitiesPicker(
    enabledCapabilities: Set<String>,
    onSelectPreset: (SetupCapabilityPreset) -> Unit,
    onToggleCapability: (String) -> Unit,
) {
    val c = LocalAuraColors.current
    Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
        Text(
            text = "WHAT CAN AURA DO?",
            style = MaterialTheme.typography.labelSmall,
            color = c.ink3,
        )
        Text(
            text = "Choose safe capabilities now so Web Search and file tools work right away. You can adjust them anytime in Security & Reviewer.",
            style = MaterialTheme.typography.bodySmall,
            color = c.ink2,
        )
        FlowRow(
            horizontalArrangement = Arrangement.spacedBy(8.dp),
            verticalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            SetupCapabilityPreset.entries.forEach { preset ->
                AuraPillChip(
                    label = preset.label,
                    selected = enabledCapabilities == preset.capabilities,
                    onClick = { onSelectPreset(preset) },
                )
            }
        }
        FlowRow(
            horizontalArrangement = Arrangement.spacedBy(6.dp),
            verticalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            listOf(
                "provider-search" to "Web Search",
                "public-web" to "Web Reading",
                "workspace-read" to "Read Files",
                "workspace-write" to "Edit Files",
                "exec-linux" to "Run Commands",
            ).forEach { (id, label) ->
                AuraPillChip(
                    label = label,
                    compact = true,
                    selected = id in enabledCapabilities,
                    onClick = { onToggleCapability(id) },
                )
            }
        }
    }
}
