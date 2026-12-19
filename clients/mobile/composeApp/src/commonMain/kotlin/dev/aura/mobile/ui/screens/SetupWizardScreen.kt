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
import androidx.compose.foundation.layout.sizeIn
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.union
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.text.input.VisualTransformation
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.aura.mobile.domain.LlmProviderPreset
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.ConfigControlPhase
import dev.aura.mobile.ui.state.SetupWizardStep
import dev.aura.mobile.ui.state.SetupWizardUiState
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.LocalAuraColors
import dev.aura.mobile.ui.theme.LocalAuraMonoFont

@OptIn(ExperimentalLayoutApi::class)
@Composable
fun SetupWizardScreen(
    state: SetupWizardUiState,
    onBack: () -> Unit,
    onOpenQrScanner: () -> Unit,
    onUpdateSetupUri: (String) -> Unit,
    onUpdateDeviceName: (String) -> Unit,
    onClaimDevice: () -> Unit,
    onSelectProvider: (LlmProviderPreset) -> Unit,
    onUpdateModelId: (String) -> Unit,
    onUpdateBaseUrl: (String) -> Unit,
    onUpdateApiKey: (String) -> Unit,
    onTestProviderConnection: () -> Unit,
    onSaveProviderAndContinue: () -> Unit,
    onUpdatePersonaName: (String) -> Unit,
    onUpdateInlineSoul: (String) -> Unit,
    onUpdateBudgetTokens: (Int) -> Unit,
    onSelectSafetyPreset: (String) -> Unit,
    onContinueToChannels: () -> Unit,
    onSelectOptionalChannel: (String) -> Unit,
    onUpdateOptionalChannelToken: (String) -> Unit,
    onFinishSetup: (skipChannel: Boolean) -> Unit,
    onEnterApp: () -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current

    Column(
        modifier = Modifier
            .fillMaxSize()
            .background(c.bg)
            .statusBarsPadding()
            .windowInsetsPadding(WindowInsets.ime.union(WindowInsets.navigationBars)),
    ) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .height(56.dp)
                .padding(horizontal = 8.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            IconButton(onClick = onBack, modifier = Modifier.size(48.dp)) {
                Icon(AuraIcons.ChevronLeft, contentDescription = "Back", tint = c.ink2, modifier = Modifier.size(20.dp))
            }
            Column(horizontalAlignment = Alignment.CenterHorizontally) {
                Text("Zero-YAML Setup", style = MaterialTheme.typography.titleMedium, color = c.ink)
                Text(
                    "Step ${state.step.stepNumber} of 4 · ${state.step.title}",
                    style = MaterialTheme.typography.labelMedium,
                    color = c.ink3,
                )
            }
            Spacer(modifier = Modifier.width(48.dp))
        }

        // Minimal 4-segment progress track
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
                            onValueChange = onUpdateSetupUri,
                            placeholder = "aura://setup?url=http://127.0.0.1:8285&fp=sha256:...&token=...",
                            useMono = true,
                        )
                        WizardTextField(
                            label = "DEVICE NAME",
                            value = state.deviceName,
                            onValueChange = onUpdateDeviceName,
                            placeholder = "Owner Phone",
                        )
                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            horizontalArrangement = Arrangement.spacedBy(10.dp),
                        ) {
                            WizardSecondaryButton(
                                label = "Scan QR",
                                icon = AuraIcons.Camera,
                                onClick = onOpenQrScanner,
                                modifier = Modifier.weight(1f),
                            )
                            WizardPrimaryButton(
                                label = "Claim & Pair",
                                enabled = state.setupUriInput.isNotBlank() && state.phase == ConfigControlPhase.IDLE,
                                onClick = onClaimDevice,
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
                            verticalArrangement = Arrangement.spacedBy(8.dp),
                        ) {
                            LlmProviderPreset.ALL.forEach { preset ->
                                val selected = state.selectedProvider.id == preset.id
                                Box(
                                    modifier = Modifier
                                        .heightIn(min = 48.dp)
                                        .clip(RoundedCornerShape(AuraRadius.Sm))
                                        .background(if (selected) c.primaryBg else c.surface2)
                                        .border(1.dp, if (selected) c.primaryBg else c.hairline, RoundedCornerShape(AuraRadius.Sm))
                                        .clickable(role = Role.RadioButton) { onSelectProvider(preset) }
                                        .padding(horizontal = 14.dp, vertical = 12.dp),
                                    contentAlignment = Alignment.Center,
                                ) {
                                    Text(
                                        preset.label,
                                        style = MaterialTheme.typography.labelMedium,
                                        color = if (selected) c.primaryFg else c.ink,
                                    )
                                }
                            }
                        }

                        WizardTextField(
                            label = "MODEL ID",
                            value = state.modelId,
                            onValueChange = onUpdateModelId,
                            placeholder = state.selectedProvider.defaultModel,
                            useMono = true,
                        )
                        WizardTextField(
                            label = "BASE URL",
                            value = state.baseUrl,
                            onValueChange = onUpdateBaseUrl,
                            placeholder = state.selectedProvider.defaultBaseUrl,
                            useMono = true,
                        )
                        if (state.selectedProvider.requiresApiKey) {
                            WizardTextField(
                                label = "API KEY (STORED AS vault://${state.selectedProvider.secretName})",
                                value = state.apiKey,
                                onValueChange = onUpdateApiKey,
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
                                    if (res.ok) "Connection verified (${res.status})" else (res.message ?: "Probe failed"),
                                    style = MaterialTheme.typography.labelMedium,
                                    color = if (res.ok) c.ok else c.danger,
                                )
                                Text(
                                    "${res.latencyMs}ms",
                                    style = TextStyle(fontFamily = mono, fontSize = 11.5.sp, color = c.ink3),
                                )
                            }
                        }

                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            horizontalArrangement = Arrangement.spacedBy(10.dp),
                        ) {
                            WizardSecondaryButton(
                                label = "Test Connection",
                                icon = AuraIcons.Plug,
                                onClick = onTestProviderConnection,
                                modifier = Modifier.weight(1f),
                            )
                            WizardPrimaryButton(
                                label = "Continue",
                                enabled = state.modelId.isNotBlank() && state.phase == ConfigControlPhase.IDLE,
                                onClick = onSaveProviderAndContinue,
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
                            onValueChange = onUpdatePersonaName,
                            placeholder = "Aura",
                        )
                        WizardTextField(
                            label = "INLINE SOUL / INSTRUCTIONS",
                            value = state.inlineSoul,
                            onValueChange = onUpdateInlineSoul,
                            placeholder = "Describe Aura's voice, boundaries, and priorities…",
                            minLines = 3,
                        )
                        WizardTextField(
                            label = "DEFAULT BUDGET TOKENS",
                            value = state.defaultBudgetTokens.toString(),
                            onValueChange = { raw ->
                                raw.filter(Char::isDigit).toIntOrNull()?.let(onUpdateBudgetTokens)
                            },
                            placeholder = "32000",
                            useMono = true,
                        )

                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            horizontalArrangement = Arrangement.spacedBy(10.dp),
                        ) {
                            SafetyPresetCard(
                                title = "Auto Safe",
                                subtitle = "Fast read-only tools; biometric confirm on writes",
                                selected = state.safetyPreset == "auto_safe",
                                onClick = { onSelectSafetyPreset("auto_safe") },
                                modifier = Modifier.weight(1f),
                            )
                            SafetyPresetCard(
                                title = "Strict",
                                subtitle = "Explicit approval required for every tool action",
                                selected = state.safetyPreset == "strict",
                                onClick = { onSelectSafetyPreset("strict") },
                                modifier = Modifier.weight(1f),
                            )
                        }

                        WizardPrimaryButton(
                            label = "Continue to Channels",
                            enabled = state.personaName.isNotBlank() && state.phase == ConfigControlPhase.IDLE,
                            onClick = onContinueToChannels,
                            modifier = Modifier.fillMaxWidth(),
                        )
                    }
                }

                SetupWizardStep.OPTIONAL_CHANNELS -> {
                    WizardSectionCard(
                        title = "Optional Messaging Channel",
                        subtitle = "Connect Telegram or Discord now via vault://, or finish immediately and add channels later.",
                    ) {
                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            horizontalArrangement = Arrangement.spacedBy(8.dp),
                        ) {
                            listOf("" to "Skip for now", "telegram" to "Telegram", "discord" to "Discord").forEach { (id, label) ->
                                val selected = state.optionalChannelKind == id
                                Box(
                                    modifier = Modifier
                                        .weight(1f)
                                        .heightIn(min = 48.dp)
                                        .clip(RoundedCornerShape(AuraRadius.Sm))
                                        .background(if (selected) c.primaryBg else c.surface2)
                                        .clickable(role = Role.RadioButton) { onSelectOptionalChannel(id) }
                                        .padding(horizontal = 10.dp, vertical = 12.dp),
                                    contentAlignment = Alignment.Center,
                                ) {
                                    Text(
                                        label,
                                        style = MaterialTheme.typography.labelMedium,
                                        color = if (selected) c.primaryFg else c.ink,
                                    )
                                }
                            }
                        }

                        if (state.optionalChannelKind.isNotBlank()) {
                            WizardTextField(
                                label = "${state.optionalChannelKind.uppercase()} BOT TOKEN (vault://)",
                                value = state.optionalChannelToken,
                                onValueChange = onUpdateOptionalChannelToken,
                                placeholder = "Paste bot token…",
                                useMono = true,
                                isSecret = true,
                            )
                        }

                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            horizontalArrangement = Arrangement.spacedBy(10.dp),
                        ) {
                            WizardSecondaryButton(
                                label = "Skip & Finish",
                                icon = AuraIcons.Check,
                                onClick = { onFinishSetup(true) },
                                modifier = Modifier.weight(1f),
                            )
                            WizardPrimaryButton(
                                label = "Commit Rev #1",
                                enabled = state.phase == ConfigControlPhase.IDLE,
                                onClick = { onFinishSetup(state.optionalChannelKind.isBlank()) },
                                modifier = Modifier.weight(1.3f),
                            )
                        }
                    }
                }

                SetupWizardStep.COMPLETE -> {
                    WizardSectionCard(
                        title = "Aura Is Ready",
                        subtitle = "Setup Mode is now permanently locked. Configuration revision #${state.committedRevision} is active.",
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
                        WizardPrimaryButton(
                            label = "Start Chatting",
                            enabled = true,
                            onClick = onEnterApp,
                            modifier = Modifier.fillMaxWidth(),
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
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
        Text(
            label,
            style = MaterialTheme.typography.labelSmall,
            color = c.ink3,
        )
        Box(
            modifier = Modifier
                .fillMaxWidth()
                .heightIn(min = 48.dp)
                .clip(RoundedCornerShape(AuraRadius.Sm))
                .background(c.bg)
                .border(1.dp, c.hairlineStrong, RoundedCornerShape(AuraRadius.Sm))
                .padding(horizontal = 12.dp, vertical = 12.dp),
            contentAlignment = Alignment.CenterStart,
        ) {
            if (value.isEmpty()) {
                Text(
                    placeholder,
                    style = if (useMono) TextStyle(fontFamily = mono, fontSize = 13.sp, color = c.ink3)
                    else MaterialTheme.typography.bodyMedium.copy(color = c.ink3),
                )
            }
            BasicTextField(
                value = value,
                onValueChange = onValueChange,
                minLines = minLines,
                singleLine = minLines == 1,
                visualTransformation = if (isSecret) PasswordVisualTransformation() else VisualTransformation.None,
                textStyle = if (useMono) TextStyle(fontFamily = mono, fontSize = 13.sp, color = c.ink)
                else MaterialTheme.typography.bodyMedium.copy(color = c.ink),
                cursorBrush = SolidColor(c.ink),
                modifier = Modifier.fillMaxWidth(),
            )
        }
    }
}

@Composable
internal fun WizardPrimaryButton(
    label: String,
    enabled: Boolean,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val c = LocalAuraColors.current
    Box(
        modifier = modifier
            .sizeIn(minWidth = 48.dp, minHeight = 48.dp)
            .clip(RoundedCornerShape(AuraRadius.Md))
            .background(if (enabled) c.primaryBg else c.surface2)
            .clickable(enabled = enabled, role = Role.Button, onClick = onClick)
            .padding(horizontal = 16.dp, vertical = 12.dp),
        contentAlignment = Alignment.Center,
    ) {
        Text(
            label,
            style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
            color = if (enabled) c.primaryFg else c.ink3,
        )
    }
}

@Composable
internal fun WizardSecondaryButton(
    label: String,
    icon: androidx.compose.ui.graphics.vector.ImageVector,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val c = LocalAuraColors.current
    Row(
        modifier = modifier
            .sizeIn(minWidth = 48.dp, minHeight = 48.dp)
            .clip(RoundedCornerShape(AuraRadius.Md))
            .background(c.surface2)
            .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Md))
            .clickable(role = Role.Button, onClick = onClick)
            .padding(horizontal = 14.dp, vertical = 12.dp),
        horizontalArrangement = Arrangement.spacedBy(8.dp, Alignment.CenterHorizontally),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Icon(icon, contentDescription = null, tint = c.ink, modifier = Modifier.size(16.dp))
        Text(label, style = MaterialTheme.typography.labelMedium, color = c.ink)
    }
}
