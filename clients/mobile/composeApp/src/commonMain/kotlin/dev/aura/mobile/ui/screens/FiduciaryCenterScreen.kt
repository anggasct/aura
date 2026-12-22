package dev.aura.mobile.ui.screens

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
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
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import dev.aura.mobile.crypto.ActionReceiptPayload
import dev.aura.mobile.protocol.DelegationGrantItem
import dev.aura.mobile.protocol.TrustLadderRowItem
import dev.aura.mobile.ui.components.AuraActionButton
import dev.aura.mobile.ui.components.AuraButtonVariant
import dev.aura.mobile.ui.components.AuraConfirmSheet
import dev.aura.mobile.ui.components.AuraIconAction
import dev.aura.mobile.ui.components.AuraModalBottomSheet
import dev.aura.mobile.ui.components.AuraPillChip
import dev.aura.mobile.ui.components.AuraSegmentOption
import dev.aura.mobile.ui.components.AuraSegmentedControl
import dev.aura.mobile.ui.components.AuraTabItem
import dev.aura.mobile.ui.components.AuraTabStrip
import dev.aura.mobile.ui.components.AuraTextField
import dev.aura.mobile.ui.components.AuraTopBar
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.FiduciaryCenterState
import dev.aura.mobile.ui.state.FiduciaryTab
import dev.aura.mobile.ui.theme.AuraIconSize
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.AuraSpacing
import dev.aura.mobile.ui.theme.LocalAuraColors
import dev.aura.mobile.ui.theme.LocalAuraMonoFont

@Immutable
data class FiduciaryCenterCallbacks(
    val onBack: () -> Unit,
    val onRefresh: () -> Unit,
    val onSelectTab: (FiduciaryTab) -> Unit,
    val onEmergencyHalt: (reason: String) -> Unit,
    val onBiometricResume: () -> Unit,
    val onSaveConstitution: (maxTxUsd: Double, maxDailyUsd: Double, forbiddenDomains: List<String>) -> Unit,
    val onPromoteTrustClass: (operationClass: String, targetLevel: String) -> Unit,
    val onConfirmEstateCheckin: (challengeNonce: String) -> Unit,
    val onDismissEstateCheckinSheet: () -> Unit,
    val onConfigureEstate: (thresholdK: Int, totalN: Int, deadManDays: Int, preserve: List<String>, shred: List<String>, postMortem: String) -> Unit,
    val onCascadeRevokeGrant: (grantId: String) -> Unit,
    val onIssueGrant: (actorId: String, audience: String, scopes: List<String>, taskId: String) -> Unit,
    val onInspectReceipt: (ActionReceiptPayload) -> Unit,
    val onDismissReceiptSheet: () -> Unit,
    val onShareReceiptJson: (ActionReceiptPayload) -> Unit,
    val onOpenPolicySettings: (() -> Unit)? = null,
)

@Composable
fun FiduciaryCenterScreen(
    state: FiduciaryCenterState,
    callbacks: FiduciaryCenterCallbacks,
    modifier: Modifier = Modifier,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    var showHaltConfirm by remember { mutableStateOf(false) }
    var haltReason by remember { mutableStateOf("Owner emergency halt from mobile") }
    var showEditConstitutionSheet by remember { mutableStateOf(false) }
    var showConfigureEstateSheet by remember { mutableStateOf(false) }
    var showIssueGrantSheet by remember { mutableStateOf(false) }

    Column(
        modifier = modifier
            .fillMaxSize()
            .background(c.bg)
            .navigationBarsPadding(),
    ) {
        AuraTopBar(
            title = "Fiduciary & Delegation",
            subtitle = if (state.constitution.halted) "SYSTEM HALTED" else "v${state.constitution.version} signed",
            onNavigateBack = callbacks.onBack,
            actions = {
                callbacks.onOpenPolicySettings?.let { openPolicy ->
                    AuraIconAction(
                        icon = AuraIcons.Sliders,
                        contentDescription = "Policy Settings",
                        onClick = openPolicy,
                    )
                }
                AuraIconAction(
                    icon = AuraIcons.Retry,
                    contentDescription = "Refresh",
                    onClick = callbacks.onRefresh,
                )
            },
        )

        EmergencyKillSwitchCard(
            halted = state.constitution.halted,
            haltEventId = state.constitution.haltEventId,
            busy = state.busyAction == "halt" || state.busyAction == "resume",
            onRequestHalt = { showHaltConfirm = true },
            onRequestResume = callbacks.onBiometricResume,
            modifier = Modifier.padding(horizontal = AuraSpacing.Lg, vertical = AuraSpacing.Sm),
        )

        AuraTabStrip(
            tabs = FiduciaryTab.entries.map { tab ->
                val badge = when (tab) {
                    FiduciaryTab.TRUST_CIRCLES -> state.trustRows.count { !it.signatureValid }
                    FiduciaryTab.ESTATE -> if (state.constitution.estate?.deadManState == "challenge_pending") 1 else 0
                    FiduciaryTab.DELEGATION -> state.grants.count { !it.revoked }
                    else -> 0
                }
                AuraTabItem(id = tab, label = tab.label, badgeCount = badge)
            },
            selected = state.activeTab,
            onSelect = callbacks.onSelectTab,
        )

        if (!state.error.isNullOrBlank()) {
            Box(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(horizontal = AuraSpacing.Lg, vertical = AuraSpacing.Xs)
                    .clip(RoundedCornerShape(AuraRadius.Md))
                    .background(c.dangerBg)
                    .border(1.dp, c.danger.copy(alpha = 0.4f), RoundedCornerShape(AuraRadius.Md))
                    .padding(AuraSpacing.Md),
            ) {
                Text(text = state.error, style = MaterialTheme.typography.bodySmall, color = c.danger)
            }
        }

        LazyColumn(
            modifier = Modifier.fillMaxSize(),
            contentPadding = PaddingValues(AuraSpacing.Lg),
            verticalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
        ) {
            when (state.activeTab) {
                FiduciaryTab.CONSTITUTION -> {
                    item(key = "const_summary") {
                        val doc = state.constitution
                        Column(
                            modifier = Modifier
                                .fillMaxWidth()
                                .clip(RoundedCornerShape(AuraRadius.Lg))
                                .background(c.surface)
                                .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Lg))
                                .padding(AuraSpacing.Lg),
                            verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
                        ) {
                            Row(
                                modifier = Modifier.fillMaxWidth(),
                                horizontalArrangement = Arrangement.SpaceBetween,
                                verticalAlignment = Alignment.CenterVertically,
                            ) {
                                Text("Owner Constitution", style = MaterialTheme.typography.titleSmall, color = c.ink)
                                Text(
                                    text = "v${doc.version} · ${doc.sigAlg.ifBlank { "signed" }}",
                                    style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono),
                                    color = c.ink3,
                                )
                            }
                            if (doc.documentSha256.isNotBlank()) {
                                Text(
                                    text = "SHA-256: ${doc.documentSha256.take(24)}…",
                                    style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono),
                                    color = c.ink3,
                                )
                            }
                            if (doc.signerKeyId.isNotBlank()) {
                                Text(
                                    text = "Signer: ${doc.signerKeyId}",
                                    style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono),
                                    color = c.ink3,
                                )
                            }
                            Row(
                                modifier = Modifier.fillMaxWidth(),
                                horizontalArrangement = Arrangement.SpaceBetween,
                            ) {
                                Text("Max per-tx spend", style = MaterialTheme.typography.bodySmall, color = c.ink2)
                                Text(
                                    text = "$${doc.constraints.maxTxUsd}",
                                    style = MaterialTheme.typography.bodySmall.copy(fontFamily = mono),
                                    color = c.ink,
                                )
                            }
                            Row(
                                modifier = Modifier.fillMaxWidth(),
                                horizontalArrangement = Arrangement.SpaceBetween,
                            ) {
                                Text("Max daily spend", style = MaterialTheme.typography.bodySmall, color = c.ink2)
                                Text(
                                    text = "$${doc.constraints.maxDailySpendUsd}",
                                    style = MaterialTheme.typography.bodySmall.copy(fontFamily = mono),
                                    color = c.ink,
                                )
                            }
                            if (doc.constraints.forbiddenDomains.isNotEmpty()) {
                                Text(
                                    text = "Forbidden domains: ${doc.constraints.forbiddenDomains.joinToString(", ")}",
                                    style = MaterialTheme.typography.bodySmall,
                                    color = c.ink2,
                                )
                            }
                            if (doc.constraints.quietWindows.isNotEmpty()) {
                                val formattedWindows = doc.constraints.quietWindows.joinToString(", ") { w ->
                                    if (w.timezone.isNotBlank()) "${w.startHhmm}–${w.endHhmm} (${w.timezone})" else "${w.startHhmm}–${w.endHhmm}"
                                }
                                Text(
                                    text = "Quiet windows: $formattedWindows",
                                    style = MaterialTheme.typography.bodySmall,
                                    color = c.ink2,
                                )
                            }
                            AuraActionButton(
                                label = "Edit & Sign New Version",
                                onClick = { showEditConstitutionSheet = true },
                                variant = AuraButtonVariant.Secondary,
                                fullWidth = true,
                                leadingIcon = AuraIcons.Lock,
                            )
                        }
                    }
                }

                FiduciaryTab.TRUST_CIRCLES -> {
                    item(key = "trust_hdr") {
                        Text("Graduated Trust Ladder (L0–L2)", style = MaterialTheme.typography.titleSmall, color = c.ink)
                    }
                    if (state.trustRows.isEmpty()) {
                        item(key = "trust_empty") {
                            Text(
                                text = "All operation classes are currently at default L0 (Ask-All).",
                                style = MaterialTheme.typography.bodySmall,
                                color = c.ink3,
                            )
                        }
                    } else {
                        items(state.trustRows, key = { it.operationClass }) { row ->
                            TrustLadderRowCard(
                                row = row,
                                onPromote = { target -> callbacks.onPromoteTrustClass(row.operationClass, target) },
                            )
                        }
                    }
                    item(key = "circles_hdr") {
                        Spacer(Modifier.height(AuraSpacing.Sm))
                        Text("Circles of Access", style = MaterialTheme.typography.titleSmall, color = c.ink)
                    }
                    items(state.constitution.circles, key = { it.circle }) { circle ->
                        Row(
                            modifier = Modifier
                                .fillMaxWidth()
                                .clip(RoundedCornerShape(AuraRadius.Md))
                                .background(c.surface)
                                .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Md))
                                .padding(AuraSpacing.Md),
                            horizontalArrangement = Arrangement.SpaceBetween,
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            Column(modifier = Modifier.weight(1f)) {
                                Text(
                                    text = circle.circle,
                                    style = MaterialTheme.typography.titleSmall.copy(fontFamily = mono),
                                    color = c.ink,
                                )
                                Text(
                                    text = "${circle.members.size} members · ${circle.resourceCount} bound resources",
                                    style = MaterialTheme.typography.bodySmall,
                                    color = c.ink3,
                                )
                            }
                            if (circle.defaultClosed) {
                                Box(
                                    modifier = Modifier
                                        .clip(CircleShape)
                                        .background(c.surface2)
                                        .padding(horizontal = 8.dp, vertical = 3.dp),
                                ) {
                                    Text("Default-closed", style = MaterialTheme.typography.labelSmall, color = c.ink2)
                                }
                            }
                        }
                    }
                }

                FiduciaryTab.ESTATE -> {
                    item(key = "estate_card") {
                        val estate = state.constitution.estate
                        Column(
                            modifier = Modifier
                                .fillMaxWidth()
                                .clip(RoundedCornerShape(AuraRadius.Lg))
                                .background(c.surface)
                                .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Lg))
                                .padding(AuraSpacing.Lg),
                            verticalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
                        ) {
                            Text("Digital Estate Continuity", style = MaterialTheme.typography.titleSmall, color = c.ink)
                            Text(
                                text = "Dead-man expiry never auto-shreds; it only halts operations awaiting verified k-of-n trustee quorum.",
                                style = MaterialTheme.typography.bodySmall,
                                color = c.ink2,
                            )
                            if (estate != null) {
                                Text(
                                    text = "Shamir GF(256) quorum: ${estate.thresholdK}-of-${estate.totalN} · Window: ${estate.deadManWindowDays}d",
                                    style = MaterialTheme.typography.bodySmall.copy(fontFamily = mono),
                                    color = c.ink,
                                )
                                Text(
                                    text = "State: ${estate.deadManState} · Post-mortem: ${estate.postMortemSimulation}",
                                    style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono),
                                    color = if (estate.deadManState == "challenge_pending") c.warn else c.ink3,
                                )
                                if (estate.lastCheckinAt.isNotBlank()) {
                                    Text(
                                        text = "Last check-in: ${estate.lastCheckinAt}",
                                        style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono),
                                        color = c.ink3,
                                    )
                                }
                                if (estate.deadManState == "challenge_pending" || estate.deadManState == "idle") {
                                    AuraActionButton(
                                        label = "Confirm I'm Safe (Biometric Check-In)",
                                        onClick = { callbacks.onConfirmEstateCheckin(estate.challengeNonce) },
                                        variant = if (estate.deadManState == "challenge_pending") {
                                            AuraButtonVariant.Primary
                                        } else {
                                            AuraButtonVariant.Secondary
                                        },
                                        fullWidth = true,
                                        leadingIcon = AuraIcons.Shield,
                                    )
                                }
                            } else {
                                Text(
                                    text = "No estate policy configured yet.",
                                    style = MaterialTheme.typography.bodySmall,
                                    color = c.ink3,
                                )
                            }
                            AuraActionButton(
                                label = "Configure Estate Policy",
                                onClick = { showConfigureEstateSheet = true },
                                variant = AuraButtonVariant.Secondary,
                                fullWidth = true,
                                leadingIcon = AuraIcons.Sliders,
                            )
                        }
                    }
                }

                FiduciaryTab.DELEGATION -> {
                    item(key = "grants_hdr") {
                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            horizontalArrangement = Arrangement.SpaceBetween,
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            Text("Active Delegated Grants", style = MaterialTheme.typography.titleSmall, color = c.ink)
                            AuraActionButton(
                                label = "Issue Grant",
                                onClick = { showIssueGrantSheet = true },
                                variant = AuraButtonVariant.Secondary,
                                compact = true,
                                leadingIcon = AuraIcons.Plus,
                            )
                        }
                    }
                    val activeGrants = state.grants.filter { !it.revoked }
                    if (activeGrants.isEmpty()) {
                        item(key = "grants_empty") {
                            Text("No active delegated grants.", style = MaterialTheme.typography.bodySmall, color = c.ink3)
                        }
                    } else {
                        items(activeGrants, key = { it.id }) { grant ->
                            DelegationGrantCard(
                                grant = grant,
                                onCascadeRevoke = { callbacks.onCascadeRevokeGrant(grant.id) },
                            )
                        }
                    }
                    item(key = "receipts_hdr") {
                        Spacer(Modifier.height(AuraSpacing.Sm))
                        Text("Signed Action Receipts (aura-receipt.v1)", style = MaterialTheme.typography.titleSmall, color = c.ink)
                    }
                    if (state.receipts.isEmpty()) {
                        item(key = "receipts_empty") {
                            Text("No signed action receipts recorded yet.", style = MaterialTheme.typography.bodySmall, color = c.ink3)
                        }
                    } else {
                        items(state.receipts, key = { it.id.ifBlank { it.effectIntentId } }) { receipt ->
                            Row(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .clip(RoundedCornerShape(AuraRadius.Md))
                                    .background(c.surface)
                                    .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Md))
                                    .clickable(role = Role.Button) { callbacks.onInspectReceipt(receipt) }
                                    .padding(AuraSpacing.Md),
                                horizontalArrangement = Arrangement.SpaceBetween,
                                verticalAlignment = Alignment.CenterVertically,
                            ) {
                                Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                                    Text(
                                        text = receipt.effectIntentId,
                                        style = MaterialTheme.typography.titleSmall.copy(fontFamily = mono),
                                        color = c.ink,
                                        maxLines = 1,
                                        overflow = TextOverflow.Ellipsis,
                                    )
                                    Text(
                                        text = "${receipt.outcome} · ${receipt.sigAlg} · ${receipt.settledAt}",
                                        style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono),
                                        color = c.ink3,
                                        maxLines = 1,
                                        overflow = TextOverflow.Ellipsis,
                                    )
                                }
                                Icon(
                                    imageVector = AuraIcons.ChevronRight,
                                    contentDescription = null,
                                    tint = c.ink3,
                                    modifier = Modifier.size(AuraIconSize.Sm),
                                )
                            }
                        }
                    }
                }
            }
        }
    }

    AuraConfirmSheet(
        visible = showHaltConfirm,
        title = "Activate Emergency Halt?",
        message = "Immediately pauses ToolBroker, Cron, Proactive, Delegation, and Ambient actuation and cancels in-flight runs. Resuming requires biometric verification.",
        confirmLabel = "HALT NOW",
        confirmVariant = AuraButtonVariant.Destructive,
        onDismiss = { showHaltConfirm = false },
        onConfirm = {
            showHaltConfirm = false
            callbacks.onEmergencyHalt(haltReason)
        },
    ) {
        AuraTextField(
            value = haltReason,
            onValueChange = { haltReason = it },
            label = "Audit reason",
            placeholder = "Owner emergency halt",
        )
    }

    AuraConfirmSheet(
        visible = state.showEstateCheckinSheet,
        title = "Dead-Man Switch Check-In",
        message = "Confirm you are safe with biometric verification to reset the estate dead-man grace window back to idle.",
        confirmLabel = "Confirm I'm Safe",
        confirmVariant = AuraButtonVariant.Primary,
        onDismiss = callbacks.onDismissEstateCheckinSheet,
        onConfirm = {
            callbacks.onConfirmEstateCheckin(state.constitution.estate?.challengeNonce.orEmpty())
        },
    )

    if (showEditConstitutionSheet) {
        var maxTxText by remember { mutableStateOf(state.constitution.constraints.maxTxUsd.toString()) }
        var maxDailyText by remember { mutableStateOf(state.constitution.constraints.maxDailySpendUsd.toString()) }
        var forbiddenText by remember { mutableStateOf(state.constitution.constraints.forbiddenDomains.joinToString(", ")) }
        AuraConfirmSheet(
            visible = true,
            title = "Update Owner Constitution",
            message = "Changes will be canonicalized, previewed, and signed with biometric approval.",
            confirmLabel = "Preview & Sign",
            onDismiss = { showEditConstitutionSheet = false },
            onConfirm = {
                val tx = maxTxText.toDoubleOrNull() ?: 0.0
                val daily = maxDailyText.toDoubleOrNull() ?: 0.0
                val domains = forbiddenText.split(",").map { it.trim() }.filter { it.isNotEmpty() }
                showEditConstitutionSheet = false
                callbacks.onSaveConstitution(tx, daily, domains)
            },
        ) {
            AuraTextField(value = maxTxText, onValueChange = { maxTxText = it }, label = "Max per-transaction USD", monospace = true)
            AuraTextField(value = maxDailyText, onValueChange = { maxDailyText = it }, label = "Max daily spend USD", monospace = true)
            AuraTextField(value = forbiddenText, onValueChange = { forbiddenText = it }, label = "Forbidden domains (comma-separated)")
        }
    }

    if (showConfigureEstateSheet) {
        var kText by remember { mutableStateOf((state.constitution.estate?.thresholdK ?: 2).coerceAtLeast(2).toString()) }
        var nText by remember { mutableStateOf((state.constitution.estate?.totalN ?: 3).coerceAtLeast(2).toString()) }
        var daysText by remember { mutableStateOf((state.constitution.estate?.deadManWindowDays ?: 30).toString()) }
        var postMortem by remember { mutableStateOf(state.constitution.estate?.postMortemSimulation ?: "forbid") }
        AuraConfirmSheet(
            visible = true,
            title = "Configure Digital Estate Policy",
            message = "Generates Shamir GF(256) trustee shares and requires biometric approval.",
            confirmLabel = "Preview & Configure",
            onDismiss = { showConfigureEstateSheet = false },
            onConfirm = {
                val k = (kText.toIntOrNull() ?: 2).coerceIn(2, 10)
                val n = (nText.toIntOrNull() ?: 3).coerceIn(k, 10)
                val days = (daysText.toIntOrNull() ?: 0).let { if (it in 1..13) 14 else it.coerceAtLeast(0) }
                showConfigureEstateSheet = false
                callbacks.onConfigureEstate(k, n, days, listOf("spouse_family"), listOf("private_self"), postMortem)
            },
        ) {
            AuraTextField(value = kText, onValueChange = { kText = it }, label = "Quorum threshold k (2..10)", monospace = true)
            AuraTextField(value = nText, onValueChange = { nText = it }, label = "Total trustee shares n (k..10)", monospace = true)
            AuraTextField(value = daysText, onValueChange = { daysText = it }, label = "Dead-man window days (0 or >=14)", monospace = true)
            AuraSegmentedControl(
                options = listOf(
                    AuraSegmentOption("forbid", "Forbid Simulation"),
                    AuraSegmentOption("archive_only", "Archive Only"),
                ),
                selected = postMortem,
                onSelect = { postMortem = it },
                compact = true,
            )
        }
    }

    if (showIssueGrantSheet) {
        var actorId by remember { mutableStateOf("") }
        var audience by remember { mutableStateOf("tool:read") }
        var scopesText by remember { mutableStateOf("read") }
        var taskId by remember { mutableStateOf("") }
        val parsedScopes = scopesText.split(",").map { it.trim() }.filter { it.isNotEmpty() }
        AuraConfirmSheet(
            visible = true,
            title = "Issue Scoped Delegation Grant",
            message = "Grants are least-privilege, bound to a task ID, and can be cascade-revoked in 1 tap.",
            confirmLabel = "Preview & Issue",
            confirmEnabled = actorId.isNotBlank() && audience.isNotBlank() && taskId.isNotBlank() && parsedScopes.isNotEmpty(),
            onDismiss = { showIssueGrantSheet = false },
            onConfirm = {
                showIssueGrantSheet = false
                callbacks.onIssueGrant(actorId.trim(), audience.trim(), parsedScopes, taskId.trim())
            },
        ) {
            AuraTextField(value = actorId, onValueChange = { actorId = it }, label = "Grantee actor ID", placeholder = "agent:researcher")
            AuraTextField(value = audience, onValueChange = { audience = it }, label = "Audience", placeholder = "tool:read")
            AuraTextField(value = scopesText, onValueChange = { scopesText = it }, label = "Scopes (comma-separated)")
            AuraTextField(value = taskId, onValueChange = { taskId = it }, label = "Task ID", placeholder = "task:research-1", monospace = true)
        }
    }

    val inspectingReceipt = state.inspectingReceipt
    AuraModalBottomSheet(
        visible = inspectingReceipt != null,
        onDismiss = callbacks.onDismissReceiptSheet,
    ) {
        if (inspectingReceipt != null) {
            val localOk = state.localReceiptVerification?.verified == true
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(horizontal = AuraSpacing.Xl)
                    .padding(bottom = AuraSpacing.Xl)
                    .navigationBarsPadding(),
                verticalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
            ) {
                Text("Action Receipt Verifier", style = MaterialTheme.typography.titleMedium, color = c.ink)
                Box(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(AuraRadius.Md))
                        .background(if (localOk) c.ok.copy(alpha = 0.14f) else c.dangerBg)
                        .border(1.dp, (if (localOk) c.ok else c.danger).copy(alpha = 0.45f), RoundedCornerShape(AuraRadius.Md))
                        .padding(AuraSpacing.Md),
                ) {
                    Text(
                        text = if (localOk) {
                            "Cryptographically Verified On-Device (${inspectingReceipt.sigAlg})"
                        } else {
                            "Tampered / Unknown Signer: ${state.localReceiptVerification?.reason ?: "unverified"}"
                        },
                        style = MaterialTheme.typography.labelLarge,
                        color = if (localOk) c.ok else c.danger,
                    )
                }
                if (state.serverReceiptVerified != null) {
                    Text(
                        text = "Server check: ${if (state.serverReceiptVerified) "Verified" else "Failed"} ${state.serverReceiptVerifyMessage.orEmpty()}",
                        style = MaterialTheme.typography.bodySmall,
                        color = if (state.serverReceiptVerified) c.ok else c.danger,
                    )
                }
                Text(
                    text = "Intent: ${inspectingReceipt.effectIntentId}\nGrant: ${inspectingReceipt.grantId}\nActors: ${inspectingReceipt.actorChain.joinToString(" -> ")}\nDigest: ${inspectingReceipt.requestDigest}\nOutcome: ${inspectingReceipt.outcome}\nSettled: ${inspectingReceipt.settledAt}",
                    style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono),
                    color = c.ink2,
                )
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Sm),
                ) {
                    AuraActionButton(
                        label = "Share JSON",
                        onClick = { callbacks.onShareReceiptJson(inspectingReceipt) },
                        variant = AuraButtonVariant.Secondary,
                        fullWidth = true,
                        leadingIcon = AuraIcons.Share,
                        modifier = Modifier.weight(1f),
                    )
                    AuraActionButton(
                        label = "Close",
                        onClick = callbacks.onDismissReceiptSheet,
                        variant = AuraButtonVariant.Primary,
                        fullWidth = true,
                        modifier = Modifier.weight(1f),
                    )
                }
            }
        }
    }
}

@Composable
private fun EmergencyKillSwitchCard(
    halted: Boolean,
    haltEventId: String,
    busy: Boolean,
    onRequestHalt: () -> Unit,
    onRequestResume: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    val shape = RoundedCornerShape(AuraRadius.Lg)
    Row(
        modifier = modifier
            .fillMaxWidth()
            .clip(shape)
            .background(if (halted) c.dangerBg else c.surface)
            .border(1.dp, if (halted) c.danger else c.hairline, shape)
            .padding(AuraSpacing.Md),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(AuraSpacing.Md),
    ) {
        Icon(
            imageVector = if (halted) AuraIcons.AlertTriangle else AuraIcons.Shield,
            contentDescription = null,
            tint = if (halted) c.danger else c.ok,
            modifier = Modifier.size(AuraIconSize.Lg),
        )
        Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            Text(
                text = if (halted) "SYSTEM HALTED" else "Kill-Switch Ready",
                style = MaterialTheme.typography.titleSmall,
                color = if (halted) c.danger else c.ink,
            )
            Text(
                text = if (halted) {
                    "Event: ${haltEventId.ifBlank { "active" }}"
                } else {
                    "Zero-biometric instant stop"
                },
                style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono),
                color = if (halted) c.danger else c.ink3,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
        }
        if (halted) {
            AuraActionButton(
                label = "Biometric Resume",
                onClick = onRequestResume,
                variant = AuraButtonVariant.Primary,
                compact = true,
                enabled = !busy,
            )
        } else {
            AuraActionButton(
                label = "EMERGENCY HALT",
                onClick = onRequestHalt,
                variant = AuraButtonVariant.Destructive,
                compact = true,
                enabled = !busy,
            )
        }
    }
}

@Composable
private fun TrustLadderRowCard(
    row: TrustLadderRowItem,
    onPromote: (String) -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    val nextLevel = when (row.effectiveLevel.uppercase()) {
        "L0" -> "L1"
        "L1" -> "L2"
        else -> null
    }
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Md))
            .background(c.surface)
            .border(1.dp, if (!row.signatureValid) c.warn else c.hairline, RoundedCornerShape(AuraRadius.Md))
            .padding(AuraSpacing.Md),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Xs),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Text(
                text = row.operationClass,
                style = MaterialTheme.typography.titleSmall.copy(fontFamily = mono),
                color = c.ink,
                modifier = Modifier.weight(1f),
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            Text(
                text = if (!row.signatureValid) "L0 (Unsigned)" else row.effectiveLevel,
                style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono, fontWeight = FontWeight.SemiBold),
                color = if (!row.signatureValid) c.warn else c.ok,
            )
        }
        Text(
            text = "Clean runs: ${row.cleanRuns} · Violations: ${row.violationCount}",
            style = MaterialTheme.typography.bodySmall,
            color = c.ink3,
        )
        if (row.permanentlyPinnedL0) {
            Row(
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(4.dp),
            ) {
                Icon(AuraIcons.Lock, contentDescription = null, tint = c.ink3, modifier = Modifier.size(AuraIconSize.Xs))
                Text("Permanently L0-pinned", style = MaterialTheme.typography.labelSmall, color = c.ink3)
            }
        } else if (nextLevel != null) {
            AuraActionButton(
                label = "Promote to $nextLevel",
                onClick = { onPromote(nextLevel) },
                variant = AuraButtonVariant.Secondary,
                compact = true,
            )
        }
    }
}

@Composable
private fun DelegationGrantCard(
    grant: DelegationGrantItem,
    onCascadeRevoke: () -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    val indentDp = (grant.depth.coerceIn(0, 3) * 14).dp
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .padding(start = indentDp)
            .clip(RoundedCornerShape(AuraRadius.Md))
            .background(c.surface)
            .border(1.dp, if (grant.tainted) c.warn.copy(alpha = 0.6f) else c.hairline, RoundedCornerShape(AuraRadius.Md))
            .padding(AuraSpacing.Md),
        verticalArrangement = Arrangement.spacedBy(AuraSpacing.Xs),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Column(modifier = Modifier.weight(1f)) {
                Text(
                    text = "${grant.actorId} → ${grant.audience}",
                    style = MaterialTheme.typography.titleSmall,
                    color = c.ink,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
                val metaParts = buildList {
                    add("Depth ${grant.depth}")
                    if (grant.taskId.isNotBlank()) add("Task ${grant.taskId}")
                    if (grant.maxUses > 0) add("Uses ${grant.useCount}/${grant.maxUses}")
                    if (grant.expiresAt.isNotBlank()) add("Exp ${grant.expiresAt}")
                }
                Text(
                    text = metaParts.joinToString(" · "),
                    style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono),
                    color = c.ink3,
                )
            }
            if (grant.tainted) {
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
        if (grant.scopes.isNotEmpty()) {
            Text(
                text = "Scopes: ${grant.scopes.joinToString(", ")}",
                style = MaterialTheme.typography.labelSmall.copy(fontFamily = mono),
                color = c.ink2,
            )
        }
        AuraActionButton(
            label = "Cascade Revoke",
            onClick = onCascadeRevoke,
            variant = AuraButtonVariant.Destructive,
            compact = true,
            leadingIcon = AuraIcons.Trash,
        )
    }
}
