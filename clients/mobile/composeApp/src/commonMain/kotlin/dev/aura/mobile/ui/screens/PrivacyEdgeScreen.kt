package dev.aura.mobile.ui.screens

import androidx.compose.foundation.background
import androidx.compose.foundation.border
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
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.unit.dp
import dev.aura.mobile.ui.components.AuraActionButton
import dev.aura.mobile.ui.components.AuraButtonVariant
import dev.aura.mobile.ui.components.AuraIconAction
import dev.aura.mobile.ui.components.AuraTextField
import dev.aura.mobile.ui.components.AuraTopBar
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.PrivacyEdgeState
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.AuraSpacing
import dev.aura.mobile.ui.theme.LocalAuraColors
import dev.aura.mobile.ui.theme.LocalAuraMonoFont

@Composable
fun PrivacyEdgeScreen(
    state: PrivacyEdgeState,
    onBack: () -> Unit,
    onRefresh: () -> Unit,
    onRunScrubTest: (sampleText: String) -> Unit,
    onClearScrubTest: () -> Unit,
    onActivateSlmModel: (modelId: String) -> Unit,
    onDeactivateSlm: () -> Unit,
    onDeleteSlmModel: (modelId: String) -> Unit,
    onRunOfflineAdvisoryTest: (prompt: String) -> Unit,
    modifier: Modifier = Modifier,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    var sampleText by remember { mutableStateOf("") }
    var offlinePrompt by remember { mutableStateOf("") }

    DisposableEffect(Unit) {
        onDispose {
            sampleText = ""
            onClearScrubTest()
        }
    }

    Column(
        modifier = modifier
            .fillMaxSize()
            .background(c.bg)
            .navigationBarsPadding(),
    ) {
        AuraTopBar(
            title = "Privacy & Edge AI",
            subtitle = if (state.status.egressScrubEnabled) "Egress PII scrub active" else "Hybrid privacy",
            onNavigateBack = onBack,
            actions = {
                AuraIconAction(
                    icon = AuraIcons.Retry,
                    contentDescription = "Refresh",
                    onClick = onRefresh,
                )
            },
        )

        LazyColumn(
            modifier = Modifier.fillMaxSize(),
            contentPadding = PaddingValues(AuraSpacing.Lg),
            verticalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
        ) {
            if (!state.error.isNullOrBlank()) {
                item(key = "privacy_error") {
                    Box(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(AuraRadius.Lg))
                            .background(c.dangerBg)
                            .border(1.dp, c.danger.copy(alpha = 0.5f), RoundedCornerShape(AuraRadius.Lg))
                            .padding(AuraSpacing.Md),
                    ) {
                        Text(
                            text = state.error,
                            style = MaterialTheme.typography.bodySmall,
                            color = c.danger,
                        )
                    }
                }
            }

            item(key = "privacy_overview") {
                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(AuraRadius.Lg))
                        .background(c.surface)
                        .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Lg))
                        .padding(AuraSpacing.Lg),
                    verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
                ) {
                    Text("Pre-Egress PII Scrubbing", style = MaterialTheme.typography.titleSmall, color = c.ink)
                    val routeLabel = state.status.localModelName.ifBlank { "edge" }
                    Text(
                        text = "Local egress model: ${if (state.status.localModelHealthy) "Healthy ($routeLabel)" else if (state.status.localModelName.isNotBlank()) "Unavailable ($routeLabel)" else "Unavailable"}",
                        style = MaterialTheme.typography.bodySmall,
                        color = if (state.status.localModelHealthy) c.ok else c.ink3,
                    )
                    Text(
                        text = "Scrubbed replacements (aggregate): ${state.status.scrubbedReplacementsTotal}${if (state.status.localNerEnabled) " · Local NER ON" else ""}",
                        style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono),
                        color = c.ink2,
                    )
                    state.status.personas.forEach { persona ->
                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            horizontalArrangement = Arrangement.SpaceBetween,
                        ) {
                            Text(persona.personaId, style = MaterialTheme.typography.bodySmall, color = c.ink)
                            Box(
                                modifier = Modifier
                                    .clip(CircleShape)
                                    .background(c.surface2)
                                    .padding(horizontal = 8.dp, vertical = 2.dp),
                            ) {
                                Text(
                                    text = formatPrivacyModeBadge(persona.effectiveMode),
                                    style = MaterialTheme.typography.labelSmall,
                                    color = c.ink2,
                                )
                            }
                        }
                    }
                    if (state.status.egressZones.isNotEmpty()) {
                        Text("Model Egress Zones", style = MaterialTheme.typography.labelMedium, color = c.ink2)
                        state.status.egressZones.entries.forEach { (modelName, zone) ->
                            Row(
                                modifier = Modifier.fillMaxWidth(),
                                horizontalArrangement = Arrangement.SpaceBetween,
                            ) {
                                Text(modelName, style = MaterialTheme.typography.bodySmall.copy(fontFamily = mono), color = c.ink)
                                Box(
                                    modifier = Modifier
                                        .clip(CircleShape)
                                        .background(c.surface2)
                                        .padding(horizontal = 8.dp, vertical = 2.dp),
                                ) {
                                    Text(
                                        text = if (zone.equals("local", ignoreCase = true)) "Local" else "Cloud",
                                        style = MaterialTheme.typography.labelSmall,
                                        color = if (zone.equals("local", ignoreCase = true)) c.ok else c.ink2,
                                    )
                                }
                            }
                        }
                    }
                }
            }

            item(key = "scrub_tester") {
                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(AuraRadius.Lg))
                        .background(c.surface)
                        .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Lg))
                        .padding(AuraSpacing.Lg),
                    verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
                ) {
                    Text("Interactive PII Scrub Tester", style = MaterialTheme.typography.titleSmall, color = c.ink)
                    Text(
                        text = "Ephemeral diagnostic only. Input and output are never written to local storage or logs.",
                        style = MaterialTheme.typography.bodySmall,
                        color = c.ink3,
                    )
                    AuraTextField(
                        value = sampleText,
                        onValueChange = { sampleText = it },
                        placeholder = "Enter sample text with email or phone…",
                        singleLine = false,
                        minLines = 2,
                    )
                    AuraActionButton(
                        label = if (state.testingScrub) "Testing…" else "Test Scrub",
                        onClick = { onRunScrubTest(sampleText) },
                        variant = AuraButtonVariant.Secondary,
                        fullWidth = true,
                        enabled = sampleText.isNotBlank() && !state.testingScrub,
                    )
                    state.lastScrubResult?.let { res ->
                        Box(
                            modifier = Modifier
                                .fillMaxWidth()
                                .clip(RoundedCornerShape(AuraRadius.Md))
                                .background(c.surface2)
                                .padding(AuraSpacing.Md),
                        ) {
                            Text(
                                text = "${res.scrubbedText}\n(${res.replacementCount} replacements)",
                                style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono),
                                color = c.ink,
                            )
                        }
                    }
                }
            }

            item(key = "edge_slm_header") {
                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(AuraRadius.Lg))
                        .background(c.surface)
                        .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Lg))
                        .padding(AuraSpacing.Lg),
                    verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
                ) {
                    Text("On-Device Edge SLM", style = MaterialTheme.typography.titleSmall, color = c.ink)
                    Text(
                        text = if (state.slmReady) {
                            "Active · Guardrails: low-battery pause ${if (state.pauseOnLowBattery) "ON" else "OFF"}"
                        } else {
                            state.slmAvailabilityReason
                        },
                        style = MaterialTheme.typography.bodySmall,
                        color = if (state.slmReady) c.ok else c.ink3,
                    )
                    Text(
                        text = "Queued offline triage frames: ${state.pendingEdgeTriageCount}",
                        style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono),
                        color = c.ink2,
                    )
                    if (state.slmReady) {
                        AuraTextField(
                            value = offlinePrompt,
                            onValueChange = { offlinePrompt = it },
                            placeholder = "Run offline advisory triage…",
                        )
                        Row(horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm)) {
                            AuraActionButton(
                                label = "Run Advisory",
                                onClick = {
                                    onRunOfflineAdvisoryTest(offlinePrompt)
                                    offlinePrompt = ""
                                },
                                variant = AuraButtonVariant.Primary,
                                compact = true,
                                enabled = offlinePrompt.isNotBlank(),
                            )
                            AuraActionButton(
                                label = "Unload",
                                onClick = onDeactivateSlm,
                                variant = AuraButtonVariant.Secondary,
                                compact = true,
                            )
                        }
                    }
                    state.lastOfflineAdvisory?.let { adv ->
                        Text(
                            text = adv,
                            style = MaterialTheme.typography.bodySmall,
                            color = c.ink2,
                        )
                    }
                }
            }

            items(state.installedModels, key = { it.modelId }) { model ->
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(AuraRadius.Md))
                        .background(c.surface)
                        .border(1.dp, if (model.active) c.ok else c.hairline, RoundedCornerShape(AuraRadius.Md))
                        .padding(AuraSpacing.Md),
                    horizontalArrangement = Arrangement.SpaceBetween,
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Column(modifier = Modifier.weight(1f)) {
                        Text(model.displayName, style = MaterialTheme.typography.titleSmall, color = c.ink)
                        Text(
                            text = "SHA-256 ${model.sha256.take(12)} · ${model.sizeBytes / (1024 * 1024)} MiB",
                            style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono),
                            color = c.ink3,
                        )
                    }
                    Row(horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Xs)) {
                        if (!model.active) {
                            AuraActionButton(
                                label = "Activate",
                                onClick = { onActivateSlmModel(model.modelId) },
                                variant = AuraButtonVariant.Secondary,
                                dense = true,
                            )
                        }
                        AuraActionButton(
                            label = "Delete",
                            onClick = { onDeleteSlmModel(model.modelId) },
                            variant = AuraButtonVariant.Destructive,
                            dense = true,
                        )
                    }
                }
            }
        }
    }
}

fun formatPrivacyModeBadge(mode: String): String = when (mode.lowercase()) {
    "local_only" -> "Local Only"
    "scrub_cloud", "scrubbed_cloud" -> "Scrubbed Cloud"
    else -> "Hybrid"
}
