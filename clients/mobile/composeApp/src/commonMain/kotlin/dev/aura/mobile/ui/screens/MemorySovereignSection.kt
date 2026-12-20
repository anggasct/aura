package dev.aura.mobile.ui.screens

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.unit.dp
import dev.aura.mobile.protocol.MemoryGraphEntityItem
import dev.aura.mobile.protocol.MemoryPlaybookItem
import dev.aura.mobile.ui.components.AuraActionButton
import dev.aura.mobile.ui.components.AuraButtonVariant
import dev.aura.mobile.ui.components.AuraModalBottomSheet
import dev.aura.mobile.ui.components.AuraPillChip
import dev.aura.mobile.ui.components.AuraSegmentOption
import dev.aura.mobile.ui.components.AuraSegmentedControl
import dev.aura.mobile.ui.components.AuraTextField
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.MemorySovereignState
import dev.aura.mobile.ui.state.MemorySovereignSubTab
import dev.aura.mobile.ui.state.PlaybookStatusFilter
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.AuraSpacing
import dev.aura.mobile.ui.theme.LocalAuraColors
import dev.aura.mobile.ui.theme.LocalAuraMonoFont

internal const val ARCHIVE_FORGET_ENTITY_KIND = "entity"

internal val ARCHIVE_FORGET_MAINTENANCE_OPTIONS = listOf(
    AuraSegmentOption("memory_document", "Memory"),
    AuraSegmentOption("session", "Session"),
    AuraSegmentOption("profile_fact", "Profile"),
    AuraSegmentOption("playbook", "Playbook"),
)

@Composable
fun MemorySovereignSubTabBar(
    state: MemorySovereignState,
    onSelectSubTab: (MemorySovereignSubTab) -> Unit,
    modifier: Modifier = Modifier,
) {
    val options = buildList {
        add(AuraSegmentOption(MemorySovereignSubTab.SEARCH_PROFILE, MemorySovereignSubTab.SEARCH_PROFILE.label))
        if (state.graphAvailable) {
            add(AuraSegmentOption(MemorySovereignSubTab.GRAPH, MemorySovereignSubTab.GRAPH.label))
        }
        if (state.playbooksAvailable) {
            add(AuraSegmentOption(MemorySovereignSubTab.PLAYBOOKS, MemorySovereignSubTab.PLAYBOOKS.label))
        }
        if (state.archiveForgetAvailable) {
            add(AuraSegmentOption(MemorySovereignSubTab.MAINTENANCE, MemorySovereignSubTab.MAINTENANCE.label))
        }
    }
    if (options.size > 1) {
        AuraSegmentedControl(
            options = options,
            selected = state.activeSubTab,
            onSelect = onSelectSubTab,
            compact = true,
            modifier = modifier.padding(horizontal = AuraSpacing.Lg, vertical = AuraSpacing.Xs),
        )
    }
}

@Composable
fun MemoryGraphSubView(
    state: MemorySovereignState,
    onGraphQueryChange: (String) -> Unit,
    onSearchGraph: () -> Unit,
    onToggleIgnoreIdle: (Boolean) -> Unit,
    onConsolidateNow: () -> Unit,
    onRebuildGraph: () -> Unit,
    onCryptographicForget: (targetKind: String, targetId: String) -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current

    LazyColumn(
        modifier = Modifier.fillMaxSize(),
        contentPadding = PaddingValues(AuraSpacing.Lg),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
    ) {
        item(key = "graph_controls") {
            Column(verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm)) {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    AuraTextField(
                        value = state.graphQuery,
                        onValueChange = onGraphQueryChange,
                        placeholder = "Search entities & temporal relations…",
                        leadingIcon = AuraIcons.Search,
                        keyboardOptions = KeyboardOptions(imeAction = ImeAction.Search),
                        keyboardActions = KeyboardActions(onSearch = { onSearchGraph() }),
                        modifier = Modifier.weight(1f),
                    )
                    AuraActionButton(
                        label = if (state.graphSearching) "…" else "Search",
                        onClick = onSearchGraph,
                        variant = AuraButtonVariant.Primary,
                        compact = true,
                        enabled = !state.graphSearching,
                    )
                }
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    AuraActionButton(
                        label = if (state.consolidating) "Consolidating…" else "Consolidate Now",
                        onClick = onConsolidateNow,
                        variant = AuraButtonVariant.Secondary,
                        compact = true,
                        enabled = !state.consolidating,
                    )
                    AuraPillChip(
                        label = "Ignore idle",
                        selected = state.ignoreIdleOnConsolidate,
                        compact = true,
                        onClick = { onToggleIgnoreIdle(!state.ignoreIdleOnConsolidate) },
                    )
                    AuraActionButton(
                        label = "Rebuild Graph",
                        onClick = onRebuildGraph,
                        variant = AuraButtonVariant.Destructive,
                        compact = true,
                    )
                }
                state.lastConsolidateResult?.let { res ->
                    val paused = res.status.equals("budget_paused", ignoreCase = true)
                    Box(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(AuraRadius.Md))
                            .background(if (paused) c.warnBg else c.surface2)
                            .padding(AuraSpacing.Md),
                    ) {
                        Text(
                            text = if (paused) {
                                "Consolidation paused by budget (${res.documentsScanned} docs scanned)."
                            } else {
                                "Consolidated: ${res.documentsScanned} docs · ${res.entitiesUpserted} entities · ${res.relationsUpserted} relations"
                            },
                            style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono),
                            color = if (paused) c.warn else c.ink2,
                        )
                    }
                }
            }
        }

        if (state.graphEntities.isEmpty()) {
            item(key = "graph_empty") {
                Text("No entities match the current graph query.", style = MaterialTheme.typography.bodySmall, color = c.ink3)
            }
        } else {
            items(state.graphEntities, key = { it.id.ifBlank { it.name } }) { entity ->
                GraphEntityCard(
                    entity = entity,
                    canCryptoForget = state.archiveForgetAvailable,
                    onCryptoForget = { onCryptographicForget(ARCHIVE_FORGET_ENTITY_KIND, entity.id) },
                )
            }
        }
    }
}

@Composable
private fun GraphEntityCard(
    entity: MemoryGraphEntityItem,
    canCryptoForget: Boolean,
    onCryptoForget: () -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    var showSuperseded by remember { mutableStateOf(false) }
    val activeRelations = entity.relations.filter { it.supersededBy.isBlank() }
    val supersededRelations = entity.relations.filter { it.supersededBy.isNotBlank() }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Lg))
            .background(c.surface)
            .border(1.dp, if (entity.tainted) c.warn.copy(alpha = 0.55f) else c.hairline, RoundedCornerShape(AuraRadius.Lg))
            .padding(AuraSpacing.Md),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Xs),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Column(modifier = Modifier.weight(1f)) {
                Text(entity.name, style = MaterialTheme.typography.titleSmall, color = c.ink)
                Text(
                    text = entity.kind.ifBlank { "entity" },
                    style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono),
                    color = c.ink3,
                )
            }
            if (entity.tainted) {
                Box(
                    modifier = Modifier
                        .clip(CircleShape)
                        .background(c.warnBg)
                        .padding(horizontal = 8.dp, vertical = 2.dp),
                ) {
                    Text("Tainted", style = MaterialTheme.typography.labelSmall, color = c.warn)
                }
            }
        }
        if (entity.summary.isNotBlank()) {
            Text(entity.summary, style = MaterialTheme.typography.bodySmall, color = c.ink2)
        }
        activeRelations.forEach { rel ->
            Text(
                text = "${rel.subject} → ${rel.predicate} → ${rel.objectName} (${(rel.confidence * 100).toInt()}%)",
                style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono),
                color = if (rel.tainted) c.warn else c.ink2,
            )
            if (rel.validFrom.isNotBlank() || rel.validUntil.isNotBlank()) {
                Text(
                    text = "Valid: ${rel.validFrom.ifBlank { "…" }} .. ${rel.validUntil.ifBlank { "present" }}",
                    style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono),
                    color = c.ink3,
                )
            }
        }
        if (supersededRelations.isNotEmpty()) {
            AuraPillChip(
                label = if (showSuperseded) "Hide history (${supersededRelations.size})" else "Superseded (${supersededRelations.size})",
                selected = showSuperseded,
                compact = true,
                onClick = { showSuperseded = !showSuperseded },
            )
            if (showSuperseded) {
                supersededRelations.forEach { rel ->
                    Text(
                        text = "[Superseded] ${rel.subject} → ${rel.predicate} → ${rel.objectName}",
                        style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono),
                        color = c.ink3,
                    )
                }
            }
        }
        if (canCryptoForget && entity.id.isNotBlank()) {
            AuraActionButton(
                label = "Cryptographic Forget",
                onClick = onCryptoForget,
                variant = AuraButtonVariant.Destructive,
                dense = true,
                leadingIcon = AuraIcons.Trash,
            )
        }
    }
}

@Composable
fun MemoryPlaybooksSubView(
    state: MemorySovereignState,
    onSelectFilter: (PlaybookStatusFilter) -> Unit,
    onInspectPlaybook: (MemoryPlaybookItem) -> Unit,
    onDismissPlaybook: () -> Unit,
    onApprovePlaybook: (String) -> Unit,
    onRetirePlaybook: (String) -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current

    Column(modifier = Modifier.fillMaxSize()) {
        AuraSegmentedControl(
            options = PlaybookStatusFilter.entries.map { AuraSegmentOption(it, it.label) },
            selected = state.playbookFilter,
            onSelect = onSelectFilter,
            compact = true,
            modifier = Modifier.padding(horizontal = AuraSpacing.Lg, vertical = AuraSpacing.Xs),
        )
        LazyColumn(
            modifier = Modifier.fillMaxSize(),
            contentPadding = PaddingValues(AuraSpacing.Lg),
            verticalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
        ) {
            val filtered = state.playbooks.filter {
                it.status.equals(state.playbookFilter.wireValue, ignoreCase = true)
            }
            if (filtered.isEmpty()) {
                item(key = "pb_empty") {
                    Text("No ${state.playbookFilter.label.lowercase()} procedural playbooks.", style = MaterialTheme.typography.bodySmall, color = c.ink3)
                }
            } else {
                items(filtered, key = { it.id }) { pb ->
                    Column(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(AuraRadius.Lg))
                            .background(c.surface)
                            .border(1.dp, if (pb.tainted) c.warn else c.hairline, RoundedCornerShape(AuraRadius.Lg))
                            .clickable(role = Role.Button) { onInspectPlaybook(pb) }
                            .padding(AuraSpacing.Md),
                        verticalArrangement = Arrangement.spacedBy(4.dp),
                    ) {
                        Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.SpaceBetween) {
                            Text(pb.title, style = MaterialTheme.typography.titleSmall, color = c.ink, modifier = Modifier.weight(1f))
                            if (pb.tainted) {
                                Text("Tainted", style = MaterialTheme.typography.labelSmall, color = c.warn)
                            }
                        }
                        Text(
                            text = "Trigger: ${pb.triggerPattern.ifBlank { "—" }} · ${pb.steps.size} steps · ${pb.sourceSessionCount} sessions",
                            style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono),
                            color = c.ink3,
                        )
                    }
                }
            }
        }
    }

    val inspecting = state.inspectingPlaybook
    AuraModalBottomSheet(
        visible = inspecting != null,
        onDismiss = onDismissPlaybook,
    ) {
        if (inspecting != null) {
            val canApprove = !inspecting.tainted &&
                (inspecting.status == "quarantined" || inspecting.status == "verified")
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(horizontal = AuraSpacing.Xl)
                    .padding(bottom = AuraSpacing.Xl)
                    .navigationBarsPadding(),
                verticalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
            ) {
                Text(inspecting.title, style = MaterialTheme.typography.titleMedium, color = c.ink)
                if (inspecting.tainted) {
                    Text(
                        text = "This playbook is marked tainted and cannot be approved for automated reuse.",
                        style = MaterialTheme.typography.bodySmall,
                        color = c.warn,
                    )
                }
                Text(
                    text = "Trigger: ${inspecting.triggerPattern.ifBlank { "—" }}\nSources: ${inspecting.sourceSessionCount} sessions · Benchmark: ${inspecting.benchmarkRunId.ifBlank { "none" }}",
                    style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono),
                    color = c.ink2,
                )
                if (inspecting.steps.isEmpty()) {
                    Text("No procedural steps recorded.", style = MaterialTheme.typography.bodySmall, color = c.ink3)
                } else {
                    inspecting.steps.forEachIndexed { idx, step ->
                        Text("${idx + 1}. $step", style = MaterialTheme.typography.bodySmall, color = c.ink)
                    }
                }
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
                ) {
                    if (inspecting.status == "active") {
                        AuraActionButton(
                            label = "Retire Playbook",
                            onClick = { onRetirePlaybook(inspecting.id) },
                            variant = AuraButtonVariant.Destructive,
                            fullWidth = true,
                            modifier = Modifier.weight(1f),
                        )
                    } else {
                        AuraActionButton(
                            label = "Approve Playbook",
                            onClick = { onApprovePlaybook(inspecting.id) },
                            variant = AuraButtonVariant.Primary,
                            fullWidth = true,
                            enabled = canApprove,
                            modifier = Modifier.weight(1f),
                        )
                    }
                    AuraActionButton(
                        label = "Close",
                        onClick = onDismissPlaybook,
                        variant = AuraButtonVariant.Secondary,
                        fullWidth = true,
                        modifier = Modifier.weight(1f),
                    )
                }
            }
        }
    }
}

@Composable
fun MemoryVaultMaintenanceSubView(
    state: MemorySovereignState,
    onCryptographicForget: (targetKind: String, targetId: String) -> Unit,
    onRebuildDerivedIndices: () -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    var targetKind by remember { mutableStateOf("memory_document") }
    var targetId by remember { mutableStateOf("") }

    LazyColumn(
        modifier = Modifier.fillMaxSize(),
        contentPadding = PaddingValues(AuraSpacing.Lg),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
    ) {
        item(key = "crypto_forget_card") {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(AuraRadius.Lg))
                    .background(c.surface)
                    .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Lg))
                    .padding(AuraSpacing.Lg),
                verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
            ) {
                Text("Cryptographic Forgetting (Tombstone)", style = MaterialTheme.typography.titleSmall, color = c.ink)
                Text(
                    text = "Irreversibly purges target records and records a signed anti-resurrection tombstone receipt. Previews exact cascade before biometric sign-off.",
                    style = MaterialTheme.typography.bodySmall,
                    color = c.ink2,
                )
                AuraSegmentedControl(
                    options = ARCHIVE_FORGET_MAINTENANCE_OPTIONS,
                    selected = targetKind,
                    onSelect = { targetKind = it },
                    compact = true,
                )
                AuraTextField(
                    value = targetId,
                    onValueChange = { targetId = it },
                    label = "Target ID",
                    placeholder = "Enter record ID to forget…",
                    monospace = true,
                )
                AuraActionButton(
                    label = "Preview Cascade & Forget",
                    onClick = { onCryptographicForget(targetKind, targetId.trim()) },
                    variant = AuraButtonVariant.Destructive,
                    fullWidth = true,
                    enabled = targetId.isNotBlank(),
                    leadingIcon = AuraIcons.Trash,
                )
                state.lastTombstoneReceipt?.let { rec ->
                    Box(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(AuraRadius.Md))
                            .background(c.ok.copy(alpha = 0.14f))
                            .padding(AuraSpacing.Md),
                    ) {
                        Text(
                            text = "Tombstone #${rec.seq} (${rec.sigAlg})\nSHA-256: ${rec.entrySha256}",
                            style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono),
                            color = c.ok,
                        )
                    }
                }
            }
        }

        item(key = "rebuild_indices_card") {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(AuraRadius.Lg))
                    .background(c.surface)
                    .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Lg))
                    .padding(AuraSpacing.Lg),
                verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
            ) {
                Text("Derived Index Maintenance", style = MaterialTheme.typography.titleSmall, color = c.ink)
                Text(
                    text = "Rebuilds FTS/vector/graph indices from canonical memory documents without losing owner-approved playbooks.",
                    style = MaterialTheme.typography.bodySmall,
                    color = c.ink2,
                )
                AuraActionButton(
                    label = if (state.rebuildIndicesBusy) "Rebuilding…" else "Rebuild Derived Indices",
                    onClick = onRebuildDerivedIndices,
                    variant = AuraButtonVariant.Secondary,
                    fullWidth = true,
                    enabled = !state.rebuildIndicesBusy,
                )
                state.rebuildIndicesStatus?.let { status ->
                    Text(status, style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono), color = c.ink2)
                }
            }
        }
    }
}
