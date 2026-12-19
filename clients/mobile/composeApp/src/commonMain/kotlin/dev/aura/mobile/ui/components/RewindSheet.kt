package dev.aura.mobile.ui.components

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.RewindSheetState
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.LocalAuraColors
import dev.aura.mobile.ui.theme.LocalAuraMonoFont

private val RewindModes = listOf(
    "both" to "Both",
    "chat" to "Chat only",
    "workspace" to "Workspace only",
)

@Composable
fun RewindSheetContent(
    sheet: RewindSheetState,
    onSelectCheckpoint: (String) -> Unit,
    onSelectMode: (String) -> Unit,
    onConfirmRewind: () -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .verticalScroll(rememberScrollState())
            .padding(start = 18.dp, end = 18.dp, top = 4.dp, bottom = 24.dp),
        verticalArrangement = Arrangement.spacedBy(14.dp),
    ) {
        Row(
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            Icon(AuraIcons.History, contentDescription = null, tint = c.ink, modifier = Modifier.size(18.dp))
            Text(
                text = "Rewind Checkpoint",
                style = MaterialTheme.typography.titleMedium.copy(fontWeight = FontWeight.SemiBold),
                color = c.ink,
            )
        }

        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            RewindModes.forEach { (mode, label) ->
                val selected = sheet.mode == mode
                Box(
                    modifier = Modifier
                        .weight(1f)
                        .heightIn(min = 48.dp)
                        .clip(RoundedCornerShape(AuraRadius.Md))
                        .background(if (selected) c.primaryBg else c.surface)
                        .border(1.dp, if (selected) c.primaryBg else c.hairline, RoundedCornerShape(AuraRadius.Md))
                        .clickable(role = Role.RadioButton) { onSelectMode(mode) }
                        .padding(horizontal = 8.dp),
                    contentAlignment = Alignment.Center,
                ) {
                    Text(
                        text = label,
                        style = MaterialTheme.typography.labelMedium.copy(
                            fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Medium,
                        ),
                        color = if (selected) c.primaryFg else c.ink2,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                }
            }
        }

        if (sheet.loading) {
            IndeterminateProgressBar(
                trackColor = c.surface2,
                fillColor = c.primaryBg,
                modifier = Modifier.fillMaxWidth().height(2.dp),
            )
        }

        sheet.error?.let { err ->
            Text(err, style = MaterialTheme.typography.bodySmall, color = c.danger)
        }

        if (!sheet.loading && sheet.checkpoints.isEmpty() && sheet.error == null) {
            Text(
                text = "No checkpoints available for this session yet.",
                style = MaterialTheme.typography.bodySmall,
                color = c.ink3,
            )
        } else {
            Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                sheet.checkpoints.forEach { cp ->
                    val selected = sheet.selectedCheckpointId == cp.id
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .heightIn(min = 56.dp)
                            .clip(RoundedCornerShape(AuraRadius.Md))
                            .background(if (selected) c.surface2 else c.surface)
                            .border(
                                1.dp,
                                if (selected) c.hairlineStrong else c.hairline,
                                RoundedCornerShape(AuraRadius.Md),
                            )
                            .clickable(role = Role.RadioButton) { onSelectCheckpoint(cp.id) }
                            .padding(horizontal = 12.dp, vertical = 10.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(10.dp),
                    ) {
                        Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                            Text(
                                text = cp.label.ifBlank { cp.kind.replace('_', ' ').replaceFirstChar { it.uppercase() } },
                                style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.Medium),
                                color = c.ink,
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis,
                            )
                            Text(
                                text = "${cp.kind} · ${cp.fileCount} files · ${cp.createdAt.take(19).replace('T', ' ')}",
                                style = MaterialTheme.typography.labelSmall.copy(
                                    fontFamily = mono,
                                    fontFeatureSettings = "tnum",
                                ),
                                color = c.ink3,
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis,
                            )
                        }
                        if (selected) {
                            Icon(AuraIcons.Check, contentDescription = null, tint = c.ink, modifier = Modifier.size(16.dp))
                        }
                    }
                }
            }
        }

        if (sheet.previewLoading) {
            IndeterminateProgressBar(
                trackColor = c.surface2,
                fillColor = c.primaryBg,
                modifier = Modifier.fillMaxWidth().height(2.dp),
            )
        }

        sheet.previewError?.let { err ->
            Text(err, style = MaterialTheme.typography.bodySmall, color = c.danger)
        }

        sheet.previewDiff?.let { diff ->
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(AuraRadius.Md))
                    .background(c.surface)
                    .border(1.dp, c.hairlineStrong, RoundedCornerShape(AuraRadius.Md))
                    .padding(12.dp),
                verticalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                Text(
                    text = "Workspace Diff Preview (${diff.totalChanges} changes)",
                    style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                    color = c.ink,
                )
                Row(horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                    Text("+${diff.added.size} added", style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono), color = c.ok)
                    Text("~${diff.modified.size} modified", style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono), color = c.warn)
                    Text("-${diff.deleted.size} deleted", style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono), color = c.danger)
                }
                if (diff.diffStat.isNotBlank()) {
                    Text(
                        text = diff.diffStat,
                        style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono),
                        color = c.ink2,
                    )
                }
            }
        }

        if (sheet.selectedCheckpointId != null) {
            HorizontalDivider(color = c.hairline)
            Box(
                modifier = Modifier
                    .fillMaxWidth()
                    .heightIn(min = 48.dp)
                    .clip(RoundedCornerShape(AuraRadius.Md))
                    .background(c.primaryBg)
                    .clickable(enabled = !sheet.previewLoading, role = Role.Button, onClick = onConfirmRewind)
                    .padding(horizontal = 16.dp, vertical = 12.dp),
                contentAlignment = Alignment.Center,
            ) {
                Text(
                    text = "Rewind with Biometrics",
                    style = MaterialTheme.typography.labelLarge.copy(fontWeight = FontWeight.SemiBold),
                    color = c.primaryFg,
                )
            }
        }
    }
}
