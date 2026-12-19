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
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.union
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Slider
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.aura.mobile.protocol.GovernanceParsers
import dev.aura.mobile.protocol.SmartHomeEntityItem
import dev.aura.mobile.protocol.SmartHomeOverrideItem
import dev.aura.mobile.protocol.SmartHomeRuleItem
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.SmartHomeState
import dev.aura.mobile.ui.state.SmartHomeTab
import dev.aura.mobile.ui.theme.AuraRadius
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
            .statusBarsPadding()
            .windowInsetsPadding(WindowInsets.ime.union(WindowInsets.navigationBars)),
    ) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 8.dp, vertical = 6.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                IconButton(onClick = onBack, modifier = Modifier.size(48.dp)) {
                    Icon(AuraIcons.ChevronLeft, contentDescription = "Back", tint = c.ink, modifier = Modifier.size(22.dp))
                }
                Column {
                    Text("Smart Home", style = MaterialTheme.typography.titleMedium, color = c.ink)
                    Text(
                        text = if (state.status.online) {
                            "Online · Presence: ${state.status.presence} · ${state.status.allowedEntities} entities"
                        } else {
                            "Home Assistant Offline"
                        },
                        fontFamily = mono,
                        fontSize = 11.sp,
                        color = if (state.status.online) c.ok else c.warn,
                    )
                }
            }
            IconButton(onClick = onRefresh, modifier = Modifier.size(48.dp)) {
                Icon(AuraIcons.Retry, contentDescription = "Refresh", tint = c.ink2, modifier = Modifier.size(18.dp))
            }
        }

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

        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 16.dp, vertical = 6.dp),
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            for (tab in SmartHomeTab.entries) {
                val selected = tab == state.activeTab
                val label = if (tab == SmartHomeTab.ALLOWLIST && state.pendingCount > 0) {
                    "${tab.label} (${state.pendingCount})"
                } else {
                    tab.label
                }
                Row(
                    modifier = Modifier
                        .weight(1f)
                        .heightIn(min = 48.dp)
                        .clip(RoundedCornerShape(AuraRadius.Md))
                        .background(if (selected) c.primaryBg else c.surface)
                        .border(1.dp, if (selected) c.primaryBg else c.hairline, RoundedCornerShape(AuraRadius.Md))
                        .clickable(role = Role.Tab) { onSelectTab(tab) }
                        .padding(horizontal = 10.dp, vertical = 10.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.Center,
                ) {
                    Text(
                        text = label,
                        style = MaterialTheme.typography.labelMedium.copy(
                            fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Medium,
                        ),
                        color = if (selected) c.primaryFg else c.ink2,
                    )
                }
            }
        }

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
                                Row(
                                    modifier = Modifier
                                        .fillMaxWidth()
                                        .heightIn(min = 48.dp)
                                        .clip(RoundedCornerShape(AuraRadius.Md))
                                        .background(if (entityOnline && !busy) c.warnBg else c.surface2)
                                        .border(1.dp, c.warn.copy(alpha = 0.45f), RoundedCornerShape(AuraRadius.Md))
                                        .clickable(enabled = entityOnline && !busy, role = Role.Button) {
                                            onSecurityActuate(entity, actionService)
                                        }
                                        .padding(horizontal = 14.dp, vertical = 10.dp),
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
                                            Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                                                HubActionButton(
                                                    label = "−",
                                                    enabled = entityOnline && !busy && targetTemp > 18,
                                                    onClick = {
                                                        targetTemp = (targetTemp - 1).coerceIn(18, 26)
                                                        onActuateReversible(entity, "set_temperature", mapOf("temperature" to targetTemp))
                                                    },
                                                )
                                                HubActionButton(
                                                    label = "+",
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
            HubActionButton(
                label = "Sync from Home Assistant",
                primary = true,
                enabled = !busy,
                onClick = onSync,
                modifier = Modifier.fillMaxWidth(),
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
                    HubActionButton(
                        label = "Allow (Biometric)",
                        primary = entity.status != "allowed",
                        enabled = !busy,
                        onClick = {
                            allowingEntity = entity
                            selectedAccess = if (entity.accessMode == "control") "control" else "read_only"
                            selectedHazard = entity.hazardClass.ifBlank { entity.hazardFloor }
                        },
                        modifier = Modifier.weight(1f),
                    )
                    if (entity.status != "revoked") {
                        HubActionButton(
                            label = "Revoke",
                            destructive = true,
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
        AlertDialog(
            onDismissRequest = { allowingEntity = null },
            title = { Text("Allow ${entity.friendlyName}") },
            text = {
                Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
                    Text("Access mode:")
                    Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        for (mode in listOf("read_only", "control")) {
                            FilterChipButton(
                                label = mode.replace("_", " "),
                                selected = selectedAccess == mode,
                                onClick = { selectedAccess = mode },
                                modifier = Modifier.weight(1f),
                            )
                        }
                    }
                    Text("Hazard class (floor: ${entity.hazardFloor}):")
                    Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                        for (hz in allowedHazards) {
                            FilterChipButton(
                                label = hz.replace("_", " "),
                                selected = selectedHazard == hz,
                                onClick = { selectedHazard = hz },
                                modifier = Modifier.fillMaxWidth(),
                            )
                        }
                    }
                }
            },
            confirmButton = {
                TextButton(
                    onClick = {
                        val safeHazard = if (GovernanceParsers.isHazardAllowedForFloor(entity.hazardFloor, selectedHazard)) {
                            selectedHazard
                        } else {
                            entity.hazardFloor
                        }
                        onAllow(entity.entityId, selectedAccess, safeHazard)
                        allowingEntity = null
                    },
                ) { Text("Review & Sign") }
            },
            dismissButton = {
                TextButton(onClick = { allowingEntity = null }) { Text("Cancel") }
            },
        )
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
            HubActionButton(
                label = "New Zero-LLM Rule",
                primary = true,
                enabled = !busy,
                onClick = { showCreate = true },
                modifier = Modifier.fillMaxWidth(),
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
                    HubActionButton(
                        label = "Delete Rule (Biometric)",
                        destructive = true,
                        enabled = !busy,
                        onClick = { onDelete(rule.id) },
                        modifier = Modifier.fillMaxWidth(),
                    )
                }
            }
        }
    }

    if (showCreate) {
        AlertDialog(
            onDismissRequest = { showCreate = false },
            title = { Text("Create Zero-LLM Rule") },
            text = {
                Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    OutlinedTextField(
                        value = ruleName,
                        onValueChange = { ruleName = it.take(80) },
                        label = { Text("Rule name") },
                        singleLine = true,
                    )
                    OutlinedTextField(
                        value = targetEntityId,
                        onValueChange = {
                            targetEntityId = it.trim()
                            val ent = entities.firstOrNull { e -> e.entityId == targetEntityId }
                            if (ent?.isHighHazard == true && actionKind == "direct_actuate") {
                                actionKind = "direct_notify"
                            }
                        },
                        label = { Text("Target entity_id") },
                        singleLine = true,
                    )
                    Row(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                        for (kind in listOf("direct_notify", "escalate_turn", "direct_actuate")) {
                            val enabled = !(kind == "direct_actuate" && directActuateBlocked)
                            FilterChipButton(
                                label = kind.removePrefix("direct_"),
                                selected = actionKind == kind,
                                onClick = { if (enabled) actionKind = kind },
                                modifier = Modifier.weight(1f),
                            )
                        }
                    }
                    if (directActuateBlocked) {
                        Text(
                            text = "direct_actuate is blocked on security_critical / physical_irreversible entities.",
                            style = MaterialTheme.typography.labelSmall,
                            color = c.warn,
                        )
                    }
                }
            },
            confirmButton = {
                TextButton(
                    onClick = {
                        val safeKind = if (directActuateBlocked && actionKind == "direct_actuate") "direct_notify" else actionKind
                        if (ruleName.isNotBlank() && targetEntityId.isNotBlank()) {
                            onUpsert(ruleName.trim(), targetEntityId.trim(), safeKind, true)
                            ruleName = ""
                            showCreate = false
                        }
                    },
                ) { Text("Save") }
            },
            dismissButton = {
                TextButton(onClick = { showCreate = false }) { Text("Cancel") }
            },
        )
    }
}
