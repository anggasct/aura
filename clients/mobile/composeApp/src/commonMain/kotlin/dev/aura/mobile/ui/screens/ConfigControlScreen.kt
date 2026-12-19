package dev.aura.mobile.ui.screens

import androidx.compose.animation.core.RepeatMode
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.animation.core.tween
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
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
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.aura.mobile.protocol.ConfigPatchPlan
import dev.aura.mobile.protocol.ConfigProvenanceEntry
import dev.aura.mobile.protocol.ConfigRevisionEntry
import dev.aura.mobile.protocol.ConfigSchemaFieldMeta
import dev.aura.mobile.protocol.TestConnectionRequest
import dev.aura.mobile.protocol.VaultSecretMeta
import dev.aura.mobile.ui.components.AuraModalBottomSheet
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.ConfigControlPhase
import dev.aura.mobile.ui.state.ConfigControlUiState
import dev.aura.mobile.ui.state.ConfigPatchBuilders
import dev.aura.mobile.ui.state.ConfigSectionTab
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.LocalAuraColors
import dev.aura.mobile.ui.theme.LocalAuraMonoFont
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.booleanOrNull
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.intOrNull
import kotlinx.serialization.json.longOrNull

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
    onRollbackToRevision: (targetRevision: Long, reason: String) -> Unit,
    onExportYaml: () -> Unit,
    onImportYaml: (yaml: String, reason: String) -> Unit,
    onRequestRestart: () -> Unit,
    onUpdateInspectorQuery: (String) -> Unit,
    onOpenPairedDevices: () -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    var showRevisionsSheet by remember { mutableStateOf(false) }
    var showYamlSheet by remember { mutableStateOf(false) }
    var showAddSecretSheet by remember { mutableStateOf(false) }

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
                Text("Control Plane", style = MaterialTheme.typography.titleMedium, color = c.ink)
                Text(
                    "rev #${state.activeRevision} · ${state.configMode}",
                    style = TextStyle(fontFamily = mono, fontSize = 11.5.sp, color = c.ink3),
                )
            }
            IconButton(onClick = onRefresh, modifier = Modifier.size(48.dp)) {
                Icon(AuraIcons.Retry, contentDescription = "Refresh", tint = c.ink2, modifier = Modifier.size(19.dp))
            }
        }
        HorizontalDivider(color = c.hairline)

        if (state.pendingRestart) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .background(c.warnBg)
                    .padding(horizontal = 16.dp, vertical = 12.dp),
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
                Box(
                    modifier = Modifier
                        .sizeIn(minWidth = 48.dp, minHeight = 48.dp)
                        .clip(RoundedCornerShape(AuraRadius.Sm))
                        .background(c.warn)
                        .clickable(role = Role.Button, onClick = onRequestRestart)
                        .padding(horizontal = 12.dp, vertical = 10.dp),
                    contentAlignment = Alignment.Center,
                ) {
                    Text("Restart", style = MaterialTheme.typography.labelMedium, color = c.primaryFg)
                }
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

        Row(
            modifier = Modifier
                .fillMaxWidth()
                .horizontalScroll(rememberScrollState())
                .padding(horizontal = 14.dp, vertical = 10.dp),
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            ConfigSectionTab.entries.forEach { tab ->
                val selected = state.activeTab == tab
                Box(
                    modifier = Modifier
                        .heightIn(min = 48.dp)
                        .clip(RoundedCornerShape(AuraRadius.Sm))
                        .background(if (selected) c.primaryBg else c.surface)
                        .border(1.dp, if (selected) c.primaryBg else c.hairline, RoundedCornerShape(AuraRadius.Sm))
                        .clickable(role = Role.Tab) { onSelectTab(tab) }
                        .padding(horizontal = 14.dp, vertical = 12.dp),
                    contentAlignment = Alignment.Center,
                ) {
                    Text(
                        tab.label,
                        style = MaterialTheme.typography.labelMedium,
                        color = if (selected) c.primaryFg else c.ink,
                    )
                }
            }
        }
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
            } else {
                when (state.activeTab) {
                    ConfigSectionTab.MODELS_BUDGET -> ModelsBudgetSection(
                        state = state,
                        onValidateAndPreview = onValidateAndPreview,
                        onTestConnection = onTestConnection,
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
                        onOpenRevisions = { showRevisionsSheet = true },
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
        visible = showRevisionsSheet,
        onDismiss = { showRevisionsSheet = false },
    ) {
        RevisionHistorySheetContent(
            revisions = state.revisions,
            activeRevision = state.activeRevision,
            onRollback = { target ->
                showRevisionsSheet = false
                onRollbackToRevision(target, "rollback to revision #$target")
            },
        )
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
    val transition = rememberInfiniteTransition()
    val pulse by transition.animateFloat(
        initialValue = 0.45f,
        targetValue = 0.9f,
        animationSpec = infiniteRepeatable(
            animation = tween(durationMillis = 900),
            repeatMode = RepeatMode.Reverse,
        ),
    )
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

@Composable
private fun ModelsBudgetSection(
    state: ConfigControlUiState,
    onValidateAndPreview: (JsonObject, String) -> Unit,
    onTestConnection: (TestConnectionRequest) -> Unit,
) {
    val cfg = state.document?.config
    val defsObj = (cfg?.get("models") as? JsonObject)?.get("definitions") as? JsonObject
    val firstDefEntry = defsObj?.entries?.firstOrNull()
    val firstDefObj = firstDefEntry?.value as? JsonObject
    val usageObj = cfg?.get("usage") as? JsonObject
    val defaultRouteCandidates = ((cfg?.get("model_routes") as? JsonObject)
        ?.get("default") as? JsonObject)
        ?.get("candidates") as? JsonArray

    var providerId by remember(state.activeRevision) {
        mutableStateOf(
            firstDefObj?.get("provider").asStr()
                ?: if (firstDefObj?.get("protocol").asStr() == "openai_chat_compat") "ollama" else "anthropic",
        )
    }
    var modelId by remember(state.activeRevision) {
        mutableStateOf(firstDefObj?.get("model").asStr() ?: "claude-sonnet-4-5")
    }
    var baseUrl by remember(state.activeRevision) {
        mutableStateOf(firstDefObj?.get("base_url").asStr() ?: "https://api.anthropic.com")
    }
    var secretRef by remember(state.activeRevision) {
        mutableStateOf(firstDefObj?.get("api_key_ref").asStr() ?: "vault://anthropic_api_key")
    }
    var fallbackCsv by remember(state.activeRevision) {
        val list = defaultRouteCandidates?.mapNotNull { it.asStr() }.orEmpty()
        mutableStateOf(if (list.isNotEmpty()) list.joinToString(", ") else "primary")
    }
    var dailyCap by remember(state.activeRevision) {
        val micros = (usageObj?.get("daily_budget_micros") as? JsonPrimitive)?.longOrNull
        mutableStateOf(if (micros != null && micros > 0) (micros / 1_000_000.0).toString() else "10.0")
    }
    var monthlyCap by remember(state.activeRevision) {
        val micros = (usageObj?.get("monthly_budget_micros") as? JsonPrimitive)?.longOrNull
        mutableStateOf(if (micros != null && micros > 0) (micros / 1_000_000.0).toString() else "150.0")
    }

    ControlCard(
        title = "Models, Routes & Spend Caps",
        subtitle = "Hot-reloads model.Registry and usage.Ledger atomically without dropping active turns.",
    ) {
        WizardTextField("PROVIDER ID", providerId, { providerId = it }, "anthropic", useMono = true)
        WizardTextField("MODEL DEFINITION", modelId, { modelId = it }, "claude-sonnet-4-5", useMono = true)
        WizardTextField("BASE URL (BIOMETRIC ON CHANGE)", baseUrl, { baseUrl = it }, "https://api.anthropic.com", useMono = true)
        WizardTextField("API KEY REF", secretRef, { secretRef = it }, "vault://anthropic_api_key", useMono = true)
        WizardTextField("FALLBACK ROUTE ORDER (CSV)", fallbackCsv, { fallbackCsv = it }, "claude-sonnet-4-5, gpt-5", useMono = true)
        Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(10.dp)) {
            Box(modifier = Modifier.weight(1f)) {
                WizardTextField("DAILY CAP (USD)", dailyCap, { dailyCap = it }, "10.0", useMono = true)
            }
            Box(modifier = Modifier.weight(1f)) {
                WizardTextField("MONTHLY CAP (USD)", monthlyCap, { monthlyCap = it }, "150.0", useMono = true)
            }
        }
        state.lastTestConnection?.let { res ->
            StatusCard(
                text = if (res.ok) "Probe OK (${res.status}) · ${res.latencyMs}ms" else (res.message ?: "Probe failed"),
                isError = !res.ok,
            )
        }
        Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(10.dp)) {
            WizardSecondaryButton(
                label = "Test Connection",
                icon = AuraIcons.Plug,
                onClick = {
                    onTestConnection(
                        TestConnectionRequest(
                            kind = "models",
                            provider = providerId,
                            baseUrl = baseUrl,
                            credentialRef = secretRef,
                            allowPrivateEndpoint = providerId.equals("ollama", ignoreCase = true),
                        ),
                    )
                },
                modifier = Modifier.weight(1f),
            )
            WizardPrimaryButton(
                label = "Preview & Apply",
                enabled = providerId.isNotBlank() && modelId.isNotBlank(),
                onClick = {
                    val patch = ConfigPatchBuilders.buildProviderAndModelPatch(
                        providerId = providerId,
                        modelId = modelId,
                        baseUrl = baseUrl,
                        secretRef = secretRef,
                        dailySpendCapUsd = dailyCap.toDoubleOrNull(),
                        monthlySpendCapUsd = monthlyCap.toDoubleOrNull(),
                        fallbackOrder = fallbackCsv.split(',').map { it.trim() }.filter { it.isNotEmpty() },
                    )
                    onValidateAndPreview(patch, "update models and usage budget")
                },
                modifier = Modifier.weight(1.2f),
            )
        }
    }
}

@Composable
private fun PersonasStaffSection(
    state: ConfigControlUiState,
    onValidateAndPreview: (JsonObject, String) -> Unit,
) {
    val cfg = state.document?.config
    val defs = (cfg?.get("agents") as? JsonObject)?.get("definitions") as? JsonArray
    val firstDef = defs?.firstOrNull() as? JsonObject

    var personaId by remember(state.activeRevision) {
        mutableStateOf(firstDef?.get("id").asStr() ?: "main")
    }
    var personaName by remember(state.activeRevision) {
        mutableStateOf(firstDef?.get("name").asStr() ?: "Aura")
    }
    var inlineSoul by remember(state.activeRevision) {
        mutableStateOf(
            firstDef?.get("soul").asStr()
                ?: firstDef?.get("instructions").asStr()
                ?: "You are Aura, a calm and precise personal AI assistant.",
        )
    }
    var budgetTokens by remember(state.activeRevision) {
        val tok = ((firstDef?.get("limits") as? JsonObject)?.get("budget_tokens") as? JsonPrimitive)?.intOrNull
        mutableStateOf((tok ?: 32000).toString())
    }
    var modelRoute by remember(state.activeRevision) {
        mutableStateOf(firstDef?.get("model_route").asStr() ?: "default")
    }
    var audience by remember(state.activeRevision) {
        mutableStateOf(firstDef?.get("audience").asStr() ?: "owner")
    }

    ControlCard(
        title = "Personas, Inline Soul & Staff",
        subtitle = "Inline DB-stored soul clears soul_file automatically. Audience/tool changes require biometric verification.",
    ) {
        WizardTextField("PERSONA ID", personaId, { personaId = it }, "main", useMono = true)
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
        WizardTextField("AUDIENCE (BIOMETRIC BADGE)", audience, { audience = it }, "owner", useMono = true)
        WizardPrimaryButton(
            label = "Preview Persona Update",
            enabled = personaId.isNotBlank() && (budgetTokens.toIntOrNull() ?: 0) > 0,
            onClick = {
                val patch = ConfigPatchBuilders.buildPersonaInlineSoulAndBudgetPatch(
                    personaId = personaId,
                    personaName = personaName,
                    inlineSoul = inlineSoul,
                    budgetTokens = budgetTokens.toIntOrNull() ?: 32000,
                    modelRoute = modelRoute,
                    audience = audience.ifBlank { null },
                    existingConfig = cfg,
                )
                onValidateAndPreview(patch, "update persona $personaId")
            },
            modifier = Modifier.fillMaxWidth(),
        )
    }
}

@Composable
private fun SecretsVaultSection(
    secrets: List<VaultSecretMeta>,
    onOpenAddSecret: () -> Unit,
    onDeleteSecret: (String, Boolean) -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current

    ControlCard(
        title = "Secrets Vault (Write-Only)",
        subtitle = "Encrypted with AES-256-GCM envelope keys. All writes and deletes require hardware biometric proof.",
    ) {
        WizardPrimaryButton(
            label = "Add or Rotate Secret",
            enabled = true,
            onClick = onOpenAddSecret,
            modifier = Modifier.fillMaxWidth(),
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
                        onClick = { onDeleteSecret(item.name, false) },
                        modifier = Modifier.size(48.dp),
                    ) {
                        Icon(AuraIcons.Trash, contentDescription = "Delete ${item.name}", tint = c.danger, modifier = Modifier.size(18.dp))
                    }
                }
            }
        }
    }
}

@Composable
private fun ChannelsSection(
    state: ConfigControlUiState,
    onValidateAndPreview: (JsonObject, String) -> Unit,
    onTestConnection: (TestConnectionRequest) -> Unit,
) {
    val channelsObj = state.document?.config?.get("channels") as? JsonObject
    var channelKind by remember(state.activeRevision) { mutableStateOf("telegram") }
    val selectedChannelObj = channelsObj?.get(channelKind) as? JsonObject
    val firstAccount = (selectedChannelObj?.get("accounts") as? JsonArray)?.firstOrNull() as? JsonObject

    var enabled by remember(state.activeRevision, channelKind) {
        mutableStateOf((selectedChannelObj?.get("enabled") as? JsonPrimitive)?.booleanOrNull ?: true)
    }
    var tokenRef by remember(state.activeRevision, channelKind) {
        mutableStateOf(firstAccount?.get("bot_token_ref").asStr() ?: "vault://${channelKind}_bot_token")
    }

    ControlCard(
        title = "Messaging Channels",
        subtitle = "Configure Discord, Telegram, and Email adapters using vault:// credential references.",
    ) {
        Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            listOf("telegram", "discord", "email").forEach { kind ->
                val selected = channelKind == kind
                val c = LocalAuraColors.current
                Box(
                    modifier = Modifier
                        .weight(1f)
                        .heightIn(min = 48.dp)
                        .clip(RoundedCornerShape(AuraRadius.Sm))
                        .background(if (selected) c.primaryBg else c.surface2)
                        .clickable(role = Role.RadioButton) { channelKind = kind }
                        .padding(12.dp),
                    contentAlignment = Alignment.Center,
                ) {
                    Text(
                        kind.replaceFirstChar(Char::uppercase),
                        style = MaterialTheme.typography.labelMedium,
                        color = if (selected) c.primaryFg else c.ink,
                    )
                }
            }
        }
        Row(
            modifier = Modifier.fillMaxWidth().heightIn(min = 48.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Text("Enable $channelKind adapter", style = MaterialTheme.typography.bodyMedium, color = LocalAuraColors.current.ink)
            Switch(checked = enabled, onCheckedChange = { enabled = it })
        }
        if (channelKind != "email") {
            WizardTextField("BOT TOKEN REF (vault://)", tokenRef, { tokenRef = it }, "vault://telegram_bot_token", useMono = true)
        }
        state.lastTestConnection?.let { res ->
            StatusCard(
                text = if (res.ok) "Channel probe OK (${res.latencyMs}ms)" else (res.message ?: "Channel probe failed"),
                isError = !res.ok,
            )
        }
        Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(10.dp)) {
            WizardSecondaryButton(
                label = "Test Connection",
                icon = AuraIcons.Plug,
                onClick = {
                    onTestConnection(
                        TestConnectionRequest(
                            kind = channelKind,
                            provider = channelKind,
                            credentialRef = tokenRef.takeIf { channelKind != "email" },
                        ),
                    )
                },
                modifier = Modifier.weight(1f),
            )
            WizardPrimaryButton(
                label = "Preview & Apply",
                enabled = true,
                onClick = {
                    val patch = ConfigPatchBuilders.buildChannelPatch(
                        channelKind = channelKind,
                        enabled = enabled,
                        tokenSecretRef = tokenRef.takeIf { channelKind != "email" },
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
    val secObj = cfg?.get("security") as? JsonObject
    val revObj = cfg?.get("reviewer") as? JsonObject
    val accessObj = cfg?.get("access") as? JsonObject

    var approvalMode by remember(state.activeRevision) {
        mutableStateOf(secObj?.get("approval_mode").asStr() ?: "auto_safe")
    }
    var sandboxMode by remember(state.activeRevision) {
        mutableStateOf(secObj?.get("sandbox_mode").asStr() ?: "enforce")
    }
    var reviewerEnabled by remember(state.activeRevision) {
        mutableStateOf((revObj?.get("enabled") as? JsonPrimitive)?.booleanOrNull ?: true)
    }
    var standingGrantTtl by remember(state.activeRevision) {
        mutableStateOf(accessObj?.get("standing_grant_ttl").asStr() ?: "24h")
    }

    ControlCard(
        title = "Security, Reviewer & Approvals",
        subtitle = "Tier-2 security boundaries and guardrail lowering always enforce aura-config-apply-v1 biometric verification.",
    ) {
        WizardTextField("APPROVAL MODE (strict | auto_safe | bypass)", approvalMode, { approvalMode = it }, "auto_safe", useMono = true)
        WizardTextField("SANDBOX MODE (enforce | none · TIER 2)", sandboxMode, { sandboxMode = it }, "enforce", useMono = true)
        Row(
            modifier = Modifier.fillMaxWidth().heightIn(min = 48.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Text("Action Reviewer Active", style = MaterialTheme.typography.bodyMedium, color = LocalAuraColors.current.ink)
            Switch(checked = reviewerEnabled, onCheckedChange = { reviewerEnabled = it })
        }
        WizardTextField("STANDING GRANT TTL", standingGrantTtl, { standingGrantTtl = it }, "24h", useMono = true)
        Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(10.dp)) {
            WizardSecondaryButton(
                label = "Paired Devices",
                icon = AuraIcons.Shield,
                onClick = onOpenPairedDevices,
                modifier = Modifier.weight(1f),
            )
            WizardPrimaryButton(
                label = "Preview Security",
                enabled = true,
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
    val bcObj = state.document?.config?.get("broadcast") as? JsonObject
    val qhObj = bcObj?.get("quiet_hours") as? JsonObject

    var timezone by remember(state.activeRevision) {
        mutableStateOf(bcObj?.get("timezone").asStr() ?: "UTC")
    }
    var quietEnabled by remember(state.activeRevision) {
        mutableStateOf((qhObj?.get("enabled") as? JsonPrimitive)?.booleanOrNull ?: true)
    }
    var quietStart by remember(state.activeRevision) {
        mutableStateOf(qhObj?.get("start").asStr() ?: "22:00")
    }
    var quietEnd by remember(state.activeRevision) {
        mutableStateOf(qhObj?.get("end").asStr() ?: "07:00")
    }
    var maxDigestItems by remember(state.activeRevision) {
        mutableStateOf(((bcObj?.get("max_digest_items") as? JsonPrimitive)?.intOrNull ?: 20).toString())
    }
    var maxDeliveryAge by remember(state.activeRevision) {
        mutableStateOf(bcObj?.get("max_delivery_age").asStr() ?: "24h")
    }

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
                WizardTextField("START (HH:MM)", quietStart, { quietStart = it }, "22:00", useMono = true)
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
        WizardPrimaryButton(
            label = "Preview Broadcast Update",
            enabled = timezone.isNotBlank(),
            onClick = {
                val patch = ConfigPatchBuilders.buildBroadcastQuietHoursPatch(
                    timezone = timezone,
                    quietHoursEnabled = quietEnabled,
                    quietHoursStart = quietStart,
                    quietHoursEnd = quietEnd,
                    maxDigestItems = maxDigestItems.toIntOrNull(),
                    maxDeliveryAge = maxDeliveryAge.ifBlank { null },
                )
                onValidateAndPreview(patch, "update broadcast quiet hours")
            },
            modifier = Modifier.fillMaxWidth(),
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
            WizardSecondaryButton(
                label = "Revisions (${state.revisions.size})",
                icon = AuraIcons.History,
                onClick = onOpenRevisions,
                modifier = Modifier.weight(1f),
            )
            WizardSecondaryButton(
                label = "YAML Export/Import",
                icon = AuraIcons.File,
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
                WizardPrimaryButton(
                    label = "Preview Diff",
                    enabled = editValue.isNotBlank(),
                    onClick = {
                        val target = field
                        val v = editValue
                        editingField = null
                        onEditLeafField(target.pointer, v, target.type)
                    },
                    modifier = Modifier.fillMaxWidth(),
                )
            }
        }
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

private fun JsonElement?.asStr(): String? = (this as? JsonPrimitive)?.contentOrNull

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
            .padding(horizontal = 18.dp, vertical = 14.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        Text("Dry-Run Diff Preview", style = MaterialTheme.typography.headlineSmall, color = c.ink)
        Text(
            "Tier ${plan.tierRequired} · ${if (plan.restartRequired) "Restart Required" else "Hot-Reload"} · sha256:${plan.canonicalPatchSha256.take(12)}",
            style = TextStyle(fontFamily = mono, fontSize = 11.5.sp, color = c.ink3),
        )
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
        plan.diff.take(8).forEach { entry ->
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
            WizardSecondaryButton("Cancel", AuraIcons.Close, onCancel, Modifier.weight(1f))
            WizardPrimaryButton(
                label = if (plan.biometricRequired) "Verify & Apply" else "Apply Now",
                enabled = plan.valid,
                onClick = onConfirm,
                modifier = Modifier.weight(1.3f),
            )
        }
    }
}

@Composable
private fun RevisionHistorySheetContent(
    revisions: List<ConfigRevisionEntry>,
    activeRevision: Long,
    onRollback: (Long) -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .padding(horizontal = 18.dp, vertical = 14.dp),
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Text("Revision History", style = MaterialTheme.typography.headlineSmall, color = c.ink)
        revisions.take(10).forEach { rev ->
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(AuraRadius.Sm))
                    .background(c.surface2)
                    .padding(12.dp),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                    Text(
                        "rev #${rev.revision} · T${rev.tierApplied} · ${rev.meshScope}",
                        style = TextStyle(fontFamily = mono, fontSize = 12.5.sp, color = c.ink),
                    )
                    Text(
                        rev.reason.ifBlank { "Configuration update" },
                        style = MaterialTheme.typography.labelMedium,
                        color = c.ink2,
                    )
                }
                if (rev.revision != activeRevision) {
                    Box(
                        modifier = Modifier
                            .sizeIn(minWidth = 48.dp, minHeight = 48.dp)
                            .clip(RoundedCornerShape(AuraRadius.Sm))
                            .background(c.primaryBg)
                            .clickable(role = Role.Button) { onRollback(rev.revision) }
                            .padding(horizontal = 12.dp, vertical = 10.dp),
                        contentAlignment = Alignment.Center,
                    ) {
                        Text("Rollback", style = MaterialTheme.typography.labelMedium, color = c.primaryFg)
                    }
                }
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
        WizardPrimaryButton(
            label = "Validate & Import YAML",
            enabled = yamlInput.isNotBlank(),
            onClick = { onImport(yamlInput) },
            modifier = Modifier.fillMaxWidth(),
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
        WizardPrimaryButton(
            label = "Verify & Encrypt in Vault",
            enabled = name.isNotBlank() && value.isNotBlank(),
            onClick = { onSave(name, value) },
            modifier = Modifier.fillMaxWidth(),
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
