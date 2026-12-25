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
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.ime
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.union
import androidx.compose.foundation.layout.widthIn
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
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.selected
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.text.input.VisualTransformation
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.aura.mobile.protocol.AiCheckModelItem
import dev.aura.mobile.protocol.AiCheckResponse
import dev.aura.mobile.ui.components.AttentionAction
import dev.aura.mobile.ui.components.AttentionCard
import dev.aura.mobile.ui.components.AttentionCardKind
import dev.aura.mobile.ui.components.AttentionCardModel
import dev.aura.mobile.ui.components.AttentionSecondaryAction
import dev.aura.mobile.ui.components.AttentionSecondaryStyle
import dev.aura.mobile.ui.components.AuraButton
import dev.aura.mobile.ui.components.AuraButtonSize
import dev.aura.mobile.ui.components.AuraButtonStyle
import dev.aura.mobile.ui.components.AuraListRow
import dev.aura.mobile.ui.components.AuraListRowModel
import dev.aura.mobile.ui.components.AuraListRowTrailingAction
import dev.aura.mobile.ui.components.AuraLoadError
import dev.aura.mobile.ui.components.AuraLoadErrorVariant
import dev.aura.mobile.ui.components.AuraModalBottomSheet
import dev.aura.mobile.ui.components.AuraSkeleton
import dev.aura.mobile.ui.components.AuraTextField
import dev.aura.mobile.ui.components.IndeterminateProgressBar
import dev.aura.mobile.ui.components.rememberReducedMotionEnabled
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.OLLAMA_LIBRARY_URL
import dev.aura.mobile.ui.state.SETUP_LINK_CLI_COMMAND
import dev.aura.mobile.ui.state.SETUP_MANAGED_FILE_DOCS_URL
import dev.aura.mobile.ui.state.SetupCustomProtocol
import dev.aura.mobile.ui.state.SetupProblemActionKind
import dev.aura.mobile.ui.state.SetupProblemPresentation
import dev.aura.mobile.ui.state.SetupProviderOption
import dev.aura.mobile.ui.state.SetupStartMode
import dev.aura.mobile.ui.state.SetupWizardStep
import dev.aura.mobile.ui.state.SetupWizardUiState
import dev.aura.mobile.ui.state.buildSetupTimeZoneOptions
import dev.aura.mobile.ui.state.formatLocalAiRowSubtitle
import dev.aura.mobile.ui.state.formatSetupFirstReply
import dev.aura.mobile.ui.state.formatSetupTimeZoneLabel
import dev.aura.mobile.ui.state.sanitizeSetupReply
import dev.aura.mobile.ui.theme.AuraColors
import dev.aura.mobile.ui.theme.AuraIconSize
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.AuraSpacing
import dev.aura.mobile.ui.theme.AuraTokens
import dev.aura.mobile.ui.theme.LocalAuraColors
import dev.aura.mobile.ui.theme.LocalAuraMonoFont

@Immutable
data class SetupWizardCallbacks(
    val onBack: () -> Unit,
    val onSignIn: () -> Unit,
    val onOpenQrScanner: () -> Unit,
    val onUpdateSetupUri: (String) -> Unit,
    val onTogglePasteLinkField: (Boolean) -> Unit,
    val onToggleTechnicalDetails: (Boolean) -> Unit,
    val onCopyCommand: (String) -> Unit,
    val onClaimDevice: () -> Unit,
    val onSelectProvider: (SetupProviderOption) -> Unit,
    val onUseAnotherAi: () -> Unit,
    val onToggleAnotherProvider: (Boolean) -> Unit,
    val onUpdateApiKey: (String) -> Unit,
    val onSelectCustomProtocol: (SetupCustomProtocol) -> Unit,
    val onUpdateCustomBaseUrl: (String) -> Unit,
    val onUpdateModelId: (String) -> Unit,
    val onRunCheck: () -> Unit,
    val onCancelCheck: () -> Unit,
    val onConfirmPrivateEndpoint: () -> Unit,
    val onGiveMoreRoom: () -> Unit,
    val onToggleModelPicker: (Boolean) -> Unit,
    val onSelectModelAndRecheck: (String) -> Unit,
    val onToggleLimitEditor: (Boolean) -> Unit,
    val onUpdateDailyLimitDraft: (String) -> Unit,
    val onContinueToBasics: () -> Unit,
    val onUpdateOwnerName: (String) -> Unit,
    val onSelectApprovalMode: (String) -> Unit,
    val onToggleTimeZonePicker: (Boolean) -> Unit,
    val onSelectTimeZone: (String) -> Unit,
    val onFinishSetup: () -> Unit,
    val onRetryRestartWait: () -> Unit,
    val onTurnOnNotifications: () -> Unit,
    val onOpenPlugins: () -> Unit,
    val onOpenFolders: () -> Unit,
    val onOpenExternalUrl: (String) -> Unit,
    val onEnterApp: () -> Unit,
)

@Composable
fun SetupWizardScreen(
    state: SetupWizardUiState,
    callbacks: SetupWizardCallbacks,
) {
    val c = LocalAuraColors.current
    val keyFocusRequester = remember { FocusRequester() }
    val addressFocusRequester = remember { FocusRequester() }

    Box(
        modifier = Modifier
            .fillMaxSize()
            .background(c.bg)
            .statusBarsPadding()
            .windowInsetsPadding(WindowInsets.ime.union(WindowInsets.navigationBars)),
    ) {
        Column(modifier = Modifier.fillMaxSize()) {
            SetupProgressHeader(
                step = state.step,
                showBack = state.step != SetupWizardStep.RESTARTING && state.step != SetupWizardStep.READY,
                onBack = callbacks.onBack,
            )

            Column(
                modifier = Modifier
                    .weight(1f)
                    .verticalScroll(rememberScrollState())
                    .padding(horizontal = AuraSpacing.Xl, vertical = AuraSpacing.Xl),
                verticalArrangement = Arrangement.spacedBy(AuraSpacing.Xl),
            ) {
                if (state.connectionLost && state.step != SetupWizardStep.RESTARTING) {
                    AuraLoadError(
                        variant = AuraLoadErrorVariant.Offline,
                        title = "Can't reach Aura. What you typed is still here.",
                        retryLabel = "Try again",
                        onRetry = {
                            when (state.step) {
                                SetupWizardStep.START -> callbacks.onClaimDevice()
                                SetupWizardStep.CHOOSE_AI, SetupWizardStep.AI_WORKS -> callbacks.onRunCheck()
                                SetupWizardStep.BASICS -> callbacks.onFinishSetup()
                                else -> Unit
                            }
                        },
                    )
                }

                if (!state.notice.isNullOrBlank()) {
                    SetupInlineNotice(text = state.notice, isError = false)
                }
                if (!state.error.isNullOrBlank()) {
                    SetupInlineNotice(text = state.error, isError = true)
                }

                when (state.step) {
                    SetupWizardStep.START -> SetupStartBody(state = state, callbacks = callbacks)
                    SetupWizardStep.CHOOSE_AI -> SetupChooseAiBody(
                        state = state,
                        callbacks = callbacks,
                        keyFocusRequester = keyFocusRequester,
                        addressFocusRequester = addressFocusRequester,
                    )
                    SetupWizardStep.AI_WORKS -> SetupAiWorksBody(state = state, callbacks = callbacks)
                    SetupWizardStep.BASICS -> SetupBasicsBody(state = state, callbacks = callbacks)
                    SetupWizardStep.RESTARTING -> SetupRestartingBody(state = state, callbacks = callbacks)
                    SetupWizardStep.READY -> SetupReadyBody(callbacks = callbacks)
                }
            }

            SetupBottomActionBar(state = state, callbacks = callbacks)
        }

        AuraModalBottomSheet(
            visible = state.showModelPicker && !state.showTimeZonePicker,
            onDismiss = { callbacks.onToggleModelPicker(false) },
        ) {
            SetupModelPickerSheet(
                models = state.availableModels,
                selectedModelId = state.selectedModelId,
                onSelectModel = callbacks.onSelectModelAndRecheck,
            )
        }

        AuraModalBottomSheet(
            visible = state.showTimeZonePicker,
            onDismiss = { callbacks.onToggleTimeZonePicker(false) },
        ) {
            SetupTimeZonePickerSheet(
                selectedTimeZone = state.timeZoneId,
                onSelectTimeZone = callbacks.onSelectTimeZone,
            )
        }
    }
}

@Composable
private fun SetupProgressHeader(
    step: SetupWizardStep,
    showBack: Boolean,
    onBack: () -> Unit,
) {
    val c = LocalAuraColors.current
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .padding(start = AuraSpacing.Xl, end = AuraSpacing.Xl, top = AuraSpacing.Lg),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
        ) {
            if (showBack) {
                Box(
                    modifier = Modifier
                        .widthIn(min = AuraTokens.Control.TouchMin)
                        .heightIn(min = AuraTokens.Control.TouchMin)
                        .clip(RoundedCornerShape(AuraRadius.Sm))
                        .clickable(role = Role.Button, onClick = onBack)
                        .semantics { contentDescription = "Back" },
                    contentAlignment = Alignment.CenterStart,
                ) {
                    Icon(
                        imageVector = AuraIcons.ChevronLeft,
                        contentDescription = null,
                        tint = c.ink2,
                        modifier = Modifier.size(AuraIconSize.Lg),
                    )
                }
            }
            Text(
                text = "Step ${step.stepNumber} of 4",
                style = MaterialTheme.typography.bodySmall,
                color = c.ink2,
            )
        }
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            for (i in 1..4) {
                val active = step.stepNumber >= i
                Box(
                    modifier = Modifier
                        .weight(1f)
                        .height(4.dp)
                        .clip(CircleShape)
                        .background(if (active) c.primaryBg else c.hairlineStrong),
                )
            }
        }
    }
}

@Composable
private fun SetupStepHeading(
    title: String,
    subtitle: String,
) {
    val c = LocalAuraColors.current
    Column(verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm)) {
        Text(
            text = title,
            style = MaterialTheme.typography.headlineSmall.copy(fontWeight = FontWeight.SemiBold),
            color = c.ink,
            modifier = Modifier.semantics { heading() },
        )
        Text(
            text = subtitle,
            style = MaterialTheme.typography.bodyLarge,
            color = c.ink2,
        )
    }
}

@Composable
private fun SetupInlineNotice(
    text: String,
    isError: Boolean,
) {
    val c = LocalAuraColors.current
    val shape = RoundedCornerShape(AuraRadius.Md)
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .clip(shape)
            .background(if (isError) c.dangerBg else c.surface)
            .border(1.dp, if (isError) c.danger.copy(alpha = 0.4f) else c.hairlineStrong, shape)
            .padding(AuraSpacing.Md),
        horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Icon(
            imageVector = if (isError) AuraIcons.AlertTriangle else AuraIcons.Activity,
            contentDescription = null,
            tint = if (isError) c.danger else c.ink2,
            modifier = Modifier.size(AuraIconSize.Md),
        )
        Text(
            text = text,
            style = MaterialTheme.typography.bodyMedium,
            color = if (isError) c.danger else c.ink,
        )
    }
}

@Composable
private fun SetupStartBody(
    state: SetupWizardUiState,
    callbacks: SetupWizardCallbacks,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current

    if (state.rateLimitSecondsRemaining > 0) {
        AttentionCard(
            model = AttentionCardModel(
                kind = AttentionCardKind.Question,
                badgeLabel = "Wait a moment",
                title = "Too many tries. Wait a minute.",
                body = "Try again in ${state.rateLimitSecondsRemaining}s.",
            ),
        )
    }

    when (state.startMode) {
        SetupStartMode.LOADING_STATUS -> {
            AuraSkeleton(rows = 3, showAvatar = true, label = "Loading")
        }

        SetupStartMode.NO_AI_NON_OWNER -> {
            SetupStepHeading(
                title = "Aura has no AI yet",
                subtitle = "Aura has no AI yet. Finish setup on the device that owns it.",
            )
        }

        SetupStartMode.ALREADY_CLAIMED -> {
            SetupStepHeading(
                title = "This Aura already has an owner",
                subtitle = "Sign in with a paired device to open Aura.",
            )
            AuraButton(
                label = "Sign in",
                style = AuraButtonStyle.Solid,
                fullWidth = true,
                onClick = callbacks.onSignIn,
            )
        }

        SetupStartMode.LINK_MISSING_OR_EXPIRED -> {
            SetupLinkExpiredCard(
                state = state,
                callbacks = callbacks,
                mono = mono,
                colors = c,
            )
        }

        SetupStartMode.READY_TO_CLAIM -> {
            SetupStepHeading(
                title = "Let's set up your Aura",
                subtitle = "First, make it yours. This phone becomes the owner.",
            )
            Column(modifier = Modifier.fillMaxWidth()) {
                AuraListRow(
                    model = AuraListRowModel(
                        title = "Only you can open it",
                        meta = "You sign in with your fingerprint, face, or device PIN",
                        leadingIcon = AuraIcons.Lock,
                    ),
                )
                AuraListRow(
                    model = AuraListRowModel(
                        title = "It runs on your computer",
                        meta = "Your chats and memory stay there",
                        leadingIcon = AuraIcons.Cpu,
                    ),
                )
                AuraListRow(
                    model = AuraListRowModel(
                        title = "About 3 minutes",
                        meta = "Connect an AI, answer two questions, done",
                        leadingIcon = AuraIcons.Clock,
                    ),
                )
            }
            if (state.serverFingerprint.isNotBlank()) {
                AuraButton(
                    label = if (state.showTechnicalDetails) "Hide technical details" else "Technical details",
                    style = AuraButtonStyle.Ghost,
                    onClick = { callbacks.onToggleTechnicalDetails(!state.showTechnicalDetails) },
                )
                if (state.showTechnicalDetails) {
                    Column(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(AuraRadius.Md))
                            .background(c.surface)
                            .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Md))
                            .padding(AuraSpacing.Md),
                        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Xs),
                    ) {
                        Text(
                            text = "Server fingerprint",
                            style = MaterialTheme.typography.labelSmall,
                            color = c.ink2,
                        )
                        Text(
                            text = state.serverFingerprint,
                            style = TextStyle(fontFamily = mono, fontSize = 12.sp, color = c.ink),
                        )
                    }
                }
            }
        }
    }
}

@Composable
private fun SetupLinkExpiredCard(
    state: SetupWizardUiState,
    callbacks: SetupWizardCallbacks,
    mono: androidx.compose.ui.text.font.FontFamily,
    colors: AuraColors,
) {
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Lg))
            .background(colors.surface)
            .border(1.dp, colors.hairline, RoundedCornerShape(AuraRadius.Lg))
            .padding(AuraSpacing.Xl),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
    ) {
        Row(
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
        ) {
            Icon(
                imageVector = AuraIcons.Clock,
                contentDescription = null,
                tint = colors.warn,
                modifier = Modifier.size(AuraIconSize.Lg),
            )
            Text(
                text = "You need a new setup link",
                style = MaterialTheme.typography.titleMedium.copy(fontWeight = FontWeight.SemiBold),
                color = colors.ink,
                modifier = Modifier.semantics { heading() },
            )
        }
        Text(
            text = "Links last 15 minutes, so nobody else can claim your Aura. Run this on the computer where Aura is installed:",
            style = MaterialTheme.typography.bodyMedium,
            color = colors.ink2,
        )
        Box(
            modifier = Modifier
                .fillMaxWidth()
                .clip(RoundedCornerShape(AuraRadius.Md))
                .background(colors.bg)
                .border(1.dp, colors.hairline, RoundedCornerShape(AuraRadius.Md))
                .padding(horizontal = AuraSpacing.Md, vertical = AuraSpacing.Sm),
        ) {
            Text(
                text = SETUP_LINK_CLI_COMMAND,
                style = TextStyle(fontFamily = mono, fontSize = 14.sp, color = colors.ink),
            )
        }
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
        ) {
            AuraButton(
                label = "Copy command",
                style = AuraButtonStyle.Solid,
                onClick = { callbacks.onCopyCommand(SETUP_LINK_CLI_COMMAND) },
            )
            AuraButton(
                label = "I have a link",
                style = AuraButtonStyle.Line,
                onClick = { callbacks.onTogglePasteLinkField(true) },
            )
        }
        if (state.showPasteLinkField) {
            AuraTextField(
                value = state.setupUriInput,
                onValueChange = callbacks.onUpdateSetupUri,
                label = "Setup link",
                placeholder = "Paste your setup link here",
                singleLine = false,
                maxLines = 3,
                containerColor = colors.bg,
            )
            AuraButton(
                label = "Scan QR code",
                style = AuraButtonStyle.Line,
                leadingIcon = AuraIcons.Camera,
                fullWidth = true,
                onClick = callbacks.onOpenQrScanner,
            )
        }
    }
}

@Composable
private fun SetupChooseAiBody(
    state: SetupWizardUiState,
    callbacks: SetupWizardCallbacks,
    keyFocusRequester: FocusRequester,
    addressFocusRequester: FocusRequester,
) {
    if (state.isManagedFileBlocked) {
        SetupManagedFileBlockedCard(
            configFile = state.managedConfigFile,
            onShowMeHow = { callbacks.onOpenExternalUrl(SETUP_MANAGED_FILE_DOCS_URL) },
        )
        return
    }

    val selected = state.selectedProvider
    if (selected != null && selected.requiresApiKey) {
        SetupStepHeading(
            title = "Connect ${selected.providerName}",
            subtitle = "Paste your key and Aura checks that it works.",
        )
    } else {
        SetupStepHeading(
            title = "Which AI should Aura use?",
            subtitle = "You can change or add more later.",
        )
    }

    Column(verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm)) {
        SetupProviderOption.PRIMARY.forEach { option ->
            val subtitle = when (option) {
                SetupProviderOption.OLLAMA -> formatLocalAiRowSubtitle(
                    loading = state.localAiLoading,
                    localState = state.localAiState,
                    modelCount = state.localAiModels.size,
                )
                SetupProviderOption.OPENAI -> "Needs an API key, you pay OpenAI"
                SetupProviderOption.ANTHROPIC -> "Needs an API key, you pay Anthropic"
                SetupProviderOption.GEMINI -> "Needs an API key, you pay Google"
                else -> ""
            }
            SetupRadioCard(
                title = option.label,
                subtitle = subtitle,
                icon = if (option.isLocal) AuraIcons.Cpu else AuraIcons.Globe,
                selected = selected == option,
                onClick = { callbacks.onSelectProvider(option) },
            )
        }

        AuraButton(
            label = if (state.showAnotherProvider) "Hide other providers" else "Another provider",
            style = AuraButtonStyle.Ghost,
            leadingIcon = if (state.showAnotherProvider) AuraIcons.Minus else AuraIcons.Plus,
            onClick = { callbacks.onToggleAnotherProvider(!state.showAnotherProvider) },
        )

        if (state.showAnotherProvider) {
            SetupProviderOption.SECONDARY.forEach { option ->
                val subtitle = when (option) {
                    SetupProviderOption.OPENROUTER -> "Needs an API key, many models in one account"
                    SetupProviderOption.OPENCODE_GO -> "Needs an API key, hosted coding models"
                    SetupProviderOption.CUSTOM -> "Use another address on the web or in your home network"
                    else -> ""
                }
                SetupRadioCard(
                    title = option.label,
                    subtitle = subtitle,
                    icon = if (option.requiresAddress) AuraIcons.Plug else AuraIcons.Globe,
                    selected = selected == option,
                    onClick = { callbacks.onSelectProvider(option) },
                )
            }
        }
    }

    if (selected != null && selected.requiresApiKey) {
        SetupApiKeyInputBlock(
            provider = selected,
            apiKey = state.apiKey,
            focusRequester = keyFocusRequester,
            onUpdateApiKey = callbacks.onUpdateApiKey,
            onOpenKeyUrl = { url -> callbacks.onOpenExternalUrl(url) },
        )
    }

    if (selected == SetupProviderOption.CUSTOM) {
        SetupCustomProviderBlock(
            state = state,
            addressFocusRequester = addressFocusRequester,
            callbacks = callbacks,
        )
    }

    if (state.checkBusy) {
        SetupCheckingCard(
            isLocal = state.checkBusyLocal,
            modelLabel = state.checkBusyModelLabel,
            onCancel = callbacks.onCancelCheck,
        )
    }

    if (state.needsPrivateEndpointConfirm) {
        AttentionCard(
            model = AttentionCardModel(
                kind = AttentionCardKind.Permission,
                badgeLabel = "Home network",
                title = "This address is in your own network. Confirm that Aura may use it.",
                primaryAction = AttentionAction(
                    label = "Confirm",
                    onClick = callbacks.onConfirmPrivateEndpoint,
                ),
            ),
        )
    }

    val problem = state.activeProblem
    if (problem != null && !state.checkBusy) {
        SetupProblemCard(
            problem = problem,
            onAction = { kind ->
                handleSetupProblemClick(
                    kind = kind,
                    provider = selected ?: SetupProviderOption.OPENAI,
                    callbacks = callbacks,
                    keyFocusRequester = keyFocusRequester,
                    addressFocusRequester = addressFocusRequester,
                )
            },
        )
    }
}

private fun handleSetupProblemClick(
    kind: SetupProblemActionKind,
    provider: SetupProviderOption,
    callbacks: SetupWizardCallbacks,
    keyFocusRequester: FocusRequester,
    addressFocusRequester: FocusRequester,
) {
    when (kind) {
        SetupProblemActionKind.PASTE_NEW_KEY -> {
            callbacks.onUpdateApiKey("")
            runCatching { keyFocusRequester.requestFocus() }
        }
        SetupProblemActionKind.OPEN_KEY_URL -> {
            provider.keyUrl?.let(callbacks.onOpenExternalUrl)
        }
        SetupProblemActionKind.OPEN_BILLING_URL -> {
            provider.billingUrl?.let(callbacks.onOpenExternalUrl)
        }
        SetupProblemActionKind.CHECK_AGAIN -> callbacks.onRunCheck()
        SetupProblemActionKind.CHANGE_ADDRESS -> {
            runCatching { addressFocusRequester.requestFocus() }
        }
        SetupProblemActionKind.USE_ANOTHER_AI -> {
            callbacks.onUseAnotherAi()
        }
        SetupProblemActionKind.OPEN_OLLAMA_LIBRARY -> {
            callbacks.onOpenExternalUrl(OLLAMA_LIBRARY_URL)
        }
        SetupProblemActionKind.PICK_ANOTHER_MODEL -> {
            callbacks.onToggleModelPicker(true)
        }
        SetupProblemActionKind.GIVE_MORE_ROOM -> {
            callbacks.onGiveMoreRoom()
        }
    }
}

@Composable
private fun SetupManagedFileBlockedCard(
    configFile: String?,
    onShowMeHow: () -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Lg))
            .background(c.surface)
            .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Lg))
            .padding(AuraSpacing.Xl),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
    ) {
        Text(
            text = "Your settings are managed by a file",
            style = MaterialTheme.typography.titleLarge.copy(fontWeight = FontWeight.SemiBold),
            color = c.ink,
            modifier = Modifier.semantics { heading() },
        )
        Text(
            text = "This Aura reads its AI settings from a file or the server environment, so setup cannot change them here.",
            style = MaterialTheme.typography.bodyMedium,
            color = c.ink2,
        )
        if (!configFile.isNullOrBlank()) {
            Text(
                text = configFile,
                style = TextStyle(fontFamily = mono, fontSize = 13.sp, color = c.ink),
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(AuraRadius.Sm))
                    .background(c.bg)
                    .padding(AuraSpacing.Md),
            )
        }
        AuraButton(
            label = "Show me how",
            style = AuraButtonStyle.Solid,
            fullWidth = true,
            onClick = onShowMeHow,
        )
    }
}

@Composable
private fun SetupApiKeyInputBlock(
    provider: SetupProviderOption,
    apiKey: String,
    focusRequester: FocusRequester,
    onUpdateApiKey: (String) -> Unit,
    onOpenKeyUrl: (String) -> Unit,
) {
    val c = LocalAuraColors.current
    Column(verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm)) {
        AuraTextField(
            value = apiKey,
            onValueChange = onUpdateApiKey,
            label = "${provider.providerName} key",
            placeholder = "Paste it here",
            singleLine = true,
            containerColor = c.bg,
            visualTransformation = PasswordVisualTransformation(),
            modifier = Modifier.focusRequester(focusRequester),
        )
        val keyUrl = provider.keyUrl
        if (keyUrl != null) {
            AuraButton(
                label = "Get a key from ${provider.providerName}",
                style = AuraButtonStyle.Ghost,
                size = AuraButtonSize.Row,
                onClick = { onOpenKeyUrl(keyUrl) },
            )
        }
        Text(
            text = "Your key is stored encrypted on your computer.",
            style = MaterialTheme.typography.bodySmall,
            color = c.ink2,
        )
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun SetupCustomProviderBlock(
    state: SetupWizardUiState,
    addressFocusRequester: FocusRequester,
    callbacks: SetupWizardCallbacks,
) {
    val c = LocalAuraColors.current
    Column(verticalArrangement = Arrangement.spacedBy(AuraSpacing.Md)) {
        AuraTextField(
            value = state.customBaseUrl,
            onValueChange = callbacks.onUpdateCustomBaseUrl,
            label = "Address",
            placeholder = "https://api.example.com/v1",
            singleLine = true,
            monospace = true,
            containerColor = c.bg,
            modifier = Modifier.focusRequester(addressFocusRequester),
        )
        Column(verticalArrangement = Arrangement.spacedBy(AuraSpacing.Xs)) {
            Text(
                text = "Protocol",
                style = MaterialTheme.typography.labelMedium,
                color = c.ink2,
            )
            FlowRow(
                horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
                verticalArrangement = Arrangement.spacedBy(AuraSpacing.Xs),
            ) {
                SetupCustomProtocol.entries.forEach { proto ->
                    val chosen = state.customProtocol == proto
                    AuraButton(
                        label = proto.label,
                        style = if (chosen) AuraButtonStyle.Solid else AuraButtonStyle.Line,
                        size = AuraButtonSize.Row,
                        onClick = { callbacks.onSelectCustomProtocol(proto) },
                    )
                }
            }
        }
        AuraTextField(
            value = state.selectedModelId,
            onValueChange = callbacks.onUpdateModelId,
            label = "Model (optional)",
            placeholder = "Leave blank to pick from the list",
            singleLine = true,
            monospace = true,
            containerColor = c.bg,
        )
        AuraTextField(
            value = state.apiKey,
            onValueChange = callbacks.onUpdateApiKey,
            label = "API key (optional)",
            placeholder = "Paste it here",
            singleLine = true,
            containerColor = c.bg,
            visualTransformation = PasswordVisualTransformation(),
        )
    }
}

@Composable
private fun SetupCheckingCard(
    isLocal: Boolean,
    modelLabel: String,
    onCancel: () -> Unit,
) {
    val c = LocalAuraColors.current
    val reducedMotion = rememberReducedMotionEnabled()
    val message = if (isLocal) {
        "Loading $modelLabel. The first time can take a few minutes."
    } else {
        "Checking your key"
    }
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Lg))
            .background(c.surface)
            .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Lg))
            .padding(AuraSpacing.Lg),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
    ) {
        Text(
            text = message,
            style = MaterialTheme.typography.bodyMedium,
            color = c.ink,
        )
        if (!reducedMotion) {
            IndeterminateProgressBar(
                trackColor = c.surface2,
                fillColor = c.primaryBg,
                modifier = Modifier.fillMaxWidth().height(3.dp),
            )
        }
        AuraButton(
            label = "Cancel",
            style = AuraButtonStyle.Line,
            onClick = onCancel,
        )
    }
}

@Composable
private fun SetupProblemCard(
    problem: SetupProblemPresentation,
    onAction: (SetupProblemActionKind) -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    var showDetails by remember(problem.problemCode, problem.technicalDetails) { mutableStateOf(false) }

    Column(verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm)) {
        AttentionCard(
            model = AttentionCardModel(
                kind = AttentionCardKind.Question,
                badgeLabel = if (problem.isDanger) "Check failed" else "Needs attention",
                title = problem.title,
                body = problem.body,
                primaryAction = AttentionAction(
                    label = problem.primaryActionLabel,
                    onClick = { onAction(problem.primaryAction) },
                ),
                secondaryActions = buildList {
                    val secLabel = problem.secondaryActionLabel
                    val secAction = problem.secondaryAction
                    if (secLabel != null && secAction != null) {
                        add(
                            AttentionSecondaryAction(
                                label = secLabel,
                                style = AttentionSecondaryStyle.Line,
                                onClick = { onAction(secAction) },
                            ),
                        )
                    }
                },
            ),
        )
        val details = problem.technicalDetails
        if (!details.isNullOrBlank()) {
            AuraButton(
                label = if (showDetails) "Hide technical details" else "Technical details",
                style = AuraButtonStyle.Ghost,
                size = AuraButtonSize.Row,
                onClick = { showDetails = !showDetails },
            )
            if (showDetails) {
                Text(
                    text = details,
                    style = TextStyle(fontFamily = mono, fontSize = 12.sp, color = c.ink2),
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(AuraRadius.Sm))
                        .background(c.surface)
                        .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Sm))
                        .padding(AuraSpacing.Md),
                )
            }
        }
    }
}

@Composable
private fun SetupAiWorksBody(
    state: SetupWizardUiState,
    callbacks: SetupWizardCallbacks,
) {
    val res = state.checkResult
    val provider = state.selectedProvider ?: SetupProviderOption.OPENAI

    if (res != null && state.isVerifiedAiReady) {
        SetupStepHeading(
            title = "It works",
            subtitle = "A real answer from your AI.",
        )

        SetupCheckProofRows(provider = provider, res = res)
        SetupReplyPreviewCard(reply = sanitizeSetupReply(res.reply))
    } else {
        SetupStepHeading(
            title = "Check another model",
            subtitle = "Pick a working model or try again before continuing.",
        )
    }

    Column(modifier = Modifier.fillMaxWidth()) {
        val currentModel = state.pendingCheckModelId?.ifBlank { null }
            ?: state.selectedModelId.ifBlank { res?.model.orEmpty() }
        AuraListRow(
            model = AuraListRowModel(
                title = "Model",
                meta = currentModel,
            ),
            action = AuraListRowTrailingAction(
                label = "Change",
                style = AuraButtonStyle.Line,
                onClick = { callbacks.onToggleModelPicker(true) },
                contentDescription = "Model: $currentModel",
            ),
        )

        if (res != null && state.isVerifiedAiReady && !res.local) {
            SetupDailyLimitSection(
                state = state,
                provider = provider,
                priceKnown = res.priceKnown,
                callbacks = callbacks,
            )
        }
    }

    if (state.checkBusy) {
        SetupCheckingCard(
            isLocal = state.checkBusyLocal,
            modelLabel = state.checkBusyModelLabel,
            onCancel = callbacks.onCancelCheck,
        )
    }

    if (state.needsPrivateEndpointConfirm) {
        AttentionCard(
            model = AttentionCardModel(
                kind = AttentionCardKind.Permission,
                badgeLabel = "Home network",
                title = "This address is in your own network. Confirm that Aura may use it.",
                primaryAction = AttentionAction(
                    label = "Confirm",
                    onClick = callbacks.onConfirmPrivateEndpoint,
                ),
            ),
        )
    }

    val problem = state.activeProblem
    if (problem != null && !state.checkBusy) {
        SetupProblemCard(
            problem = problem,
            onAction = { kind ->
                when (kind) {
                    SetupProblemActionKind.CHECK_AGAIN -> callbacks.onRunCheck()
                    SetupProblemActionKind.PICK_ANOTHER_MODEL -> callbacks.onToggleModelPicker(true)
                    SetupProblemActionKind.GIVE_MORE_ROOM -> callbacks.onGiveMoreRoom()
                    SetupProblemActionKind.OPEN_BILLING_URL -> provider.billingUrl?.let(callbacks.onOpenExternalUrl)
                    SetupProblemActionKind.OPEN_KEY_URL -> provider.keyUrl?.let(callbacks.onOpenExternalUrl)
                    SetupProblemActionKind.OPEN_OLLAMA_LIBRARY -> callbacks.onOpenExternalUrl(OLLAMA_LIBRARY_URL)
                    SetupProblemActionKind.USE_ANOTHER_AI -> callbacks.onUseAnotherAi()
                    else -> callbacks.onBack()
                }
            },
        )
    }
}

@Composable
private fun SetupCheckProofRows(
    provider: SetupProviderOption,
    res: AiCheckResponse,
) {
    val c = LocalAuraColors.current
    Column(verticalArrangement = Arrangement.spacedBy(AuraSpacing.Md)) {
        SetupCheckRow(
            title = "Connected to ${provider.providerName}",
            subtitle = if (res.local) "On your computer, no cost" else "Your key works",
            okColor = c.ok,
            colors = c,
        )
        SetupCheckRow(
            title = "Aura can answer",
            subtitle = formatSetupFirstReply(res.firstReplyMs),
            okColor = c.ok,
            colors = c,
        )
        SetupCheckRow(
            title = "Aura can use tools",
            subtitle = "Needed for searching, files, and tasks",
            okColor = c.ok,
            colors = c,
        )
    }
}

@Composable
private fun SetupCheckRow(
    title: String,
    subtitle: String,
    okColor: Color,
    colors: AuraColors,
) {
    Row(
        modifier = Modifier.fillMaxWidth(),
        horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
        verticalAlignment = Alignment.Top,
    ) {
        Icon(
            imageVector = AuraIcons.Check,
            contentDescription = null,
            tint = okColor,
            modifier = Modifier.padding(top = 2.dp).size(AuraIconSize.Lg),
        )
        Column(modifier = Modifier.weight(1f)) {
            Text(
                text = title,
                style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.Medium),
                color = colors.ink,
            )
            Text(
                text = subtitle,
                style = MaterialTheme.typography.bodySmall,
                color = colors.ink2,
            )
        }
    }
}

@Composable
private fun SetupReplyPreviewCard(reply: String) {
    val c = LocalAuraColors.current
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Lg))
            .background(c.surface)
            .padding(AuraSpacing.Lg),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
    ) {
        Box(
            modifier = Modifier
                .align(Alignment.End)
                .clip(RoundedCornerShape(AuraRadius.Lg))
                .background(c.surface2)
                .padding(horizontal = AuraSpacing.Lg, vertical = AuraSpacing.Sm),
        ) {
            Text(
                text = "Say hello in one sentence.",
                style = MaterialTheme.typography.bodyMedium,
                color = c.ink,
            )
        }
        Text(
            text = reply.ifBlank { "Hello! I'm ready when you are." },
            style = MaterialTheme.typography.bodyLarge,
            color = c.ink,
        )
    }
}

@Composable
private fun SetupDailyLimitSection(
    state: SetupWizardUiState,
    provider: SetupProviderOption,
    priceKnown: Boolean,
    callbacks: SetupWizardCallbacks,
) {
    val c = LocalAuraColors.current
    when {
        state.isDailyLimitLocked -> {
            AuraListRow(
                model = AuraListRowModel(
                    title = "Daily limit",
                    meta = "Set on the server",
                ),
            )
        }
        priceKnown -> {
            AuraListRow(
                model = AuraListRowModel(
                    title = "Stop at $${state.dailyLimitDollars} a day",
                    meta = "Estimated from public prices. Aura stops and asks you first",
                ),
                action = AuraListRowTrailingAction(
                    label = if (state.showLimitEditor) "Done" else "Change",
                    style = AuraButtonStyle.Ghost,
                    onClick = { callbacks.onToggleLimitEditor(!state.showLimitEditor) },
                ),
            )
            if (state.showLimitEditor) {
                Column(
                    modifier = Modifier.padding(top = AuraSpacing.Sm),
                    verticalArrangement = Arrangement.spacedBy(AuraSpacing.Xs),
                ) {
                    AuraTextField(
                        value = state.dailyLimitDraft,
                        onValueChange = callbacks.onUpdateDailyLimitDraft,
                        label = "Daily limit (USD)",
                        placeholder = "10",
                        singleLine = true,
                        isError = state.dailyLimitValidationError != null,
                        containerColor = c.bg,
                        keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Number),
                    )
                    val limitError = state.dailyLimitValidationError
                    if (limitError != null) {
                        Text(
                            text = limitError,
                            style = MaterialTheme.typography.bodySmall,
                            color = c.danger,
                        )
                    }
                }
            }
        }
        else -> {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(top = AuraSpacing.Sm)
                    .clip(RoundedCornerShape(AuraRadius.Lg))
                    .background(c.surface)
                    .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Lg))
                    .padding(AuraSpacing.Lg),
                verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
            ) {
                Text(
                    text = "No daily limit for this model",
                    style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold),
                    color = c.ink,
                )
                Text(
                    text = "Aura doesn't know what this model costs, so it can't stop at an amount. Set a limit in your ${provider.providerName} account instead.",
                    style = MaterialTheme.typography.bodySmall,
                    color = c.ink2,
                )
                val limitsUrl = provider.limitsUrl
                if (limitsUrl != null) {
                    AuraButton(
                        label = "Open ${provider.providerName} limits",
                        style = AuraButtonStyle.Line,
                        size = AuraButtonSize.Row,
                        onClick = { callbacks.onOpenExternalUrl(limitsUrl) },
                    )
                }
            }
        }
    }
}

@Composable
private fun SetupBasicsBody(
    state: SetupWizardUiState,
    callbacks: SetupWizardCallbacks,
) {
    val c = LocalAuraColors.current
    SetupStepHeading(
        title = "Two quick questions",
        subtitle = "So Aura knows how to work with you.",
    )

    if (state.isOwnerNameLocked) {
        AuraListRow(
            model = AuraListRowModel(
                title = state.ownerName.ifBlank { "Your name" },
                meta = "Set on the server",
            ),
        )
    } else {
        AuraTextField(
            value = state.ownerName,
            onValueChange = callbacks.onUpdateOwnerName,
            label = "What should Aura call you?",
            placeholder = "Your name",
            singleLine = true,
            containerColor = c.bg,
        )
    }

    Column(verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm)) {
        Text(
            text = "When should Aura ask you first?",
            style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold),
            color = c.ink,
        )
        if (state.isApprovalModeLocked) {
            AuraListRow(
                model = AuraListRowModel(
                    title = if (state.approvalMode == "strict") "Ask about everything" else "Ask about risky things",
                    meta = "Set on the server",
                ),
            )
        } else {
            SetupRadioCard(
                title = "Ask about everything",
                subtitle = "Safest, but slow.",
                icon = null,
                selected = state.approvalMode == "strict",
                onClick = { callbacks.onSelectApprovalMode("strict") },
            )
            SetupRadioCard(
                title = "Ask about risky things",
                subtitle = "Reading and searching is free. Changing, sending, or deleting needs your OK.",
                icon = null,
                selected = state.approvalMode != "strict",
                onClick = { callbacks.onSelectApprovalMode("auto_safe") },
            )
        }
    }

    AuraListRow(
        model = AuraListRowModel(
            title = formatSetupTimeZoneLabel(state.timeZoneId, state.localTimeFormatted),
            meta = if (state.isTimeZoneLocked) "Set on the server" else null,
            leadingIcon = AuraIcons.Clock,
        ),
        action = if (state.isTimeZoneLocked) {
            null
        } else {
            AuraListRowTrailingAction(
                label = "Change",
                style = AuraButtonStyle.Ghost,
                onClick = { callbacks.onToggleTimeZonePicker(true) },
            )
        },
    )
}

@Composable
private fun SetupRestartingBody(
    state: SetupWizardUiState,
    callbacks: SetupWizardCallbacks,
) {
    val c = LocalAuraColors.current
    val reducedMotion = rememberReducedMotionEnabled()

    if (state.restartTimedOut) {
        AuraLoadError(
            variant = AuraLoadErrorVariant.Offline,
            title = "Aura hasn't come back yet",
            description = "Check that the computer running Aura is on.",
            retryLabel = "Try again",
            onRetry = callbacks.onRetryRestartWait,
        )
    } else {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .clip(RoundedCornerShape(AuraRadius.Lg))
                .background(c.surface)
                .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Lg))
                .padding(AuraSpacing.Xl),
            verticalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
        ) {
            Text(
                text = "Aura is starting",
                style = MaterialTheme.typography.titleLarge.copy(fontWeight = FontWeight.SemiBold),
                color = c.ink,
                modifier = Modifier.semantics { heading() },
            )
            Text(
                text = "Everything is saved. This usually takes 10 seconds, and this page continues by itself.",
                style = MaterialTheme.typography.bodyMedium,
                color = c.ink2,
            )
            if (!reducedMotion) {
                IndeterminateProgressBar(
                    trackColor = c.surface2,
                    fillColor = c.primaryBg,
                    modifier = Modifier.fillMaxWidth().height(3.dp),
                )
            }
        }
    }
}

@Composable
private fun SetupReadyBody(
    callbacks: SetupWizardCallbacks,
) {
    val c = LocalAuraColors.current
    SetupStepHeading(
        title = "Aura is ready",
        subtitle = "You can start chatting now. These can wait.",
    )
    Column(verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm)) {
        Text(
            text = "Good next steps",
            style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold),
            color = c.ink,
        )
        Column(modifier = Modifier.fillMaxWidth()) {
            AuraListRow(
                model = AuraListRowModel(
                    title = "Turn on notifications",
                    meta = "So Aura can ask you things while you are away",
                    leadingIcon = AuraIcons.Activity,
                ),
                onClick = callbacks.onTurnOnNotifications,
            )
            AuraListRow(
                model = AuraListRowModel(
                    title = "Connect Gmail or Calendar",
                    meta = "So Aura can find and plan things for you",
                    leadingIcon = AuraIcons.Plug,
                ),
                onClick = callbacks.onOpenPlugins,
            )
            AuraListRow(
                model = AuraListRowModel(
                    title = "Let Aura work in a folder",
                    meta = "You approve every risky step",
                    leadingIcon = AuraIcons.Folder,
                ),
                onClick = callbacks.onOpenFolders,
            )
        }
    }
}

@Composable
private fun SetupBottomActionBar(
    state: SetupWizardUiState,
    callbacks: SetupWizardCallbacks,
) {
    val c = LocalAuraColors.current
    when (state.step) {
        SetupWizardStep.START -> {
            val showContinue = state.startMode == SetupStartMode.READY_TO_CLAIM ||
                (state.startMode == SetupStartMode.LINK_MISSING_OR_EXPIRED && state.showPasteLinkField)
            if (!showContinue) return
            SetupStickyFooter(colors = c) {
                AuraButton(
                    label = "Continue",
                    style = AuraButtonStyle.Solid,
                    fullWidth = true,
                    busy = state.claimBusy,
                    disabled = state.setupUriInput.isBlank() || state.rateLimitSecondsRemaining > 0,
                    onClick = callbacks.onClaimDevice,
                )
            }
        }

        SetupWizardStep.CHOOSE_AI -> {
            if (state.isManagedFileBlocked) return
            val selected = state.selectedProvider
            val canConnect = selected != null && when {
                selected.isLocal -> true
                selected == SetupProviderOption.CUSTOM -> state.customBaseUrl.isNotBlank()
                else -> state.apiKey.isNotBlank()
            }
            SetupStickyFooter(colors = c) {
                if (state.checkBusy) {
                    AuraButton(
                        label = "Cancel",
                        style = AuraButtonStyle.Line,
                        fullWidth = true,
                        onClick = callbacks.onCancelCheck,
                    )
                } else {
                    AuraButton(
                        label = "Connect",
                        style = AuraButtonStyle.Solid,
                        fullWidth = true,
                        disabled = !canConnect || state.rateLimitSecondsRemaining > 0,
                        onClick = callbacks.onRunCheck,
                    )
                }
            }
        }

        SetupWizardStep.AI_WORKS -> {
            val res = state.checkResult
            val limitOk = res == null || res.local || !res.priceKnown || state.isDailyLimitLocked || state.isDailyLimitValid
            SetupStickyFooter(colors = c) {
                AuraButton(
                    label = "Continue",
                    style = AuraButtonStyle.Solid,
                    fullWidth = true,
                    disabled = state.checkBusy || !state.isVerifiedAiReady || !limitOk,
                    onClick = callbacks.onContinueToBasics,
                )
            }
        }

        SetupWizardStep.BASICS -> {
            SetupStickyFooter(colors = c) {
                AuraButton(
                    label = "Finish",
                    style = AuraButtonStyle.Solid,
                    fullWidth = true,
                    busy = state.finishBusy,
                    busyLabel = if (state.finishRechecking) "Checking your AI once more" else "Saving…",
                    onClick = callbacks.onFinishSetup,
                )
            }
        }

        SetupWizardStep.RESTARTING -> Unit

        SetupWizardStep.READY -> {
            SetupStickyFooter(colors = c) {
                AuraButton(
                    label = "Start chatting",
                    style = AuraButtonStyle.Solid,
                    fullWidth = true,
                    onClick = callbacks.onEnterApp,
                )
            }
        }
    }
}

@Composable
private fun SetupStickyFooter(
    colors: AuraColors,
    content: @Composable () -> Unit,
) {
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .background(colors.bg),
    ) {
        HorizontalDivider(color = colors.hairline)
        Box(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = AuraSpacing.Xl, vertical = AuraSpacing.Md),
        ) {
            content()
        }
    }
}

@Composable
private fun SetupRadioCard(
    title: String,
    subtitle: String,
    icon: ImageVector?,
    selected: Boolean,
    onClick: () -> Unit,
) {
    val c = LocalAuraColors.current
    val shape = RoundedCornerShape(AuraRadius.Lg)
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .heightIn(min = 64.dp)
            .clip(shape)
            .background(if (selected) c.surface2 else Color.Transparent)
            .border(
                width = if (selected) 1.5.dp else 1.dp,
                color = if (selected) c.ink else c.hairlineStrong,
                shape = shape,
            )
            .clickable(role = Role.RadioButton, onClick = onClick)
            .semantics(mergeDescendants = true) {
                this.selected = selected
            }
            .padding(horizontal = AuraSpacing.Lg, vertical = AuraSpacing.Md),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
    ) {
        if (icon != null) {
            Icon(
                imageVector = icon,
                contentDescription = null,
                tint = if (selected) c.ink else c.ink2,
                modifier = Modifier.size(AuraIconSize.Lg),
            )
        }
        Column(
            modifier = Modifier.weight(1f),
            verticalArrangement = Arrangement.spacedBy(2.dp),
        ) {
            Text(
                text = title,
                style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.SemiBold),
                color = c.ink,
            )
            Text(
                text = subtitle,
                style = MaterialTheme.typography.bodySmall,
                color = c.ink2,
            )
        }
        Box(
            modifier = Modifier
                .size(20.dp)
                .clip(CircleShape)
                .border(
                    width = if (selected) 6.dp else 1.5.dp,
                    color = if (selected) c.ink else c.hairlineStrong,
                    shape = CircleShape,
                ),
        )
    }
}

@Composable
private fun SetupModelPickerSheet(
    models: List<AiCheckModelItem>,
    selectedModelId: String,
    onSelectModel: (String) -> Unit,
) {
    val c = LocalAuraColors.current
    var query by remember { mutableStateOf("") }
    var customModel by remember(selectedModelId) { mutableStateOf(selectedModelId) }
    val filtered = remember(models, query) {
        val q = query.trim().lowercase()
        if (q.isEmpty()) {
            models
        } else {
            models.filter { m ->
                m.id.lowercase().contains(q) || m.displayName.orEmpty().lowercase().contains(q)
            }
        }
    }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .verticalScroll(rememberScrollState())
            .padding(horizontal = AuraSpacing.Xl, vertical = AuraSpacing.Md),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
    ) {
        Text(
            text = "Pick a model",
            style = MaterialTheme.typography.titleLarge.copy(fontWeight = FontWeight.SemiBold),
            color = c.ink,
        )
        if (models.size > 5) {
            AuraTextField(
                value = query,
                onValueChange = { query = it },
                placeholder = "Search models",
                singleLine = true,
                containerColor = c.bg,
            )
        }
        if (filtered.isNotEmpty()) {
            Column(modifier = Modifier.fillMaxWidth()) {
                filtered.take(25).forEach { item ->
                    val label = item.displayName?.takeIf { it.isNotBlank() } ?: item.id
                    val meta = buildList {
                        if (item.id != label) add(item.id)
                        if (item.recommended) add("Recommended")
                        if (!item.priceKnown) add("No daily limit")
                    }.joinToString(" · ")
                    AuraListRow(
                        model = AuraListRowModel(
                            title = label,
                            meta = meta.ifBlank { null },
                            leadingIcon = if (item.id == selectedModelId) AuraIcons.Check else null,
                        ),
                        onClick = { onSelectModel(item.id) },
                    )
                }
            }
        } else {
            AuraTextField(
                value = customModel,
                onValueChange = { customModel = it },
                label = "Model name",
                placeholder = "Enter a model name",
                singleLine = true,
                containerColor = c.bg,
            )
            AuraButton(
                label = "Check model",
                style = AuraButtonStyle.Solid,
                fullWidth = true,
                disabled = customModel.isBlank(),
                onClick = { onSelectModel(customModel.trim()) },
            )
        }
    }
}

@Composable
private fun SetupTimeZonePickerSheet(
    selectedTimeZone: String,
    onSelectTimeZone: (String) -> Unit,
) {
    val c = LocalAuraColors.current
    var query by remember { mutableStateOf("") }
    val allZones = remember(selectedTimeZone) {
        buildSetupTimeZoneOptions(selectedTimeZone = selectedTimeZone)
    }
    val filtered = remember(allZones, query) {
        val q = query.trim().lowercase()
        if (q.isEmpty()) {
            allZones.take(30)
        } else {
            allZones.filter { tz ->
                tz.lowercase().contains(q) || tz.replace('_', ' ').lowercase().contains(q)
            }.take(50)
        }
    }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .verticalScroll(rememberScrollState())
            .padding(horizontal = AuraSpacing.Xl, vertical = AuraSpacing.Md),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
    ) {
        Text(
            text = "Choose your time zone",
            style = MaterialTheme.typography.titleLarge.copy(fontWeight = FontWeight.SemiBold),
            color = c.ink,
        )
        AuraTextField(
            value = query,
            onValueChange = { query = it },
            placeholder = "Search city or region",
            singleLine = true,
            containerColor = c.bg,
        )
        Column(modifier = Modifier.fillMaxWidth()) {
            filtered.forEach { tz ->
                AuraListRow(
                    model = AuraListRowModel(
                        title = tz.substringAfterLast('/').replace('_', ' '),
                        meta = tz,
                        leadingIcon = if (tz == selectedTimeZone) AuraIcons.Check else AuraIcons.Clock,
                    ),
                    onClick = { onSelectTimeZone(tz) },
                )
            }
        }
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
