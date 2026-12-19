package dev.aura.mobile.ui.components

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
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
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.OperationConfirmSheetState
import dev.aura.mobile.ui.state.OperationDetailSheetState
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.LocalAuraColors
import dev.aura.mobile.ui.theme.LocalAuraMonoFont

@Composable
fun OperationConfirmSheet(
    sheet: OperationConfirmSheetState?,
    onConfirm: () -> Unit,
    onDismiss: () -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    var showSecurityDetails by remember(sheet?.operationId) { mutableStateOf(false) }

    AuraModalBottomSheet(
        visible = sheet != null,
        onDismiss = onDismiss,
    ) {
        val state = sheet ?: return@AuraModalBottomSheet
        val preview = state.preview
        val isDestructive = preview?.risk == "destructive"
        val isTrustGrant = preview?.risk == "trust_grant"
        val riskLabel = when {
            isDestructive -> "Destructive action"
            isTrustGrant -> "Permission grant"
            preview?.unlockRequired == true -> "Biometric confirmation"
            else -> "Preview & confirm"
        }
        val riskColor = when {
            isDestructive -> c.danger
            isTrustGrant -> c.warn
            else -> c.ink2
        }
        val riskBg = when {
            isDestructive -> c.dangerBg
            isTrustGrant -> c.warnBg
            else -> c.surface2
        }

        Column(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 20.dp)
                .padding(bottom = 24.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.SpaceBetween,
            ) {
                Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(3.dp)) {
                    Text(
                        text = state.title.ifBlank { state.operationId },
                        style = MaterialTheme.typography.titleMedium,
                        color = c.ink,
                    )
                    if (!preview?.summary.isNullOrBlank()) {
                        Text(
                            text = preview?.summary.orEmpty(),
                            style = MaterialTheme.typography.bodySmall,
                            color = c.ink2,
                        )
                    }
                }
                Row(
                    modifier = Modifier
                        .clip(RoundedCornerShape(99.dp))
                        .background(riskBg)
                        .border(1.dp, riskColor.copy(alpha = 0.35f), RoundedCornerShape(99.dp))
                        .padding(horizontal = 10.dp, vertical = 5.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(5.dp),
                ) {
                    Icon(
                        imageVector = if (preview?.unlockRequired == true) AuraIcons.Lock else AuraIcons.Shield,
                        contentDescription = null,
                        tint = riskColor,
                        modifier = Modifier.size(13.dp),
                    )
                    Text(
                        text = riskLabel,
                        style = MaterialTheme.typography.labelSmall.copy(fontWeight = FontWeight.SemiBold),
                        color = riskColor,
                    )
                }
            }

            if (!state.staleWarning.isNullOrBlank()) {
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(AuraRadius.Md))
                        .background(c.warnBg)
                        .border(1.dp, c.warn.copy(alpha = 0.45f), RoundedCornerShape(AuraRadius.Md))
                        .padding(horizontal = 12.dp, vertical = 10.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    Icon(AuraIcons.AlertTriangle, contentDescription = null, tint = c.warn, modifier = Modifier.size(16.dp))
                    Text(
                        text = state.staleWarning,
                        style = MaterialTheme.typography.bodySmall,
                        color = c.ink,
                    )
                }
            }

            if (!state.error.isNullOrBlank()) {
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(AuraRadius.Md))
                        .background(c.dangerBg)
                        .border(1.dp, c.danger.copy(alpha = 0.45f), RoundedCornerShape(AuraRadius.Md))
                        .padding(horizontal = 12.dp, vertical = 10.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    Icon(AuraIcons.AlertTriangle, contentDescription = null, tint = c.danger, modifier = Modifier.size(16.dp))
                    Text(
                        text = state.error,
                        style = MaterialTheme.typography.bodySmall,
                        color = c.ink,
                    )
                }
            }

            if (state.loadingPreview) {
                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(AuraRadius.Md))
                        .background(c.surface)
                        .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Md))
                        .padding(14.dp),
                    verticalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    Box(modifier = Modifier.fillMaxWidth(0.75f).height(12.dp).clip(RoundedCornerShape(6.dp)).background(c.surface2))
                    Box(modifier = Modifier.fillMaxWidth(0.92f).height(12.dp).clip(RoundedCornerShape(6.dp)).background(c.surface2))
                    Box(modifier = Modifier.fillMaxWidth(0.6f).height(12.dp).clip(RoundedCornerShape(6.dp)).background(c.surface2))
                }
            } else if (preview != null) {
                SelectionContainer {
                    Column(
                        modifier = Modifier
                            .fillMaxWidth()
                            .heightIn(min = 64.dp, max = 260.dp)
                            .clip(RoundedCornerShape(AuraRadius.Md))
                            .background(c.surface)
                            .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Md))
                            .verticalScroll(rememberScrollState())
                            .padding(12.dp),
                        verticalArrangement = Arrangement.spacedBy(4.dp),
                    ) {
                        val lines = preview.lines.ifEmpty { listOf("Ready to execute ${preview.operationId}.") }
                        for (line in lines) {
                            Text(
                                text = line,
                                style = MaterialTheme.typography.bodySmall.copy(
                                    fontFamily = mono,
                                    fontSize = 12.5.sp,
                                    lineHeight = 18.sp,
                                ),
                                color = c.ink,
                            )
                        }
                    }
                }

                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(AuraRadius.Md))
                        .background(c.surface)
                        .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Md)),
                ) {
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .heightIn(min = 48.dp)
                            .clickable(role = Role.Button) { showSecurityDetails = !showSecurityDetails }
                            .padding(horizontal = 12.dp, vertical = 10.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.SpaceBetween,
                    ) {
                        Text(
                            text = "Security details",
                            style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.Medium),
                            color = c.ink2,
                        )
                        Icon(
                            imageVector = if (showSecurityDetails) AuraIcons.ChevronUp else AuraIcons.ChevronDown,
                            contentDescription = if (showSecurityDetails) "Hide details" else "Show details",
                            tint = c.ink3,
                            modifier = Modifier.size(16.dp),
                        )
                    }
                    AnimatedVisibility(visible = showSecurityDetails) {
                        Column(
                            modifier = Modifier
                                .fillMaxWidth()
                                .padding(horizontal = 12.dp)
                                .padding(bottom = 12.dp),
                            verticalArrangement = Arrangement.spacedBy(6.dp),
                        ) {
                            HorizontalDivider(color = c.hairline)
                            SecurityDetailRow(label = "Operation", value = preview.operationId)
                            SecurityDetailRow(label = "Request digest", value = preview.requestDigest)
                            SecurityDetailRow(label = "Preview digest", value = preview.previewDigest)
                        }
                    }
                }
            }

            Spacer(modifier = Modifier.height(2.dp))

            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                Box(
                    modifier = Modifier
                        .weight(1f)
                        .heightIn(min = 48.dp)
                        .clip(RoundedCornerShape(AuraRadius.Md))
                        .background(c.surface2)
                        .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Md))
                        .clickable(enabled = !state.submitting, role = Role.Button, onClick = onDismiss)
                        .padding(horizontal = 14.dp, vertical = 12.dp),
                    contentAlignment = Alignment.Center,
                ) {
                    Text(
                        text = "Cancel",
                        style = MaterialTheme.typography.labelLarge,
                        color = c.ink,
                    )
                }

                val canConfirm = preview != null && !preview.empty && !state.loadingPreview && !state.submitting
                val ctaBg = when {
                    !canConfirm -> c.surface2
                    isDestructive -> c.danger
                    else -> c.primaryBg
                }
                val ctaFg = when {
                    !canConfirm -> c.ink3
                    isDestructive -> c.bg
                    else -> c.primaryFg
                }
                val ctaLabel = when {
                    state.submitting -> "Verifying…"
                    preview?.empty == true -> "Nothing to apply"
                    preview?.unlockRequired == true -> "Confirm with Biometrics"
                    else -> "Confirm"
                }

                Row(
                    modifier = Modifier
                        .weight(1.6f)
                        .heightIn(min = 48.dp)
                        .clip(RoundedCornerShape(AuraRadius.Md))
                        .background(ctaBg)
                        .clickable(enabled = canConfirm, role = Role.Button, onClick = onConfirm)
                        .padding(horizontal = 14.dp, vertical = 12.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(8.dp, Alignment.CenterHorizontally),
                ) {
                    if (preview?.unlockRequired == true && !state.submitting) {
                        Icon(AuraIcons.Lock, contentDescription = null, tint = ctaFg, modifier = Modifier.size(16.dp))
                    }
                    Text(
                        text = ctaLabel,
                        style = MaterialTheme.typography.labelLarge.copy(fontWeight = FontWeight.SemiBold),
                        color = ctaFg,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                }
            }
        }
    }
}

@Composable
private fun SecurityDetailRow(label: String, value: String) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    Column(verticalArrangement = Arrangement.spacedBy(2.dp)) {
        Text(text = label, style = MaterialTheme.typography.labelSmall, color = c.ink3)
        SelectionContainer {
            Text(
                text = value.ifBlank { "—" },
                style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono, fontSize = 11.sp),
                color = c.ink2,
            )
        }
    }
}

@Composable
fun OperationDetailSheet(
    sheet: OperationDetailSheetState?,
    onCopy: (String) -> Unit,
    onDismiss: () -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current

    AuraModalBottomSheet(
        visible = sheet != null,
        onDismiss = onDismiss,
    ) {
        val state = sheet ?: return@AuraModalBottomSheet
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 20.dp)
                .padding(bottom = 24.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.SpaceBetween,
            ) {
                Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                    Text(text = state.title, style = MaterialTheme.typography.titleMedium, color = c.ink)
                    if (state.subtitle.isNotBlank()) {
                        Text(
                            text = state.subtitle,
                            style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono),
                            color = c.ink3,
                        )
                    }
                }
                if (!state.loading && state.lines.isNotEmpty()) {
                    Row(
                        modifier = Modifier
                            .heightIn(min = 48.dp)
                            .clip(RoundedCornerShape(AuraRadius.Md))
                            .clickable(role = Role.Button) { onCopy(state.lines.joinToString("\n")) }
                            .padding(horizontal = 10.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(5.dp),
                    ) {
                        Icon(AuraIcons.Copy, contentDescription = "Copy details", tint = c.ink2, modifier = Modifier.size(15.dp))
                        Text("Copy", style = MaterialTheme.typography.labelMedium, color = c.ink2)
                    }
                }
            }

            if (state.untrusted) {
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(AuraRadius.Sm))
                        .background(c.warnBg)
                        .border(1.dp, c.warn.copy(alpha = 0.35f), RoundedCornerShape(AuraRadius.Sm))
                        .padding(horizontal = 10.dp, vertical = 7.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                    Icon(AuraIcons.AlertTriangle, contentDescription = null, tint = c.warn, modifier = Modifier.size(14.dp))
                    Text(
                        text = "Untrusted external content — rendered as plain text",
                        style = MaterialTheme.typography.labelSmall,
                        color = c.ink2,
                    )
                }
            }

            if (state.loading) {
                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(AuraRadius.Md))
                        .background(c.surface)
                        .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Md))
                        .padding(14.dp),
                    verticalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    Box(modifier = Modifier.fillMaxWidth(0.8f).height(12.dp).clip(RoundedCornerShape(6.dp)).background(c.surface2))
                    Box(modifier = Modifier.fillMaxWidth(0.95f).height(12.dp).clip(RoundedCornerShape(6.dp)).background(c.surface2))
                    Box(modifier = Modifier.fillMaxWidth(0.65f).height(12.dp).clip(RoundedCornerShape(6.dp)).background(c.surface2))
                }
            } else {
                SelectionContainer {
                    Column(
                        modifier = Modifier
                            .fillMaxWidth()
                            .heightIn(min = 80.dp, max = 360.dp)
                            .clip(RoundedCornerShape(AuraRadius.Md))
                            .background(c.surface)
                            .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Md))
                            .verticalScroll(rememberScrollState())
                            .padding(12.dp),
                        verticalArrangement = Arrangement.spacedBy(4.dp),
                    ) {
                        for (line in state.lines) {
                            Text(
                                text = line,
                                style = MaterialTheme.typography.bodySmall.copy(
                                    fontFamily = mono,
                                    fontSize = 12.5.sp,
                                    lineHeight = 18.sp,
                                ),
                                color = c.ink,
                            )
                        }
                    }
                }
            }
        }
    }
}
