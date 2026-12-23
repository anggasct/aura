package dev.aura.mobile.ui.screens

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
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
import androidx.compose.ui.draw.clip
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.aura.mobile.protocol.NodeTargetItem
import dev.aura.mobile.protocol.ProjectFolderSummary
import dev.aura.mobile.protocol.ProjectSummary
import dev.aura.mobile.ui.components.AuraActionButton
import dev.aura.mobile.ui.components.AuraButtonVariant
import dev.aura.mobile.ui.components.AuraConfirmSheet
import dev.aura.mobile.ui.components.AuraIconAction
import dev.aura.mobile.ui.components.AuraModalBottomSheet
import dev.aura.mobile.ui.components.AuraPillChip
import dev.aura.mobile.ui.components.AuraSegmentOption
import dev.aura.mobile.ui.components.AuraSegmentedControl
import dev.aura.mobile.ui.components.AuraTextField
import dev.aura.mobile.ui.components.AuraTopBar
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.ProjectFolderHostOption
import dev.aura.mobile.ui.state.ProjectsManagementState
import dev.aura.mobile.ui.state.projectAccentColor
import dev.aura.mobile.ui.state.projectIconVector
import dev.aura.mobile.ui.theme.AuraIconSize
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.AuraSpacing
import dev.aura.mobile.ui.theme.LocalAuraColors
import dev.aura.mobile.ui.theme.LocalAuraMonoFont

@Immutable
data class ProjectsSettingsCallbacks(
    val onBack: () -> Unit,
    val onRefresh: () -> Unit,
    val onToggleShowArchived: (Boolean) -> Unit,
    val onOpenNewProject: () -> Unit,
    val onEditProject: (ProjectSummary) -> Unit,
    val onTogglePin: (ProjectSummary) -> Unit,
    val onSetArchived: (projectId: String, archived: Boolean) -> Unit,
    val onDeleteProject: (projectId: String) -> Unit,
    val onOpenAddFolder: (projectId: String?) -> Unit,
    val onUpdateManagement: ((ProjectsManagementState) -> ProjectsManagementState) -> Unit,
    val onValidateFolderPath: (projectId: String) -> Unit,
    val onAddStationFolder: (projectId: String) -> Unit,
    val onAddNodeFolder: (projectId: String, deviceId: String, workspaceAlias: String, readOnly: Boolean) -> Unit,
    val onSetFolderPrimary: (projectId: String, folderId: String) -> Unit,
    val onToggleFolderReadOnly: (projectId: String, folder: ProjectFolderSummary) -> Unit,
    val onRenameFolder: (projectId: String, folderId: String, newAlias: String) -> Unit,
    val onRemoveFolder: (projectId: String, folderId: String) -> Unit,
    val onApproveNodeFolder: (deviceId: String, workspaceAlias: String) -> Unit,
    val onOpenPairNode: () -> Unit,
)

@OptIn(ExperimentalLayoutApi::class)
@Composable
fun ProjectsSettingsScreen(
    projects: List<ProjectSummary>,
    managementState: ProjectsManagementState,
    nodeTargets: List<NodeTargetItem>,
    callbacks: ProjectsSettingsCallbacks,
    modifier: Modifier = Modifier,
) {
    val c = LocalAuraColors.current
    val visibleProjects = remember(projects, managementState.showArchived) {
        if (managementState.showArchived) projects else projects.filter { !it.archived }
    }
    var deletingProject by remember { mutableStateOf<ProjectSummary?>(null) }
    var renamingFolder by remember { mutableStateOf<Pair<ProjectSummary, ProjectFolderSummary>?>(null) }
    var renameAliasDraft by remember { mutableStateOf("") }

    val addingProject = remember(managementState.addingFolderForProjectId, projects) {
        managementState.addingFolderForProjectId?.let { pid -> projects.firstOrNull { it.id == pid } }
    }

    Column(
        modifier = modifier
            .fillMaxSize()
            .background(c.bg)
            .navigationBarsPadding(),
    ) {
        AuraTopBar(
            title = "Projects",
            subtitle = "${projects.count { !it.archived }} active",
            onNavigateBack = callbacks.onBack,
            actions = {
                AuraIconAction(
                    icon = AuraIcons.Plus,
                    contentDescription = "New Project",
                    onClick = callbacks.onOpenNewProject,
                )
                AuraIconAction(
                    icon = AuraIcons.Retry,
                    contentDescription = "Refresh Projects",
                    onClick = callbacks.onRefresh,
                )
            },
        )

        LazyColumn(
            modifier = Modifier.fillMaxSize(),
            contentPadding = PaddingValues(AuraSpacing.Lg),
            verticalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
        ) {
            item(key = "controls") {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.SpaceBetween,
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    AuraPillChip(
                        label = if (managementState.showArchived) "Showing Archived" else "Include Archived",
                        selected = managementState.showArchived,
                        compact = true,
                        leadingIcon = AuraIcons.Archive,
                        onClick = { callbacks.onToggleShowArchived(!managementState.showArchived) },
                    )
                    AuraPillChip(
                        label = "New Project",
                        selected = true,
                        compact = true,
                        leadingIcon = AuraIcons.Plus,
                        onClick = callbacks.onOpenNewProject,
                    )
                }
            }

            if (!managementState.error.isNullOrBlank()) {
                item(key = "error") {
                    Box(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(AuraRadius.Md))
                            .background(c.dangerBg)
                            .border(1.dp, c.danger.copy(alpha = 0.4f), RoundedCornerShape(AuraRadius.Md))
                            .padding(AuraSpacing.Md),
                    ) {
                        Text(managementState.error, style = MaterialTheme.typography.bodySmall, color = c.danger)
                    }
                }
            }

            if (managementState.loading && visibleProjects.isEmpty()) {
                item(key = "loading") { HubLoadingSkeleton() }
            } else if (visibleProjects.isEmpty()) {
                item(key = "empty") {
                    Column(
                        modifier = Modifier.fillMaxWidth(),
                        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
                    ) {
                        HubEmptyState(
                            title = "No projects yet",
                            subtitle = "Create a project to group chats with standing instructions, defaults, and optional Station or Remote Node folders.",
                        )
                        AuraActionButton(
                            label = "New Project",
                            variant = AuraButtonVariant.Primary,
                            fullWidth = true,
                            leadingIcon = AuraIcons.Plus,
                            onClick = callbacks.onOpenNewProject,
                        )
                    }
                }
            } else {
                items(visibleProjects, key = { it.id }) { project ->
                    val busy = managementState.busyProjectId == project.id
                    ProjectManagementCard(
                        project = project,
                        busy = busy,
                        busyFolderId = managementState.busyFolderId,
                        onEdit = { callbacks.onEditProject(project) },
                        onTogglePin = { callbacks.onTogglePin(project) },
                        onToggleArchive = { callbacks.onSetArchived(project.id, !project.archived) },
                        onRequestDelete = { deletingProject = project },
                        onAddFolder = { callbacks.onOpenAddFolder(project.id) },
                        onSetFolderPrimary = { fid -> callbacks.onSetFolderPrimary(project.id, fid) },
                        onToggleFolderReadOnly = { folder -> callbacks.onToggleFolderReadOnly(project.id, folder) },
                        onRenameFolder = { folder ->
                            renamingFolder = project to folder
                            renameAliasDraft = folder.alias
                        },
                        onRemoveFolder = { fid -> callbacks.onRemoveFolder(project.id, fid) },
                    )
                }
            }
        }
    }

    deletingProject?.let { proj ->
        val sessionNote = if (proj.sessionCount > 0) {
            "All ${proj.sessionCount} conversation${if (proj.sessionCount == 1) "" else "s"} in \"${proj.name}\" will be safely moved to General with zero lost history."
        } else {
            "Any linked conversations are preserved and moved to General."
        }
        AuraConfirmSheet(
            visible = true,
            title = "Delete ${proj.name}?",
            message = "$sessionNote Attached folder bindings will be removed.",
            onDismiss = { deletingProject = null },
            confirmLabel = "Delete Project",
            confirmVariant = AuraButtonVariant.Destructive,
            onConfirm = {
                callbacks.onDeleteProject(proj.id)
                deletingProject = null
            },
        )
    }

    renamingFolder?.let { (proj, folder) ->
        AuraConfirmSheet(
            visible = true,
            title = "Rename Folder Alias",
            onDismiss = { renamingFolder = null },
            confirmLabel = "Save",
            confirmEnabled = renameAliasDraft.trim().isNotEmpty(),
            onConfirm = {
                val trimmed = renameAliasDraft.trim()
                if (trimmed.isNotEmpty()) {
                    callbacks.onRenameFolder(proj.id, folder.id, trimmed)
                }
                renamingFolder = null
            },
        ) {
            AuraTextField(
                value = renameAliasDraft,
                onValueChange = { renameAliasDraft = it.take(64) },
                label = "FOLDER ALIAS",
                placeholder = "code",
                singleLine = true,
            )
        }
    }

    AuraModalBottomSheet(
        visible = addingProject != null,
        onDismiss = { callbacks.onOpenAddFolder(null) },
    ) {
        val proj = addingProject
        if (proj != null) {
            AddFolderToProjectSheetContent(
                project = proj,
                managementState = managementState,
                nodeTargets = nodeTargets,
                onUpdateManagement = callbacks.onUpdateManagement,
                onValidateStationPath = { callbacks.onValidateFolderPath(proj.id) },
                onAddStationFolder = { callbacks.onAddStationFolder(proj.id) },
                onAddNodeFolder = { devId, alias, ro -> callbacks.onAddNodeFolder(proj.id, devId, alias, ro) },
                onApproveNodeFolder = callbacks.onApproveNodeFolder,
                onOpenPairNode = {
                    callbacks.onOpenAddFolder(null)
                    callbacks.onOpenPairNode()
                },
                onDismiss = { callbacks.onOpenAddFolder(null) },
            )
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun ProjectManagementCard(
    project: ProjectSummary,
    busy: Boolean,
    busyFolderId: String?,
    onEdit: () -> Unit,
    onTogglePin: () -> Unit,
    onToggleArchive: () -> Unit,
    onRequestDelete: () -> Unit,
    onAddFolder: () -> Unit,
    onSetFolderPrimary: (String) -> Unit,
    onToggleFolderReadOnly: (ProjectFolderSummary) -> Unit,
    onRenameFolder: (ProjectFolderSummary) -> Unit,
    onRemoveFolder: (String) -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    val accent = projectAccentColor(project.color, c.isDark) ?: c.ink

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Lg))
            .background(c.surface)
            .border(1.dp, if (project.archived) c.hairline else c.hairlineStrong, RoundedCornerShape(AuraRadius.Lg))
            .padding(14.dp),
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            Box(
                modifier = Modifier
                    .size(34.dp)
                    .clip(RoundedCornerShape(AuraRadius.Sm))
                    .background(c.surface2),
                contentAlignment = Alignment.Center,
            ) {
                Icon(
                    imageVector = projectIconVector(project.icon),
                    contentDescription = null,
                    tint = accent,
                    modifier = Modifier.size(AuraIconSize.Md),
                )
            }
            Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                    Text(
                        text = project.name.ifBlank { project.slug.ifBlank { "Project" } },
                        style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold),
                        color = c.ink,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                        modifier = Modifier.weight(1f, fill = false),
                    )
                    if (project.pinned) {
                        StatusChip(text = "Pinned", fg = c.ink2, bg = c.surface2)
                    }
                    if (project.archived) {
                        StatusChip(text = "Archived", fg = c.warn, bg = c.warnBg)
                    }
                }
                Text(
                    text = buildString {
                        val cleanSlug = project.slug.trim()
                        if (cleanSlug.isNotEmpty()) {
                            append(cleanSlug)
                            append(" · ")
                        }
                        append("${project.sessionCount} chat${if (project.sessionCount == 1) "" else "s"}")
                        project.hostBadgeLabel?.let {
                            append(" · ")
                            append(it)
                        }
                    },
                    fontFamily = mono,
                    fontSize = 11.sp,
                    color = c.ink3,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
        }

        if (project.instructions.isNotBlank()) {
            Text(
                text = project.instructions,
                style = MaterialTheme.typography.bodySmall,
                color = c.ink2,
                maxLines = 2,
                overflow = TextOverflow.Ellipsis,
            )
        }

        HorizontalDivider(color = c.hairline)

        Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Text(
                    text = "FOLDERS (${project.folders.size}/${ProjectSummary.MAX_FOLDERS_PER_PROJECT})",
                    style = MaterialTheme.typography.labelSmall,
                    color = c.ink3,
                )
                if (!project.archived && project.folders.size < ProjectSummary.MAX_FOLDERS_PER_PROJECT) {
                    AuraPillChip(
                        label = "Add Folder",
                        compact = true,
                        leadingIcon = AuraIcons.Plus,
                        enabled = !busy,
                        onClick = onAddFolder,
                    )
                }
            }
            if (project.folders.isEmpty()) {
                Text(
                    text = "Non-coding project (0 folders attached).",
                    style = MaterialTheme.typography.bodySmall,
                    color = c.ink3,
                )
            } else {
                project.folders.forEach { folder ->
                    val folderBusy = busy || busyFolderId == folder.id
                    Column(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(AuraRadius.Sm))
                            .background(c.bg)
                            .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Sm))
                            .padding(horizontal = 10.dp, vertical = 8.dp),
                        verticalArrangement = Arrangement.spacedBy(6.dp),
                    ) {
                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.SpaceBetween,
                        ) {
                            Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                                Row(
                                    verticalAlignment = Alignment.CenterVertically,
                                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                                ) {
                                    Text(
                                        text = folder.alias,
                                        style = MaterialTheme.typography.bodySmall.copy(fontWeight = FontWeight.SemiBold),
                                        color = c.ink,
                                    )
                                    if (folder.isPrimary) {
                                        StatusChip(text = "Primary", fg = c.ok, bg = c.surface2)
                                    }
                                    StatusChip(
                                        text = if (folder.readOnly) "Read-Only" else "Read-Write",
                                        fg = if (folder.readOnly) c.ink2 else c.warn,
                                        bg = c.surface2,
                                    )
                                }
                                Text(
                                    text = folder.displayLocationPath,
                                    fontFamily = mono,
                                    fontSize = 10.5.sp,
                                    color = c.ink3,
                                    maxLines = 1,
                                    overflow = TextOverflow.Ellipsis,
                                )
                            }
                        }
                        FlowRow(
                            horizontalArrangement = Arrangement.spacedBy(6.dp),
                            verticalArrangement = Arrangement.spacedBy(2.dp),
                        ) {
                            if (!folder.isPrimary && project.folders.size > 1) {
                                AuraPillChip(
                                    label = "Set Primary",
                                    compact = true,
                                    enabled = !folderBusy,
                                    onClick = { onSetFolderPrimary(folder.id) },
                                )
                            }
                            AuraPillChip(
                                label = if (folder.readOnly) {
                                    if (folder.isStation) "Enable RW (Biometric)" else "Enable RW"
                                } else {
                                    "Set RO"
                                },
                                compact = true,
                                enabled = !folderBusy,
                                leadingIcon = if (folder.readOnly && folder.isStation) AuraIcons.Lock else null,
                                onClick = { onToggleFolderReadOnly(folder) },
                            )
                            AuraPillChip(
                                label = "Rename",
                                compact = true,
                                enabled = !folderBusy,
                                onClick = { onRenameFolder(folder) },
                            )
                            AuraPillChip(
                                label = "Remove",
                                compact = true,
                                enabled = !folderBusy,
                                onClick = { onRemoveFolder(folder.id) },
                            )
                        }
                    }
                }
            }
        }

        FlowRow(
            horizontalArrangement = Arrangement.spacedBy(6.dp),
            verticalArrangement = Arrangement.spacedBy(2.dp),
        ) {
            AuraPillChip(
                label = if (project.pinned) "Unpin" else "Pin",
                compact = true,
                enabled = !busy,
                leadingIcon = AuraIcons.Pin,
                onClick = onTogglePin,
            )
            AuraPillChip(
                label = "Edit",
                compact = true,
                enabled = !busy,
                leadingIcon = AuraIcons.RenamePencil,
                onClick = onEdit,
            )
            AuraPillChip(
                label = if (project.archived) "Restore" else "Archive",
                compact = true,
                enabled = !busy,
                leadingIcon = AuraIcons.Archive,
                onClick = onToggleArchive,
            )
            AuraPillChip(
                label = "Delete",
                compact = true,
                enabled = !busy,
                accentColor = c.danger,
                selected = true,
                leadingIcon = AuraIcons.Trash,
                onClick = onRequestDelete,
            )
        }
    }
}

@Composable
private fun AddFolderToProjectSheetContent(
    project: ProjectSummary,
    managementState: ProjectsManagementState,
    nodeTargets: List<NodeTargetItem>,
    onUpdateManagement: ((ProjectsManagementState) -> ProjectsManagementState) -> Unit,
    onValidateStationPath: () -> Unit,
    onAddStationFolder: () -> Unit,
    onAddNodeFolder: (deviceId: String, workspaceAlias: String, readOnly: Boolean) -> Unit,
    onApproveNodeFolder: (deviceId: String, workspaceAlias: String) -> Unit,
    onOpenPairNode: () -> Unit,
    onDismiss: () -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    val lockedLocation = project.folders.firstOrNull()?.location?.lowercase()
    val lockedDeviceId = project.folders.firstOrNull { it.isNode }?.deviceId
    var selectedHost by remember(project.id, lockedLocation) {
        mutableStateOf(
            if (lockedLocation == ProjectFolderSummary.LOCATION_NODE) {
                ProjectFolderHostOption.NODE
            } else {
                ProjectFolderHostOption.STATION
            },
        )
    }

    Column(
        modifier = Modifier
            .fillMaxWidth()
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
                text = "Add Folder to ${project.name}",
                style = MaterialTheme.typography.titleMedium,
                color = c.ink,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.weight(1f),
            )
            AuraIconAction(
                icon = AuraIcons.Close,
                contentDescription = "Close add folder sheet",
                tint = c.ink2,
                iconSize = AuraIconSize.Md,
                onClick = onDismiss,
            )
        }

        AuraSegmentedControl(
            options = ProjectFolderHostOption.entries.map { AuraSegmentOption(it, it.label) },
            selected = selectedHost,
            enabled = lockedLocation == null,
            compact = true,
            onSelect = { selectedHost = it },
        )

        if (!managementState.error.isNullOrBlank()) {
            Box(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(AuraRadius.Md))
                    .background(c.dangerBg)
                    .padding(AuraSpacing.Md),
            ) {
                Text(managementState.error, style = MaterialTheme.typography.bodySmall, color = c.danger)
            }
        }

        if (selectedHost == ProjectFolderHostOption.STATION) {
            AuraTextField(
                value = managementState.folderPathInput,
                onValueChange = { v ->
                    onUpdateManagement {
                        it.copy(folderPathInput = v.take(1024), folderPathValidation = null, error = null)
                    }
                },
                label = "STATION DIRECTORY PATH",
                placeholder = "/srv/repos/docs",
                monospace = true,
                singleLine = true,
            )
            AuraTextField(
                value = managementState.folderAliasInput,
                onValueChange = { v -> onUpdateManagement { it.copy(folderAliasInput = v.take(64)) } },
                label = "FOLDER ALIAS (OPTIONAL)",
                placeholder = "docs",
                singleLine = true,
            )
            Row(
                modifier = Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.SpaceBetween,
            ) {
                Text("Mount Read-Only", style = MaterialTheme.typography.bodySmall, color = c.ink2)
                Switch(
                    checked = managementState.folderReadOnly,
                    onCheckedChange = { ro -> onUpdateManagement { it.copy(folderReadOnly = ro) } },
                )
            }
            val validation = managementState.folderPathValidation
            if (validation != null && validation.valid) {
                Box(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(AuraRadius.Sm))
                        .background(c.surface2)
                        .padding(10.dp),
                ) {
                    Text(
                        text = validation.canonicalPath ?: managementState.folderPathInput.trim(),
                        fontFamily = mono,
                        fontSize = 11.sp,
                        color = c.ok,
                    )
                }
            }
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                AuraActionButton(
                    label = if (managementState.validatingFolderPath) "Validating…" else "Validate",
                    variant = AuraButtonVariant.Secondary,
                    fullWidth = true,
                    enabled = managementState.folderPathInput.trim().isNotEmpty() && !managementState.validatingFolderPath,
                    onClick = onValidateStationPath,
                    modifier = Modifier.weight(1f),
                )
                AuraActionButton(
                    label = "Attach (Biometric)",
                    variant = AuraButtonVariant.Primary,
                    fullWidth = true,
                    enabled = validation?.valid == true && managementState.busyProjectId == null,
                    leadingIcon = AuraIcons.Lock,
                    onClick = onAddStationFolder,
                    modifier = Modifier.weight(1f),
                )
            }
        } else {
            val nodes = nodeTargets.filter { n ->
                n.isSelectableRemoteTarget && (lockedDeviceId == null || n.deviceId == lockedDeviceId)
            }
            if (nodes.isEmpty()) {
                Text(
                    text = "No eligible Remote Nodes paired.",
                    style = MaterialTheme.typography.bodySmall,
                    color = c.ink3,
                )
            } else {
                nodes.forEach { node ->
                    Column(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(AuraRadius.Md))
                            .background(c.surface)
                            .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Md))
                            .padding(10.dp),
                        verticalArrangement = Arrangement.spacedBy(6.dp),
                    ) {
                        Text(
                            text = node.displayName,
                            style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.SemiBold),
                            color = c.ink,
                        )
                        node.workspaces.forEach { ws ->
                            val alreadyAttached = project.folders.any {
                                it.deviceId == node.deviceId && it.workspaceAlias == ws.alias
                            }
                            Row(
                                modifier = Modifier.fillMaxWidth(),
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.SpaceBetween,
                            ) {
                                Column(modifier = Modifier.weight(1f)) {
                                    Text(
                                        text = ws.displayLabel + if (ws.readOnly) " (RO)" else "",
                                        style = MaterialTheme.typography.bodySmall,
                                        color = c.ink,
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
                                        label = if (alreadyAttached) "Attached" else "Attach",
                                        selected = alreadyAttached,
                                        enabled = !alreadyAttached && managementState.busyProjectId == null,
                                        compact = true,
                                        onClick = { onAddNodeFolder(node.deviceId, ws.alias, ws.readOnly) },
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
            AuraActionButton(
                label = "Pair Remote Node",
                variant = AuraButtonVariant.Secondary,
                fullWidth = true,
                leadingIcon = AuraIcons.Plus,
                onClick = onOpenPairNode,
            )
        }
    }
}
