package dev.aura.mobile.ui.screens

import androidx.compose.animation.core.RepeatMode
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.animation.core.tween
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
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.windowInsetsPadding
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
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.aura.mobile.avatar.AvatarCustomizeSheet
import dev.aura.mobile.avatar.AvatarProfile
import dev.aura.mobile.protocol.ConfigPatchPlan
import dev.aura.mobile.protocol.ConfigProvenanceEntry
import dev.aura.mobile.protocol.ConfigRevisionEntry
import dev.aura.mobile.protocol.ConfigSchemaFieldMeta
import dev.aura.mobile.protocol.DiscoverModelsRequest
import dev.aura.mobile.protocol.DiscoveredModel
import dev.aura.mobile.protocol.TestConnectionRequest
import dev.aura.mobile.protocol.VaultSecretMeta
import dev.aura.mobile.ui.components.AuraActionButton
import dev.aura.mobile.ui.components.AuraButtonVariant
import dev.aura.mobile.ui.components.AuraConfirmSheet
import dev.aura.mobile.ui.components.AuraIconAction
import dev.aura.mobile.ui.components.AuraModalBottomSheet
import dev.aura.mobile.ui.components.AuraPillChip
import dev.aura.mobile.ui.components.AuraSegmentOption
import dev.aura.mobile.ui.components.AuraSegmentedControl
import dev.aura.mobile.ui.components.AuraTabItem
import dev.aura.mobile.ui.components.AuraTabStrip
import dev.aura.mobile.ui.components.AuraTopBar
import dev.aura.mobile.ui.components.rememberReducedMotionEnabled
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.BUILTIN_MODEL_PROVIDERS
import dev.aura.mobile.ui.state.ConfigControlPhase
import dev.aura.mobile.ui.state.ConfigControlUiState
import dev.aura.mobile.ui.state.ConfigDocumentParsers
import dev.aura.mobile.ui.state.ConfigPatchBuilders
import dev.aura.mobile.ui.state.ConfigSectionTab
import dev.aura.mobile.ui.state.ModelDefinitionConfig
import dev.aura.mobile.ui.state.ModelDiscoveryHelpers
import dev.aura.mobile.ui.state.ModelDiscoveryUiState
import dev.aura.mobile.ui.state.ModelProviderConfig
import dev.aura.mobile.ui.state.SUPPORTED_MODEL_PROTOCOLS
import dev.aura.mobile.ui.state.VALID_MODEL_ROUTING_ROLES
import dev.aura.mobile.ui.state.VALID_MODEL_ROUTING_TASKS
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.LocalAuraColors
import dev.aura.mobile.ui.theme.LocalAuraMonoFont
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.contentOrNull

@OptIn(ExperimentalLayoutApi::class)
@Composable
fun ConfigControlScreen(
    state: ConfigControlUiState,
    onBack: () -> Unit,
    onSelectTab: (ConfigSectionTab) -> Unit,
    onRefresh: () -> Unit,
    onValidateAndPreview: (patch: JsonObject, reason: String) -> Unit,
    onConfirmPendingPatch: () -> Unit,
    onDismissPendingPlan: () -> Unit,
    onPutSecret: (name: String, value: String, meshScope: String) -> Unit,
    onDeleteSecret: (name: String, force: Boolean) -> Unit,
    onTestConnection: (TestConnectionRequest) -> Unit,
    onDiscoverModels: (DiscoverModelsRequest) -> Unit = {},
    onClearDiscoveredModels: () -> Unit = {},
    onRollbackToRevision: (targetRevision: Long, reason: String) -> Unit,
    onExportYaml: () -> Unit,
    onImportYaml: (yaml: String, reason: String) -> Unit,
    onRequestRestart: () -> Unit,
    onUpdateInspectorQuery: (String) -> Unit,
    onOpenPairedDevices: () -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    var showYamlSheet by remember { mutableStateOf(false) }
    var showAddSecretSheet by remember { mutableStateOf(false) }

    Column(
        modifier = Modifier
            .fillMaxSize()
            .background(c.bg)
            .windowInsetsPadding(WindowInsets.ime.union(WindowInsets.navigationBars)),
    ) {
        AuraTopBar(
            title = "Control Plane",
            subtitle = "rev #${state.activeRevision} · ${state.configMode}",
            onNavigateBack = onBack,
            actions = {
                AuraIconAction(
                    icon = AuraIcons.Retry,
                    contentDescription = "Refresh",
                    onClick = onRefresh,
                    tint = c.ink2,
                )
            },
        )

        if (state.pendingRestart) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .background(c.warnBg)
                    .padding(horizontal = 16.dp, vertical = 8.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.SpaceBetween,
            ) {
                Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                        Icon(AuraIcons.AlertTriangle, contentDescription = null, tint = c.warn, modifier = Modifier.size(16.dp))
                        Text("Restart Required", style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold), color = c.warn)
                    }
                    if (state.pendingRestartFields.isNotEmpty()) {
                        Text(
                            state.pendingRestartFields.joinToString(", "),
                            style = TextStyle(fontFamily = mono, fontSize = 11.sp, color = c.ink2),
                        )
                    }
                }
                Spacer(modifier = Modifier.width(10.dp))
                AuraActionButton(
                    label = "Restart",
                    variant = AuraButtonVariant.Primary,
                    dense = true,
                    onClick = onRequestRestart,
                )
            }
            HorizontalDivider(color = c.hairline)
        }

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

        AuraTabStrip(
            tabs = ConfigSectionTab.entries.map { AuraTabItem(id = it, label = it.label) },
            selected = state.activeTab,
            onSelect = onSelectTab,
        )
        HorizontalDivider(color = c.hairline)

        Column(
            modifier = Modifier
                .weight(1f)
                .verticalScroll(rememberScrollState())
                .padding(horizontal = 18.dp, vertical = 16.dp),
            verticalArrangement = Arrangement.spacedBy(16.dp),
        ) {
            if (!state.error.isNullOrBlank()) {
                StatusCard(text = state.error, isError = true)
            } else if (!state.statusNotice.isNullOrBlank()) {
                StatusCard(text = state.statusNotice, isError = false)
            }

            if (state.document == null && state.phase == ConfigControlPhase.LOADING) {
                ShimmerLoadingSkeleton()
            } else if (state.document == null && state.missingConfigAdmin) {
                ControlCard(
                    title = "Control Plane Access Required",
                    subtitle = "This device lacks the config_admin capability required to read or modify server configuration.",
                ) {
                    Text(
                        "Grant config_admin to this device from Devices & Nodes using an owner device, or re-pair this device as an owner.",
                        style = MaterialTheme.typography.bodyMedium,
                        color = c.ink2,
                    )
                    Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                        AuraActionButton(
                            label = "Devices & Nodes",
                            leadingIcon = AuraIcons.Shield,
                            variant = AuraButtonVariant.Primary,
                            fullWidth = true,
                            onClick = onOpenPairedDevices,
                            modifier = Modifier.weight(1.2f),
                        )
                        AuraActionButton(
                            label = "Retry",
                            leadingIcon = AuraIcons.Retry,
                            fullWidth = true,
                            onClick = onRefresh,
                            modifier = Modifier.weight(1f),
                        )
                    }
                }
            } else if (state.document == null && !state.error.isNullOrBlank()) {
                ControlCard(
                    title = "Configuration Unavailable",
                    subtitle = "Unable to load live server configuration. Retry once the server is reachable.",
                ) {
                    AuraActionButton(
                        label = "Retry Load",
                        leadingIcon = AuraIcons.Retry,
                        variant = AuraButtonVariant.Primary,
                        fullWidth = true,
                        onClick = onRefresh,
                    )
                }
            } else {
                when (state.activeTab) {
                    ConfigSectionTab.MODELS_BUDGET -> ModelsBudgetSection(
                        state = state,
                        onValidateAndPreview = onValidateAndPreview,
                        onTestConnection = onTestConnection,
                        onDiscoverModels = onDiscoverModels,
                        onClearDiscoveredModels = onClearDiscoveredModels,
                        onOpenAddSecret = { showAddSecretSheet = true },
                    )
                    ConfigSectionTab.PERSONAS_STAFF -> PersonasStaffSection(
                        state = state,
                        onValidateAndPreview = onValidateAndPreview,
                    )
                    ConfigSectionTab.SECRETS_VAULT -> SecretsVaultSection(
                        secrets = state.secrets,
                        onOpenAddSecret = { showAddSecretSheet = true },
                        onDeleteSecret = onDeleteSecret,
                    )
                    ConfigSectionTab.CHANNELS -> ChannelsSection(
                        state = state,
                        onValidateAndPreview = onValidateAndPreview,
                        onTestConnection = onTestConnection,
                        onOpenAddSecret = { showAddSecretSheet = true },
                    )
                    ConfigSectionTab.SECURITY_APPROVALS -> SecurityApprovalsSection(
                        state = state,
                        onValidateAndPreview = onValidateAndPreview,
                        onOpenPairedDevices = onOpenPairedDevices,
                    )
                    ConfigSectionTab.BROADCAST_QUIET_HOURS -> BroadcastQuietHoursSection(
                        state = state,
                        onValidateAndPreview = onValidateAndPreview,
                    )
                    ConfigSectionTab.ADVANCED_INSPECTOR -> AdvancedInspectorSection(
                        state = state,
                        onUpdateQuery = onUpdateInspectorQuery,
                        onOpenRevisions = { onSelectTab(ConfigSectionTab.REVISIONS) },
                        onOpenYamlTools = {
                            onExportYaml()
                            showYamlSheet = true
                        },
                        onEditLeafField = { pointer, rawValue, type ->
                            val elem: JsonElement = when (type) {
                                "boolean" -> JsonPrimitive(rawValue.trim().equals("true", ignoreCase = true))
                                "integer" -> JsonPrimitive(rawValue.trim().toLongOrNull() ?: 0L)
                                "number" -> JsonPrimitive(rawValue.trim().toDoubleOrNull() ?: 0.0)
                                else -> JsonPrimitive(rawValue)
                            }
                            onValidateAndPreview(
                                ConfigPatchBuilders.buildPointerLeafPatch(pointer, elem),
                                "update $pointer",
                            )
                        },
                    )
                    ConfigSectionTab.REVISIONS -> RevisionsSection(
                        revisions = state.revisions,
                        activeRevision = state.activeRevision,
                        onRollback = { target ->
                            onRollbackToRevision(target, "rollback to revision #$target")
                        },
                    )
                }
            }
        }
    }

    AuraModalBottomSheet(
        visible = state.pendingPlan != null,
        onDismiss = onDismissPendingPlan,
    ) {
        state.pendingPlan?.let { plan ->
            DryRunDiffSheetContent(
                plan = plan,
                onCancel = onDismissPendingPlan,
                onConfirm = onConfirmPendingPatch,
            )
        }
    }

    AuraModalBottomSheet(
        visible = showYamlSheet,
        onDismiss = { showYamlSheet = false },
    ) {
        YamlToolsSheetContent(
            exportedYaml = state.exportedYaml.orEmpty(),
            exportedRevision = state.exportedYamlRevision,
            onImport = { yaml ->
                showYamlSheet = false
                onImportYaml(yaml, "mobile yaml import")
            },
        )
    }

    AuraModalBottomSheet(
        visible = showAddSecretSheet,
        onDismiss = { showAddSecretSheet = false },
    ) {
        AddSecretSheetContent(
            onSave = { name, value ->
                showAddSecretSheet = false
                onPutSecret(name, value, "global")
            },
        )
    }
}

@Composable
private fun ShimmerLoadingSkeleton() {
    val c = LocalAuraColors.current
    val reducedMotion = rememberReducedMotionEnabled()
    val pulse = if (reducedMotion) {
        0.65f
    } else {
        val transition = rememberInfiniteTransition()
        transition.animateFloat(
            initialValue = 0.45f,
            targetValue = 0.9f,
            animationSpec = infiniteRepeatable(
                animation = tween(durationMillis = 900),
                repeatMode = RepeatMode.Reverse,
            ),
        ).value
    }
    Column(verticalArrangement = Arrangement.spacedBy(12.dp)) {
        repeat(3) {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(AuraRadius.Lg))
                    .background(c.surface)
                    .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Lg))
                    .padding(16.dp)
                    .alpha(pulse),
                verticalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                Box(
                    modifier = Modifier
                        .fillMaxWidth(0.45f)
                        .height(14.dp)
                        .clip(RoundedCornerShape(4.dp))
                        .background(c.surface2),
                )
                Box(
                    modifier = Modifier
                        .fillMaxWidth()
                        .height(36.dp)
                        .clip(RoundedCornerShape(AuraRadius.Sm))
                        .background(c.surface2),
                )
            }
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun ModelsBudgetSection(
    state: ConfigControlUiState,
    onValidateAndPreview: (JsonObject, String) -> Unit,
    onTestConnection: (TestConnectionRequest) -> Unit,
    onDiscoverModels: (DiscoverModelsRequest) -> Unit,
    onClearDiscoveredModels: () -> Unit,
    onOpenAddSecret: () -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    val cfg = state.document?.config
    val snapshot = remember(state.activeRevision, cfg) {
        ConfigDocumentParsers.parseModelsBudget(cfg)
    }
    val rawDefinitionsObj = (cfg?.get("models") as? JsonObject)?.get("definitions") as? JsonObject

    var editingProvider by remember { mutableStateOf<ModelProviderConfig?>(null) }
    var addingProvider by remember { mutableStateOf(false) }
    var deletingProvider by remember { mutableStateOf<ModelProviderConfig?>(null) }

    var editingModel by remember { mutableStateOf<ModelDefinitionConfig?>(null) }
    var addingModel by remember { mutableStateOf(false) }
    var deletingModel by remember { mutableStateOf<ModelDefinitionConfig?>(null) }
    var localWarning by remember { mutableStateOf<String?>(null) }

    var routingDraft by remember(state.activeRevision, cfg) {
        mutableStateOf(snapshot.routing)
    }
    var fallbackCsv by remember(state.activeRevision, cfg) {
        val initial = if (snapshot.defaultRouteCandidates.isNotEmpty()) {
            snapshot.defaultRouteCandidates.joinToString(", ")
        } else {
            snapshot.definitions.firstOrNull()?.key.orEmpty()
        }
        mutableStateOf(initial)
    }
    var dailyCap by remember(state.activeRevision, cfg) {
        mutableStateOf(formatBudgetUsd(snapshot.dailyBudgetMicros))
    }
    var monthlyCap by remember(state.activeRevision, cfg) {
        mutableStateOf(formatBudgetUsd(snapshot.monthlyBudgetMicros))
    }

    if (!localWarning.isNullOrBlank()) {
        StatusCard(text = localWarning!!, isError = true)
    }

    state.lastTestConnection?.let { res ->
        StatusCard(
            text = if (res.ok) "Probe OK (${res.status}) · ${res.latencyMs}ms" else (res.message ?: "Probe failed (${res.status})"),
            isError = !res.ok,
        )
    }

    ControlCard(
        title = "Providers (${snapshot.providers.size})",
        subtitle = "Custom and overridden provider presets from models.providers. Built-in presets (Anthropic, OpenAI, Gemini, OpenRouter) remain available automatically.",
    ) {
        AuraActionButton(
            label = "Add Provider",
            leadingIcon = AuraIcons.Plus,
            variant = AuraButtonVariant.Primary,
            fullWidth = true,
            onClick = {
                localWarning = null
                editingProvider = null
                addingProvider = true
            },
        )
        if (snapshot.providers.isEmpty()) {
            Text(
                "No custom providers configured under models.providers.",
                style = MaterialTheme.typography.bodyMedium,
                color = c.ink3,
            )
        } else {
            snapshot.providers.forEach { provider ->
                ProviderItemRow(
                    provider = provider,
                    onTest = {
                        localWarning = null
                        onTestConnection(
                            TestConnectionRequest(
                                kind = "models",
                                provider = provider.id,
                                baseUrl = provider.baseUrl.ifBlank { null },
                                credentialRef = provider.apiKeyRef.ifBlank { null },
                                allowPrivateEndpoint = isLocalOrPrivateUrl(provider.baseUrl),
                            ),
                        )
                    },
                    onEdit = {
                        localWarning = null
                        addingProvider = false
                        editingProvider = provider
                    },
                    onDelete = {
                        val dependents = snapshot.definitions.filter { it.provider == provider.id }.map { it.key }
                        if (dependents.isNotEmpty()) {
                            localWarning = "Cannot delete provider \"${provider.id}\" while referenced by models: ${dependents.joinToString(", ")}."
                        } else {
                            localWarning = null
                            deletingProvider = provider
                        }
                    },
                )
            }
        }
    }

    ControlCard(
        title = "Model Definitions (${snapshot.definitions.size})",
        subtitle = "Configured models under models.definitions. Edits merge cleanly and preserve existing capability flags.",
    ) {
        AuraActionButton(
            label = "Add Model",
            leadingIcon = AuraIcons.Plus,
            variant = AuraButtonVariant.Primary,
            fullWidth = true,
            onClick = {
                localWarning = null
                onClearDiscoveredModels()
                editingModel = null
                addingModel = true
            },
        )
        if (snapshot.definitions.isEmpty()) {
            Text(
                "No model definitions configured yet.",
                style = MaterialTheme.typography.bodyMedium,
                color = c.ink3,
            )
        } else {
            snapshot.definitions.forEach { def ->
                val routedTasks = snapshot.routing.entries.filter { it.value == def.key }.map { it.key }
                ModelDefinitionItemRow(
                    definition = def,
                    routedTasks = routedTasks,
                    onTest = {
                        localWarning = null
                        onTestConnection(
                            TestConnectionRequest(
                                kind = "models",
                                provider = def.provider.ifBlank { def.protocol },
                                baseUrl = def.effectiveBaseUrl.ifBlank { null },
                                credentialRef = def.apiKeyRef.ifBlank { null },
                                allowPrivateEndpoint = def.egressZone == "local" || isLocalOrPrivateUrl(def.effectiveBaseUrl),
                            ),
                        )
                    },
                    onEdit = {
                        localWarning = null
                        onClearDiscoveredModels()
                        addingModel = false
                        editingModel = def
                    },
                    onDelete = {
                        val routingRefs = snapshot.routing.entries.filter { it.value == def.key }.map { "models.routing.${it.key}" }
                        val routeRefs = (cfg?.get("model_routes") as? JsonObject)?.entries
                            ?.filter { (_, routeElem) ->
                                val cands = (routeElem as? JsonObject)?.get("candidates") as? JsonArray
                                cands?.any { (it as? JsonPrimitive)?.contentOrNull == def.key } == true
                            }
                            ?.map { "model_routes.${it.key}" }
                            .orEmpty()
                        val refs = routingRefs + routeRefs
                        if (snapshot.definitions.size <= 1) {
                            localWarning = "At least one model definition must remain configured."
                        } else if (refs.isNotEmpty()) {
                            localWarning = "Cannot delete model \"${def.key}\" while referenced by ${refs.joinToString(", ")}. Update routing first."
                        } else {
                            localWarning = null
                            deletingModel = def
                        }
                    },
                )
            }
        }
    }

    ControlCard(
        title = "Routing & Spend Caps",
        subtitle = "Hot-reloads models.routing, model_routes fallback order, and usage spend limits without touching adaptive or timeout settings.",
    ) {
        val definedKeys = snapshot.definitions.map { it.key }
        val routingKeys = snapshot.routing.keys.filter { it in VALID_MODEL_ROUTING_TASKS }.ifEmpty {
            listOf("agent")
        }

        routingKeys.forEach { task ->
            val currentTarget = routingDraft[task].orEmpty()
            Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                Text(
                    "ROUTING · ${task.uppercase()}",
                    style = MaterialTheme.typography.labelSmall,
                    color = c.ink3,
                )
                FlowRow(
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                    verticalArrangement = Arrangement.spacedBy(2.dp),
                ) {
                    VALID_MODEL_ROUTING_ROLES.forEach { role ->
                        AuraPillChip(
                            label = role,
                            selected = currentTarget == role,
                            onClick = {
                                routingDraft = routingDraft + (task to role)
                            },
                        )
                    }
                }
            }
        }

        if (definedKeys.isNotEmpty()) {
            val selectedCandidates = fallbackCsv.split(',').map { it.trim() }.filter { it.isNotEmpty() }
            Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                Text("DEFAULT ROUTE CANDIDATES", style = MaterialTheme.typography.labelSmall, color = c.ink3)
                FlowRow(
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                    verticalArrangement = Arrangement.spacedBy(2.dp),
                ) {
                    definedKeys.forEach { key ->
                        val idx = selectedCandidates.indexOf(key)
                        AuraPillChip(
                            label = if (idx >= 0) "$key #${idx + 1}" else key,
                            selected = idx >= 0,
                            onClick = {
                                val next = if (idx >= 0) {
                                    if (selectedCandidates.size <= 1) selectedCandidates else selectedCandidates.filterNot { it == key }
                                } else {
                                    selectedCandidates + key
                                }
                                fallbackCsv = next.joinToString(", ")
                            },
                        )
                    }
                }
            }
        }
        WizardTextField(
            label = "FALLBACK ROUTE ORDER (CSV)",
            value = fallbackCsv,
            onValueChange = { fallbackCsv = it },
            placeholder = "primary, fast",
            useMono = true,
        )
        Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(10.dp)) {
            Box(modifier = Modifier.weight(1f)) {
                WizardTextField("DAILY CAP (USD)", dailyCap, { dailyCap = it }, "10.0", useMono = true)
            }
            Box(modifier = Modifier.weight(1f)) {
                WizardTextField("MONTHLY CAP (USD)", monthlyCap, { monthlyCap = it }, "150.0", useMono = true)
            }
        }
        val dailyValid = dailyCap.isBlank() || (dailyCap.trim().toDoubleOrNull()?.let { it >= 0.0 } == true)
        val monthlyValid = monthlyCap.isBlank() || (monthlyCap.trim().toDoubleOrNull()?.let { it >= 0.0 } == true)
        AuraActionButton(
            label = "Preview Routing & Budget",
            variant = AuraButtonVariant.Primary,
            fullWidth = true,
            enabled = dailyValid && monthlyValid,
            onClick = {
                val changedRouting = routingDraft.filter { (k, v) ->
                    k in VALID_MODEL_ROUTING_TASKS && v in VALID_MODEL_ROUTING_ROLES && snapshot.routing[k] != v
                }
                val parsedCandidates = fallbackCsv.split(',').map { it.trim() }.filter { it.isNotEmpty() }
                val candidatesToPatch = parsedCandidates.takeIf { it.isNotEmpty() && it != snapshot.defaultRouteCandidates }
                val patch = ConfigPatchBuilders.buildRoutingAndBudgetPatch(
                    routingUpdates = changedRouting,
                    defaultCandidates = candidatesToPatch,
                    dailySpendCapUsd = dailyCap.trim().toDoubleOrNull(),
                    monthlySpendCapUsd = monthlyCap.trim().toDoubleOrNull(),
                    existingConfig = cfg,
                )
                if (patch.isEmpty()) {
                    localWarning = "No routing or budget changes to preview."
                } else {
                    localWarning = null
                    onValidateAndPreview(patch, "update model routing and usage budget")
                }
            },
        )
    }

    AuraModalBottomSheet(
        visible = addingProvider || editingProvider != null,
        onDismiss = {
            addingProvider = false
            editingProvider = null
        },
    ) {
        val referencedModelsForEditing = editingProvider?.let { prov ->
            snapshot.definitions.filter { it.provider == prov.id }.map { it.key }
        }.orEmpty()
        ProviderEditorSheetContent(
            initial = editingProvider,
            referencedModelKeys = referencedModelsForEditing,
            secrets = state.secrets,
            onOpenAddSecret = onOpenAddSecret,
            onTestConnection = onTestConnection,
            onCancel = {
                addingProvider = false
                editingProvider = null
            },
            onSave = { providerId, protocol, baseUrl, sessionBehavior ->
                val origId = editingProvider?.id
                addingProvider = false
                editingProvider = null
                val patch = ConfigPatchBuilders.buildUpsertProviderPatch(
                    providerId = providerId,
                    protocol = protocol,
                    baseUrl = baseUrl,
                    sessionBehavior = sessionBehavior,
                    originalProviderId = origId,
                    existingConfig = cfg,
                )
                onValidateAndPreview(
                    patch,
                    if (origId == null) "add provider $providerId" else "update provider $providerId",
                )
            },
        )
    }

    AuraModalBottomSheet(
        visible = addingModel || editingModel != null,
        onDismiss = {
            onClearDiscoveredModels()
            addingModel = false
            editingModel = null
        },
    ) {
        ModelEditorSheetContent(
            initial = editingModel,
            configuredProviders = snapshot.providers,
            secrets = state.secrets,
            discoveryState = state.modelDiscovery,
            onOpenAddSecret = onOpenAddSecret,
            onTestConnection = onTestConnection,
            onDiscoverModels = onDiscoverModels,
            onClearDiscoveredModels = onClearDiscoveredModels,
            onCancel = {
                onClearDiscoveredModels()
                addingModel = false
                editingModel = null
            },
            onSave = { defKey, provider, protocol, modelId, baseUrl, apiKeyRef, contextTokens, tokenizer, isLocal ->
                val origKey = editingModel?.key
                val existingDefObj = origKey?.let { rawDefinitionsObj?.get(it) as? JsonObject }
                addingModel = false
                editingModel = null
                val patch = ConfigPatchBuilders.buildUpsertModelDefinitionPatch(
                    definitionKey = defKey,
                    provider = provider,
                    protocol = protocol,
                    model = modelId,
                    baseUrl = baseUrl,
                    apiKeyRef = apiKeyRef,
                    contextTokens = contextTokens,
                    tokenizer = tokenizer,
                    existingDefinition = existingDefObj,
                    originalDefinitionKey = origKey,
                    isLocalEndpoint = isLocal,
                    existingConfig = cfg,
                )
                onValidateAndPreview(
                    patch,
                    if (origKey == null) "add model $defKey" else "update model $defKey",
                )
            },
        )
    }

    deletingProvider?.let { target ->
        AuraConfirmSheet(
            visible = true,
            title = "Delete Provider ${target.id}?",
            message = "Removes models.providers.${target.id} via merge patch. Any models referencing it must be updated first.",
            confirmLabel = "Preview Delete",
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

    deletingModel?.let { target ->
        AuraConfirmSheet(
            visible = true,
            title = "Delete Model ${target.key}?",
            message = "Removes models.definitions.${target.key} (${target.model}) via merge patch.",
            confirmLabel = "Preview Delete",
            confirmVariant = AuraButtonVariant.Destructive,
            onDismiss = { deletingModel = null },
            onConfirm = {
                val key = target.key
                deletingModel = null
                onValidateAndPreview(
                    ConfigPatchBuilders.buildDeleteModelDefinitionPatch(key, existingConfig = cfg),
                    "delete model $key",
                )
            },
        )
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun ProviderItemRow(
    provider: ModelProviderConfig,
    onTest: () -> Unit,
    onEdit: () -> Unit,
    onDelete: () -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Sm))
            .background(c.bg)
            .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Sm))
            .padding(12.dp),
        verticalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Text(
                provider.id,
                style = TextStyle(fontFamily = mono, fontSize = 13.5.sp, fontWeight = FontWeight.SemiBold, color = c.ink),
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.weight(1f),
            )
            InspectorBadge(text = provider.protocol.ifBlank { "unset" }, accent = c.ink2)
        }
        Text(
            provider.baseUrl.ifBlank { "No base URL" },
            style = TextStyle(fontFamily = mono, fontSize = 11.5.sp, color = c.ink2),
        )
        FlowRow(
            horizontalArrangement = Arrangement.spacedBy(6.dp),
            verticalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            if (provider.apiKeyRef.isNotBlank()) {
                InspectorBadge(text = provider.apiKeyRef, accent = c.ink3)
            }
            InspectorBadge(text = "auth:${provider.authScheme}", accent = c.ink3)
            if (provider.sessionBehavior != "none") {
                InspectorBadge(text = "session:${provider.sessionBehavior}", accent = c.ink3)
            }
            if (provider.hasCustomHeaders) {
                InspectorBadge(text = "custom headers", accent = c.ink3)
            }
        }
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(8.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            AuraActionButton(
                label = "Test",
                leadingIcon = AuraIcons.Plug,
                compact = true,
                onClick = onTest,
            )
            AuraActionButton(
                label = "Edit",
                leadingIcon = AuraIcons.RenamePencil,
                compact = true,
                onClick = onEdit,
            )
            Spacer(modifier = Modifier.weight(1f))
            IconButton(onClick = onDelete, modifier = Modifier.size(40.dp)) {
                Icon(AuraIcons.Trash, contentDescription = "Delete provider ${provider.id}", tint = c.danger, modifier = Modifier.size(18.dp))
            }
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun ModelDefinitionItemRow(
    definition: ModelDefinitionConfig,
    routedTasks: List<String>,
    onTest: () -> Unit,
    onEdit: () -> Unit,
    onDelete: () -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Sm))
            .background(c.bg)
            .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Sm))
            .padding(12.dp),
        verticalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Text(
                definition.key,
                style = TextStyle(fontFamily = mono, fontSize = 13.5.sp, fontWeight = FontWeight.SemiBold, color = c.ink),
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.weight(1f),
            )
            InspectorBadge(
                text = when {
                    definition.provider.isNotBlank() -> definition.provider
                    definition.usesCustomInline -> "custom:${definition.protocol}"
                    else -> definition.protocol.ifBlank { "standalone" }
                },
                accent = c.ink2,
            )
        }
        Text(
            definition.model.ifBlank { "No model ID" },
            style = TextStyle(fontFamily = mono, fontSize = 12.sp, fontWeight = FontWeight.Medium, color = c.ink),
        )
        if (definition.effectiveBaseUrl.isNotBlank()) {
            val urlSuffix = if (definition.baseUrlOverride.isNotBlank() && definition.provider.isNotBlank()) " (override)" else ""
            Text(
                "${definition.effectiveBaseUrl}$urlSuffix",
                style = TextStyle(fontFamily = mono, fontSize = 11.sp, color = c.ink3),
            )
        }
        FlowRow(
            horizontalArrangement = Arrangement.spacedBy(6.dp),
            verticalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            if (definition.contextTokens > 0) {
                InspectorBadge(text = "${definition.contextTokens} ctx", accent = c.ink2)
            }
            if (definition.tokenizer.isNotBlank()) {
                InspectorBadge(text = definition.tokenizer, accent = c.ink3)
            }
            if (definition.apiKeyRef.isNotBlank()) {
                InspectorBadge(text = definition.apiKeyRef, accent = c.ink3)
            }
            if (definition.egressZone == "local") {
                InspectorBadge(text = "local", accent = c.ok)
            }
            routedTasks.take(3).forEach { task ->
                InspectorBadge(text = "route:$task", accent = c.ok)
            }
        }
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(8.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            AuraActionButton(
                label = "Test",
                leadingIcon = AuraIcons.Plug,
                compact = true,
                onClick = onTest,
            )
            AuraActionButton(
                label = "Edit",
                leadingIcon = AuraIcons.RenamePencil,
                compact = true,
                onClick = onEdit,
            )
            Spacer(modifier = Modifier.weight(1f))
            IconButton(onClick = onDelete, modifier = Modifier.size(40.dp)) {
                Icon(AuraIcons.Trash, contentDescription = "Delete model ${definition.key}", tint = c.danger, modifier = Modifier.size(18.dp))
            }
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun ProviderEditorSheetContent(
    initial: ModelProviderConfig?,
    referencedModelKeys: List<String>,
    secrets: List<VaultSecretMeta>,
    onOpenAddSecret: () -> Unit,
    onTestConnection: (TestConnectionRequest) -> Unit,
    onCancel: () -> Unit,
    onSave: (providerId: String, protocol: String, baseUrl: String, sessionBehavior: String) -> Unit,
) {
    val c = LocalAuraColors.current
    var providerId by remember(initial) { mutableStateOf(initial?.id.orEmpty()) }
    var protocol by remember(initial) { mutableStateOf(initial?.protocol?.ifBlank { "openai_chat_compat" } ?: "openai_chat_compat") }
    var baseUrl by remember(initial) { mutableStateOf(initial?.baseUrl.orEmpty()) }
    var sessionBehavior by remember(initial) { mutableStateOf(initial?.sessionBehavior?.ifBlank { "none" } ?: "none") }
    var probeSecretRef by remember(initial) { mutableStateOf(initial?.apiKeyRef.orEmpty()) }

    val idValid = ConfigPatchBuilders.isValidModelKey(providerId)
    val urlValid = baseUrl.trim().startsWith("http://") || baseUrl.trim().startsWith("https://")
    val renameBlocked = initial != null &&
        providerId.trim().lowercase() != initial.id &&
        referencedModelKeys.isNotEmpty()
    val canSave = idValid && protocol.isNotBlank() && urlValid && !renameBlocked

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .verticalScroll(rememberScrollState())
            .padding(horizontal = 18.dp, vertical = 14.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        Text(
            if (initial == null) "Add Provider Preset" else "Edit Provider: ${initial.id}",
            style = MaterialTheme.typography.headlineSmall,
            color = c.ink,
        )
        WizardTextField(
            label = "PROVIDER ID (a-z, 0-9, _, -)",
            value = providerId,
            onValueChange = { providerId = it.trim().lowercase() },
            placeholder = "router9",
            useMono = true,
        )
        Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
            Text("PROTOCOL", style = MaterialTheme.typography.labelSmall, color = c.ink3)
            FlowRow(
                horizontalArrangement = Arrangement.spacedBy(8.dp),
                verticalArrangement = Arrangement.spacedBy(2.dp),
            ) {
                SUPPORTED_MODEL_PROTOCOLS.forEach { (id, label) ->
                    AuraPillChip(
                        label = label,
                        selected = protocol == id,
                        onClick = { protocol = id },
                    )
                }
            }
        }
        WizardTextField(
            label = "BASE URL (BIOMETRIC ON CHANGE)",
            value = baseUrl,
            onValueChange = { baseUrl = it },
            placeholder = "https://router9.example/v1",
            useMono = true,
        )
        Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
            Text("SESSION BEHAVIOR", style = MaterialTheme.typography.labelSmall, color = c.ink3)
            AuraSegmentedControl(
                options = listOf(
                    AuraSegmentOption("none", "None"),
                    AuraSegmentOption("opencode-session", "OpenCode"),
                ),
                selected = sessionBehavior,
                onSelect = { sessionBehavior = it },
            )
        }
        SecretRefPickerField(
            label = "TEST PROBE API KEY REF (OPTIONAL)",
            value = probeSecretRef,
            onValueChange = { probeSecretRef = it },
            secrets = secrets,
            onOpenAddSecret = onOpenAddSecret,
        )
        if (!canSave && (providerId.isNotBlank() || baseUrl.isNotBlank())) {
            val hint = when {
                renameBlocked -> "Cannot rename \"${initial?.id}\" while referenced by models: ${referencedModelKeys.joinToString(", ")}."
                !idValid -> "Provider ID must start with a lowercase letter and use only a-z, 0-9, _, -."
                !urlValid -> "Base URL must start with https:// or http://."
                else -> "Fill required provider fields."
            }
            Text(hint, style = MaterialTheme.typography.labelSmall, color = c.warn)
        }
        Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(10.dp)) {
            AuraActionButton(
                label = "Test",
                leadingIcon = AuraIcons.Plug,
                fullWidth = true,
                enabled = urlValid,
                onClick = {
                    onTestConnection(
                        TestConnectionRequest(
                            kind = "models",
                            provider = providerId.ifBlank { protocol },
                            baseUrl = baseUrl.trim(),
                            credentialRef = probeSecretRef.trim().ifBlank { null },
                            allowPrivateEndpoint = isLocalOrPrivateUrl(baseUrl),
                        ),
                    )
                },
                modifier = Modifier.weight(0.9f),
            )
            AuraActionButton(
                label = "Cancel",
                fullWidth = true,
                onClick = onCancel,
                modifier = Modifier.weight(0.8f),
            )
            AuraActionButton(
                label = "Preview",
                variant = AuraButtonVariant.Primary,
                fullWidth = true,
                enabled = canSave,
                onClick = { onSave(providerId.trim().lowercase(), protocol, baseUrl.trim(), sessionBehavior) },
                modifier = Modifier.weight(1.1f),
            )
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun ModelEditorSheetContent(
    initial: ModelDefinitionConfig?,
    configuredProviders: List<ModelProviderConfig>,
    secrets: List<VaultSecretMeta>,
    discoveryState: ModelDiscoveryUiState,
    onOpenAddSecret: () -> Unit,
    onTestConnection: (TestConnectionRequest) -> Unit,
    onDiscoverModels: (DiscoverModelsRequest) -> Unit,
    onClearDiscoveredModels: () -> Unit,
    onCancel: () -> Unit,
    onSave: (
        defKey: String,
        provider: String?,
        protocol: String?,
        modelId: String,
        baseUrl: String?,
        apiKeyRef: String?,
        contextTokens: Int,
        tokenizer: String,
        isLocal: Boolean,
    ) -> Unit,
) {
    val c = LocalAuraColors.current
    var defKey by remember(initial) { mutableStateOf(initial?.key.orEmpty()) }
    var standaloneMode by remember(initial) {
        mutableStateOf(initial != null && initial.provider.isBlank())
    }
    var providerId by remember(initial, configuredProviders) {
        mutableStateOf(
            initial?.provider?.takeIf { it.isNotBlank() }
                ?: configuredProviders.firstOrNull()?.id
                ?: "anthropic",
        )
    }
    var protocol by remember(initial) {
        mutableStateOf(initial?.protocol?.ifBlank { "openai_chat_compat" } ?: "openai_chat_compat")
    }
    var modelId by remember(initial) { mutableStateOf(initial?.model.orEmpty()) }
    var baseUrlOverride by remember(initial) { mutableStateOf(initial?.baseUrlOverride.orEmpty()) }
    var apiKeyRef by remember(initial) { mutableStateOf(initial?.apiKeyRef.orEmpty()) }
    var contextTokens by remember(initial) {
        val defaultCtx = initial?.contextTokens?.takeIf { it > 0 } ?: 128000
        mutableStateOf(defaultCtx.toString())
    }
    var tokenizer by remember(initial) {
        mutableStateOf(initial?.tokenizer?.ifBlank { "cl100k_base" } ?: "cl100k_base")
    }
    var discoveryQuery by remember(initial) { mutableStateOf("") }

    val inheritedBaseUrl = remember(providerId, configuredProviders) {
        configuredProviders.firstOrNull { it.id == providerId }?.baseUrl
            ?: BUILTIN_MODEL_PROVIDERS.firstOrNull { it.id == providerId }?.baseUrl
            ?: ""
    }
    val effectiveProbeUrl = baseUrlOverride.trim().ifBlank { inheritedBaseUrl }
    val ctxInt = contextTokens.trim().toIntOrNull() ?: 0
    val keyValid = ConfigPatchBuilders.isValidModelKey(defKey)
    val standaloneValid = !standaloneMode || (protocol.isNotBlank() && baseUrlOverride.trim().isNotBlank())
    val canSave = keyValid && modelId.trim().isNotBlank() && ctxInt > 0 && tokenizer.trim().isNotBlank() && standaloneValid

    val selectableProviders = remember(configuredProviders) {
        val seen = LinkedHashSet<String>()
        val items = ArrayList<Pair<String, String>>()
        configuredProviders.forEach { p ->
            if (seen.add(p.id)) items.add(p.id to p.id)
        }
        BUILTIN_MODEL_PROVIDERS.forEach { b ->
            if (seen.add(b.id)) items.add(b.id to b.label)
        }
        items
    }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .verticalScroll(rememberScrollState())
            .padding(horizontal = 18.dp, vertical = 14.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        Text(
            if (initial == null) "Add Model Definition" else "Edit Model: ${initial.key}",
            style = MaterialTheme.typography.headlineSmall,
            color = c.ink,
        )
        WizardTextField(
            label = "DEFINITION KEY (e.g. primary, fast)",
            value = defKey,
            onValueChange = { defKey = it.trim().lowercase() },
            placeholder = "fast",
            useMono = true,
        )
        Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
            Text("PROVIDER", style = MaterialTheme.typography.labelSmall, color = c.ink3)
            FlowRow(
                horizontalArrangement = Arrangement.spacedBy(8.dp),
                verticalArrangement = Arrangement.spacedBy(2.dp),
            ) {
                selectableProviders.forEach { (id, label) ->
                    AuraPillChip(
                        label = label,
                        selected = !standaloneMode && providerId == id,
                        onClick = {
                            standaloneMode = false
                            providerId = id
                            discoveryQuery = ""
                            onClearDiscoveredModels()
                        },
                    )
                }
                AuraPillChip(
                    label = "Standalone / Local",
                    selected = standaloneMode,
                    onClick = {
                        standaloneMode = true
                        discoveryQuery = ""
                        onClearDiscoveredModels()
                    },
                )
            }
        }
        if (standaloneMode) {
            Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                Text("PROTOCOL", style = MaterialTheme.typography.labelSmall, color = c.ink3)
                FlowRow(
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                    verticalArrangement = Arrangement.spacedBy(2.dp),
                ) {
                    SUPPORTED_MODEL_PROTOCOLS.forEach { (id, label) ->
                        AuraPillChip(
                            label = label,
                            selected = protocol == id,
                            onClick = {
                                protocol = id
                                discoveryQuery = ""
                                onClearDiscoveredModels()
                            },
                        )
                    }
                }
            }
        }
        WizardTextField(
            label = "MODEL ID",
            value = modelId,
            onValueChange = { modelId = it },
            placeholder = "gpt-5 / claude-sonnet-4-5",
            useMono = true,
        )
        WizardTextField(
            label = if (standaloneMode) "BASE URL (REQUIRED)" else "BASE URL OVERRIDE (OPTIONAL)",
            value = baseUrlOverride,
            onValueChange = { baseUrlOverride = it },
            placeholder = inheritedBaseUrl.ifBlank { "http://127.0.0.1:11434/v1" },
            useMono = true,
        )
        SecretRefPickerField(
            label = "API KEY REF",
            value = apiKeyRef,
            onValueChange = { apiKeyRef = it },
            secrets = secrets,
            onOpenAddSecret = onOpenAddSecret,
        )
        ModelDiscoveryPickerPanel(
            discoveryState = discoveryState,
            selectedModelId = modelId,
            query = discoveryQuery,
            onQueryChange = { discoveryQuery = it },
            canFetch = !discoveryState.loading && (effectiveProbeUrl.isNotBlank() || (!standaloneMode && providerId.isNotBlank()) || standaloneMode),
            onFetch = {
                discoveryQuery = ""
                onDiscoverModels(
                    ModelDiscoveryHelpers.buildRequest(
                        standaloneMode = standaloneMode,
                        providerId = providerId,
                        protocol = protocol,
                        baseUrlOverride = baseUrlOverride,
                        apiKeyRef = apiKeyRef,
                    ),
                )
            },
            onSelectModel = { picked ->
                val (nextModelId, nextContextTokens) = ModelDiscoveryHelpers.applySelection(
                    currentContextTokens = contextTokens,
                    selected = picked,
                )
                modelId = nextModelId
                contextTokens = nextContextTokens
            },
        )
        Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(10.dp)) {
            Box(modifier = Modifier.weight(1f)) {
                WizardTextField(
                    label = "CONTEXT TOKENS",
                    value = contextTokens,
                    onValueChange = { contextTokens = it.filter(Char::isDigit) },
                    placeholder = "128000",
                    useMono = true,
                )
            }
            Box(modifier = Modifier.weight(1f)) {
                WizardTextField(
                    label = "TOKENIZER",
                    value = tokenizer,
                    onValueChange = { tokenizer = it },
                    placeholder = "cl100k_base",
                    useMono = true,
                )
            }
        }
        if (!canSave && (defKey.isNotBlank() || modelId.isNotBlank())) {
            val hint = when {
                !keyValid -> "Definition key must start with a lowercase letter and use only a-z, 0-9, _, -."
                modelId.isBlank() -> "Model ID is required."
                !standaloneValid -> "Standalone mode requires protocol and base URL."
                ctxInt <= 0 -> "Context tokens must be positive."
                else -> "Tokenizer is required."
            }
            Text(hint, style = MaterialTheme.typography.labelSmall, color = c.warn)
        }
        Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(10.dp)) {
            AuraActionButton(
                label = "Test",
                leadingIcon = AuraIcons.Plug,
                fullWidth = true,
                enabled = effectiveProbeUrl.isNotBlank() || (!standaloneMode && providerId.isNotBlank()),
                onClick = {
                    onTestConnection(
                        TestConnectionRequest(
                            kind = "models",
                            provider = if (standaloneMode) protocol else providerId,
                            baseUrl = effectiveProbeUrl.ifBlank { null },
                            credentialRef = apiKeyRef.trim().ifBlank { null },
                            allowPrivateEndpoint = isLocalOrPrivateUrl(effectiveProbeUrl),
                        ),
                    )
                },
                modifier = Modifier.weight(0.9f),
            )
            AuraActionButton(
                label = "Cancel",
                fullWidth = true,
                onClick = onCancel,
                modifier = Modifier.weight(0.8f),
            )
            AuraActionButton(
                label = "Preview",
                variant = AuraButtonVariant.Primary,
                fullWidth = true,
                enabled = canSave,
                onClick = {
                    onSave(
                        defKey.trim().lowercase(),
                        if (standaloneMode) null else providerId,
                        if (standaloneMode) protocol else null,
                        modelId.trim(),
                        baseUrlOverride.trim().ifBlank { null },
                        apiKeyRef.trim().ifBlank { null },
                        ctxInt,
                        tokenizer.trim(),
                        isLocalOrPrivateUrl(effectiveProbeUrl),
                    )
                },
                modifier = Modifier.weight(1.1f),
            )
        }
    }
}

@Composable
private fun ModelDiscoveryPickerPanel(
    discoveryState: ModelDiscoveryUiState,
    selectedModelId: String,
    query: String,
    onQueryChange: (String) -> Unit,
    canFetch: Boolean,
    onFetch: () -> Unit,
    onSelectModel: (DiscoveredModel) -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    val response = discoveryState.response
    val allModels = if (response?.ok == true) response.models else emptyList()
    val filtered = remember(allModels, query) {
        ModelDiscoveryHelpers.filterModels(allModels, query)
    }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Sm))
            .background(c.surface)
            .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Sm))
            .padding(12.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            AuraActionButton(
                label = if (discoveryState.loading) "Fetching..." else "Fetch Models",
                leadingIcon = AuraIcons.Retry,
                compact = true,
                enabled = canFetch,
                onClick = onFetch,
            )
            if (response?.ok == true) {
                Text(
                    "${response.models.size} models · ${response.latencyMs}ms",
                    style = TextStyle(fontFamily = mono, fontSize = 11.sp, color = c.ink3),
                )
            }
        }

        if (!discoveryState.error.isNullOrBlank()) {
            StatusCard(text = discoveryState.error, isError = true)
        }

        if (response?.ok == true) {
            if (allModels.isEmpty()) {
                Text(
                    "Provider returned no models.",
                    style = MaterialTheme.typography.bodySmall,
                    color = c.ink3,
                )
            } else {
                WizardTextField(
                    label = "FILTER MODELS",
                    value = query,
                    onValueChange = onQueryChange,
                    placeholder = "Search model ID or name...",
                    useMono = true,
                )
                if (filtered.isEmpty()) {
                    Text(
                        "No models match \"$query\".",
                        style = MaterialTheme.typography.bodySmall,
                        color = c.ink3,
                    )
                } else {
                    Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                        filtered.take(25).forEach { item ->
                            val isSelected = selectedModelId.trim() == item.id
                            val ctxBadge = ModelDiscoveryHelpers.formatContextTokensBadge(item.contextTokens)
                            Row(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .clip(RoundedCornerShape(AuraRadius.Sm))
                                    .background(if (isSelected) c.bg else c.surface)
                                    .border(
                                        width = if (isSelected) 1.5.dp else 1.dp,
                                        color = if (isSelected) c.ok else c.hairline,
                                        shape = RoundedCornerShape(AuraRadius.Sm),
                                    )
                                    .clickable(role = Role.Button) { onSelectModel(item) }
                                    .padding(horizontal = 10.dp, vertical = 8.dp),
                                horizontalArrangement = Arrangement.SpaceBetween,
                                verticalAlignment = Alignment.CenterVertically,
                            ) {
                                Column(
                                    modifier = Modifier.weight(1f),
                                    verticalArrangement = Arrangement.spacedBy(2.dp),
                                ) {
                                    Text(
                                        item.id,
                                        style = TextStyle(
                                            fontFamily = mono,
                                            fontSize = 12.sp,
                                            fontWeight = FontWeight.SemiBold,
                                            color = c.ink,
                                        ),
                                        maxLines = 1,
                                        overflow = TextOverflow.Ellipsis,
                                    )
                                    val sub = listOfNotNull(
                                        item.displayName?.takeIf { it.isNotBlank() && it != item.id },
                                        item.ownedBy?.takeIf { it.isNotBlank() },
                                    ).joinToString(" · ")
                                    if (sub.isNotBlank()) {
                                        Text(
                                            sub,
                                            style = MaterialTheme.typography.labelSmall,
                                            color = c.ink3,
                                            maxLines = 1,
                                            overflow = TextOverflow.Ellipsis,
                                        )
                                    }
                                }
                                if (ctxBadge != null) {
                                    Spacer(modifier = Modifier.width(8.dp))
                                    InspectorBadge(text = ctxBadge, accent = c.ink2)
                                }
                            }
                        }
                        if (filtered.size > 25) {
                            Text(
                                "Showing 25 of ${filtered.size} matches. Refine search to narrow.",
                                style = MaterialTheme.typography.labelSmall,
                                color = c.ink3,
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
private fun SecretRefPickerField(
    label: String,
    value: String,
    onValueChange: (String) -> Unit,
    secrets: List<VaultSecretMeta>,
    onOpenAddSecret: () -> Unit,
) {
    val c = LocalAuraColors.current
    var manualEntry by remember(secrets) {
        val matchesVault = value.isNotBlank() && secrets.any { "vault://${it.name}" == value }
        mutableStateOf(secrets.isEmpty() || (value.isNotBlank() && !matchesVault))
    }
    Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Text(label, style = MaterialTheme.typography.labelSmall, color = c.ink3)
            AuraPillChip(
                label = if (manualEntry) "Pick from Vault" else "Custom ref",
                compact = true,
                onClick = { manualEntry = !manualEntry },
            )
        }
        if (!manualEntry) {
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
                    label = "Add secret…",
                    leadingIcon = AuraIcons.Plus,
                    onClick = onOpenAddSecret,
                )
            }
        } else {
            WizardTextField(
                label = "SECRET REFERENCE (vault:// or env://)",
                value = value,
                onValueChange = onValueChange,
                placeholder = "vault://api_key or env://API_KEY",
                useMono = true,
            )
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun PersonasStaffSection(
    state: ConfigControlUiState,
    onValidateAndPreview: (JsonObject, String) -> Unit,
) {
    val c = LocalAuraColors.current
    val cfg = state.document?.config
    val personas = remember(state.activeRevision, cfg) {
        ConfigDocumentParsers.parsePersonas(cfg)
    }
    var selectedPersonaId by remember(state.activeRevision, personas) {
        mutableStateOf(personas.firstOrNull()?.id ?: "main")
    }
    var creatingNew by remember(state.activeRevision) { mutableStateOf(personas.isEmpty()) }
    val activePersona = personas.firstOrNull { it.id == selectedPersonaId }

    var personaId by remember(state.activeRevision, selectedPersonaId, creatingNew) {
        mutableStateOf(if (creatingNew) "" else activePersona?.id ?: "main")
    }
    var personaName by remember(state.activeRevision, selectedPersonaId, creatingNew) {
        mutableStateOf(if (creatingNew) "" else activePersona?.name.orEmpty())
    }
    var inlineSoul by remember(state.activeRevision, selectedPersonaId, creatingNew) {
        mutableStateOf(
            if (creatingNew) {
                ""
            } else {
                activePersona?.soul?.ifBlank { activePersona.instructions }.orEmpty()
            },
        )
    }
    var budgetTokens by remember(state.activeRevision, selectedPersonaId, creatingNew) {
        mutableStateOf((activePersona?.budgetTokens ?: 32000).toString())
    }
    var modelRoute by remember(state.activeRevision, selectedPersonaId, creatingNew) {
        mutableStateOf(activePersona?.modelRoute ?: "default")
    }
    var audience by remember(state.activeRevision, selectedPersonaId, creatingNew) {
        mutableStateOf(activePersona?.audience ?: "owner")
    }
    var avatarSheetOpen by remember { mutableStateOf(false) }
    var avatarProfile by remember(personaId) {
        mutableStateOf(AvatarProfile(agentId = personaId.ifBlank { "main" }))
    }

    ControlCard(
        title = "Personas, Inline Soul & Staff (${personas.size})",
        subtitle = "Select an existing persona or add a new one. Edits preserve untouched tools, bindings, and limits.",
    ) {
        FlowRow(
            horizontalArrangement = Arrangement.spacedBy(8.dp),
            verticalArrangement = Arrangement.spacedBy(2.dp),
        ) {
            personas.forEach { p ->
                AuraPillChip(
                    label = p.name.ifBlank { p.id },
                    selected = !creatingNew && selectedPersonaId == p.id,
                    onClick = {
                        creatingNew = false
                        selectedPersonaId = p.id
                    },
                )
            }
            AuraPillChip(
                label = "New Persona",
                leadingIcon = AuraIcons.Plus,
                selected = creatingNew,
                onClick = { creatingNew = true },
            )
        }
        if (!creatingNew && !activePersona?.soulFile.isNullOrBlank() && activePersona?.soul.isNullOrBlank()) {
            StatusCard(
                text = "Currently loaded from soul_file: ${activePersona?.soulFile}. Saving inline soul replaces soul_file.",
                isError = false,
            )
        }
        WizardTextField("PERSONA ID", personaId, { personaId = it.trim().lowercase() }, "main", useMono = true)
        WizardTextField("DISPLAY NAME", personaName, { personaName = it }, "Aura")
        WizardTextField("INLINE SOUL (DB-STORED)", inlineSoul, { inlineSoul = it }, "Persona instructions…", minLines = 4)
        Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(10.dp)) {
            Box(modifier = Modifier.weight(1f)) {
                WizardTextField("BUDGET TOKENS", budgetTokens, { budgetTokens = it.filter(Char::isDigit) }, "32000", useMono = true)
            }
            Box(modifier = Modifier.weight(1f)) {
                WizardTextField("MODEL ROUTE", modelRoute, { modelRoute = it }, "default", useMono = true)
            }
        }
        Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
            Text("AUDIENCE (BIOMETRIC)", style = MaterialTheme.typography.labelSmall, color = c.ink3)
            AuraSegmentedControl(
                options = listOf(
                    AuraSegmentOption("owner", "Owner"),
                    AuraSegmentOption("trusted", "Trusted"),
                    AuraSegmentOption("public", "Public"),
                ),
                selected = audience.lowercase(),
                onSelect = { audience = it },
            )
        }
        AuraActionButton(
            label = "Preview Persona Update",
            variant = AuraButtonVariant.Primary,
            fullWidth = true,
            enabled = personaId.isNotBlank() && (budgetTokens.toIntOrNull() ?: 0) > 0,
            onClick = {
                val patch = ConfigPatchBuilders.buildPersonaInlineSoulAndBudgetPatch(
                    personaId = personaId,
                    personaName = personaName.ifBlank { personaId },
                    inlineSoul = inlineSoul,
                    budgetTokens = budgetTokens.toIntOrNull() ?: 32000,
                    modelRoute = modelRoute,
                    audience = audience.ifBlank { null },
                    existingConfig = cfg,
                )
                onValidateAndPreview(patch, "update persona $personaId")
            },
        )
        AuraActionButton(
            label = "Customize Avatar Presence (${avatarProfile.presetId.label})",
            variant = AuraButtonVariant.Secondary,
            fullWidth = true,
            onClick = { avatarSheetOpen = true },
        )
    }

    AvatarCustomizeSheet(
        visible = avatarSheetOpen,
        initialProfile = avatarProfile,
        personaName = personaName.ifBlank { personaId.ifBlank { "Aura" } },
        onDismiss = { avatarSheetOpen = false },
        onSave = { updated ->
            avatarProfile = updated
            avatarSheetOpen = false
        },
    )
}

@Composable
private fun SecretsVaultSection(
    secrets: List<VaultSecretMeta>,
    onOpenAddSecret: () -> Unit,
    onDeleteSecret: (String, Boolean) -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    var pendingDelete by remember { mutableStateOf<VaultSecretMeta?>(null) }

    ControlCard(
        title = "Secrets Vault (${secrets.size})",
        subtitle = "Encrypted with AES-256-GCM envelope keys. All writes and deletes require hardware biometric proof.",
    ) {
        AuraActionButton(
            label = "Add or Rotate Secret",
            variant = AuraButtonVariant.Primary,
            fullWidth = true,
            onClick = onOpenAddSecret,
        )
        if (secrets.isEmpty()) {
            Text("No vault:// secrets stored yet.", style = MaterialTheme.typography.bodyMedium, color = c.ink3)
        } else {
            secrets.forEach { item ->
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(AuraRadius.Sm))
                        .background(c.bg)
                        .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Sm))
                        .padding(12.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.SpaceBetween,
                ) {
                    Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                        Text(
                            "vault://${item.name}",
                            style = TextStyle(fontFamily = mono, fontSize = 13.sp, fontWeight = FontWeight.Medium, color = c.ink),
                        )
                        Text(
                            "${item.fingerprint} · v${item.keyVersion} · ${item.meshScope}",
                            style = TextStyle(fontFamily = mono, fontSize = 11.sp, color = c.ink3),
                        )
                    }
                    IconButton(
                        onClick = { pendingDelete = item },
                        modifier = Modifier.size(48.dp),
                    ) {
                        Icon(AuraIcons.Trash, contentDescription = "Delete ${item.name}", tint = c.danger, modifier = Modifier.size(18.dp))
                    }
                }
            }
        }
    }

    pendingDelete?.let { secret ->
        AuraConfirmSheet(
            visible = true,
            title = "Delete vault://${secret.name}?",
            message = "Hardware biometric proof will be required. Active config references must be removed first.",
            confirmLabel = "Delete Secret",
            confirmVariant = AuraButtonVariant.Destructive,
            onDismiss = { pendingDelete = null },
            onConfirm = {
                val targetName = secret.name
                pendingDelete = null
                onDeleteSecret(targetName, false)
            },
        )
    }
}

@Composable
private fun ChannelsSection(
    state: ConfigControlUiState,
    onValidateAndPreview: (JsonObject, String) -> Unit,
    onTestConnection: (TestConnectionRequest) -> Unit,
    onOpenAddSecret: () -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    val cfg = state.document?.config
    var channelKind by remember(state.activeRevision) { mutableStateOf("telegram") }
    val channelView = remember(state.activeRevision, cfg, channelKind) {
        ConfigDocumentParsers.parseChannel(cfg, channelKind)
    }

    var enabled by remember(state.activeRevision, cfg, channelKind) {
        mutableStateOf(channelView.enabled)
    }
    var tokenRef by remember(state.activeRevision, cfg, channelKind) {
        mutableStateOf(channelView.botTokenRef)
    }

    ControlCard(
        title = "Messaging Channels",
        subtitle = "Configure Discord, Telegram, and Email adapters. Existing allowlists and extra accounts are preserved.",
    ) {
        AuraSegmentedControl(
            options = listOf(
                AuraSegmentOption("telegram", "Telegram"),
                AuraSegmentOption("discord", "Discord"),
                AuraSegmentOption("email", "Email"),
            ),
            selected = channelKind,
            onSelect = { channelKind = it },
        )
        Row(
            modifier = Modifier.fillMaxWidth().heightIn(min = 48.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Text("Enable $channelKind adapter", style = MaterialTheme.typography.bodyMedium, color = c.ink)
            Switch(checked = enabled, onCheckedChange = { enabled = it })
        }
        if (channelKind != "email") {
            if (channelView.accountCount > 0) {
                Text(
                    "Account: ${channelView.accountName} (${channelView.accountCount} configured · ${channelView.allowedUserIds.size} allowed users)",
                    style = TextStyle(fontFamily = mono, fontSize = 11.sp, color = c.ink3),
                )
            }
            SecretRefPickerField(
                label = "BOT TOKEN REF",
                value = tokenRef,
                onValueChange = { tokenRef = it },
                secrets = state.secrets,
                onOpenAddSecret = onOpenAddSecret,
            )
        }
        state.lastTestConnection?.let { res ->
            StatusCard(
                text = if (res.ok) "Channel probe OK (${res.latencyMs}ms)" else (res.message ?: "Channel probe failed"),
                isError = !res.ok,
            )
        }
        Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(10.dp)) {
            AuraActionButton(
                label = "Test Connection",
                leadingIcon = AuraIcons.Plug,
                fullWidth = true,
                enabled = channelKind != "email" && tokenRef.isNotBlank(),
                onClick = {
                    onTestConnection(
                        TestConnectionRequest(
                            kind = "channel",
                            provider = channelKind,
                            credentialRef = tokenRef.trim().takeIf { channelKind != "email" && it.isNotEmpty() },
                        ),
                    )
                },
                modifier = Modifier.weight(1f),
            )
            AuraActionButton(
                label = "Preview & Apply",
                variant = AuraButtonVariant.Primary,
                fullWidth = true,
                onClick = {
                    val patch = ConfigPatchBuilders.buildChannelPatch(
                        channelKind = channelKind,
                        enabled = enabled,
                        tokenSecretRef = tokenRef.trim().takeIf { channelKind != "email" && it.isNotEmpty() },
                        existingConfig = cfg,
                    )
                    onValidateAndPreview(patch, "update $channelKind channel")
                },
                modifier = Modifier.weight(1.2f),
            )
        }
    }
}

@Composable
private fun SecurityApprovalsSection(
    state: ConfigControlUiState,
    onValidateAndPreview: (JsonObject, String) -> Unit,
    onOpenPairedDevices: () -> Unit,
) {
    val cfg = state.document?.config
    val secView = remember(state.activeRevision, cfg) {
        ConfigDocumentParsers.parseSecurity(cfg)
    }

    var approvalMode by remember(state.activeRevision, cfg) {
        mutableStateOf(secView.approvalMode)
    }
    var sandboxMode by remember(state.activeRevision, cfg) {
        mutableStateOf(secView.sandboxMode)
    }
    var reviewerEnabled by remember(state.activeRevision, cfg) {
        mutableStateOf(secView.reviewerEnabled)
    }
    var standingGrantTtl by remember(state.activeRevision, cfg) {
        mutableStateOf(secView.standingGrantTtl)
    }

    ControlCard(
        title = "Security, Reviewer & Approvals",
        subtitle = "Tier-2 security boundaries and guardrail lowering always enforce aura-config-apply-v1 biometric verification.",
    ) {
        Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
            Text("APPROVAL MODE", style = MaterialTheme.typography.labelSmall, color = LocalAuraColors.current.ink3)
            AuraSegmentedControl(
                options = listOf(
                    AuraSegmentOption("strict", "Strict"),
                    AuraSegmentOption("auto_safe", "Auto Safe"),
                    AuraSegmentOption("bypass", "Bypass"),
                ),
                selected = approvalMode.lowercase(),
                onSelect = { approvalMode = it },
            )
        }
        Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
            Text("SANDBOX MODE (TIER 2)", style = MaterialTheme.typography.labelSmall, color = LocalAuraColors.current.ink3)
            AuraSegmentedControl(
                options = listOf(
                    AuraSegmentOption("enforce", "Enforce"),
                    AuraSegmentOption("none", "None", leadingIcon = AuraIcons.Lock),
                ),
                selected = sandboxMode.lowercase(),
                onSelect = { sandboxMode = it },
            )
        }
        Row(
            modifier = Modifier.fillMaxWidth().heightIn(min = 48.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Text("Action Reviewer Active", style = MaterialTheme.typography.bodyMedium, color = LocalAuraColors.current.ink)
            Switch(checked = reviewerEnabled, onCheckedChange = { reviewerEnabled = it })
        }
        WizardTextField("STANDING GRANT TTL", standingGrantTtl, { standingGrantTtl = it }, "168h", useMono = true)
        Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(10.dp)) {
            AuraActionButton(
                label = "Paired Devices",
                leadingIcon = AuraIcons.Shield,
                fullWidth = true,
                onClick = onOpenPairedDevices,
                modifier = Modifier.weight(1f),
            )
            AuraActionButton(
                label = "Preview Security",
                variant = AuraButtonVariant.Primary,
                fullWidth = true,
                enabled = standingGrantTtl.isNotBlank(),
                onClick = {
                    val patch = ConfigPatchBuilders.buildSecurityAndReviewerPatch(
                        approvalMode = approvalMode,
                        sandboxMode = sandboxMode,
                        reviewerEnabled = reviewerEnabled,
                        standingGrantTtl = standingGrantTtl,
                    )
                    onValidateAndPreview(patch, "update security and reviewer policy")
                },
                modifier = Modifier.weight(1.2f),
            )
        }
    }
}

@Composable
private fun BroadcastQuietHoursSection(
    state: ConfigControlUiState,
    onValidateAndPreview: (JsonObject, String) -> Unit,
) {
    val cfg = state.document?.config
    val bcView = remember(state.activeRevision, cfg) {
        ConfigDocumentParsers.parseBroadcast(cfg)
    }

    var timezone by remember(state.activeRevision, cfg) { mutableStateOf(bcView.timezone) }
    var quietEnabled by remember(state.activeRevision, cfg) { mutableStateOf(bcView.quietHoursEnabled) }
    var quietStart by remember(state.activeRevision, cfg) { mutableStateOf(bcView.quietHoursStart) }
    var quietEnd by remember(state.activeRevision, cfg) { mutableStateOf(bcView.quietHoursEnd) }
    var maxDigestItems by remember(state.activeRevision, cfg) { mutableStateOf(bcView.maxDigestItems.toString()) }
    var maxDeliveryAge by remember(state.activeRevision, cfg) { mutableStateOf(bcView.maxDeliveryAge) }
    var minDispatchGap by remember(state.activeRevision, cfg) { mutableStateOf(bcView.minDispatchGap) }

    ControlCard(
        title = "Broadcast & Quiet Hours",
        subtitle = "Hot-reloads broadcast.PolicySnapshot atomically for proactive notifications and digests.",
    ) {
        WizardTextField("TIMEZONE (IANA)", timezone, { timezone = it }, "Asia/Jakarta", useMono = true)
        Row(
            modifier = Modifier.fillMaxWidth().heightIn(min = 48.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Text("Quiet Hours Enabled", style = MaterialTheme.typography.bodyMedium, color = LocalAuraColors.current.ink)
            Switch(checked = quietEnabled, onCheckedChange = { quietEnabled = it })
        }
        Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(10.dp)) {
            Box(modifier = Modifier.weight(1f)) {
                WizardTextField("START (HH:MM)", quietStart, { quietStart = it }, "23:00", useMono = true)
            }
            Box(modifier = Modifier.weight(1f)) {
                WizardTextField("END (HH:MM)", quietEnd, { quietEnd = it }, "07:00", useMono = true)
            }
        }
        Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(10.dp)) {
            Box(modifier = Modifier.weight(1f)) {
                WizardTextField("MAX DIGEST ITEMS", maxDigestItems, { maxDigestItems = it.filter(Char::isDigit) }, "20", useMono = true)
            }
            Box(modifier = Modifier.weight(1f)) {
                WizardTextField("MAX DELIVERY AGE", maxDeliveryAge, { maxDeliveryAge = it }, "24h", useMono = true)
            }
        }
        WizardTextField("MIN DISPATCH GAP", minDispatchGap, { minDispatchGap = it }, "5s", useMono = true)
        AuraActionButton(
            label = "Preview Broadcast Update",
            variant = AuraButtonVariant.Primary,
            fullWidth = true,
            enabled = timezone.isNotBlank() && quietStart.isNotBlank() && quietEnd.isNotBlank(),
            onClick = {
                val patch = ConfigPatchBuilders.buildBroadcastQuietHoursPatch(
                    timezone = timezone,
                    quietHoursEnabled = quietEnabled,
                    quietHoursStart = quietStart,
                    quietHoursEnd = quietEnd,
                    maxDigestItems = maxDigestItems.toIntOrNull(),
                    maxDeliveryAge = maxDeliveryAge.ifBlank { null },
                    minDispatchGap = minDispatchGap.ifBlank { null },
                )
                onValidateAndPreview(patch, "update broadcast quiet hours")
            },
        )
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun AdvancedInspectorSection(
    state: ConfigControlUiState,
    onUpdateQuery: (String) -> Unit,
    onOpenRevisions: () -> Unit,
    onOpenYamlTools: () -> Unit,
    onEditLeafField: (pointer: String, rawValue: String, type: String) -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    val sections = state.filteredSchemaSections()
    var expandedPointers by remember { mutableStateOf(setOf<String>()) }
    var editingField by remember { mutableStateOf<ConfigSchemaFieldMeta?>(null) }
    var editValue by remember { mutableStateOf("") }

    ControlCard(
        title = "Schema-Driven Advanced Inspector",
        subtitle = "${state.schemaSections.size} top-level schema sections with x-aura-* tier, biometric, and provenance locks.",
    ) {
        WizardTextField("FILTER SECTIONS OR JSON POINTERS", state.inspectorQuery, onUpdateQuery, "Search models, security, storage…", useMono = true)
        Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(10.dp)) {
            AuraActionButton(
                label = "Revisions (${state.revisions.size})",
                leadingIcon = AuraIcons.History,
                compact = true,
                fullWidth = true,
                onClick = onOpenRevisions,
                modifier = Modifier.weight(1f),
            )
            AuraActionButton(
                label = "YAML Export/Import",
                leadingIcon = AuraIcons.File,
                compact = true,
                fullWidth = true,
                onClick = onOpenYamlTools,
                modifier = Modifier.weight(1f),
            )
        }
        sections.forEach { section ->
            val prov = state.provenanceFor(section.pointer)
            val expanded = section.pointer in expandedPointers
            SchemaSectionRow(
                section = section,
                provenance = prov,
                expanded = expanded,
                state = state,
                onToggleExpand = {
                    expandedPointers = if (expanded) expandedPointers - section.pointer else expandedPointers + section.pointer
                },
                onSelectLeafToEdit = { leaf, currentVal ->
                    editingField = leaf
                    editValue = currentVal
                },
            )
        }
        if (sections.isEmpty()) {
            Text(
                "No schema sections match \"${state.inspectorQuery}\".",
                style = TextStyle(fontFamily = mono, fontSize = 12.sp, color = c.ink3),
            )
        }
    }

    AuraModalBottomSheet(
        visible = editingField != null,
        onDismiss = { editingField = null },
    ) {
        editingField?.let { field ->
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(horizontal = 18.dp, vertical = 14.dp),
                verticalArrangement = Arrangement.spacedBy(12.dp),
            ) {
                Text("Edit ${field.pointer}", style = MaterialTheme.typography.titleMedium, color = c.ink)
                WizardTextField(
                    label = "${field.type.uppercase()} · TIER ${field.tier} · ${field.reload.uppercase()}",
                    value = editValue,
                    onValueChange = { editValue = it },
                    placeholder = "Enter value…",
                    useMono = true,
                )
                AuraActionButton(
                    label = "Preview Diff",
                    variant = AuraButtonVariant.Primary,
                    fullWidth = true,
                    enabled = editValue.isNotBlank(),
                    onClick = {
                        val target = field
                        val v = editValue
                        editingField = null
                        onEditLeafField(target.pointer, v, target.type)
                    },
                )
            }
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun RevisionsSection(
    revisions: List<ConfigRevisionEntry>,
    activeRevision: Long,
    onRollback: (Long) -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    var pendingRollback by remember { mutableStateOf<ConfigRevisionEntry?>(null) }

    ControlCard(
        title = "Revision History (${revisions.size})",
        subtitle = "Immutable configuration snapshots. Rolling back creates a forward revision verified by hardware biometrics.",
    ) {
        if (revisions.isEmpty()) {
            Text(
                "No committed control-plane revisions yet (active rev #$activeRevision).",
                style = MaterialTheme.typography.bodyMedium,
                color = c.ink3,
            )
        } else {
            revisions.forEach { rev ->
                val isActive = rev.revision == activeRevision
                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(AuraRadius.Sm))
                        .background(c.bg)
                        .border(1.dp, if (isActive) c.ok.copy(alpha = 0.5f) else c.hairline, RoundedCornerShape(AuraRadius.Sm))
                        .padding(12.dp),
                    verticalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                    Row(
                        modifier = Modifier.fillMaxWidth(),
                        horizontalArrangement = Arrangement.SpaceBetween,
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                            Text(
                                "rev #${rev.revision} · T${rev.tierApplied} · ${rev.meshScope}",
                                style = TextStyle(fontFamily = mono, fontSize = 12.5.sp, fontWeight = FontWeight.SemiBold, color = c.ink),
                            )
                            Text(
                                rev.reason.ifBlank { "Configuration update" },
                                style = MaterialTheme.typography.bodySmall,
                                color = c.ink2,
                            )
                        }
                        if (isActive) {
                            InspectorBadge(text = "Active", accent = c.ok)
                        } else {
                            AuraActionButton(
                                label = "Rollback",
                                variant = AuraButtonVariant.Primary,
                                dense = true,
                                onClick = { pendingRollback = rev },
                            )
                        }
                    }
                    FlowRow(
                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                        verticalArrangement = Arrangement.spacedBy(4.dp),
                    ) {
                        if (rev.biometricVerified) {
                            InspectorBadge(text = "Biometric", accent = c.ok)
                        }
                        if (rev.restartRequired) {
                            InspectorBadge(text = "Restart", accent = c.warn)
                        }
                        if (rev.actorPrincipalId.isNotBlank()) {
                            InspectorBadge(text = rev.actorPrincipalId, accent = c.ink3)
                        }
                        if (rev.createdAt.isNotBlank()) {
                            InspectorBadge(text = rev.createdAt.take(19), accent = c.ink3)
                        }
                    }
                }
            }
        }
    }

    pendingRollback?.let { target ->
        AuraConfirmSheet(
            visible = true,
            title = "Rollback to Revision #${target.revision}?",
            message = "Creates a new forward revision restoring snapshot #${target.revision} (${target.reason.ifBlank { "Configuration update" }}).",
            confirmLabel = "Verify & Rollback",
            confirmVariant = AuraButtonVariant.Primary,
            onDismiss = { pendingRollback = null },
            onConfirm = {
                val revNum = target.revision
                pendingRollback = null
                onRollback(revNum)
            },
        )
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun SchemaSectionRow(
    section: ConfigSchemaFieldMeta,
    provenance: ConfigProvenanceEntry?,
    expanded: Boolean,
    state: ConfigControlUiState,
    onToggleExpand: () -> Unit,
    onSelectLeafToEdit: (ConfigSchemaFieldMeta, String) -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Sm))
            .background(c.bg)
            .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Sm))
            .clickable(role = Role.Button, onClick = onToggleExpand)
            .padding(12.dp),
        verticalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth().heightIn(min = 32.dp),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Text(
                section.pointer,
                style = TextStyle(fontFamily = mono, fontSize = 13.sp, fontWeight = FontWeight.Medium, color = c.ink),
            )
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                Text(
                    "T${section.tier} · ${section.reload}",
                    style = TextStyle(fontFamily = mono, fontSize = 11.sp, color = c.ink3),
                )
                Icon(
                    if (expanded) AuraIcons.ChevronUp else AuraIcons.ChevronDown,
                    contentDescription = null,
                    tint = c.ink3,
                    modifier = Modifier.size(16.dp),
                )
            }
        }
        FlowRow(
            horizontalArrangement = Arrangement.spacedBy(6.dp),
            verticalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            if (provenance?.locked == true) {
                val lockLabel = when (provenance.source) {
                    "env" -> "Locked by ENV"
                    "yaml" -> "Locked by YAML"
                    else -> "Locked (${provenance.source})"
                }
                InspectorBadge(text = lockLabel, accent = c.warn)
            }
            if (section.biometric != "never") {
                InspectorBadge(text = "Biometric: ${section.biometric}", accent = c.ink2)
            }
            InspectorBadge(text = section.meshScope, accent = c.ink3)
        }
        if (expanded && section.children.isNotEmpty()) {
            HorizontalDivider(color = c.hairline, modifier = Modifier.padding(vertical = 4.dp))
            section.children.forEach { child ->
                val childProv = state.provenanceFor(child.pointer)
                val currentVal = resolvePointerValue(state.document?.config, child.pointer)
                val isEditableLeaf = child.children.isEmpty() && child.tier < 3 && childProv?.locked != true
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .heightIn(min = 48.dp)
                        .clip(RoundedCornerShape(6.dp))
                        .clickable(enabled = isEditableLeaf, role = Role.Button) {
                            onSelectLeafToEdit(child, currentVal)
                        }
                        .padding(horizontal = 6.dp, vertical = 6.dp),
                    horizontalArrangement = Arrangement.SpaceBetween,
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                        Text(child.pointer, style = TextStyle(fontFamily = mono, fontSize = 11.5.sp, color = c.ink))
                        if (currentVal.isNotEmpty()) {
                            Text(currentVal, style = TextStyle(fontFamily = mono, fontSize = 11.sp, color = c.ink3))
                        }
                    }
                    if (childProv?.locked == true) {
                        InspectorBadge(
                            text = if (childProv.source == "env") "Locked by ENV" else "Locked by YAML",
                            accent = c.warn,
                        )
                    } else if (isEditableLeaf) {
                        Icon(AuraIcons.RenamePencil, contentDescription = "Edit ${child.key}", tint = c.ink3, modifier = Modifier.size(15.dp))
                    }
                }
            }
        }
    }
}

private fun resolvePointerValue(root: JsonObject?, pointer: String): String {
    if (root == null) return ""
    var cur: JsonElement? = root
    for (seg in pointer.removePrefix("/").split('/')) {
        if (seg.isEmpty()) continue
        cur = (cur as? JsonObject)?.get(seg) ?: return ""
    }
    return when (cur) {
        is JsonPrimitive -> cur.content
        is JsonObject -> "{…}"
        is JsonArray -> "[${cur.size}]"
        else -> ""
    }
}

private fun formatBudgetUsd(micros: Long?): String {
    if (micros == null) return ""
    val whole = micros / 1_000_000L
    val rem = (micros % 1_000_000L).let { if (it < 0) -it else it }
    if (rem == 0L) return whole.toString()
    val frac = rem.toString().padStart(6, '0').trimEnd('0')
    return "$whole.$frac"
}

private fun isLocalOrPrivateUrl(rawUrl: String): Boolean {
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
private fun InspectorBadge(text: String, accent: androidx.compose.ui.graphics.Color) {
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
private fun DryRunDiffSheetContent(
    plan: ConfigPatchPlan,
    onCancel: () -> Unit,
    onConfirm: () -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .verticalScroll(rememberScrollState())
            .padding(horizontal = 18.dp, vertical = 14.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        Text("Dry-Run Diff Preview", style = MaterialTheme.typography.headlineSmall, color = c.ink)
        Text(
            "Tier ${plan.tierRequired} · ${if (plan.restartRequired) "Restart Required" else "Hot-Reload"} · sha256:${plan.canonicalPatchSha256.take(12)}",
            style = TextStyle(fontFamily = mono, fontSize = 11.5.sp, color = c.ink3),
        )
        if (!plan.valid || plan.errors.isNotEmpty()) {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(AuraRadius.Sm))
                    .background(c.dangerBg)
                    .padding(10.dp),
                verticalArrangement = Arrangement.spacedBy(4.dp),
            ) {
                Row(
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Icon(AuraIcons.AlertTriangle, contentDescription = null, tint = c.danger, modifier = Modifier.size(16.dp))
                    Text(
                        "Validation Failed",
                        style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                        color = c.danger,
                    )
                }
                if (plan.errors.isEmpty()) {
                    Text(
                        "Configuration patch was rejected by server validation.",
                        style = MaterialTheme.typography.labelSmall,
                        color = c.danger,
                    )
                } else {
                    plan.errors.take(8).forEach { err ->
                        Text(
                            listOf(err.path, err.message).filter { it.isNotBlank() }.joinToString(": "),
                            style = TextStyle(fontFamily = mono, fontSize = 11.sp, color = c.danger),
                        )
                    }
                }
            }
        }
        if (plan.biometricRequired) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(AuraRadius.Sm))
                    .background(c.warnBg)
                    .padding(10.dp),
                horizontalArrangement = Arrangement.spacedBy(8.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Icon(AuraIcons.Lock, contentDescription = null, tint = c.warn, modifier = Modifier.size(16.dp))
                Text(
                    "Hardware biometric verification required (aura-config-apply-v1)",
                    style = MaterialTheme.typography.labelMedium,
                    color = c.warn,
                )
            }
        }
        plan.diff.take(12).forEach { entry ->
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(AuraRadius.Sm))
                    .background(c.surface2)
                    .padding(10.dp),
                verticalArrangement = Arrangement.spacedBy(2.dp),
            ) {
                Text(entry.pointer.ifBlank { entry.path }, style = TextStyle(fontFamily = mono, fontSize = 12.sp, color = c.ink))
                Text(
                    "${entry.before ?: "unset"} -> ${entry.after ?: "removed"}",
                    style = TextStyle(fontFamily = mono, fontSize = 11.sp, color = c.ink2),
                )
            }
        }
        Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(10.dp)) {
            AuraActionButton(
                label = "Cancel",
                leadingIcon = AuraIcons.Close,
                fullWidth = true,
                onClick = onCancel,
                modifier = Modifier.weight(1f),
            )
            AuraActionButton(
                label = if (plan.biometricRequired) "Verify & Apply" else "Apply Now",
                variant = AuraButtonVariant.Primary,
                fullWidth = true,
                enabled = plan.valid,
                onClick = onConfirm,
                modifier = Modifier.weight(1.3f),
            )
        }
    }
}

@Composable
private fun YamlToolsSheetContent(
    exportedYaml: String,
    exportedRevision: Long,
    onImport: (String) -> Unit,
) {
    val c = LocalAuraColors.current
    var yamlInput by remember(exportedYaml) { mutableStateOf(exportedYaml) }
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .padding(horizontal = 18.dp, vertical = 14.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        Text("YAML Export & Import (rev #$exportedRevision)", style = MaterialTheme.typography.headlineSmall, color = c.ink)
        WizardTextField("CONFIG YAML (vault:// REFS ONLY)", yamlInput, { yamlInput = it }, "version: 1", useMono = true, minLines = 6)
        AuraActionButton(
            label = "Validate & Import YAML",
            variant = AuraButtonVariant.Primary,
            fullWidth = true,
            enabled = yamlInput.isNotBlank(),
            onClick = { onImport(yamlInput) },
        )
    }
}

@Composable
private fun AddSecretSheetContent(
    onSave: (name: String, value: String) -> Unit,
) {
    var name by remember { mutableStateOf("") }
    var value by remember { mutableStateOf("") }
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .padding(horizontal = 18.dp, vertical = 14.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        Text("Store Vault Secret", style = MaterialTheme.typography.headlineSmall, color = LocalAuraColors.current.ink)
        WizardTextField("SECRET NAME", name, { name = it.trim().lowercase() }, "openai_api_key", useMono = true)
        WizardTextField("SECRET VALUE (WRITE-ONLY)", value, { value = it }, "Paste secret…", useMono = true, isSecret = true)
        AuraActionButton(
            label = "Verify & Encrypt in Vault",
            variant = AuraButtonVariant.Primary,
            fullWidth = true,
            enabled = name.isNotBlank() && value.isNotBlank(),
            onClick = { onSave(name, value) },
        )
    }
}

@Composable
private fun ControlCard(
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
private fun StatusCard(text: String, isError: Boolean) {
    val c = LocalAuraColors.current
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Sm))
            .background(if (isError) c.dangerBg else c.surface2)
            .padding(12.dp),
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
