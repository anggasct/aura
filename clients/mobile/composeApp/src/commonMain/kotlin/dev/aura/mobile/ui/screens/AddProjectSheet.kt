package dev.aura.mobile.ui.screens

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
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.aura.mobile.protocol.NodeTargetItem
import dev.aura.mobile.protocol.PersonaSummary
import dev.aura.mobile.protocol.ProjectFolderSummary
import dev.aura.mobile.protocol.ProjectSummary
import dev.aura.mobile.ui.components.AuraActionButton
import dev.aura.mobile.ui.components.AuraButtonVariant
import dev.aura.mobile.ui.components.AuraIconAction
import dev.aura.mobile.ui.components.AuraPillChip
import dev.aura.mobile.ui.components.AuraSegmentOption
import dev.aura.mobile.ui.components.AuraSegmentedControl
import dev.aura.mobile.ui.components.AuraTextField
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.AddProjectSheetState
import dev.aura.mobile.ui.state.PROJECT_COLOR_OPTIONS
import dev.aura.mobile.ui.state.PROJECT_ICON_OPTIONS
import dev.aura.mobile.ui.state.ProjectFolderHostOption
import dev.aura.mobile.ui.state.displayName
import dev.aura.mobile.ui.state.projectAccentColor
import dev.aura.mobile.ui.state.projectIconVector
import dev.aura.mobile.ui.theme.AuraIconSize
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.AuraSpacing
import dev.aura.mobile.ui.theme.AuraTouchTarget
import dev.aura.mobile.ui.theme.LocalAuraColors
import dev.aura.mobile.ui.theme.LocalAuraMonoFont

@OptIn(ExperimentalLayoutApi::class)
@Composable
fun AddProjectSheetContent(
    sheet: AddProjectSheetState,
    personas: List<PersonaSummary>,
    nodeTargets: List<NodeTargetItem>,
    onUpdateSheet: ((AddProjectSheetState) -> AddProjectSheetState) -> Unit,
    onValidateStationPath: () -> Unit,
    onStageStationFolder: () -> Unit,
    onStageNodeFolder: (deviceId: String, workspaceAlias: String, readOnly: Boolean, sandboxPosture: String) -> Unit,
    onRemoveDraftFolder: (Int) -> Unit,
    onToggleDraftFolderReadOnly: (Int) -> Unit,
    onSetDraftFolderPrimary: (Int) -> Unit,
    onApproveNodeFolder: (deviceId: String, workspaceAlias: String) -> Unit,
    onOpenPairNode: () -> Unit,
    onSubmit: () -> Unit,
    onDismiss: () -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .verticalScroll(rememberScrollState())
            .padding(horizontal = AuraSpacing.Xl)
            .padding(bottom = AuraSpacing.Xl)
            .imePadding()
            .navigationBarsPadding(),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Text(
                text = if (sheet.isEditing) "Edit Project" else "New Project",
                style = MaterialTheme.typography.titleMedium,
                color = c.ink,
            )
            AuraIconAction(
                icon = AuraIcons.Close,
                contentDescription = "Close project sheet",
                tint = c.ink2,
                iconSize = AuraIconSize.Md,
                onClick = onDismiss,
            )
        }

        if (!sheet.error.isNullOrBlank()) {
            Box(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(AuraRadius.Md))
                    .background(c.dangerBg)
                    .border(1.dp, c.danger.copy(alpha = 0.45f), RoundedCornerShape(AuraRadius.Md))
                    .padding(AuraSpacing.Md),
            ) {
                Text(
                    text = sheet.error,
                    style = MaterialTheme.typography.bodySmall,
                    color = c.danger,
                )
            }
        }

        AuraTextField(
            value = sheet.name,
            onValueChange = { v -> onUpdateSheet { it.copy(name = v.take(120), error = null) } },
            label = "PROJECT NAME",
            placeholder = "Aura Core, Finances, Research",
            singleLine = true,
        )

        AuraTextField(
            value = sheet.instructions,
            onValueChange = { v -> onUpdateSheet { it.copy(instructions = v.take(8192), error = null) } },
            label = "PROJECT INSTRUCTIONS (OPTIONAL)",
            placeholder = "Standing context, coding standards, or workflow rules",
            singleLine = false,
            minLines = 3,
        )

        if (personas.isNotEmpty()) {
            Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                Text("DEFAULT PERSONA", style = MaterialTheme.typography.labelSmall, color = c.ink3)
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .horizontalScroll(rememberScrollState()),
                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                    AuraPillChip(
                        label = "Default",
                        selected = sheet.defaultPersonaId.isBlank(),
                        compact = true,
                        onClick = { onUpdateSheet { it.copy(defaultPersonaId = "") } },
                    )
                    personas.forEach { persona ->
                        AuraPillChip(
                            label = persona.displayName(),
                            selected = sheet.defaultPersonaId.equals(persona.id, ignoreCase = true),
                            compact = true,
                            onClick = { onUpdateSheet { it.copy(defaultPersonaId = persona.id) } },
                        )
                    }
                }
            }
        }

        AuraTextField(
            value = sheet.defaultModelRoute,
            onValueChange = { v -> onUpdateSheet { it.copy(defaultModelRoute = v.take(128)) } },
            label = "DEFAULT MODEL ROUTE (OPTIONAL)",
            placeholder = "e.g. deep, fast, or provider route",
            singleLine = true,
        )

        Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
            Text("DEFAULT APPROVAL MODE", style = MaterialTheme.typography.labelSmall, color = c.ink3)
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .horizontalScroll(rememberScrollState()),
                horizontalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                listOf("" to "Inherit", "strict" to "Strict", "auto_safe" to "Auto Safe", "bypass" to "Bypass").forEach { (value, label) ->
                    AuraPillChip(
                        label = label,
                        selected = sheet.defaultApprovalMode == value,
                        compact = true,
                        onClick = { onUpdateSheet { it.copy(defaultApprovalMode = value) } },
                    )
                }
            }
        }

        Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
            Text("DEFAULT SANDBOX MODE", style = MaterialTheme.typography.labelSmall, color = c.ink3)
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .horizontalScroll(rememberScrollState()),
                horizontalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                listOf("" to "Inherit", "enforce" to "Enforce", "none" to "None (Admin)").forEach { (value, label) ->
                    AuraPillChip(
                        label = label,
                        selected = sheet.defaultSandboxMode == value,
                        compact = true,
                        onClick = { onUpdateSheet { it.copy(defaultSandboxMode = value) } },
                    )
                }
            }
        }

        Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
            Text("ICON", style = MaterialTheme.typography.labelSmall, color = c.ink3)
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .horizontalScroll(rememberScrollState()),
                horizontalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                PROJECT_ICON_OPTIONS.forEach { (key, label) ->
                    AuraPillChip(
                        label = label,
                        selected = sheet.icon == key,
                        compact = true,
                        leadingIcon = projectIconVector(key),
                        onClick = { onUpdateSheet { it.copy(icon = key) } },
                    )
                }
            }
        }

        Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
            Text("ACCENT", style = MaterialTheme.typography.labelSmall, color = c.ink3)
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .horizontalScroll(rememberScrollState()),
                horizontalArrangement = Arrangement.spacedBy(8.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                PROJECT_COLOR_OPTIONS.forEach { (key, label) ->
                    val swatch = projectAccentColor(key, c.isDark) ?: c.ink2
                    val selected = sheet.color == key
                    Box(
                        modifier = Modifier
                            .heightIn(min = AuraTouchTarget)
                            .clickable(role = Role.RadioButton) { onUpdateSheet { it.copy(color = key) } }
                            .semantics { contentDescription = "Accent $label" },
                        contentAlignment = Alignment.Center,
                    ) {
                        Row(
                            modifier = Modifier
                                .clip(CircleShape)
                                .background(if (selected) c.surface2 else c.surface)
                                .border(
                                    width = if (selected) 1.5.dp else 1.dp,
                                    color = if (selected) swatch else c.hairline,
                                    shape = CircleShape,
                                )
                                .padding(horizontal = 10.dp, vertical = 5.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(6.dp),
                        ) {
                            Box(
                                modifier = Modifier
                                    .size(9.dp)
                                    .clip(CircleShape)
                                    .background(swatch),
                            )
                            Text(
                                text = label,
                                style = MaterialTheme.typography.labelSmall.copy(
                                    fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Medium,
                                ),
                                color = if (selected) c.ink else c.ink2,
                            )
                        }
                    }
                }
            }
        }

        Row(
            modifier = Modifier
                .fillMaxWidth()
                .clip(RoundedCornerShape(AuraRadius.Md))
                .background(c.surface)
                .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Md))
                .padding(horizontal = 12.dp, vertical = 6.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Column(modifier = Modifier.weight(1f)) {
                Text(
                    text = "Pin project to top",
                    style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.Medium),
                    color = c.ink,
                )
                Text(
                    text = "Keep this project pinned in the Drawer",
                    style = MaterialTheme.typography.labelSmall,
                    color = c.ink3,
                )
            }
            Switch(
                checked = sheet.pinned,
                onCheckedChange = { checked -> onUpdateSheet { it.copy(pinned = checked) } },
            )
        }

        if (!sheet.isEditing) {
            HorizontalDivider(color = c.hairline)

            Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.SpaceBetween,
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Text(
                        text = "FOLDERS (OPTIONAL · ${sheet.draftFolders.size}/${ProjectSummary.MAX_FOLDERS_PER_PROJECT})",
                        style = MaterialTheme.typography.labelSmall,
                        color = c.ink3,
                    )
                    if (sheet.draftFolders.isEmpty()) {
                        Text(
                            text = "Instant · No biometrics",
                            style = MaterialTheme.typography.labelSmall,
                            color = c.ok,
                        )
                    }
                }
                Text(
                    text = "Leave empty for a non-coding project, or attach 1–8 folders on one host (Primary Station or a paired Remote Node).",
                    style = MaterialTheme.typography.bodySmall,
                    color = c.ink3,
                )

                sheet.draftFolders.forEachIndexed { idx, folder ->
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(AuraRadius.Md))
                            .background(c.surface)
                            .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Md))
                            .padding(horizontal = 12.dp, vertical = 8.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(8.dp),
                    ) {
                        Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                            Row(
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(6.dp),
                            ) {
                                Text(
                                    text = folder.alias,
                                    style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.SemiBold),
                                    color = c.ink,
                                    maxLines = 1,
                                    overflow = TextOverflow.Ellipsis,
                                )
                                if (folder.isPrimary) {
                                    StatusChip(text = "Primary", fg = c.ok, bg = c.surface2)
                                }
                                StatusChip(
                                    text = if (folder.readOnly) "RO" else "RW",
                                    fg = if (folder.readOnly) c.ink2 else c.warn,
                                    bg = c.surface2,
                                )
                            }
                            Text(
                                text = if (folder.isStation) {
                                    folder.rootPath.orEmpty()
                                } else {
                                    "${folder.deviceId.orEmpty()} · ${folder.workspaceAlias.orEmpty()}"
                                },
                                fontFamily = mono,
                                fontSize = 11.sp,
                                color = c.ink3,
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis,
                            )
                        }
                        if (!folder.isPrimary && sheet.draftFolders.size > 1) {
                            AuraPillChip(
                                label = "Primary",
                                compact = true,
                                onClick = { onSetDraftFolderPrimary(idx) },
                            )
                        }
                        AuraPillChip(
                            label = if (folder.readOnly) "RO" else "RW",
                            selected = folder.readOnly,
                            compact = true,
                            onClick = { onToggleDraftFolderReadOnly(idx) },
                        )
                        AuraIconAction(
                            icon = AuraIcons.Close,
                            contentDescription = "Remove folder ${folder.alias}",
                            tint = c.ink3,
                            iconSize = AuraIconSize.Sm,
                            onClick = { onRemoveDraftFolder(idx) },
                        )
                    }
                }

                if (sheet.draftFolders.size < ProjectSummary.MAX_FOLDERS_PER_PROJECT) {
                    val lockedLoc = sheet.lockedHostLocation
                    val effectiveHost = when (lockedLoc) {
                        ProjectFolderSummary.LOCATION_STATION -> ProjectFolderHostOption.STATION
                        ProjectFolderSummary.LOCATION_NODE -> ProjectFolderHostOption.NODE
                        else -> sheet.selectedHostOption
                    }
                    AuraSegmentedControl(
                        options = ProjectFolderHostOption.entries.map { AuraSegmentOption(it, it.label) },
                        selected = effectiveHost,
                        enabled = lockedLoc == null,
                        compact = true,
                        onSelect = { opt ->
                            onUpdateSheet { it.copy(selectedHostOption = opt, error = null) }
                        },
                    )

                    if (effectiveHost == ProjectFolderHostOption.STATION) {
                        Column(
                            modifier = Modifier
                                .fillMaxWidth()
                                .clip(RoundedCornerShape(AuraRadius.Md))
                                .background(c.surface)
                                .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Md))
                                .padding(12.dp),
                            verticalArrangement = Arrangement.spacedBy(8.dp),
                        ) {
                            AuraTextField(
                                value = sheet.stationPathInput,
                                onValueChange = { v ->
                                    onUpdateSheet {
                                        it.copy(
                                            stationPathInput = v.take(1024),
                                            pathValidation = null,
                                            error = null,
                                        )
                                    }
                                },
                                label = "STATION DIRECTORY PATH",
                                placeholder = "/srv/repos/aura",
                                monospace = true,
                                singleLine = true,
                            )
                            AuraTextField(
                                value = sheet.stationAliasInput,
                                onValueChange = { v -> onUpdateSheet { it.copy(stationAliasInput = v.take(64)) } },
                                label = "FOLDER ALIAS (OPTIONAL)",
                                placeholder = "code",
                                singleLine = true,
                            )
                            Row(
                                modifier = Modifier.fillMaxWidth(),
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.SpaceBetween,
                            ) {
                                Text(
                                    text = "Mount Read-Only",
                                    style = MaterialTheme.typography.bodySmall,
                                    color = c.ink2,
                                )
                                Switch(
                                    checked = sheet.stationReadOnly,
                                    onCheckedChange = { ro -> onUpdateSheet { it.copy(stationReadOnly = ro) } },
                                )
                            }

                            val validation = sheet.pathValidation
                            if (validation != null) {
                                Box(
                                    modifier = Modifier
                                        .fillMaxWidth()
                                        .clip(RoundedCornerShape(AuraRadius.Sm))
                                        .background(if (validation.valid) c.surface2 else c.dangerBg)
                                        .padding(10.dp),
                                ) {
                                    if (validation.valid) {
                                        Column(verticalArrangement = Arrangement.spacedBy(3.dp)) {
                                            Text(
                                                text = validation.canonicalPath ?: sheet.stationPathInput.trim(),
                                                fontFamily = mono,
                                                fontSize = 11.sp,
                                                color = c.ok,
                                            )
                                            FlowRow(
                                                horizontalArrangement = Arrangement.spacedBy(6.dp),
                                                verticalArrangement = Arrangement.spacedBy(4.dp),
                                            ) {
                                                val posture = if (validation.sandboxPosture.equals("linux_landlock", ignoreCase = true)) {
                                                    "Linux Landlock"
                                                } else {
                                                    "Host OS Containment"
                                                }
                                                StatusChip(text = posture, fg = c.ok, bg = c.bg)
                                                if (validation.isGitRepo) {
                                                    StatusChip(text = "Git Repo", fg = c.ink2, bg = c.bg)
                                                }
                                            }
                                        }
                                    } else {
                                        Text(
                                            text = validation.reason ?: validation.errorCode ?: "Path rejected",
                                            style = MaterialTheme.typography.bodySmall,
                                            color = c.danger,
                                        )
                                    }
                                }
                            }

                            Row(
                                modifier = Modifier.fillMaxWidth(),
                                horizontalArrangement = Arrangement.spacedBy(8.dp),
                            ) {
                                AuraActionButton(
                                    label = if (sheet.validatingPath) "Validating…" else "Validate Path",
                                    variant = AuraButtonVariant.Secondary,
                                    compact = true,
                                    fullWidth = true,
                                    enabled = sheet.stationPathInput.trim().isNotEmpty() && !sheet.validatingPath,
                                    onClick = onValidateStationPath,
                                    modifier = Modifier.weight(1f),
                                )
                                AuraActionButton(
                                    label = "Add Folder",
                                    variant = AuraButtonVariant.Primary,
                                    compact = true,
                                    fullWidth = true,
                                    enabled = validation?.valid == true,
                                    leadingIcon = AuraIcons.Plus,
                                    onClick = onStageStationFolder,
                                    modifier = Modifier.weight(1f),
                                )
                            }
                        }
                    } else {
                        val candidateNodes = nodeTargets.filter { node ->
                            val matchesLock = sheet.lockedDeviceId == null || node.deviceId == sheet.lockedDeviceId
                            matchesLock && node.isSelectableRemoteTarget
                        }
                        Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                            if (candidateNodes.isEmpty()) {
                                Box(
                                    modifier = Modifier
                                        .fillMaxWidth()
                                        .clip(RoundedCornerShape(AuraRadius.Md))
                                        .background(c.surface)
                                        .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Md))
                                        .padding(12.dp),
                                ) {
                                    Text(
                                        text = "No remote execution nodes paired yet.",
                                        style = MaterialTheme.typography.bodySmall,
                                        color = c.ink3,
                                    )
                                }
                            } else {
                                candidateNodes.forEach { node ->
                                    Column(
                                        modifier = Modifier
                                            .fillMaxWidth()
                                            .clip(RoundedCornerShape(AuraRadius.Md))
                                            .background(c.surface)
                                            .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Md))
                                            .padding(12.dp),
                                        verticalArrangement = Arrangement.spacedBy(6.dp),
                                    ) {
                                        Row(
                                            modifier = Modifier.fillMaxWidth(),
                                            horizontalArrangement = Arrangement.SpaceBetween,
                                            verticalAlignment = Alignment.CenterVertically,
                                        ) {
                                            Text(
                                                text = node.displayName,
                                                style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.SemiBold),
                                                color = c.ink,
                                            )
                                            StatusChip(
                                                text = if (node.online) "Online" else "Offline",
                                                fg = if (node.online) c.ok else c.ink3,
                                                bg = c.surface2,
                                            )
                                        }
                                        if (node.workspaces.isEmpty()) {
                                            Text(
                                                text = "No shared folders exposed by this node.",
                                                style = MaterialTheme.typography.labelSmall,
                                                color = c.ink3,
                                            )
                                        } else {
                                            node.workspaces.forEach { ws ->
                                                val alreadyStaged = sheet.draftFolders.any {
                                                    it.deviceId == node.deviceId && it.workspaceAlias == ws.alias
                                                }
                                                Row(
                                                    modifier = Modifier
                                                        .fillMaxWidth()
                                                        .clip(RoundedCornerShape(AuraRadius.Sm))
                                                        .background(c.bg)
                                                        .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Sm))
                                                        .padding(horizontal = 10.dp, vertical = 7.dp),
                                                    verticalAlignment = Alignment.CenterVertically,
                                                    horizontalArrangement = Arrangement.SpaceBetween,
                                                ) {
                                                    Column(modifier = Modifier.weight(1f)) {
                                                        Text(
                                                            text = ws.displayLabel + if (ws.readOnly) " (RO)" else "",
                                                            style = MaterialTheme.typography.bodySmall.copy(fontWeight = FontWeight.Medium),
                                                            color = c.ink,
                                                            maxLines = 1,
                                                            overflow = TextOverflow.Ellipsis,
                                                        )
                                                        Text(
                                                            text = "${ws.alias} · ${ws.rootPath}",
                                                            fontFamily = mono,
                                                            fontSize = 10.5.sp,
                                                            color = c.ink3,
                                                            maxLines = 1,
                                                            overflow = TextOverflow.Ellipsis,
                                                        )
                                                    }
                                                    if (ws.ownerEnabled && !node.manifestDrift) {
                                                        AuraPillChip(
                                                            label = if (alreadyStaged) "Added" else "Attach",
                                                            selected = alreadyStaged,
                                                            enabled = !alreadyStaged,
                                                            compact = true,
                                                            onClick = {
                                                                onStageNodeFolder(
                                                                    node.deviceId,
                                                                    ws.alias,
                                                                    ws.readOnly,
                                                                    ws.sandboxPosture,
                                                                )
                                                            },
                                                        )
                                                    } else {
                                                        AuraPillChip(
                                                            label = "Approve",
                                                            compact = true,
                                                            onClick = { onApproveNodeFolder(node.deviceId, ws.alias) },
                                                        )
                                                    }
                                                }
                                            }
                                        }
                                    }
                                }
                            }
                            AuraActionButton(
                                label = "Pair Remote Node",
                                variant = AuraButtonVariant.Secondary,
                                compact = true,
                                fullWidth = true,
                                leadingIcon = AuraIcons.Plus,
                                onClick = onOpenPairNode,
                            )
                        }
                    }
                }

                if (sheet.requiresBiometricOnSubmit) {
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(AuraRadius.Md))
                            .background(c.warnBg)
                            .border(1.dp, c.warn.copy(alpha = 0.4f), RoundedCornerShape(AuraRadius.Md))
                            .padding(horizontal = 12.dp, vertical = 9.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(8.dp),
                    ) {
                        Icon(
                            imageVector = AuraIcons.Lock,
                            contentDescription = null,
                            tint = c.warn,
                            modifier = Modifier.size(AuraIconSize.Sm),
                        )
                        Text(
                            text = "Biometric confirmation will be requested to authorize Primary Station folder access.",
                            style = MaterialTheme.typography.bodySmall,
                            color = c.ink,
                        )
                    }
                }
            }
        }

        val ctaLabel = when {
            sheet.submitting -> "Saving…"
            sheet.isEditing -> "Save Changes"
            sheet.requiresBiometricOnSubmit -> "Create & Confirm with Biometrics"
            else -> "Create Project"
        }
        AuraActionButton(
            label = ctaLabel,
            variant = AuraButtonVariant.Primary,
            fullWidth = true,
            enabled = sheet.canSubmit,
            leadingIcon = if (sheet.requiresBiometricOnSubmit) AuraIcons.Lock else null,
            onClick = onSubmit,
        )
    }
}
