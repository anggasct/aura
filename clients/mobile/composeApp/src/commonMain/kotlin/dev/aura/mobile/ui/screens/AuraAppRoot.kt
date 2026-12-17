package dev.aura.mobile.ui.screens

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.DrawerValue
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalNavigationDrawer
import androidx.compose.material3.Text
import androidx.compose.material3.rememberDrawerState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.aura.mobile.protocol.SessionSummary
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.AppRoute
import dev.aura.mobile.ui.state.AuraAppController
import dev.aura.mobile.ui.theme.AuraTheme
import dev.aura.mobile.ui.theme.LocalAuraColors
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

@Composable
fun AuraAppRoot(
    controller: AuraAppController,
    qrScannerSlot: @Composable (onScanned: (String) -> Unit) -> Unit,
    onPickPhoto: () -> Unit,
    onPickFile: () -> Unit,
    onCopyText: (String) -> Unit,
    onShareText: (String) -> Unit,
    onRequestPushPermission: () -> Unit,
    onUnlockAppBiometric: () -> Unit,
    onStopVoicePlayback: () -> Unit,
    onVoiceStateChanged: (active: Boolean, muted: Boolean) -> Unit,
    initialCrashReport: String? = null,
    onDismissCrashReport: () -> Unit = {},
) {
    val state by controller.state.collectAsState()
    val scope = rememberCoroutineScope()
    val drawerState = rememberDrawerState(DrawerValue.Closed)
    var showPersonaSheet by remember { mutableStateOf(false) }
    var showAttachSheet by remember { mutableStateOf(false) }
    var renamingSession by remember { mutableStateOf<SessionSummary?>(null) }
    var crashReport by remember(initialCrashReport) { mutableStateOf(initialCrashReport) }

    LaunchedEffect(state.route, state.voiceMuted) {
        onVoiceStateChanged(state.route == AppRoute.VOICE, state.voiceMuted)
    }

    LaunchedEffect(state.toastMessage) {
        if (state.toastMessage != null) {
            delay(2_400L)
            controller.clearToast()
        }
    }

    AuraTheme(palette = state.palette, themeMode = state.themeMode) {
        val c = LocalAuraColors.current
        Box(modifier = Modifier.fillMaxSize().background(c.bg)) {
            when {
                state.appLocked -> {
                    AppLockOverlay(onUnlock = onUnlockAppBiometric)
                }

                state.route == AppRoute.LOADING -> {
                    Box(modifier = Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
                        Text("Aura", style = MaterialTheme.typography.headlineSmall, color = c.ink)
                    }
                }

                state.route == AppRoute.ONBOARDING -> {
                    OnboardingScreen(
                        state = state,
                        qrScannerSlot = qrScannerSlot,
                        onSubmitUri = { controller.verifyPairingUri(it) },
                        onRequestNotificationsAndFinish = {
                            onRequestPushPermission()
                            controller.completeOnboarding()
                        },
                        onSkipNotificationsAndFinish = { controller.completeOnboarding() },
                    )
                }

                state.route == AppRoute.SIGNED_OUT_REVOKED -> {
                    SignedOutRevokedScreen(
                        onPairAgain = { controller.navigate(AppRoute.ONBOARDING) },
                    )
                }

                state.route == AppRoute.INBOX -> {
                    ApprovalsInboxScreen(
                        approvals = state.approvals,
                        onBack = { controller.navigate(AppRoute.CHAT) },
                        onInspect = { controller.inspectApproval(it) },
                    )
                }

                state.route == AppRoute.VOICE -> {
                    VoiceOverlayScreen(
                        state = state,
                        onToggleMute = { controller.toggleVoiceMute() },
                        onStopBargeIn = {
                            onStopVoicePlayback()
                            controller.cancelActiveTurn()
                        },
                        onCloseToKeyboard = {
                            onStopVoicePlayback()
                            controller.navigate(AppRoute.CHAT)
                        },
                        onOpenInbox = {
                            onStopVoicePlayback()
                            controller.navigate(AppRoute.INBOX)
                        },
                    )
                }

                state.route == AppRoute.SETTINGS -> {
                    SettingsScreen(
                        state = state,
                        onBack = { controller.navigate(AppRoute.CHAT) },
                        onSelectPalette = { controller.updatePalette(it) },
                        onSelectThemeMode = { controller.updateThemeMode(it) },
                        onToggleAppLock = { controller.setAppLockEnabled(it) },
                        onToggleQuietHours = { controller.setQuietHoursEnabled(it) },
                        onRegisterUnifiedPush = { url -> controller.registerPushTarget("unifiedpush", url) },
                        onUnregisterPush = { controller.unregisterPush() },
                        onRotateCredential = { controller.rotateCredentialNow() },
                        onSignOutAndWipe = { controller.handleRevoked() },
                    )
                }

                else -> {
                    ModalNavigationDrawer(
                        drawerState = drawerState,
                        drawerContent = {
                            DrawerContent(
                                state = state,
                                onNewSession = {
                                    scope.launch { drawerState.close() }
                                    controller.newSession()
                                },
                                onOpenInbox = {
                                    scope.launch { drawerState.close() }
                                    controller.navigate(AppRoute.INBOX)
                                },
                                onSelectPersona = { p ->
                                    scope.launch { drawerState.close() }
                                    controller.switchPersona(p)
                                },
                                onSelectSession = { s ->
                                    scope.launch { drawerState.close() }
                                    controller.openSession(s)
                                },
                                onRenameSession = { s ->
                                    scope.launch { drawerState.close() }
                                    renamingSession = s
                                },
                                onOpenSettings = {
                                    scope.launch { drawerState.close() }
                                    controller.navigate(AppRoute.SETTINGS)
                                },
                            )
                        },
                    ) {
                        ChatScreen(
                            state = state,
                            onOpenDrawer = { scope.launch { drawerState.open() } },
                            onOpenPersonaSheet = { showPersonaSheet = true },
                            onOpenInbox = { controller.navigate(AppRoute.INBOX) },
                            onOpenAttachSheet = { showAttachSheet = true },
                            onOpenVoice = { controller.navigate(AppRoute.VOICE) },
                            onSendMessage = { controller.sendMessage(it) },
                            onSetDeliveryMode = { controller.setDeliveryMode(it) },
                            onCancelTurn = { controller.cancelActiveTurn() },
                            onContinueCrossChannel = { controller.continueCrossChannelInApp() },
                            onInspectApproval = { controller.inspectApproval(it) },
                            onAnswerClarificationSelected = { card, qid, prompt, labels ->
                                controller.answerClarificationSelected(card, qid, prompt, labels)
                            },
                            onAnswerClarificationFreeText = { card, text ->
                                controller.answerClarificationFreeText(card, text)
                            },
                            onRemoveAttachment = { controller.removePendingAttachment(it) },
                            onLoadAttachmentPreview = { controller.loadAttachmentPreview(it) },
                            onCopyText = { text ->
                                onCopyText(text)
                                controller.showToast("Copied")
                            },
                            onShareText = onShareText,
                        )
                    }
                }
            }

            val inspecting = state.inspectingApproval
            if (inspecting != null) {
                Box(
                    modifier = Modifier
                        .fillMaxSize()
                        .background(Color.Black.copy(alpha = 0.62f))
                        .clickable { controller.dismissApprovalSheet() },
                    contentAlignment = Alignment.BottomCenter,
                ) {
                    Box(modifier = Modifier.clickable(enabled = false) {}) {
                        ApprovalDetailSheet(
                            card = inspecting,
                            busy = state.approvalBusy,
                            onDismiss = { controller.dismissApprovalSheet() },
                            onApprove = { action -> controller.approveInspecting(action) },
                            onReject = { controller.rejectInspecting() },
                        )
                    }
                }
            }

            if (showPersonaSheet) {
                SimpleSheet(
                    title = "Persona",
                    options = listOf(
                        "main" to "General personal companion",
                        "engineer" to "Repository coding & tests",
                        "reviewer" to "Read-only code review",
                        "researcher" to "Web & Obsidian KB sources",
                    ),
                    onDismiss = { showPersonaSheet = false },
                    onPick = { p ->
                        showPersonaSheet = false
                        controller.switchPersona(p)
                    },
                )
            }

            if (showAttachSheet) {
                SimpleSheet(
                    title = "Attach",
                    options = listOf(
                        "photo" to "Photo library (vision)",
                        "file" to "Files & PDFs (max 25 MiB)",
                        "voice" to "Voice mode (PCM16 audio)",
                    ),
                    onDismiss = { showAttachSheet = false },
                    onPick = { key ->
                        showAttachSheet = false
                        when (key) {
                            "photo" -> onPickPhoto()
                            "file" -> onPickFile()
                            "voice" -> controller.navigate(AppRoute.VOICE)
                        }
                    },
                )
            }

            val activeRename = renamingSession
            if (activeRename != null) {
                RenameSessionSheet(
                    session = activeRename,
                    onDismiss = { renamingSession = null },
                    onSave = { newTitle ->
                        renamingSession = null
                        controller.renameSession(activeRename.id, newTitle)
                    },
                )
            }

            val activeCrash = crashReport
            if (activeCrash != null) {
                CrashReportSheet(
                    report = activeCrash,
                    onCopy = {
                        onCopyText(activeCrash)
                        controller.showToast("Crash log copied")
                    },
                    onDismiss = {
                        crashReport = null
                        onDismissCrashReport()
                    },
                )
            }

            if (state.toastMessage != null) {
                Box(
                    modifier = Modifier
                        .align(Alignment.TopCenter)
                        .statusBarsPadding()
                        .padding(top = 56.dp, start = 20.dp, end = 20.dp)
                        .clip(RoundedCornerShape(12.dp))
                        .background(c.primaryBg)
                        .padding(horizontal = 16.dp, vertical = 10.dp),
                ) {
                    Text(
                        text = state.toastMessage.orEmpty(),
                        style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.Medium),
                        color = c.primaryFg,
                    )
                }
            }
        }
    }
}

@Composable
private fun AppLockOverlay(onUnlock: () -> Unit) {
    val c = LocalAuraColors.current
    Column(
        modifier = Modifier
            .fillMaxSize()
            .background(c.bg)
            .padding(32.dp),
        verticalArrangement = Arrangement.Center,
        horizontalAlignment = Alignment.CenterHorizontally,
    ) {
        Icon(AuraIcons.Lock, contentDescription = "Locked", tint = c.ink, modifier = Modifier.size(34.dp))
        Text(
            text = "Aura is locked",
            style = MaterialTheme.typography.headlineSmall,
            color = c.ink,
            modifier = Modifier.padding(top = 14.dp),
        )
        Box(
            modifier = Modifier
                .padding(top = 20.dp)
                .fillMaxWidth()
                .height(48.dp)
                .clip(RoundedCornerShape(13.dp))
                .background(c.primaryBg)
                .clickable(onClick = onUnlock),
            contentAlignment = Alignment.Center,
        ) {
            Text(
                text = "Unlock",
                style = MaterialTheme.typography.bodyLarge.copy(fontWeight = FontWeight.SemiBold),
                color = c.primaryFg,
            )
        }
    }
}

@Composable
private fun SignedOutRevokedScreen(onPairAgain: () -> Unit) {
    val c = LocalAuraColors.current
    Column(
        modifier = Modifier
            .fillMaxSize()
            .background(c.bg)
            .padding(28.dp),
        verticalArrangement = Arrangement.Center,
        horizontalAlignment = Alignment.CenterHorizontally,
    ) {
        Text("This device was signed out", style = MaterialTheme.typography.headlineSmall, color = c.ink)
        Text(
            text = "Your local encrypted cache, credentials, and hardware unlock key were cleared.",
            style = MaterialTheme.typography.bodyMedium,
            color = c.ink2,
            textAlign = TextAlign.Center,
            modifier = Modifier.padding(top = 10.dp, bottom = 24.dp),
        )
        Box(
            modifier = Modifier
                .fillMaxWidth()
                .height(48.dp)
                .clip(RoundedCornerShape(13.dp))
                .background(c.primaryBg)
                .clickable(onClick = onPairAgain),
            contentAlignment = Alignment.Center,
        ) {
            Text(
                text = "Pair Again",
                style = MaterialTheme.typography.bodyLarge.copy(fontWeight = FontWeight.SemiBold),
                color = c.primaryFg,
            )
        }
    }
}

@Composable
private fun SimpleSheet(
    title: String,
    options: List<Pair<String, String>>,
    onDismiss: () -> Unit,
    onPick: (String) -> Unit,
) {
    val c = LocalAuraColors.current
    Box(
        modifier = Modifier
            .fillMaxSize()
            .background(Color.Black.copy(alpha = 0.58f))
            .clickable(onClick = onDismiss),
        contentAlignment = Alignment.BottomCenter,
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .clip(RoundedCornerShape(topStart = 24.dp, topEnd = 24.dp))
                .background(c.bg)
                .border(1.dp, c.hairlineStrong, RoundedCornerShape(topStart = 24.dp, topEnd = 24.dp))
                .navigationBarsPadding()
                .padding(20.dp)
                .clickable(enabled = false) {},
            verticalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            Text(title, style = MaterialTheme.typography.titleMedium, color = c.ink)
            options.forEach { (key, desc) ->
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(12.dp))
                        .background(c.surface)
                        .border(1.dp, c.hairline, RoundedCornerShape(12.dp))
                        .clickable { onPick(key) }
                        .padding(horizontal = 14.dp, vertical = 12.dp),
                    horizontalArrangement = Arrangement.SpaceBetween,
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Text(
                        text = key.replaceFirstChar { it.uppercase() },
                        style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.SemiBold),
                        color = c.ink,
                    )
                    Text(desc, style = MaterialTheme.typography.labelMedium, color = c.ink3)
                }
            }
        }
    }
}

@Composable
private fun CrashReportSheet(
    report: String,
    onCopy: () -> Unit,
    onDismiss: () -> Unit,
) {
    val c = LocalAuraColors.current
    Box(
        modifier = Modifier
            .fillMaxSize()
            .background(Color.Black.copy(alpha = 0.62f))
            .clickable(onClick = onDismiss),
        contentAlignment = Alignment.BottomCenter,
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .clip(RoundedCornerShape(topStart = 24.dp, topEnd = 24.dp))
                .background(c.bg)
                .border(1.dp, c.hairlineStrong, RoundedCornerShape(topStart = 24.dp, topEnd = 24.dp))
                .navigationBarsPadding()
                .padding(20.dp)
                .clickable(enabled = false) {},
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            Text("Previous crash report", style = MaterialTheme.typography.titleMedium, color = c.danger)
            Text(
                text = "Copy this trace and send it to diagnose the crash.",
                style = MaterialTheme.typography.bodyMedium,
                color = c.ink2,
            )
            Box(
                modifier = Modifier
                    .fillMaxWidth()
                    .height(220.dp)
                    .clip(RoundedCornerShape(10.dp))
                    .background(c.surface)
                    .border(1.dp, c.hairline, RoundedCornerShape(10.dp))
                    .verticalScroll(rememberScrollState())
                    .padding(12.dp),
            ) {
                Text(
                    text = report,
                    fontFamily = FontFamily.Monospace,
                    fontSize = 11.sp,
                    lineHeight = 16.sp,
                    color = c.ink,
                )
            }
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                Box(
                    modifier = Modifier
                        .weight(1f)
                        .height(44.dp)
                        .clip(RoundedCornerShape(12.dp))
                        .background(c.surface)
                        .border(1.dp, c.hairlineStrong, RoundedCornerShape(12.dp))
                        .clickable(onClick = onDismiss),
                    contentAlignment = Alignment.Center,
                ) {
                    Text("Dismiss", style = MaterialTheme.typography.bodyMedium, color = c.ink2)
                }
                Box(
                    modifier = Modifier
                        .weight(1f)
                        .height(44.dp)
                        .clip(RoundedCornerShape(12.dp))
                        .background(c.primaryBg)
                        .clickable(onClick = onCopy),
                    contentAlignment = Alignment.Center,
                ) {
                    Text(
                        text = "Copy Trace",
                        style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.SemiBold),
                        color = c.primaryFg,
                    )
                }
            }
        }
    }
}

@Composable
private fun RenameSessionSheet(
    session: SessionSummary,
    onDismiss: () -> Unit,
    onSave: (String) -> Unit,
) {
    val c = LocalAuraColors.current
    var text by remember(session.id) { mutableStateOf(session.title) }
    val valid = text.trim().isNotEmpty()
    Box(
        modifier = Modifier
            .fillMaxSize()
            .background(Color.Black.copy(alpha = 0.58f))
            .clickable(onClick = onDismiss),
        contentAlignment = Alignment.BottomCenter,
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .clip(RoundedCornerShape(topStart = 24.dp, topEnd = 24.dp))
                .background(c.bg)
                .border(1.dp, c.hairlineStrong, RoundedCornerShape(topStart = 24.dp, topEnd = 24.dp))
                .navigationBarsPadding()
                .padding(20.dp)
                .clickable(enabled = false) {},
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            Text("Rename session", style = MaterialTheme.typography.titleMedium, color = c.ink)
            Box(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(12.dp))
                    .background(c.surface)
                    .border(1.dp, c.hairlineStrong, RoundedCornerShape(12.dp))
                    .padding(horizontal = 14.dp, vertical = 12.dp),
            ) {
                if (text.isEmpty()) {
                    Text("Enter a short title", style = MaterialTheme.typography.bodyLarge, color = c.ink3)
                }
                BasicTextField(
                    value = text,
                    onValueChange = { if (it.length <= 80) text = it },
                    textStyle = MaterialTheme.typography.bodyLarge.copy(color = c.ink),
                    cursorBrush = SolidColor(c.ink),
                    singleLine = true,
                    modifier = Modifier.fillMaxWidth(),
                )
            }
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                Box(
                    modifier = Modifier
                        .weight(1f)
                        .height(44.dp)
                        .clip(RoundedCornerShape(12.dp))
                        .background(c.surface)
                        .border(1.dp, c.hairlineStrong, RoundedCornerShape(12.dp))
                        .clickable(onClick = onDismiss),
                    contentAlignment = Alignment.Center,
                ) {
                    Text("Cancel", style = MaterialTheme.typography.bodyMedium, color = c.ink2)
                }
                Box(
                    modifier = Modifier
                        .weight(1f)
                        .height(44.dp)
                        .clip(RoundedCornerShape(12.dp))
                        .background(if (valid) c.primaryBg else c.surface2)
                        .clickable(enabled = valid) { onSave(text.trim()) },
                    contentAlignment = Alignment.Center,
                ) {
                    Text(
                        text = "Save",
                        style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.SemiBold),
                        color = if (valid) c.primaryFg else c.ink3,
                    )
                }
            }
        }
    }
}
