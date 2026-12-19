package dev.aura.mobile.ui.screens

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.ime
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.union
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Slider
import androidx.compose.material3.SliderDefaults
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.aura.mobile.protocol.GovernanceParsers
import dev.aura.mobile.protocol.SmartHomeEntityItem
import dev.aura.mobile.protocol.SmartHomeOverrideItem
import dev.aura.mobile.protocol.SmartHomeRuleItem
import dev.aura.mobile.ui.components.AuraActionButton
import dev.aura.mobile.ui.components.AuraButtonVariant
import dev.aura.mobile.ui.components.AuraConfirmSheet
import dev.aura.mobile.ui.components.AuraIconAction
import dev.aura.mobile.ui.components.AuraPillChip
import dev.aura.mobile.ui.components.AuraSegmentOption
import dev.aura.mobile.ui.components.AuraSegmentedControl
import dev.aura.mobile.ui.components.AuraTabItem
import dev.aura.mobile.ui.components.AuraTabStrip
import dev.aura.mobile.ui.components.AuraTextField
import dev.aura.mobile.ui.components.AuraTopBar
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.SmartHomeState
import dev.aura.mobile.ui.state.SmartHomeTab
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.AuraTouchTarget
import dev.aura.mobile.ui.theme.LocalAuraColors
import dev.aura.mobile.ui.theme.LocalAuraMonoFont

@Composable
fun SmartHomeScreen(
    state: SmartHomeState,
    onBack: () -> Unit,
    onRefresh: () -> Unit,
    onSelectTab: (SmartHomeTab) -> Unit,
    onActuateReversible: (entity: SmartHomeEntityItem, service: String, data: Map<String, Any>?) -> Unit,
    onSecurityActuate: (entity: SmartHomeEntityItem, service: String) -> Unit,
    onDismissOverriddenBanner: () -> Unit,
    onSyncDevices: () -> Unit,
    onAllowDevice: (entityId: String, accessMode: String, hazardClass: String) -> Unit,
    onRevokeDevice: (entityId: String) -> Unit,
    onUpsertRule: (name: String, targetEntityId: String, actionKind: String, enabled: Boolean) -> Unit,
    onDeleteRule: (ruleId: String) -> Unit,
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
            title = "Smart Home",
            subtitle = if (state.status.online) {
                "Online · Presence: ${state.status.presence} · ${state.status.allowedEntities} entities"
            } else {
                "Home Assistant Offline"
            },
            onNavigateBack = onBack,
            showBottomDivider = false,
            actions = {
                AuraIconAction(
                    icon = AuraIcons.Retry,
                    contentDescription = "Refresh",
                    onClick = onRefresh,
                    tint = c.ink2,
                )
            },
        )

        if (!state.status.online) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(horizontal = 16.dp, vertical = 6.dp)
                    .clip(RoundedCornerShape(AuraRadius.Md))
                    .background(c.warnBg)
                    .border(1.dp, c.warn.copy(alpha = 0.5f), RoundedCornerShape(AuraRadius.Md))
                    .padding(12.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                Icon(AuraIcons.AlertTriangle, contentDescription = null, tint = c.warn, modifier = Modifier.size(16.dp))
                Column(modifier = Modifier.weight(1f)) {
                    val since = state.status.offlineSince.ifBlank { "unknown time" }
                    Text(
                        text = "Home Assistant Offline (since $since)",
                        style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                        color = c.warn,
                    )
                    Text(
                        text = "Actuation controls are disabled until live connection is restored.",
                        style = MaterialTheme.typography.bodySmall,
                        color = c.ink,
                    )
                }
            }
        }

        if (state.recentOverriddenRules.isNotEmpty()) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(horizontal = 16.dp, vertical = 6.dp)
                    .clip(RoundedCornerShape(AuraRadius.Md))
                    .background(c.surface2)
                    .border(1.dp, c.hairlineStrong, RoundedCornerShape(AuraRadius.Md))
                    .padding(12.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.SpaceBetween,
            ) {
                Column(modifier = Modifier.weight(1f)) {
                    Text(
                        text = "Automation paused by manual override",
                        style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                        color = c.ink,
                    )
                    val summary = state.recentOverriddenRules.joinToString(", ") {
                        "${it.name.ifBlank { it.id }} (until ${it.pausedUntil})"
                    }
                    Text(summary, fontFamily = mono, fontSize = 11.sp, color = c.ink2)
                }
                IconButton(onClick = onDismissOverriddenBanner, modifier = Modifier.size(48.dp)) {
                    Icon(AuraIcons.Close, contentDescription = "Dismiss", tint = c.ink2, modifier = Modifier.size(16.dp))
                }
            }
        }

        AuraTabStrip(
            tabs = SmartHomeTab.entries.map { tab ->
                AuraTabItem(
                    id = tab,
                    label = tab.label,
                    badgeCount = if (tab == SmartHomeTab.ALLOWLIST) state.pendingCount else 0,
                )
            },
            selected = state.activeTab,
            onSelect = onSelectTab,
        )

        HorizontalDivider(color = c.hairline)

        if (!state.error.isNullOrBlank()) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(horizontal = 16.dp, vertical = 8.dp)
                    .clip(RoundedCornerShape(AuraRadius.Md))
                    .background(c.dangerBg)
                    .border(1.dp, c.danger.copy(alpha = 0.4f), RoundedCornerShape(AuraRadius.Md))
                    .padding(12.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                Icon(AuraIcons.AlertTriangle, contentDescription = null, tint = c.danger, modifier = Modifier.size(16.dp))
                Text(state.error, style = MaterialTheme.typography.bodySmall, color = c.ink)
            }
        }

        if (state.loading) {
            HubLoadingSkeleton()
        } else {
            when (state.activeTab) {
                SmartHomeTab.CONTROLS -> SmartHomeControlsTab(
                    entities = state.entities,
                    online = state.status.online,
                    busyEntityId = state.busyEntityId,
                    onActuateReversible = onActuateReversible,
                    onSecurityActuate = onSecurityActuate,
                )
                SmartHomeTab.ALLOWLIST -> SmartHomeAllowlistTab(
                    entities = state.allEntities,
                    busy = state.busyEntityId != null,
                    onSync = onSyncDevices,
                    onAllow = onAllowDevice,
                    onRevoke = onRevokeDevice,
                )
                SmartHomeTab.RULES -> SmartHomeRulesTab(
                    rules = state.rules,
                    overrides = state.overrides,
                    entities = state.entities,
                    busy = state.busyEntityId != null,
                    onUpsert = onUpsertRule,
                    onDelete = onDeleteRule,
                )
            }
        }
    }
}

@Composable
private fun SmartHomeControlsTab(
    entities: List<SmartHomeEntityItem>,
    online: Boolean,
    busyEntityId: String?,
    onActuateReversible: (SmartHomeEntityItem, String, Map<String, Any>?) -> Unit,
    onSecurityActuate: (SmartHomeEntityItem, String) -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    if (entities.isEmpty()) {
        HubEmptyState(
            title = "No allowed smart home entities",
            subtitle = "Sync from Home Assistant in the Allowlist tab to enable room controls.",
        )
        return
    }
    val grouped = remember(entities) { entities.groupBy { it.areaName.ifBlank { "Other" } }.toSortedMap() }
    LazyColumn(
        modifier = Modifier.fillMaxSize(),
        contentPadding = PaddingValues(16.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        for ((area, areaEntities) in grouped) {
            item(key = "area:$area") {
                Text(
                    text = area.uppercase(),
                    style = MaterialTheme.typography.labelSmall.copy(fontWeight = FontWeight.SemiBold),
                    color = c.ink3,
                )
            }
            items(areaEntities, key = { it.entityId }) { entity ->
                val busy = busyEntityId == entity.entityId
                val entityOnline = online && entity.online
                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(AuraRadius.Lg))
                        .background(c.surface)
                        .border(
                            1.dp,
                            if (entity.isHighHazard) c.warn.copy(alpha = 0.45f) else c.hairline,
                            RoundedCornerShape(AuraRadius.Lg),
                        )
                        .padding(14.dp),
                    verticalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    Row(
                        modifier = Modifier.fillMaxWidth(),
                        horizontalArrangement = Arrangement.SpaceBetween,
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Column(modifier = Modifier.weight(1f)) {
                            Text(entity.friendlyName, style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold), color = c.ink)
                            Text(
                                text = "${entity.entityId} · ${if (entityOnline) entity.state else "offline"}",
                                fontFamily = mono,
                                fontSize = 11.sp,
                                color = c.ink3,
                            )
                        }
                        StatusChip(
                            text = entity.hazardClass.replace("_", " "),
                            fg = when (entity.hazardClass) {
                                "security_critical", "physical_irreversible" -> c.danger
                                "reversible_env" -> c.ok
                                else -> c.ink3
                            },
                            bg = c.surface2,
                        )
                    }

                    if (entity.accessMode == "control") {
                        when {
                            entity.isHighHazard -> {
                                val actionService = when (entity.domain) {
                                    "lock" -> if (entity.state.equals("locked", true)) "unlock" else "lock"
                                    "alarm_control_panel" -> if (entity.state.contains("armed", true)) "alarm_disarm" else "alarm_arm_away"
                                    "cover" -> if (entity.state.equals("open", true)) "close_cover" else "open_cover"
                                    else -> "turn_on"
                                }
                                Box(
                                    modifier = Modifier
                                        .fillMaxWidth()
                                        .heightIn(min = AuraTouchTarget)
                                        .clickable(enabled = entityOnline && !busy, role = Role.Button) {
                                            onSecurityActuate(entity, actionService)
                                        },
                                    contentAlignment = Alignment.Center,
                                ) {
                                    Row(
                                        modifier = Modifier
                                            .fillMaxWidth()
                                            .heightIn(min = 36.dp)
                                            .clip(RoundedCornerShape(AuraRadius.Md))
                                            .background(if (entityOnline && !busy) c.warnBg else c.surface2)
                                            .border(1.dp, c.warn.copy(alpha = 0.45f), RoundedCornerShape(AuraRadius.Md))
                                            .padding(horizontal = 14.dp, vertical = 8.dp),
                                        verticalAlignment = Alignment.CenterVertically,
                                        horizontalArrangement = Arrangement.Center,
                                    ) {
                                        Icon(AuraIcons.Shield, contentDescription = null, tint = c.warn, modifier = Modifier.size(16.dp))
                                        Box(modifier = Modifier.size(8.dp))
                                        Text(
                                            text = "${actionService.replace("_", " ").replaceFirstChar { it.uppercase() }} (Biometric)…",
                                            style = MaterialTheme.typography.labelLarge.copy(fontWeight = FontWeight.SemiBold),
                                            color = if (entityOnline) c.ink else c.ink3,
                                        )
                                    }
                                }
                            }
                            entity.hazardClass == "reversible_env" -> {
                                when (entity.domain) {
                                    "climate" -> {
                                        var targetTemp by remember(entity.entityId) { mutableIntStateOf(21) }
                                        Row(
                                            modifier = Modifier.fillMaxWidth(),
                                            horizontalArrangement = Arrangement.SpaceBetween,
                                            verticalAlignment = Alignment.CenterVertically,
                                        ) {
                                            Text("Target: ${targetTemp}°C (18–26°C)", fontFamily = mono, fontSize = 12.sp, color = c.ink2)
                                            Row(horizontalArrangement = Arrangement.spacedBy(4.dp)) {
                                                ClimateStepperButton(
                                                    icon = AuraIcons.Minus,
                                                    contentDescription = "Decrease temperature",
                                                    enabled = entityOnline && !busy && targetTemp > 18,
                                                    onClick = {
                                                        targetTemp = (targetTemp - 1).coerceIn(18, 26)
                                                        onActuateReversible(entity, "set_temperature", mapOf("temperature" to targetTemp))
                                                    },
                                                )
                                                ClimateStepperButton(
                                                    icon = AuraIcons.Plus,
                                                    contentDescription = "Increase temperature",
                                                    enabled = entityOnline && !busy && targetTemp < 26,
                                                    onClick = {
                                                        targetTemp = (targetTemp + 1).coerceIn(18, 26)
                                                        onActuateReversible(entity, "set_temperature", mapOf("temperature" to targetTemp))
                                                    },
                                                )
                                            }
                                        }
                                    }
                                    "cover" -> {
                                        var position by remember(entity.entityId) { mutableFloatStateOf(if (entity.state.equals("open", true)) 100f else 0f) }
                                        Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                                            Text("Position: ${position.toInt()}%", fontFamily = mono, fontSize = 11.sp, color = c.ink2)
                                            Slider(
                                                value = position,
                                                onValueChange = { position = it },
                                                onValueChangeFinished = {
                                                    onActuateReversible(entity, "set_cover_position", mapOf("position" to position.toInt()))
                                                },
                                                valueRange = 0f..100f,
                                                enabled = entityOnline && !busy,
                                                colors = SliderDefaults.colors(
                                                    thumbColor = c.primaryBg,
                                                    activeTrackColor = c.primaryBg,
                                                    inactiveTrackColor = c.surface2,
                                                ),
                                            )
                                        }
                                    }
                                    else -> {
                                        val isOn = entity.state.equals("on", ignoreCase = true)
                                        var brightness by remember(entity.entityId, isOn) { mutableFloatStateOf(if (isOn) 100f else 0f) }
                                        Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                                            Row(
                                                modifier = Modifier.fillMaxWidth(),
                                                horizontalArrangement = Arrangement.SpaceBetween,
                                                verticalAlignment = Alignment.CenterVertically,
                                            ) {
                                                Text(
                                                    text = if (isOn) "Active" else "Off",
                                                    style = MaterialTheme.typography.bodySmall,
                                                    color = c.ink2,
                                                )
                                                Switch(
                                                    checked = isOn,
                                                    enabled = entityOnline && !busy,
                                                    onCheckedChange = { checked ->
                                                        val svc = if (checked) "turn_on" else "turn_off"
                                                        onActuateReversible(entity, svc, null)
                                                    },
                                                )
                                            }
                                            if (entity.domain == "light" && isOn) {
                                                Slider(
                                                    value = brightness,
                                                    onValueChange = { brightness = it },
                                                    onValueChangeFinished = {
                                                        onActuateReversible(entity, "turn_on", mapOf("brightness_pct" to brightness.toInt()))
                                                    },
                                                    valueRange = 5f..100f,
                                                    enabled = entityOnline && !busy,
                                                    colors = SliderDefaults.colors(
                                                        thumbColor = c.primaryBg,
                                                        activeTrackColor = c.primaryBg,
                                                        inactiveTrackColor = c.surface2,
                                                    ),
                                                )
                                            }
                                        }
                                    }
                                }
                            }
                        }
                    }
                }
            }
        }
    }
}

@Composable
private fun SmartHomeAllowlistTab(
    entities: List<SmartHomeEntityItem>,
    busy: Boolean,
    onSync: () -> Unit,
    onAllow: (entityId: String, accessMode: String, hazardClass: String) -> Unit,
    onRevoke: (entityId: String) -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    var allowingEntity by remember { mutableStateOf<SmartHomeEntityItem?>(null) }
    var selectedAccess by remember { mutableStateOf("read_only") }
    var selectedHazard by remember { mutableStateOf("informational") }

    LazyColumn(
        modifier = Modifier.fillMaxSize(),
        contentPadding = PaddingValues(16.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        item {
            AuraActionButton(
                label = "Sync from Home Assistant",
                variant = AuraButtonVariant.Primary,
                compact = true,
                fullWidth = true,
                enabled = !busy,
                onClick = onSync,
            )
        }
        items(entities, key = { it.entityId }) { entity ->
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(AuraRadius.Lg))
                    .background(c.surface)
                    .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Lg))
                    .padding(14.dp),
                verticalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.SpaceBetween,
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Column(modifier = Modifier.weight(1f)) {
                        Text(entity.friendlyName, style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold), color = c.ink)
                        Text("${entity.entityId} · floor:${entity.hazardFloor}", fontFamily = mono, fontSize = 11.sp, color = c.ink3)
                    }
                    StatusChip(
                        text = entity.status,
                        fg = when (entity.status) {
                            "allowed" -> c.ok
                            "pending" -> c.warn
                            else -> c.danger
                        },
                        bg = c.surface2,
                    )
                }
                Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    AuraActionButton(
                        label = "Allow (Biometric)",
                        variant = if (entity.status != "allowed") AuraButtonVariant.Primary else AuraButtonVariant.Secondary,
                        compact = true,
                        fullWidth = true,
                        enabled = !busy,
                        onClick = {
                            allowingEntity = entity
                            selectedAccess = if (entity.accessMode == "control") "control" else "read_only"
                            selectedHazard = entity.hazardClass.ifBlank { entity.hazardFloor }
                        },
                        modifier = Modifier.weight(1f),
                    )
                    if (entity.status != "revoked") {
                        AuraActionButton(
                            label = "Revoke",
                            variant = AuraButtonVariant.Destructive,
                            compact = true,
                            fullWidth = true,
                            enabled = !busy,
                            onClick = { onRevoke(entity.entityId) },
                            modifier = Modifier.weight(1f),
                        )
                    }
                }
            }
        }
    }

    allowingEntity?.let { entity ->
        val allowedHazards = GovernanceParsers.allowedHazardUpgrades(entity.hazardFloor)
        AuraConfirmSheet(
            visible = true,
            title = "Allow ${entity.friendlyName}",
            onDismiss = { allowingEntity = null },
            confirmLabel = "Review & Sign",
            onConfirm = {
                val safeHazard = if (GovernanceParsers.isHazardAllowedForFloor(entity.hazardFloor, selectedHazard)) {
                    selectedHazard
                } else {
                    entity.hazardFloor
                }
                onAllow(entity.entityId, selectedAccess, safeHazard)
                allowingEntity = null
            },
        ) {
            Text("Access mode", style = MaterialTheme.typography.labelMedium, color = c.ink2)
            AuraSegmentedControl(
                options = listOf(
                    AuraSegmentOption("read_only", "Read only"),
                    AuraSegmentOption("control", "Control"),
                ),
                selected = selectedAccess,
                onSelect = { selectedAccess = it },
            )
            Text("Hazard class (floor: ${entity.hazardFloor})", style = MaterialTheme.typography.labelMedium, color = c.ink2)
            Column(verticalArrangement = Arrangement.spacedBy(2.dp)) {
                for (hz in allowedHazards) {
                    AuraPillChip(
                        label = hz.replace("_", " "),
                        selected = selectedHazard == hz,
                        onClick = { selectedHazard = hz },
                    )
                }
            }
        }
    }
}

@Composable
private fun SmartHomeRulesTab(
    rules: List<SmartHomeRuleItem>,
    overrides: List<SmartHomeOverrideItem>,
    entities: List<SmartHomeEntityItem>,
    busy: Boolean,
    onUpsert: (name: String, targetEntityId: String, actionKind: String, enabled: Boolean) -> Unit,
    onDelete: (ruleId: String) -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    var showCreate by remember { mutableStateOf(false) }
    var ruleName by remember { mutableStateOf("") }
    var targetEntityId by remember { mutableStateOf(entities.firstOrNull()?.entityId.orEmpty()) }
    var actionKind by remember { mutableStateOf("direct_notify") }

    val selectedEntity = entities.firstOrNull { it.entityId == targetEntityId }
    val directActuateBlocked = selectedEntity?.isHighHazard == true

    LazyColumn(
        modifier = Modifier.fillMaxSize(),
        contentPadding = PaddingValues(16.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        item {
            AuraActionButton(
                label = "New Zero-LLM Rule",
                variant = AuraButtonVariant.Primary,
                compact = true,
                fullWidth = true,
                enabled = !busy,
                onClick = { showCreate = true },
            )
        }
        if (overrides.isNotEmpty()) {
            item {
                Text("Active Manual Overrides (${overrides.size})", style = MaterialTheme.typography.labelMedium, color = c.warn)
            }
        }
        if (rules.isEmpty()) {
            item {
                HubEmptyState(
                    title = "No zero-LLM rules",
                    subtitle = "Deterministic Home Assistant event rules run locally without calling a model.",
                )
            }
        } else {
            items(rules, key = { it.id }) { rule ->
                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(AuraRadius.Lg))
                        .background(c.surface)
                        .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Lg))
                        .padding(14.dp),
                    verticalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                    Row(
                        modifier = Modifier.fillMaxWidth(),
                        horizontalArrangement = Arrangement.SpaceBetween,
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Text(rule.name.ifBlank { rule.id }, style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold), color = c.ink, modifier = Modifier.weight(1f))
                        StatusChip(text = if (rule.enabled) rule.actionKind else "disabled", fg = if (rule.enabled) c.ok else c.ink3, bg = c.surface2)
                    }
                    Text(
                        text = "priority:${rule.priority} · cooldown:${rule.cooldownSeconds}s · fires:${rule.fireCount}",
                        fontFamily = mono,
                        fontSize = 11.sp,
                        color = c.ink3,
                    )
                    AuraActionButton(
                        label = "Delete Rule (Biometric)",
                        variant = AuraButtonVariant.Destructive,
                        compact = true,
                        fullWidth = true,
                        enabled = !busy,
                        onClick = { onDelete(rule.id) },
                    )
                }
            }
        }
    }

    AuraConfirmSheet(
        visible = showCreate,
        title = "Create Zero-LLM Rule",
        onDismiss = { showCreate = false },
        confirmLabel = "Save",
        confirmEnabled = ruleName.isNotBlank() && targetEntityId.isNotBlank(),
        onConfirm = {
            val safeKind = if (directActuateBlocked && actionKind == "direct_actuate") "direct_notify" else actionKind
            if (ruleName.isNotBlank() && targetEntityId.isNotBlank()) {
                onUpsert(ruleName.trim(), targetEntityId.trim(), safeKind, true)
                ruleName = ""
                showCreate = false
            }
        },
    ) {
        AuraTextField(
            value = ruleName,
            onValueChange = { ruleName = it.take(80) },
            label = "RULE NAME",
            placeholder = "Front door alert",
            singleLine = true,
        )
        AuraTextField(
            value = targetEntityId,
            onValueChange = {
                targetEntityId = it.trim()
                val ent = entities.firstOrNull { e -> e.entityId == targetEntityId }
                if (ent?.isHighHazard == true && actionKind == "direct_actuate") {
                    actionKind = "direct_notify"
                }
            },
            label = "TARGET ENTITY ID",
            placeholder = "binary_sensor.front_door",
            monospace = true,
            singleLine = true,
        )
        AuraSegmentedControl(
            options = listOf(
                AuraSegmentOption("direct_notify", "Notify"),
                AuraSegmentOption("escalate_turn", "Escalate"),
                AuraSegmentOption("direct_actuate", "Actuate"),
            ),
            selected = actionKind,
            onSelect = { kind ->
                if (!(kind == "direct_actuate" && directActuateBlocked)) {
                    actionKind = kind
                }
            },
        )
        if (directActuateBlocked) {
            Text(
                text = "direct_actuate is blocked on security_critical / physical_irreversible entities.",
                style = MaterialTheme.typography.labelSmall,
                color = c.warn,
            )
        }
    }
}

@Composable
private fun ClimateStepperButton(
    icon: androidx.compose.ui.graphics.vector.ImageVector,
    contentDescription: String,
    enabled: Boolean,
    onClick: () -> Unit,
) {
    val c = LocalAuraColors.current
    Box(
        modifier = Modifier
            .size(AuraTouchTarget)
            .clickable(enabled = enabled, role = Role.Button, onClick = onClick)
            .alpha(if (enabled) 1f else 0.4f),
        contentAlignment = Alignment.Center,
    ) {
        Box(
            modifier = Modifier
                .size(34.dp)
                .clip(CircleShape)
                .background(c.surface2)
                .border(1.dp, c.hairlineStrong, CircleShape),
            contentAlignment = Alignment.Center,
        ) {
            Icon(
                imageVector = icon,
                contentDescription = contentDescription,
                tint = c.ink,
                modifier = Modifier.size(16.dp),
            )
        }
    }
}
