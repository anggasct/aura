package dev.aura.mobile.avatar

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
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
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
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import dev.aura.mobile.ui.components.AuraModalBottomSheet
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.LocalAuraColors

@OptIn(ExperimentalLayoutApi::class)
@Composable
fun AvatarCustomizeSheet(
    visible: Boolean,
    initialProfile: AvatarProfile,
    personaName: String,
    saving: Boolean = false,
    onDismiss: () -> Unit,
    onSave: (AvatarProfile) -> Unit,
) {
    val c = LocalAuraColors.current
    var draft by remember(initialProfile, visible) { mutableStateOf(initialProfile) }

    AuraModalBottomSheet(
        visible = visible,
        onDismiss = onDismiss,
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .verticalScroll(rememberScrollState())
                .padding(horizontal = 20.dp, vertical = 12.dp),
            verticalArrangement = Arrangement.spacedBy(16.dp),
        ) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.SpaceBetween,
            ) {
                Column(verticalArrangement = Arrangement.spacedBy(2.dp)) {
                    Text(
                        text = "Avatar Presence",
                        style = MaterialTheme.typography.titleMedium.copy(fontWeight = FontWeight.SemiBold),
                        color = c.ink,
                    )
                    Text(
                        text = personaName,
                        style = MaterialTheme.typography.bodySmall,
                        color = c.ink2,
                    )
                }
                AvatarCanvasView(
                    profile = draft,
                    presenceState = AvatarCognitiveState.LISTENING,
                    visemeWeights = AvatarVisemeWeights(rms = 0.35f, openJaw = 0.25f),
                    surface = AvatarSurface.TALK,
                    size = 64.dp,
                )
            }

            SectionLabel(text = "Preset")
            FlowRow(
                horizontalArrangement = Arrangement.spacedBy(8.dp),
                verticalArrangement = Arrangement.spacedBy(4.dp),
            ) {
                val selectablePresets = listOf(
                    AvatarPresetId.OBSIDIAN_ORB,
                    AvatarPresetId.CYAN_PRISM,
                    AvatarPresetId.TACTICAL_HALO,
                    AvatarPresetId.GEOMETRIC_GLYPH,
                    AvatarPresetId.MINIMAL_WAVEFORM,
                    AvatarPresetId.NONE,
                )
                selectablePresets.forEach { preset ->
                    AvatarPillOption(
                        label = preset.label,
                        selected = draft.presetId == preset,
                        onClick = {
                            val nextGeometry = if (preset == AvatarPresetId.NONE) {
                                AvatarPresetId.OBSIDIAN_ORB.wireValue
                            } else {
                                preset.wireValue
                            }
                            draft = draft.copy(
                                presetId = preset,
                                rigManifest = draft.rigManifest.copy(geometry = nextGeometry),
                            )
                        },
                    )
                }
            }

            SectionLabel(text = "Display Surface")
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                AvatarDisplayScope.entries.forEach { scope ->
                    Box(modifier = Modifier.weight(1f)) {
                        AvatarPillOption(
                            label = scope.label,
                            selected = draft.displayScope == scope,
                            fullWidth = true,
                            onClick = { draft = draft.copy(displayScope = scope) },
                        )
                    }
                }
            }

            SectionLabel(text = "Render Quality")
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                AvatarRenderQuality.entries.forEach { quality ->
                    Box(modifier = Modifier.weight(1f)) {
                        AvatarPillOption(
                            label = quality.label,
                            selected = draft.renderQuality == quality,
                            fullWidth = true,
                            onClick = { draft = draft.copy(renderQuality = quality) },
                        )
                    }
                }
            }

            SectionLabel(text = "Accent")
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                AvatarAccentToken.entries.forEach { token ->
                    val selected = draft.accentToken == token
                    Box(
                        modifier = Modifier
                            .size(48.dp)
                            .clip(CircleShape)
                            .clickable(role = Role.RadioButton) {
                                draft = draft.copy(
                                    accentToken = token,
                                    rigManifest = draft.rigManifest.copy(
                                        palette = AvatarPalette(
                                            core = formatColorHex(token.coreHex),
                                            shell = formatColorHex(token.shellHex),
                                            rim = formatColorHex(token.rimHex),
                                        ),
                                    ),
                                )
                            },
                        contentAlignment = Alignment.Center,
                    ) {
                        Box(
                            modifier = Modifier
                                .size(32.dp)
                                .clip(CircleShape)
                                .background(Color(token.coreHex))
                                .border(
                                    width = if (selected) 2.dp else 1.dp,
                                    color = if (selected) c.ink else c.hairlineStrong,
                                    shape = CircleShape,
                                ),
                        )
                    }
                }
            }

            Spacer(modifier = Modifier.height(4.dp))

            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(12.dp),
            ) {
                Box(
                    modifier = Modifier
                        .weight(1f)
                        .heightIn(min = 48.dp)
                        .clip(RoundedCornerShape(AuraRadius.Md))
                        .clickable(enabled = !saving, role = Role.Button, onClick = onDismiss),
                    contentAlignment = Alignment.Center,
                ) {
                    Box(
                        modifier = Modifier
                            .fillMaxWidth()
                            .height(44.dp)
                            .clip(RoundedCornerShape(AuraRadius.Md))
                            .border(1.dp, c.hairlineStrong, RoundedCornerShape(AuraRadius.Md)),
                        contentAlignment = Alignment.Center,
                    ) {
                        Text(
                            text = "Cancel",
                            style = MaterialTheme.typography.labelLarge,
                            color = c.ink,
                        )
                    }
                }
                Box(
                    modifier = Modifier
                        .weight(1f)
                        .heightIn(min = 48.dp)
                        .clip(RoundedCornerShape(AuraRadius.Md))
                        .clickable(enabled = !saving, role = Role.Button) { onSave(draft) },
                    contentAlignment = Alignment.Center,
                ) {
                    Box(
                        modifier = Modifier
                            .fillMaxWidth()
                            .height(44.dp)
                            .clip(RoundedCornerShape(AuraRadius.Md))
                            .background(c.primaryBg),
                        contentAlignment = Alignment.Center,
                    ) {
                        Text(
                            text = if (saving) "Saving…" else "Save Presence",
                            style = MaterialTheme.typography.labelLarge.copy(fontWeight = FontWeight.SemiBold),
                            color = c.primaryFg,
                        )
                    }
                }
            }

            Spacer(modifier = Modifier.height(8.dp))
        }
    }
}

@Composable
private fun SectionLabel(text: String) {
    val c = LocalAuraColors.current
    Text(
        text = text,
        style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
        color = c.ink2,
    )
}

@Composable
private fun AvatarPillOption(
    label: String,
    selected: Boolean,
    fullWidth: Boolean = false,
    onClick: () -> Unit,
) {
    val c = LocalAuraColors.current
    val outerModifier = if (fullWidth) {
        Modifier.fillMaxWidth().heightIn(min = 48.dp)
    } else {
        Modifier.heightIn(min = 48.dp)
    }
    Box(
        modifier = outerModifier.clickable(role = Role.RadioButton, onClick = onClick),
        contentAlignment = Alignment.Center,
    ) {
        val pillModifier = if (fullWidth) {
            Modifier.fillMaxWidth().height(34.dp)
        } else {
            Modifier.height(34.dp)
        }
        Box(
            modifier = pillModifier
                .clip(RoundedCornerShape(AuraRadius.Sm))
                .background(if (selected) c.primaryBg else c.surface2)
                .border(
                    width = 1.dp,
                    color = if (selected) c.primaryBg else c.hairline,
                    shape = RoundedCornerShape(AuraRadius.Sm),
                )
                .padding(horizontal = 12.dp),
            contentAlignment = Alignment.Center,
        ) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                Text(
                    text = label,
                    style = MaterialTheme.typography.labelMedium.copy(
                        fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Medium,
                    ),
                    color = if (selected) c.primaryFg else c.ink,
                    maxLines = 1,
                )
                Spacer(modifier = Modifier.width(0.dp))
            }
        }
    }
}

private fun formatColorHex(argb: Long): String {
    val rgb = argb and 0xFFFFFFL
    return "#" + rgb.toString(16).uppercase().padStart(6, '0')
}
