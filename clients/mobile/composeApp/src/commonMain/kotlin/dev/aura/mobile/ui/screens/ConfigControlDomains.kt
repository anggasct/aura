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
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.aura.mobile.protocol.DiscoveredModel
import dev.aura.mobile.protocol.LegacyFileSecretItem
import dev.aura.mobile.protocol.SecretMigrateItemRequest
import dev.aura.mobile.protocol.SecretMigrateResponse
import dev.aura.mobile.protocol.TestConnectionRequest
import dev.aura.mobile.protocol.VaultSecretMeta
import dev.aura.mobile.ui.components.AuraActionButton
import dev.aura.mobile.ui.components.AuraButtonVariant
import dev.aura.mobile.ui.components.AuraConfirmSheet
import dev.aura.mobile.ui.components.AuraModalBottomSheet
import dev.aura.mobile.ui.components.AuraPillChip
import dev.aura.mobile.ui.components.AuraSegmentOption
import dev.aura.mobile.ui.components.AuraSegmentedControl
import dev.aura.mobile.ui.components.SchemaFormEngine
import dev.aura.mobile.ui.components.SchemaSectionForm
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.BUILTIN_MODEL_PROVIDERS
import dev.aura.mobile.ui.state.ConfigControlUiState
import dev.aura.mobile.ui.state.ConfigDocumentParsers
import dev.aura.mobile.ui.state.ConfigPatchBuilders
import dev.aura.mobile.ui.state.ConfigSectionTab
import dev.aura.mobile.ui.state.EmailAccountConfigView
import dev.aura.mobile.ui.state.ExtendedChannelConfigView
import dev.aura.mobile.ui.state.ModelDiscoveryHelpers
import dev.aura.mobile.ui.state.ModelProviderConfig
import dev.aura.mobile.ui.state.ModelRole
import dev.aura.mobile.ui.state.ProviderDiscoveryCache
import dev.aura.mobile.ui.state.SELF_IMPROVE_CONFIG_ZONE_LEVELS
import dev.aura.mobile.ui.state.SELF_IMPROVE_ZONE_LEVELS
import dev.aura.mobile.ui.state.SUPPORTED_MODEL_PROTOCOLS
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.LocalAuraColors
import dev.aura.mobile.ui.theme.LocalAuraMonoFont
import kotlinx.serialization.json.JsonObject

@OptIn(ExperimentalLayoutApi::class)
@Composable
internal fun ProviderFirstModelsBudgetSection(
    state: ConfigControlUiState,
    onValidateAndPreview: (JsonObject, String) -> Unit,
    onTestAndDiscoverProvider: (providerId: String, request: TestConnectionRequest) -> Unit,
    onOpenAddSecret: () -> Unit,
    onOpenLegacyMigration: () -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    val cfg = state.document?.config
    val snapshot = remember(state.activeRevision, cfg) {
        ConfigDocumentParsers.parseModelsBudget(cfg)
    }

    var expandedProviderId by remember(state.activeRevision) {
        mutableStateOf(snapshot.providers.firstOrNull()?.id.orEmpty())
    }
    var connectSheetOpen by remember { mutableStateOf(false) }
    var editingProvider by remember { mutableStateOf<ModelProviderConfig?>(null) }
    var deletingProvider by remember { mutableStateOf<ModelProviderConfig?>(null) }

    var dailyCap by remember(state.activeRevision, cfg) {
        mutableStateOf(SchemaFormEngine.formatUsdMicros(snapshot.dailyBudgetMicros))
    }
    var monthlyCap by remember(state.activeRevision, cfg) {
        mutableStateOf(SchemaFormEngine.formatUsdMicros(snapshot.monthlyBudgetMicros))
    }

    val defByKey = remember(snapshot.definitions) { snapshot.definitions.associateBy { it.key } }
    val primaryLabel = defByKey[snapshot.primaryDefinitionKey]?.model?.ifBlank { snapshot.primaryDefinitionKey } ?: "Unset"
    val fallbackSummary = snapshot.fallbackDefinitionKeys
        .map { key -> defByKey[key]?.model?.ifBlank { key } ?: key }
        .joinToString(", ")
        .ifBlank { "None" }
    val fastLabel = defByKey[snapshot.fastDefinitionKey]?.model?.ifBlank { snapshot.fastDefinitionKey } ?: "Off"

    DomainCard(
        title = "Active Model Roles & Budget",
        subtitle = "1-tap Primary, Fallback, and Fast model roles wire model_routes and adaptive routing automatically.",
    ) {
        FlowRow(
            horizontalArrangement = Arrangement.spacedBy(8.dp),
            verticalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            DomainRolePill(role = "Primary", value = primaryLabel, accent = c.ok)
            DomainRolePill(role = "Fallback", value = fallbackSummary, accent = c.ink2)
            DomainRolePill(role = "Fast", value = fastLabel, accent = c.warn)
        }
        Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(10.dp)) {
            Box(modifier = Modifier.weight(1f)) {
                WizardTextField(
                    label = "DAILY SPEND CAP (USD)",
                    value = dailyCap,
                    onValueChange = { dailyCap = it.filter { ch -> ch.isDigit() || ch == '.' } },
                    placeholder = "10.00",
                    useMono = true,
                )
            }
            Box(modifier = Modifier.weight(1f)) {
                WizardTextField(
                    label = "MONTHLY SPEND CAP (USD)",
                    value = monthlyCap,
                    onValueChange = { monthlyCap = it.filter { ch -> ch.isDigit() || ch == '.' } },
                    placeholder = "100.00",
                    useMono = true,
                )
            }
        }
        AuraActionButton(
            label = "Preview Spend Caps",
            compact = true,
            onClick = {
                val patch = ConfigPatchBuilders.buildRoutingAndBudgetPatch(
                    dailySpendCapUsd = dailyCap.toDoubleOrNull(),
                    monthlySpendCapUsd = monthlyCap.toDoubleOrNull(),
                    existingConfig = cfg,
                )
                onValidateAndPreview(patch, "update spend caps")
            },
        )
    }

    DomainCard(
        title = "Connected Providers (${snapshot.providers.size})",
        subtitle = "Connect any provider once with a vault:// key. Models auto-discover inline with 1-tap role toggles.",
    ) {
        AuraActionButton(
            label = "Connect Provider",
            leadingIcon = AuraIcons.Plus,
            variant = AuraButtonVariant.Primary,
            fullWidth = true,
            onClick = {
                editingProvider = null
                connectSheetOpen = true
            },
        )
        if (snapshot.providers.isEmpty()) {
            Text(
                "No connected providers yet. Tap Connect Provider to configure OpenAI, Anthropic, Gemini, OpenRouter, or a custom endpoint.",
                style = MaterialTheme.typography.bodySmall,
                color = c.ink3,
            )
        } else {
            snapshot.providers.forEach { provider ->
                val isExpanded = expandedProviderId == provider.id
                val providerDefs = snapshot.definitions.filter { it.provider.equals(provider.id, ignoreCase = true) }
                val discovery = state.providerDiscovery[provider.id.lowercase()]
                ConnectedProviderCard(
                    provider = provider,
                    configuredDefinitions = providerDefs,
                    snapshot = snapshot,
                    discovery = discovery,
                    expanded = isExpanded,
                    onToggleExpand = {
                        expandedProviderId = if (isExpanded) "" else provider.id
                        if (!isExpanded && discovery == null) {
                            onTestAndDiscoverProvider(
                                provider.id,
                                TestConnectionRequest(
                                    kind = "models",
                                    provider = provider.id,
                                    protocol = provider.protocol.ifBlank { null },
                                    baseUrl = provider.baseUrl.ifBlank { null },
                                    credentialRef = provider.apiKeyRef.ifBlank { null },
                                    allowPrivateEndpoint = isPrivateHostUrl(provider.baseUrl),
                                ),
                            )
                        }
                    },
                    onConnectAndDiscover = {
                        onTestAndDiscoverProvider(
                            provider.id,
                            TestConnectionRequest(
                                kind = "models",
                                provider = provider.id,
                                protocol = provider.protocol.ifBlank { null },
                                baseUrl = provider.baseUrl.ifBlank { null },
                                credentialRef = provider.apiKeyRef.ifBlank { null },
                                allowPrivateEndpoint = isPrivateHostUrl(provider.baseUrl),
                            ),
                        )
                    },
                    onToggleRole = { model, role ->
                        val patch = ConfigPatchBuilders.buildToggleModelRolePatch(
                            providerId = provider.id,
                            model = model,
                            role = role,
                            existingConfig = cfg,
                            explicitApiKeyRef = provider.apiKeyRef.takeIf { it.isNotBlank() && !SchemaFormEngine.isLegacyFileRef(it) },
                        )
                        onValidateAndPreview(patch, "set ${role.label.lowercase()} model ${model.id}")
                    },
                    onEditProvider = {
                        editingProvider = provider
                        connectSheetOpen = true
                    },
                    onDeleteProvider = { deletingProvider = provider },
                    onOpenLegacyMigration = onOpenLegacyMigration,
                )
            }
        }
    }

    val modelDomainSections = state.sectionsForTab(ConfigSectionTab.MODELS_BUDGET)
    if (modelDomainSections.isNotEmpty()) {
        DomainSchemaAccordionCard(
            title = "All Models, Routes & Usage Pool Caps",
            subtitle = "Fine-tune adaptive routing thresholds, timeouts, circuit breakers, and per-pool budgets.",
            sections = modelDomainSections,
            state = state,
            onValidateAndPreview = onValidateAndPreview,
            onOpenAddSecret = onOpenAddSecret,
            onOpenLegacyMigration = onOpenLegacyMigration,
        )
    }

    AuraModalBottomSheet(
        visible = connectSheetOpen,
        onDismiss = { connectSheetOpen = false },
    ) {
        ConnectProviderSheetContent(
            existing = editingProvider,
            secrets = state.secrets,
            onOpenAddSecret = onOpenAddSecret,
            onOpenLegacyMigration = onOpenLegacyMigration,
            onSaveAndDiscover = { id, protocol, baseUrl, apiKeyRef ->
                connectSheetOpen = false
                val patch = ConfigPatchBuilders.buildUpsertProviderPatch(
                    providerId = id,
                    protocol = protocol,
                    baseUrl = baseUrl,
                    apiKeyRef = apiKeyRef,
                    originalProviderId = editingProvider?.id,
                    existingConfig = cfg,
                )
                onValidateAndPreview(patch, "connect provider $id")
                onTestAndDiscoverProvider(
                    id,
                    TestConnectionRequest(
                        kind = "models",
                        provider = id,
                        protocol = protocol,
                        baseUrl = baseUrl,
                        credentialRef = apiKeyRef.ifBlank { null },
                        allowPrivateEndpoint = isPrivateHostUrl(baseUrl),
                    ),
                )
                expandedProviderId = id
            },
        )
    }

    deletingProvider?.let { target ->
        AuraConfirmSheet(
            visible = true,
            title = "Disconnect provider ${target.id}?",
            message = "Removes models.providers.${target.id}. Existing definitions referencing this provider should be updated first.",
            confirmLabel = "Disconnect",
            confirmVariant = AuraButtonVariant.Destructive,
            onDismiss = { deletingProvider = null },
            onConfirm = {
                val id = target.id
                deletingProvider = null
                onValidateAndPreview(
                    ConfigPatchBuilders.buildDeleteProviderPatch(id, existingConfig = cfg),
                    "delete provider $id",
                )
            },
        )
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun ConnectedProviderCard(
    provider: ModelProviderConfig,
    configuredDefinitions: List<dev.aura.mobile.ui.state.ModelDefinitionConfig>,
    snapshot: dev.aura.mobile.ui.state.ModelsBudgetSnapshot,
    discovery: ProviderDiscoveryCache?,
    expanded: Boolean,
    onToggleExpand: () -> Unit,
    onConnectAndDiscover: () -> Unit,
    onToggleRole: (DiscoveredModel, ModelRole) -> Unit,
    onEditProvider: () -> Unit,
    onDeleteProvider: () -> Unit,
    onOpenLegacyMigration: () -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    var searchQuery by remember(provider.id) { mutableStateOf("") }
    var showCustomModelInput by remember(provider.id) { mutableStateOf(false) }
    var customModelId by remember(provider.id) { mutableStateOf("") }

    val hasLegacyFileRef = SchemaFormEngine.isLegacyFileRef(provider.apiKeyRef)
    val discoveredList = discovery?.models.orEmpty()
    val mergedCatalog = remember(discoveredList, configuredDefinitions) {
        val seenIds = LinkedHashSet<String>()
        val out = ArrayList<DiscoveredModel>()
        for (m in discoveredList) {
            if (seenIds.add(m.id)) out.add(m)
        }
        for (d in configuredDefinitions) {
            if (d.model.isNotBlank() && seenIds.add(d.model)) {
                out.add(
                    DiscoveredModel(
                        id = d.model,
                        contextTokens = d.contextTokens,
                        recommendedProtocol = d.protocol,
                    ),
                )
            }
        }
        out
    }
    val filteredCatalog = remember(mergedCatalog, searchQuery) {
        ModelDiscoveryHelpers.filterModels(mergedCatalog, searchQuery)
    }
    val defKeyByModelId = remember(configuredDefinitions) {
        configuredDefinitions.associate { it.model to it.key }
    }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Md))
            .background(c.bg)
            .border(1.dp, if (expanded) c.hairlineStrong else c.hairline, RoundedCornerShape(AuraRadius.Md))
            .padding(12.dp),
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .heightIn(min = 48.dp)
                .clickable(role = Role.Button, onClick = onToggleExpand),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                Text(
                    provider.id,
                    style = TextStyle(fontFamily = mono, fontSize = 14.sp, fontWeight = FontWeight.SemiBold, color = c.ink),
                )
                Text(
                    "${provider.protocol} · ${provider.baseUrl}",
                    style = TextStyle(fontFamily = mono, fontSize = 11.sp, color = c.ink3),
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
            Row(verticalAlignment = Alignment.CenterVertically) {
                IconButton(onClick = onEditProvider, modifier = Modifier.size(48.dp)) {
                    Icon(AuraIcons.RenamePencil, contentDescription = "Edit ${provider.id}", tint = c.ink2, modifier = Modifier.size(16.dp))
                }
                IconButton(onClick = onDeleteProvider, modifier = Modifier.size(48.dp)) {
                    Icon(AuraIcons.Trash, contentDescription = "Delete ${provider.id}", tint = c.danger, modifier = Modifier.size(16.dp))
                }
                Icon(
                    if (expanded) AuraIcons.ChevronUp else AuraIcons.ChevronDown,
                    contentDescription = null,
                    tint = c.ink3,
                    modifier = Modifier.size(18.dp),
                )
            }
        }

        FlowRow(
            horizontalArrangement = Arrangement.spacedBy(6.dp),
            verticalArrangement = Arrangement.spacedBy(4.dp),
        ) {
            if (hasLegacyFileRef) {
                AuraPillChip(
                    label = "Legacy file:// · Migrate",
                    compact = true,
                    selected = true,
                    accentColor = c.warn,
                    onClick = onOpenLegacyMigration,
                )
            } else if (provider.apiKeyRef.isNotBlank()) {
                DomainBadge(text = provider.apiKeyRef, accent = c.ok)
            } else {
                DomainBadge(text = "No API key ref", accent = c.ink3)
            }
            if (discovery?.ok == true) {
                DomainBadge(text = "${discovery.models.size} models · ${discovery.latencyMs}ms", accent = c.ok)
            }
        }

        if (expanded) {
            HorizontalDivider(color = c.hairline)
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                AuraActionButton(
                    label = if (discovery?.loading == true) "Discovering…" else "Connect & Discover",
                    leadingIcon = AuraIcons.Plug,
                    compact = true,
                    enabled = discovery?.loading != true,
                    onClick = onConnectAndDiscover,
                )
                AuraPillChip(
                    label = "+ Custom Model ID…",
                    compact = true,
                    selected = showCustomModelInput,
                    onClick = { showCustomModelInput = !showCustomModelInput },
                )
            }

            if (!discovery?.error.isNullOrBlank()) {
                DomainStatusBanner(text = discovery?.error.orEmpty(), isError = true)
            } else if (discovery != null && !discovery.discoverySupported) {
                DomainStatusBanner(
                    text = discovery.discoveryNote?.ifBlank { null }
                        ?: "Endpoint does not publish /models. Enter a Custom Model ID below.",
                    isError = false,
                )
            }

            if (mergedCatalog.size > 4) {
                WizardTextField(
                    label = "SEARCH MODELS",
                    value = searchQuery,
                    onValueChange = { searchQuery = it },
                    placeholder = "Filter by model ID or provider…",
                    useMono = true,
                )
            }

            filteredCatalog.take(25).forEach { model ->
                val defKey = defKeyByModelId[model.id]
                val isPrimary = defKey != null && snapshot.primaryDefinitionKey == defKey
                val fallbackIdx = if (defKey != null) snapshot.fallbackDefinitionKeys.indexOf(defKey) else -1
                val isFallback = fallbackIdx >= 0
                val isFast = defKey != null && snapshot.fastDefinitionKey == defKey

                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(AuraRadius.Sm))
                        .background(c.surface)
                        .border(
                            width = if (isPrimary || isFallback || isFast) 1.5.dp else 1.dp,
                            color = if (isPrimary) c.ok.copy(alpha = 0.7f) else c.hairline,
                            shape = RoundedCornerShape(AuraRadius.Sm),
                        )
                        .padding(10.dp),
                    verticalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                    Text(
                        model.displayName?.takeIf { it.isNotBlank() } ?: model.id,
                        style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold),
                        color = c.ink,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                    if (!model.displayName.isNullOrBlank() && model.displayName != model.id) {
                        Text(
                            model.id,
                            style = TextStyle(fontFamily = mono, fontSize = 11.sp, color = c.ink3),
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                        )
                    }
                    FlowRow(
                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                        verticalArrangement = Arrangement.spacedBy(4.dp),
                    ) {
                        ModelDiscoveryHelpers.formatContextTokensBadge(model.contextTokens)?.let {
                            DomainBadge(text = it, accent = c.ink2)
                        }
                        if (model.capabilities?.vision == true) DomainBadge(text = "Vision", accent = c.ink2)
                        if (model.capabilities?.tools == true) DomainBadge(text = "Tools", accent = c.ink2)
                        if (model.capabilities?.reasoning == true) DomainBadge(text = "Reasoning", accent = c.ink2)
                    }
                    FlowRow(
                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                        verticalArrangement = Arrangement.spacedBy(2.dp),
                    ) {
                        AuraPillChip(
                            label = "Primary",
                            selected = isPrimary,
                            accentColor = c.ok,
                            onClick = { onToggleRole(model, ModelRole.PRIMARY) },
                        )
                        AuraPillChip(
                            label = if (isFallback) "Fallback #${fallbackIdx + 1}" else "Fallback",
                            selected = isFallback,
                            onClick = { onToggleRole(model, ModelRole.FALLBACK) },
                        )
                        AuraPillChip(
                            label = "Fast",
                            selected = isFast,
                            accentColor = c.warn,
                            onClick = { onToggleRole(model, ModelRole.FAST) },
                        )
                    }
                }
            }

            val shouldShowCustomFallback = showCustomModelInput ||
                (discovery != null && (!discovery.discoverySupported || (discovery.ok && discovery.models.isEmpty()))) ||
                !discovery?.error.isNullOrBlank()

            if (shouldShowCustomFallback) {
                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(AuraRadius.Sm))
                        .background(c.surface2)
                        .padding(10.dp),
                    verticalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    Text(
                        "Custom Model ID Fallback",
                        style = MaterialTheme.typography.labelLarge,
                        color = c.ink,
                    )
                    WizardTextField(
                        label = "MODEL ID",
                        value = customModelId,
                        onValueChange = { customModelId = it },
                        placeholder = "e.g. my-custom-model-v1",
                        useMono = true,
                    )
                    FlowRow(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                        for (role in ModelRole.entries) {
                            AuraPillChip(
                                label = "Set ${role.label}",
                                enabled = customModelId.isNotBlank(),
                                onClick = {
                                    val customModel = DiscoveredModel(
                                        id = customModelId.trim(),
                                        recommendedProtocol = provider.protocol,
                                    )
                                    onToggleRole(customModel, role)
                                    customModelId = ""
                                    showCustomModelInput = false
                                },
                            )
                        }
                    }
                }
            }
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun ConnectProviderSheetContent(
    existing: ModelProviderConfig?,
    secrets: List<VaultSecretMeta>,
    onOpenAddSecret: () -> Unit,
    onOpenLegacyMigration: () -> Unit,
    onSaveAndDiscover: (id: String, protocol: String, baseUrl: String, apiKeyRef: String) -> Unit,
) {
    val c = LocalAuraColors.current
    var providerId by remember(existing) { mutableStateOf(existing?.id ?: "openai") }
    var protocol by remember(existing) { mutableStateOf(existing?.protocol?.ifBlank { "openai_responses" } ?: "openai_responses") }
    var baseUrl by remember(existing) { mutableStateOf(existing?.baseUrl ?: "https://api.openai.com/v1") }
    var apiKeyRef by remember(existing) { mutableStateOf(existing?.apiKeyRef.orEmpty()) }
    val validId = ConfigPatchBuilders.isValidModelKey(providerId)
    val blockedFileRef = SchemaFormEngine.isLegacyFileRef(apiKeyRef)

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .verticalScroll(rememberScrollState())
            .padding(horizontal = 18.dp, vertical = 14.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        Text(
            if (existing == null) "Connect LLM Provider" else "Edit Provider ${existing.id}",
            style = MaterialTheme.typography.headlineSmall,
            color = c.ink,
        )
        FlowRow(
            horizontalArrangement = Arrangement.spacedBy(8.dp),
            verticalArrangement = Arrangement.spacedBy(2.dp),
        ) {
            BUILTIN_MODEL_PROVIDERS.forEach { preset ->
                AuraPillChip(
                    label = preset.label,
                    selected = providerId.equals(preset.id, ignoreCase = true),
                    onClick = {
                        providerId = preset.id
                        protocol = preset.protocol
                        baseUrl = preset.baseUrl
                    },
                )
            }
        }
        WizardTextField(
            label = "PROVIDER ID",
            value = providerId,
            onValueChange = { providerId = it.trim().lowercase() },
            placeholder = "openrouter",
            useMono = true,
        )
        WizardTextField(
            label = "BASE URL",
            value = baseUrl,
            onValueChange = { baseUrl = it },
            placeholder = "https://openrouter.ai/api/v1",
            useMono = true,
        )
        Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
            Text("PROTOCOL", style = MaterialTheme.typography.labelSmall, color = c.ink3)
            FlowRow(
                horizontalArrangement = Arrangement.spacedBy(6.dp),
                verticalArrangement = Arrangement.spacedBy(2.dp),
            ) {
                SUPPORTED_MODEL_PROTOCOLS.forEach { (id, label) ->
                    AuraPillChip(
                        label = label,
                        compact = true,
                        selected = protocol == id,
                        onClick = { protocol = id },
                    )
                }
            }
        }
        VaultOnlySecretPicker(
            label = "PROVIDER API KEY (vault:// ONLY)",
            value = apiKeyRef,
            onValueChange = { apiKeyRef = it },
            secrets = secrets,
            onOpenAddSecret = onOpenAddSecret,
            onOpenLegacyMigration = onOpenLegacyMigration,
        )
        AuraActionButton(
            label = "Save & Auto-Discover Models",
            variant = AuraButtonVariant.Primary,
            fullWidth = true,
            enabled = validId && baseUrl.isNotBlank() && !blockedFileRef,
            onClick = { onSaveAndDiscover(providerId.trim().lowercase(), protocol, baseUrl.trim(), apiKeyRef.trim()) },
        )
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
internal fun VaultOnlySecretPicker(
    label: String,
    value: String,
    onValueChange: (String) -> Unit,
    secrets: List<VaultSecretMeta>,
    onOpenAddSecret: () -> Unit,
    onOpenLegacyMigration: (() -> Unit)? = null,
) {
    val c = LocalAuraColors.current
    val isLegacyFile = SchemaFormEngine.isLegacyFileRef(value)
    Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
        Text(label, style = MaterialTheme.typography.labelSmall, color = c.ink3)
        if (isLegacyFile) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(AuraRadius.Sm))
                    .background(c.warnBg)
                    .padding(10.dp),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Text(
                    "Legacy file:// detected. Migrate to vault:// before saving.",
                    style = MaterialTheme.typography.labelSmall,
                    color = c.warn,
                    modifier = Modifier.weight(1f),
                )
                if (onOpenLegacyMigration != null) {
                    AuraPillChip(
                        label = "Migrate",
                        compact = true,
                        onClick = onOpenLegacyMigration,
                    )
                }
            }
        }
        FlowRow(
            horizontalArrangement = Arrangement.spacedBy(8.dp),
            verticalArrangement = Arrangement.spacedBy(2.dp),
        ) {
            AuraPillChip(
                label = "None",
                selected = value.isBlank(),
                onClick = { onValueChange("") },
            )
            secrets.forEach { item ->
                val ref = "vault://${item.name}"
                AuraPillChip(
                    label = item.name,
                    selected = value == ref,
                    onClick = { onValueChange(ref) },
                )
            }
            AuraPillChip(
                label = "Add to Vault",
                leadingIcon = AuraIcons.Plus,
                onClick = onOpenAddSecret,
            )
        }
    }
}

@Composable
internal fun LegacyFileSecretsBanner(
    legacySecrets: List<LegacyFileSecretItem>,
    onOpenMigrationSheet: () -> Unit,
) {
    if (legacySecrets.isEmpty()) return
    val c = LocalAuraColors.current
    val readyCount = legacySecrets.count { it.status == "ready" && !it.locked }
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Md))
            .background(c.warnBg)
            .border(1.dp, c.warn.copy(alpha = 0.45f), RoundedCornerShape(AuraRadius.Md))
            .padding(14.dp),
        horizontalArrangement = Arrangement.SpaceBetween,
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(3.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                Icon(AuraIcons.AlertTriangle, contentDescription = null, tint = c.warn, modifier = Modifier.size(16.dp))
                Text(
                    "${legacySecrets.size} Legacy file:// Secret(s) Detected",
                    style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold),
                    color = c.warn,
                )
            }
            Text(
                "$readyCount ready for guided biometric migration into AES-256-GCM vault://.",
                style = MaterialTheme.typography.bodySmall,
                color = c.ink2,
            )
        }
        Spacer(modifier = Modifier.width(10.dp))
        AuraActionButton(
            label = "Migrate",
            variant = AuraButtonVariant.Primary,
            dense = true,
            onClick = onOpenMigrationSheet,
        )
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
internal fun GuidedLegacyMigrationSheetContent(
    legacySecrets: List<LegacyFileSecretItem>,
    inProgress: Boolean,
    result: SecretMigrateResponse?,
    error: String?,
    onMigrate: (items: List<SecretMigrateItemRequest>, verifyConnectivity: Boolean) -> Unit,
    onClose: () -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    var step by remember(result) { mutableStateOf(if (result != null) 3 else 1) }
    var verifyConnectivity by remember { mutableStateOf(true) }
    val selectedIds = remember(legacySecrets) {
        mutableStateMapOf<String, Boolean>().apply {
            legacySecrets.forEach { put(it.sourceId, it.status == "ready" && !it.locked) }
        }
    }
    val vaultNames = remember(legacySecrets) {
        mutableStateMapOf<String, String>().apply {
            legacySecrets.forEach { put(it.sourceId, it.suggestedVaultName) }
        }
    }
    val scopes = remember(legacySecrets) {
        mutableStateMapOf<String, String>().apply {
            legacySecrets.forEach { put(it.sourceId, "global") }
        }
    }

    val chosenItems = legacySecrets.filter { selectedIds[it.sourceId] == true && it.status == "ready" && !it.locked }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .verticalScroll(rememberScrollState())
            .padding(horizontal = 18.dp, vertical = 14.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        Text(
            "Guided Vault Migration · Step $step of 3",
            style = MaterialTheme.typography.headlineSmall,
            color = c.ink,
        )
        if (!error.isNullOrBlank()) {
            DomainStatusBanner(text = error, isError = true)
        }

        when {
            result != null || step == 3 -> {
                val res = result
                if (res != null) {
                    DomainStatusBanner(
                        text = "Migrated ${res.migrated.size} secret(s) at rev #${res.revision}. Reloaded: ${res.reloadedSubsystems.joinToString(", ").ifBlank { "none" }}",
                        isError = false,
                    )
                    res.migrated.forEach { item ->
                        Column(
                            modifier = Modifier
                                .fillMaxWidth()
                                .clip(RoundedCornerShape(AuraRadius.Sm))
                                .background(c.surface2)
                                .padding(12.dp),
                            verticalArrangement = Arrangement.spacedBy(6.dp),
                        ) {
                            Text(
                                "vault://${item.targetVaultName} (${item.fingerprint})",
                                style = TextStyle(fontFamily = mono, fontSize = 12.sp, fontWeight = FontWeight.SemiBold, color = c.ink),
                            )
                            item.connectivity?.let { conn ->
                                if (conn.tested) {
                                    Text(
                                        if (conn.ok) "Connectivity OK (${conn.latencyMs}ms)" else "Connectivity check: ${conn.message}",
                                        style = MaterialTheme.typography.labelSmall,
                                        color = if (conn.ok) c.ok else c.warn,
                                    )
                                }
                            }
                            Text(
                                "Safe Host Shred: ${item.shredGuidance.cliCmd}",
                                style = TextStyle(fontFamily = mono, fontSize = 11.sp, color = c.ink2),
                            )
                            if (item.shredGuidance.linuxCmd.isNotBlank()) {
                                Text(
                                    item.shredGuidance.linuxCmd,
                                    style = TextStyle(fontFamily = mono, fontSize = 10.5.sp, color = c.ink3),
                                )
                            }
                            if (item.shredGuidance.yamlCleanupRequired) {
                                Text(
                                    "Update aura.yaml in Git to replace legacy file:// entries.",
                                    style = MaterialTheme.typography.labelSmall,
                                    color = c.warn,
                                )
                            }
                        }
                    }
                }
                AuraActionButton(
                    label = "Done",
                    variant = AuraButtonVariant.Primary,
                    fullWidth = true,
                    onClick = onClose,
                )
            }

            step == 1 -> {
                Text(
                    "Step 1: Review detected file:// secret references. Plaintext bytes stay strictly on the server and are never sent to this device.",
                    style = MaterialTheme.typography.bodySmall,
                    color = c.ink2,
                )
                legacySecrets.forEach { item ->
                    val ready = item.status == "ready" && !item.locked
                    val checked = selectedIds[item.sourceId] == true
                    Column(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(AuraRadius.Sm))
                            .background(c.bg)
                            .border(1.dp, if (checked) c.ok.copy(alpha = 0.5f) else c.hairline, RoundedCornerShape(AuraRadius.Sm))
                            .padding(10.dp),
                        verticalArrangement = Arrangement.spacedBy(6.dp),
                    ) {
                        Row(
                            modifier = Modifier.fillMaxWidth().heightIn(min = 48.dp),
                            horizontalArrangement = Arrangement.SpaceBetween,
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                                Text(
                                    item.displayPath.ifBlank { item.basename },
                                    style = TextStyle(fontFamily = mono, fontSize = 12.sp, fontWeight = FontWeight.SemiBold, color = c.ink),
                                )
                                Text(
                                    "${item.configPaths.joinToString(", ")} · ${item.fileFingerprint.ifBlank { item.status }}",
                                    style = TextStyle(fontFamily = mono, fontSize = 10.5.sp, color = c.ink3),
                                )
                            }
                            if (ready) {
                                Switch(
                                    checked = checked,
                                    onCheckedChange = { selectedIds[item.sourceId] = it },
                                )
                            } else {
                                DomainBadge(text = item.status, accent = c.warn)
                            }
                        }
                        if (ready && checked) {
                            WizardTextField(
                                label = "TARGET VAULT NAME",
                                value = vaultNames[item.sourceId].orEmpty(),
                                onValueChange = { vaultNames[item.sourceId] = it.trim().lowercase() },
                                placeholder = item.suggestedVaultName,
                                useMono = true,
                            )
                            AuraSegmentedControl(
                                options = listOf(
                                    AuraSegmentOption("global", "Global (Mesh)"),
                                    AuraSegmentOption("node_local", "Node Local"),
                                ),
                                selected = scopes[item.sourceId] ?: "global",
                                onSelect = { scopes[item.sourceId] = it },
                                compact = true,
                            )
                        }
                    }
                }
                Row(
                    modifier = Modifier.fillMaxWidth().heightIn(min = 48.dp),
                    horizontalArrangement = Arrangement.SpaceBetween,
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Text("Verify live connectivity after migration", style = MaterialTheme.typography.bodyMedium, color = c.ink)
                    Switch(checked = verifyConnectivity, onCheckedChange = { verifyConnectivity = it })
                }
                AuraActionButton(
                    label = "Continue to Biometric Sign (${chosenItems.size})",
                    variant = AuraButtonVariant.Primary,
                    fullWidth = true,
                    enabled = chosenItems.isNotEmpty(),
                    onClick = { step = 2 },
                )
            }

            else -> {
                Text(
                    "Step 2: Hardware biometric verification (aura-config-apply-v1) will encrypt ${chosenItems.size} file secret(s) into SQLite vault://, rewrite config atomically, and hot-reload affected subsystems.",
                    style = MaterialTheme.typography.bodySmall,
                    color = c.ink2,
                )
                chosenItems.forEach { item ->
                    val targetName = vaultNames[item.sourceId]?.ifBlank { item.suggestedVaultName } ?: item.suggestedVaultName
                    Text(
                        "${item.basename} -> vault://$targetName (${scopes[item.sourceId] ?: "global"})",
                        style = TextStyle(fontFamily = mono, fontSize = 11.5.sp, color = c.ink),
                    )
                }
                Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                    AuraActionButton(
                        label = "Back",
                        fullWidth = true,
                        enabled = !inProgress,
                        onClick = { step = 1 },
                        modifier = Modifier.weight(1f),
                    )
                    AuraActionButton(
                        label = if (inProgress) "Verifying…" else "Verify & Migrate",
                        leadingIcon = AuraIcons.Lock,
                        variant = AuraButtonVariant.Primary,
                        fullWidth = true,
                        enabled = !inProgress && chosenItems.isNotEmpty(),
                        onClick = {
                            val reqItems = chosenItems.map { item ->
                                SecretMigrateItemRequest(
                                    sourceId = item.sourceId,
                                    targetVaultName = vaultNames[item.sourceId]?.ifBlank { item.suggestedVaultName }
                                        ?: item.suggestedVaultName,
                                    meshScope = scopes[item.sourceId] ?: "global",
                                    expectedContentSha256 = item.contentSha256,
                                )
                            }
                            onMigrate(reqItems, verifyConnectivity)
                        },
                        modifier = Modifier.weight(1.4f),
                    )
                }
            }
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
internal fun SelfImprovementCuratedSection(
    state: ConfigControlUiState,
    onValidateAndPreview: (JsonObject, String) -> Unit,
    onOpenAddSecret: () -> Unit,
    onOpenLegacyMigration: () -> Unit,
) {
    val c = LocalAuraColors.current
    val cfg = state.document?.config
    val initial = remember(state.activeRevision, cfg) {
        ConfigDocumentParsers.parseSelfImprovement(cfg)
    }
    var draft by remember(state.activeRevision, cfg) { mutableStateOf(initial) }
    var budgetUsdText by remember(state.activeRevision, cfg) {
        mutableStateOf(SchemaFormEngine.formatUsdMicros(initial.perProposalBudgetMicros))
    }
    val modelRoutes = remember(cfg) { SchemaFormEngine.resolveDynamicModelRoutes(cfg) }
    val broadcastAliases = remember(cfg) { SchemaFormEngine.resolveDynamicBroadcastAliases(cfg) }

    DomainCard(
        title = "Self-Improvement Engine",
        subtitle = "Hot-reloads live via selfImprovementReloadHook. Enabling, widening zone autonomy, or disabling the benchmark gate enforces biometric step-up.",
    ) {
        Row(
            modifier = Modifier.fillMaxWidth().heightIn(min = 48.dp),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Column(modifier = Modifier.weight(1f)) {
                Text("Enable Self-Improvement", style = MaterialTheme.typography.titleSmall, color = c.ink)
                Text("Run scheduled proposal and curation cycles automatically.", style = MaterialTheme.typography.bodySmall, color = c.ink3)
            }
            Switch(checked = draft.enabled, onCheckedChange = { draft = draft.copy(enabled = it) })
        }

        Row(
            modifier = Modifier.fillMaxWidth().heightIn(min = 48.dp),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Column(modifier = Modifier.weight(1f)) {
                Text("Benchmark Gate", style = MaterialTheme.typography.titleSmall, color = c.ink)
                Text("Require A/B benchmark proof before promoting proposals.", style = MaterialTheme.typography.bodySmall, color = c.ink3)
            }
            Switch(
                checked = draft.benchmarkGateEnabled,
                onCheckedChange = { draft = draft.copy(benchmarkGateEnabled = it) },
            )
        }

        HorizontalDivider(color = c.hairline)
        Text("AUTONOMY ZONES (auto_if_proven = AUTO-PROMOTE WHEN PROVEN)", style = MaterialTheme.typography.labelSmall, color = c.ink3)

        SelfImproveZoneSelector(
            label = "Skills Zone",
            selected = draft.zoneSkills,
            options = SELF_IMPROVE_ZONE_LEVELS,
            onSelect = { draft = draft.copy(zoneSkills = it) },
        )
        SelfImproveZoneSelector(
            label = "Routines Zone",
            selected = draft.zoneRoutines,
            options = SELF_IMPROVE_ZONE_LEVELS,
            onSelect = { draft = draft.copy(zoneRoutines = it) },
        )
        SelfImproveZoneSelector(
            label = "Instructions Zone",
            selected = draft.zoneInstructions,
            options = SELF_IMPROVE_ZONE_LEVELS,
            onSelect = { draft = draft.copy(zoneInstructions = it) },
        )
        SelfImproveZoneSelector(
            label = "Curation Zone",
            selected = draft.zoneCuration,
            options = SELF_IMPROVE_ZONE_LEVELS,
            onSelect = { draft = draft.copy(zoneCuration = it) },
        )
        SelfImproveZoneSelector(
            label = "Configuration Zone (Hard-Capped at Propose Only)",
            selected = draft.zoneConfiguration,
            options = SELF_IMPROVE_CONFIG_ZONE_LEVELS,
            onSelect = { draft = draft.copy(zoneConfiguration = it) },
        )

        HorizontalDivider(color = c.hairline)
        Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(10.dp)) {
            Box(modifier = Modifier.weight(1f)) {
                WizardTextField(
                    label = "MAX PROPOSALS / CYCLE (1..5)",
                    value = draft.maxProposalsPerCycle.toString(),
                    onValueChange = { raw ->
                        raw.filter(Char::isDigit).toIntOrNull()?.let { n ->
                            draft = draft.copy(maxProposalsPerCycle = n.coerceIn(1, 5))
                        }
                    },
                    placeholder = "2",
                    useMono = true,
                )
            }
            Box(modifier = Modifier.weight(1f)) {
                WizardTextField(
                    label = "PER-PROPOSAL BUDGET ($0.05..$5)",
                    value = budgetUsdText,
                    onValueChange = { raw ->
                        budgetUsdText = raw.filter { it.isDigit() || it == '.' }
                        SchemaFormEngine.parseUsdMicros(budgetUsdText)?.let { micros ->
                            draft = draft.copy(perProposalBudgetMicros = micros.coerceIn(50_000L, 5_000_000L))
                        }
                    },
                    placeholder = "0.50",
                    useMono = true,
                )
            }
        }

        Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(10.dp)) {
            Box(modifier = Modifier.weight(1f)) {
                WizardTextField("CYCLE INTERVAL", draft.cycleInterval, { draft = draft.copy(cycleInterval = it) }, "24h", useMono = true)
            }
            Box(modifier = Modifier.weight(1f)) {
                WizardTextField("CURATION INTERVAL", draft.curationInterval, { draft = draft.copy(curationInterval = it) }, "168h", useMono = true)
            }
        }
        Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(10.dp)) {
            Box(modifier = Modifier.weight(1f)) {
                WizardTextField("PASS INTERVAL", draft.passInterval, { draft = draft.copy(passInterval = it) }, "5m", useMono = true)
            }
            Box(modifier = Modifier.weight(1f)) {
                WizardTextField("APPROVAL TTL", draft.approvalTtl, { draft = draft.copy(approvalTtl = it) }, "168h", useMono = true)
            }
        }
        Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(10.dp)) {
            Box(modifier = Modifier.weight(1f)) {
                WizardTextField(
                    "STALE SKILL DAYS",
                    draft.staleSkillDays.toString(),
                    { raw -> raw.filter(Char::isDigit).toIntOrNull()?.let { draft = draft.copy(staleSkillDays = it.coerceIn(7, 365)) } },
                    "30",
                    useMono = true,
                )
            }
            Box(modifier = Modifier.weight(1f)) {
                WizardTextField(
                    "STALE ROUTINE DAYS",
                    draft.staleRoutineDays.toString(),
                    { raw -> raw.filter(Char::isDigit).toIntOrNull()?.let { draft = draft.copy(staleRoutineDays = it.coerceIn(7, 365)) } },
                    "30",
                    useMono = true,
                )
            }
        }
        Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(10.dp)) {
            Box(modifier = Modifier.weight(1f)) {
                WizardTextField(
                    "REJECT COOLDOWN",
                    draft.rejectCooldownOccurrences.toString(),
                    { raw -> raw.filter(Char::isDigit).toIntOrNull()?.let { draft = draft.copy(rejectCooldownOccurrences = it.coerceIn(1, 1000)) } },
                    "3",
                    useMono = true,
                )
            }
            Box(modifier = Modifier.weight(1f)) {
                WizardTextField("LOG RETENTION", draft.logRetention, { draft = draft.copy(logRetention = it) }, "720h", useMono = true)
            }
        }

        Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
            Text("PROPOSER MODEL ROUTE", style = MaterialTheme.typography.labelSmall, color = c.ink3)
            FlowRow(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                AuraPillChip(label = "Default", compact = true, selected = draft.proposerModelRoute.isBlank(), onClick = { draft = draft.copy(proposerModelRoute = "") })
                modelRoutes.forEach { r ->
                    AuraPillChip(label = r, compact = true, selected = draft.proposerModelRoute == r, onClick = { draft = draft.copy(proposerModelRoute = r) })
                }
            }
        }
        Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
            Text("REVIEWER MODEL ROUTE", style = MaterialTheme.typography.labelSmall, color = c.ink3)
            FlowRow(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                AuraPillChip(label = "Default", compact = true, selected = draft.reviewerModelRoute.isBlank(), onClick = { draft = draft.copy(reviewerModelRoute = "") })
                modelRoutes.forEach { r ->
                    AuraPillChip(label = r, compact = true, selected = draft.reviewerModelRoute == r, onClick = { draft = draft.copy(reviewerModelRoute = r) })
                }
            }
        }
        if (broadcastAliases.isNotEmpty()) {
            Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                Text("DESTINATION ALIAS", style = MaterialTheme.typography.labelSmall, color = c.ink3)
                FlowRow(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                    AuraPillChip(label = "Default", compact = true, selected = draft.destinationAlias.isBlank(), onClick = { draft = draft.copy(destinationAlias = "") })
                    broadcastAliases.forEach { a ->
                        AuraPillChip(label = a, compact = true, selected = draft.destinationAlias == a, onClick = { draft = draft.copy(destinationAlias = a) })
                    }
                }
            }
        } else {
            WizardTextField("DESTINATION ALIAS", draft.destinationAlias, { draft = draft.copy(destinationAlias = it) }, "owner", useMono = true)
        }

        HorizontalDivider(color = c.hairline)
        Row(
            modifier = Modifier.fillMaxWidth().heightIn(min = 48.dp),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Text("Limitations Journal Enabled", style = MaterialTheme.typography.bodyMedium, color = c.ink)
            Switch(checked = draft.limitationsEnabled, onCheckedChange = { draft = draft.copy(limitationsEnabled = it) })
        }

        AuraActionButton(
            label = "Preview & Apply Self-Improvement",
            variant = AuraButtonVariant.Primary,
            fullWidth = true,
            onClick = {
                val patch = ConfigPatchBuilders.buildSelfImprovementPatch(draft, existingConfig = cfg)
                onValidateAndPreview(patch, "update self-improvement settings")
            },
        )
    }

    val siSections = state.sectionsForTab(ConfigSectionTab.SELF_IMPROVEMENT)
    if (siSections.isNotEmpty()) {
        DomainSchemaAccordionCard(
            title = "Full Schema Fields (Self-Improvement & Limitations)",
            subtitle = "Inspect and edit every underlying schema field and provenance lock.",
            sections = siSections,
            state = state,
            onValidateAndPreview = onValidateAndPreview,
            onOpenAddSecret = onOpenAddSecret,
            onOpenLegacyMigration = onOpenLegacyMigration,
        )
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun SelfImproveZoneSelector(
    label: String,
    selected: String,
    options: List<String>,
    onSelect: (String) -> Unit,
) {
    val c = LocalAuraColors.current
    Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
        Text(label, style = MaterialTheme.typography.labelSmall, color = c.ink2)
        FlowRow(
            horizontalArrangement = Arrangement.spacedBy(6.dp),
            verticalArrangement = Arrangement.spacedBy(2.dp),
        ) {
            options.forEach { opt ->
                val pretty = when (opt) {
                    "off" -> "Off"
                    "propose_only" -> "Propose"
                    "build_and_approve" -> "Build & Approve"
                    "auto_if_proven" -> "Auto If Proven"
                    else -> opt
                }
                AuraPillChip(
                    label = pretty,
                    compact = true,
                    selected = selected == opt,
                    accentColor = if (opt == "auto_if_proven") c.warn else null,
                    onClick = { onSelect(opt) },
                )
            }
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
internal fun FullMultiChannelsSection(
    state: ConfigControlUiState,
    onValidateAndPreview: (JsonObject, String) -> Unit,
    onTestConnection: (TestConnectionRequest) -> Unit,
    onOpenAddSecret: () -> Unit,
    onOpenLegacyMigration: () -> Unit,
) {
    val c = LocalAuraColors.current
    val cfg = state.document?.config
    var channelKind by remember(state.activeRevision) { mutableStateOf("telegram") }
    val initial = remember(state.activeRevision, cfg, channelKind) {
        ConfigDocumentParsers.parseExtendedChannel(cfg, channelKind)
    }
    var draft by remember(state.activeRevision, cfg, channelKind) { mutableStateOf(initial) }

    DomainCard(
        title = "Messaging Channels (Full Multi-Channel)",
        subtitle = "Configure Discord, Telegram, Slack, Matrix, Email IMAP/SMTP multi-account, App Push, and HTTP API using vault:// secrets.",
    ) {
        FlowRow(
            horizontalArrangement = Arrangement.spacedBy(6.dp),
            verticalArrangement = Arrangement.spacedBy(2.dp),
        ) {
            listOf(
                "telegram" to "Telegram",
                "discord" to "Discord",
                "slack" to "Slack",
                "matrix" to "Matrix",
                "email" to "Email",
                "app" to "App",
                "http" to "HTTP",
            ).forEach { (id, label) ->
                AuraPillChip(
                    label = label,
                    selected = channelKind == id,
                    onClick = { channelKind = id },
                )
            }
        }

        Row(
            modifier = Modifier.fillMaxWidth().heightIn(min = 48.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Text("Enable $channelKind channel", style = MaterialTheme.typography.bodyMedium, color = c.ink)
            Switch(checked = draft.enabled, onCheckedChange = { draft = draft.copy(enabled = it) })
        }

        when (channelKind) {
            "telegram", "discord" -> {
                VaultOnlySecretPicker(
                    label = "BOT TOKEN REF (vault:// ONLY)",
                    value = draft.botTokenRef,
                    onValueChange = { draft = draft.copy(botTokenRef = it) },
                    secrets = state.secrets,
                    onOpenAddSecret = onOpenAddSecret,
                    onOpenLegacyMigration = onOpenLegacyMigration,
                )
            }
            "slack" -> {
                AuraSegmentedControl(
                    options = listOf(
                        AuraSegmentOption("socket", "Socket Mode"),
                        AuraSegmentOption("http", "HTTP Events"),
                    ),
                    selected = draft.mode.ifBlank { "socket" },
                    onSelect = { draft = draft.copy(mode = it) },
                )
                VaultOnlySecretPicker(
                    label = "BOT TOKEN REF",
                    value = draft.botTokenRef,
                    onValueChange = { draft = draft.copy(botTokenRef = it) },
                    secrets = state.secrets,
                    onOpenAddSecret = onOpenAddSecret,
                    onOpenLegacyMigration = onOpenLegacyMigration,
                )
                VaultOnlySecretPicker(
                    label = "APP TOKEN REF (SOCKET MODE)",
                    value = draft.appTokenRef,
                    onValueChange = { draft = draft.copy(appTokenRef = it) },
                    secrets = state.secrets,
                    onOpenAddSecret = onOpenAddSecret,
                    onOpenLegacyMigration = onOpenLegacyMigration,
                )
                VaultOnlySecretPicker(
                    label = "SIGNING SECRET REF (HTTP MODE)",
                    value = draft.signingSecretRef,
                    onValueChange = { draft = draft.copy(signingSecretRef = it) },
                    secrets = state.secrets,
                    onOpenAddSecret = onOpenAddSecret,
                    onOpenLegacyMigration = onOpenLegacyMigration,
                )
            }
            "matrix" -> {
                WizardTextField("HOMESERVER URL", draft.homeserverUrl, { draft = draft.copy(homeserverUrl = it) }, "https://matrix.org", useMono = true)
                WizardTextField("MATRIX USER ID", draft.userId, { draft = draft.copy(userId = it) }, "@aura:matrix.org", useMono = true)
                VaultOnlySecretPicker(
                    label = "ACCESS TOKEN REF",
                    value = draft.accessTokenRef,
                    onValueChange = { draft = draft.copy(accessTokenRef = it) },
                    secrets = state.secrets,
                    onOpenAddSecret = onOpenAddSecret,
                    onOpenLegacyMigration = onOpenLegacyMigration,
                )
            }
            "email" -> {
                val accounts = draft.emailAccounts
                accounts.forEachIndexed { idx, acc ->
                    Column(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(AuraRadius.Sm))
                            .background(c.bg)
                            .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Sm))
                            .padding(10.dp),
                        verticalArrangement = Arrangement.spacedBy(8.dp),
                    ) {
                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            horizontalArrangement = Arrangement.SpaceBetween,
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            Text("Account: ${acc.name}", style = MaterialTheme.typography.titleSmall, color = c.ink)
                            IconButton(
                                onClick = {
                                    draft = draft.copy(emailAccounts = accounts.toMutableList().apply { removeAt(idx) })
                                },
                                modifier = Modifier.size(48.dp),
                            ) {
                                Icon(AuraIcons.Trash, contentDescription = "Remove email account", tint = c.danger, modifier = Modifier.size(16.dp))
                            }
                        }
                        fun updateAcc(updated: EmailAccountConfigView) {
                            draft = draft.copy(emailAccounts = accounts.toMutableList().apply { set(idx, updated) })
                        }
                        WizardTextField("ACCOUNT NAME", acc.name, { updateAcc(acc.copy(name = it)) }, "work", useMono = true)
                        WizardTextField("FROM ADDRESS", acc.fromAddress, { updateAcc(acc.copy(fromAddress = it)) }, "aura@example.com", useMono = true)
                        Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                            Box(modifier = Modifier.weight(1.4f)) {
                                WizardTextField("IMAP HOST", acc.imapHost, { updateAcc(acc.copy(imapHost = it)) }, "imap.example.com", useMono = true)
                            }
                            Box(modifier = Modifier.weight(0.6f)) {
                                WizardTextField("PORT", acc.imapPort.toString(), { r -> r.filter(Char::isDigit).toIntOrNull()?.let { updateAcc(acc.copy(imapPort = it)) } }, "993", useMono = true)
                            }
                        }
                        VaultOnlySecretPicker(
                            label = "IMAP PASSWORD REF",
                            value = acc.imapPasswordRef,
                            onValueChange = { updateAcc(acc.copy(imapPasswordRef = it)) },
                            secrets = state.secrets,
                            onOpenAddSecret = onOpenAddSecret,
                            onOpenLegacyMigration = onOpenLegacyMigration,
                        )
                        Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                            Box(modifier = Modifier.weight(1.4f)) {
                                WizardTextField("SMTP HOST", acc.smtpHost, { updateAcc(acc.copy(smtpHost = it)) }, "smtp.example.com", useMono = true)
                            }
                            Box(modifier = Modifier.weight(0.6f)) {
                                WizardTextField("PORT", acc.smtpPort.toString(), { r -> r.filter(Char::isDigit).toIntOrNull()?.let { updateAcc(acc.copy(smtpPort = it)) } }, "587", useMono = true)
                            }
                        }
                        VaultOnlySecretPicker(
                            label = "SMTP PASSWORD REF",
                            value = acc.smtpPasswordRef,
                            onValueChange = { updateAcc(acc.copy(smtpPasswordRef = it)) },
                            secrets = state.secrets,
                            onOpenAddSecret = onOpenAddSecret,
                            onOpenLegacyMigration = onOpenLegacyMigration,
                        )
                    }
                }
                AuraActionButton(
                    label = "Add Email Account",
                    leadingIcon = AuraIcons.Plus,
                    compact = true,
                    onClick = {
                        draft = draft.copy(
                            emailAccounts = accounts + EmailAccountConfigView(name = "account_${accounts.size + 1}"),
                        )
                    },
                )
            }
            "app" -> {
                WizardTextField("LISTEN ADDRESS", draft.listenAddress, { draft = draft.copy(listenAddress = it) }, "127.0.0.1:8285", useMono = true)
                WizardTextField("PUBLIC BASE URL", draft.publicBaseUrl, { draft = draft.copy(publicBaseUrl = it) }, "https://aura.example.com", useMono = true)
            }
            "http" -> {
                WizardTextField("LISTEN ADDRESS", draft.listenAddress, { draft = draft.copy(listenAddress = it) }, "127.0.0.1:8080", useMono = true)
            }
        }

        state.lastTestConnection?.let { res ->
            DomainStatusBanner(
                text = if (res.ok) "Channel probe OK (${res.latencyMs}ms)" else (res.message ?: "Channel probe failed"),
                isError = !res.ok,
            )
        }

        val canProbe = channelKind in setOf("telegram", "discord") && draft.botTokenRef.isNotBlank() && !SchemaFormEngine.isLegacyFileRef(draft.botTokenRef)
        Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(10.dp)) {
            if (channelKind in setOf("telegram", "discord")) {
                AuraActionButton(
                    label = "Test Connection",
                    leadingIcon = AuraIcons.Plug,
                    fullWidth = true,
                    enabled = canProbe,
                    onClick = {
                        onTestConnection(
                            TestConnectionRequest(
                                kind = "channel",
                                provider = channelKind,
                                credentialRef = draft.botTokenRef.trim().ifBlank { null },
                            ),
                        )
                    },
                    modifier = Modifier.weight(1f),
                )
            }
            AuraActionButton(
                label = "Preview & Apply",
                variant = AuraButtonVariant.Primary,
                fullWidth = true,
                onClick = {
                    val patch = ConfigPatchBuilders.buildExtendedChannelPatch(draft, existingConfig = cfg)
                    onValidateAndPreview(patch, "update $channelKind channel")
                },
                modifier = Modifier.weight(1.2f),
            )
        }
    }

    val channelSections = state.sectionsForTab(ConfigSectionTab.CHANNELS)
    if (channelSections.isNotEmpty()) {
        DomainSchemaAccordionCard(
            title = "Full Channel Schema Fields",
            subtitle = "Edit advanced multi-account, webhook, attachment, and push settings across all channel adapters.",
            sections = channelSections,
            state = state,
            onValidateAndPreview = onValidateAndPreview,
            onOpenAddSecret = onOpenAddSecret,
            onOpenLegacyMigration = onOpenLegacyMigration,
        )
    }
}

@Composable
internal fun DomainSchemaSectionsTab(
    tab: ConfigSectionTab,
    state: ConfigControlUiState,
    onValidateAndPreview: (JsonObject, String) -> Unit,
    onOpenAddSecret: () -> Unit,
    onOpenLegacyMigration: () -> Unit,
) {
    val sections = state.sectionsForTab(tab)
    DomainCard(
        title = tab.label,
        subtitle = tab.subtitle,
    ) {
        if (sections.isEmpty()) {
            Text(
                "Loading schema definitions for ${tab.sectionKeys.joinToString(", ")}…",
                style = MaterialTheme.typography.bodySmall,
                color = LocalAuraColors.current.ink3,
            )
        } else {
            sections.forEachIndexed { idx, section ->
                SchemaSectionForm(
                    section = section,
                    configRoot = state.document?.config,
                    provenance = state.document?.provenance.orEmpty(),
                    secrets = state.secrets,
                    onValidateAndPreview = onValidateAndPreview,
                    onOpenAddSecret = onOpenAddSecret,
                    onOpenLegacyMigration = onOpenLegacyMigration,
                    initiallyExpanded = idx == 0,
                )
            }
        }
    }
}

@Composable
internal fun DomainSchemaAccordionCard(
    title: String,
    subtitle: String,
    sections: List<dev.aura.mobile.protocol.ConfigSchemaFieldMeta>,
    state: ConfigControlUiState,
    onValidateAndPreview: (JsonObject, String) -> Unit,
    onOpenAddSecret: () -> Unit,
    onOpenLegacyMigration: () -> Unit,
) {
    val c = LocalAuraColors.current
    var showAll by remember(title) { mutableStateOf(false) }
    DomainCard(title = title, subtitle = subtitle) {
        AuraActionButton(
            label = if (showAll) "Hide Schema Forms (${sections.size})" else "Expand All Schema Fields (${sections.size})",
            compact = true,
            onClick = { showAll = !showAll },
        )
        if (showAll) {
            sections.forEach { sec ->
                SchemaSectionForm(
                    section = sec,
                    configRoot = state.document?.config,
                    provenance = state.document?.provenance.orEmpty(),
                    secrets = state.secrets,
                    onValidateAndPreview = onValidateAndPreview,
                    onOpenAddSecret = onOpenAddSecret,
                    onOpenLegacyMigration = onOpenLegacyMigration,
                    initiallyExpanded = false,
                )
            }
        }
    }
}

private fun isPrivateHostUrl(rawUrl: String): Boolean {
    val host = rawUrl.trim()
        .substringAfter("://", rawUrl.trim())
        .substringBefore('/')
        .substringBefore(':')
        .lowercase()
    return host == "localhost" ||
        host == "127.0.0.1" ||
        host == "::1" ||
        host.startsWith("10.") ||
        host.startsWith("192.168.") ||
        host.startsWith("172.")
}

@Composable
private fun DomainCard(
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
            .padding(16.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
            Text(title, style = MaterialTheme.typography.titleMedium, color = c.ink)
            Text(subtitle, style = MaterialTheme.typography.bodyMedium, color = c.ink2)
        }
        content()
    }
}

@Composable
private fun DomainRolePill(role: String, value: String, accent: Color) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    Row(
        modifier = Modifier
            .clip(RoundedCornerShape(AuraRadius.Sm))
            .background(c.surface2)
            .border(1.dp, accent.copy(alpha = 0.35f), RoundedCornerShape(AuraRadius.Sm))
            .padding(horizontal = 10.dp, vertical = 6.dp),
        horizontalArrangement = Arrangement.spacedBy(6.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Text(role.uppercase(), style = MaterialTheme.typography.labelSmall.copy(fontWeight = FontWeight.SemiBold), color = accent)
        Text(value, style = TextStyle(fontFamily = mono, fontSize = 11.5.sp, color = c.ink), maxLines = 1, overflow = TextOverflow.Ellipsis)
    }
}

@Composable
private fun DomainBadge(text: String, accent: Color) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    Box(
        modifier = Modifier
            .clip(RoundedCornerShape(6.dp))
            .background(c.surface2)
            .padding(horizontal = 8.dp, vertical = 4.dp),
    ) {
        Text(text, style = TextStyle(fontFamily = mono, fontSize = 10.5.sp, color = accent))
    }
}

@Composable
private fun DomainStatusBanner(text: String, isError: Boolean) {
    val c = LocalAuraColors.current
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Sm))
            .background(if (isError) c.dangerBg else c.surface2)
            .padding(10.dp),
        horizontalArrangement = Arrangement.spacedBy(8.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Icon(
            if (isError) AuraIcons.AlertTriangle else AuraIcons.Check,
            contentDescription = null,
            tint = if (isError) c.danger else c.ok,
            modifier = Modifier.size(16.dp),
        )
        Text(text, style = MaterialTheme.typography.labelMedium, color = if (isError) c.danger else c.ink)
    }
}
