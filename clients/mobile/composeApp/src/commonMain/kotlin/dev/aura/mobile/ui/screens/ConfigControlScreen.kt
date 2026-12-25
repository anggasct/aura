package dev.aura.mobile.ui.screens

import androidx.compose.animation.core.RepeatMode
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.animation.core.tween
import androidx.compose.foundation.background
import androidx.compose.foundation.border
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
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.aura.mobile.avatar.AvatarCustomizeSheet
import dev.aura.mobile.avatar.AvatarProfile
import dev.aura.mobile.protocol.ConfigPatchPlan
import dev.aura.mobile.protocol.ConfigRevisionEntry
import dev.aura.mobile.protocol.DiscoverModelsRequest
import dev.aura.mobile.protocol.LegacyFileSecretItem
import dev.aura.mobile.protocol.SecretMigrateItemRequest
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
import dev.aura.mobile.ui.components.SchemaSectionForm
import dev.aura.mobile.ui.components.rememberReducedMotionEnabled
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.ConfigControlPhase
import dev.aura.mobile.ui.state.ConfigControlUiState
import dev.aura.mobile.ui.state.ConfigDocumentParsers
import dev.aura.mobile.ui.state.ConfigPatchBuilders
import dev.aura.mobile.ui.state.ConfigSectionTab
import dev.aura.mobile.ui.state.PERSONA_STARTER_TEMPLATES
import dev.aura.mobile.ui.state.PERSONA_TOOL_PRESETS
import dev.aura.mobile.ui.state.PersonaConfigView
import dev.aura.mobile.ui.state.PersonaStarterTemplate
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.LocalAuraColors
import dev.aura.mobile.ui.theme.LocalAuraMonoFont
import kotlinx.serialization.json.JsonObject

@Immutable
data class ConfigControlCallbacks(
    val onBack: () -> Unit,
    val onSelectTab: (ConfigSectionTab) -> Unit,
    val onRefresh: () -> Unit,
    val onValidateAndPreview: (patch: JsonObject, reason: String) -> Unit,
    val onConfirmPendingPatch: () -> Unit,
    val onConfirmPendingPatchWithRestart: () -> Unit = onConfirmPendingPatch,
    val onDismissPendingPlan: () -> Unit,
    val onPutSecret: (name: String, value: String, meshScope: String) -> Unit,
    val onDeleteSecret: (name: String, force: Boolean) -> Unit,
    val onTestConnection: (TestConnectionRequest) -> Unit,
    val onTestAndDiscoverProvider: (providerId: String, request: TestConnectionRequest) -> Unit = { _, req -> onTestConnection(req) },
    val onDiscoverModels: (DiscoverModelsRequest) -> Unit = {},
    val onClearDiscoveredModels: () -> Unit = {},
    val onMigrateLegacySecrets: (items: List<SecretMigrateItemRequest>, verifyConnectivity: Boolean) -> Unit = { _, _ -> },
    val onClearMigrationResult: () -> Unit = {},
    val onRollbackToRevision: (targetRevision: Long, reason: String) -> Unit,
    val onExportYaml: () -> Unit,
    val onImportYaml: (yaml: String, reason: String) -> Unit,
    val onRequestRestart: () -> Unit,
    val onRetryRestartWait: () -> Unit = {},
    val onUpdateInspectorQuery: (String) -> Unit,
    val onOpenPairedDevices: () -> Unit,
)

@OptIn(ExperimentalLayoutApi::class)
@Composable
fun ConfigControlScreen(
    state: ConfigControlUiState,
    callbacks: ConfigControlCallbacks,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    var showYamlSheet by remember { mutableStateOf(false) }
    var showAddSecretSheet by remember { mutableStateOf(false) }
    var showLegacyMigrationSheet by remember { mutableStateOf(false) }

    Column(
        modifier = Modifier
            .fillMaxSize()
            .background(c.bg)
            .windowInsetsPadding(WindowInsets.ime.union(WindowInsets.navigationBars)),
    ) {
        AuraTopBar(
            title = "Control Plane",
            subtitle = "rev #${state.activeRevision} · ${state.configMode}",
            onNavigateBack = callbacks.onBack,
            actions = {
                AuraIconAction(
                    icon = AuraIcons.Retry,
                    contentDescription = "Refresh",
                    onClick = callbacks.onRefresh,
                    tint = c.ink2,
                )
            },
        )

        if (state.restartTimedOut) {
            RestartLateBanner(onTryAgain = callbacks.onRetryRestartWait)
            HorizontalDivider(color = c.hairline)
        }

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
                    onClick = callbacks.onRequestRestart,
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
            onSelect = callbacks.onSelectTab,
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
                            onClick = callbacks.onOpenPairedDevices,
                            modifier = Modifier.weight(1.2f),
                        )
                        AuraActionButton(
                            label = "Retry",
                            leadingIcon = AuraIcons.Retry,
                            fullWidth = true,
                            onClick = callbacks.onRefresh,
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
                        onClick = callbacks.onRefresh,
                    )
                }
            } else {
                when (state.activeTab) {
                    ConfigSectionTab.MODELS_BUDGET -> ProviderFirstModelsBudgetSection(
                        state = state,
                        onValidateAndPreview = callbacks.onValidateAndPreview,
                        onTestAndDiscoverProvider = callbacks.onTestAndDiscoverProvider,
                        onOpenAddSecret = { showAddSecretSheet = true },
                        onOpenLegacyMigration = {
                            callbacks.onSelectTab(ConfigSectionTab.SECRETS_VAULT)
                            showLegacyMigrationSheet = true
                        },
                    )
                    ConfigSectionTab.PERSONAS_STAFF -> {
                        PersonasStaffSection(
                            state = state,
                            onValidateAndPreview = callbacks.onValidateAndPreview,
                            onRetryCatalog = callbacks.onRefresh,
                        )
                        val personaDomainSections = state.sectionsForTab(ConfigSectionTab.PERSONAS_STAFF)
                            .filter { it.key != "agents" }
                        if (personaDomainSections.isNotEmpty()) {
                            DomainSchemaAccordionCard(
                                title = "Channel Bindings, Delegation & Command Center",
                                subtitle = "Configure channel persona bindings, parallel delegation limits, and Command Center settings.",
                                sections = personaDomainSections,
                                state = state,
                                onValidateAndPreview = callbacks.onValidateAndPreview,
                                onOpenAddSecret = { showAddSecretSheet = true },
                                onOpenLegacyMigration = { showLegacyMigrationSheet = true },
                            )
                        }
                    }
                    ConfigSectionTab.SECRETS_VAULT -> SecretsVaultSection(
                        secrets = state.secrets,
                        legacySecrets = state.legacySecrets,
                        onOpenAddSecret = { showAddSecretSheet = true },
                        onOpenLegacyMigration = { showLegacyMigrationSheet = true },
                        onDeleteSecret = callbacks.onDeleteSecret,
                    )
                    ConfigSectionTab.CHANNELS -> FullMultiChannelsSection(
                        state = state,
                        onValidateAndPreview = callbacks.onValidateAndPreview,
                        onTestConnection = callbacks.onTestConnection,
                        onOpenAddSecret = { showAddSecretSheet = true },
                        onOpenLegacyMigration = {
                            callbacks.onSelectTab(ConfigSectionTab.SECRETS_VAULT)
                            showLegacyMigrationSheet = true
                        },
                    )
                    ConfigSectionTab.SELF_IMPROVEMENT -> SelfImprovementCuratedSection(
                        state = state,
                        onValidateAndPreview = callbacks.onValidateAndPreview,
                        onOpenAddSecret = { showAddSecretSheet = true },
                        onOpenLegacyMigration = { showLegacyMigrationSheet = true },
                    )
                    ConfigSectionTab.MEMORY_KNOWLEDGE,
                    ConfigSectionTab.VOICE_MEDIA,
                    ConfigSectionTab.TOOLS_EXTENSIONS,
                    ConfigSectionTab.FIDUCIARY_PRIVACY,
                    ConfigSectionTab.NODES,
                    ConfigSectionTab.MESH_SYNC,
                    ConfigSectionTab.OPERATIONS_RUNTIME,
                    -> DomainSchemaSectionsTab(
                        tab = state.activeTab,
                        state = state,
                        onValidateAndPreview = callbacks.onValidateAndPreview,
                        onOpenAddSecret = { showAddSecretSheet = true },
                        onOpenLegacyMigration = { showLegacyMigrationSheet = true },
                    )
                    ConfigSectionTab.SECURITY_APPROVALS -> {
                        HostCapabilitiesCard(
                            state = state,
                            onValidateAndPreview = callbacks.onValidateAndPreview,
                        )
                        SecurityApprovalsSection(
                            state = state,
                            onValidateAndPreview = callbacks.onValidateAndPreview,
                            onOpenPairedDevices = callbacks.onOpenPairedDevices,
                        )
                        val secDomainSections = state.sectionsForTab(ConfigSectionTab.SECURITY_APPROVALS)
                        if (secDomainSections.isNotEmpty()) {
                            DomainSchemaAccordionCard(
                                title = "All Security, Access, Capabilities, Hooks & Purchases",
                                subtitle = "Full typed schema controls for every governance and containment section.",
                                sections = secDomainSections,
                                state = state,
                                onValidateAndPreview = callbacks.onValidateAndPreview,
                                onOpenAddSecret = { showAddSecretSheet = true },
                                onOpenLegacyMigration = { showLegacyMigrationSheet = true },
                            )
                        }
                    }
                    ConfigSectionTab.BROADCAST_QUIET_HOURS -> {
                        BroadcastQuietHoursSection(
                            state = state,
                            onValidateAndPreview = callbacks.onValidateAndPreview,
                        )
                        val proactiveDomainSections = state.sectionsForTab(ConfigSectionTab.BROADCAST_QUIET_HOURS)
                        if (proactiveDomainSections.isNotEmpty()) {
                            DomainSchemaAccordionCard(
                                title = "Proactive Monitor, Scheduler & Goals",
                                subtitle = "Configure morning/evening briefs, monitored sources, cron timezone, and goal budgets.",
                                sections = proactiveDomainSections,
                                state = state,
                                onValidateAndPreview = callbacks.onValidateAndPreview,
                                onOpenAddSecret = { showAddSecretSheet = true },
                                onOpenLegacyMigration = { showLegacyMigrationSheet = true },
                            )
                        }
                    }
                    ConfigSectionTab.ADVANCED_INSPECTOR -> AdvancedInspectorSection(
                        state = state,
                        onUpdateQuery = callbacks.onUpdateInspectorQuery,
                        onOpenRevisions = { callbacks.onSelectTab(ConfigSectionTab.REVISIONS) },
                        onOpenYamlTools = {
                            callbacks.onExportYaml()
                            showYamlSheet = true
                        },
                        onValidateAndPreview = callbacks.onValidateAndPreview,
                        onOpenAddSecret = { showAddSecretSheet = true },
                        onOpenLegacyMigration = { showLegacyMigrationSheet = true },
                    )
                    ConfigSectionTab.REVISIONS -> RevisionsSection(
                        revisions = state.revisions,
                        activeRevision = state.activeRevision,
                        onRollback = { target ->
                            callbacks.onRollbackToRevision(target, "rollback to revision #$target")
                        },
                        onOpenYamlTools = {
                            callbacks.onExportYaml()
                            showYamlSheet = true
                        },
                    )
                }
            }
        }
    }

    AuraModalBottomSheet(
        visible = state.pendingPlan != null,
        onDismiss = callbacks.onDismissPendingPlan,
    ) {
        state.pendingPlan?.let { plan ->
            DryRunDiffSheetContent(
                plan = plan,
                onCancel = callbacks.onDismissPendingPlan,
                onConfirm = callbacks.onConfirmPendingPatch,
                onConfirmWithRestart = callbacks.onConfirmPendingPatchWithRestart,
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
                callbacks.onImportYaml(yaml, "mobile yaml import")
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
                callbacks.onPutSecret(name, value, "global")
            },
        )
    }

    AuraModalBottomSheet(
        visible = showLegacyMigrationSheet,
        onDismiss = {
            showLegacyMigrationSheet = false
            callbacks.onClearMigrationResult()
        },
    ) {
        GuidedLegacyMigrationSheetContent(
            legacySecrets = state.legacySecrets,
            inProgress = state.migrationInProgress,
            result = state.migrationResult,
            error = state.migrationError,
            onMigrate = callbacks.onMigrateLegacySecrets,
            onClose = {
                showLegacyMigrationSheet = false
                callbacks.onClearMigrationResult()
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
private fun PersonasStaffSection(
    state: ConfigControlUiState,
    onValidateAndPreview: (JsonObject, String) -> Unit,
    onRetryCatalog: () -> Unit,
) {
    val c = LocalAuraColors.current
    val cfg = state.document?.config
    val personas = remember(state.activeRevision, cfg, state.runtimePersonas) {
        ConfigDocumentParsers.mergePersonas(state.runtimePersonas, cfg)
    }
    var selectedPersonaId by remember(state.activeRevision, personas) {
        mutableStateOf(personas.firstOrNull()?.id ?: "main")
    }
    var creatingNew by remember(state.activeRevision) { mutableStateOf(false) }
    var confirmDelete by remember(state.activeRevision, selectedPersonaId, creatingNew) { mutableStateOf(false) }
    val activePersona = personas.firstOrNull { it.id == selectedPersonaId } ?: personas.firstOrNull()

    var personaId by remember(state.activeRevision, selectedPersonaId, creatingNew, activePersona) {
        mutableStateOf(if (creatingNew) "" else activePersona?.id ?: "main")
    }
    var personaName by remember(state.activeRevision, selectedPersonaId, creatingNew, activePersona) {
        mutableStateOf(if (creatingNew) "" else activePersona?.name.orEmpty())
    }
    var description by remember(state.activeRevision, selectedPersonaId, creatingNew, activePersona) {
        mutableStateOf(if (creatingNew) "" else activePersona?.description.orEmpty())
    }
    var inlineSoul by remember(state.activeRevision, selectedPersonaId, creatingNew, activePersona) {
        mutableStateOf(
            if (creatingNew || !activePersona?.soulFile.isNullOrBlank()) {
                ""
            } else {
                activePersona?.soul.orEmpty()
            },
        )
    }
    var budgetTokens by remember(state.activeRevision, selectedPersonaId, creatingNew, activePersona) {
        mutableStateOf((activePersona?.budgetTokens ?: 16000).toString())
    }
    var modelRoute by remember(state.activeRevision, selectedPersonaId, creatingNew, activePersona) {
        mutableStateOf(activePersona?.modelRoute.orEmpty())
    }
    var audience by remember(state.activeRevision, selectedPersonaId, creatingNew, activePersona) {
        mutableStateOf(activePersona?.audience ?: "owner")
    }
    var enabled by remember(state.activeRevision, selectedPersonaId, creatingNew, activePersona) {
        mutableStateOf(if (creatingNew) true else activePersona?.enabled ?: true)
    }
    var showInChat by remember(state.activeRevision, selectedPersonaId, creatingNew, activePersona) {
        mutableStateOf(if (creatingNew) true else activePersona?.showInChat ?: true)
    }
    var toolsInherited by remember(state.activeRevision, selectedPersonaId, creatingNew, activePersona) {
        mutableStateOf(if (creatingNew) true else activePersona?.toolsInherited ?: true)
    }
    var selectedTools by remember(state.activeRevision, selectedPersonaId, creatingNew, activePersona) {
        mutableStateOf(if (creatingNew) emptyList() else activePersona?.tools.orEmpty())
    }
    var principalTools by remember(state.activeRevision, selectedPersonaId, creatingNew, activePersona) {
        mutableStateOf(if (creatingNew) emptyList() else activePersona?.principalTools.orEmpty())
    }
    var publicTools by remember(state.activeRevision, selectedPersonaId, creatingNew, activePersona) {
        mutableStateOf(if (creatingNew) emptyList() else activePersona?.publicTools.orEmpty())
    }
    var selectedPlugins by remember(state.activeRevision, selectedPersonaId, creatingNew, activePersona) {
        mutableStateOf(if (creatingNew) emptyList() else activePersona?.plugins.orEmpty())
    }
    var selectedKnowledge by remember(state.activeRevision, selectedPersonaId, creatingNew, activePersona) {
        mutableStateOf(if (creatingNew) emptyList() else activePersona?.knowledge.orEmpty())
    }
    var validationError by remember(state.activeRevision, selectedPersonaId, creatingNew) {
        mutableStateOf<String?>(null)
    }
    var avatarSheetOpen by remember { mutableStateOf(false) }
    var avatarProfile by remember(personaId) {
        mutableStateOf(AvatarProfile(agentId = personaId.ifBlank { "main" }))
    }

    ControlCard(
        title = "Personas (${personas.size})",
        subtitle = "Edit built-in and custom personas, control Chat visibility, or start from a template.",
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

        if (creatingNew) {
            PersonaStarterTemplateRow(
                existingIds = personas.map { it.id }.toSet(),
                onSelect = { tpl, resolvedId ->
                    personaId = resolvedId
                    personaName = tpl.name
                    description = tpl.description
                    inlineSoul = tpl.soul
                    showInChat = tpl.showInChat
                    budgetTokens = tpl.budgetTokens.toString()
                    enabled = true
                    val preset = PERSONA_TOOL_PRESETS.firstOrNull { it.id == tpl.defaultToolPreset }
                    if (preset == null || preset.id == "all") {
                        toolsInherited = true
                        selectedTools = emptyList()
                    } else {
                        toolsInherited = false
                        val known = state.personaCapabilitiesCatalog?.tools?.map { it.name }?.toSet().orEmpty()
                        selectedTools = if (known.isEmpty()) preset.tools else preset.tools.filter { it in known }
                    }
                    selectedPlugins = emptyList()
                    selectedKnowledge = emptyList()
                },
            )
        } else if (activePersona != null) {
            PersonaStatusRow(
                persona = activePersona,
                onResetToDefault = {
                    val patch = ConfigPatchBuilders.buildPersonaRemovePatch(activePersona.id, cfg)
                    onValidateAndPreview(patch, "reset persona ${activePersona.id} to default")
                },
                onRequestDelete = { confirmDelete = true },
            )
            if (confirmDelete && !activePersona.isBuiltin && !activePersona.isDefault) {
                PersonaDeleteConfirmRow(
                    personaName = activePersona.name.ifBlank { activePersona.id },
                    onCancel = { confirmDelete = false },
                    onConfirm = {
                        confirmDelete = false
                        val patch = ConfigPatchBuilders.buildPersonaRemovePatch(activePersona.id, cfg)
                        onValidateAndPreview(patch, "delete persona ${activePersona.id}")
                    },
                )
            }
            if (activePersona.soulFile.isNotBlank() && activePersona.soul.isBlank()) {
                StatusCard(
                    text = "This persona currently loads instructions from a file (${activePersona.soulFile}). Entering custom instructions below will replace the file reference.",
                    isError = false,
                )
            }
        }

        if (!validationError.isNullOrBlank()) {
            StatusCard(text = validationError.orEmpty(), isError = true)
        }

        PersonaVisibilityToggles(
            isDefault = !creatingNew && (activePersona?.isDefault == true || personaId == "main"),
            enabled = enabled,
            showInChat = showInChat,
            onEnabledChange = { enabled = it },
            onShowInChatChange = { showInChat = it },
        )

        if (creatingNew) {
            WizardTextField("PERSONA ID", personaId, { personaId = it.trim().lowercase() }, "writer", useMono = true)
        }
        WizardTextField("DISPLAY NAME", personaName, { personaName = it }, "Aura")
        WizardTextField("SHORT DESCRIPTION", description, { description = it }, "What this persona specializes in…")
        WizardTextField("INSTRUCTIONS & PERSONALITY", inlineSoul, { inlineSoul = it }, "Describe tone, priorities, and how this persona should help…", minLines = 4)
        Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(10.dp)) {
            Box(modifier = Modifier.weight(1f)) {
                WizardTextField("TOKEN BUDGET", budgetTokens, { budgetTokens = it.filter(Char::isDigit) }, "16000", useMono = true)
            }
            Box(modifier = Modifier.weight(1f)) {
                WizardTextField("MODEL ROUTE", modelRoute, { modelRoute = it }, "Default (primary)", useMono = true)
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
        val isMainBuiltin = !creatingNew && (activePersona?.isDefault == true || personaId == "main")
        val isBuiltinSpecialist = !creatingNew && activePersona?.isBuiltin == true && !isMainBuiltin
        PersonaCapabilitiesPicker(
            catalogUi = PersonaCapabilitiesCatalogUi(
                catalog = state.personaCapabilitiesCatalog,
                loading = state.personaCapabilitiesCatalogLoading,
                error = state.personaCapabilitiesCatalogError,
            ),
            selection = PersonaCapabilitiesSelection(
                audience = audience,
                isMainBuiltin = isMainBuiltin,
                isBuiltinSpecialist = isBuiltinSpecialist,
                toolsInherited = if (audience.equals("owner", ignoreCase = true)) toolsInherited else false,
                selectedTools = when (audience.lowercase()) {
                    "trusted" -> principalTools
                    "public" -> publicTools
                    else -> selectedTools
                },
                selectedPlugins = selectedPlugins,
                selectedKnowledge = selectedKnowledge,
            ),
            callbacks = PersonaCapabilitiesCallbacks(
                onChangeTools = { nextTools, inherited ->
                    when (audience.lowercase()) {
                        "trusted" -> principalTools = nextTools
                        "public" -> publicTools = nextTools
                        else -> {
                            selectedTools = nextTools
                            toolsInherited = inherited
                        }
                    }
                },
                onChangePlugins = { selectedPlugins = it },
                onChangeKnowledge = { selectedKnowledge = it },
                onRetryCatalog = onRetryCatalog,
            ),
        )
        AuraActionButton(
            label = if (creatingNew) "Preview New Persona" else "Preview Persona Update",
            variant = AuraButtonVariant.Primary,
            fullWidth = true,
            enabled = personaId.isNotBlank() && (budgetTokens.toIntOrNull() ?: 0) > 0,
            onClick = {
                val cleanId = personaId.trim().lowercase()
                if (creatingNew) {
                    if (!MOBILE_PERSONA_ID_REGEX.matches(cleanId)) {
                        validationError = "Persona ID must start with a lowercase letter and use only letters, digits, hyphens, or underscores."
                        return@AuraActionButton
                    }
                    if (personas.any { it.id.equals(cleanId, ignoreCase = true) }) {
                        validationError = "Persona \"$cleanId\" already exists. Choose a different ID."
                        return@AuraActionButton
                    }
                    if (description.trim().isEmpty() || inlineSoul.trim().isEmpty()) {
                        validationError = "Enter both a short description and instructions for your new persona."
                        return@AuraActionButton
                    }
                }
                validationError = null
                val isMain = cleanId == "main"
                val normAudience = audience.lowercase().ifBlank { "owner" }
                val effectivePlugins = if (normAudience == "public") {
                    if (activePersona?.plugins?.isNotEmpty() == true) emptyList() else null
                } else if (creatingNew) {
                    selectedPlugins.takeIf { it.isNotEmpty() }
                } else {
                    selectedPlugins.takeIf { it != activePersona?.plugins.orEmpty() }
                }
                val nextPrincipalTools = if (normAudience == "trusted") {
                    val pluginEntries = selectedPlugins.map { "plugin_$it" }
                    val clean = principalTools.filterNot { it.startsWith("aura_") || it.startsWith("plugin_") }
                    (clean + pluginEntries).distinct()
                } else {
                    principalTools.filterNot { it.startsWith("aura_") }
                }
                val nextPublicTools = publicTools.filterNot {
                    it.startsWith("aura_") || it.startsWith("mcp_") || it.startsWith("plugin_")
                }
                val effectiveTools = computeEffectivePersonaTools(
                    creatingNew = creatingNew,
                    normAudience = normAudience,
                    isBuiltinSpecialist = isBuiltinSpecialist,
                    toolsInherited = toolsInherited,
                    selectedTools = selectedTools,
                    activePersona = activePersona,
                    trustedPrincipalTools = nextPrincipalTools,
                    publicTools = nextPublicTools,
                )
                val effectiveKnowledge = if (creatingNew) {
                    selectedKnowledge.takeIf { it.isNotEmpty() }
                } else {
                    selectedKnowledge.takeIf { it != activePersona?.knowledge.orEmpty() }
                }
                val patch = ConfigPatchBuilders.buildPersonaInlineSoulAndBudgetPatch(
                    personaId = cleanId,
                    personaName = personaName.ifBlank { cleanId },
                    inlineSoul = inlineSoul,
                    budgetTokens = budgetTokens.toIntOrNull() ?: 16000,
                    modelRoute = modelRoute,
                    audience = audience.ifBlank { null },
                    tools = effectiveTools,
                    existingConfig = cfg,
                    description = description,
                    enabled = if (isMain) null else enabled,
                    showInChat = if (isMain) null else showInChat,
                    plugins = effectivePlugins,
                    knowledge = effectiveKnowledge,
                    principalTools = nextPrincipalTools.takeIf { normAudience == "trusted" || it != activePersona?.principalTools.orEmpty() },
                    publicTools = nextPublicTools.takeIf { normAudience == "public" || it != activePersona?.publicTools.orEmpty() },
                )
                onValidateAndPreview(patch, if (creatingNew) "create persona $cleanId" else "update persona $cleanId")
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

private val MOBILE_PERSONA_ID_REGEX = Regex("^[a-z][a-z0-9_-]{0,63}$")

private fun computeEffectivePersonaTools(
    creatingNew: Boolean,
    normAudience: String,
    isBuiltinSpecialist: Boolean,
    toolsInherited: Boolean,
    selectedTools: List<String>,
    activePersona: PersonaConfigView?,
    trustedPrincipalTools: List<String>,
    publicTools: List<String>,
): List<String>? {
    if (normAudience == "trusted") {
        val nonPluginPrincipal = trustedPrincipalTools.filterNot { it.startsWith("plugin_") }
        val hasMcp = nonPluginPrincipal.any { it.startsWith("mcp_") }
        val cleanBase = selectedTools.filterNot { it.startsWith("aura_") }
        val hadOpTool = cleanBase.size != selectedTools.size
        if (toolsInherited && !isBuiltinSpecialist && !hasMcp && !hadOpTool) {
            return null
        }
        return (cleanBase + nonPluginPrincipal).distinct()
    }
    if (normAudience == "public") {
        val cleanBase = selectedTools.filterNot { it.startsWith("aura_") }
        val hadOpTool = cleanBase.size != selectedTools.size
        if (toolsInherited && !isBuiltinSpecialist && !hadOpTool) {
            return null
        }
        return (cleanBase + publicTools).distinct()
    }
    if (creatingNew) {
        return if (!toolsInherited && selectedTools.isNotEmpty()) selectedTools else null
    }
    val prevInherited = activePersona?.toolsInherited ?: true
    val prevTools = activePersona?.tools.orEmpty()
    val effectiveInherited = toolsInherited && !isBuiltinSpecialist
    return if (effectiveInherited != prevInherited || (!effectiveInherited && selectedTools != prevTools)) {
        if (effectiveInherited) emptyList() else selectedTools
    } else {
        null
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun PersonaStarterTemplateRow(
    existingIds: Set<String>,
    onSelect: (PersonaStarterTemplate, String) -> Unit,
) {
    val c = LocalAuraColors.current
    Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
        Text("START FROM A TEMPLATE", style = MaterialTheme.typography.labelSmall, color = c.ink3)
        FlowRow(
            horizontalArrangement = Arrangement.spacedBy(6.dp),
            verticalArrangement = Arrangement.spacedBy(2.dp),
        ) {
            PERSONA_STARTER_TEMPLATES.forEach { tpl ->
                AuraPillChip(
                    label = tpl.label,
                    selected = false,
                    onClick = {
                        var candidate = tpl.suggestedId
                        if (candidate.isNotEmpty() && candidate in existingIds) {
                            var n = 2
                            while ("$candidate-$n" in existingIds) n++
                            candidate = "$candidate-$n"
                        }
                        onSelect(tpl, candidate)
                    },
                )
            }
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun PersonaStatusRow(
    persona: PersonaConfigView,
    onResetToDefault: () -> Unit,
    onRequestDelete: () -> Unit,
) {
    val c = LocalAuraColors.current
    val badges = buildList {
        if (persona.isDefault) add("Default")
        add(if (persona.isBuiltin) "Built-in" else "Custom")
        if (persona.isBuiltin && (persona.isCustomized || persona.hasConfigOverride)) add("Customized")
        if (!persona.enabled) add("Disabled") else if (!persona.showInChat) add("Delegation Only")
    }
    Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
        FlowRow(
            horizontalArrangement = Arrangement.spacedBy(6.dp),
            verticalArrangement = Arrangement.spacedBy(4.dp),
        ) {
            badges.forEach { label ->
                Box(
                    modifier = Modifier
                        .clip(RoundedCornerShape(99.dp))
                        .background(c.surface2)
                        .border(1.dp, c.hairline, RoundedCornerShape(99.dp))
                        .padding(horizontal = 8.dp, vertical = 3.dp),
                ) {
                    Text(label, style = MaterialTheme.typography.labelSmall, color = c.ink2)
                }
            }
        }
        Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            if (persona.isBuiltin && (persona.isCustomized || persona.hasConfigOverride)) {
                AuraActionButton(
                    label = "Reset to Default",
                    variant = AuraButtonVariant.Secondary,
                    onClick = onResetToDefault,
                )
            }
            if (!persona.isBuiltin && !persona.isDefault) {
                AuraActionButton(
                    label = "Delete Persona",
                    variant = AuraButtonVariant.Destructive,
                    onClick = onRequestDelete,
                )
            }
        }
    }
}

@Composable
private fun PersonaDeleteConfirmRow(
    personaName: String,
    onCancel: () -> Unit,
    onConfirm: () -> Unit,
) {
    val c = LocalAuraColors.current
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Md))
            .background(c.dangerBg)
            .padding(12.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Text(
            "Delete custom persona \"$personaName\"? Past chats stay in history.",
            style = MaterialTheme.typography.bodySmall,
            color = c.danger,
        )
        Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            AuraActionButton(label = "Cancel", variant = AuraButtonVariant.Secondary, onClick = onCancel)
            AuraActionButton(label = "Confirm Delete", variant = AuraButtonVariant.Destructive, onClick = onConfirm)
        }
    }
}

@Composable
private fun PersonaVisibilityToggles(
    isDefault: Boolean,
    enabled: Boolean,
    showInChat: Boolean,
    onEnabledChange: (Boolean) -> Unit,
    onShowInChatChange: (Boolean) -> Unit,
) {
    val c = LocalAuraColors.current
    Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Column(modifier = Modifier.weight(1f)) {
                Text("Enabled", style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.Medium), color = c.ink)
                Text(
                    if (isDefault) "Default persona Aura is always enabled." else "Include in Chat and delegation.",
                    style = MaterialTheme.typography.bodySmall,
                    color = c.ink3,
                )
            }
            Switch(checked = enabled, onCheckedChange = onEnabledChange, enabled = !isDefault)
        }
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Column(modifier = Modifier.weight(1f)) {
                Text("Show in Chat", style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.Medium), color = c.ink)
                Text(
                    if (isDefault) "Default persona Aura always appears in Chat." else "Off keeps this persona delegation-only.",
                    style = MaterialTheme.typography.bodySmall,
                    color = c.ink3,
                )
            }
            Switch(checked = showInChat, onCheckedChange = onShowInChatChange, enabled = !isDefault && enabled)
        }
    }
}

@Composable
private fun SecretsVaultSection(
    secrets: List<VaultSecretMeta>,
    legacySecrets: List<LegacyFileSecretItem>,
    onOpenAddSecret: () -> Unit,
    onOpenLegacyMigration: () -> Unit,
    onDeleteSecret: (String, Boolean) -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    var pendingDelete by remember { mutableStateOf<VaultSecretMeta?>(null) }

    LegacyFileSecretsBanner(
        legacySecrets = legacySecrets,
        onOpenMigrationSheet = onOpenLegacyMigration,
    )

    ControlCard(
        title = "Secrets Vault (${secrets.size})",
        subtitle = "Encrypted with AES-256-GCM envelope keys. Control Plane enforces vault:// references; all writes and deletes require hardware biometric proof.",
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
private fun HostCapabilitiesCard(
    state: ConfigControlUiState,
    onValidateAndPreview: (JsonObject, String) -> Unit,
) {
    val c = LocalAuraColors.current
    val caps = state.hostCapabilities
    if (caps.isEmpty()) return

    val initialEnabled = remember(state.activeRevision, caps) {
        caps.filter { it.enabled }.map { it.id }.toSet()
    }
    var selected by remember(state.activeRevision, caps) {
        mutableStateOf(initialEnabled)
    }
    val locked = state.provenanceFor("/capabilities/enabled")?.locked == true ||
        state.provenanceFor("/capabilities")?.locked == true
    val hasChanges = selected != initialEnabled
    val grouped = remember(caps) {
        listOf(
            "web" to "Web & Research",
            "workspace" to "Workspace & Execution",
            "advanced" to "Advanced Runtimes",
        ).mapNotNull { (cat, title) ->
            val items = caps.filter { it.category == cat }
            if (items.isEmpty()) null else title to items
        }
    }

    val availableIds = remember(caps) {
        caps.filter { it.compiled && it.available }.map { it.id }.toSet()
    }
    val canEnableAll = !locked && availableIds.isNotEmpty() && !availableIds.all { it in selected }

    ControlCard(
        title = "Host Capabilities",
        subtitle = if (locked) {
            "Host capabilities are locked by host environment or read-only config."
        } else {
            "All supported capabilities on this host are enabled by default. Turn off any capability to restrict access; saving prompts one confirmation to save & restart."
        },
    ) {
        grouped.forEach { (groupTitle, items) ->
            Text(
                text = groupTitle.uppercase(),
                style = MaterialTheme.typography.labelSmall,
                color = c.ink3,
            )
            items.forEach { cap ->
                val checked = cap.id in selected
                val usable = cap.compiled && cap.available
                val statusLabel = when {
                    !cap.compiled -> "Not in build"
                    !cap.available && cap.missingDependency.isNotBlank() -> "Missing ${cap.missingDependency}"
                    !cap.available -> cap.unavailableReason.ifBlank { "Unavailable" }
                    cap.enabled && cap.active -> "Active"
                    cap.enabled && !cap.active -> "Restart pending"
                    else -> "Off"
                }
                val titleSuffix = if (cap.effectful) "$statusLabel · Protected" else statusLabel
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .heightIn(min = 48.dp)
                        .clip(RoundedCornerShape(AuraRadius.Sm))
                        .background(c.surface2)
                        .padding(horizontal = 12.dp, vertical = 8.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(10.dp),
                ) {
                    Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                        Text(
                            text = "${cap.label} · $titleSuffix",
                            style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.Medium),
                            color = if (usable) c.ink else c.ink3,
                        )
                        Text(
                            text = cap.description,
                            style = MaterialTheme.typography.labelSmall,
                            color = c.ink3,
                        )
                    }
                    Switch(
                        checked = checked,
                        enabled = !locked && (usable || checked),
                        onCheckedChange = { on ->
                            selected = if (on) selected + cap.id else selected - cap.id
                        },
                    )
                }
            }
        }
        if (canEnableAll) {
            AuraActionButton(
                label = "Enable All Available",
                variant = AuraButtonVariant.Secondary,
                fullWidth = true,
                enabled = !locked,
                onClick = {
                    selected = selected + availableIds
                },
            )
        }
        AuraActionButton(
            label = if (hasChanges) "Save Capabilities" else "No Capability Changes",
            variant = AuraButtonVariant.Primary,
            fullWidth = true,
            enabled = !locked && hasChanges,
            onClick = {
                onValidateAndPreview(
                    ConfigPatchBuilders.buildCapabilitiesPatch(selected),
                    "update host capabilities",
                )
            },
        )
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
    onValidateAndPreview: (JsonObject, String) -> Unit,
    onOpenAddSecret: () -> Unit,
    onOpenLegacyMigration: () -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    val sections = state.filteredSchemaSections()

    ControlCard(
        title = "All Settings (Recursive Schema Form Inspector)",
        subtitle = "${state.schemaSections.size} top-level sections editable recursively down to depth 6+ with native typed widgets, provenance locks, and minimal RFC 7396 diffs.",
    ) {
        WizardTextField("FILTER SECTIONS, FIELDS, OR POINTERS", state.inspectorQuery, onUpdateQuery, "Search self_improvement, email, embeddings…", useMono = true)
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
            SchemaSectionForm(
                section = section,
                configRoot = state.document?.config,
                provenance = state.document?.provenance.orEmpty(),
                secrets = state.secrets,
                onValidateAndPreview = onValidateAndPreview,
                onOpenAddSecret = onOpenAddSecret,
                onOpenLegacyMigration = onOpenLegacyMigration,
                initiallyExpanded = state.inspectorQuery.isNotBlank() && sections.size <= 3,
            )
        }
        if (sections.isEmpty()) {
            Text(
                "No schema sections match \"${state.inspectorQuery}\".",
                style = TextStyle(fontFamily = mono, fontSize = 12.sp, color = c.ink3),
            )
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun RevisionsSection(
    revisions: List<ConfigRevisionEntry>,
    activeRevision: Long,
    onRollback: (Long) -> Unit,
    onOpenYamlTools: () -> Unit = {},
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    var pendingRollback by remember { mutableStateOf<ConfigRevisionEntry?>(null) }

    ControlCard(
        title = "Revision History (${revisions.size})",
        subtitle = "Immutable configuration snapshots. Rolling back creates a forward revision verified by hardware biometrics.",
    ) {
        AuraActionButton(
            label = "YAML Export & Import",
            leadingIcon = AuraIcons.File,
            compact = true,
            onClick = onOpenYamlTools,
        )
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
    onConfirmWithRestart: () -> Unit,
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
        Text(
            if (plan.restartRequired) "Save & Restart Required" else "Review Changes",
            style = MaterialTheme.typography.headlineSmall,
            color = c.ink,
        )
        Text(
            if (plan.restartRequired) {
                "These settings require a brief Aura server restart. One confirmation saves your changes and restarts Aura automatically."
            } else {
                "Tier ${plan.tierRequired} · Hot-Reload · sha256:${plan.canonicalPatchSha256.take(12)}"
            },
            style = MaterialTheme.typography.bodySmall,
            color = c.ink3,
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
        if (plan.biometricRequired || plan.restartRequired) {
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
                    if (plan.restartRequired) {
                        "Single hardware confirmation applies settings and restarts Aura"
                    } else {
                        "Hardware biometric verification required"
                    },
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
        if (plan.restartRequired) {
            AuraActionButton(
                label = "Save & Restart",
                variant = AuraButtonVariant.Primary,
                fullWidth = true,
                enabled = plan.valid,
                onClick = onConfirmWithRestart,
            )
            Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                AuraActionButton(
                    label = "Cancel",
                    leadingIcon = AuraIcons.Close,
                    fullWidth = true,
                    onClick = onCancel,
                    modifier = Modifier.weight(1f),
                )
                AuraActionButton(
                    label = "Save Only",
                    fullWidth = true,
                    enabled = plan.valid,
                    onClick = onConfirm,
                    modifier = Modifier.weight(1f),
                )
            }
        } else {
            Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                AuraActionButton(
                    label = "Cancel",
                    leadingIcon = AuraIcons.Close,
                    fullWidth = true,
                    onClick = onCancel,
                    modifier = Modifier.weight(1f),
                )
                AuraActionButton(
                    label = if (plan.biometricRequired) "Verify & Save" else "Save Changes",
                    variant = AuraButtonVariant.Primary,
                    fullWidth = true,
                    enabled = plan.valid,
                    onClick = onConfirm,
                    modifier = Modifier.weight(1.3f),
                )
            }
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

@Composable
private fun RestartLateBanner(onTryAgain: () -> Unit) {
    val c = LocalAuraColors.current
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .background(c.warnBg)
            .padding(horizontal = 16.dp, vertical = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.SpaceBetween,
    ) {
        Row(
            modifier = Modifier.weight(1f),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            Icon(AuraIcons.AlertTriangle, contentDescription = null, tint = c.warn, modifier = Modifier.size(16.dp))
            Text(
                "Aura hasn't come back yet",
                style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                color = c.warn,
            )
        }
        Spacer(modifier = Modifier.width(10.dp))
        AuraActionButton(
            label = "Try again",
            variant = AuraButtonVariant.Primary,
            dense = true,
            onClick = onTryAgain,
        )
    }
}
